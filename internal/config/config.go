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
//
// Note: the Minecraft data plane (proxy listeners, routes, backends) is not
// configured here yet; it arrives with milestone M1/M2 and lives in the
// database so that the panel can edit it at runtime.
type Config struct {
	Panel    Panel    `json:"panel"`
	Database Database `json:"database"`
	Log      Log      `json:"log"`
}

// Panel configures the HTTP control plane.
type Panel struct {
	// Bind is the listen address. Loopback by default: the panel is meant to sit
	// behind a TLS-terminating reverse proxy.
	Bind string `json:"bind"`

	// TrustedProxies lists CIDRs whose forwarding headers (X-Forwarded-For,
	// X-Forwarded-Proto, X-Forwarded-Host) are honoured. Headers from any other
	// peer are ignored, so a client cannot spoof its own address or scheme.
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
