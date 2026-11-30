package pairing

import (
	"context"
	"errors"
	"net/url"
)

// The hand-off's refusal codes, which the URL-handler app turns into its
// own message (plan R3, R12).
const (
	CodeEnrolled    = "enrolled"
	CodeInvalidLink = "invalid_link"
	CodeBusy        = "busy"
	CodeForbidden   = "forbidden"
	CodeUnavailable = "unavailable"
	CodeInternal    = "internal"
)

// HandoffError is a hand-off the agent refused, or one that could not
// reach it (CodeUnavailable).
type HandoffError struct {
	Code string
}

func (e *HandoffError) Error() string { return "pairing hand-off refused: " + e.Code }

// maxHandoffLine bounds one hand-off message.
const maxHandoffLine = 4 << 10

type handoffRequest struct {
	Link string `json:"link"`
}

type handoffAnswer struct {
	URL   string `json:"url,omitempty"`
	Error string `json:"error,omitempty"`
}

// answer turns a hand-off into the page URL to open: the paste form for
// no link, the request's confirmation for one.
func (s *Service) answer(ctx context.Context, link string) handoffAnswer {
	if !s.Active() {
		return handoffAnswer{Error: CodeEnrolled}
	}
	base := s.PageURL()
	if base == "" {
		return handoffAnswer{Error: CodeUnavailable}
	}
	if link == "" {
		return handoffAnswer{URL: base + "/pair"}
	}
	id, err := s.Submit(ctx, link)
	switch {
	case errors.Is(err, ErrInvalidLink):
		return handoffAnswer{Error: CodeInvalidLink}
	case errors.Is(err, ErrEnrolled):
		return handoffAnswer{Error: CodeEnrolled}
	case errors.Is(err, ErrBusy):
		return handoffAnswer{Error: CodeBusy}
	case err != nil:
		s.opts.Log.Warn("a pairing hand-off failed", "err", err)
		return handoffAnswer{Error: CodeInternal}
	}
	return handoffAnswer{URL: base + "/pair?r=" + url.QueryEscape(id)}
}
