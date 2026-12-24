// Package wire is what agents and the control plane say to each other: one JSON message per WebSocket text frame.
package wire

import (
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
)

// Path is where the control plane accepts agents, and Protocol the WebSocket subprotocol both must name.
const (
	Path     = "/agent"
	Protocol = "warden.v1"
	MaxFrame = 128 << 10
)

// Message types.
const (
	Hello   = "hello"   // agent: who it is and what it can do; always first
	State   = "state"   // agent: one module's current state, sent when it changes and after every connect
	Event   = "event"   // agent: something happened; kept until acked
	Result  = "result"  // agent: a command finished; kept until acked
	Bye     = "bye"     // agent: it is about to go away on purpose, and why
	Ack     = "ack"     // control plane: event or result Seq is stored
	Command = "command" // control plane: run something
)

// Reasons in a Bye.
const (
	ByeStop   = "stop"
	ByeOff    = "shutdown"
	ByeReboot = "reboot"
	// Suspend is also the command. A machine that offers it is one that sleeps, so its silence is no alarm.
	Suspend = "suspend"
)

// Message is every message; Type says which fields count.
type Message struct {
	Type string `json:"type"`

	// Hello. Session is new every time the agent starts: with Seq it identifies an event or result for good.
	Session  string    `json:"session,omitempty"`
	Modules  []string  `json:"modules,omitempty"`
	Version  string    `json:"version,omitempty"`
	Commands []CmdSpec `json:"commands,omitempty"`

	// State
	Module string          `json:"module,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	Error  string          `json:"error,omitempty"` // State: why Data is old. Result: why the command failed.

	// Event and Result
	Seq  uint64 `json:"seq,omitempty"`
	Age  int64  `json:"age,omitempty"` // ms since it happened; the agent's clock may be wrong, so it sends no time
	Kind string `json:"kind,omitempty"`

	// Command and Result
	ID     string            `json:"id,omitempty"`
	Name   string            `json:"name,omitempty"`
	Args   map[string]string `json:"args,omitempty"`
	Output string            `json:"output,omitempty"`
	At     int64             `json:"at,omitempty"` // Command: when it was given, epoch ms

	// Bye
	Reason string `json:"reason,omitempty"`
}

// CmdSpec describes a command an agent offers.
type CmdSpec struct {
	Name string    `json:"name"`
	Args []ArgSpec `json:"args,omitempty"`
}

// ArgSpec is one required argument. Options, if any, is every value it takes.
type ArgSpec struct {
	Name    string   `json:"name"`
	Options []string `json:"options,omitempty"`
}

var name = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,30}$`)

// ValidName reports whether s can name an agent, a user, a link or a machine.
func ValidName(s string) bool { return name.MatchString(s) }

// CheckCommands tidies what an agent offers and reports whether it may: at most 32, and no name twice.
func CheckCommands(list *[]CmdSpec) error {
	if err := Tidy(list); err != nil {
		return err
	}
	if len(*list) > 32 {
		return errors.New("too many commands")
	}
	seen := map[string]bool{}
	twice := func(kind, name string) bool {
		was := seen[kind+" "+name]
		seen[kind+" "+name] = true
		return was
	}
	for _, c := range *list {
		bad := twice("", c.Name)
		for _, a := range c.Args {
			bad = bad || twice(c.Name, a.Name)
			for _, o := range a.Options {
				bad = bad || twice(c.Name+" "+a.Name, o)
			}
		}
		if bad {
			return errors.New("something twice in command " + strconv.Quote(c.Name))
		}
	}
	return nil
}

// Check validates args against the spec and returns what is wrong, or "".
func (c CmdSpec) Check(args map[string]string) string {
	for _, a := range c.Args {
		v, ok := args[a.Name]
		if !ok || v == "" || len(v) > 64 {
			return "bad or missing argument " + a.Name
		}
		if len(a.Options) > 0 && !slices.Contains(a.Options, v) {
			return "unknown " + a.Name + " " + v
		}
	}
	if len(args) != len(c.Args) {
		return "unexpected argument"
	}
	return ""
}
