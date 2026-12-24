// Package modules holds everything an agent can watch and do.
package modules

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
)

// Emit records an event.
type Emit func(kind string, data map[string]any)

// System is the machine's vital signs.
type System struct {
	Host  *house.Host
	Disks []string
}

type systemState struct {
	Kernel   string    `json:"kernel,omitempty"`
	BootTime int64     `json:"boot_time,omitempty"` // epoch s
	Load     []float64 `json:"load,omitempty"`
	MemPct   *float64  `json:"mem_pct,omitempty"`
	MemBytes float64   `json:"mem_bytes,omitempty"`
	Disks    []disk    `json:"disks,omitempty"`
}

type disk struct {
	Mount   string  `json:"mount"`
	UsedPct float64 `json:"used_pct"`
	Bytes   float64 `json:"bytes"`
}

func (s *System) Name() string         { return "system" }
func (s *System) Every() time.Duration { return 10 * time.Second }

func (s *System) Poll(context.Context) (any, error) {
	var out systemState
	out.Kernel, _ = s.Host.Read("/proc/sys/kernel/osrelease")
	// btime moves by a second when the clock is disciplined; the nearest 10 s doesn't.
	stat, _ := s.Host.Read("/proc/stat")
	for line := range strings.Lines(stat) {
		if v, ok := strings.CutPrefix(line, "btime "); ok {
			t, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			out.BootTime = (t + 5) / 10 * 10
		}
	}
	load, _ := s.Host.Read("/proc/loadavg")
	if f := strings.Fields(load); len(f) >= 3 {
		for _, x := range f[:3] {
			v, err := strconv.ParseFloat(x, 64)
			if err != nil {
				out.Load = nil
				break
			}
			out.Load = append(out.Load, v)
		}
	}
	meminfo, _ := s.Host.Read("/proc/meminfo")
	mem := map[string]float64{}
	for line := range strings.Lines(meminfo) {
		key, rest, _ := strings.Cut(line, ":")
		if f := strings.Fields(rest); len(f) > 0 {
			mem[key], _ = strconv.ParseFloat(f[0], 64)
		}
	}
	// MemAvailable, not MemFree: the page cache is not memory in use.
	if total, free := mem["MemTotal"], mem["MemAvailable"]; total > 0 && free > 0 && free <= total {
		pct := agent.Round(100*(total-free)/total, 1)
		out.MemPct, out.MemBytes = &pct, total*1024
	}
	for _, m := range s.Disks {
		if size, pct, ok := s.Host.Disk(m); ok {
			out.Disks = append(out.Disks, disk{m, agent.Round(pct, 1), size})
		}
	}
	if out.Load == nil && out.MemPct == nil {
		return out, errors.New("cannot read /proc")
	}
	return out, nil
}

// Sensors is the machine's temperatures.
type Sensors struct{ Host *house.Host }

type temperature struct {
	Chip  string `json:"chip"`
	Label string `json:"label"`
	C     int    `json:"c"`
}

func (s *Sensors) Name() string         { return "sensors" }
func (s *Sensors) Every() time.Duration { return 10 * time.Second }

func (s *Sensors) Poll(context.Context) (any, error) {
	out := []temperature{}
	for _, input := range s.Host.Glob("/sys/class/hwmon/hwmon*/temp*_input") {
		raw, err := s.Host.Read(input)
		milli, convErr := strconv.Atoi(raw)
		if err != nil || convErr != nil || milli < -50_000 || milli > 200_000 {
			continue // an unplugged probe reads as nonsense
		}
		dir := input[:strings.LastIndex(input, "/")]
		chip, _ := s.Host.Read(dir + "/name")
		if chip == "" {
			chip = dir[strings.LastIndex(dir, "/")+1:]
		}
		label, _ := s.Host.Read(strings.TrimSuffix(input, "_input") + "_label")
		if label == "" {
			label = strings.TrimSuffix(input[len(dir)+1:], "_input")
		}
		out = append(out, temperature{chip, label, int(agent.Round(float64(milli)/1000, 0))})
	}
	return map[string]any{"temps": out}, nil
}
