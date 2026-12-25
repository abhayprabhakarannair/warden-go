package wire

import (
	"context"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/coder/websocket"
)

type oneConn struct{ c chan net.Conn }

func (l oneConn) Accept() (net.Conn, error) {
	if c, ok := <-l.c; ok {
		return c, nil
	}
	return nil, net.ErrClosed
}
func (l oneConn) Close() error   { return nil }
func (l oneConn) Addr() net.Addr { return &net.TCPAddr{} }

// path loses what is sent once it is dead, and nobody is told.
type path struct {
	net.Conn
	dead atomic.Bool
}

func (p *path) Write(b []byte) (int, error) {
	if p.dead.Load() {
		return len(b), nil
	}
	return p.Conn.Write(b)
}

// The path dies without a word, as it does when the router fails over.
func TestWatchNoticesADeadPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		here, there := net.Pipe()
		line := &path{Conn: here}
		l := oneConn{make(chan net.Conn, 1)}
		l.c <- there
		srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			c.Read(t.Context()) // answers pings
		})}
		go srv.Serve(l)
		defer close(l.c)
		c, _, err := websocket.Dial(t.Context(), "ws://x/", &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) { return line, nil },
		}}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		go c.Read(t.Context())
		gone := make(chan error, 1)
		go func() { gone <- Watch(t.Context(), c) }()
		select {
		case err := <-gone:
			t.Fatal("gave up a path that works: ", err)
		case <-time.After(10 * time.Minute):
		}
		line.dead.Store(true)
		select {
		case <-gone:
		case <-time.After(30 * time.Second):
			t.Fatal("a dead path looks alive")
		}
	})
}
