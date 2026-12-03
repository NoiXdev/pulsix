package grpcsrv

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
	"github.com/noixdev/pulsix/internal/workers"
)

// newTestCA builds a CA on an in-memory store; ensure decides whether its
// material exists yet.
func newTestCA(t *testing.T, store *fakeCAStore) *ca.CA {
	t.Helper()
	var key [32]byte
	copy(key[:], "pulsix-grpcsrv-assembly-key")
	c, err := ca.New(store, crypto.NewBox(key), ca.Config{CommonName: "pulsix-manager", ListenHost: "manager"})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestNewServerRefusesIncompleteDeps: a wiring that leaves out what the
// server needs fails at construction with the missing piece named, not at
// the first call.
func TestNewServerRefusesIncompleteDeps(t *testing.T) {
	caInst := newTestCA(t, &fakeCAStore{})
	if err := caInst.Ensure(t.Context()); err != nil {
		t.Fatal(err)
	}
	reg := workers.NewService(&fakeWorkerStore{})
	for _, tc := range []struct {
		name    string
		deps    Deps
		wantMsg string
	}{
		{"no clock", Deps{CA: caInst, Workers: reg}, "grpcsrv: Clock must be set"},
		{"no CA", Deps{Clock: time.Now, Workers: reg}, "grpcsrv: CA and Workers must be set"},
		{"no workers", Deps{Clock: time.Now, CA: caInst}, "grpcsrv: CA and Workers must be set"},
		{"agent service without registry", Deps{Clock: time.Now, CA: caInst, Workers: reg, AgentService: agentpb.UnimplementedAgentServiceServer{}},
			"grpcsrv: AgentService requires the Agents registry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := newServer(tc.deps)
			if err == nil || err.Error() != tc.wantMsg || srv != nil {
				t.Fatalf("newServer = %v, %v; want %q", srv, err, tc.wantMsg)
			}
		})
	}
}

// TestNewEnsuresTheCA: New creates the instance CA when it is missing and
// serves the worker service, and the agent service beside it when one is
// given; a CA that cannot be saved or a wiring newServer refuses fails New
// with the cause.
func TestNewEnsuresTheCA(t *testing.T) {
	ctx := context.Background()
	reg := workers.NewService(&fakeWorkerStore{})

	store := &fakeCAStore{}
	gs, err := New(ctx, Deps{Clock: time.Now, CA: newTestCA(t, store), Workers: reg,
		Agents: agents.NewService(newFakeAgentStore()), AgentService: agentpb.UnimplementedAgentServiceServer{}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(gs.Stop)
	if store.saved == nil {
		t.Fatal("New did not create the CA")
	}
	info := gs.GetServiceInfo()
	if _, ok := info["pulsix.worker.v1.WorkerService"]; !ok {
		t.Errorf("services = %v, want the worker service", info)
	}
	if len(info) != 2 {
		t.Errorf("services = %v, want the worker and the agent service", info)
	}

	boom := errors.New("disk full")
	_, err = New(ctx, Deps{Clock: time.Now, CA: newTestCA(t, &fakeCAStore{saveErr: boom}), Workers: reg})
	if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "ensure CA for gRPC server: save CA: ") {
		t.Fatalf("New with a CA that cannot be saved: %v", err)
	}
	_, err = New(ctx, Deps{CA: newTestCA(t, &fakeCAStore{}), Workers: reg})
	if err == nil || err.Error() != "grpcsrv: Clock must be set" {
		t.Fatalf("New without a clock: %v", err)
	}
}

// TestRegistryDropsExpiredBindingsOnRegister: a claim's binding that ran
// past its TTL is dropped by the next claim's registration, so the map
// stays bounded by the live claims.
func TestRegistryDropsExpiredBindingsOnRegister(t *testing.T) {
	now := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)
	r := newTokenRegistry(func() time.Time { return now })
	stale, live := uuid.New(), uuid.New()
	r.register(stale, "old")
	now = now.Add(tokenTTL + time.Second)
	r.register(live, "new")
	if _, ok := r.lookup(stale); ok {
		t.Error("the expired binding survived the next registration")
	}
	if b, ok := r.lookup(live); !ok || b.token != "new" || !b.expiresAt.Equal(now.Add(tokenTTL)) {
		t.Errorf("live binding = %+v, %v", b, ok)
	}
}

// TestServerLogFallsBackToTheDefaultLogger: a server wired without a
// logger reports through the process's default one rather than nowhere.
func TestServerLogFallsBackToTheDefaultLogger(t *testing.T) {
	if got := (&Server{}).log(); got != slog.Default() {
		t.Fatalf("log() = %p, want slog.Default() %p", got, slog.Default())
	}
}
