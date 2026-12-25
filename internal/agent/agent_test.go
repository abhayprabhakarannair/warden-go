package agent

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
	"github.com/coder/websocket"
)

type fake struct {
	ran    int
	poll   func() (any, error)
	now    time.Time
	uptime func(time.Duration)
	after  int
}

func (f *fake) Name() string                      { return "fake" }
func (f *fake) Every() time.Duration              { return time.Millisecond }
func (f *fake) Poll(context.Context) (any, error) { return f.poll() }
func (f *fake) Commands() []Command {
	return []Command{
		{CmdSpec: wire.CmdSpec{Name: "go", Args: []wire.ArgSpec{{Name: "to", Options: []string{"a", "b"}}}},
			Run: func(context.Context, map[string]string) (string, error) { f.ran++; return "went", nil }},
		{CmdSpec: wire.CmdSpec{Name: "off"}, Run: func(context.Context, map[string]string) (string, error) { return "", nil },
			After: func(context.Context) { f.after++ }},
		{CmdSpec: wire.CmdSpec{Name: "break"}, Run: func(context.Context, map[string]string) (string, error) { panic("ouch") }},
	}
}

func newFake(t *testing.T) (*Agent, *fake) {
	t.Helper()
	f := &fake{poll: func() (any, error) { return 1, nil }}
	f.now = time.Now()
	host := &house.Host{Root: t.TempDir(), Now: func() time.Time { return f.now }}
	f.uptime = func(d time.Duration) {
		os.MkdirAll(host.Path("/proc"), 0o755)
		os.WriteFile(host.Path("/proc/uptime"), fmt.Appendf(nil, "%.2f 1.00\n", d.Seconds()), 0o644)
	}
	f.uptime(time.Hour)
	a := New("test", host)
	if err := a.Add(f); err != nil {
		t.Fatal(err)
	}
	return a, f
}

func TestCommandRunsOnce(t *testing.T) {
	a, f := newFake(t)
	m := wire.Message{ID: "1", Name: "go", Args: map[string]string{"to": "a"}}
	a.handle(t.Context(), m)
	a.handle(t.Context(), m)
	if f.ran != 1 || len(a.outbox) != 1 || a.outbox[0].Output != "went" {
		t.Fatalf("ran %d times, outbox %+v", f.ran, a.outbox)
	}
}

func TestBadCommandsFail(t *testing.T) {
	a, f := newFake(t)
	for i, m := range []wire.Message{
		{Name: "nope" + strings.Repeat("x", 100_000)}, {Name: "go"}, {Name: "break"},
		{Name: "go", Args: map[string]string{"to": "c"}},
		{Name: "go", Args: map[string]string{"to": "a", "extra": "x"}},
	} {
		m.ID = string(rune('a' + i))
		a.handle(t.Context(), m)
		if got := a.outbox[i]; got.ID != m.ID || got.Error == "" || len(got.Error) > 1000 {
			t.Errorf("%+v: result %+v", m, got)
		}
	}
	if f.ran != 0 {
		t.Error("a bad command ran")
	}
}

func TestCommandsKeepTheirOrder(t *testing.T) {
	a, _ := newFake(t)
	for i := range 100 {
		a.obey(t.Context(), wire.Message{ID: fmt.Sprint(i), Name: "go", Args: map[string]string{"to": "a"}})
	}
	<-a.turn
	for i, r := range a.outbox {
		if r.ID != fmt.Sprint(i) {
			t.Fatalf("result %d is of command %s", i, r.ID)
		}
	}
}

// A machine that was frozen reads what lay in its buffers once it thaws.
func TestLateShutdownIsRefused(t *testing.T) {
	a, f := newFake(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel() // nobody will ack, so don't wait for it
	for i, c := range []struct {
		late time.Duration
		want int
	}{{time.Second, 1}, {2 * time.Minute, 1}, {-2 * time.Minute, 1}, {30 * time.Second, 2}} {
		a.handle(ctx, wire.Message{ID: fmt.Sprint(i), Name: "off", At: f.now.Add(-c.late).UnixMilli()})
		if f.after != c.want {
			t.Fatalf("%s late: ran %d times, want %d", c.late, f.after, c.want)
		}
	}
	a.handle(ctx, wire.Message{ID: "x", Name: "go", Args: map[string]string{"to": "a"}, At: 1}) // harmless ones may be late
	if f.ran != 1 {
		t.Fatal("refused a harmless command")
	}
}

// What happened while cut off arrives with the time it happened, by the machine's uptime: its clock may be wrong.
func TestAge(t *testing.T) {
	a, f := newFake(t)
	a.Emit("x", nil)
	f.uptime(time.Hour + 90*time.Second)
	got := make(chan wire.Message, 9)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
		for err == nil {
			var m wire.Message
			if m, err = wire.Read(r.Context(), c); err == nil {
				got <- m
			}
		}
	}))
	defer s.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go a.Connect(ctx, Server{URL: s.URL, Token: "x"})
	for {
		select {
		case m := <-got:
			if m.Type == wire.Event {
				if m.Age != 90_000 {
					t.Fatal(m.Age)
				}
				return
			}
		case <-time.After(10 * time.Second):
			t.Fatal("no event")
		}
	}
}

// What the parts do alone, together: commands run in the order they came, and after a goodbye it stays away.
func TestConnection(t *testing.T) {
	a, _ := newFake(t)
	const n = 100
	order, came := make(chan string, n), make(chan bool, 9)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		came <- true
		for i := range n {
			wire.Send(r.Context(), c, wire.Message{Type: wire.Command, ID: fmt.Sprint(i), Name: "go", Args: map[string]string{"to": "a"}})
		}
		for {
			m, err := wire.Read(r.Context(), c)
			if err != nil || m.Type == wire.Bye {
				return
			}
			if m.Type == wire.Result {
				order <- m.ID
			}
		}
	}))
	defer s.Close()
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	go a.Connect(ctx, Server{URL: s.URL, Token: "x"})
	<-came
	for i := range n {
		if id := <-order; id != fmt.Sprint(i) {
			t.Fatalf("result %d is of command %s", i, id)
		}
	}
	a.Leave(wire.ByeOff)
	select {
	case <-came:
		t.Fatal("online again for its last second")
	case <-time.After(2 * time.Second): // without a goodbye it takes one at most
	}
}

// After its goodbye a machine stays away until it has slept, or for ten seconds if it doesn't.
func TestGoodbyeSettles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := New("test", house.Real())
		took := func(wake time.Duration) time.Duration {
			a.mu.Lock()
			a.bye = wire.ByeOff
			a.mu.Unlock()
			if wake > 0 {
				time.AfterFunc(wake, func() { a.Leave("") })
			}
			began := time.Now()
			a.settle(t.Context())
			if a.bye != "" {
				t.Fatal("still leaving")
			}
			return time.Since(began)
		}
		if d := took(3 * time.Second); d != 3*time.Second {
			t.Fatal(d)
		}
		if d := took(0); d != 10*time.Second {
			t.Fatal(d)
		}
	})
}

func TestOutboxKeepsUntilAcked(t *testing.T) {
	a, _ := newFake(t)
	for range 3 {
		a.Emit("x", nil)
	}
	a.ack(2)
	if len(a.outbox) != 1 || a.outbox[0].Seq != 3 {
		t.Fatalf("outbox %+v", a.outbox)
	}
	for range maxOutbox + 5 {
		a.Emit("x", nil)
	}
	if len(a.outbox) != maxOutbox || a.outbox[maxOutbox-1].Seq != maxOutbox+8 {
		t.Fatalf("%d kept, last %d: the oldest should go first", len(a.outbox), a.outbox[len(a.outbox)-1].Seq)
	}
}

func TestFailedPollKeepsLastState(t *testing.T) {
	a, f := newFake(t)
	r := a.modules[0]
	a.poll(t.Context(), r)
	f.poll = func() (any, error) { return nil, errors.New("gone") }
	a.poll(t.Context(), r)
	if s := a.states["fake"]; string(s.Data) != "1" || s.Error != "gone" {
		t.Fatalf("state %+v", s)
	}
	f.poll = func() (any, error) { panic("ouch") }
	a.poll(t.Context(), r)
	if s := a.states["fake"]; string(s.Data) != "1" || s.Error != "panic: ouch" {
		t.Fatalf("state %+v", s)
	}
	f.poll = func() (any, error) { return 2, nil }
	a.poll(t.Context(), r)
	if s := a.states["fake"]; string(s.Data) != "2" || s.Error != "" {
		t.Fatalf("state %+v", s)
	}
}

func TestTokenNeverSentInTheClear(t *testing.T) {
	for url, ok := range map[string]bool{
		"https://warden.example": true, "http://127.0.0.1:1": true, "http://localhost:1": true, "http://[::1]:1": true,
		"http://192.0.2.1": false, "http://warden.example": false, "ftp://x": false, "warden.example": false, "": false,
	} {
		if _, _, err := (Server{URL: url}).dialer(); (err == nil) != ok {
			t.Errorf("%q: %v", url, err)
		}
	}
}

func TestTooMuchStateIsNotSent(t *testing.T) {
	a, f := newFake(t)
	a.poll(t.Context(), a.modules[0])
	f.poll = func() (any, error) { return strings.Repeat("x", wire.MaxState), nil }
	a.poll(t.Context(), a.modules[0])
	if s := a.states["fake"]; string(s.Data) != "1" || s.Error == "" {
		t.Fatalf("%.80s %q", s.Data, s.Error)
	}
}
