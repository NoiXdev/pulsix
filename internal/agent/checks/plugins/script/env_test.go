package script

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

// TestCommandEnvFiltersPathAsRoot: with a guard (the agent runs as root)
// the Unix PATH keeps only directories that pass it, in order; with none
// left it is a path that names nothing, never empty (an empty element is
// the working directory). Windows is unchanged.
func TestCommandEnvFiltersPathAsRoot(t *testing.T) {
	lookup := func(string) (string, bool) { return "", false }
	userOwned := func(dir string) error {
		if strings.HasPrefix(dir, "/usr/local/") {
			return errors.New(dir + " is owned by uid 501, not by root")
		}
		return nil
	}
	want := []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C", "LC_ALL=C"}
	for _, goos := range []string{"darwin", "linux"} {
		if got := commandEnv(goos, lookup, userOwned); !slices.Equal(got, want) {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
	var asked []string
	none := func(dir string) error { asked = append(asked, dir); return errors.New("refused") }
	if got := commandEnv("darwin", lookup, none); !slices.Equal(got, []string{"PATH=/nonexistent", "LANG=C", "LC_ALL=C"}) {
		t.Errorf("nothing passes: %q", got)
	}
	if !slices.Equal(asked, strings.Split(unixPath, ":")) {
		t.Errorf("asked %q, want every entry of %q", asked, unixPath)
	}
	vars := map[string]string{"SystemRoot": `C:\Windows`}
	winLookup := func(k string) (string, bool) { v, ok := vars[k]; return v, ok }
	if got, plain := commandEnv("windows", winLookup, none), commandEnv("windows", winLookup, nil); !slices.Equal(got, plain) {
		t.Errorf("windows with a guard: %q, want %q", got, plain)
	}
}
