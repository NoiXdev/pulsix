package logredact

import "testing"

func TestPath(t *testing.T) {
	for in, want := range map[string]string{
		"/rollout/l/SECRET":         "/rollout/l/[redacted]",
		"/rollout/l/SECRET/connect": "/rollout/l/[redacted]",
		"/ROLLOUT/l/SECRET":         "/rollout/l/[redacted]",
		"/a/../rollout/l/SECRET":    "/rollout/l/[redacted]",
		"/invite/SECRET":            "/invite/[redacted]",
		"/rollout/v1/pairing/x":     "/rollout/v1/pairing/x",
		"/o/acme/hosts":             "/o/acme/hosts",
	} {
		if got := Path(in); got != want {
			t.Errorf("Path(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestURI(t *testing.T) {
	for in, want := range map[string]string{
		"/rollout/l/SECRET?x=1":                 "/rollout/l/[redacted]",
		"/rollout/v1/pairing/preview?code=pxp1": "/rollout/v1/pairing/preview?[redacted]",
		"/invite/tok?x=1":                       "/invite/[redacted]",
		"/api/v1/orgs?x=1":                      "/api/v1/orgs?x=1",
	} {
		if got := URI(in); got != want {
			t.Errorf("URI(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestSubscriptionLinkQueries: the query of a path ending in confirm or
// unsubscribe is redacted, any other query is kept (plan 5C-3 R6).
func TestSubscriptionLinkQueries(t *testing.T) {
	for in, want := range map[string]string{
		"/status/a/confirm?t=x":     "/status/a/confirm?[redacted]",
		"/unsubscribe?t=x":          "/unsubscribe?[redacted]",
		"/Unsubscribe/?t=x":         "/Unsubscribe/?[redacted]",
		"/status/a/confirm":         "/status/a/confirm",
		"/status/a?t=x":             "/status/a?t=x",
		"/api/v1/x/confirmed?t=x":   "/api/v1/x/confirmed?t=x",
		"/status/a/unsubscribe?t=":  "/status/a/unsubscribe?[redacted]",
		"/a/%75nsubscribe?t=secret": "/a/%75nsubscribe?[redacted]",
	} {
		if got := URI(in); got != want {
			t.Errorf("URI(%q) = %q, want %q", in, got, want)
		}
	}
}
