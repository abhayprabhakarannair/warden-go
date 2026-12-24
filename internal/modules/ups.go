package modules

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// UPS reads a UPS from NUT's upsd over its own protocol, so upsc isn't needed.
type UPS struct {
	Emit Emit
	UPS  string // name in upsd
	Addr string // host:port

	was string
}

func (u *UPS) Name() string         { return "ups" }
func (u *UPS) Every() time.Duration { return 5 * time.Second }

func (u *UPS) Poll(ctx context.Context) (any, error) {
	vars, err := u.read(ctx)
	if err != nil {
		return nil, err
	}
	num := func(key string, scale float64) *float64 {
		v, err := strconv.ParseFloat(vars[key], 64)
		if err != nil || v < 0 || math.IsInf(v, 0) || math.IsNaN(v) {
			return nil
		}
		n := math.Round(v * scale)
		return &n
	}
	flags := strings.Fields(vars["ups.status"])
	out := wire.UPS{Status: "unknown", ChargePct: num("battery.charge", 1), RuntimeMin: num("battery.runtime", 1.0/60), LoadPct: num("ups.load", 1)}
	switch {
	case slices.Contains(flags, "LB"):
		out.Status = "low"
	case slices.Contains(flags, "OB"):
		out.Status = "battery"
	case slices.Contains(flags, "OL"):
		out.Status = "mains"
	}
	if rating := num("ups.realpower.nominal", 1); rating != nil {
		out.Watts = num("ups.load", *rating/100)
	}
	if out.Status != "unknown" {
		if u.was != "" && u.was != out.Status {
			data := map[string]any{"status": out.Status}
			if out.ChargePct != nil {
				data["charge_pct"] = *out.ChargePct
			}
			u.Emit("ups_"+out.Status, data)
		}
		u.was = out.Status
	}
	return out, nil
}

func (u *UPS) read(ctx context.Context) (map[string]string, error) {
	d := net.Dialer{Timeout: 5 * time.Second}
	c, err := d.DialContext(ctx, "tcp", u.Addr)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := fmt.Fprintf(c, "LIST VAR %s\n", u.UPS); err != nil {
		return nil, err
	}
	vars, prefix := map[string]string{}, "VAR "+u.UPS+" "
	for s := bufio.NewScanner(c); s.Scan(); {
		line := s.Text()
		switch {
		case strings.HasPrefix(line, "ERR "):
			return nil, errors.New("upsd: " + line[4:])
		case strings.HasPrefix(line, "END LIST VAR"):
			return vars, nil
		case strings.HasPrefix(line, prefix):
			key, value, _ := strings.Cut(line[len(prefix):], " ")
			if v, err := strconv.Unquote(value); err == nil {
				vars[key] = v
			}
		}
	}
	return nil, errors.New("upsd: the list was cut short")
}
