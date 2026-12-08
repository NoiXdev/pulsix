package jobs

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/sshconf"
)

// failingNthBox seals like fakeBox until its nth seal, which fails.
type failingNthBox struct {
	mu    sync.Mutex
	n     int
	calls int
}

func (b *failingNthBox) SealAAD(plain, aad []byte) ([]byte, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.calls++
	if b.calls == b.n {
		return nil, errors.New("sealer down")
	}
	return fakeBox{}.SealAAD(plain, aad)
}

func (b *failingNthBox) OpenAAD(sealed, aad []byte) ([]byte, error) {
	return fakeBox{}.OpenAAD(sealed, aad)
}

// TestEnqueueRotationSealFailureLeavesNoGroup: a payload that cannot be
// sealed, at any job of the group (a host's rotation, its verification, a
// jump host's rotation), fails the enqueue with the cause and inserts
// nothing.
func TestEnqueueRotationSealFailureLeavesNoGroup(t *testing.T) {
	org, credID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	host := RotationHost{ID: uuid.Must(uuid.NewV7()), ZoneID: uuid.Must(uuid.NewV7())}
	bastion := sshconf.Bastion{ID: uuid.Must(uuid.NewV7()), Name: "jump-01", Address: "10.0.0.9", Port: 22}
	for name, tc := range map[string]struct {
		targets fakeRotationTargets
		failAt  int
	}{
		"the host's rotation":      {fakeRotationTargets{hosts: []RotationHost{host}}, 1},
		"the host's verification":  {fakeRotationTargets{hosts: []RotationHost{host}}, 2},
		"the jump host's rotation": {fakeRotationTargets{bastions: []sshconf.Bastion{bastion}}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			store := newRotationOnlyStore()
			svc := &Service{store: store, queue: noQueue{}, zones: oneZone{uuid.Must(uuid.NewV7())},
				box: &failingNthBox{n: tc.failAt}, now: time.Now, rand: rand.Reader}
			svc.rotationTargets = tc.targets
			_, _, _, err := svc.EnqueueRotation(db.WithOrgScope(context.Background(), org), org, credID,
				credentials.PendingKey{PublicKey: "ssh-ed25519 AAAA new", PrivateKey: credentials.Secret{PrivateKey: "new-pem"}}, nil)
			if err == nil || !strings.Contains(err.Error(), "seal job payload: sealer down") {
				t.Fatalf("EnqueueRotation = %v, want the seal failure", err)
			}
			if store.groupCalls != 0 || len(store.jobs) != 0 {
				t.Fatalf("group inserts = %d, jobs = %d; want nothing inserted", store.groupCalls, len(store.jobs))
			}
		})
	}
}

// TestEnqueueRotationRefusesABrokenJumpChain: a jump host target whose
// via-chain names a jump host that does not exist cannot be dialed, so
// the rotation is refused before anything is queued.
func TestEnqueueRotationRefusesABrokenJumpChain(t *testing.T) {
	org, credID, missing := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	target := sshconf.Bastion{ID: uuid.Must(uuid.NewV7()), Name: "inner", Address: "10.0.0.9", Port: 22, ViaBastionID: &missing}
	store := newRotationOnlyStore()
	svc := &Service{store: store, queue: noQueue{}, zones: oneZone{uuid.Must(uuid.NewV7())},
		box: fakeBox{}, now: time.Now, rand: rand.Reader, bastionKeyGuard: fakePins{}}
	svc.rotationTargets = fakeRotationTargets{bastions: []sshconf.Bastion{target}}
	_, _, _, err := svc.EnqueueRotation(db.WithOrgScope(context.Background(), org), org, credID, credentials.PendingKey{}, nil)
	if !errors.Is(err, sshconf.ErrInvalidInput) || !strings.Contains(err.Error(), "resolve rotation bastion "+target.ID.String()) ||
		!strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("EnqueueRotation = %v, want the broken chain refused", err)
	}
	if store.groupCalls != 0 {
		t.Fatalf("group inserts = %d, want none", store.groupCalls)
	}
}
