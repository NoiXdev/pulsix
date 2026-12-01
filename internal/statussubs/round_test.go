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
	ahead := maintenance.Announcement{WindowID: win, Title: "DB", Text: "t", Timetable: "once|a|b", Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), LinkedAt: now.Add(-time.Minute)}
	justStarted := ahead
	justStarted.Start, justStarted.Active = now.Add(-5*time.Minute), true
	longRunning := ahead
	longRunning.Start, longRunning.Active = now.Add(-time.Hour), true
	edited := ahead
	edited.Text = "new"
	recurringAhead := maintenance.Announcement{WindowID: win, Title: "Nightly", Text: "t", Timetable: "every|0 2 * * *|1h0m0s|UTC", Recurring: true, Start: now.Add(time.Hour), End: now.Add(2 * time.Hour), LinkedAt: now.Add(-time.Minute)}
	recurringNow := recurringAhead
	recurringNow.Text, recurringNow.Start, recurringNow.Active = "new", now.Add(-time.Minute), true
	// Shown before the page could send (since is a day ago): linked
	// before it, within the 14 days ahead then (fix round 1, M2).
	shown := ahead
	shown.LinkedAt = now.Add(-48 * time.Hour)
	farThen := shown
	farThen.Start, farThen.End = now.Add(13*24*time.Hour+time.Hour), now.Add(13*24*time.Hour+2*time.Hour)
	startedBefore := justStarted
	startedBefore.LinkedAt = now.Add(-48 * time.Hour)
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
		{"shown before the page could send", shown, nil, "", true},
		{"linked before but beyond the list then", farThen, nil, WhatAnnounced, true},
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
		rec, what, write := decide(c.a, c.prev, now.Add(-24*time.Hour), now)
		if what != c.what || write != c.write {
			t.Errorf("%s: what %q write %v, want %q %v", c.name, what, write, c.what, c.write)
		}
		if c.a.Active && (rec.StartedFor == nil || !rec.StartedFor.Equal(c.a.Start)) {
			t.Errorf("%s: started_for = %v", c.name, rec.StartedFor)
		}
	}
	// A stretch that started before the page could send is no news.
	if _, what, write := decide(startedBefore, nil, now.Add(-time.Minute), now); what != "" || !write {
		t.Errorf("started before the page could send: what %q write %v", what, write)
	}
}
