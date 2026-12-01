package incidents

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// recordingStore logs the calls Delete makes; every other method is the
// nil interface's and panics.
type recordingStore struct {
	Store
	calls []string
	inTx  bool
}

func (r *recordingStore) InTx(ctx context.Context, _ uuid.UUID, fn func(ctx context.Context) error) error {
	r.inTx = true
	defer func() { r.inTx = false }()
	return fn(ctx)
}

func (r *recordingStore) log(name string) {
	if r.inTx {
		name += " in tx"
	}
	r.calls = append(r.calls, name)
}

func (r *recordingStore) Lock(context.Context, uuid.UUID, uuid.UUID) error { r.log("lock"); return nil }

func (r *recordingStore) Get(context.Context, uuid.UUID, uuid.UUID) (Incident, error) {
	r.log("get")
	return Incident{Title: "x"}, nil
}

func (r *recordingStore) Delete(context.Context, uuid.UUID, uuid.UUID) error {
	r.log("delete")
	return nil
}

// TestDeleteReadsAndDeletesInOneTransaction (fix round 1, finding 9):
// the incident the audit names is the one deleted, with no update posted
// in between.
func TestDeleteReadsAndDeletesInOneTransaction(t *testing.T) {
	r := &recordingStore{}
	if _, err := NewService(r, nil).Delete(context.Background(), uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	want := []string{"lock in tx", "get in tx", "delete in tx"}
	if len(r.calls) != len(want) {
		t.Fatalf("calls %v, want %v", r.calls, want)
	}
	for i := range want {
		if r.calls[i] != want[i] {
			t.Fatalf("calls %v, want %v", r.calls, want)
		}
	}
}
