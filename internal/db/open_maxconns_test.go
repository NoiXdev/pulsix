package db_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// TestOpenAsRoleWithMaxConns (backlog 3.92): the pool is capped at the
// given size whatever the URL asks for, and its sessions run as the role,
// like OpenAsRole's.
func TestOpenAsRoleWithMaxConns(t *testing.T) {
	ctx := context.Background()
	d, err := db.OpenAsRoleWithMaxConns(ctx, testdb.URL(t)+"&pool_max_conns=20", "pulsix_app", 3)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if got := d.Pool().Config().MaxConns; got != 3 {
		t.Errorf("MaxConns = %d, want 3", got)
	}
	var role string
	if err := d.Pool().QueryRow(ctx, `SELECT current_user`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != "pulsix_app" {
		t.Errorf("current_user = %q, want pulsix_app", role)
	}
}

// TestOpenAsRoleWithMaxConnsRejectsANonPositiveSize: a pool of no
// connections could never serve anything.
func TestOpenAsRoleWithMaxConnsRejectsANonPositiveSize(t *testing.T) {
	if _, err := db.OpenAsRoleWithMaxConns(context.Background(), testdb.URL(t), "pulsix_app", 0); err == nil {
		t.Fatal("want an error for a pool of zero connections")
	}
}

// sqlRecorder is a pgx.QueryTracer keeping every statement it sees.
type sqlRecorder struct {
	mu  sync.Mutex
	sql []string
}

func (r *sqlRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.sql = append(r.sql, d.SQL)
	return ctx
}

func (r *sqlRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *sqlRecorder) saw(sql string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.sql {
		if strings.Contains(s, sql) {
			return true
		}
	}
	return false
}

// TestOpenAsRoleWithTracer (backlog 3.32): the tracer sees the statements
// the pool runs, the SET ROLE of every new connection included, and the
// sessions still run as the role.
func TestOpenAsRoleWithTracer(t *testing.T) {
	ctx := context.Background()
	rec := &sqlRecorder{}
	d, err := db.OpenAsRoleWithTracer(ctx, testdb.URL(t), "pulsix_app", rec)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	var role string
	if err := d.Pool().QueryRow(ctx, `SELECT current_user /* traced */`).Scan(&role); err != nil {
		t.Fatal(err)
	}
	if role != "pulsix_app" {
		t.Errorf("current_user = %q, want pulsix_app", role)
	}
	if !rec.saw("/* traced */") || !rec.saw(`SET ROLE "pulsix_app"`) {
		t.Errorf("traced %q, want the query and the SET ROLE", rec.sql)
	}
}
