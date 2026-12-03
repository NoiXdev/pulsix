package webpush

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

type failingRand struct{ err error }

func (f failingRand) Read([]byte) (int, error) { return 0, f.err }

// TestEncryptNeedsItsRandomness: a message is never sealed without a
// fresh salt from the given source; its failure is reported with the step.
// (The message key comes from the system's generator whatever the source,
// so the salt is the step that fails.)
func TestEncryptNeedsItsRandomness(t *testing.T) {
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	boom := errors.New("entropy gone")
	_, err := Encrypt([]byte("x"), ua.PublicKey().Bytes(), make([]byte, 16), failingRand{boom})
	if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "draw the salt: ") {
		t.Fatalf("Encrypt with a failing source = %v, want its error with the salt named", err)
	}
}

// sealRecord seals rec for ua as one record without Encrypt's delimiter,
// so a test can hand Decrypt a record Encrypt would never write.
func sealRecord(t *testing.T, ua *ecdh.PrivateKey, auth, rec []byte) []byte {
	t.Helper()
	as, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	salt := make([]byte, 16)
	cek, nonce, err := keys(as, ua.PublicKey(), auth, salt, ua.PublicKey().Bytes(), as.PublicKey().Bytes())
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := newGCM(cek)
	if err != nil {
		t.Fatal(err)
	}
	out := append(append([]byte{}, salt...), 0, 0, 16, 0, 65)
	out = append(out, as.PublicKey().Bytes()...)
	return gcm.Seal(out, nonce, rec, nil)
}

// TestDecryptRefuses: the receiving side refuses a message that is too
// short, names no P-256 key, carries a key that is not a point, uses
// another auth secret, was tampered with or has no last-record delimiter.
func TestDecryptRefuses(t *testing.T) {
	ua, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	good, err := Encrypt([]byte(`{"title":"Acme"}`), ua.PublicKey().Bytes(), auth, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	wrongIDLen := append([]byte{}, good...)
	wrongIDLen[20] = 33
	notAPoint := append([]byte{}, good...)
	copy(notAPoint[21:21+65], make([]byte, 65))
	tampered := append([]byte{}, good...)
	tampered[len(tampered)-1] ^= 0xff
	for _, tc := range []struct {
		name    string
		body    []byte
		auth    []byte
		wantMsg string
	}{
		{"shorter than its header", good[:headerLen-1], auth, "message shorter than its header"},
		{"no P-256 key", wrongIDLen, auth, "message header names no P-256 key"},
		{"key not a point", notAPoint, auth, "the server's key: "},
		{"short auth secret", good, make([]byte, 8), "auth secret of 8 bytes, want 16"},
		{"tampered", tampered, auth, "open the record: "},
		{"no delimiter", sealRecord(t, ua, auth, []byte("no delimiter\x00\x00")), auth, "record has no last-record delimiter"},
		{"only padding", sealRecord(t, ua, auth, []byte{0, 0, 0}), auth, "record has no last-record delimiter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plain, err := Decrypt(tc.body, ua, tc.auth)
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantMsg) || plain != nil {
				t.Fatalf("Decrypt = %q, %v; want prefix %q", plain, err, tc.wantMsg)
			}
		})
	}
}

// TestNotificationPayload: the payload is the notification's JSON, the
// tag left out when empty, so the service worker reads it as it is.
func TestNotificationPayload(t *testing.T) {
	for _, n := range []Notification{
		{Title: "Acme", Body: "web-1 is down", URL: "https://pulsix.example/alerts/1", Tag: "alert-1"},
		{Title: "Acme", Body: "a run waits", URL: "https://pulsix.example/runs"},
	} {
		raw := n.Payload()
		var back map[string]string
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		if back["title"] != n.Title || back["body"] != n.Body || back["url"] != n.URL || back["tag"] != n.Tag {
			t.Fatalf("payload %s does not carry %+v", raw, n)
		}
		if _, has := back["tag"]; has != (n.Tag != "") {
			t.Fatalf("payload %s: tag present %v, want %v", raw, has, n.Tag != "")
		}
	}
}
