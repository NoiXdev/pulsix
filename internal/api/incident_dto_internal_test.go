package api

import (
	"reflect"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/incidents"
	"github.com/noixdev/pulsix/internal/safemd"
)

// TestIncidentDTOHidesTheAlert (plan 5B R7, R15): the alert link reaches
// only callers who can read alerts; updates come newest first with the
// public page's HTML, and only the oldest is marked first.
func TestIncidentDTOHidesTheAlert(t *testing.T) {
	alert := uuid.New()
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	inc := incidents.Incident{ID: uuid.New(), AlertID: &alert, Updates: []incidents.Update{
		{ID: uuid.New(), Status: incidents.StatusInvestigating, Body: "**a**", CreatedAt: at},
		{ID: uuid.New(), Status: incidents.StatusResolved, Body: "b", CreatedAt: at.Add(time.Minute)},
	}}
	if d := toIncidentDTO(inc, false); d.AlertID != "" {
		t.Fatalf("alert shown without checks.read: %q", d.AlertID)
	}
	d := toIncidentDTO(inc, true)
	if d.AlertID != alert.String() {
		t.Fatalf("alert hidden with checks.read")
	}
	if d.Updates[0].Body != "b" || d.Updates[0].First || !d.Updates[1].First || d.Updates[1].BodyHTML != safemd.Render("**a**") {
		t.Fatalf("updates %+v", d.Updates)
	}
}

// TestPreviewBoundIsTheUpdateBound: the preview's maxLength tag follows
// incidents.MaxBodyLen (fix round 1, finding 10).
func TestPreviewBoundIsTheUpdateBound(t *testing.T) {
	f, _ := reflect.TypeOf(IncidentPreviewBody{}).FieldByName("Body")
	if f.Tag.Get("maxLength") != strconv.Itoa(incidents.MaxBodyLen) {
		t.Fatalf("preview maxLength %q, update bound %d", f.Tag.Get("maxLength"), incidents.MaxBodyLen)
	}
}
