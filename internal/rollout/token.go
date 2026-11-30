package rollout

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/google/uuid"
)

// enc is unpadded base64url, strict so no two strings decode alike.
var enc = base64.RawURLEncoding.Strict()

// linkMACLen is how much of the link MAC the URL carries: 128 bits.
const linkMACLen = 16

// linkKey derives the link MAC key from the master key, so the link
// secret needs no storage (plan R2).
func linkKey(master [32]byte) [32]byte {
	m := hmac.New(sha256.New, master[:])
	m.Write([]byte("pulsix rollout link v1"))
	var k [32]byte
	copy(k[:], m.Sum(nil))
	return k
}

// linkMAC is the MAC a link's URL token carries.
func (s *Service) linkMAC(id uuid.UUID) []byte {
	m := hmac.New(sha256.New, s.key[:])
	m.Write(id[:])
	return m.Sum(nil)[:linkMACLen]
}

// LinkToken is the path segment of a link's URL: the link id and its MAC.
func (s *Service) LinkToken(id uuid.UUID) string {
	return enc.EncodeToString(append(id[:len(id):len(id)], s.linkMAC(id)...))
}

// LinkURL is the URL a link is handed out as.
func (s *Service) LinkURL(id uuid.UUID) string {
	return s.endpoint.BaseURL + "/rollout/l/" + s.LinkToken(id)
}

// parseLinkToken returns the link id a well-formed token with a valid MAC
// names; anything else is ErrRefused.
func (s *Service) parseLinkToken(token string) (uuid.UUID, error) {
	raw, err := enc.DecodeString(token)
	if err != nil || len(raw) != 16+linkMACLen {
		return uuid.Nil, ErrRefused
	}
	var id uuid.UUID
	copy(id[:], raw[:16])
	if subtle.ConstantTimeCompare(raw[16:], s.linkMAC(id)) != 1 {
		return uuid.Nil, ErrRefused
	}
	return id, nil
}

// codePrefix names a pairing code.
const codePrefix = "pxp1_"

// newCode draws a pairing code and its stored hash.
func newCode(r io.Reader) (code string, hash []byte, err error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(r, b); err != nil {
		return "", nil, fmt.Errorf("draw pairing code: %w", err)
	}
	code = codePrefix + enc.EncodeToString(b)
	sum := sha256.Sum256([]byte(code))
	return code, sum[:], nil
}

// codeHash is the stored hash of a presented code; a code of the wrong
// shape is refused before any lookup.
func codeHash(code string) ([]byte, error) {
	code = strings.TrimSpace(code)
	body, ok := strings.CutPrefix(code, codePrefix)
	if !ok {
		return nil, ErrRefused
	}
	if raw, err := enc.DecodeString(body); err != nil || len(raw) != 32 {
		return nil, ErrRefused
	}
	sum := sha256.Sum256([]byte(code))
	return sum[:], nil
}

// Fingerprint renders a CA pin the way the pairing calls and the agent
// URL carry it: lower-case hex.
func Fingerprint(pin [32]byte) string { return hex.EncodeToString(pin[:]) }

// AgentURL is the URL the "Connect this device" button opens, and the
// connect string (plan R4): pulsix-agent://enroll with the rollout base
// URL, the pairing code, the agent address and the CA fingerprint.
func AgentURL(baseURL, code, agentAddress, caFingerprint string) string {
	q := url.Values{}
	q.Set("v", "1")
	q.Set("url", baseURL)
	q.Set("code", code)
	q.Set("agent", agentAddress)
	q.Set("ca", caFingerprint)
	return "pulsix-agent://enroll?" + q.Encode()
}
