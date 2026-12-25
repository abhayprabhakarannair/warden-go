package modules

import (
	"bytes"
	"context"
	"net"
	"sync"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Machine is something on the LAN that can be woken.
type Machine struct {
	Name string `json:"name"`
	MAC  string `json:"mac"`
	IP   string `json:"ip"`
}

// Wake sends Wake-on-LAN packets and tells by ping whether machines are on.
type Wake struct {
	Host      *house.Host
	Emit      Emit
	Broadcast string
	Machines  []Machine

	seen map[string]*power
	boot time.Time // by the clock
}

const (
	missesToOff = 3 // consecutive
	wakeLimit   = 3 * time.Minute
	goingDown   = 10 * time.Second // how long a machine may still answer after it was told to sleep
)

type power struct {
	state   string // "on", "off"; "" until the first ping
	since   time.Time
	misses  int
	waking  time.Time // zero unless a wake is pending
	wasDown bool      // since the wake, or before it
}

func (w *Wake) Name() string { return "wake" }

func (w *Wake) Every() time.Duration {
	for _, p := range w.seen {
		if !p.waking.IsZero() {
			return time.Second
		}
	}
	return 5 * time.Second
}

func (w *Wake) Commands() []agent.Command {
	var names []string
	for _, m := range w.Machines {
		names = append(names, m.Name)
	}
	return []agent.Command{{
		CmdSpec: wire.CmdSpec{Name: "wake", Args: []wire.ArgSpec{{Name: "machine", Options: names}}},
		Run:     w.wake,
	}}
}

// wake always sends, even to a machine that looks on: ping lags by up to three polls.
func (w *Wake) wake(_ context.Context, args map[string]string) (string, error) {
	for _, m := range w.Machines {
		if m.Name != args["machine"] {
			continue
		}
		mac, err := net.ParseMAC(m.MAC)
		if err != nil {
			return "", err
		}
		packet := append(bytes.Repeat([]byte{0xff}, 6), bytes.Repeat(mac, 16)...)
		if err := w.Host.Send(w.Broadcast, packet); err != nil {
			return "", err
		}
		p := w.power(m.Name)
		p.waking, p.wasDown = w.now(), p.state != "on"
	}
	return "wake packet sent to " + args["machine"], nil
}

// now is the time by the clock alone: with Go's monotonic reading in it, a clock that was set would go unnoticed.
func (w *Wake) now() time.Time { return w.Host.Now().Round(0) }

func (w *Wake) power(name string) *power {
	if w.seen == nil {
		w.seen = map[string]*power{}
	}
	if w.seen[name] == nil {
		w.seen[name] = &power{}
	}
	return w.seen[name]
}

func (w *Wake) Poll(ctx context.Context) (any, error) {
	replies := make([]bool, len(w.Machines))
	errs := make([]error, len(w.Machines))
	var wg sync.WaitGroup
	for i, m := range w.Machines {
		wg.Go(func() { replies[i], errs[i] = w.Host.Ping(ctx, m.IP) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return nil, err // judging from a broken ping would turn every machine off
		}
	}
	out := []wire.Machine{}
	now := w.now()
	// A router without a battery wakes up in the past, until it asks the network what time it is.
	boot := now.Add(-w.Host.Uptime())
	if jump := boot.Sub(w.boot); w.boot.IsZero() {
		w.boot = boot
	} else if jump.Abs() > time.Minute {
		for _, p := range w.seen {
			p.since = p.since.Add(jump)
			if !p.waking.IsZero() {
				p.waking = p.waking.Add(jump)
			}
		}
		w.boot = boot
	}
	for i, m := range w.Machines {
		p := w.power(m.Name)
		w.judge(m.Name, p, replies[i], now)
		s := wire.Machine{Name: m.Name, Power: p.state, Since: p.since.UnixMilli()}
		if !p.waking.IsZero() {
			s.Power, s.Since = "waking", p.waking.UnixMilli()
		}
		out = append(out, s)
	}
	return wire.Wake{Machines: out}, nil
}

func (w *Wake) judge(name string, p *power, replied bool, now time.Time) {
	turn := func(state string) {
		p.state, p.since = state, now
	}
	if replied {
		p.misses = 0
		cameBack := p.state == "off"
		if p.state != "on" {
			turn("on")
		}
		switch {
		case !p.waking.IsZero() && !p.wasDown && now.Sub(p.waking) < goingDown:
			// Not proof that it was on all along: it may be on its way to sleep.
		case !p.waking.IsZero():
			// A machine that answered before the wake and ever since was never off: nothing happened.
			if p.wasDown {
				w.Emit("machine_on", map[string]any{"machine": name, "after_s": int(now.Sub(p.waking).Seconds())})
			}
			p.waking = time.Time{}
		case cameBack:
			w.Emit("machine_on", map[string]any{"machine": name})
		}
		return
	}
	p.misses++
	p.wasDown = p.wasDown || !p.waking.IsZero()
	if p.state == "" {
		turn("off")
	} else if p.state == "on" && p.misses >= missesToOff {
		turn("off")
		if p.waking.IsZero() {
			w.Emit("machine_off", map[string]any{"machine": name})
		}
	}
	if !p.waking.IsZero() && now.Sub(p.waking) >= wakeLimit {
		p.waking = time.Time{}
		w.Emit("wake_failed", map[string]any{"machine": name, "after_s": int(wakeLimit.Seconds())})
	}
}
