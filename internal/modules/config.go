package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"strings"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/router"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Config is the agent's configuration file. A module runs if its section is there. Nothing in it is secret; secrets
// are in files it names. The control plane can't change it: a machine decides for itself what may be done to it.
type Config struct {
	Server    string `json:"server"`
	TokenFile string `json:"token_file"`
	CAFile    string `json:"ca_file"`

	System *struct {
		Disks []string `json:"disks"`
	} `json:"system"`
	Sensors *struct{} `json:"sensors"`
	Power   *struct {
		DryRun   bool `json:"dry_run"`
		AlwaysOn bool `json:"always_on"` // can't be put to sleep, and its silence is an alert
	} `json:"power"`
	UPS *struct {
		Name string `json:"name"`
		Addr string `json:"addr"`
	} `json:"ups"`
	Wake *struct {
		Broadcast string    `json:"broadcast"`
		Machines  []Machine `json:"machines"`
	} `json:"wake"`
	Links *struct {
		Links  []router.Link     `json:"links"`
		Prefer map[string]string `json:"prefer"`
		Helper string            `json:"helper"` // socket of `warden helper`; without it devices can't be moved
	} `json:"links"`
	Devices *struct {
		LAN string `json:"lan"`
		AP  *struct {
			URL          string `json:"url"`
			User         string `json:"user"`
			PasswordFile string `json:"password_file"`
		} `json:"access_point"`
	} `json:"devices"`
	Adblock *struct{} `json:"adblock"`
}

// Load reads and checks a configuration file.
func Load(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields() // a misspelt section would silently not run
	var c Config
	if err := d.Decode(&c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) check() error {
	if c.Wake != nil {
		if !isIPv4(c.Wake.Broadcast) {
			return fmt.Errorf("wake: broadcast %q is not an IPv4 address", c.Wake.Broadcast)
		}
		seen := map[string]bool{}
		for _, m := range c.Wake.Machines {
			if !wire.ValidName(m.Name) || seen[m.Name] {
				return fmt.Errorf("wake: machine name %q is invalid or used twice", m.Name)
			}
			seen[m.Name] = true
			if mac, err := net.ParseMAC(m.MAC); err != nil || len(mac) != 6 {
				return fmt.Errorf("wake: %s: %q is not a MAC address", m.Name, m.MAC)
			}
			if !isIPv4(m.IP) {
				return fmt.Errorf("wake: %s: %q is not an IPv4 address", m.Name, m.IP)
			}
		}
		if len(seen) == 0 {
			return errors.New("wake: no machines")
		}
	}
	if c.Links != nil {
		seen := map[string]bool{router.Auto: true}
		for _, l := range c.Links.Links {
			if !wire.ValidName(l.Name) || seen[l.Name] {
				return fmt.Errorf("links: name %q is invalid or used twice", l.Name)
			}
			seen[l.Name] = true
			for _, p := range []string{l.Interface, l.Device} { // both become part of a path
				if p == "" || len(p) > 15 || strings.ContainsAny(p, "/. *?[\\") {
					return fmt.Errorf("links: %s: bad interface or device %q", l.Name, p)
				}
			}
			if l.CapGB < 0 || l.CycleDay < 0 || l.CycleDay > 28 {
				return fmt.Errorf("links: %s: cap_gb can't be negative and cycle_day must be 1 to 28", l.Name)
			}
		}
		if len(seen) == 1 {
			return errors.New("links: no links")
		}
		if !ValidPreference(c.Links.Prefer, c.Links.Links) {
			return errors.New("links: prefer must map addresses to links listed here")
		}
	}
	if c.Devices != nil {
		if p, err := netip.ParsePrefix(c.Devices.LAN); err != nil || !p.Addr().Is4() {
			return fmt.Errorf("devices: lan %q is not an IPv4 network", c.Devices.LAN)
		}
	}
	if c.UPS != nil && (c.UPS.Name == "" || strings.ContainsAny(c.UPS.Name, " \r\n") || c.UPS.Addr == "") {
		return errors.New("ups: name and addr are required")
	}
	return nil
}

func isIPv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4()
}

// Secret reads a one-line file.
func Secret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	s := strings.TrimSpace(string(b))
	if s == "" {
		return "", errors.New(path + " is empty")
	}
	return s, nil
}

// CheckSecrets reports secrets that can't be read. The agent runs without the access point's; its module then says so.
func (c *Config) CheckSecrets() error {
	files := []string{c.TokenFile}
	if c.Devices != nil && c.Devices.AP != nil {
		files = append(files, c.Devices.AP.PasswordFile)
	}
	var errs error
	for _, f := range files {
		_, err := Secret(f)
		errs = errors.Join(errs, err)
	}
	return errs
}

// FromHelper gets the reservations from the router helper.
func FromHelper(ask func(router.Request) (router.Reply, error)) func(context.Context) (map[string]string, error) {
	return func(context.Context) (map[string]string, error) {
		r, err := ask(router.Request{Op: router.OpReserved})
		return r.Reserved, err
	}
}

// Build adds the configured modules to a.
func (c *Config) Build(a *agent.Agent, h *house.Host) error {
	var list []agent.Module
	if c.System != nil {
		list = append(list, &System{Host: h, Disks: c.System.Disks})
	}
	if c.Links != nil {
		m := &Links{Host: h, Emit: a.Emit, Links: c.Links.Links, Prefer: c.Links.Prefer}
		if c.Links.Helper != "" {
			m.Helper = router.Client(c.Links.Helper)
		}
		list = append(list, m)
	}
	if c.Devices != nil {
		m := &Devices{Host: h, Emit: a.Emit, LAN: netip.MustParsePrefix(c.Devices.LAN)}
		m.Reserved = func(ctx context.Context) (map[string]string, error) { return Reservations(ctx, h) }
		if c.Links != nil && c.Links.Helper != "" {
			m.Reserved = FromHelper(router.Client(c.Links.Helper))
		}
		if ap := c.Devices.AP; ap != nil {
			m.AP = &AccessPoint{URL: ap.URL, User: ap.User, PasswordFile: ap.PasswordFile}
		}
		list = append(list, m)
	}
	if c.Wake != nil {
		list = append(list, &Wake{Host: h, Emit: a.Emit, Broadcast: c.Wake.Broadcast, Machines: c.Wake.Machines})
	}
	if c.Adblock != nil {
		list = append(list, &Adblock{Host: h})
	}
	if c.Sensors != nil {
		list = append(list, &Sensors{Host: h})
	}
	if c.UPS != nil {
		list = append(list, &UPS{Emit: a.Emit, UPS: c.UPS.Name, Addr: c.UPS.Addr})
	}
	if c.Power != nil {
		list = append(list, &Power{Host: h, Emit: a.Emit, Leave: a.Leave, DryRun: c.Power.DryRun, Awake: c.Power.AlwaysOn})
	}
	if len(list) == 0 {
		return errors.New("no modules configured")
	}
	for _, m := range list {
		if err := a.Add(m); err != nil {
			return err
		}
	}
	return nil
}
