package script

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestCommandEnvFiltersPathAsRoot: with a guard (the agent runs as root)
// a Mac's PATH is only the system directories macOS protects
// (/usr/local left out whoever owns it), other Unix systems keep the
// directories of unixPath that pass, in order; with none left it is a
// path that names nothing, never empty (an empty element is the working
// directory). Windows is unchanged.
func TestCommandEnvFiltersPathAsRoot(t *testing.T) {
	lookup := func(string) (string, bool) { return "", false }
	userOwned := func(dir string) error {
		if strings.HasPrefix(dir, "/usr/local/") {
			return errors.New(dir + " is owned by uid 501, not by root")
		}
		return nil
	}
	pass := func(string) error { return nil }
	for _, tc := range []struct {
		goos    string
		safeDir func(string) error
		want    string
	}{
		{"linux", userOwned, "PATH=/usr/sbin:/usr/bin:/sbin:/bin"},
		{"linux", pass, "PATH=" + unixPath},
		{"freebsd", userOwned, "PATH=/usr/sbin:/usr/bin:/sbin:/bin"},
		{"darwin", pass, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"},
		{"darwin", userOwned, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"},
		{"darwin", nil, "PATH=" + unixPath}, // not root: as before
	} {
		want := []string{tc.want, "LANG=C", "LC_ALL=C"}
		if got := commandEnv(tc.goos, lookup, tc.safeDir); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", tc.goos, got, want)
		}
	}
	for goos, dirs := range map[string]string{"linux": unixPath, "darwin": darwinRootPath} {
		var asked []string
		none := func(dir string) error { asked = append(asked, dir); return errors.New("refused") }
		if got := commandEnv(goos, lookup, none); !slices.Equal(got, []string{"PATH=/nonexistent", "LANG=C", "LC_ALL=C"}) {
			t.Errorf("%s, nothing passes: %q", goos, got)
		}
		if !slices.Equal(asked, strings.Split(dirs, ":")) {
			t.Errorf("%s: asked %q, want every entry of %q", goos, asked, dirs)
		}
	}
	none := func(string) error { return errors.New("refused") }
	vars := map[string]string{"SystemRoot": `C:\Windows`}
	winLookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	if got, plain := commandEnv("windows", winLookup, none), commandEnv("windows", winLookup, nil); !slices.Equal(got, plain) {
		t.Errorf("windows with a guard: %q, want %q", got, plain)
	}
}
