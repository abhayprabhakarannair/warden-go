package server

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

// What the server itself reads from agents' states; everything else only passes through to the page.
type (
	linksData struct {
		Active string `json:"active"`
		Links  []struct {
			Name     string   `json:"name"`
			Status   string   `json:"status"`
			Degraded bool     `json:"degraded"`
			Loss     *float64 `json:"loss_pct"`
			Latency  *float64 `json:"latency_ms"`
			Rx       *float64 `json:"rx_bps"`
			Tx       *float64 `json:"tx_bps"`
			RxBytes  uint64   `json:"rx_bytes"`
			TxBytes  uint64   `json:"tx_bytes"`
			Cap      int64    `json:"cap_bytes"`
			CycleDay int      `json:"cycle_day"`
		} `json:"links"`
	}
	systemData struct {
		Load  []float64 `json:"load"`
		Mem   *float64  `json:"mem_pct"`
		Disks []struct {
			Mount string  `json:"mount"`
			Used  float64 `json:"used_pct"`
		} `json:"disks"`
	}
	sensorsData struct {
		Temps []struct {
			Chip string  `json:"chip"`
			C    float64 `json:"c"`
		} `json:"temps"`
	}
	upsData struct {
		Status string   `json:"status"`
		Charge *float64 `json:"charge_pct"`
		Load   *float64 `json:"load_pct"`
	}
	adblockData struct {
		Status  string `json:"status"`
		Domains int    `json:"domains"`
	}
	wakeData struct {
		Machines []struct {
			Name string `json:"name"`
		} `json:"machines"`
	}
	devicesData struct {
		Devices []struct{} `json:"devices"`
	}
)

// get decodes a module's state; ok is false if the agent has none or it is old because the module fails.
func get[T any](a *Agent, module string) (v T, ok bool) {
	m, has := a.Modules[module]
	if !has || m.Error != "" || len(m.Data) == 0 {
		return v, false
	}
	return v, json.Unmarshal(m.Data, &v) == nil
}

// links is get for the links module, whose state is good even when its helper fails.
func links(a *Agent) (v linksData, ok bool) {
	m, has := a.Modules["links"]
	return v, has && len(m.Data) > 0 && json.Unmarshal(m.Data, &v) == nil
}

func hottest(d sensorsData) map[string]float64 {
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
		if d, ok := get[systemData](a, "system"); ok {
			maybe("mem", d.Mem)
			if len(d.Load) > 0 {
				add("load", d.Load[0])
			}
			for _, disk := range d.Disks {
				add("disk:"+disk.Mount, disk.Used)
			}
		}
		if d, ok := links(a); ok {
			for _, l := range d.Links {
				flag("up:"+l.Name, l.Status == "online")
				maybe("loss:"+l.Name, l.Loss)
				maybe("latency:"+l.Name, l.Latency)
				maybe("rx:"+l.Name, l.Rx)
				maybe("tx:"+l.Name, l.Tx)
			}
		}
		if d, ok := get[devicesData](a, "devices"); ok {
			add("devices", float64(len(d.Devices)))
		}
		if d, ok := get[sensorsData](a, "sensors"); ok {
			for chip, c := range hottest(d) {
				add("temp:"+chip, c)
			}
		}
		if d, ok := get[upsData](a, "ups"); ok {
			maybe("ups_charge", d.Charge)
			maybe("ups_load", d.Load)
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
		d, ok := links(a)
		if !ok || !a.Online {
			continue
		}
		for _, l := range d.Links {
			if l.RxBytes+l.TxBytes > 0 { // a link whose counters can't be read says 0, not that it was reset
				counts[countKey{a.Name, l.Name}] = count{l.RxBytes, l.TxBytes}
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
	}
	return nil
}

// tally adds up an agent's traffic in the current billing month. It needs s.mu.
func (s *Server) tally(a *Agent) {
	d, ok := links(a)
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

// conditions lists what is wrong with an agent now. Nothing is said about the readings of an offline agent: known is
// then false, and its open alerts stay as they are.
func conditions(a *Agent, wakeable bool) (list []condition, known bool) {
	add := func(key, severity string, hold time.Duration, format string, args ...any) {
		list = append(list, condition{a.Name + "/" + key, a.Name, severity, fmt.Sprintf(format, args...), hold})
	}
	if !a.Online {
		// A machine that said goodbye, or a PC someone can wake, is off, not broken.
		if a.Reason == "lost" && !wakeable {
			add("offline", "critical", 2*time.Minute, "%s is not answering", a.Name)
		}
		return list, false
	}
	for name, m := range a.Modules {
		if m.Error != "" {
			add("module:"+name, "warning", 5*time.Minute, "%s can't read %s: %s", a.Name, name, m.Error)
		}
	}
	if d, ok := links(a); ok {
		if d.Active == "" && len(d.Links) > 0 {
			add("internet", "critical", time.Minute, "No internet link is online")
		}
		for _, l := range d.Links {
			switch {
			case l.Status != "online":
				add("link:"+l.Name, "warning", 2*time.Minute, "%s is down", l.Name)
			case l.Degraded:
				why := ""
				if l.Loss != nil {
					why = fmt.Sprintf(": %.0f%% loss", *l.Loss)
				}
				if l.Latency != nil {
					why = cmp.Or(why, ":") + fmt.Sprintf(" %.0f ms", *l.Latency)
				}
				add("degraded:"+l.Name, "warning", 2*time.Minute, "%s is up but bad%s", l.Name, why)
			}
			if used := a.Usage[l.Name]; l.Cap > 0 && used*100 >= l.Cap*80 {
				severity := "warning"
				if used*100 >= l.Cap*95 {
					severity = "critical"
				}
				add("cap:"+l.Name, severity, 0, "%s has used %d%% of its monthly data", l.Name, used*100/l.Cap)
			}
		}
	}
	if d, ok := get[systemData](a, "system"); ok {
		if d.Mem != nil && *d.Mem >= 90 {
			add("mem", "warning", 5*time.Minute, "%s has little memory left", a.Name)
		}
		for _, disk := range d.Disks {
			if disk.Used >= 90 {
				add("disk:"+disk.Mount, "warning", 5*time.Minute, "%s: %s is nearly full", a.Name, disk.Mount)
			}
		}
	}
	if d, ok := get[sensorsData](a, "sensors"); ok {
		for chip, c := range hottest(d) {
			if c >= 90 {
				add("temp:"+chip, "warning", 2*time.Minute, "%s: %s is very hot", a.Name, chip)
			}
		}
	}
	if d, ok := get[upsData](a, "ups"); ok {
		switch d.Status {
		case "battery":
			add("ups", "warning", 5*time.Second, "%s runs on battery", a.Name)
		case "low":
			add("ups", "critical", 0, "%s: the battery is nearly empty", a.Name)
		}
	}
	if d, ok := get[adblockData](a, "adblock"); ok && d.Domains == 0 {
		add("adblock", "warning", 10*time.Minute, "Ad blocking has no list loaded (%s)", d.Status)
	}
	return list, true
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
	wakeable := map[string]bool{}
	for _, a := range s.agents {
		if d, ok := get[wakeData](a, "wake"); ok {
			for _, m := range d.Machines {
				wakeable[m.Name] = true
			}
		}
	}
	wrong, known := map[string]condition{}, map[string]bool{}
	for _, a := range s.agents {
		list, k := conditions(a, wakeable[a.Name])
		known[a.Name] = k
		for _, c := range list {
			wrong[c.key] = c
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
		c, still := wrong[o.Key]
		switch {
		case still:
			delete(s.since, "gone "+o.Key)
			if c.severity != o.Severity && c.severity == "critical" { // tell again: it got worse
				exec("UPDATE alerts SET severity = ?, text = ?, told = 0 WHERE id = ?", c.severity, c.text, o.ID)
			} else if c.severity != o.Severity || c.text != o.Text {
				exec("UPDATE alerts SET severity = ?, text = ? WHERE id = ?", c.severity, c.text, o.ID)
			}
		case !known[o.Agent] && o.Key != o.Agent+"/offline":
			delete(s.since, "gone "+o.Key)
		case s.lasted("gone "+o.Key, now, time.Minute):
			exec("UPDATE alerts SET closed = ? WHERE id = ?", now.UnixMilli(), o.ID)
			delete(s.since, "gone "+o.Key)
		}
	}
	for key, c := range wrong {
		if !isOpen[key] && s.lasted(key, now, c.hold) {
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

func (s *Server) lasted(key string, now time.Time, hold time.Duration) bool {
	first, had := s.since[key]
	if !had {
		s.since[key], first = now, now
	}
	return now.Sub(first) >= hold
}

func (s *Server) tellAlerts() {
	list, err := s.store.Alerts(50)
	if err != nil {
		log.Printf("alerts: %v", err)
		return
	}
	s.tell("alerts", list)
}

// notify sends out what nobody was told yet: told is 1 once the alert was sent and 2 once its end was. What fails is
// tried again next time.
func (s *Server) notify(ctx context.Context) error {
	if s.conf.Ntfy == "" && s.conf.Webhook == "" {
		return nil
	}
	list, err := s.store.alerts("WHERE told = 0 OR told = 1 AND closed > 0 ORDER BY id")
	if err != nil {
		return err
	}
	for _, a := range list {
		told := 1
		if a.Closed > 0 {
			told = 2
		}
		if !a.Muted {
			if err := s.push(ctx, a); err != nil {
				return err
			}
		}
		if _, err := s.store.db.Exec("UPDATE alerts SET told = ? WHERE id = ? AND severity = ?", told, a.ID, a.Severity); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) push(ctx context.Context, a Alert) error {
	var errs error
	if s.conf.Ntfy != "" {
		title, tag, priority := a.Text, "warning", "default"
		if a.Closed > 0 {
			title, tag = "Over: "+a.Text, "white_check_mark"
		} else if a.Severity == "critical" {
			tag, priority = "rotating_light", "high"
		}
		body := "since " + time.UnixMilli(a.Opened).Format("Mon 15:04")
		if a.Closed > 0 {
			body = "lasted " + time.Duration((a.Closed-a.Opened)*int64(time.Millisecond)).Round(time.Second).String()
		}
		h := http.Header{"Title": {title}, "Tags": {tag}, "Priority": {priority}}
		if s.conf.NtfyTok != "" {
			h.Set("Authorization", "Bearer "+s.conf.NtfyTok)
		}
		errs = post(ctx, s.conf.Ntfy, h, []byte(body))
	}
	if s.conf.Webhook != "" {
		b, _ := json.Marshal(a)
		errs = errors.Join(errs, post(ctx, s.conf.Webhook, http.Header{"Content-Type": {"application/json"}}, b))
	}
	return errs
}

func post(ctx context.Context, url string, h http.Header, body []byte) error {
	ctx, done := context.WithTimeout(ctx, 15*time.Second)
	defer done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return errors.New("notification: bad address")
	}
	req.Header = h
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// The address can hold a secret (a webhook's usually does), and the plain error quotes it.
		return fmt.Errorf("notification: %w", errors.Unwrap(err))
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode >= 300 {
		return fmt.Errorf("notification: HTTP %d", resp.StatusCode)
	}
	return nil
}

// Run does everything that happens by the clock, until ctx ends.
func (s *Server) Run(ctx context.Context) {
	var lastErr = map[string]string{}
	try := func(what string, err error) {
		if err == nil {
			delete(lastErr, what)
		} else if lastErr[what] != err.Error() && ctx.Err() == nil {
			lastErr[what] = err.Error()
			log.Printf("%s: %v", what, err)
		}
	}
	pushed := make(chan error, 1) // a slow notification must not hold up the rest
	pushing := false
	try("tidying", s.store.tidy(s.now()))
	minute, hour := s.now().Truncate(time.Minute), s.now().Truncate(time.Hour)
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			try("saving", s.closeMinute(minute))
			return
		case err := <-pushed:
			pushing = false
			try("notifying", err)
			continue
		case <-tick.C:
		}
		now := s.now()
		try("agents", s.syncAgents())
		if m := now.Truncate(time.Minute); m != minute {
			try("measurements", s.closeMinute(minute))
			minute = m
		}
		s.mu.Lock()
		s.measure()
		s.mu.Unlock()
		try("commands", s.giveUp())
		try("alerts", s.judge())
		try("schedules", s.runJobs(ctx))
		if !pushing {
			pushing = true
			go func() { pushed <- s.notify(ctx) }()
		}
		if h := now.Truncate(time.Hour); h != hour {
			try("tidying", s.store.tidy(now))
			hour = h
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
