package wire

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/coder/websocket"
)

// Wait is how long either end gives the other to take a message or answer a ping.
const Wait = 10 * time.Second

// Send writes one message.
func Send(ctx context.Context, c *websocket.Conn, m Message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	ctx, done := context.WithTimeout(ctx, Wait)
	defer done()
	return c.Write(ctx, websocket.MessageText, b)
}

// Read waits for the next message.
func Read(ctx context.Context, c *websocket.Conn) (m Message, err error) {
	_, b, err := c.Read(ctx)
	if err != nil {
		return m, err
	}
	return m, json.Unmarshal(b, &m)
}

// Watch pings until ctx ends or nobody answers. After a failover nothing else would show a dead path for many minutes.
func Watch(ctx context.Context, c *websocket.Conn) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(15 * time.Second):
		}
		ping, done := context.WithTimeout(ctx, Wait)
		err := c.Ping(ping)
		done()
		if err != nil {
			return fmt.Errorf("no answer to a ping: %w", err)
		}
	}
}
