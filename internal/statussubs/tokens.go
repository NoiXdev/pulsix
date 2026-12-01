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

// UnsubscribeToken is the unsubscribe link's token of the subscriber id.
func (k Keys) UnsubscribeToken(id uuid.UUID) string {
	return k.mac([]byte("unsubscribe"), id[:])
}

// HashToken is what the database keeps of a token: SHA-256 of its 32
// bytes. ok is false for anything that is not a well-formed token, which
// then never reaches the database.
func HashToken(token string) (hash []byte, ok bool) {
	raw, err := enc.DecodeString(token)
	if err != nil || len(raw) != sha256.Size {
		return nil, false
	}
	sum := sha256.Sum256(raw)
	return sum[:], true
}
