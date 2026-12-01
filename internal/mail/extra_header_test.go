package mail

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// TestExtraHeadersAreWritten: a list mail's headers (plan 5C-3 R13) go
// between the Subject and the MIME headers, one line each.
func TestExtraHeadersAreWritten(t *testing.T) {
	msg := string(buildMessage("pulsix@example.test", []string{"a@example.test"}, "Subject", "body",
		Header{Name: "List-Unsubscribe", Value: "<https://status.example.test/unsubscribe?t=abc>"},
		Header{Name: "List-Unsubscribe-Post", Value: "List-Unsubscribe=One-Click"}))
	head, _, _ := strings.Cut(msg, "\r\n\r\n")
	for _, want := range []string{
		"\r\nList-Unsubscribe: <https://status.example.test/unsubscribe?t=abc>\r\n",
		"\r\nList-Unsubscribe-Post: List-Unsubscribe=One-Click\r\n",
	} {
		if !strings.Contains(head+"\r\n", want) {
			t.Fatalf("header %q missing from:\n%s", want, head)
		}
	}
}

// TestExtraHeadersRefuseInjection: a header name outside the field-name
// characters or a value with a line break or a control character is
// refused before anything is dialled.
func TestExtraHeadersRefuseInjection(t *testing.T) {
	m := NewSMTP(func(context.Context) (SMTPSettings, error) {
		// Port 9 on a reserved address: a dial would fail differently.
		return SMTPSettings{Host: "192.0.2.1", Port: 9, From: "a@example.test"}, nil
	})
	for _, h := range []Header{
		{Name: "X-Ok", Value: "fine\r\nBcc: victim@example.test"},
		{Name: "X-Ok", Value: "tab\x00null"},
		{Name: "Bad Name", Value: "v"},
		{Name: "Bad:Name", Value: "v"},
		{Name: "", Value: "v"},
	} {
		err := m.SendWithHeaders(context.Background(), "a@example.test", "s", "b", []Header{h})
		if !errors.Is(err, errHeaderInjection) {
			t.Fatalf("%+v: err = %v, want errHeaderInjection", h, err)
		}
	}
}
