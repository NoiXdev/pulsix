package backup_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/backup"
)

// TestDirStorageRefusalsName: a backup folder that is a file, an object
// name that is a directory, an unreadable object and a folder that does
// not let a partial file go are reported naming what failed; a cancelled
// listing stops.
func TestDirStorageRefusalsName(t *testing.T) {
	ctx := context.Background()

	t.Run("the folder is a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "not-a-folder")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		s := backup.NewDirStorage(file)
		if _, err := s.Put(ctx, "a.pxbak", strings.NewReader("x")); err == nil || !strings.HasPrefix(err.Error(), "create backup folder: ") {
			t.Fatalf("Put = %v", err)
		}
		if _, err := s.List(ctx); err == nil || !strings.HasPrefix(err.Error(), "list backup folder: ") {
			t.Fatalf("List = %v", err)
		}
		if _, err := s.(backup.PartialCleaner).CleanPartials(ctx); err == nil || !strings.HasPrefix(err.Error(), "list backup folder: ") {
			t.Fatalf("CleanPartials = %v", err)
		}
	})

	t.Run("the name is taken by a folder", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, "a.pxbak", "inside"), 0o750); err != nil {
			t.Fatal(err)
		}
		s := backup.NewDirStorage(dir)
		if _, err := s.Put(ctx, "a.pxbak", strings.NewReader("x")); err == nil || !strings.HasPrefix(err.Error(), "publish a.pxbak: ") {
			t.Fatalf("Put = %v", err)
		}
		if err := s.Delete(ctx, "a.pxbak"); err == nil || !strings.HasPrefix(err.Error(), "delete a.pxbak: ") {
			t.Fatalf("Delete = %v", err)
		}
	})

	t.Run("an unreadable object is listed as damaged", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads every file")
		}
		dir := t.TempDir()
		path := filepath.Join(dir, "locked.pxbak")
		if err := os.WriteFile(path, backupFile(t, time.Now(), "manual", "payload"), 0o000); err != nil {
			t.Fatal(err)
		}
		objs, err := backup.NewDirStorage(dir).List(ctx)
		if err != nil || len(objs) != 1 || objs[0].HeaderErr == nil || !strings.HasPrefix(objs[0].HeaderErr.Error(), "open locked.pxbak: ") {
			t.Fatalf("List = %+v, %v", objs, err)
		}
	})

	t.Run("a partial file that cannot go", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root removes from read-only folders")
		}
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.pxbak.partial"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		n, err := backup.NewDirStorage(dir).(backup.PartialCleaner).CleanPartials(ctx)
		if n != 0 || err == nil || !strings.HasPrefix(err.Error(), "remove a.pxbak.partial: ") {
			t.Fatalf("CleanPartials = %d, %v", n, err)
		}
	})

	t.Run("a cancelled listing stops", func(t *testing.T) {
		dir := t.TempDir()
		for _, name := range []string{"a.pxbak", "b.pxbak.partial"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		dead, cancel := context.WithCancel(ctx)
		cancel()
		s := backup.NewDirStorage(dir)
		if _, err := s.List(dead); err != context.Canceled {
			t.Fatalf("List = %v", err)
		}
		if n, err := s.(backup.PartialCleaner).CleanPartials(dead); n != 0 || err != context.Canceled {
			t.Fatalf("CleanPartials = %d, %v", n, err)
		}
	})
}
