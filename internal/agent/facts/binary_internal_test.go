package facts

import (
	"errors"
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
