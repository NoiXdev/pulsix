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

	"github.com/noixdev/pulsix/internal/webpush"
)

// ErrKeyUnusable: the stored key pair does not open with this manager's
// master key, or does not match its public half. Push stays off on this
// manager until it does.
var ErrKeyUnusable = errors.New("the stored push key pair is unusable")

// KeyStore stores the installation's one key pair (SQLStore).
type KeyStore interface {
	// LoadKeys is the stored pair; found is false before the first start.
	LoadKeys(ctx context.Context) (public, sealed []byte, found bool, err error)
	// InsertKeys stores a pair unless one is stored already.
	InsertKeys(ctx context.Context, public, sealed []byte) error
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
func EnsureKeys(ctx context.Context, store KeyStore, box Sealer, rnd io.Reader) (webpush.Keys, error) {
	public, sealed, found, err := store.LoadKeys(ctx)
	if err != nil {
		return webpush.Keys{}, fmt.Errorf("load the push keys: %w", err)
	}
	if !found {
		k, err := webpush.GenerateKeys(rnd)
		if err != nil {
			return webpush.Keys{}, err
		}
		priv, err := k.PrivateBytes()
		if err != nil {
			return webpush.Keys{}, fmt.Errorf("encode the push private key: %w", err)
		}
		pub := k.PublicKey()
		s, err := box.SealAAD(priv, aad(pub))
		if err != nil {
			return webpush.Keys{}, fmt.Errorf("seal the push private key: %w", err)
		}
		if err := store.InsertKeys(ctx, pub, s); err != nil {
			return webpush.Keys{}, fmt.Errorf("store the push keys: %w", err)
		}
		if public, sealed, found, err = store.LoadKeys(ctx); err != nil || !found {
			return webpush.Keys{}, fmt.Errorf("read the push keys back: found %v: %w", found, err)
		}
	}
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
