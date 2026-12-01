package config_test

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/config"
)

func TestLoadStatusAddresses(t *testing.T) {
	cfg, err := config.Load(rolloutEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StatusBaseURL() != "http://pulsix.internal:8080" || cfg.StatusDomain != "" {
		t.Fatalf("defaults: base %q domain %q", cfg.StatusBaseURL(), cfg.StatusDomain)
	}
	cfg, err = config.Load(rolloutEnv(map[string]string{
		"PULSIX_STATUS_PUBLIC_URL": "https://status.example.test/",
		"PULSIX_STATUS_DOMAIN":     "status.example.test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StatusBaseURL() != "https://status.example.test" || cfg.StatusDomain != "status.example.test" {
		t.Fatalf("status config: base %q domain %q", cfg.StatusBaseURL(), cfg.StatusDomain)
	}
	// A domain only spelled differently is normalised, not refused (fix
	// round 1, finding 4): lower case, one trailing dot dropped.
	for raw, want := range map[string]string{"Status.Example.test": "status.example.test", "status.example.test.": "status.example.test"} {
		cfg, err := config.Load(rolloutEnv(map[string]string{"PULSIX_STATUS_DOMAIN": raw}))
		if err != nil || cfg.StatusDomain != want {
			t.Fatalf("domain %q: %q, %v; want %q", raw, cfg.StatusDomain, err, want)
		}
	}
	// A plain http base is allowed: the GUI says why such a page has no
	// address (5A-1 R12, 5A-2 R2).
	if _, err := config.Load(rolloutEnv(map[string]string{"PULSIX_STATUS_PUBLIC_URL": "http://status.example.test"})); err != nil {
		t.Fatal(err)
	}
	for name, extra := range map[string]map[string]string{
		"malformed url":    {"PULSIX_STATUS_PUBLIC_URL": "status.example.test"},
		"url with a query": {"PULSIX_STATUS_PUBLIC_URL": "https://status.example.test/?x=1"},
		"domain scheme":    {"PULSIX_STATUS_DOMAIN": "https://status.example.test"},
		"domain port":      {"PULSIX_STATUS_DOMAIN": "status.example.test:443"},
		"domain one label": {"PULSIX_STATUS_DOMAIN": "localhost"},
		"domain empty lbl": {"PULSIX_STATUS_DOMAIN": "status..example.test"},
		"domain hyphen":    {"PULSIX_STATUS_DOMAIN": "-status.example.test"},
		"domain wildcard":  {"PULSIX_STATUS_DOMAIN": "*.example.test"},
		"domain two dots":  {"PULSIX_STATUS_DOMAIN": "status.example.test.."},
	} {
		_, err := config.Load(rolloutEnv(extra))
		if err == nil {
			t.Errorf("%s: Load accepted %v", name, extra)
			continue
		}
		var v string
		for k := range extra {
			v = k
		}
		if !strings.Contains(err.Error(), v) {
			t.Errorf("%s: error %q does not name %s", name, err, v)
		}
	}
}

// TestLoadStatusListener (plan 5A-2 R2): the status listener's address,
// and its certificate pair both or neither and only with the listener;
// it must not share a port with another listener. A plain http base is
// accepted with the listener: a status page hands out nothing secret.
func TestLoadStatusListener(t *testing.T) {
	cfg, err := config.Load(rolloutEnv(nil))
	if err != nil || cfg.StatusListen != "" {
		t.Fatalf("default: %q, %v", cfg.StatusListen, err)
	}
	cfg, err = config.Load(rolloutEnv(map[string]string{
		"PULSIX_STATUS_LISTEN": ":8446", "PULSIX_STATUS_TLS_CERT": "/c.pem", "PULSIX_STATUS_TLS_KEY": "/k.pem",
		"PULSIX_STATUS_PUBLIC_URL": "http://status.example.test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.StatusListen != ":8446" || cfg.StatusTLSCert != "/c.pem" || cfg.StatusTLSKey != "/k.pem" {
		t.Fatalf("status listener = %q %q %q", cfg.StatusListen, cfg.StatusTLSCert, cfg.StatusTLSKey)
	}
	for name, extra := range map[string]map[string]string{
		"cert without key":      {"PULSIX_STATUS_LISTEN": ":8446", "PULSIX_STATUS_TLS_CERT": "/c.pem"},
		"key without cert":      {"PULSIX_STATUS_LISTEN": ":8446", "PULSIX_STATUS_TLS_KEY": "/k.pem"},
		"pair without listener": {"PULSIX_STATUS_TLS_CERT": "/c.pem", "PULSIX_STATUS_TLS_KEY": "/k.pem"},
		"no port":               {"PULSIX_STATUS_LISTEN": "status"},
		"main listener's port":  {"PULSIX_STATUS_LISTEN": ":8080"},
		"rollout's port":        {"PULSIX_STATUS_LISTEN": ":8445", "PULSIX_ROLLOUT_LISTEN": ":8445", "PULSIX_ROLLOUT_PUBLIC_URL": "https://r.example.test"},
		"grpc's port":           {"PULSIX_STATUS_LISTEN": ":8444", "PULSIX_GRPC_LISTEN": ":8444"},
	} {
		if _, err := config.Load(rolloutEnv(extra)); err == nil || !strings.Contains(err.Error(), "PULSIX_STATUS_") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
