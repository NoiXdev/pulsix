package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"math/big"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/workers"
)

// embeddedRowStore is the slice of workers.Store RegisterOrAttach touches;
// any other method panics through the nil embedded interface.
type embeddedRowStore struct {
	workers.Store
	row      *workers.Worker
	getErr   error
	created  bool
	attached int
}

func (s *embeddedRowStore) GetByName(context.Context, uuid.UUID, string) (workers.Worker, error) {
	if s.getErr != nil {
		return workers.Worker{}, s.getErr
	}
	if s.row == nil {
		return workers.Worker{}, workers.ErrNotFound
	}
	return *s.row, nil
}

func (s *embeddedRowStore) Create(_ context.Context, w workers.Worker, _ workers.Certificate) (workers.Worker, error) {
	s.created = true
	return w, nil
}

func (s *embeddedRowStore) AddCertificate(context.Context, workers.Certificate) error {
	s.attached++
	return nil
}

// TestRegisterEmbedded: the embedded worker runs on a new or reusable row
// and stays down, with a log line naming the fix, on a revoked row, a row
// in another zone (Task 12 review, minor 4) or a store failure.
func TestRegisterEmbedded(t *testing.T) {
	zone := zoneRow{OrgID: uuid.Must(uuid.NewV7()), ID: uuid.Must(uuid.NewV7())}
	row := func(zoneID uuid.UUID, st workers.Status) *workers.Worker {
		return &workers.Worker{ID: uuid.Must(uuid.NewV7()), OrgID: zone.OrgID, ZoneID: zoneID, Name: workers.EmbeddedName, Status: st}
	}
	for _, tc := range []struct {
		name    string
		store   *embeddedRowStore
		wantRun bool
		wantLog string
	}{
		{"first start", &embeddedRowStore{}, true, ""},
		{"restart", &embeddedRowStore{row: row(zone.ID, workers.StatusActive)}, true, ""},
		{"revoked", &embeddedRowStore{row: row(zone.ID, workers.StatusRevoked)}, false, "revoked; delete it on the Workers page"},
		{"another zone", &embeddedRowStore{row: row(uuid.Must(uuid.NewV7()), workers.StatusActive)}, false, "enrolled in another zone; delete it on the Workers page"},
		{"store failure", &embeddedRowStore{getErr: errors.New("db down")}, false, "db down"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := slog.New(slog.NewTextHandler(&buf, nil))
			got := registerEmbedded(t.Context(), workers.NewService(tc.store), zone, big.NewInt(42), log)
			if got != tc.wantRun {
				t.Fatalf("run = %v, want %v (log %q)", got, tc.wantRun, buf.String())
			}
			if tc.wantLog != "" && !strings.Contains(buf.String(), tc.wantLog) {
				t.Fatalf("log %q must contain %q", buf.String(), tc.wantLog)
			}
			if tc.wantRun && !tc.store.created && tc.store.attached != 1 {
				t.Fatal("a running embedded worker must have its certificate recorded")
			}
			if !tc.wantRun && (tc.store.created || tc.store.attached != 0) {
				t.Fatal("a refused embedded worker must not record its certificate")
			}
		})
	}
}

// memCAStore keeps the sealed CA in memory.
type memCAStore struct{ sealed []byte }

func (s *memCAStore) Load(context.Context) ([]byte, bool, error) {
	return s.sealed, s.sealed != nil, nil
}

func (s *memCAStore) Save(_ context.Context, sealed []byte) error {
	s.sealed = sealed
	return nil
}

// TestRunEmbeddedLoopStopsWithTheStepNamed: the embedded worker gives up,
// with a log line naming the step, when the CA cannot issue its
// certificate yet or the registry refuses it (nothing is registered), and
// when it has nowhere to put its key material or its configuration does
// not load (the certificate is registered, nothing runs).
func TestRunEmbeddedLoopStopsWithTheStepNamed(t *testing.T) {
	zone := zoneRow{OrgID: uuid.Must(uuid.NewV7()), ID: uuid.Must(uuid.NewV7())}
	newCA := func(t *testing.T, ensure bool) *ca.CA {
		t.Helper()
		c, err := ca.New(&memCAStore{}, crypto.NewBox([32]byte{'e', 'm', 'b'}), ca.Config{CommonName: "pulsix-manager", ListenHost: "manager"})
		if err != nil {
			t.Fatal(err)
		}
		if ensure {
			if err := c.Ensure(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		return c
	}
	for _, tc := range []struct {
		name         string
		ensured      bool
		storeErr     error
		tmpDir       string
		managerAddr  string
		wantLog      string
		wantRecorded bool
	}{
		{name: "CA not ready", managerAddr: "127.0.0.1:1", wantLog: "embedded worker: issue certificate"},
		{name: "registry refuses", ensured: true, storeErr: errors.New("db down"), managerAddr: "127.0.0.1:1", wantLog: "embedded worker: register"},
		{name: "no scratch directory", ensured: true, tmpDir: filepath.Join(t.TempDir(), "missing"), managerAddr: "127.0.0.1:1",
			wantLog: "embedded worker: create scratch directory", wantRecorded: true},
		{name: "configuration refused", ensured: true, managerAddr: "no-port-here", wantLog: "embedded worker: configuration", wantRecorded: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.tmpDir != "" {
				t.Setenv("TMPDIR", tc.tmpDir)
			}
			var buf bytes.Buffer
			store := &embeddedRowStore{getErr: tc.storeErr}
			runEmbeddedLoop(t.Context(), newCA(t, tc.ensured), workers.NewService(store), zone, tc.managerAddr, "manager",
				slog.New(slog.NewTextHandler(&buf, nil)))
			if !strings.Contains(buf.String(), tc.wantLog) {
				t.Fatalf("log %q must contain %q", buf.String(), tc.wantLog)
			}
			if store.created != tc.wantRecorded {
				t.Fatalf("certificate recorded = %v, want %v", store.created, tc.wantRecorded)
			}
			if strings.Contains(buf.String(), "embedded worker running") {
				t.Fatal("the worker must not run")
			}
		})
	}
}
