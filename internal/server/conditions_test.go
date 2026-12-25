package server

import (
	"slices"
	"strings"
	"testing"
	"time"
)

// Each row is just short of an alert, or just over.
func TestConditions(t *testing.T) {
	for _, c := range []struct{ module, state, want string }{
		{"system", `{"mem_pct":89.9,"disks":[{"mount":"/","used_pct":89.9}]}`, ""},
		{"system", `{"mem_pct":90,"disks":[{"mount":"/","used_pct":90}]}`, "disk:/=warning mem=warning"},
		{"sensors", `{"temps":[{"chip":"cpu","c":89},{"chip":"cpu","c":60}]}`, ""},
		{"sensors", `{"temps":[{"chip":"cpu","c":60},{"chip":"cpu","c":90}]}`, "temp:cpu=warning"},
		{"ups", `{"status":"unknown"}`, ""},
		{"adblock", `{"status":"enabled","domains":1}`, ""},
		{"adblock", `{"status":"enabled","domains":0}`, "adblock=warning"},
		{"links", `{"active":"one","links":[{"name":"one","status":"online","cap_bytes":1000}]}`, ""},
		{"links", `{"active":"one","links":[{"name":"two","status":"online","cap_bytes":1000}]}`, "cap:two=warning"},
		{"links", `{"active":"one","links":[{"name":"three","status":"online","cap_bytes":1000}]}`, "cap:three=warning"},
		{"links", `{"active":"one","links":[{"name":"four","status":"online","cap_bytes":1000}]}`, "cap:four=critical"},
		{"links", `{"active":"one","links":[{"name":"four","status":"online"}]}`, ""},
		{"links", `{"active":"one","links":[{"name":"one","status":"online","degraded":true}]}`, "degraded:one=warning"},
		{"links", `{"active":"","links":[{"name":"one","status":"offline","degraded":true}]}`, "internet=critical link:one=warning"},
		{"links", `{"active":"","links":[]}`, ""},
	} {
		a := newRig(t, Config{}).put(c.module, c.state)
		a.Usage = map[string]int64{"one": 799, "two": 800, "three": 949, "four": 950}
		var got []string
		for _, x := range conditions(a, time.Now()) {
			if kind, _, _ := strings.Cut(strings.TrimPrefix(x.key, "router/"), ":"); source[kind] != c.module {
				t.Errorf("%s would be over as soon as %s can't be read: add it to source", kind, c.module)
			}
			got = append(got, strings.TrimPrefix(x.key, "router/")+"="+x.severity)
		}
		slices.Sort(got)
		if s := strings.Join(got, " "); s != c.want {
			t.Errorf("%s: %q, want %q", c.state, s, c.want)
		}
	}
}

func TestUnknownIsNotOver(t *testing.T) {
	r := newRig(t, Config{})
	r.put("ups", `{"status":"battery"}`)
	r.wait(time.Minute)
	r.put("ups", `{"status":"unknown"}`)
	r.wait(5 * time.Minute)
	if open := r.open(); !strings.Contains(open, "ups=warning") {
		t.Fatalf("over, though nobody knows: %q", open)
	}
	r.put("ups", `{"status":"mains"}`)
	r.wait(2 * time.Minute)
	if open := r.open(); open != "" {
		t.Fatal(open)
	}
}

// An alert ends only once it has been over for a minute.
func TestAlertFlaps(t *testing.T) {
	r := newRig(t, Config{})
	hot := func(c string) { r.put("sensors", `{"temps":[{"chip":"cpu","c":`+c+`}]}`) }
	hot("95")
	r.wait(3 * time.Minute)
	r.expect("temp:cpu=warning")
	for range 3 {
		hot("80")
		r.wait(50 * time.Second)
		hot("95")
		r.wait(10 * time.Second)
	}
	if list, _ := r.store.Alerts(10); len(list) != 1 || list[0].Closed != 0 {
		t.Fatalf("%+v", list)
	}
	hot("80")
	r.wait(70 * time.Second)
	r.expect("")
}

// Prometheus asking must not change what is stored.
func TestReadingsLeaveTheMinuteAlone(t *testing.T) {
	r := newRig(t, Config{})
	r.put("system", `{"load":[2]}`)
	r.measure()
	if text := r.readings(); !strings.Contains(text, `warden_load{agent="router",name=""} 2`) {
		t.Fatal(text)
	}
	r.put("system", `{"load":[4]}`)
	r.measure()
	r.readings()
	if m := r.means[seriesKey{"router", "load"}]; m.sum != 6 || m.n != 2 {
		t.Fatalf("%+v", m)
	}
}

func TestTidy(t *testing.T) {
	r := newRig(t, Config{})
	count := func(table string) (n int) {
		r.store.db.QueryRow("SELECT count(*) FROM " + table).Scan(&n)
		return n
	}
	day := 24 * time.Hour
	for _, age := range []time.Duration{day, 40 * day, 500 * day} {
		at := r.time.Add(-age).UnixMilli()
		r.store.db.Exec("INSERT INTO minutes VALUES (1, ?, 1)", at)
		r.store.db.Exec("INSERT INTO hours VALUES (1, ?, 1)", at-at%time.Hour.Milliseconds()-time.Hour.Milliseconds())
		r.store.db.Exec("INSERT INTO events (agent, at, kind, data) VALUES ('router', ?, 'x', '{}')", at)
		r.store.addCommand(CommandLog{ID: age.String(), At: at, Status: OK})
		r.store.db.Exec("INSERT INTO alerts (key, agent, severity, text, opened, closed) VALUES ('x', 'router', 'warning', 'x', ?, ?)", at, at)
	}
	r.store.db.Exec("INSERT INTO alerts (key, agent, severity, text, opened) VALUES ('open', 'router', 'warning', 'x', 1)")
	for range 2 { // each time the oldest day
		if err := r.store.tidy(r.time); err != nil {
			t.Fatal(err)
		}
	}
	// Of hours, one more is made from the minutes left.
	for table, want := range map[string]int{"minutes": 1, "hours": 3, "events": 2, "commands": 2, "alerts": 3} {
		if n := count(table); n != want {
			t.Errorf("%s: %d left, want %d", table, n, want)
		}
	}
}
