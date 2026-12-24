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
	tracked  map[string]int64    // TRACK_ file -> mtime last counted
	samples  map[string][]sample // by ping target
	degraded bool
	rx, tx   uint64
	hasCount bool
	rxBps    *float64
	txBps    *float64
}

type sample struct {
	at time.Time
	ok bool
	ms int // -1 unknown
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
	out := wire.Links{Links: []wire.Link{}, Prefer: l.Prefer}
	l.degraded = l.degraded[:0]
	for _, k := range l.Links {
		w := l.watch[k.Name]
		status := router.Status(l.Host, k)
		if status == "unknown" && w.status != "" {
			status = w.status // caught while mwan3track rewrites the file
		}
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
		out.Links = append(out.Links, wire.Link{
			Name: k.Name, Status: status, Degraded: w.degraded, LossPct: loss, LatencyMS: latency,
			RxBps: w.rxBps, TxBps: w.txBps, Device: k.Device, RxBytes: w.rx, TxBytes: w.tx,
			CapBytes: int64(k.CapGB) * 1e9, CycleDay: k.CycleDay,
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
func (l *Links) quality(k router.Link, w *watch, now time.Time) (loss, latency *float64) {
	l.pings(k, w, now)
	if w.status != "online" {
		w.samples, w.degraded = nil, false // link_down says it all
		return nil, nil
	}
	loss, latency = best(w.samples)
	if loss == nil {
		if w.degraded { // tracking stalled: don't hold a link to old samples
			w.degraded = false
			l.Emit("link_recovered", map[string]any{"link": k.Name})
		}
		return nil, nil
	}
	data := map[string]any{"link": k.Name, "loss_pct": *loss}
	if latency != nil {
		data["latency_ms"] = *latency
	}
	// mwan3 measures latency only with check_quality; without it, loss alone decides.
	switch {
	case !w.degraded && (*loss >= badLoss || latency != nil && *latency >= badLatency):
		w.degraded = true
		l.Emit("link_degraded", data)
	case w.degraded && *loss <= goodLoss && (latency == nil || *latency <= goodLatency):
		w.degraded = false
		l.Emit("link_recovered", data)
	}
	return loss, latency
}

// best is the loss and median latency of the ping target that did best. mwan3track asks the next target when one
// doesn't answer, so a target that is itself dead shows as a loss every round, and the next one as fine.
func best(samples map[string][]sample) (loss, latency *float64) {
	for _, list := range samples {
		if len(list) < minSamples {
			continue
		}
		lost, times := 0, []float64{}
		for _, s := range list {
			if !s.ok {
				lost++
			} else if s.ms >= 0 {
				times = append(times, float64(s.ms))
			}
		}
		pct := agent.Round(100*float64(lost)/float64(len(list)), 1)
		var median *float64
		if len(times) > 0 {
			slices.Sort(times)
			median = &times[len(times)/2]
		}
		if loss == nil || pct < *loss || pct == *loss && median != nil && (latency == nil || *median < *latency) {
			loss, latency = &pct, median
		}
	}
	return loss, latency
}

// pings reads TRACK_<ip>, which mwan3track rewrites every round, and LATENCY_<ip> beside it, and forgets old samples.
func (l *Links) pings(k router.Link, w *watch, now time.Time) {
	for file, list := range w.samples {
		w.samples[file] = slices.DeleteFunc(list, func(s sample) bool { return now.Sub(s.at) >= window })
	}
	for _, file := range l.Host.Glob(router.TrackDir + "/" + k.Interface + "/TRACK_*") {
		mtime, ok := l.Host.ModTime(file)
		if !ok || strings.HasSuffix(file, "/TRACK_OUTPUT") || w.tracked[file] == mtime {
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
		if w.samples == nil {
			w.samples = map[string][]sample{}
		}
		w.samples[file] = append(w.samples[file], s)
	}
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

func rate(bytes uint64, over time.Duration) *float64 {
	r := math.Round(float64(bytes) * 8 / over.Seconds())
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
