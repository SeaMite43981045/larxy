package api

import (
	"bytes"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/SeaMite43981045/larxy/internal/web"
)

// spaHandler serves the embedded dashboard and falls back to index.html for
// client-side routes, so that deep links like /routes/3 work on a hard refresh.
//
// Everything under /api/ is matched by a more specific pattern and therefore
// never reaches this handler.
func (s *Server) spaHandler() http.Handler {
	dist, err := web.Dist()
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writeError(w, s.logger, http.StatusInternalServerError, "embedded dashboard is unreadable: "+err.Error())
		})
	}

	indexHTML, indexErr := fs.ReadFile(dist, "index.html")
	fileServer := http.FileServerFS(dist)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeError(w, s.logger, http.StatusMethodNotAllowed, "method not allowed")
			return
		}

		name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if name == "" || name == "." {
			s.serveIndex(w, r, indexHTML, indexErr)
			return
		}

		info, statErr := fs.Stat(dist, name)
		if statErr != nil || info.IsDir() {
			// A missing path that carries a file extension is a missing asset, not
			// a client-side route. Answering with the SPA shell would hand an HTML
			// document to a request for a script, a stylesheet or an icon, which
			// the browser then fails to parse for reasons that look unrelated.
			if path.Ext(name) != "" {
				writeError(w, s.logger, http.StatusNotFound, "no such asset: "+r.URL.Path)
				return
			}
			// Unknown extension-less path: hand it to the SPA router. This is also
			// what a deep link hits, since only index.html plus hashed assets exist
			// on disk.
			s.serveIndex(w, r, indexHTML, indexErr)
			return
		}

		// Vite writes content-hashed filenames under assets/, so those are safe
		// to cache indefinitely: a changed file gets a new name.
		if strings.HasPrefix(name, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		}
		fileServer.ServeHTTP(w, r)
	})
}

func (s *Server) serveIndex(w http.ResponseWriter, r *http.Request, body []byte, readErr error) {
	if readErr != nil {
		writeError(w, s.logger, http.StatusInternalServerError, "embedded dashboard has no index.html: "+readErr.Error())
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// index.html must never be cached, or a stale shell will reference asset
	// names that no longer exist after an upgrade.
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(body))
}
