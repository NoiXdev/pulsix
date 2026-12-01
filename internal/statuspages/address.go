package statuspages

import (
	"net/netip"
	"net/url"
	"strings"
)

// Addresses is where pages are reached (spec "Serving", plan R12): the
// base URL path addresses hang off (PULSIX_STATUS_PUBLIC_URL, else
// PULSIX_PUBLIC_URL) and the status domain host-name addresses are built
// under (PULSIX_STATUS_DOMAIN).
type Addresses struct {
	BaseURL string
	Domain  string
}

// Address modes.
const (
	ModePath   = "path"
	ModeDomain = "domain"
)

// Reasons a page has no address.
const (
	ReasonNoBaseURL = "no_public_url"
	ReasonNotHTTPS  = "not_https"
)

// AddressStatus says how pages are addressed and, when they cannot be, why.
type AddressStatus struct {
	Available bool
	Mode      string
	Reason    string
}

// Status judges the addresses: with a status domain every page has
// https://<slug>.<domain>; without one the base URL must be https, or
// http on a loopback host.
func (a Addresses) Status() AddressStatus {
	if a.Domain != "" {
		return AddressStatus{Available: true, Mode: ModeDomain}
	}
	st := AddressStatus{Mode: ModePath}
	switch {
	case a.BaseURL == "":
		st.Reason = ReasonNoBaseURL
	case !secureBaseURL(a.BaseURL):
		st.Reason = ReasonNotHTTPS
	default:
		st.Available = true
	}
	return st
}

// URL is the page's address, or "" when pages have none (Status says why).
func (a Addresses) URL(slug string) string {
	if a.Domain != "" {
		return "https://" + slug + "." + a.Domain
	}
	if !a.Status().Available {
		return ""
	}
	return strings.TrimRight(a.BaseURL, "/") + "/status/" + slug
}

// secureBaseURL reports whether raw is https, or http on a loopback host
// (the rollout URL's rule; config and rollout keep their own copies so
// the packages stay apart).
func secureBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		if strings.EqualFold(u.Hostname(), "localhost") {
			return true
		}
		addr, err := netip.ParseAddr(u.Hostname())
		return err == nil && addr.IsLoopback()
	}
	return false
}
