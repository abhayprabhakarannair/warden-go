package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// target is somewhere alerts are sent. Its column in the database is 1 once an alert was sent there and 2 once its end
// was, so what fails is tried again, there and nowhere else.
type target struct {
	column string
	send   func(context.Context, Alert) error
	wait   time.Duration // after a failure, doubled each time
	next   time.Time
	hour   time.Time
	sent   map[string]int // by agent, this hour
}

// mostSent is how many messages about one agent go out in an hour. One that flaps, or that someone took over, must not
// use up what the notification service allows, or nobody hears about the others.
const mostSent = 20

// errRefused means that the message is at fault and not the target.
var errRefused = errors.New("the message was refused")

func (s *Server) notify(ctx context.Context) error {
	var errs error
	for _, t := range s.targets {
		now := s.now()
		if now.Before(t.next) {
			continue
		}
		if err := s.notifyOne(ctx, t, now); err != nil {
			t.wait = min(max(2*t.wait, 10*time.Second), 10*time.Minute)
			t.next = now.Add(t.wait)
			errs = errors.Join(errs, fmt.Errorf("%s: %w", t.column, err))
		} else {
			t.wait = 0
		}
	}
	return errs
}

func (s *Server) notifyOne(ctx context.Context, t *target, now time.Time) error {
	// Not what is long over: nobody wants a year of it on the day they set this up.
	list, err := s.store.alerts("WHERE (closed = 0 OR closed > ?) AND ("+t.column+" = 0 OR "+t.column+" = 1 AND closed > 0) ORDER BY id",
		now.Add(-24*time.Hour).UnixMilli())
	if err != nil {
		return err
	}
	for _, a := range list {
		told := 1
		if a.Closed > 0 {
			told = 2
		}
		if h := now.Truncate(time.Hour); h != t.hour {
			t.hour, t.sent = h, map[string]int{}
		}
		if n := t.sent[a.Agent]; !a.Muted && n <= mostSent {
			out := a
			if n == mostSent {
				out = Alert{Key: a.Agent + "/flood", Agent: a.Agent, Severity: "warning", Opened: now.UnixMilli(), Text: "Too many alerts about " + a.Agent + ": the rest of this hour's are only on the page"}
			}
			t.sent[a.Agent]++
			if err := t.send(ctx, out); errors.Is(err, errRefused) {
				log.Printf("%s: alert %d: %v", t.column, a.ID, err) // and on to the next
			} else if err != nil {
				t.sent[a.Agent]--
				return err
			}
		}
		if _, err := s.store.db.Exec("UPDATE alerts SET "+t.column+" = ? WHERE id = ? AND severity = ?", told, a.ID, a.Severity); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) ntfy(ctx context.Context, a Alert) error {
	title, tag, priority := a.Text, "warning", "default"
	body := "since " + time.UnixMilli(a.Opened).Format("Mon 15:04")
	if a.Closed > 0 {
		title, tag = "Over: "+a.Text, "white_check_mark"
		body = "lasted " + time.Duration((a.Closed-a.Opened)*int64(time.Millisecond)).Round(time.Second).String()
	} else if a.Severity == "critical" {
		tag, priority = "rotating_light", "high"
	}
	h := http.Header{"Title": {wire.Clean(title, 250)}, "Tags": {tag}, "Priority": {priority}}
	if s.conf.NtfyTok != "" {
		h.Set("Authorization", "Bearer "+s.conf.NtfyTok)
	}
	return post(ctx, s.conf.Ntfy, h, []byte(body))
}

func (s *Server) webhook(ctx context.Context, a Alert) error {
	b, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return post(ctx, s.conf.Webhook, http.Header{"Content-Type": {"application/json"}}, b)
}

func post(ctx context.Context, url string, h http.Header, body []byte) error {
	ctx, done := context.WithTimeout(ctx, 15*time.Second)
	defer done()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return errors.New("bad address")
	}
	req.Header = h
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		// The address can hold a secret (a webhook's usually does), and the plain error quotes it.
		return errors.Unwrap(err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	switch {
	case resp.StatusCode < 300:
		return nil
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge || resp.StatusCode == http.StatusUnprocessableEntity:
		return fmt.Errorf("%w: HTTP %d", errRefused, resp.StatusCode)
	}
	return fmt.Errorf("HTTP %d", resp.StatusCode)
}
