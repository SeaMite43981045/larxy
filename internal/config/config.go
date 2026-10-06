// Package config loads larxy configuration from built-in defaults, an optional
// JSON file, and environment variables, in increasing order of precedence.
package config

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/SeaMite43981045/larxy/internal/router"
)

// Defaults chosen for the intended deployment: larxy binds the panel to
// loopback and a separate nginx terminates TLS in front of it.
const (
	DefaultPanelBind       = "127.0.0.1:23065"
	DefaultDBPath          = "data/larxy.db"
	DefaultLogLevel        = "info"
	DefaultSessionTTLHours = 12
)

// Config is the root configuration.
type Config struct {
	Panel    Panel    `json:"panel"`
	Database Database `json:"database"`
	Log      Log      `json:"log"`
	Metrics  Metrics  `json:"metrics"`
	Proxy    Proxy    `json:"proxy"`
}

// Panel configures the HTTP control plane.
type Panel struct {
	// Bind is the listen address. Loopback by default: the panel is meant to sit
	// behind a TLS-terminating reverse proxy.
	Bind string `json:"bind"`

	// TrustedProxies lists CIDRs whose forwarding headers are honoured.
	//
	// Two are read: X-Forwarded-For decides the client address, and
	// X-Forwarded-Proto decides whether the session cookie is marked Secure. Headers
	// from any other peer are ignored, so a client cannot spoof either. The reverse
	// proxy must also preserve the original Host, which is a separate setting on its
	// side — see docs/nginx-example.conf.
	TrustedProxies []string `json:"trusted_proxies"`

	// PublicURLs are extra browser origins accepted by the CSRF check, e.g.
	// "https://mc.example.com". Only needed when the reverse proxy does not
	// preserve the original Host header (see docs/nginx-example.conf).
	PublicURLs []string `json:"public_urls"`

	// SessionTTLHours is the panel login lifetime.
	SessionTTLHours int `json:"session_ttl_hours"`
}

// Database configures the SQLite store.
type Database struct {
	Path string `json:"path"`
}

// Log configures logging.
type Log struct {
	// Level is one of debug, info, warn, error.
	Level string `json:"level"`

	// SessionRetentionDays is how long a finished connection is kept.
	//
	// Zero means the default rather than nothing: a log that silently retains
	// nothing is worse than no log at all, because the panel still shows the table
	// and it always looks empty.
	SessionRetentionDays int `json:"session_retention_days"`
}

// Metrics configures the sampled history.
type Metrics struct {
	// IntervalSeconds is how often a sample is written. Samples are aligned to this
	// grid so that rows line up and an hourly roll-up buckets them exactly.
	IntervalSeconds int `json:"interval_seconds"`

	// RetentionDays is how long raw samples are kept before being folded into
	// hourly buckets. Zero uses the default rather than keeping nothing.
	RetentionDays int `json:"retention_days"`

	// HourlyRetentionDays is how long those buckets are kept.
	HourlyRetentionDays int `json:"hourly_retention_days"`
}

// Defaults for the sampled history.
const (
	DefaultMetricIntervalSeconds = 10
	DefaultMetricRetentionDays   = 7
	DefaultMetricHourlyDays      = 30
)

// MetricInterval resolves the sampling interval.
func (c *Config) MetricInterval() time.Duration {
	seconds := c.Metrics.IntervalSeconds
	if seconds <= 0 {
		seconds = DefaultMetricIntervalSeconds
	}
	return time.Duration(seconds) * time.Second
}

// MetricRetention resolves how long raw samples are kept.
func (c *Config) MetricRetention() time.Duration {
	days := c.Metrics.RetentionDays
	if days <= 0 {
		days = DefaultMetricRetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// MetricHourlyRetention resolves how long the hourly buckets are kept.
func (c *Config) MetricHourlyRetention() time.Duration {
	days := c.Metrics.HourlyRetentionDays
	if days <= 0 {
		days = DefaultMetricHourlyDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// SessionRetention resolves the retention, applying the default.
func (c *Config) SessionRetention() time.Duration {
	days := c.Log.SessionRetentionDays
	if days <= 0 {
		days = DefaultSessionRetentionDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// DefaultSessionRetentionDays is the retention applied when none is configured.
const DefaultSessionRetentionDays = 7

// Proxy configures the Minecraft data plane.
//
// Routes live here in M1 so that hostname routing can be exercised end to end
// before the panel is able to edit it. M2 moves them into SQLite, at which point
// this section becomes the seed for a fresh database rather than the source of
// truth.
type Proxy struct {
	// Listeners are the TCP sockets players connect to. Several are supported
	// because the port is part of how a player reaches a server, and because a
	// per-listener default route lets one host serve otherwise unrelated servers.
	Listeners []ProxyListener `json:"listeners"`

	// Instances are the backend Minecraft servers. They are first-class because
	// routes point at them by name, and because the panel manages them
	// independently of the rules that use them.
	Instances []router.Instance `json:"instances"`

	// Routes map hostnames to instances.
	Routes []router.Route `json:"routes"`

	// StatusVersionName is the version name in responses the proxy generates
	// itself. It is not the protocol number: that is always echoed from the
	// client, so a listing never appears version-incompatible.
	StatusVersionName string `json:"status_version_name"`
	// UnmatchedMOTD is shown when a hostname resolves to no route.
	UnmatchedMOTD string `json:"unmatched_motd"`
	// BackendDownMOTD is shown when a route exists but its backend is
	// unreachable.
	BackendDownMOTD string `json:"backend_down_motd"`
	// DeniedMOTD is shown to a client a route's own rules refuse. It is one value
	// for every route: the rules say who is refused, and a per-route message would
	// be a second thing to keep in step for no gain.
	DeniedMOTD string `json:"denied_motd"`

	// AnswerUnmatchedStatus makes an unmatched hostname that looks like a name
	// (rather than a bare IP) receive a readable status response. A bare IP never
	// does, so the proxy does not announce itself to port scanners.
	AnswerUnmatchedStatus bool `json:"answer_unmatched_status"`

	// Access is the connection policy applied before anything is read: address
	// rules, rate limits and connection caps.
	//
	// Every limit is off by default. The rate limit deserves a note: a Minecraft
	// client pings the server list roughly once a second while the multiplayer menu
	// is open, so a budget of one connection per second would refuse an ordinary
	// player refreshing the list. The values here are the ones the design left open,
	// and the safe reading of an open question is off.
	Access AccessConfig `json:"access"`

	HandshakeTimeoutSeconds      int `json:"handshake_timeout_seconds"`
	LoginStartTimeoutSeconds     int `json:"login_start_timeout_seconds"`
	BackendDialTimeoutSeconds    int `json:"backend_dial_timeout_seconds"`
	StatusExchangeTimeoutSeconds int `json:"status_exchange_timeout_seconds"`
}

// ProxyListener is one Minecraft listen socket.
type ProxyListener struct {
	Bind         string `json:"bind"`
	DefaultRoute string `json:"default_route"`
}

// DefaultProxyTimeoutSeconds are the built-in data plane timeouts. All of them
// stay well inside the Minecraft client's own roughly-30-second connection
// timeout, so a player always sees an error message rather than a generic
// failure.
const (
	DefaultHandshakeTimeoutSeconds      = 5
	DefaultLoginStartTimeoutSeconds     = 5
	DefaultBackendDialTimeoutSeconds    = 3
	DefaultStatusExchangeTimeoutSeconds = 3
)

// DefaultProxyListeners is a single listener on the standard Minecraft port.
func DefaultProxyListeners() []ProxyListener {
	return []ProxyListener{{Bind: "0.0.0.0:25565"}}
}

// Default returns the built-in defaults.
func Default() Config {
	return Config{
		Panel: Panel{
			Bind:            DefaultPanelBind,
			SessionTTLHours: DefaultSessionTTLHours,
		},
		Database: Database{Path: DefaultDBPath},
		Log:      Log{Level: DefaultLogLevel},
		Proxy: Proxy{
			Listeners:                    DefaultProxyListeners(),
			StatusVersionName:            "larxy",
			UnmatchedMOTD:                "No server is configured for this address",
			BackendDownMOTD:              "This server is currently unavailable",
			AnswerUnmatchedStatus:        true,
			HandshakeTimeoutSeconds:      DefaultHandshakeTimeoutSeconds,
			LoginStartTimeoutSeconds:     DefaultLoginStartTimeoutSeconds,
			BackendDialTimeoutSeconds:    DefaultBackendDialTimeoutSeconds,
			StatusExchangeTimeoutSeconds: DefaultStatusExchangeTimeoutSeconds,
		},
	}
}

// Load builds the effective configuration. If path is empty the file layer is
// skipped. Unknown JSON keys are rejected so that typos surface immediately
// instead of being silently ignored.
func Load(path string) (Config, error) {
	cfg := Default()

	if path != "" {
		raw, err := os.ReadFile(path)
		switch {
		case err == nil:
			dec := json.NewDecoder(strings.NewReader(string(raw)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(&cfg); err != nil {
				return Config{}, fmt.Errorf("parse config %s: %w", path, err)
			}
		case os.IsNotExist(err):
			return Config{}, fmt.Errorf("config file %s does not exist", path)
		default:
			return Config{}, fmt.Errorf("read config %s: %w", path, err)
		}
	}

	if err := cfg.applyEnv(); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c *Config) applyEnv() error {
	if v, ok := os.LookupEnv("LARXY_PANEL_BIND"); ok {
		c.Panel.Bind = v
	}
	if v, ok := os.LookupEnv("LARXY_DB_PATH"); ok {
		c.Database.Path = v
	}
	if v, ok := os.LookupEnv("LARXY_LOG_LEVEL"); ok {
		c.Log.Level = v
	}
	if v, ok := os.LookupEnv("LARXY_TRUSTED_PROXIES"); ok {
		c.Panel.TrustedProxies = splitList(v)
	}
	if v, ok := os.LookupEnv("LARXY_PUBLIC_URLS"); ok {
		c.Panel.PublicURLs = splitList(v)
	}
	return nil
}

func splitList(v string) []string {
	fields := strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' })
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

// Validate checks every value that would otherwise fail at first use.
func (c *Config) Validate() error {
	if _, _, err := net.SplitHostPort(c.Panel.Bind); err != nil {
		return fmt.Errorf("panel.bind %q is not a host:port address: %w", c.Panel.Bind, err)
	}
	for _, cidr := range c.Panel.TrustedProxies {
		if _, _, err := net.ParseCIDR(cidr); err != nil {
			// Accept a bare IP as a convenience and expand it to a single-host CIDR.
			if ip := net.ParseIP(cidr); ip == nil {
				return fmt.Errorf("panel.trusted_proxies entry %q is neither an IP nor a CIDR", cidr)
			}
		}
	}
	for _, raw := range c.Panel.PublicURLs {
		u, err := url.Parse(raw)
		if err != nil || u.Scheme == "" || u.Host == "" {
			return fmt.Errorf("panel.public_urls entry %q must be an absolute origin like https://mc.example.com", raw)
		}
	}
	if c.Panel.SessionTTLHours <= 0 {
		return fmt.Errorf("panel.session_ttl_hours must be positive, got %d", c.Panel.SessionTTLHours)
	}
	if strings.TrimSpace(c.Database.Path) == "" {
		return fmt.Errorf("database.path must not be empty")
	}
	if _, err := parseLevel(c.Log.Level); err != nil {
		return err
	}
	return c.Proxy.validate()
}

// validate checks the data plane section. Route and listener structure is
// checked here as well as in the router, so that a typo is reported against the
// configuration key the operator actually wrote.
func (p *Proxy) validate() error {
	if len(p.Listeners) == 0 {
		return fmt.Errorf("proxy.listeners must contain at least one listen address")
	}
	for i, ln := range p.Listeners {
		if _, _, err := net.SplitHostPort(ln.Bind); err != nil {
			return fmt.Errorf("proxy.listeners[%d].bind %q is not host:port: %w", i, ln.Bind, err)
		}
	}

	// Building the table here means bad instances and routes are rejected at
	// startup, with the same rules the data plane will apply.
	table, err := router.NewTable(p.Instances, p.Routes)
	if err != nil {
		return err
	}

	for i, ln := range p.Listeners {
		if ln.DefaultRoute == "" {
			continue
		}
		if _, ok := table.ByName(ln.DefaultRoute); !ok {
			return fmt.Errorf("proxy.listeners[%d].default_route %q is not a configured route", i, ln.DefaultRoute)
		}
	}

	timeouts := []struct {
		name  string
		value int
	}{
		{"proxy.handshake_timeout_seconds", p.HandshakeTimeoutSeconds},
		{"proxy.login_start_timeout_seconds", p.LoginStartTimeoutSeconds},
		{"proxy.backend_dial_timeout_seconds", p.BackendDialTimeoutSeconds},
		{"proxy.status_exchange_timeout_seconds", p.StatusExchangeTimeoutSeconds},
	}
	for _, t := range timeouts {
		if t.value < 0 {
			return fmt.Errorf("%s must not be negative, got %d", t.name, t.value)
		}
	}
	return nil
}

// SessionTTL returns the configured session lifetime.
func (c *Config) SessionTTL() time.Duration {
	return time.Duration(c.Panel.SessionTTLHours) * time.Hour
}

// SlogLevel returns the configured log level.
func (c *Config) SlogLevel() slog.Level {
	lvl, _ := parseLevel(c.Log.Level)
	return lvl
}

// AbsDBPath resolves the database path against the process working directory.
func (c *Config) AbsDBPath() (string, error) {
	return filepath.Abs(c.Database.Path)
}

// AccessConfig is the connection policy: address rules, rate limits and caps.
type AccessConfig struct {
	// Allow and Deny list IP addresses or CIDR blocks.
	//
	// The allow list takes priority: an address matching both is allowed. That is
	// the semantics the design settled on, and it has a sharp edge worth stating —
	// a deny entry inside an allowed range is inert. An allowed address is also
	// exempt from the limits below, which is what makes the list useful for your own
	// monitoring or a trusted upstream.
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`

	// PerSecond and Burst are the per-address connection rate. Zero disables it, as
	// does a zero burst.
	PerSecond float64 `json:"per_second"`
	Burst     int     `json:"burst"`

	// GlobalPerSecond and GlobalBurst are the same across all addresses.
	GlobalPerSecond float64 `json:"global_per_second"`
	GlobalBurst     int     `json:"global_burst"`

	// MaxConnections caps concurrent connections overall; 0 is unlimited.
	MaxConnections int `json:"max_connections"`
	// MaxConnectionsPerIP caps them per address; 0 is unlimited.
	MaxConnectionsPerIP int `json:"max_connections_per_ip"`

	// BanAfterStrikes refusals from one address trigger a ban of BanMinutes.
	// Zero disables the ban.
	BanAfterStrikes int `json:"ban_after_strikes"`
	BanMinutes      int `json:"ban_minutes"`

	// Players are the name rules. They are evaluated once the login start has
	// arrived — the earliest a name exists — and a refusal happens before the
	// backend is told anything, so a refused player never reaches it.
	Players PlayerRules `json:"players"`
}

// PlayerRules is the name allow and deny list.
//
// Names are matched case-insensitively, because Minecraft treats them that way
// for uniqueness: a case-sensitive rule would admit "notch" while the server
// considered it the same account as "Notch".
type PlayerRules struct {
	Allow []string `json:"allow"`
	Deny  []string `json:"deny"`
	// Message is shown to a refused player. Empty uses a built-in default,
	// because an empty disconnect reason leaves them with a protocol error
	// instead of an explanation.
	Message string `json:"message"`
}

// DataPlaneTimeouts are the resolved data plane deadlines.
type DataPlaneTimeouts struct {
	Handshake      time.Duration
	LoginStart     time.Duration
	BackendDial    time.Duration
	StatusExchange time.Duration
}

// DataPlaneTimeouts converts the configured seconds into durations, falling back
// to the defaults for a zero value so that a hand-written config file can omit
// any of them.
func (c *Config) DataPlaneTimeouts() DataPlaneTimeouts {
	seconds := func(v, fallback int) time.Duration {
		if v <= 0 {
			v = fallback
		}
		return time.Duration(v) * time.Second
	}
	return DataPlaneTimeouts{
		Handshake:      seconds(c.Proxy.HandshakeTimeoutSeconds, DefaultHandshakeTimeoutSeconds),
		LoginStart:     seconds(c.Proxy.LoginStartTimeoutSeconds, DefaultLoginStartTimeoutSeconds),
		BackendDial:    seconds(c.Proxy.BackendDialTimeoutSeconds, DefaultBackendDialTimeoutSeconds),
		StatusExchange: seconds(c.Proxy.StatusExchangeTimeoutSeconds, DefaultStatusExchangeTimeoutSeconds),
	}
}

func parseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info", "":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return 0, fmt.Errorf("log.level %q is not one of debug, info, warn, error", s)
	}
}
