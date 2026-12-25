package server

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/abhayprabhakarannair/warden-go/internal/wire"
)

// Store is the database. Times are epoch milliseconds unless a name says otherwise.
type Store struct{ db *sql.DB }

// Each entry is applied once, in order; add new ones at the end.
var migrations = []string{`
CREATE TABLE agents (
	name TEXT PRIMARY KEY, secret TEXT NOT NULL UNIQUE,
	seen INTEGER NOT NULL DEFAULT 0, reason TEXT NOT NULL DEFAULT 'never',
	version TEXT NOT NULL DEFAULT '', commands TEXT NOT NULL DEFAULT '[]', modules TEXT NOT NULL DEFAULT '{}'
) STRICT;
CREATE TABLE users (name TEXT PRIMARY KEY, role TEXT NOT NULL, secret TEXT NOT NULL UNIQUE) STRICT;
CREATE TABLE sessions (
	secret TEXT PRIMARY KEY, user TEXT NOT NULL REFERENCES users(name) ON DELETE CASCADE, seen INTEGER NOT NULL
) STRICT;
CREATE TABLE events (
	id INTEGER PRIMARY KEY, agent TEXT NOT NULL, session TEXT, seq INTEGER, at INTEGER NOT NULL,
	kind TEXT NOT NULL, data TEXT NOT NULL, UNIQUE (agent, session, seq)
) STRICT;
CREATE INDEX events_at ON events (at);
CREATE TABLE commands (
	id TEXT PRIMARY KEY, agent TEXT NOT NULL, name TEXT NOT NULL, args TEXT NOT NULL, by TEXT NOT NULL,
	at INTEGER NOT NULL, status TEXT NOT NULL, output TEXT NOT NULL DEFAULT '', done INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE INDEX commands_at ON commands (at);
CREATE TABLE jobs (
	id INTEGER PRIMARY KEY AUTOINCREMENT, -- never given twice: a slow run must not take a newer job for its own
	agent TEXT NOT NULL, name TEXT NOT NULL, args TEXT NOT NULL, by TEXT NOT NULL,
	cron TEXT NOT NULL, next INTEGER NOT NULL, enabled INTEGER NOT NULL, note TEXT NOT NULL,
	last INTEGER NOT NULL DEFAULT 0, result TEXT NOT NULL DEFAULT '', back INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE TABLE alerts (
	id INTEGER PRIMARY KEY, key TEXT NOT NULL, agent TEXT NOT NULL, severity TEXT NOT NULL, text TEXT NOT NULL,
	opened INTEGER NOT NULL, closed INTEGER NOT NULL DEFAULT 0,
	ntfy INTEGER NOT NULL DEFAULT 0, webhook INTEGER NOT NULL DEFAULT 0
) STRICT;
CREATE UNIQUE INDEX alerts_open ON alerts (key) WHERE closed = 0;
CREATE TABLE mutes (key TEXT PRIMARY KEY, by TEXT NOT NULL, at INTEGER NOT NULL) STRICT;
CREATE TABLE series (id INTEGER PRIMARY KEY, agent TEXT NOT NULL, metric TEXT NOT NULL, UNIQUE (agent, metric)) STRICT;
CREATE TABLE minutes (series INTEGER NOT NULL, t INTEGER NOT NULL, v REAL NOT NULL, PRIMARY KEY (series, t)) STRICT, WITHOUT ROWID;
CREATE TABLE hours (series INTEGER NOT NULL, t INTEGER NOT NULL, v REAL NOT NULL, PRIMARY KEY (series, t)) STRICT, WITHOUT ROWID;
CREATE TABLE counters (agent TEXT NOT NULL, link TEXT NOT NULL, device TEXT NOT NULL, rx INTEGER NOT NULL, tx INTEGER NOT NULL, PRIMARY KEY (agent, link)) STRICT;
CREATE TABLE usage (
	agent TEXT NOT NULL, link TEXT NOT NULL, day TEXT NOT NULL, rx INTEGER NOT NULL, tx INTEGER NOT NULL,
	PRIMARY KEY (agent, link, day)
) STRICT;
`}

// Open opens or creates the database at path.
func Open(path string) (*Store, error) {
	// Create it ourselves: it holds every device on the LAN and who did what, so nobody else gets to read it.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	f.Close()
	// synchronous=FULL: an agent deletes an event once told it is stored, so it has to be, even if the power fails now.
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)&_pragma=foreign_keys(1)&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite has one writer anyway; this way nothing ever waits for a lock
	s := &Store{db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s *Store) migrate() error {
	var have int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&have); err != nil {
		return err
	}
	if have > len(migrations) {
		return errors.New("written by a newer wardend")
	}
	for i := have; i < len(migrations); i++ {
		if err := s.tx(func(tx *sql.Tx) error {
			if _, err := tx.Exec(migrations[i]); err != nil {
				return err
			}
			_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", i+1))
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// Backup writes a consistent copy to a new file while everything keeps running.
func (s *Store) Backup(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL, 0o600) // SQLite would let everyone read it
	if err != nil {
		return err
	}
	f.Close()
	if _, err = s.db.Exec("VACUUM INTO ?", path); err != nil {
		os.Remove(path) // half a copy is none, and can fill the disk that the database is on
	}
	return err
}

func (s *Store) tx(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type rowScanner interface{ Scan(...any) error }

// rows runs a query and collects every row. With one connection, a second query during an open one would wait forever.
func rows[T any](s *Store, scan func(rowScanner) (T, error), query string, args ...any) ([]T, error) {
	r, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := []T{}
	for r.Next() {
		v, err := scan(r)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, r.Err()
}

// Secrets are all made here, 128 random bits or more. That makes them impossible to guess however many tries someone
// gets, so a plain hash protects them and there is no slow password hashing for a stranger to keep the server busy with.
func newSecret(prefix string) string { return prefix + strings.ToLower(rand.Text()) }

func digest(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

// ErrNotFound is returned for something that isn't there.
var ErrNotFound = errors.New("not found")

func affected(r sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := r.RowsAffected(); err != nil || n == 0 {
		return errors.Join(err, ErrNotFound)
	}
	return nil
}

const errName = Refused("a name is lower-case letters, digits, - and _, at most 31 of them")

// AddAgent creates an agent, or gives an existing one a new token, and returns the token. It can't be shown again.
func (s *Store) AddAgent(name string) (string, error) {
	if !wire.ValidName(name) {
		return "", errName
	}
	token := newSecret("wa_")
	_, err := s.db.Exec(`INSERT INTO agents (name, secret) VALUES (?, ?)
		ON CONFLICT (name) DO UPDATE SET secret = excluded.secret`, name, digest(token))
	return token, err
}

// RemoveAgent forgets an agent and its measurements. Its events and commands stay: they are the record of what happened.
func (s *Store) RemoveAgent(name string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := affected(tx.Exec("DELETE FROM agents WHERE name = ?", name)); err != nil {
			return err
		}
		for _, q := range []string{
			"DELETE FROM minutes WHERE series IN (SELECT id FROM series WHERE agent = ?)",
			"DELETE FROM hours WHERE series IN (SELECT id FROM series WHERE agent = ?)",
			"DELETE FROM series WHERE agent = ?", "DELETE FROM counters WHERE agent = ?", "DELETE FROM usage WHERE agent = ?",
			"DELETE FROM jobs WHERE agent = ?", "DELETE FROM alerts WHERE agent = ? AND closed = 0",
		} {
			if _, err := tx.Exec(q, name); err != nil {
				return err
			}
		}
		return nil
	})
}

type agentRow struct {
	Name, Secret, Reason, Version string
	Seen                          int64
	Commands                      []wire.CmdSpec
	Modules                       map[string]Module
}

// Agents lists every agent with what was last known of it.
func (s *Store) Agents() ([]agentRow, error) {
	return rows(s, func(r rowScanner) (a agentRow, err error) {
		var commands, modules string
		if err = r.Scan(&a.Name, &a.Secret, &a.Reason, &a.Version, &a.Seen, &commands, &modules); err != nil {
			return a, err
		}
		var stored map[string]struct {
			Module
			Data json.RawMessage `json:"data"`
		}
		err = errors.Join(json.Unmarshal([]byte(commands), &a.Commands), json.Unmarshal([]byte(modules), &stored))
		a.Modules = map[string]Module{}
		for name, m := range stored {
			// What an older version stored may not fit any more; the agent sends it again anyway.
			if m.Module.Data, _ = wire.DecodeState(name, m.Data); m.Module.Data != nil || m.Error != "" {
				a.Modules[name] = m.Module
			}
		}
		return a, err
	}, "SELECT name, secret, reason, version, seen, commands, modules FROM agents ORDER BY name")
}

func (s *Store) agentByToken(token string) (name string, err error) {
	err = s.db.QueryRow("SELECT name FROM agents WHERE secret = ?", digest(token)).Scan(&name)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return name, err
}

func (s *Store) saveAgent(a *Agent, now time.Time) error {
	commands, err1 := json.Marshal(a.Commands)
	modules, err2 := json.Marshal(a.Modules)
	if err := errors.Join(err1, err2); err != nil {
		return err
	}
	seen := a.Seen
	if a.Online { // if wardend dies, this is when it was last there
		seen = now.UnixMilli()
	}
	_, err := s.db.Exec("UPDATE agents SET seen = ?, reason = ?, version = ?, commands = ?, modules = ? WHERE name = ?",
		seen, a.Reason, a.Version, string(commands), string(modules), a.Name)
	return err
}

// Roles.
const (
	Viewer = "viewer" // sees everything
	Admin  = "admin"  // and does everything
)

// User is a person or a script.
type User struct {
	Name string `json:"name"`
	Role string `json:"role"`
}

// AddUser creates a user, or gives an existing one a new password, and returns it. Old sessions end. Without a role, an
// existing user keeps theirs and a new one is an admin.
func (s *Store) AddUser(name, role string) (string, error) {
	if !wire.ValidName(name) {
		return "", errName
	}
	if role != "" && role != Viewer && role != Admin {
		return "", fmt.Errorf("role must be %s or %s", Viewer, Admin)
	}
	password := newSecret("")
	return password, s.tx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO users (name, role, secret) VALUES (?1, ifnull(nullif(?2, ''), 'admin'), ?3)
			ON CONFLICT (name) DO UPDATE SET secret = ?3, role = ifnull(nullif(?2, ''), role)`,
			name, role, digest(password)); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM sessions WHERE user = ?", name)
		return err
	})
}

// RemoveUser deletes a user and ends its sessions.
func (s *Store) RemoveUser(name string) error {
	return affected(s.db.Exec("DELETE FROM users WHERE name = ?", name))
}

func scanUser(r rowScanner) (u User, err error) { return u, r.Scan(&u.Name, &u.Role) }

// Users lists every user.
func (s *Store) Users() ([]User, error) {
	return rows(s, scanUser, "SELECT name, role FROM users ORDER BY name")
}

func one[T any](list []T, err error) (v T, _ error) {
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return v, err
	}
	return list[0], nil
}

func (s *Store) userByPassword(name, password string) (User, error) {
	return one(rows(s, scanUser, "SELECT name, role FROM users WHERE name = ? AND secret = ?", name, digest(password)))
}

const sessionLife = 30 * 24 * time.Hour

func (s *Store) newSession(user string, now time.Time) (string, error) {
	cookie := newSecret("")
	if _, err := s.db.Exec("DELETE FROM sessions WHERE seen < ?", now.Add(-sessionLife).UnixMilli()); err != nil {
		return "", err
	}
	_, err := s.db.Exec("INSERT INTO sessions (secret, user, seen) VALUES (?, ?, ?)", digest(cookie), user, now.UnixMilli())
	return cookie, err
}

func (s *Store) userBySession(cookie string, now time.Time) (User, error) {
	id := digest(cookie)
	u, err := one(rows(s, scanUser, `SELECT u.name, u.role FROM sessions s JOIN users u ON u.name = s.user
		WHERE s.secret = ? AND s.seen >= ?`, id, now.Add(-sessionLife).UnixMilli()))
	if err != nil {
		return u, err
	}
	// Once an hour is often enough to keep a session in use alive.
	_, err = s.db.Exec("UPDATE sessions SET seen = ? WHERE secret = ? AND seen < ?", now.UnixMilli(), id, now.Add(-time.Hour).UnixMilli())
	return u, err
}

func (s *Store) endSession(cookie string) error {
	_, err := s.db.Exec("DELETE FROM sessions WHERE secret = ?", digest(cookie))
	return err
}

// Event is something that happened on or to an agent.
type Event struct {
	ID    int64           `json:"id"`
	Agent string          `json:"agent"`
	At    int64           `json:"at"`
	Kind  string          `json:"kind"`
	Data  json.RawMessage `json:"data"`
}

// addEvent stores an event once; session and seq are empty for the server's own. It reports whether it was new.
func (s *Store) addEvent(e *Event, session string, seq uint64) (bool, error) {
	var from, n any
	if session != "" {
		from, n = session, int64(seq)
	}
	r, err := s.db.Exec("INSERT INTO events (agent, session, seq, at, kind, data) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING",
		e.Agent, from, n, e.At, e.Kind, string(e.Data))
	if err := affected(r, err); errors.Is(err, ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	e.ID, err = r.LastInsertId()
	return true, err
}

// Events lists the latest events before a time, newest first; an empty agent means all.
func (s *Store) Events(agent string, before int64, limit int) ([]Event, error) {
	return rows(s, func(r rowScanner) (e Event, err error) {
		var data string
		err = r.Scan(&e.ID, &e.Agent, &e.At, &e.Kind, &data)
		e.Data = json.RawMessage(data)
		return e, err
	}, "SELECT id, agent, at, kind, data FROM events WHERE (? = '' OR agent = ?) AND at < ? ORDER BY at DESC, id DESC LIMIT ?",
		agent, agent, before, limit)
}

// Command statuses.
const (
	Sent   = "sent"
	OK     = "ok"
	Failed = "failed"
	Lost   = "lost" // no result came; it may have run
)

// CommandLog is a command someone gave, and what came of it.
type CommandLog struct {
	ID     string            `json:"id"`
	Agent  string            `json:"agent"`
	Name   string            `json:"name"`
	Args   map[string]string `json:"args"`
	By     string            `json:"by"`
	At     int64             `json:"at"`
	Status string            `json:"status"`
	Output string            `json:"output"`
	Done   int64             `json:"done"`
}

const commandCols = "SELECT id, agent, name, args, by, at, status, output, done FROM commands "

func scanCommand(r rowScanner) (c CommandLog, err error) {
	var args string
	if err = r.Scan(&c.ID, &c.Agent, &c.Name, &args, &c.By, &c.At, &c.Status, &c.Output, &c.Done); err != nil {
		return c, err
	}
	return c, json.Unmarshal([]byte(args), &c.Args)
}

func (s *Store) addCommand(c CommandLog) error {
	args, err := json.Marshal(c.Args)
	if err != nil {
		return err
	}
	_, err = s.db.Exec("INSERT INTO commands (id, agent, name, args, by, at, status) VALUES (?, ?, ?, ?, ?, ?, ?)",
		c.ID, c.Agent, c.Name, string(args), c.By, c.At, c.Status)
	return err
}

// finishCommand records a result. Only the agent it was given to can finish it, and only once; one given up as lost
// still can.
func (s *Store) finishCommand(id, agent, status, output string, now int64) (CommandLog, error) {
	if err := affected(s.db.Exec("UPDATE commands SET status = ?, output = ?, done = ? WHERE id = ? AND agent = ? AND status IN ('sent', 'lost') AND status <> ?",
		status, output, now, id, agent, status)); err != nil {
		return CommandLog{}, err
	}
	return one(rows(s, scanCommand, commandCols+"WHERE id = ?", id))
}

func (s *Store) unanswered(before int64) ([]CommandLog, error) {
	return rows(s, scanCommand, commandCols+"WHERE status = 'sent' AND at < ?", before)
}

// Commands lists the latest commands before a time, newest first.
func (s *Store) Commands(before int64, limit int) ([]CommandLog, error) {
	return rows(s, scanCommand, commandCols+"WHERE at < ? ORDER BY at DESC LIMIT ?", before, limit)
}
