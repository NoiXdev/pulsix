package notify

import (
	"strconv"
)

// The texts of a run request's notifications (backlog 2.117), shared by
// the e-mail and the chat presets so the two cannot describe one request
// differently.

// requestKindNoun names a request kind in a sentence; an unknown kind (one
// a later release adds) reads as a plain "Request".
func requestKindNoun(kind string) string {
	switch kind {
	case "run":
		return "Run request"
	case "retry_failed":
		return "Retry request"
	case "schedule":
		return "Schedule request"
	case "trigger":
		return "Webhook trigger request"
	case "schedule_review":
		return "Schedule review"
	case "trigger_review":
		return "Trigger review"
	}
	return "Request"
}

// requestTitle is the one line a request's message leads with: what waits,
// or how it ended, and the template it concerns when it has one.
func requestTitle(ev Event) string {
	r := ev.Request
	if r == nil {
		return "Request in " + ev.Org.Name
	}
	title := requestKindNoun(r.Kind) + " " + requestOutcome(ev)
	if ev.Template != nil && ev.Template.Name != "" {
		title += ": " + ev.Template.Name
	}
	return title
}

// requestOutcome is the verb phrase of the title.
func requestOutcome(ev Event) string {
	r := ev.Request
	if ev.Kind == EventRunRequestWaiting {
		return "waits for approval"
	}
	switch r.Status {
	case "approved", "rejected":
		if r.DecidedBy != "" {
			return r.Status + " by " + r.DecidedBy
		}
		return r.Status
	case "expired":
		return "expired without a decision"
	}
	return r.Status
}

// requestLevel is a request message's chat level: an announcement wants
// someone's attention, an approval is a good end, the rest is information.
func requestLevel(ev Event) Level {
	switch {
	case ev.Kind == EventRunRequestWaiting:
		return LevelWarn
	case ev.Request != nil && ev.Request.Status == "approved":
		return LevelOK
	}
	return LevelInfo
}

// requestRequester names who asked: the assistant token, marked as one,
// or the person.
func requestRequester(r RequestSummary) string {
	if r.ViaToken {
		return r.RequestedBy + " (assistant token)"
	}
	return r.RequestedBy
}

// requestFields lists a request message's labelled values, in order; a
// follow-up names no expiry, which no longer matters once it ended.
func requestFields(ev Event) [][2]string {
	var out [][2]string
	if ev.Template != nil && ev.Template.Name != "" {
		out = append(out, [2]string{"Template", ev.Template.Name})
	}
	r := ev.Request
	if r == nil {
		return out
	}
	if r.RequestedBy != "" {
		out = append(out, [2]string{"Requested by", requestRequester(*r)})
	}
	if r.Hosts != nil {
		out = append(out, [2]string{"Hosts", strconv.Itoa(*r.Hosts)})
	}
	if ev.Kind == EventRunRequestWaiting && !r.ExpiresAt.IsZero() {
		out = append(out, [2]string{"Expires", formatTime(r.ExpiresAt)})
	}
	return out
}

// requestField resolves a request placeholder: nil (the event is not about
// a request) reports ok=false.
func requestField(r *RequestSummary, get func(RequestSummary) (any, bool)) (any, bool) {
	if r == nil {
		return nil, false
	}
	return get(*r)
}
