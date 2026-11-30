package db_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/noixdev/pulsix/internal/db"
)

func TestNullConversions(t *testing.T) {
	id := uuid.Must(uuid.NewV7())
	if got := db.UUIDPtr(db.NullUUID(&id)); got == nil || *got != id {
		t.Fatalf("uuid round trip = %v", got)
	}
	if db.NullUUID(nil).Valid || db.UUIDPtr(db.NullUUID(nil)) != nil {
		t.Fatal("nil uuid must stay NULL")
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	if got := db.TimePtr(db.NullTime(&now)); got == nil || !got.Equal(now) {
		t.Fatalf("time round trip = %v", got)
	}
	if db.NullTime(nil).Valid || db.TimePtr(db.NullTime(nil)) != nil {
		t.Fatal("nil time must stay NULL")
	}
}

// TestNilUUIDConversions: for an id whose absence is uuid.Nil, uuid.Nil
// and NULL stand for each other both ways, and any other id round-trips.
func TestNilUUIDConversions(t *testing.T) {
	id := uuid.Must(uuid.NewV7())
	if v := db.NullUUIDUnlessNil(id); !v.Valid || db.UUIDOrNil(v) != id {
		t.Fatalf("uuid round trip = %+v", v)
	}
	if v := db.NullUUIDUnlessNil(uuid.Nil); v.Valid {
		t.Fatalf("uuid.Nil stored as %+v, want NULL", v)
	}
	if got := db.UUIDOrNil(pgtype.UUID{}); got != uuid.Nil {
		t.Fatalf("NULL read as %v, want uuid.Nil", got)
	}
}

func TestPgErrorClassification(t *testing.T) {
	unique := fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "23505"})
	fk := &pgconn.PgError{Code: "23503"}
	if !db.IsUniqueViolation(unique) || db.IsUniqueViolation(fk) {
		t.Fatal("IsUniqueViolation")
	}
	if !db.IsForeignKeyViolation(fk) || db.IsForeignKeyViolation(unique) {
		t.Fatal("IsForeignKeyViolation")
	}
	named := fmt.Errorf("wrapped: %w", &pgconn.PgError{Code: "23503", ConstraintName: "schedule_notifications_org_id_schedule_id_fkey"})
	if db.ConstraintName(named) != "schedule_notifications_org_id_schedule_id_fkey" {
		t.Fatalf("ConstraintName = %q", db.ConstraintName(named))
	}
	if db.ConstraintName(fk) != "" || db.ConstraintName(errors.New("plain")) != "" || db.ConstraintName(nil) != "" {
		t.Fatal("ConstraintName on an error that names no constraint")
	}
	if db.IsUniqueViolation(errors.New("plain")) || db.IsForeignKeyViolation(nil) {
		t.Fatal("non-pg errors must not match")
	}
}
