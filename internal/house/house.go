// Package house is the machine an agent runs on, seen through a few functions, so that modules can be run against a
// made-up one in tests and in the demo.
package house

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/icmp"
	"golang.org/x/net/ipv4"
)

// Host is the outside world. The zero value of each field is not usable; start from Real.
type Host struct {
	Root string // prefix for every file read, "" on a real machine
	Now  func() time.Time
	Run  func(ctx context.Context, argv ...string) (string, error) // stdout; the error carries stderr
	Ping func(ctx context.Context, ip string) (bool, error)
	Send func(broadcast string, packet []byte) error // UDP to port 9
	Disk func(mount string) (size, usedPct float64, ok bool)
}

// Real is the machine this process runs on.
func Real() *Host {
	return &Host{Now: time.Now, Run: run, Ping: ping, Send: send, Disk: disk}
}

// Path is where a file really is.
func (h *Host) Path(p string) string { return filepath.Join(h.Root, p) }

// Read returns a file's contents without surrounding space.
func (h *Host) Read(p string) (string, error) {
	b, err := os.ReadFile(h.Path(p))
	return strings.TrimSpace(string(b)), err
}

// Glob lists matching files, without Root.
func (h *Host) Glob(pattern string) []string {
	found, _ := filepath.Glob(h.Path(pattern))
	for i, p := range found {
		found[i] = "/" + strings.TrimPrefix(strings.TrimPrefix(p, h.Root), "/")
	}
	return found
}

func run(ctx context.Context, argv ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second // a grandchild holding the pipes open must not hang the module
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("%s: %w", argv[0], ctx.Err())
	case err != nil:
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return stdout.String(), fmt.Errorf("%s: %s", argv[0], Cut(msg))
		}
		return stdout.String(), fmt.Errorf("%s: %w", argv[0], err)
	}
	return stdout.String(), nil
}

// Cut makes an error message one line, short enough to store and show.
func Cut(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200])
	}
	return s
}

var started = time.Now()

// Uptime is how long the machine has been running, time asleep included.
func (h *Host) Uptime() time.Duration {
	raw, _ := h.Read("/proc/uptime")
	first, _, _ := strings.Cut(raw, " ")
	if s, err := strconv.ParseFloat(first, 64); err == nil {
		return time.Duration(s * float64(time.Second))
	}
	return time.Since(started)
}

// ping sends one echo over an unprivileged ICMP socket, which needs net.ipv4.ping_group_range to cover our group.
// A routing error means unreachable; a refused socket is a setup fault and is returned, so that a missing sysctl
// doesn't read as every machine being off.
func ping(ctx context.Context, ip string) (bool, error) {
	c, err := icmp.ListenPacket("udp4", "0.0.0.0")
	if err != nil {
		return false, fmt.Errorf("cannot open a ping socket (net.ipv4.ping_group_range?): %w", err)
	}
	defer c.Close()
	deadline := time.Now().Add(time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	c.SetDeadline(deadline)
	id := make([]byte, 10)
	rand.Read(id)
	seq := int(id[0])<<8 | int(id[1])
	msg := icmp.Message{Type: ipv4.ICMPTypeEcho, Body: &icmp.Echo{Seq: seq, Data: id[2:]}}
	b, err := msg.Marshal(nil)
	if err != nil {
		return false, err
	}
	dst := &net.UDPAddr{IP: net.ParseIP(ip)}
	if _, err := c.WriteTo(b, dst); err != nil {
		if errors.Is(err, fs.ErrPermission) {
			return false, err
		}
		return false, nil
	}
	buf := make([]byte, 1500)
	for {
		n, from, err := c.ReadFrom(buf)
		if err != nil {
			return false, nil
		}
		reply, err := icmp.ParseMessage(1, buf[:n])
		if err != nil || reply.Type != ipv4.ICMPTypeEchoReply {
			continue
		}
		echo, ok := reply.Body.(*icmp.Echo)
		if addr, isUDP := from.(*net.UDPAddr); ok && isUDP && addr.IP.Equal(dst.IP) && echo.Seq == seq && bytes.Equal(echo.Data, id[2:]) {
			return true, nil
		}
	}
}

func send(broadcast string, packet []byte) error {
	c, err := net.Dial("udp4", net.JoinHostPort(broadcast, "9")) // Go sets SO_BROADCAST on every UDP socket
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = c.Write(packet)
	return err
}

// disk counts as df does: blocks reserved for root are neither used nor free.
func disk(mount string) (size, usedPct float64, ok bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(mount, &st); err != nil || st.Blocks == 0 || st.Blocks < st.Bfree {
		return 0, 0, false
	}
	used := float64(st.Blocks - st.Bfree)
	if used+float64(st.Bavail) == 0 {
		return 0, 0, false
	}
	return float64(st.Blocks) * float64(st.Bsize), 100 * used / (used + float64(st.Bavail)), true
}

// ModTime is when a file was last written, in nanoseconds.
func (h *Host) ModTime(p string) (int64, bool) {
	st, err := os.Stat(h.Path(p))
	if err != nil {
		return 0, false
	}
	return st.ModTime().UnixNano(), true
}
