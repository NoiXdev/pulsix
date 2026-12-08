package notify

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

// tagBox seals as "<aad>|<plain>" and refuses to open a value sealed under
// another channel's aad, like the real box refuses one moved between rows.
// The external tests use it as fakeBox (export_test.go).
type tagBox struct{}

func (tagBox) SealAAD(plain, aad []byte) ([]byte, error) {
	return append(append(append([]byte{}, aad...), '|'), plain...), nil
}

func (tagBox) OpenAAD(sealed, aad []byte) ([]byte, error) {
	prefix := append(append([]byte{}, aad...), '|')
	if !bytes.HasPrefix(sealed, prefix) {
		return nil, errors.New("wrong aad")
	}
	return sealed[len(prefix):], nil
}

// TestOpenWebhookRefusesWhatDoesNotOpen: a channel whose stored config is
// not JSON, or one of whose sealed values (a preset secret, a header, the
// signing secret) was sealed for another channel, is not sent; the error
// names the value, never its contents.
func TestOpenWebhookRefusesWhatDoesNotOpen(t *testing.T) {
	org, id, other := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	box := tagBox{}
	own := func(v string) []byte { b, _ := box.SealAAD([]byte(v), AAD(org, id)); return b }
	foreign := func(v string) []byte { b, _ := box.SealAAD([]byte(v), AAD(org, other)); return b }
	base := webhookConfig{Method: "POST", URLSealed: own("https://hooks.example.test/x")}
	s := NewChannelSender(box, nil, nil, nil, nil)
	for name, tc := range map[string]struct {
		cfg  func() []byte
		want string
	}{
		"config not JSON": {func() []byte { return []byte("{") }, "decode webhook channel"},
		"a foreign secret": {func() []byte {
			c := base
			c.Secrets = []storedHeader{{Name: "token", ValueSealed: foreign("s3cret-token")}}
			b, _ := json.Marshal(c)
			return b
		}, "open secret token"},
		"a foreign header": {func() []byte {
			c := base
			c.Headers = []storedHeader{{Name: "Authorization", ValueSealed: foreign("Bearer s3cret")}}
			b, _ := json.Marshal(c)
			return b
		}, "open header Authorization"},
		"a foreign signing secret": {func() []byte {
			c := base
			c.SigningSealed = foreign("signing-s3cret")
			b, _ := json.Marshal(c)
			return b
		}, "open signing secret"},
	} {
		_, err := s.openWebhook(Channel{ID: id, OrgID: org, Kind: KindWebhook, Config: tc.cfg()})
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s: openWebhook = %v, want %q without the value", name, err, tc.want)
		}
	}
	c := base
	c.Secrets = []storedHeader{{Name: "token", ValueSealed: own("t")}}
	c.Headers = []storedHeader{{Name: "X-A", ValueSealed: own("a")}}
	c.SigningSealed = own("sign")
	cfg, _ := json.Marshal(c)
	w, err := s.openWebhook(Channel{ID: id, OrgID: org, Kind: KindWebhook, Config: cfg})
	if err != nil || w.url != "https://hooks.example.test/x" || w.secrets["token"] != "t" || len(w.headers) != 1 || w.headers[0][1] != "a" || string(w.signingSecret) != "sign" {
		t.Fatalf("openWebhook = %+v, %v", w, err)
	}
}
