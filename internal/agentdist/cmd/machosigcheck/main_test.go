package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

func testdata(name string) string {
	return filepath.Join("..", "..", "machosig", "testdata", name)
}

func TestRun(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		code int
		out  string
	}{
		{"adhoc allowed", []string{"-allow-adhoc", testdata("hello-arm64.signed"), testdata("hello-arm64")}, 0, "is the unsigned build plus a signature"},
		{"adhoc refused", []string{testdata("hello-arm64.signed"), testdata("hello-arm64")}, 1, "ad-hoc"},
		{"team refused", []string{"-allow-adhoc", "-team", "TEAM123456", testdata("hello-amd64.signed"), testdata("hello-amd64")}, 1, "team"},
		{"other build", []string{"-allow-adhoc", testdata("hello-arm64.signed"), testdata("hello-amd64")}, 1, "not the unsigned build"},
		{"missing file", []string{testdata("nope"), testdata("hello-arm64")}, 1, "nope"},
		{"no arguments", nil, 2, "usage"},
		{"one argument", []string{testdata("hello-arm64")}, 2, "usage"},
		{"bad flag", []string{"-bogus", "a", "b"}, 2, "usage"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			if code := run(tc.args, &out); code != tc.code {
				t.Fatalf("exit %d, want %d: %s", code, tc.code, out.String())
			}
			if !strings.Contains(out.String(), tc.out) {
				t.Errorf("output %q does not mention %q", out.String(), tc.out)
			}
		})
	}
}
