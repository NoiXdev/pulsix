package postgres

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/noixdev/pulsix/internal/agent/checks/plugins/internal/testpki"
)

// plantClientFiles writes a valid client certificate, key and root CA under
// home/.postgresql, where pgx looks for them by default.
func plantClientFiles(t *testing.T, home string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "planted"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(home, ".postgresql")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	for name, data := range map[string][]byte{
		"postgresql.crt": certPEM,
		"root.crt":       certPEM,
		"postgresql.key": pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// hostileEnv plants every environment variable libpq and pgx read, so a
// config that depended on any of them would differ from the baseline.
func hostileEnv(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".pgpass"), []byte("*:*:*:*:from-pgpass\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plantClientFiles(t, home)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("APPDATA", home)
	for k, v := range map[string]string{
		"PGHOST": "env-host", "PGPORT": "1", "PGDATABASE": "env-db", "PGUSER": "env-user",
		"PGPASSWORD": "env-pass", "PGPASSFILE": filepath.Join(home, ".pgpass"), "PGAPPNAME": "env-app",
		"PGCONNECT_TIMEOUT": "99", "PGSSLMODE": "verify-full", "PGSSLKEY": "/nope.key", "PGSSLCERT": "/nope.crt",
		"PGSSLCERTMODE": "require", "PGSSLSNI": "0",
		"PGSSLROOTCERT": "/nope.pem", "PGSSLPASSWORD": "x", "PGSSLNEGOTIATION": "direct",
		"PGTARGETSESSIONATTRS": "read-write", "PGTZ": "Mars/Olympus", "PGOPTIONS": "-c work_mem=1",
		"PGMINPROTOCOLVERSION": "3.2", "PGMAXPROTOCOLVERSION": "3.2", "PGCHANNELBINDING": "require",
		"PGREQUIREAUTH": "scram-sha-256",
	} {
		t.Setenv(k, v)
	}
}

func baseSettings() connSettings {
	return connSettings{host: "db.internal", port: "5433", user: "mon", password: "pw", database: "app", sslmode: "prefer"}
}

func TestBuildConfigIgnoresTheAgentsEnvironment(t *testing.T) {
	cases := []connSettings{
		baseSettings(),
		{host: "/var/run/postgresql", port: "5432", user: "mon", database: "postgres", sslmode: "prefer"},
		{host: "db", port: "5432", user: "mon", database: "postgres", sslmode: "disable"},
		{host: "db", port: "5432", user: "mon", database: "postgres", sslmode: "require"},
	}
	// Every clean baseline is built before the environment is planted.
	clean := make([]*pgx.ConnConfig, len(cases))
	for i, s := range cases {
		c, err := buildConfig(s)
		if err != nil {
			t.Fatal(err)
		}
		clean[i] = c
	}
	hostileEnv(t)
	for i, s := range cases {
		hostile, err := buildConfig(s)
		if err != nil {
			t.Fatalf("with environment: %v", err)
		}
		c, h := clean[i].Config, hostile.Config
		if c.Host != h.Host || c.Port != h.Port || c.User != h.User || c.Password != h.Password || c.Database != h.Database ||
			c.ConnectTimeout != h.ConnectTimeout || len(c.Fallbacks) != len(h.Fallbacks) ||
			c.RequireAuth != h.RequireAuth || c.ChannelBinding != h.ChannelBinding ||
			c.MinProtocolVersion != h.MinProtocolVersion || c.MaxProtocolVersion != h.MaxProtocolVersion ||
			(c.TLSConfig == nil) != (h.TLSConfig == nil) || (c.ValidateConnect == nil) != (h.ValidateConnect == nil) ||
			c.SSLNegotiation != h.SSLNegotiation || c.SSLCertMode != h.SSLCertMode {
			t.Errorf("%+v:\nclean   %+v\nhostile %+v", s, c, h)
		}
		if c.TLSConfig != nil && (c.TLSConfig.InsecureSkipVerify != h.TLSConfig.InsecureSkipVerify || c.TLSConfig.RootCAs != nil || h.TLSConfig.RootCAs != nil || len(h.TLSConfig.Certificates) != 0) {
			t.Errorf("TLS differs: %+v vs %+v", c.TLSConfig, h.TLSConfig)
		}
		if len(h.RuntimeParams) != 2 || h.RuntimeParams["application_name"] != "pulsix-agent" || h.RuntimeParams["statement_timeout"] != "5000" {
			t.Errorf("runtime params = %v", h.RuntimeParams)
		}
		if h.Host != s.host || h.User != s.user || h.Password != s.password || h.Database != s.database {
			t.Errorf("settings not applied: %+v", h)
		}
	}
}

func TestBuildConfigQuotesEveryValue(t *testing.T) {
	// Values that would inject another keyword or end the quoting.
	nasty := `x' sslmode=disable host=evil \ y`
	s := connSettings{host: "h", port: "5432", user: nasty, password: nasty, database: nasty, sslmode: "prefer"}
	cfg, err := buildConfig(s)
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.Config
	if c.User != nasty || c.Password != nasty || c.Database != nasty || c.Host != "h" {
		t.Fatalf("value did not round-trip: %+v", c)
	}
	if c.TLSConfig == nil {
		t.Fatal("sslmode was overridden by an injected keyword")
	}
}

func TestBuildConfigNeverSurfacesTheValues(t *testing.T) {
	// An unreadable CA file makes ParseConfig fail; the error must not
	// reach anything the caller reports.
	s := baseSettings()
	s.sslmode = "verify-full"
	s.sslrootcert = "/nonexistent/" + plantedHost + ".pem"
	_, err := buildConfig(s)
	if err == nil {
		t.Fatal("expected an error")
	}
	if err.Error() != "invalid connection settings" {
		t.Fatalf("buildConfig error = %q, want the fixed text", err)
	}
}

func TestSSLModes(t *testing.T) {
	for mode, wantTLS := range map[string]bool{"disable": false, "prefer": true, "require": true, "verify-ca": true, "verify-full": true} {
		s := baseSettings()
		s.sslmode = mode
		cfg, err := buildConfig(s)
		if err != nil {
			t.Fatalf("%s: %v", mode, err)
		}
		if (cfg.TLSConfig != nil) != wantTLS {
			t.Errorf("%s: TLS = %v", mode, cfg.TLSConfig != nil)
		}
	}
	s := baseSettings()
	s.sslmode = "verify-full"
	cfg, _ := buildConfig(s)
	if cfg.TLSConfig.InsecureSkipVerify || cfg.TLSConfig.ServerName != "db.internal" {
		t.Errorf("verify-full does not verify: %+v", cfg.TLSConfig)
	}
}

func TestBuildConfigClientCert(t *testing.T) {
	dir := t.TempDir()
	ca := testpki.NewCA(t)
	client := ca.Client(t, "mon")
	s := baseSettings()
	s.sslmode = "verify-full"
	s.sslrootcert = testpki.Write(t, dir, "ca.pem", ca.PEM, 0o644)
	s.sslcert = testpki.Write(t, dir, "c.pem", client.CertPEM, 0o644)
	s.sslkey = testpki.Write(t, dir, "c.key", client.KeyPEM, 0o600)
	// The environment must not replace the files the secret names.
	hostileEnv(t)
	cfg, err := buildConfig(s)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.TLSConfig == nil || cfg.SSLCertMode != "allow" {
		t.Fatalf("client certificate not configured: %+v", cfg.TLSConfig)
	}
	if !cfg.TLSConfig.RootCAs.Equal(ca.Pool()) {
		t.Error("the CA file did not become the root pool")
	}
	// Since pgx 5.13 the files are read on each TLS certificate request, not
	// into TLSConfig.Certificates, so the test asks a server what it got.
	if !bytes.Equal(presentedClientCert(t, cfg, ca.Server(t, "db.internal")), client.TLS(t).Certificate[0]) {
		t.Error("a different certificate was presented")
	}
}

// presentedClientCert connects cfg to an in-process server that answers the
// SSLRequest, completes a TLS handshake with srv's certificate while asking
// for any client certificate, and hangs up. It returns the leaf certificate
// the client presented (nil when none).
func presentedClientCert(t *testing.T, cfg *pgx.ConnConfig, srv testpki.Pair) []byte {
	t.Helper()
	serverTLS := &tls.Config{Certificates: []tls.Certificate{srv.TLS(t)}, ClientAuth: tls.RequestClientCert}
	got := make(chan []byte, 1)
	cfg.LookupFunc = func(_ context.Context, host string) ([]string, error) { return []string{host}, nil }
	cfg.DialFunc = func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			var sslRequest [8]byte
			if _, err := io.ReadFull(server, sslRequest[:]); err != nil {
				got <- nil
				return
			}
			if _, err := server.Write([]byte{'S'}); err != nil {
				got <- nil
				return
			}
			conn := tls.Server(server, serverTLS)
			if err := conn.Handshake(); err != nil {
				got <- nil
				return
			}
			var leaf []byte
			if peers := conn.ConnectionState().PeerCertificates; len(peers) > 0 {
				leaf = peers[0].Raw
			}
			got <- leaf
		}()
		return client, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// The server hangs up after the handshake, so the connection fails.
	if conn, err := pgconn.ConnectConfig(ctx, &cfg.Config); err == nil {
		_ = conn.Close(ctx)
	}
	select {
	case leaf := <-got:
		return leaf
	case <-ctx.Done():
		t.Fatal("the server never saw a handshake")
		return nil
	}
}

func TestBuildConfigIPv6HostWithAndWithoutBrackets(t *testing.T) {
	for _, host := range []string{"::1", "[::1]"} {
		cfg, err := buildConfig(connSettings{host: host, port: "5432", user: "u", sslmode: "disable"})
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Host != "::1" {
			t.Errorf("host %q: pgx host %q, want ::1", host, cfg.Host)
		}
	}
}
