package facts

import (
	"errors"
	"io/fs"
	"os"
	"runtime"
	"testing"
)

func TestDefaultBinaryRootOnly(t *testing.T) {
	if defaultBinaryRootOnly("linux") != nil || defaultBinaryRootOnly("windows") != nil {
		t.Fatal("checked on a system other than darwin")
	}
	if defaultBinaryRootOnly("darwin") == nil {
		t.Fatal("not checked on darwin")
	}
	if _, err := binaryRootOnly(func() (string, error) { return "", errors.New("no path") }); err == nil {
		t.Fatal("a missing executable path passed")
	}
}

// A test binary in a temp directory the test user owns is not root's.
func TestBinaryRootOnlyRefusesTheTestBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rootpath walks Unix owners and modes only; the check is off on Windows (defaultBinaryRootOnly)")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := binaryRootOnly(func() (string, error) { return exe, nil }); err != nil || (ok && os.Getuid() != 0) {
		t.Fatalf("test binary = %v, %v", ok, err)
	}
}

// TestBinaryRootOnlyAnswers: a root-owned system binary passes, a path
// that names nothing is an error rather than "not root-only".
func TestBinaryRootOnlyAnswers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("rootpath walks Unix owners and modes only; the check is off on Windows (defaultBinaryRootOnly)")
	}
	if ok, err := binaryRootOnly(func() (string, error) { return "/bin/sh", nil }); err != nil || !ok {
		t.Fatalf("/bin/sh = %v, %v; want root-only", ok, err)
	}
	// Under a root-owned directory, so the walk reaches the missing name
	// instead of refusing a user's temporary directory first.
	missing := "/usr/bin/pulsix-test-no-such-binary"
	ok, err := binaryRootOnly(func() (string, error) { return missing, nil })
	if ok || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing binary = %v, %v; want fs.ErrNotExist", ok, err)
	}
}
