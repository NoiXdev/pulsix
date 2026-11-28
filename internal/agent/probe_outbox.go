package agent

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/noixdev/pulsix/internal/agent/probes"
)

// probeOutboxCap is how many probe results a session's outbox holds,
// counting the message the pump is sending (backlog 3.139): one full
// message per place of the ack window, so both messages a round trip lets
// out leave full, and at the manager's admitted rate (409.6 a second) the
// queue is about a second deep.
const probeOutboxCap = probeAckWindow * maxResultsPerMessage

// errProbeOutboxClosed is what a put meets once the outbox's stream
// failed or its session ended; the caller routes what it still holds
// itself (routeResults), as after any failed send.
var errProbeOutboxClosed = errors.New("probe outbox closed")

// probeOutbox coalesces the live probe rounds of one windowed sender
// (backlog 3.139). One message per round, two per acknowledgement round
// trip, capped delivery by message count: many small rounds over a slow
// round trip went out far below the manager's budget. The probe sink puts
// a round here and returns once it is queued; one pump goroutine waits
// for the ack window, then takes everything queued up to
// maxResultsPerMessage from the head and sends it as one message. With
// the window open a lone round goes out alone and at once; with it shut,
// the rounds that wait meanwhile share the next message, in the order
// they were put. A round can be split across two messages: each result
// carries its own time, and the manager stores every message whole.
//
// A result leaves the queue exactly once, under mu: sent, or — when the
// stream fails — handed back to the probe route by the pump (reroute)
// before any caller that found the outbox closed hands back its own rest,
// so nothing is lost or sent twice and the rounds keep their order into
// the ring. The reconnect replay does not come through here: it sends
// full chunks already and must put back exactly what did not go out.
type probeOutbox struct {
	sender *streamSender
	log    *slog.Logger
	// reroute hands back what a failed stream did not take: the probe
	// route again, with this sender marked failed (routeResultsAfter).
	reroute func([]probes.Result)

	mu sync.Mutex
	// changed is signalled whenever room frees, the pump stops or the
	// outbox closes.
	changed *sync.Cond
	queue   []probes.Result
	// sending counts the results of the message on its way out.
	sending int
	pumping bool
	closed  bool
	err     error
	// rerouted is closed once the pump has handed back what it held.
	rerouted chan struct{}
	// waitingForRoom counts puts waiting for room (tests).
	waitingForRoom int
}

func newProbeOutbox(sender *streamSender, log *slog.Logger, reroute func([]probes.Result)) *probeOutbox {
	o := &probeOutbox{sender: sender, log: log, reroute: reroute, rerouted: make(chan struct{})}
	o.changed = sync.NewCond(&o.mu)
	return o
}

// put queues results in order, waiting for room while the outbox is full,
// and reports how many it queued: all of them, or — when the outbox closed
// meanwhile — those before, once the pump has handed back what it held.
func (o *probeOutbox) put(results []probes.Result) (int, error) {
	o.mu.Lock()
	queued := 0
	for queued < len(results) {
		if o.closed {
			err := o.err
			o.mu.Unlock()
			<-o.rerouted
			return queued, fmt.Errorf("%w: %v", errProbeOutboxClosed, err)
		}
		room := probeOutboxCap - len(o.queue) - o.sending
		if room <= 0 {
			o.waitingForRoom++
			o.changed.Wait()
			o.waitingForRoom--
			continue
		}
		n := min(room, len(results)-queued)
		o.queue = append(o.queue, results[queued:queued+n]...)
		queued += n
		if !o.pumping {
			o.pumping = true
			go o.pump()
		}
	}
	o.mu.Unlock()
	return queued, nil
}

// pump sends what is queued until the queue is empty: a place in the ack
// window first, then up to maxResultsPerMessage from the head as one
// message.
func (o *probeOutbox) pump() {
	for {
		o.mu.Lock()
		if len(o.queue) == 0 || o.closed {
			o.pumping = false
			o.changed.Broadcast()
			o.mu.Unlock()
			return
		}
		o.mu.Unlock()
		if err := o.sender.window.reserve(o.sender.stream.Context()); err != nil {
			o.fail(nil, err)
			return
		}
		o.mu.Lock()
		n := min(len(o.queue), maxResultsPerMessage)
		batch := append([]probes.Result(nil), o.queue[:n]...)
		o.queue = append(o.queue[:0], o.queue[n:]...)
		o.sending = n
		o.mu.Unlock()
		err := o.sender.sendNow(probeResultsMessage(batch))
		o.mu.Lock()
		o.sending = 0
		o.changed.Broadcast()
		o.mu.Unlock()
		if err != nil {
			if isEncodeFailure(err) {
				// gRPC refused to encode it and ended the stream; put
				// back, it would fail every replay the same way
				// (unsentAfter, backlog 7.52).
				o.log.Warn("a probe results message could not be encoded and its results were dropped; "+
					"a result carries text that is not valid UTF-8",
					"dropped", len(batch), "err", err)
				batch = nil
			}
			o.fail(batch, err)
			return
		}
	}
}

// fail closes the outbox with err and hands back the unsent message, then
// everything still queued, before any put that found it closed returns.
func (o *probeOutbox) fail(unsent []probes.Result, err error) {
	o.mu.Lock()
	o.closed, o.err = true, err
	rest := make([]probes.Result, 0, len(unsent)+len(o.queue))
	rest = append(append(rest, unsent...), o.queue...)
	o.queue = nil
	o.changed.Broadcast()
	o.mu.Unlock()
	if len(rest) > 0 {
		o.reroute(rest)
	}
	o.mu.Lock()
	o.pumping = false
	close(o.rerouted)
	o.changed.Broadcast()
	o.mu.Unlock()
}

// shutdown is the session's teardown, after its stream ended: it waits
// for the pump to finish (sent, or handed back what it held) and closes
// the outbox, so a later put fails at once and its caller routes the
// round itself.
func (o *probeOutbox) shutdown() {
	o.mu.Lock()
	for o.pumping {
		o.changed.Wait()
	}
	if !o.closed {
		o.closed, o.err = true, errors.New("the session ended")
		close(o.rerouted)
		o.changed.Broadcast()
	}
	o.mu.Unlock()
}

// queuedNow reports how many results wait in the outbox (tests).
func (o *probeOutbox) queuedNow() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.queue)
}

// puttersWaiting reports how many puts wait for room (tests).
func (o *probeOutbox) puttersWaiting() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.waitingForRoom
}
