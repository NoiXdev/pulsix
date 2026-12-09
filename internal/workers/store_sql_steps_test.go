package workers_test

import (
	"context"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/db/testdb"
	"github.com/noixdev/pulsix/internal/workers"
)

// TestSQLStoreNamesEveryFailingStatement: each statement of redeeming an
// enrollment, of revoking a worker and of the worker view fails in turn
// (testdb.QueryFailer); the call answers behind that statement's wrap
// text, the enrollment stays pending and the worker stays active.
func TestSQLStoreNamesEveryFailingStatement(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	org := seedOrg(t, q, "workers-steps")
	zone := seedZone(t, q, org, "default")
	store := workers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)
	existing, err := workers.NewService(store).Register(ctx, org, workers.RegisterInput{ZoneID: zone, Name: "fra-1", CertSerial: big.NewInt(7001)})
	if err != nil {
		t.Fatal(err)
	}
	e, err := store.CreateEnrollment(scoped, workers.Enrollment{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, Name: "fra-2", ExpiresAt: time.Now().Add(time.Hour)}, []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	enroll := func() error {
		_, err := store.Enroll(ctx, e.ID, time.Now(), func(got workers.Enrollment, _ []byte) (workers.Worker, workers.Certificate, error) {
			id, serial := uuid.Must(uuid.NewV7()), big.NewInt(7002)
			return workers.Worker{ID: id, OrgID: org, ZoneID: zone, Name: got.Name, CertSerial: serial, Status: workers.StatusActive},
				workers.Certificate{Serial: serial, OrgID: org, WorkerID: id, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}, nil
		})
		return err
	}
	revoke := func() error { _, err := store.Revoke(ctx, org, existing.ID); return err }
	view := func() error { _, err := store.ViewDetails(scoped, org); return err }
	for _, c := range []struct {
		name, query, want string
		call              func() error
	}{
		{"enroll", "LockWorkerEnrollment", "lock enrollment: ", enroll},
		{"enroll", "InsertWorker", "insert worker: ", enroll},
		{"enroll", "InsertWorkerCertificate", "insert certificate: ", enroll},
		{"enroll", "MarkWorkerEnrollmentUsed", "mark enrollment used: ", enroll},
		{"revoke", "RevokeWorker", "revoke worker: ", revoke},
		{"revoke", "RevokeWorkerCertificates", "revoke worker certificates: ", revoke},
		{"revoke", "NotifyWorkerRevoked", "announce the revocation: ", revoke},
		{"view", "ListWorkerCurrentJobs", "list current jobs: ", view},
	} {
		t.Run(c.name+"/"+c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			err := c.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}

	if list, err := store.ListEnrollments(scoped, org, time.Now()); err != nil || len(list) != 1 || list[0].UsedAt != nil {
		t.Fatalf("enrollments after the failures = %+v, %v; want the one, pending", list, err)
	}
	got, err := store.Get(scoped, org, existing.ID)
	if err != nil || got.Status != workers.StatusActive {
		t.Fatalf("worker after the failures = %+v, %v; want it active", got, err)
	}
}
