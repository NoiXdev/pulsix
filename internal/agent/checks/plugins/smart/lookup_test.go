package smart

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

func TestSmartctlCandidates(t *testing.T) {
	unix := []string{"/usr/sbin/smartctl", "/usr/local/sbin/smartctl", "/opt/homebrew/sbin/smartctl", "/opt/homebrew/bin/smartctl", "/usr/local/bin/smartctl", "/opt/local/sbin/smartctl", "/opt/local/bin/smartctl"}
	for _, tc := range []struct {
		goos string
		env  map[string]string
		want []string
	}{
		{"linux", nil, unix},
		{"darwin", nil, append([]string{"/Library/PulsixAgent/bin/smartctl"}, unix...)},
		{"windows", nil, []string{`C:\Program Files\smartmontools\bin\smartctl.exe`}},
		{"windows", map[string]string{"ProgramFiles": `C:\Program Files`}, []string{`C:\Program Files\smartmontools\bin\smartctl.exe`}},
		{"windows", map[string]string{"ProgramFiles": `D:\Apps\`}, []string{`D:\Apps\smartmontools\bin\smartctl.exe`}},
	} {
		l := locator{goos: tc.goos, getenv: func(k string) string { return tc.env[k] }}
		if got := l.candidates(); !slices.Equal(got, tc.want) {
			t.Errorf("%s %v: %q, want %q", tc.goos, tc.env, got, tc.want)
		}
	}
}

// fakeLocator finds exactly the names in found; "smartctl" (the PATH
// lookup) resolves to fromPath.
func fakeLocator(goos, fromPath string, found ...string) locator {
	return locator{
		goos:   goos,
		getenv: func(string) string { return "" },
		lookPath: func(name string) (string, error) {
			if !slices.Contains(found, name) {
				return "", errors.New("not found")
			}
			if name == "smartctl" {
				return fromPath, nil
			}
			return name, nil
		},
		isAbs: func(p string) bool {
			return strings.HasPrefix(p, "/") || (len(p) > 2 && p[1] == ':' && p[2] == '\\')
		},
	}
}

// TestFindSmartctl: the standard locations first, in order, PATH only as
// the fallback off Windows; on Windows only the installer's location
// counts. Nothing usable is the install hint.
func TestFindSmartctl(t *testing.T) {
	const winStd = `C:\Program Files\smartmontools\bin\smartctl.exe`
	for _, tc := range []struct {
		desc     string
		goos     string
		fromPath string
		found    []string
		want     string // "" means errNotFound
	}{
		{"standard before PATH", "linux", "/home/u/bin/smartctl", []string{"smartctl", "/usr/local/sbin/smartctl"}, "/usr/local/sbin/smartctl"},
		{"standard order", "linux", "", []string{"/usr/local/bin/smartctl", "/usr/sbin/smartctl"}, "/usr/sbin/smartctl"},
		{"homebrew sbin before bin", "darwin", "", []string{"/opt/homebrew/bin/smartctl", "/opt/homebrew/sbin/smartctl"}, "/opt/homebrew/sbin/smartctl"},
		{"PATH fallback", "linux", "/srv/tools/smartctl", []string{"smartctl"}, "/srv/tools/smartctl"},
		{"relative PATH result", "linux", "bin/smartctl", []string{"smartctl"}, ""},
		{"nothing", "linux", "", nil, ""},
		{"windows standard", "windows", `C:\tools\smartctl.exe`, []string{"smartctl", winStd}, winStd},
		{"windows PATH exe is not used", "windows", `C:\tools\SMARTCTL.EXE`, []string{"smartctl"}, ""},
		{"windows PATH bat", "windows", `C:\tools\smartctl.bat`, []string{"smartctl"}, ""},
		{"windows PATH cmd", "windows", `C:\tools\smartctl.cmd`, []string{"smartctl"}, ""},
		{"windows PATH com", "windows", `C:\tools\smartctl.com`, []string{"smartctl"}, ""},
		{"windows relative", "windows", `tools\smartctl.exe`, []string{"smartctl"}, ""},
	} {
		got, err := fakeLocator(tc.goos, tc.fromPath, tc.found...).find()
		if tc.want == "" {
			if !errors.Is(err, errNotFound) {
				t.Errorf("%s: %q, %v; want errNotFound", tc.desc, got, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.desc, got, err, tc.want)
		}
	}
	// On Windows the PATH is never even asked: the agent runs smartctl as
	// SYSTEM, and a folder on the machine-wide PATH may be writable by
	// users who are not administrators.
	l := fakeLocator("windows", `C:\tools\smartctl.exe`, "smartctl")
	asked := l.lookPath
	l.lookPath = func(name string) (string, error) {
		if name == "smartctl" {
			t.Errorf("windows: PATH lookup for %q", name)
		}
		return asked(name)
	}
	if _, err := l.find(); !errors.Is(err, errNotFound) {
		t.Errorf("windows without the standard location: %v, want errNotFound", err)
	}
	if errNotFound.Error() != "smartctl not found; install smartmontools" {
		t.Fatalf("errNotFound = %q", errNotFound)
	}
}

// TestFindSmartctlAsRoot: as root (a guard set) a smartctl that fails the
// guard is skipped for the next candidate, PATH included; when it is the
// only one, the error names it and says why, and is not errNotFound.
func TestFindSmartctlAsRoot(t *testing.T) {
	// unsafe fails every path below /opt/homebrew, /usr/local/bin and
	// /home, the way a user-owned Homebrew prefix fails rootpath.Check.
	unsafe := func(p string) error {
		for _, dir := range []string{"/opt/homebrew", "/usr/local/bin", "/home"} {
			if strings.HasPrefix(p, dir+"/") {
				return &rootpath.UnsafeError{Path: dir, Reason: "owned by uid 501, not by root"}
			}
		}
		return nil
	}
	for _, tc := range []struct {
		desc     string
		fromPath string
		found    []string
		want     string // a path, or the error's text
		wantErr  bool
	}{
		{"the agent's helper directory first", "", []string{"/opt/homebrew/sbin/smartctl", "/Library/PulsixAgent/bin/smartctl"}, "/Library/PulsixAgent/bin/smartctl", false},
		{"homebrew skipped for macports", "", []string{"/opt/homebrew/sbin/smartctl", "/opt/local/sbin/smartctl"}, "/opt/local/sbin/smartctl", false},
		{"homebrew skipped for a safe PATH entry", "/usr/bin/smartctl", []string{"/opt/homebrew/bin/smartctl", "smartctl"}, "/usr/bin/smartctl", false},
		{"safe standard location first as before", "", []string{"/usr/sbin/smartctl", "/opt/homebrew/bin/smartctl"}, "/usr/sbin/smartctl", false},
		{"only homebrew", "", []string{"/opt/homebrew/bin/smartctl"},
			"smartctl at /opt/homebrew/bin/smartctl is not safe to run as root (/opt/homebrew is owned by uid 501, not by root); install it in a root-owned location", true},
		{"the first unsafe one is named", "", []string{"/opt/homebrew/sbin/smartctl", "/usr/local/bin/smartctl"},
			"smartctl at /opt/homebrew/sbin/smartctl is not safe to run as root (/opt/homebrew is owned by uid 501, not by root); install it in a root-owned location", true},
		{"only on an unsafe PATH", "/home/u/bin/smartctl", []string{"smartctl"},
			"smartctl at /home/u/bin/smartctl is not safe to run as root (/home is owned by uid 501, not by root); install it in a root-owned location", true},
		{"nothing at all", "", nil, errNotFound.Error(), true},
	} {
		l := fakeLocator("darwin", tc.fromPath, tc.found...)
		l.safe = unsafe
		got, err := l.find()
		if tc.wantErr {
			if err == nil || err.Error() != tc.want || (tc.want != errNotFound.Error()) == errors.Is(err, errNotFound) {
				t.Errorf("%s: %q, %v; want the error %q", tc.desc, got, err, tc.want)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%s: %q, %v; want %q", tc.desc, got, err, tc.want)
		}
	}
	// A check that fails for another reason than a refusal (a stat error)
	// is named the same way: the agent cannot vouch for the file.
	l := fakeLocator("linux", "", "/usr/sbin/smartctl")
	l.safe = func(string) error { return errors.New("check /usr/sbin: permission denied") }
	if _, err := l.find(); err == nil || !strings.HasPrefix(err.Error(), "smartctl at /usr/sbin/smartctl is not safe to run as root (check /usr/sbin: permission denied)") {
		t.Errorf("a failed check: %v", err)
	}
}
