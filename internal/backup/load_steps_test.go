package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
)

// loadTx opens a transaction on the shared migrated database as its schema
// owner; it is rolled back when the test ends, so nothing it loads stays.
func loadTx(t *testing.T) (pgx.Tx, []tableInfo) {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, testdb.URL(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	tx, err := d.Pool().Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	tables, err := listTables(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	return tx, tables
}

// abortedTx is loadTx after a failed statement: every later statement in
// it fails, which is how the load's database-failure branches are reached.
func abortedTx(t *testing.T) (pgx.Tx, []tableInfo) {
	t.Helper()
	tx, tables := loadTx(t)
	if _, err := tx.Exec(context.Background(), "SELECT 1/0"); err == nil {
		t.Fatal("the division by zero did not fail")
	}
	return tx, tables
}

// frameTable is one table frame of a hand-built stream.
type frameTable struct {
	name    string
	columns []string
	data    string
	rows    int64
}

// frameStream writes tables and then m as a frame stream.
func frameStream(t *testing.T, m Manifest, tables ...frameTable) *FrameReader {
	t.Helper()
	var buf bytes.Buffer
	fw := NewFrameWriter(&buf)
	for _, ft := range tables {
		if err := fw.Begin(ft.name, ft.columns); err != nil {
			t.Fatal(err)
		}
		if ft.data != "" {
			if _, err := fw.Write([]byte(ft.data)); err != nil {
				t.Fatal(err)
			}
		}
		if err := fw.End(ft.rows); err != nil {
			t.Fatal(err)
		}
	}
	if err := fw.Manifest(m); err != nil {
		t.Fatal(err)
	}
	return NewFrameReader(&buf)
}

// TestCopyTablesRefuses: the load refuses a stream that does not fit the
// schema it migrated to, or that differs from the verified manifest, with
// the table and the mismatch named.
func TestCopyTablesRefuses(t *testing.T) {
	header := Header{FormatVersion: FormatVersion, SchemaVersion: 42, CreatedAt: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
	setting := frameTable{name: "instance_settings", columns: []string{"key", "value"}, data: "load-steps-test\t{}\n", rows: 1}
	oneSetting := Manifest{Header: header, Tables: []TableCount{{Name: "instance_settings", Rows: 1}}}
	for _, tc := range []struct {
		name    string
		stream  func(t *testing.T) *FrameReader
		want    Manifest
		wantErr error
		wantMsg string
	}{
		{
			name: "table the schema does not have",
			stream: func(t *testing.T) *FrameReader {
				return frameStream(t, Manifest{Header: header}, frameTable{name: "no_such_table", columns: []string{"id"}})
			},
			want:    Manifest{Header: header},
			wantMsg: "load: the backup has table no_such_table, which schema version 42 does not",
		},
		{
			name: "column the schema does not store",
			stream: func(t *testing.T) *FrameReader {
				return frameStream(t, Manifest{Header: header}, frameTable{name: "instance_settings", columns: []string{"key", "colour"}})
			},
			want:    Manifest{Header: header},
			wantMsg: "load: the backup has column instance_settings.colour, which schema version 42 does not store",
		},
		{
			name: "rows that do not copy",
			stream: func(t *testing.T) *FrameReader {
				return frameStream(t, oneSetting, frameTable{name: "instance_settings", columns: []string{"key", "value"}, data: "only-one-field\n", rows: 1})
			},
			want:    oneSetting,
			wantMsg: "load: copy instance_settings: ",
		},
		{
			name: "stream that is not a frame stream",
			stream: func(*testing.T) *FrameReader {
				return NewFrameReader(strings.NewReader("garbage"))
			},
			want:    oneSetting,
			wantErr: ErrCorrupt,
		},
		{
			name: "manifest unlike the verified one",
			stream: func(t *testing.T) *FrameReader {
				changed := oneSetting
				changed.Header.SchemaVersion = 43
				return frameStream(t, changed, setting)
			},
			want:    oneSetting,
			wantErr: ErrCorrupt,
			wantMsg: "backup: corrupt backup file: the backup changed between verifying and loading it",
		},
		{
			name: "row count unlike the manifest's",
			stream: func(t *testing.T) *FrameReader {
				return frameStream(t, Manifest{Header: header, Tables: []TableCount{{Name: "instance_settings", Rows: 2}}}, setting)
			},
			want:    Manifest{Header: header, Tables: []TableCount{{Name: "instance_settings", Rows: 2}}},
			wantMsg: "load: loaded [{instance_settings 1}] rows, the manifest lists [{instance_settings 2}]",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, tables := loadTx(t)
			err := copyTables(context.Background(), tx, tc.stream(t), tables, tc.want)
			if err == nil {
				t.Fatal("copyTables accepted the stream")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
			if !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Errorf("err = %q, want prefix %q", err, tc.wantMsg)
			}
		})
	}
}

// TestLoadStepsHandBackDatabaseFailures: each step of the load that writes
// or reads in the load's transaction hands a failure back with the step
// named, so the restore stops instead of committing half a load.
func TestLoadStepsHandBackDatabaseFailures(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name    string
		step    func(tx pgx.Tx, tables []tableInfo) error
		wantMsg string
	}{
		{"lock the core tables", func(tx pgx.Tx, tables []tableInfo) error { return refuseNonEmptyCore(ctx, tx, tables) },
			"load: lock users, organizations, org_memberships: "},
		{"end the sessions", func(tx pgx.Tx, tables []tableInfo) error { return endSessions(ctx, tx, tables) },
			"load: end the restored sessions: "},
		{"renew the resolve generations", func(tx pgx.Tx, tables []tableInfo) error { return renewResolveGenerations(ctx, tx, tables) },
			"load: renew the resolve generations: "},
		{"abandon running attempts", func(tx pgx.Tx, _ []tableInfo) error { return abandonRunningAttempts(ctx, tx) },
			"load: look for backup_runs: "},
		{"write the restore marker", func(tx pgx.Tx, _ []tableInfo) error { return writeRestoreMarker(ctx, tx, time.Now()) },
			"load: read the database clock: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx, tables := abortedTx(t)
			err := tc.step(tx, tables)
			if err == nil || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want prefix %q", err, tc.wantMsg)
			}
			if !strings.Contains(err.Error(), "current transaction is aborted") {
				t.Errorf("err = %v, want the database's own failure wrapped", err)
			}
		})
	}
}

// TestLoadStepsWithoutTheirTables: a backup schema without the core tables,
// the sessions or the resolve generation column has nothing to lock, end or
// renew, and the steps succeed without touching the database.
func TestLoadStepsWithoutTheirTables(t *testing.T) {
	ctx := context.Background()
	tx, _ := abortedTx(t)
	old := []tableInfo{{name: "organizations", columns: []string{"id", "slug", "name"}}}
	for name, err := range map[string]error{
		"lock":  refuseNonEmptyCore(ctx, tx, nil),
		"end":   endSessions(ctx, tx, old),
		"renew": renewResolveGenerations(ctx, tx, old),
	} {
		if err != nil {
			t.Errorf("%s without its tables: %v", name, err)
		}
	}
}

// TestWriteRestoreMarkerFailsWithoutItsTable: a marker that cannot be
// written fails the load with the step named.
func TestWriteRestoreMarkerFailsWithoutItsTable(t *testing.T) {
	tx, _ := loadTx(t)
	if _, err := tx.Exec(context.Background(), "DROP TABLE instance_settings"); err != nil {
		t.Fatal(err)
	}
	err := writeRestoreMarker(context.Background(), tx, time.Now())
	if err == nil || !strings.HasPrefix(err.Error(), "load: write the restore marker: ") {
		t.Fatalf("err = %v, want the marker write named", err)
	}
}

// limitWriter accepts limit bytes and then fails.
type limitWriter struct {
	limit int
	err   error
}

func (w *limitWriter) Write(p []byte) (int, error) {
	if len(p) > w.limit {
		n := w.limit
		w.limit = 0
		return n, w.err
	}
	w.limit -= len(p)
	return len(p), nil
}

// TestDumpTableFailures: a table frame that cannot be opened, a table that
// cannot be copied, and a destination that fails while the rows or the
// table's end are written all fail the table with its name, so the dump
// stops instead of recording a short table.
func TestDumpTableFailures(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("disk full")
	// goose's own table always has rows on the migrated database.
	goose := tableInfo{name: gooseTable, columns: []string{"version_id"}}

	tx, _ := loadTx(t)
	var whole, begin bytes.Buffer
	if _, err := dumpTable(ctx, tx, NewFrameWriter(&whole), goose); err != nil {
		t.Fatal(err)
	}
	if err := NewFrameWriter(&begin).Begin(goose.name, goose.columns); err != nil {
		t.Fatal(err)
	}

	open := NewFrameWriter(io.Discard)
	if err := open.Begin("other", []string{"id"}); err != nil {
		t.Fatal(err)
	}
	if _, err := dumpTable(ctx, tx, open, goose); err == nil {
		t.Error("dumpTable inside another table's frame: nil error")
	}
	for _, tc := range []struct {
		name    string
		fw      *FrameWriter
		table   tableInfo
		wantErr error
		wantMsg string
	}{
		{"rows do not reach the destination", NewFrameWriter(&limitWriter{limit: begin.Len(), err: boom}), goose, boom, "copy " + gooseTable + ": "},
		{"table end does not reach the destination", NewFrameWriter(&limitWriter{limit: whole.Len() - 1, err: boom}), goose, boom, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rows, err := dumpTable(ctx, tx, tc.fw, tc.table)
			if !errors.Is(err, tc.wantErr) || !strings.HasPrefix(err.Error(), tc.wantMsg) || rows != 0 {
				t.Fatalf("dumpTable = %d, %v; want %v with prefix %q", rows, err, tc.wantErr, tc.wantMsg)
			}
		})
	}
	// Last: a failed COPY aborts the transaction.
	if _, err := dumpTable(ctx, tx, NewFrameWriter(io.Discard), tableInfo{name: "no_such_table", columns: []string{"id"}}); err == nil ||
		!strings.HasPrefix(err.Error(), "copy no_such_table: ") {
		t.Fatalf("dump of a table that is not there: %v", err)
	}
}
