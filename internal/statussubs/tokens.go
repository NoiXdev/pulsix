package statussubs

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"

	"github.com/google/uuid"
)

// enc is unpadded base64url, strict so no two strings decode alike.
var enc = base64.RawURLEncoding.Strict()

// keyInfo names the subscription key among those derived from the master
// key.
const keyInfo = "pulsix status subscriptions v1"

// Keys derives the subscription links' tokens (plan R2). No token is ever
// stored: the database keeps SHA-256 of each, and the dispatcher derives a
// token again when it writes a mail.
type Keys struct{ key []byte }

// DeriveKeys derives the subscription key from the master key.
func DeriveKeys(master [32]byte) Keys {
	key, err := hkdf.Key(sha256.New, master[:], nil, keyInfo, 32)
	if err != nil {
		// Only a malformed length or hash can fail, and both are constants.
		panic(fmt.Sprintf("derive subscription key: %v", err))
	}
	return Keys{key: key}
}

func (k Keys) mac(parts ...[]byte) string {
	m := hmac.New(sha256.New, k.key)
	for _, p := range parts {
		m.Write(p)
	}
	return enc.EncodeToString(m.Sum(nil))
}

// ConfirmToken is the confirmation link's token of the subscriber id with
// the nonce of its newest confirmation mail.
func (k Keys) ConfirmToken(id uuid.UUID, nonce []byte) string {
	return k.mac([]byte("confirm"), id[:], nonce)
}

// UnsubscribeToken is the unsubscribe link's token of the subscriber id:
// the id and its MAC, so a forged token is refused without a database read
// (fix round 1, I2).
func (k Keys) UnsubscribeToken(id uuid.UUID) string {
	return enc.EncodeToString(append(id[:len(id):len(id)], k.unsubscribeMAC(id)...))
}

func (k Keys) unsubscribeMAC(id uuid.UUID) []byte {
	m := hmac.New(sha256.New, k.key)
	m.Write([]byte("unsubscribe"))
	m.Write(id[:])
	return m.Sum(nil)
}

// UnsubscribeID is the subscriber an unsubscribe token names when its MAC
// verifies (compared in constant time); ok is false for anything else.
func (k Keys) UnsubscribeID(token string) (uuid.UUID, bool) {
	raw, err := enc.DecodeString(token)
	if err != nil || len(raw) != unsubscribeLen || len(k.key) == 0 {
		return uuid.Nil, false
	}
	var id uuid.UUID
	copy(id[:], raw[:16])
	if !hmac.Equal(raw[16:], k.unsubscribeMAC(id)) {
		return uuid.Nil, false
	}
	return id, true
}

// unsubscribeLen is an unsubscribe token's size: the id and its MAC.
const unsubscribeLen = 16 + sha256.Size

// HashToken is what the database keeps of a token: SHA-256 of its bytes
// (32 for a confirmation token, 48 for an unsubscribe token). ok is false
// for anything that is not a well-formed token, which then never reaches
// the database.
func HashToken(token string) (hash []byte, ok bool) {
	raw, err := enc.DecodeString(token)
	if err != nil || (len(raw) != sha256.Size && len(raw) != unsubscribeLen) {
		return nil, false
	}
	sum := sha256.Sum256(raw)
	return sum[:], true
}
