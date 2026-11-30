package pairing

import (
	"context"
	"errors"
)

// DefaultHandoffSocket is empty on Windows: the hand-off there waits for
// the Windows installer (plan 5 of the rollout spec).
const DefaultHandoffSocket = ""

// HandoffServer is not available on Windows.
type HandoffServer struct{}

// ListenHandoff is not available on Windows yet.
func (s *Service) ListenHandoff(string, func(uint32) bool) (*HandoffServer, error) {
	return nil, errors.New("the pairing hand-off is not available on Windows yet")
}

// Close does nothing.
func (h *HandoffServer) Close() {}

// RequestPage is not available on Windows yet.
func RequestPage(context.Context, string, string) (string, error) {
	return "", &HandoffError{Code: CodeUnavailable}
}

// ConsoleUserOrRoot admits no one on Windows.
func ConsoleUserOrRoot(uint32) bool { return false }
