package webpush

import "encoding/json"

// Notification is the payload Pulsix's service worker
// (web/public/push-worker.js) shows: a title, one line, the page a click
// opens and a tag that replaces an earlier notification of the same kind.
// It carries names only, never values, reasons or output (backlog 4.44c
// R11).
type Notification struct {
	Title string `json:"title"`
	Body  string `json:"body"`
	URL   string `json:"url"`
	Tag   string `json:"tag,omitempty"`
}

// Payload is n encoded for Message.Payload. Four strings always encode
// (invalid UTF-8 is replaced, not refused), so the error is always nil.
func (n Notification) Payload() []byte {
	b, _ := json.Marshal(n)
	return b
}
