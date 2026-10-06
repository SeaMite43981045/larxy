package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/SeaMite43981045/larxy/internal/store"
)

// handleLogs returns a page of the connection log, newest first.
//
// Filtering happens in SQL rather than in the panel so that a large log does not
// have to be shipped to the browser to be searched, and so the total the panel
// shows describes the same set of rows it is displaying.
func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	filter := store.SessionLogFilter{
		Result: query.Get("result"),
		Player: query.Get("player"),
		Host:   query.Get("host"),
		Route:  query.Get("route"),
	}
	if raw := query.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			filter.Limit = n
		}
	}
	if raw := query.Get("offset"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			filter.Offset = n
		}
	}
	if raw := query.Get("since"); raw != "" {
		since, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			writeError(w, s.logger, http.StatusBadRequest,
				"since must be an RFC 3339 timestamp")
			return
		}
		filter.Since = since
	}

	logs, total, err := store.ListSessionLogs(r.Context(), s.store.DB(), filter)
	if err != nil {
		s.logger.Error("could not read the connection log", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError, "the log could not be read")
		return
	}

	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"logs":  logs,
		"total": total,
		// The vocabulary is sent with the rows so the panel's filter cannot offer a
		// value this build does not produce.
		"results": store.SessionLogResults(),
	})
}
