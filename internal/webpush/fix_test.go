package webpush

import (
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/outbound"
)

// TestSendErrorsNeverCarryTheEndpoint (fix round 1, F1): an endpoint is a
// capability; no error Send returns names its path, whatever went wrong.
func TestSendErrorsNeverCarryTheEndpoint(t *testing.T) {
	k, _ := GenerateKeys(rand.Reader)
	const secret = "/push/SECRET-ENDPOINT-TOKEN"
	rcv, _ := newReceiver(t, http.StatusCreated)

	closed := httptest.NewTLSServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "https://elsewhere.example"+secret, http.StatusFound)
	}))
	defer redirect.Close()
	loopback := []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}
	trusting := func(p outbound.Policy) *http.Client {
		c := outbound.NewClient(p, 2*time.Second, nil)
		c.Transport.(*http.Transport).TLSClientConfig = redirect.Client().Transport.(*http.Transport).TLSClientConfig
		return c
	}
	for name, tc := range map[string]struct {
		client   *http.Client
		endpoint string
		want     error
	}{
		"unreachable": {closed.Client(), closedURL + secret, ErrUnreachable},
		"blocked":     {trusting(outbound.NewPolicy(nil, nil)), redirect.URL + secret, ErrUnreachable},
		"redirect":    {trusting(outbound.NewPolicy(loopback, nil)), redirect.URL + secret, ErrUnreachable},
		"bad url":     {redirect.Client(), "https://bad host" + secret, ErrRejected},
	} {
		err := NewClient(tc.client, k, "", time.Now).Send(context.Background(), rcv.subscription(tc.endpoint), Message{Payload: []byte("x")})
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "SECRET-ENDPOINT-TOKEN") {
			t.Errorf("%s: the error names the endpoint: %v", name, err)
		}
	}
}

// TestPaddingHidesTheLength (F9): payloads of different lengths within one
// 256-byte bucket encrypt to the same length, and decrypt to themselves.
func TestPaddingHidesTheLength(t *testing.T) {
	ua, _ := ecdh.P256().GenerateKey(rand.Reader)
	auth := []byte("0123456789abcdef")
	var lengths []int
	for _, p := range []string{"a", strings.Repeat("b", 100), strings.Repeat("c", 254)} {
		body, err := Encrypt([]byte(p), ua.PublicKey().Bytes(), auth, rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := Decrypt(body, ua, auth); err != nil || string(got) != p {
			t.Fatalf("decrypt = %q, %v", got, err)
		}
		lengths = append(lengths, len(body))
	}
	if lengths[0] != lengths[1] || lengths[1] != lengths[2] {
		t.Errorf("lengths %v differ within one bucket", lengths)
	}
	long, _ := Encrypt([]byte(strings.Repeat("d", 256)), ua.PublicKey().Bytes(), auth, rand.Reader)
	if len(long) != lengths[0]+256 {
		t.Errorf("the next bucket is %d bytes, want %d", len(long), lengths[0]+256)
	}
	max, err := Encrypt(make([]byte, MaxPayload), ua.PublicKey().Bytes(), auth, rand.Reader)
	if err != nil || len(max) != 4096 {
		t.Errorf("the largest payload gives %d bytes, %v", len(max), err)
	}
}

// TestAudienceIsTheOrigin (F10): the audience is the endpoint's origin as
// browsers serialise it: lower case, without the scheme's default port.
func TestAudienceIsTheOrigin(t *testing.T) {
	for raw, want := range map[string]string{
		"https://Push.Example.NET:443/x":  "https://push.example.net",
		"https://push.example.net:8443/x": "https://push.example.net:8443",
		"http://push.example.net:80/x":    "http://push.example.net",
		"https://[::1]:443/x":             "https://[::1]",
	} {
		if got, err := audience(raw); err != nil || got != want {
			t.Errorf("%s = %q, %v; want %q", raw, got, err, want)
		}
	}
}
