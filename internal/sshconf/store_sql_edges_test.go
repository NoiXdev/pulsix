package sshconf_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/sshconf"
)

// TestSQLStoreLocksAndUnknownRows: the host and zone locks the service
// takes before a write find the organization's rows and answer
// ErrNotFound for others; a zone without a jump host has none; an update
// of an unknown jump host is ErrNotFound; InTx runs its function.
func TestSQLStoreLocksAndUnknownRows(t *testing.T) {
	f := newSQLFixture(t)
	if err := f.store.LockHost(ctx, f.org, f.host); err != nil {
		t.Fatalf("LockHost of the organization's host: %v", err)
	}
	if err := f.store.LockHost(ctx, f.other, f.host); !errors.Is(err, sshconf.ErrNotFound) {
		t.Fatalf("LockHost of another organization's host = %v, want ErrNotFound", err)
	}
	if id, err := f.store.ZoneBastionForUpdate(ctx, f.org, f.zone); err != nil || id != nil {
		t.Fatalf("ZoneBastionForUpdate of a zone without a jump host = %v, %v; want none", id, err)
	}
	if _, err := f.store.ZoneBastionForUpdate(ctx, f.org, uuid.New()); !errors.Is(err, sshconf.ErrNotFound) {
		t.Fatalf("ZoneBastionForUpdate of an unknown zone = %v, want ErrNotFound", err)
	}
	if _, err := f.store.UpdateBastion(ctx, sshconf.Bastion{ID: uuid.New(), OrgID: f.org, Name: "x", Address: "x", Port: 22, Username: "ops"}); !errors.Is(err, sshconf.ErrNotFound) {
		t.Fatalf("UpdateBastion of an unknown jump host = %v, want ErrNotFound", err)
	}
	ran := false
	if err := f.store.InTx(ctx, f.org, func(context.Context) error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("InTx = %v, ran %v", err, ran)
	}
}

// TestSQLStoreSurfacesDatabaseFailures: every read and write hands a
// database failure back, wrapped with what it did, rather than an empty
// answer or a not-found.
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	f := newSQLFixture(t)
	ended, cancel := context.WithCancel(ctx)
	cancel()
	id := uuid.New()
	for _, tc := range []struct {
		name    string
		call    func() error
		wantMsg string
	}{
		{"chain lock", func() error { return f.store.WithChainLock(ended, f.org, func(sshconf.Store) error { return nil }) },
			"begin org-scoped transaction: "},
		{"lock host", func() error { return f.store.LockHost(ended, f.org, f.host) }, "lock host: "},
		{"lock zone jump host", func() error { _, err := f.store.ZoneBastionForUpdate(ended, f.org, f.zone); return err }, "lock zone jump host: "},
		{"create jump host", func() error {
			_, err := f.store.CreateBastion(ended, sshconf.Bastion{ID: id, OrgID: f.org, Name: "x", Address: "x", Port: 22, Username: "ops"})
			return err
		}, "create jump host: "},
		{"get jump host", func() error { _, err := f.store.GetBastion(ended, f.org, id); return err }, "get jump host: "},
		{"update jump host", func() error {
			_, err := f.store.UpdateBastion(ended, sshconf.Bastion{ID: id, OrgID: f.org, Name: "x", Address: "x", Port: 22, Username: "ops"})
			return err
		}, "update jump host: "},
		{"get host SSH", func() error { _, err := f.store.GetHostSSH(ended, f.org, f.host); return err }, "get host SSH settings: "},
		{"list jump hosts", func() error { _, err := f.store.ListBastions(ended, f.org); return err }, "list jump hosts: "},
		{"delete jump host", func() error { return f.store.DeleteBastion(ended, f.org, id) }, "delete jump host: "},
		{"set zone jump host", func() error { return f.store.SetZoneBastion(ended, f.org, f.zone, &id) }, "set zone jump host: "},
		{"zone jump hosts", func() error { _, err := f.store.ZoneBastions(ended, f.org); return err }, "list zone jump hosts: "},
		{"put host SSH", func() error {
			_, err := f.store.PutHostSSH(ended, sshconf.HostSSH{OrgID: f.org, HostID: f.host, Username: "ops", Port: 22}, nil)
			return err
		}, "begin org-scoped transaction: "},
		{"list host SSH", func() error { _, err := f.store.ListHostSSH(ended, f.org); return err }, "list host SSH settings: "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tc.wantMsg) {
				t.Fatalf("err = %v, want context.Canceled with prefix %q", err, tc.wantMsg)
			}
		})
	}
}
