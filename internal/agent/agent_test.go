package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

type fake struct {
	ran  int
	poll func() (any, error)
}

func (f *fake) Name() string                      { return "fake" }
func (f *fake) Every() time.Duration              { return time.Millisecond }
func (f *fake) Poll(context.Context) (any, error) { return f.poll() }
func (f *fake) Commands() []Command {
	return []Command{
		{CmdSpec: wire.CmdSpec{Name: "go", Args: []wire.ArgSpec{{Name: "to", Options: []string{"a", "b"}}}},
			Run: func(context.Context, map[string]string) (string, error) { f.ran++; return "went", nil }},
		{CmdSpec: wire.CmdSpec{Name: "break"}, Run: func(context.Context, map[string]string) (string, error) { panic("ouch") }},
	}
}

func newFake(t *testing.T) (*Agent, *fake) {
	t.Helper()
	f := &fake{poll: func() (any, error) { return 1, nil }}
	a := New("test", time.Now)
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
		{Name: "nope"}, {Name: "go"}, {Name: "break"},
		{Name: "go", Args: map[string]string{"to": "c"}},
		{Name: "go", Args: map[string]string{"to": "a", "extra": "x"}},
	} {
		m.ID = string(rune('a' + i))
		a.handle(t.Context(), m)
		if got := a.outbox[i]; got.ID != m.ID || got.Error == "" {
			t.Errorf("%+v: result %+v", m, got)
		}
	}
	if f.ran != 0 {
		t.Error("a bad command ran")
	}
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
