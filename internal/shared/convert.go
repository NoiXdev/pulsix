package shared

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/repos"
)

// This file turns an organization's own repository into a shared one and
// back (backlog 2.149, plan docs/superpowers/plans/2026-11-28-repo-to-
// shared-2.149.md). The forward direction keeps the row's id, so nothing
// hanging off it is repointed; the reverse is allowed only while no other
// organization uses its projection.

// ErrAlreadyShared means the repository is already a projection of a
// shared repository, so it cannot be made shared again.
var ErrAlreadyShared = errors.New("repository is already a projection of a shared repository")

// OrgRepo is one git_repos row as the conversion sees it.
type OrgRepo struct {
	ID           uuid.UUID
	OrgID        uuid.UUID
	Name         string
	URL          string
	Branch       string
	Subpath      string
	SharedRepoID *uuid.UUID
}

// ProjectionUsage is one organization's projection of a definition and
// what inside that organization uses it (plan ruling R5). Configured
// (a credential or vault identity bound) is information, not usage.
type ProjectionUsage struct {
	RepoID     uuid.UUID
	OrgID      uuid.UUID
	Configured bool
	Playbook   bool
	Template   bool
	Schedule   bool
	Run        bool
	Trigger    bool
}

// Usage reason codes, in the order Reasons lists them. The API passes them
// through and the SPA words them.
const (
	UsageJobTemplate = "job_template"
	UsageSchedule    = "schedule"
	UsageRun         = "run"
	UsageJobTrigger  = "job_trigger"
	UsagePlaybook    = "playbook"
)

// Reasons lists what uses the projection, as usage codes; empty when
// nothing does. A playbook is named only when no template on it is, since
// a template already implies one.
func (u ProjectionUsage) Reasons() []string {
	var out []string
	if u.Template {
		out = append(out, UsageJobTemplate)
	}
	if u.Schedule {
		out = append(out, UsageSchedule)
	}
	if u.Run {
		out = append(out, UsageRun)
	}
	if u.Trigger {
		out = append(out, UsageJobTrigger)
	}
	if u.Playbook && !u.Template {
		out = append(out, UsagePlaybook)
	}
	return out
}

// Used reports whether anything in the organization uses the projection.
func (u ProjectionUsage) Used() bool {
	return u.Playbook || u.Template || u.Schedule || u.Run || u.Trigger
}

// UsageBlockers returns the projections, other than target's, that some
// organization uses: what stops the repository from going to target.
func UsageBlockers(usage []ProjectionUsage, target uuid.UUID) []ProjectionUsage {
	var out []ProjectionUsage
	for _, u := range usage {
		if u.OrgID != target && u.Used() {
			out = append(out, u)
		}
	}
	return out
}

// UsedElsewhereError refuses "Make organization-only" while other
// organizations use their projection, naming each with its reasons.
// errors.Is(err, ErrInUse) is true.
type UsedElsewhereError struct {
	Orgs []ProjectionUsage
}

func (e *UsedElsewhereError) Error() string {
	return fmt.Sprintf("the shared repository is used by %d other organization(s)", len(e.Orgs))
}

// Unwrap makes errors.Is(err, ErrInUse) true.
func (e *UsedElsewhereError) Unwrap() error { return ErrInUse }

// SameRepoURL reports whether two repository addresses name the same
// repository (plan ruling R2): the host (case-insensitive, port included)
// and the path agree, ignoring the scheme, user info, a trailing "/" and a
// trailing ".git", so an https and an scp-style address of one repository
// match. It is information for the admin only; nothing acts on it.
func SameRepoURL(a, b string) bool {
	ka, kb := repoURLKey(a), repoURLKey(b)
	return ka != "" && ka == kb
}

// repoURLKey is the host/path form SameRepoURL compares; "" when raw has
// no recognisable host.
func repoURLKey(raw string) string {
	s := strings.TrimSpace(raw)
	var host, path string
	if i := strings.Index(s, "://"); i >= 0 {
		rest := s[i+len("://"):]
		authority, p, _ := strings.Cut(rest, "/")
		if at := strings.LastIndex(authority, "@"); at >= 0 {
			authority = authority[at+1:]
		}
		host, path = authority, p
	} else {
		if at := strings.Index(s, "@"); at > 0 && !strings.Contains(s[:at], "/") {
			s = s[at+1:]
		}
		h, p, ok := strings.Cut(s, ":")
		if !ok {
			return ""
		}
		host, path = h, p
	}
	if host == "" {
		return ""
	}
	path = strings.Trim(path, "/")
	path = strings.TrimSuffix(path, ".git")
	path = strings.TrimRight(path, "/")
	return strings.ToLower(host) + "/" + path
}

// shareable refuses a repository that cannot become a shared definition
// as it is (plan ruling R10): one that is already a projection, one whose
// URL embeds a credential (sharing it would hand the secret to every
// organization) or breaks the URL form rules, and one with a subpath the
// repository rules refuse.
func shareable(r OrgRepo) error {
	if r.SharedRepoID != nil {
		return ErrAlreadyShared
	}
	if reason, _ := repos.URLProblem(r.URL); reason != "" {
		return fmt.Errorf("%w: %s; change the repository's URL first", ErrInvalidInput, reason)
	}
	sub, err := repos.CanonicalSubpath(r.Subpath)
	if err != nil || sub != r.Subpath {
		return fmt.Errorf("%w: invalid subpath: %s; change the repository's subpath first", ErrInvalidInput, repos.SubpathRule)
	}
	return nil
}

// SharePreview is what "Make shared" would do, for the confirmation.
type SharePreview struct {
	Repo OrgRepo
	// Projections is how many other organizations get a projection.
	Projections int
	// NameTakenBy are the organizations with their own repository of the
	// same name: they block the conversion (plan ruling R1).
	NameTakenBy []uuid.UUID
	// SameURL are the organizations with their own repository at the same
	// address: information only, those repositories stay (ruling R2).
	SameURL []uuid.UUID
}

// UnsharePreview is what "Make organization-only" would find, for the
// confirmation: the definition (with its origin), the template
// definitions that block it outright, and every organization's projection
// with its usage. Which projections block depends on the target the admin
// picks (UsageBlockers).
type UnsharePreview struct {
	Definition RepoDefinition
	Templates  []string
	Usage      []ProjectionUsage
}

// ConversionStore holds the primitives Converter composes. Every method
// but InInstanceTx must be called with the context InInstanceTx passes to
// its function: one transaction, no organization bound (so every
// organization's git_repos rows are visible), the locks taken by the Lock
// methods held until it ends.
type ConversionStore interface {
	InInstanceTx(ctx context.Context, fn func(ctx context.Context) error) error
	// LockOrgRepo reads and locks one organization's repository;
	// ErrNotFound when it does not exist. GetOrgRepo reads it without a
	// lock (the preview).
	LockOrgRepo(ctx context.Context, orgID, repoID uuid.UUID) (OrgRepo, error)
	GetOrgRepo(ctx context.Context, orgID, repoID uuid.UUID) (OrgRepo, error)
	// ListReposExcept returns every repository of every organization but
	// excludeID (Branch and Subpath left empty).
	ListReposExcept(ctx context.Context, excludeID uuid.UUID) ([]OrgRepo, error)
	ListOrganizationIDs(ctx context.Context) ([]uuid.UUID, error)
	// CreateDefinition inserts def with its origin; ErrNameTaken when
	// another definition has its name.
	CreateDefinition(ctx context.Context, def RepoDefinition) (RepoDefinition, error)
	// LinkProjection marks orgID's repository repoID as its projection of
	// defID; ErrAlreadyShared when it is already a projection.
	LinkProjection(ctx context.Context, orgID, repoID, defID uuid.UUID) error
	// ProjectIntoOrgs inserts one projection of def into each of orgIDs,
	// without a credential; ErrNameTaken on a name already taken there.
	ProjectIntoOrgs(ctx context.Context, def RepoDefinition, orgIDs []uuid.UUID) error
	// LockDefinition reads and locks a definition; ErrNotFound.
	// GetDefinition reads it without a lock (the preview).
	LockDefinition(ctx context.Context, id uuid.UUID) (RepoDefinition, error)
	GetDefinition(ctx context.Context, id uuid.UUID) (RepoDefinition, error)
	// DefinitionTemplateNames lists the template definitions resolving
	// against the shared repository id.
	DefinitionTemplateNames(ctx context.Context, id uuid.UUID) ([]string, error)
	// LockProjections locks every projection of defID until the
	// transaction ends: a playbook or trigger insert referencing one waits
	// for the decision.
	LockProjections(ctx context.Context, defID uuid.UUID) error
	// ProjectionUsage reads every projection of defID with its usage,
	// ordered by organization, in a statement of its own — after
	// LockProjections, so it sees what committed while the lock was
	// awaited.
	ProjectionUsage(ctx context.Context, defID uuid.UUID) ([]ProjectionUsage, error)
	// DeleteProjection removes orgID's projection of defID; *InUseError
	// when something still references it.
	DeleteProjection(ctx context.Context, orgID, defID uuid.UUID) error
	// UnlinkProjection turns orgID's projection of defID back into its own
	// repository and returns its id; ErrNotFound when it has none.
	UnlinkProjection(ctx context.Context, orgID, defID uuid.UUID) (uuid.UUID, error)
	// DeleteDefinition removes the definition row; ErrNotFound.
	DeleteDefinition(ctx context.Context, id uuid.UUID) error
}

// Converter makes an organization's repository shared and back. Like
// Service, it takes Principal.InstanceAdmin as decided by its caller.
type Converter struct {
	store ConversionStore
	newID func() uuid.UUID
}

// NewConverter wires the store. newID may be nil (uuid v7).
func NewConverter(store ConversionStore, newID func() uuid.UUID) *Converter {
	if newID == nil {
		newID = func() uuid.UUID { return uuid.Must(uuid.NewV7()) }
	}
	return &Converter{store: store, newID: newID}
}

// PreviewShare reports what Share would do, or why it is refused. It only
// reads, and takes no lock.
func (c *Converter) PreviewShare(ctx context.Context, orgID, repoID uuid.UUID) (SharePreview, error) {
	var p SharePreview
	err := c.store.InInstanceTx(ctx, func(ctx context.Context) error {
		var err error
		p, _, err = c.planShare(ctx, orgID, repoID, false)
		return err
	})
	return p, err
}

// planShare reads what Share needs and judges it: the preview, and every
// organization but the origin, in id order. lock takes the row lock Share
// needs; the preview reads without it.
func (c *Converter) planShare(ctx context.Context, orgID, repoID uuid.UUID, lock bool) (SharePreview, []uuid.UUID, error) {
	read := c.store.GetOrgRepo
	if lock {
		read = c.store.LockOrgRepo
	}
	r, err := read(ctx, orgID, repoID)
	if err != nil {
		return SharePreview{}, nil, err
	}
	if err := shareable(r); err != nil {
		return SharePreview{}, nil, err
	}
	others, err := c.store.ListReposExcept(ctx, repoID)
	if err != nil {
		return SharePreview{}, nil, err
	}
	orgs, err := c.store.ListOrganizationIDs(ctx)
	if err != nil {
		return SharePreview{}, nil, err
	}
	targets := slices.DeleteFunc(slices.Clone(orgs), func(id uuid.UUID) bool { return id == orgID })
	names := make([]OrgName, len(others))
	var sameURL []uuid.UUID
	for i, o := range others {
		names[i] = OrgName{OrgID: o.OrgID, Name: o.Name}
		if o.OrgID != orgID && o.SharedRepoID == nil && SameRepoURL(o.URL, r.URL) && !slices.Contains(sameURL, o.OrgID) {
			sameURL = append(sameURL, o.OrgID)
		}
	}
	return SharePreview{
		Repo: r, Projections: len(targets),
		NameTakenBy: CollidingOrgs(names, r.Name), SameURL: sameURL,
	}, targets, nil
}

// Share turns orgID's own repository repoID into a shared repository (plan
// rulings O1, R1–R11), in one transaction: a definition from the row's
// name, URL, branch and subpath with orgID as origin; the row itself
// becomes orgID's projection (same id, credential and everything else
// kept); every other organization gets a projection without a credential.
// *NameCollisionError when another organization has its own repository of
// that name; ErrAlreadyShared, ErrInvalidInput, ErrNameTaken, ErrNotFound.
func (c *Converter) Share(ctx context.Context, orgID, repoID uuid.UUID) (RepoDefinition, error) {
	var created RepoDefinition
	err := c.store.InInstanceTx(ctx, func(ctx context.Context) error {
		p, targets, err := c.planShare(ctx, orgID, repoID, true)
		if err != nil {
			return err
		}
		if len(p.NameTakenBy) > 0 {
			return &NameCollisionError{Name: p.Repo.Name, Orgs: p.NameTakenBy}
		}
		origin := orgID
		def := RepoDefinition{
			ID: c.newID(), Name: p.Repo.Name, URL: p.Repo.URL, Branch: p.Repo.Branch,
			Subpath: p.Repo.Subpath, OriginOrgID: &origin,
		}
		if created, err = c.store.CreateDefinition(ctx, def); err != nil {
			return err
		}
		if err := c.store.LinkProjection(ctx, orgID, repoID, def.ID); err != nil {
			return err
		}
		return c.store.ProjectIntoOrgs(ctx, def, targets)
	})
	if err != nil {
		return RepoDefinition{}, err
	}
	return created, nil
}

// PreviewUnshare reports the definition, the template definitions that
// block "Make organization-only", and every projection's usage. It only
// reads, and takes no lock.
func (c *Converter) PreviewUnshare(ctx context.Context, defID uuid.UUID) (UnsharePreview, error) {
	var p UnsharePreview
	err := c.store.InInstanceTx(ctx, func(ctx context.Context) error {
		var err error
		p, err = c.readUnshare(ctx, defID, false)
		return err
	})
	return p, err
}

// readUnshare reads what Unshare decides on. With lock, the definition and
// then every projection are locked first and the usage is read after, in a
// statement of its own (2.90's DeleteWithProjections shape): what committed
// while the locks were awaited is seen, and nothing new can reference a
// projection until the transaction ends.
func (c *Converter) readUnshare(ctx context.Context, defID uuid.UUID, lock bool) (UnsharePreview, error) {
	readDef := c.store.GetDefinition
	if lock {
		readDef = c.store.LockDefinition
	}
	def, err := readDef(ctx, defID)
	if err != nil {
		return UnsharePreview{}, err
	}
	tpls, err := c.store.DefinitionTemplateNames(ctx, defID)
	if err != nil {
		return UnsharePreview{}, err
	}
	if lock {
		if err := c.store.LockProjections(ctx, defID); err != nil {
			return UnsharePreview{}, err
		}
	}
	usage, err := c.store.ProjectionUsage(ctx, defID)
	if err != nil {
		return UnsharePreview{}, err
	}
	return UnsharePreview{Definition: def, Templates: tpls, Usage: usage}, nil
}

// UnshareResult is what Unshare did: the definition as it was before it
// was deleted, and the id of the repository the target organization keeps.
type UnshareResult struct {
	Definition RepoDefinition
	RepoID     uuid.UUID
	// Removed are the organizations whose projection was removed, each of
	// which gets an event in its own activity log (fix round 1 ruling R15).
	Removed []uuid.UUID
}

// Unshare turns the shared repository defID into target's own repository
// (plan rulings O2, R4–R6, R11), in one transaction, and returns the
// definition it removed and the repository's id (target's projection,
// kept). Refused with ErrInUse
// while a template definition resolves against it, and with
// *UsedElsewhereError while another organization uses its projection;
// otherwise every other projection is removed, target's projection
// becomes an ordinary repository, and the definition is deleted.
// ErrNotFound when the definition does not exist or target has no
// projection of it.
func (c *Converter) Unshare(ctx context.Context, defID, target uuid.UUID) (UnshareResult, error) {
	var res UnshareResult
	err := c.store.InInstanceTx(ctx, func(ctx context.Context) error {
		p, err := c.readUnshare(ctx, defID, true)
		if err != nil {
			return err
		}
		if len(p.Templates) > 0 {
			return fmt.Errorf("%w: job template definition(s) %s resolve against this shared repository", ErrInUse, quoteAll(p.Templates))
		}
		if !slices.ContainsFunc(p.Usage, func(u ProjectionUsage) bool { return u.OrgID == target }) {
			return fmt.Errorf("%w: the organization has no projection of this shared repository", ErrNotFound)
		}
		if blockers := UsageBlockers(p.Usage, target); len(blockers) > 0 {
			return &UsedElsewhereError{Orgs: blockers}
		}
		for _, u := range p.Usage {
			if u.OrgID == target {
				continue
			}
			if err := c.store.DeleteProjection(ctx, u.OrgID, defID); err != nil {
				return err
			}
			res.Removed = append(res.Removed, u.OrgID)
		}
		res.Definition = p.Definition
		if res.RepoID, err = c.store.UnlinkProjection(ctx, target, defID); err != nil {
			return err
		}
		return c.store.DeleteDefinition(ctx, defID)
	})
	if err != nil {
		return UnshareResult{}, err
	}
	return res, nil
}

func quoteAll(names []string) string {
	q := make([]string, len(names))
	for i, n := range names {
		q[i] = fmt.Sprintf("%q", n)
	}
	return strings.Join(q, ", ")
}
