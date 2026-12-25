package demo

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/server"
)

// everything is the whole system: control plane, both agents and the router helper, over real sockets.
type everything struct {
	*Home
	t        *testing.T
	store    *server.Store
	web      *httptest.Server
	wan      *cable // between the router and the control plane
	password string
}

func start(t *testing.T) *everything {
	t.Helper()
	dir := t.TempDir()
	store, err := server.Open(filepath.Join(dir, "e2e.db"))
	if err != nil {
		t.Fatal(err)
	}
	router, _ := store.AddAgent("router")
	pc, _ := store.AddAgent("desktop")
	password, _ := store.AddUser("ann", server.Admin)
	s, err := server.New(store, server.Config{})
	if err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(s.Handler(fstest.MapFS{}))
	wan := newCable(t, web.Listener.Addr().String())
	ctx, cancel := context.WithCancel(context.Background())
	h, err := New(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	h.Boot = time.Second
	h.PC(agent.Server{URL: web.URL, Token: pc})
	h.PCOn()
	var wg sync.WaitGroup
	wg.Go(func() { s.Run(ctx) })
	wg.Go(func() {
		if err := h.Router(agent.Server{URL: "http://" + wan.Addr().String(), Token: router}); err != nil {
			t.Error(err)
		}
	})
	wg.Go(func() { h.Live(100 * time.Millisecond) })
	t.Cleanup(func() {
		cancel()
		wg.Wait()
		web.CloseClientConnections()
		web.Close()
		store.Close()
	})
	return &everything{h, t, store, web, wan, password}
}

// cable is a TCP connection the test can cut.
type cable struct {
	net.Listener
	mu    sync.Mutex
	out   bool
	conns []net.Conn
}

func newCable(t *testing.T, to string) *cable {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &cable{Listener: l}
	t.Cleanup(func() { l.Close(); c.cut(true) })
	go func() {
		for {
			a, err := l.Accept()
			if err != nil {
				return
			}
			b, err := net.Dial("tcp", to)
			c.mu.Lock()
			if err != nil || c.out {
				a.Close()
				if b != nil {
					b.Close()
				}
			} else {
				c.conns = append(c.conns, a, b)
				go func() { io.Copy(a, b); a.Close() }()
				go func() { io.Copy(b, a); b.Close() }()
			}
			c.mu.Unlock()
		}
	}()
	return c
}

func (c *cable) cut(out bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.out = out
	if out {
		for _, x := range c.conns {
			x.Close()
		}
		c.conns = nil
	}
}

func (e *everything) call(method, path string, body, into any) int {
	e.t.Helper()
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest(method, e.web.URL+path, bytes.NewReader(b))
	req.SetBasicAuth("ann", e.password)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if into != nil {
		if err := json.Unmarshal(raw, into); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, raw)
		}
	}
	return resp.StatusCode
}

func (e *everything) agent(name string) server.Agent {
	e.t.Helper()
	var list []server.Agent
	e.call("GET", "/api/agents", nil, &list)
	for _, a := range list {
		if a.Name == name {
			return a
		}
	}
	e.t.Fatalf("no agent %s", name)
	return server.Agent{}
}

func (e *everything) until(what string, ok func() bool) {
	e.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok() {
			return
		}
	}
	e.t.Fatalf("never happened: %s", what)
}

func (e *everything) events(agent string) (kinds []string) {
	list, err := e.store.Events(agent, 1<<60, 500)
	if err != nil {
		e.t.Fatal(err)
	}
	for _, ev := range list {
		kinds = append(kinds, ev.Kind)
	}
	return kinds
}

func (e *everything) do(agent, name string, args map[string]string) server.CommandLog {
	e.t.Helper()
	var c server.CommandLog
	if code := e.call("POST", "/api/agents/"+agent+"/commands", map[string]any{"name": name, "args": args}, &c); code != 200 {
		e.t.Fatalf("%s: HTTP %d", name, code)
	}
	return c
}

func TestRouting(t *testing.T) {
	t.Parallel()
	e := start(t)
	e.until("the router reports devices", func() bool {
		b, _ := json.Marshal(e.agent("router").Modules)
		return strings.Contains(string(b), "tv-box") && strings.Contains(string(b), "can_route")
	})
	var c server.CommandLog
	e.call("POST", "/api/agents/router/commands", map[string]any{"name": "route", "minutes": 60, "args": map[string]string{"device": "192.0.2.11", "link": "lte"}}, &c)
	if c.Status != server.OK || c.By != "ann" {
		t.Fatalf("%+v", c)
	}
	rule := "1500:\tfrom 192.0.2.11 lookup 3"
	if got := e.Rules(); !slices.Equal(got, []string{rule}) || !slices.Contains(e.Flushed(), "192.0.2.11") {
		t.Fatal(got)
	}
	jobs, _ := e.store.Jobs()
	if len(jobs) != 1 || jobs[0].Args["link"] != "auto" || time.Until(time.UnixMilli(jobs[0].Next)) > time.Hour {
		t.Fatalf("%+v", jobs)
	}
	time.Sleep(1500 * time.Millisecond) // the look it takes after a change is over: only the regular one is left
	e.LoseRules()
	e.until("the rule comes back after mwan3 restarts", func() bool { return slices.Equal(e.Rules(), []string{rule}) })
	e.Set("lte", func(l *Link) { l.Status = "offline" })
	e.until("the device leaves a dead link", func() bool { return len(e.Rules()) == 0 })
	e.until("the outage is recorded", func() bool { return slices.Contains(e.events("router"), "link_down") })
	e.Set("lte", func(l *Link) { l.Status = "online" })
	e.until("the device returns", func() bool { return slices.Equal(e.Rules(), []string{rule}) })

	if c := e.do("router", "route", map[string]string{"device": "192.0.2.120", "link": "lte"}); c.Status != server.Failed || !strings.Contains(c.Output, "reservation") {
		t.Fatalf("%+v", c)
	}
	if c := e.do("router", "route", map[string]string{"device": "192.0.2.11", "link": "auto"}); c.Status != server.OK {
		t.Fatalf("%+v", c)
	}
	if jobs, _ := e.store.Jobs(); len(jobs) != 0 || len(e.Rules()) != 0 {
		t.Fatalf("%+v %v", jobs, e.Rules())
	}
}

func TestPower(t *testing.T) {
	t.Parallel()
	e := start(t)
	pc := func() server.Agent { return e.agent("desktop") }
	e.until("the PC is online", func() bool { return pc().Online && pc().Modules["ups"].At > 0 })
	e.until("the router is online", func() bool { return e.agent("router").Online })
	if c := e.do("desktop", "shutdown", nil); c.Status != server.OK {
		t.Fatalf("%+v", c)
	}
	e.until("the PC is off", func() bool { a := pc(); return !a.Online && a.Reason == "shutdown" })
	if code := e.call("POST", "/api/agents/desktop/commands", map[string]any{"name": "shutdown"}, nil); code != 409 {
		t.Fatalf("command to a PC that is off: %d", code)
	}
	if c := e.do("router", "wake", map[string]string{"machine": "desktop"}); c.Status != server.OK {
		t.Fatalf("%+v", c)
	}
	e.until("the PC is back", func() bool { return pc().Online })
	if c := e.do("desktop", "reboot", nil); c.Status != server.OK {
		t.Fatalf("%+v", c)
	}
	e.until("the PC restarts", func() bool { a := pc(); return !a.Online && a.Reason == "reboot" })
	e.until("the PC is back again", func() bool { return pc().Online })
}

func TestNothingIsLostWhileCutOff(t *testing.T) {
	t.Parallel()
	e := start(t)
	router := func() server.Agent { return e.agent("router") }
	e.until("the router is online", func() bool { return router().Online && router().Modules["links"].At > 0 })
	e.wan.cut(true)
	e.until("the control plane notices", func() bool { a := router(); return !a.Online && a.Reason == "lost" })
	for _, status := range []string{"offline", "online", "offline", "online"} {
		e.Set("cable", func(l *Link) { l.Status = status })
		time.Sleep(1200 * time.Millisecond) // the module looks once a second
	}
	if slices.Contains(e.events("router"), "link_down") {
		t.Fatal("the cable isn't cut")
	}
	e.wan.cut(false)
	e.until("every change is recorded, once", func() bool {
		var got []string
		for _, k := range e.events("router") {
			if strings.HasPrefix(k, "link_") {
				got = append(got, k)
			}
		}
		return slices.Equal(got, []string{"link_up", "link_down", "link_up", "link_down"})
	})
	if _, err := e.store.AddAgent("router"); err != nil {
		t.Fatal(err)
	}
	e.until("a replaced token ends the connection", func() bool { return !router().Online })
	if err := e.store.RemoveAgent("desktop"); err != nil {
		t.Fatal(err)
	}
	e.until("a removed agent is gone", func() bool {
		var list []server.Agent
		e.call("GET", "/api/agents", nil, &list)
		return len(list) == 1
	})
}

// What a page sees: everything at first, then each change, until its login ends.
func TestPage(t *testing.T) {
	t.Parallel()
	e := start(t)
	e.until("the PC is online", func() bool { a := e.agent("desktop"); return a.Online && a.Modules["ups"].At > 0 })
	login, err := http.Post(e.web.URL+"/api/login", "application/json", strings.NewReader(`{"name":"ann","password":"`+e.password+`"}`))
	if err != nil || login.StatusCode != 200 {
		t.Fatal(login, err)
	}
	login.Body.Close()
	as := func(method, path string) *http.Response {
		t.Helper()
		req, _ := http.NewRequest(method, e.web.URL+path, nil)
		req.AddCookie(login.Cookies()[0])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { resp.Body.Close() })
		return resp
	}
	lines := bufio.NewScanner(as("GET", "/api/stream").Body)
	lines.Buffer(nil, 1<<20)
	kind := ""
	see := func(want, containing string) { // skips to a message of that kind with that in it
		t.Helper()
		for lines.Scan() {
			if k, ok := strings.CutPrefix(lines.Text(), "event: "); ok {
				kind = k
			} else if kind == want && strings.HasPrefix(lines.Text(), "data: ") && strings.Contains(lines.Text(), containing) {
				return
			}
		}
		t.Fatalf("the stream ended without %s %s", want, containing)
	}
	see("hello", `"desktop"`)

	e.Battery(true)
	see("event", `"ups_battery"`)
	see("alerts", "runs on battery")

	plan := map[string]any{"agent": "router", "name": "wake", "args": map[string]string{"machine": "desktop"}, "next": time.Now().Add(time.Second).UnixMilli()}
	if code := e.call("POST", "/api/jobs", plan, nil); code != 200 {
		t.Fatal(code)
	}
	see("jobs", `"wake"`)
	see("command", `"by":"ann (schedule)"`)
	see("command", `"status":"ok"`)

	as("POST", "/api/logout")
	for lines.Scan() { // it ends, or the test times out
	}
}
