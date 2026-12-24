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

	// Grace is how long after Next (ms) it may still run, if its agent was offline or wardend not running. Short by
	// default: nobody wants yesterday evening's shutdown when they turn the PC on.
	Grace int64 `json:"-"`
}

const defaultGrace = 2 * time.Minute

// Jobs lists the schedule, soonest first.
func (s *Store) Jobs() ([]Job, error) {
	return rows(s, func(r rowScanner) (j Job, err error) {
		var args string
		if err = r.Scan(&j.ID, &j.Agent, &j.Name, &args, &j.By, &j.Cron, &j.Next, &j.Grace, &j.Enabled, &j.Note, &j.Last, &j.Result); err != nil {
			return j, err
		}
		return j, json.Unmarshal([]byte(args), &j.Args)
	}, "SELECT id, agent, name, args, by, cron, next, grace, enabled, note, last, result FROM jobs ORDER BY next")
}

func (s *Store) addJob(j Job) error {
	args, err := json.Marshal(j.Args)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO jobs (agent, name, args, by, cron, next, grace, enabled, note) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?)",
		j.Agent, j.Name, string(args), j.By, j.Cron, j.Next, j.Grace, j.Note)
	return err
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
	if j.Grace == 0 {
		j.Grace = defaultGrace.Milliseconds()
	}
	j.Note = clip(j.Note, 100)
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
	if err := s.store.addJob(j); err != nil {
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

// Route moves a device to a link, for a while if life is set. Any earlier plan to move that device back is dropped.
func (s *Server) Route(ctx context.Context, agent, device, link, by string, life time.Duration) (CommandLog, error) {
	c, err := s.Do(ctx, agent, "route", map[string]string{"device": device, "link": link}, by, 15*time.Second)
	if err != nil || c.Status == Failed {
		return c, err
	}
	if err := s.changeJobs("DELETE FROM jobs WHERE agent = ? AND name = 'route' AND cron = '' AND args ->> 'device' = ?", agent, device); err != nil && !errors.Is(err, ErrNotFound) {
		return c, err
	}
	if life <= 0 || link == "auto" {
		return c, nil
	}
	return c, s.AddJob(Job{
		Agent: agent, Name: "route", Args: map[string]string{"device": device, "link": "auto"}, By: by,
		Next: s.now().Add(life).UnixMilli(), Note: "end of a timed switch to " + link,
		Grace: (7 * 24 * time.Hour).Milliseconds(), // going back is always right, however late
	})
}

func (s *Server) runJobs(ctx context.Context) error {
	list, err := s.store.Jobs()
	if err != nil {
		return err
	}
	now := s.now()
	for _, j := range list {
		if !j.Enabled || j.Next > now.UnixMilli() {
			continue
		}
		s.mu.Lock()
		a := s.agents[j.Agent]
		online := a != nil && a.Online
		s.mu.Unlock()
		late := now.UnixMilli()-j.Next > j.Grace
		if !online && !late {
			continue // it may still come back in time
		}
		// Move it on before running it: a crash in between then skips a run and never repeats one.
		if j.Cron == "" {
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
			s.jobDone(j, "skipped: "+j.Agent+" was offline or wardend was not running")
			continue
		}
		go func() {
			c, err := s.Do(ctx, j.Agent, j.Name, j.Args, j.By+" (schedule)", 30*time.Second)
			if err != nil {
				s.jobDone(j, "failed: "+err.Error())
				return
			}
			s.jobDone(j, strings.TrimSpace(c.Status+" "+c.Output))
		}()
	}
	return nil
}

func (s *Server) jobDone(j Job, result string) {
	if strings.HasPrefix(result, "skipped") || strings.HasPrefix(result, Failed) {
		s.mu.Lock()
		s.own(j.Agent, "job_failed", map[string]any{"command": j.Name, "result": result})
		s.mu.Unlock()
	}
	if j.Cron == "" {
		return
	}
	if err := s.changeJobs("UPDATE jobs SET result = ? WHERE id = ?", clip(result, 200), j.ID); err != nil && !errors.Is(err, ErrNotFound) {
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
	for end := t.AddDate(5, 0, 0); n.Before(end); { // 29 February is at most eight years apart, but not in ours
		if !fits(n) {
			next := time.Date(n.Year(), n.Month(), n.Day()+1, 0, 0, 0, 0, n.Location())
			if !next.After(n) { // a midnight that a clock change skips
				next = n.Add(time.Hour)
			}
			n = next
			continue
		}
		if sets[1][n.Hour()] && sets[0][n.Minute()] {
			return n, nil
		}
		n = n.Add(time.Minute)
	}
	return t, errors.New("that never happens")
}

func cronField(s string, low, high int) (map[int]bool, error) {
	set := map[int]bool{}
	bad := fmt.Errorf("bad schedule field %q", clip(s, 40))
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
