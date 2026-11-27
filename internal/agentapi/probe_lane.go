package agentapi

import (
	"context"
	"errors"
	"sync"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// probeLaneDepth is how many ProbeResults messages one stream's probe lane
// holds before the receive loop waits for room (backlog 3.136). A current
// agent never has more than two messages unacknowledged when it sends
// probe results (internal/agent's ack window), so the loop never waits on
// one; an older agent sends as fast as the stream takes them, fills the
// lane and is then held by it as the inline pacing held it before. Each
// message is bounded by checks.MaxObservationsPerBatch.
const probeLaneDepth = 4

// probeLane paces, stores and acknowledges one stream's probe results on a
// goroutine of its own, so a probe batch waiting for its ingest budget
// does not hold up the check results and heartbeats behind it on the
// stream (backlog 3.136). Every ProbeResults message goes through it,
// paced or not, so the batches are stored in the order the agent sent
// them: a probe's current reading is replaced by whichever batch is stored
// last. Each is acknowledged once stored, so its ack may follow the acks
// of messages sent after it; agents read an ack as contact only.
//
// The worker starts with the first message. Its failure ends the RPC at
// once through trackedStream.fail; a clean end of the stream waits for it
// to store what it holds (finish). Every other end stops it (stop): the
// queue is closed, and the worker returns as soon as the stream's context
// ends, so no worker outlives its stream (review B1).
type probeLane struct {
	s       *Service
	ctx     context.Context
	agent   agents.AgentIdentity
	tracked *trackedStream

	queue     chan *agentpb.ProbeResults
	started   bool
	closeOnce sync.Once
	// done is closed when the worker returns; err is its failure, read
	// only after done.
	done chan struct{}
	err  error
}

func (s *Service) newProbeLane(ctx context.Context, agent agents.AgentIdentity, tracked *trackedStream) *probeLane {
	return &probeLane{
		s: s, ctx: ctx, agent: agent, tracked: tracked,
		queue: make(chan *agentpb.ProbeResults, probeLaneDepth), done: make(chan struct{}),
	}
}

// enqueue hands msg to the lane, starting its worker with the first
// message, and waits while the lane is full. It returns the worker's
// failure, or the stream context's, instead of waiting for ever.
func (l *probeLane) enqueue(msg *agentpb.ProbeResults) error {
	if !l.started {
		l.started = true
		go l.run()
	}
	// A failed lane takes nothing more, even with room in its queue.
	select {
	case <-l.done:
		return l.err
	default:
	}
	select {
	case l.queue <- msg:
		return nil
	case <-l.done:
		return l.err
	case <-l.ctx.Done():
		return status.FromContextError(l.ctx.Err()).Err()
	}
}

// finish closes the lane, waits for the worker to store and acknowledge
// what it holds and returns its failure.
func (l *probeLane) finish() error {
	if !l.started {
		return nil
	}
	l.closeQueue()
	<-l.done
	return l.err
}

// stop closes the lane without waiting: the worker stores what it still
// holds while the stream's context lives and returns once it ends (the
// handler's return ends it). receiveMessages defers it, so every way out
// of the loop stops the lane; after finish it does nothing.
func (l *probeLane) stop() { l.closeQueue() }

func (l *probeLane) closeQueue() { l.closeOnce.Do(func() { close(l.queue) }) }

func (l *probeLane) run() {
	defer close(l.done)
	pacer := newIngestPacer(l.s.deps.Clock())
	for {
		var msg *agentpb.ProbeResults
		select {
		case m, ok := <-l.queue:
			if !ok {
				return
			}
			msg = m
		case <-l.ctx.Done():
			return
		}
		if err := l.s.ingestProbeBatch(l.ctx, l.agent, pacer, l.tracked, msg); err != nil {
			l.err = err
			l.tracked.fail(err)
			return
		}
	}
}

// ingestProbeBatch is one lane step: pace msg against the agent's probe
// budget, store it unless the stream was cut, then acknowledge it. The
// error is the status the stream ends with, mapped as the receive loop
// maps its own.
func (s *Service) ingestProbeBatch(ctx context.Context, agent agents.AgentIdentity, pacer *ingestPacer, tracked *trackedStream, msg *agentpb.ProbeResults) error {
	if err := s.pace(ctx, agent, pacer, ingestProbes, len(msg.GetResults())); err != nil {
		return paceStatus(err)
	}
	done, err := tracked.store(func() error {
		_, err := s.recordProbeResults(ctx, agent, msg)
		return err
	})
	if err != nil {
		return processStatus(err)
	}
	if !done {
		return nil
	}
	return tracked.send(&agentpb.ManagerMessage{Ack: true})
}

// paceStatus maps a pacing failure to the status the stream ends with: a
// batch over the contract's bound is the agent's fault, anything else is
// the stream's context ending.
func paceStatus(err error) error {
	if errors.Is(err, errCheckResultsRejected) {
		return status.Errorf(codes.InvalidArgument, "agent message rejected: %v", err)
	}
	return status.FromContextError(err).Err()
}

// processStatus maps a processing failure to the status the stream ends
// with. A facts or results push over its contract's bounds is the caller's
// fault, not the server's — the agent's own collector normalizes, so this
// refusal means the agent lied.
func processStatus(err error) error {
	if errors.Is(err, agents.ErrInvalidInput) || errors.Is(err, errCheckResultsRejected) {
		return status.Errorf(codes.InvalidArgument, "agent message rejected: %v", err)
	}
	return status.Errorf(codes.Internal, "process agent message: %v", err)
}
