package statusweb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/publicweb"
	"github.com/noixdev/pulsix/internal/statussubs"
)

// Visitor e-mail subscriptions on the public page (backlog 5.8; plan
// docs/superpowers/plans/2026-12-01-status-pages-5C-3-subscriptions.md):
// the form posts to the page itself, and the mails' links lead to
// …/confirm and …/unsubscribe, which act on POST only (R5).

// Subscriptions is the slice of statussubs.Service the handler calls.
type Subscriptions interface {
	Subscribe(ctx context.Context, t statussubs.Target, address string) error
	Confirm(ctx context.Context, token string) (pageName string, ok bool, err error)
	// Unsubscribe reports whether the token unsubscribed someone.
	Unsubscribe(ctx context.Context, token string) (bool, error)
	// UnsubscribeID is the subscriber an issued unsubscribe token names,
	// without reading anything.
	UnsubscribeID(token string) (uuid.UUID, bool)
}

// Subscription limits (plan R7), per manager.
const (
	SubscribePerAddress  = 5
	SubscribeWindow      = 10 * time.Minute
	SubscribePerEmail    = 3
	SubscribeEmailWindow = time.Hour
	LinkPostsPerAddress  = 20
	LinkPostWindow       = 10 * time.Minute
	// UnsubscribeReadsPerSubscriber bounds the database reads one issued
	// unsubscribe token buys per UnsubscribeReadWindow, whoever sends it
	// (fix round 2, N1): the first always lands, replays of a used one
	// cost little.
	UnsubscribeReadsPerSubscriber = 3
	UnsubscribeReadWindow         = 10 * time.Minute
	// maxFormBody bounds a subscribe or link POST's body.
	maxFormBody = 4096
)

// subscriptionLimits are the handler's subscription limiters.
type subscriptionLimits struct {
	ip, email, link, subscriber *keyLimiter
}

func newSubscriptionLimits(now func() time.Time) subscriptionLimits {
	return subscriptionLimits{
		ip:    newKeyLimiter(SubscribePerAddress, SubscribeWindow, now),
		email: newKeyLimiter(SubscribePerEmail, SubscribeEmailWindow, now),
		link:  newKeyLimiter(LinkPostsPerAddress, LinkPostWindow, now),
		// subscriber is keyed by the id an issued unsubscribe token names.
		subscriber: newKeyLimiter(UnsubscribeReadsPerSubscriber, UnsubscribeReadWindow, now),
	}
}

// subscribe answers the form's POST to a page that offers it (plan R4,
// R7): the same answer for every accepted address, never cached.
func (h *Handler) subscribe(w http.ResponseWriter, r *http.Request, ref pageRef, entry *cachedPage, action string) {
	if h.deps.Subscriptions == nil || !entry.page.Subscribe {
		h.notFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	t := h.textsFor(r, entry.page.Language)
	if wait, ok := h.subs.ip.allow(h.deps.ClientIP.FromRequest(r).String()); !ok {
		h.tooMany(w, r, wait)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBody)
	if err := r.ParseForm(); err != nil {
		h.render(w, r, http.StatusUnprocessableEntity, noticePage, view{T: t, Title: t.BadAddressTitle, Heading: t.BadAddressTitle, Body: t.BadAddressBody, Back: action})
		return
	}
	address, err := statussubs.NormalizeAddress(r.PostForm.Get("email"))
	if err != nil {
		h.render(w, r, http.StatusUnprocessableEntity, noticePage, view{T: t, Title: t.BadAddressTitle, Heading: t.BadAddressTitle, Body: t.BadAddressBody, Back: action})
		return
	}
	// The limiter keeps only a hash of the address.
	sum := sha256.Sum256([]byte(strings.ToLower(address)))
	if wait, ok := h.subs.email.allow(hex.EncodeToString(sum[:])); !ok {
		h.tooMany(w, r, wait)
		return
	}
	target := statussubs.Target{Slug: ref.slug}
	if ref.domain != "" {
		target = statussubs.Target{Domain: ref.domain, PageID: ref.page}
	}
	switch err := h.deps.Subscriptions.Subscribe(r.Context(), target, address); {
	case errors.Is(err, statussubs.ErrInvalidAddress):
		h.render(w, r, http.StatusUnprocessableEntity, noticePage, view{T: t, Title: t.BadAddressTitle, Heading: t.BadAddressTitle, Body: t.BadAddressBody, Back: action})
		return
	case errors.Is(err, statussubs.ErrNotFound):
		h.notFound(w, r)
		return
	case err != nil:
		// Logged without the address (plan R6, personal data).
		h.failed(w, r, fmt.Errorf("subscribe: %w", err))
		return
	}
	h.render(w, r, http.StatusOK, noticePage, view{T: t, Title: t.CheckInboxTitle, Heading: t.CheckInboxTitle, Body: t.CheckInboxBody, Back: action})
}

// serveLink answers a mail's confirmation or unsubscribe link (plan R5):
// GET shows a button and reads nothing, POST acts. The answer depends on
// neither the slug nor the host, so it reveals no page.
// byHost is set on a page's own host.
func (h *Handler) serveLink(w http.ResponseWriter, r *http.Request, p part, byHost bool) {
	if h.deps.Subscriptions == nil {
		h.notFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	t := h.textsFor(r, "en")
	token := r.URL.Query().Get("t")
	if r.Method != http.MethodPost {
		v := view{T: t, Title: t.ConfirmTitle, Heading: t.ConfirmTitle, Body: t.ConfirmBody, Button: t.ConfirmButton}
		if p == partUnsubscribe {
			v = view{T: t, Title: t.UnsubscribeTitle, Heading: t.UnsubscribeTitle, Body: t.UnsubscribeBody, Button: t.UnsubscribeButton}
		}
		// The button posts to the link itself.
		h.withFormAction(w, r, r.URL.EscapedPath(), byHost)
		h.render(w, r, http.StatusOK, noticePage, v)
		return
	}
	ip := h.deps.ClientIP.FromRequest(r).String()
	// The body is RFC 8058's List-Unsubscribe=One-Click or the button's
	// nothing; either way only the link's token counts.
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxFormBody))
	if p == partUnsubscribe {
		// An issued token is limited per subscriber, never per address: a
		// mail provider sends many from few addresses, and the first POST
		// for a subscriber always lands (fix rounds 1 and 2, I2, N1). A
		// forged token reads nothing and spends the address's link budget.
		id, issued := h.deps.Subscriptions.UnsubscribeID(token)
		if !issued {
			if wait, ok := h.subs.link.allow(ip); !ok {
				h.tooMany(w, r, wait)
				return
			}
		} else {
			if wait, ok := h.subs.subscriber.allow(id.String()); !ok {
				h.tooMany(w, r, wait)
				return
			}
			if _, err := h.deps.Subscriptions.Unsubscribe(r.Context(), token); err != nil {
				h.failed(w, r, fmt.Errorf("unsubscribe: %w", err))
				return
			}
		}
		h.render(w, r, http.StatusOK, noticePage, view{T: t, Title: t.UnsubscribedTitle, Heading: t.UnsubscribedTitle, Body: t.UnsubscribedBody})
		return
	}
	if wait, ok := h.subs.link.allow(ip); !ok {
		h.tooMany(w, r, wait)
		return
	}
	name, ok, err := h.deps.Subscriptions.Confirm(r.Context(), token)
	switch {
	case err != nil:
		h.failed(w, r, fmt.Errorf("confirm subscription: %w", err))
	case ok:
		h.render(w, r, http.StatusOK, noticePage, view{T: t, Title: t.ConfirmedTitle, Heading: t.ConfirmedTitle, Body: fmt.Sprintf(t.ConfirmedBody, name)})
	default:
		h.render(w, r, http.StatusOK, noticePage, view{T: t, Title: t.StaleTitle, Heading: t.StaleTitle, Body: t.StaleBody})
	}
}

// textsFor picks the visitor's language, def when neither matches.
func (h *Handler) textsFor(r *http.Request, def string) texts {
	t := catalogue[publicweb.PickLang(r.Header.Get("Accept-Language"), def, "en", "de")]
	if t.Lang == "" {
		t = catalogue["en"]
	}
	return t
}

// tooMany answers 429 with the rest of the window as Retry-After.
func (h *Handler) tooMany(w http.ResponseWriter, r *http.Request, wait time.Duration) {
	w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(wait.Seconds())))))
	w.Header().Set("Cache-Control", "no-store")
	t := h.textsFor(r, "en")
	h.render(w, r, http.StatusTooManyRequests, messagePage, view{T: t, Title: t.TooManyTitle, Heading: t.TooManyTitle, Body: t.TooManyBody})
}

// oneClick reports whether r is an unsubscribe POST whose token this
// installation issued: such a request skips the page's request limit and
// is limited per subscriber instead (fix rounds 1 and 2, I2, N1).
func (h *Handler) oneClick(r *http.Request) bool {
	if h.deps.Subscriptions == nil || r.Method != http.MethodPost || !strings.HasSuffix(r.URL.Path, "/unsubscribe") {
		return false
	}
	_, ok := h.deps.Subscriptions.UnsubscribeID(r.URL.Query().Get("t"))
	return ok
}

// withFormAction lets the answer's form post to the URL of the page being
// answered and nowhere else (fix rounds 1 and 2, M1, N2). On a page's own
// host (byHost) that is the Host header as the browser sent it, which
// host-name routing already relies on, with the listener's scheme (behind
// a proxy that ends TLS it is http, and an http source also admits the
// https URL the browser shows: CSP Level 3's scheme upgrade). On the path
// form it is each configured base URL's origin with the path, so a proxy
// that rewrites Host does not break the form; without one configured, the
// Host header. A host or path a source cannot carry (only letters, digits
// and URL punctuation without ';', ',' or quotes) leaves the default: no
// form at all.
func (h *Handler) withFormAction(w http.ResponseWriter, r *http.Request, path string, byHost bool) {
	if !strings.HasPrefix(path, "/") || !sourceSafe(path, "-._~!$&()*+=:@/%") {
		return
	}
	var sources []string
	if !byHost && len(h.pathOrigins) > 0 {
		for _, o := range h.pathOrigins {
			sources = append(sources, o+path)
		}
	} else {
		if !sourceSafe(r.Host, "-.:[]") {
			return
		}
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		sources = []string{scheme + "://" + r.Host + path}
	}
	w.Header().Set("Content-Security-Policy", strings.Replace(csp, "form-action 'none'", "form-action "+strings.Join(sources, " "), 1))
}

// originsOf are the distinct http(s) origins of urls that a CSP source can
// carry, in order (fix round 2, N2).
func originsOf(urls []string) []string {
	var out []string
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || !sourceSafe(u.Host, "-.:[]") {
			continue
		}
		o := u.Scheme + "://" + u.Host
		if !slices.Contains(out, o) {
			out = append(out, o)
		}
	}
	return out
}

// sourceSafe reports whether s is non-empty and holds only ASCII letters,
// digits and the bytes in extra.
func sourceSafe(s, extra string) bool {
	if s == "" {
		return false
	}
	for _, c := range []byte(s) {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && !strings.ContainsRune(extra, rune(c)) {
			return false
		}
	}
	return true
}
