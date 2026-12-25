package config

import (
	"strings"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := Load(env(nil))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 8080 || cfg.WindowMinutes != 30 || cfg.Window() != 30*time.Minute {
		t.Fatalf("defaults = %+v, window=%v", cfg, cfg.Window())
	}
}

func TestLoadOverridesAndTrimsWhitespace(t *testing.T) {
	cfg, err := Load(env(map[string]string{"PORT": " 9090 ", "WINDOW_MINUTES": " 5 "}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.Port != 9090 || cfg.WindowMinutes != 5 || cfg.Window() != 5*time.Minute {
		t.Fatalf("overrides = %+v, window=%v", cfg, cfg.Window())
	}
}

func TestLoadRejectsInvalidValues(t *testing.T) {
	tests := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"port zero", map[string]string{"PORT": "0"}, "PORT"},
		{"port too high", map[string]string{"PORT": "65536"}, "PORT"},
		{"port negative", map[string]string{"PORT": "-1"}, "PORT"},
		{"port not number", map[string]string{"PORT": "http"}, "PORT"},
		{"window zero", map[string]string{"WINDOW_MINUTES": "0"}, "WINDOW_MINUTES"},
		{"window negative", map[string]string{"WINDOW_MINUTES": "-30"}, "WINDOW_MINUTES"},
		{"window not number", map[string]string{"WINDOW_MINUTES": "30m"}, "WINDOW_MINUTES"},
		{"window too large", map[string]string{"WINDOW_MINUTES": "99999999999999999999999"}, "WINDOW_MINUTES"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(env(tt.env))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Load error = %v; want message containing %q", err, tt.want)
			}
		})
	}
}
