package config_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/config"
)

func rolloutEnv(extra map[string]string) func(string) string {
	m := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "http://pulsix.internal:8080",
	}
	for k, v := range extra {
		m[k] = v
	}
	return env(m)
}

func TestLoadRollout(t *testing.T) {
	cfg, err := config.Load(rolloutEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RolloutListen != "" || cfg.RolloutBaseURL() != "http://pulsix.internal:8080" {
		t.Fatalf("defaults: listen %q base %q", cfg.RolloutListen, cfg.RolloutBaseURL())
	}
	cfg, err = config.Load(rolloutEnv(map[string]string{
		"PULSIX_ROLLOUT_LISTEN":     ":8445",
		"PULSIX_ROLLOUT_PUBLIC_URL": "https://enrol.example.test/",
		"PULSIX_ROLLOUT_TLS_CERT":   "/run/cert.pem",
		"PULSIX_ROLLOUT_TLS_KEY":    "/run/key.pem",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RolloutBaseURL() != "https://enrol.example.test" || cfg.RolloutTLSCert != "/run/cert.pem" || cfg.RolloutTLSKey != "/run/key.pem" {
		t.Fatalf("rollout config = %+v", cfg)
	}
	// A loopback http address is enough for development.
	if _, err := config.Load(rolloutEnv(map[string]string{"PULSIX_ROLLOUT_LISTEN": ":8445", "PULSIX_ROLLOUT_PUBLIC_URL": "http://127.0.0.1:8445"})); err != nil {
		t.Fatalf("loopback: %v", err)
	}
	for name, extra := range map[string]map[string]string{
		"listener without https":   {"PULSIX_ROLLOUT_LISTEN": ":8445"},
		"listener on an http url":  {"PULSIX_ROLLOUT_LISTEN": ":8445", "PULSIX_ROLLOUT_PUBLIC_URL": "http://enrol.example.test"},
		"listener without a port":  {"PULSIX_ROLLOUT_LISTEN": "enrol", "PULSIX_ROLLOUT_PUBLIC_URL": "https://enrol.example.test"},
		"listener on the main one": {"PULSIX_ROLLOUT_LISTEN": ":8080", "PULSIX_ROLLOUT_PUBLIC_URL": "https://enrol.example.test"},
		"cert without key":         {"PULSIX_ROLLOUT_LISTEN": ":8445", "PULSIX_ROLLOUT_PUBLIC_URL": "https://e.example.test", "PULSIX_ROLLOUT_TLS_CERT": "/c"},
		"tls without listener":     {"PULSIX_ROLLOUT_TLS_CERT": "/c", "PULSIX_ROLLOUT_TLS_KEY": "/k"},
		"malformed url":            {"PULSIX_ROLLOUT_PUBLIC_URL": "enrol.example.test"},
		"url with a query":         {"PULSIX_ROLLOUT_PUBLIC_URL": "https://enrol.example.test/?x=1"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := config.Load(rolloutEnv(extra)); err == nil {
				t.Fatal("loaded, want a refusal")
			}
		})
	}
	_, err = config.Load(rolloutEnv(map[string]string{"PULSIX_ROLLOUT_PUBLIC_URL": "enrol"}))
	if err == nil || !strings.Contains(err.Error(), "PULSIX_ROLLOUT_PUBLIC_URL") {
		t.Fatalf("error names %v", err)
	}
}
