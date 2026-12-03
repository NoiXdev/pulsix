package notifytest_test

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notify/notifytest"
)

func TestCasesAreDistinctAndComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, c := range notifytest.Cases() {
		if seen[c.Name] || c.Event.Kind == "" || c.Event.Org.Name == "" {
			t.Fatalf("case %q", c.Name)
		}
		seen[c.Name] = true
	}
	if ev := notifytest.LargeBatch(3, 2); ev.Alerts.Count != 5 || len(ev.Alerts.Items) != 3 {
		t.Fatalf("large batch = %+v", ev.Alerts)
	}
}

func TestGoldenWritesIndentedJSONAndCompares(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "x.golden.json")
	notifytest.Golden(t, path, []byte(`{"a":1}`), true)
	b, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(b), "\n  \"a\": 1\n") {
		t.Fatalf("written %q, %v", b, err)
	}
	notifytest.Golden(t, path, []byte(`{"a":1}`), false)
	text := filepath.Join(t.TempDir(), "plain.golden")
	notifytest.Golden(t, text, []byte("not json"), true)
	notifytest.Golden(t, text, []byte("not json"), false)
}

func TestBodyWantsOnePlainJSONRequest(t *testing.T) {
	if b, err := notifytest.Body([]notify.Request{{Body: []byte(`{}`)}}, nil); err != nil || string(b) != "{}" {
		t.Fatalf("one = %s, %v", b, err)
	}
	for name, reqs := range map[string][]notify.Request{
		"two":    {{Body: []byte(`{}`)}, {Body: []byte(`{}`)}},
		"path":   {{Path: "/x", Body: []byte(`{}`)}},
		"form":   {{ContentType: "application/x-www-form-urlencoded"}},
		"header": {{Header: [][2]string{{"A", "b"}}}},
	} {
		if _, err := notifytest.Body(reqs, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := notifytest.Body(nil, errors.New("boom")); err == nil {
		t.Error("error swallowed")
	}
}

func TestDumpShowsJSONAndFormBodies(t *testing.T) {
	got, err := notifytest.Dump([]notify.Request{
		{Path: "/a", Body: []byte(`{"x":"<b>"}`)},
		{ContentType: "application/x-www-form-urlencoded", Header: [][2]string{{"Authorization", "Basic x"}}, Body: []byte("b=2&a=%3C1%3E")},
	}, nil)
	want := `[{"path":"/a","json":{"x":"<b>"}},{"content_type":"application/x-www-form-urlencoded","header":[["Authorization","Basic x"]],"form":{"a":"<1>","b":"2"}}]`
	if err != nil || string(got) != want {
		t.Fatalf("dump = %s, %v", got, err)
	}
	for name, r := range map[string]notify.Request{
		"bad json": {Body: []byte("{")},
		"bad form": {ContentType: "application/x-www-form-urlencoded", Body: []byte("%zz")},
		"other":    {ContentType: "text/plain", Body: []byte("x")},
	} {
		if _, err := notifytest.Dump([]notify.Request{r}, nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := notifytest.Dump(nil, errors.New("boom")); err == nil {
		t.Error("error swallowed")
	}
}

func TestWideFixturesAreFull(t *testing.T) {
	if d := notifytest.WideDigest().Digest; len(d.Schedules) != notify.MaxDigestSchedules || !d.Truncated || len(d.Slowest) != 6 {
		t.Fatalf("wide digest = %d schedules", len(d.Schedules))
	}
	if b := notifytest.WideBatch().Alerts; len(b.Items) != 50 || b.Count != 50 {
		t.Fatalf("wide batch = %d items", len(b.Items))
	}
}

// fatalTB records Golden's failures; Fatal ends the calling goroutine as
// testing.T's does.
type fatalTB struct {
	testing.TB
	msg string
}

func (f *fatalTB) Helper() {}

func (f *fatalTB) Fatal(args ...any) {
	f.msg = fmt.Sprint(args...)
	runtime.Goexit()
}

func (f *fatalTB) Fatalf(format string, args ...any) {
	f.msg = fmt.Sprintf(format, args...)
	runtime.Goexit()
}

func golden(path string, got []byte, update bool) string {
	tb := &fatalTB{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		notifytest.Golden(tb, path, got, update)
	}()
	<-done
	return tb.msg
}

// TestGoldenFailures: Golden fails, and says why, on a file it cannot
// write, a file that is missing and a body that differs.
func TestGoldenFailures(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name, path, got string
		update          bool
		want            string
	}{
		{name: "directory under a file", path: filepath.Join(file, "sub", "x.json"), got: "{}", update: true, want: "not a directory"},
		{name: "a directory where the file goes", path: dir, got: "{}", update: true, want: "is a directory"},
		{name: "missing", path: filepath.Join(dir, "missing.json"), got: "{}", want: "read golden file (run with -update to create it)"},
		{name: "differs", path: file, got: `{"a":1}`, want: file + " differs (run with -update to accept)"},
		{name: "matches", path: file, got: `{}`, want: ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if msg := golden(tc.path, []byte(tc.got), tc.update); (tc.want == "") != (msg == "") || !strings.Contains(msg, tc.want) {
				t.Fatalf("Golden failed with %q; want %q", msg, tc.want)
			}
		})
	}
}
