package jobs_test

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/sshconf"
)

// TestRotationSurvivesADatabaseFailureAtEveryStep fails each statement of
// a key rotation's life in turn (testdb.QueryFailer.Sweep): a credential
// used by a host and a jump host is rotated, and every job of the group
// (rotations, verifications, revocations) is claimed and finished as
// succeeded. Each run is a fresh organization. A failed statement fails
// its call with the cause, or is one the finish logs and passes over.
func TestRotationSurvivesADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n := 0
	var f rotationFixture
	steps := failer.Sweep(t, func() func() error {
		n++
		f = rotationFixtureOn(t, newRotationStoreWiringOn(t, d, "jobs-rotation-sweep-"+strconv.Itoa(n)))
		if _, err := f.w.sshSvc.CreateBastion(f.w.scoped, f.w.org, sshconf.BastionInput{
			Name: "jump", Address: "10.0.0.9", Username: "ops", CredentialID: &f.cred.ID,
		}); err != nil {
			t.Fatal(err)
		}
		zone := f.w.zone(t)
		return func() error {
			if _, err := f.w.credsSvc.Rotate(f.w.scoped, f.w.org, f.cred.ID, nil); err != nil {
				return err
			}
			for range 20 {
				c, err := f.w.queue.Claim(ctx, f.w.org, []uuid.UUID{zone}, "v1")
				if err != nil {
					return err
				}
				if c == nil {
					return nil
				}
				if err := f.w.queue.Finish(ctx, uuid.MustParse(c.Job.GetId()), jobs.StatusSucceeded, map[string]any{}, ""); err != nil {
					return err
				}
			}
			return errors.New("the rotation never ran out of jobs")
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 40 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}

// TestRunsSurviveADatabaseFailureAtEveryStep is the same sweep for the
// everyday jobs on one managed host reached through a jump host: a
// template run, a connection test and an ad hoc command are each queued,
// claimed, given events and finished, then read back. Each run is a fresh
// organization.
func TestRunsSurviveADatabaseFailureAtEveryStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	n := 0
	steps := failer.Sweep(t, func() func() error {
		n++
		f := rotationFixtureOn(t, newRotationStoreWiringOn(t, d, "jobs-runs-sweep-"+strconv.Itoa(n)))
		bastion, err := f.w.sshSvc.CreateBastion(f.w.scoped, f.w.org, sshconf.BastionInput{
			Name: "jump", Address: "10.0.0.9", Username: "ops", CredentialID: &f.cred.ID,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.w.sshSvc.SetHostSSH(f.w.scoped, f.w.org, f.hostID, sshconf.HostSSHInput{
			CredentialID: &f.cred.ID, Port: 22, BastionMode: sshconf.ModeExplicit, BastionID: &bastion.ID,
		}); err != nil {
			t.Fatal(err)
		}
		playbook, template := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
		if _, err := d.Exec(f.w.scoped, `INSERT INTO playbooks (id, org_id, inline, source) VALUES ($1, $2, $3, 'editor')`,
			playbook, f.w.org, "- hosts: all\n  tasks: []"); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(f.w.scoped, `INSERT INTO job_templates (id, org_id, name, playbook_id, scope, extra_vars) VALUES ($1, $2, 'deploy', $3, $4, '{"release": "v1"}')`,
			template, f.w.org, playbook, `{"host_ids": ["`+f.hostID.String()+`"]}`); err != nil {
			t.Fatal(err)
		}
		zone := f.w.zone(t)
		return func() error {
			if _, err := f.w.svc.EnqueueRun(f.w.scoped, f.w.org, template, nil); err != nil {
				return err
			}
			if _, err := f.w.svc.EnqueueHostJob(f.w.scoped, f.w.org, jobs.KindConnectionTest, []uuid.UUID{f.hostID}, nil, jobs.TriggerManual, nil); err != nil {
				return err
			}
			if _, err := f.w.svc.EnqueueAdhoc(f.w.scoped, f.w.org, []uuid.UUID{f.hostID}, "shell", "uptime", nil); err != nil {
				return err
			}
			for range 10 {
				c, err := f.w.queue.Claim(ctx, f.w.org, []uuid.UUID{zone}, "v1")
				if err != nil {
					return err
				}
				if c == nil {
					break
				}
				id := uuid.MustParse(c.Job.GetId())
				if err := f.w.queue.AppendEvent(ctx, id, jobs.Event{Seq: 1, Host: "web-01", Task: "t", State: "ok", Payload: []byte(`{"x":1}`)}); err != nil {
					return err
				}
				if err := f.w.queue.Finish(ctx, id, jobs.StatusSucceeded, map[string]any{"ok": 1}, ""); err != nil {
					return err
				}
				if _, err := f.w.svc.Events(f.w.scoped, f.w.org, id, jobs.EventFilter{}); err != nil {
					return err
				}
				if _, err := f.w.svc.Get(f.w.scoped, f.w.org, id); err != nil {
					return err
				}
			}
			_, _, err := f.w.svc.List(f.w.scoped, f.w.org, jobs.Filter{}, "", 50)
			return err
		}
	}, func(step int, err error) {
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("step %d failed (%.80s): %v does not carry the failure", step, failer.FailedSQL(), err)
		}
	})
	if steps < 40 {
		t.Fatalf("the clean run executed %d statements; the scenario broke", steps)
	}
}
