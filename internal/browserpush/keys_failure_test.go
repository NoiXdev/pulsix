package browserpush

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"strings"
	"testing"
)

// scriptedKeys is a KeyStore whose answers are scripted per call.
type scriptedKeys struct {
	loads      []func() ([]byte, []byte, bool, error)
	loadCalls  int
	insertErr  error
	replaceErr error
}

func (s *scriptedKeys) LoadKeys(context.Context) ([]byte, []byte, bool, error) {
	i := s.loadCalls
	s.loadCalls++
	if i < len(s.loads) {
		return s.loads[i]()
	}
	return nil, nil, false, nil
}

func (s *scriptedKeys) InsertKeys(context.Context, []byte, []byte) error { return s.insertErr }

func (s *scriptedKeys) ReplaceKeys(context.Context, []byte, []byte, []byte) (bool, error) {
	return s.replaceErr == nil, s.replaceErr
}

type failingSealer struct{}

func (failingSealer) SealAAD([]byte, []byte) ([]byte, error) {
	return nil, errors.New("sealer offline")
}
func (failingSealer) OpenAAD([]byte, []byte) ([]byte, error) {
	return nil, errors.New("sealer offline")
}

type emptyReader struct{}

func (emptyReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestEnsureKeysFailures(t *testing.T) {
	ctx := context.Background()
	box := masterBox(1)
	// A real pair sealed under box, and the same sealed key presented with
	// another public key.
	pub, sealed, err := newSealedPair(box, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPub, _, err := newSealedPair(box, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	stored := func(p, s []byte) func() ([]byte, []byte, bool, error) {
		return func() ([]byte, []byte, bool, error) { return p, s, true, nil }
	}
	missing := func() ([]byte, []byte, bool, error) { return nil, nil, false, nil }
	broken := func() ([]byte, []byte, bool, error) { return nil, nil, false, errors.New("db down") }
	notKey, err := box.SealAAD([]byte("not a key"), aad(pub))
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name  string
		store *scriptedKeys
		box   Sealer
		rnd   io.Reader
		want  string
	}{
		{"first load fails", &scriptedKeys{loads: []func() ([]byte, []byte, bool, error){broken}}, box, rand.Reader, "load the push keys"},
		{"no randomness for the first pair", &scriptedKeys{}, box, emptyReader{}, ""},
		{"sealing the first pair fails", &scriptedKeys{}, failingSealer{}, rand.Reader, "seal the push private key"},
		{"storing the first pair fails", &scriptedKeys{insertErr: errors.New("disk full")}, box, rand.Reader, "store the push keys"},
		{"the stored pair is not read back", &scriptedKeys{loads: []func() ([]byte, []byte, bool, error){missing, missing}}, box, rand.Reader, "read the push keys back: found false"},
		{"no randomness for the replacement", &scriptedKeys{loads: []func() ([]byte, []byte, bool, error){stored(otherPub, sealed)}}, box, emptyReader{}, ""},
		{"replacing fails", &scriptedKeys{loads: []func() ([]byte, []byte, bool, error){stored(otherPub, sealed)}, replaceErr: errors.New("row locked")}, box, rand.Reader, "replace the push keys"},
		{"the replacement is not read back", &scriptedKeys{loads: []func() ([]byte, []byte, bool, error){stored(otherPub, sealed), broken}}, box, rand.Reader, "read the push keys back"},
		{"the replacement read back does not open", &scriptedKeys{loads: []func() ([]byte, []byte, bool, error){stored(pub, notKey), stored(pub, notKey)}}, box, rand.Reader, ErrKeyUnusable.Error()},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := EnsureKeys(ctx, tt.store, tt.box, tt.rnd, nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("EnsureKeys() error = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

// TestOpenPairRefusesAMismatchedPair: a sealed private key presented with
// another public key does not open, even though it unseals.
func TestOpenPairRefusesAMismatchedPair(t *testing.T) {
	box := masterBox(1)
	pub, sealed, err := newSealedPair(box, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openPair(box, pub, sealed); err != nil {
		t.Fatalf("openPair(own pair) = %v", err)
	}
	priv, err := box.OpenAAD(sealed, aad(pub))
	if err != nil {
		t.Fatal(err)
	}
	other, _, err := newSealedPair(box, rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	resealed, err := box.SealAAD(priv, aad(other))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openPair(box, other, resealed); !errors.Is(err, ErrKeyUnusable) || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("openPair(mismatched) = %v, want ErrKeyUnusable naming the mismatch", err)
	}
}
