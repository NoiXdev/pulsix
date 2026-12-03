package templates_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/inventory/schema"
	"github.com/noixdev/pulsix/internal/playbooks"
	"github.com/noixdev/pulsix/internal/templates"
)

// TestAutomaticApplyStampsTheInjectedClock: the applied time is the
// service clock's.
func TestAutomaticApplyStampsTheInjectedClock(t *testing.T) {
	f, repo := repoFixture()
	at := time.Date(2026, 12, 3, 9, 30, 0, 0, time.UTC)
	f.svc.SetClock(func() time.Time { return at })
	tm := f.linked(t, "auto", templates.ModeAutomatic, "c1", []schema.Field{asStored(candidate("port", schema.TypeInt), true)}, nil)
	f.sources[f.playbook] = readSource(repo, "c2", candidate("port", schema.TypeInt), candidate("mode", schema.TypeString))
	if err := f.svc.ApplyRepoSources(ctx, f.org, repo); err != nil {
		t.Fatal(err)
	}
	if got := f.store.byID[tm.ID]; got.VarsAppliedAt == nil || !got.VarsAppliedAt.Equal(at) || got.VarsSourceRev != "c2" {
		t.Fatalf("applied at %v rev %q; want %v and c2", got.VarsAppliedAt, got.VarsSourceRev, at)
	}
}

// TestAutomaticApplyRaces: a template deleted before the write, or made
// manual by the write that won the race, is left alone without an error.
func TestAutomaticApplyRaces(t *testing.T) {
	tests := []struct {
		name string
		race func(f fixture, id uuid.UUID)
	}{
		{"deleted", func(f fixture, id uuid.UUID) { delete(f.store.byID, id) }},
		{"made manual", func(f fixture, id uuid.UUID) {
			cur := f.store.byID[id]
			cur.Revision++
			cur.VarsMode = templates.ModeManual
			f.store.byID[id] = cur
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, repo := repoFixture()
			var logs bytes.Buffer
			f.svc.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
			tm := f.linked(t, "auto", templates.ModeAutomatic, "c1", []schema.Field{asStored(candidate("port", schema.TypeInt), true)}, nil)
			f.sources[f.playbook] = readSource(repo, "c2", candidate("port", schema.TypeString))
			f.store.beforeWrite = func() { tc.race(f, tm.ID) }
			if err := f.svc.ApplyRepoSources(ctx, f.org, repo); err != nil {
				t.Fatal(err)
			}
			if f.store.sourceWrites != 0 || logs.Len() != 0 {
				t.Fatalf("writes = %d, log %q; want the template left alone quietly", f.store.sourceWrites, logs.String())
			}
		})
	}
}

// TestAutomaticApplyLogsAnUnreadableSource: a playbook whose sources
// cannot be read is skipped, and the next sync tries again.
func TestAutomaticApplyLogsAnUnreadableSource(t *testing.T) {
	f, repo := repoFixture()
	var logs bytes.Buffer
	f.svc.SetLogger(slog.New(slog.NewTextHandler(&logs, nil)))
	tm := f.linked(t, "auto", templates.ModeAutomatic, "c1", []schema.Field{asStored(candidate("port", schema.TypeInt), true)}, nil)
	f.sourceErrs[f.playbook] = errors.New("database unavailable")
	if err := f.svc.ApplyRepoSources(ctx, f.org, repo); err != nil {
		t.Fatal(err)
	}
	if f.store.sourceWrites != 0 || !strings.Contains(logs.String(), tm.ID.String()) || !strings.Contains(logs.String(), "database unavailable") {
		t.Fatalf("writes = %d, log %q; want the template skipped and logged", f.store.sourceWrites, logs.String())
	}
}

// listFailStore fails the automatic lists.
type listFailStore struct {
	*fakeStore
	err error
}

func (s listFailStore) ListAutomaticForRepo(context.Context, uuid.UUID, uuid.UUID) ([]templates.Template, error) {
	return nil, s.err
}

func (s listFailStore) ListAutomaticForPlaybook(context.Context, uuid.UUID, uuid.UUID) ([]templates.Template, error) {
	return nil, s.err
}

// TestAutomaticApplyReturnsAFailedList: the one failure the apply
// returns is the list of templates it could not read.
func TestAutomaticApplyReturnsAFailedList(t *testing.T) {
	boom := errors.New("connection reset")
	svc := templates.NewService(listFailStore{fakeStore: newFakeStore(), err: boom},
		fakePlaybooks{byID: map[uuid.UUID]playbooks.Playbook{}, sources: map[uuid.UUID]playbooks.VarSource{}, sourceErrs: map[uuid.UUID]error{}, sourceReads: map[uuid.UUID]int{}},
		fakeGroups{known: map[uuid.UUID]bool{}}, fakeHosts{list: []hosts.Host{}}, fakeCreds{byID: map[uuid.UUID]credentials.Credential{}}, testBox())
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	if err := svc.ApplyRepoSources(ctx, org, id); !errors.Is(err, boom) {
		t.Fatalf("ApplyRepoSources = %v; want the list's error", err)
	}
	if err := svc.ApplyPlaybookSources(ctx, org, id); !errors.Is(err, boom) {
		t.Fatalf("ApplyPlaybookSources = %v; want the list's error", err)
	}
}
