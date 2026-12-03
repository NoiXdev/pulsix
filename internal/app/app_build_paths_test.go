package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/browserpush"
	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestBuildRefusesAnUnparsableDatabaseURL: a PULSIX_DATABASE_URL that does
// not parse stops Build before it dials anything, and the error says which
// setting is wrong.
func TestBuildRefusesAnUnparsableDatabaseURL(t *testing.T) {
	cfg := testConfig(t)
	cfg.DatabaseURL = "postgres://user:pass@[::1"
	a, err := Build(context.Background(), cfg)
	if err == nil {
		a.Close()
		t.Fatal("Build with an unparsable database url: got nil error")
	}
	if !strings.HasPrefix(err.Error(), "database url: ") {
		t.Fatalf("error = %q, want the database url context", err)
	}
}

// TestBuildRefusesAnEmbeddedWorkerWithoutAPort: an embedded worker dials
// the gRPC endpoint's own port, so a PULSIX_GRPC_LISTEN without one is
// refused with the setting named, instead of a worker dialing nowhere.
func TestBuildRefusesAnEmbeddedWorkerWithoutAPort(t *testing.T) {
	cfg := testConfig(t)
	cfg.GRPCListen = "8444"
	cfg.EmbeddedWorker = true
	a, err := Build(context.Background(), cfg)
	if err == nil {
		a.Close()
		t.Fatal("Build with a port-less gRPC listen address: got nil error")
	}
	if !strings.HasPrefix(err.Error(), `PULSIX_EMBEDDED_WORKER: resolve port from PULSIX_GRPC_LISTEN "8444": `) {
		t.Fatalf("error = %q", err)
	}
}

// TestBuildWithPushAndAnotherMasterKey runs two managers on one fresh
// database. The first has browser push on and the second factor optional:
// it creates the installation's push key pair and its CA. The second
// starts with another master key: the sealed CA does not open under it, so
// Build fails at the CA, naming the step and closing what it opened,
// instead of generating a second root.
func TestBuildWithPushAndAnotherMasterKey(t *testing.T) {
	ctx := context.Background()
	url := testdb.FreshDatabase(t)

	first := testConfig(t)
	first.DatabaseURL = url
	first.Push = true
	first.MFAOptional = true
	a, err := Build(ctx, first)
	if err != nil {
		t.Fatal(err)
	}
	a.Close()

	appDB, err := db.OpenAsRole(ctx, url, appRole)
	if err != nil {
		t.Fatal(err)
	}
	defer appDB.Close()
	public, sealed, found, err := browserpush.NewSQLStore(appDB).LoadKeys(ctx)
	if err != nil || !found || len(public) == 0 || len(sealed) == 0 {
		t.Fatalf("push keys after a start with push on: found %v, %d/%d bytes, %v", found, len(public), len(sealed), err)
	}

	second := first
	second.Push = false
	second.MasterKey = [32]byte{'a', 'n', 'o', 't', 'h', 'e', 'r'}
	b, err := Build(ctx, second)
	if err == nil {
		b.Close()
		t.Fatal("Build under another master key: got nil error")
	}
	if !errors.Is(err, ca.ErrCASealed) || !strings.HasPrefix(err.Error(), "ensure CA: ") {
		t.Fatalf("error = %q, want the sealed CA refused", err)
	}
}
