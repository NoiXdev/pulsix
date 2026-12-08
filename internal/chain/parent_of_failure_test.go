package chain_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/chain"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestParentOfHandsBackADatabaseFailure: a failed read of a chained run's
// follow-up is the failure, named, never "no follow-up".
func TestParentOfHandsBackADatabaseFailure(t *testing.T) {
	st := chain.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	f, err := st.ParentOf(dead, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()))
	if f != nil || !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "get follow-up of chained run: ") {
		t.Fatalf("ParentOf = %v, %v; want the failure named", f, err)
	}
}
