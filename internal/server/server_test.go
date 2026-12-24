package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

type rig struct {
	*Server
	t    *testing.T
	time time.Time
	h    http.Handler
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
	a.Modules[module] = Module{Data: json.RawMessage(data), At: r.time.UnixMilli()}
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
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Title"))
	}))
	defer hook.Close()
	r := newRig(t, Config{Ntfy: hook.URL})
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
		if err := r.notify(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if len(got) != 4 || !strings.HasPrefix(got[0], "Over: one is down") {
		t.Fatalf("told %q", got)
	}
}

func TestSleepingPCIsNoAlert(t *testing.T) {
	r := newRig(t, Config{})
	r.store.AddAgent("pc")
	r.syncAgents()
	r.put("wake", `{"machines":[{"name":"pc","power":"off"}]}`)
	r.agents["pc"].Reason = "lost" // someone pulled the plug
	r.wait(10 * time.Minute)
	r.expect("")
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

func TestFailedNotificationIsRetried(t *testing.T) {
	fail, told := true, 0
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if fail {
			w.WriteHeader(500)
			return
		}
		told++
	}))
	defer hook.Close()
	r := newRig(t, Config{Webhook: hook.URL})
	r.put("ups", `{"status":"low"}`)
	r.wait(5 * time.Second)
	if r.notify(t.Context()) == nil {
		t.Fatal("no error")
	}
	fail = false
	r.notify(t.Context())
	r.notify(t.Context())
	if told != 1 {
		t.Fatalf("told %d times", told)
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
	r.time = time.Date(2030, 3, 21, 0, 1, 0, 0, time.UTC)
	if got := minute("1150", "50"); got != 950 {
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
