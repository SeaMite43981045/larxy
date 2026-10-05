package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
)

// maxRequestBody caps panel request bodies. The panel only accepts small JSON
// documents, so anything larger is a mistake or an attack.
const maxRequestBody = 64 << 10 // 64 KiB

type errorBody struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, logger *slog.Logger, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	// Panel responses are per-user and must never be cached by a proxy.
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if v == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(v); err != nil {
		// The status line is already sent, so this can only be logged.
		logger.Warn("write json response failed", "error", err)
	}
}

func writeError(w http.ResponseWriter, logger *slog.Logger, status int, msg string) {
	writeJSON(w, logger, status, errorBody{Error: msg})
}

// decodeJSON reads a size-limited JSON body. Unknown fields are rejected so
// that client typos fail loudly instead of being silently dropped.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}
