package alerts_test

import (
	"encoding/base64"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
)

// TestAlertCursorRefusesMalformedCursors: a cursor that is not the format
// EncodeCursor writes is ErrInvalidCursor, whichever part is broken.
func TestAlertCursorRefusesMalformedCursors(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, cursor := range map[string]string{
		"not base64":         "!!",
		"no separator":       enc("1700000000000000000"),
		"not a number":       enc("yesterday|" + uuid.NewString()),
		"not an id":          enc("1700000000000000000|alert-7"),
		"an id with a space": enc("1700000000000000000| " + uuid.NewString()),
	} {
		if _, _, err := alerts.DecodeCursor(cursor); !errors.Is(err, alerts.ErrInvalidCursor) {
			t.Errorf("%s: DecodeCursor = %v, want ErrInvalidCursor", name, err)
		}
	}
}
