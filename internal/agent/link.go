package agent

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	mrand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Server is where the control plane is and how to prove who we are.
type Server struct {
	URL    string // https://host[:port]; http only to this machine
	Token  string
	CAFile string // instead of the system's certificates
}

const (
	pingEvery = 15 * time.Second
	pingWait  = 10 * time.Second
)

func (s Server) dialer() (string, *websocket.DialOptions, error) {
	u, err := url.Parse(strings.TrimRight(s.URL, "/"))
	if err != nil || u.Host == "" {
		return "", nil, fmt.Errorf("server %q is not a URL", s.URL)
	}
	switch u.Scheme {
	case "https":
	case "http":
		// The token would cross the network in the clear.
		if ip := net.ParseIP(u.Hostname()); u.Hostname() != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", nil, errors.New("server must be https unless it is on this machine")
		}
	default:
		return "", nil, fmt.Errorf("server %q must start with https://", s.URL)
	}
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.CAFile != "" {
		pem, err := os.ReadFile(s.CAFile)
		if err != nil {
			return "", nil, err
		}
		conf.RootCAs = x509.NewCertPool()
		if !conf.RootCAs.AppendCertsFromPEM(pem) {
			return "", nil, fmt.Errorf("%s holds no certificate", s.CAFile)
		}
	}
	client := &http.Client{
		Transport: &http.Transport{TLSClientConfig: conf, Proxy: http.ProxyFromEnvironment, TLSHandshakeTimeout: 20 * time.Second},
		// Following one would hand the token to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return u.String() + wire.Path, &websocket.DialOptions{
		HTTPClient:   client,
		HTTPHeader:   http.Header{"Authorization": {"Bearer " + s.Token}},
		Subprotocols: []string{wire.Protocol},
	}, nil
}

// Connect keeps a connection to the control plane until ctx ends, reconnecting after 1 s to 30 s.
func (a *Agent) Connect(ctx context.Context, s Server) error {
	target, opts, err := s.dialer()
	if err != nil {
		return err
	}
	wait, lastErr := time.Second, ""
	for {
		began := time.Now()
		err := a.session1(ctx, target, opts)
		if ctx.Err() != nil {
			return nil
		}
		a.settle(ctx)
		if err != nil && err.Error() != lastErr {
			log.Printf("control plane: %v", err)
			lastErr = err.Error()
		}
		if time.Since(began) > time.Minute {
			wait, lastErr = time.Second, ""
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait/2 + mrand.N(wait/2+1)):
		}
		wait = min(wait*2, 30*time.Second)
	}
}

// settle waits after a goodbye, so a machine about to sleep doesn't come back online for its last second. It ends early
// if the module takes the goodbye back; the monotonic clock stands still during suspend, so after a wake it ends soon.
func (a *Agent) settle(ctx context.Context) {
	limit := time.After(10 * time.Second)
	for {
		a.mu.Lock()
		left, wake := a.bye != "", a.wake
		a.mu.Unlock()
		if !left {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-limit:
			a.Leave("")
			return
		case <-wake:
		}
	}
}

// session1 is one connection, from dial to loss.
func (a *Agent) session1(ctx context.Context, target string, opts *websocket.DialOptions) error {
	dialCtx, cancelDial := context.WithTimeout(ctx, 30*time.Second)
	defer cancelDial()
	c, resp, err := websocket.Dial(dialCtx, target, opts)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUnauthorized {
			return errors.New("the token was refused")
		}
		return err
	}
	defer c.CloseNow()
	c.SetReadLimit(wire.MaxFrame)

	// Not derived from ctx: on shutdown the goodbye still has to go out.
	conn, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	write := func(m wire.Message) error {
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		w, done := context.WithTimeout(conn, pingWait)
		defer done()
		return c.Write(w, websocket.MessageText, b)
	}
	if err := write(a.hello()); err != nil {
		return err
	}
	log.Printf("connected to %s", target)

	fail := make(chan error, 2)
	go func() { // read
		for {
			_, b, err := c.Read(conn)
			if err != nil {
				fail <- err
				return
			}
			var m wire.Message
			if err := json.Unmarshal(b, &m); err != nil {
				fail <- err
				return
			}
			switch m.Type {
			case wire.Ack:
				a.ack(m.Seq)
			case wire.Command:
				go a.handle(ctx, m) // outlives this connection: its result waits in the outbox
			}
		}
	}()
	go func() { // notice a dead path: after a failover, nothing else would for many minutes
		for {
			select {
			case <-conn.Done():
				return
			case <-time.After(pingEvery):
			}
			p, done := context.WithTimeout(conn, pingWait)
			err := c.Ping(p)
			done()
			if err != nil {
				fail <- fmt.Errorf("no answer to a ping: %w", err)
				return
			}
		}
	}()

	sent := map[string]string{} // module -> last state sent on this connection
	var sentSeq uint64
	saidBye := false
	for {
		a.mu.Lock()
		var batch []wire.Message
		for _, r := range a.modules {
			if m, ok := a.states[r.Name()]; ok && sent[r.Name()] != string(m.Data)+m.Error {
				sent[r.Name()] = string(m.Data) + m.Error
				batch = append(batch, m)
			}
		}
		for _, m := range a.outbox {
			if m.Seq > sentSeq {
				sentSeq = m.Seq
				m.Age = max(0, a.host.Uptime()-m.born).Milliseconds()
				batch = append(batch, m.Message)
			}
		}
		if a.bye != "" && !saidBye {
			saidBye = true
			batch = append(batch, wire.Message{Type: wire.Bye, Reason: a.bye})
		}
		wake := a.wake
		a.mu.Unlock()
		for _, m := range batch {
			if err := write(m); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			if !saidBye { // a shutdown stops us too, and has already said why
				write(wire.Message{Type: wire.Bye, Reason: wire.ByeStop})
			}
			c.Close(websocket.StatusNormalClosure, "")
			return nil
		case err := <-fail:
			return err
		case <-wake:
		}
	}
}
