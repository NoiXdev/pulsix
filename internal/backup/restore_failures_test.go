package backup_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/noixdev/pulsix/internal/backup"
)

// headerLen is the length of data's plaintext header.
func headerLen(t *testing.T, data []byte) int {
	t.Helper()
	r := bytes.NewReader(data)
	if _, err := backup.ReadHeader(r); err != nil {
		t.Fatal(err)
	}
	return len(data) - r.Len()
}

// secondPass opens first on the verifying pass and second on the loading
// one.
func secondPass(first []byte, second func() (io.ReadCloser, error)) func() (io.ReadCloser, error) {
	calls := 0
	return func() (io.ReadCloser, error) {
		calls++
		if calls == 1 {
			return io.NopCloser(bytes.NewReader(first)), nil
		}
		return second()
	}
}

// TestRestoreFailuresNameTheStep: a restore that fails names the step, and
// one that fails after the wipe is ErrRestoreIncomplete. The context ending
// at each step, a test hook failing and the file changing between the
// verifying and the loading pass all stop it.
func TestRestoreFailuresNameTheStep(t *testing.T) {
	data, newest := oldBackup(t)
	other, _ := oldBackup(t)
	boom := errors.New("boom")
	n := headerLen(t, data)
	badCipher := append(append([]byte{}, data[:n]...), []byte("not an encrypted stream")...)

	for _, tc := range []struct {
		name           string
		open           func() (io.ReadCloser, error)
		setup          func(opts *backup.RestoreOptions, cancel context.CancelFunc)
		endedAtStart   bool
		wantErr        error
		wantMsg        string
		wantIncomplete bool
	}{
		{name: "context ended before the emptiness check", endedAtStart: true, wantErr: context.Canceled,
			wantMsg: "restore: is empty: "},
		{name: "context ends before the wipe", wantErr: context.Canceled, wantMsg: "restore: wipe: begin: ",
			setup: func(opts *backup.RestoreOptions, cancel context.CancelFunc) {
				opts.BeforeWipe = func(context.Context) error { cancel(); return nil }
			}},
		{name: "hook after the wipe fails", wantErr: boom, wantMsg: "after wipe: boom", wantIncomplete: true,
			setup: func(opts *backup.RestoreOptions, _ context.CancelFunc) {
				backup.SetAfterWipe(opts, func(*pgxpool.Pool) error { return boom })
			}},
		{name: "context ends before the migration", wantErr: context.Canceled, wantIncomplete: true,
			setup: func(opts *backup.RestoreOptions, cancel context.CancelFunc) {
				backup.SetAfterWipe(opts, func(*pgxpool.Pool) error { cancel(); return nil })
			}},
		{name: "context ends before the load", wantErr: context.Canceled, wantMsg: "load: begin: ", wantIncomplete: true,
			setup: func(opts *backup.RestoreOptions, cancel context.CancelFunc) {
				backup.SetAfterMigrate(opts, func(*pgxpool.Pool) error { cancel(); return nil })
			}},
		{name: "second open fails", wantErr: boom, wantMsg: "open backup: boom", wantIncomplete: true,
			open: secondPass(data, func() (io.ReadCloser, error) { return nil, boom })},
		{name: "second pass has no header", wantErr: backup.ErrNotABackup, wantIncomplete: true,
			open: secondPass(data, func() (io.ReadCloser, error) { return io.NopCloser(strings.NewReader("")), nil })},
		{name: "second pass is not encrypted", wantIncomplete: true,
			open: secondPass(data, func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(badCipher)), nil })},
		{name: "second pass is another backup", wantErr: backup.ErrCorrupt, wantMsg: "backup: corrupt backup file: the backup changed between verifying and loading it",
			wantIncomplete: true,
			open:           secondPass(data, func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(other)), nil })},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := targetDB(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if tc.endedAtStart {
				cancel()
			}
			opts := backup.RestoreOptions{BinarySchemaVersion: newest}
			if tc.setup != nil {
				tc.setup(&opts, cancel)
			}
			open := tc.open
			if open == nil {
				open = opener(data)
			}
			_, err := backup.Restore(ctx, target, testKey, open, opts)
			if err == nil {
				t.Fatal("restore succeeded")
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Errorf("err = %v, want %v", err, tc.wantErr)
			}
			if !strings.HasPrefix(err.Error(), "restore: ") || !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("err = %q, want the restore context and %q", err, tc.wantMsg)
			}
			if errors.Is(err, backup.ErrRestoreIncomplete) != tc.wantIncomplete {
				t.Errorf("err = %v, incomplete %v, want %v", err, !tc.wantIncomplete, tc.wantIncomplete)
			}
			if n := organizationCount(t, target.Pool()); n != 0 {
				t.Errorf("%d organizations after a failed restore, want none", n)
			}
		})
	}
}

// failingWriter accepts limit bytes and then fails.
type failingWriter struct {
	limit int
	err   error
}

func (w *failingWriter) Write(p []byte) (int, error) {
	if len(p) > w.limit {
		n := w.limit
		w.limit = 0
		return n, w.err
	}
	w.limit -= len(p)
	return len(p), nil
}

// TestDumpFailuresNameTheStep: a dump whose destination fails or whose
// context has ended fails with the dump context and the cause, instead of
// a short file reported as written.
func TestDumpFailuresNameTheStep(t *testing.T) {
	src := sourceDB(t)
	data, _ := dumpBytes(t, src.Pool(), backup.DumpOptions{})
	n := headerLen(t, data)
	boom := errors.New("disk full")
	for _, tc := range []struct {
		name    string
		limit   int
		wantMsg string
	}{
		{"header", 0, "dump: "},
		{"encryption header", n, "dump: start backup encryption: "},
		// The compressed stream is written when it is closed.
		{"encrypted stream", n + 200, "dump: finish backup encryption: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := backup.Dump(context.Background(), src.Pool(), testKey, &failingWriter{limit: tc.limit, err: boom}, backup.DumpOptions{Kind: "manual"})
			if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want %v with prefix %q", err, boom, tc.wantMsg)
			}
		})
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := backup.Dump(ctx, src.Pool(), testKey, io.Discard, backup.DumpOptions{}); !errors.Is(err, context.Canceled) ||
		!strings.HasPrefix(err.Error(), "dump: begin snapshot: ") {
		t.Fatalf("dump on an ended context: %v", err)
	}
}
