package store

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// MetricSample is one interval's counters for a route and instance.
//
// Online and Players are the state at the end of the interval; everything else is a
// sum over it. A chart has to know that difference, which is why the two are not
// just more counters.
type MetricSample struct {
	At          time.Time `json:"at"`
	Route       string    `json:"route"`
	Instance    string    `json:"instance"`
	Connections int64     `json:"connections"`
	Online      int       `json:"online"`
	Players     int       `json:"players"`
	BytesUp     int64     `json:"bytes_up"`
	BytesDown   int64     `json:"bytes_down"`
	Pings       int64     `json:"pings"`
	Errors      int64     `json:"errors"`
}

// WriteMetricSamples stores a batch in one transaction.
//
// A batch per interval is a handful of rows, so the statement is written per row
// inside one transaction rather than built as a multi-row insert: the driver's pool
// holds a single connection, and one transaction is what keeps the write from
// interleaving with a request.
func WriteMetricSamples(ctx context.Context, s *Store, samples []MetricSample) error {
	if len(samples) == 0 {
		return nil
	}
	return s.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		for _, sample := range samples {
			// A repeated write for the same key replaces it: the sample for an
			// interval is whatever that interval turned out to be.
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO metric_samples
					(at, route, instance, connections, online, players, bytes_up, bytes_down, pings, errors)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(at, route, instance) DO UPDATE SET
					connections = excluded.connections,
					online      = excluded.online,
					players     = excluded.players,
					bytes_up    = excluded.bytes_up,
					bytes_down  = excluded.bytes_down,
					pings       = excluded.pings,
					errors      = excluded.errors`,
				sample.At.Unix(), sample.Route, sample.Instance, sample.Connections,
				sample.Online, sample.Players, sample.BytesUp, sample.BytesDown,
				sample.Pings, sample.Errors); err != nil {
				return fmt.Errorf("write metric sample: %w", err)
			}
		}
		return nil
	})
}

// MetricQuery selects a window of history.
type MetricQuery struct {
	Since time.Time
	Until time.Time
	// Route and Instance narrow the query; empty means all.
	Route    string
	Instance string
	// Hourly reads the rolled-up table instead of the raw one.
	Hourly bool
}

// maxMetricRows caps a query. A month of ten-second samples for one route is about
// two hundred and sixty thousand rows, far more than a chart can use, and the cap
// keeps an unbounded query from returning the whole table by accident.
const maxMetricRows = 12000

// QueryMetricSamples returns the samples in a window, oldest first.
func QueryMetricSamples(ctx context.Context, q Querier, query MetricQuery) ([]MetricSample, error) {
	table := "metric_samples"
	if query.Hourly {
		table = "metric_hours"
	}

	var (
		clauses []string
		args    []any
	)
	if !query.Since.IsZero() {
		clauses = append(clauses, "at >= ?")
		args = append(args, query.Since.Unix())
	}
	if !query.Until.IsZero() {
		clauses = append(clauses, "at <= ?")
		args = append(args, query.Until.Unix())
	}
	if query.Route != "" {
		clauses = append(clauses, "route = ?")
		args = append(args, query.Route)
	}
	if query.Instance != "" {
		clauses = append(clauses, "instance = ?")
		args = append(args, query.Instance)
	}

	where := ""
	if len(clauses) > 0 {
		where = " WHERE " + strings.Join(clauses, " AND ")
	}

	// Newest first with the limit applied here, then reversed below. Ordering
	// ascending and limiting would keep the OLDEST rows of an over-long window and
	// silently drop everything recent, which on a chart looks like the proxy stopped
	// recording rather than like a truncated query.
	rows, err := q.QueryContext(ctx, fmt.Sprintf(`
		SELECT at, route, instance, connections, online, players,
		       bytes_up, bytes_down, pings, errors
		  FROM %s%s
		 ORDER BY at DESC
		 LIMIT %d`, table, where, maxMetricRows), args...)
	if err != nil {
		return nil, fmt.Errorf("query metric samples: %w", err)
	}
	defer rows.Close()

	out := []MetricSample{}
	for rows.Next() {
		var (
			sample MetricSample
			at     int64
		)
		if err := rows.Scan(&at, &sample.Route, &sample.Instance, &sample.Connections,
			&sample.Online, &sample.Players, &sample.BytesUp, &sample.BytesDown,
			&sample.Pings, &sample.Errors); err != nil {
			return nil, fmt.Errorf("scan metric sample: %w", err)
		}
		sample.At = time.Unix(at, 0)
		out = append(out, sample)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("query metric samples: %w", err)
	}

	// Back into chronological order, which is what every caller expects and what a
	// chart needs.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

// RollupMetricSamples folds raw samples older than the cutoff into hourly buckets and
// removes them, reporting how many raw rows were consumed.
//
// The two halves are one transaction on purpose: rolling up without deleting would
// re-add the same rows on the next run, and deleting without rolling up would lose
// the history the hourly table exists to keep.
func RollupMetricSamples(ctx context.Context, s *Store, cutoff time.Time) (int64, error) {
	var consumed int64
	err := s.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		// Only whole hours are folded, so an hour still being written to is left alone
		// rather than partially summed and then deleted.
		boundary := cutoff.Truncate(time.Hour)

		if err := tx.QueryRowContext(ctx,
			`SELECT COUNT(1) FROM metric_samples WHERE at < ?`, boundary.Unix()).
			Scan(&consumed); err != nil {
			return fmt.Errorf("count metric samples: %w", err)
		}
		if consumed == 0 {
			return nil
		}

		// Summing on conflict is what makes a repeated pass over an overlapping window
		// correct rather than duplicative. The raw rows are deleted at the end of this
		// transaction, so a conflict can only come from an hour this statement already
		// folded in an earlier run.
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO metric_hours
				(at, route, instance, connections, online, players, bytes_up, bytes_down, pings, errors)
			SELECT (at / 3600) * 3600 AS hour, route, instance,
			       SUM(connections), MAX(online), MAX(players),
			       SUM(bytes_up), SUM(bytes_down), SUM(pings), SUM(errors)
			  FROM metric_samples
			 WHERE at < ?
			 GROUP BY hour, route, instance
			ON CONFLICT(at, route, instance) DO UPDATE SET
				connections = metric_hours.connections + excluded.connections,
				online      = MAX(metric_hours.online, excluded.online),
				players     = MAX(metric_hours.players, excluded.players),
				bytes_up    = metric_hours.bytes_up + excluded.bytes_up,
				bytes_down  = metric_hours.bytes_down + excluded.bytes_down,
				pings       = metric_hours.pings + excluded.pings,
				errors      = metric_hours.errors + excluded.errors`,
			boundary.Unix()); err != nil {
			return fmt.Errorf("roll up metric samples: %w", err)
		}

		if _, err := tx.ExecContext(ctx,
			`DELETE FROM metric_samples WHERE at < ?`, boundary.Unix()); err != nil {
			return fmt.Errorf("remove rolled up samples: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return consumed, nil
}

// DeleteMetricSamplesBefore prunes both tables, reporting how many rows each lost.
func DeleteMetricSamplesBefore(ctx context.Context, s *Store, rawCutoff, hourlyCutoff time.Time) (int64, int64, error) {
	var raw, hourly int64
	err := s.Tx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `DELETE FROM metric_samples WHERE at < ?`, rawCutoff.Unix())
		if err != nil {
			return fmt.Errorf("prune metric samples: %w", err)
		}
		if raw, err = res.RowsAffected(); err != nil {
			return fmt.Errorf("prune metric samples: %w", err)
		}

		res, err = tx.ExecContext(ctx, `DELETE FROM metric_hours WHERE at < ?`, hourlyCutoff.Unix())
		if err != nil {
			return fmt.Errorf("prune metric hours: %w", err)
		}
		if hourly, err = res.RowsAffected(); err != nil {
			return fmt.Errorf("prune metric hours: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return raw, hourly, nil
}
