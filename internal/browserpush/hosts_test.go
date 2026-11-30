package browserpush

import "testing"

// TestHostsAllow (F2): only the browsers' push services, on port 443,
// plus what the installation adds.
func TestHostsAllow(t *testing.T) {
	h := NewHosts("push.example.org", "*.ntfy.example.net", "kpush.example.org")
	for endpoint, want := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/abc":                true,
		"https://FCM.googleapis.com:443/fcm/send/abc":            true,
		"https://web.push.apple.com/QG9…":                        true,
		"https://updates.push.services.mozilla.com/wpush/v2/abc": true,
		"https://db5p.notify.windows.com/w/?token=abc":           true,
		"https://push.example.org/x":                             true,
		"https://a.ntfy.example.net/x":                           true,
		"https://ntfy.example.net/x":                             false,
		"https://fcm.googleapis.com:8443/fcm/send/abc":           false,
		"http://fcm.googleapis.com/fcm/send/abc":                 false,
		"https://evil.example/fcm.googleapis.com":                false,
		"https://fcm.googleapis.com.evil.example/x":              false,
		"https://push.apple.com/x":                               false,
		"https://u:p@fcm.googleapis.com/x":                       false,
		"https://10.0.0.1/x":                                     false,
		// Fix round 2, N1: Unicode case folding must not map a look-alike
		// onto an allowed host (İ lower-cases to i, the Kelvin sign to k),
		// and punycode names no listed host.
		"https://fcm.googleap\u0130s.com/fcm/send/abc": false,
		"https://fcm.googleap%C4%B0s.com/fcm/send/abc": false,
		"https://\u212apush.example.org/x":             false,
		"https://kpush.example.org/x":                  true,
		"https://xn--fcm-googleapis-9ja.com/x":         false,
	} {
		if got := h.Allows(endpoint); got != want {
			t.Errorf("%s = %v, want %v", endpoint, got, want)
		}
	}
	for p, ok := range map[string]bool{"push.example.org": true, "*.example.net": true, "*": false, "https://x.example": false, "x.example:443": false, "localhost": false,
		"push.examp\u0130e.org": false, "*.ntfy.exampl\u212a.net": false} {
		if err := CheckHostPattern(p); (err == nil) != ok {
			t.Errorf("CheckHostPattern(%q) = %v", p, err)
		}
	}
}
