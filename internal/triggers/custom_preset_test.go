package triggers

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The a3b hub's delivery (owner brief 2026-11-30): HMAC-SHA256 over
// "<timestamp>.<raw body>", lowercase hex after "sha256=", in
// X-Hub-Signature-256, the timestamp in X-Hub-Timestamp.
const (
	hubSecret = "hub-secret"
	hubBody   = `{"etag":"W/\"x\"","generatedAt":"2026-11-30T10:00:00.000Z"}`
	hubTS     = "1796032800" // 2026-11-30T10:00:00Z
	// hubSig is computed outside Go:
	// printf '%s.%s' "$ts" "$body" | openssl dgst -sha256 -hmac hub-secret
	hubSig = "8eb06763befd995619a252a08d42ce80d243b1588c433d41e23063a87ade614b"
)

var hubNow = time.Unix(1796032800, 0).Add(42 * time.Second)

func hubTrigger() Trigger {
	return Trigger{
		Preset: PresetCustom, CustomAuth: AuthHMAC, CustomSignatureHeader: "X-Hub-Signature-256",
		CustomSignaturePrefix: "sha256=", TimestampHeader: "X-Hub-Timestamp",
	}
}

func hubHeaders(mut func(h http.Header)) func(string) string {
	h := http.Header{}
	h.Set("Content-Type", "application/json")
	h.Set("X-Hub-Timestamp", hubTS)
	h.Set("X-Hub-Signature-256", "sha256="+hubSig)
	if mut != nil {
		mut(h)
	}
	return h.Get
}

func TestVerifyCustomHub(t *testing.T) {
	if !verify(hubTrigger(), hubSecret, hubHeaders(nil), []byte(hubBody), hubNow) {
		t.Fatal("the hub delivery was rejected")
	}
	upper := hubHeaders(func(h http.Header) { h.Set("X-Hub-Signature-256", "SHA256="+hubSig) })
	if !verify(hubTrigger(), hubSecret, upper, []byte(hubBody), hubNow) {
		t.Fatal("an upper-case prefix was rejected; the fixed presets accept it")
	}
}

func TestVerifyCustomHubRejections(t *testing.T) {
	bodyOnly := mac(hubSecret, "", []byte(hubBody))
	cases := []struct {
		name   string
		mut    func(h http.Header)
		secret string
		now    time.Time
	}{
		{name: "signature only in the pulsix header", mut: func(h http.Header) {
			h.Set("X-Pulsix-Signature-256", h.Get("X-Hub-Signature-256"))
			h.Del("X-Hub-Signature-256")
		}},
		{name: "signature without the prefix", mut: func(h http.Header) { h.Set("X-Hub-Signature-256", hubSig) }},
		{name: "MAC over the body alone", mut: func(h http.Header) { h.Set("X-Hub-Signature-256", "sha256="+hexOf(bodyOnly)) }},
		{name: "timestamp missing", mut: func(h http.Header) { h.Del("X-Hub-Timestamp") }},
		{name: "timestamp not an integer", mut: func(h http.Header) { h.Set("X-Hub-Timestamp", "2026-11-30T10:00:00Z") }},
		{name: "timestamp too old", now: hubNow.Add(6 * time.Minute)},
		{name: "timestamp too new", now: hubNow.Add(-6 * time.Minute)},
		{name: "wrong secret", secret: "other-secret"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			secret, now := hubSecret, hubNow
			if c.secret != "" {
				secret = c.secret
			}
			if !c.now.IsZero() {
				now = c.now
			}
			if verify(hubTrigger(), secret, hubHeaders(c.mut), []byte(hubBody), now) {
				t.Fatal("accepted, want rejected")
			}
		})
	}
}

func hexOf(b []byte) string {
	const digits = "0123456789abcdef"
	var sb strings.Builder
	for _, c := range b {
		sb.WriteByte(digits[c>>4])
		sb.WriteByte(digits[c&0x0f])
	}
	return sb.String()
}

func TestVerifyCustomHMACWithoutTimestamp(t *testing.T) {
	tr := Trigger{Preset: PresetCustom, CustomAuth: AuthHMAC, CustomSignatureHeader: "X-Signature"}
	body := []byte(`{"a":1}`)
	h := http.Header{}
	h.Set("X-Signature", hexOf(mac("k", "", body)))
	if !verify(tr, "k", h.Get, body, hubNow) {
		t.Fatal("a body-only MAC without a prefix was rejected")
	}
}

func TestVerifyCustomToken(t *testing.T) {
	tr := Trigger{Preset: PresetCustom, CustomAuth: AuthToken, CustomSignatureHeader: "Authorization", CustomSignaturePrefix: "Token "}
	for _, c := range []struct {
		value string
		ok    bool
	}{
		{"Token s3cret", true},
		{"token s3cret", true},
		{"Token wrong", false},
		{"s3cret", false},
		{"Bearer s3cret", false},
		{"", false},
	} {
		h := http.Header{}
		if c.value != "" {
			h.Set("Authorization", c.value)
		}
		if got := verify(tr, "s3cret", h.Get, []byte("{}"), hubNow); got != c.ok {
			t.Fatalf("verify(%q) = %v, want %v", c.value, got, c.ok)
		}
	}
}

// A custom row whose settings are incomplete (never written by this
// release; a hand-edited row) authenticates nothing.
func TestVerifyCustomIncompleteRejects(t *testing.T) {
	for _, tr := range []Trigger{
		{Preset: PresetCustom, CustomSignatureHeader: "X-Signature"},
		{Preset: PresetCustom, CustomAuth: AuthToken},
		{Preset: PresetCustom, CustomAuth: "sha1", CustomSignatureHeader: "X-Signature"},
	} {
		h := http.Header{}
		h.Set("X-Signature", "s3cret")
		if verify(tr, "s3cret", h.Get, []byte("{}"), hubNow) {
			t.Fatalf("incomplete custom trigger %+v accepted a delivery", tr)
		}
		if tr.Auth() != "" || tr.SignatureHeader() != "" {
			t.Fatalf("an incomplete trigger resolves to %q %q", tr.Auth(), tr.SignatureHeader())
		}
	}
}

func TestSignCustomRoundTrip(t *testing.T) {
	ts := strconv.FormatInt(hubNow.Unix(), 10)
	for _, tr := range []Trigger{
		hubTrigger(),
		{Preset: PresetCustom, CustomAuth: AuthHMAC, CustomSignatureHeader: "X-Sig"},
		{Preset: PresetCustom, CustomAuth: AuthToken, CustomSignatureHeader: "Authorization", CustomSignaturePrefix: "Token "},
	} {
		h := http.Header{}
		stamp := ""
		if tr.TimestampHeader != "" {
			stamp = ts
			h.Set(tr.TimestampHeader, ts)
		}
		h.Set(tr.SignatureHeader(), tr.Sign(hubSecret, stamp, []byte(hubBody)))
		if !verify(tr, hubSecret, h.Get, []byte(hubBody), hubNow) {
			t.Fatalf("Sign does not round-trip for %+v: %v", tr, h)
		}
	}
	if got := hubTrigger().Sign(hubSecret, hubTS, []byte(hubBody)); got != "sha256="+hubSig {
		t.Fatalf("Sign = %q, want the hub's value", got)
	}
}

func TestCustomSpecAccessors(t *testing.T) {
	tr := hubTrigger()
	if tr.Auth() != AuthHMAC || tr.SignatureHeader() != "X-Hub-Signature-256" || tr.SignaturePrefix() != "sha256=" {
		t.Fatalf("custom accessors = %s %s %s", tr.Auth(), tr.SignatureHeader(), tr.SignaturePrefix())
	}
	// A fixed preset ignores whatever custom fields a value carries.
	gh := Trigger{Preset: PresetGitHub, CustomAuth: AuthToken, CustomSignatureHeader: "X-Other", CustomSignaturePrefix: "x"}
	if gh.Auth() != AuthHMAC || gh.SignatureHeader() != "X-Hub-Signature-256" || gh.SignaturePrefix() != "sha256=" {
		t.Fatalf("fixed preset accessors = %s %s %s", gh.Auth(), gh.SignatureHeader(), gh.SignaturePrefix())
	}
}

func TestCheckSenderCustom(t *testing.T) {
	ok := func() Input {
		return Input{Preset: PresetCustom, CustomAuth: AuthHMAC, CustomSignatureHeader: "x-hub-signature-256",
			CustomSignaturePrefix: "sha256=", TimestampHeader: "x-hub-timestamp"}
	}
	got, err := checkSender(ok())
	if err != nil {
		t.Fatal(err)
	}
	if got.CustomSignatureHeader != "X-Hub-Signature-256" || got.TimestampHeader != "X-Hub-Timestamp" {
		t.Fatalf("header names not stored canonical: %q %q", got.CustomSignatureHeader, got.TimestampHeader)
	}
	for _, in := range []Input{
		{Preset: PresetCustom, CustomAuth: AuthToken, CustomSignatureHeader: "Authorization", CustomSignaturePrefix: "Bearer "},
		{Preset: PresetCustom, CustomAuth: AuthToken, CustomSignatureHeader: "X-Token"},
		{Preset: PresetCustom, CustomAuth: AuthHMAC, CustomSignatureHeader: "X-Sig", CustomSignaturePrefix: strings.Repeat("a", 32)},
		// Neither is stripped by a proxy; both stay allowed (fix round 1).
		{Preset: PresetCustom, CustomAuth: AuthToken, CustomSignatureHeader: "User-Agent"},
		{Preset: PresetCustom, CustomAuth: AuthHMAC, CustomSignatureHeader: "Referer"},
	} {
		if _, err := checkSender(in); err != nil {
			t.Fatalf("checkSender(%+v) = %v, want accepted", in, err)
		}
	}
	cases := []struct {
		name string
		mut  func(in *Input)
	}{
		{"no auth", func(in *Input) { in.CustomAuth = "" }},
		{"unknown auth", func(in *Input) { in.CustomAuth = "sha1" }},
		{"no signature header", func(in *Input) { in.CustomSignatureHeader = "" }},
		{"timestamp header with token", func(in *Input) { in.CustomAuth = AuthToken }},
		{"invalid signature header", func(in *Input) { in.CustomSignatureHeader = "X Hub" }},
		{"invalid timestamp header", func(in *Input) { in.TimestampHeader = "X:Ts" }},
		{"same header twice", func(in *Input) { in.TimestampHeader = "X-HUB-SIGNATURE-256" }},
		{"Host", func(in *Input) { in.CustomSignatureHeader = "host" }},
		{"X-Forwarded-For", func(in *Input) { in.CustomSignatureHeader = "X-Forwarded-For" }},
		{"X-Forwarded-Proto", func(in *Input) { in.CustomSignatureHeader = "x-forwarded-proto" }},
		{"Content-Type", func(in *Input) { in.CustomSignatureHeader = "Content-Type" }},
		{"Cookie", func(in *Input) { in.CustomSignatureHeader = "Cookie" }},
		{"Content-Length", func(in *Input) { in.CustomSignatureHeader = "Content-Length" }},
		{"Transfer-Encoding", func(in *Input) { in.CustomSignatureHeader = "Transfer-Encoding" }},
		{"Connection", func(in *Input) { in.CustomSignatureHeader = "Connection" }},
		{"Forwarded", func(in *Input) { in.CustomSignatureHeader = "Forwarded" }},
		{"X-Real-Ip", func(in *Input) { in.CustomSignatureHeader = "X-Real-IP" }},
		// Hop-by-hop headers a proxy strips before Pulsix sees them: a
		// trigger that waits for one could never authenticate (fix round 1).
		{"Te", func(in *Input) { in.CustomSignatureHeader = "te" }},
		{"Trailer", func(in *Input) { in.CustomSignatureHeader = "Trailer" }},
		{"Upgrade", func(in *Input) { in.CustomSignatureHeader = "Upgrade" }},
		{"Keep-Alive", func(in *Input) { in.CustomSignatureHeader = "keep-alive" }},
		{"Proxy-Authorization", func(in *Input) { in.CustomSignatureHeader = "Proxy-Authorization" }},
		{"Proxy-Connection", func(in *Input) { in.CustomSignatureHeader = "proxy-connection" }},
		{"Proxy-Authenticate", func(in *Input) { in.CustomSignatureHeader = "Proxy-Authenticate" }},
		{"prefix with a line break", func(in *Input) { in.CustomSignaturePrefix = "sha256=\n" }},
		{"prefix with a tab", func(in *Input) { in.CustomSignaturePrefix = "a\tb" }},
		{"prefix not ASCII", func(in *Input) { in.CustomSignaturePrefix = "sig·" }},
		{"prefix longer than 32", func(in *Input) { in.CustomSignaturePrefix = strings.Repeat("a", 33) }},
		{"prefix starting with a space", func(in *Input) { in.CustomSignaturePrefix = " sha256=" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := ok()
			c.mut(&in)
			if _, err := checkSender(in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("checkSender = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestCheckSenderFixedPresetRefusesCustomFields(t *testing.T) {
	for _, p := range []Preset{PresetPulsix, PresetGitHub, PresetGitea, PresetGitLab, PresetBearer} {
		for name, mut := range map[string]func(in *Input){
			"auth":   func(in *Input) { in.CustomAuth = AuthHMAC },
			"header": func(in *Input) { in.CustomSignatureHeader = "X-Sig" },
			"prefix": func(in *Input) { in.CustomSignaturePrefix = "sha256=" },
		} {
			in := Input{Preset: p}
			mut(&in)
			if _, err := checkSender(in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("%s with custom %s = %v, want ErrInvalidInput", p, name, err)
			}
		}
		if _, err := checkSender(Input{Preset: p}); err != nil {
			t.Fatalf("plain %s = %v", p, err)
		}
	}
	// The pulsix timestamp header is stored as given, as before.
	got, err := checkSender(Input{Preset: PresetPulsix, TimestampHeader: "x-pulsix-timestamp"})
	if err != nil || got.TimestampHeader != "x-pulsix-timestamp" {
		t.Fatalf("pulsix timestamp header = %q, %v", got.TimestampHeader, err)
	}
	_, err = checkSender(Input{Preset: "bitbucket"})
	if !errors.Is(err, ErrInvalidInput) || !strings.Contains(err.Error(), "custom") {
		t.Fatalf("unknown preset = %v, want ErrInvalidInput naming custom", err)
	}
}

// The package Sign is for the fixed presets only: a custom trigger's
// settings live on the trigger (Trigger.Sign), so Sign(PresetCustom, …)
// would sign with nothing configured. It panics instead of returning a
// value no trigger accepts (fix round 1).
func TestSignRefusesAPresetWithoutAFixedArrangement(t *testing.T) {
	for _, p := range []Preset{PresetCustom, "bitbucket"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Fatalf("Sign(%q) did not panic", p)
				}
			}()
			_ = Sign(p, "k", "", []byte("{}"))
		}()
	}
	if got := Sign(PresetBearer, "k", "", nil); got != "Bearer k" {
		t.Fatalf("Sign(bearer) = %q", got)
	}
}

// Uppercase hex and a repeated signature header behave as for the fixed
// presets: the hex is decoded, so its case does not matter, and the first
// value of a repeated header is the one checked (fix round 1).
func TestVerifyCustomHexCaseAndDuplicateHeaders(t *testing.T) {
	upper := hubHeaders(func(h http.Header) { h.Set("X-Hub-Signature-256", "sha256="+strings.ToUpper(hubSig)) })
	if !verify(hubTrigger(), hubSecret, upper, []byte(hubBody), hubNow) {
		t.Fatal("uppercase hex was rejected")
	}
	firstGood := hubHeaders(func(h http.Header) { h.Add("X-Hub-Signature-256", "sha256=deadbeef") })
	if !verify(hubTrigger(), hubSecret, firstGood, []byte(hubBody), hubNow) {
		t.Fatal("a valid first signature followed by a bad one was rejected")
	}
	firstBad := hubHeaders(func(h http.Header) {
		h.Set("X-Hub-Signature-256", "sha256=deadbeef")
		h.Add("X-Hub-Signature-256", "sha256="+hubSig)
	})
	if verify(hubTrigger(), hubSecret, firstBad, []byte(hubBody), hubNow) {
		t.Fatal("a bad first signature was accepted because a later one is valid")
	}
	tsTwice := hubHeaders(func(h http.Header) {
		h.Set("X-Hub-Timestamp", "1")
		h.Add("X-Hub-Timestamp", hubTS)
	})
	if verify(hubTrigger(), hubSecret, tsTwice, []byte(hubBody), hubNow) {
		t.Fatal("a stale first timestamp was accepted because a later one is fresh")
	}
}
