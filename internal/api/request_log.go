package api

import (
	"io"
	"log"
	"net/http"

	"github.com/go-chi/chi/v5/middleware"

	"github.com/noixdev/pulsix/internal/logredact"
)

// redactRequestURI is logredact.URI (backlog 7.80, 3.137b).
func redactRequestURI(uri string) string { return logredact.URI(uri) }

// redactingFormatter hands the wrapped formatter a copy of the request whose
// URI carries no invitation token; the request the handlers see is untouched.
type redactingFormatter struct {
	inner middleware.LogFormatter
}

func (f redactingFormatter) NewLogEntry(r *http.Request) middleware.LogEntry {
	c := r.Clone(r.Context())
	c.RequestURI = redactRequestURI(r.RequestURI)
	if r.URL != nil {
		u := *r.URL
		switch {
		case logredact.IsInviteTokenPath(u.Path):
			u.Path, u.RawPath, u.RawQuery = logredact.InviteURI, "", ""
		case logredact.IsRolloutLinkPath(u.Path):
			u.Path, u.RawPath, u.RawQuery = logredact.RolloutURI, "", ""
		case (logredact.IsRolloutPath(u.Path) || logredact.IsSubscriptionLinkPath(u.Path)) && u.RawQuery != "":
			u.RawQuery = "[redacted]"
		}
		c.URL = &u
	}
	return f.inner.NewLogEntry(c)
}

// requestLogger is chi's default request logger writing to out, minus
// invitation tokens (backlog 7.80), rollout link tokens and pairing
// codes (backlog 3.137b), and status page subscription tokens (plan 5C-3
// R6).
func requestLogger(out io.Writer) func(http.Handler) http.Handler {
	return middleware.RequestLogger(redactingFormatter{
		inner: &middleware.DefaultLogFormatter{Logger: log.New(out, "", log.LstdFlags)},
	})
}
