package webpush

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestKeysRoundTrip(t *testing.T) {
	k, err := GenerateKeys(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	priv, err := k.PrivateBytes()
	if err != nil {
		t.Fatal(err)
	}
	back, err := KeysFromPrivate(priv)
	if err != nil {
		t.Fatal(err)
	}
	if string(back.PublicKey()) != string(k.PublicKey()) || len(k.PublicKey()) != 65 {
		t.Fatalf("public key %x after a round trip, want %x", back.PublicKey(), k.PublicKey())
	}
	if _, err := KeysFromPrivate(make([]byte, 32)); err == nil {
		t.Error("a zero private key was accepted")
	}
}

func TestVAPIDHeader(t *testing.T) {
	k, err := GenerateKeys(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	h, err := k.header("https://push.example.net:8443/push/abc?x=1", "https://pulsix.example.com", now)
	if err != nil {
		t.Fatal(err)
	}
	rest, ok := strings.CutPrefix(h, "vapid t=")
	if !ok {
		t.Fatalf("header %q", h)
	}
	jwt, key, ok := strings.Cut(rest, ", k=")
	if !ok || key != base64.RawURLEncoding.EncodeToString(k.PublicKey()) {
		t.Fatalf("header %q does not carry the public key", h)
	}
	parts := strings.Split(jwt, ".")
	if len(parts) != 3 {
		t.Fatalf("jwt %q", jwt)
	}
	var head map[string]string
	var claims struct {
		Aud string `json:"aud"`
		Exp int64  `json:"exp"`
		Sub string `json:"sub"`
	}
	for i, v := range []any{&head, &claims} {
		raw, err := base64.RawURLEncoding.DecodeString(parts[i])
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, v); err != nil {
			t.Fatal(err)
		}
	}
	if head["alg"] != "ES256" || head["typ"] != "JWT" {
		t.Errorf("header %v", head)
	}
	if claims.Aud != "https://push.example.net:8443" || claims.Sub != "https://pulsix.example.com" ||
		claims.Exp != now.Add(12*time.Hour).Unix() {
		t.Errorf("claims %+v", claims)
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || len(sig) != 64 {
		t.Fatalf("signature of %d bytes, %v", len(sig), err)
	}
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), k.PublicKey())
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	r, s := new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])
	if !ecdsa.Verify(pub, digest[:], r, s) {
		t.Error("the signature does not verify with the public key")
	}
}
