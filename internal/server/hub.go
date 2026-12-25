// Package server is the control plane: it knows every agent, remembers what they report, and passes on commands.
package server

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Module is the last state one of an agent's modules reported.
type Module struct {
	Data  any    `json:"data,omitempty"` // a pointer to one of wire's states
	Error string `json:"error,omitempty"`
	At    int64  `json:"at"`
}

// Agent is what the control plane knows of a machine. While it is offline, Modules is how it was when last seen.
type Agent struct {
	Name     string            `json:"name"`
	Online   bool              `json:"online"`
	Seen     int64             `json:"seen"`             // when it came online, or was last online
	Reason   string            `json:"reason,omitempty"` // why it is offline: never, lost, stop, suspend, shutdown, reboot
	Version  string            `json:"version,omitempty"`
	Commands []wire.CmdSpec    `json:"commands"`
	Modules  map[string]Module `json:"modules"`
	Usage    map[string]int64  `json:"usage,omitempty"` // bytes this billing month, by link

	conn   *websocket.Conn
	secret string // digest of the token conn came with
	// Each start of an agent is a session. If the one before the last comes back, two machines use one token.
	session, replaced string
	twice             time.Time
	budget            float64
	paidAt            time.Time
}

// An agent may send this many messages at once and then this many a second. An honest one needs one or two.
const (
	burst       = 1500 // a full outbox
	pace        = 20
	arrivalCost = 50 // messages that a connection counts for
)

// spend counts messages and returns how long to wait before going on.
func (a *Agent) spend(now time.Time, messages float64) time.Duration {
	a.budget = max(min(burst, a.budget+now.Sub(a.paidAt).Seconds()*pace)-messages, -60*pace)
	a.paidAt = now
	return time.Duration(max(0, -a.budget) / pace * float64(time.Second))
}

func (a *Agent) command(name string) (wire.CmdSpec, bool) {
	i := slices.IndexFunc(a.Commands, func(c wire.CmdSpec) bool { return c.Name == name })
	if i < 0 {
		return wire.CmdSpec{}, false
	}
	return a.Commands[i], true
}

// Server is the control plane.
type Server struct {
	store *Store
	now   func() time.Time
	conf  Config

	mu       sync.Mutex
	agents   map[string]*Agent
	watchers map[chan []byte]bool // live web pages
	waiting  map[string]chan CommandLog
	means    map[seriesKey]mean
	since    map[string]time.Time // alert condition -> first seen, or first missed once open

	failing map[string]failure // what Run can't do now, by what it is
	targets []*target          // where alerts are sent
}

// Config is what a control plane needs besides its database.
type Config struct {
	Version string
	Ntfy    string // topic URL
	NtfyTok string
	Webhook string
}

// New loads what the store remembers.
func New(store *Store, conf Config) (*Server, error) {
	s := &Server{
		store: store, now: time.Now, conf: conf, agents: map[string]*Agent{}, watchers: map[chan []byte]bool{},
		waiting: map[string]chan CommandLog{}, means: map[seriesKey]mean{}, since: map[string]time.Time{}, failing: map[string]failure{},
	}
	if conf.Ntfy != "" {
		s.targets = append(s.targets, &target{column: "ntfy", send: s.ntfy})
	}
	if conf.Webhook != "" {
		s.targets = append(s.targets, &target{column: "webhook", send: s.webhook})
	}
	return s, s.syncAgents()
}

// syncAgents picks up agents added and removed by the command line, and hangs up on those whose token was replaced.
func (s *Server) syncAgents() error {
	list, err := s.store.Agents()
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	known := map[string]bool{}
	for _, r := range list {
		known[r.Name] = true
		if s.agents[r.Name] == nil {
			reason := r.Reason
			if reason == "" { // wardend stopped while it was online
				reason = "lost"
			}
			a := &Agent{budget: burst, Name: r.Name, Seen: r.Seen, Reason: reason, Version: r.Version, Commands: r.Commands, Modules: r.Modules}
			s.agents[r.Name] = a
			s.tally(a)
			s.tellAgent(a)
		} else if a := s.agents[r.Name]; a.conn != nil && a.secret != r.Secret {
			a.conn.CloseNow()
		}
	}
	for name, a := range s.agents {
		if !known[name] {
			if a.conn != nil {
				a.conn.CloseNow()
			}
			delete(s.agents, name)
			s.tell("removed", name)
		}
	}
	return nil
}

// tell sends a message to every open page. It needs s.mu.
func (s *Server) tell(kind string, data any) {
	if len(s.watchers) == 0 {
		return
	}
	b := sse(kind, data)
	for w := range s.watchers {
		select {
		case w <- b:
		default: // too slow: hang up, and it comes back for a fresh start
			delete(s.watchers, w)
			close(w)
		}
	}
}

func (s *Server) tellAgent(a *Agent) { s.tell("agent", a) }

func sse(kind string, data any) []byte {
	b, err := json.Marshal(data)
	if err != nil {
		log.Printf("encoding %s: %v", kind, err)
		b = []byte("null")
	}
	return fmt.Appendf(nil, "event: %s\ndata: %s\n\n", kind, b)
}

// event records something and shows it. It needs s.mu.
func (s *Server) event(e Event, session string, seq uint64) error {
	fresh, err := s.store.addEvent(&e, session, seq)
	if err != nil {
		return err
	}
	if fresh {
		s.tell("event", e)
	}
	return nil
}

func (s *Server) own(agent, kind string, data map[string]any) {
	b, _ := json.Marshal(data)
	if err := s.event(Event{Agent: agent, At: s.now().UnixMilli(), Kind: kind, Data: b}, "", 0); err != nil {
		log.Printf("event %s: %v", kind, err)
	}
}

// serveAgent is one agent's connection.
func (s *Server) serveAgent(w http.ResponseWriter, r *http.Request) {
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		http.Error(w, "no token", http.StatusUnauthorized)
		return
	}
	name, err := s.store.agentByToken(token)
	if err != nil {
		if !errors.Is(err, ErrNotFound) {
			log.Printf("agent login: %v", err)
			http.Error(w, "internal error", http.StatusInternalServerError)
			return
		}
		http.Error(w, "unknown token", http.StatusUnauthorized)
		return
	}
	wait, ok := s.arrival(name)
	if !ok {
		http.Error(w, "too many connections", http.StatusTooManyRequests)
		return
	}
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{wire.Protocol}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(wire.MaxFrame)
	if c.Subprotocol() != wire.Protocol {
		c.Close(websocket.StatusPolicyViolation, "speak "+wire.Protocol)
		return
	}
	ctx, cancel := context.WithCancel(context.Background()) // r.Context ends when a hijacked handler's server says so
	defer cancel()

	hctx, done := context.WithTimeout(ctx, wire.Wait)
	hello, err := wire.Read(hctx, c)
	done()
	if err != nil || hello.Type != wire.Hello || hello.Session == "" || len(hello.Session) > 64 || wire.CheckCommands(&hello.Commands) != nil {
		c.Close(websocket.StatusPolicyViolation, "expected hello")
		return
	}
	time.Sleep(wait)
	if !s.online(name, digest(token), hello, c) {
		return
	}
	go func() {
		wire.Watch(ctx, c)
		c.CloseNow() // ends the read below
	}()
	reason := "lost"
	for {
		m, err := wire.Read(ctx, c)
		if err != nil {
			break
		}
		if m.Type == wire.Bye {
			if slices.Contains([]string{wire.ByeStop, wire.Suspend, wire.ByeOff, wire.ByeReboot}, m.Reason) {
				reason = m.Reason
			}
			break // hanging up now shows it at once; a machine that stays up after all just reconnects
		}
		wait, err := s.take(name, hello.Session, c, m)
		time.Sleep(wait)
		if err == nil && (m.Type == wire.Event || m.Type == wire.Result) {
			err = wire.Send(ctx, c, wire.Message{Type: wire.Ack, Seq: m.Seq})
		}
		if err != nil {
			log.Printf("%s: %v", name, err)
			break
		}
	}
	s.offline(name, c, reason)
}

// arrival is how long an agent has to wait before it is let in, so that one that keeps reconnecting can't fill the
// record. It is not ok if some of its connections are waiting already: those cost memory.
func (s *Server) arrival(name string) (wait time.Duration, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.agents[name]; a != nil {
		if a.spend(s.now(), 0) > 20*time.Second {
			return 0, false
		}
		return a.spend(s.now(), arrivalCost), true
	}
	return 0, true
}

func (s *Server) online(name, secret string, hello wire.Message, c *websocket.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agents[name]
	if a == nil { // added on the command line a moment ago
		s.mu.Unlock()
		err := s.syncAgents()
		s.mu.Lock()
		if a = s.agents[name]; err != nil || a == nil {
			return false
		}
	}
	now, version := s.now(), wire.Clean(hello.Version, 40)
	if a.conn != nil { // its old connection died and we hadn't noticed yet
		a.conn.CloseNow()
	} else {
		data := map[string]any{"version": version}
		if a.Seen > 0 {
			data["after_s"] = (now.UnixMilli() - a.Seen) / 1000
			data["reason"] = a.Reason
		}
		defer s.own(name, "agent_online", data)
	}
	if !a.Online {
		a.Seen = now.UnixMilli()
	}
	if hello.Session == a.replaced && hello.Session != a.session {
		a.twice = now
	}
	if hello.Session != a.session {
		a.replaced, a.session = a.session, hello.Session
	}
	a.secret = secret
	a.conn, a.Online, a.Reason, a.Version, a.Commands = c, true, "", version, hello.Commands
	// It is about to send all of them anew. One no longer configured must go.
	maps.DeleteFunc(a.Modules, func(name string, _ Module) bool { return !slices.Contains(hello.Modules, name) })
	s.save(a)
	s.tellAgent(a)
	return true
}

func (s *Server) save(a *Agent) {
	if err := s.store.saveAgent(a, s.now()); err != nil {
		log.Printf("saving %s: %v", a.Name, err)
	}
}

func (s *Server) offline(name string, c *websocket.Conn, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agents[name]
	if a == nil || a.conn != c {
		return // removed, or replaced by a newer connection
	}
	a.conn, a.Online, a.Reason, a.Seen = nil, false, reason, s.now().UnixMilli()
	s.save(a)
	s.own(name, "agent_offline", map[string]any{"reason": reason})
	s.tellAgent(a)
}

var kindRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,39}$`)

// take handles one message and says how long to wait before the next. An error drops the connection, and the agent then
// sends again what wasn't acked.
func (s *Server) take(name, session string, c *websocket.Conn, m wire.Message) (time.Duration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.agents[name]
	if a == nil || a.conn != c {
		return 0, errors.New("replaced")
	}
	now := s.now()
	return a.spend(now, 1), s.handle(a, session, m, now)
}

func (s *Server) handle(a *Agent, session string, m wire.Message, now time.Time) error {
	switch m.Type {
	case wire.State:
		if !wire.Known(m.Module) {
			return nil // from a newer agent
		}
		data, err := wire.DecodeState(m.Module, m.Data)
		if err != nil {
			m.Error = "wardend can't use what it reports: " + err.Error()
		}
		next := Module{Data: data, Error: wire.Clean(m.Error, 200),
			At: max(now.UnixMilli(), a.Seen)} // if the clock went back, or all it sends would count as old
		a.Modules[m.Module] = next
		if m.Module == "links" && a.Usage == nil {
			s.tally(a)
			s.tellAgent(a)
			return nil
		}
		s.tell("module", map[string]any{"agent": a.Name, "name": m.Module, "module": next})
	case wire.Event:
		at := now.UnixMilli() - min(max(m.Age, 0), (7*24*time.Hour).Milliseconds())
		if len(m.Data) == 0 {
			m.Data = json.RawMessage("{}")
		}
		// The kinds this server records itself are not for an agent to make up.
		if !kindRE.MatchString(m.Kind) || strings.HasPrefix(m.Kind, "agent_") || strings.HasPrefix(m.Kind, "job_") || len(m.Data) > 1024 || m.Data[0] != '{' {
			return nil // sending it again won't help: let it be acked, so the agent can go on
		}
		return s.event(Event{Agent: a.Name, At: at, Kind: m.Kind, Data: m.Data}, session, m.Seq)
	case wire.Result:
		status, output := OK, m.Output
		if m.Error != "" {
			status, output = Failed, m.Error
		}
		return s.finish(m.ID, a.Name, status, wire.Clean(output, 500))
	}
	return nil // anything else is from a newer agent
}

// finish records a command's outcome. It needs s.mu.
func (s *Server) finish(id, agent, status, output string) error {
	c, err := s.store.finishCommand(id, agent, status, output, s.now().UnixMilli())
	if errors.Is(err, ErrNotFound) {
		return nil // a repeat
	} else if err != nil {
		return err
	}
	if w := s.waiting[id]; w != nil {
		w <- c
		delete(s.waiting, id)
	}
	s.tell("command", c)
	return nil
}

// Refused is an error that is the asker's to fix.
type Refused string

func (r Refused) Error() string { return string(r) }

// ErrOffline means the agent isn't connected, so nothing was sent.
var ErrOffline = errors.New("the agent is offline")

// Do sends a command and waits up to wait for its result. Without one in time it returns the command as Sent, and as Lost
// if the connection broke: part of it may have gone out, so nobody can say that nothing happened.
func (s *Server) Do(ctx context.Context, agent, name string, args map[string]string, by string, wait time.Duration) (CommandLog, error) {
	if args == nil {
		args = map[string]string{}
	}
	c := CommandLog{ID: strings.ToLower(rand.Text()), Agent: agent, Name: name, Args: args, By: by, At: s.now().UnixMilli(), Status: Sent}
	s.mu.Lock()
	a := s.agents[agent]
	var err error
	if a == nil {
		err = ErrNotFound
	} else if a.conn == nil {
		err = ErrOffline
	} else if spec, ok := a.command(name); !ok {
		err = Refused(agent + " has no command " + name)
	} else if bad := spec.Check(args); bad != "" {
		err = Refused(bad)
	} else {
		err = s.store.addCommand(c)
	}
	if err != nil {
		s.mu.Unlock()
		return c, err
	}
	conn, result := a.conn, make(chan CommandLog, 1)
	s.waiting[c.ID] = result
	s.tell("command", c)
	s.mu.Unlock()

	// Not ctx: a page closed right now would take the agent's connection down with it.
	if err := wire.Send(context.WithoutCancel(ctx), conn, wire.Message{Type: wire.Command, ID: c.ID, Name: name, Args: args, At: c.At}); err != nil {
		conn.CloseNow()
		s.mu.Lock()
		err := s.finish(c.ID, agent, Lost, "the connection broke while sending")
		s.mu.Unlock()
		if err != nil {
			log.Printf("command %s: %v", c.ID, err)
		}
	}
	select {
	case c = <-result:
	case <-ctx.Done():
	case <-time.After(wait):
	}
	s.mu.Lock()
	delete(s.waiting, c.ID)
	s.mu.Unlock()
	return c, nil
}

// giveUp marks commands that got no answer.
func (s *Server) giveUp() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	list, err := s.store.unanswered(s.now().Add(-time.Minute).UnixMilli())
	if err != nil {
		return err
	}
	for _, c := range list {
		if err := s.finish(c.ID, c.Agent, Lost, "no answer"); err != nil {
			return err
		}
	}
	return nil
}
