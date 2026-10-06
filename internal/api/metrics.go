package api

import (
	"net/http"
	"time"

	"github.com/SeaMite43981045/larxy/internal/store"
)

// metricRanges are the windows the dashboard offers, keyed by the value the panel
// sends.
//
// The set is fixed rather than an arbitrary span so that the granularity choice below
// is a property of a known window instead of a guess about a number a client sent.
var metricRanges = map[string]time.Duration{
	"1h":  time.Hour,
	"6h":  6 * time.Hour,
	"24h": 24 * time.Hour,
	"7d":  7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour,
}

// rawMetricWindow is the longest span served from ten-second samples.
//
// A day is 8640 rows per route and instance. Beyond that the raw grid is more detail
// than a chart can draw, and the hourly buckets exist precisely so that a longer view
// does not need it.
const rawMetricWindow = 24 * time.Hour

// handleMetrics returns sampled history for the charts.
func (s *Server) handleMetrics(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	span, ok := metricRanges[query.Get("range")]
	if !ok {
		// An unset range is the common case for a first load, so it defaults rather
		// than being rejected; an unrecognised one is a client bug worth reporting.
		if query.Get("range") == "" {
			span = time.Hour
		} else {
			writeError(w, s.logger, http.StatusBadRequest,
				"range must be one of 1h, 6h, 24h, 7d or 30d")
			return
		}
	}

	hourly := span > rawMetricWindow
	switch query.Get("granularity") {
	case "raw":
		hourly = false
	case "hourly":
		hourly = true
	}

	until := time.Now()
	since := until.Add(-span)

	samples, err := store.QueryMetricSamples(r.Context(), s.store.DB(), store.MetricQuery{
		Since:    since,
		Until:    until,
		Route:    query.Get("route"),
		Instance: query.Get("instance"),
		Hourly:   hourly,
	})
	if err != nil {
		s.logger.Error("could not read metric samples", "error", err)
		writeError(w, s.logger, http.StatusInternalServerError, "the history could not be read")
		return
	}

	// A scoped account must not see traffic for an instance it cannot see. This is
	// filtered here rather than in the query because the scope is a set of names the
	// store has no knowledge of, and the row counts involved are small.
	principal := mustPrincipal(r)
	if !principal.AllInstances() {
		filtered := samples[:0]
		for _, sample := range samples {
			// A sample with no instance belongs to a connection that never reached one —
			// an unmatched hostname, say. It is kept: it carries no information about a
			// backend the account cannot see.
			if sample.Instance == "" || principal.InScope(sample.Instance) {
				filtered = append(filtered, sample)
			}
		}
		samples = filtered
	}

	granularity := "raw"
	if hourly {
		granularity = "hourly"
	}
	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"samples":     samples,
		"granularity": granularity,
		"since":       since,
		"until":       until,
	})
}
