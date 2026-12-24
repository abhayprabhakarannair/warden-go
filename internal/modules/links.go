package modules

import (
	"context"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/router"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Links is the internet connections mwan3 fails over between.
//
// mwan3 only knows online and offline. A link that loses 6 % of its packets stays online and is still unusable, so
// loss and latency are measured from mwan3track's own pings, and a bad link is called degraded, with a gap between
// the limits for becoming and for ceasing to be so.
type Links struct {
	Host   *house.Host
	Emit   Emit
	Links  []router.Link
	Prefer map[string]string // address -> link tried first, as set in mwan3
	Helper func(router.Request) (router.Reply, error)

	watch    map[string]*watch
	counted  time.Time
	degraded []string
}

const (
	window       = time.Minute
	minSamples   = 20
	badLoss      = 5.0 // %
	goodLoss     = 2.0
	badLatency   = 300 // ms
	goodLatency  = 200
	countersEach = 5 * time.Second
)

type watch struct {
	status   string
	tracked  map[string]int64 // TRACK_ file -> mtime last counted
	samples  []sample
	degraded bool
	rx, tx   uint64
	hasCount bool
	rxBps    *int64
	txBps    *int64
}

type sample struct {
	at time.Time
	ok bool
	ms int // -1 unknown
}

type linksState struct {
	Active   string                  `json:"active"` // first online link; empty when none is
	Links    []linkState             `json:"links"`
	Prefer   map[string]string       `json:"prefer,omitempty"`
	Routes   map[string]router.Route `json:"routes,omitempty"`
	CanRoute bool                    `json:"can_route,omitempty"`
}

type linkState struct {
	Name      string   `json:"name"`
	Status    string   `json:"status"`
	Degraded  bool     `json:"degraded,omitempty"`
	LossPct   *float64 `json:"loss_pct,omitempty"`
	LatencyMS *int     `json:"latency_ms,omitempty"`
	RxBps     *int64   `json:"rx_bps,omitempty"`
	TxBps     *int64   `json:"tx_bps,omitempty"`
	RxBytes   uint64   `json:"rx_bytes,omitempty"` // since boot; the control plane keeps the monthly totals
	TxBytes   uint64   `json:"tx_bytes,omitempty"`
	CapBytes  uint64   `json:"cap_bytes,omitempty"`
	CycleDay  int      `json:"cycle_day,omitempty"`
}

func (l *Links) Name() string         { return "links" }
func (l *Links) Every() time.Duration { return time.Second }

func (l *Links) Commands() []agent.Command {
	if l.Helper == nil {
		return nil
	}
	options := []string{router.Auto}
	for _, k := range l.Links {
		options = append(options, k.Name)
	}
	return []agent.Command{{
		CmdSpec: wire.CmdSpec{Name: "route", Args: []wire.ArgSpec{{Name: "device"}, {Name: "link", Options: options}}},
		Run: func(_ context.Context, args map[string]string) (string, error) {
			if _, err := l.Helper(router.Request{Op: router.OpRoute, Device: args["device"], Link: args["link"]}); err != nil {
				return "", err
			}
			if args["link"] == router.Auto {
				return args["device"] + " is back to automatic", nil
			}
			return args["device"] + " uses " + args["link"], nil
		},
	}}
}

func (l *Links) Poll(context.Context) (any, error) {
	now := l.Host.Now()
	if l.watch == nil {
		l.watch = map[string]*watch{}
		for _, k := range l.Links {
			l.watch[k.Name] = &watch{tracked: map[string]int64{}}
		}
	}
	elapsed := now.Sub(l.counted)
	count := l.counted.IsZero() || elapsed >= countersEach
	if count {
		l.counted = now
	}
	out := linksState{Links: []linkState{}, Prefer: l.Prefer}
	l.degraded = l.degraded[:0]
	for _, k := range l.Links {
		w := l.watch[k.Name]
		status := router.Status(l.Host, k)
		if was := w.status; was != "" && (was == "online") != (status == "online") {
			if status == "online" {
				l.Emit("link_up", map[string]any{"link": k.Name})
			} else {
				l.Emit("link_down", map[string]any{"link": k.Name, "status": status})
			}
		}
		w.status = status
		loss, latency := l.quality(k, w, now)
		if count {
			l.count(k, w, elapsed)
		}
		if w.degraded {
			l.degraded = append(l.degraded, k.Name)
		}
		if status == "online" && out.Active == "" {
			out.Active = k.Name
		}
		out.Links = append(out.Links, linkState{
			Name: k.Name, Status: status, Degraded: w.degraded, LossPct: loss, LatencyMS: latency,
			RxBps: w.rxBps, TxBps: w.txBps, RxBytes: w.rx, TxBytes: w.tx,
			CapBytes: uint64(k.CapGB) * 1e9, CycleDay: k.CycleDay,
		})
	}
	if l.Helper == nil {
		return out, nil
	}
	reply, err := l.Helper(router.Request{Op: router.OpReport, Degraded: l.degraded})
	out.Routes, out.CanRoute = reply.Routes, err == nil
	return out, err
}

// quality takes in the pings mwan3track made since the last poll, then judges the last minute.
func (l *Links) quality(k router.Link, w *watch, now time.Time) (loss *float64, latency *int) {
	fresh := l.pings(k, w, now)
	if w.status != "online" {
		w.samples, w.degraded = nil, false // link_down says it all
		return nil, nil
	}
	w.samples = append(w.samples, fresh...)
	w.samples = slices.DeleteFunc(w.samples, func(s sample) bool { return now.Sub(s.at) >= window })
	if len(w.samples) < minSamples {
		if w.degraded { // tracking stalled: don't hold a link to old samples
			w.degraded = false
			l.Emit("link_recovered", map[string]any{"link": k.Name})
		}
		return nil, nil
	}
	lost, times := 0, []int{}
	for _, s := range w.samples {
		if !s.ok {
			lost++
		} else if s.ms >= 0 {
			times = append(times, s.ms)
		}
	}
	pct := agent.Round(100*float64(lost)/float64(len(w.samples)), 1)
	data := map[string]any{"link": k.Name, "loss_pct": pct}
	if len(times) > 0 {
		slices.Sort(times)
		median := times[len(times)/2]
		latency = &median
		data["latency_ms"] = median
	}
	switch {
	case !w.degraded && (pct >= badLoss || latency != nil && *latency >= badLatency):
		w.degraded = true
		l.Emit("link_degraded", data)
	case w.degraded && pct <= goodLoss && latency != nil && *latency <= goodLatency:
		w.degraded = false
		l.Emit("link_recovered", data)
	}
	return &pct, latency
}

// pings reads TRACK_<ip>, which mwan3track rewrites every round, and LATENCY_<ip> beside it.
func (l *Links) pings(k router.Link, w *watch, now time.Time) (fresh []sample) {
	for _, file := range l.Host.Glob(router.TrackDir + "/" + k.Interface + "/TRACK_*") {
		mtime, ok := l.Host.ModTime(file)
		if !ok || w.tracked[file] == mtime {
			continue
		}
		w.tracked[file] = mtime
		result, _ := l.Host.Read(file)
		s := sample{at: now, ok: result == "up", ms: -1}
		if s.ok {
			raw, _ := l.Host.Read(strings.Replace(file, "/TRACK_", "/LATENCY_", 1))
			if ms, err := strconv.Atoi(raw); err == nil && ms >= 0 && ms < 999999 {
				s.ms = ms
			}
		} else if result != "down" { // skipped, or caught half-written
			continue
		}
		fresh = append(fresh, s)
	}
	return fresh
}

func (l *Links) count(k router.Link, w *watch, elapsed time.Duration) {
	read := func(name string) (uint64, bool) {
		raw, _ := l.Host.Read("/sys/class/net/" + k.Device + "/statistics/" + name)
		n, err := strconv.ParseUint(raw, 10, 64)
		return n, err == nil
	}
	rx, ok1 := read("rx_bytes")
	tx, ok2 := read("tx_bytes")
	hadCount := w.hasCount
	w.hasCount = ok1 && ok2
	w.rxBps, w.txBps = nil, nil
	if !w.hasCount {
		return
	}
	if hadCount && rx >= w.rx && tx >= w.tx && elapsed > 0 {
		w.rxBps, w.txBps = rate(rx-w.rx, elapsed), rate(tx-w.tx, elapsed)
	}
	w.rx, w.tx = rx, tx
}

func rate(bytes uint64, over time.Duration) *int64 {
	r := int64(math.Round(float64(bytes) * 8 / over.Seconds()))
	return &r
}

// ValidPreference reports whether p maps canonical addresses to known links.
func ValidPreference(p map[string]string, links []router.Link) bool {
	for ip, name := range p {
		a, err := netip.ParseAddr(ip)
		if err != nil || a.String() != ip || !slices.ContainsFunc(links, func(k router.Link) bool { return k.Name == name }) {
			return false
		}
	}
	return true
}
