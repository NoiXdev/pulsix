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
	// A plain http base is allowed: no listener serves pages yet, and the
	// GUI says why such a page has no address (plan R12).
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
