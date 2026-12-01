package statuspages

import (
	"testing"
	"time"
)

func TestDayColour(t *testing.T) {
	day := 24 * time.Hour
	for name, c := range map[string]struct {
		d    DaySeconds
		want DayColour
	}{
		"outage over a minute":             {DaySeconds{OK: 80000, Crit: 61}, DayOutage},
		"outage of a minute is noise":      {DaySeconds{OK: 80000, Crit: 60}, DayOperational},
		"outage wins over degraded":        {DaySeconds{OK: 80000, Crit: 61, Warn: 5000}, DayOutage},
		"degraded over a minute":           {DaySeconds{OK: 80000, Warn: 61}, DayDegraded},
		"maintenance and ok":               {DaySeconds{OK: 80000, Maintenance: 3600}, DayMaintenance},
		"maintenance only, short day":      {DaySeconds{Maintenance: 600}, DayMaintenance},
		"maintenance with no data":         {DaySeconds{OK: 80000, Maintenance: 3600, NoData: 10}, DayOperational},
		"maintenance with a blip":          {DaySeconds{OK: 80000, Maintenance: 3600, Crit: 30}, DayMaintenance},
		"observed over half":               {DaySeconds{OK: 43201}, DayOperational},
		"observed exactly half":            {DaySeconds{OK: 43200}, DayNoData},
		"no data counts as unobserved":     {DaySeconds{OK: 40000, NoData: 46400}, DayNoData},
		"nothing at all":                   {DaySeconds{}, DayNoData},
		"degraded time counts as observed": {DaySeconds{OK: 43100, Warn: 60, Crit: 60}, DayOperational},
	} {
		if got := dayColour(c.d, day); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestUptime(t *testing.T) {
	if _, known := uptime(nil); known {
		t.Fatal("nothing observed reads as known")
	}
	if _, known := uptime(map[string]DaySeconds{"a": {Maintenance: 100, NoData: 100}}); known {
		t.Fatal("maintenance and no data alone read as known")
	}
	for _, c := range []struct {
		rows map[string]DaySeconds
		want float64
	}{
		{map[string]DaySeconds{"a": {OK: 100}}, 100},
		{map[string]DaySeconds{"a": {OK: 75, Warn: 20, Crit: 5, Maintenance: 1000, NoData: 1000}}, 95},
		// 1 s of outage in 90 days still reads below 100.
		{map[string]DaySeconds{"a": {OK: 90*86400 - 1, Crit: 1}}, 99.99},
		{map[string]DaySeconds{"a": {OK: 1, Crit: 2}}, 33.33},
		{map[string]DaySeconds{"a": {OK: 2, Crit: 1}}, 66.66},
		{map[string]DaySeconds{"a": {Crit: 5}}, 0},
	} {
		got, known := uptime(c.rows)
		if !known || got != c.want {
			t.Errorf("uptime(%v) = %v %v, want %v", c.rows, got, known, c.want)
		}
	}
}

func TestBuildDays(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 12, 1, 6, 0, 0, 0, loc)
	rows := map[string]DaySeconds{
		"2026-11-30": {OK: 86000, Crit: 400},
		"2026-12-01": {OK: 10801}, // over half of the 6 h passed today
		"2026-09-03": {OK: 86400}, // the first day shown
		"2026-09-02": {Crit: 86400},
	}
	days := buildDays(rows, now, loc, time.Time{})
	if len(days) != HistoryDays {
		t.Fatalf("%d days", len(days))
	}
	first, last := days[0], days[HistoryDays-1]
	if dayKey(first.Date) != "2026-09-03" || first.Colour != DayOperational {
		t.Fatalf("first day = %+v", first)
	}
	if dayKey(last.Date) != "2026-12-01" || last.Colour != DayOperational {
		t.Fatalf("today = %+v", last)
	}
	if y := days[HistoryDays-2]; y.Colour != DayOutage || y.OutageMinutes != 7 || y.DegradedMinutes != 0 {
		t.Fatalf("yesterday = %+v", y)
	}
	if days[50].Colour != DayNoData {
		t.Fatalf("a day without a row = %+v", days[50])
	}
}

// TestDaysAcrossDST: in a zone with daylight saving, every bar starts at
// local midnight, and the 23 h and 25 h days judge "half" by their own
// length.
func TestDaysAcrossDST(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 11, 2, 12, 0, 0, 0, berlin)
	rows := map[string]DaySeconds{
		"2026-10-25": {OK: 44000}, // a 25 h day: half is 45000 s, so not enough
		"2026-10-24": {OK: 45000},
	}
	days := buildDays(rows, now, berlin, time.Time{})
	for _, d := range days {
		if h, m, _ := d.Date.Clock(); h != 0 || m != 0 {
			t.Fatalf("day %s starts at %02d:%02d", d.Date, h, m)
		}
	}
	byKey := map[string]Day{}
	for _, d := range days {
		byKey[dayKey(d.Date)] = d
	}
	if got := byKey["2026-10-25"].Colour; got != DayNoData {
		t.Fatalf("44000 s of a 25 h day = %q, want no data", got)
	}
	if got := byKey["2026-10-24"].Colour; got != DayOperational {
		t.Fatalf("45000 s of a 24 h day = %q", got)
	}
}

// TestBuildDaysCreationDay (fix round 1, finding 3): the day a component
// was added is judged by the part after its creation, so a component
// added in the afternoon and healthy since gets a green first bar.
func TestBuildDaysCreationDay(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	created := time.Date(2026, 11, 29, 14, 0, 0, 0, time.UTC) // 10 h left that day
	rows := map[string]DaySeconds{
		"2026-11-29": {OK: 18001}, // just over half of the 10 h
		"2026-11-30": {OK: 18001}, // a whole day: far under half
	}
	days := buildDays(rows, now, time.UTC, created)
	if got := days[HistoryDays-3]; dayKey(got.Date) != "2026-11-29" || got.Colour != DayOperational {
		t.Fatalf("creation day = %+v", got)
	}
	if got := days[HistoryDays-2].Colour; got != DayNoData {
		t.Fatalf("the next whole day = %q", got)
	}
	// Created today: the part between creation and now.
	days = buildDays(map[string]DaySeconds{"2026-12-01": {OK: 1801}}, now, time.UTC, now.Add(-time.Hour))
	if got := days[HistoryDays-1].Colour; got != DayOperational {
		t.Fatalf("created an hour ago, half an hour observed = %q", got)
	}
}
