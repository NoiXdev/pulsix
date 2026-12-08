package repos_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/repos"
)

// TestGetPlaybookVarSourceHandsBackADatabaseFailure: a failed read of one
// playbook's variable source is the failure, named, never ErrNotFound.
func TestGetPlaybookVarSourceHandsBackADatabaseFailure(t *testing.T) {
	store := repos.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(context.Background())
	cancel()
	_, pb, err := store.GetPlaybookVarSource(dead, uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), "site.yml")
	if pb != nil || !errors.Is(err, context.Canceled) || errors.Is(err, repos.ErrNotFound) || !strings.HasPrefix(err.Error(), "get playbook variable source: ") {
		t.Fatalf("GetPlaybookVarSource = %v, %v; want the failure named", pb, err)
	}
}
