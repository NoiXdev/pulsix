// Package app wires every Pulsix manager dependency into a single
// http.Handler. It exists so cmd/manager/main.go can stay a thin
// entry point (parse config, build the app, run an http.Server, shut down
// on SIGTERM) while the wiring itself — and the row-level-security guard
// that makes it safe — lives somewhere scripts/coverage-gate.sh actually
// measures; cmd/... is excluded from the coverage floor precisely because
// it is expected to carry no logic worth testing.
package app

import (
	"context"
	"crypto/rand"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"

	"github.com/noixdev/pulsix/internal/accounts"
	"github.com/noixdev/pulsix/internal/agentapi"
	"github.com/noixdev/pulsix/internal/agentdist"
	"github.com/noixdev/pulsix/internal/agentenroll"
	"github.com/noixdev/pulsix/internal/agents"
	"github.com/noixdev/pulsix/internal/alertroutes"
	"github.com/noixdev/pulsix/internal/alerts"
	"github.com/noixdev/pulsix/internal/api"
	"github.com/noixdev/pulsix/internal/assistant"
	"github.com/noixdev/pulsix/internal/audit"
	"github.com/noixdev/pulsix/internal/auth"
	"github.com/noixdev/pulsix/internal/backup"
	"github.com/noixdev/pulsix/internal/browserpush"
	"github.com/noixdev/pulsix/internal/ca"
	"github.com/noixdev/pulsix/internal/calendar"
	"github.com/noixdev/pulsix/internal/chain"
	"github.com/noixdev/pulsix/internal/checks"
	"github.com/noixdev/pulsix/internal/clientip"
	"github.com/noixdev/pulsix/internal/clock"
	"github.com/noixdev/pulsix/internal/config"
	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/crypto"
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/db/gen"
	"github.com/noixdev/pulsix/internal/devicenotify"
	"github.com/noixdev/pulsix/internal/grpcsrv"
	"github.com/noixdev/pulsix/internal/hosts"
	"github.com/noixdev/pulsix/internal/inventory"
	"github.com/noixdev/pulsix/internal/items"
	"github.com/noixdev/pulsix/internal/jobs"
	"github.com/noixdev/pulsix/internal/mail"
	"github.com/noixdev/pulsix/internal/maintenance"
	"github.com/noixdev/pulsix/internal/monitorsettings"
	"github.com/noixdev/pulsix/internal/notify"
	"github.com/noixdev/pulsix/internal/notify/presets"
	"github.com/noixdev/pulsix/internal/notifyprefs"
	"github.com/noixdev/pulsix/internal/oncall"
	"github.com/noixdev/pulsix/internal/orgsecrets"
	"github.com/noixdev/pulsix/internal/outbound"
	"github.com/noixdev/pulsix/internal/personalnotify"
	"github.com/noixdev/pulsix/internal/personaltokens"
	"github.com/noixdev/pulsix/internal/playbooks"
	"github.com/noixdev/pulsix/internal/preferences"
	"github.com/noixdev/pulsix/internal/probes"
	"github.com/noixdev/pulsix/internal/repos"
	"github.com/noixdev/pulsix/internal/requestnotify"
	"github.com/noixdev/pulsix/internal/rollout"
	"github.com/noixdev/pulsix/internal/rolloutweb"
	"github.com/noixdev/pulsix/internal/rules"
	"github.com/noixdev/pulsix/internal/runrequests"
	"github.com/noixdev/pulsix/internal/schedule"
	"github.com/noixdev/pulsix/internal/schedules"
	"github.com/noixdev/pulsix/internal/screenlock"
	"github.com/noixdev/pulsix/internal/secretshadow"
	"github.com/noixdev/pulsix/internal/setup"
	"github.com/noixdev/pulsix/internal/shared"
	"github.com/noixdev/pulsix/internal/sshconf"
	"github.com/noixdev/pulsix/internal/statuspages"
	"github.com/noixdev/pulsix/internal/statussubs"
	"github.com/noixdev/pulsix/internal/statusweb"
	"github.com/noixdev/pulsix/internal/templates"
	"github.com/noixdev/pulsix/internal/tenancy"
	"github.com/noixdev/pulsix/internal/triggers"
	"github.com/noixdev/pulsix/internal/virt"
	"github.com/noixdev/pulsix/internal/webpush"
	"github.com/noixdev/pulsix/internal/workers"
)

// appRole is the least-privilege PostgreSQL role every request is served
// through — see assertCannotBypassRLS's own doc comment for why this
// matters and how it is verified, not merely assumed.
const appRole = "pulsix_app"

// lockSessions caps the pool the advisory lockers hold their sessions on
// (backlog 3.92): one per locker (re-test, item expiry, virtualization
// sweep, retention purge, auth reaper, invite reaper, personal reaper,
// probe runner, backup, status history roll-up, status domain round, status
// subscription round) — one for the worker
// revocation watcher's LISTEN session (backlog 2.54), plus headroom
// for the next one. A locker that finds it full waits for a lock session, never for one
// the work it locks needs, so the cap bounds the connections the lockers
// use and cannot deadlock them.
const lockSessions = 12

// App is a fully wired manager: an http.Handler, the optional worker gRPC
// server (nil unless cfg.GRPCListen was set), plus what main.go needs to
// shut both down cleanly.
type App struct {
	Handler    http.Handler
	GRPC       *grpc.Server
	GRPCListen string
	// RolloutHandler serves the rollout links' public routes on the
	// separate listener (cfg.RolloutListen, backlog 3.137b); nil when that
	// listener is not set and the main Handler serves them.
	RolloutHandler http.Handler
	// StatusHandler serves the status pages on their own listener
	// (cfg.StatusListen, plan 5A-2); nil when that listener is not set
	// and the main Handler serves them.
	StatusHandler http.Handler
	db            *db.DB
	// locks is the pool the advisory lockers hold their sessions on, apart
	// from db so a held lock never takes a connection its own work needs
	// (backlog 3.92). Close closes it after every loop has stopped.
	locks *db.DB
	// stopReaper, stopRetest and stopTicker stop the job queue's reaper,
	// the connection re-test scheduler and the schedule ticker, each
	// waiting until its goroutine has returned (startLoop); Close calls
	// them before it closes the pool.
	stopReaper func()
	stopRetest func()
	stopTicker func()
	// stopSettle stops the webhook settle ticker (backlog 2.137), waiting
	// for a batch in flight.
	stopSettle func()
	// stopChain stops the follow-up starter (job chaining), waiting for a
	// batch in flight.
	stopChain func()
	// stopRunRequests stops the run request sweep (sync_first) and the
	// run request notifier (backlog 2.117), waiting for a pass in flight.
	stopRunRequests func()
	// stopAuthReaper stops the expired-ceremony and expired-session reaper
	// (backlog 1.21), waiting until its goroutine has returned.
	stopAuthReaper func()
	// stopInviteReaper stops the stale-invitation purge (backlog 3.128),
	// waiting until its goroutine has returned.
	stopInviteReaper func()
	// stopItemExpiry stops the item expiry loop (backlog 3.12b).
	stopItemExpiry func()
	// stopVirtSweep stops the virtualization sweep (backlog 3.133).
	stopVirtSweep func()
	// stopRetentionPurge stops the per-organization retention purge
	// (backlog 3.15).
	stopRetentionPurge func()
	// stopStatusRollup stops the status pages' history roll-up (plan
	// 5A-2).
	stopStatusRollup func()
	// stopStatusDomains stops the custom domains' re-check round (plan
	// 5C-2).
	stopStatusDomains func()
	// stopStatusSubs stops the subscriptions' fan-out round and their
	// mail dispatcher (plan 5C-3).
	stopStatusSubs func()
	// stopDispatch stops the notification dispatcher (spec 2026-09-18
	// §5), waiting for a batch in flight.
	stopDispatch func()
	// stopDigest stops the weekly digest ticker.
	stopDigest func()
	// stopEval stops the rule evaluation ticker (v0.3b-2), waiting for a
	// batch in flight — so Close never closes the pool under an
	// evaluation that is still writing states.
	stopEval func()
	// stopAlertNotify stops the alert follower (v0.4b). Like every other
	// loop here it cancels and then waits for the goroutine to return
	// (startLoop), but what that wait buys is narrower than it looks: the
	// tick runs on the very context startLoop cancelled, so a tick in
	// flight does not get to finish — its tx.Commit(ctx) fails on the
	// cancelled context and the deferred rollback (on a context without
	// cancel) undoes the whole tick.
	//
	// That is safe, and it is the design's own "Failure ends at the
	// enqueue": the tick's ledger decisions and its outbox rows share one
	// transaction, so they roll back together. Nothing was recorded as
	// decided, so the forward pass's anti-join still finds exactly those
	// events on the next manager's next tick. The wait is therefore for
	// the goroutine, not for the commit — it keeps Close from closing the
	// pool under a transaction that is still being written, which is why
	// the loop must be stopped before a.db.Close() below, not why no
	// alert is lost.
	stopAlertNotify func()
	// stopEmbedded cancels the embedded worker's goroutine (nil unless
	// cfg.EmbeddedWorker was set); Close calls it.
	stopEmbedded func()
	// stopRevocations stops the worker revocation watcher (backlog 2.54;
	// nil without the worker endpoint), closing its LISTEN session before
	// the lock pool closes.
	stopRevocations func()
	// backups runs scheduled and manual backups (backlog 7.2);
	// stopBackupTicker stops its schedule. Close stops the ticker, then the
	// service, which waits for a manual backup still running.
	backups          *backup.Service
	stopBackupTicker func()
	// stopProbes stops the synthetic-check probe runner (backlog 3.13),
	// waiting for the probes in flight (whose results it discards) and
	// releasing its advisory lock.
	stopProbes func()
	// items is the discovery and decisions service (v0.3b-3). The same
	// instance also backs api.Deps.Items (registerItemRoutes); this field
	// itself is kept only because nothing else in this package needs to
	// read it back out of App.
	items *items.Service
	// background is the account service's work that outlives a request:
	// the reset links an accepted forgot-password request still has to
	// mail. Close waits for it, bounded by backgroundDrainTimeout, once the
	// HTTP server has drained and before the pool closes.
	background interface {
		Shutdown(ctx context.Context) error
	}
}

// backgroundDrainTimeout bounds how long Close waits for background work
// (App.background): as long as the HTTP server's own drain may take. A
// package var so a test can shrink it.
var backgroundDrainTimeout = 10 * time.Second

// Close releases the application's database pool and stops the reaper. It
// does not touch the migration pool Build opens: that one is already closed
// before Build returns, successfully or not — see Build's own comment on
// why.
//
// It first waits for the background work requests left behind
// (App.background), bounded by backgroundDrainTimeout. That must come
// after the HTTP server has stopped and drained — cmd/manager defers Close
// until serve has returned, which is after http.Server.Shutdown — so no
// request still adds work, and before the pool closes under it.
func (a *App) Close() {
	if a.background != nil {
		ctx, cancel := context.WithTimeout(context.Background(), backgroundDrainTimeout)
		if err := a.background.Shutdown(ctx); err != nil {
			slog.Warn("background work did not finish before shutdown", "err", err, "timeout", backgroundDrainTimeout)
		}
		cancel()
	}
	if a.stopReaper != nil {
		a.stopReaper()
	}
	if a.stopRetest != nil {
		a.stopRetest()
	}
	if a.stopVirtSweep != nil {
		a.stopVirtSweep()
	}
	if a.stopItemExpiry != nil {
		a.stopItemExpiry()
	}
	if a.stopRetentionPurge != nil {
		a.stopRetentionPurge()
	}
	if a.stopStatusRollup != nil {
		a.stopStatusRollup()
	}
	if a.stopStatusDomains != nil {
		a.stopStatusDomains()
	}
	if a.stopStatusSubs != nil {
		a.stopStatusSubs()
	}
	if a.stopAuthReaper != nil {
		a.stopAuthReaper()
	}
	if a.stopInviteReaper != nil {
		a.stopInviteReaper()
	}
	if a.stopTicker != nil {
		a.stopTicker()
	}
	if a.stopSettle != nil {
		a.stopSettle()
	}
	if a.stopChain != nil {
		a.stopChain()
	}
	if a.stopRunRequests != nil {
		a.stopRunRequests()
	}
	if a.stopDispatch != nil {
		a.stopDispatch()
	}
	if a.stopDigest != nil {
		a.stopDigest()
	}
	if a.stopEval != nil {
		a.stopEval()
	}
	if a.stopAlertNotify != nil {
		a.stopAlertNotify()
	}
	if a.stopProbes != nil {
		a.stopProbes()
	}
	if a.stopEmbedded != nil {
		a.stopEmbedded()
	}
	if a.stopRevocations != nil {
		a.stopRevocations()
	}
	if a.stopBackupTicker != nil {
		a.stopBackupTicker()
	}
	if a.backups != nil {
		a.backups.Stop()
	}
	if a.locks != nil {
		a.locks.Close()
	}
	a.db.Close()
}

// Build constructs every dependency in order — database (running
// migrations, then reopening as the least-privilege role and verifying it
// really cannot bypass row-level security), the master-key box, sessions,
// every service, and finally the API handler — and returns a ready-to-serve
// App. It is the one place production wiring happens; cmd/manager/main.go
// only calls it.
func Build(ctx context.Context, cfg config.Config, opts ...Option) (*App, error) {
	o := buildOptions{scheduleNow: time.Now, triggerNow: time.Now}
	for _, opt := range opts {
		opt(&o)
	}
	// Migrations need DDL privileges appRole does not have, so they run
	// through the plain superuser/owner connection named by
	// cfg.DatabaseURL. That connection is closed as soon as migrations are
	// done — nothing else in this function, or in the App it returns, ever
	// uses it — precisely so that a bug anywhere downstream can never
	// accidentally query through a connection RLS does not apply to.
	//
	// Every session a manager opens, this one included, carries the
	// application_name pulsix-manager: restore recognizes a running manager
	// by it and refuses to replace the database under one.
	dbURL, err := db.WithApplicationName(cfg.DatabaseURL, managerApplicationName)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	migrationDB, err := db.Open(ctx, dbURL)
	if err != nil {
		return nil, fmt.Errorf("open migration database connection: %w", err)
	}
	// A database migrated by a newer Pulsix is refused before anything runs
	// against it: goose would silently skip it (backlog 7.3).
	if err := migrationDB.CheckSchemaNotNewer(ctx); err != nil {
		migrationDB.Close()
		return nil, err
	}
	migrateErr := migrationDB.Migrate(ctx)
	// The measurement retention (backlog 3.15): both hypertables' retention
	// policy follows PULSIX_SAMPLE_RETENTION. Replacing a policy needs the
	// hypertables' owner, so it runs here on the migration connection before
	// it closes; it changes nothing when the value is unchanged and is
	// serialized across managers starting together (checks.RetentionSync).
	var retentionErr error
	if migrateErr == nil {
		retentionErr = checks.NewRetentionSync(checks.NewRetentionPolicySQLStore(migrationDB), slog.Default()).
			Sync(ctx, cfg.RetentionMaxDays())
	}
	migrationDB.Close()
	if migrateErr != nil {
		return nil, fmt.Errorf("run migrations: %w", migrateErr)
	}
	if retentionErr != nil {
		return nil, retentionErr
	}

	// Every request from here on is served through appRole instead: its
	// AfterConnect hook issues SET ROLE on every pooled connection, which
	// is what actually makes the row-level security policies from Task 4
	// onward apply at all (see db.OpenAsRole's own doc comment — the login
	// role in cfg.DatabaseURL may be a superuser or the schema owner, both
	// of which bypass RLS unconditionally, FORCE ROW LEVEL SECURITY or
	// not).
	appDB, err := db.OpenAsRole(ctx, dbURL, appRole)
	if err != nil {
		return nil, fmt.Errorf("open application database connection: %w", err)
	}
	if err := assertCannotBypassRLS(ctx, appDB); err != nil {
		appDB.Close()
		return nil, err
	}

	box := crypto.NewBox(cfg.MasterKey)
	// Every store is built on appDB itself — never on appDB.Pool() — so each
	// statement runs inside whatever organization the request context binds
	// (db.WithOrgScope, set for every org-scoped route by the API's
	// orgScopeMiddleware). That is what makes the org_isolation policies
	// enforce the tenant boundary independently of each query's own WHERE
	// clause; the store constructors taking *db.DB rather than a pool or a
	// *gen.Queries is what keeps a future store from being wired past it.
	q := gen.New(appDB)
	sessions := auth.NewSessions(q, time.Now)

	totp := auth.NewTOTP(auth.NewSQLTOTPStore(appDB), box, "Pulsix", time.Now)
	passkeys, err := auth.NewPasskeys(auth.NewSQLPasskeyStore(q), auth.NewSQLStore(q), sessions, appDB, cfg.RPID(), "Pulsix", cfg.Origin(), time.Now)
	if err != nil {
		appDB.Close()
		return nil, fmt.Errorf("build passkey service: %w", err)
	}
	// Finishing a second factor writes the credential and the session
	// upgrade together or not at all, and only on a session that is still
	// live (backlogs 1.26, 7.109).
	enrolment := auth.NewEnrolment(totp, passkeys, sessions, appDB)
	tokens := auth.NewTokens(auth.NewSQLTokenStore(appDB), time.Now)
	// PULSIX_MFA_OPTIONAL (demo and test instances): an account without a
	// second factor signs in with its password alone. The login service,
	// the first-run wizard and the API (Deps.MFAOptional) all follow it.
	authSvc := auth.NewService(auth.NewSQLStore(q), sessions, auth.AnyEnabled(totp, passkeys), time.Now,
		auth.WithOptionalSecondFactor(cfg.MFAOptional))
	if cfg.MFAOptional {
		warnMFAOptional(slog.Default())
	}

	setupToken := setup.Token(cfg.MasterKey)
	setupSvc := setup.NewService(setup.NewSQLStore(appDB), sessions, box, time.Now, setupToken)
	setupSvc.SetSecondFactorOptional(cfg.MFAOptional)
	// While nobody has completed setup, every start logs the token the
	// wizard asks for, so only whoever can read this log can claim a
	// fresh instance.
	logSetupToken(ctx, slog.Default(), setupSvc, setupToken, cfg.PublicURL)
	// mail.NewSMTP resolves its settings through setupSvc.LoadSMTP on every
	// call, so a settings change made through PUT /admin/settings/smtp
	// takes effect on the very next send — there is no separate mailer to
	// rebuild or process to restart.
	mailer := mail.NewSMTP(setupSvc.LoadSMTP)
	tenancySvc := tenancy.NewService(tenancy.NewSQLStore(appDB), mailer, cfg.PublicURL, time.Now)
	auditRec := audit.NewRecorder(audit.NewSQLStore(appDB), time.Now)
	// A kind change marks the host due for evaluation (backlog 3.57).
	hostsSvc := hosts.NewService(hosts.NewSQLStore(appDB), time.Now, hosts.WithEvalDirty(rules.NewDirtyMarker(appDB)))
	// The monitoring check pipeline (v0.3b-1): SeedForOrg is wired into the
	// hook right below; WithMatcher/WithHostRoster (checks_ports.go) are
	// what let ResolveHost/ResolveOrg run at all — a Service built without
	// them refuses to resolve (checks.Service's own fail-closed posture),
	// which is why both go in here rather than the later, API-surface task
	// that reads from this same instance.
	// alerts.Service (v0.4a): built here, ahead of checksSvc and api.New, so
	// the same instance backs the API's own read/acknowledge/snooze surface
	// (Deps.Alerts, registerAlertRoutes), the evaluation ticker's required
	// AlertSink and checksSvc's alert closer for forgotten items (backlog
	// 3.12b) — one wire, not three to keep in sync.
	// The two are built together (alerts_checks.go): the check service
	// resolves from inputs cached per organization under its resolve
	// generation (backlog 3.19), and the alert store resolves
	// monitoring-group windows through the same group membership (4.13).
	ac := NewAlertsAndChecks(appDB, hostsSvc, checks.WithProbeWrites(cfg.ProbeWriteMethods))
	alertsSvc, checksStore, checksSvc := ac.Alerts, ac.ChecksStore, ac.Checks
	// Why an alert fired (backlog 3.13b): the executor asks the checks
	// store and service through this port, which is why it is wired only
	// now, after checksSvc — the same post-construction shape as
	// SetNotifyLedger below.
	alertsSvc.SetDetailSource(NewAlertDetails(checksStore, checksSvc), slog.Default())
	// The rule engine's starter set (v0.3b-2, Task 5): rulesSvc needs no
	// host ports of its own — SeedForOrg only ever writes org-scoped rows —
	// so it is built here for the sole purpose of the hook right below,
	// exactly the shape a later task (the API surface) will build its own,
	// separately wired instance from.
	rulesSvc := rules.NewService(rules.NewSQLStore(appDB), rules.WithVantageHosts(NewRulesVantageHosts(hostsSvc)), rules.WithGroupHosts(NewRulesGroupHosts(checksSvc)))
	// The API's own read side onto the evaluator's tables (v0.3b-2 Task
	// 11): a second, separately wired *rules.SQLStore, exactly as the
	// comment above anticipated — cheap to build (it holds nothing but the
	// two query handles), and kept apart from rulesSvc's because
	// rules.StateStore is deliberately the narrower, read-only interface
	// (see its own doc comment).
	ruleStates := rules.NewSQLStore(appDB)
	// Installation-owned repository definitions (v0.2f): sharedSvc needs no
	// org-scoped ports of its own (every method but ProjectInto runs on an
	// unscoped ctx by design — shared.SQLStore's own doc comment). Built
	// here for the organization-created hook right below, exactly the
	// shape rulesSvc above already set: a new organization's own projection
	// of every existing repository definition is what spec decision 4 calls
	// "the same seam rules.SeedForOrg already uses". The same instance also
	// backs api.Deps.Shared (Task 4's instance-admin CRUD over definitions,
	// registerSharedRepoRoutes) — one Service, no Principal or org state of
	// its own to make sharing it across both callers unsafe.
	sharedSvc := shared.NewService(shared.NewSQLStore(appDB), shared.WithProbeWrites(cfg.ProbeWriteMethods))
	// Discovery and item decisions (v0.3b-3): one store, two lifecycles —
	// itemsStore is also what the evaluation ticker's own EvalSQLStore
	// discovers items and resolves decisions through (see evalTicker
	// below), and itemsSvc is the validating, previewing surface wired into
	// the API below (Items, api.Deps).
	itemsStore := items.NewSQLStore(appDB)
	itemsSvc := items.NewService(itemsStore)
	// Every organization gets its "default" zone, its "Linux base" check
	// definitions, its seven-row starter rule set and a projection of every
	// installation-owned repository, job template AND check definition
	// (v0.2f, spec decision 4) the moment it is created, through whichever of the
	// two paths created it — POST /orgs (tenancy.Service.CreateOrg) or the
	// first-run wizard (setup.Service.Complete) — both bound to the same
	// six hooks, chained (ChainOrgCreatedHooks, checks_ports.go) since
	// SetOrgCreatedHook only ever holds one, so neither path can produce an
	// organization the other would have given a zone, a check seed set, a
	// rule seed set or any of the three definition kinds' own projections.
	// rulesSvc.SeedForOrg runs after checksSvc.SeedForOrg so that its rules
	// can always assume the checks their metrics belong to already exist;
	// sharedSvc.ProjectAllInto (repositories) runs before
	// sharedSvc.ProjectAllTemplatesInto (job templates) so a brand-new
	// organization already has its own projection of a shared repository to
	// join against when a shared template's playbook_id is resolved — not
	// required for correctness (InsertProjectedTemplate's own query LEFT
	// JOINs and tolerates no match at all, leaving playbook_id NULL), but
	// the natural order all the same, and one this hook can give for free.
	// sharedSvc.ProjectAllCheckDefinitionsInto (check definitions) runs
	// BEFORE checksSvc.SeedForOrg (backlog 3.7): network and uptime joined
	// the seed set after an installation could already own a definition
	// under either key, and SeedForOrg leaves a seed key to a shared
	// projection it finds in the organization — which it can only find if
	// the projection is written first. Every other shared check key is
	// refused the seed keys outright (shared.reservedSeedKeys), so the two
	// never meet otherwise.
	// See tenancy.OrgCreatedHook's own doc comment for why this runs as a
	// sequential step after each service's own writes commit, rather than
	// inside either one's transaction — sharedSvc.ProjectAllInto's own doc
	// comment says the same thing again from its side: a brand-new
	// organization created while a definition is mid-edit still lands on
	// either the whole old value or the whole new one, never a mixture,
	// because shared.Service.UpdateRepo's own propagation is atomic per
	// definition (shared.SQLStore.UpdateAndPropagate) — that guarantee comes
	// from the mechanism a read goes through, not from this hook running
	// inside any transaction of its own, which it does not. The same holds
	// for shared.Service.UpdateTemplate's own UpdateTemplateAndPropagate and
	// shared.Service.UpdateCheckDefinition's own UpdateCheckDefinitionAndPropagate.
	orgCreated := ChainOrgCreatedHooks(
		hostsSvc.EnsureDefaultZone, sharedSvc.ProjectAllCheckDefinitionsInto, checksSvc.SeedForOrg, rulesSvc.SeedForOrg,
		sharedSvc.ProjectAllInto, sharedSvc.ProjectAllTemplatesInto,
	)
	tenancySvc.SetOrgCreatedHook(orgCreated)
	setupSvc.SetOrgCreatedHook(orgCreated)

	// The hook above closes most of the gap, but not all of it: it runs
	// after the organization's own insert has already committed, so a
	// failure there — a crash, a dropped connection, hostsSvc's own store
	// erroring — leaves a real organization with no default zone, and a
	// caller cannot repair it merely by retrying org creation (the slug is
	// already taken, so that retry fails before the hook is ever reached
	// again). This reconciliation pass is what actually closes it: it finds
	// every such organization and gives it its zone, healing on the very
	// next restart what the hook alone cannot. It runs here, decoupled from
	// tenancy just like the hook itself is (see tenancy.OrgCreatedHook's own
	// doc comment) — hostsSvc.ReconcileDefaultZones only ever reads the
	// hosts/zones and organizations tables directly, never importing
	// tenancy.
	//
	// A failure here must never stop the manager from starting for a
	// reason unrelated to the database being reachable: by this point
	// appDB has already been opened and queried successfully (assertCannotBypassRLS,
	// just above), so the database is known reachable, and any error this
	// pass reports is necessarily something narrower — one or more
	// organizations that still could not be repaired. That is logged, not
	// escalated into a startup failure; the next restart tries again.
	if repaired, err := hostsSvc.ReconcileDefaultZones(ctx); err != nil {
		slog.ErrorContext(ctx, "reconcile default zones: some organizations could not be repaired", "repaired", repaired, "err", err)
	} else if repaired > 0 {
		slog.InfoContext(ctx, "reconciled organizations that were missing their default zone", "repaired", repaired)
	}

	credsSvc := credentials.NewService(credentials.NewSQLStore(appDB), box, time.Now, rand.Reader)
	// The secret store of the server-run checks (backlog 3.13d): sealed
	// with the same box; "used by" reads the check definitions through
	// checksSvc. The probe runner reads it too (Fields).
	orgSecretsSvc := orgsecrets.NewService(orgsecrets.Deps{
		Store: orgsecrets.NewSQLStore(appDB), Box: box, Checks: NewSecretCheckRefs(checksSvc),
	})
	sshSvc := sshconf.NewService(sshconf.NewSQLStore(appDB), credsSvc, hostsSvc)
	invStore := inventory.NewSQLStore(appDB)
	inventorySvc := inventory.NewService(invStore, hostsSvc, sshSvc, box)
	renderer := inventory.NewRenderer(invStore, hostsSvc, sshSvc, credsSvc, box)

	// The job queue and its org-scoped service are built before the API
	// handler: the repository registry's sync action enqueues through the
	// jobs service, and the queue reports finished sync_repo runs back
	// through it (SetSyncSink below). The reaper goroutine itself starts
	// further down, reusing the same queue. The template lookup adapter
	// rides the templates and playbooks stores, both constructible before
	// their services (the service graph is circular here: jobs needs the
	// template source, playbooks needs repos, repos needs jobs — the stores
	// break the cycle while keeping one source of SQL for the table).
	templateStore := templates.NewSQLStore(appDB)
	playbooksStore := playbooks.NewSQLStore(appDB)
	templateLookup := NewTemplateLookup(templateStore, playbooksStore, box)
	jobsQueue := jobs.NewSQLQueue(appDB, box, renderer, credsSvc, templateLookup, sshSvc, time.Now, rand.Reader)
	// A claim whose build meets a database failure is requeued until the
	// job used up the attempts the reaper also counts (backlog 2.160).
	jobsQueue.SetMaxAttempts(cfg.JobMaxAttempts)
	resolver := jobs.NewScopeResolver(inventorySvc, inventorySvc, hostsSvc)
	jobsSvc := jobs.NewService(jobs.NewSQLStore(appDB), jobsQueue, templateLookup, resolver, hostsSvc, hostsSvc, box, time.Now, rand.Reader)
	// Job chaining: the planner records a run's follow-ups at launch.
	chainStore := chain.NewSQLStore(appDB)
	jobsSvc.SetFollowUpPlanner(chainStore)
	reposSvc := repos.NewService(repos.NewSQLStore(appDB), credsSvc, jobsSvc)
	playbooksSvc := playbooks.NewService(playbooksStore, reposSvc, sharedSvc)
	templatesSvc := templates.NewService(templateStore, playbooksSvc, inventorySvc, hostsSvc, credsSvc, box)
	// The schedules service (Task 6): fires job templates on a timetable
	// through the same org-scoped jobs.Service every other trigger uses.
	// *templates.Service already satisfies TemplateChecker, so it is
	// passed directly — no adapter needed.
	schedulesSvc := schedules.NewService(schedules.NewSQLStore(appDB), templatesSvc, jobsSvc, auditRec, time.Now, rand.Reader, slog.Default())
	// The triggers service (Task 10): the webhook receive pipeline behind
	// POST /hooks/jobs/{id} and POST /hooks/repos/{id}. IPLimit is the
	// per-source-address limit (spec §9), in process like the reaper and
	// ticker above — with several managers, each counts on its own.
	triggerStore := triggers.NewSQLStore(appDB)
	triggersSvc := triggers.NewService(triggers.Deps{
		Store: triggerStore, Pending: triggerStore, Templates: templatesSvc, Repos: reposSvc, Box: box,
		// A mapping target may not name a secret of the template's run
		// (backlog 2.139): the run request's check, over the template's
		// hosts before any limit.
		Secrets: secretshadow.Checker{Inventory: inventorySvc, Playbooks: playbooksSvc}, Scope: jobsSvc,
		Runs: jobsSvc, Audit: auditRec, PublicURL: cfg.PublicURL, IPLimit: clientip.NewLimiter(triggers.HookIPLimit, time.Minute, time.Now),
		Now: o.triggerNow, Rand: rand.Reader, Log: slog.Default(),
	})
	jobsQueue.SetSyncSink(jobsSvc)
	// The variable sources a successful sync read (backlog 7.75) are
	// stored by the repository registry, inside the finish transaction.
	jobsQueue.SetSourceSink(reposSvc)
	// Once a sync stored new sources (after its finish committed), and
	// once an editor playbook is saved, the templates in automatic mode
	// take them (backlog 7.75, plan decisions 6 and 9).
	jobsQueue.SetSourceApplier(templatesSvc)
	playbooksSvc.SetInlineApplier(templatesSvc)
	// Repo playbooks claim their repository through the same service: the
	// adapter narrows repos.Service to the queue's RepoSource port.
	jobsQueue.SetRepoSource(repoRefSource{reposSvc})
	// A repo playbook's vault identities (v0.2e, spec decision 2) resolve
	// through repos.ResolveVaultIdentities, reached via the vaultResolver
	// adapter because the queue's own package cannot import internal/repos
	// (jobs.VaultResolver's own comment explains the cycle).
	jobsQueue.SetVaultResolver(vaultResolver{})
	// The run events' SSE fan-out (Task 12): the jobs service owns the
	// in-process subscriber registry the run view streams from, and the
	// queue's append path — the gRPC EventRecorder port lands on it —
	// feeds it. Same post-construction circularity as SetSyncSink above.
	jobsQueue.SetEventBroker(jobsSvc.EventsBroker())
	// Host keys and test history: the claim reads the pins from the hosts
	// service, and a finished connection_test job records its outcome
	// through it (org-scoped, so the wiring rides the same service).
	jobsQueue.SetKeyPins(hostsSvc)
	jobsQueue.SetTestSink(hostsSvc)
	// Credential rotation (Task 11): the credentials service enqueues its
	// rotation group through the jobs service (the narrow
	// credentials.RotationEnqueuer port), and a completed rotate_key group
	// finalizes back through the queue's RotationFinisher port — sealing
	// the pending new key onto the credential or leaving it untouched.
	credsSvc.SetRotationEnqueuer(jobsSvc)
	jobsQueue.SetRotationFinisher(credsSvc)

	// The instance CA is built even without a gRPC listener: enrollment
	// tokens carry its fingerprint (spec 2026-09-18 §4).
	caInst, err := ca.New(ca.NewSQLStore(appDB), box, ca.Config{CommonName: caCommonName, ListenHost: cfg.CAListenHost()})
	if err != nil {
		appDB.Close()
		return nil, fmt.Errorf("open CA: %w", err)
	}
	if err := caInst.Ensure(ctx); err != nil {
		appDB.Close()
		return nil, fmt.Errorf("ensure CA: %w", err)
	}
	workersSvc := workers.NewService(workers.NewSQLStore(appDB), workers.WithSigner(caInst), workers.WithZones(hostsSvc))
	streams := grpcsrv.NewStreamRegistry()
	// A revocation ends the worker's open streams and requeues its jobs.
	workersSvc.SetRevokeHooks(streams, workerJobRequeuer{q: jobsQueue, maxAttempts: cfg.JobMaxAttempts})

	// The agent registry and its gRPC service (v0.3a): enrollment tokens,
	// the host claim (hosts.Service is the narrow provisioner), the
	// certificate lifecycle and the persistent agent stream. The agent
	// stream registry doubles as the revoke hook — a revoked agent's open
	// streams end with its registry rows. The agents service is the
	// FactsSink itself (agents.Service.RecordFacts): facts merge into
	// hosts.facts and re-apply the os/arch/virt automatic tags.
	agentsSvc := agents.NewService(agents.NewSQLStore(appDB), agents.WithProvisioner(NewAgentHostProvisioner(hostsSvc)),
		// Every enrollment token carries this manager's CA fingerprint:
		// it is what the agent pins its very first connection against.
		agents.WithCA(caInst))
	// A run of a template with agent enrollment mints its hosts' tokens at
	// the claim and revokes the unused ones when it is requeued or ends.
	jobsQueue.SetEnrollment(NewJobEnrollmentTokens(agentsSvc), auditRec)
	agentStreams := agentapi.NewStreamRegistry()
	agentsSvc.SetRevokeHook(agentStreams)
	// Virtualization clusters (backlog 3.133): the nodes' inventories, the
	// migration rule's item forget and the "turn Proxmox on" hint go
	// through the checks service.
	virtSvc := virt.NewService(virt.NewSQLStore(appDB), checksSvc, checksSvc, slog.Default())
	agentSvc, err := agentapi.New(agentapi.Deps{
		CA: caInst, Agents: agentsSvc, Audit: systemAuditor{auditRec},
		Streams: agentStreams, Facts: agentsSvc, Checks: checksSvc, Virt: virtSvc,
		// Probe vantage points (backlog 3.13a): capable agents read their
		// assignments and store their results through the probe store.
		Probes: probes.NewSQLStore(appDB),
		Clock:  time.Now, Version: cfg.Version, Log: slog.Default(),
	})
	if err != nil {
		appDB.Close()
		return nil, fmt.Errorf("build agent service: %w", err)
	}
	// Rollout links (backlog 3.137b): a link's pairing exchange mints its
	// token through the agent registry, whose claim hands the token back
	// to the link; a rejection cuts the device's agent streams.
	// The signed macOS package the image embeds (backlog 3.137c): without
	// it rollout reports itself unavailable and no link can be handed out
	// (no unsigned file is ever offered to end users).
	installers := NewRolloutInstallers(agentdist.Installers())
	rolloutSvc := rollout.NewService(rollout.NewSQLStore(appDB), agentsSvc, caInst, NewRolloutHosts(hostsSvc),
		rollout.Endpoint{BaseURL: cfg.RolloutBaseURL(), AgentAddress: cfg.GRPCPublicAddr, ServerName: cfg.CAListenHost(), Separate: cfg.RolloutListen != "", Installers: installers != nil},
		cfg.MasterKey, rollout.WithStreams(agentStreams))
	agentsSvc.SetRollout(NewRolloutEnroller(rolloutSvc))
	// A waiting device's monitoring, management and kind change only by
	// its approval (fix round 1, finding 4).
	hostsSvc.SetWaitingDevices(rollout.NewSQLStore(appDB))
	rolloutWeb := rolloutweb.New(rolloutweb.Deps{
		Service: rolloutSvc, Audit: NewRolloutAuditor(auditRec), Installers: installers,
		ClientIP: clientip.New(cfg.TrustedProxies), Log: slog.Default(),
	})
	rolloutOnMain, rolloutSeparate := rolloutHandlers(cfg.RolloutListen, rolloutWeb)

	// Maintenance windows (spec §6): group windows resolve through the same
	// scope resolver runs use; the schedules' maintenance guard asks them.
	maintenanceSvc := maintenance.NewService(maintenance.NewSQLStore(appDB), NewGroupHosts(resolver), time.Now, rand.Reader, slog.Default())
	schedulesSvc.SetMaintenance(maintenanceSvc)

	// Status pages (plans 5A-1, 5A-2, 5A-3): the service with the
	// maintenance windows it announces, and its public pages on their own
	// listener when PULSIX_STATUS_LISTEN is set, else on the main one. The
	// web interface's, the rollout links' and the status base URL's hosts
	// are never taken for a page's own host.
	// Incidents (plan 5B) are published on the same pages.
	incidentsSvc := NewIncidents(appDB, checksSvc)
	statusAddr := statuspages.Addresses{BaseURL: cfg.StatusBaseURL(), Domain: cfg.StatusDomain}
	statusSvc := NewStatusPages(appDB, checksSvc, ac.AlertsStore, statusAddr,
		statuspages.WithAnnouncements(NewStatusAnnouncements(maintenanceSvc)),
		statuspages.WithIncidents(NewStatusIncidents(incidentsSvc)),
		statuspages.WithSubscriptions(CanMail(mailer)))
	// Visitor e-mail subscriptions (plan 5C-3): links derived from the
	// master key, mails through the instance's mail settings.
	statusSubsKeys := statussubs.DeriveKeys(cfg.MasterKey)
	statusSubs := statussubs.NewService(statussubs.Deps{
		Store: statussubs.NewSQLStore(appDB), Keys: statusSubsKeys, Mail: mailer, Addresses: statusAddr,
	})
	statusWeb := statusweb.New(statusweb.Deps{
		Pages: statusSvc, Domains: statusSvc, Domain: cfg.StatusDomain, Subscriptions: statusSubs,
		// Path-form pages are reached at the status base URL or, without
		// one, the web interface's (fix round 2, N2).
		PathOrigins:    []string{cfg.StatusBaseURL(), cfg.PublicURL},
		NotStatusHosts: []string{cfg.PublicURL, cfg.RolloutBaseURL(), cfg.StatusBaseURL()},
		ClientIP:       clientip.New(cfg.TrustedProxies), Log: slog.Default(),
	})
	statusOnMain, statusGuard, statusSeparate := statusHandlers(cfg.StatusListen, statusWeb)

	// Notifications (spec §5): every outbound request goes through the
	// outbound client, which refuses internal destinations unless
	// PULSIX_NOTIFY_ALLOW_CIDRS admits them. The sender is shared by the
	// dispatcher below and the synchronous "Send test".
	notifyPresets := presets.Registry()
	notifySender := notify.NewChannelSender(box, mailer,
		outbound.NewClient(outbound.NewPolicy(cfg.NotifyAllowCIDRs, cfg.NotifyNAT64Prefixes), outbound.DefaultTimeout, nil), time.Now, notifyPresets,
		// PagerDuty resolves an alert closed by the time its message goes
		// out, so a late retry never re-opens it (backlog 4.8 review I1).
		notify.WithAlertStates(NewNotifyAlertStates(alerts.NewSQLStore(appDB))))
	notifyStore := notify.NewSQLStore(appDB)
	notifySvc := notify.NewService(notify.Deps{
		Channels: notifyStore, Deliveries: notifyStore, Rules: notifyStore, Digests: notifyStore, Box: box, Mail: mailer, Sender: notifySender, Presets: notifyPresets,
		PublicURL: cfg.PublicURL, Now: time.Now, Rand: rand.Reader, Log: slog.Default(),
	})

	// alertroutes.Service (v0.4b Task 10): built here, ahead of api.New, on
	// the same *alertroutes.Store the follower below drives directly
	// (NewFollower takes the concrete store, not this Service) — one store,
	// not two, the same sharing alertsSvc's own doc comment above explains
	// for alerts. GroupsForHost comes from checksSvc through the adapter
	// alertroutes_ports.go builds, exactly what the follower uses for the
	// same lookup.
	alertRoutesStore := alertroutes.NewSQLStore(appDB)
	// alertsSvc's own notification-hold port (v0.4c Task 11, alerts.NotifyLedger):
	// *alertroutes.Store already satisfies it (NotifyStatusForAlert,
	// ledger_sql.go) without an adapter, since both packages agree on the
	// signature. Wired here, right after the store exists, rather than
	// passed into alerts.NewService above — alertsSvc is built before this
	// store exists at all, and SetNotifyLedger (the same post-construction
	// shape schedulesSvc.SetMaintenance takes a few lines up) is what lets
	// construction order stay "alerts first, routes second" without a
	// forward reference.
	alertsSvc.SetNotifyLedger(alertRoutesStore)
	// The on-call store the follower resolves a route's rotation through
	// (alertroutes.RotationReader). Built here beside the route store for
	// the same reason: one store on the shared pool, handed to whoever
	// needs it, rather than a second instance per consumer.
	oncallStore := oncall.NewSQLStore(appDB)
	newUUIDv7 := func() uuid.UUID {
		id, err := uuid.NewV7FromReader(rand.Reader)
		if err != nil {
			panic(err) //nolint:forbidigo // entropy failure is unrecoverable, like uuid.Must
		}
		return id
	}
	alertRoutesSvc := alertroutes.NewService(alertRoutesStore, NewAlertRouteGroups(checksSvc), time.Now, newUUIDv7)
	// oncall.Service (v0.4c Task 8): the API's own rotation CRUD and roster
	// surface, built on the same store the follower above resolves a
	// route's rotation through directly (NewFollower takes the concrete
	// store, not this Service) — one store, not two, alertRoutesSvc's own
	// doc comment above explains the same sharing for alertRoutesStore.
	oncallSvc := oncall.NewService(oncallStore, time.Now, newUUIDv7)

	// Backups (backlog 7.2): the service dumps through appDB itself; its
	// schedule starts below, once nothing can fail any more.
	// The advisory lockers (the background loops below and the backup lock)
	// hold their sessions on a pool of their own (backlog 3.92). Taken from
	// appDB, a held lock occupied one of the connections the locked work
	// then needed: once as many loops held a lock as appDB had connections
	// (the default is the CPU count, at least four), each waited for a
	// connection none would give back, and every request with them. Same role as appDB: an advisory lock needs no
	// privilege at all.
	lockDB, err := db.OpenAsRoleWithMaxConns(ctx, dbURL, appRole, lockSessions)
	if err != nil {
		appDB.Close()
		return nil, fmt.Errorf("open advisory lock connection: %w", err)
	}

	backupsSvc := newBackupService(appDB, lockDB, box, cfg.MasterKey, mailer, cfg.Version)

	// Custom domains of status pages (plan 5C-2): checked through the
	// system resolver, re-checked by one manager at a time, and every
	// change drops this manager's domain index at once (R11).
	statusDomains := statuspages.NewDomains(statuspages.DomainsDeps{
		Store: statuspages.NewSQLStore(appDB), Resolver: net.DefaultResolver,
		Rules:  statuspages.DomainRules{OwnHosts: []string{cfg.PublicURL, cfg.RolloutBaseURL(), cfg.StatusBaseURL()}, StatusDomain: cfg.StatusDomain},
		Locker: schedule.NewAdvisoryLocker(lockDB.Pool(), statuspages.DomainLockKey), Audit: auditRec, Log: slog.Default(),
	})
	statusDomains.OnChange(statusWeb.DomainsChanged)
	statusSvc.OnDomainsChanged(statusWeb.DomainsChanged)

	accountsSvc := accounts.NewService(accounts.NewSQLStore(appDB), mailer, cfg.PublicURL, time.Now, rand.Reader)
	// The run request resolver (spec 2026-11-16 assistant access) reads the
	// same services the run paths use. Its vars digest covers the values
	// the claim sends, secrets included, under a key derived from the
	// master key (backlog 2.120).
	assistantSvc := assistant.NewService(assistant.NewSQLStore(appDB))
	runRequestResolver := runrequests.NewResolver(runrequests.Sources{
		Templates: templatesSvc, Playbooks: playbooksSvc, Repos: reposSvc, Jobs: jobsSvc,
		Hosts: hostsSvc, Zones: hostsSvc, SSH: sshSvc, Credentials: credsSvc,
		Vars: NewRunRequestVars(templateStore, renderer, box), VarsKey: runrequests.VarsDigestKey(cfg.MasterKey),
		Settings: assistantSvc, FollowUpRuns: chainStore, Overrides: templatesSvc,
		Commits: reposSvc, SyncJobs: jobsSvc, RepoSyncs: reposSvc,
		InventorySecrets: inventorySvc, PlaybookVars: playbooksSvc, Agents: agentsSvc, Schedules: schedulesSvc, Triggers: triggersSvc,
		KeptOverrides: jobsSvc,
		ChangeReviews: runrequests.NewSQLStore(appDB), Now: time.Now,
	})
	runRequestsSvc := runrequests.NewService(runrequests.NewSQLStore(appDB), runRequestResolver, runRequestResolver, runRequestResolver,
		runRequestResolver, runRequestResolver, clock.Checked("runrequests", time.Now), func() uuid.UUID { return uuid.Must(uuid.NewV7()) })
	// A request made with sync_first waits for its repository's sync: the
	// sync's terminal transition moves it, in the same transaction.
	jobsQueue.SetSyncWaiters(runRequestsSvc)
	// An approved run stays bound to what the person approved until a
	// worker claims it: the claim recomputes the run picture and compares
	// the job's pinned commit with the one the approval stored.
	jobsQueue.SetClaimGuard(runRequestsSvc)
	WireChangeReviews(appDB, templatesSvc, reposSvc, playbooksSvc, inventorySvc, hostsSvc, sshSvc, schedulesSvc, triggersSvc, auditRec)
	// The personal notification matrix (backlog 4.44a): the in-app and
	// e-mail columns are delivered (4.44b); e-mail is ready only while the
	// installation's mail settings — the invitations' — are configured.
	// The installation defaults are written at start where missing (not by
	// the migration, which a restore would collide with); a failure leaves
	// the built-in defaults, equal to them.
	// Browser push (backlog 4.44c): on unless PULSIX_PUSH=off. The key
	// pair is the installation's, created by the first manager to start
	// and sealed with the master key; a pair that does not open here (a
	// restore under another master key) is replaced, dropping every
	// browser subscription bound to the old one.
	// Push endpoints are named by people, so private ranges are refused
	// too (R10).
	var pushSvc *browserpush.Service
	var pushSender *browserpush.Sender
	notifyKinds := []notifyprefs.Kind{notifyprefs.KindInApp, notifyprefs.KindEmail}
	if cfg.Push {
		// A pair that no longer opens (the master key changed) is replaced
		// and every browser subscription dropped (fix round 1, F8).
		pushKeys, err := browserpush.EnsureKeys(ctx, browserpush.NewSQLStore(appDB), box, rand.Reader, slog.Default())
		if err != nil {
			slog.ErrorContext(ctx, "browser push stays off on this manager: its key pair is unusable", "err", err)
		} else {
			// Only the browsers' push services, and those the installation
			// adds, on port 443 (F2).
			pushHosts := browserpush.NewHosts(cfg.PushExtraHosts...)
			pushClient := webpush.NewClient(outbound.NewClient(outbound.NewPolicy(cfg.NotifyAllowCIDRs, cfg.NotifyNAT64Prefixes).WithPrivateBlocked(),
				outbound.DefaultTimeout, nil), pushKeys, cfg.Origin(), time.Now)
			pushSender = browserpush.NewSender(pushClient, browserpush.NewSQLStore(appDB), slog.Default()).OnlyTo(pushHosts)
			pushSvc = browserpush.NewService(browserpush.NewSQLStore(appDB), pushSender, pushHosts, pushKeys.PublicKey(), cfg.PublicURL, nil, nil)
			notifyKinds = append(notifyKinds, notifyprefs.KindPush)
		}
	}
	notifyPrefsSvc := notifyprefs.NewService(notifyprefs.NewSQLStore(appDB), notifyKinds...)
	personalMailReady := notifyprefs.ReadinessFunc(mailer.Configured)
	notifyPrefsSvc.SetReadiness(notifyprefs.KindEmail, personalMailReady)
	if err := notifyPrefsSvc.SeedInstallation(ctx); err != nil {
		slog.ErrorContext(ctx, "seed the personal notification defaults", "err", err)
	}
	handler, err := api.New(api.Deps{
		Sessions: sessions, Auth: authSvc, TOTP: totp, Passkeys: passkeys, Tokens: tokens, Enrolment: enrolment, ScreenLock: screenlock.NewService(screenlock.NewSQLStore(q, time.Now)), Preferences: preferences.NewService(preferences.NewSQLStore(q)),
		NotifyPrefs: notifyPrefsSvc, Inbox: personalnotify.NewInbox(personalnotify.NewSQLStore(appDB), time.Now),
		PersonalMails: personalnotify.NewMailLog(personalnotify.NewSQLStore(appDB)),
		Push:          pushSvc, PersonalPushes: personalnotify.NewPushLog(personalnotify.NewSQLStore(appDB)),
		Tenancy: tenancySvc, Accounts: accountsSvc, PersonalTokens: personaltokens.NewService(personaltokens.NewSQLStore(appDB), tenancySvc, time.Now, personaltokens.WithSessionCheck(sessions)),
		Audit: auditRec, ClientIP: clientip.New(cfg.TrustedProxies), Setup: setupSvc, Mailer: mailer, Hosts: hostsSvc, Secure: publicURLIsHTTPS(cfg.PublicURL),
		Backups: backupsSvc,
		// Backlog 1.20: the auth endpoints' per-address limiter size
		// (PULSIX_AUTH_RATE_LIMIT; 0 from config disables it).
		AuthRateLimit: cfg.AuthRateLimit,
		MFAOptional:   cfg.MFAOptional,
		Credentials:   credsSvc, SSH: sshSvc, OrgSecrets: orgSecretsSvc,
		Inventory: inventorySvc, Renderer: renderer,
		Repos: reposSvc, Shared: sharedSvc, SharedConversions: shared.NewConverter(shared.NewSQLStore(appDB), nil), Playbooks: playbooksSvc, Templates: templatesSvc,
		Assistant:   assistantSvc,
		RunRequests: runRequestsSvc,
		// The run request notification setting (backlog 2.117); the
		// notifier that reads it starts below with the other loops.
		RunRequestNotify: requestnotify.NewService(requestnotify.NewSQLStore(appDB)),
		Jobs:             jobsSvc, Chain: chainStore, ChainDismisser: chain.NewDismisser(jobsSvc, chainStore, time.Now), Schedules: schedulesSvc, Triggers: triggersSvc, Version: cfg.Version,
		Workers: workersSvc, WorkerEndpoint: api.WorkerEndpoint{Addr: cfg.GRPCPublicAddr, ServerName: cfg.CAListenHost()},
		// The Agents page and the host Agent card read the same registry
		// the gRPC enrollment surface writes (agentapi above).
		Agents:      agentsSvc,
		AgentEnroll: agentenroll.NewService(templatesSvc, jobsSvc, agentsSvc, hostsSvc),
		// The check pipeline's own surface (v0.3b-1): the same
		// checks.Service the resolver and the agent stream already run on,
		// plus the write-path push hook — after a definition or monitoring
		// group changes, the API asks the agent service to hand the
		// affected hosts their freshly resolved set (api.CheckConfigPusher,
		// satisfied by *agentapi.Service.PushHosts).
		Checks: checksSvc, AgentPush: agentSvc, Virt: virtSvc,
		// The vantage points of the checks probed from several places
		// (backlog 3.13a): the per-vantage tables the probe runner and the
		// agent stream write, named through the host registry.
		Vantages: probes.NewView(probes.NewSQLStore(appDB), hostsSvc, time.Now),
		// The rule engine's own surface (v0.3b-2 Task 10): the same
		// rulesSvc instance the org-created hook above seeds with, and
		// checksSvc for the effective view's group membership and current
		// values (registerRuleRoutes).
		Rules: rulesSvc,
		// The fleet overview and the host page's tuple states (v0.3b-2 Task
		// 11): the separately wired read-only store above.
		RuleStates: ruleStates,
		// Discovery and item decisions (v0.3b-3 Task 6): the same instance
		// the organization-created hook graph does not touch (items has no
		// seed set), built above alongside itemsStore. EvalDirty marks a
		// decision's affected host(s) dirty the moment a mutating route
		// commits, through the identical upsert internal/checks' ingest
		// path uses — a separate, cheap wrapper on appDB (rules.DirtyMarker
		// carries no port the ticker's own EvalSQLStore needs for this one
		// statement).
		Items:     itemsSvc,
		EvalDirty: rules.NewDirtyMarker(appDB),
		// The org monitoring settings (backlog 3.57: client_absent_days).
		MonitorSettings: monitorsettings.NewService(monitorsettings.NewSQLStore(appDB), cfg.RetentionMaxDays()),
		// The public agent distribution: the install script is templated
		// with this manager's own public URL, and the binaries it hands
		// out are the ones embedded at build time — nil in a build made
		// without `make agent-binaries`, which the route reports.
		PublicURL: cfg.PublicURL, AgentBinaries: agentdist.Files(),
		Notify:              notifySvc,
		Maintenance:         maintenanceSvc,
		Calendar:            calendar.NewService(schedulesSvc, jobsSvc, maintenanceSvc, time.Now),
		Alerts:              alertsSvc,
		AlertRoutes:         alertRoutesSvc,
		Oncall:              oncallSvc,
		Rollout:             rolloutSvc,
		RolloutWeb:          rolloutOnMain,
		DeviceNotify:        devicenotify.NewService(devicenotify.NewSQLStore(appDB)),
		StatusPages:         statusSvc,
		StatusDomains:       statusDomains,
		StatusSubscriptions: statusSubs,
		Incidents:           incidentsSvc,
		StatusWeb:           statusOnMain,
		StatusHostGuard:     statusGuard,
	})
	if err != nil {
		lockDB.Close()
		appDB.Close()
		return nil, fmt.Errorf("build api handler: %w", err)
	}

	// The worker gRPC endpoint is opt-in via PULSIX_GRPC_LISTEN; its ports
	// are the real job queue from Task 5 (jobs_ports.go adapts it to the
	// grpcsrv interfaces). It shares workersSvc and the stream registry
	// built above; the certificate lookup and Touch behind the interceptor
	// run outside any org scope (workers.Store). v0.3a mounts the agent
	// service on the same listener; the interceptor resolves agent
	// certificates through agentsSvc (agents.Store, org-unscoped serial
	// lookups).
	//
	// The reaper runs regardless of the gRPC listener: enqueued jobs need
	// their stale claims swept even before a worker ever connects. It is
	// stopped in Close.
	reaperStop := startLoop(jobs.NewReaper(jobsQueue, 0, cfg.JobMaxAttempts).Run)

	// The daily connection re-test: one pass per interval (default 1h),
	// staggered per host, under its own advisory lock. Stopped in Close.
	retestStop := startLoop(schedule.NewRetest(hostsSvc, jobsSvc, schedule.NewAdvisoryLocker(lockDB.Pool(), schedule.AdvisoryKeyRetest), cfg.RetestInterval, nil, time.Now, slog.Default()).Run)

	// The item expiry (backlog 3.12b): once per hour, one manager forgets the
	// items that have been silent for PULSIX_ITEM_EXPIRY while their host
	// kept reporting, and the metrics that trail their own item's newest
	// reading by as much (backlog 3.88), under its own advisory key. A
	// period of 0 disables it.
	// Stopped in Close.
	itemExpiryStop := startLoop(checks.NewExpiryLoop(checksSvc, schedule.NewAdvisoryLocker(lockDB.Pool(), checks.ExpiryAdvisoryKey), cfg.ItemExpiry, checks.DefaultExpiryInterval, slog.Default()).Run)
	// The virtualization sweep (backlog 3.133): nodes whose proxmox check is
	// gone, or that have been silent for the item expiry period, leave
	// their cluster; links are re-decided. Stopped in Close.
	virtSweepStop := startLoop(virt.NewSweepLoop(virtSvc, schedule.NewAdvisoryLocker(lockDB.Pool(), virt.SweepLockKey), cfg.ItemExpiry, virt.SweepInterval, slog.Default()).Run)

	// The retention purge (backlog 3.15): once per hour, one manager
	// deletes the measurements and state history of every organization
	// whose retention choice is below PULSIX_SAMPLE_RETENTION and that are
	// older than the choice, in batches within a per-round budget, under
	// its own advisory key (interval 0 keeps the hourly default). Stopped
	// in Close.
	retentionPurgeStop := startLoop(monitorsettings.NewPurger(monitorsettings.NewPurgeSQLStore(appDB), schedule.NewAdvisoryLocker(lockDB.Pool(), monitorsettings.RetentionPurgeLockKey), cfg.RetentionMaxDays(), o.retentionPurgeInterval, time.Now, slog.Default()).Run)

	// The expired-ceremony and expired-session reaper (backlog 1.21): one
	// DELETE pass per interval (default 1h) under its own advisory key,
	// bounding the two unauthenticated/expired write paths' growth.
	// Stopped in Close.
	authReaperStop := startLoop(auth.NewReaper(q, schedule.NewAdvisoryLocker(lockDB.Pool(), auth.AdvisoryKeyAuthReaper), o.authReaperInterval, time.Now, slog.Default()).Run)

	// The stale-invitation purge (backlog 3.128): deletes unaccepted
	// invitations that expired over 30 days ago, under its own advisory
	// key. Stopped in Close.
	inviteReaperStop := startLoop(tenancy.NewInviteReaper(q, schedule.NewAdvisoryLocker(lockDB.Pool(), tenancy.AdvisoryKeyInviteReaper), o.inviteReaperInterval, time.Now, slog.Default()).Run)

	// The schedule ticker (spec §2): one per manager; SKIP LOCKED makes
	// several safe. Stopped in Close and on every early return below;
	// stopping waits for a batch still in flight (startLoop).
	// The notification outbox (spec §7): a finished scheduled run group is
	// reported from inside its terminal transaction, a skipped, missed or
	// failed decision from inside the ticker's row savepoint.
	outbox := notify.NewOutbox(appDB, cfg.PublicURL, time.Now, rand.Reader, slog.Default())
	// The chain sink resolves a finished run group's follow-ups next to the
	// outbox, inside the same finishing transaction; the starter loop below
	// launches the due ones.
	// The personal notifications' queue (backlog 4.44a) takes a failed
	// run group's notice in the same finishing transaction, beside them.
	personalQueue := personalnotify.NewQueue(appDB)
	jobsQueue.SetRunGroupSink(jobs.RunGroupSinks{outbox, chain.NewSink(chainStore, time.Now, slog.Default()), personalQueue})
	dueStore := schedules.NewDueSQLStore(appDB, rand.Reader, slog.Default())
	dueStore.SetOutbox(outbox)
	tickerStop := startLoop(schedules.NewTicker(schedulesSvc, dueStore, cfg.ScheduleTick, o.scheduleNow, nil, slog.Default()).Run)
	// The webhook settle ticker (backlog 2.137): starts the collected run
	// of a trigger with a settle delay once its deliveries settled. It
	// reads triggersSvc's clock, the receive path's. One per manager; the
	// claim's SKIP LOCKED makes several safe. Stopped in Close and on
	// every early return below.
	settleStop := startLoop(triggers.NewSettleTicker(triggersSvc, o.settleTick, nil, slog.Default()).Run)
	chainStarter := chain.NewStarter(chainStore, jobsSvc, NewChainTemplateNames(templatesSvc), maintenanceSvc, NewChainScheduleGuards(schedulesSvc), auditRec, time.Now, slog.Default(), chain.WithTick(o.chainTick))
	chainStarter.SetNotifier(NewChainNotifier(outbox))
	chainStop := startLoop(chainStarter.Run)
	// The run request sweep: catches up on requests waiting for a sync
	// whose finish did not move them (a queued sync cancelled outright, a
	// sync that ended before its request was stored, one that never ends,
	// a manager stopped in between). Several managers sweeping are safe:
	// a request only moves while it still waits.
	runRequestSweepStop := startLoop(func(ctx context.Context) { runRequestsSvc.RunSweeper(ctx, runrequests.SweepInterval) })
	// The run request notifier (backlog 2.117): announces a request that
	// waits for approval on the organization's chosen channels and follows
	// up its end, through the outbox above. One per manager; its claims'
	// SKIP LOCKED make several safe. A decision reports itself at once.
	requestNotifier := requestnotify.NewNotifier(requestnotify.NewSQLStore(appDB), runRequestsSvc, outbox, oncallStore, cfg.PublicURL, time.Now, slog.Default())
	runRequestsSvc.SetNotifier(requestNotifier)
	requestNotifier.SetPersonal(personalQueue)
	requestNotifyStop := startLoop(func(ctx context.Context) { requestNotifier.Run(ctx, requestnotify.DefaultInterval) })
	// The device notifier (backlog 3.137b): announces devices a rollout
	// link enrolled that wait for approval, batched, and the all-clear once
	// none waits; one per manager, SKIP LOCKED on each organization's state.
	deviceNotifier := devicenotify.NewNotifier(devicenotify.NewSQLStore(appDB), outbox, oncallStore, cfg.PublicURL, time.Now, slog.Default())
	deviceNotifier.SetPersonal(personalQueue)
	deviceNotifyStop := startLoop(func(ctx context.Context) { deviceNotifier.Run(ctx, devicenotify.DefaultInterval) })
	// The personal notifier (backlog 4.44a): every 15 s, per organization
	// in one transaction under its advisory lock, it walks alert_events
	// with its own ledger (the follower's mute gate, groups through
	// checksSvc and its 3.19 cache), takes the queued notices and writes
	// the in-app items. Its reaper keeps 30 days under its own key.
	personalAlerts := alerts.NewSQLStore(appDB)
	personalAlerts.SetMonitoringGroups(NewAlertRouteGroups(checksSvc))
	personalNotifier := personalnotify.NewNotifier(appDB, personalAlerts, NewPersonalGroups(checksSvc), time.Now, nil, slog.Default())
	personalNotifier.SetMail(personalMailReady)
	personalStop := startLoop(func(ctx context.Context) { personalNotifier.Run(ctx, personalnotify.DefaultInterval) })
	// Personal e-mail (4.44b): the queued mails go out through the
	// invitations' mailer with the outbox's retry rules.
	personalMailer := personalnotify.NewMailDispatcher(personalnotify.NewMailSQLStore(appDB),
		personalnotify.NewMailPrefs(notifyprefs.NewSQLStore(appDB), NewPersonalGroups(checksSvc)), mailer, cfg.PublicURL, slog.Default())
	personalMailStop := startLoop(func(ctx context.Context) { personalMailer.Run(ctx, personalnotify.DefaultMailInterval) })
	// Browser push (4.44c): the queued pushes go out to the person's
	// browsers with the outbox's retry rules.
	personalPushStop := func() {}
	if pushSender != nil {
		personalNotifier.SetPush(true)
		personalPusher := personalnotify.NewPushDispatcher(personalnotify.NewPushSQLStore(appDB),
			personalnotify.NewPushPrefs(notifyprefs.NewSQLStore(appDB), NewPersonalGroups(checksSvc)), pushSender, cfg.PublicURL, slog.Default())
		personalPushStop = startLoop(func(ctx context.Context) { personalPusher.Run(ctx, personalnotify.DefaultPushInterval) })
	}
	personalReaperStop := startLoop(personalnotify.NewReaper(gen.New(appDB), schedule.NewAdvisoryLocker(lockDB.Pool(), personalnotify.AdvisoryKeyReaper), 0, time.Now, slog.Default()).Run)
	// One stop for the request, device and personal notification loops,
	// called in Close and on every early return below.
	runRequestStop := func() {
		personalReaperStop()
		personalPushStop()
		personalMailStop()
		personalStop()
		deviceNotifyStop()
		requestNotifyStop()
		runRequestSweepStop()
	}

	// The notification dispatcher (spec §5): one per manager; the claim's
	// SKIP LOCKED and lease make several safe. Stopped in Close and on
	// every early return below.
	dispatchStop := startLoop(notify.NewDispatcher(notify.NewDeliverySQLStore(appDB), notifySender, notify.DefaultDispatchInterval, time.Now, nil, slog.Default()).Run)

	// The weekly digest (spec §7): one ticker per manager, SKIP LOCKED
	// like the schedule ticker; schedulesSvc builds the week's summary.
	digestStop := startLoop(notify.NewDigestTicker(notify.NewDigestSQLStore(appDB, slog.Default(), auditRec), schedulesSvc, outbox, notify.DefaultDigestTick, time.Now, nil, slog.Default()).Run)

	// The rule evaluation ticker (v0.3b-2 spec, "Trigger"): one per
	// manager, every 15 s, claiming dirty-or-due hosts with FOR UPDATE SKIP
	// LOCKED exactly like the schedule ticker above — which is what makes
	// several managers safe without a claim protocol of its own. It runs
	// unscoped, across every organization; its store reads a host's checks
	// and group membership back through checksSvc (rules_ports.go), the
	// same resolver the agent's own configuration push uses. Stopped in
	// Close and on every early return below; stopping waits for a batch
	// still in flight (startLoop).
	//
	// alertsSvc (built above, ahead of api.New) is the ticker's required
	// AlertSink: every host's evaluation now feeds its states, changes and
	// roll-up into the alert lifecycle on the same per-host transaction,
	// and the same ticker sweeps orphaned alerts once per tick. There is
	// no second wire to forget — NewTicker panics at construction if this
	// argument is ever left out.
	evalTicker := rules.NewTicker(newEvalStore(appDB, NewRulesHostChecks(checksSvc), itemsStore), alertsSvc)
	evalStop := startLoop(func(ctx context.Context) { _ = evalTicker.Run(ctx) })

	// The alert follower (v0.4b spec, "The follower"): one tick per
	// organization per minute, each inside a single transaction under that
	// organization's own advisory lock — which is what makes several
	// managers safe here, the way SKIP LOCKED does for the two tickers
	// above. It walks alert_events, resolves every event against the
	// organization's routes, and hands the outbox above one batch per
	// channel; the ledger write and the enqueue share that transaction, so
	// an event is never recorded as reported without the delivery that
	// reports it. Host→group membership comes from the same checksSvc the
	// rule engine resolves through (alertroutes_ports.go). Stopped in
	// Close and on every early return below.
	alertFollower := alertroutes.NewFollower(appDB, alertRoutesStore, NewAlertRouteGroups(checksSvc),
		oncallStore, outbox, cfg.PublicURL, time.Now, slog.Default())
	alertNotifyStop := startLoop(func(ctx context.Context) { alertFollower.Run(ctx, alertroutes.DefaultFollowInterval) })

	// The synthetic-check probe runner (backlog 3.13): the holder of its
	// advisory lock probes every monitored host's synthetic checks,
	// resolved through checksSvc like the agents' own, and records the
	// results through checksSvc too. Every dial goes through the guard: the
	// webhook egress policy's refused ranges (loopback, link-local, cloud
	// metadata; seen through the operator's NAT64 prefixes) plus
	// PULSIX_PROBE_DENY_CIDRS (only a test replaces it, WithProbeGuard;
	// cmd/manager never does). A check whose plugin takes a secret (snmp,
	// http) gets its fields from the organization's secret store.
	// A check naming vantage groups (backlog 3.13a) is also probed by
	// online, probe-capable agents of those groups (agentsSvc, groups
	// expanded through checksSvc); the runner writes their assignments and
	// combines every vantage's results in the probe store.
	// Stopped in Close and on every early return below.
	probesStop := startLoop(probes.NewRunner(probes.Deps{
		Orgs: hostsSvc, Resolver: checksSvc, Hosts: hostsSvc, Recorder: checksSvc,
		Locker:  schedule.NewAdvisoryLocker(lockDB.Pool(), probes.AdvisoryKeyProbes),
		Guard:   o.probeGuardFor(cfg),
		Secrets: orgSecretsSvc,
		Clock:   time.Now, Log: slog.Default(),
		Tick: o.probeTick, Refresh: o.probeRefresh,
		Agents: agentsSvc, Groups: checksSvc, Vantages: probes.NewSQLStore(appDB),
	}).Run)

	var grpcServer *grpc.Server
	var stopEmbedded func()
	if cfg.GRPCListen != "" {
		grpcServer, err = grpcsrv.New(ctx, grpcsrv.Deps{
			CA: caInst, Workers: workersSvc,
			Agents: agentsSvc, AgentService: agentSvc,
			Claims: jobsClaimer{jobsQueue}, Events: jobsEventRecorder{jobsQueue}, Results: jobsResultRecorder{jobsQueue},
			Audit: systemAuditor{auditRec}, Repos: repoIDLister{reposSvc}, Clock: time.Now, Streams: streams, Log: slog.Default(),
			Version: cfg.Version,
		})
		if err != nil {
			reaperStop()
			retestStop()
			itemExpiryStop()
			retentionPurgeStop()
			authReaperStop()
			inviteReaperStop()
			tickerStop()
			settleStop()
			chainStop()
			runRequestStop()
			dispatchStop()
			digestStop()
			evalStop()
			alertNotifyStop()
			probesStop()
			lockDB.Close()
			appDB.Close()
			return nil, fmt.Errorf("build gRPC server: %w", err)
		}

		// The embedded worker (PULSIX_EMBEDDED_WORKER): config.Load
		// already refuses EmbeddedWorker without GRPCListen, so this only
		// guards a Config built directly in a test. It dials the gRPC
		// endpoint's own port over loopback — cmd/manager's serve() binds
		// exactly cfg.GRPCListen after Build returns, so the port derived
		// here (":8444" → "8444") is the one that will actually be
		// listening; the dial is lazy (see worker.Dial's own doc comment),
		// so it tolerates the brief window before that bind happens.
		if cfg.EmbeddedWorker {
			_, port, splitErr := net.SplitHostPort(cfg.GRPCListen)
			if splitErr != nil {
				reaperStop()
				retestStop()
				itemExpiryStop()
				retentionPurgeStop()
				authReaperStop()
				inviteReaperStop()
				tickerStop()
				settleStop()
				chainStop()
				runRequestStop()
				dispatchStop()
				digestStop()
				evalStop()
				alertNotifyStop()
				probesStop()
				lockDB.Close()
				appDB.Close()
				return nil, fmt.Errorf("PULSIX_EMBEDDED_WORKER: resolve port from PULSIX_GRPC_LISTEN %q: %w", cfg.GRPCListen, splitErr)
			}
			warnEmbeddedWorker(slog.Default())
			stopEmbedded = startEmbeddedWorker(appDB, caInst, workersSvc, net.JoinHostPort("127.0.0.1", port), cfg.CAListenHost(), slog.Default())
		}
	}

	// A revocation served by another manager closes this one's streams of
	// the worker too (backlog 2.54): the watcher listens for revocations on
	// a session of the lock pool, which outlives every request. Only a
	// manager with the worker endpoint holds worker streams.
	var revocationsStop func()
	if grpcServer != nil {
		revocationsStop = startLoop(workers.NewRevocationWatcher(workers.NewSQLRevocationFeed(lockDB.Pool(), slog.Default()), streams, workers.WatchConfig{Log: slog.Default()}).Run)
	}

	// The backup schedule: one ticker per manager; the attempt row's claim
	// on its slot makes several safe. An attempt still recorded as running
	// while no backup holds the lock was left by a crash or a restore.
	if err := backupsSvc.AbandonStale(ctx); err != nil {
		slog.ErrorContext(ctx, "abandon stale backup attempts", "err", err)
	}
	backupTickerStop := startLoop(backup.NewTicker(backupsSvc, backup.DefaultTick).Run)

	// The status pages' history roll-up (plan 5A-2 R12): every manager
	// ticks every minute; one at a time gets the round's advisory key and
	// counts each component's time since it was last counted, on the
	// database's clock (nil). Stopped in Close.
	statusRollupStop := startLoop(statuspages.NewRollup(statuspages.NewSQLStore(appDB), statusSvc.Evaluator(),
		schedule.NewAdvisoryLocker(lockDB.Pool(), statuspages.RollupLockKey), nil, slog.Default()).Run)
	// The custom domains' re-check round (plan 5C-2 R6): every manager
	// ticks every 5 minutes, one at a time checks the claims due.
	statusDomainsStop := startLoop(statusDomains.Run)
	// Visitor e-mail subscriptions (plan 5C-3 R1, R11): every manager
	// ticks the fan-out round every 30 s, one at a time gets its advisory
	// key; every manager dispatches, the claim's lease keeping them apart.
	statusSubsRoundStop := startLoop(statussubs.NewRound(statussubs.NewSQLStore(appDB), maintenanceSvc,
		schedule.NewAdvisoryLocker(lockDB.Pool(), statussubs.RoundLockKey), nil, slog.Default()).Run)
	statusSubsMail := statussubs.NewDispatcher(statussubs.NewSQLStore(appDB), maintenanceSvc, mailer, statusSubsKeys, statusAddr, slog.Default())
	statusSubsMailStop := startLoop(func(ctx context.Context) { statusSubsMail.Run(ctx, 0) })
	statusSubsStop := func() { statusSubsRoundStop(); statusSubsMailStop() }

	return &App{
		Handler: handler, GRPC: grpcServer, GRPCListen: cfg.GRPCListen, RolloutHandler: rolloutSeparate, StatusHandler: statusSeparate, db: appDB, locks: lockDB,
		stopReaper: reaperStop, stopRetest: retestStop, stopItemExpiry: itemExpiryStop, stopVirtSweep: virtSweepStop, stopRetentionPurge: retentionPurgeStop, stopStatusRollup: statusRollupStop, stopStatusDomains: statusDomainsStop, stopStatusSubs: statusSubsStop, stopAuthReaper: authReaperStop, stopInviteReaper: inviteReaperStop, stopTicker: tickerStop, stopSettle: settleStop, stopChain: chainStop, stopRunRequests: runRequestStop, stopDispatch: dispatchStop, stopDigest: digestStop, stopEval: evalStop, stopAlertNotify: alertNotifyStop, stopProbes: probesStop, stopEmbedded: stopEmbedded, stopRevocations: revocationsStop,
		items: itemsSvc, backups: backupsSvc, stopBackupTicker: backupTickerStop, background: accountsSvc,
	}, nil
}

// publicURLIsHTTPS reports whether cfg.PublicURL uses the https scheme, so
// Build can set the session cookie's Secure attribute to match how the
// manager is actually being served — cfg.PublicURL is already validated as
// an absolute URL by config.Load, so the parse error here is unreachable in
// practice and only guards against that assumption changing.
func publicURLIsHTTPS(publicURL string) bool {
	u, err := url.Parse(publicURL)
	return err == nil && u.Scheme == "https"
}

// assertCannotBypassRLS queries pg_roles for the role appDB actually
// connects as and refuses to let the manager start if that role is a
// superuser or carries BYPASSRLS — either attribute makes every row-level
// security policy from Task 4 onward silently inert for every query this
// pool ever runs, which would mean one tenant's data leaking into
// another's session on a misconfigured deployment. This is checked, not
// assumed: db.OpenAsRole issuing SET ROLE appRole is what production wiring
// intends, but only this query, against pg_roles.rolname = current_user
// (the *effective* role after SET ROLE, not the login role in the
// connection string), proves it actually took effect for the connections
// this pool hands out.
func assertCannotBypassRLS(ctx context.Context, appDB *db.DB) error {
	var effectiveRole string
	var isSuperuser, bypassesRLS bool
	err := appDB.Pool().QueryRow(ctx,
		`SELECT current_user, rolsuper, rolbypassrls FROM pg_roles WHERE rolname = current_user`,
	).Scan(&effectiveRole, &isSuperuser, &bypassesRLS)
	if err != nil {
		return fmt.Errorf("check effective database role privileges: %w", err)
	}
	if isSuperuser || bypassesRLS {
		return fmt.Errorf(
			"refusing to start: database role %q can bypass row-level security (superuser=%v, bypassrls=%v) — "+
				"PULSIX_DATABASE_URL must authenticate as a role that can SET ROLE into %q but is not itself a "+
				"superuser or BYPASSRLS, otherwise every organization's data isolation is silently inert",
			effectiveRole, isSuperuser, bypassesRLS, appRole,
		)
	}
	return nil
}
