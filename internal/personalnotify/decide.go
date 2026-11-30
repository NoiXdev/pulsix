package personalnotify

import (
	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/rules"
	"github.com/noixdev/pulsix/internal/tenancy"
)

// Notice is something to tell an organization's members: a row of the
// matrix, what it names and where it links. An alert's notice carries the
// alert (for the told record) and the host its monitoring groups are
// resolved by (uuid.Nil: no group layer).
type Notice struct {
	Event   notifyprefs.Event
	Subject Subject
	Link    string
	AlertID uuid.UUID
	HostID  uuid.UUID
	// ExcludeUser is the one person the notice is not for: a request's
	// requester (fix round 1, F11).
	ExcludeUser uuid.UUID
}

// verdict is what the alert pass does with one alert event.
type verdict int

const (
	// verdictDone: nothing to tell; the event is decided.
	verdictDone verdict = iota
	// verdictHold: an announcement waits for its alert's mute to end.
	verdictHold
	// verdictAnnounce: tell who wants the alert's severity row.
	verdictAnnounce
	// verdictResolve: tell the told persons it resolved.
	verdictResolve
)

// decide is the alert pass's rule (plan R9), pure: a close resolves (to
// the told only, whatever the mute or acknowledgement); an opening, a
// severity rise or the end of a snooze announces the alert unless it is
// closed by now or an acknowledgement still covers its severity
// (alerts.AckCovers: an acknowledgement a rise overtook covers nothing,
// fix round 1, F1), and waits while it is muted; every other event says
// nothing.
func decide(kind alerts.EventKind, a alerts.Alert, muted bool) verdict {
	switch kind {
	case alerts.EventClosed:
		return verdictResolve
	case alerts.EventOpened, alerts.EventSeverityRaised, alerts.EventUnsnoozed:
		if a.ClosedAt != nil || alerts.AckCovers(a) {
			return verdictDone
		}
		if muted {
			return verdictHold
		}
		return verdictAnnounce
	}
	return verdictDone
}

// announces reports whether kind can announce an alert (and so needs the
// mute gate asked).
func announces(kind alerts.EventKind) bool {
	return kind == alerts.EventOpened || kind == alerts.EventSeverityRaised || kind == alerts.EventUnsnoozed
}

// rowOf is the matrix row of an alert's severity.
func rowOf(s rules.State) notifyprefs.Event {
	switch s {
	case rules.StateCrit:
		return notifyprefs.EventAlertCritical
	case rules.StateWarn:
		return notifyprefs.EventAlertWarning
	}
	return notifyprefs.EventAlertUnknown
}

// alertNotice is the notice about a, as event (a severity row or
// resolved): the host or cluster, the check and its item, the severity
// and the link the route follower's messages use (the Alerts page for the
// host, or the cluster's page), never the alert's detail.
func alertNotice(a alerts.AlertWithHost, event notifyprefs.Event) Notice {
	n := Notice{Event: event, AlertID: a.ID, HostID: a.Subject.HostID,
		Subject: Subject{Host: a.HostName, Check: a.Subject.CheckKey, Item: a.Subject.Item, Severity: string(a.Severity)}}
	if n.Subject.Host == "" {
		n.Subject.Host = a.ClusterName
	}
	if n.HostID == uuid.Nil {
		n.HostID = a.StandaloneHostID
	}
	if a.Subject.HostID == uuid.Nil && a.Subject.ClusterID != uuid.Nil {
		n.Link = "clusters/" + a.Subject.ClusterID.String()
	} else {
		n.Link = "alerts?host=" + a.Subject.HostID.String()
	}
	return n
}

// member is a recipient candidate: an active member with what decides
// which events reach them.
type member struct {
	user   uuid.UUID
	role   tenancy.Role
	extras []tenancy.Permission
}

// fanOut is who gets n by kind, pure (plan R11): members whose role
// allows the event, who were told when told is not nil (a resolve), who
// are not the notice's excluded person, and whose resolved cell of kind is
// on. Every delivery kind asks it with the same decisions (4.44b R3).
func fanOut(n Notice, kind notifyprefs.Kind, members []member, prefs *notifyprefs.Prefs, org uuid.UUID, groups []notifyprefs.GroupRef, told map[uuid.UUID]bool) []uuid.UUID {
	var out []uuid.UUID
	c := notifyprefs.Cell{Event: n.Event, Kind: kind}
	for _, m := range members {
		if !notifyprefs.Allowed(n.Event, m.role, m.extras) {
			continue
		}
		if told != nil && !told[m.user] {
			continue
		}
		if m.user == n.ExcludeUser {
			continue
		}
		if on, _ := prefs.Effective(m.user, org, groups, c); on {
			out = append(out, m.user)
		}
	}
	return out
}
