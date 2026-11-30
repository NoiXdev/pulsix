// Package webpush sends notifications to browsers (backlog 4.44c): the
// message encryption of RFC 8291 (aes128gcm, RFC 8188), the application
// server identification of RFC 8292 (VAPID) and one request to a push
// service with its answer classified. It knows nothing of Pulsix's
// tables; internal/browserpush keeps the keys and the subscriptions.
package webpush

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// recordSize is the one record a message is (RFC 8188 rs): the whole
// body fits one 4096-byte record, as RFC 8291 §4 asks.
const recordSize = 4096

// headerLen is salt (16), rs (4), idlen (1) and the server's key (65).
const headerLen = 16 + 4 + 1 + 65

// MaxPayload is the largest plaintext a message carries: one record less
// its padding delimiter and tag, within the 4096 bytes a push service
// must accept (RFC 8030 §7.2).
const MaxPayload = recordSize - headerLen - 1 - 16

// padBucket is the step plaintexts are padded to (fix round 1, F9): the
// push service sees the length of the bucket, not of the notification.
const padBucket = 256

// Encrypt seals plain for the browser whose subscription holds uaPublic
// (the 65-byte uncompressed P-256 point, "p256dh") and authSecret (16
// bytes, "auth"): a fresh key pair and salt from rnd, one record.
func Encrypt(plain, uaPublic, authSecret []byte, rnd io.Reader) ([]byte, error) {
	as, err := ecdh.P256().GenerateKey(rnd)
	if err != nil {
		return nil, fmt.Errorf("generate the message key: %w", err)
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rnd, salt); err != nil {
		return nil, fmt.Errorf("draw the salt: %w", err)
	}
	return encrypt(plain, uaPublic, authSecret, as, salt, padding(len(plain)))
}

// padding is how many zero bytes follow the delimiter so that the padded
// record plaintext fills a multiple of padBucket, never beyond one record.
func padding(n int) int {
	padded := (n + 1 + padBucket - 1) / padBucket * padBucket
	return min(padded, MaxPayload+1) - n - 1
}

// encrypt is Encrypt with the server's key, the salt and the padding
// given (RFC 8291 §3.3–3.4; the test vectors use no padding).
func encrypt(plain, uaPublic, authSecret []byte, as *ecdh.PrivateKey, salt []byte, pad int) ([]byte, error) {
	if len(plain) > MaxPayload {
		return nil, fmt.Errorf("payload of %d bytes exceeds %d", len(plain), MaxPayload)
	}
	ua, err := ecdh.P256().NewPublicKey(uaPublic)
	if err != nil {
		return nil, fmt.Errorf("the browser's key: %w", err)
	}
	asPublic := as.PublicKey().Bytes()
	cek, nonce, err := keys(as, ua, authSecret, salt, ua.Bytes(), asPublic)
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(cek)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, headerLen+len(plain)+1+gcm.Overhead())
	out = append(out, salt...)
	out = binary.BigEndian.AppendUint32(out, recordSize)
	out = append(out, byte(len(asPublic)))
	out = append(out, asPublic...)
	// The last (and only) record ends with the delimiter 0x02 and its
	// padding zeros (RFC 8188 §2).
	rec := make([]byte, len(plain)+1+pad)
	copy(rec, plain)
	rec[len(plain)] = 2
	return gcm.Seal(out, nonce, rec, nil), nil
}

// Decrypt opens a message sealed by Encrypt with the browser's private key
// and authSecret: the receiving side, for tests and test receivers.
func Decrypt(body []byte, ua *ecdh.PrivateKey, authSecret []byte) ([]byte, error) {
	if len(body) < headerLen {
		return nil, errors.New("message shorter than its header")
	}
	salt, idlen := body[:16], int(body[20])
	if idlen != 65 || len(body) < 21+idlen {
		return nil, errors.New("message header names no P-256 key")
	}
	as, err := ecdh.P256().NewPublicKey(body[21 : 21+idlen])
	if err != nil {
		return nil, fmt.Errorf("the server's key: %w", err)
	}
	shared, err := ua.ECDH(as)
	if err != nil {
		return nil, err
	}
	cek, nonce, err := derive(shared, authSecret, salt, ua.PublicKey().Bytes(), as.Bytes())
	if err != nil {
		return nil, err
	}
	gcm, err := newGCM(cek)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, body[21+idlen:], nil)
	if err != nil {
		return nil, fmt.Errorf("open the record: %w", err)
	}
	// Strip the padding: zeros up to the delimiter 0x02.
	for i := len(plain) - 1; i >= 0; i-- {
		switch plain[i] {
		case 0:
			continue
		case 2:
			return plain[:i], nil
		}
		break
	}
	return nil, errors.New("record has no last-record delimiter")
}

func keys(as *ecdh.PrivateKey, ua *ecdh.PublicKey, authSecret, salt, uaPublic, asPublic []byte) (cek, nonce []byte, err error) {
	shared, err := as.ECDH(ua)
	if err != nil {
		return nil, nil, fmt.Errorf("agree on the shared secret: %w", err)
	}
	return derive(shared, authSecret, salt, uaPublic, asPublic)
}

// derive is RFC 8291 §3.3 and RFC 8188 §2.2: the input keying material
// from the shared secret and the auth secret, then the content key and
// the nonce from it and the salt.
func derive(shared, authSecret, salt, uaPublic, asPublic []byte) (cek, nonce []byte, err error) {
	if len(authSecret) != 16 {
		return nil, nil, fmt.Errorf("auth secret of %d bytes, want 16", len(authSecret))
	}
	if len(salt) != 16 {
		return nil, nil, fmt.Errorf("salt of %d bytes, want 16", len(salt))
	}
	info := "WebPush: info\x00" + string(uaPublic) + string(asPublic)
	ikm, err := hkdf.Key(sha256.New, shared, authSecret, info, 32)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	if nonce, err = hkdf.Key(sha256.New, ikm, salt, "Content-Encoding: nonce\x00", 12); err != nil {
		return nil, nil, err
	}
	return cek, nonce, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}
