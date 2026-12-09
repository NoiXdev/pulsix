package grpcsrv

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// panicClaimer panics on every Claim, with a payload that must never reach
// the caller or the log.
type panicClaimer struct{}

func (panicClaimer) Claim(context.Context, ClaimScope, string, ClaimCaps) (*JobClaim, error) {
	panic("claim blew up: s3cret-payload")
}

// panicOnHostRecorder wraps the fake recorder and panics when an event
// names the host "boom".
type panicOnHostRecorder struct{ *FakeEventRecorder }

func (p panicOnHostRecorder) Append(ctx context.Context, ev Event) error {
	if ev.Host == "boom" {
		_ = []int{}[len(ev.Host)] // a runtime error, as a real bug would be
	}
	return p.FakeEventRecorder.Append(ctx, ev)
}

// TestUnaryPanicIsRecovered: a panic in a unary handler answers Internal
// with a generic message, logs the stack, leaves the payload out of both,
// and the server keeps answering.
func TestUnaryPanicIsRecovered(t *testing.T) {
	h := newHarness(t)
	h.srv.deps.Claims = panicClaimer{}
	certPEM, keyPEM, _ := h.issue("fra-1-a", orgID, zoneID, true)
	client := h.client(certPEM, keyPEM)

	_, err := client.ClaimJob(t.Context(), claimRequest(zoneID))
	if status.Code(err) != codes.Internal {
		t.Fatalf("code = %s (%v), want Internal", status.Code(err), err)
	}
	if msg := status.Convert(err).Message(); strings.Contains(msg, "s3cret") || strings.Contains(msg, "claim blew up") {
		t.Errorf("the panic value reached the caller: %q", msg)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "panic") || !strings.Contains(logs, "ClaimJob") || !strings.Contains(logs, "goroutine") {
		t.Errorf("the log lacks the panic, the method or the stack:\n%s", logs)
	}
	if strings.Contains(logs, "s3cret") {
		t.Errorf("the panic value reached the log:\n%s", logs)
	}
	// The server survived: the next call is answered (and panics again).
	if _, err := client.ClaimJob(t.Context(), claimRequest(zoneID)); status.Code(err) != codes.Internal {
		t.Fatalf("second call: %v, want Internal", err)
	}
}

// TestStreamPanicIsRecoveredAndIsolated: a panic in one RunEvents stream
// ends that stream with Internal, logs it, and a second stream keeps working.
func TestStreamPanicIsRecoveredAndIsolated(t *testing.T) {
	h := newHarness(t)
	h.srv.deps.Events = panicOnHostRecorder{h.events}
	bad, good := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	h.claimAndBind(bad, orgID, zoneID)
	h.claimAndBind(good, orgID, zoneID)

	goodStream := h.openStream(good)
	if err := sendEvent(goodStream, good, 1, "web-1", "ok"); err != nil {
		t.Fatal(err)
	}

	badStream := h.openStream(bad)
	if err := sendEvent(badStream, bad, 1, "boom", "ok"); err != nil {
		t.Fatal(err)
	}
	err := expectEndRecv(badStream)
	if status.Code(err) != codes.Internal {
		t.Fatalf("panicking stream ended with %v, want Internal", err)
	}
	if msg := status.Convert(err).Message(); strings.Contains(msg, "s3cret") || strings.Contains(msg, "index out of range") {
		t.Errorf("the panic value reached the caller: %q", msg)
	}
	logs := h.logs.String()
	if !strings.Contains(logs, "panic") || !strings.Contains(logs, "RunEvents") || !strings.Contains(logs, "goroutine") {
		t.Errorf("the log lacks the panic, the method or the stack:\n%s", logs)
	}
	if strings.Contains(logs, "s3cret") {
		t.Errorf("the panic value reached the log:\n%s", logs)
	}

	// The other stream is untouched.
	if err := sendEvent(goodStream, good, 2, "web-2", "ok"); err != nil {
		t.Fatalf("the healthy stream broke: %v", err)
	}
	if err := goodStream.CloseSend(); err != nil {
		t.Fatal(err)
	}
	if err := expectEndRecv(goodStream); err != nil && !errors.Is(err, io.EOF) {
		t.Fatalf("healthy stream end = %v, want EOF", err)
	}
	if n := len(h.events.Events()); n != 2 {
		t.Fatalf("recorded events = %d, want the healthy stream's 2", n)
	}
}

// TestPanicInTheAuthInterceptorIsRecovered: the recovery sits outside the
// auth interceptors, so a panic in the registry lookup they call is
// answered too.
func TestPanicInTheAuthInterceptorIsRecovered(t *testing.T) {
	h := newHarness(t)
	h.store.mu.Lock()
	h.store.lookupPanic = "registry blew up"
	h.store.mu.Unlock()
	certPEM, keyPEM, _ := h.issue("fra-1-a", orgID, zoneID, true)

	_, err := h.client(certPEM, keyPEM).ClaimJob(t.Context(), claimRequest(zoneID))
	if status.Code(err) != codes.Internal {
		t.Fatalf("code = %s (%v), want Internal", status.Code(err), err)
	}
}

// panicOnCancelRecorder panics when the cancel poll asks about the job.
type panicOnCancelRecorder struct{ *FakeEventRecorder }

func (panicOnCancelRecorder) Cancelled(context.Context, uuid.UUID) (bool, error) {
	panic("cancel poll blew up: s3cret-payload")
}

// TestCancelPollPanicEndsTheStreamWithInternal: the cancel poll runs in
// its own goroutine, outside the interceptors; its panic is recovered there
// and ends the stream rather than the manager.
func TestCancelPollPanicEndsTheStreamWithInternal(t *testing.T) {
	h := newHarness(t)
	h.srv.deps.Events = panicOnCancelRecorder{h.events}
	jobID := uuid.Must(uuid.NewV7())
	h.claimAndBind(jobID, orgID, zoneID)

	stream := h.openStream(jobID)
	if err := expectEndRecv(stream); status.Code(err) != codes.Internal {
		t.Fatalf("stream ended with %v, want Internal", err)
	}
	if logs := h.logs.String(); !strings.Contains(logs, "goroutine") || strings.Contains(logs, "s3cret") {
		t.Errorf("log lacks the stack or leaks the payload:\n%s", logs)
	}
}

// TestPanicInTheStreamAuthInterceptorIsRecovered: the stream chain is
// guarded outside the auth interceptor too, so a panic in its registry
// lookup ends the stream with Internal.
func TestPanicInTheStreamAuthInterceptorIsRecovered(t *testing.T) {
	h := newHarness(t)
	jobID := uuid.Must(uuid.NewV7())
	h.claimAndBind(jobID, orgID, zoneID)
	h.store.mu.Lock()
	h.store.lookupPanic = "registry blew up"
	h.store.mu.Unlock()

	stream := h.openStream(jobID)
	if err := expectEndRecv(stream); status.Code(err) != codes.Internal {
		t.Fatalf("stream ended with %v, want Internal", err)
	}
}
