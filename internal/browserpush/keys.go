// Package browserpush keeps what browser push needs besides the protocol
// (backlog 4.44c): the installation's key pair, sealed with the master
// key and shared by every manager; the person's browsers; whether the
// push services could be reached; and the sender the personal push
// dispatcher and the test notification use.
package browserpush

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"

	"github.com/noixdev/pulsix/internal/webpush"
)

// ErrKeyUnusable: the stored key pair does not open with this manager's
// master key, or does not match its public half.
var ErrKeyUnusable = errors.New("the stored push key pair is unusable")

// KeyStore stores the installation's one key pair (SQLStore).
type KeyStore interface {
	// LoadKeys is the stored pair; found is false before the first start.
	LoadKeys(ctx context.Context) (public, sealed []byte, found bool, err error)
	// InsertKeys stores a pair unless one is stored already.
	InsertKeys(ctx context.Context, public, sealed []byte) error
	// ReplaceKeys replaces the pair whose public key is old, and drops
	// every subscription with it; false when it was replaced already.
	ReplaceKeys(ctx context.Context, old, public, sealed []byte) (bool, error)
}

// Sealer is the slice of crypto.Box the key pair needs.
type Sealer interface {
	SealAAD(plain, aad []byte) ([]byte, error)
	OpenAAD(sealed, aad []byte) ([]byte, error)
}

// aad binds the sealed private key to its public half.
func aad(public []byte) []byte {
	return []byte("push-vapid:" + base64.RawURLEncoding.EncodeToString(public))
}

// EnsureKeys loads the installation's key pair or, on the first start,
// generates one from rnd, seals it and stores it unless another manager
// was faster, then reads the stored pair back: every manager ends up with
// the same pair (plan R2).
//
// A stored pair that does not open with this master key (the key was
// changed, or the database restored under another one) is replaced by a
// new pair, and every browser subscription goes with it, since browsers
// are bound to the old public key: people turn push on again (fix round
// 1, F8). The CA's sealed key is checked earlier at start, so a manager
// that merely runs with a wrong master key never gets here.
func EnsureKeys(ctx context.Context, store KeyStore, box Sealer, rnd io.Reader, log *slog.Logger) (webpush.Keys, error) {
	if log == nil {
		log = slog.Default()
	}
	public, sealed, found, err := store.LoadKeys(ctx)
	if err != nil {
		return webpush.Keys{}, fmt.Errorf("load the push keys: %w", err)
	}
	if !found {
		pub, s, err := newSealedPair(box, rnd)
		if err != nil {
			return webpush.Keys{}, err
		}
		if err := store.InsertKeys(ctx, pub, s); err != nil {
			return webpush.Keys{}, fmt.Errorf("store the push keys: %w", err)
		}
		if public, sealed, found, err = store.LoadKeys(ctx); err != nil || !found {
			return webpush.Keys{}, fmt.Errorf("read the push keys back: found %v: %w", found, err)
		}
	}
	k, err := openPair(box, public, sealed)
	if err == nil {
		return k, nil
	}
	log.ErrorContext(ctx, "browser push: the stored key pair does not open with this master key; generating a new pair and removing every browser subscription, people have to turn browser notifications on again", "err", err)
	pub, s, err := newSealedPair(box, rnd)
	if err != nil {
		return webpush.Keys{}, err
	}
	if _, err := store.ReplaceKeys(ctx, public, pub, s); err != nil {
		return webpush.Keys{}, fmt.Errorf("replace the push keys: %w", err)
	}
	if public, sealed, found, err = store.LoadKeys(ctx); err != nil || !found {
		return webpush.Keys{}, fmt.Errorf("read the push keys back: found %v: %w", found, err)
	}
	return openPair(box, public, sealed)
}

// newSealedPair draws a pair and seals its private key.
func newSealedPair(box Sealer, rnd io.Reader) (public, sealed []byte, err error) {
	k, err := webpush.GenerateKeys(rnd)
	if err != nil {
		return nil, nil, err
	}
	priv, err := k.PrivateBytes()
	if err != nil {
		return nil, nil, fmt.Errorf("encode the push private key: %w", err)
	}
	public = k.PublicKey()
	if sealed, err = box.SealAAD(priv, aad(public)); err != nil {
		return nil, nil, fmt.Errorf("seal the push private key: %w", err)
	}
	return public, sealed, nil
}

// openPair unseals a stored pair and checks it against its public key.
func openPair(box Sealer, public, sealed []byte) (webpush.Keys, error) {
	priv, err := box.OpenAAD(sealed, aad(public))
	if err != nil {
		return webpush.Keys{}, fmt.Errorf("%w: %v", ErrKeyUnusable, err)
	}
	k, err := webpush.KeysFromPrivate(priv)
	if err != nil {
		return webpush.Keys{}, fmt.Errorf("%w: %v", ErrKeyUnusable, err)
	}
	if !bytes.Equal(k.PublicKey(), public) {
		return webpush.Keys{}, fmt.Errorf("%w: the private key does not match the public key", ErrKeyUnusable)
	}
	return k, nil
}
