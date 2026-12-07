package webpush

import "testing"

// TestNotificationPayloadReplacesInvalidUTF8: a name with invalid UTF-8
// still encodes, the bad byte replaced rather than refused, which is why
// Payload has no error to return.
func TestNotificationPayloadReplacesInvalidUTF8(t *testing.T) {
	got := Notification{Title: "a\xffb"}.Payload()
	if want := `{"title":"a�b","body":"","url":""}`; string(got) != want {
		t.Fatalf("Payload = %s, want %s", got, want)
	}
}
