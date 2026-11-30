// Ports between the rollout links (internal/rollout, backlog 3.137b) and
// the services they reach: the hosts service creates, monitors and deletes
// a link's devices, and the agent registry hands a link's token to the
// link at its claim. Neither package imports the other; the conversions
// live here.
package app

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/netip"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/agentdist"
	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/grpcsrv"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/rollout"
	"github.com/noixdev/pulsix/internal/rolloutweb"
)

// rolloutHosts adapts hosts.Service to rollout.Hosts.
type rolloutHosts struct{ svc *hosts.Service }

// NewRolloutHosts builds the adapter (also used by internal/api/apitest).
func NewRolloutHosts(svc *hosts.Service) rollout.Hosts { return rolloutHosts{svc: svc} }

// CreateDeviceHost implements rollout.Hosts: an unmanaged client host with
// the link's tags.
func (p rolloutHosts) CreateDeviceHost(ctx context.Context, orgID, zoneID uuid.UUID, name string, tags []rollout.Tag, monitored bool) (uuid.UUID, error) {
	ht := make([]hosts.Tag, len(tags))
	for i, t := range tags {
		ht[i] = hosts.Tag{Key: t.Key, Value: t.Value, Source: hosts.TagSourceManual}
	}
	h, err := p.svc.CreateHost(ctx, orgID, hosts.HostInput{Name: name, ZoneID: zoneID, Kind: hosts.KindClient, Monitored: monitored, Tags: &ht})
	if errors.Is(err, hosts.ErrNameTaken) {
		return uuid.Nil, rollout.ErrNameTaken
	}
	if err != nil {
		return uuid.Nil, err
	}
	return h.ID, nil
}

// SetMonitored implements rollout.Hosts.
func (p rolloutHosts) SetMonitored(ctx context.Context, orgID, hostID uuid.UUID) error {
	on := true
	_, err := p.svc.SetCapabilities(ctx, orgID, hostID, nil, &on)
	return err
}

// DeleteHost implements rollout.Hosts.
func (p rolloutHosts) DeleteHost(ctx context.Context, orgID, hostID uuid.UUID) error {
	return p.svc.DeleteHost(ctx, orgID, hostID)
}

// rolloutEnroller adapts rollout.Service to agents.RolloutEnroller,
// mapping its refusals onto the claim's.
type rolloutEnroller struct{ svc *rollout.Service }

// NewRolloutEnroller builds the adapter (also used by internal/api/apitest).
func NewRolloutEnroller(svc *rollout.Service) agents.RolloutEnroller {
	return rolloutEnroller{svc: svc}
}

// EnrolDevice implements agents.RolloutEnroller.
func (e rolloutEnroller) EnrolDevice(ctx context.Context, orgID, linkID uuid.UUID, presented string) (uuid.UUID, string, agents.RolloutDevice, error) {
	d, err := e.svc.EnrolDevice(ctx, orgID, linkID, presented)
	switch {
	case errors.Is(err, rollout.ErrRefused):
		return uuid.Nil, "", agents.RolloutDevice{}, agents.ErrTokenInvalid
	case errors.Is(err, rollout.ErrNameTaken):
		return uuid.Nil, "", agents.RolloutDevice{}, agents.ErrTokenConflict
	case err != nil:
		return uuid.Nil, "", agents.RolloutDevice{}, err
	}
	return d.HostID, d.Name, agents.RolloutDevice{LinkID: linkID, LinkName: d.LinkName, Waiting: d.Waiting}, nil
}

// rolloutAuditor records a link's pairing exchange as the system event
// rollout.pair (plan R16); a failure is logged, the exchange stands.
type rolloutAuditor struct{ rec grpcsrv.SystemAuditor }

// NewRolloutAuditor builds the adapter on the audit recorder (also used
// by internal/api/apitest).
func NewRolloutAuditor(rec *audit.Recorder) rolloutweb.Auditor {
	return rolloutAuditor{systemAuditor{rec}}
}

// RecordPairing implements rolloutweb.Auditor.
func (a rolloutAuditor) RecordPairing(ctx context.Context, orgID, linkID uuid.UUID, from netip.Addr) {
	err := a.rec.Record(ctx, grpcsrv.SystemEvent{
		Operation: "rollout.pair", ObjectType: "rollout_link", ObjectID: linkID.String(), OrgID: orgID.String(),
		Summary: "a device exchanged a pairing code of the rollout link for an enrolment token from " + from.String(),
	})
	if err != nil {
		slog.ErrorContext(ctx, "audit rollout pairing", "link_id", linkID, "err", err)
	}
}

// rolloutHandlers places the rollout routes (owner decision 2, plan R6):
// without their own listener the main one serves them; with it, only that
// listener does, so the main listener never answers a link (one public
// door).
func rolloutHandlers(rolloutListen string, h http.Handler) (onMain, separate http.Handler) {
	if rolloutListen != "" {
		return nil, h
	}
	return h, nil
}

// rolloutInstallers offers the signed macOS package the image embeds
// (internal/agentdist, backlog 3.137c) to the rollout page.
type rolloutInstallers struct{ fsys fs.FS }

// NewRolloutInstallers builds the port over an installer directory; nil
// (no package in this build) offers nothing.
func NewRolloutInstallers(fsys fs.FS) rolloutweb.Installers {
	if fsys == nil {
		return nil
	}
	return rolloutInstallers{fsys: fsys}
}

// Installer implements rolloutweb.Installers: the one universal macOS
// package; Windows waits for its signed installer (plan 5).
func (p rolloutInstallers) Installer(goos, arch string) (rolloutweb.Installer, bool) {
	if goos != "darwin" || arch != "universal" {
		return rolloutweb.Installer{}, false
	}
	return rolloutweb.Installer{Name: agentdist.MacPackage, Open: func() (fs.File, error) { return p.fsys.Open(agentdist.MacPackage) }}, true
}
