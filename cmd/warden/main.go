// Command warden is the agent: it watches one machine and does what the control plane asks of it.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"os/user"
	"strconv"
	"sync"
	"syscall"

	"github.com/abhayprabhakarannair/warden-go/internal/agent"
	"github.com/abhayprabhakarannair/warden-go/internal/house"
	"github.com/abhayprabhakarannair/warden-go/internal/modules"
)

var version = "dev"

const usage = `usage: warden [-config file] [command]

  (none)    run the agent
  helper    run the router helper, as root (see docs/openwrt.md)
  check     check the configuration and the files it names, and exit
  version   print the version`

func main() {
	log.SetFlags(0) // logread and journald have their own clock
	path := flag.String("config", "/etc/warden/warden.json", "configuration file")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	var err error
	switch flag.Arg(0) {
	case "":
		err = run(ctx, *path)
	case "helper":
		err = helper(ctx, *path)
	case "check":
		var c *modules.Config
		if c, err = modules.Load(*path); err == nil {
			err = c.CheckFiles()
		}
		if err == nil {
			fmt.Println("ok")
		}
	case "version":
		fmt.Println(version)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal("warden: ", err)
	}
}

func run(ctx context.Context, path string) error {
	c, err := modules.Load(path)
	if err != nil {
		return err
	}
	token, err := modules.Secret(c.TokenFile)
	if err != nil {
		return fmt.Errorf("token: %w", err)
	}
	// Whatever it starts can't gain rights either. The router's init can't set this for a service outside a jail.
	const prSetNoNewPrivs = 38
	if _, _, e := syscall.AllThreadsSyscall(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0); e != 0 {
		return fmt.Errorf("no_new_privs: %w (a warden built with cgo can't do this: use build.sh)", e)
	}
	host := house.Real()
	a := agent.New(version, host)
	if err := c.Build(a, host); err != nil {
		return err
	}
	var wg sync.WaitGroup
	defer wg.Wait()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	wg.Go(func() { a.Run(ctx) })
	return a.Connect(ctx, agent.Server{URL: c.Server, Token: token, CAFile: c.CAFile})
}

func helper(ctx context.Context, path string) error {
	c, err := modules.Load(path)
	if err != nil {
		return err
	}
	h, err := c.Helper(house.Real())
	if err != nil {
		return err
	}
	h.Load()
	l, err := listen(c.Links.Helper)
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	done := make(chan struct{})
	go func() {
		defer close(done)
		h.Run(ctx)
	}()
	h.Serve(ctx, l)
	<-done // it takes the rules away
	return nil
}

// listen opens the socket for root and the warden group only.
func listen(socket string) (net.Listener, error) {
	g, err := user.LookupGroup("warden")
	if err != nil {
		return nil, err
	}
	gid, err := strconv.Atoi(g.Gid)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	old := syscall.Umask(0o177)
	l, err := net.Listen("unix", socket)
	syscall.Umask(old)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(os.Chown(socket, 0, gid), os.Chmod(socket, 0o660)); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}
