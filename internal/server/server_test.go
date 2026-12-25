package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

type rig struct {
	*Server
	t    *testing.T
	time time.Time
	h    http.Handler

	srv   *httptest.Server // with connect
	token string
}

func newRig(t *testing.T, conf Config) *rig {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.AddAgent("router"); err != nil {
		t.Fatal(err)
	}
	s, err := New(store, conf)
	if err != nil {
		t.Fatal(err)
	}
	r := &rig{Server: s, t: t, time: time.Now()}
	s.now = func() time.Time { return r.time }
	r.h = s.Handler(fstest.MapFS{"index.html": {Data: []byte("page")}})
	return r
}

// put pretends the agent is connected and reported this.
func (r *rig) put(module, data string) *Agent {
	a := r.agents["router"]
	a.Online, a.Reason = true, ""
	v, err := wire.DecodeState(module, json.RawMessage(data))
	if err != nil {
		r.t.Fatal(err)
	}
	a.Modules[module] = Module{Data: v, At: r.time.UnixMilli()}
	return a
}

func (r *rig) wait(d time.Duration) {
	r.t.Helper()
	for end := r.time.Add(d); r.time.Before(end); r.time = r.time.Add(5 * time.Second) {
		if err := r.judge(); err != nil {
			r.t.Fatal(err)
		}
	}
}

func (r *rig) open() string {
	r.t.Helper()
	list, err := r.store.alerts("WHERE closed = 0 ORDER BY key")
	if err != nil {
		r.t.Fatal(err)
	}
	var keys []string
	for _, a := range list {
		keys = append(keys, strings.TrimPrefix(a.Key, "router/")+"="+a.Severity)
	}
	return strings.Join(keys, " ")
}

func (r *rig) expect(open string) {
	r.t.Helper()
	if got := r.open(); got != open {
		r.t.Fatalf("open alerts %q, want %q", got, open)
	}
}

func TestAlerts(t *testing.T) {
	var got []string
	urgent := map[string]string{}
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Title"))
		urgent[r.Header.Get("Title")] = r.Header.Get("Priority")
		if r.Header.Get("Authorization") != "Bearer tk" {
			t.Error("ntfy didn't get its token")
		}
	}))
	defer hook.Close()
	r := newRig(t, Config{Ntfy: hook.URL, NtfyTok: "tk"})
	links := func(one, two string) {
		active := ""
		if one == "online" {
			active = "one"
		} else if two == "online" {
			active = "two"
		}
		r.put("links", `{"active":"`+active+`","links":[{"name":"one","status":"`+one+`"},{"name":"two","status":"`+two+`"}]}`)
	}
	links("online", "online")
	r.wait(5 * time.Minute)
	r.expect("")

	links("offline", "online")
	r.wait(time.Minute)
	links("online", "online") // a blip
	r.wait(time.Minute)
	links("offline", "online")
	r.wait(90 * time.Second)
	r.expect("")
	r.wait(time.Minute)
	r.expect("link:one=warning")

	links("offline", "offline")
	r.wait(3 * time.Minute)
	r.expect("internet=critical link:one=warning link:two=warning")

	// Its agent is gone: what was wrong isn't known to be over.
	a := r.agents["router"]
	a.Online, a.Reason = false, "lost"
	r.wait(10 * time.Minute)
	r.expect("internet=critical link:one=warning link:two=warning offline=critical")

	links("online", "online")
	r.wait(2 * time.Minute)
	r.expect("")

	a.Online, a.Reason = false, "shutdown" // on purpose
	r.wait(10 * time.Minute)
	r.expect("")

	for range 2 { // the second time has nothing left to tell
		r.notify(t.Context())
	}
	if len(got) != 4 || !strings.HasPrefix(got[0], "Over: one is down") {
		t.Fatalf("told %q", got)
	}
	r.put("links", `{"active":"","links":[{"name":"one","status":"offline"}]}`)
	r.wait(3 * time.Minute)
	r.notify(t.Context())
	if urgent["No internet link is online"] != "high" || urgent["one is down"] != "default" {
		t.Fatal(urgent)
	}
}

func TestSilence(t *testing.T) {
	sleeps := []wire.CmdSpec{{Name: "suspend"}}
	for _, c := range []struct {
		name, reason string
		commands     []wire.CmdSpec
		after        time.Duration
		want         string
	}{
		{"cut off", "lost", nil, 3 * time.Minute, "offline=critical"},
		{"a PC someone turned off", "lost", sleeps, time.Hour, ""},
		{"turned off on purpose", "shutdown", nil, time.Hour, ""},
		{"restarting", "reboot", nil, 5 * time.Minute, ""},
		{"hung while restarting", "reboot", sleeps, 15 * time.Minute, "offline=critical"},
		{"being updated", "stop", nil, 5 * time.Minute, ""},
		{"stopped and forgotten", "stop", nil, 15 * time.Minute, "offline=critical"},
		{"a PC shutting down", "stop", sleeps, time.Hour, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, Config{})
			// What another agent says about it doesn't matter.
			r.store.AddAgent("pc")
			r.syncAgents()
			r.agents["pc"].Modules["wake"] = Module{Data: &wire.Wake{Machines: []wire.Machine{{Name: "router"}}}}
			a := r.agents["router"]
			a.Reason, a.Commands = c.reason, c.commands
			r.wait(c.after)
			r.expect(c.want)
		})
	}
}

func TestUnreadableIsNotOver(t *testing.T) {
	r := newRig(t, Config{})
	a := r.put("ups", `{"status":"battery"}`)
	r.wait(time.Minute)
	r.expect("ups=warning")
	m := a.Modules["ups"]
	m.Error = "upsd: DATA-STALE"
	a.Modules["ups"] = m
	r.wait(10 * time.Minute)
	r.expect("module:ups=warning ups=warning")
	r.put("ups", `{"status":"mains"}`)
	r.wait(2 * time.Minute)
	r.expect("")

	// The agent reconnects: what it said before doesn't count until it says it again.
	r.put("ups", `{"status":"battery"}`)
	r.wait(time.Minute)
	r.time = r.time.Add(time.Second)
	a.Seen = r.time.UnixMilli()
	r.wait(5 * time.Minute)
	r.expect("ups=warning")
}

func TestAlertGetsWorse(t *testing.T) {
	var told int
	hook := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { told++ }))
	defer hook.Close()
	r := newRig(t, Config{Webhook: hook.URL})
	r.put("ups", `{"status":"battery"}`)
	r.wait(time.Minute)
	r.notify(t.Context())
	r.expect("ups=warning")
	r.put("ups", `{"status":"low"}`)
	r.wait(5 * time.Second)
	r.notify(t.Context())
	r.expect("ups=critical")
	if told != 2 {
		t.Fatalf("told %d times", told)
	}
	r.put("ups", `{"status":"mains"}`)
	r.wait(2 * time.Minute)
	r.mute("router/ups", "me", true)
	r.notify(t.Context())
	if told != 2 {
		t.Fatal("told about a muted alert")
	}
}

func TestNotifications(t *testing.T) {
	var ntfy, webhook []string
	ntfyCode, hookCode := 200, 200
	a := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(ntfyCode)
		if ntfyCode == 200 {
			ntfy = append(ntfy, r.Header.Get("Title"))
		}
	}))
	defer a.Close()
	b := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(hookCode)
		var in Alert
		json.NewDecoder(r.Body).Decode(&in)
		if hookCode == 200 {
			webhook = append(webhook, in.Text)
		}
	}))
	defer b.Close()
	r := newRig(t, Config{Ntfy: a.URL, Webhook: b.URL})
	rounds := func(n int) {
		for range n {
			r.notify(t.Context())
			r.time = r.time.Add(5 * time.Second)
		}
	}
	expect := func(n, w int) {
		t.Helper()
		if len(ntfy) != n || len(webhook) != w {
			t.Fatalf("ntfy %q, webhook %q", ntfy, webhook)
		}
	}

	// One that is down doesn't make the other repeat itself, and gets everything later.
	hookCode = 500
	r.put("ups", `{"status":"low"}`)
	r.wait(5 * time.Second)
	rounds(20)
	expect(1, 0)
	hookCode = 200
	rounds(60)
	expect(1, 1)

	// An alert that can't be delivered doesn't hold up the rest.
	r.put("ups", `{"status":"mains"}`)
	r.wait(2 * time.Minute)
	ntfyCode = 400
	rounds(1)
	ntfyCode = 200
	m := r.put("links", `{"active":"","links":[{"name":"one","status":"offline"}]}`)
	m.Modules["devices"] = Module{Error: "ip: a\nb", At: r.time.UnixMilli()}
	r.wait(10 * time.Minute)
	rounds(1)
	expect(4, 5)
	for _, text := range ntfy {
		if strings.ContainsAny(text, "\r\n") {
			t.Fatalf("%q", text)
		}
	}

	// Set up later, it isn't told about the past.
	r.store.db.Exec("UPDATE alerts SET webhook = 0, closed = ? WHERE closed > 0", r.time.Add(-48*time.Hour).UnixMilli())
	webhook = nil
	rounds(1)
	if len(webhook) != 0 {
		t.Fatalf("%q", webhook)
	}
}

func TestOneAgentCantFloodThePhone(t *testing.T) {
	var got []string
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = append(got, r.Header.Get("Title")) }))
	defer hook.Close()
	r := newRig(t, Config{Ntfy: hook.URL})
	r.time = r.time.Truncate(time.Hour)
	r.store.AddAgent("pc")
	r.syncAgents()
	flap := func(rounds int) {
		for i := range rounds {
			r.put("ups", `{"status":"`+[]string{"battery", "low"}[i%2]+`"}`)
			r.wait(10 * time.Second)
			r.notify(t.Context())
		}
	}
	flap(200)
	if n := len(got); n < 20 || n > 25 || !slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "Too many alerts about router") }) {
		t.Fatalf("%d messages: %q", n, got)
	}
	r.agents["pc"].Reason = "lost" // another one is still heard
	r.wait(3 * time.Minute)
	r.notify(t.Context())
	if last := got[len(got)-1]; last != "pc is not answering" {
		t.Fatal(last)
	}
	r.wait(3 * time.Hour)
	got = nil
	flap(200)
	if !slices.ContainsFunc(got, func(s string) bool { return strings.HasPrefix(s, "Too many alerts about router") }) {
		t.Fatalf("nobody is told that alerts are held back again: %q", got)
	}
	target := &target{}
	sent := 0
	for i := range 24 * 60 {
		if l := target.allowance("pc", r.time.Add(time.Duration(i)*time.Minute)); l.left >= 1 {
			l.left--
			sent++
		}
	}
	if sent > 125 {
		t.Fatalf("%d messages in a day", sent)
	}
}

// A line that flaps for an hour must not hide that the router is gone.
func TestCriticalAlertsGetThrough(t *testing.T) {
	var got []string
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = append(got, r.Header.Get("Title")) }))
	defer hook.Close()
	r := newRig(t, Config{Ntfy: hook.URL})
	step := func(d time.Duration) {
		for end := r.time.Add(d); r.time.Before(end); {
			r.wait(5 * time.Second)
			r.notify(t.Context())
		}
	}
	spare := func(status string) {
		r.put("links", `{"active":"one","links":[{"name":"one","status":"online"},{"name":"two","status":"`+status+`"}]}`)
	}
	for range 30 {
		spare("offline")
		step(130 * time.Second)
		spare("online")
		step(70 * time.Second)
	}
	a := r.agents["router"]
	a.Online, a.Reason = false, "lost"
	step(3 * time.Minute)
	if last := got[len(got)-1]; last != "router is not answering" {
		t.Fatalf("%q", got)
	}
	n := len(got)
	a.Online, a.Reason = true, ""
	spare("offline") // held back, but it lasts
	step(3 * time.Hour)
	if !slices.Contains(got[n:], "two is down") {
		t.Fatalf("%q", got[n:])
	}
}

func TestUsage(t *testing.T) {
	r := newRig(t, Config{})
	r.time = time.Date(2030, 3, 20, 12, 0, 0, 0, time.UTC)
	minute := func(rx, tx string) int64 {
		t.Helper()
		a := r.put("links", `{"links":[{"name":"one","status":"online","rx_bytes":`+rx+`,"tx_bytes":`+tx+`,"cycle_day":21,"cap_bytes":1000}]}`)
		if err := r.closeMinute(r.time); err != nil {
			t.Fatal(err)
		}
		r.time = r.time.Add(time.Minute)
		return a.Usage["one"]
	}
	for i, step := range []struct {
		rx, tx string
		want   int64
	}{
		{"5000", "5000", 0}, // before we looked: not ours to count
		{"5300", "5100", 400},
		{"5300", "5100", 400},
		{"100", "50", 550}, // the router restarted
		{"0", "0", 550},    // couldn't be read
		{"200", "50", 650},
	} {
		if got := minute(step.rx, step.tx); got != step.want {
			t.Fatalf("step %d: %d, want %d", i, got, step.want)
		}
	}
	r.put("links", "{}") // the link moves to another port, whose counter has long been running
	port := r.agents["router"]
	swap := func(dev string, rx uint64) int64 {
		port.Modules["links"] = Module{At: r.time.UnixMilli(), Data: &wire.Links{Links: []wire.Link{{Name: "one", Status: "online", Device: dev, RxBytes: rx, CycleDay: 21}}}}
		r.closeMinute(r.time)
		return port.Usage["one"]
	}
	if got := swap("eth9", 9e12); got != 650 {
		t.Fatalf("booked another port's past: %d", got)
	}
	swap("", 200)
	r.time = time.Date(2030, 3, 21, 0, 1, 0, 0, time.UTC)
	if got := minute("1150", "50"); got != 1000 {
		t.Fatalf("new billing month: %d", got)
	}
	r.wait(time.Minute)
	r.expect("cap:one=critical")
}

func TestCycleStart(t *testing.T) {
	for _, c := range []struct {
		now  string
		day  int
		want string
	}{{"2030-03-20", 21, "2030-02-21"}, {"2030-03-21", 21, "2030-03-21"}, {"2030-01-05", 21, "2029-12-21"}, {"2030-01-05", 0, "2030-01-01"}} {
		now, _ := time.Parse(time.DateOnly, c.now)
		if got := cycleStart(now, c.day); got != c.want {
			t.Errorf("%s day %d: %s, want %s", c.now, c.day, got, c.want)
		}
	}
}

func TestSeries(t *testing.T) {
	r := newRig(t, Config{})
	start := time.Now().Truncate(time.Hour).Add(-3 * time.Hour)
	for i := range 120 {
		m := map[seriesKey]mean{{"router", "load"}: {float64(i%2) * 2, 2}} // 0, 1, 0, 1 …
		if err := r.store.saveMinute(start.Add(time.Duration(i)*time.Minute), m, nil); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.store.tidy(time.Now()); err != nil {
		t.Fatal(err)
	}
	list, step, err := r.store.Series("router", "load", start, start.Add(2*time.Hour), 12)
	if err != nil || step != 600_000 || len(list) != 12 || list[0][1] != 0.5 {
		t.Fatal(list, step, err)
	}
	list, step, err = r.store.Series("router", "load", start.Add(-30*24*time.Hour), time.Now(), 2000)
	if err != nil || step != 3_600_000 || len(list) != 2 || list[1][1] != 0.5 {
		t.Fatal(list, step, err)
	}
}

func TestCron(t *testing.T) {
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip(err)
	}
	berlin, _ := time.LoadLocation("Europe/Berlin")
	at := func(s string, l *time.Location) time.Time {
		v, _ := time.ParseInLocation("2006-01-02 15:04", s, l)
		return v
	}
	for _, c := range []struct {
		expr string
		from time.Time
		want time.Time
	}{
		{"30 22 * * *", at("2030-01-01 22:30", kolkata), at("2030-01-02 22:30", kolkata)},
		{"30 22 * * 1-5", at("2030-01-04 23:00", kolkata), at("2030-01-07 22:30", kolkata)}, // Friday night to Monday
		{"0 9 * * 7", at("2030-01-01 00:00", kolkata), at("2030-01-06 09:00", kolkata)},
		{"*/15 8-10 * * *", at("2030-01-01 08:16", kolkata), at("2030-01-01 08:30", kolkata)},
		{"0 0 31 * *", at("2030-02-01 00:00", kolkata), at("2030-03-31 00:00", kolkata)},
		{"0 0 13 * 5", at("2030-01-01 00:00", kolkata), at("2030-01-04 00:00", kolkata)}, // either day field
		{"30 2 * * *", at("2030-03-30 12:00", berlin), at("2030-04-01 02:30", berlin)},   // 02:30 doesn't exist on the 31st
		{"30 2 * * *", at("2030-10-26 12:00", berlin), at("2030-10-27 01:30", berlin).Add(time.Hour)},
		{"30 2 * * *", at("2030-10-27 01:30", berlin).Add(time.Hour), at("2030-10-28 02:30", berlin)}, // 02:30 comes twice on the 27th
		{"30 * * * *", at("2030-10-27 01:30", berlin).Add(time.Hour), at("2030-10-27 01:30", berlin).Add(2 * time.Hour)},
		{"0 0 29 2 *", at("2030-01-01 00:00", kolkata), at("2032-02-29 00:00", kolkata)},
	} {
		got, err := nextRun(c.expr, c.from)
		if err != nil || !got.Equal(c.want) {
			t.Errorf("%s from %s: %s %v, want %s", c.expr, c.from, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "* * * *", "60 * * * *", "* * 0 * *", "a * * * *", "5-1 * * * *", "*/0 * * * *", "0 0 31 2 *", "-1 * * * *"} {
		if got, err := nextRun(bad, time.Now()); err == nil {
			t.Errorf("%q: %s", bad, got)
		}
	}
}

func TestLateJobs(t *testing.T) {
	r := newRig(t, Config{})
	a := r.agents["router"]
	a.Commands = []wire.CmdSpec{{Name: "shutdown"}}
	if err := r.AddJob(Job{Agent: "router", Name: "shutdown", Next: r.time.Add(time.Minute).UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddJob(Job{Agent: "router", Name: "shutdown", Cron: "* * * * *"}); err != nil {
		t.Fatal(err)
	}
	if err := r.AddJob(Job{Agent: "router", Name: "format", Cron: "* * * * *"}); err == nil {
		t.Fatal("planned a command that doesn't exist")
	}
	r.time = r.time.Add(12 * time.Hour) // the machine was off all night and is on again
	a.Online = true
	if err := r.runJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	jobs, _ := r.store.Jobs()
	if len(jobs) != 1 || jobs[0].Next <= r.time.UnixMilli() || !strings.HasPrefix(jobs[0].Result, "skipped") {
		t.Fatalf("%+v", jobs)
	}
	if log, _ := r.store.Commands(1<<60, 10); len(log) != 0 {
		t.Fatalf("a stale shutdown was sent: %+v", log)
	}
}

// connect is an agent's side of a real connection, once it is let in.
func (r *rig) connect(name string, commands []wire.CmdSpec) *websocket.Conn {
	r.t.Helper()
	if r.srv == nil {
		r.srv = httptest.NewServer(r.h)
		r.t.Cleanup(r.srv.Close)
		var err error
		if r.token, err = r.store.AddAgent(name); err != nil {
			r.t.Fatal(err)
		}
		r.syncAgents()
	}
	c, _, err := websocket.Dial(r.t.Context(), r.srv.URL+wire.Path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + r.token}}, Subprotocols: []string{wire.Protocol}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { c.CloseNow() })
	conn := func() *websocket.Conn {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.agents[name].conn
	}
	before := conn()
	if err := wire.Send(r.t.Context(), c, wire.Message{Type: wire.Hello, Session: "s", Commands: commands}); err != nil {
		r.t.Fatal(err)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		if now := conn(); now != before && now != nil {
			return c
		}
	}
	r.t.Fatal("it was not let in")
	return nil
}

func TestAcks(t *testing.T) {
	r := newRig(t, Config{})
	c := r.connect("pi", nil)
	say := func(seq uint64) error {
		if err := wire.Send(t.Context(), c, wire.Message{Type: wire.Event, Kind: "tested", Seq: seq}); err != nil {
			t.Fatal(err)
		}
		m, err := wire.Read(t.Context(), c)
		if err == nil && (m.Type != wire.Ack || m.Seq != seq) {
			t.Fatalf("%+v", m)
		}
		return err
	}
	if err := say(1); err != nil {
		t.Fatal(err)
	}
	if list, _ := r.store.Events("pi", 1<<60, 10); list[0].Kind != "tested" {
		t.Fatalf("%+v", list)
	}
	if _, err := r.store.db.Exec("ALTER TABLE events RENAME TO gone"); err != nil {
		t.Fatal(err)
	}
	if say(2) == nil {
		t.Fatal("said it was stored when it wasn't, so the agent forgets it")
	}
}

func TestReconnectBeforeTheOldOneIsGone(t *testing.T) {
	r := newRig(t, Config{})
	old := r.connect("pi", nil)
	r.connect("pi", nil)
	if _, err := wire.Read(t.Context(), old); err == nil {
		t.Fatal("two connections")
	}
	time.Sleep(50 * time.Millisecond) // for the end of the old one to be noticed
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.agents["pi"]; !a.Online || a.conn == nil {
		t.Fatalf("its old connection took it offline: %+v", a)
	}
	if b, _ := json.Marshal(r.agents["pi"]); !strings.Contains(string(b), `"commands":[]`) {
		t.Fatalf("the page can't read this: %s", b)
	}
}

func TestRefusals(t *testing.T) {
	r := newRig(t, Config{})
	pw, _ := r.store.AddUser("ann", Admin)
	for _, c := range []struct {
		path, body string
		code       int
	}{
		{"/api/agents/router/commands", `{"name":"route","args":{"device":"192.0.2.5","link":"two"},"minutes":10081}`, 400},
		{"/api/agents/router/commands", `{"name":"route","args":{"device":"192.0.2.5","link":"two"},"minutes":-1}`, 400},
		{"/api/agents/router/commands", `{"name":"route","args":{"device":"192.0.2.5","link":"two"},"minutes":10080}`, 409}, // it is offline
	} {
		if code, body := r.call("POST", c.path, c.body, func(q *http.Request) { q.SetBasicAuth("ann", pw) }); code != c.code {
			t.Errorf("%s: %d %s", c.body, code, body)
		}
	}
	// Only the server itself plans what is tried until it works.
	r.agents["router"].Commands = []wire.CmdSpec{{Name: "shutdown"}}
	r.call("POST", "/api/jobs", `{"agent":"router","name":"shutdown","cron":"0 1 * * *","back":true}`, func(q *http.Request) { q.SetBasicAuth("ann", pw) })
	if jobs, _ := r.store.Jobs(); len(jobs) != 1 || jobs[0].Back {
		t.Errorf("%+v", jobs)
	}
	if err := post(t.Context(), "http://127.0.0.1:1/secret", nil, nil); err == nil || strings.Contains(err.Error(), "secret") {
		t.Errorf("a webhook's secret address gets into the log: %v", err)
	}
}

// What is planned for later wins over the end of what was asked for before.
func TestAPlannedRouteEndsATimedOne(t *testing.T) {
	t.Run("later", func(t *testing.T) { plannedRoute(t, time.Hour) })
	t.Run("at the same time", func(t *testing.T) { plannedRoute(t, 0) })
}

func plannedRoute(t *testing.T, end time.Duration) {
	r := newRig(t, Config{})
	c := r.connect("pi", []wire.CmdSpec{{Name: "route", Args: []wire.ArgSpec{{Name: "device"}, {Name: "link", Options: []string{"auto", "two"}}}}})
	go func() {
		for seq := uint64(1); ; {
			m, err := wire.Read(t.Context(), c)
			if err != nil {
				return
			}
			if m.Type == wire.Command {
				wire.Send(t.Context(), c, wire.Message{Type: wire.Result, Seq: seq, ID: m.ID})
				seq++
			}
		}
	}()
	args := func(link string) map[string]string { return map[string]string{"device": "192.0.2.5", "link": link} }
	r.store.addJob(Job{Agent: "pi", Name: "route", Args: args("auto"), Next: r.time.Add(end).UnixMilli(), Back: true})
	r.store.addJob(Job{Agent: "pi", Name: "route", Args: args("two"), Next: r.time.UnixMilli()})
	if err := r.runJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if jobs, _ := r.store.Jobs(); slices.ContainsFunc(jobs, func(j Job) bool { return j.Next <= r.time.UnixMilli() }) {
		t.Fatal("it goes back in the next round, if the router is slow: ", jobs)
	}
	for limit := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if jobs, _ := r.store.Jobs(); len(jobs) == 0 {
			if asked, _ := r.store.Commands(1<<60, 9); len(asked) != 1 || asked[0].Args["link"] != "two" {
				t.Fatalf("%+v", asked)
			}
			return
		} else if time.Now().After(limit) {
			t.Fatalf("%+v", jobs)
		}
	}
}

func TestAMuteEnds(t *testing.T) {
	r := newRig(t, Config{})
	a := r.agents["router"]
	muted := func() bool {
		t.Helper()
		if err := r.store.tidy(r.time); err != nil {
			t.Fatal(err)
		}
		list, _ := r.store.Alerts(1)
		return list[0].Muted
	}
	a.Reason = "lost"
	r.wait(3 * time.Minute)
	r.mute("router/offline", "ann", true)
	r.time = r.time.Add(48 * time.Hour)
	if !muted() {
		t.Fatal("it is still going on")
	}
	r.put("system", `{}`)
	r.wait(5 * time.Minute)
	r.time = r.time.Add(23 * time.Hour)
	if !muted() {
		t.Fatal("it may well come back today")
	}
	r.time = r.time.Add(time.Hour)
	if muted() {
		t.Fatal("muted for ever")
	}
}

func TestReadings(t *testing.T) {
	r := newRig(t, Config{})
	r.put("system", `{"load":[1,2,3],"mem_pct":4,"disks":[{"mount":"/","used_pct":5}]}`)
	r.put("links", `{"active":"one","links":[{"name":"one","status":"online","loss_pct":6,"latency_ms":7,"rx_bps":8,"tx_bps":9},{"name":"two","status":"offline"}]}`)
	r.put("devices", `{"devices":[{"ip":"192.0.2.5"}]}`)
	r.put("sensors", `{"temps":[{"chip":"cpu","c":10},{"chip":"cpu","c":11}]}`)
	r.put("ups", `{"status":"mains","charge_pct":12,"load_pct":13}`)
	r.measure()
	got := map[string]float64{}
	for k, m := range r.means {
		got[k.metric] = m.sum / float64(m.n)
	}
	want := map[string]float64{"online": 1, "load": 1, "mem": 4, "disk:/": 5, "up:one": 1, "up:two": 0, "loss:one": 6, "latency:one": 7,
		"rx:one": 8, "tx:one": 9, "devices": 1, "temp:cpu": 11, "ups_charge": 12, "ups_load": 13}
	if !maps.Equal(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
}

func TestRemovingAnAgent(t *testing.T) {
	r := newRig(t, Config{})
	r.store.AddAgent("pi")
	for _, agent := range []string{"router", "pi"} {
		r.store.addJob(Job{Agent: agent, Name: "x", Next: 1})
		r.store.saveMinute(r.time, map[seriesKey]mean{{agent, "load"}: {1, 1}}, map[countKey]count{{agent, "one"}: {device: "a", rx: 1}})
		r.store.saveMinute(r.time, nil, map[countKey]count{{agent, "one"}: {device: "a", rx: 2}})
		r.store.db.Exec("INSERT INTO alerts (key, agent, severity, text, opened) VALUES (?1 || '/x', ?1, 'warning', '', 1)", agent)
	}
	if err := r.store.RemoveAgent("router"); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"agents WHERE name", "jobs WHERE agent", "series WHERE agent", "minutes JOIN series ON series = id WHERE agent", "counters WHERE agent", "usage WHERE agent", "alerts WHERE agent"} {
		for agent, want := range map[string]int{"router": 0, "pi": 1} {
			n := -1
			if r.store.db.QueryRow("SELECT count(*) FROM "+table+" = ?", agent).Scan(&n); n != want {
				t.Errorf("%s = %s: %d", table, agent, n)
			}
		}
	}
	if n := -1; r.store.db.QueryRow("SELECT count(*) FROM minutes").Scan(&n) != nil || n != 1 {
		t.Error(n, " minutes left")
	}
}

func TestARedirectIsNoDelivery(t *testing.T) {
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/login", http.StatusFound)
		}
	}))
	defer hook.Close()
	if post(t.Context(), hook.URL, nil, nil) == nil {
		t.Fatal("a login page took the alert for delivered")
	}
}

func TestTheVersionIsCut(t *testing.T) {
	r := newRig(t, Config{})
	r.online("router", "", wire.Message{Version: strings.Repeat("x", 100_000)}, nil)
	if list, _ := r.store.Events("router", 1<<60, 10); len(list) != 1 || len(list[0].Data) > 200 {
		t.Fatalf("%d events, %.300s", len(list), list[0].Data)
	}
}

func TestTheClockGoesBack(t *testing.T) {
	r := newRig(t, Config{})
	a := r.agents["router"]
	a.Online, a.Seen = true, r.time.Add(5*time.Hour).UnixMilli()
	r.handle(a, "s", wire.Message{Type: wire.State, Module: "system", Data: json.RawMessage(`{"load":[1]}`)}, r.time)
	if _, ok := get[wire.System](a, "system"); !ok {
		t.Fatal("what it says now counts as old")
	}
}

// The user asks for "automatic", and nobody answers.
func TestTheWayBackSurvivesSilence(t *testing.T) {
	r := newRig(t, Config{})
	r.connect("pi", []wire.CmdSpec{{Name: "route", Args: []wire.ArgSpec{{Name: "device"}, {Name: "link", Options: []string{"auto", "two"}}}}})
	if _, err := r.store.addJob(Job{Agent: "pi", Name: "route", Args: map[string]string{"device": "192.0.2.5", "link": "auto"}, Next: r.time.Add(time.Hour).UnixMilli(), Back: true}); err != nil {
		t.Fatal(err)
	}
	soon, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if log, err := r.Route(soon, "pi", "192.0.2.5", "auto", "me", 0); err != nil || log.Status == OK {
		t.Fatal(log, err)
	}
	if jobs, _ := r.store.Jobs(); len(jobs) != 1 {
		t.Fatal("nobody knows whether it went back, and nothing will try again")
	}
	// Moved for longer: it may have happened, and only the new end counts.
	soon, stop = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	r.Route(soon, "pi", "192.0.2.5", "two", "me", 2*time.Hour)
	if jobs, _ := r.store.Jobs(); len(jobs) != 1 || jobs[0].Next != r.time.Add(2*time.Hour).UnixMilli() {
		t.Fatalf("%+v", jobs)
	}
	// Nor does it stay when the connection breaks on the way.
	broken, _, err := websocket.Dial(t.Context(), r.srv.URL+wire.Path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + r.token}}, Subprotocols: []string{wire.Protocol}})
	if err != nil {
		t.Fatal(err)
	}
	broken.CloseNow()
	r.mu.Lock()
	r.agents["pi"].conn = broken
	r.mu.Unlock()
	if log, err := r.Route(t.Context(), "pi", "192.0.2.5", "two", "me", time.Hour); err != nil || log.Status != Lost {
		t.Fatal(log, err)
	}
	if jobs, _ := r.store.Jobs(); len(jobs) != 1 || jobs[0].Next != r.time.Add(time.Hour).UnixMilli() {
		t.Fatalf("%+v", jobs)
	}
}

// A phone and a PC, or one tap repeated because the network was slow.
func TestTwoTimedRoutesAtOnce(t *testing.T) {
	r := newRig(t, Config{})
	c := r.connect("pi", []wire.CmdSpec{{Name: "route", Args: []wire.ArgSpec{{Name: "device"}, {Name: "link", Options: []string{"auto", "two"}}}}})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			if log, err := r.Route(t.Context(), "pi", "192.0.2.5", "two", "me", time.Hour); err != nil || log.Status != OK {
				t.Error(log, err)
			}
		})
	}
	var ids []string // both are on their way before either is answered
	for len(ids) < 2 {
		m, err := wire.Read(t.Context(), c)
		if err != nil {
			t.Fatal(err)
		}
		if m.Type == wire.Command {
			ids = append(ids, m.ID)
		}
	}
	for i, id := range ids {
		wire.Send(t.Context(), c, wire.Message{Type: wire.Result, Seq: uint64(i + 1), ID: id})
	}
	wg.Wait()
	jobs, _ := r.store.Jobs()
	if len(jobs) == 0 {
		t.Fatal("it stays there for good")
	}
	last := jobs[len(jobs)-1].ID
	r.RemoveJob(last)
	if id, _ := r.store.addJob(jobs[0]); id <= last {
		t.Fatal("a new job got an old one's number")
	}
}

func TestTheWayBack(t *testing.T) {
	r := newRig(t, Config{})
	a := r.agents["router"]
	a.Commands = []wire.CmdSpec{{Name: "route", Args: []wire.ArgSpec{{Name: "device"}, {Name: "link", Options: []string{"auto", "two"}}}}}
	plan := Job{Agent: "router", Name: "route", Args: map[string]string{"device": "192.0.2.5", "link": "two"}, Next: r.time.Add(time.Hour).UnixMilli()}
	if err := r.AddJob(plan); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Route(t.Context(), "router", "192.0.2.5", "two", "me", time.Minute); err == nil {
		t.Fatal("moved a device of an offline router")
	}
	if jobs, _ := r.store.Jobs(); len(jobs) != 1 || jobs[0].Back {
		t.Fatalf("%+v", jobs) // no way back from where it never went, and the plan is still there
	}

	r.store.addJob(Job{Agent: "router", Name: "route", Args: map[string]string{"device": "192.0.2.5", "link": "auto"}, Next: r.time.UnixMilli(), Back: true})
	r.time = r.time.Add(8 * 24 * time.Hour)
	a.Online = true // but its connection is dead
	failed := func() (n int) {
		list, _ := r.store.Events("router", 1<<60, 100)
		for _, e := range list {
			if e.Kind == "job_failed" && strings.Contains(string(e.Data), "failed") {
				n++
			}
		}
		return n
	}
	for range 3 {
		r.store.db.Exec("UPDATE jobs SET result = ''")
		if err := r.runJobs(t.Context()); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
			if jobs, _ := r.store.Jobs(); len(jobs) == 1 && jobs[0].Result != "" {
				break
			}
		}
		r.time = r.time.Add(backRetry)
	}
	jobs, _ := r.store.Jobs()
	if len(jobs) != 1 || !jobs[0].Back || jobs[0].Next > r.time.UnixMilli() {
		t.Fatalf("it gave up: %+v", jobs)
	}
	if n := failed(); n != 1 {
		t.Fatalf("said %d times that it failed", n)
	}
}

func TestWhatAnAgentCanSay(t *testing.T) {
	r := newRig(t, Config{})
	a := r.agents["router"]
	a.Online = true
	say := func(m wire.Message) {
		t.Helper()
		if err := r.handle(a, "s", m, r.time); err != nil {
			t.Fatal(err)
		}
	}
	for i, m := range []wire.Message{
		{Kind: "agent_token_created", Data: json.RawMessage(`{"by":"ann"}`)}, // only we say who did what
		{Kind: "job_failed"},
		{Kind: "link_down", Data: json.RawMessage(`"x"`)},
		{Kind: "Bad kind"},
		{Kind: "link_down", Data: json.RawMessage(`{"x":"` + strings.Repeat("x", 2000) + `"}`)},
		{Kind: "link_down", Age: 60_000},
		{Kind: "link_up", Age: -60_000},
	} {
		m.Type, m.Seq = wire.Event, uint64(i+1)
		say(m)
		say(m) // and once more, as after a lost ack
	}
	list, _ := r.store.Events("router", 1<<60, 100)
	if len(list) != 2 || list[1].Kind != "link_down" || list[1].At != r.time.Add(-time.Minute).UnixMilli() || list[0].At != r.time.UnixMilli() {
		t.Fatalf("%+v", list)
	}

	for data, ok := range map[string]bool{
		`{"links":[{"name":"one","status":"online"}]}`:                             true,
		`{"links":[{"name":"one","rx_bytes":18446744073709551615}]}`:               false,
		`{"links":[{"name":"one","cycle_day":29}]}`:                                false,
		`{"links":[{"name":"one","loss_pct":1e308}]}`:                              false,
		`{"links":[{"name":{"onclick":"x"}}]}`:                                     false,
		`{"links":[{"name":"a\nb"}]}`:                                              false,
		`{"routes":{"<b>":{"link":"x"}}}`:                                          false,
		`{"links":[` + strings.Repeat(`{"name":"one"},`, 300) + `{"name":"one"}]}`: false,
		`{"links":"` + strings.Repeat("x", wire.MaxState) + `"}`:                   false,
	} {
		say(wire.Message{Type: wire.State, Module: "links", Data: json.RawMessage(data)})
		if _, good := get[wire.Links](a, "links"); good != ok {
			t.Errorf("%.80s: taken %v", data, good)
		}
	}
	say(wire.Message{Type: wire.State, Module: "devices", Data: json.RawMessage(`{"devices":[{"ip":"192.0.2.5","name":"a\u202e\n\u0007b"}]}`)})
	if d, ok := get[wire.Devices](a, "devices"); !ok || d.Devices[0].Name != "a   b" {
		t.Fatalf("%+v", d)
	}
	say(wire.Message{Type: wire.State, Module: "constructor", Data: json.RawMessage(`1`)})
	if len(a.Modules) != 2 {
		t.Fatalf("%v", a.Modules)
	}

	var wait time.Duration
	for range burst + 1 {
		wait = a.spend(r.time, 1)
	}
	if wait == 0 || a.spend(r.time.Add(time.Minute), 1) != 0 {
		t.Fatal("an agent may flood us", wait)
	}
}

func TestWhoMayConnect(t *testing.T) {
	r := newRig(t, Config{})
	r.connect("pi", nil)
	arrivals := 0
	for wait, ok := r.arrival("pi"); ok; wait, ok = r.arrival("pi") {
		if arrivals++; wait > 30*time.Second || arrivals > burst {
			t.Fatal("an agent may keep as many connections waiting as it likes")
		}
	}
	if _, resp, err := websocket.Dial(t.Context(), r.srv.URL+wire.Path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + r.token}}}); err == nil || resp.StatusCode != http.StatusTooManyRequests {
		t.Fatal(err)
	}
	r.agents["pi"].budget = arrivalCost - pace/5 // a fifth of a second short
	if start := time.Now(); r.connect("pi", nil) == nil || time.Since(start) < 200*time.Millisecond {
		t.Fatal("it was let in at once")
	}
	c, _, err := websocket.Dial(t.Context(), r.srv.URL+wire.Path, &websocket.DialOptions{
		HTTPHeader: http.Header{"Authorization": {"Bearer " + r.token}}, Subprotocols: []string{wire.Protocol}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	wire.Send(t.Context(), c, wire.Message{Type: wire.Hello, Session: "s", Commands: []wire.CmdSpec{{Name: "x"}, {Name: "x "}}})
	if _, err := wire.Read(t.Context(), c); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatal("the same command twice breaks the page: ", err)
	}
}

func TestBounds(t *testing.T) {
	r := newRig(t, Config{})
	a := r.put("system", `{}`)
	d := &wire.System{}
	for i := range 200 {
		d.Disks = append(d.Disks, wire.Disk{Mount: string(rune('a'+i%26)) + strings.Repeat("x", i), UsedPct: 99})
	}
	a.Modules["system"] = Module{Data: d, At: r.time.UnixMilli()}
	r.wait(10 * time.Minute)
	if open, _ := r.store.alerts("WHERE closed = 0"); len(open) != mostOpen {
		t.Fatalf("%d alerts of one agent", len(open))
	}
	means := map[seriesKey]mean{}
	for i := range maxSeries + 50 {
		means[seriesKey{"router", strings.Repeat("m", i+1)}] = mean{1, 1}
	}
	r.store.saveMinute(r.time, means, nil)
	var n int
	r.store.db.QueryRow("SELECT count(*) FROM series").Scan(&n)
	if n != maxSeries {
		t.Fatalf("%d series", n)
	}
	counts := map[countKey]count{}
	for i := range maxLinks + 10 {
		counts[countKey{"router", strings.Repeat("l", i+1)}] = count{device: "a"}
	}
	r.store.saveMinute(r.time, nil, counts)
	r.store.db.QueryRow("SELECT count(*) FROM counters").Scan(&n)
	if n != maxLinks {
		t.Fatalf("%d links", n)
	}
	r.store.db.Exec("INSERT INTO events (agent, at, kind, data) VALUES ('router', ?, 'agent_token_created', '{}')", r.time.UnixMilli())
	r.store.db.Exec("WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < ?) INSERT INTO events (agent, at, kind, data) SELECT 'router', ? + i, 'x', '{}' FROM n",
		keepEvents+10, r.time.UnixMilli())
	if err := r.store.tidy(r.time); err != nil {
		t.Fatal(err)
	}
	r.store.db.QueryRow("SELECT count(*) FROM events").Scan(&n)
	if n != keepEvents+1 { // who made its token stays, whatever the agent floods us with
		t.Fatalf("%d events", n)
	}
}

func TestSeenSurvivesACrash(t *testing.T) {
	r := newRig(t, Config{})
	r.put("system", `{"load":[1]}`).Seen = r.time.UnixMilli()
	r.time = r.time.Add(20 * 24 * time.Hour)
	r.closeMinute(r.time)
	again, err := New(r.store, Config{})
	if err != nil {
		t.Fatal(err)
	}
	a := again.agents["router"]
	if a.Seen != r.time.UnixMilli() || a.Reason != "lost" || a.Modules["system"].Data.(*wire.System).Load[0] != 1 {
		t.Fatalf("%+v", a)
	}
}

func (r *rig) call(method, path, body string, set func(*http.Request)) (int, string) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if set != nil {
		set(req)
	}
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	b, _ := io.ReadAll(w.Result().Body)
	return w.Code, string(bytes.TrimSpace(b))
}

func TestAccess(t *testing.T) {
	r := newRig(t, Config{})
	admin, _ := r.store.AddUser("ann", Admin)
	viewer, _ := r.store.AddUser("vic", Viewer)
	as := func(name, pw string) func(*http.Request) { return func(q *http.Request) { q.SetBasicAuth(name, pw) } }

	// Every route of the API, so that a new one can't be forgotten open.
	reads := []string{"GET /api/agents", "GET /api/events", "GET /api/commands", "GET /api/series?agent=router&metric=load", "GET /api/usage", "GET /metrics"}
	writes := []string{"POST /api/agents/router/commands", "POST /api/jobs", "PATCH /api/jobs/1", "DELETE /api/jobs/1", "POST /api/mutes", "POST /api/agents", "DELETE /api/agents/nope"}
	for _, route := range append(append([]string{"GET /api/stream", "POST /api/logout"}, reads...), writes...) {
		method, path, _ := strings.Cut(route, " ")
		for _, set := range []func(*http.Request){nil, as("ann", viewer), as("ann", ""), as("", admin)} {
			if code, _ := r.call(method, path, "{}", set); code != 401 {
				t.Errorf("%s without a login: %d", route, code)
			}
		}
	}
	for _, route := range reads {
		method, path, _ := strings.Cut(route, " ")
		if code, body := r.call(method, path, "", as("vic", viewer)); code != 200 {
			t.Errorf("%s as viewer: %d %s", route, code, body)
		}
	}
	for _, route := range writes {
		method, path, _ := strings.Cut(route, " ")
		if code, _ := r.call(method, path, "{}", as("vic", viewer)); code != 403 {
			t.Errorf("%s as viewer: %d", route, code)
		}
		if code, _ := r.call(method, path, "{}", as("ann", admin)); code == 401 || code == 403 || code == 500 {
			t.Errorf("%s as admin: %d", route, code)
		}
	}
}

func TestTheStreamEndsWithTheRole(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, Config{})
		pw, _ := r.store.AddUser("ann", Admin)
		q := httptest.NewRequestWithContext(t.Context(), "GET", "/api/stream", nil)
		q.SetBasicAuth("ann", pw)
		ended := make(chan bool)
		go func() {
			r.h.ServeHTTP(deadlines{httptest.NewRecorder()}, q)
			close(ended)
		}()
		select {
		case <-ended:
			t.Fatal("ended by itself")
		case <-time.After(time.Minute):
		}
		r.store.db.Exec("UPDATE users SET role = ?", Viewer)
		select {
		case <-ended:
		case <-time.After(20 * time.Second):
			t.Fatal("the page still shows buttons that can't work")
		}
	})
}

type deadlines struct{ *httptest.ResponseRecorder }

func (deadlines) SetWriteDeadline(time.Time) error { return nil }

func TestSession(t *testing.T) {
	r := newRig(t, Config{})
	pw, _ := r.store.AddUser("ann", Admin)
	req := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"name":"ann","password":" `+pw+` "}`))
	w := httptest.NewRecorder()
	r.h.ServeHTTP(w, req)
	cookies := w.Result().Cookies()
	if w.Code != 200 || len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal(w.Code, cookies)
	}
	with := func(q *http.Request) { q.AddCookie(cookies[0]) }
	if code, _ := r.call("GET", "/api/agents", "", with); code != 200 {
		t.Fatal(code)
	}
	if code, _ := r.call("POST", "/api/mutes", `{"key":"x"}`, func(q *http.Request) { with(q); q.Header.Set("Sec-Fetch-Site", "cross-site") }); code != 403 {
		t.Fatalf("another site could act for the user: %d", code)
	}
	if code, _ := r.call("GET", "/api/agents", "", func(q *http.Request) { q.AddCookie(&http.Cookie{Name: cookieName, Value: pw}) }); code != 401 {
		t.Fatal("the password works as a cookie")
	}
	r.time = r.time.Add(20 * 24 * time.Hour) // in use, so it goes on
	r.call("GET", "/api/agents", "", with)
	r.time = r.time.Add(20 * 24 * time.Hour)
	if code, _ := r.call("GET", "/api/agents", "", with); code != 200 {
		t.Fatal(code)
	}
	r.store.AddUser("ann", Viewer) // a new password ends old sessions
	r.store.AddUser("ann", "")
	r.store.AddUser("new", "")
	if users, _ := r.store.Users(); len(users) != 2 || users[0].Role != Viewer || users[1].Role != Admin {
		t.Fatal("a new password made a viewer an admin: ", users)
	}
	if code, _ := r.call("GET", "/api/agents", "", with); code != 401 {
		t.Fatal(code)
	}
}

func TestSecretsAreNotStored(t *testing.T) {
	r := newRig(t, Config{})
	token, _ := r.store.AddAgent("x")
	pw, _ := r.store.AddUser("ann", Admin)
	for _, q := range []string{"SELECT group_concat(secret) FROM agents", "SELECT group_concat(secret) FROM users"} {
		var all string
		r.store.db.QueryRow(q).Scan(&all)
		if all == "" || strings.Contains(all, token) || strings.Contains(all, pw) {
			t.Fatal(q)
		}
	}
}

func TestCommandToOfflineAgent(t *testing.T) {
	r := newRig(t, Config{})
	r.agents["router"].Commands = []wire.CmdSpec{{Name: "reboot"}}
	pw, _ := r.store.AddUser("ann", Admin)
	code, body := r.call("POST", "/api/agents/router/commands", `{"name":"reboot"}`, func(q *http.Request) { q.SetBasicAuth("ann", pw) })
	if code != 409 {
		t.Fatal(code, body)
	}
	if log, _ := r.store.Commands(1<<60, 10); len(log) != 0 {
		t.Fatal("it was queued")
	}
}

func TestBackup(t *testing.T) {
	r := newRig(t, Config{})
	path := filepath.Join(t.TempDir(), "copy.db")
	if err := r.store.Backup(path); err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatal(st.Mode())
	}
	c, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if list, err := c.Agents(); err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	if r.store.Backup(path) == nil {
		t.Fatal("overwrote a file")
	}
}

func TestReopen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.db")
	for range 2 {
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		s.Close()
	}
	s, _ := Open(path)
	s.db.ExecContext(context.Background(), "PRAGMA user_version = 99")
	s.Close()
	if _, err := Open(path); err == nil {
		t.Fatal("opened a database from the future")
	}
}
