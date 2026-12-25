package modules

import (
	"context"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/router"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// world is a made-up machine with a clock the test moves.
type world struct {
	t      *testing.T
	host   *house.Host
	now    time.Time
	events []string
}

func newWorld(t *testing.T) *world {
	w := &world{t: t, now: time.Date(2030, 1, 1, 12, 0, 0, 0, time.UTC)}
	w.host = &house.Host{Root: t.TempDir(), Now: func() time.Time { return w.now }}
	return w
}

func (w *world) write(path, text string) {
	w.t.Helper()
	full := w.host.Path(path)
	os.MkdirAll(filepath.Dir(full), 0o755)
	if err := os.WriteFile(full, []byte(text), 0o644); err != nil {
		w.t.Fatal(err)
	}
	os.Chtimes(full, w.now, w.now)
}

func (w *world) emit(kind string, _ map[string]any) { w.events = append(w.events, kind) }

func (w *world) expect(events ...string) {
	w.t.Helper()
	if !slices.Equal(w.events, events) {
		w.t.Fatalf("events %v, want %v", w.events, events)
	}
	w.events = nil
}

func TestLinkQuality(t *testing.T) {
	w := newWorld(t)
	l := &Links{Host: w.host, Emit: w.emit, Links: []router.Link{{Name: "one", Interface: "wan1", Device: "eth1"}}}
	var told []string
	l.Helper = func(q router.Request) (router.Reply, error) { told = q.Degraded; return router.Reply{}, nil }
	poll := func(seconds int, lossEvery int, ms int) wire.Link {
		t.Helper()
		var out any
		for i := range seconds {
			w.now = w.now.Add(time.Second)
			result := "up"
			if lossEvery > 0 && i%lossEvery == 0 {
				result = "down"
			}
			w.write(router.TrackDir+"/wan1/LATENCY_1.1.1.1", fmt.Sprint(ms))
			w.write(router.TrackDir+"/wan1/TRACK_1.1.1.1", result)
			var err error
			if out, err = l.Poll(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		return out.(wire.Links).Links[0]
	}
	w.write(router.TrackDir+"/wan1/STATUS", "online\n")
	if s := poll(10, 0, 20); s.LossPct != nil {
		t.Fatal("judged after 10 pings")
	}
	if s := poll(20, 12, 20); s.Degraded {
		t.Fatalf("two lost of 30 are chance: %+v", s)
	}
	poll(180, 0, 20)
	if s := poll(60, 0, 20); *s.LossPct != 0 || *s.LatencyMS != 20 || s.Degraded {
		t.Fatalf("%+v", s)
	}
	w.expect()
	if s := poll(20, 10, 20); s.Degraded {
		t.Fatalf("two lost pings are chance: %+v", s)
	}
	if s := poll(180, 10, 20); !s.Degraded || *s.LossPct != 10 {
		t.Fatalf("%+v", s)
	}
	w.expect("link_degraded")
	if !slices.Equal(told, []string{"one"}) {
		t.Fatalf("the helper goes on using a bad link: %v", told)
	}
	if s := poll(300, 25, 20); !s.Degraded { // 4 %: better, but not good
		t.Fatalf("recovered at %v%%", *s.LossPct)
	}
	if s := poll(130, 0, 20); !s.Degraded || *s.LossPct > goodLoss {
		t.Fatalf("good only just now: %+v", s)
	}
	if s := poll(60, 0, 20); s.Degraded {
		t.Fatalf("%+v", s)
	}
	w.expect("link_recovered")
	if len(told) != 0 {
		t.Fatal(told)
	}
	if s := poll(120, 0, 400); !s.Degraded {
		t.Fatalf("%+v", s)
	}
	w.expect("link_degraded")
	w.write(router.TrackDir+"/wan1/STATUS", "offline")
	if s := poll(1, 0, 20); s.Degraded || s.LossPct != nil || s.Status != "offline" {
		t.Fatalf("%+v", s)
	}
	w.expect("link_down")
}

func TestLinkRates(t *testing.T) {
	w := newWorld(t)
	l := &Links{Host: w.host, Emit: w.emit, Links: []router.Link{{Name: "one", Interface: "wan1", Device: "eth1"}}}
	count := func(rx, tx int) wire.Link {
		w.now = w.now.Add(10 * time.Second)
		w.write("/sys/class/net/eth1/statistics/rx_bytes", fmt.Sprint(rx))
		w.write("/sys/class/net/eth1/statistics/tx_bytes", fmt.Sprint(tx))
		out, _ := l.Poll(t.Context())
		return out.(wire.Links).Links[0]
	}
	if s := count(1000, 1000); s.RxBps != nil {
		t.Fatal("a rate from one count")
	}
	if s := count(11000, 2000); *s.RxBps != 8000 || *s.TxBps != 800 || s.RxBytes != 11000 {
		t.Fatalf("%+v", s)
	}
	if s := count(500, 100); s.RxBps != nil || s.RxBytes != 500 {
		t.Fatalf("after a reset: %+v", s)
	}
}

func TestWake(t *testing.T) {
	w := newWorld(t)
	boot := w.now.Add(-time.Hour)
	on := true
	var sent []byte
	w.host.Ping = func(context.Context, string) (bool, error) { return on, nil }
	w.host.Send = func(_ string, b []byte) error { sent = b; return nil }
	m := &Wake{Host: w.host, Emit: w.emit, Broadcast: "192.0.2.255", Machines: []Machine{{"pc", "02:00:00:00:00:01", "192.0.2.1"}}}
	poll := func(n int, step time.Duration) string {
		var out any
		for range n {
			w.now = w.now.Add(step)
			w.write("/proc/uptime", fmt.Sprintf("%.2f 0\n", w.now.Sub(boot).Seconds()))
			out, _ = m.Poll(t.Context())
		}
		return out.(wire.Wake).Machines[0].Power
	}
	poll(1, time.Second)
	w.expect() // on at start is not an event
	on = false
	if s := poll(2, 5*time.Second); s != "on" {
		t.Fatal("off after two misses")
	}
	if s := poll(1, 5*time.Second); s != "off" {
		t.Fatal(s)
	}
	w.expect("machine_off")
	if _, err := m.wake(t.Context(), map[string]string{"machine": "pc"}); err != nil || len(sent) != 102 || sent[6] != 2 || sent[101] != 1 {
		t.Fatalf("%v % x", err, sent)
	}
	if s := poll(3, time.Second); s != "waking" {
		t.Fatal(s)
	}
	on = true
	if s := poll(1, time.Second); s != "on" {
		t.Fatal(s)
	}
	w.expect("machine_on")
	on = false
	poll(3, time.Second)
	m.wake(t.Context(), map[string]string{"machine": "pc"})
	w.events = nil
	if s := poll(200, time.Second); s != "off" {
		t.Fatal(s)
	}
	w.expect("wake_failed")

	// Woken while on its way to sleep: it still answers once.
	on = true
	poll(1, time.Second)
	w.events = nil
	m.wake(t.Context(), map[string]string{"machine": "pc"})
	poll(1, time.Second)
	on = false
	if s := poll(4, time.Second); s != "waking" {
		t.Fatal(s)
	}
	on = true
	poll(1, time.Second)
	w.expect("machine_on")

	// Woken while on: nothing to tell.
	m.wake(t.Context(), map[string]string{"machine": "pc"})
	if s := poll(11, time.Second); s != "on" {
		t.Fatal(s)
	}
	w.expect()

	// The router started in the past, and learns what time it is.
	began := w.now
	w.now = w.now.AddDate(0, 3, 0)
	out, _ := m.Poll(t.Context())
	if since := time.UnixMilli(out.(wire.Wake).Machines[0].Since); began.AddDate(0, 3, 0).Sub(since) > time.Hour {
		t.Fatal("on since ", since)
	}
	w.now = time.Now()
	m.wake(t.Context(), map[string]string{"machine": "pc"})
	m.Poll(t.Context())
	if s := fmt.Sprint(m.boot, m.seen["pc"].since, m.seen["pc"].waking); strings.Contains(s, "m=") {
		t.Fatal("with a monotonic reading a clock that is set goes unnoticed: ", s)
	}
}

func TestWakeBeforeTheFirstPing(t *testing.T) {
	w := newWorld(t)
	w.host.Ping = func(context.Context, string) (bool, error) { return false, nil }
	w.host.Send = func(string, []byte) error { return nil }
	m := &Wake{Host: w.host, Emit: w.emit, Broadcast: "192.0.2.255", Machines: []Machine{{"pc", "02:00:00:00:00:01", "192.0.2.1"}}}
	m.wake(t.Context(), map[string]string{"machine": "pc"})
	m.Poll(t.Context())
	if got := m.seen["pc"].waking; !got.Equal(w.now) {
		t.Fatal("waking since ", got)
	}
}

func TestDevices(t *testing.T) {
	w := newWorld(t)
	neigh := `192.0.2.5 dev br-lan lladdr 02:00:00:00:00:05 REACHABLE
192.0.2.6 dev br-lan lladdr 02:00:00:00:00:06 STALE
192.0.2.60 dev br-lan lladdr 02:00:00:00:00:06 STALE
192.0.2.7 dev br-lan  FAILED
198.51.100.1 dev wan1 lladdr 02:00:00:00:00:99 REACHABLE
`
	w.host.Run = func(_ context.Context, argv ...string) (string, error) {
		if argv[0] == "uci" {
			return "dhcp.@host[0]=host\ndhcp.@host[0].name='nas'\ndhcp.@host[0].ip='192.0.2.5'\n", nil
		}
		return neigh, nil
	}
	var asked []string
	w.host.Ping = func(_ context.Context, ip string) (bool, error) { asked = append(asked, ip); return true, nil }
	w.write("/tmp/dhcp.leases", "1 02:00:00:00:00:06 192.0.2.60 phone *\n")
	d := &Devices{Host: w.host, Emit: w.emit, LAN: netip.MustParsePrefix("192.0.2.0/24"),
		Reserved: func(ctx context.Context) (map[string]string, error) { return Reservations(ctx, w.host) }}
	poll := func() string {
		out, err := d.Poll(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var s []string
		for _, x := range out.(wire.Devices).Devices {
			s = append(s, fmt.Sprint(x.IP, x.Name, x.Reserved))
		}
		return strings.Join(s, " ")
	}
	// The phone is there once, under its leased address; the failed entry and the provider's gateway aren't.
	if got := poll(); got != "192.0.2.5nastrue 192.0.2.60phonefalse" {
		t.Fatal(got)
	}
	w.expect()
	if !slices.Equal(asked, []string{"192.0.2.60"}) {
		t.Fatalf("asked %v: a stale entry may be a machine that left long ago", asked)
	}
	neigh = "192.0.2.5 dev br-lan lladdr 02:00:00:00:00:05 DELAY\n192.0.2.8 dev br-lan lladdr 02:00:00:00:00:08 REACHABLE\n"
	poll()
	w.expect("device_joined") // the phone may only be dozing
	w.now = w.now.Add(linger)
	poll()
	w.expect("device_left")

	// Someone makes up machines.
	for i := range 40 {
		neigh = fmt.Sprintf("192.0.2.%d dev br-lan lladdr 02:00:00:00:01:%02x REACHABLE\n", 100+i, i)
		w.now = w.now.Add(linger)
		poll()
	}
	if len(w.events) > maxTold {
		t.Fatalf("%d events", len(w.events))
	}
}

// mwan3track asks one target after another until one answers. A lost ping takes as long as its timeout, so the worse a
// link is, the fewer samples there are.
func TestLinkQualityAsMwan3Measures(t *testing.T) {
	run := func(interval, timeout, seconds int, answers func(sec, target int) bool) (bad, events int) {
		w := newWorld(t)
		l := &Links{Host: w.host, Emit: w.emit, Links: []router.Link{{Name: "one", Interface: "wan1", Device: "eth1"}}}
		w.write(router.TrackDir+"/wan1/STATUS", "online")
		next, target := 0, 0
		for sec := range seconds {
			w.now = w.now.Add(time.Second)
			for next <= sec {
				file := fmt.Sprintf("%s/wan1/TRACK_%d", router.TrackDir, target)
				if target == 2 {
					target = 0
					next += interval
				} else if answers(sec, target) {
					w.write(file, "up")
					if target == 0 {
						w.write(router.TrackDir+"/wan1/TRACK_1", "skipped")
					}
					target = 2
				} else {
					next += timeout
					w.write(file, "down")
					target++
				}
			}
			if _, err := l.Poll(t.Context()); err != nil {
				t.Fatal(err)
			}
			if l.watch["one"].degraded && sec >= 60 {
				bad++
			}
		}
		return 100 * bad / (seconds - 60), len(w.events)
	}
	for _, timeout := range []int{2, 4} {
		for _, c := range []struct {
			loss     float64
			from, to int // how much of the time it may be called bad
		}{{0.005, 0, 2}, {0.01, 0, 6}, {0.06, 80, 100}, {0.1, 90, 100}, {0.2, 90, 100}, {0.5, 90, 100}} {
			random := rand.New(rand.NewPCG(1, 2))
			bad, events := run(2, timeout, 3600, func(int, int) bool { return random.Float64() >= c.loss })
			t.Logf("timeout %d s, %.1f %% loss: called bad %d %% of the time, %d events", timeout, c.loss*100, bad, events)
			if bad < c.from || bad > c.to || events > 5 {
				t.Errorf("timeout %d s, %.1f %% loss: called bad %d %% of the time, %d events", timeout, c.loss*100, bad, events)
			}
		}
		random := rand.New(rand.NewPCG(3, 4))
		if bad, _ := run(2, timeout, 150, func(int, int) bool { return random.Float64() >= 0.5 }); bad < 85 {
			t.Errorf("timeout %d s: a link bad from the start is called bad only %d %% of the time", timeout, bad)
		}
		for dead := range 2 {
			for _, long := range []int{10, 40, 170} {
				bad, events := run(2, timeout, 900, func(sec, target int) bool { return target != dead || sec < 200 || sec >= 200+long })
				if bad > 0 || events > 0 {
					t.Errorf("timeout %d s, target %d dead for %d s: bad %d %% of the time", timeout, dead, long, bad)
				}
			}
		}
	}
}

// Without check_quality mwan3 measures no latency, and a target that is dead is not a dead link.
func TestLinkQualityWithoutLatency(t *testing.T) {
	w := newWorld(t)
	l := &Links{Host: w.host, Emit: w.emit, Links: []router.Link{{Name: "one", Interface: "wan1", Device: "eth1"}}}
	poll := func(first, second string) (s wire.Link) {
		t.Helper()
		for i := range 180 {
			w.now = w.now.Add(time.Second)
			w.write(router.TrackDir+"/wan1/TRACK_OUTPUT", "PING")
			if first == "some" {
				w.write(router.TrackDir+"/wan1/TRACK_1.1.1.1", map[bool]string{true: "down", false: "up"}[i%8 == 0])
			} else {
				w.write(router.TrackDir+"/wan1/TRACK_1.1.1.1", first)
			}
			w.write(router.TrackDir+"/wan1/TRACK_8.8.8.8", second)
			out, err := l.Poll(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			s = out.(wire.Links).Links[0]
		}
		return s
	}
	w.write(router.TrackDir+"/wan1/STATUS", "online")
	if s := poll("down", "up"); s.Degraded || *s.LossPct != 0 {
		t.Fatalf("a dead target: %+v", s)
	}
	if s := poll("some", "skipped"); !s.Degraded {
		t.Fatalf("%+v", s)
	}
	poll("up", "skipped")
	if s := poll("up", "skipped"); s.Degraded {
		t.Fatalf("still bad long after the last loss: %+v", s)
	}
	w.write(router.TrackDir+"/wan1/STATUS", "disconnecting") // one round failed; mwan3 goes on using it
	w.events = nil
	if s := poll("up", "skipped"); s.Status != "online" {
		t.Fatalf("%+v", s)
	}
	w.expect()
}

func TestConfig(t *testing.T) {
	links := func(l string) string { return `{"links":{"links":[` + l + `]}}` }
	for name, c := range map[string]struct{ text, err string }{
		"good":            {links(`{"name":"one","interface":"wan1","device":"eth1"},{"name":"two","interface":"wan2","device":"eth2"}`), ""},
		"misspelt":        {`{"link":{}}`, "unknown field"},
		"path":            {links(`{"name":"one","interface":"../../etc","device":"eth1"}`), "bad interface"},
		"twice":           {links(`{"name":"one","interface":"a","device":"b"},{"name":"one","interface":"c","device":"d"}`), "used twice"},
		"auto":            {links(`{"name":"auto","interface":"a","device":"b"}`), "used twice"},
		"day":             {links(`{"name":"one","interface":"a","device":"b","cycle_day":31}`), "cycle_day"},
		"prefer":          {`{"links":{"links":[{"name":"one","interface":"a","device":"b"}],"prefer":{"192.0.2.1":"two"}}}`, "prefer"},
		"lan":             {`{"devices":{"lan":"192.0.2.1"}}`, "lan"},
		"mac":             {`{"wake":{"broadcast":"192.0.2.255","machines":[{"name":"pc","mac":"nope","ip":"192.0.2.1"}]}}`, "MAC"},
		"broadcast":       {`{"wake":{"broadcast":"home","machines":[{"name":"pc","mac":"02:00:00:00:00:01","ip":"192.0.2.1"}]}}`, "broadcast"},
		"wake twice":      {`{"wake":{"broadcast":"192.0.2.255","machines":[{"name":"pc","mac":"02:00:00:00:00:01","ip":"192.0.2.1"},{"name":"pc","mac":"02:00:00:00:00:02","ip":"192.0.2.2"}]}}`, "used twice"},
		"nothing to wake": {`{"wake":{"broadcast":"192.0.2.255"}}`, "no machines"},
		"negative cap":    {links(`{"name":"one","interface":"a","device":"b","cap_gb":-1}`), "cap_gb"},
		"no links":        {links(""), "no links"},
		"no sections":     {`{"server":"https://warden.example.net"}`, "nothing to do"},
		"syntax":          {"{\n\"links\": {},\n}", "line 3"},
		"helper alone":    {`{"links":{"links":[{"name":"one","interface":"a","device":"b"}],"helper":"/x"}}`, "devices.lan"},
		"access point":    {`{"devices":{"lan":"192.0.2.0/24","access_point":{"url":"192.0.2.2"}}}`, "http://"},
		"ups port":        {`{"ups":{"name":"ups","addr":"localhost"}}`, "port"},
		"ups injection":   {`{"ups":{"name":"a\nSET","addr":"localhost:3493"}}`, "ups"},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "c.json")
			os.WriteFile(path, []byte(c.text), 0o600)
			got, err := Load(path)
			if c.err == "" {
				if err != nil || len(got.Links.Links) != 2 {
					t.Fatal(got, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Fatalf("got %v, want %q", err, c.err)
			}
		})
	}
}

// The example in deploy/ is what people copy.
func TestExampleConfigs(t *testing.T) {
	files, _ := filepath.Glob("../../deploy/*/warden*.json")
	if len(files) == 0 {
		t.Fatal("no examples found")
	}
	for _, f := range files {
		if _, err := Load(f); err != nil {
			t.Error(err)
		}
	}
}
