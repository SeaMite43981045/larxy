package store

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// SessionLogRecord is one finished connection.
//
// It carries JSON tags because it is served to the panel as it stands: the log
// is read-only, so a separate view type would be a copy that could only drift.
type SessionLogRecord struct {
	ID         int64     `json:"id"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	DurationMS int64     `json:"duration_ms"`

	ClientIP string `json:"client_ip"`
	Host     string `json:"host"`
	// RawHost is the handshake address as it arrived, which is what makes a
	// modded client's "this server does not exist" report diagnosable.
	RawHost string `json:"raw_host"`

	Protocol int32 `json:"protocol"`
	Intent   int32 `json:"intent"`

	Route    string `json:"route"`
	Instance string `json:"instance"`
	Backend  string `json:"backend"`
	Player   string `json:"player"`

	BytesUp   int64 `json:"bytes_up"`
	BytesDown int64 `json:"bytes_down"`

	// Result classifies the outcome so the panel can filter on it without parsing
	// an error string.
	Result string `json:"result"`
	Error  string `json:"error"`
}

// SessionLogFilter narrows a log query. The zero value returns the newest entries.
type SessionLogFilter struct {
	Result string
	Player string
	Host   string
	Route  string
	// Since bounds the query by when a connection ended.
	Since time.Time

	Limit  int
	Offset int
}

const (
	defaultLogLimit = 100
	maxLogLimit     = 500
)

// sessionLogWhere builds the shared WHERE clause and its arguments.
//
// It is built once and used by both the page query and the count, so the total the
// panel shows always describes the same set of rows it is looking at.
func sessionLogWhere(filter SessionLogFilter) (string, []any) {
	var (
		clauses []string
		args    []any
	)
	if filter.Result != "" {
		clauses = append(clauses, "result = ?")
		args = append(args, filter.Result)
	}
	if filter.Player != "" {
		clauses = append(clauses, "player = ?")
		args = append(args, filter.Player)
	}
	if filter.Host != "" {
		// A hostname filter matches either form, because an operator searching for
		// what a player typed should not have to know which field it landed in.
		clauses = append(clauses, "(host = ? OR raw_host = ?)")
		args = append(args, filter.Host, filter.Host)
	}
	if filter.Route != "" {
		clauses = append(clauses, "route = ?")
		args = append(args, filter.Route)
	}
	if !filter.Since.IsZero() {
		clauses = append(clauses, "ended_at >= ?")
		args = append(args, filter.Since.Unix())
	}
	if len(clauses) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(clauses, " AND "), args
}

// InsertSessionLog records a finished connection.
func InsertSessionLog(ctx context.Context, q Querier, rec SessionLogRecord) error {
	_, err := q.ExecContext(ctx, `
		INSERT INTO session_logs
			(started_at, ended_at, duration_ms, client_ip, host, raw_host, protocol, intent,
			 route, instance, backend, player, bytes_up, bytes_down, result, error)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.StartedAt.Unix(), rec.EndedAt.Unix(), rec.DurationMS, rec.ClientIP, rec.Host,
		rec.RawHost, rec.Protocol, rec.Intent, rec.Route, rec.Instance, rec.Backend,
		rec.Player, rec.BytesUp, rec.BytesDown, rec.Result, rec.Error)
	if err != nil {
		return fmt.Errorf("insert session log: %w", err)
	}
	return nil
}

// ListSessionLogs returns a page of the log, newest first, and the total number of
// rows the filter matches.
func ListSessionLogs(ctx context.Context, q Querier, filter SessionLogFilter) ([]SessionLogRecord, int, error) {
	where, args := sessionLogWhere(filter)

	var total int
	if err := q.QueryRowContext(ctx, `SELECT COUNT(1) FROM session_logs`+where, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count session logs: %w", err)
	}

	limit := filter.Limit
	if limit <= 0 {
		limit = defaultLogLimit
	}
	if limit > maxLogLimit {
		limit = maxLogLimit
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}

	// The LIMIT and OFFSET arguments follow the filter's, in that order.
	pageArgs := append(append([]any{}, args...), limit, offset)
	rows, err := q.QueryContext(ctx, `
		SELECT id, started_at, ended_at, duration_ms, client_ip, host, raw_host, protocol,
		       intent, route, instance, backend, player, bytes_up, bytes_down, result, error
		  FROM session_logs`+where+`
		 ORDER BY ended_at DESC, id DESC
		 LIMIT ? OFFSET ?`, pageArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list session logs: %w", err)
	}
	defer rows.Close()

	out := []SessionLogRecord{}
	for rows.Next() {
		var (
			rec                SessionLogRecord
			startedAt, endedAt int64
		)
		if err := rows.Scan(&rec.ID, &startedAt, &endedAt, &rec.DurationMS, &rec.ClientIP,
			&rec.Host, &rec.RawHost, &rec.Protocol, &rec.Intent, &rec.Route, &rec.Instance,
			&rec.Backend, &rec.Player, &rec.BytesUp, &rec.BytesDown, &rec.Result,
			&rec.Error); err != nil {
			return nil, 0, fmt.Errorf("scan session log: %w", err)
		}
		rec.StartedAt = time.Unix(startedAt, 0)
		rec.EndedAt = time.Unix(endedAt, 0)
		out = append(out, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list session logs: %w", err)
	}
	return out, total, nil
}

// DeleteSessionLogsBefore prunes the log, reporting how many rows went.
func DeleteSessionLogsBefore(ctx context.Context, q Querier, cutoff time.Time) (int64, error) {
	res, err := q.ExecContext(ctx, `DELETE FROM session_logs WHERE ended_at < ?`, cutoff.Unix())
	if err != nil {
		return 0, fmt.Errorf("prune session logs: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("prune session logs: %w", err)
	}
	return n, nil
}

// SessionLogResults are the outcomes a connection can end with, for the panel's
// filter. They are stored values, so adding one is a data change and renaming one
// orphans the rows already written.
func SessionLogResults() []string {
	return []string{
		"ok",
		"closed",
		"no_route",
		"no_backend",
		"maintenance",
		"refused",
		"legacy_ping",
		"error",
	}
}
