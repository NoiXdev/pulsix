package publicweb

import (
	"crypto/tls"
	"fmt"
	"os"
	"sync"
	"time"
)

// CertCheckInterval is how often, at most, a handshake looks at the
// certificate files again (fix round 1, finding 8): the stat calls stay
// off almost every handshake of a public port.
const CertCheckInterval = 5 * time.Second

// CertReloader serves a public listener's certificate from its files
// (PULSIX_ROLLOUT_TLS_CERT and _KEY, PULSIX_STATUS_TLS_CERT and _KEY) and
// reads them again when either file's modification time changed, at most
// every CertCheckInterval, so a renewed certificate is picked up without a
// restart. A renewal that
// cannot be read keeps the certificate served before it, and is not parsed
// again until one of the files changes once more (a half-written renewal
// costs one parse, not one per handshake).
type CertReloader struct {
	certFile, keyFile string
	now               func() time.Time
	mu                sync.Mutex
	cert              *tls.Certificate
	// certMod and keyMod are the modification times last tried, loaded
	// or not; checked is when the files were last looked at.
	certMod, keyMod time.Time
	checked         time.Time
	// loads counts the parses, for the tests.
	loads int
}

// NewCertReloader loads the pair once; a pair that cannot be loaded is an
// error, so the manager refuses to start with it.
func NewCertReloader(certFile, keyFile string) (*CertReloader, error) {
	r := &CertReloader{certFile: certFile, keyFile: keyFile, now: time.Now}
	r.mu.Lock()
	defer r.mu.Unlock()
	cm, km, err := r.mods()
	if err != nil {
		return nil, err
	}
	if err := r.load(cm, km); err != nil {
		return nil, err
	}
	r.checked = r.now()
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
	now := r.now()
	if now.Sub(r.checked) < CertCheckInterval {
		return r.cert, nil
	}
	r.checked = now
	cm, km, err := r.mods()
	if err == nil && (!cm.Equal(r.certMod) || !km.Equal(r.keyMod)) {
		_ = r.load(cm, km) // a broken renewal keeps the served certificate
	}
	return r.cert, nil
}

// load parses the pair and records the modification times it tried, so a
// failed pair is not tried again until a file changes.
func (r *CertReloader) load(certMod, keyMod time.Time) error {
	r.certMod, r.keyMod = certMod, keyMod
	r.loads++
	cert, err := tls.LoadX509KeyPair(r.certFile, r.keyFile)
	if err != nil {
		return fmt.Errorf("load the listener's certificate: %w", err)
	}
	r.cert = &cert
	return nil
}

func (r *CertReloader) mods() (cert, key time.Time, err error) {
	ci, err := os.Stat(r.certFile)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("read the certificate file: %w", err)
	}
	ki, err := os.Stat(r.keyFile)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("read the key file: %w", err)
	}
	return ci.ModTime(), ki.ModTime(), nil
}
