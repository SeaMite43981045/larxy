package api

import (
	"net/http"
	"runtime"
)

type healthResponse struct {
	Status        string `json:"status"`
	Version       string `json:"version"`
	UptimeSeconds int64  `json:"uptime_seconds"`
}

// handleHealth is unauthenticated on purpose: it exists so that an operator (or
// a service manager) can verify the process is alive without holding a session.
// It therefore exposes nothing beyond liveness.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.logger, http.StatusOK, healthResponse{
		Status:        "ok",
		Version:       s.version,
		UptimeSeconds: int64(s.now().Sub(s.started).Seconds()),
	})
}

type statusEndpoint struct {
	Bind     string `json:"bind"`
	Scheme   string `json:"scheme"`
	ClientIP string `json:"client_ip"`
	Trusted  bool   `json:"behind_trusted_proxy"`
}

type statusDatabase struct {
	Path string `json:"path"`
}

// DataPlaneStatus is what the panel reports about the Minecraft data plane.
//
// It is supplied by the caller rather than derived here, so the API package
// stays independent of the proxy package.
type DataPlaneStatus struct {
	Enabled           bool     `json:"enabled"`
	Listeners         []string `json:"listeners"`
	ActiveConnections int64    `json:"active_connections"`
	Routes            int      `json:"routes"`
}

type statusResponse struct {
	Version        string          `json:"version"`
	Commit         string          `json:"commit"`
	GoVersion      string          `json:"go_version"`
	OS             string          `json:"os"`
	Arch           string          `json:"arch"`
	StartedAt      string          `json:"started_at"`
	UptimeSeconds  int64           `json:"uptime_seconds"`
	Panel          statusEndpoint  `json:"panel"`
	Database       statusDatabase  `json:"database"`
	DashboardBuilt bool            `json:"dashboard_built"`
	DataPlane      DataPlaneStatus `json:"data_plane"`
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.logger, http.StatusOK, statusResponse{
		Version:       s.version,
		Commit:        s.commit,
		GoVersion:     runtime.Version(),
		OS:            runtime.GOOS,
		Arch:          runtime.GOARCH,
		StartedAt:     s.started.UTC().Format("2006-01-02T15:04:05Z07:00"),
		UptimeSeconds: int64(s.now().Sub(s.started).Seconds()),
		Panel: statusEndpoint{
			Bind:     s.cfg.Panel.Bind,
			Scheme:   s.requestScheme(r),
			ClientIP: s.clientIP(r),
			Trusted:  s.peerIsTrusted(r),
		},
		Database:       statusDatabase{Path: s.store.Path()},
		DashboardBuilt: s.dashboardBuilt,
		DataPlane:      s.dataPlaneStatus(),
	})
}

// dataPlaneStatus summarises the data plane for the status endpoint. It reports
// the data plane as disabled rather than inventing figures when there is none.
func (s *Server) dataPlaneStatus() DataPlaneStatus {
	table := s.panel.table()
	if table == nil {
		return DataPlaneStatus{}
	}
	return DataPlaneStatus{
		Enabled:           true,
		Listeners:         s.panel.listeners(),
		ActiveConnections: int64(s.panel.totals().Connections),
		Routes:            len(table.Routes()),
	}
}

func (s *Server) handleAPINotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, s.logger, http.StatusNotFound, "no such API endpoint: "+r.URL.Path)
}
