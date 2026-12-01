package statusweb

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/statuspages"
)

// Claim states of the fake: a served domain, a claim never verified, and
// a domain verified once and given up.
const (
	served  = "served"
	pending = "pending"
	lapsed  = "lapsed"
)

// pageOf is the fake id of the page claiming domain.
func pageOf(domain string) uuid.UUID { return uuid.NewSHA1(uuid.NameSpaceDNS, []byte(domain)) }

// owner is the page serving domain: owners overrides pageOf.
func (f *fakeDomains) owner(domain string) uuid.UUID {
	if id, ok := f.owners[domain]; ok {
		return id
	}
	return pageOf(domain)
}

// fakeDomains serves custom domains from a map: claims (domain → state)
// and the page and logo behind each served domain.
type fakeDomains struct {
	mu        sync.Mutex
	claims    map[string]string
	pages     map[string]statuspages.PublicPage
	logos     map[string][]byte
	loads     int
	pageReads map[string]int
	fail      error
	// owners names the page serving a domain when it is not pageOf's.
	owners map[string]uuid.UUID
}

func (f *fakeDomains) PublicDomains(context.Context) (map[string]uuid.UUID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.loads++
	if f.fail != nil {
		return nil, f.fail
	}
	out := make(map[string]uuid.UUID, len(f.claims))
	for d, st := range f.claims {
		switch st {
		case served:
			out[d] = f.owner(d)
		case lapsed:
			out[d] = uuid.Nil
		}
	}
	return out, nil
}

func (f *fakeDomains) PublicPageByDomain(_ context.Context, domain string, page uuid.UUID) (statuspages.PublicPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pageReads[domain]++
	p, ok := f.pages[domain]
	if !ok || f.claims[domain] != served || page != f.owner(domain) {
		return statuspages.PublicPage{}, statuspages.ErrNotFound
	}
	return p, nil
}

func (f *fakeDomains) PublicLogoByDomain(_ context.Context, domain string, page uuid.UUID) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.logos[domain]
	if !ok || f.claims[domain] != served || page != f.owner(domain) {
		return nil, statuspages.ErrNotFound
	}
	return l, nil
}

func (f *fakeDomains) set(fn func(f *fakeDomains)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

const (
	verifiedHost = "status.verified.example"
	pendingHost  = "status.pending.example"
	unpubHost    = "status.unpub.example"
	goneHost     = "status.gone.example"
	lapsedHost   = "status.lapsed.example"
)

func domainWorld(t *testing.T) (*world, *fakeDomains) {
	t.Helper()
	fd := &fakeDomains{
		claims:    map[string]string{verifiedHost: served, pendingHost: pending, unpubHost: served, lapsedHost: lapsed},
		pages:     map[string]statuspages.PublicPage{verifiedHost: {Name: "Verified Co", Language: "en", LogoHash: strings.Repeat("ab", 32)}},
		logos:     map[string][]byte{verifiedHost: []byte("\x89PNG verified")},
		pageReads: map[string]int{},
	}
	w := &world{now: time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC), pages: acme()}
	w.h = New(Deps{Pages: w.pages, Domains: fd, Domain: "status.example.com", NotStatusHosts: []string{"https://pulsix.example.com"}, Clock: func() time.Time { return w.now }})
	return w, fd
}

// TestCustomDomainRoutingMatrix (plan 5C-2 R9, R12, R13): a verified
// domain serves its page, logo and summary at "/" and nothing else; an
// unverified or unknown domain answers exactly like an unknown host, and
// a verified domain of an unpublished page answers the one 404 for every
// path.
func TestCustomDomainRoutingMatrix(t *testing.T) {
	w, _ := domainWorld(t)
	notFound := w.get("http://unknown.example/").Body.String()
	type want struct {
		code int
		has  string
	}
	for _, host := range []string{verifiedHost, pendingHost, unpubHost, goneHost, lapsedHost} {
		for path, exp := range map[string]want{
			"/":                    {404, ""},
			"/logo":                {404, ""},
			"/summary.json":        {404, ""},
			"/app/hosts":           {404, ""},
			"/api/v1/orgs":         {404, ""},
			"/status/acme":         {200, "Acme &lt;Services&gt;"},
			"/status/acme/summary": {404, ""},
		} {
			if host == unpubHost && path == "/status/acme" {
				// A verified domain is a page's own host even while its
				// page is unpublished: only its own page answers there.
				exp = want{404, ""}
			}
			if host == verifiedHost {
				switch path {
				case "/":
					exp = want{200, "Verified Co"}
				case "/logo":
					exp = want{200, "\x89PNG verified"}
				case "/summary.json":
					exp = want{200, `"name":"Verified Co"`}
				case "/status/acme":
					// A page's own host answers only its own page (5A-2 R4).
					exp = want{404, ""}
				}
			}
			rec := w.get("http://" + host + path)
			if rec.Code != exp.code || !strings.Contains(rec.Body.String(), exp.has) {
				t.Errorf("%s%s = %d %.60q, want %d with %q", host, path, rec.Code, rec.Body.String(), exp.code, exp.has)
			}
			if exp.code == 404 && rec.Body.String() != notFound {
				t.Errorf("%s%s: a 404 unlike an unknown host's", host, path)
			}
			if rec.Header().Get("Set-Cookie") != "" {
				t.Errorf("%s%s set a cookie", host, path)
			}
		}
	}
	for host, want := range map[string]bool{
		// A claim never verified changes no routing (fix round 1, C1); a
		// domain verified before and given up keeps the web interface
		// away.
		verifiedHost: true, pendingHost: false, unpubHost: true, goneHost: false, lapsedHost: true,
		"STATUS.Verified.Example.:443": true, "pulsix.example.com": false, "unknown.example": false,
	} {
		if got := w.h.StatusHost(context.Background(), host); got != want {
			t.Errorf("StatusHost(%q) = %v, want %v", host, got, want)
		}
	}
}

// TestCustomDomainNeverTheInstallationsOwn (plan 5C-2 R1, R9): a claim on
// an excluded host or at or under the status domain (config changed after
// it was set) is never taken for a custom domain.
func TestCustomDomainNeverTheInstallationsOwn(t *testing.T) {
	w, fd := domainWorld(t)
	fd.set(func(f *fakeDomains) {
		for _, d := range []string{"pulsix.example.com", "status.example.com", "www.status.example.com"} {
			f.claims[d] = served
			f.pages[d] = statuspages.PublicPage{Name: "Hijack"}
		}
	})
	for _, host := range []string{"pulsix.example.com", "status.example.com", "www.status.example.com"} {
		if rec := w.get("http://" + host + "/"); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Hijack") {
			t.Errorf("%s = %d", host, rec.Code)
		}
		if w.h.StatusHost(context.Background(), host) {
			t.Errorf("StatusHost(%q)", host)
		}
	}
}

// TestNormalHostRefusesNonASCII (plan 5C-2 R9): the Kelvin sign is not a
// k, whatever strings.ToLower says.
func TestNormalHostRefusesNonASCII(t *testing.T) {
	w, fd := domainWorld(t)
	fd.set(func(f *fakeDomains) {
		f.claims["status.kunde.example"] = served
		f.pages["status.kunde.example"] = statuspages.PublicPage{Name: "Kunde"}
	})
	if rec := w.get("http://status.kunde.example/"); rec.Code != http.StatusOK {
		t.Fatalf("plain = %d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/", nil)
	req.Host = "status.Kunde.example"
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound || w.h.StatusHost(context.Background(), req.Host) {
		t.Fatalf("Kelvin sign = %d", rec.Code)
	}
	if normalHost("ACME.Example.:8443") != "acme.example" || normalHost("ä.example") != "" {
		t.Fatal("normalHost")
	}
}

// TestDomainServedFromItsOwnRead (plan 5C-2 R9, R10): the page is read
// by the domain, once per CacheTTL, apart from the slug's; the index is
// read once per DomainRefresh however many requests come.
func TestDomainServedFromItsOwnRead(t *testing.T) {
	w, fd := domainWorld(t)
	for range 20 {
		if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 200 {
			t.Fatalf("status %d", rec.Code)
		}
		_ = w.get("http://" + verifiedHost + "/summary.json")
		_ = w.get("http://other.example/status/acme")
	}
	if fd.pageReads[verifiedHost] != 1 || w.pages.reads != 1 || fd.loads != 1 {
		t.Fatalf("domain reads %d, slug reads %d, index loads %d", fd.pageReads[verifiedHost], w.pages.reads, fd.loads)
	}
	// The slug's page never answers for the domain, nor the other way.
	if body := w.get("http://" + verifiedHost + "/").Body.String(); strings.Contains(body, "Acme") {
		t.Fatal("the domain answered the slug's page")
	}
	w.now = w.now.Add(DomainRefresh)
	_ = w.get("http://" + verifiedHost + "/")
	if fd.loads != 2 || fd.pageReads[verifiedHost] != 1 {
		t.Fatalf("after DomainRefresh: loads %d, page reads %d", fd.loads, fd.pageReads[verifiedHost])
	}
	// A request on the web interface's host never reads the index.
	w.now = w.now.Add(DomainRefresh)
	if w.h.StatusHost(context.Background(), "pulsix.example.com") || fd.loads != 2 {
		t.Fatalf("own host read the index: loads %d", fd.loads)
	}
}

// TestDomainChangeStopsServingAtOnce (plan 5C-2 R11): after a local
// change the next request answers 404, cache included; without one, the
// next refresh does.
func TestDomainChangeStopsServingAtOnce(t *testing.T) {
	for _, change := range []string{"removed", "unverified", "changed"} {
		t.Run(change, func(t *testing.T) {
			w, fd := domainWorld(t)
			if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 200 {
				t.Fatalf("before: %d", rec.Code)
			}
			fd.set(func(f *fakeDomains) {
				switch change {
				case "removed":
					delete(f.claims, verifiedHost)
				case "unverified":
					f.claims[verifiedHost] = lapsed
				case "changed":
					delete(f.claims, verifiedHost)
					f.claims["status.new.example"] = pending
				}
			})
			// Another manager's change: served from the index until it is
			// DomainRefresh old.
			if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 200 {
				t.Fatalf("within DomainRefresh: %d", rec.Code)
			}
			w.h.DomainsChanged()
			if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 404 {
				t.Fatalf("after DomainsChanged: %d", rec.Code)
			}
			for _, p := range []string{"/logo", "/summary.json"} {
				if rec := w.get("http://" + verifiedHost + p); rec.Code != 404 {
					t.Fatalf("%s after DomainsChanged: %d", p, rec.Code)
				}
			}
			if change == "changed" && w.get("http://status.new.example/").Code != 404 {
				t.Fatal("an unverified new domain served")
			}
		})
	}
}

// TestDomainIndexRefreshes (plan 5C-2 R10, R11): another manager's
// removal shows after DomainRefresh, the page cache notwithstanding.
func TestDomainIndexRefreshes(t *testing.T) {
	w, fd := domainWorld(t)
	_ = w.get("http://" + verifiedHost + "/")
	fd.set(func(f *fakeDomains) { f.claims[verifiedHost] = lapsed })
	w.now = w.now.Add(DomainRefresh - time.Second)
	if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 200 {
		t.Fatalf("before the refresh: %d", rec.Code)
	}
	w.now = w.now.Add(time.Second)
	if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 404 {
		t.Fatalf("after the refresh: %d", rec.Code)
	}
	// Verified again: read afresh, not from the dropped entry.
	fd.set(func(f *fakeDomains) {
		f.claims[verifiedHost] = served
		f.pages[verifiedHost] = statuspages.PublicPage{Name: "Verified Again", Language: "en"}
	})
	w.h.DomainsChanged()
	if body := w.get("http://" + verifiedHost + "/").Body.String(); !strings.Contains(body, "Verified Again") {
		t.Fatal("served the page dropped from the cache")
	}
}

// TestDomainIndexFailure (plan 5C-2 R10): a failed read keeps the last
// claims; after a local change it serves nothing but keeps the claims.
func TestDomainIndexFailure(t *testing.T) {
	w, fd := domainWorld(t)
	_ = w.get("http://" + verifiedHost + "/")
	fd.set(func(f *fakeDomains) { f.fail = errors.New("database down") })
	w.now = w.now.Add(DomainRefresh)
	if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 200 {
		t.Fatalf("a failed refresh: %d", rec.Code)
	}
	w.h.DomainsChanged()
	if rec := w.get("http://" + verifiedHost + "/"); rec.Code != 404 {
		t.Fatalf("a failed read after a change: %d", rec.Code)
	}
	if !w.h.StatusHost(context.Background(), verifiedHost) {
		t.Fatal("the claim no longer keeps the web interface away")
	}
	// A first read that fails serves nothing.
	w2, fd2 := domainWorld(t)
	fd2.fail = errors.New("down")
	if rec := w2.get("http://" + verifiedHost + "/"); rec.Code != 404 {
		t.Fatalf("first read failed: %d", rec.Code)
	}
}

// TestRefusingAnswersTheOne404 (plan 5C-2 R12).
func TestRefusingAnswersTheOne404(t *testing.T) {
	w, _ := domainWorld(t)
	rf := w.h.Refusing()
	notFound := w.get("http://unknown.example/").Body.String()
	for _, target := range []string{"http://" + verifiedHost + "/", "http://acme.status.example.com/", "http://" + pendingHost + "/api/v1/orgs"} {
		rec := httptest.NewRecorder()
		rf.ServeHTTP(rec, httptest.NewRequest("GET", target, nil))
		if rec.Code != 404 || rec.Body.String() != notFound || rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s = %d", target, rec.Code)
		}
	}
	for host, want := range map[string]bool{verifiedHost: true, pendingHost: false, lapsedHost: true, "acme.status.example.com": true, "pulsix.example.com": false, goneHost: false} {
		if got := rf.StatusHost(context.Background(), host); got != want {
			t.Errorf("StatusHost(%q) = %v", host, got)
		}
	}
}

// TestDomainMovingToAnotherPage (fix round 1, I1): a domain that stays
// served while another page takes it over (on another manager, so no
// DomainsChanged here) shows the new page once the index is refreshed,
// never the old one from the cache.
func TestDomainMovingToAnotherPage(t *testing.T) {
	w, fd := domainWorld(t)
	if body := w.get("http://" + verifiedHost + "/").Body.String(); !strings.Contains(body, "Verified Co") {
		t.Fatal("before the move")
	}
	fd.set(func(f *fakeDomains) {
		f.owners = map[string]uuid.UUID{verifiedHost: uuid.New()}
		f.pages[verifiedHost] = statuspages.PublicPage{Name: "Other Org Page", Language: "en"}
	})
	w.now = w.now.Add(DomainRefresh)
	body := w.get("http://" + verifiedHost + "/").Body.String()
	if strings.Contains(body, "Verified Co") || !strings.Contains(body, "Other Org Page") {
		t.Fatalf("after the move and a refresh: %.200q", body)
	}
	for _, p := range []string{"/summary.json"} {
		if b := w.get("http://" + verifiedHost + p).Body.String(); strings.Contains(b, "Verified Co") {
			t.Fatalf("%s kept the old page", p)
		}
	}
}

// TestStaleIndexNeverReadsAnotherPage (fix round 1, I1): while the index
// still names the old page, the read asks for that page and finds
// nothing, so the new owner's page is never cached under the old one.
func TestStaleIndexNeverReadsAnotherPage(t *testing.T) {
	w, fd := domainWorld(t)
	_ = w.get("http://other.example/status/acme") // fills nothing for the domain
	if w.h.StatusHost(context.Background(), verifiedHost) != true {
		t.Fatal("index")
	}
	fd.set(func(f *fakeDomains) {
		f.owners = map[string]uuid.UUID{verifiedHost: uuid.New()}
		f.pages[verifiedHost] = statuspages.PublicPage{Name: "Other Org Page", Language: "en"}
	})
	if rec := w.get("http://" + verifiedHost + "/"); rec.Code != http.StatusNotFound {
		t.Fatalf("stale index read = %d %.100q", rec.Code, rec.Body.String())
	}
}

// TestHostsNoClaimCanNameSkipTheIndex (fix round 1, M2): an IP literal or
// a name no claim can have never reads the domain index, so health probes
// by address stay free of the database.
func TestHostsNoClaimCanNameSkipTheIndex(t *testing.T) {
	w, fd := domainWorld(t)
	for _, host := range []string{"10.1.2.3:8443", "10.1.2.3", "[::1]:8443", "[fe80::1]", "localhost:8443", "pulsix.localhost", "under_score.example", "xn--abc.example"} {
		if w.h.StatusHost(context.Background(), host) {
			t.Errorf("StatusHost(%q)", host)
		}
		if rec := w.get("http://" + host + "/status/acme"); rec.Code != http.StatusOK {
			t.Errorf("path form on %s = %d", host, rec.Code)
		}
	}
	if fd.loads != 0 {
		t.Fatalf("the index was read %d times", fd.loads)
	}
}
