package wire

import (
	"context"
	"net"
	"net/http"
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

// The path dies without a word, as it does when the router fails over.
func TestWatchNoticesADeadPath(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		here, there := net.Pipe()
		l := oneConn{make(chan net.Conn, 1)}
		l.c <- there
		alive, die := context.WithCancel(t.Context())
		srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			c.Read(alive) // answers pings until then
			<-t.Context().Done()
		})}
		go srv.Serve(l)
		defer close(l.c)
		c, _, err := websocket.Dial(t.Context(), "ws://x/", &websocket.DialOptions{HTTPClient: &http.Client{Transport: &http.Transport{
			DialContext: func(context.Context, string, string) (net.Conn, error) { return here, nil },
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
		die()
		select {
		case <-gone:
		case <-time.After(30 * time.Second):
			t.Fatal("a dead path looks alive")
		}
	})
}
