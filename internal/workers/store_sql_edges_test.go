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

// TestEnrollmentListAndWithdraw: a pending enrollment is listed until it
// is withdrawn; withdrawing it twice is ErrNotFound.
func TestEnrollmentListAndWithdraw(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org := seedOrg(t, q, "enroll-list")
	zone := seedZone(t, q, org, "default")
	store := workers.NewSQLStore(d)
	scoped := db.WithOrgScope(ctx, org)

	e, err := store.CreateEnrollment(scoped, workers.Enrollment{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, Name: "fra-2", ExpiresAt: time.Now().Add(time.Hour)}, []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	list, err := store.ListEnrollments(scoped, org, time.Now())
	if err != nil || len(list) != 1 || list[0].ID != e.ID || list[0].Name != "fra-2" || list[0].UsedAt != nil {
		t.Fatalf("ListEnrollments() = %+v, %v; want the pending enrollment", list, err)
	}
	if err := store.DeleteEnrollment(scoped, org, e.ID); err != nil {
		t.Fatalf("DeleteEnrollment() = %v", err)
	}
	if err := store.DeleteEnrollment(scoped, org, e.ID); !errors.Is(err, workers.ErrNotFound) {
		t.Fatalf("DeleteEnrollment(again) = %v, want ErrNotFound", err)
	}
	if list, err := store.ListEnrollments(scoped, org, time.Now()); err != nil || len(list) != 0 {
		t.Fatalf("ListEnrollments() after withdraw = %+v, %v; want none", list, err)
	}
}

// TestEnrollUnderATakenNameIsRefused: redeeming an enrollment for a name
// another worker of the organization holds writes nothing.
func TestEnrollUnderATakenNameIsRefused(t *testing.T) {
	d := testdb.Open(t)
	q := gen.New(d.Pool())
	org := seedOrg(t, q, "enroll-taken")
	zone := seedZone(t, q, org, "default")
	store := workers.NewSQLStore(d)
	if _, err := workers.NewService(store).Register(ctx, org, workers.RegisterInput{ZoneID: zone, Name: "fra-1", CertSerial: big.NewInt(9001)}); err != nil {
		t.Fatal(err)
	}
	e, err := store.CreateEnrollment(db.WithOrgScope(ctx, org), workers.Enrollment{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: zone, Name: "fra-1", ExpiresAt: time.Now().Add(time.Hour)}, []byte("hash"))
	if err != nil {
		t.Fatal(err)
	}
	serial := big.NewInt(9002)
	_, err = store.Enroll(ctx, e.ID, time.Now(), func(got workers.Enrollment, _ []byte) (workers.Worker, workers.Certificate, error) {
		id := uuid.Must(uuid.NewV7())
		return workers.Worker{ID: id, OrgID: org, ZoneID: zone, Name: got.Name, CertSerial: serial, Status: workers.StatusActive},
			workers.Certificate{Serial: serial, OrgID: org, WorkerID: id, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}, nil
	})
	if !errors.Is(err, workers.ErrNameTaken) {
		t.Fatalf("Enroll() = %v, want ErrNameTaken", err)
	}
	if _, _, err := store.LookupSerial(ctx, serial); !errors.Is(err, workers.ErrNotFound) {
		t.Fatalf("LookupSerial(the refused serial) = %v, want ErrNotFound", err)
	}
	if list, err := store.ListEnrollments(db.WithOrgScope(ctx, org), org, time.Now()); err != nil || len(list) != 1 {
		t.Fatalf("ListEnrollments() = %+v, %v; want the enrollment still pending", list, err)
	}
	if _, _, err := store.LookupSerial(ctx, nil); !errors.Is(err, workers.ErrNotFound) {
		t.Fatalf("LookupSerial(nil) = %v, want ErrNotFound", err)
	}
}

// TestSQLStoreSurfacesDatabaseFailures: a failed read or write is an
// error wrapped with what the store did, never an empty list or "not
// found".
func TestSQLStoreSurfacesDatabaseFailures(t *testing.T) {
	store := workers.NewSQLStore(testdb.Open(t))
	dead, cancel := context.WithCancel(ctx)
	cancel()
	org, id := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	cert := workers.Certificate{Serial: big.NewInt(1), OrgID: org, WorkerID: id}
	tests := []struct {
		name string
		want string // the store's own wrap prefix
		call func() error
	}{
		{"List", "list workers: ", func() error { _, err := store.List(dead, org); return err }},
		{"GetByName", "get worker by name: ", func() error { _, err := store.GetByName(dead, org, "x"); return err }},
		{"LookupSerial", "look up worker serial: ", func() error { _, _, err := store.LookupSerial(dead, big.NewInt(1)); return err }},
		{"Delete", "delete worker: ", func() error { return store.Delete(dead, org, id) }},
		{"Touch", "touch worker: ", func() error { return store.Touch(dead, id, "0.2.0") }},
		{"AddCertificate", "insert certificate: ", func() error { return store.AddCertificate(dead, cert) }},
		{"CreateEnrollment", "create enrollment: ", func() error {
			_, err := store.CreateEnrollment(dead, workers.Enrollment{ID: id, OrgID: org, ZoneID: id, Name: "x", ExpiresAt: time.Now()}, nil)
			return err
		}},
		{"ListEnrollments", "list enrollments: ", func() error { _, err := store.ListEnrollments(dead, org, time.Now()); return err }},
		{"DeleteEnrollment", "delete enrollment: ", func() error { return store.DeleteEnrollment(dead, org, id) }},
		{"Enroll", "find enrollment: ", func() error { _, err := store.Enroll(dead, id, time.Now(), nil); return err }},
		{"AdoptCertificate", "begin org-scoped transaction: ", func() error {
			_, err := store.AdoptCertificate(dead, "x", cert, func(workers.AdoptionState) error { return nil })
			return err
		}},
		{"Get", "get worker: ", func() error { _, err := store.Get(dead, org, id); return err }},
		{"Revoke", "begin org-scoped transaction: ", func() error { _, err := store.Revoke(dead, org, id); return err }},
		{"ViewDetails", "list certificate expiries: ", func() error { _, err := store.ViewDetails(dead, org); return err }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.call()
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Fatalf("error = %v, want one wrapping context.Canceled behind %q", err, tt.want)
			}
		})
	}
}

// TestSQLStoreCreateNamesTheFailingStep: a registration whose worker or
// certificate insert fails names that step.
func TestSQLStoreCreateNamesTheFailingStep(t *testing.T) {
	failer := &testdb.QueryFailer{}
	d := testdb.OpenTraced(t, failer)
	q := gen.New(d.Pool())
	store := workers.NewSQLStore(d)
	org := seedOrg(t, q, "worker-create-steps")
	zone := seedZone(t, q, org, "default")
	for i, c := range []struct{ query, want string }{
		{"InsertWorker", "insert worker: "},
		{"InsertWorkerCertificate", "insert certificate: "},
	} {
		t.Run(c.query, func(t *testing.T) {
			failer.Fail(c.query, 1)
			defer failer.Reset()
			id, serial := uuid.Must(uuid.NewV7()), big.NewInt(int64(9000+i))
			_, err := store.Create(ctx, workers.Worker{ID: id, OrgID: org, ZoneID: zone, Name: c.query, CertSerial: serial},
				workers.Certificate{Serial: serial, OrgID: org, WorkerID: id, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)})
			if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), c.want) {
				t.Fatalf("err = %v, want context.Canceled behind %q", err, c.want)
			}
		})
	}
}
