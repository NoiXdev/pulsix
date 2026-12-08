package credentials_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestSQLStoreHandsBackDatabaseFailures: every store call hands a database
// failure back as it is, never as a not-found, a name clash or an empty
// answer; a rename onto another credential's name is ErrNameTaken.
func TestSQLStoreHandsBackDatabaseFailures(t *testing.T) {
	d := testdb.Open(t)
	store := credentials.NewSQLStore(d)
	org := seedOrg(t, gen.New(d.Pool()), "cred-failures")
	scoped := db.WithOrgScope(context.Background(), org)
	dead, cancel := context.WithCancel(scoped)
	cancel()
	c := credentials.Credential{ID: uuid.Must(uuid.NewV7()), OrgID: org, Name: "deploy", Kind: credentials.KindSSHPassword, Username: "ansible"}
	for name, call := range map[string]func() error{
		"Create":     func() error { _, err := store.Create(dead, c, []byte("sealed")); return err },
		"List":       func() error { _, err := store.List(dead, org); return err },
		"Delete":     func() error { return store.Delete(dead, org, c.ID) },
		"Usage":      func() error { _, err := store.Usage(dead, org); return err },
		"LoadSecret": func() error { _, _, err := store.LoadSecret(dead, org, c.ID); return err },
	} {
		err := call()
		if !errors.Is(err, context.Canceled) || errors.Is(err, credentials.ErrNotFound) || errors.Is(err, credentials.ErrNameTaken) {
			t.Errorf("%s = %v, want the database failure itself", name, err)
		}
	}

	if _, err := store.Create(scoped, c, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	other := c
	other.ID, other.Name = uuid.Must(uuid.NewV7()), "backup"
	if _, err := store.Create(scoped, other, []byte("sealed")); err != nil {
		t.Fatal(err)
	}
	other.Name = "deploy"
	if _, err := store.Update(scoped, other, []byte("sealed")); !errors.Is(err, credentials.ErrNameTaken) {
		t.Fatalf("a rename onto a taken name = %v, want ErrNameTaken", err)
	}
}
