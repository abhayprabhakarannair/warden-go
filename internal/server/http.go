package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

const cookieName = "__Host-warden" // the prefix keeps other sites of the same domain from setting one

type userKey struct{}

func who(r *http.Request) User { u, _ := r.Context().Value(userKey{}).(User); return u }

// Handler serves agents, the API and, if there is one, the page.
func (s *Server) Handler(page fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+wire.Path, s.serveAgent)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		broken := len(s.failing) > 0
		s.mu.Unlock()
		if broken {
			http.Error(w, "it can't do its work: see its log", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, "ok")
	})
	if page == nil {
		mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "this wardend was built without its page: build it with ./build.sh", http.StatusNotFound)
		})
	} else {
		files := http.FileServerFS(page)
		mux.Handle("GET /", files)
		mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
			// Their names change with what is in them. A name that isn't there may be soon.
			if _, err := fs.Stat(page, r.URL.Path[1:]); err == nil {
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			files.ServeHTTP(w, r)
		})
	}
	mux.HandleFunc("POST /api/login", s.login)

	see := func(pattern string, h func(*http.Request) (any, error)) { mux.HandleFunc(pattern, s.api(Viewer, h)) }
	do := func(pattern string, h func(*http.Request) (any, error)) { mux.HandleFunc(pattern, s.api(Admin, h)) }

	mux.HandleFunc("GET /api/stream", s.stream)
	mux.HandleFunc("GET /metrics", s.prometheus)
	see("POST /api/logout", func(r *http.Request) (any, error) {
		if c, err := r.Cookie(cookieName); err == nil {
			return nil, s.store.endSession(c.Value)
		}
		return nil, nil
	})
	see("GET /api/agents", func(*http.Request) (any, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		b, err := json.Marshal(sortedAgents(s.agents))
		return json.RawMessage(b), err
	})
	see("GET /api/events", func(r *http.Request) (any, error) {
		return s.store.Events(r.FormValue("agent"), number(r, "before", 1<<60, 1<<60), int(number(r, "limit", 100, 500)))
	})
	see("GET /api/commands", func(r *http.Request) (any, error) {
		return s.store.Commands(number(r, "before", 1<<60, 1<<60), int(number(r, "limit", 100, 500)))
	})
	see("GET /api/series", s.series)
	see("GET /api/usage", func(r *http.Request) (any, error) {
		return s.store.Usage(r.FormValue("agent"), s.now().AddDate(0, 0, -int(number(r, "days", 30, 400))).Format(time.DateOnly))
	})

	do("POST /api/agents/{agent}/commands", func(r *http.Request) (any, error) {
		var in struct {
			Name    string            `json:"name"`
			Args    map[string]string `json:"args"`
			Minutes int               `json:"minutes"` // route only: how long until back to automatic
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		if in.Name == "route" {
			if in.Minutes < 0 || in.Minutes > 7*24*60 {
				return nil, Refused("minutes must be at most a week")
			}
			return s.Route(r.Context(), r.PathValue("agent"), in.Args["device"], in.Args["link"], who(r).Name, time.Duration(in.Minutes)*time.Minute)
		}
		return s.Do(r.Context(), r.PathValue("agent"), in.Name, in.Args, who(r).Name, 15*time.Second)
	})
	do("POST /api/jobs", func(r *http.Request) (any, error) {
		var j Job
		if err := body(r, &j); err != nil {
			return nil, err
		}
		if j.Cron != "" {
			j.Next = 0
		}
		j.By, j.Back = who(r).Name, false
		return nil, s.AddJob(j)
	})
	do("PATCH /api/jobs/{id}", func(r *http.Request) (any, error) {
		var in struct {
			Enabled bool `json:"enabled"`
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, ErrNotFound
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		return nil, s.EnableJob(id, in.Enabled)
	})
	do("DELETE /api/jobs/{id}", func(r *http.Request) (any, error) {
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil {
			return nil, ErrNotFound
		}
		return nil, s.RemoveJob(id)
	})
	do("POST /api/mutes", func(r *http.Request) (any, error) {
		var in struct {
			Key   string `json:"key"`
			Muted bool   `json:"muted"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		return nil, s.mute(in.Key, who(r).Name, in.Muted)
	})
	do("POST /api/agents", func(r *http.Request) (any, error) {
		var in struct {
			Name string `json:"name"`
		}
		if err := body(r, &in); err != nil {
			return nil, err
		}
		token, err := s.store.AddAgent(in.Name)
		if err != nil {
			return nil, err
		}
		s.audit(r, "agent_token_created", in.Name)
		return map[string]string{"token": token}, s.syncAgents()
	})
	do("DELETE /api/agents/{agent}", func(r *http.Request) (any, error) {
		name := r.PathValue("agent")
		if err := s.store.RemoveAgent(name); err != nil {
			return nil, err
		}
		s.audit(r, "agent_removed", name)
		s.mu.Lock()
		s.tellAlerts()
		s.tellJobs()
		s.mu.Unlock()
		return nil, s.syncAgents()
	})

	// Refuses state-changing requests that another site makes with the visitor's cookie.
	return headers(http.NewCrossOriginProtection().Handler(mux))
}

func headers(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; manifest-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-cache")
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/metrics" {
			w.Header().Set("Cache-Control", "no-store") // who is at home is nothing to leave on a borrowed laptop
		}
		// Nobody gets to hold a connection by sending or reading slowly. The stream and agents set their own limits.
		rc := http.NewResponseController(w)
		rc.SetWriteDeadline(time.Now().Add(time.Minute))
		if r.Method != http.MethodGet || r.ContentLength != 0 {
			rc.SetReadDeadline(time.Now().Add(30 * time.Second))
		}
		h.ServeHTTP(w, r)
	})
}

// audit records who changed what in the control plane itself.
func (s *Server) audit(r *http.Request, kind, agent string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.own(agent, kind, map[string]any{"by": who(r).Name})
}

func (s *Server) mute(key, by string, on bool) error {
	if key == "" || len(key) > 200 {
		return Refused("bad key")
	}
	query, args := "DELETE FROM mutes WHERE key = ?", []any{key}
	if on {
		query, args = "INSERT OR IGNORE INTO mutes (key, by, at) VALUES (?, ?, ?)", []any{key, by, s.now().UnixMilli()}
	}
	if _, err := s.store.db.Exec(query, args...); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tellAlerts()
	return nil
}

// authenticate accepts the page's cookie or, for scripts, a name and password.
func (s *Server) authenticate(r *http.Request) (User, error) {
	if name, password, ok := r.BasicAuth(); ok {
		return s.store.userByPassword(name, password)
	}
	c, err := r.Cookie(cookieName)
	if err != nil {
		return User{}, ErrNotFound
	}
	return s.store.userBySession(c.Value, s.now())
}

// allow answers the request itself and returns false unless its user has the role.
func (s *Server) allow(w http.ResponseWriter, r *http.Request, role string) (User, bool) {
	u, err := s.authenticate(r)
	switch {
	case errors.Is(err, ErrNotFound):
		reply(w, http.StatusUnauthorized, map[string]string{"error": "log in first"})
	case err != nil:
		log.Printf("login: %v", err)
		reply(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
	case role == Admin && u.Role != Admin:
		reply(w, http.StatusForbidden, map[string]string{"error": u.Name + " may only look"})
	default:
		return u, true
	}
	return u, false
}

func (s *Server) api(role string, h func(*http.Request) (any, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u, ok := s.allow(w, r, role)
		if !ok {
			return
		}
		out, err := h(r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
		var refused Refused
		switch {
		case err == nil:
			reply(w, http.StatusOK, out)
		case errors.As(err, &refused):
			reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		case errors.Is(err, ErrNotFound):
			reply(w, http.StatusNotFound, map[string]string{"error": err.Error()})
		case errors.Is(err, ErrOffline):
			reply(w, http.StatusConflict, map[string]string{"error": err.Error()})
		default:
			log.Printf("%s %s: %v", r.Method, r.URL.Path, err)
			reply(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		}
	}
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func body(r *http.Request, into any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return Refused("bad request: " + err.Error())
	}
	return nil
}

// number reads a query parameter between 1 and most.
func number(r *http.Request, key string, def, most int64) int64 {
	n, err := strconv.ParseInt(r.FormValue(key), 10, 64)
	if err != nil {
		return def
	}
	return min(max(n, 1), most)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name     string `json:"name"`
		Password string `json:"password"`
	}
	if err := body(r, &in); err != nil {
		reply(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	u, err := s.store.userByPassword(strings.TrimSpace(in.Name), strings.TrimSpace(in.Password))
	if errors.Is(err, ErrNotFound) {
		reply(w, http.StatusUnauthorized, map[string]string{"error": "wrong name or password"})
		return
	}
	var cookie string
	if err == nil {
		cookie, err = s.store.newSession(u.Name, s.now())
	}
	if err != nil {
		log.Printf("login: %v", err)
		reply(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: cookie, Path: "/", MaxAge: int(sessionLife.Seconds()),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: true, // browsers count localhost as secure
	})
	reply(w, http.StatusOK, u)
}

// stream sends a page everything it shows, then every change.
func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	u, ok := s.allow(w, r, Viewer)
	if !ok {
		return
	}
	ch := make(chan []byte, 256)
	first, err := s.hello(u, ch)
	if err != nil {
		log.Printf("stream: %v", err)
		reply(w, http.StatusInternalServerError, map[string]string{"error": "internal error"})
		return
	}
	defer func() {
		s.mu.Lock()
		delete(s.watchers, ch)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("X-Accel-Buffering", "no")
	rc := http.NewResponseController(w)
	write := func(b []byte) bool {
		rc.SetWriteDeadline(time.Now().Add(20 * time.Second))
		_, err := w.Write(b)
		return err == nil && rc.Flush() == nil
	}
	if !write(first) {
		return
	}
	beat := time.NewTicker(15 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case b, open := <-ch:
			if !open || !write(b) {
				return
			}
		case <-beat.C:
			if now, err := s.authenticate(r); err != nil || now.Role != u.Role { // logged out or removed meanwhile
				return
			}
			if !write(sse("beat", nil)) { // the page tells by these that it isn't showing old news
				return
			}
		}
	}
}

// hello is everything a page starts with. From then on ch gets every change, with none missing in between.
func (s *Server) hello(u User, ch chan []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	events, err1 := s.store.Events("", 1<<60, 100)
	commands, err2 := s.store.Commands(1<<60, 50)
	jobs, err3 := s.store.Jobs()
	alerts, err4 := s.alertsNow()
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return nil, err
	}
	s.watchers[ch] = true
	now := s.now()
	return sse("hello", map[string]any{
		"user": u, "version": s.conf.Version, "now": now.UnixMilli(), "zone": now.Format("MST"), "offset": offset(now),
		"agents": sortedAgents(s.agents), "events": events, "commands": commands, "jobs": jobs, "alerts": alerts,
	}), nil
}

// offset is the minutes east of UTC.
func offset(t time.Time) int { _, s := t.Zone(); return s / 60 }

func (s *Server) series(r *http.Request) (any, error) {
	now := s.now()
	hours := number(r, "hours", 24, 400*24)
	from := now.Add(-time.Duration(hours) * time.Hour)
	metrics := r.URL.Query()["metric"]
	if len(metrics) == 0 || len(metrics) > 16 {
		return nil, Refused("give 1 to 16 metric parameters")
	}
	out := struct {
		From   int64              `json:"from"`
		To     int64              `json:"to"`
		Step   int64              `json:"step"`
		Series map[string][]Point `json:"series"`
	}{from.UnixMilli(), now.UnixMilli(), 0, map[string][]Point{}}
	for _, m := range metrics {
		list, step, err := s.store.Series(r.FormValue("agent"), m, from, now, int(number(r, "points", 300, 2000)))
		if err != nil {
			return nil, err
		}
		out.Series[m], out.Step = list, step
	}
	return out, nil
}

// prometheus shows the latest readings in Prometheus's text format.
func (s *Server) prometheus(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.allow(w, r, Viewer); !ok {
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4")
	fmt.Fprint(w, s.readings())
}

func (s *Server) readings() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	// measure adds to the running minute, so it gets an empty one of its own.
	running := s.means
	s.means = map[seriesKey]mean{}
	s.measure()
	now := s.means
	s.means = running
	lines := []string{}
	for k, m := range now {
		kind, label, _ := strings.Cut(k.metric, ":")
		lines = append(lines, fmt.Sprintf("warden_%s{agent=%q,name=%q} %g\n", kind, k.agent, label, m.sum/float64(m.n)))
	}
	for _, a := range s.agents {
		for link, n := range a.Usage {
			lines = append(lines, fmt.Sprintf("warden_cycle_bytes{agent=%q,name=%q} %d\n", a.Name, link, n))
		}
	}
	slices.Sort(lines)
	return strings.Join(lines, "")
}

// ValidURL checks an address notifications go to.
func ValidURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}
