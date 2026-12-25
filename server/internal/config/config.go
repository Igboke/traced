package config

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPort          = 8080
	DefaultWindowMinutes = int64(30)
	maxWindowMinutes     = math.MaxInt64 / int64(time.Minute)
)

// Config is the validated runtime configuration.
type Config struct {
	Port          int
	WindowMinutes int64
}

// Load reads PORT and WINDOW_MINUTES through getenv (os.Getenv in production).
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{Port: DefaultPort, WindowMinutes: DefaultWindowMinutes}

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

	return cfg, nil
}

// Window returns the rolling window duration.
func (c Config) Window() time.Duration {
	return time.Duration(c.WindowMinutes) * time.Minute
}
