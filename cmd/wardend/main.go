// Command wardend is the control plane.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // the container image has no time zones, and schedules need them

	"github.com/abhayprabhakarannair/warden-go/internal/server"
	"github.com/abhayprabhakarannair/warden-go/web"
)

var version = "dev"

const usage = `usage: wardend [command]

  (none)                         run the control plane
  agent add <name>               add an agent, or replace its token; prints the token once
  agent rm <name>                remove an agent and its measurements
  user add <name> [viewer|admin] add a user (an admin if not said), or replace a password and keep the role if not said;
                                 prints the password once
  user rm <name>                 remove a user
  list                           list agents and users
  backup <file>                  write a copy of the database; safe while running
  health                         exit 0 if a running wardend answers
  version                        print the version

environment:
  WARDEND_DB              database file (default wardend.db)
  WARDEND_LISTEN          address to listen on (default 127.0.0.1:8080)
  WARDEND_TLS_CERT, _KEY  certificate and key files; reread when they change
  WARDEND_BEHIND_PROXY    1 allows plain HTTP on other addresses than this machine's, for a proxy that adds TLS
  WARDEND_NTFY            ntfy topic address for alerts; WARDEND_NTFY_TOKEN_FILE its token, if it needs one
  WARDEND_WEBHOOK_FILE    file holding an address that gets alerts as JSON
  TZ                      time zone of schedules and billing months, such as Asia/Kolkata`

func main() {
	flag.Usage = func() { fmt.Fprintln(os.Stderr, usage) }
	flag.Parse()
	if err := run(flag.Args()); err != nil {
		log.Fatal("wardend: ", err)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func run(args []string) error {
	arg := func(i int) string {
		if i < len(args) {
			return args[i]
		}
		return ""
	}
	switch arg(0) {
	case "version":
		fmt.Println(version)
		return nil
	case "health":
		return health()
	case "", "agent", "user", "list", "backup":
	default:
		flag.Usage()
		os.Exit(2)
	}
	path := env("WARDEND_DB", "wardend.db")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if arg(0) == "backup" {
			return fmt.Errorf("there is no database %s: set WARDEND_DB", path)
		}
		log.Print("starting a new database: ", path) // a mistyped path would look like a wardend that forgot everything
	}
	store, err := server.Open(path)
	if err != nil {
		return err
	}
	defer store.Close()
	show := func(secret string, err error) error {
		if err == nil {
			fmt.Println(secret)
			fmt.Fprintln(os.Stderr, "Store it now: it is not kept and can't be shown again.")
		}
		return err
	}
	switch arg(0) + " " + arg(1) {
	case " ":
		return serve(store)
	case "agent add":
		return show(store.AddAgent(arg(2)))
	case "agent rm":
		return store.RemoveAgent(arg(2))
	case "user add":
		return show(store.AddUser(arg(2), arg(3)))
	case "user rm":
		return store.RemoveUser(arg(2))
	case "list ":
		agents, err1 := store.Agents()
		users, err2 := store.Users()
		for _, a := range agents {
			fmt.Printf("agent  %-20s %s\n", a.Name, a.Version)
		}
		for _, u := range users {
			fmt.Printf("user   %-20s %s\n", u.Name, u.Role)
		}
		return errors.Join(err1, err2)
	}
	if arg(0) == "backup" && arg(1) != "" {
		return store.Backup(arg(1))
	}
	flag.Usage()
	os.Exit(2)
	return nil
}

func serve(store *server.Store) error {
	if tz := strings.TrimPrefix(os.Getenv("TZ"), ":"); tz != "" && tz[0] != '/' {
		if _, err := time.LoadLocation(tz); err != nil { // Go would go on in UTC without a word
			return fmt.Errorf("TZ must be a name such as Asia/Kolkata: %w", err)
		}
	}
	token, err1 := fromFile("WARDEND_NTFY_TOKEN_FILE")
	hook, err2 := fromFile("WARDEND_WEBHOOK_FILE")
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	conf := server.Config{Version: version, Ntfy: os.Getenv("WARDEND_NTFY"), NtfyTok: token, Webhook: hook}
	if conf.Ntfy != "" && !server.ValidURL(conf.Ntfy) || conf.Webhook != "" && !server.ValidURL(conf.Webhook) {
		return errors.New("WARDEND_NTFY and the webhook must be http(s) addresses")
	}
	s, err := server.New(store, conf)
	if err != nil {
		return err
	}
	addr := env("WARDEND_LISTEN", "127.0.0.1:8080")
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	cert, key := os.Getenv("WARDEND_TLS_CERT"), os.Getenv("WARDEND_TLS_KEY")
	if cert != "" {
		k := &keypair{cert: cert, key: key}
		if _, err := k.get(nil); err != nil {
			return err
		}
		l = tls.NewListener(l, &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: k.get, NextProtos: []string{"http/1.1"}})
	} else if ip := l.Addr().(*net.TCPAddr).IP; !ip.IsLoopback() && os.Getenv("WARDEND_BEHIND_PROXY") != "1" {
		return fmt.Errorf("refusing plain HTTP on %s: set WARDEND_TLS_CERT and _KEY, or WARDEND_BEHIND_PROXY=1 if a proxy adds TLS", addr)
	}
	if users, err := store.Users(); err == nil && len(users) == 0 {
		log.Print("nobody can log in yet: run `wardend user add <name>`")
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	h := &http.Server{Handler: s.Handler(web.Page()), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute, MaxHeaderBytes: 32 << 10}
	h.BaseContext = func(net.Listener) context.Context { return ctx } // ends open streams on shutdown
	var wg sync.WaitGroup
	wg.Go(func() { s.Run(ctx) })
	wg.Go(func() {
		<-ctx.Done()
		grace, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		h.Shutdown(grace)
	})
	log.Printf("wardend %s on %s", version, l.Addr())
	err = h.Serve(l)
	stop()
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

func fromFile(key string) (string, error) {
	path := os.Getenv(key)
	if path == "" {
		return "", nil
	}
	b, err := os.ReadFile(path)
	return strings.TrimSpace(string(b)), err
}

// keypair rereads the certificate after it is renewed.
type keypair struct {
	cert, key string
	mu        sync.Mutex
	loaded    *tls.Certificate
	at        time.Time
	said      string // the last error logged
}

func (k *keypair) get(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	st, err := os.Stat(k.cert)
	if err == nil && (k.loaded == nil || !st.ModTime().Equal(k.at)) {
		var c tls.Certificate
		if c, err = tls.LoadX509KeyPair(k.cert, k.key); err == nil {
			k.loaded, k.at = &c, st.ModTime()
		}
	}
	if k.loaded == nil {
		return nil, err
	}
	if err != nil && err.Error() != k.said {
		log.Printf("still using the old certificate: %v", err)
		k.said = err.Error()
	}
	return k.loaded, nil // a renewal caught halfway: the old one still works
}

func health() error {
	scheme := "http"
	if os.Getenv("WARDEND_TLS_CERT") != "" {
		scheme = "https"
	}
	_, port, err := net.SplitHostPort(env("WARDEND_LISTEN", "127.0.0.1:8080"))
	if err != nil {
		return err
	}
	// To ourselves, where the certificate's name can't match.
	c := http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}
	resp, err := c.Get(scheme + "://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return nil
}
