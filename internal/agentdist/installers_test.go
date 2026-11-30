package agentdist

import (
	"io"
	"testing"
	"testing/fstest"
)

func TestInstallersFS(t *testing.T) {
	if got := installersFS(fstest.MapFS{"installers/.placeholder": {Data: []byte("x")}}); got != nil {
		t.Fatal("a placeholder-only directory offers an installer")
	}
	fsys := installersFS(fstest.MapFS{"installers/" + MacPackage: {Data: []byte("PKG")}})
	if fsys == nil {
		t.Fatal("the package is not offered")
	}
	f, err := fsys.Open(MacPackage)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if b, _ := io.ReadAll(f); string(b) != "PKG" {
		t.Fatalf("read %q", b)
	}
	// This build: the repository carries only the placeholder.
	if Installers() != nil {
		if _, err := Installers().Open(MacPackage); err != nil {
			t.Fatalf("Installers() offers an unreadable package: %v", err)
		}
	}
}
