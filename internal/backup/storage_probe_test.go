// Direct tests of storage.go's helpers and Probe's failure paths. Before
// these, the file's coverage hung on timing (whether a copy happened to see
// its context end mid-read) and read 77.8 % on one Linux CI run and 80 %
// elsewhere, on both sides of the per-file floor (backlog 7.126).
package backup

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"
)

func TestCtxReaderStopsOnAnEndedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	r := ctxReader{ctx: ctx, r: strings.NewReader("abc")}
	buf := make([]byte, 2)
	if n, err := r.Read(buf); n != 2 || err != nil {
		t.Fatalf("live context: Read = %d, %v", n, err)
	}
	cancel()
	if _, err := r.Read(buf); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled context: err = %v, want context.Canceled", err)
	}
}

func TestSortNewestFirstPutsUnknownLastAndBreaksTiesByName(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	known := func(name string, created time.Time) Object {
		return Object{Name: name, Header: Header{CreatedAt: created}}
	}
	unknown := Object{Name: "not-a-backup", HeaderErr: errors.New("no header")}
	objs := []Object{
		unknown,
		known("a", at),
		known("old", at.Add(-time.Hour)),
		known("b", at),
	}
	sortNewestFirst(objs)
	var got []string
	for _, o := range objs {
		got = append(got, o.Name)
	}
	if want := "b a old not-a-backup"; strings.Join(got, " ") != want {
		t.Fatalf("order = %q, want %q", strings.Join(got, " "), want)
	}
}

// probeStorage keeps objects in memory and fails the step it is told to.
type probeStorage struct {
	objects  map[string][]byte
	failStep string // "put", "list", "open", "read", "delete", "garble"
	deletes  int
}

var errProbeStep = errors.New("injected")

func (p *probeStorage) Put(_ context.Context, name string, r io.Reader) (int64, error) {
	if p.failStep == "put" {
		return 0, errProbeStep
	}
	b, err := io.ReadAll(r)
	if err != nil {
		return 0, err
	}
	p.objects[name] = b
	return int64(len(b)), nil
}

func (p *probeStorage) Open(_ context.Context, name string) (io.ReadCloser, error) {
	switch p.failStep {
	case "open":
		return nil, errProbeStep
	case "read":
		return io.NopCloser(io.MultiReader(strings.NewReader("x"), errReader{})), nil
	case "garble":
		return io.NopCloser(strings.NewReader("something else")), nil
	}
	return io.NopCloser(bytes.NewReader(p.objects[name])), nil
}

func (p *probeStorage) List(context.Context) ([]Object, error) {
	if p.failStep == "list" {
		return nil, errProbeStep
	}
	return nil, nil
}

func (p *probeStorage) Delete(_ context.Context, name string) error {
	p.deletes++
	if p.failStep == "delete" {
		return errProbeStep
	}
	delete(p.objects, name)
	return nil
}

func (p *probeStorage) Describe() string { return "memory" }

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errProbeStep }

func TestProbeReportsEachFailingStepAndCleansUp(t *testing.T) {
	tests := []struct {
		step, want string
		left       int // objects left behind
		deletes    int // Delete calls, checked when not zero
	}{
		{step: "", want: ""},
		{step: "put", want: "probe storage: write: injected"},
		{step: "list", want: "probe storage: list: injected"},
		{step: "open", want: "probe storage: read: injected"},
		{step: "read", want: "probe storage: read: injected"},
		{step: "garble", want: "read back different bytes"},
		// A failed delete is retried once by the deferred cleanup, which
		// fails the same way here and leaves the object.
		{step: "delete", want: "probe storage: delete: injected", left: 1, deletes: 2},
	}
	for _, tt := range tests {
		t.Run("fail "+tt.step, func(t *testing.T) {
			s := &probeStorage{objects: map[string][]byte{}, failStep: tt.step}
			err := Probe(context.Background(), s)
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Probe = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Probe = %v, want %q", err, tt.want)
			}
			if len(s.objects) != tt.left {
				t.Fatalf("%d objects left behind, want %d", len(s.objects), tt.left)
			}
			if tt.deletes != 0 && s.deletes != tt.deletes {
				t.Fatalf("%d Delete calls, want %d", s.deletes, tt.deletes)
			}
		})
	}
}
