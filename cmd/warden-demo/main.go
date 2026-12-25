// Command warden-demo shows the whole system on one computer, with a made-up home. Nothing outside it is touched.
package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"math"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/demo"
	"github.com/abhayprabhakarannair/warden-go/internal/server"
	"github.com/abhayprabhakarannair/warden-go/web"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:8080", "address, on this machine only")
	flag.Parse()
	log.SetFlags(0)
	if err := run(*listen); err != nil {
		log.Fatal(err)
	}
}

func run(listen string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	dir, err := os.MkdirTemp("", "warden-demo")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "demo.db")
	store, err := server.Open(path)
	if err != nil {
		return err
	}
	defer store.Close()
	router, err1 := store.AddAgent("router")
	pc, err2 := store.AddAgent("desktop")
	password, err3 := store.AddUser("demo", server.Admin)
	guest, err4 := store.AddUser("guest", server.Viewer)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return err
	}
	if err := past(path); err != nil {
		return err
	}
	s, err := server.New(store, server.Config{Version: "demo"})
	if err != nil {
		return err
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		return err
	}
	if !l.Addr().(*net.TCPAddr).IP.IsLoopback() {
		return fmt.Errorf("%s: the demo only listens on this machine", listen)
	}
	h := &http.Server{Handler: s.Handler(web.Page()), BaseContext: func(net.Listener) context.Context { return ctx }}
	go h.Serve(l)
	defer h.Close()
	go s.Run(ctx)

	home, err := demo.New(ctx, dir)
	if err != nil {
		return err
	}
	url := "http://" + l.Addr().String()
	home.PC(agent.Server{URL: url, Token: pc})
	home.PCOn()
	go home.Live(time.Second)
	go func() { // something to look at: the second link goes bad, then the third drops for a while
		for _, step := range []struct {
			after  time.Duration
			link   string
			change func(*demo.Link)
		}{
			{25 * time.Second, "cable", func(l *demo.Link) { l.Loss = 0.09 }},
			{5 * time.Minute, "lte", func(l *demo.Link) { l.Status = "offline" }},
			{4 * time.Minute, "lte", func(l *demo.Link) { l.Status = "online" }},
			{time.Minute, "cable", func(l *demo.Link) { l.Loss = 0 }},
		} {
			select {
			case <-ctx.Done():
				return
			case <-time.After(step.after):
				home.Set(step.link, step.change)
			}
		}
	}()
	fmt.Printf("\n  %s\n  name      demo\n  password  %s\n\n  To look only: guest, %s\n\n", url, password, guest)
	return home.Router(agent.Server{URL: url, Token: router})
}

// past makes up a month of history, so the charts have something to show.
func past(path string) error {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().Truncate(time.Minute)
	links := []struct {
		name          string
		rx, latency   float64
		lossy, outage bool
	}{{"fiber", 26e6, 9, false, false}, {"cable", 4e5, 31, true, false}, {"lte", 2.4e6, 58, false, true}}
	id := 0
	add := func(agent, metric string, f func(t time.Time) (float64, bool)) {
		id++
		if _, e := tx.Exec("INSERT INTO series (id, agent, metric) VALUES (?, ?, ?)", id, agent, metric); e != nil {
			err = e
			return
		}
		for t := now.Add(-48 * time.Hour); t.Before(now); t = t.Add(time.Minute) {
			if v, ok := f(t); ok {
				tx.Exec("INSERT INTO minutes (series, t, v) VALUES (?, ?, ?)", id, t.UnixMilli(), v)
			}
		}
		for t := now.Add(-30 * 24 * time.Hour).Truncate(time.Hour); t.Before(now.Truncate(time.Hour)); t = t.Add(time.Hour) {
			if v, ok := f(t); ok {
				tx.Exec("INSERT INTO hours (series, t, v) VALUES (?, ?, ?)", id, t.UnixMilli(), v)
			}
		}
	}
	busy := func(t time.Time) float64 { // evenings are busy, nights are not
		h := float64(t.Hour()) + float64(t.Minute())/60
		return 0.12 + math.Exp(-(h-21)*(h-21)/12) + 0.35*math.Exp(-(h-12)*(h-12)/18)
	}
	for _, l := range links {
		down := func(t time.Time) bool {
			return l.outage && t.YearDay()%5 == 2 && t.Hour() >= 15 && t.Hour() < 18
		}
		when := func(f func(time.Time) float64) func(time.Time) (float64, bool) {
			return func(t time.Time) (float64, bool) { return f(t), !down(t) }
		}
		rx := when(func(t time.Time) float64 { return l.rx * busy(t) * (0.6 + 0.8*rand.Float64()) })
		add("router", "rx:"+l.name, rx)
		add("router", "tx:"+l.name, func(t time.Time) (float64, bool) { v, ok := rx(t); return v / 9, ok })
		add("router", "latency:"+l.name, when(func(t time.Time) float64 { return l.latency * (1 + 0.5*busy(t)*rand.Float64()) }))
		add("router", "loss:"+l.name, when(func(t time.Time) float64 {
			if l.lossy && t.Hour() >= 20 {
				return 4 + 5*rand.Float64()
			}
			return 0.4 * rand.Float64()
		}))
		add("router", "up:"+l.name, func(t time.Time) (float64, bool) {
			if down(t) {
				return 0, true
			}
			return 1, true
		})
		for d := range 31 {
			day := now.AddDate(0, 0, d-30)
			gb := l.rx / 8 * 86400 * 0.3 * (0.7 + 0.6*rand.Float64())
			tx.Exec("INSERT INTO usage (agent, link, day, rx, tx) VALUES ('router', ?, ?, ?, ?)", l.name, day.Format(time.DateOnly), int64(gb), int64(gb/9))
		}
	}
	always := func(f func(time.Time) float64) func(time.Time) (float64, bool) {
		return func(t time.Time) (float64, bool) { return f(t), true }
	}
	evening := func(f func(time.Time) float64) func(time.Time) (float64, bool) {
		return func(t time.Time) (float64, bool) { return f(t), t.Hour() >= 9 }
	}
	add("router", "load", always(func(t time.Time) float64 { return 0.1 + 0.5*busy(t)*rand.Float64() }))
	add("router", "mem", always(func(t time.Time) float64 { return 49 + 4*busy(t) }))
	add("router", "devices", always(func(t time.Time) float64 { return math.Round(4 + 4*busy(t)) }))
	add("desktop", "load", evening(func(t time.Time) float64 { return 0.4 + 5*busy(t)*rand.Float64() }))
	add("desktop", "mem", evening(func(t time.Time) float64 { return 26 + 30*busy(t) }))
	add("desktop", "temp:k10temp", evening(func(t time.Time) float64 { return 48 + 24*busy(t) + 2*rand.Float64() }))
	if err != nil {
		return err
	}
	return tx.Commit()
}
