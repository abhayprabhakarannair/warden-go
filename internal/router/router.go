// Package router sends single LAN devices through a chosen internet link.
//
// This needs root, and nothing else in warden does. So it is its own small process: `warden helper` listens on a Unix
// socket that only the agent's group can open and understands the three requests below. An agent that is taken over
// can move a device to another of the house's links, and nothing more.
//
// The helper is a control loop: it compares the rules that should exist with those that do and fixes the difference,
// so rules lost to an `mwan3 restart` come back by themselves.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Link is one internet connection. Order in the configuration is failover order.
type Link struct {
	Name      string `json:"name"`
	Interface string `json:"interface"`           // mwan3's name
	Device    string `json:"device"`              // network device, for counters
	CapGB     int    `json:"cap_gb,omitempty"`    // monthly allowance
	CycleDay  int    `json:"cycle_day,omitempty"` // day of the month it starts over; 1 by default
}

const (
	Auto     = "auto"
	TrackDir = "/var/run/mwan3track"

	OpReport   = "report" // the links that are degraded now; also how the agent reads Routes
	OpRoute    = "route"
	OpReserved = "reserved" // the DHCP reservations, whose file only root can read

	// priority sits after Tailscale's rules on a router with mwan3 (1310-1370), so replies to the tailnet still find
	// their way, and before mwan3's by-mark rules (2001 on), which it has to win over.
	priority = "1500"

	// Without a report for this long, no link counts as degraded: the agent may be gone.
	reportLife = 2 * time.Minute
)

// Request is what the agent may ask for.
type Request struct {
	Op       string   `json:"op"`
	Device   string   `json:"device,omitempty"`
	Link     string   `json:"link,omitempty"`
	Degraded []string `json:"degraded,omitempty"`
}

// Reply answers every request.
type Reply struct {
	Error  string                `json:"error,omitempty"`
	Routes map[string]wire.Route `json:"routes,omitempty"` // by address

	Reserved map[string]string `json:"reserved,omitempty"` // address to name
}

// Status is what mwan3 says about a link; it keeps no file for one it doesn't track.
func Status(h *house.Host, l Link) string {
	s, err := h.Read(TrackDir + "/" + l.Interface + "/STATUS")
	// mwan3track empties the file and then writes it. Taking that moment for an answer would drop the connections of
	// every device on the link.
	for range 20 {
		if err != nil || s != "" {
			break
		}
		time.Sleep(5 * time.Millisecond)
		s, err = h.Read(TrackDir + "/" + l.Interface + "/STATUS")
	}
	switch {
	case err != nil:
		return "down"
	case s == "":
		return "unknown"
	case s == "disconnecting": // pings are failing, but until enough did, mwan3 goes on using the link
		return "online"
	case s == "connecting": // and the other way round
		return "offline"
	}
	return s
}

// Helper is the privileged side.
type Helper struct {
	Host  *house.Host
	Links []Link
	LAN   netip.Prefix
	// Reserved lists the DHCP reservations. Only those can be routed: a choice follows the address, and another
	// device could lease an unreserved one next.
	Reserved func(context.Context) (map[string]string, error)
	File     string // keeps choices over a restart of the helper; in RAM, so a reboot returns all to automatic

	mu         sync.Mutex
	tables     map[string]string // mwan3 interface -> its routing table
	routes     map[string]string // address -> link
	degraded   []string
	reportedAt time.Time
	noFlush    bool
}

// Load reads the choices a previous run left.
func (h *Helper) Load() {
	h.routes = map[string]string{}
	raw, err := h.Host.Read(h.File)
	if err != nil {
		return
	}
	if err := json.Unmarshal([]byte(raw), &h.routes); err != nil || h.routes == nil {
		log.Printf("%s: ignored: %v", h.File, err)
		h.routes = map[string]string{}
	}
}

func (h *Helper) save() error {
	b, err := json.Marshal(h.routes)
	if err != nil {
		return err
	}
	path := h.Host.Path(h.File)
	if err := os.WriteFile(path+".new", b, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".new", path)
}

func (h *Helper) link(name string) (Link, bool) {
	i := slices.IndexFunc(h.Links, func(l Link) bool { return l.Name == name })
	if i < 0 {
		return Link{}, false
	}
	return h.Links[i], true
}

// Handle answers one request.
func (h *Helper) Handle(ctx context.Context, r Request) Reply {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch r.Op {
	case OpReport:
		changed := !slices.Equal(h.degraded, r.Degraded)
		h.degraded, h.reportedAt = r.Degraded, h.Host.Now()
		if changed {
			if err := h.reconcile(ctx); err != nil {
				return Reply{Error: err.Error(), Routes: h.view()}
			}
		}
	case OpRoute:
		if err := h.route(ctx, r.Device, r.Link); err != nil {
			return Reply{Error: err.Error(), Routes: h.view()}
		}
	case OpReserved:
		list, err := h.Reserved(ctx)
		if err != nil {
			return Reply{Error: err.Error()}
		}
		return Reply{Reserved: list}
	default:
		return Reply{Error: "unknown request"}
	}
	return Reply{Routes: h.view()}
}

func (h *Helper) route(ctx context.Context, device, link string) error {
	ip, err := netip.ParseAddr(device)
	if err != nil || ip.String() != device || !h.LAN.Contains(ip) {
		return errors.New("not a LAN address: " + strconv.Quote(house.Cut(device)))
	}
	before := maps.Clone(h.routes)
	if link == Auto { // for any address, so that a leftover can always be cleared
		delete(h.routes, device)
	} else {
		l, ok := h.link(link)
		if !ok {
			return errors.New("unknown link: " + strconv.Quote(house.Cut(link)))
		}
		if tables, err := h.readTables(ctx); err != nil {
			return err
		} else if tables[l.Interface] == "" {
			return errors.New("mwan3 has no interface " + l.Interface)
		}
		reserved, err := h.Reserved(ctx)
		if err != nil {
			return err
		}
		if _, ok := reserved[device]; !ok {
			return errors.New(device + " has no DHCP reservation, so another device could get its address")
		}
		h.routes[device] = link
	}
	err = errors.Join(h.save(), h.reconcile(ctx))
	if err != nil && link != Auto { // who asked hears that it failed, so it mustn't happen later after all
		h.routes = before
		err = errors.Join(err, h.save())
	}
	return err
}

func (h *Helper) usable(name string) bool {
	l, ok := h.link(name)
	fresh := h.Host.Now().Sub(h.reportedAt) < reportLife
	return ok && Status(h.Host, l) == "online" && !(fresh && slices.Contains(h.degraded, name))
}

func (h *Helper) view() map[string]wire.Route {
	out := map[string]wire.Route{}
	for ip, link := range h.routes {
		out[ip] = wire.Route{Link: link, Active: h.usable(link)}
	}
	return out
}

// Reconcile makes the kernel's rules match the choices. Run does it all the time.
func (h *Helper) Reconcile(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reconcile(ctx)
}

func (h *Helper) reconcile(ctx context.Context) error {
	if len(h.routes) > 0 {
		if reserved, err := h.Reserved(ctx); err != nil {
			log.Printf("reservations: %v", err) // keep the choices: this says nothing about them
		} else {
			before := len(h.routes)
			maps.DeleteFunc(h.routes, func(ip, _ string) bool { _, ok := reserved[ip]; return !ok })
			if len(h.routes) != before {
				if err := h.save(); err != nil {
					return err
				}
			}
		}
	}
	if len(h.routes) > 0 {
		tables, err := h.readTables(ctx)
		if err != nil && h.tables == nil {
			return err
		} else if err == nil {
			h.tables = tables
		}
	}
	want := map[string]string{} // address -> table
	for ip, name := range h.routes {
		l, _ := h.link(name)
		if table := h.tables[l.Interface]; table != "" && h.usable(name) {
			want[ip] = table
		}
	}
	return h.apply(ctx, want)
}

// readTables works the routing tables out as mwan3 does: it numbers its interfaces in the order of its configuration,
// counting those that are disabled or IPv6 too.
func (h *Helper) readTables(ctx context.Context) (map[string]string, error) {
	out, err := h.Host.Run(ctx, "uci", "show", "mwan3")
	if err != nil {
		return nil, err
	}
	tables := map[string]string{}
	for line := range strings.Lines(out) { // mwan3.wan_fiber=interface
		if name, ok := strings.CutSuffix(strings.TrimSpace(line), "=interface"); ok {
			tables[strings.TrimPrefix(name, "mwan3.")] = strconv.Itoa(len(tables) + 1)
		}
	}
	return tables, nil
}

type rule struct{ ip, table string }

func (h *Helper) apply(ctx context.Context, want map[string]string) error {
	out, err := h.Host.Run(ctx, "ip", "-4", "rule", "show")
	if err != nil {
		return err
	}
	have := map[rule]int{}
	for line := range strings.Lines(out) { // 1500:	from 192.0.2.5 lookup 3
		if f := strings.Fields(line); len(f) == 5 && f[0] == priority+":" && f[1] == "from" && f[3] == "lookup" {
			have[rule{f[2], f[4]}]++
		}
	}
	moved := map[string]bool{}
	var failed error
	// Add before deleting: a device never has a moment without the route it had.
	for ip, table := range want {
		if have[rule{ip, table}] > 0 {
			have[rule{ip, table}]--
			continue
		}
		if _, err := h.Host.Run(ctx, "ip", "-4", "rule", "add", "from", ip, "lookup", table, "priority", priority); err != nil {
			failed = err
			continue
		}
		moved[ip] = true
	}
	for r, n := range have {
		for range n {
			if _, err := h.Host.Run(ctx, "ip", "-4", "rule", "del", "from", r.ip, "lookup", r.table, "priority", priority); err != nil {
				failed = err
				break
			}
			moved[r.ip] = true
		}
	}
	for ip := range moved {
		h.flush(ctx, ip)
	}
	return failed
}

// flush drops a moved device's tracked connections: they carry the old link's address and would hang until they time
// out.
func (h *Helper) flush(ctx context.Context, ip string) {
	for _, side := range []string{"-s", "-d"} {
		_, err := h.Host.Run(ctx, "conntrack", "-D", side, ip)
		// It exits 1 when there was nothing to drop.
		if err != nil && !strings.Contains(err.Error(), "0 flow entries") && !h.noFlush {
			h.noFlush = true
			log.Printf("open connections of moved devices will stall: %v", err)
		}
	}
}

// Run keeps the rules right until ctx ends, then removes them: with no helper to notice that a link went down, a
// routed device would lose its internet.
func (h *Helper) Run(ctx context.Context) {
	last, lastFull := "", time.Time{}
	for {
		h.mu.Lock()
		// Reading a few files each second is cheap on the router; running `ip` isn't.
		view, _ := json.Marshal(h.view())
		if string(view) != last || h.Host.Now().Sub(lastFull) >= 10*time.Second {
			if err := h.reconcile(ctx); err != nil && ctx.Err() == nil {
				log.Printf("rules: %v", err)
			}
			last, lastFull = string(view), h.Host.Now()
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			h.mu.Lock()
			defer h.mu.Unlock()
			if err := h.apply(context.WithoutCancel(ctx), nil); err != nil {
				log.Printf("rules: %v", err)
			}
			return
		case <-time.After(time.Second):
		}
	}
}

// Serve answers requests on l until it is closed. One connection is one request.
func (h *Helper) Serve(ctx context.Context, l net.Listener) {
	slots := make(chan struct{}, 16)
	for {
		slots <- struct{}{}
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return
		}
		if err != nil { // out of file descriptors, say; giving up would strand every moved device
			log.Printf("accept: %v", err)
			time.Sleep(time.Second)
			<-slots
			continue
		}
		go func() {
			defer func() { c.Close(); <-slots }()
			c.SetDeadline(time.Now().Add(20 * time.Second))
			var r Request
			if err := json.NewDecoder(io.LimitReader(c, 4096)).Decode(&r); err != nil {
				return
			}
			ctx, done := context.WithTimeout(ctx, 15*time.Second) // less than the client waits: it must not hear "failed" of what happened
			defer done()
			json.NewEncoder(c).Encode(h.Handle(ctx, r))
		}()
	}
}

// Client asks the helper at socket.
func Client(socket string) func(Request) (Reply, error) {
	return func(r Request) (reply Reply, err error) {
		c, err := net.DialTimeout("unix", socket, 2*time.Second)
		if err != nil {
			return reply, fmt.Errorf("router helper: %w", err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(20 * time.Second))
		if err := json.NewEncoder(c).Encode(r); err != nil {
			return reply, fmt.Errorf("router helper: %w", err)
		}
		if err := json.NewDecoder(c).Decode(&reply); err != nil {
			return reply, fmt.Errorf("router helper: %w", err)
		}
		if reply.Error != "" {
			return reply, errors.New(reply.Error)
		}
		return reply, nil
	}
}
