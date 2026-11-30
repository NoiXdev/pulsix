package rolloutweb

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// writePair writes a self-signed certificate for cn and its key.
func writePair(t *testing.T, dir, cn string, mod time.Time) (string, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: cn},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), DNSNames: []string{cn}}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kder, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certFile, keyFile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(certFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kder}), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{certFile, keyFile} {
		if err := os.Chtimes(f, mod, mod); err != nil {
			t.Fatal(err)
		}
	}
	return certFile, keyFile
}

func leafCN(t *testing.T, r *CertReloader) string {
	t.Helper()
	c, err := r.GetCertificate(nil)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		t.Fatal(err)
	}
	return leaf.Subject.CommonName
}

func TestCertReloaderPicksUpARenewal(t *testing.T) {
	dir := t.TempDir()
	certFile, keyFile := writePair(t, dir, "one.example", time.Now().Add(-time.Hour))
	r, err := NewCertReloader(certFile, keyFile)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r.now = func() time.Time { return now }
	if cn := leafCN(t, r); cn != "one.example" {
		t.Fatalf("cn = %q", cn)
	}
	if r.TLSConfig().MinVersion != 0x0303 {
		t.Fatal("TLS below 1.2 allowed")
	}
	writePair(t, dir, "two.example", time.Now())
	// Within the check interval the files are not looked at again.
	if cn := leafCN(t, r); cn != "one.example" {
		t.Fatalf("within the check interval cn = %q", cn)
	}
	now = now.Add(CertCheckInterval)
	if cn := leafCN(t, r); cn != "two.example" {
		t.Fatalf("after renewal cn = %q", cn)
	}
	// A broken renewal keeps the served certificate.
	if err := os.WriteFile(keyFile, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(keyFile, time.Now().Add(time.Minute), time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	now = now.Add(CertCheckInterval)
	if cn := leafCN(t, r); cn != "two.example" {
		t.Fatalf("after a broken renewal cn = %q", cn)
	}
	// The broken pair is not parsed again until a file changes.
	loads := r.loads
	now = now.Add(CertCheckInterval)
	leafCN(t, r)
	if r.loads != loads {
		t.Fatalf("a broken pair was parsed again: %d loads, want %d", r.loads, loads)
	}
}

func TestCertReloaderRefusesAMissingPair(t *testing.T) {
	if _, err := NewCertReloader(filepath.Join(t.TempDir(), "nope.pem"), "nope.key"); err == nil {
		t.Fatal("loaded a missing pair")
	}
}
