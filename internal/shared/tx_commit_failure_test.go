package shared_test

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/shared"
)

// TestTransactionCommitFailureIsNamed fails every statement of a shared
// repository's create in turn (testdb.QueryFailer.Sweep); the last one is
// the transaction's COMMIT, which comes back behind "commit transaction: "
// with the cause reachable.
func TestTransactionCommitFailureIsNamed(t *testing.T) {
	failer := &testdb.QueryFailer{}
	store := shared.NewSQLStore(testdb.OpenTraced(t, failer))
	n := 0
	var last error
	steps := failer.Sweep(t, func() func() error {
		n++
		k := strconv.Itoa(n)
		return func() error {
			_, err := store.CreateWithProjections(context.Background(), shared.RepoDefinition{ID: uuid.Must(uuid.NewV7()), Name: "commit-" + k, URL: "https://git.example.com/" + k + ".git", Branch: "main"})
			return err
		}
	}, func(step int, err error) { last = err })
	if steps < 2 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
	if !errors.Is(last, context.Canceled) || !strings.HasPrefix(last.Error(), "commit transaction: ") {
		t.Fatalf("the last statement failed with %v, want the commit behind %q", last, "commit transaction: ")
	}
}
