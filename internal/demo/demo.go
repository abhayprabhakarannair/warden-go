// Package demo is a made-up home: a router with three internet links, an access point, a PC behind a UPS and a few
// devices. Only the world is made up. The agents, the router helper and everything they say are the real ones.
package demo

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/modules"
	"github.com/abhayprabhakarannair/warden-go/internal/router"
)

// Link is one simulated internet link.
type Link struct {
	Status string
	Loss   float64 // share of pings lost, 0 to 1
	Ms     int
	RxBps  float64
	rx, tx uint64
	track  int64
}

type device struct {
	ip, mac, name  string
	reserved, wifi bool
}

// Home is the simulated world. Change it only through its methods.
type Home struct {
	Dir string // holds the router's files

	mu      sync.Mutex
	links   map[string]*Link
	rules   []string
	flushed []string
	devices []device
	pcOn    bool
	pcStop  context.CancelFunc
	battery bool
	ap, ups string // addresses

	server agent.Server // for the PC; its Token is the PC's
	ctx    context.Context
	Boot   time.Duration // how long the PC takes to start
}

// New builds the home in dir, a directory that exists and is empty.
func New(ctx context.Context, dir string) (*Home, error) {
	h := &Home{
		Dir: dir, ctx: ctx, Boot: 6 * time.Second,
		links: map[string]*Link{
			"fiber": {Status: "online", Ms: 9, RxBps: 24e6, rx: 1e9, tx: 1e8},
			"cable": {Status: "online", Ms: 31, RxBps: 3e5, rx: 1e8, tx: 1e7},
			"lte":   {Status: "online", Ms: 58, RxBps: 2e6, rx: 1e8, tx: 1e7},
		},
		devices: []device{
			{"192.0.2.2", "02:00:00:00:00:02", "access-point", true, false},
			{"192.0.2.10", "02:00:00:00:00:10", "desktop", true, false},
			{"192.0.2.11", "02:00:00:00:00:11", "laptop", true, true},
			{"192.0.2.12", "02:00:00:00:00:12", "tv-box", true, true},
			{"192.0.2.13", "02:00:00:00:00:13", "phone", true, true},
			{"192.0.2.120", "02:00:00:00:01:20", "printer", false, false},
			{"192.0.2.134", "02:00:00:00:01:34", "", false, true},
		},
	}
	ap := httptest.NewServer(http.HandlerFunc(h.serveAP))
	ups, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() { ap.Close(); ups.Close() })
	go h.serveUPS(ups)
	h.ap, h.ups = ap.URL, ups.Addr().String()
	files := map[string]string{
		"/ap-password": "demo", "/proc/loadavg": "0.21 0.18 0.12 1/90 1",
		"/proc/stat":                             fmt.Sprintf("btime %d", time.Now().Add(-53*time.Hour).Unix()),
		"/proc/meminfo":                          "MemTotal: 249036 kB\nMemAvailable: 121344 kB",
		"/var/run/adblock/adblock.runtime.json":  `{"adblock_status":"enabled","blocked_domains":"237,142"}`,
		"/tmp/dhcp.leases":                       "1 02:00:00:00:01:20 192.0.2.120 printer *\n1 02:00:00:00:01:34 192.0.2.134 * *",
		"/pc/proc/loadavg":                       "1.42 1.10 0.88 2/900 1",
		"/pc/proc/stat":                          fmt.Sprintf("btime %d", time.Now().Add(-5*time.Hour).Unix()),
		"/pc/proc/meminfo":                       "MemTotal: 32658000 kB\nMemAvailable: 21400000 kB",
		"/pc/sys/class/hwmon/hwmon0/name":        "k10temp",
		"/pc/sys/class/hwmon/hwmon0/temp1_input": "61500", "/pc/sys/class/hwmon/hwmon0/temp1_label": "Tctl",
		"/pc/sys/class/hwmon/hwmon1/name":        "nvme",
		"/pc/sys/class/hwmon/hwmon1/temp1_input": "43850", "/pc/sys/class/hwmon/hwmon1/temp1_label": "Composite",
	}
	for path, text := range files {
		if err := h.write(path, text); err != nil {
			return nil, err
		}
	}
	h.step(0)
	return h, nil
}

func (h *Home) write(path, text string) error {
	full := filepath.Join(h.Dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	return os.WriteFile(full, []byte(text+"\n"), 0o644)
}

// Live moves the world on until ctx ends: every tick is one round of mwan3track's pings and that much traffic.
func (h *Home) Live(tick time.Duration) {
	for {
		select {
		case <-h.ctx.Done():
			return
		case <-time.After(tick):
			h.step(tick)
		}
	}
}

func (h *Home) step(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for name, l := range h.links {
		dir := "/var/run/mwan3track/wan_" + name
		h.write(dir+"/STATUS", l.Status)
		l.track++
		for _, target := range []string{"1.1.1.1", "8.8.8.8", "9.9.9.9"} {
			result := "up"
			if l.Status != "online" || rand.Float64() < l.Loss {
				result = "down"
			}
			h.write(dir+"/LATENCY_"+target, fmt.Sprint(l.Ms+rand.IntN(3)))
			h.write(dir+"/TRACK_"+target, result)
			t := time.Unix(1_700_000_000+l.track, 0)
			os.Chtimes(filepath.Join(h.Dir, dir, "TRACK_"+target), t, t)
		}
		if l.Status == "online" {
			n := l.RxBps * (0.6 + 0.8*rand.Float64()) / 8 * d.Seconds()
			l.rx += uint64(n)
			l.tx += uint64(n / 9)
		}
		h.write("/sys/class/net/eth_"+name+"/statistics/rx_bytes", fmt.Sprint(l.rx))
		h.write("/sys/class/net/eth_"+name+"/statistics/tx_bytes", fmt.Sprint(l.tx))
	}
}

// Set changes a link.
func (h *Home) Set(link string, change func(*Link)) {
	h.mu.Lock()
	change(h.links[link])
	h.mu.Unlock()
	h.step(0)
}

// Battery turns the mains off or on.
func (h *Home) Battery(on bool) { h.mu.Lock(); h.battery = on; h.mu.Unlock() }

// Rules are the ip rules the helper has set, as `ip rule show` prints them.
func (h *Home) Rules() []string { h.mu.Lock(); defer h.mu.Unlock(); return slices.Clone(h.rules) }

// Flushed lists the addresses whose connections were dropped.
func (h *Home) Flushed() []string { h.mu.Lock(); defer h.mu.Unlock(); return slices.Clone(h.flushed) }

// LoseRules does what `mwan3 restart` does to rules it doesn't know.
func (h *Home) LoseRules() { h.mu.Lock(); h.rules = nil; h.mu.Unlock() }

func (h *Home) run(_ context.Context, argv ...string) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	line := strings.Join(argv, " ")
	switch {
	case line == "uci show dhcp":
		var b strings.Builder
		for i, d := range h.devices {
			if d.reserved {
				fmt.Fprintf(&b, "dhcp.@host[%d]=host\ndhcp.@host[%[1]d].name='%[2]s'\ndhcp.@host[%[1]d].ip='%[3]s'\n", i, d.name, d.ip)
			}
		}
		return b.String(), nil
	case line == "uci show mwan3":
		return "mwan3.wan_fiber=interface\nmwan3.wan_fiber.enabled='1'\nmwan3.wan_cable=interface\nmwan3.wan_lte=interface\nmwan3.out=policy\n", nil
	case line == "ip -4 neigh show":
		var b strings.Builder
		for _, d := range h.devices {
			if d.name != "desktop" || h.pcOn {
				fmt.Fprintf(&b, "%s dev br-lan lladdr %s REACHABLE\n", d.ip, d.mac)
			}
		}
		return b.String(), nil
	case line == "ip -4 rule show":
		return "0:\tfrom all lookup local\n" + strings.Join(h.rules, "\n") + "\n32766:\tfrom all lookup main\n", nil
	case strings.HasPrefix(line, "ip -4 rule "):
		rule := fmt.Sprintf("%s:\tfrom %s lookup %s", argv[9], argv[5], argv[7])
		if argv[3] == "add" {
			h.rules = append(h.rules, rule)
			return "", nil
		}
		i := slices.Index(h.rules, rule)
		if i < 0 {
			return "", errors.New("ip: RTNETLINK answers: No such file or directory")
		}
		h.rules = slices.Delete(h.rules, i, i+1)
		return "", nil
	case strings.HasPrefix(line, "conntrack -D -s "):
		h.flushed = append(h.flushed, argv[3])
		return "", nil
	case strings.HasPrefix(line, "conntrack -D -d "):
		return "", errors.New("conntrack: 0 flow entries have been deleted")
	case strings.HasPrefix(line, "systemctl "):
		go h.pcOff(argv[1] == "reboot")
		return "", nil
	}
	return "", errors.New("no such command: " + line)
}

func (h *Home) host(root string) *house.Host {
	return &house.Host{
		Root: filepath.Join(h.Dir, root), Now: time.Now, Run: h.run,
		Ping: func(context.Context, string) (bool, error) { h.mu.Lock(); defer h.mu.Unlock(); return h.pcOn, nil },
		Send: func(string, []byte) error { time.AfterFunc(h.Boot, h.PCOn); return nil },
		Disk: func(mount string) (float64, float64, bool) {
			if mount == "/overlay" {
				return 101e6, 14.2, true
			}
			return 1e12, 63.8, true
		},
	}
}

// Router runs the router's helper and agent until ctx ends.
func (h *Home) Router(s agent.Server) error {
	socket := filepath.Join(h.Dir, "h.sock")
	links := []router.Link{
		{Name: "fiber", Interface: "wan_fiber", Device: "eth_fiber"},
		{Name: "cable", Interface: "wan_cable", Device: "eth_cable"},
		{Name: "lte", Interface: "wan_lte", Device: "eth_lte", CapGB: 300, CycleDay: 21},
	}
	lan := netip.MustParsePrefix("192.0.2.0/24")
	host := h.host("")
	help := &router.Helper{Host: host, Links: links, LAN: lan, File: "/tmp/warden-routes.json",
		Reserved: func(ctx context.Context) (map[string]string, error) { return modules.Reservations(ctx, host) }}
	help.Load()
	l, err := net.Listen("unix", socket)
	if err != nil {
		return err
	}
	context.AfterFunc(h.ctx, func() { l.Close() })
	go help.Serve(h.ctx, l)
	go help.Run(h.ctx)

	a := agent.New("demo", host)
	for _, m := range []agent.Module{
		&modules.System{Host: host, Disks: []string{"/overlay"}},
		&modules.Links{Host: host, Emit: a.Emit, Links: links, Prefer: map[string]string{"192.0.2.12": "lte"}, Helper: router.Client(socket)},
		&modules.Devices{Host: host, Emit: a.Emit, LAN: lan, Reserved: modules.FromHelper(router.Client(socket)), AP: &modules.AccessPoint{URL: h.ap, User: "warden", PasswordFile: filepath.Join(h.Dir, "ap-password")}},
		&modules.Wake{Host: host, Emit: a.Emit, Broadcast: "192.0.2.255", Machines: []modules.Machine{{Name: "desktop", MAC: "02:00:00:00:00:10", IP: "192.0.2.10"}}},
		&modules.Adblock{Host: host},
	} {
		if err := a.Add(m); err != nil {
			return err
		}
	}
	go a.Run(h.ctx)
	return a.Connect(h.ctx, s)
}

// PC says how the PC's agent connects.
func (h *Home) PC(s agent.Server) { h.server = s }

// PCOn starts the PC and its agent.
func (h *Home) PCOn() {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.pcOn || h.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithCancel(h.ctx)
	h.pcOn, h.pcStop = true, cancel
	host := h.host("pc")
	a := agent.New("demo", host)
	for _, m := range []agent.Module{
		&modules.System{Host: host, Disks: []string{"/"}},
		&modules.Sensors{Host: host},
		&modules.UPS{Emit: a.Emit, UPS: "ups", Addr: h.ups},
		&modules.Power{Host: host, Emit: a.Emit, Leave: a.Leave},
	} {
		if err := a.Add(m); err != nil {
			panic(err)
		}
	}
	go a.Run(ctx)
	go a.Connect(ctx, h.server)
}

func (h *Home) pcOff(again bool) {
	h.mu.Lock()
	h.pcOn = false
	h.pcStop()
	h.mu.Unlock()
	if again {
		time.AfterFunc(h.Boot, h.PCOn)
	}
}

// serveAP answers the three ubus calls the agent makes to an access point.
func (h *Home) serveAP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Method string            `json:"method"`
		Params []json.RawMessage `json:"params"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || len(in.Params) < 2 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	var result any
	switch object := string(in.Params[1]); {
	case in.Method == "list":
		result = map[string]any{"hostapd.phy0-ap0": struct{}{}, "hostapd.phy1-ap0": struct{}{}}
	case object == `"session"`:
		result = []any{0, map[string]string{"ubus_rpc_session": "0123"}}
	default:
		h.mu.Lock()
		clients := map[string]any{}
		for i, d := range h.devices {
			five := object == `"hostapd.phy0-ap0"`
			if d.wifi && (i%2 == 0) == five {
				clients[d.mac] = map[string]int{"signal": -48 - 7*(i%4) - rand.IntN(3)}
			}
		}
		h.mu.Unlock()
		freq := 2437
		if object == `"hostapd.phy0-ap0"` {
			freq = 5180
		}
		result = []any{0, map[string]any{"freq": freq, "clients": clients}}
	}
	json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": result})
}

// serveUPS is enough of NUT's upsd.
func (h *Home) serveUPS(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			bufio.NewReader(c).ReadString('\n')
			h.mu.Lock()
			status, charge := "OL CHRG", 100
			if h.battery {
				status, charge = "OB DISCHRG", 84
			}
			h.mu.Unlock()
			fmt.Fprintf(c, "BEGIN LIST VAR ups\nVAR ups ups.status %q\nVAR ups battery.charge \"%d\"\nVAR ups battery.runtime \"2340\"\nVAR ups ups.load \"23\"\nVAR ups ups.realpower.nominal \"865\"\nVAR ups ups.model \"Back-UPS 1500\"\nEND LIST VAR ups\n", status, charge)
		}()
	}
}
