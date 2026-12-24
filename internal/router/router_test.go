package router_test

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/router"
)

type fakeRouter struct {
	*router.Helper
	t        *testing.T
	now      time.Time
	rules    []string
	flushed  []string
	reserved map[string]string
	resErr   error
}

func newRouter(t *testing.T) *fakeRouter {
	f := &fakeRouter{t: t, now: time.Unix(1e9, 0), reserved: map[string]string{"192.0.2.5": "tv", "192.0.2.6": "pc"}}
	f.rules = []string{"1310: from all fwmark 0x80000/0xff0000 lookup main", "2001: from all fwmark 0x100/0x3f00 lookup 1"}
	f.Helper = &router.Helper{
		Host: &house.Host{Root: t.TempDir(), Now: func() time.Time { return f.now }, Run: f.run},
		LAN:  netip.MustParsePrefix("192.0.2.0/24"), File: "/routes.json",
		Links:    []router.Link{{Name: "one", Interface: "wan1", Table: 1}, {Name: "two", Interface: "wan2", Table: 2}},
		Reserved: func(context.Context) (map[string]string, error) { return f.reserved, f.resErr },
	}
	f.status("wan1", "online")
	f.status("wan2", "online")
	f.Load()
	return f
}

func (f *fakeRouter) status(iface, s string) {
	p := f.Host.Path(router.TrackDir + "/" + iface + "/STATUS")
	os.MkdirAll(filepath.Dir(p), 0o755)
	os.WriteFile(p, []byte(s+"\n"), 0o644)
}

func (f *fakeRouter) run(_ context.Context, argv ...string) (string, error) {
	line := strings.Join(argv, " ")
	if line == "ip -4 rule show" {
		return strings.Join(f.rules, "\n"), nil
	}
	if argv[0] == "conntrack" {
		if argv[2] == "-s" {
			f.flushed = append(f.flushed, argv[3])
		}
		return "", nil
	}
	rule := argv[9] + ": from " + argv[5] + " lookup " + argv[7]
	if argv[3] == "add" {
		f.rules = append(f.rules, rule)
	} else if i := slices.Index(f.rules, rule); i >= 0 {
		f.rules = slices.Delete(f.rules, i, i+1)
	} else {
		return "", errors.New("no such rule")
	}
	return "", nil
}

func (f *fakeRouter) ask(r router.Request) router.Reply { return f.Handle(f.t.Context(), r) }

func (f *fakeRouter) expect(ours ...string) {
	f.t.Helper()
	if len(f.rules) < 2 || !strings.HasPrefix(f.rules[0], "1310") || !strings.HasPrefix(f.rules[1], "2001") {
		f.t.Fatalf("someone else's rules changed: %v", f.rules)
	}
	if !slices.Equal(f.rules[2:], ours) {
		f.t.Fatalf("rules %v, want %v", f.rules[2:], ours)
	}
}

func TestRoute(t *testing.T) {
	f := newRouter(t)
	if r := f.ask(router.Request{Op: router.OpRoute, Device: "192.0.2.5", Link: "two"}); r.Error != "" || !r.Routes["192.0.2.5"].Active {
		t.Fatalf("%+v", r)
	}
	f.expect("1500: from 192.0.2.5 lookup 2")
	f.ask(router.Request{Op: router.OpRoute, Device: "192.0.2.5", Link: "one"})
	f.expect("1500: from 192.0.2.5 lookup 1")
	if !slices.Equal(f.flushed, []string{"192.0.2.5", "192.0.2.5"}) {
		t.Fatalf("flushed %v", f.flushed)
	}
	if err := f.Reconcile(t.Context()); err != nil || len(f.flushed) != 2 {
		t.Fatal("changed something that was right", err)
	}
	f.ask(router.Request{Op: router.OpRoute, Device: "192.0.2.5", Link: router.Auto})
	f.expect()
}

func TestRefuses(t *testing.T) {
	f := newRouter(t)
	for _, r := range []router.Request{
		{Op: router.OpRoute, Device: "192.0.2.9", Link: "two"},             // not reserved
		{Op: router.OpRoute, Device: "198.51.100.1", Link: "two"},          // not ours
		{Op: router.OpRoute, Device: "192.0.2.5 lookup main", Link: "two"}, // not an address
		{Op: router.OpRoute, Device: "192.0.2.5", Link: "three"},
		{Op: "reboot"},
	} {
		if f.ask(r).Error == "" {
			t.Errorf("accepted %+v", r)
		}
	}
	f.expect()
}

func TestFollowsLinks(t *testing.T) {
	f := newRouter(t)
	f.ask(router.Request{Op: router.OpRoute, Device: "192.0.2.5", Link: "two"})
	mine := "1500: from 192.0.2.5 lookup 2"

	f.status("wan2", "offline")
	f.Reconcile(t.Context())
	f.expect()
	f.status("wan2", "online")
	f.Reconcile(t.Context())
	f.expect(mine)

	if r := f.ask(router.Request{Op: router.OpReport, Degraded: []string{"two"}}); r.Routes["192.0.2.5"].Active {
		t.Fatal("still uses a degraded link")
	}
	f.expect()
	f.now = f.now.Add(3 * time.Minute) // the agent is gone; its last word doesn't count for ever
	f.Reconcile(t.Context())
	f.expect(mine)

	f.rules = f.rules[:2] // mwan3 restart
	f.Reconcile(t.Context())
	f.expect(mine)

	f.resErr = errors.New("uci is busy")
	f.Reconcile(t.Context())
	f.expect(mine)
	f.resErr = nil
	delete(f.reserved, "192.0.2.5") // the address can now go to another device
	f.Reconcile(t.Context())
	f.expect()
}

func TestSurvivesRestartAndCleansUp(t *testing.T) {
	f := newRouter(t)
	f.ask(router.Request{Op: router.OpRoute, Device: "192.0.2.6", Link: "two"})
	f.rules = append(f.rules, "1500: from 192.0.2.77 lookup 1") // from a helper that crashed
	again := &router.Helper{Host: f.Host, LAN: f.LAN, File: f.File, Links: f.Links, Reserved: f.Reserved}
	again.Load()
	again.Reconcile(t.Context())
	f.expect("1500: from 192.0.2.6 lookup 2")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	again.Run(ctx)
	f.expect()
}

// mwan3track empties STATUS before it writes it.
func TestHalfWrittenStatus(t *testing.T) {
	f := newRouter(t)
	p := f.Host.Path(router.TrackDir + "/wan1/STATUS")
	os.WriteFile(p, nil, 0o644)
	go func() { time.Sleep(3 * time.Millisecond); f.status("wan1", "online") }()
	if s := router.Status(f.Host, f.Links[0]); s != "online" {
		t.Fatal(s)
	}
}
