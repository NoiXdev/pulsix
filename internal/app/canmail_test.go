package app

import (
	"context"
	"errors"
	"testing"
)

type mailState struct {
	ok  bool
	err error
}

func (m mailState) Configured(context.Context) (bool, error) { return m.ok, m.err }

// TestCanMail (plan 5C-3 R8): the form shows only with mail settings that
// read.
func TestCanMail(t *testing.T) {
	ctx := context.Background()
	if !CanMail(mailState{ok: true})(ctx) || CanMail(mailState{})(ctx) || CanMail(mailState{ok: true, err: errors.New("x")})(ctx) {
		t.Fatal("CanMail misjudged")
	}
}
