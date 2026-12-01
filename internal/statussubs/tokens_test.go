package statussubs

import (
	"bytes"
	"crypto/sha256"
	"testing"

	"github.com/google/uuid"
)

// TestTokens (plan R2): tokens are derived from the key, the subscriber and
// (for the confirm link) the nonce; they differ by purpose, key, subscriber
// and nonce; the stored hash is SHA-256 of the decoded token; anything that
// is not a well-formed token has no hash.
func TestTokens(t *testing.T) {
	k1, k2 := DeriveKeys([32]byte{1}), DeriveKeys([32]byte{2})
	id, other := uuid.MustParse("00000000-0000-4000-8000-000000000001"), uuid.MustParse("00000000-0000-4000-8000-000000000002")
	n1, n2 := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	c := k1.ConfirmToken(id, n1)
	if len(c) != 43 || c != k1.ConfirmToken(id, n1) {
		t.Fatalf("confirm token %q is not stable or not 43 characters", c)
	}
	seen := map[string]bool{c: true}
	for _, tok := range []string{k1.ConfirmToken(id, n2), k1.ConfirmToken(other, n1), k2.ConfirmToken(id, n1), k1.UnsubscribeToken(id), k1.UnsubscribeToken(other), k2.UnsubscribeToken(id)} {
		if seen[tok] {
			t.Fatalf("token %q repeats", tok)
		}
		seen[tok] = true
	}
	h, ok := HashToken(c)
	raw, _ := enc.DecodeString(c)
	want := sha256.Sum256(raw)
	if !ok || !bytes.Equal(h, want[:]) {
		t.Fatalf("HashToken = %x, %v", h, ok)
	}
	for _, bad := range []string{"", "x", c + "A", c[:42], c[:42] + "!", "AAAA"} {
		if _, ok := HashToken(bad); ok {
			t.Errorf("HashToken(%q) accepted", bad)
		}
	}
}

// TestUnsubscribeLinkVerifiesWithoutTheDatabase (fix round 1, I2): an
// unsubscribe token names its subscriber and carries the MAC, so a forged
// one is refused before any read, and a valid one names its subscriber.
func TestUnsubscribeLinkVerifiesWithoutTheDatabase(t *testing.T) {
	k := DeriveKeys([32]byte{1})
	id := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	tok := k.UnsubscribeToken(id)
	if got, ok := k.UnsubscribeID(tok); !ok || got != id {
		t.Fatalf("UnsubscribeID = %v %v", got, ok)
	}
	raw, _ := enc.DecodeString(tok)
	raw[20] ^= 1
	for _, bad := range []string{"", "junk", enc.EncodeToString(raw), DeriveKeys([32]byte{2}).UnsubscribeToken(id), k.ConfirmToken(id, make([]byte, 16))} {
		if _, ok := k.UnsubscribeID(bad); ok {
			t.Errorf("UnsubscribeID(%q) accepted", bad)
		}
	}
	// No store: a forged token must not reach one.
	s := NewService(Deps{Keys: k})
	if found, err := s.Unsubscribe(bg, "junk"); found || err != nil {
		t.Fatalf("Unsubscribe(junk) = %v %v", found, err)
	}
	if got, ok := s.UnsubscribeID(tok); !ok || got != id {
		t.Fatal("UnsubscribeID misjudged a valid token")
	}
	if _, ok := s.UnsubscribeID("junk"); ok {
		t.Fatal("UnsubscribeID accepted junk")
	}
}
