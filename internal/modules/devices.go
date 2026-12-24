package modules

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
)

// Devices is everything on the LAN: the router's neighbour table, named by DHCP and, with an access point, told
// apart into wired and Wi-Fi. No MAC address leaves the router.
type Devices struct {
	Host *house.Host
	Emit Emit
	LAN  netip.Prefix
	AP   *AccessPoint
	// Reserved lists the DHCP reservations, address to name.
	Reserved func(context.Context) (map[string]string, error)

	last   []device
	polled bool
	onWifi map[string]bool // MACs ever seen on Wi-Fi
}

type device struct {
	IP       string `json:"ip"`
	Name     string `json:"name,omitempty"`
	Reserved bool   `json:"reserved,omitempty"`
	Link     string `json:"link,omitempty"` // wifi, wired; empty when the access point can't be asked
	Band     string `json:"band,omitempty"`
	Signal   int    `json:"signal,omitempty"` // dBm
}

func (d *Devices) Name() string         { return "devices" }
func (d *Devices) Every() time.Duration { return 5 * time.Second }

type neighbour struct {
	ip    netip.Addr
	mac   string
	stale bool
	rank  int
}

func (d *Devices) Poll(ctx context.Context) (any, error) {
	table, err := d.Host.Run(ctx, "ip", "-4", "neigh", "show")
	if err != nil {
		return nil, err
	}
	reserved, err := d.Reserved(ctx)
	if err != nil {
		return nil, err
	}
	leases := map[string]string{} // ip -> name
	leased := map[string]string{} // ip -> mac
	file, _ := d.Host.Read("/tmp/dhcp.leases")
	for line := range strings.Lines(file) {
		if f := strings.Fields(line); len(f) >= 4 {
			leased[f[2]] = strings.ToLower(f[1])
			if f[3] != "*" {
				leases[f[2]] = f[3]
			}
		}
	}

	// One entry per machine: one that moved keeps its old address in the table for a while.
	best := map[string]neighbour{}
	for line := range strings.Lines(table) {
		n, ok := parseNeighbour(line)
		if !ok || !d.LAN.Contains(n.ip) {
			continue
		}
		if leased[n.ip.String()] == n.mac {
			n.rank -= 10
		}
		old, had := best[n.mac]
		if !had || cmp.Or(cmp.Compare(n.rank, old.rank), n.ip.Compare(old.ip)) < 0 {
			best[n.mac] = n
		}
	}

	var stations map[string]station
	var apErr error
	if d.AP != nil {
		stations, apErr = d.AP.Stations(ctx)
	}
	if d.onWifi == nil {
		d.onWifi = map[string]bool{}
	}
	list := []device{}
	for mac, n := range best {
		ip := n.ip.String()
		dev := device{IP: ip, Name: cmp.Or(reserved[ip], leases[ip])}
		_, dev.Reserved = reserved[ip]
		if stations != nil {
			s, wifi := stations[mac]
			switch {
			case wifi:
				d.onWifi[mac] = true
				dev.Link, dev.Band, dev.Signal = "wifi", s.band, s.signal
			case d.onWifi[mac] && n.stale:
				continue // a phone that left: the table remembers it for minutes, the access point doesn't
			default:
				dev.Link = "wired"
			}
		}
		list = append(list, dev)
	}
	slices.SortFunc(list, func(a, b device) int {
		return netip.MustParseAddr(a.IP).Compare(netip.MustParseAddr(b.IP))
	})
	d.compare(list)
	d.last, d.polled = list, true
	if apErr != nil {
		apErr = fmt.Errorf("access point: %w", apErr)
	}
	return map[string]any{"devices": list}, apErr
}

// compare emits who came and went, and holds signal still while it only flickers.
func (d *Devices) compare(list []device) {
	before := map[string]device{}
	for _, dev := range d.last {
		before[dev.IP] = dev
	}
	for i, dev := range list {
		old, had := before[dev.IP]
		delete(before, dev.IP)
		if !had && d.polled {
			d.Emit("device_joined", map[string]any{"ip": dev.IP, "name": dev.Name})
		}
		if had && old.Signal != 0 && dev.Signal != 0 && old.Band == dev.Band && max(old.Signal-dev.Signal, dev.Signal-old.Signal) < 5 {
			list[i].Signal = old.Signal
		}
	}
	for _, dev := range d.last {
		if _, gone := before[dev.IP]; gone {
			d.Emit("device_left", map[string]any{"ip": dev.IP, "name": dev.Name})
		}
	}
}

func parseNeighbour(line string) (n neighbour, ok bool) {
	f := strings.Fields(line)
	i := slices.Index(f, "lladdr")
	if i < 1 || i+1 >= len(f) {
		return n, false
	}
	ip, err := netip.ParseAddr(f[0])
	if err != nil {
		return n, false
	}
	n = neighbour{ip: ip, mac: strings.ToLower(f[i+1])}
	switch f[len(f)-1] {
	case "PERMANENT", "REACHABLE":
	case "DELAY", "PROBE":
		n.rank = 1
	case "STALE":
		n.rank, n.stale = 2, true
	default: // FAILED, INCOMPLETE
		return n, false
	}
	return n, true
}

// Reservations reads the DHCP reservations, address to name. OpenWrt lets only root do that.
func Reservations(ctx context.Context, h *house.Host) (map[string]string, error) {
	out, err := h.Run(ctx, "uci", "show", "dhcp")
	if err != nil {
		return nil, err
	}
	hosts, fields := []string{}, map[string]string{}
	for line := range strings.Lines(out) {
		key, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		if value == "host" {
			hosts = append(hosts, key)
		}
		fields[key] = strings.Trim(value, "'")
	}
	found := map[string]string{}
	for _, host := range hosts {
		if ip := fields[host+".ip"]; ip != "" {
			found[ip] = fields[host+".name"]
		}
	}
	return found, nil
}

// AccessPoint asks an OpenWrt access point who is on its Wi-Fi, over rpcd's JSON-RPC. The login needs only
// `hostapd.*` `get_clients`.
type AccessPoint struct {
	URL, User, Password string

	session string
	client  http.Client
}

type station struct {
	band   string
	signal int
}

var errSession = errors.New("login refused")

// Stations are the connected clients by MAC.
func (a *AccessPoint) Stations(ctx context.Context) (map[string]station, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := a.stations(ctx)
	if errors.Is(err, errSession) { // sessions expire
		a.session = ""
		out, err = a.stations(ctx)
	}
	return out, err
}

func (a *AccessPoint) stations(ctx context.Context) (map[string]station, error) {
	if a.session == "" {
		var login struct {
			Session string `json:"ubus_rpc_session"`
		}
		err := a.call(ctx, strings.Repeat("0", 32), "session", "login", map[string]string{"username": a.User, "password": a.Password}, &login)
		if err != nil {
			return nil, err
		}
		if login.Session == "" {
			return nil, errSession
		}
		a.session = login.Session
	}
	var radios map[string]json.RawMessage
	if err := a.rpc(ctx, "list", []any{a.session, "hostapd.*"}, &radios); err != nil {
		return nil, err
	}
	out := map[string]station{}
	for radio := range radios {
		var r struct {
			Freq    int `json:"freq"`
			Clients map[string]struct {
				Signal int `json:"signal"`
			} `json:"clients"`
		}
		if err := a.call(ctx, a.session, radio, "get_clients", struct{}{}, &r); err != nil {
			return nil, err
		}
		band := "2.4 GHz"
		if r.Freq >= 4900 {
			band = "5 GHz"
		}
		for mac, c := range r.Clients {
			out[strings.ToLower(mac)] = station{band, c.Signal}
		}
	}
	return out, nil
}

// call unpacks ubus's [status, reply].
func (a *AccessPoint) call(ctx context.Context, session, object, method string, args, into any) error {
	var reply []json.RawMessage
	if err := a.rpc(ctx, "call", []any{session, object, method, args}, &reply); err != nil {
		return err
	}
	if len(reply) == 0 {
		return errors.New("empty reply from " + object)
	}
	switch status := string(reply[0]); status {
	case "0":
	case "6":
		return errSession
	default:
		return fmt.Errorf("%s %s: ubus status %s", object, method, status)
	}
	if len(reply) < 2 {
		return nil
	}
	return json.Unmarshal(reply[1], into)
}

func (a *AccessPoint) rpc(ctx context.Context, method string, params []any, into any) error {
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.URL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var reply struct {
		Result json.RawMessage `json:"result"`
		Error  *struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reply); err != nil {
		return fmt.Errorf("bad reply (HTTP %d): %w", resp.StatusCode, err)
	}
	if reply.Error != nil {
		if reply.Error.Code == -32002 {
			return errSession
		}
		return errors.New(reply.Error.Message)
	}
	if len(reply.Result) == 0 {
		return nil
	}
	return json.Unmarshal(reply.Result, into)
}
