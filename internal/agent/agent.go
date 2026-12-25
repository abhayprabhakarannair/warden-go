// Package agent runs modules on a machine and keeps the control plane up to date about them.
//
// The agent only ever dials out. State is sent when it changes and again after every connect, so losing some is
// harmless. Events and command results are different: they are kept, in order, until the control plane confirms it
// has stored them, because the interesting ones (a link going down) happen exactly when the connection breaks.
package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"sync"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Module is one thing the agent watches. Poll, Every and commands never run at the same time for one module.
type Module interface {
	Name() string
	Every() time.Duration
	// Poll returns the module's state, to be sent as JSON. An error leaves the last state in place, marked with it;
	// returning both sends both.
	Poll(ctx context.Context) (any, error)
}

// Commander is a module that can also do things.
type Commander interface {
	Commands() []Command
}

// Command is something a module can do.
type Command struct {
	wire.CmdSpec
	// Run returns a short line for the person who asked.
	Run func(ctx context.Context, args map[string]string) (string, error)
	// After, if set, runs once the result has been handed over: for commands the machine doesn't survive.
	After func(ctx context.Context)
}

// maxOutbox bounds what is kept while the control plane can't be reached; the oldest events go first.
const maxOutbox = 1000

// Agent is safe for concurrent use.
type Agent struct {
	version, session string
	host             *house.Host
	modules          []*runner
	commands         map[string]bound

	mu     sync.Mutex
	states map[string]wire.Message // last state per module
	outbox []queued                // events and results not yet acked, by Seq
	seq    uint64
	done   map[string]bool // command ids seen, so that a repeat never runs twice
	doneQ  []string
	turn   chan struct{} // closed when the last command that came has run
	wake   chan struct{} // closed and replaced when there is something new to send
	bye    string        // set when leaving on purpose
}

type queued struct {
	wire.Message
	born time.Duration // uptime, which unlike the clock neither jumps nor stops while the machine sleeps
}

type runner struct {
	Module
	mu   sync.Mutex
	kick chan struct{}
}

type bound struct {
	Command
	on *runner
}

// New makes an agent with no modules.
func New(version string, host *house.Host) *Agent {
	return &Agent{
		version: version, session: rand.Text(), host: host,
		commands: map[string]bound{}, states: map[string]wire.Message{}, done: map[string]bool{},
		wake: make(chan struct{}),
	}
}

// Add registers a module; two commands with one name are a programming or configuration error.
func (a *Agent) Add(m Module) error {
	r := &runner{Module: m, kick: make(chan struct{}, 1)}
	if c, ok := m.(Commander); ok {
		for _, cmd := range c.Commands() {
			if _, taken := a.commands[cmd.Name]; taken {
				return fmt.Errorf("module %s: command %s already exists", m.Name(), cmd.Name)
			}
			a.commands[cmd.Name] = bound{cmd, r}
		}
	}
	a.modules = append(a.modules, r)
	return nil
}

// Emit records an event.
func (a *Agent) Emit(kind string, data map[string]any) {
	b, err := json.Marshal(data)
	if err != nil {
		log.Printf("event %s: %v", kind, err)
		return
	}
	a.enqueue(wire.Message{Type: wire.Event, Kind: kind, Data: b})
}

func (a *Agent) enqueue(m wire.Message) uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.seq++
	m.Seq = a.seq
	a.outbox = append(a.outbox, queued{m, a.host.Uptime()})
	if len(a.outbox) > maxOutbox {
		a.outbox = a.outbox[1:]
	}
	a.notify()
	return m.Seq
}

// notify needs a.mu.
func (a *Agent) notify() {
	close(a.wake)
	a.wake = make(chan struct{})
}

// Run polls every module until ctx ends.
func (a *Agent) Run(ctx context.Context) {
	var wg sync.WaitGroup
	for _, r := range a.modules {
		wg.Go(func() {
			lastErr := ""
			for {
				err := a.poll(ctx, r)
				if err != nil && err.Error() != lastErr {
					log.Printf("%s: %v", r.Name(), err)
					lastErr = err.Error()
				} else if err == nil {
					lastErr = ""
				}
				r.mu.Lock()
				next := r.Every()
				r.mu.Unlock()
				select {
				case <-ctx.Done():
					return
				case <-r.kick:
				case <-time.After(next):
				}
			}
		})
	}
	wg.Wait()
}

func (a *Agent) poll(ctx context.Context, r *runner) (err error) {
	// A module that panics is a bug in that module, not a reason to lose sight of the whole machine.
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("panic: %v", p)
			a.setState(r.Name(), nil, err)
		}
	}()
	state, err := func() (any, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		return r.Poll(ctx)
	}()
	if ctx.Err() != nil {
		return nil
	}
	a.setState(r.Name(), state, err)
	return err
}

func (a *Agent) setState(module string, state any, pollErr error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	was, had := a.states[module]
	m := wire.Message{Type: wire.State, Module: module, Data: was.Data}
	if state != nil {
		b, err := json.Marshal(state)
		if err == nil && len(b) > wire.MaxState {
			err = errors.New("too much to report")
		}
		if err != nil {
			pollErr = err
		} else {
			m.Data = b
		}
	}
	if pollErr != nil {
		m.Error = house.Cut(pollErr.Error())
	}
	if had && m.Error == was.Error && bytes.Equal(m.Data, was.Data) {
		return
	}
	a.states[module] = m
	a.notify()
}

// obey runs a command once those that came before it have: the last word on a route must be the one said last.
func (a *Agent) obey(ctx context.Context, m wire.Message) {
	done := make(chan struct{})
	a.mu.Lock()
	before := a.turn
	a.turn = done
	a.mu.Unlock()
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		a.handle(ctx, m)
	}()
}

// handle runs a command from the control plane. An id is run at most once, whatever the network does.
func (a *Agent) handle(ctx context.Context, m wire.Message) {
	a.mu.Lock()
	if m.ID == "" || len(m.ID) > 64 || a.done[m.ID] {
		a.mu.Unlock()
		return
	}
	a.done[m.ID] = true
	a.doneQ = append(a.doneQ, m.ID)
	if len(a.doneQ) > 256 {
		delete(a.done, a.doneQ[0])
		a.doneQ = a.doneQ[1:]
	}
	a.mu.Unlock()

	c, ok := a.commands[m.Name]
	result := wire.Message{Type: wire.Result, ID: m.ID}
	if !ok {
		result.Error = "unknown command " + house.Cut(m.Name)
	} else if bad := c.Check(m.Args); bad != "" {
		result.Error = bad
	} else if late := a.host.Now().Sub(time.UnixMilli(m.At)); c.After != nil && late.Abs() > time.Minute {
		// It lay in a buffer while this machine slept, and nobody wants last night's shutdown now.
		result.Error = fmt.Sprintf("came %s late, or this machine's clock is wrong", late.Round(time.Second))
	} else {
		result.Output, result.Error = c.exec(ctx, m.Args)
	}
	seq := a.enqueue(result)
	if !ok {
		return
	}
	select { // show what the command changed now, not at the next poll
	case c.on.kick <- struct{}{}:
	default:
	}
	if c.After != nil && result.Error == "" {
		a.waitAcked(ctx, seq, 3*time.Second)
		c.After(ctx)
	}
}

func (c bound) exec(ctx context.Context, args map[string]string) (out, failed string) {
	defer func() {
		if p := recover(); p != nil {
			out, failed = "", fmt.Sprintf("panic: %v", p)
		}
	}()
	c.on.mu.Lock()
	defer c.on.mu.Unlock()
	out, err := c.Run(ctx, args)
	if err != nil {
		return "", house.Cut(err.Error())
	}
	return out, ""
}

func (a *Agent) waitAcked(ctx context.Context, seq uint64, limit time.Duration) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	for {
		a.mu.Lock()
		acked, wake := len(a.outbox) == 0 || a.outbox[0].Seq > seq, a.wake
		a.mu.Unlock()
		if acked {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-wake:
		}
	}
}

func (a *Agent) ack(seq uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for len(a.outbox) > 0 && a.outbox[0].Seq <= seq {
		a.outbox = a.outbox[1:]
	}
	a.notify()
}

// Leave tells the control plane why this machine is about to go quiet, so it isn't taken for a fault. An empty reason
// takes it back.
func (a *Agent) Leave(reason string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.bye = reason
	a.notify()
}

func (a *Agent) hello() wire.Message {
	m := wire.Message{Type: wire.Hello, Session: a.session, Version: a.version}
	for _, r := range a.modules {
		m.Modules = append(m.Modules, r.Name())
		if c, ok := r.Module.(Commander); ok {
			for _, cmd := range c.Commands() {
				m.Commands = append(m.Commands, cmd.CmdSpec)
			}
		}
	}
	return m
}

// Round keeps n decimals.
func Round(v float64, n int) float64 {
	p := math.Pow10(n)
	return math.Round(v*p) / p
}
