package runner

import (
	"strings"
	"testing"

	"github.com/noixdev/pulsix/internal/pb/workerpb"
)

// TestPythonJSONMatchesJSONDumps pins pythonJSON to what Python's
// json.dumps writes for each escape it names: the short control escapes,
// and with ensure_ascii a surrogate pair past U+FFFF in lower-case hex.
func TestPythonJSONMatchesJSONDumps(t *testing.T) {
	for _, tc := range []struct {
		in          string
		ensureASCII bool
		want        string
	}{
		{"a\rb", false, `a\rb`},
		{"a\bb", false, `a\bb`},
		{"a\fb", false, `a\fb`},
		{"p\u00e4sswort", true, `p\u00e4sswort`},
		{"p\u00e4sswort", false, "p\u00e4sswort"},
		{"key\U0001F600", true, `key\ud83d\ude00`},
		{"key\U0001F600", false, "key\U0001F600"},
	} {
		if got := pythonJSON(tc.in, tc.ensureASCII); got != tc.want {
			t.Errorf("pythonJSON(%q, %v) = %q, want %q", tc.in, tc.ensureASCII, got, tc.want)
		}
	}
}

// TestRedactorSkipsACredentialThatIsNotJSON: a credential entry the
// redactor cannot read adds nothing, and the rest of the job's secrets are
// still redacted.
func TestRedactorSkipsACredentialThatIsNotJSON(t *testing.T) {
	r := newRedactor(&workerpb.Job{
		Redact:      []string{"s3cret-value"},
		Credentials: map[string]string{"broken": "not json", "ok": `{"password":"hunter2-long"}`},
	})
	got := r.text("a s3cret-value and hunter2-long and not json")
	if strings.Contains(got, "s3cret-value") || strings.Contains(got, "hunter2-long") || !strings.Contains(got, "not json") {
		t.Fatalf("redacted = %q", got)
	}
}
