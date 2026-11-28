package agentapi

import (
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/pb/agentpb"
)

// dropsInputOf hands the heartbeat's result drops (backlog 3.27) to the
// agents service as sent: nil from an agent older than the report, which
// is not a report of zero; an unset or invalid timestamp becomes the zero
// time, which the service treats as not sent.
func dropsInputOf(d *agentpb.ResultDrops) *agents.DropsInput {
	if d == nil {
		return nil
	}
	in := &agents.DropsInput{Since: validTime(d.GetSince()), CheckResults: d.GetCheckResults(), ProbeResults: d.GetProbeResults()}
	if l := d.GetLastCheckLoss(); l != nil {
		in.LastCheckLoss = &agents.LossInput{Count: l.GetCount(), Oldest: validTime(l.GetOldest()), Newest: validTime(l.GetNewest())}
	}
	return in
}

// validTime is ts as a time, or the zero time when ts is unset or invalid.
func validTime(ts *timestamppb.Timestamp) time.Time {
	if ts.CheckValid() != nil {
		return time.Time{}
	}
	return ts.AsTime()
}
