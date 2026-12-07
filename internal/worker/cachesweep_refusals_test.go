package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestRemoveStaleRepoCachesReportsWhatItCouldNotDo: a cache root that is
// a file, an organization folder it cannot open or list, and a stale
// clone it cannot move are reported naming the path; what it could
// remove it still removes.
func TestRemoveStaleRepoCachesReportsWhatItCouldNotDo(t *testing.T) {
	l := NewLoop(cfgFor(t.TempDir(), zoneID), &fakeWorkerClient{}, &scriptExecutor{})
	org := uuid.Must(uuid.NewV7())

	t.Run("the cache root is a file", func(t *testing.T) {
		file := filepath.Join(t.TempDir(), "cache")
		if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := l.removeStaleRepoCaches(t.Context(), file, org, nil); err == nil || !strings.HasPrefix(err.Error(), "open the repo cache: ") {
			t.Fatalf("err = %v", err)
		}
	})

	if os.Geteuid() == 0 {
		t.Skip("root reads and writes every folder")
	}

	t.Run("an organization folder that cannot be read", func(t *testing.T) {
		root := t.TempDir()
		orgDir := filepath.Join(root, org.String())
		mkdirs(t, root, org.String()+"/"+uuid.Must(uuid.NewV7()).String())
		if err := os.Chmod(orgDir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(orgDir, 0o700) })
		_, err := l.removeStaleRepoCaches(t.Context(), root, org, nil)
		if err == nil || !strings.Contains(err.Error(), orgDir) {
			t.Fatalf("err = %v, want one naming %s", err, orgDir)
		}
	})

	t.Run("a stale clone in a folder that does not let it go", func(t *testing.T) {
		root := t.TempDir()
		stale := uuid.Must(uuid.NewV7()).String()
		other := uuid.Must(uuid.NewV7()).String()
		mkdirs(t, root, org.String()+"/"+stale, other+"/x")
		orgDir := filepath.Join(root, org.String())
		if err := os.Chmod(orgDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(orgDir, 0o700) })
		removed, err := l.removeStaleRepoCaches(t.Context(), root, org, nil)
		if err == nil || !strings.Contains(err.Error(), "remove "+filepath.Join(orgDir, stale)+": ") {
			t.Fatalf("err = %v", err)
		}
		if len(removed) != 1 || removed[0] != other {
			t.Fatalf("removed %v, want the other organization's folder", removed)
		}
	})
}
