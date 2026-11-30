package rootpath

import (
	"errors"
	"io/fs"
	"strings"
	"testing"
)

// fakeEntry is one name in fakeFS: its owner, its mode and, for a
// symlink, its target.
type fakeEntry struct {
	uid    uint32
	mode   fs.FileMode
	target string
	mount  string // why its file system cannot vouch for owners
}

// fakeFS is a file system of absolute paths; a path not listed does not
// exist.
type fakeFS map[string]fakeEntry

func (f fakeFS) lstat(p string) (entry, error) {
	e, ok := f[p]
	if !ok {
		return entry{}, &fs.PathError{Op: "lstat", Path: p, Err: fs.ErrNotExist}
	}
	return entry{uid: e.uid, mode: e.mode}, nil
}

func (f fakeFS) readlink(p string) (string, error) { return f[p].target, nil }

func (f fakeFS) mount(p string) (string, error) { return f[p].mount, nil }

const (
	rootDir  = fs.ModeDir | 0o755
	rootFile = 0o755
	link     = fs.ModeSymlink | 0o777
)

// systemFS is a root-owned tree like a Linux or macOS base system, with a
// user-owned Homebrew prefix and a few hostile corners.
func systemFS() fakeFS {
	return fakeFS{
		"/":                            {mode: rootDir},
		"/usr":                         {mode: rootDir},
		"/usr/sbin":                    {mode: rootDir},
		"/usr/sbin/smartctl":           {mode: rootFile},
		"/usr/bin":                     {mode: rootDir},
		"/usr/bin/env":                 {mode: rootFile},
		"/usr/local":                   {mode: rootDir},
		"/usr/local/bin":               {uid: 501, mode: rootDir},
		"/usr/local/bin/tool":          {mode: rootFile},
		"/bin":                         {mode: link, target: "usr/bin"},
		"/sbin":                        {mode: link, target: "/usr/sbin"},
		"/opt":                         {mode: rootDir},
		"/opt/homebrew":                {uid: 501, mode: rootDir},
		"/opt/homebrew/bin":            {uid: 501, mode: fs.ModeDir | 0o775},
		"/opt/homebrew/bin/smartctl":   {uid: 501, mode: link, target: "../Cellar/smartmontools/sbin/smartctl"},
		"/opt/homebrew/Cellar":         {uid: 501, mode: rootDir},
		"/opt/root-link":               {mode: link, target: "/opt/homebrew/bin/smartctl"},
		"/opt/shared":                  {mode: fs.ModeDir | 0o775},
		"/opt/shared/tool":             {mode: rootFile},
		"/opt/open":                    {mode: rootDir},
		"/opt/open/tool":               {mode: 0o757},
		"/opt/user-file":               {uid: 501, mode: rootFile},
		"/opt/fifo":                    {mode: fs.ModeNamedPipe | 0o644},
		"/opt/loop":                    {mode: link, target: "/opt/loop"},
		"/opt/fuse":                    {mode: rootDir, mount: "on a user-mountable file system"},
		"/opt/fuse/tool":               {mode: rootFile, mount: "on a user-mountable file system"},
		"/opt/user-mount":              {mode: rootDir, mount: "on a file system mounted by uid 501"},
		"/opt/user-mount/smartctl":     {mode: rootFile, mount: "on a file system mounted by uid 501"},
		"/opt/mounted-file":            {mode: rootFile, mount: "on a file system mounted by uid 501"},
		"/dev":                         {mode: rootDir},
		"/dev/null":                    {mode: fs.ModeDevice | fs.ModeCharDevice | 0o666},
		"/tmp":                         {mode: fs.ModeDir | fs.ModeSticky | 0o777},
		"/tmp/tool":                    {mode: rootFile},
		"/opt/homebrew/Cellar/x":       {uid: 501, mode: rootDir},
		"/usr/sbin/rel-up":             {mode: link, target: "../bin/env"},
		"/usr/sbin/via-tmp":            {mode: link, target: "/tmp/tool"},
		"/usr/sbin/dangling":           {mode: link, target: "/usr/sbin/missing"},
		"/usr/sbin/smartctl-not-a-dir": {mode: rootFile},
	}
}

func TestCheck(t *testing.T) {
	for _, tc := range []struct {
		name string
		path string
		want string // "" passes; else the UnsafeError's text
		err  error  // a non-refusal error it must match
	}{
		{"root-owned chain", "/usr/sbin/smartctl", "", nil},
		{"root-owned directory", "/usr/sbin", "", nil},
		{"the root itself", "/", "", nil},
		{"relative link from the root", "/bin/env", "", nil},
		{"absolute link", "/sbin/smartctl", "", nil},
		{"relative link climbing up", "/usr/sbin/rel-up", "", nil},
		{"dot and dot-dot", "/usr/./bin/../sbin/smartctl", "", nil},
		{"user-owned directory on the way", "/opt/homebrew/bin/smartctl", "/opt/homebrew is owned by uid 501, not by root", nil},
		{"user-owned directory holding the file", "/usr/local/bin/tool", "/usr/local/bin is owned by uid 501, not by root", nil},
		{"root-owned link into a user directory", "/opt/root-link", "/opt/homebrew is owned by uid 501, not by root", nil},
		{"user-owned file", "/opt/user-file", "/opt/user-file is owned by uid 501, not by root", nil},
		{"group-writable directory", "/opt/shared/tool", "/opt/shared is writable by group or others", nil},
		{"other-writable file", "/opt/open/tool", "/opt/open/tool is writable by group or others", nil},
		{"sticky world-writable directory", "/tmp/tool", "/tmp is writable by group or others", nil},
		{"link through a world-writable directory", "/usr/sbin/via-tmp", "/tmp is writable by group or others", nil},
		{"user-mountable file system", "/opt/fuse/tool", "/opt/fuse is on a user-mountable file system", nil},
		{"mounted by a user over a directory", "/opt/user-mount/smartctl", "/opt/user-mount is on a file system mounted by uid 501", nil},
		{"a file mounted by a user", "/opt/mounted-file", "/opt/mounted-file is on a file system mounted by uid 501", nil},
		{"fifo", "/opt/fifo", "/opt/fifo is not a regular file or a directory", nil},
		{"user-owned directory named", "/opt/homebrew/bin", "/opt/homebrew is owned by uid 501, not by root", nil},
		{"missing", "/usr/sbin/missing", "", fs.ErrNotExist},
		{"dangling link", "/usr/sbin/dangling", "", fs.ErrNotExist},
		{"loop", "/opt/loop", "", errTooManyLinks},
		{"below a file", "/usr/sbin/smartctl-not-a-dir/x", "", fs.ErrNotExist},
		{"a device", "/dev/null", "/dev/null is not a regular file or a directory", nil},
		{"relative path", "usr/sbin/smartctl", "", errNotAbsolute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := check(systemFS(), tc.path)
			switch {
			case tc.err != nil:
				if !errors.Is(err, tc.err) || errors.Is(err, ErrUnsafe) {
					t.Fatalf("check(%q) = %v, want %v", tc.path, err, tc.err)
				}
			case tc.want == "":
				if err != nil {
					t.Fatalf("check(%q) = %v, want nil", tc.path, err)
				}
			default:
				var u *UnsafeError
				if !errors.As(err, &u) || !errors.Is(err, ErrUnsafe) || err.Error() != tc.want {
					t.Fatalf("check(%q) = %v, want the refusal %q", tc.path, err, tc.want)
				}
			}
		})
	}
}

// TestCheckJudgesEveryDirectoryOnce: a directory met again (the root
// after an absolute link) is read once.
func TestCheckJudgesEveryDirectoryOnce(t *testing.T) {
	counting := &countingFS{fakeFS: systemFS(), mounted: map[string]int{}}
	if err := check(counting, "/sbin/smartctl"); err != nil {
		t.Fatal(err)
	}
	for p, n := range counting.mounted {
		if n > 1 {
			t.Errorf("%s judged %d times", p, n)
		}
	}
	if !strings.Contains(strings.Join(keys(counting.mounted), " "), "/usr/sbin") {
		t.Errorf("the link's target directory was not judged: %v", counting.mounted)
	}
}

type countingFS struct {
	fakeFS
	mounted map[string]int
}

func (c *countingFS) mount(p string) (string, error) {
	c.mounted[p]++
	return c.fakeFS.mount(p)
}

func keys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// TestInspect: what a path names once its way passed, and the role a
// refused place plays (the script checker words its refusals by it).
func TestInspect(t *testing.T) {
	for _, tc := range []struct {
		path string
		kind Kind
		role Role // of the refusal, when refused
		err  bool // refused
	}{
		{"/usr/sbin/smartctl", File, 0, false},
		{"/usr/sbin", Dir, 0, false},
		{"/", Dir, 0, false},
		{"/usr/sbin/missing", Missing, 0, false},
		{"/usr/sbin/missing/deeper", Missing, 0, false},
		{"/usr/sbin/dangling", Missing, 0, false},
		{"/usr/sbin/smartctl-not-a-dir/x", Missing, 0, false},
		{"/dev/null", Other, 0, false},
		{"/dev/null/x", Missing, 0, false},
		{"/opt/user-file", 0, RoleFile, true},
		{"/usr/local/bin/tool", 0, RoleHolder, true},
		{"/usr/local/bin/missing", 0, RoleHolder, true},
		{"/opt/homebrew/bin/smartctl", 0, RoleWay, true},
		{"/opt/homebrew", 0, RoleNamed, true},
		{"/opt/root-link", 0, RoleWay, true},
	} {
		kind, err := inspect(systemFS(), tc.path)
		var u *UnsafeError
		switch {
		case tc.err:
			if !errors.As(err, &u) || u.Role != tc.role {
				t.Errorf("inspect(%q) = %v, %v; want a refusal with role %d", tc.path, kind, err, tc.role)
			}
		case err != nil || kind != tc.kind:
			t.Errorf("inspect(%q) = %v, %v; want %v", tc.path, kind, err, tc.kind)
		}
	}
}
