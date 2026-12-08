package backup_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/backup"
)

// secretDoesNotOpen is how the service names a stored S3 secret sealed
// under another master key.
const secretDoesNotOpen = "open the stored backup storage secret: it does not open with this master key"

// staleSecretSettings is a stored settings blob for destination whose S3
// secret was sealed under another master key, with the daily 03:00 UTC
// schedule on and its slot due (the harness clock reads 2026-11-01 12:00).
func staleSecretSettings(destination string) []byte {
	return []byte(`{"destination":"` + destination + `","s3":{"endpoint":"http://minio:9000","bucket":"b","access_key":"a",` +
		`"secret_sealed":"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=="},"enabled":true,"time_of_day":"03:00","time_zone":"UTC",` +
		`"retention":{"daily":7,"weekly":4,"monthly":6},"include_metrics":true}`)
}

// TestFolderDestinationNeverOpensTheS3Secret (backlog 2.162): an instance
// that once used S3 and whose master key has changed since keeps a sealed
// secret that does not open. With the folder as its destination, no path
// that builds the destination opens it: each works, and the folder storage
// is built without a secret.
func TestFolderDestinationNeverOpensTheS3Secret(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.store.settings["backup"] = staleSecretSettings(backup.DestinationFolder)

	if _, err := h.svc.Destination(ctx); err != nil {
		t.Fatalf("Destination = %v", err)
	}
	if next, dest, err := h.svc.Status(ctx); err != nil || next == nil || dest == "" {
		t.Errorf("Status = %v, %q, %v; want the next run and the folder", next, dest, err)
	}
	id, err := h.svc.StartManual(ctx, uuid.New())
	if err != nil {
		t.Fatalf("StartManual = %v", err)
	}
	waitIdle(h)
	manual := h.store.attempt(t, id)
	if manual.State != backup.StateSucceeded {
		t.Fatalf("manual backup = %+v, want it succeeded", manual)
	}
	entries, err := h.svc.List(ctx)
	if err != nil || len(entries) != 1 || entries[0].Name != manual.ObjectName {
		t.Errorf("List = %+v, %v; want the manual backup", entries, err)
	}
	rc, _, err := h.svc.Open(ctx, manual.ObjectName)
	if err != nil {
		t.Fatalf("Open = %v", err)
	}
	_ = rc.Close()
	if err := h.svc.Delete(ctx, manual.ObjectName); err != nil {
		t.Errorf("Delete = %v", err)
	}
	set, err := h.svc.Settings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.svc.Test(ctx, set, nil); err != nil {
		t.Errorf("Test = %v", err)
	}
	if err := h.svc.RunDue(ctx); err != nil {
		t.Fatalf("RunDue = %v", err)
	}
	var scheduled []backup.Attempt
	for _, a := range h.store.allAttempts() {
		if a.Kind == backup.KindScheduled {
			scheduled = append(scheduled, a)
		}
	}
	if len(scheduled) != 1 || scheduled[0].State != backup.StateSucceeded {
		t.Errorf("scheduled attempts = %+v, want one that succeeded", scheduled)
	}
	if n := len(h.mailer.sent()); n != 0 {
		t.Errorf("%d failure mails sent", n)
	}
	if len(h.secrets) == 0 || slices.ContainsFunc(h.secrets, func(s string) bool { return s != "" }) {
		t.Errorf("storage secrets = %q, want only empty ones", h.secrets)
	}
	// Saving the folder settings again keeps the sealed secret, unopened.
	if err := h.svc.SaveSettings(ctx, set, nil); err != nil {
		t.Errorf("SaveSettings = %v", err)
	}
	if got, err := h.svc.Settings(ctx); err != nil || !got.S3.SecretKeySet {
		t.Errorf("Settings after the save = %+v, %v; want the secret still stored", got.S3, err)
	}
}

// TestFolderDraftNeverOpensTheS3Secret: the destination test checks the
// drafted settings, so a folder draft does not open the stored secret even
// while S3 is the saved destination.
func TestFolderDraftNeverOpensTheS3Secret(t *testing.T) {
	h := newHarness(t)
	h.store.settings["backup"] = staleSecretSettings(backup.DestinationS3)
	if err := h.svc.Test(context.Background(), backup.DefaultSettings(), nil); err != nil {
		t.Errorf("Test of the folder = %v", err)
	}
	if !slices.Equal(h.secrets, []string{""}) {
		t.Errorf("storage secrets = %q, want one empty", h.secrets)
	}
}

// TestS3DestinationStillNeedsTheS3Secret: with S3 as the destination, a
// secret that does not open still fails every path that builds the
// destination, as ErrStorageUnavailable naming it; the scheduled run
// records it and mails the administrators.
func TestS3DestinationStillNeedsTheS3Secret(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		call func(h *harness) error
	}{
		{"Destination", func(h *harness) error { _, err := h.svc.Destination(ctx); return err }},
		{"Status", func(h *harness) error { _, _, err := h.svc.Status(ctx); return err }},
		{"StartManual", func(h *harness) error { _, err := h.svc.StartManual(ctx, uuid.New()); return err }},
		{"List", func(h *harness) error { _, err := h.svc.List(ctx); return err }},
		{"Open", func(h *harness) error { _, _, err := h.svc.Open(ctx, "x"); return err }},
		{"Delete", func(h *harness) error { return h.svc.Delete(ctx, "x") }},
		{"Test of S3 without a new secret", func(h *harness) error { return h.svc.Test(ctx, s3Settings(), nil) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.store.settings["backup"] = staleSecretSettings(backup.DestinationS3)
			err := tc.call(h)
			if !errors.Is(err, backup.ErrStorageUnavailable) || !strings.Contains(err.Error(), secretDoesNotOpen) {
				t.Errorf("got %v, want ErrStorageUnavailable naming the secret", err)
			}
			if len(h.secrets) != 0 {
				t.Errorf("a storage was built with secrets %q", h.secrets)
			}
		})
	}

	t.Run("RunDue", func(t *testing.T) {
		h := newHarness(t)
		h.store.settings["backup"] = staleSecretSettings(backup.DestinationS3)
		if err := h.svc.RunDue(ctx); err != nil {
			t.Fatalf("RunDue = %v", err)
		}
		attempts := h.store.allAttempts()
		if len(attempts) != 1 || attempts[0].State != backup.StateFailed || attempts[0].Error != secretDoesNotOpen {
			t.Errorf("attempts = %+v, want one failed on the secret", attempts)
		}
		if mails := h.mailer.sent(); len(mails) != 1 || !strings.Contains(mails[0], secretDoesNotOpen) {
			t.Errorf("mails = %q, want one naming the secret", mails)
		}
	})
}

// TestSavingAsFolderKeepsTheS3Secret: switching to the folder without
// sending a secret keeps the stored one, and switching back to S3 without
// one uses it again.
func TestSavingAsFolderKeepsTheS3Secret(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	if err := h.svc.SaveSettings(ctx, s3Settings(), ptr("the-secret")); err != nil {
		t.Fatal(err)
	}
	folder := s3Settings()
	folder.Destination = backup.DestinationFolder
	if err := h.svc.SaveSettings(ctx, folder, nil); err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.Settings(ctx)
	if err != nil || got.Destination != backup.DestinationFolder || !got.S3.SecretKeySet || got.S3.Bucket != "backups" {
		t.Fatalf("Settings = %+v, %v; want the folder with the S3 fields and the secret kept", got, err)
	}
	if _, err := h.svc.Destination(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.svc.SaveSettings(ctx, s3Settings(), nil); err != nil {
		t.Fatalf("back to S3 without a secret = %v", err)
	}
	if _, err := h.svc.Destination(ctx); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(h.secrets, []string{"", "the-secret"}) {
		t.Errorf("storage secrets = %q, want none for the folder, then the kept secret", h.secrets)
	}
}
