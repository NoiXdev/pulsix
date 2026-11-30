package webpush

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"
)

// tokenLifetime is how long a VAPID token is valid; RFC 8292 §2 allows
// at most 24 hours.
const tokenLifetime = 12 * time.Hour

// Keys is the application server's VAPID key pair (RFC 8292): one P-256
// pair per installation, whose public half every browser subscription is
// bound to.
type Keys struct{ priv *ecdsa.PrivateKey }

// GenerateKeys draws a new pair from rnd.
func GenerateKeys(rnd io.Reader) (Keys, error) {
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rnd)
	if err != nil {
		return Keys{}, fmt.Errorf("generate the push key pair: %w", err)
	}
	return Keys{priv: priv}, nil
}

// KeysFromPrivate rebuilds a pair from its 32-byte private scalar.
func KeysFromPrivate(b []byte) (Keys, error) {
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), b)
	if err != nil {
		return Keys{}, fmt.Errorf("parse the push private key: %w", err)
	}
	return Keys{priv: priv}, nil
}

// PrivateBytes is the private scalar, for sealing.
func (k Keys) PrivateBytes() ([]byte, error) { return k.priv.Bytes() }

// PublicKey is the uncompressed public point (65 bytes): the browser's
// applicationServerKey.
func (k Keys) PublicKey() []byte {
	b, err := k.priv.PublicKey.Bytes()
	if err != nil {
		// A key parsed or generated on P-256 always encodes.
		panic(err)
	}
	return b
}

// header is the Authorization header for a request to endpoint (RFC 8292
// §3): a JWT signed with ES256 whose audience is the push service's
// origin, valid for tokenLifetime from now, naming sub as the contact.
func (k Keys) header(endpoint, sub string, now time.Time) (string, error) {
	aud, err := audience(endpoint)
	if err != nil {
		return "", err
	}
	claims, err := json.Marshal(struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub,omitempty"`
	}{aud, now.Add(tokenLifetime).Unix(), sub})
	if err != nil {
		return "", err
	}
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + enc.EncodeToString(claims)
	digest := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, k.priv, digest[:])
	if err != nil {
		return "", fmt.Errorf("sign the push token: %w", err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return "vapid t=" + signing + "." + enc.EncodeToString(sig) + ", k=" + enc.EncodeToString(k.PublicKey()), nil
}

// audience is the endpoint's origin as a browser serialises it (RFC 6454):
// scheme and host in lower case, the port only when it is not the
// scheme's default (fix round 1, F10). It never names the path.
func audience(endpoint string) (string, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "", errors.New("endpoint is not an absolute URL")
	}
	scheme, host, port := strings.ToLower(u.Scheme), strings.ToLower(u.Hostname()), u.Port()
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	if port == "" || (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		return scheme + "://" + host, nil
	}
	return scheme + "://" + host + ":" + port, nil
}
