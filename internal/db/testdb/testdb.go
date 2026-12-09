// Package testdb starts one TimescaleDB container per test binary.
package testdb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	neturl "net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/noixdev/pulsix/internal/db"
)

var (
	once sync.Once
	url  string
	errC error
	// admin is the bootstrap superuser pool opened once in start() and
	// reused by every call to Open and URL for the rest of the binary — see
	// start()'s comment for why opening one per test was worth avoiding. It
	// is never closed: it lives exactly as long as the container, which
	// this package also never tears down, relying on the process exit (or
	// testcontainers' own reaper) to clean both up.
	admin *db.DB
)

func start() {
	ctx := context.Background()
	// Register with the session's reaper, before the container exists, a
	// filter for the label the container gets, so a reaper removes it once
	// the binary ends, also when the session's reaper was shutting down
	// (backlog 3.170). Registered first, it also covers a start that fails
	// later (the port wait) and a binary killed during the start.
	guardID := newGuardID()
	if errC = guardContainer(ctx, testcontainers.ReadConfig().RyukDisabled, testcontainers.SessionID(), guardID); errC != nil {
		return
	}
	var c *postgres.PostgresContainer
	err := startWithRetry(func() error {
		var runErr error
		c, runErr = postgres.Run(ctx, "timescale/timescaledb:2.30.0-pg18",
			postgres.WithDatabase("pulsix"), postgres.WithUsername("pulsix"), postgres.WithPassword("pulsix"),
			testcontainers.WithLabels(map[string]string{guardLabel: guardID}),
			testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(90*time.Second)))
		return runErr
	}, time.Sleep, log.Printf)
	if err != nil {
		errC = err
		return
	}
	// Ready by its log is not yet published: under load Docker Desktop has
	// shown a ready container without the database port in its port map
	// (backlog 3.169), so the URL waits for the mapping.
	url, errC = waitForMappedPort(ctx, func(ctx context.Context) (string, error) {
		return c.ConnectionString(ctx, "sslmode=disable")
	}, func(ctx context.Context) (string, bool) {
		st, err := c.State(ctx)
		if err != nil { // unknown is not dead: keep waiting
			return "state unknown: " + err.Error(), true
		}
		return fmt.Sprintf("%s, exit code %d", st.Status, st.ExitCode), st.Running
	}, portWait, portPoll)
	if errC != nil {
		return
	}

	// Open the bootstrap superuser pool once here, instead of once per call
	// to Open or URL, and keep it for the rest of the binary — opening a
	// pool (and the connection(s) pgxpool.New's initial Ping makes) on
	// every single test was its own measurable cost on top of the
	// migration and truncate work it exists to do (backlog 3.46). It has to
	// be the superuser, not pulsix_app: migrations need DDL privileges —
	// creating tables, extensions and the pulsix_app role itself — that
	// pulsix_app deliberately does not have.
	admin, err = db.Open(ctx, url)
	if err != nil {
		errC = err
		return
	}

	// Migrate exactly once per test binary, for a cost reason on top of the
	// privilege one above: goose's own up-to-date check ("no migrations to
	// run") still means reading its bookkeeping table and walking the
	// embedded migration list on every single call, and nothing changes the
	// schema between one test and the next in a binary.
	errC = admin.Migrate(ctx)
}

// appRole is the least-privilege PostgreSQL role the returned *db.DB queries
// through, matching how the manager connects in production. Using it here
// instead of the container's bootstrap superuser is what makes row-level
// security policies actually apply: superusers and the schema owner are
// exempt from RLS regardless of FORCE ROW LEVEL SECURITY.
const appRole = "pulsix_app"

// appPoolMaxConns caps the pools Open and OpenTraced return at what pgxpool
// picks on a CI runner (max(4, NumCPU) with 4 cores). Uncapped, a pool on
// an 18-core laptop holds 18 connections, so a test that leaks a
// transaction per subtest passes locally and hangs in CI waiting for a
// fifth connection.
const appPoolMaxConns = 4

// appPoolURL is url with the pool capped at appPoolMaxConns, for the
// openers that take no explicit cap.
func appPoolURL(t *testing.T) string {
	t.Helper()
	u, err := neturl.Parse(url)
	fatalOnErr(t, err)
	q := u.Query()
	q.Set("pool_max_conns", strconv.Itoa(appPoolMaxConns))
	u.RawQuery = q.Encode()
	return u.String()
}

// Open returns a migrated DB, connected as the pulsix_app role so that
// row-level security policies apply to it. All tables are truncated when the
// test ends.
func Open(t *testing.T) *db.DB {
	t.Helper()
	once.Do(start)
	fatalOnErr(t, errC)

	ctx := context.Background()

	d, err := db.OpenAsRoleWithMaxConns(ctx, url, appRole, appPoolMaxConns)
	fatalOnErr(t, err)

	t.Cleanup(func() {
		// admin is the package-level bootstrap superuser pool opened once in
		// start() and shared by every test in the binary. pulsix_app is
		// deliberately not granted TRUNCATE, so the post-test cleanup always
		// runs through admin, never through d.
		truncateAll(ctx, t, admin)
		d.Close()
	})
	return d
}

// OpenTraced is Open with tracer installed on every connection of the
// returned pool, for tests that count the statements a path issues
// (backlog 3.32). Its connections run as pulsix_app like Open's, and all
// tables are truncated when the test ends.
func OpenTraced(t *testing.T, tracer pgx.QueryTracer) *db.DB {
	t.Helper()
	once.Do(start)
	fatalOnErr(t, errC)

	ctx := context.Background()
	d, err := db.OpenAsRoleWithTracer(ctx, appPoolURL(t), appRole, tracer)
	fatalOnErr(t, err)
	t.Cleanup(func() {
		truncateAll(ctx, t, admin)
		d.Close()
	})
	return d
}

// URL returns the raw connection string for the shared test database,
// already migrated, for tests that need to open their own *db.DB against a
// role Open's own pulsix_app-scoped *db.DB cannot express — namely
// internal/app's two-pool wiring test and the negative test asserting
// app.Build refuses to start when connected as a role that can bypass row-
// level security (Open always connects as pulsix_app, which by design
// never can). The connection this string opens is the bootstrap superuser
// Open uses internally for migrations, not pulsix_app.
//
// All tables are truncated when the test ends, the same as Open — a caller
// of URL is expected to open and close its own *db.DB(s) against it during
// the test, not hold one past t's cleanup.
func URL(t *testing.T) string {
	t.Helper()
	once.Do(start)
	fatalOnErr(t, errC)

	ctx := context.Background()
	t.Cleanup(func() {
		truncateAll(ctx, t, admin)
	})
	return url
}

// restoreOwner is the login role every FreshDatabase belongs to. Roles are
// cluster-wide, so it is created once per container and shared.
const restoreOwner = "pulsix_restore_owner"

// freshMu serializes the role bootstrap of FreshDatabase: CREATE ROLE and
// GRANT are cluster-wide and race with themselves.
var freshMu sync.Mutex

// FreshDatabase creates an empty database next to the shared one and returns
// the URL of its owner, for tests that need a database of their own: a
// restore target, or a schema below the newest version. The database has
// the timescaledb extension, created by the superuser the way an operator
// or a managed Postgres provides it, and nothing else in public. Its owner
// pulsix_restore_owner is a NOSUPERUSER login role holding pulsix_app WITH
// ADMIN OPTION — exactly the rights the migrations need, so whatever runs
// through the URL proves it needs no superuser. The database is dropped
// when the test ends.
func FreshDatabase(t *testing.T) (ownerURL string) {
	t.Helper()
	once.Do(start)
	fatalOnErr(t, errC)
	ctx := context.Background()

	var suffix [8]byte
	_, err := rand.Read(suffix[:])
	fatalOnErr(t, err)
	name := "pulsix_fresh_" + hex.EncodeToString(suffix[:])

	freshMu.Lock()
	err = ensureRestoreOwner(ctx, admin)
	freshMu.Unlock()
	fatalOnErr(t, err)

	quoted := pgx.Identifier{name}.Sanitize()
	_, err = admin.Pool().Exec(ctx, "CREATE DATABASE "+quoted+" OWNER "+restoreOwner+" TEMPLATE template0")
	fatalOnErr(t, err)
	t.Cleanup(func() {
		// FORCE ends whatever a test left connected, TimescaleDB's own
		// background workers included.
		if _, err := admin.Pool().Exec(ctx, "DROP DATABASE IF EXISTS "+quoted+" WITH (FORCE)"); err != nil {
			t.Errorf("drop fresh database %s: %v", name, err)
		}
	})

	superURL, err := withDatabase(url, name, nil)
	fatalOnErr(t, err)
	super, err := db.Open(ctx, superURL)
	fatalOnErr(t, err)
	_, err = super.Pool().Exec(ctx, "CREATE EXTENSION IF NOT EXISTS timescaledb")
	super.Close()
	fatalOnErr(t, err)

	ownerURL, err = withDatabase(url, name, neturl.UserPassword(restoreOwner, restoreOwner))
	fatalOnErr(t, err)
	return ownerURL
}

// ensureRestoreOwner creates the FreshDatabase owner role once per cluster.
func ensureRestoreOwner(ctx context.Context, admin *db.DB) error {
	if _, err := admin.Pool().Exec(ctx, `DO $$ BEGIN
		IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = '`+restoreOwner+`') THEN
			CREATE ROLE `+restoreOwner+` NOSUPERUSER NOCREATEDB NOCREATEROLE LOGIN PASSWORD '`+restoreOwner+`';
		END IF;
	END $$`); err != nil {
		return fmt.Errorf("create %s: %w", restoreOwner, err)
	}
	if _, err := admin.Pool().Exec(ctx, "GRANT "+appRole+" TO "+restoreOwner+" WITH ADMIN OPTION"); err != nil {
		return fmt.Errorf("grant %s to %s: %w", appRole, restoreOwner, err)
	}
	return nil
}

// withDatabase returns raw with its database replaced by name and, when user
// is not nil, its credentials replaced by user.
func withDatabase(raw, name string, user *neturl.Userinfo) (string, error) {
	u, err := neturl.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse database url: %w", err)
	}
	u.Path = "/" + name
	if user != nil {
		u.User = user
	}
	return u.String(), nil
}

// truncateAll empties every table (except goose's own bookkeeping table)
// through admin, the bootstrap superuser connection — pulsix_app is
// deliberately not granted TRUNCATE. Shared by Open and URL's cleanup.
func truncateAll(ctx context.Context, t *testing.T, admin *db.DB) {
	t.Helper()
	// One multi-table TRUNCATE instead of one statement per table: measured
	// roughly 10x faster once the schema grew past a few dozen tables,
	// several of them TimescaleDB hypertables (backlog 3.46). The real
	// mechanism isn't pinned down — both forms run inside this one DO
	// block's single transaction, so "every lock taken together instead of
	// one at a time" cannot by itself explain a tenfold gap. The likelier
	// causes are CASCADE re-walking FK-reachable tables once per statement
	// across the old loop's dozens of statements, and the per-statement
	// plpgsql EXECUTE parse/plan, but neither was isolated to confirm it —
	// read this as "measured faster", not as a verified why.
	//
	// The table list is still built from pg_tables inside the same DO
	// block, at truncate time, so a migration that adds a table tomorrow is
	// still covered automatically — nothing here names a table by hand.
	// ORDER BY makes the lock-acquisition order deterministic: harmless
	// today (tests run sequentially), but cheap insurance against a
	// deadlock between two truncates once something runs them concurrently
	// against the one admin pool this package now shares.
	//
	// A failing truncate must be loud: silently leaving rows behind makes
	// the next test fail somewhere unrelated.
	if _, err := admin.Pool().Exec(ctx, `DO $$
	DECLARE tables text;
	BEGIN
		SELECT string_agg(quote_ident(tablename), ', ' ORDER BY tablename) INTO tables
			FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version';
		IF tables IS NOT NULL THEN
			EXECUTE 'TRUNCATE TABLE ' || tables || ' CASCADE';
		END IF;
	END $$;`); err != nil {
		t.Errorf("truncate tables after test: %v", err)
	}
}

// fataler is the subset of *testing.T that fatalOnErr needs. It exists so
// the failure branch can be exercised by a plain fake in fatal_test.go
// instead of a real *testing.T, whose Fatal aborts the calling goroutine.
type fataler interface {
	Helper()
	Fatal(args ...any)
}

// fatalOnErr fails the test immediately if err is non-nil. Shared by every
// setup step in Open so the failure path is a single, directly testable
// statement instead of three duplicated inline checks.
func fatalOnErr(t fataler, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
