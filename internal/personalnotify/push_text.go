package personalnotify

import (
	"fmt"
	"strings"
	"time"

	"github.com/noixdev/pulsix/internal/locale"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/webpush"
)

// Push content bounds (4.44c R11).
const (
	maxPushTitle = 100
	maxPushBody  = 200
	// pushTTL is how long a push service keeps a push for a browser that
	// is offline.
	pushTTL = 24 * time.Hour
)

// renderPush writes m for an organization (its name and slug) in lang as
// the notification the service worker shows (4.44c R11): the organization
// as the title, the bell's line (or a summary's count) as the body, a link
// into the organization. Names only, as the mail (4.44b R8): never a
// value, a reason or output.
func renderPush(lang string, m mailContent, orgName, orgSlug, publicURL string) webpush.Notification {
	m.Subject, orgName = cleanSubject(m.Subject), cleanName(orgName)
	tx, ok := mailCatalogue[lang]
	if !ok {
		tx = mailCatalogue[locale.EN]
	}
	line, link := mailLine(tx, m), m.Link
	if m.Count > 1 {
		line, link = fmt.Sprintf(tx.summaries[m.Event], m.Count), summaryLinks[m.Event]
	}
	return webpush.Notification{
		Title: cut(orgName, maxPushTitle),
		Body:  cut(line, maxPushBody),
		URL:   orgHref(strings.TrimRight(publicURL, "/"), orgSlug, link),
	}
}

// pushUrgency asks the push service to wake a sleeping device for what
// waits on the person or is critical, and lets the rest wait.
func pushUrgency(e notifyprefs.Event) webpush.Urgency {
	switch e {
	case notifyprefs.EventAlertCritical, notifyprefs.EventRunRequestWaiting, notifyprefs.EventDeviceWaiting:
		return webpush.UrgencyHigh
	}
	return webpush.UrgencyNormal
}

// cut shortens s to at most n runes, marking the cut.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
