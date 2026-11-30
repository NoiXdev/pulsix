package rolloutweb

import (
	"crypto/tls"
	"fmt"
	"os"
	"sync"
	"time"
)

// CertReloader serves the rollout listener's certificate from its files
// (PULSIX_ROLLOUT_TLS_CERT and _KEY) and reads them again when either
// file's modification time changes, so a renewed certificate is picked up
// without a restart. A renewal that cannot be read keeps the certificate
// served before it.
type CertReloader struct {
	certFile, keyFile string
	mu                sync.Mutex
	cert              *tls.Certificate
	certMod, keyMod   time.Time
}

// NewCertReloader loads the pair once; a pair that cannot be loaded is an
// error, so the manager refuses to start with it.
func NewCertReloader(certFile, keyFile string) (*CertReloader, error) {
	r := &CertReloader{certFile: certFile, keyFile: keyFile}
	if err := r.reload(); err != nil {
		return nil, err
	}
	return r, nil
}

// TLSConfig is the listener's configuration: TLS 1.2 or later, the
// certificate from GetCertificate.
func (r *CertReloader) TLSConfig() *tls.Config {
	return &tls.Config{MinVersion: tls.VersionTLS12, GetCertificate: r.GetCertificate}
}

// GetCertificate implements tls.Config.GetCertificate.
func (r *CertReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.changed() {
		_ = r.reloadLocked() // a broken renewal keeps the served certificate
	}
	return r.cert, nil
}

func (r *CertReloader) reload() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.reloadLocked()
}

func (r *CertReloader) reloadLocked() error {
	cm, km, err := r.mods()
	if err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("load the rollout listener's certificate: %w", err)
	}
	r.cert, r.certMod, r.keyMod = &cert, cm, km
	return nil
}

func (r *CertReloader) mods() (cert, key time.Time, err error) {
	ci, err := os.Stat(r.certFile)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("read PULSIX_ROLLOUT_TLS_CERT: %w", err)
	}
	ki, err := os.Stat(r.keyFile)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("read PULSIX_ROLLOUT_TLS_KEY: %w", err)
	}
	return ci.ModTime(), ki.ModTime(), nil
}

func (r *CertReloader) changed() bool {
	cm, km, err := r.mods()
	return err == nil && (!cm.Equal(r.certMod) || !km.Equal(r.keyMod))
}
