package rollout

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

var bg = context.Background()

type fixedPin struct{}

func (fixedPin) CAPin() [32]byte { return [32]byte{0xab, 0xcd} }

func availableEndpoint() Endpoint {
	return Endpoint{BaseURL: "https://rollout.example/", AgentAddress: "agents.example:8444", Installers: true}
}

func TestStatusOf(t *testing.T) {
	for _, tc := range []struct {
		name   string
		e      Endpoint
		ok     bool
		reason string
	}{
		{"https", Endpoint{BaseURL: "https://m.example", AgentAddress: "m:8444", Installers: true}, true, ""},
		{"loopback http", Endpoint{BaseURL: "http://127.0.0.1:8080", AgentAddress: "m:8444", Installers: true}, true, ""},
		{"localhost http", Endpoint{BaseURL: "http://localhost:8080", AgentAddress: "m:8444", Installers: true}, true, ""},
		{"ipv6 loopback http", Endpoint{BaseURL: "http://[::1]:8080", AgentAddress: "m:8444", Installers: true}, true, ""},
		{"no base url", Endpoint{AgentAddress: "m:8444", Installers: true}, false, ReasonNoBaseURL},
		{"plain http", Endpoint{BaseURL: "http://m.example", AgentAddress: "m:8444", Installers: true}, false, ReasonNotHTTPS},
		{"http on a private address", Endpoint{BaseURL: "http://10.0.0.5", AgentAddress: "m:8444", Installers: true}, false, ReasonNotHTTPS},
		{"no agent endpoint", Endpoint{BaseURL: "https://m.example", Installers: true}, false, ReasonNoAgentEndpoint},
		{"no signed installer", Endpoint{BaseURL: "https://m.example", AgentAddress: "m:8444"}, false, ReasonNoInstaller},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := StatusOf(tc.e)
			if st.Available != tc.ok || st.Reason != tc.reason {
				t.Fatalf("StatusOf = %+v, want available %v reason %q", st, tc.ok, tc.reason)
			}
		})
	}
}

func TestLinkTokenRoundTripAndTamper(t *testing.T) {
	s := NewService(nil, nil, fixedPin{}, nil, availableEndpoint(), [32]byte{1})
	id := uuid.Must(uuid.NewV7())
	tok := s.LinkToken(id)
	if got, err := s.parseLinkToken(tok); err != nil || got != id {
		t.Fatalf("parse(%q) = %v, %v; want %v", tok, got, err, id)
	}
	if !strings.HasPrefix(s.LinkURL(id), "https://rollout.example/rollout/l/") {
		t.Fatalf("LinkURL = %q", s.LinkURL(id))
	}
	other := NewService(nil, nil, fixedPin{}, nil, availableEndpoint(), [32]byte{2})
	if _, err := other.parseLinkToken(tok); !errors.Is(err, ErrRefused) {
		t.Fatalf("another master key accepted the token: %v", err)
	}
	flipped := []byte(tok)
	if flipped[len(flipped)-2] == 'A' {
		flipped[len(flipped)-2] = 'B'
	} else {
		flipped[len(flipped)-2] = 'A'
	}
	for _, bad := range []string{"", "x", tok + "A", string(flipped), s.LinkToken(uuid.Must(uuid.NewV7()))[:20]} {
		if _, err := s.parseLinkToken(bad); !errors.Is(err, ErrRefused) {
			t.Errorf("parse(%q) = %v, want ErrRefused", bad, err)
		}
	}
}

func TestPairingCodeShape(t *testing.T) {
	code, hash, err := newCode(strings.NewReader(strings.Repeat("k", 64)))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(code, codePrefix) {
		t.Fatalf("code %q lacks the prefix", code)
	}
	got, err := codeHash("  " + code + "\n")
	if err != nil || string(got) != string(hash) {
		t.Fatalf("codeHash = %x, %v; want %x", got, err, hash)
	}
	for _, bad := range []string{"", "pxp1_", "pxp2_" + code[5:], code + "A", code[:20]} {
		if _, err := codeHash(bad); !errors.Is(err, ErrRefused) {
			t.Errorf("codeHash(%q) = %v, want ErrRefused", bad, err)
		}
	}
}

func TestAgentURL(t *testing.T) {
	raw := AgentURL("https://rollout.example", "pxp1_abc", "agents.example:8444", "abcd")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if u.Scheme != "pulsix-agent" || u.Host != "enroll" || q.Get("v") != "1" || q.Get("url") != "https://rollout.example" ||
		q.Get("code") != "pxp1_abc" || q.Get("agent") != "agents.example:8444" || q.Get("ca") != "abcd" {
		t.Fatalf("AgentURL = %q", raw)
	}
}

func TestDeviceName(t *testing.T) {
	for in, want := range map[string]string{
		"Johns-MacBook-Pro.local": "johns-macbook-pro.local",
		"DESKTOP 4F2K":            "desktop-4f2k",
		"  --Ölkännchen--  ":      "lk-nnchen",
		"":                        "device",
		"###":                     "device",
		"a..b":                    "a.b",
		strings.Repeat("x", 80):   strings.Repeat("x", maxDeviceName),
	} {
		if got := DeviceName(in); got != want {
			t.Errorf("DeviceName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFreeName(t *testing.T) {
	if got := freeName("mac", nil); got != "mac" {
		t.Fatalf("free = %q", got)
	}
	if got := freeName("mac", []string{"mac", "mac-2", "mac-4"}); got != "mac-3" {
		t.Fatalf("free = %q", got)
	}
}

func TestValidateLink(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	s := NewService(nil, nil, fixedPin{}, nil, availableEndpoint(), [32]byte{1}, WithClock(func() time.Time { return now }))
	zone := uuid.Must(uuid.NewV7())
	good := LinkInput{Name: " staff ", DisplayName: "Example GmbH", ZoneID: zone, MaxDevices: 50, ExpiresAt: now.Add(30 * 24 * time.Hour), NeedsApproval: true}
	l, err := s.validate(good)
	if err != nil {
		t.Fatal(err)
	}
	if l.Name != "staff" || len(l.Tags) != 1 || l.Tags[0] != (Tag{Key: "rollout", Value: "staff"}) {
		t.Fatalf("defaults: %+v", l)
	}
	none := good
	none.Tags = &[]Tag{}
	if l, err := s.validate(none); err != nil || len(l.Tags) != 0 {
		t.Fatalf("empty tags: %+v, %v", l, err)
	}
	for name, mutate := range map[string]func(*LinkInput){
		"no name":                       func(in *LinkInput) { in.Name = " " },
		"long name":                     func(in *LinkInput) { in.Name = strings.Repeat("n", 65) },
		"control in name":               func(in *LinkInput) { in.Name = "a\tb" },
		"bidi override in display name": func(in *LinkInput) { in.DisplayName = "Acme\u202e moc.live" },
		"bidi isolate in display name":  func(in *LinkInput) { in.DisplayName = "Acme\u2066x\u2069" },
		"zero-width joiner in name":     func(in *LinkInput) { in.Name = "st\u200daff" },
		"left-to-right mark in name":    func(in *LinkInput) { in.Name = "staff\u200e" },
		"private use in display name":   func(in *LinkInput) { in.DisplayName = "Acme\ue000" },
		"no display name":               func(in *LinkInput) { in.DisplayName = "" },
		"long display name":             func(in *LinkInput) { in.DisplayName = strings.Repeat("d", 101) },
		"no zone":                       func(in *LinkInput) { in.ZoneID = uuid.Nil },
		"no devices":                    func(in *LinkInput) { in.MaxDevices = 0 },
		"too many devices":              func(in *LinkInput) { in.MaxDevices = MaxDevices + 1 },
		"past expiry":                   func(in *LinkInput) { in.ExpiresAt = now },
		"far expiry":                    func(in *LinkInput) { in.ExpiresAt = now.Add(MaxLifetime + time.Hour) },
		"bad tag key":                   func(in *LinkInput) { in.Tags = &[]Tag{{Key: "Bad Key", Value: "x"}} },
		"reserved tag key":              func(in *LinkInput) { in.Tags = &[]Tag{{Key: "host.kind", Value: "x"}} },
		"too many tags": func(in *LinkInput) {
			tags := make([]Tag, MaxTags+1)
			for i := range tags {
				tags[i] = Tag{Key: "k" + strings.Repeat("x", i), Value: "v"}
			}
			in.Tags = &tags
		},
	} {
		t.Run(name, func(t *testing.T) {
			in := good
			mutate(&in)
			if _, err := s.validate(in); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("validate = %v, want ErrInvalidInput", err)
			}
		})
	}
}

func TestCreateLinkNeedsRollout(t *testing.T) {
	s := NewService(nil, nil, fixedPin{}, nil, Endpoint{BaseURL: "http://m.example", AgentAddress: "m:8444", Installers: true}, [32]byte{1})
	if _, err := s.CreateLink(bg, uuid.Nil, LinkInput{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("CreateLink = %v, want ErrUnavailable", err)
	}
	// Until a signed installer ships, no link can be handed out (review
	// finding 2, the spec's anti-goal).
	s = NewService(nil, nil, fixedPin{}, nil, Endpoint{BaseURL: "https://m.example", AgentAddress: "m:8444"}, [32]byte{1})
	_, err := s.CreateLink(bg, uuid.Nil, LinkInput{})
	if !errors.Is(err, ErrUnavailable) || !strings.Contains(err.Error(), "signed installer") {
		t.Fatalf("CreateLink without an installer = %v", err)
	}
	if _, err := s.Page(bg, s.LinkToken(uuid.Must(uuid.NewV7()))); !errors.Is(err, ErrRefused) {
		t.Fatalf("Page without an installer = %v", err)
	}
}

func TestPublicPathsRefuseWhileUnavailable(t *testing.T) {
	s := NewService(nil, nil, fixedPin{}, nil, Endpoint{BaseURL: "https://m.example", Installers: true}, [32]byte{1})
	tok := s.LinkToken(uuid.Must(uuid.NewV7()))
	if _, err := s.Page(bg, tok); !errors.Is(err, ErrRefused) {
		t.Fatalf("Page = %v", err)
	}
	if _, err := s.StartPairing(bg, tok); !errors.Is(err, ErrRefused) {
		t.Fatalf("StartPairing = %v", err)
	}
	if _, err := s.Preview(bg, "pxp1_x"); !errors.Is(err, ErrRefused) {
		t.Fatalf("Preview = %v", err)
	}
	if _, _, _, err := s.Exchange(bg, "pxp1_x"); !errors.Is(err, ErrRefused) {
		t.Fatalf("Exchange = %v", err)
	}
}

func TestLinkState(t *testing.T) {
	now := time.Now()
	revoked := now
	for want, l := range map[string]Link{
		"active":  {ExpiresAt: now.Add(time.Hour), MaxDevices: 2, DevicesEnrolled: 1},
		"expired": {ExpiresAt: now, MaxDevices: 2},
		"full":    {ExpiresAt: now.Add(time.Hour), MaxDevices: 2, DevicesEnrolled: 2},
		"revoked": {ExpiresAt: now.Add(time.Hour), MaxDevices: 2, RevokedAt: &revoked},
	} {
		if got := l.State(now); got != want {
			t.Errorf("State = %q, want %q", got, want)
		}
	}
}

// TestInfoNamesTheServerCertificate: the pairing answers carry the gRPC
// certificate's name only when it differs from the agent address's host
// (plan 3.137c R10), the way the install command passes it.
func TestInfoNamesTheServerCertificate(t *testing.T) {
	for _, tc := range []struct {
		name, serverName, want string
	}{
		{"none configured", "", ""},
		{"same as the address", "agents.example", ""},
		{"same, other case", "Agents.Example", ""},
		{"differs", "grpc.internal.example", "grpc.internal.example"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := availableEndpoint()
			e.ServerName = tc.serverName
			s := NewService(nil, nil, fixedPin{}, nil, e, [32]byte{1})
			if got := s.info(Pairing{DisplayName: "Acme"}).ServerName; got != tc.want {
				t.Fatalf("ServerName = %q, want %q", got, tc.want)
			}
		})
	}
}
