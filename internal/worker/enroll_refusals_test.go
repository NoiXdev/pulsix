package worker

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestEnrollRefusesAnIdentityFolderItCannotWrite: an identity folder that
// cannot be created or written is refused before the single-use token is
// spent, and EnsureIdentity without a bundle or a token says what is
// missing.
func TestEnrollRefusesAnIdentityFolderItCannotWrite(t *testing.T) {
	h := newHarness(t)

	t.Run("the folder is under a file", func(t *testing.T) {
		cfg := tokenConfig(t, h.token(t, "fra-ro-1"))
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		cfg.CertPath = filepath.Join(blocker, "identity", "worker.crt")
		err := ensureIdentity(t.Context(), cfg, quiet(), time.Now, nil)
		if err == nil || !strings.HasPrefix(err.Error(), "create identity directory ") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("the folder is read-only", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root writes into read-only folders")
		}
		cfg := tokenConfig(t, h.token(t, "fra-ro-2"))
		dir := filepath.Dir(cfg.CertPath)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
		err := ensureIdentity(t.Context(), cfg, quiet(), time.Now, nil)
		if err == nil || !strings.Contains(err.Error(), "is read-only (mount it writable)") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("no bundle and no token", func(t *testing.T) {
		if err := EnsureIdentity(t.Context(), tokenConfig(t, ""), quiet()); err == nil || !strings.Contains(err.Error(), envEnrollToken) {
			t.Fatalf("err = %v", err)
		}
	})
}
