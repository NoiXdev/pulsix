package pairing

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"time"
)

// maxForm bounds a posted form: a connect string plus a request id.
const maxForm = 8 << 10

// refreshSeconds is how often the page reloads itself while connecting
// (a meta refresh: no script, so the CSP allows none).
const refreshSeconds = 2

const pageStyles = `
:root{color-scheme:light dark;--fg:#1d2433;--muted:#5b6578;--bg:#f6f7fb;--card:#fff;--line:#dfe3ec;--accent:#2f6df6;--warn:#b42318}
@media (prefers-color-scheme:dark){:root{--fg:#e8ebf2;--muted:#a3abbd;--bg:#12151c;--card:#1b2030;--line:#2c3346;--accent:#6c9bff;--warn:#ff7a6e}}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,-apple-system,"Segoe UI",sans-serif}
main{max-width:36rem;margin:3rem auto;padding:0 1rem}
.card{background:var(--card);border:1px solid var(--line);border-radius:12px;padding:1.5rem}
h1{font-size:1.3rem;margin:0 0 1rem}
p{margin:.6rem 0}.muted{color:var(--muted)}.warn{color:var(--warn)}
bdi{font-weight:600}
textarea{width:100%;box-sizing:border-box;min-height:6rem;font:13px ui-monospace,monospace;border:1px solid var(--line);border-radius:8px;padding:.5rem;background:var(--bg);color:var(--fg)}
.row{display:flex;gap:.6rem;margin-top:1.2rem;flex-wrap:wrap}
button{font:inherit;border-radius:8px;padding:.5rem 1.1rem;border:1px solid var(--line);background:var(--card);color:var(--fg);cursor:pointer}
button.primary{background:var(--accent);border-color:var(--accent);color:#fff}
a{color:var(--accent)}
`

// view is what the template reads.
type pageView struct {
	T       texts
	Nonce   string
	State   string
	ID      string
	Info    Info
	Detail  bool
	Why     string
	Refresh int
	Invalid bool
	// Previous names a lapsed earlier pairing's organization.
	Previous string
}

var pageTmpl = template.Must(template.New("pair").Parse(`<!doctype html>
<html lang="{{.T.Lang}}"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<meta name="referrer" content="no-referrer">{{if .Refresh}}<meta http-equiv="refresh" content="{{.Refresh}}">{{end}}
<title>{{.T.Title}}</title><style nonce="{{.Nonce}}">` + pageStyles + `</style></head><body><main><div class="card">
{{- if eq .State "paste"}}
<h1>{{.T.Title}}</h1>{{template "previous" .}}<p class="muted">{{.T.PasteBody}}</p>
{{if .Invalid}}<p class="warn">{{.T.InvalidLink}}</p>{{end}}
<form method="post" action="/pair"><textarea name="link" aria-label="{{.T.PasteLabel}}" required autofocus spellcheck="false"></textarea>
<div class="row"><button class="primary" type="submit">{{.T.Continue}}</button></div></form>
{{- else if eq .State "ask"}}
<h1>{{.T.QuestionPre}}<bdi>{{.Info.DisplayName}}</bdi>{{.T.QuestionMid}}<bdi>{{.Info.ManagerHost}}</bdi>{{.T.QuestionPost}}</h1>
{{if .Info.ProbingAllowed}}<p><strong>{{.T.ProbingLine}}</strong></p>{{end}}
{{template "previous" .}}
{{if .Detail}}<p class="muted">{{.T.AgentDetail}}<bdi>{{.Info.AgentAddress}}</bdi>.</p>{{end}}
<p class="muted">{{.T.NothingYet}}</p>
<div class="row"><form method="post" action="/pair/confirm"><input type="hidden" name="r" value="{{.ID}}"><button class="primary" type="submit">{{.T.Connect}}</button></form>
<form method="post" action="/pair/cancel"><input type="hidden" name="r" value="{{.ID}}"><button type="submit">{{.T.Cancel}}</button></form></div>
{{- else if eq .State "previewing"}}
<h1>{{.T.Checking}}</h1><p class="muted">{{.T.SelfRefresh}}</p>
{{- else if eq .State "connecting"}}
<h1>{{.T.Connecting}}</h1><p class="muted">{{.T.SelfRefresh}}</p>
<div class="row"><form method="post" action="/pair/cancel"><input type="hidden" name="r" value="{{.ID}}"><button type="submit">{{.T.Cancel}}</button></form></div>
{{- else if eq .State "connected"}}
<h1>{{.T.ConnectedPre}}<bdi>{{.Info.DisplayName}}</bdi>{{.T.ConnectedPost}}</h1>
{{- else if eq .State "failed"}}
<h1>{{.T.FailedTitle}}</h1><p>{{.Why}}</p><p><a href="/pair">{{.T.StartAgain}}</a></p>
{{- else if eq .State "unusable"}}
<h1>{{.T.UnusableTitle}}</h1><p>{{.Why}}</p><p><a href="/pair">{{.T.StartAgain}}</a></p>
{{- else if eq .State "cancelled"}}
<h1>{{.T.Title}}</h1><p>{{.T.Cancelled}}</p><p><a href="/pair">{{.T.StartAgain}}</a></p>
{{- else if eq .State "expired"}}
<h1>{{.T.Title}}</h1><p>{{.T.Expired}}</p><p><a href="/pair">{{.T.StartAgain}}</a></p>
{{- else if eq .State "noaccess"}}
<h1>{{.T.Title}}</h1><p>{{.T.NoAccess}}</p>
{{- else if eq .State "busy"}}
<h1>{{.T.Title}}</h1><p>{{.T.WhyBusy}}</p><p><a href="/pair">{{.T.StartAgain}}</a></p>
{{- else}}
<h1>{{.T.Title}}</h1><p>{{.T.Enrolled}}</p>
{{- end}}
</div></main></body></html>
{{define "previous"}}{{if .Previous}}<p class="warn">{{.T.PreviousPre}}<bdi>{{.Previous}}</bdi>{{.T.PreviousPost}}</p>{{end}}{{end}}
`))

// Handler serves the pairing page under /pair (plan R4, R5). It answers
// only a loopback peer that names a loopback host, so neither the network
// nor a site that resolves to 127.0.0.1 (DNS rebinding) reaches it, and
// it refuses cross-origin posts, so another site cannot submit or
// confirm.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /pair", s.serveGet)
	mux.HandleFunc("POST /pair", s.servePaste)
	mux.HandleFunc("POST /pair/confirm", s.serveDecide(s.Confirm))
	mux.HandleFunc("POST /pair/cancel", s.serveDecide(s.Cancel))
	// Every action needs the session the hand-off's secret starts (plan
	// R18): only root and the console user reach the hand-off, so no other
	// local account or process gets this far.
	protected := http.NewCrossOriginProtection().Handler(mux)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Cache-Control", "no-store")
		if !LoopbackRequest(r) {
			http.Error(w, textsFor(r).Forbidden, http.StatusMisdirectedRequest)
			return
		}
		protected.ServeHTTP(w, r)
	})
}

// LoopbackRequest reports a request from this machine's loopback that
// names a loopback host.
func LoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil || !loopbackHost(host) {
		return false
	}
	h := r.Host
	if hh, _, err := net.SplitHostPort(h); err == nil {
		h = hh
	}
	return loopbackHost(h)
}

// sessionCookie names the pairing session's cookie.
const sessionCookie = "pulsix_pair"

// sessionOf is the request's session, "" without one.
func sessionOf(r *http.Request) string {
	c, err := r.Cookie(sessionCookie)
	if err != nil {
		return ""
	}
	return c.Value
}

// noSession answers a caller the hand-off did not send: a page that says
// to open the app.
func (s *Service) noSession(w http.ResponseWriter, r *http.Request) {
	if !s.Active() {
		s.render(w, r, http.StatusConflict, pageView{State: "enrolled"})
		return
	}
	s.render(w, r, http.StatusForbidden, pageView{State: "noaccess"})
}

// redeem exchanges the hand-off's secret for the session cookie and goes
// on to the request it carried, or to the paste form.
func (s *Service) redeem(w http.ResponseWriter, r *http.Request, secret string) {
	session, id, err := s.Redeem(secret)
	switch {
	case errors.Is(err, ErrEnrolled):
		s.render(w, r, http.StatusConflict, pageView{State: "enrolled"})
		return
	case errors.Is(err, ErrNoSession):
		s.render(w, r, http.StatusForbidden, pageView{State: "noaccess"})
		return
	case session == "":
		s.render(w, r, http.StatusInternalServerError, pageView{State: "failed", Why: textsFor(r).WhyOther})
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookie, Value: session, Path: "/pair", MaxAge: int(sessionTTL / time.Second),
		HttpOnly: true, SameSite: http.SameSiteStrictMode, Secure: r.TLS != nil,
	})
	switch {
	case errors.Is(err, ErrBusy):
		s.render(w, r, http.StatusTooManyRequests, pageView{State: "busy"})
	case err != nil:
		s.render(w, r, http.StatusInternalServerError, pageView{State: "failed", Why: textsFor(r).WhyOther})
	case id != "":
		http.Redirect(w, r, "/pair?r="+url.QueryEscape(id), http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/pair", http.StatusSeeOther)
	}
}

func (s *Service) serveGet(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if secret := q.Get("s"); secret != "" {
		s.redeem(w, r, secret)
		return
	}
	session := sessionOf(r)
	id := q.Get("r")
	if id == "" {
		switch {
		case !s.Active():
			s.render(w, r, http.StatusOK, pageView{State: "enrolled"})
		case !s.HasSession(session):
			s.noSession(w, r)
		default:
			s.render(w, r, http.StatusOK, pageView{State: "paste"})
		}
		return
	}
	v, ok := s.Get(session, id)
	if !ok {
		s.render(w, r, http.StatusNotFound, pageView{State: "expired"})
		return
	}
	t := textsFor(r)
	pv := pageView{ID: v.ID, Info: v.Info}
	switch v.Status {
	case StatusAsk:
		pv.State = "ask"
		ahost, _, _ := net.SplitHostPort(v.Info.AgentAddress)
		mhost := v.Info.ManagerHost
		if u, err := url.Parse("//" + mhost); err == nil {
			mhost = u.Hostname()
		}
		pv.Detail = ahost != "" && ahost != mhost
	case StatusUnusable:
		pv.State, pv.Why = "unusable", t.why(v.Err)
	case StatusPreviewing:
		pv.State, pv.Refresh = "previewing", 1
	case StatusConnecting:
		pv.State, pv.Refresh = "connecting", refreshSeconds
	case StatusConnected:
		pv.State = "connected"
	case StatusFailed:
		pv.State, pv.Why = "failed", t.why(v.Err)
	default:
		pv.State = "cancelled"
	}
	s.render(w, r, http.StatusOK, pv)
}

func (s *Service) servePaste(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, maxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
		return
	}
	id, err := s.Submit(sessionOf(r), r.PostForm.Get("link"))
	switch {
	case errors.Is(err, ErrNoSession):
		s.noSession(w, r)
	case errors.Is(err, ErrInvalidLink):
		s.render(w, r, http.StatusBadRequest, pageView{State: "paste", Invalid: true})
	case errors.Is(err, ErrEnrolled):
		s.render(w, r, http.StatusConflict, pageView{State: "enrolled"})
	case errors.Is(err, ErrBusy):
		s.render(w, r, http.StatusTooManyRequests, pageView{State: "busy"})
	case err != nil:
		s.render(w, r, http.StatusInternalServerError, pageView{State: "failed", Why: textsFor(r).WhyOther})
	default:
		http.Redirect(w, r, "/pair?r="+url.QueryEscape(id), http.StatusSeeOther)
	}
}

func (s *Service) serveDecide(decide func(session, id string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxForm)
		if err := r.ParseForm(); err != nil {
			http.Error(w, http.StatusText(http.StatusBadRequest), http.StatusBadRequest)
			return
		}
		id := r.PostForm.Get("r")
		session := sessionOf(r)
		if !s.HasSession(session) {
			s.noSession(w, r)
			return
		}
		switch err := decide(session, id); {
		case errors.Is(err, ErrUnknownRequest):
			s.render(w, r, http.StatusNotFound, pageView{State: "expired"})
		case errors.Is(err, ErrEnrolled):
			s.render(w, r, http.StatusConflict, pageView{State: "enrolled"})
		case errors.Is(err, ErrBusy):
			s.render(w, r, http.StatusTooManyRequests, pageView{State: "busy"})
		default:
			http.Redirect(w, r, "/pair?r="+url.QueryEscape(id), http.StatusSeeOther)
		}
	}
}

// render executes the page into a buffer first, so a template error is a
// clean 500, with a fresh style nonce under a strict CSP.
func (s *Service) render(w http.ResponseWriter, r *http.Request, status int, v pageView) {
	var nb [16]byte
	_, _ = rand.Read(nb[:])
	v.Nonce = base64.RawURLEncoding.EncodeToString(nb[:])
	v.T = textsFor(r)
	v.Previous = s.Previous()
	var buf bytes.Buffer
	if err := pageTmpl.Execute(&buf, v); err != nil {
		s.opts.Log.Warn("the pairing page could not be rendered", "err", err)
		http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'nonce-"+v.Nonce+"'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}
