package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPort              = 8080
	DefaultWindowMinutes     = int64(30)
	DefaultDBMaxConns        = int32(10)
	DefaultRetentionInterval = 10 * time.Second
	DefaultSessionTTL        = 7 * 24 * time.Hour
	DefaultBcryptCost        = 12
	maxWindowMinutes         = math.MaxInt64 / int64(time.Minute)
)

// Config is the validated runtime configuration.
type Config struct {
	Port          int
	WindowMinutes int64

	DatabaseURL string
	AutoMigrate bool
	DBMaxConns  int32
	DBMinConns  int32

	AuthEnabled       bool
	RetentionInterval time.Duration
	SessionTTL        time.Duration
	BcryptCost        int
	CookieSecure      bool
	CORSOrigins       []string

	BootstrapEmail    string
	BootstrapPassword string
	BootstrapName     string
}

// Load reads configuration through getenv (os.Getenv in production).
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		Port:              DefaultPort,
		WindowMinutes:     DefaultWindowMinutes,
		AutoMigrate:       true,
		DBMaxConns:        DefaultDBMaxConns,
		RetentionInterval: DefaultRetentionInterval,
		SessionTTL:        DefaultSessionTTL,
		BcryptCost:        DefaultBcryptCost,
		CORSOrigins:       []string{"*"},
	}

	if raw := strings.TrimSpace(getenv("PORT")); raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return Config{}, fmt.Errorf("invalid PORT %q: must be an integer between 1 and 65535", raw)
		}
		cfg.Port = port
	}

	if raw := strings.TrimSpace(getenv("WINDOW_MINUTES")); raw != "" {
		minutes, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || minutes <= 0 || minutes > maxWindowMinutes {
			return Config{}, fmt.Errorf("invalid WINDOW_MINUTES %q: must be a positive integer within supported duration", raw)
		}
		cfg.WindowMinutes = minutes
	}

	cfg.DatabaseURL = strings.TrimSpace(getenv("DATABASE_URL"))

	if raw := strings.TrimSpace(getenv("AUTO_MIGRATE")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid AUTO_MIGRATE %q: must be true or false", raw)
		}
		cfg.AutoMigrate = value
	}
	if raw := strings.TrimSpace(getenv("DB_MAX_CONNS")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || value < 1 {
			return Config{}, fmt.Errorf("invalid DB_MAX_CONNS %q: must be a positive integer", raw)
		}
		cfg.DBMaxConns = int32(value)
	}
	if raw := strings.TrimSpace(getenv("DB_MIN_CONNS")); raw != "" {
		value, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || value < 0 {
			return Config{}, fmt.Errorf("invalid DB_MIN_CONNS %q: must be a non-negative integer", raw)
		}
		cfg.DBMinConns = int32(value)
	}
	if cfg.DBMinConns > cfg.DBMaxConns {
		return Config{}, fmt.Errorf("DB_MIN_CONNS must not exceed DB_MAX_CONNS")
	}

	if raw := strings.TrimSpace(getenv("AUTH_ENABLED")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid AUTH_ENABLED %q: must be true or false", raw)
		}
		cfg.AuthEnabled = value
	}
	if raw := strings.TrimSpace(getenv("RETENTION_INTERVAL")); raw != "" {
		duration, err := time.ParseDuration(raw)
		if err != nil || duration <= 0 {
			return Config{}, fmt.Errorf("invalid RETENTION_INTERVAL %q: must be a positive duration such as 10s", raw)
		}
		cfg.RetentionInterval = duration
	}
	if raw := strings.TrimSpace(getenv("SESSION_TTL")); raw != "" {
		duration, err := time.ParseDuration(raw)
		if err != nil || duration <= 0 {
			return Config{}, fmt.Errorf("invalid SESSION_TTL %q: must be a positive duration such as 168h", raw)
		}
		cfg.SessionTTL = duration
	}
	if raw := strings.TrimSpace(getenv("BCRYPT_COST")); raw != "" {
		cost, err := strconv.Atoi(raw)
		if err != nil || cost < 4 || cost > 31 {
			return Config{}, fmt.Errorf("invalid BCRYPT_COST %q: must be an integer between 4 and 31", raw)
		}
		cfg.BcryptCost = cost
	}
	if raw := strings.TrimSpace(getenv("COOKIE_SECURE")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return Config{}, fmt.Errorf("invalid COOKIE_SECURE %q: must be true or false", raw)
		}
		cfg.CookieSecure = value
	}
	if raw := strings.TrimSpace(getenv("CORS_ORIGINS")); raw != "" {
		var origins []string
		for _, part := range strings.Split(raw, ",") {
			origin := strings.TrimRight(strings.TrimSpace(part), "/")
			if origin == "" {
				continue
			}
			if origin != "*" && !strings.HasPrefix(origin, "http://") && !strings.HasPrefix(origin, "https://") {
				return Config{}, fmt.Errorf("invalid CORS_ORIGINS entry %q: use * or an http(s) origin", part)
			}
			origins = append(origins, origin)
		}
		if len(origins) == 0 {
			return Config{}, fmt.Errorf("CORS_ORIGINS must contain * or at least one http(s) origin")
		}
		if len(origins) > 1 {
			for _, origin := range origins {
				if origin == "*" {
					return Config{}, fmt.Errorf("CORS_ORIGINS cannot combine * with explicit origins")
				}
			}
		}
		cfg.CORSOrigins = origins
	}

	cfg.BootstrapEmail = strings.TrimSpace(getenv("BOOTSTRAP_EMAIL"))
	cfg.BootstrapPassword = getenv("BOOTSTRAP_PASSWORD")
	cfg.BootstrapName = strings.TrimSpace(getenv("BOOTSTRAP_NAME"))
	if (cfg.BootstrapEmail == "") != (cfg.BootstrapPassword == "") {
		return Config{}, fmt.Errorf("BOOTSTRAP_EMAIL and BOOTSTRAP_PASSWORD must be set together")
	}
	if cfg.AuthEnabled && cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("AUTH_ENABLED=true requires DATABASE_URL (multi-tenant auth needs PostgreSQL)")
	}

	return cfg, nil
}

// Window returns the rolling window duration used for the compatibility project.
func (c Config) Window() time.Duration {
	return time.Duration(c.WindowMinutes) * time.Minute
}

// WindowSeconds returns the rolling window in seconds (used for default project retention).
func (c Config) WindowSeconds() int64 {
	return c.WindowMinutes * 60
}
