package statuspages

import "testing"

func TestAddresses(t *testing.T) {
	cases := map[string]struct {
		a      Addresses
		url    string
		mode   string
		reason string
	}{
		"path":           {Addresses{BaseURL: "https://pulsix.example.com/"}, "https://pulsix.example.com/status/acme", ModePath, ""},
		"path with base": {Addresses{BaseURL: "https://example.com/pulsix"}, "https://example.com/pulsix/status/acme", ModePath, ""},
		"loopback http":  {Addresses{BaseURL: "http://127.0.0.1:8080"}, "http://127.0.0.1:8080/status/acme", ModePath, ""},
		"localhost http": {Addresses{BaseURL: "http://localhost:8080"}, "http://localhost:8080/status/acme", ModePath, ""},
		"plain http":     {Addresses{BaseURL: "http://pulsix.example.com"}, "", ModePath, ReasonNotHTTPS},
		"no base":        {Addresses{}, "", ModePath, ReasonNoBaseURL},
		"domain":         {Addresses{BaseURL: "http://pulsix.example.com", Domain: "status.example.com"}, "https://acme.status.example.com", ModeDomain, ""},
	}
	for name, c := range cases {
		st := c.a.Status()
		if st.Mode != c.mode || st.Reason != c.reason || st.Available != (c.reason == "") {
			t.Errorf("%s: status = %+v", name, st)
		}
		if got := c.a.URL("acme"); got != c.url {
			t.Errorf("%s: URL = %q, want %q", name, got, c.url)
		}
	}
}
