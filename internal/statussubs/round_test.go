package statussubs

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/maintenance"
)

// TestDecide (plan R10).
func TestDecide(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	win := uuid.MustParse("00000000-0000-4000-8000-000000000001")
	ahead := maintenance.Announcement{WindowID: win, Title: "DB", Text: "t", Timetable: "once|a|b", Start: now.Add(time.Hour), End: now.Add(2 * time.Hour)}
	justStarted := ahead
	justStarted.Start, justStarted.Active = now.Add(-5*time.Minute), true
	longRunning := ahead
	longRunning.Start, longRunning.Active = now.Add(-time.Hour), true
	edited := ahead
	edited.Text = "new"
	recurringAhead := maintenance.Announcement{WindowID: win, Title: "Nightly", Text: "t", Timetable: "every|0 2 * * *|1h0m0s|UTC", Recurring: true, Start: now.Add(time.Hour), End: now.Add(2 * time.Hour)}
	recurringNow := recurringAhead
	recurringNow.Text, recurringNow.Start, recurringNow.Active = "new", now.Add(-time.Minute), true
	runningEdited := longRunning
	runningEdited.Text = "new"
	seen := func(a maintenance.Announcement, started *time.Time) *AnnouncedRecord {
		return &AnnouncedRecord{WindowID: win, Fingerprint: fingerprint(a), StartedFor: started}
	}
	startedAt := justStarted.Start
	oldStart := now.Add(-24 * time.Hour)
	cases := []struct {
		name  string
		a     maintenance.Announcement
		prev  *AnnouncedRecord
		what  string
		write bool
	}{
		{"new ahead", ahead, nil, WhatAnnounced, true},
		{"new just started", justStarted, nil, WhatStarted, true},
		{"new long running", longRunning, nil, WhatAnnounced, true},
		{"unchanged ahead", ahead, seen(ahead, nil), "", false},
		{"edited ahead", edited, seen(ahead, nil), WhatChanged, true},
		{"started now", justStarted, seen(ahead, nil), WhatStarted, true},
		{"started and mailed", justStarted, seen(justStarted, &startedAt), "", false},
		{"seen too late", longRunning, seen(longRunning, nil), "", true},
		{"seen too late and edited", runningEdited, seen(ahead, nil), WhatChanged, true},
		{"next stretch of a recurring window", recurringNow, seen(recurringNow, &oldStart), "", true},
		{"a recurring window seen as it starts", recurringNow, nil, WhatAnnounced, true},
		{"a recurring window changed as it starts", recurringNow, seen(recurringAhead, &oldStart), WhatChanged, true},
	}
	for _, c := range cases {
		rec, what, write := decide(c.a, c.prev, now)
		if what != c.what || write != c.write {
			t.Errorf("%s: what %q write %v, want %q %v", c.name, what, write, c.what, c.write)
		}
		if c.a.Active && (rec.StartedFor == nil || !rec.StartedFor.Equal(c.a.Start)) {
			t.Errorf("%s: started_for = %v", c.name, rec.StartedFor)
		}
	}
}
