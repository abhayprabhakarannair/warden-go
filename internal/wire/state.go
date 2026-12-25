package wire

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"unicode"
)

// MaxState is how much one module may report, as JSON.
const MaxState = 64 << 10

// The states modules report. The control plane takes nothing else from an agent, so these are also what the page can
// count on.
type (
	// System is a machine's vital signs.
	System struct {
		BootTime int64     `json:"boot_time,omitempty"` // epoch s
		Load     []float64 `json:"load,omitempty"`
		MemPct   *float64  `json:"mem_pct,omitempty"`
		MemBytes float64   `json:"mem_bytes,omitempty"`
		Disks    []Disk    `json:"disks,omitempty"`
	}
	Disk struct {
		Mount   string  `json:"mount"`
		UsedPct float64 `json:"used_pct"`
		Bytes   float64 `json:"bytes"`
	}
	// Links is the internet connections, in failover order.
	Links struct {
		Active   string            `json:"active"` // first online link; empty when none is
		Links    []Link            `json:"links"`
		Prefer   map[string]string `json:"prefer,omitempty"` // address -> link tried first
		Routes   map[string]Route  `json:"routes,omitempty"` // address -> link chosen here
		CanRoute bool              `json:"can_route,omitempty"`
	}
	Link struct {
		Name      string   `json:"name"`
		Status    string   `json:"status"`
		Degraded  bool     `json:"degraded,omitempty"`
		LossPct   *float64 `json:"loss_pct,omitempty"`
		LatencyMS *float64 `json:"latency_ms,omitempty"`
		RxBps     *float64 `json:"rx_bps,omitempty"`
		TxBps     *float64 `json:"tx_bps,omitempty"`
		Device    string   `json:"device,omitempty"`   // whose counters these are
		RxBytes   uint64   `json:"rx_bytes,omitempty"` // since boot; the control plane keeps the monthly totals
		TxBytes   uint64   `json:"tx_bytes,omitempty"`
		CapBytes  int64    `json:"cap_bytes,omitempty"`
		CycleDay  int      `json:"cycle_day,omitempty"`
	}
	// Route is one device's chosen link. It is inactive, and the device on automatic, while that link is down or
	// degraded.
	Route struct {
		Link   string `json:"link"`
		Active bool   `json:"active"`
	}
	// Devices is everything on the LAN.
	Devices struct {
		Devices []Device `json:"devices"`
	}
	Device struct {
		IP       string `json:"ip"`
		Name     string `json:"name,omitempty"`
		Reserved bool   `json:"reserved,omitempty"`
		Medium   string `json:"medium,omitempty"` // wifi, wired; empty when the access point can't be asked
		Band     string `json:"band,omitempty"`
		Signal   int    `json:"signal,omitempty"` // dBm
	}
	// Wake is the machines that can be woken.
	Wake struct {
		Machines []Machine `json:"machines"`
	}
	Machine struct {
		Name  string `json:"name"`
		Power string `json:"power"` // on, off, waking
		Since int64  `json:"since"` // epoch ms
	}
	// Adblock is OpenWrt's adblock.
	Adblock struct {
		Status  string `json:"status"`
		Domains int    `json:"domains"`
	}
	// Sensors is a machine's temperatures.
	Sensors struct {
		Temps []Temp `json:"temps"`
	}
	Temp struct {
		Chip  string  `json:"chip"`
		Label string  `json:"label"`
		C     float64 `json:"c"`
	}
	// UPS is the battery a machine runs on in a power cut.
	UPS struct {
		Status     string   `json:"status"` // mains, battery, low, unknown
		ChargePct  *float64 `json:"charge_pct,omitempty"`
		RuntimeMin *float64 `json:"runtime_min,omitempty"`
		LoadPct    *float64 `json:"load_pct,omitempty"`
		Watts      *float64 `json:"watts,omitempty"`
	}
	// Power has nothing to report, only commands.
	Power struct{}
)

var states = map[string]func() any{
	"system": func() any { return new(System) }, "links": func() any { return new(Links) }, "devices": func() any { return new(Devices) },
	"wake": func() any { return new(Wake) }, "adblock": func() any { return new(Adblock) }, "sensors": func() any { return new(Sensors) },
	"ups": func() any { return new(UPS) }, "power": func() any { return new(Power) },
}

// Known reports whether there is such a module.
func Known(module string) bool { return states[module] != nil }

// DecodeState returns a module's state as a pointer to its type above, cleaned, or nil if there is none.
func DecodeState(module string, data json.RawMessage) (any, error) {
	if len(data) == 0 || string(data) == "null" {
		return nil, nil
	}
	if !Known(module) {
		return nil, errors.New("unknown module")
	}
	if len(data) > MaxState {
		return nil, errors.New("too much data")
	}
	v := states[module]()
	if err := json.Unmarshal(data, v); err != nil {
		return nil, err
	}
	if l, ok := v.(*Links); ok {
		seen := map[string]bool{}
		for _, k := range l.Links {
			if !ValidName(k.Name) || seen[k.Name] {
				return nil, fmt.Errorf("bad link name %q", Clean(k.Name, 40))
			}
			if k.CycleDay < 0 || k.CycleDay > 28 {
				return nil, errors.New("a billing month can only start on day 1 to 28")
			}
			seen[k.Name] = true
		}
	}
	if err := Tidy(v); err != nil {
		return nil, err
	}
	return v, nil
}

// Tidy cleans every string v points to and refuses numbers and lists no honest agent sends: they come from machines
// that may be taken over, and names even from whatever joins the LAN.
func Tidy(v any) error { return tidy(reflect.ValueOf(v)) }

const (
	mostItems  = 256
	mostNumber = 1e15 // bytes, or a time in ms: JavaScript knows none after 8.64e15
)

func tidy(v reflect.Value) error {
	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			return tidy(v.Elem())
		}
	case reflect.Struct:
		for i := range v.NumField() {
			if err := tidy(v.Field(i)); err != nil {
				return err
			}
		}
	case reflect.Slice:
		if v.Len() > mostItems {
			return fmt.Errorf("more than %d entries", mostItems)
		}
		if v.IsNil() {
			v.Set(reflect.MakeSlice(v.Type(), 0, 0)) // so that it is [] in JSON, not null
		}
		for i := range v.Len() {
			if err := tidy(v.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Map: // of addresses to names
		if v.Len() > mostItems {
			return fmt.Errorf("more than %d entries", mostItems)
		}
		for _, k := range v.MapKeys() {
			if !ValidKey(k.String()) {
				return errors.New("bad key")
			}
			e := reflect.New(v.Type().Elem()).Elem()
			e.Set(v.MapIndex(k))
			if err := tidy(e); err != nil {
				return err
			}
			v.SetMapIndex(k, e)
		}
	case reflect.String:
		v.SetString(Clean(v.String(), 100))
	case reflect.Float64:
		if math.Abs(v.Float()) > mostNumber {
			return errors.New("a number is out of range")
		}
	case reflect.Int, reflect.Int64:
		if n := v.Int(); n > mostNumber || n < -mostNumber {
			return errors.New("a number is out of range")
		}
	case reflect.Uint64:
		if v.Uint() > mostNumber {
			return errors.New("a number is out of range")
		}
	}
	return nil
}

// ValidKey reports whether s can be a key in a state: an address or an argument's name.
func ValidKey(s string) bool {
	return s != "" && len(s) <= 45 && !strings.ContainsFunc(s, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r == '.' || r == ':' || r == '_')
	})
}

// Clean makes text one line of at most n visible characters.
func Clean(s string, n int) string {
	r := []rune(strings.Map(func(r rune) rune {
		if !unicode.IsGraphic(r) {
			return ' '
		}
		return r
	}, s))
	return strings.TrimSpace(string(r[:min(len(r), n)]))
}
