package pairing

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestRecordRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if r, err := LoadRecord(dir); r != nil || err != nil {
		t.Fatalf("absent = %v, %v", r, err)
	}
	want := Record{ManagerAddr: "agents.example:8444", ServerName: "grpc.example", Probing: true, CAFingerprint: testCA,
		DisplayName: "Acme", RolloutHost: "r.example", PairedAt: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	if err := SaveRecord(dir, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadRecord(dir)
	if err != nil || got == nil || !got.PairedAt.Equal(want.PairedAt) {
		t.Fatalf("load = %+v, %v", got, err)
	}
	got.PairedAt = want.PairedAt
	if *got != want {
		t.Fatalf("load = %+v, want %+v", *got, want)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(filepath.Join(dir, RecordFile))
		if err != nil || st.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v", st.Mode(), err)
		}
	}
}

func TestLoadRecordRefusesGarbage(t *testing.T) {
	for name, body := range map[string]string{
		"not json":      "{",
		"no address":    `{"probing":true}`,
		"bad address":   `{"manager_addr":"x"}`,
		"bad servename": `{"manager_addr":"a.example:1","server_name":"a b"}`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, RecordFile), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if r, err := LoadRecord(dir); err == nil {
			t.Fatalf("%s: loaded %+v", name, r)
		}
	}
}
