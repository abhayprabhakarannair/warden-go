package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/router"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Job is a command to be given later: again and again if Cron is set, else once.
type Job struct {
	ID      int64             `json:"id"`
	Agent   string            `json:"agent"`
	Name    string            `json:"name"`
	Args    map[string]string `json:"args"`
	By      string            `json:"by"`
	Cron    string            `json:"cron"`
	Next    int64             `json:"next"`
	Enabled bool              `json:"enabled"`
	Note    string            `json:"note"`
	Last    int64             `json:"last"`
	Result  string            `json:"result"`
	Back    bool              `json:"back"` // the end of a timed route: goes on until it worked
}

// grace is how long after its time a job may still run, if its agent was offline or wardend not running. Nobody wants
// yesterday evening's shutdown when they turn the PC on. A device going back to automatic is right however late.
const (
	grace     = 2 * time.Minute
	backRetry = 5 * time.Minute
)

// Jobs lists the schedule, soonest first.
func (s *Store) Jobs() ([]Job, error) {
	return rows(s, func(r rowScanner) (j Job, err error) {
		var args string
		if err = r.Scan(&j.ID, &j.Agent, &j.Name, &args, &j.By, &j.Cron, &j.Next, &j.Enabled, &j.Note, &j.Last, &j.Result, &j.Back); err != nil {
			return j, err
		}
		return j, json.Unmarshal([]byte(args), &j.Args)
	}, "SELECT id, agent, name, args, by, cron, next, enabled, note, last, result, back FROM jobs ORDER BY next")
}

func (s *Store) addJob(j Job) (int64, error) {
	args, err := json.Marshal(j.Args)
	if err != nil {
		return 0, err
	}
	r, err := s.db.Exec("INSERT INTO jobs (agent, name, args, by, cron, next, enabled, note, back) VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)",
		j.Agent, j.Name, string(args), j.By, j.Cron, j.Next, j.Note, j.Back)
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// AddJob checks and stores a job. Exactly one of j.Cron and j.Next must be set.
func (s *Server) AddJob(j Job) error {
	now := s.now()
	if j.Cron != "" {
		next, err := nextRun(j.Cron, now)
		if err != nil {
			return Refused(err.Error())
		}
		j.Next = next.UnixMilli()
	} else if j.Next < now.UnixMilli() || j.Next > now.AddDate(1, 0, 0).UnixMilli() {
		return Refused("the time must be within the next year")
	}
	if j.Args == nil {
		j.Args = map[string]string{}
	}
	j.Note = wire.Clean(j.Note, 100)
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agents[j.Agent]
	if a == nil {
		return ErrNotFound
	}
	spec, ok := a.command(j.Name)
	if !ok {
		return Refused(j.Agent + " has no command " + j.Name)
	}
	if bad := spec.Check(j.Args); bad != "" {
		return Refused(bad)
	}
	if _, err := s.store.addJob(j); err != nil {
		return err
	}
	s.tellJobs()
	return nil
}

func (s *Server) tellJobs() {
	list, err := s.store.Jobs()
	if err != nil {
		log.Printf("schedule: %v", err)
		return
	}
	s.tell("jobs", list)
}

// EnableJob turns a job on or off; one turned on again starts from now.
func (s *Server) EnableJob(id int64, on bool) error {
	list, err := s.store.Jobs()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(list, func(j Job) bool { return j.ID == id })
	if i < 0 {
		return ErrNotFound
	}
	next := list[i].Next
	if on && list[i].Cron != "" {
		t, err := nextRun(list[i].Cron, s.now())
		if err != nil {
			return err
		}
		next = t.UnixMilli()
	}
	return s.changeJobs("UPDATE jobs SET enabled = ?, next = ? WHERE id = ?", on, next, id)
}

// RemoveJob deletes a job.
func (s *Server) RemoveJob(id int64) error { return s.changeJobs("DELETE FROM jobs WHERE id = ?", id) }

func (s *Server) changeJobs(query string, args ...any) error {
	err := affected(s.store.db.Exec(query, args...))
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tellJobs()
	return err
}

// Route moves a device to a link, for a while if life is set. Any earlier plan to move that device back is dropped, but
// not one made meanwhile: two that drop each other's would leave the device there for good.
func (s *Server) Route(ctx context.Context, agent, device, link, by string, life time.Duration) (CommandLog, error) {
	// The way back is stored before the way there: whatever breaks in between, no device stays on a link for good that
	// was meant for two hours.
	var earlier, back int64
	if err := s.store.db.QueryRow("SELECT ifnull(max(id), 0) FROM jobs").Scan(&earlier); err != nil {
		return CommandLog{}, err
	}
	if life > 0 && link != router.Auto {
		var err error
		if back, err = s.store.addJob(Job{
			Agent: agent, Name: "route", Args: map[string]string{"device": device, "link": router.Auto}, By: by,
			Next: s.now().Add(life).UnixMilli(), Note: "end of a timed switch to " + link, Back: true,
		}); err != nil {
			return CommandLog{}, err
		}
	}
	c, err := s.Do(ctx, agent, "route", map[string]string{"device": device, "link": link}, by, 15*time.Second)
	if err != nil || c.Status == Failed {
		if back == 0 {
			return c, err
		}
		return c, errors.Join(err, s.changeJobs("DELETE FROM jobs WHERE id = ?", back))
	}
	if c.Status != OK && back == 0 {
		return c, nil // it may not have happened, and then the device still has to go back
	}
	if e := s.changeJobs("DELETE FROM jobs WHERE back AND id <= ? AND agent = ? AND args ->> 'device' = ?", earlier, agent, device); !errors.Is(e, ErrNotFound) {
		err = errors.Join(err, e)
	}
	return c, err
}

func (s *Server) runJobs(ctx context.Context) error {
	list, err := s.store.Jobs()
	if err != nil {
		return err
	}
	now := s.now()
	due := func(j Job) bool { return j.Enabled && j.Next <= now.UnixMilli() }
	for _, j := range list {
		// It last ran in the future: the clock was ahead, and has been set right since.
		if j.Enabled && j.Cron != "" && j.Last > now.Add(time.Hour).UnixMilli() {
			if next, e := nextRun(j.Cron, now); e == nil && next.UnixMilli() < j.Next {
				if err := s.changeJobs("UPDATE jobs SET next = ?, last = ? WHERE id = ?", next.UnixMilli(), now.UnixMilli(), j.ID); err != nil && !errors.Is(err, ErrNotFound) {
					return err
				}
				continue
			}
		}
		if !due(j) {
			continue
		}
		if j.Back && slices.ContainsFunc(list, func(o Job) bool {
			return due(o) && !o.Back && o.Name == "route" && o.Agent == j.Agent && o.Args["device"] == j.Args["device"]
		}) { // which of the two arrived last would be chance: that one ends this, if it works
			if err := s.changeJobs("UPDATE jobs SET next = ? WHERE id = ?", now.Add(backRetry).UnixMilli(), j.ID); err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
			continue
		}
		s.mu.Lock()
		a := s.agents[j.Agent]
		online := a != nil && a.Online
		s.mu.Unlock()
		late := !j.Back && now.UnixMilli()-j.Next > grace.Milliseconds()
		if !online && !late {
			continue // it may still come back in time
		}
		// Move it on before running it: a crash in between then skips a run and never repeats one.
		if j.Back {
			err = s.changeJobs("UPDATE jobs SET next = ?, last = ? WHERE id = ?", now.Add(backRetry).UnixMilli(), now.UnixMilli(), j.ID)
		} else if j.Cron == "" {
			err = s.RemoveJob(j.ID)
		} else if next, e := nextRun(j.Cron, now); e != nil {
			err = s.EnableJob(j.ID, false)
		} else {
			err = s.changeJobs("UPDATE jobs SET next = ?, last = ? WHERE id = ?", next.UnixMilli(), now.UnixMilli(), j.ID)
		}
		if errors.Is(err, ErrNotFound) {
			continue // deleted meanwhile
		} else if err != nil {
			return err
		}
		if late {
			s.jobDone(j, "skipped", j.Agent+" was offline or wardend was not running")
			continue
		}
		go func() {
			by := j.By + " (schedule)"
			var c CommandLog
			var err error
			if j.Name == "route" && !j.Back { // ends a timed one, as it does when someone asks for it
				c, err = s.Route(ctx, j.Agent, j.Args["device"], j.Args["link"], by, 0)
			} else {
				c, err = s.Do(ctx, j.Agent, j.Name, j.Args, by, 30*time.Second)
			}
			switch {
			case err != nil:
				s.jobDone(j, Failed, err.Error())
			case c.Status == Sent:
				s.jobDone(j, Lost, "no answer")
			default:
				s.jobDone(j, c.Status, c.Output)
			}
		}()
	}
	return nil
}

func (s *Server) jobDone(j Job, status, output string) {
	result := strings.TrimSpace(status + " " + output)
	if status != OK && !(j.Back && j.Last > 0) { // one that is tried again and again says so once
		s.mu.Lock()
		s.own(j.Agent, "job_failed", map[string]any{"command": j.Name, "result": result})
		s.mu.Unlock()
	}
	var err error
	if j.Back && status == OK {
		err = s.RemoveJob(j.ID)
	} else if j.Back || j.Cron != "" {
		err = s.changeJobs("UPDATE jobs SET result = ? WHERE id = ?", wire.Clean(result, 200), j.ID)
	}
	if err != nil && !errors.Is(err, ErrNotFound) {
		log.Printf("job %d: %v", j.ID, err)
	}
}

// nextRun is the first minute after t that fits a five-field cron expression, in t's time zone.
func nextRun(expr string, t time.Time) (time.Time, error) {
	f := strings.Fields(expr)
	if len(f) != 5 {
		return t, errors.New("a schedule has five fields: minute hour day month weekday")
	}
	var sets [5]map[int]bool
	for i, lim := range [5][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 7}} {
		var err error
		if sets[i], err = cronField(f[i], lim[0], lim[1]); err != nil {
			return t, err
		}
	}
	if sets[4][7] {
		sets[4][0] = true // Sunday, both ways
	}
	fits := func(d time.Time) bool {
		dom, dow := sets[2][d.Day()], sets[4][int(d.Weekday())]
		if f[2] != "*" && f[4] != "*" { // cron's rule: with both given, either will do
			return sets[3][int(d.Month())] && (dom || dow)
		}
		return sets[3][int(d.Month())] && dom && dow
	}
	n := t.Truncate(time.Minute).Add(time.Minute)
	for end := t.AddDate(5, 0, 0); n.Before(end); { // long enough for any 29 February before 2096
		if !fits(n) {
			next := time.Date(n.Year(), n.Month(), n.Day()+1, 0, 0, 0, 0, n.Location())
			if !next.After(n) { // a midnight that a clock change skips
				next = n.Add(time.Hour)
			}
			n = next
			continue
		}
		// When clocks go back an hour comes twice. A fixed time in it is meant once.
		again := f[1] != "*" && n.Add(-time.Hour).Hour() == n.Hour()
		if sets[1][n.Hour()] && sets[0][n.Minute()] && !again {
			return n, nil
		}
		n = n.Add(time.Minute)
	}
	return t, errors.New("that never happens")
}

func cronField(s string, low, high int) (map[int]bool, error) {
	set := map[int]bool{}
	bad := fmt.Errorf("bad schedule field %q", wire.Clean(s, 40))
	for part := range strings.SplitSeq(s, ",") {
		span, by, stepped := strings.Cut(part, "/")
		step := 1
		if stepped {
			n, err := strconv.Atoi(by)
			if err != nil || n < 1 {
				return nil, bad
			}
			step = n
		}
		from, to := low, high
		if span != "*" {
			a, b, ranged := strings.Cut(span, "-")
			n, err := strconv.Atoi(a)
			if err != nil {
				return nil, bad
			}
			from = n
			if ranged {
				if to, err = strconv.Atoi(b); err != nil {
					return nil, bad
				}
			} else if !stepped {
				to = n
			}
		}
		if from < low || to > high || from > to {
			return nil, bad
		}
		for v := from; v <= to; v += step {
			set[v] = true
		}
	}
	return set, nil
}
