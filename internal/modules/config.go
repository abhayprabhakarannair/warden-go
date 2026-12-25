package modules

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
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
		if bad := (*json.SyntaxError)(nil); errors.As(err, &bad) {
			return nil, fmt.Errorf("%s, line %d: %w", path, 1+bytes.Count(b[:bad.Offset], []byte("\n")), err)
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.check(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

func (c *Config) check() error {
	if c.System == nil && c.Sensors == nil && c.Power == nil && c.UPS == nil && c.Wake == nil && c.Links == nil && c.Devices == nil && c.Adblock == nil {
		return errors.New("nothing to do: it has none of the sections system, sensors, power, ups, wake, links, devices, adblock")
	}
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
		if !validPreference(c.Links.Prefer, c.Links.Links) {
			return errors.New("links: prefer must map addresses to links listed here")
		}
		if c.Links.Helper != "" && c.Devices == nil {
			return errors.New("links: the helper needs devices.lan")
		}
	}
	if c.Devices != nil {
		if p, err := netip.ParsePrefix(c.Devices.LAN); err != nil || !p.Addr().Is4() {
			return fmt.Errorf("devices: lan %q is not an IPv4 network", c.Devices.LAN)
		}
		if ap := c.Devices.AP; ap != nil {
			if u, err := url.Parse(ap.URL); err != nil || u.Host == "" || u.Scheme != "http" && u.Scheme != "https" {
				return fmt.Errorf("devices: access_point: url %q must start with http:// or https://", ap.URL)
			}
		}
	}
	if c.UPS != nil {
		if _, port, err := net.SplitHostPort(c.UPS.Addr); err != nil || port == "" || c.UPS.Name == "" || strings.ContainsAny(c.UPS.Name, " \r\n") {
			return errors.New("ups: it needs a name, and an addr with a port, such as 127.0.0.1:3493")
		}
	}
	return nil
}

func isIPv4(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && a.Is4()
}

// Secret reads a one-line file.
func Secret(path string) (string, error) {
	if path == "" {
		return "", errors.New("token_file or password_file is missing")
	}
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

// CheckFiles reports what is wrong with the server's address and the files the configuration names.
func (c *Config) CheckFiles() error {
	_, err := Secret(c.TokenFile)
	if c.Devices != nil && c.Devices.AP != nil {
		_, err2 := Secret(c.Devices.AP.PasswordFile)
		err = errors.Join(err, err2)
	}
	if c.System != nil {
		for _, d := range c.System.Disks {
			if _, err2 := os.Stat(d); err2 != nil {
				err = errors.Join(err, fmt.Errorf("system: disks: %w", err2))
			}
		}
	}
	return errors.Join(err, agent.Server{URL: c.Server, CAFile: c.CAFile}.Check())
}

// Helper is the root helper that the configuration asks for.
func (c *Config) Helper(h *house.Host) (*router.Helper, error) {
	if c.Links == nil || c.Links.Helper == "" {
		return nil, errors.New("the helper needs links.helper in the configuration")
	}
	return &router.Helper{
		Host: h, Links: c.Links.Links, LAN: netip.MustParsePrefix(c.Devices.LAN), File: "/var/run/warden-routes.json",
		Reserved: func(ctx context.Context) (map[string]string, error) { return Reservations(ctx, h) },
	}, nil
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
			ask := router.Client(c.Links.Helper)
			m.Reserved = func(context.Context) (map[string]string, error) {
				r, err := ask(router.Request{Op: router.OpReserved})
				return r.Reserved, err
			}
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
	for _, m := range list {
		if err := a.Add(m); err != nil {
			return err
		}
	}
	return nil
}
