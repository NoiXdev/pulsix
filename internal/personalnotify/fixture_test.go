package personalnotify

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

var bg = context.Background()

// fixture seeds rows with raw SQL on the test database.
type fixture struct {
	t *testing.T
	d *db.DB
}

func newFixture(t *testing.T) fixture { return fixture{t, testdb.Open(t)} }

func (f fixture) exec(sql string, args ...any) {
	f.t.Helper()
	if _, err := f.d.Pool().Exec(bg, sql, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) org(slug string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO organizations (id, slug, name) VALUES ($1, $2, $3)`, id, slug, "Org "+slug)
	return id
}

func (f fixture) user(email string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO users (id, email, display_name) VALUES ($1, $2, $3)`, id, email, email)
	return id
}

func (f fixture) member(org, user uuid.UUID, role string) {
	f.exec(`INSERT INTO org_memberships (org_id, user_id, role) VALUES ($1, $2, $3)`, org, user, role)
}

func (f fixture) zone(org uuid.UUID) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO zones (id, org_id, slug, name) VALUES ($1, $2, 'default', 'default')`, id, org)
	return id
}

func (f fixture) host(org, zone uuid.UUID, name string) uuid.UUID {
	id := uuid.Must(uuid.NewV7())
	f.exec(`INSERT INTO hosts (id, org_id, zone_id, name, address) VALUES ($1, $2, $3, $4, '10.0.0.1')`, id, org, zone, name)
	return id
}

func (f fixture) count(sql string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.d.Pool().QueryRow(bg, sql, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func seqIDs() func() uuid.UUID {
	return func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
}
