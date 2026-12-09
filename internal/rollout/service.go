// Package rollout lets an organization's staff enrol their own notebooks
// and desktops through a link (backlog 3.137b, spec 2026-11-28 agent
// rollout link, plan docs/superpowers/plans/2026-11-30-rollout-links-
// 3.137b.md).
//
// A person with hosts.write creates a rollout link: a public page whose
// "Connect this device" mints a short-lived single-use pairing code. The
// agent exchanges the code (Preview, then Exchange) for an ordinary
// single-use agent enrolment token bound to the link, and enrols through
// the unchanged gRPC Enroll. The claim hands such a token back here
// (EnrolDevice), which creates the device as a client host: monitored at
// once, or waiting until a person with devices.approve approves or rejects
// it.
//
// The package knows the agent registry, the hosts service and the stream
// registry only through ports, wired in internal/app.
package rollout

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/clock"
)

// Sentinel errors the transports map.
var (
	ErrNotFound     = errors.New("not found")
	ErrInvalidInput = errors.New("invalid input")
	// ErrRefused is every public refusal alike: an unknown, malformed,
	// expired, revoked or full link, an unknown, used or expired pairing
	// code, or rollout being unavailable. The caller cannot tell which
	// (plan R9, R4).
	ErrRefused = errors.New("refused")
	// ErrUnavailable refuses creating a link while rollout cannot work
	// on this manager (plan R5); Status says why.
	ErrUnavailable = errors.New("rollout is not available on this manager")
	// ErrNameTaken is a device name another host took between the free
	// name's read and the create (a concurrent claim).
	ErrNameTaken = errors.New("host name already in use")
)

// Lifetimes of the pairing code and of the enrolment token an exchange
// mints (plan R3).
const (
	PairingTTL = 10 * time.Minute
	TokenTTL   = 15 * time.Minute
)

// Endpoint is where devices reach this manager: the rollout base URL the
// links are built with and the agent address enrolled agents dial.
type Endpoint struct {
	// BaseURL is PULSIX_ROLLOUT_PUBLIC_URL, else PULSIX_PUBLIC_URL,
	// without a trailing slash.
	BaseURL string
	// AgentAddress is the host:port agents dial (PULSIX_GRPC_PUBLIC_ADDR);
	// empty while the agent endpoint is disabled.
	AgentAddress string
	// ServerName is the name on the agent endpoint's certificate
	// (PULSIX_GRPC_SERVER_NAME, else the listener's host); the pairing
	// answers carry it when it differs from AgentAddress's host (3.137c
	// R10), the way the install command passes it.
	ServerName string
	// Separate reports that PULSIX_ROLLOUT_LISTEN serves the rollout
	// routes, not the main listener.
	Separate bool
	// Installers reports that a signed installer is wired for the rollout
	// page to offer (plan 4). Without one rollout is unavailable: no
	// unsigned file is ever offered to end users (the spec's anti-goal,
	// fix round 1 finding 2).
	Installers bool
}

// Unavailable reasons Status reports.
const (
	ReasonNoBaseURL       = "no_public_url"
	ReasonNotHTTPS        = "not_https"
	ReasonNoAgentEndpoint = "no_agent_endpoint"
	ReasonNoInstaller     = "no_installer"
)

// reasonText explains an unavailable reason in the 409 a link creation
// gets.
var reasonText = map[string]string{
	ReasonNoBaseURL:       "the manager has no public address (PULSIX_PUBLIC_URL or PULSIX_ROLLOUT_PUBLIC_URL)",
	ReasonNotHTTPS:        "the rollout address is not https",
	ReasonNoAgentEndpoint: "the agent endpoint (PULSIX_GRPC_LISTEN) is switched off",
	ReasonNoInstaller:     "no signed installer ships with this release yet; rollout links become available once it does",
}

// Status is whether rollout works on this manager and why not.
type Status struct {
	Available bool
	Reason    string
	BaseURL   string
	Separate  bool
}

// StatusOf judges an endpoint (plan R5): the base URL must be https, or
// http on a loopback host, the agent endpoint must be on, and a signed
// installer must be wired (fix round 1, finding 2).
func StatusOf(e Endpoint) Status {
	st := Status{BaseURL: e.BaseURL, Separate: e.Separate}
	switch {
	case e.BaseURL == "":
		st.Reason = ReasonNoBaseURL
	case !SecureBaseURL(e.BaseURL):
		st.Reason = ReasonNotHTTPS
	case e.AgentAddress == "":
		st.Reason = ReasonNoAgentEndpoint
	case !e.Installers:
		st.Reason = ReasonNoInstaller
	default:
		st.Available = true
	}
	return st
}

// SecureBaseURL reports whether raw is an https URL, or an http URL on a
// loopback host (development and tests).
func SecureBaseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return false
	}
	if u.Scheme == "https" {
		return true
	}
	if u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.IsLoopback()
}

// TokenMinter mints the single-use agent enrolment token an exchange hands
// out, bound to the link (agents.Service). It runs on the exchange's
// transaction-bound context.
type TokenMinter interface {
	MintRolloutToken(ctx context.Context, orgID, linkID, zoneID uuid.UUID, expiresAt time.Time) (string, error)
}

// CAPinner is the manager CA's fingerprint, which the pairing calls and the
// agent URL carry (the pin the enrolment token carries too).
type CAPinner interface {
	CAPin() [32]byte
}

// Hosts is the slice of the hosts service the devices need: create a
// device's host (a client, unmanaged, with the link's tags) and turn its
// monitoring on, and delete a rejected one. Each runs on the caller's
// transaction-bound context. CreateDeviceHost reports a taken name as
// ErrNameTaken.
type Hosts interface {
	CreateDeviceHost(ctx context.Context, orgID, zoneID uuid.UUID, name string, tags []Tag, monitored bool) (uuid.UUID, error)
	SetMonitored(ctx context.Context, orgID, hostID uuid.UUID) error
	DeleteHost(ctx context.Context, orgID, hostID uuid.UUID) error
}

// StreamCutter ends a host's open agent streams (agentapi's registry),
// after a rejection committed.
type StreamCutter interface {
	CloseHost(hostID uuid.UUID) int
}

// Service manages links, pairing and devices.
type Service struct {
	store    Store
	minter   TokenMinter
	ca       CAPinner
	hosts    Hosts
	streams  StreamCutter
	endpoint Endpoint
	key      [32]byte
	now      func() time.Time
	rand     io.Reader
}

// Option configures a Service.
type Option func(*Service)

// WithClock injects the clock.
// A nil clock, or one that returns the zero time, panics (clock.Checked).
func WithClock(now func() time.Time) Option {
	now = clock.Checked("rollout", now)
	return func(s *Service) { s.now = now }
}

// WithRand injects the entropy source for ids and codes.
func WithRand(r io.Reader) Option { return func(s *Service) { s.rand = r } }

// WithStreams wires the stream cutter a rejection uses.
func WithStreams(c StreamCutter) Option { return func(s *Service) { s.streams = c } }

// NewService wires the service. masterKey derives the link URLs' MAC key
// (plan R2).
func NewService(store Store, minter TokenMinter, ca CAPinner, hosts Hosts, endpoint Endpoint, masterKey [32]byte, opts ...Option) *Service {
	endpoint.BaseURL = strings.TrimRight(endpoint.BaseURL, "/")
	s := &Service{store: store, minter: minter, ca: ca, hosts: hosts, endpoint: endpoint, key: linkKey(masterKey), now: time.Now, rand: rand.Reader}
	for _, o := range opts {
		o(s)
	}
	return s
}

// Status is whether rollout works on this manager.
func (s *Service) Status() Status { return StatusOf(s.endpoint) }

// managerHost is the rollout base URL's host (with its port when it names
// one), which the agent's confirmation names.
func (s *Service) managerHost() string {
	u, err := url.Parse(s.endpoint.BaseURL)
	if err != nil {
		return ""
	}
	return u.Host
}

// serverName is the certificate name a paired agent must verify, "" when
// it is the agent address's own host.
func (s *Service) serverName() string {
	name := s.endpoint.ServerName
	host, _, err := net.SplitHostPort(s.endpoint.AgentAddress)
	if name == "" || (err == nil && strings.EqualFold(name, host)) {
		return ""
	}
	return name
}
