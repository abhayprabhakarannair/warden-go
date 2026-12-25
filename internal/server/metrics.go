package server

import (
	"database/sql"
	"time"
)

// Measurements are averaged by the minute for a month, then by the hour for a bit over a year.
const (
	keepMinutes = 31 * 24 * time.Hour
	keepHours   = 400 * 24 * time.Hour
	keepLogs    = 400 * 24 * time.Hour
	keepEvents  = 20_000 // of one agent
	maxSeries   = 500    // of one agent
	maxLinks    = 32     // of one agent, over all time
)

type seriesKey struct{ agent, metric string }

type mean struct {
	sum float64
	n   int
}

type countKey struct{ agent, link string }

type count struct {
	device string // another one has another counter
	rx, tx uint64
}

// saveMinute writes one minute's averages and the traffic since the last time, all or nothing: the traffic is a
// difference to the counters stored with it, so a crash in between neither loses nor doubles any.
func (s *Store) saveMinute(now time.Time, means map[seriesKey]mean, counts map[countKey]count) error {
	return s.tx(func(tx *sql.Tx) error {
		t := now.Truncate(time.Minute).UnixMilli()
		for k, m := range means {
			var id, n int64
			// Names of series come from agents, and one could go on making up new ones.
			if err := tx.QueryRow("SELECT count(*) FROM series WHERE agent = ? AND metric <> ?", k.agent, k.metric).Scan(&n); err != nil {
				return err
			} else if n >= maxSeries {
				continue
			}
			if err := tx.QueryRow(`INSERT INTO series (agent, metric) VALUES (?, ?)
				ON CONFLICT DO UPDATE SET metric = metric RETURNING id`, k.agent, k.metric).Scan(&id); err != nil {
				return err
			}
			if _, err := tx.Exec("INSERT OR REPLACE INTO minutes (series, t, v) VALUES (?, ?, ?)", id, t, m.sum/float64(m.n)); err != nil {
				return err
			}
		}
		for k, c := range counts {
			var was count
			var n int64
			if err := tx.QueryRow("SELECT count(*) FROM counters WHERE agent = ? AND link <> ?", k.agent, k.link).Scan(&n); err != nil {
				return err
			} else if n >= maxLinks {
				continue
			}
			err := tx.QueryRow("SELECT device, rx, tx FROM counters WHERE agent = ? AND link = ?", k.agent, k.link).Scan(&was.device, &was.rx, &was.tx)
			if err != nil && err != sql.ErrNoRows {
				return err
			}
			if _, e := tx.Exec("INSERT OR REPLACE INTO counters (agent, link, device, rx, tx) VALUES (?, ?, ?, ?, ?)", k.agent, k.link, c.device, int64(c.rx), int64(c.tx)); e != nil {
				return e
			}
			down, up := traffic(was.rx, c.rx), traffic(was.tx, c.tx)
			if err == sql.ErrNoRows || was.device != c.device || down+up == 0 { // the first count is a starting point, not traffic
				continue
			}
			if _, err := tx.Exec(`INSERT INTO usage (agent, link, day, rx, tx) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT DO UPDATE SET rx = rx + excluded.rx, tx = tx + excluded.tx`,
				k.agent, k.link, now.Format(time.DateOnly), int64(down), int64(up)); err != nil {
				return err
			}
		}
		return nil
	})
}

// traffic is what went by between two counts. A smaller one means the router restarted and counted from zero.
func traffic(was, now uint64) uint64 {
	if now < was {
		return now
	}
	return now - was
}

// tidy rolls full hours up and drops what is too old, but never more than the oldest day at once: a clock that is wrong
// for a moment must not take years of history along.
func (s *Store) tidy(now time.Time) error {
	hour := time.Hour.Milliseconds()
	old := func(table, column string) string {
		return "DELETE FROM " + table + " WHERE " + column + " > 0 AND " + column + " < min(?, 86400000 + (SELECT min(" + column + ") FROM " + table + " WHERE " + column + " > 0))"
	}
	return s.tx(func(tx *sql.Tx) error {
		for _, q := range []struct {
			sql  string
			args []any
		}{
			// The last two days again each time, so an hour missed while wardend was down is made up for.
			{"INSERT OR REPLACE INTO hours (series, t, v) SELECT series, t / ? * ?, avg(v) FROM minutes WHERE t >= ? AND t < ? GROUP BY 1, 2",
				[]any{hour, hour, now.Add(-48 * time.Hour).Truncate(time.Hour).UnixMilli(), now.Truncate(time.Hour).UnixMilli()}},
			{old("minutes", "t"), []any{now.Add(-keepMinutes).UnixMilli()}},
			{old("hours", "t"), []any{now.Add(-keepHours).UnixMilli()}},
			{old("events", "at"), []any{now.Add(-keepLogs).UnixMilli()}},
			{`DELETE FROM events WHERE id IN (SELECT id FROM
				(SELECT id, row_number() OVER (PARTITION BY agent ORDER BY at DESC, id DESC) AS n FROM events
				WHERE kind NOT IN ('agent_token_created', 'agent_removed')) WHERE n > ?)`, []any{keepEvents}},
			{old("commands", "at"), []any{now.Add(-keepLogs).UnixMilli()}},
			// A mute is for one problem, comings and goings included, and not for the same a year later.
			{"DELETE FROM mutes WHERE key NOT IN (SELECT key FROM alerts WHERE closed = 0 OR closed > ?)", []any{now.Add(-24 * time.Hour).UnixMilli()}},
			{old("alerts", "closed"), []any{now.Add(-keepLogs).UnixMilli()}},
		} {
			if _, err := tx.Exec(q.sql, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
}

// Point is a time and an average.
type Point [2]float64

// Series returns a metric between two times, averaged into at most points steps. Steps without data are left out, so
// a gap shows as a gap; step is their width in ms.
func (s *Store) Series(agent, metric string, from, to time.Time, points int) (list []Point, step int64, err error) {
	table, base := "minutes", time.Minute
	if time.Since(from) > keepMinutes || to.Sub(from) > 8*24*time.Hour {
		table, base = "hours", time.Hour
	}
	step = max(base.Milliseconds(), to.Sub(from).Milliseconds()/int64(points))
	step = (step + base.Milliseconds() - 1) / base.Milliseconds() * base.Milliseconds()
	list, err = rows(s, func(r rowScanner) (p Point, err error) { return p, r.Scan(&p[0], &p[1]) },
		"SELECT t / ? * ? AS b, avg(v) FROM "+table+` WHERE series = (SELECT id FROM series WHERE agent = ? AND metric = ?)
		AND t >= ? AND t < ? GROUP BY b ORDER BY b`, step, step, agent, metric, from.UnixMilli(), to.UnixMilli())
	return list, step, err
}

// DayUsage is one link's traffic on one day.
type DayUsage struct {
	Link string `json:"link"`
	Day  string `json:"day"`
	Rx   int64  `json:"rx"`
	Tx   int64  `json:"tx"`
}

// Usage lists an agent's traffic by day since a day.
func (s *Store) Usage(agent, since string) ([]DayUsage, error) {
	return rows(s, func(r rowScanner) (d DayUsage, err error) { return d, r.Scan(&d.Link, &d.Day, &d.Rx, &d.Tx) },
		"SELECT link, day, rx, tx FROM usage WHERE agent = ? AND day >= ? ORDER BY day, link", agent, since)
}

// cycleStart is the day the billing month containing now began.
func cycleStart(now time.Time, day int) string {
	day = max(day, 1)
	start := time.Date(now.Year(), now.Month(), day, 0, 0, 0, 0, now.Location())
	if start.After(now) {
		start = time.Date(now.Year(), now.Month()-1, day, 0, 0, 0, 0, now.Location())
	}
	return start.Format(time.DateOnly)
}
