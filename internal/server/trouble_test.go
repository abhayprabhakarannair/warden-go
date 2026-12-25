package server

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Nobody watches the watcher, so it has to say itself that it can't do its work.
func TestABrokenDatabaseIsTold(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := newRig(t, Config{})
		r.now = time.Now
		var got []string
		r.targets = []*target{{column: "ntfy", send: func(_ context.Context, a Alert) error {
			if a.Closed > 0 {
				a.Text = "Over: " + a.Text
			}
			got = append(got, a.Text)
			return nil
		}}}
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		go r.Run(ctx)
		check := func(code, messages int, last string) {
			t.Helper()
			synctest.Wait()
			if c, body := r.call("GET", "/healthz", "", nil); c != code {
				t.Error("healthz says ", c, body)
			}
			if len(got) != messages || messages > 0 && !strings.HasPrefix(got[messages-1], last) {
				t.Errorf("told %q", got)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if list, _ := r.alertsNow(); len(list) != messages%2 {
				t.Errorf("the page shows %+v", list)
			}
		}
		time.Sleep(10 * time.Minute)
		check(200, 0, "")
		r.store.db.Exec("ALTER TABLE minutes RENAME TO gone")
		time.Sleep(time.Hour)
		check(503, 1, "wardend can't use its database: ")
		r.store.db.Exec("ALTER TABLE gone RENAME TO minutes")
		time.Sleep(5 * time.Minute)
		check(200, 2, "Over: wardend can't use its database: ")
	})
}

func TestADeadChannelIsTold(t *testing.T) {
	r := newRig(t, Config{})
	broken := errors.New("HTTP 403")
	var ntfy, hook []string
	r.targets = []*target{
		{column: "ntfy", send: func(_ context.Context, a Alert) error {
			if broken == nil {
				ntfy = append(ntfy, fmt.Sprint(a.Key, " ", a.Closed > 0))
			}
			return broken
		}},
		{column: "webhook", send: func(_ context.Context, a Alert) error { hook = append(hook, a.Key); return nil }},
	}
	run := func(d time.Duration) {
		for end := r.time.Add(d); r.time.Before(end); {
			r.wait(10 * time.Second)
			r.notify(t.Context())
		}
	}
	r.put("links", `{"active":"","links":[{"name":"one","status":"offline"}]}`)
	run(30 * time.Minute)
	if want := "router/internet router/link:one wardend/ntfy"; strings.Join(hook, " ") != want {
		t.Fatalf("webhook: %q", hook)
	}
	if open, _ := r.store.alerts("WHERE closed = 0 AND key = 'wardend/ntfy'"); len(open) != 1 || !strings.Contains(open[0].Text, "HTTP 403") {
		t.Fatalf("%+v", open)
	}
	broken = nil
	run(15 * time.Minute)
	if open, _ := r.store.alerts("WHERE closed = 0"); len(open) != 2 || strings.Join(ntfy, ", ") != "router/internet false, router/link:one false, wardend/ntfy true" {
		t.Fatalf("%+v, told %q", open, ntfy)
	}
}

// An address that expects something else, such as another service's webhook, refuses every message.
func TestAnAddressThatRefusesEverythingIsTold(t *testing.T) {
	r := newRig(t, Config{})
	refuse, tries := true, 0
	r.targets = []*target{{column: "webhook", send: func(context.Context, Alert) error {
		if tries++; refuse {
			return fmt.Errorf("%w: HTTP 400", errRefused)
		}
		return nil
	}}}
	run := func(d time.Duration) {
		for end := r.time.Add(d); r.time.Before(end); {
			r.wait(5 * time.Second)
			r.notify(t.Context())
		}
	}
	told := func() bool { return strings.Contains(r.open(), "wardend/webhook=critical") }
	r.put("links", `{"active":"","links":[{"name":"one","status":"offline"}]}`)
	run(3 * time.Hour)
	if !told() || tries > 40 {
		t.Fatalf("after %d tries: %q", tries, r.open())
	}
	refuse = false
	run(15 * time.Minute)
	if told() {
		t.Fatal("it works again")
	}
}

// It says once what it says, also when it can't write down that it did.
func TestAFullDiskRepeatsNothing(t *testing.T) {
	r := newRig(t, Config{})
	var got []string
	r.targets = []*target{{column: "ntfy", send: func(_ context.Context, a Alert) error { got = append(got, a.Text); return nil }}}
	r.put("links", `{"active":"","links":[{"name":"one","status":"offline"}]}`)
	r.wait(90 * time.Second)
	r.store.db.Exec("CREATE TRIGGER full BEFORE UPDATE ON alerts BEGIN SELECT raise(ABORT, 'full'); END")
	for range 20 {
		r.time = r.time.Add(10 * time.Minute)
		r.notify(t.Context())
	}
	r.store.db.Exec("DROP TRIGGER full")
	r.time = r.time.Add(10 * time.Minute)
	r.notify(t.Context())
	if list, _ := r.store.alerts("WHERE ntfy = 1"); len(got) != 1 || len(list) != 1 {
		t.Fatalf("told %q, marked %+v", got, list)
	}
}

// A router without a battery, or a PC whose clock runs in local time, is years or hours off until it asks the network.
func TestAWrongClockDoesNoHarm(t *testing.T) {
	r := newRig(t, Config{})
	right := r.time.Truncate(time.Hour)
	rows := func(table string) (n int) {
		r.store.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n)
		return n
	}
	for day := range 20 {
		at := right.AddDate(0, 0, -day).UnixMilli()
		r.store.db.Exec("INSERT INTO minutes (series, t, v) VALUES (1, ?, 1)", at)
		r.store.db.Exec("INSERT INTO hours (series, t, v) VALUES (1, ?, 1)", at)
		r.store.db.Exec("INSERT INTO events (agent, at, kind, data) VALUES ('router', ?, 'x', '{}')", at)
		r.store.db.Exec("INSERT INTO commands (id, agent, name, args, by, at, status) VALUES (?, 'router', 'x', '{}', '', ?, 'ok')", day, at)
		r.store.db.Exec("INSERT INTO alerts (key, agent, severity, text, opened, closed) VALUES (?1, 'router', 'warning', '', ?2, ?2)", day, at)
	}
	job, err := r.store.addJob(Job{Agent: "router", Name: "x", Cron: "0 3 * * *", Enabled: true, Next: right.Add(time.Minute).UnixMilli()})
	if err != nil {
		t.Fatal(err)
	}
	r.time = right.AddDate(2, 0, 0)
	if err := errors.Join(r.store.tidy(r.time), r.runJobs(t.Context())); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"minutes", "hours", "commands", "alerts"} {
		if n := rows(table); n < 18 {
			t.Errorf("%d of 20 days left in %s", n, table)
		}
	}
	r.time = right
	if err := r.runJobs(t.Context()); err != nil {
		t.Fatal(err)
	}
	if jobs, _ := r.store.Jobs(); len(jobs) != 1 || jobs[0].ID != job || jobs[0].Next > right.Add(25*time.Hour).UnixMilli() {
		t.Fatalf("runs next in %s", time.UnixMilli(jobs[0].Next).Sub(right))
	}

	// What an agent sends after the clock went back is news all the same.
	a := r.put("system", `{}`)
	a.Seen = right.Add(5 * time.Hour).UnixMilli()
	r.handle(a, "s", wire.Message{Type: wire.State, Module: "system", Data: []byte(`{"mem_pct":95}`)}, right)
	if d, ok := get[wire.System](a, "system"); !ok || *d.MemPct != 95 {
		t.Fatal("counts as old")
	}
}

func TestTwoMachinesWithOneToken(t *testing.T) {
	r := newRig(t, Config{})
	c := r.connect("pi", nil) // any connection will do
	a := r.agents["router"]
	twice := func(later time.Duration) bool {
		return slices.ContainsFunc(conditions(a, r.time.Add(later)), func(c condition) bool { return c.key == "router/twice" })
	}
	for i, session := range []string{"a", "a", "b", "b", "c"} { // starts again now and then
		r.online("router", a.secret, wire.Message{Session: session}, c)
		if twice(0) {
			t.Fatal("not two machines: ", i)
		}
	}
	r.online("router", a.secret, wire.Message{Session: "b"}, c)
	if !twice(0) {
		t.Fatal("not noticed")
	}
	if twice(5 * time.Minute) {
		t.Fatal("over by now")
	}
}

func TestAFailedBackupLeavesNothing(t *testing.T) {
	r := newRig(t, Config{})
	path := filepath.Join(t.TempDir(), "copy.db")
	r.store.db.Close()
	if err := r.store.Backup(path); err == nil {
		t.Fatal("no error")
	}
	if left, _ := filepath.Glob(path + "*"); len(left) > 0 {
		t.Fatal(left)
	}
}
