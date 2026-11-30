package triggers_test

import (
	"testing"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/triggers"
)

// A custom trigger's auth, signature header, prefix and timestamp header
// round-trip through every read (Get, List, Resolve) and an update changes
// them; a fixed preset stores no prefix and ignores a stale one (backlog
// 2.151).
func TestStoreCustomPresetRoundTrip(t *testing.T) {
	d := testdb.Open(t)
	org, tmpl := seedTemplate(t, d, "trig-custom")
	st := triggers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	in := storedTrigger(org, tmpl, triggers.DefaultRateLimit())
	in.Preset, in.CustomAuth, in.CustomSignatureHeader, in.CustomSignaturePrefix, in.TimestampHeader =
		triggers.PresetCustom, triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp"
	created, err := st.Create(scoped, in, []byte("sealed"))
	if err != nil {
		t.Fatal(err)
	}
	same := func(label string, got triggers.Trigger, auth triggers.Auth, header, prefix, ts string) {
		t.Helper()
		if got.Preset != triggers.PresetCustom || got.CustomAuth != auth || got.CustomSignatureHeader != header ||
			got.CustomSignaturePrefix != prefix || got.TimestampHeader != ts {
			t.Fatalf("%s = %s %q %q %q %q", label, got.Preset, got.CustomAuth, got.CustomSignatureHeader, got.CustomSignaturePrefix, got.TimestampHeader)
		}
	}
	same("created", created, triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp")
	got, err := st.Get(scoped, org, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	same("get", got, triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp")
	resolved, _, err := st.Resolve(ctx, in.ID)
	if err != nil {
		t.Fatal(err)
	}
	same("resolve", resolved, triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp")
	list, err := st.List(scoped, org, triggers.ListFilter{})
	if err != nil || len(list) != 1 {
		t.Fatalf("list = %v, %v", list, err)
	}
	same("list", list[0], triggers.AuthHMAC, "X-Hub-Signature-256", "sha256=", "X-Hub-Timestamp")

	got.CustomAuth, got.CustomSignatureHeader, got.CustomSignaturePrefix, got.TimestampHeader = triggers.AuthToken, "Authorization", "Token ", ""
	up, err := st.Update(scoped, got, got.Revision)
	if err != nil {
		t.Fatal(err)
	}
	same("updated", up, triggers.AuthToken, "Authorization", "Token ", "")

	up.Preset, up.CustomAuth, up.CustomSignatureHeader, up.CustomSignaturePrefix = triggers.PresetGitHub, "", "", ""
	gh, err := st.Update(scoped, up, up.Revision)
	if err != nil {
		t.Fatal(err)
	}
	var prefix, auth, header string
	if err := d.Pool().QueryRow(ctx, `SELECT signature_prefix, auth, signature_header FROM job_triggers WHERE id = $1`, in.ID).Scan(&prefix, &auth, &header); err != nil {
		t.Fatal(err)
	}
	if prefix != "" || auth != "hmac" || header != "X-Hub-Signature-256" || gh.CustomAuth != "" || gh.SignaturePrefix() != "sha256=" {
		t.Fatalf("github row = %q %q %q, trigger %+v", prefix, auth, header, gh)
	}
	// An older manager that edits a custom trigger into a fixed preset
	// leaves the prefix behind; the reader ignores it.
	if _, err := d.Pool().Exec(ctx, `UPDATE job_triggers SET signature_prefix = 'stale' WHERE id = $1`, in.ID); err != nil {
		t.Fatal(err)
	}
	stale, err := st.Get(scoped, org, in.ID)
	if err != nil || stale.CustomSignaturePrefix != "" || stale.SignaturePrefix() != "sha256=" {
		t.Fatalf("stale prefix on a github row = %+v, %v", stale, err)
	}
}
