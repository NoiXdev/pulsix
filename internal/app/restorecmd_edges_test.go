package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/noixdev/pulsix/internal/backup"
)

// TestConfirmReplaceAtATerminal: replacing a database asks at a terminal;
// only "restore" goes ahead, an unreadable answer is an error.
func TestConfirmReplaceAtATerminal(t *testing.T) {
	ask := func(stdin io.Reader) (bool, error) {
		var stderr bytes.Buffer
		ok, err := confirmReplace(RestoreOptions{Replace: true, Stdin: stdin, StdinIsTerminal: true}, false, &stderr)
		if !strings.Contains(stderr.String(), "Type restore to continue") {
			t.Fatalf("prompt %q", stderr.String())
		}
		return ok, err
	}
	for answer, want := range map[string]bool{"restore\n": true, "restore": true, "restore\r\n": true, "yes\n": false} {
		ok, err := ask(strings.NewReader(answer))
		if ok != want || (want && err != nil) || (!want && err == nil) {
			t.Errorf("answer %q = %v, %v; want %v", answer, ok, err, want)
		}
	}
	if _, err := ask(iotest.ErrReader(errors.New("tty gone"))); err == nil || !strings.HasPrefix(err.Error(), "read the confirmation: ") {
		t.Fatalf("unreadable answer: %v", err)
	}
	if _, err := confirmReplace(RestoreOptions{Replace: true}, false, io.Discard); err == nil || !strings.Contains(err.Error(), "add --yes") {
		t.Fatalf("no terminal: %v", err)
	}
}

// TestSpoolStandardInput: a backup piped in is copied to a temporary file
// that holds exactly what came in; no input, or input that breaks off, is
// an error that leaves no file behind.
func TestSpoolStandardInput(t *testing.T) {
	path, err := spool(strings.NewReader("backup bytes"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(path) })
	if got, err := os.ReadFile(path); err != nil || string(got) != "backup bytes" {
		t.Fatalf("spooled %q, %v", got, err)
	}
	if _, err := spool(nil); err == nil || !strings.Contains(err.Error(), "no standard input") {
		t.Fatalf("nil input: %v", err)
	}
	if p, err := spool(iotest.ErrReader(errors.New("pipe broke"))); err == nil || !strings.HasPrefix(err.Error(), "spool standard input: ") {
		t.Fatalf("broken input: %q, %v", p, err)
	}
}

// TestListBackupsEdges: an empty folder says so; a damaged object whose
// name is a backup name still shows when and what it was from the name; a
// listing failure names the storage.
func TestListBackupsEdges(t *testing.T) {
	var out bytes.Buffer
	if err := listBackups(context.Background(), listedStorage{}, &out); err != nil || !strings.HasPrefix(out.String(), "No backups in ") {
		t.Fatalf("empty listing = %q, %v", out.String(), err)
	}
	at := time.Date(2026, 11, 2, 3, 0, 0, 0, time.UTC)
	out.Reset()
	st := listedStorage{objs: []backup.Object{{Name: backup.ObjectName(at, "manual"), Size: 5, HeaderErr: backup.ErrNotABackup}}}
	if err := listBackups(context.Background(), st, &out); err != nil || !strings.Contains(out.String(), "2026-11-02 03:00:00") || !strings.Contains(out.String(), "damaged") {
		t.Fatalf("damaged listing = %q, %v", out.String(), err)
	}
}

// erringStorage cannot list.
type erringStorage struct{ listedStorage }

func (erringStorage) List(context.Context) ([]backup.Object, error) {
	return nil, errors.New("bucket gone")
}

// TestListBackupsNamesTheStorage: a listing failure names the storage.
func TestListBackupsNamesTheStorage(t *testing.T) {
	if err := listBackups(context.Background(), erringStorage{}, io.Discard); err == nil || !strings.HasPrefix(err.Error(), "list fixed: ") {
		t.Fatalf("err = %v", err)
	}
}
