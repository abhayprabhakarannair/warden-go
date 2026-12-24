package modules

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Adblock is OpenWrt's adblock: whether it runs and how many domains it blocks. A download that fails at boot leaves
// it running with none, which nobody notices from its status alone.
type Adblock struct{ Host *house.Host }

func (a *Adblock) Name() string         { return "adblock" }
func (a *Adblock) Every() time.Duration { return 30 * time.Second }

func (a *Adblock) Poll(context.Context) (any, error) {
	raw, err := a.Host.Read("/var/run/adblock/adblock.runtime.json")
	if err != nil {
		return nil, err
	}
	var r struct {
		Status  string `json:"adblock_status"`
		Domains any    `json:"blocked_domains"` // "237,142" or 237142, by version
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&r); err != nil {
		return nil, err
	}
	digits := strings.Map(func(c rune) rune {
		if c >= '0' && c <= '9' {
			return c
		}
		return -1
	}, fmt.Sprint(r.Domains))
	n, _ := strconv.Atoi(digits)
	return wire.Adblock{Status: r.Status, Domains: n}, nil
}
