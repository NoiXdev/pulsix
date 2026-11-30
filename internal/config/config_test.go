package config_test

import (
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/config"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadValid(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Listen != ":8080" {
		t.Errorf("Listen default = %q", cfg.Listen)
	}
	if cfg.MasterKey[0] != 0xab || cfg.MasterKey[31] != 0xab {
		t.Errorf("master key not decoded: %x", cfg.MasterKey)
	}
}

func TestRPIDAndOriginDeriveFromPublicURL(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test:8443",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.RPID(); got != "pulsix.example.test" {
		t.Errorf("RPID() = %q, want %q (no scheme, no port)", got, "pulsix.example.test")
	}
	if got := cfg.Origin(); got != "https://pulsix.example.test:8443" {
		t.Errorf("Origin() = %q, want %q", got, "https://pulsix.example.test:8443")
	}
}

func TestLoadRejectsMissingAndBadValues(t *testing.T) {
	cases := map[string]map[string]string{
		"missing db": {"PULSIX_MASTER_KEY": strings.Repeat("ab", 32), "PULSIX_PUBLIC_URL": "https://x"},
		"short key":  {"PULSIX_DATABASE_URL": "postgres://x", "PULSIX_MASTER_KEY": "abcd", "PULSIX_PUBLIC_URL": "https://x"},
		"bad url":    {"PULSIX_DATABASE_URL": "postgres://x", "PULSIX_MASTER_KEY": strings.Repeat("ab", 32), "PULSIX_PUBLIC_URL": "not a url"},
	}
	for name, m := range cases {
		if _, err := config.Load(env(m)); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

// TestGRPCListenAndHost (Task 4): PULSIX_GRPC_LISTEN is optional (empty =
// gRPC disabled) and GRPCHost strips the port for the server certificate's
// DNS SAN.
func TestGRPCListenAndHost(t *testing.T) {
	cfg, err := config.Load(env(map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GRPCListen != "" {
		t.Errorf("GRPCListen default = %q, want empty (disabled)", cfg.GRPCListen)
	}
	if cfg.GRPCHost() != "" {
		t.Errorf("GRPCHost without a listener = %q, want empty", cfg.GRPCHost())
	}

	cfg, err = config.Load(env(map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
		"PULSIX_GRPC_LISTEN":  "manager.example.test:8444",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.GRPCListen != "manager.example.test:8444" {
		t.Errorf("GRPCListen = %q", cfg.GRPCListen)
	}
	if got := cfg.GRPCHost(); got != "manager.example.test" {
		t.Errorf("GRPCHost = %q, want manager.example.test", got)
	}
}

// TestCAListenHostFallback (Task 17): CAListenHost prefers
// PULSIX_GRPC_SERVER_NAME, then GRPCHost's derived host, then the
// package's own default — a bind-all listener like ":8444" must still
// produce a usable SAN name, not an empty one.
func TestCAListenHostFallback(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	withKeys := func(extra map[string]string) map[string]string {
		m := make(map[string]string, len(base)+len(extra))
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}
		return m
	}

	cases := []struct {
		name  string
		extra map[string]string
		want  string
	}{
		{"bind-all listener falls back to the package default", map[string]string{"PULSIX_GRPC_LISTEN": ":8444"}, "pulsix-manager"},
		{"explicit host wins over the default", map[string]string{"PULSIX_GRPC_LISTEN": "manager.example.test:8444"}, "manager.example.test"},
		{"PULSIX_GRPC_SERVER_NAME overrides even an explicit host", map[string]string{
			"PULSIX_GRPC_LISTEN": "manager.example.test:8444", "PULSIX_GRPC_SERVER_NAME": "pulsix.internal",
		}, "pulsix.internal"},
		{"PULSIX_GRPC_SERVER_NAME alone, no listener host", map[string]string{
			"PULSIX_GRPC_LISTEN": ":8444", "PULSIX_GRPC_SERVER_NAME": "pulsix.internal",
		}, "pulsix.internal"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := config.Load(env(withKeys(tc.extra)))
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.CAListenHost(); got != tc.want {
				t.Errorf("CAListenHost() = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestEmbeddedWorkerRequiresGRPCListen (Task 17): PULSIX_EMBEDDED_WORKER
// is only meaningful once the gRPC endpoint the embedded worker dials
// actually exists — enabling it without PULSIX_GRPC_LISTEN is a
// configuration error, not a silent no-op.
func TestEmbeddedWorkerRequiresGRPCListen(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL":    "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":      strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":      "https://pulsix.example.test",
		"PULSIX_EMBEDDED_WORKER": "1",
	}
	if _, err := config.Load(env(base)); err == nil {
		t.Fatal("PULSIX_EMBEDDED_WORKER without PULSIX_GRPC_LISTEN must fail")
	}

	withListen := map[string]string{}
	for k, v := range base {
		withListen[k] = v
	}
	withListen["PULSIX_GRPC_LISTEN"] = ":8444"
	cfg, err := config.Load(env(withListen))
	if err != nil {
		t.Fatalf("PULSIX_EMBEDDED_WORKER with PULSIX_GRPC_LISTEN set: %v", err)
	}
	if !cfg.EmbeddedWorker {
		t.Error("EmbeddedWorker = false, want true")
	}
}

// TestEmbeddedWorkerParsesBool: an unparseable value is rejected, and the
// default (unset) is false.
func TestEmbeddedWorkerParsesBool(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cfg, err := config.Load(env(base))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.EmbeddedWorker {
		t.Error("EmbeddedWorker default = true, want false")
	}

	bad := map[string]string{}
	for k, v := range base {
		bad[k] = v
	}
	bad["PULSIX_EMBEDDED_WORKER"] = "not-a-bool"
	if _, err := config.Load(env(bad)); err == nil {
		t.Fatal("PULSIX_EMBEDDED_WORKER=not-a-bool must fail")
	}
}

// TestJobMaxAttempts: PULSIX_JOB_MAX_ATTEMPTS bounds how often a job is
// claimed before the reaper fails a stale claim instead of requeuing it;
// the default is 3 and only a positive integer is accepted.
func TestJobMaxAttempts(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cases := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "", want: 3},
		{raw: "5", want: 5},
		{raw: "1", want: 1},
		{raw: "0", wantErr: true},
		{raw: "-2", wantErr: true},
		{raw: "many", wantErr: true},
	}
	for _, c := range cases {
		m := map[string]string{"PULSIX_JOB_MAX_ATTEMPTS": c.raw}
		for k, v := range base {
			m[k] = v
		}
		cfg, err := config.Load(env(m))
		if c.wantErr {
			if err == nil {
				t.Errorf("PULSIX_JOB_MAX_ATTEMPTS=%q: expected an error", c.raw)
			}
			continue
		}
		if err != nil || cfg.JobMaxAttempts != c.want {
			t.Errorf("PULSIX_JOB_MAX_ATTEMPTS=%q: got %d, %v; want %d", c.raw, cfg.JobMaxAttempts, err, c.want)
		}
	}
}

// TestAuthRateLimit: PULSIX_AUTH_RATE_LIMIT is how many failed
// authentication attempts one client address may make per minute on the
// public auth endpoints (login, TOTP verify, passkey login finish, invite
// accept); the default is 20 and only a non-negative integer is accepted —
// 0 disables the limiter, a value the tests need (an operator who wants
// brute-force protection off must get a config error instead of silence,
// so 0 documents the tests' own disablement rather than being sold as a
// production setting).
func TestAuthRateLimit(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cases := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "", want: config.DefaultAuthRateLimit},
		{raw: "50", want: 50},
		{raw: "1", want: 1},
		{raw: "0", want: 0},
		{raw: "-2", wantErr: true},
		{raw: "many", wantErr: true},
	}
	for _, c := range cases {
		m := map[string]string{"PULSIX_AUTH_RATE_LIMIT": c.raw}
		for k, v := range base {
			m[k] = v
		}
		cfg, err := config.Load(env(m))
		if c.wantErr {
			if err == nil {
				t.Errorf("PULSIX_AUTH_RATE_LIMIT=%q: expected an error", c.raw)
				continue
			}
			if !strings.Contains(err.Error(), "PULSIX_AUTH_RATE_LIMIT") {
				t.Errorf("PULSIX_AUTH_RATE_LIMIT=%q: error does not name the variable: %v", c.raw, err)
			}
			continue
		}
		if err != nil || cfg.AuthRateLimit != c.want {
			t.Errorf("PULSIX_AUTH_RATE_LIMIT=%q: got %d, %v; want %d", c.raw, cfg.AuthRateLimit, err, c.want)
		}
	}
}

// TestScheduleTick: PULSIX_SCHEDULE_TICK drives the schedule ticker; the
// default is 15s and anything below 5s is refused (spec §2 "Ticker").
func TestScheduleTick(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cases := []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: 15 * time.Second},
		{raw: "30s", want: 30 * time.Second},
		{raw: "5s", want: 5 * time.Second},
		{raw: "4s", wantErr: true},
		{raw: "0", wantErr: true},
		{raw: "soon", wantErr: true},
	}
	for _, c := range cases {
		m := map[string]string{"PULSIX_SCHEDULE_TICK": c.raw}
		for k, v := range base {
			m[k] = v
		}
		cfg, err := config.Load(env(m))
		if c.wantErr {
			if err == nil {
				t.Errorf("PULSIX_SCHEDULE_TICK=%q: expected an error", c.raw)
			}
			continue
		}
		if err != nil || cfg.ScheduleTick != c.want {
			t.Errorf("PULSIX_SCHEDULE_TICK=%q: got %v, %v; want %v", c.raw, cfg.ScheduleTick, err, c.want)
		}
	}
}

// TestTrustedProxies: a comma-separated CIDR list, empty by default.
func TestTrustedProxies(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cfg, err := config.Load(env(base))
	if err != nil || len(cfg.TrustedProxies) != 0 {
		t.Fatalf("default: %v, %v", cfg.TrustedProxies, err)
	}
	base["PULSIX_TRUSTED_PROXIES"] = "172.16.0.0/12, 10.0.0.5"
	cfg, err = config.Load(env(base))
	if err != nil || len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[1].String() != "10.0.0.5/32" {
		t.Fatalf("parsed: %v, %v", cfg.TrustedProxies, err)
	}
	base["PULSIX_TRUSTED_PROXIES"] = "10.0.0.0/33"
	if _, err := config.Load(env(base)); err == nil {
		t.Fatal("an invalid CIDR must be refused")
	}
}

// TestGRPCPublicAddr: the address remote workers dial defaults to the
// public URL's host with the gRPC port, and only exists with a listener.
func TestGRPCPublicAddr(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cfg, err := config.Load(env(base))
	if err != nil || cfg.GRPCPublicAddr != "" {
		t.Fatalf("disabled endpoint: %q, %v", cfg.GRPCPublicAddr, err)
	}
	base["PULSIX_GRPC_LISTEN"] = ":8444"
	cfg, err = config.Load(env(base))
	if err != nil || cfg.GRPCPublicAddr != "pulsix.example.test:8444" {
		t.Fatalf("default: %q, %v", cfg.GRPCPublicAddr, err)
	}
	base["PULSIX_GRPC_PUBLIC_ADDR"] = "workers.example.test:443"
	if cfg, err = config.Load(env(base)); err != nil || cfg.GRPCPublicAddr != "workers.example.test:443" {
		t.Fatalf("override: %q, %v", cfg.GRPCPublicAddr, err)
	}
	base["PULSIX_GRPC_PUBLIC_ADDR"] = "no-port"
	if _, err := config.Load(env(base)); err == nil {
		t.Fatal("an address without a port must be refused")
	}
}

// TestGRPCPublicAddrValidation: an explicit PULSIX_GRPC_PUBLIC_ADDR must be
// host:port with a non-empty host, and every validation failure names the
// variable the operator actually set wrong (backlog 2.66).
func TestGRPCPublicAddrValidation(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
		"PULSIX_GRPC_LISTEN":  ":8444",
	}
	cases := []struct {
		name      string
		env       map[string]string
		wantAddr  string
		wantErrIn []string // substrings the error must contain
		noErrIn   []string // substrings the error must not contain
	}{
		{
			name:     "valid host:port",
			env:      map[string]string{"PULSIX_GRPC_PUBLIC_ADDR": "workers.example.test:443"},
			wantAddr: "workers.example.test:443",
		},
		{
			name:      "bare port is refused naming the variable and asking for a host",
			env:       map[string]string{"PULSIX_GRPC_PUBLIC_ADDR": ":443"},
			wantErrIn: []string{"PULSIX_GRPC_PUBLIC_ADDR", "host"},
		},
		{
			name:      "missing port is refused naming the variable",
			env:       map[string]string{"PULSIX_GRPC_PUBLIC_ADDR": "no-port"},
			wantErrIn: []string{"PULSIX_GRPC_PUBLIC_ADDR"},
		},
		{
			name:      "a listener without a port blames PULSIX_GRPC_LISTEN, not the public addr",
			env:       map[string]string{"PULSIX_GRPC_LISTEN": "8444"},
			wantErrIn: []string{"PULSIX_GRPC_LISTEN"},
			noErrIn:   []string{"PULSIX_GRPC_PUBLIC_ADDR"},
		},
	}
	for _, c := range cases {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for k, v := range c.env {
			m[k] = v
		}
		cfg, err := config.Load(env(m))
		if len(c.wantErrIn) == 0 {
			if err != nil || cfg.GRPCPublicAddr != c.wantAddr {
				t.Errorf("%s: got %q, %v; want %q", c.name, cfg.GRPCPublicAddr, err, c.wantAddr)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: expected an error", c.name)
			continue
		}
		for _, sub := range c.wantErrIn {
			if !strings.Contains(err.Error(), sub) {
				t.Errorf("%s: error %q does not name %q", c.name, err, sub)
			}
		}
		for _, sub := range c.noErrIn {
			if strings.Contains(err.Error(), sub) {
				t.Errorf("%s: error %q must not name %q", c.name, err, sub)
			}
		}
	}
}

// TestNotifyAllowCIDRs: a comma-separated CIDR list, empty by default.
func TestNotifyAllowCIDRs(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cfg, err := config.Load(env(base))
	if err != nil || len(cfg.NotifyAllowCIDRs) != 0 {
		t.Fatalf("default: %v, %v", cfg.NotifyAllowCIDRs, err)
	}
	base["PULSIX_NOTIFY_ALLOW_CIDRS"] = "127.0.0.0/8, ::1"
	cfg, err = config.Load(env(base))
	if err != nil || len(cfg.NotifyAllowCIDRs) != 2 || cfg.NotifyAllowCIDRs[1].String() != "::1/128" {
		t.Fatalf("parsed: %v, %v", cfg.NotifyAllowCIDRs, err)
	}
	base["PULSIX_NOTIFY_ALLOW_CIDRS"] = "localhost"
	if _, err := config.Load(env(base)); err == nil || !strings.Contains(err.Error(), "PULSIX_NOTIFY_ALLOW_CIDRS") {
		t.Fatalf("a host name must be refused naming the variable, got %v", err)
	}
}

// TestProbeDenyCIDRs: a comma-separated CIDR list, empty by default; an
// invalid entry fails start-up with an error naming the variable and the
// entry.
func TestProbeDenyCIDRs(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cfg, err := config.Load(env(base))
	if err != nil || len(cfg.ProbeDenyCIDRs) != 0 {
		t.Fatalf("default: %v, %v", cfg.ProbeDenyCIDRs, err)
	}
	base["PULSIX_PROBE_DENY_CIDRS"] = "172.18.0.0/16, fd00::/8"
	cfg, err = config.Load(env(base))
	if err != nil || len(cfg.ProbeDenyCIDRs) != 2 || cfg.ProbeDenyCIDRs[0].String() != "172.18.0.0/16" || cfg.ProbeDenyCIDRs[1].String() != "fd00::/8" {
		t.Fatalf("parsed: %v, %v", cfg.ProbeDenyCIDRs, err)
	}
	base["PULSIX_PROBE_DENY_CIDRS"] = "10.0.0.0/8, 10.1.2.300/32"
	_, err = config.Load(env(base))
	if err == nil || !strings.Contains(err.Error(), "PULSIX_PROBE_DENY_CIDRS") || !strings.Contains(err.Error(), "10.1.2.300/32") {
		t.Fatalf("an invalid entry must fail naming the variable and the entry, got %v", err)
	}
}

// TestNotifyNAT64Prefixes is backlog 2.76's config half. Only the six
// prefix lengths RFC 6052 §2.2 defines an address layout for are
// accepted: a length it says nothing about has no defined embedding, so
// Pulsix would be reading four octets out of an address and calling
// them a destination nobody encoded there — and then judging THAT
// instead of the one a dial reaches. Refusing at startup says so once,
// to the operator, instead of silently mis-checking every webhook.
func TestNotifyNAT64Prefixes(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@localhost:5432/db",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cfg, err := config.Load(env(base))
	if err != nil || len(cfg.NotifyNAT64Prefixes) != 0 {
		t.Fatalf("default: %v, %v", cfg.NotifyNAT64Prefixes, err)
	}
	base["PULSIX_NOTIFY_NAT64_PREFIXES"] = "2001:db8:122::/48, 64:ff9b:1::/96"
	cfg, err = config.Load(env(base))
	if err != nil || len(cfg.NotifyNAT64Prefixes) != 2 || cfg.NotifyNAT64Prefixes[0].String() != "2001:db8:122::/48" {
		t.Fatalf("parsed: %v, %v", cfg.NotifyNAT64Prefixes, err)
	}
	for _, bad := range []string{
		"2001:db8::/44",      // not one of the six lengths
		"10.0.0.0/8",         // IPv4 has no embedding to read
		"2001:db8:122::/129", // not a prefix at all
		"not-a-prefix",
	} {
		base["PULSIX_NOTIFY_NAT64_PREFIXES"] = bad
		if _, err := config.Load(env(base)); err == nil || !strings.Contains(err.Error(), "PULSIX_NOTIFY_NAT64_PREFIXES") {
			t.Fatalf("%q must be refused naming the variable, got %v", bad, err)
		}
	}
}

// TestItemExpiry: PULSIX_ITEM_EXPIRY is how long a check's item may stay
// silent, while its host keeps reporting, before it is forgotten; the
// default is 168h, 0 switches the expiry off, and anything else must be a
// Go duration of at least 48h — twice the longest check interval, so a
// check that reports once a day is never forgotten between two reports.
func TestItemExpiry(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cases := []struct {
		raw     string
		want    time.Duration
		wantErr bool
	}{
		{raw: "", want: 168 * time.Hour},
		{raw: "0", want: 0},
		{raw: "0s", want: 0},
		{raw: "48h", want: 48 * time.Hour},
		{raw: "72h", want: 72 * time.Hour},
		{raw: "47h", wantErr: true},
		{raw: "47h59m59s", wantErr: true},
		{raw: "1h", wantErr: true},
		{raw: "30m", wantErr: true},
		{raw: "-2h", wantErr: true},
		{raw: "a week", wantErr: true},
		{raw: "7", wantErr: true},
	}
	for _, c := range cases {
		m := map[string]string{"PULSIX_ITEM_EXPIRY": c.raw}
		for k, v := range base {
			m[k] = v
		}
		cfg, err := config.Load(env(m))
		if c.wantErr {
			if err == nil || !strings.Contains(err.Error(), "PULSIX_ITEM_EXPIRY") || !strings.Contains(err.Error(), "48h") {
				t.Errorf("PULSIX_ITEM_EXPIRY=%q: want an error naming the variable and its minimum, got %v", c.raw, err)
			}
			continue
		}
		if err != nil || cfg.ItemExpiry != c.want {
			t.Errorf("PULSIX_ITEM_EXPIRY=%q: got %v, %v; want %v", c.raw, cfg.ItemExpiry, err, c.want)
		}
	}
}

// TestMinItemExpiryCoversTheLongestCheckInterval pins the relation the
// minimum exists for: at least two of the longest check interval, so an
// item of a once-a-day check is never forgotten between two reports.
func TestMinItemExpiryCoversTheLongestCheckInterval(t *testing.T) {
	if config.MinItemExpiry < 2*checks.MaxInterval {
		t.Fatalf("MinItemExpiry = %v, want at least 2 × the longest check interval (%v)", config.MinItemExpiry, checks.MaxInterval)
	}
	if config.DefaultItemExpiry < config.MinItemExpiry {
		t.Fatalf("DefaultItemExpiry %v is below MinItemExpiry %v", config.DefaultItemExpiry, config.MinItemExpiry)
	}
}

func TestLoadPublicURLRule(t *testing.T) {
	load := func(raw string) error {
		_, err := config.Load(env(map[string]string{
			"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
			"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
			"PULSIX_PUBLIC_URL":   raw,
		}))
		return err
	}
	for _, ok := range []string{
		"https://pulsix.example.com",
		"https://pulsix.example.com/",
		"https://pulsix.example.com:8443/base",
		"http://10.0.0.5:8080",
		"http://[2001:db8::1]:8080",
		"https://host/a%20b",
	} {
		if err := load(ok); err != nil {
			t.Errorf("%q refused: %v", ok, err)
		}
	}
	for _, bad := range []string{
		"ftp://x", "HTTPS://x", "https://u:p@x", "https://x/?a=1", "https://x/#f",
		"https://x/;id", "https://x/$(id)", "https://x/a b", "https://x/a|b",
		"https://x/a&b", "https://x/`", "https://x/'q'", `https://x/"q"`,
		`https://x/\`, "https:///path", "https://x/[a]", "https://x/a]b", "https://x[1]/",
		"https://exämple.com", "http://:8080", "http://[::1", "http://[1.2.3.4]:80/",
	} {
		err := load(bad)
		if err == nil {
			t.Errorf("%q accepted", bad)
			continue
		}
		if !strings.Contains(err.Error(), "PULSIX_PUBLIC_URL") {
			t.Errorf("%q: error %q does not name the variable", bad, err)
		}
	}
	if err := load("HTTPS://x"); err == nil || !strings.Contains(err.Error(), "lower-case") {
		t.Errorf("upper-case scheme error should say lower-case, got %v", err)
	}
	if err := load("https://x/a b"); err == nil || !strings.Contains(err.Error(), `contains ' ' at byte 11`) {
		t.Errorf("offending character not named, got %v", err)
	}
}

func TestLoadPublicURLErrorHidesValueAndDecodesRunes(t *testing.T) {
	load := func(raw string) error {
		_, err := config.Load(env(map[string]string{
			"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
			"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
			"PULSIX_PUBLIC_URL":   raw,
		}))
		return err
	}
	if err := load("https://user:hunter2@host"); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error must not echo the value, got %v", err)
	}
	if err := load("https://exämple.com"); err == nil || !strings.Contains(err.Error(), `'ä'`) {
		t.Errorf("want the decoded rune named, got %v", err)
	}
}

// TestSampleRetention: PULSIX_SAMPLE_RETENTION is the instance maximum for
// keeping measurements (backlog 3.15): a whole number of days from 7 to
// 365, default 90 — today's fixed value, so nothing changes without the
// variable. Anything else fails the start with a message naming the
// variable and its bounds.
func TestSampleRetention(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	cases := []struct {
		raw     string
		want    int
		wantErr bool
	}{
		{raw: "", want: 90},
		{raw: "7", want: 7},
		{raw: "30", want: 30},
		{raw: "90", want: 90},
		{raw: "365", want: 365},
		{raw: "6", wantErr: true},
		{raw: "366", wantErr: true},
		{raw: "0", wantErr: true},
		{raw: "-30", wantErr: true},
		{raw: "30d", wantErr: true},
		{raw: "720h", wantErr: true},
		{raw: "30.5", wantErr: true},
		{raw: " 30", wantErr: true},
		{raw: "ninety", wantErr: true},
	}
	for _, c := range cases {
		m := map[string]string{"PULSIX_SAMPLE_RETENTION": c.raw}
		for k, v := range base {
			m[k] = v
		}
		cfg, err := config.Load(env(m))
		if c.wantErr {
			if err == nil || !strings.Contains(err.Error(), "PULSIX_SAMPLE_RETENTION") ||
				!strings.Contains(err.Error(), "7") || !strings.Contains(err.Error(), "365") {
				t.Errorf("PULSIX_SAMPLE_RETENTION=%q: want an error naming the variable and its bounds, got %v", c.raw, err)
			}
			continue
		}
		if err != nil || cfg.SampleRetentionDays != c.want || cfg.RetentionMaxDays() != c.want {
			t.Errorf("PULSIX_SAMPLE_RETENTION=%q: got %d (max %d), %v; want %d", c.raw, cfg.SampleRetentionDays, cfg.RetentionMaxDays(), err, c.want)
		}
		// SampleRetentionSet tells a configured value from the default, so
		// a restore can say it fell back to 90 days.
		if want := c.raw != ""; cfg.SampleRetentionSet != want {
			t.Errorf("PULSIX_SAMPLE_RETENTION=%q: SampleRetentionSet = %v, want %v", c.raw, cfg.SampleRetentionSet, want)
		}
	}
}

// TestRetentionMaxDaysDefaultsAZeroConfig: a Config built by hand (tests
// do, Load never leaves it zero) still gets today's 90 days instead of a
// zero maximum that would delete everything.
func TestRetentionMaxDaysDefaultsAZeroConfig(t *testing.T) {
	if config.DefaultSampleRetentionDays != 90 {
		t.Fatalf("DefaultSampleRetentionDays = %d, want 90 (today's value)", config.DefaultSampleRetentionDays)
	}
	if got := (config.Config{}).RetentionMaxDays(); got != config.DefaultSampleRetentionDays {
		t.Fatalf("zero Config RetentionMaxDays = %d, want %d", got, config.DefaultSampleRetentionDays)
	}
	if got := (config.Config{SampleRetentionDays: 30}).RetentionMaxDays(); got != 30 {
		t.Fatalf("RetentionMaxDays = %d, want 30", got)
	}
}

// TestMFAOptional: PULSIX_MFA_OPTIONAL makes the second factor optional for
// demo and test instances. It is off by default, parsed like every other
// boolean PULSIX_ variable, and an unreadable value fails start-up.
func TestMFAOptional(t *testing.T) {
	cases := []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: false},
		{raw: "1", want: true},
		{raw: "true", want: true},
		{raw: "TRUE", want: true},
		{raw: "0", want: false},
		{raw: "false", want: false},
		{raw: "yes", wantErr: true},
		{raw: "on", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			m := map[string]string{
				"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
				"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
				"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
				"PULSIX_MFA_OPTIONAL": tc.raw,
			}
			cfg, err := config.Load(env(m))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("PULSIX_MFA_OPTIONAL=%q must fail", tc.raw)
				}
				if !strings.Contains(err.Error(), "PULSIX_MFA_OPTIONAL") {
					t.Errorf("error %q does not name the variable", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.MFAOptional != tc.want {
				t.Errorf("MFAOptional = %v, want %v", cfg.MFAOptional, tc.want)
			}
		})
	}
}

// TestProbeWriteMethods: PULSIX_PROBE_WRITE_METHODS lets the synthetic
// http check send POST, PUT, PATCH, DELETE and a body (backlog 3.84). It
// is off by default, parsed like every other boolean PULSIX_ variable, and
// an unreadable value fails start-up naming it.
func TestProbeWriteMethods(t *testing.T) {
	cases := []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: false},
		{raw: "true", want: true},
		{raw: "1", want: true},
		{raw: "false", want: false},
		{raw: "on", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			cfg, err := config.Load(env(map[string]string{
				"PULSIX_DATABASE_URL":        "postgres://u:p@db/pulsix",
				"PULSIX_MASTER_KEY":          strings.Repeat("ab", 32),
				"PULSIX_PUBLIC_URL":          "https://pulsix.example.test",
				"PULSIX_PROBE_WRITE_METHODS": tc.raw,
			}))
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "PULSIX_PROBE_WRITE_METHODS") {
					t.Fatalf("PULSIX_PROBE_WRITE_METHODS=%q: err = %v, want one naming the variable", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.ProbeWriteMethods != tc.want {
				t.Errorf("ProbeWriteMethods = %v, want %v", cfg.ProbeWriteMethods, tc.want)
			}
		})
	}
}

// TestPush: PULSIX_PUSH turns browser push off for the installation
// (backlog 4.44c R13). It is on by default and takes on/off as well as
// the booleans; an unreadable value fails start-up naming it.
func TestPush(t *testing.T) {
	for _, tc := range []struct {
		raw     string
		want    bool
		wantErr bool
	}{
		{raw: "", want: true}, {raw: "on", want: true}, {raw: "1", want: true}, {raw: "true", want: true},
		{raw: "off", want: false}, {raw: "OFF", want: false}, {raw: "0", want: false}, {raw: "false", want: false},
		{raw: "maybe", wantErr: true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			cfg, err := config.Load(env(map[string]string{
				"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
				"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
				"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
				"PULSIX_PUSH":         tc.raw,
			}))
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "PULSIX_PUSH") {
					t.Fatalf("PULSIX_PUSH=%q: %v, want an error naming it", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Push != tc.want {
				t.Errorf("Push = %v, want %v", cfg.Push, tc.want)
			}
		})
	}
}

// TestPushExtraHosts: PULSIX_PUSH_EXTRA_HOSTS names further push services
// (backlog 4.44c fix round 1, F2): hosts or *.domains, comma separated; a
// URL, a port or a bare wildcard fails start-up naming the variable.
func TestPushExtraHosts(t *testing.T) {
	base := map[string]string{
		"PULSIX_DATABASE_URL": "postgres://u:p@db/pulsix",
		"PULSIX_MASTER_KEY":   strings.Repeat("ab", 32),
		"PULSIX_PUBLIC_URL":   "https://pulsix.example.test",
	}
	base["PULSIX_PUSH_EXTRA_HOSTS"] = " Push.Example.org , *.ntfy.example.net,"
	cfg, err := config.Load(env(base))
	if err != nil || strings.Join(cfg.PushExtraHosts, "|") != "Push.Example.org|*.ntfy.example.net" {
		t.Fatalf("hosts %v, %v", cfg.PushExtraHosts, err)
	}
	for _, bad := range []string{"https://push.example.org", "push.example.org:443", "*", "localhost", "push.examp\u0130e.org"} {
		base["PULSIX_PUSH_EXTRA_HOSTS"] = bad
		if _, err := config.Load(env(base)); err == nil || !strings.Contains(err.Error(), "PULSIX_PUSH_EXTRA_HOSTS") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}
