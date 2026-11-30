package notify

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestRenderWebhookBodyDefaultIsTheEventJSON(t *testing.T) {
	ev := sampleEvent()
	body, err := renderWebhookBody("", ev)
	if err != nil {
		t.Fatal(err)
	}
	var back Event
	if err := json.Unmarshal(body, &back); err != nil || back.Run.HostsFailed != 1 || back.Schedule.Name != "Nightly OS patching" {
		t.Fatalf("default body = %s (%v)", body, err)
	}
}

func TestRenderWebhookBodyDefaultBoundedBySize(t *testing.T) {
	ev := sampleEvent()
	ev.Org.Name = strings.Repeat("x", maxBodyBytes+1)
	if _, err := renderWebhookBody("", ev); !errors.Is(err, errBodyTooLarge) {
		t.Fatalf("oversized default body = %v, want errBodyTooLarge", err)
	}
}

// TestRenderPlaceholderDefaultEscapesThroughJSON: the plain "{{ path }}"
// form renders the field's content already JSON-escaped, so it drops
// straight into a template-authored string literal.
func TestRenderPlaceholderDefaultEscapesThroughJSON(t *testing.T) {
	ev := sampleEvent()
	ev.Schedule.Name = `quote " and newline` + "\n"
	body, err := renderWebhookBody(`{"text": "Run for {{ schedule.name }}", "failed": {{ run.hosts_failed | json }}}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("body %s is not valid JSON (%v)", body, err)
	}
	if doc["text"] != "Run for "+ev.Schedule.Name || doc["failed"] != float64(1) {
		t.Fatalf("doc = %+v", doc)
	}
}

// TestRenderPlaceholderJSONSuffixEmitsACompleteValue: "| json" renders a
// quoted string, a bare number, or null — never something that needs the
// author to add quotes.
func TestRenderPlaceholderJSONSuffixEmitsACompleteValue(t *testing.T) {
	ev := sampleEvent()
	body, err := renderWebhookBody(`{"id": {{ schedule.id | json }}, "count": {{ run.hosts_failed | json }}}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil || doc["id"] != ev.Schedule.ID.String() || doc["count"] != float64(1) {
		t.Fatalf("doc = %+v (%v)", doc, err)
	}
}

// TestRenderPlaceholderMissingFieldNeverFails: a path whose section is nil
// for this event kind renders as an empty string (default) or null
// ("| json"), never an error — this is what makes save-time validation
// against every event kind meaningful (Important 1 of the review).
func TestRenderPlaceholderMissingFieldNeverFails(t *testing.T) {
	ev := sampleEventForKind(EventScheduleSkipped) // Run is nil for this kind
	body, err := renderWebhookBody(`{"result": {{ run.result | json }}, "text": "{{ run.result }}"}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil || doc["result"] != nil || doc["text"] != "" {
		t.Fatalf("doc = %+v (%v)", doc, err)
	}
}

// TestRunURLEmptyWithoutRun is the re-review's Minor: "run.url" aliases
// the event's top-level URL, but that link is the run's — it must not
// leak through for an event that carries no Run section (e.g. a skipped
// or failed decision), the same rule every other run.* field already
// follows.
func TestRunURLEmptyWithoutRun(t *testing.T) {
	ev := sampleEventForKind(EventScheduleSkipped)
	if ev.Run != nil {
		t.Fatal("test setup: this kind must have no Run section")
	}
	if ev.URL == "" {
		t.Fatal("test setup: the event must still carry a top-level URL")
	}
	body, err := renderWebhookBody(`{"u": {{ run.url | json }}, "text": "{{ run.url }}"}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil || doc["u"] != nil || doc["text"] != "" {
		t.Fatalf("run.url without a Run = %+v (%v), want null/empty", doc, err)
	}
}

func TestRenderWebhookBodyPlaceholderBoundedBySize(t *testing.T) {
	ev := sampleEvent()
	ev.Org.Name = strings.Repeat("x", maxBodyBytes+1)
	if _, err := renderWebhookBody(`{{ org.name | json }}`, ev); !errors.Is(err, errBodyTooLarge) {
		t.Fatalf("oversized rendered body = %v, want errBodyTooLarge", err)
	}
}

func TestCheckBodyTemplate(t *testing.T) {
	if err := checkBodyTemplate("", false); err != nil {
		t.Fatal(err)
	}
	if err := checkBodyTemplate(`{"s": {{ schedule.name | json }}}`, true); err != nil {
		t.Fatal(err)
	}
	if err := checkBodyTemplate(strings.Repeat("x", maxTemplateLength+1), false); !errors.Is(err, ErrInvalidInput) {
		t.Fatal("an oversized template was accepted")
	}
}

func TestCheckBodyTemplateRejectsUnknownAndBadSyntax(t *testing.T) {
	cases := []string{
		`{{ schedule.title }}`, // not a real field
		`{{ }}`,                // empty
		`{{ run.result`,        // unterminated
		`{{ if run.result }}`,  // no control flow
	}
	for _, bad := range cases {
		if err := checkBodyTemplate(bad, false); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("checkBodyTemplate(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}
}

// TestCheckBodyTemplateRejectsMethodLikeSyntax: the placeholder grammar
// has no method calls, arguments or field chains beyond the allowlist, so
// nothing resembling Go template method syntax parses (Important 2 of the
// review — the engine no longer executes methods at all).
func TestCheckBodyTemplateRejectsMethodLikeSyntax(t *testing.T) {
	cases := []string{
		`{{ run.result() }}`,
		`{{ .Schedule.ID.Scan "ZZZZ" }}`,
		`{{ run.result | json | json }}`,
		`{{ range run }}{{ end }}`,
		`{{ schedule.name.Scan }}`,
	}
	for _, bad := range cases {
		if err := checkBodyTemplate(bad, false); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("checkBodyTemplate(%q) = %v, want ErrInvalidInput", bad, err)
		}
	}
}

// TestCheckBodyTemplateAcceptsFieldsAbsentForSomeKinds is the direct fix
// for Important 1: a template using a field that only run.finished events
// carry must still validate, because the engine renders it empty/null for
// every other kind rather than failing.
func TestCheckBodyTemplateAcceptsFieldsAbsentForSomeKinds(t *testing.T) {
	if err := checkBodyTemplate(`{"result": {{ run.result | json }}, "outcome": {{ decision.outcome | json }}}`, true); err != nil {
		t.Fatalf("a field absent for some event kinds must still validate: %v", err)
	}
}

// TestCheckBodyTemplateValidatesJSONWhenContentTypeSaysSo covers the
// "Content-Type: json" save-time check: malformed JSON is only rejected
// when the channel declares a JSON body.
func TestCheckBodyTemplateValidatesJSONWhenContentTypeSaysSo(t *testing.T) {
	bad := `{"name": {{ schedule.name }}}` // unquoted: schedule.name has a space
	if err := checkBodyTemplate(bad, false); err != nil {
		t.Fatalf("a non-JSON channel must not enforce JSON validity: %v", err)
	}
	if err := checkBodyTemplate(bad, true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("checkBodyTemplate(%q, true) = %v, want ErrInvalidInput", bad, err)
	}
}

// TestCheckBodyTemplateValidatesHostileContent is the cheap guard from
// review Minor 1: even though default rendering always JSON-escapes, save
// time also renders against names carrying quotes, backslashes and
// newlines to catch a future escaping regression before it ships.
func TestCheckBodyTemplateValidatesHostileContent(t *testing.T) {
	if err := checkBodyTemplate(`{"name": "{{ schedule.name }}"}`, true); err != nil {
		t.Fatalf("hostile-content JSON validation should still pass a correctly escaped template: %v", err)
	}
}

// TestCheckBodyTemplateTruncatesInvalidPlaceholderInErrorMessage is the
// re-review's regression for a save-time 422 whose body an operator's own
// mistyped placeholder could blow up: the error used to echo the whole
// inner text between "{{" and "}}" verbatim, so a template with one huge
// malformed placeholder produced an error message of the same size.
func TestCheckBodyTemplateTruncatesInvalidPlaceholderInErrorMessage(t *testing.T) {
	huge := strings.Repeat("x ", 8000) // ~16000 bytes, not a valid path
	err := checkBodyTemplate("{{"+huge+"}}", false)
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("checkBodyTemplate = %v, want ErrInvalidInput", err)
	}
	if n := len(err.Error()); n > 200 {
		t.Fatalf("error message is %d bytes long, want the placeholder text truncated: %s", n, err.Error()[:120])
	}
}

// TestCheckBodyTemplateRejectsPathologicalInputs regression-tests the
// malformed-template shapes the re-review's probe exercised directly
// against parseBodyTemplate/checkBodyTemplate (nested "{{", a template of
// nothing but open braces, and a large run of unterminated placeholders):
// every one of them must be a clean, fast save-time rejection, never a
// hang or a panic.
func TestCheckBodyTemplateRejectsPathologicalInputs(t *testing.T) {
	cases := map[string]string{
		"nested braces":       "{{ {{ run.result }} }}",
		"triple braces":       "{{{ run.result }}}",
		"only open braces":    strings.Repeat("{", 16<<10),
		"many unclosed pairs": strings.Repeat("{{", 4096),
	}
	for name, bad := range cases {
		if err := checkBodyTemplate(bad, false); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: checkBodyTemplate = %v, want ErrInvalidInput", name, err)
		}
	}
}

// TestRenderPlaceholderEscapesHostileValuesToValidJSON regression-tests
// the re-review's escaping probe directly: control characters, a
// script-injection-shaped string, quotes and backslashes all come out as
// valid, round-tripping JSON in both the default and "| json" forms.
func TestRenderPlaceholderEscapesHostileValuesToValidJSON(t *testing.T) {
	ev := sampleEvent()
	ev.Schedule.Name = "</script><!-- \x01\x1f \r\n\t \"quoted\" back\\slash ☃"
	body, err := renderWebhookBody(`{"text": "{{ schedule.name }}", "j": {{ schedule.name | json }}}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !json.Valid(body) {
		t.Fatalf("not valid JSON: %s", body)
	}
	var doc map[string]any
	if err := json.Unmarshal(body, &doc); err != nil || doc["text"] != ev.Schedule.Name || doc["j"] != ev.Schedule.Name {
		t.Fatalf("doc = %+v (%v)", doc, err)
	}
}

// TestDigestTruncationNoteInBothBodies is backlog 2.84's renderer half:
// when the summary is truncated (schedules.Service capped its list), the
// e-mail body and a rendered webhook body must both say how many
// schedules were left out, so a large organization's digest still
// communicates ("+N schedules without activity") instead of silently
// under-reporting. An untruncated summary must not grow the note.
func TestDigestTruncationNoteInBothBodies(t *testing.T) {
	ev := sampleEvent()
	ev.Kind = EventDigest
	ev.Digest.Truncated, ev.Digest.ScheduleCountTotal = true, 900

	_, body := renderEmail(ev)
	if !strings.Contains(body, "+899 schedules without activity") {
		t.Fatalf("truncated e-mail does not name the omitted schedules:\n%s", body)
	}
	webBody, err := renderWebhookBody(`{"digest": "{{ digest.schedules_note | json }}"}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(webBody), "+899 schedules without activity") {
		t.Fatalf("truncated webhook body does not name the omitted schedules: %s", webBody)
	}

	// Without the cap nothing changes: no note in either body.
	ev.Digest.Truncated, ev.Digest.ScheduleCountTotal = false, 0
	_, body = renderEmail(ev)
	if strings.Contains(body, "schedules without activity") {
		t.Fatalf("untruncated e-mail grew a truncation note:\n%s", body)
	}
	webBody, err = renderWebhookBody(`{"digest": "{{ digest.schedules_note | json }}"}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(webBody), "schedules without activity") {
		t.Fatalf("untruncated webhook body grew a truncation note: %s", webBody)
	}
}

// TestDigestTruncatedWebhookBodyStaysUnderMax is backlog 2.84's bound: a
// 1000-schedule organization (each entry ~110 bytes of JSON, names of the
// max length validation allows) must render a default webhook body under
// maxBodyBytes — today exactly that org is the bug, its digest marked
// permanent on every delivery. The e-mail body must stay sane too and
// carry the truncation note.
func TestDigestTruncatedWebhookBodyStaysUnderMax(t *testing.T) {
	const total = 1000
	ev := sampleEvent()
	ev.Kind = EventDigest
	ev.Digest.Timezone = "UTC"
	ev.Digest.Schedules = make([]DigestSchedule, MaxDigestSchedules)
	for i := range ev.Digest.Schedules {
		ev.Digest.Schedules[i] = DigestSchedule{
			ID:   uuid.Must(uuid.NewV7()),
			Name: fmt.Sprintf("schedule-%04d-%s", i, strings.Repeat("n", 80)),
			Runs: i % 7, Failures: i % 3, Skipped: i % 5,
		}
	}
	ev.Digest.Truncated, ev.Digest.ScheduleCountTotal = true, total

	body, err := renderWebhookBody("", ev)
	if err != nil {
		t.Fatalf("a capped digest must always render: %v", err)
	}
	if len(body) >= maxBodyBytes {
		t.Fatalf("capped default body is %d bytes, want under %d", len(body), maxBodyBytes)
	}
	if !strings.Contains(string(body), `"truncated":true`) || !strings.Contains(string(body), `"schedule_count_total":1000`) {
		t.Fatalf("capped body does not carry the truncation fields: %.200s", body)
	}
	subject, mailBody := renderEmail(ev)
	if subject == "" {
		t.Fatal("no subject")
	}
	if !strings.Contains(mailBody, fmt.Sprintf("+%d schedules without activity", total-MaxDigestSchedules)) {
		t.Fatalf("capped e-mail does not name the omitted schedules:\n%.400s", mailBody)
	}
}

func TestRenderEmail(t *testing.T) {
	ev := sampleEvent()
	subject, body := renderEmail(ev)
	if subject != "[Pulsix] Nightly OS patching: failed" || !strings.Contains(body, "Hosts:     12 (ok 11, changed 9, failed 1)") || !strings.Contains(body, ev.URL) {
		t.Fatalf("run email = %q\n%s", subject, body)
	}
	ev.Run.Result = "succeeded"
	if subject, _ = renderEmail(ev); subject != "[Pulsix] Nightly OS patching: succeeded with changes" {
		t.Fatalf("succeeded with changes = %q", subject)
	}
	ev.Kind = EventScheduleSkipped
	if subject, body = renderEmail(ev); subject != "[Pulsix] Nightly OS patching: skipped" || !strings.Contains(body, "skipped_maintenance") {
		t.Fatalf("skipped email = %q\n%s", subject, body)
	}
	ev.Kind = EventScheduleFailed
	if subject, _ = renderEmail(ev); subject != "[Pulsix] Nightly OS patching: could not start" {
		t.Fatalf("failed decision email = %q", subject)
	}
	ev.Kind = EventDigest
	if subject, body = renderEmail(ev); subject != "[Pulsix] Weekly schedule digest for Example" || !strings.Contains(body, "Nightly OS patching: 2 run(s), 1 failure(s), 1 skipped or missed") || !strings.Contains(body, "Slowest runs:") {
		t.Fatalf("digest email = %q\n%s", subject, body)
	}
	ev.Digest.Schedules, ev.Digest.Slowest = nil, nil
	if _, body = renderEmail(ev); !strings.Contains(body, "No schedules.") {
		t.Fatalf("empty digest = %s", body)
	}
	ev.Kind = EventTest
	if subject, _ = renderEmail(ev); subject != "[Pulsix] Test notification from Example" {
		t.Fatalf("test email = %q", subject)
	}
}

// TestDigestPeriodLabelMatchesOrgZone is fix round 1, Important #1:
// digestPeriod must put *both* ends of the week in the organization's own
// zone, not just from — otherwise the renderer's bare Time.Format prints
// to's UTC date, and the "Scheduled runs from … to … (zone)" line either
// undercounts or overcounts the week by a day for an organization whose
// local date differs from the UTC date at the due instant. Two zones on
// opposite sides of UTC, both far enough from it to disagree with UTC on
// the date at the occurrence:
//   - Pacific/Auckland (UTC+12 in July, NZ winter/NZST): a Monday 08:00
//     due time is still Sunday in UTC, so a to still carrying occurrence's
//     UTC Location would render one day short of the true local date —
//     a six-day week.
//   - America/Los_Angeles (UTC-7 in July, PDT): a 20:00 due time has
//     already rolled into the next UTC day, so a to still in UTC would
//     render one day past the true local date — an eight-day week.
func TestDigestPeriodLabelMatchesOrgZone(t *testing.T) {
	for _, tc := range []struct {
		zone     string
		local    time.Time // the occurrence, expressed in zone
		wantFrom string    // "2 Jan" of the local from date
		wantTo   string    // "2 Jan 2006" of the local to date
	}{
		{
			zone:     "Pacific/Auckland",
			local:    time.Date(2026, 7, 6, 8, 0, 0, 0, mustLoadLocation(t, "Pacific/Auckland")), // Mon 6 Jul, NZST
			wantFrom: "29 Jun", wantTo: "6 Jul 2026",
		},
		{
			zone:     "America/Los_Angeles",
			local:    time.Date(2026, 7, 6, 20, 0, 0, 0, mustLoadLocation(t, "America/Los_Angeles")), // Mon 6 Jul, PDT
			wantFrom: "29 Jun", wantTo: "6 Jul 2026",
		},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			from, to, err := digestPeriod(tc.local.UTC(), tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			// The DigestSummary values: both ends must report the local
			// calendar date the organization actually sees, which a
			// UTC-located to would get wrong for exactly these zones.
			if got := to.Format("2 Jan 2006"); got != tc.wantTo {
				t.Fatalf("to = %s, want %s (org-local date)", got, tc.wantTo)
			}
			if got := from.Format("2 Jan"); got != tc.wantFrom {
				t.Fatalf("from = %s, want %s (org-local date)", got, tc.wantFrom)
			}
			if to.Sub(from) != 7*24*time.Hour {
				t.Fatalf("to - from = %s, want exactly 7*24h for a week with no DST change in it", to.Sub(from))
			}

			// The rendered label: the e-mail body must read a true
			// seven-day span in the org's own dates, not the UTC ones.
			ev := sampleEvent()
			ev.Kind, ev.Digest.From, ev.Digest.To, ev.Digest.Timezone = EventDigest, from, to, tc.zone
			_, body := renderEmail(ev)
			wantLine := fmt.Sprintf("Scheduled runs from %s to %s (%s)", tc.wantFrom, tc.wantTo, tc.zone)
			if !strings.Contains(body, wantLine) {
				t.Fatalf("body does not contain %q:\n%s", wantLine, body)
			}
		})
	}
}

func mustLoadLocation(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func TestEventCategories(t *testing.T) {
	if got := runCategories("failed", 3); len(got) != 2 || got[0] != CategoryFailure || got[1] != CategoryChange {
		t.Fatalf("failed with changes = %v", got)
	}
	if got := runCategories("cancelled", 0); len(got) != 1 || got[0] != CategoryFailure {
		t.Fatalf("cancelled = %v", got)
	}
	if got := runCategories("succeeded", 0); len(got) != 1 || got[0] != CategorySuccess {
		t.Fatalf("succeeded = %v", got)
	}
	for outcome, want := range map[string]EventKind{"skipped_overlap": EventScheduleSkipped, "skipped_maintenance": EventScheduleSkipped, "missed": EventScheduleSkipped, "failed": EventScheduleFailed} {
		if _, kind, ok := decisionCategory(outcome); !ok || kind != want {
			t.Errorf("decisionCategory(%s) = %s, %v", outcome, kind, ok)
		}
	}
	if _, _, ok := decisionCategory("triggered"); ok {
		t.Fatal("a triggered decision is reported when its run finishes, not now")
	}
	if c, ok := ParseCategory("change"); !ok || c != CategoryChange {
		t.Fatal("ParseCategory(change)")
	}
	if _, ok := ParseCategory("always"); ok {
		t.Fatal("ParseCategory accepted an unknown category")
	}
}

// TestDigestSlowestRunsUseTheOrgZone is the final review's Important #4.
// The "slowest runs" list printed r.StartedAt.UTC() under a header that
// labels the period with the organization's own timezone, so the two could
// disagree on the date: the review's case is Pacific/Auckland, where a run
// started Mon 21 Sep 08:30 NZST was listed as "Sun 20 Sep 20:30 UTC" — a
// date *before* the stated period start. This is the same bug class the
// branch already fixed for the period's own bounds; the sibling was
// missed.
//
// The event goes through the JSON round trip the delivery payload really
// takes, so the zone has to come from Digest.Timezone: a decoded
// time.Time carries a fixed offset, never the named zone.
func TestDigestSlowestRunsUseTheOrgZone(t *testing.T) {
	const zone = "Pacific/Auckland"
	loc := mustLoadLocation(t, zone)
	from, to, err := digestPeriod(time.Date(2026, 9, 28, 8, 0, 0, 0, loc).UTC(), zone)
	if err != nil {
		t.Fatal(err)
	}
	started := time.Date(2026, 9, 21, 8, 30, 0, 0, loc)
	ev := sampleEvent()
	ev.Kind = EventDigest
	ev.Digest.From, ev.Digest.To, ev.Digest.Timezone = from, to, zone
	ev.Digest.Slowest = []DigestRun{{Schedule: "Nightly OS patching", StartedAt: started.UTC(), DurationSeconds: 90}}

	raw, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	var decoded Event
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	_, body := renderEmail(decoded)

	const want = "Mon 21 Sep 08:30 NZST"
	if !strings.Contains(body, want) {
		t.Fatalf("body does not contain %q:\n%s", want, body)
	}
	if strings.Contains(body, "Sun 20 Sep") {
		t.Fatalf("a slowest run is dated before the period the header states:\n%s", body)
	}
	// The period label itself stays org-local, as fix round 1 made it.
	if !strings.Contains(body, "Scheduled runs from 21 Sep to 28 Sep 2026 ("+zone+")") {
		t.Fatalf("period label changed:\n%s", body)
	}
}

// TestRenderEmailAlertBatch: an alert batch names the count in its subject
// and lists every item as host, check, metric, severity and what happened —
// and nothing beyond the batch's own fields (the package's own promise:
// never log output, variables or secrets).
func TestRenderEmailAlertBatch(t *testing.T) {
	ev := Event{
		Kind: EventAlertBatch,
		At:   time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC),
		Org:  OrgRef{Name: "Acme"},
		Alerts: &AlertBatch{
			Count: 2,
			Items: []AlertItem{
				{HostName: "db-1", CheckKey: "disk", Metric: "used_pct", Severity: "crit", Event: "opened"},
				{HostName: "db-2", CheckKey: "disk", Metric: "used_pct", Severity: "warn", Event: "opened"},
			},
		},
	}
	subject, body := renderEmail(ev)
	if !strings.Contains(subject, "2") {
		t.Errorf("subject = %q, want it to carry the count", subject)
	}
	for _, want := range []string{"db-1", "db-2", "crit", "warn"} {
		if !strings.Contains(body, want) {
			t.Errorf("body missing %q:\n%s", want, body)
		}
	}
	// Never log output, variables or secrets — the package's own promise.
	if strings.Contains(body, "password") {
		t.Error("body must not carry anything beyond the batch's own fields")
	}
}

// TestAlertItemsTextKeepsOneLinePerAlert is backlog 7.13: whatever an
// item's fields hold — including a row stored before the ingest contract
// refused control characters — each alert stays exactly one line, so a
// host cannot forge alert rows or phishing lines in a mail or a webhook's
// alerts.items text.
func TestAlertItemsTextKeepsOneLinePerAlert(t *testing.T) {
	items := []AlertItem{
		{HostName: "web-7", CheckKey: "disk", Item: "/var\ncrit     db-prod-1            opened   disk/ x\r\n\nACTION REQUIRED @everyone", Metric: "disk.used_pct", Severity: "warn", Event: "opened"},
		{HostName: "db\u2028-2", CheckKey: "disk\t", Item: "/srv\x1b[31m", Metric: "disk.used_pct\u2029", Severity: "crit", Event: "opened"},
	}
	got := alertItemsText(items)
	if n := strings.Count(got, "\n"); n != len(items)-1 {
		t.Fatalf("%d alerts rendered with %d line breaks, want %d:\n%s", len(items), n, len(items)-1, got)
	}
	for _, bad := range []string{"\r", "\x1b", "\t", "\u2028", "\u2029"} {
		if strings.Contains(got, bad) {
			t.Fatalf("rendered text still holds %q:\n%s", bad, got)
		}
	}
}

// TestRenderEmailAlertBatchSaysWhatItLeftOut: the batch's item list is
// capped by the follower (alertroutes.MaxBatchItems), and Count is the
// number before that cut precisely so a reader can tell a complete list
// from a capped one. A message that printed only the items would be
// silently wrong exactly when it matters most — decision 5's own
// motivating example is "fifty hosts filling their disks", which is
// where the cap sits.
func TestRenderEmailAlertBatchSaysWhatItLeftOut(t *testing.T) {
	items := make([]AlertItem, 50)
	for i := range items {
		items[i] = AlertItem{HostName: fmt.Sprintf("web-%02d", i), CheckKey: "disk", Severity: "crit", Event: "opened"}
	}
	_, body := renderEmail(Event{
		Kind: EventAlertBatch, At: time.Now(), Org: OrgRef{Name: "Acme"},
		Alerts: &AlertBatch{Count: 73, Items: items},
	})
	if !strings.Contains(body, "23 more") {
		t.Errorf("body does not say the list was cut:\n%s", body)
	}

	// An uncapped batch says nothing of the sort.
	_, full := renderEmail(Event{
		Kind: EventAlertBatch, At: time.Now(), Org: OrgRef{Name: "Acme"},
		Alerts: &AlertBatch{Count: len(items), Items: items},
	})
	if strings.Contains(full, "more") {
		t.Errorf("a complete list must not claim anything was left out:\n%s", full)
	}
}

// TestAlertBatchPlaceholders: a channel with a custom body template — the
// Discord/n8n case (backlog 4.6) — that a route then names receives an
// alert.batch event. Before these fields existed every placeholder in
// such a template resolved empty, the result was still valid JSON, the
// delivery was logged as sent, and the message said nothing whatever
// about the alert. The template must be able to name the batch.
func TestAlertBatchPlaceholders(t *testing.T) {
	tmpl := `{"n": {{ alerts.count | json }}, "note": "{{ alerts.items_note }}", "text": "{{ alerts.items }}", "items": {{ alerts.items | json }}}`
	if err := checkBodyTemplate(tmpl, true); err != nil {
		t.Fatalf("checkBodyTemplate(%q) = %v, want it to validate", tmpl, err)
	}

	ev := Event{
		Kind: EventAlertBatch, At: time.Now(), Org: OrgRef{Name: "Acme"},
		Alerts: &AlertBatch{Count: 3, Items: []AlertItem{
			{HostName: "db-1", CheckKey: "disk", Metric: "used_pct", Severity: "crit", Event: "opened"},
		}},
	}
	body, err := renderWebhookBody(tmpl, ev)
	if err != nil {
		t.Fatalf("renderWebhookBody: %v", err)
	}
	if !json.Valid(body) {
		t.Fatalf("rendered body is not valid JSON: %s", body)
	}
	var got struct {
		N     int         `json:"n"`
		Note  string      `json:"note"`
		Text  string      `json:"text"`
		Items []AlertItem `json:"items"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unmarshal %s: %v", body, err)
	}
	if got.N != 3 {
		t.Errorf("alerts.count = %d, want 3", got.N)
	}
	if !strings.Contains(got.Note, "2 more") {
		t.Errorf("alerts.items_note = %q, want it to name the two alerts the list left out", got.Note)
	}
	if !strings.Contains(got.Text, "db-1") || !strings.Contains(got.Text, "crit") {
		t.Errorf("alerts.items = %q, want the alert named in plain text", got.Text)
	}
	if len(got.Items) != 1 || got.Items[0].HostName != "db-1" {
		t.Errorf("alerts.items | json = %v, want the batch's own item list", got.Items)
	}
}

// TestAlertBatchIsValidatedLikeEveryOtherKind: sampleEventKinds is what
// checkBodyTemplate iterates, so a kind missing from it is a kind no
// template is ever JSON-validated against. alert.batch was missing.
func TestAlertBatchIsValidatedLikeEveryOtherKind(t *testing.T) {
	if !slices.Contains(sampleEventKinds(), EventAlertBatch) {
		t.Fatal("sampleEventKinds() does not list EventAlertBatch")
	}
	// A template that is valid JSON for every other kind but not for an
	// alert batch must be refused — which can only happen if the batch is
	// actually rendered during validation.
	bad := `{"only_alerts": {{ alerts.count }}}`
	if err := checkBodyTemplate(bad, true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("checkBodyTemplate(%q, true) = %v, want ErrInvalidInput — alerts.count renders empty for every other kind", err, bad)
	}
}

// TestDigestFromAndToAgreeWithThePeriodLabel is backlog 2.88. A custom
// webhook body can carry {{digest.from}}, {{digest.to}} and
// {{digest.period}} side by side, and the three disagreed: from and to
// went through formatTime, which forces .UTC(), while period formats
// each end in the organization's own zone. For an organization far
// enough from UTC that its local date differs at the digest's due
// instant, a consumer joining the two got dates one day apart from the
// period it was told the message covers — and no way to tell which was
// meant.
//
// The event arrives at the renderer through the delivery payload's JSON,
// which is where a time.Time's named Location is flattened to a bare
// numeric offset, so the test round-trips it the same way rather than
// handing the renderer a value the dispatcher could never produce.
func TestDigestFromAndToAgreeWithThePeriodLabel(t *testing.T) {
	for _, zone := range []string{"Pacific/Auckland", "America/Los_Angeles"} {
		t.Run(zone, func(t *testing.T) {
			// A Monday 08:00 local occurrence in Auckland is still Sunday
			// in UTC; a Monday 20:00 local one in Los Angeles has already
			// rolled into Tuesday there. Either way the UTC date differs
			// from the organization's.
			hour := 8
			if zone == "America/Los_Angeles" {
				hour = 20
			}
			local := time.Date(2026, 7, 6, hour, 0, 0, 0, mustLoadLocation(t, zone))
			from, to, err := digestPeriod(local.UTC(), zone)
			if err != nil {
				t.Fatal(err)
			}
			ev := sampleEvent()
			ev.Kind, ev.Digest.From, ev.Digest.To, ev.Digest.Timezone = EventDigest, from, to, zone

			raw, err := json.Marshal(ev)
			if err != nil {
				t.Fatal(err)
			}
			var decoded Event
			if err := json.Unmarshal(raw, &decoded); err != nil {
				t.Fatal(err)
			}

			body, err := renderWebhookBody(`{"from":"{{digest.from}}","to":"{{digest.to}}","period":"{{digest.period}}"}`, decoded)
			if err != nil {
				t.Fatal(err)
			}
			var got struct{ From, To, Period string }
			if err := json.Unmarshal(body, &got); err != nil {
				t.Fatalf("%v: %s", err, body)
			}

			// The period label is the contract the other two must meet:
			// whatever calendar dates it names, from and to must carry
			// the same ones.
			wantFrom, wantTo := from.Format("2 Jan"), to.Format("2 Jan 2006")
			if got.Period != wantFrom+" – "+wantTo {
				t.Fatalf("period = %q, want %q", got.Period, wantFrom+" – "+wantTo)
			}
			parsedFrom, err := time.Parse(time.RFC3339, got.From)
			if err != nil {
				t.Fatalf("from = %q is not RFC 3339: %v", got.From, err)
			}
			parsedTo, err := time.Parse(time.RFC3339, got.To)
			if err != nil {
				t.Fatalf("to = %q is not RFC 3339: %v", got.To, err)
			}
			if d := parsedFrom.Format("2 Jan"); d != wantFrom {
				t.Fatalf("digest.from = %q dates to %s, but digest.period says the week starts %s", got.From, d, wantFrom)
			}
			if d := parsedTo.Format("2 Jan 2006"); d != wantTo {
				t.Fatalf("digest.to = %q dates to %s, but digest.period says the week ends %s", got.To, d, wantTo)
			}
			// The instant itself must be untouched — only how it is
			// written down changes.
			if !parsedFrom.Equal(from) || !parsedTo.Equal(to) {
				t.Fatalf("the instants moved: from %s/%s, to %s/%s", parsedFrom, from, parsedTo, to)
			}
		})
	}
}

// TestTheBodySaysWhenHostsWereExcludedForMaintenance is backlog 2.81's
// remainder. A schedule with the exclude_hosts guard drops the hosts in
// a window before any job exists, so Hosts counts only what remained
// and the message read "9 hosts (ok 9, changed 0, failed 0)" — a run
// that silently covered a quarter less of the fleet than the schedule
// says it does.
func TestTheBodySaysWhenHostsWereExcludedForMaintenance(t *testing.T) {
	ev := sampleEvent()
	ev.Kind = EventRunFinished
	ev.Run.Hosts, ev.Run.HostsOK, ev.Run.HostsChanged, ev.Run.HostsFailed = 9, 9, 0, 0
	ev.Run.HostsExcluded = 3

	_, body := renderEmail(ev)
	if !strings.Contains(body, "9 (ok 9, changed 0, failed 0) — 3 excluded for maintenance") {
		t.Fatalf("body does not report the excluded hosts:\n%s", body)
	}

	// Outside the parentheses on purpose: the number in front of them
	// is what the run targeted, and the excluded hosts are not in it.
	if strings.Contains(body, "failed 0, 3 excluded") {
		t.Fatal("the excluded count must not read as part of the run's own totals")
	}

	// An ordinary run says nothing — a count that is always zero is
	// noise, and a reader who does see it is being told something.
	ev.Run.HostsExcluded = 0
	if _, quiet := renderEmail(ev); strings.Contains(quiet, "excluded for maintenance") {
		t.Fatalf("a run with no exclusion mentions one:\n%s", quiet)
	}

	// And the webhook placeholder carries it for a custom body.
	ev.Run.HostsExcluded = 3
	out, err := renderWebhookBody(`{"excluded":{{ run.hosts_excluded }}}`, ev)
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"excluded":3}` {
		t.Fatalf("webhook body = %s", out)
	}
}

func TestRenderFollowUpOfLine(t *testing.T) {
	ev := sampleEvent()
	ev.FollowUpOf = nil
	if _, body := renderEmail(ev); strings.Contains(body, "Follow-up of") {
		t.Fatalf("a plain run mentions a parent: %s", body)
	}
	ev.FollowUpOf = &NamedRef{ID: ev.Template.ID, Name: "backup-all"}
	for _, kind := range []EventKind{EventRunFinished, EventScheduleSkipped, EventScheduleFailed} {
		ev.Kind = kind
		if _, body := renderEmail(ev); !strings.Contains(body, "Follow-up of backup-all\n") {
			t.Fatalf("%s email lacks the follow-up line:\n%s", kind, body)
		}
	}
	body, err := renderWebhookBody("{{ follow_up_of.name }}|{{ follow_up_of.id }}", ev)
	if err != nil || string(body) != "backup-all|"+ev.Template.ID.String() {
		t.Fatalf("placeholders = %q, %v", body, err)
	}
	js, err := renderWebhookBody("", ev)
	if err != nil || !strings.Contains(string(js), `"follow_up_of":{"id":`) {
		t.Fatalf("webhook json = %s, %v", js, err)
	}
	ev.FollowUpOf = nil
	if js, _ = renderWebhookBody("", ev); strings.Contains(string(js), "follow_up_of") {
		t.Fatalf("follow_up_of is not omitted: %s", js)
	}
}

// TestRenderRunOfATriggerAndAManualRun (backlog 2.72): the e-mail is
// titled by the trigger, else the template; the trigger has its own line,
// section and placeholders, and run.trigger says how the run started.
func TestRenderRunOfATriggerAndAManualRun(t *testing.T) {
	ev := sampleEvent()
	ev.Schedule = nil
	ev.Trigger = &NamedRef{ID: ev.Template.ID, Name: "deploy on push"}
	ev.Run.Trigger = "webhook"
	subject, body := renderEmail(ev)
	if subject != "[Pulsix] deploy on push: failed" || !strings.Contains(body, "Trigger:   deploy on push\n") || strings.Contains(body, "Schedule:") {
		t.Fatalf("trigger email = %q\n%s", subject, body)
	}
	got, err := renderWebhookBody("{{ trigger.name }}|{{ trigger.id }}|{{ run.trigger }}", ev)
	if err != nil || string(got) != "deploy on push|"+ev.Template.ID.String()+"|webhook" {
		t.Fatalf("placeholders = %q, %v", got, err)
	}
	js, err := renderWebhookBody("", ev)
	if err != nil || !strings.Contains(string(js), `"trigger":{"id":`) || !strings.Contains(string(js), `"trigger":"webhook"`) {
		t.Fatalf("webhook json = %s, %v", js, err)
	}
	ev.Trigger, ev.Run.Trigger = nil, "manual"
	if subject, _ = renderEmail(ev); subject != "[Pulsix] patch-all: failed" {
		t.Fatalf("manual subject = %q", subject)
	}
	if js, _ = renderWebhookBody("", ev); strings.Contains(string(js), `"trigger":{`) {
		t.Fatalf("an absent trigger is not omitted: %s", js)
	}
	if got, err := renderWebhookBody("[{{ trigger.name }}]", ev); err != nil || string(got) != "[]" {
		t.Fatalf("absent trigger placeholder = %q, %v", got, err)
	}
}

// TestSampleRunEventsCarryOneOrigin (fix round 1, finding 5): no real
// run.finished names both a schedule and a trigger, so neither does a
// sample. The base sample is a scheduled run; validation also renders a
// webhook run and a manual run, so a template that only breaks when a
// trigger is present is still refused at save time.
func TestSampleRunEventsCarryOneOrigin(t *testing.T) {
	base := sampleEvent()
	if base.Schedule == nil || base.Trigger != nil || base.Run.Trigger != "schedule" {
		t.Fatalf("base sample = schedule %v, trigger %v, run.trigger %q", base.Schedule, base.Trigger, base.Run.Trigger)
	}
	origins := map[string]bool{}
	for _, ev := range sampleRunOrigins() {
		if ev.Kind != EventRunFinished || (ev.Schedule != nil && ev.Trigger != nil) {
			t.Fatalf("sample %+v names two origins", ev)
		}
		want := "manual"
		if ev.Schedule != nil {
			want = "schedule"
		} else if ev.Trigger != nil {
			want = "webhook"
		}
		if ev.Run.Trigger != want {
			t.Fatalf("sample run.trigger %q, want %q", ev.Run.Trigger, want)
		}
		origins[want] = true
	}
	if len(origins) != 3 {
		t.Fatalf("origins = %v, want schedule, webhook and manual", origins)
	}
	// Valid JSON only while trigger.name renders empty: the webhook
	// sample must catch it.
	if err := checkBodyTemplate(`{"a": 1{{ trigger.name }}}`, true); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("a template broken by a trigger's name = %v, want ErrInvalidInput", err)
	}
}
