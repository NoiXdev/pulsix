package hosts_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/hosts"
)

var errStoreDown = errors.New("store down")

// TestHostKeyServiceHandsStoreFailuresBack: every host-key and
// connection-test call ends with the store's failure when the store call
// it makes fails. The service adds no context of its own; the SQL store
// returns the driver's error unwrapped (backlog 7.128).
func TestHostKeyServiceHandsStoreFailuresBack(t *testing.T) {
	bastion := uuid.Must(uuid.NewV7())
	for _, c := range []struct {
		name, method string
		call         func(*hosts.Service, uuid.UUID, uuid.UUID) error
	}{
		{"pin states", "ListPinnedKeys", func(s *hosts.Service, org, h uuid.UUID) error {
			_, err := s.PinStates(ctx, org, []uuid.UUID{h})
			return err
		}},
		{"pin a jump host", "SetBastionKeyPin", func(s *hosts.Service, org, _ uuid.UUID) error {
			return s.SetBastionKey(ctx, org, bastion, hopFP, hopLine)
		}},
		{"latest jump host observation", "ListLatestBastionObservations", func(s *hosts.Service, org, _ uuid.UUID) error {
			_, err := s.LatestBastionObservation(ctx, org, bastion)
			return err
		}},
		{"jump host pin states", "ListPinnedBastionKeys", func(s *hosts.Service, org, _ uuid.UUID) error {
			_, err := s.BastionPinStates(ctx, org, []uuid.UUID{bastion})
			return err
		}},
		{"pinned jump host keys", "ListPinnedBastionKeys", func(s *hosts.Service, org, _ uuid.UUID) error {
			_, err := s.PinnedBastionKeys(ctx, org, []uuid.UUID{bastion})
			return err
		}},
		{"pinned jump host public keys", "ListPinnedBastionKeys", func(s *hosts.Service, org, _ uuid.UUID) error {
			_, err := s.PinnedBastionPublicKeys(ctx, org, []uuid.UUID{bastion})
			return err
		}},
		{"latest test of a host", "GetHost", func(s *hosts.Service, org, h uuid.UUID) error {
			_, err := s.LatestTest(ctx, org, h)
			return err
		}},
		{"record a test: the host", "GetHost", recordTest(bastion)},
		{"record a test: the row", "CreateHostTest", recordTest(bastion)},
		{"record a test: the host pin", "BackfillHostKeyPin", recordTest(bastion)},
		{"record a test: a hop pin", "BackfillBastionKeyPin", recordTest(bastion)},
		{"changed hosts", "ListChangedKeys", func(s *hosts.Service, org, h uuid.UUID) error {
			_, err := s.ChangedHosts(ctx, org, []uuid.UUID{h})
			return err
		}},
		{"changed jump hosts", "ListChangedBastionKeys", func(s *hosts.Service, org, _ uuid.UUID) error {
			_, err := s.ChangedBastions(ctx, org, []uuid.UUID{bastion})
			return err
		}},
		{"pinned keys", "ListPinnedKeys", func(s *hosts.Service, org, h uuid.UUID) error {
			_, err := s.PinnedKeys(ctx, org, []uuid.UUID{h})
			return err
		}},
		{"pinned public keys", "ListPinnedKeys", func(s *hosts.Service, org, h uuid.UUID) error {
			_, err := s.PinnedPublicKeys(ctx, org, []uuid.UUID{h})
			return err
		}},
		{"organizations", "ListOrgIDs", func(s *hosts.Service, _, _ uuid.UUID) error {
			_, err := s.ListOrgIDs(ctx)
			return err
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			svc, store, org, host := seededService(t)
			store.failNext[c.method] = errStoreDown
			if err := c.call(svc, org, host); !errors.Is(err, errStoreDown) {
				t.Fatalf("err = %v, want the store's error", err)
			}
		})
	}
}

// recordTest records a pinned connection test whose host key and one hop
// carry full keys, so every backfill step runs.
func recordTest(bastion uuid.UUID) func(*hosts.Service, uuid.UUID, uuid.UUID) error {
	return func(s *hosts.Service, org, h uuid.UUID) error {
		return s.RecordConnectionTest(ctx, org, h, time.Now(), true, hostFP, hostLine, hosts.KeyStatePinned, nil,
			[]hosts.HopKey{{BastionID: bastion, Fingerprint: hopFP, PublicKey: hopLine, State: hosts.KeyStatePinned}})
	}
}

// hostFP/hostLine and hopFP/hopLine are two real key pairs' fingerprints
// and authorized-key lines, made once.
var hostFP, hostLine, hopFP, hopLine = func() (string, string, string, string) {
	a, b := keyLine()
	c, d := keyLine()
	return a, b, c, d
}()

// keyLine makes a fresh ed25519 key's fingerprint and authorized-key line.
func keyLine() (string, string) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		panic(err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		panic(err)
	}
	return ssh.FingerprintSHA256(sshPub), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub)))
}

// TestLatestBastionObservationOfAnUnobservedJumpHost: a jump host no test
// has seen is not found; one a test saw answers what it saw.
func TestLatestBastionObservationOfAnUnobservedJumpHost(t *testing.T) {
	svc, store, org, _ := seededService(t)
	bastion := uuid.Must(uuid.NewV7())
	if _, err := svc.LatestBastionObservation(ctx, org, bastion); !errors.Is(err, hosts.ErrNotFound) {
		t.Fatalf("unobserved: %v, want ErrNotFound", err)
	}
	store.bastionObs[bastion] = hosts.BastionHopObservation{At: time.Now(), Fingerprint: hopFP, State: hosts.KeyStateUnpinned}
	obs, err := svc.LatestBastionObservation(ctx, org, bastion)
	if err != nil || obs.Fingerprint != hopFP {
		t.Fatalf("observed = %+v, %v; want the hop's fingerprint", obs, err)
	}
	all, err := svc.LatestBastionObservations(ctx, org, []uuid.UUID{bastion})
	if err != nil || all[bastion].Fingerprint != hopFP {
		t.Fatalf("observations = %+v, %v", all, err)
	}
}

// TestRecordConnectionTestDropsAHopKeyThatDoesNotMatch: a hop whose public
// key does not hash to its fingerprint keeps the fingerprint but loses
// the key, so nothing unverified backfills a pin.
func TestRecordConnectionTestDropsAHopKeyThatDoesNotMatch(t *testing.T) {
	svc, store, org, host := seededService(t)
	bastion := uuid.Must(uuid.NewV7())
	if err := store.SetBastionKeyPin(ctx, org, bastion, hopFP, ""); err != nil {
		t.Fatal(err)
	}
	if err := svc.RecordConnectionTest(ctx, org, host, time.Now(), true, hostFP, "", hosts.KeyStateUnpinned, nil,
		[]hosts.HopKey{{BastionID: bastion, Fingerprint: hopFP, PublicKey: hostLine, State: hosts.KeyStatePinned}}); err != nil {
		t.Fatal(err)
	}
	tests := store.tests[host]
	if len(tests) != 1 || len(tests[0].HopKeys) != 1 || tests[0].HopKeys[0].PublicKey != "" || tests[0].HopKeys[0].Fingerprint != hopFP {
		t.Fatalf("hops = %+v, want the fingerprint without the mismatched key", tests[0].HopKeys)
	}
	states, err := svc.BastionPinStates(ctx, org, []uuid.UUID{bastion})
	if err != nil || states[bastion] != hosts.BastionPinStateFingerprintOnly {
		t.Fatalf("states = %v, %v; want fingerprint_only", states, err)
	}
}
