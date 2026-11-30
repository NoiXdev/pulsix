package pairing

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
