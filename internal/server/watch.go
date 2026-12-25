package server

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// get returns a module's state; ok is false if there is none or it is old: the module fails, or its agent has just come
// back and hasn't sent it yet. The state of links is good even with an error, which is then only its helper's.
func get[T any](a *Agent, module string) (v *T, ok bool) {
	v, ok = a.Modules[module].Data.(*T)
	return v, ok && a.fresh(module)
}

func (a *Agent) fresh(module string) bool {
	m := a.Modules[module]
	return m.At >= a.Seen && (m.Error == "" || module == "links" && m.Data != nil)
}

func hottest(d *wire.Sensors) map[string]float64 {
	out := map[string]float64{}
	for _, t := range d.Temps {
		if was, had := out[t.Chip]; !had || t.C > was {
			out[t.Chip] = t.C
		}
	}
	return out
}

// measure takes a reading of every online agent into the running minute. It needs s.mu.
func (s *Server) measure() {
	for _, a := range s.agents {
		add := func(metric string, v float64) {
			k := seriesKey{a.Name, metric}
			m := s.means[k]
			s.means[k] = mean{m.sum + v, m.n + 1}
		}
		maybe := func(metric string, v *float64) {
			if v != nil {
				add(metric, *v)
			}
		}
		flag := func(metric string, on bool) {
			if on {
				add(metric, 1)
			} else {
				add(metric, 0)
			}
		}
		flag("online", a.Online)
		if !a.Online {
			continue
		}
		if d, ok := get[wire.System](a, "system"); ok {
			maybe("mem", d.MemPct)
			if len(d.Load) > 0 {
				add("load", d.Load[0])
			}
			for _, disk := range d.Disks {
				add("disk:"+disk.Mount, disk.UsedPct)
			}
		}
		if d, ok := get[wire.Links](a, "links"); ok {
			for _, l := range d.Links {
				flag("up:"+l.Name, l.Status == "online")
				maybe("loss:"+l.Name, l.LossPct)
				maybe("latency:"+l.Name, l.LatencyMS)
				maybe("rx:"+l.Name, l.RxBps)
				maybe("tx:"+l.Name, l.TxBps)
			}
		}
		if d, ok := get[wire.Devices](a, "devices"); ok {
			add("devices", float64(len(d.Devices)))
		}
		if d, ok := get[wire.Sensors](a, "sensors"); ok {
			for chip, c := range hottest(d) {
				add("temp:"+chip, c)
			}
		}
		if d, ok := get[wire.UPS](a, "ups"); ok {
			maybe("ups_charge", d.ChargePct)
			maybe("ups_load", d.LoadPct)
		}
	}
}

// closeMinute stores the minute just measured.
func (s *Server) closeMinute(minute time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	counts := map[countKey]count{}
	for _, a := range s.agents {
		if a.Online {
			s.save(a)
		}
		d, ok := get[wire.Links](a, "links")
		if !ok || !a.Online {
			continue
		}
		for _, l := range d.Links {
			if l.RxBytes+l.TxBytes > 0 { // a link whose counters can't be read says 0, not that it was reset
				counts[countKey{a.Name, l.Name}] = count{l.Device, l.RxBytes, l.TxBytes}
			}
		}
	}
	means := s.means
	s.means = map[seriesKey]mean{}
	if err := s.store.saveMinute(minute, means, counts); err != nil {
		return err
	}
	for _, a := range s.agents {
		s.tally(a)
		s.tellAgent(a)
	}
	return nil
}

// tally adds up an agent's traffic in the current billing month. It needs s.mu.
func (s *Server) tally(a *Agent) {
	d, ok := a.Modules["links"].Data.(*wire.Links)
	if !ok {
		return
	}
	now := s.now()
	days, err := s.store.Usage(a.Name, now.AddDate(0, 0, -31).Format(time.DateOnly))
	if err != nil {
		log.Printf("usage of %s: %v", a.Name, err)
		return
	}
	a.Usage = map[string]int64{}
	for _, l := range d.Links {
		from := cycleStart(now, l.CycleDay)
		a.Usage[l.Name] = 0
		for _, day := range days {
			if day.Link == l.Name && day.Day >= from {
				a.Usage[l.Name] += day.Rx + day.Tx
			}
		}
	}
}

// Alert is something wrong, now or in the past.
type Alert struct {
	ID       int64  `json:"id"`
	Key      string `json:"key"`
	Agent    string `json:"agent"`
	Severity string `json:"severity"` // warning, critical
	Text     string `json:"text"`
	Opened   int64  `json:"opened"`
	Closed   int64  `json:"closed"`
	Muted    bool   `json:"muted"`
}

type condition struct {
	key, agent, severity, text string
	hold                       time.Duration // how long it has to last, and to be gone, to count
}

// source is the module that alerts of a kind (the part of the key before a colon) are read from. While it can't be
// read, they stay as they are: not knowing is not the same as being over.
var source = map[string]string{
	"internet": "links", "link": "links", "degraded": "links", "cap": "links", "mem": "system", "disk": "system",
	"temp": "sensors", "ups": "ups", "adblock": "adblock",
}

// known reports whether an open alert of a may be judged now.
func (a *Agent) known(key string) bool {
	kind, name, _ := strings.Cut(strings.TrimPrefix(key, a.Name+"/"), ":")
	if kind == "offline" {
		return true
	}
	if !a.Online {
		return false
	}
	if kind == "module" {
		m, has := a.Modules[name]
		return !has || m.At >= a.Seen
	}
	if d, ok := get[wire.UPS](a, "ups"); kind == "ups" && ok && d.Status == "unknown" {
		return false
	}
	_, has := a.Modules[source[kind]]
	return !has || a.fresh(source[kind])
}

// conditions lists what is wrong with an agent now.
func conditions(a *Agent, now time.Time) (list []condition) {
	add := func(key, severity string, hold time.Duration, format string, args ...any) {
		list = append(list, condition{a.Name + "/" + key, a.Name, severity, fmt.Sprintf(format, args...), hold})
	}
	if !a.Online {
		_, sleeps := a.command(wire.Suspend)
		switch {
		case a.Reason == wire.ByeReboot:
			add("offline", "critical", 10*time.Minute, "%s has not come back from its restart", a.Name)
		case sleeps: // a PC: anyone may close its lid, turn it off or pull its plug
		case a.Reason == "lost":
			add("offline", "critical", 2*time.Minute, "%s is not answering", a.Name)
		case a.Reason == wire.ByeStop: // an update takes a moment, but then something has to watch again
			add("offline", "critical", 10*time.Minute, "The agent on %s is stopped", a.Name)
		}
		return list
	}
	if now.Sub(a.twice) < 5*time.Minute {
		add("twice", "warning", 0, "Two machines use the token of %s: give one its own", a.Name)
	}
	for name, m := range a.Modules {
		if m.Error != "" && m.At >= a.Seen {
			add("module:"+name, "warning", 5*time.Minute, "%s can't read %s: %s", a.Name, name, m.Error)
		}
	}
	if d, ok := get[wire.Links](a, "links"); ok {
		if d.Active == "" && len(d.Links) > 0 {
			add("internet", "critical", time.Minute, "No internet link is online")
		}
		for _, l := range d.Links {
			switch {
			case l.Status != "online":
				add("link:"+l.Name, "warning", 2*time.Minute, "%s is down", l.Name)
			case l.Degraded:
				why := ""
				if l.LossPct != nil {
					why = fmt.Sprintf(": %.0f%% loss", *l.LossPct)
				}
				if l.LatencyMS != nil {
					why = cmp.Or(why, ":") + fmt.Sprintf(" %.0f ms", *l.LatencyMS)
				}
				add("degraded:"+l.Name, "warning", 5*time.Minute, "%s is up but bad%s", l.Name, why)
			}
			if used := float64(a.Usage[l.Name]) / float64(l.CapBytes) * 100; l.CapBytes > 0 && used >= 80 { // 80 and 95 also in LinkRow.svelte
				severity := "warning"
				if used >= 95 {
					severity = "critical"
				}
				add("cap:"+l.Name, severity, 0, "%s has used %.0f%% of its monthly data", l.Name, math.Floor(used))
			}
		}
	}
	if d, ok := get[wire.System](a, "system"); ok {
		if d.MemPct != nil && *d.MemPct >= 90 { // 90 also in MachineRow.svelte
			add("mem", "warning", 5*time.Minute, "%s has little memory left", a.Name)
		}
		for _, disk := range d.Disks {
			if disk.UsedPct >= 90 {
				add("disk:"+disk.Mount, "warning", 5*time.Minute, "%s: %s is nearly full", a.Name, disk.Mount)
			}
		}
	}
	if d, ok := get[wire.Sensors](a, "sensors"); ok {
		for chip, c := range hottest(d) {
			if c >= 90 {
				add("temp:"+chip, "warning", 2*time.Minute, "%s: %s is very hot", a.Name, chip)
			}
		}
	}
	if d, ok := get[wire.UPS](a, "ups"); ok {
		switch d.Status {
		case "battery":
			add("ups", "warning", 5*time.Second, "%s runs on battery", a.Name)
		case "low":
			add("ups", "critical", 0, "%s: the battery is nearly empty", a.Name)
		}
	}
	if d, ok := get[wire.Adblock](a, "adblock"); ok && d.Domains == 0 {
		add("adblock", "warning", 10*time.Minute, "Ad blocking has no list loaded (%s)", d.Status)
	}
	return list
}

const alertCols = "SELECT id, key, agent, severity, text, opened, closed, key IN (SELECT key FROM mutes) FROM alerts "

// Alerts lists open alerts, then the latest closed ones.
func (s *Store) Alerts(limit int) ([]Alert, error) {
	return s.alerts("ORDER BY closed > 0, max(opened, closed) DESC LIMIT ?", limit)
}

func (s *Store) alerts(where string, args ...any) ([]Alert, error) {
	return rows(s, func(r rowScanner) (a Alert, err error) {
		return a, r.Scan(&a.ID, &a.Key, &a.Agent, &a.Severity, &a.Text, &a.Opened, &a.Closed, &a.Muted)
	}, alertCols+where, args...)
}

// judge opens and closes alerts.
func (s *Server) judge() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	open, err := s.store.alerts("WHERE closed = 0")
	if err != nil {
		return err
	}
	wrong, many := map[string]condition{}, map[string]int{}
	for _, a := range s.agents {
		for _, c := range conditions(a, now) {
			wrong[c.key] = c
		}
	}
	for _, t := range s.targets {
		if t.failing.why != "" {
			key := "wardend/" + t.column
			wrong[key] = condition{key, "", "critical", "Alerts don't get through by " + t.column + ": " + wire.Clean(t.failing.why, 200), 10 * time.Minute}
		}
	}
	changed := false
	exec := func(query string, args ...any) {
		if _, e := s.store.db.Exec(query, args...); e != nil {
			err = errors.Join(err, e)
		}
		changed = true
	}
	isOpen := map[string]bool{}
	for _, o := range open {
		isOpen[o.Key] = true
		many[o.Agent]++
		c, still := wrong[o.Key]
		a := s.agents[o.Agent]
		switch {
		case still:
			delete(s.since, "gone "+o.Key)
			if c.severity != o.Severity && c.severity == "critical" { // tell again: it got worse
				exec("UPDATE alerts SET severity = ?, text = ?, ntfy = 0, webhook = 0 WHERE id = ?", c.severity, c.text, o.ID)
			} else if c.severity != o.Severity || !sameText(c.text, o.Text) {
				exec("UPDATE alerts SET severity = ?, text = ? WHERE id = ?", c.severity, c.text, o.ID)
			}
		case o.Agent != "" && (a == nil || !a.known(o.Key)): // no agent: it is about wardend itself
			delete(s.since, "gone "+o.Key)
		case s.lasted("gone "+o.Key, now, time.Minute):
			exec("UPDATE alerts SET closed = ? WHERE id = ?", now.UnixMilli(), o.ID)
			delete(s.since, "gone "+o.Key)
		}
	}
	for key, c := range wrong {
		if !isOpen[key] && s.lasted(key, now, c.hold) && many[c.agent] < mostOpen {
			many[c.agent]++
			exec("INSERT INTO alerts (key, agent, severity, text, opened) VALUES (?, ?, ?, ?, ?)", key, c.agent, c.severity, c.text, now.UnixMilli())
			delete(s.since, key)
		}
	}
	for key := range s.since {
		if _, still := wrong[key]; !still && !strings.HasPrefix(key, "gone ") {
			delete(s.since, key)
		}
	}
	if changed {
		s.tellAlerts()
	}
	return err
}

const mostOpen = 40 // alerts of one agent, so that a broken one can't bury the others

// sameText compares alerts without their numbers, which change all the time; the page shows the current ones anyway.
func sameText(a, b string) bool {
	plain := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return -1
			}
			return r
		}, s)
	}
	return plain(a) == plain(b)
}

func (s *Server) lasted(key string, now time.Time, hold time.Duration) bool {
	first, had := s.since[key]
	if !had {
		s.since[key], first = now, now
	}
	return now.Sub(first) >= hold
}

// failure is something wardend itself can't do.
type failure struct {
	why   string
	since time.Time
}

// trouble is an alert about wardend itself. What it does by the clock only fails if its database does, and then no alert
// can be stored: this one is made up each time. It needs s.mu.
func (s *Server) trouble() (a Alert, ok bool) {
	for _, f := range s.failing {
		if s.now().Sub(f.since) >= 90*time.Second && (!ok || f.since.UnixMilli() < a.Opened) {
			a, ok = Alert{Key: "wardend/database", Severity: "critical", Text: "wardend can't use its database: " + wire.Clean(f.why, 200), Opened: f.since.UnixMilli()}, true
		}
	}
	return a, ok
}

// alertsNow is what the page shows. It needs s.mu.
func (s *Server) alertsNow() ([]Alert, error) {
	list, err := s.store.Alerts(50)
	if a, ok := s.trouble(); ok {
		list = append([]Alert{a}, list...)
	}
	return list, err
}

func (s *Server) tellAlerts() {
	list, err := s.alertsNow()
	if err != nil {
		log.Printf("alerts: %v", err)
		return
	}
	s.tell("alerts", list)
}

// Run does everything that happens by the clock, until ctx ends.
func (s *Server) Run(ctx context.Context) {
	try := func(what string, err error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		was, had := s.failing[what]
		if err == nil {
			delete(s.failing, what)
			return
		}
		if ctx.Err() != nil {
			return
		}
		if was.why != err.Error() {
			log.Printf("%s: %v", what, err)
		}
		if !had {
			was.since = s.now()
		}
		s.failing[what] = failure{err.Error(), was.since}
	}
	pushed := make(chan bool, 1) // a slow notification must not hold up the rest
	pushing, troubled := false, false
	minute, tidied := s.now().Truncate(time.Minute), time.Time{}
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			try("saving", s.closeMinute(minute))
			return
		case <-pushed:
			pushing = false
			continue
		case <-tick.C:
		}
		now := s.now()
		try("agents", s.syncAgents())
		if m := now.Truncate(time.Minute); m != minute {
			try("measurements", s.closeMinute(minute))
			minute = m
			if h := now.Truncate(time.Hour); h != tidied { // no oftener if it fails: it is a lot of work
				err := s.store.tidy(now)
				try("tidying", err)
				if err == nil {
					tidied = h
				}
			}
		}
		s.mu.Lock()
		s.measure()
		s.mu.Unlock()
		try("commands", s.giveUp())
		try("alerts", s.judge())
		try("schedules", s.runJobs(ctx))
		s.mu.Lock()
		if _, now := s.trouble(); now != troubled {
			troubled = now
			s.tellAlerts()
		}
		s.mu.Unlock()
		if !pushing {
			pushing = true
			go func() { s.notify(ctx); pushed <- true }()
		}
	}
}

func sortedAgents(m map[string]*Agent) []*Agent {
	out := []*Agent{}
	for _, a := range m {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b *Agent) int { return cmp.Compare(a.Name, b.Name) })
	return out
}
