package modules

import (
	"context"
	"errors"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Power turns this machine off, restarts it or puts it to sleep, through systemd.
type Power struct {
	Host   *house.Host
	Emit   Emit
	Leave  func(reason string)
	DryRun bool
	Awake  bool // it is meant to be always on, so it can't be put to sleep
}

func (p *Power) Name() string                      { return "power" }
func (p *Power) Every() time.Duration              { return time.Hour }
func (p *Power) Poll(context.Context) (any, error) { return wire.Power{}, nil }

func (p *Power) Commands() []agent.Command {
	list := []agent.Command{p.command(wire.ByeReboot, "reboot"), p.command(wire.ByeOff, "poweroff")}
	if !p.Awake {
		list = append(list, p.command(wire.Suspend, "suspend"))
	}
	return list
}

func (p *Power) command(name, verb string) agent.Command {
	return agent.Command{
		CmdSpec: wire.CmdSpec{Name: name},
		Run: func(context.Context, map[string]string) (string, error) {
			if p.DryRun {
				return "", errors.New("nothing done: this is a dry run (dry_run in its configuration)")
			}
			return verb + " requested", nil
		},
		After: func(ctx context.Context) {
			p.Leave(name)
			time.Sleep(300 * time.Millisecond) // for the goodbye to go out; losing it only costs the reason
			// Nobody may be at the machine to clear an inhibitor, so none is asked.
			if _, err := p.Host.Run(ctx, "systemctl", verb, "--check-inhibitors=no"); err != nil {
				p.Leave("")
				p.Emit("power_failed", map[string]any{"action": name, "error": house.Cut(err.Error())})
			}
		},
	}
}
