// Package runner executes claimed run and ad-hoc jobs through
// ansible-runner (backlog 2.11 worker side, 2.12 events). It implements the
// worker.Executor port with the loop's pointer signature; the loop owns the
// job id, the event sequence numbers and the event timestamps — the runner
// fills host, task, state and payload only.
//
// Materialization happens inside the loop's fresh 0700 work dir, which
// doubles as the ansible-runner private data dir (project/, env/,
// artifacts/): the inventory document (0600) plus an executable wrapper for
// it (Ansible reads a dynamic-inventory JSON through the script inventory
// plugin — a bare .json file is parsed by the yaml inventory plugin, whose
// group handling ignores _meta.hostvars), the playbook (inline verbatim, or
// the file the repo fetch resolved), the generated ansible.cfg,
// ssh_config with per-bastion key files, and the extra vars file.
//
// Invocation (pinned; the worker image must ship an ansible-runner of the
// 2.x series — the 1.x `stream` subcommand no longer exists):
//
//	ansible-runner run <work-dir> --json --playbook <path> \
//	    --inventory <work-dir>/inventory --ident <job-id-prefix> [--limit <limit>] \
//	    [--cmdline=<--check --diff --tags='<tags>'>]
//
// The --cmdline element appears only for a dry run (see check_mode.go).
//
// `--json` streams each event as one JSON line on stdout, which the parser
// consumes; ansible-runner additionally keeps artifacts under
// <work-dir>/artifacts/<ident>/ (the stats.json fallback).
package runner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/noixdev/pulsix/internal/pb/workerpb"
	"github.com/noixdev/pulsix/internal/worker"
	"github.com/noixdev/pulsix/internal/worker/supervisor"
)

// defaultKillGrace is how long a SIGTERM'd runner gets to exit before it is
// SIGKILL'd. Under the play supervisor it is the supervisor's --grace.
const defaultKillGrace = 5 * time.Second

// defaultSupervisorBackstop is how long past the kill grace the worker waits
// for a supervised run to end before it KILLs the supervisor's process group
// itself. The supervisor owns the play's TERM -> grace -> KILL; this margin
// covers its own KILL pass and reaping, so the worker's KILL fires only for a
// supervisor that is wedged.
const defaultSupervisorBackstop = 10 * time.Second

// The job kinds this executor runs; every other kind is reported as an
// executor error (the composite dispatch's default). bootstrap and
// rotate_key are the Task 11 system playbooks: their claims ship no
// playbook — the runner materializes the worker's embedded YAML (see
// materializePlaybook) against the one-host inventory the executor built
// from the kind payload.
const (
	kindRun       = "run"
	kindAdhoc     = "adhoc"
	kindBootstrap = "bootstrap"
	kindRotateKey = "rotate_key"
	kindRevokeKey = "revoke_key"
)

// The runner's own bookend events; the state values are the manager's
// RunEvent set.
const (
	evStateRunStart = "run_start"
	evStateRunEnd   = "run_end"
	evStateStdout   = "stdout"
)

// envPlayUID is PULSIX_WORKER_PLAY_UID, envSetuidHelper is
// PULSIX_WORKER_SETUID_HELPER and envRunnerBin is
// PULSIX_ANSIBLE_RUNNER_BIN. worker.Config keeps its own copies of these
// names unexported, so they are duplicated here: a refused spawn (see
// newRunnerCmd's caller) must name the variable in its error, not just
// read env.Config, or an operator is left with a bare "no such file or
// directory" and no idea which setting to revisit.
const (
	envPlayUID      = "PULSIX_WORKER_PLAY_UID"
	envSetuidHelper = "PULSIX_WORKER_SETUID_HELPER"
	envRunnerBin    = "PULSIX_ANSIBLE_RUNNER_BIN"
)

// defaultSetuidHelper mirrors worker.Load's default for
// PULSIX_WORKER_SETUID_HELPER. Load always fills Config.SetuidHelper (and
// refuses a non-absolute one), so this only catches a Config assembled by
// hand (tests, an embedded worker) and keeps an empty string from becoming
// an exec of "".
const defaultSetuidHelper = "/usr/local/bin/pulsix-setuid-exec"

// helperErrPrefix is how deploy/worker/setuid-exec.c introduces every one
// of its refusals on stderr. Only a MISSING helper fails at cmd.Start();
// every other refusal — uid drift, a lost setuid bit, a drop that did not
// take — starts fine and exits 1, where summarize would otherwise render
// the useless "ansible-runner exited with code 1" and throw the helper's
// own words away.
const helperErrPrefix = "pulsix-setuid-exec:"

// Runner executes claimed jobs by driving ansible-runner as a subprocess.
// The fields are the injection points; zero values fall back to their
// defaults at Run time.
type Runner struct {
	// RunnerBin is the ansible-runner binary. Empty falls back to the
	// claim's Config.AnsibleRunnerBin (PULSIX_ANSIBLE_RUNNER_BIN).
	RunnerBin string
	// AnsibleBin is the ansible-playbook binary, passed through as
	// ansible-runner's -b/--binary; empty lets the runner discover it via
	// PATH (the image ships it there).
	AnsibleBin string
	// GitBin is the git binary for repo playbooks; "git" when empty.
	GitBin string
	// KillGrace is the SIGTERM-to-SIGKILL grace on cancellation;
	// defaultKillGrace when zero.
	KillGrace time.Duration
	// SupervisorBackstop is how long past KillGrace a supervised run gets
	// to end before the worker KILLs its process group itself;
	// defaultSupervisorBackstop when zero.
	SupervisorBackstop time.Duration
	// Log receives run diagnostics: malformed-line warnings, cancellation
	// and failure notices. Payload material never lands here — the run's
	// output travels as events, failures name ids and exit codes only.
	Log *slog.Logger
	// Requirements installs a repo run's requirements before the play
	// (NewRequirements); nil fails a run whose commit has some.
	Requirements worker.Requirements
}

// NewRunner wires the runner with explicit dependencies.
func NewRunner(runnerBin, ansibleBin, gitBin string, killGrace time.Duration, log *slog.Logger) *Runner {
	return &Runner{RunnerBin: runnerBin, AnsibleBin: ansibleBin, GitBin: gitBin, KillGrace: killGrace, Log: log}
}

// Run runs one claimed job. Terminal mapping:
//
//	exit 0 with clean stats (stats present)  → succeeded
//	exit 0/2/3/4 with failed or unreachable hosts → failed, with stats
//	any other exit code                     → error
//	a run the context cancelled             → cancelled
//
// A run whose process ends without stats is an error — the manager's run
// view is built on the stats, and a stats-less success would lie.
func (r *Runner) Run(ctx context.Context, job *workerpb.Job, env worker.RunEnv, sink func(*workerpb.RunEvent) error) (worker.Status, map[string]any, error) {
	switch job.GetKind() {
	case kindRun, kindAdhoc, kindBootstrap, kindRotateKey, kindRevokeKey:
	default:
		return worker.StatusError, nil, fmt.Errorf("job kind %q has no ansible-runner executor", job.GetKind())
	}
	if err := checkKind(job); err != nil {
		return worker.StatusError, nil, err
	}

	bin := r.RunnerBin
	if bin == "" {
		bin = env.Config.AnsibleRunnerBin
	}
	ansibleBin := r.AnsibleBin
	if ansibleBin == "" {
		ansibleBin = env.Config.AnsibleBin
	}
	red := newRedactor(job)
	playbook, checkout, err := r.materializePlaybook(ctx, job, env)
	if err != nil {
		return worker.StatusError, nil, fmt.Errorf("materialize playbook: %w", err)
	}
	installed, err := r.installRequirements(ctx, env, checkout, red, sink)
	if err != nil {
		return worker.StatusError, nil, err
	}
	if err := r.materializeInventory(job, env); err != nil {
		return worker.StatusError, nil, fmt.Errorf("materialize inventory: %w", err)
	}
	if err := r.materializeRunnerConfig(job, env, installed); err != nil {
		return worker.StatusError, nil, fmt.Errorf("materialize runner config: %w", err)
	}
	if env.Config.PlayUID != 0 {
		// Every run file is now in place (inventory, playbook, ansible.cfg,
		// ssh_config, vault passwords); ShareWorkDir must run after all of
		// them and before the spawn below, or whatever lands outside this
		// window stays owner-only and the play — about to start under its
		// own uid — cannot reach it.
		if err := ShareWorkDir(env.WorkDir); err != nil {
			return worker.StatusError, nil, fmt.Errorf("share work dir with play uid: %w", err)
		}
	}

	// The bookends are the runner's own events; everything between them is
	// ansible-runner's stream, forwarded in order.
	if err := sink(runEvent(evStateRunStart, "", "", runStartPayload(job.GetKind(), playbook))); err != nil {
		return worker.StatusError, nil, fmt.Errorf("send run start event: %w", err)
	}

	args := []string{"run", env.WorkDir, "--json",
		"--playbook", playbook,
		"--inventory", filepath.Join(env.WorkDir, inventoryWrapperName),
		"--ident", ident(job.GetId()),
	}
	if limit := job.GetLimit(); limit != "" {
		args = append(args, "--limit", limit)
	}
	if cmdline := cmdlineArg(job); cmdline != "" {
		args = append(args, cmdline)
	}

	cmd, err := newRunnerCmd(bin, args, env, r.subprocessEnv(env, ansibleBin), r.killGrace())
	if err != nil {
		return worker.StatusError, nil, err
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return worker.StatusError, nil, fmt.Errorf("pipe runner stdout: %w", err)
	}
	// A buffer, not a pipe of our own: exec.Cmd copies stderr until EOF —
	// until every process holding the pipe has closed it — and Wait waits
	// for that copy, so the supervisor's own last line (its failures name
	// themselves) always has a reader and never dies of SIGPIPE.
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		if uid := env.Config.PlayUID; uid != 0 {
			// There is no fallback: a worker configured to drop privilege
			// that silently ran the play as itself instead would defeat
			// the whole point, so a helper that will not start fails the
			// job. What fails here is the HELPER, not a setuid call, so
			// the error names it and both variables — an operator lands on
			// what to check instead of a bare "no such file or directory".
			return worker.StatusError, nil, fmt.Errorf("start %s through the setuid helper %s (%s=%d, %s): the helper must exist and be setuid-root: %w",
				bin, cmd.Path, envPlayUID, uid, envSetuidHelper, err)
		}
		return worker.StatusError, nil, fmt.Errorf("start %s: %w", bin, err)
	}

	// exited is declared here, before anything reads it, so the cancel
	// watcher below can share it; the goroutine that actually closes it
	// (by calling cmd.Wait()) is started further down, once streamEvents
	// has returned. cmd.Wait() must never run concurrently with the
	// scanner's own reads from stdout — exec.Cmd closes the StdoutPipe
	// once the process exits, and doing so mid-Read is a use-after-close,
	// not a theoretical hazard: starting this goroutine any earlier than
	// that reproduced "read |0: file already closed" under -race on every
	// ordinary, uncancelled run. streamEvents returning — by EOF or by the
	// sink erroring out — is the earliest point those reads are
	// guaranteed done.
	var waitErr error
	exited := make(chan struct{})

	cancelledCh := make(chan struct{}, 1)
	// The cancel watcher: SIGTERM to the process group (the runner and its
	// ansible child together), then SIGKILL once stopGroup's own select
	// resolves. It shares exited with the cmd.Wait() goroutine started
	// below, but that goroutine is not started until streamEvents returns
	// (see the comment above) — so the early wake only takes effect once
	// the stdout stream itself is done. A leader that dies while the
	// stream is still blocked reading is not reflected on exited in time;
	// stopGroup then simply waits out the full grace (plus the backstop
	// under the play supervisor) before sending the unconditional KILL,
	// which is exactly the case that signal exists for.
	go func() {
		<-ctx.Done()
		// The context is cancelled on EVERY return from the loop's runOne
		// — `defer cancelRun()` (internal/worker/loop.go), a clean success
		// included — so this goroutine wakes for finished runs too, long
		// after Run handed the result back. There is nothing left to stop
		// then, and signalling anyway is pure harm: exited is already
		// closed, so stopGroup's grace resolves immediately and sends TERM
		// and KILL back to back at a pgid the worker has already reaped —
		// a pid the kernel is free to have recycled by then — and, with a
		// play uid configured, forks and execs the setuid helper twice for
		// every completed job. A real cancel always arrives with the child
		// still running, so it never takes this branch.
		select {
		case <-exited:
			return
		default:
		}
		cancelledCh <- struct{}{}
		r.stopGroup(env, job.GetId(), cmd.Process.Pid, exited)
	}()

	stats, scanErr := r.streamEvents(ctx, stdout, sink, red)
	// cmd.Wait() is called exactly once, from this goroutine, regardless of
	// which path below runs: the write to waitErr happens-before
	// close(exited), and every reader below is sequenced after a receive
	// from exited — the ordering -race depends on to call this field
	// race-free.
	go func() { waitErr = cmd.Wait(); close(exited) }()
	if scanErr != nil {
		// The event stream broke (the manager is gone): the run cannot be
		// observed anymore, so it must not keep going — stop the process
		// group immediately (the same TERM→KILL policy as the cancel path)
		// before waiting for it. The claim is at-least-once; the reaper
		// requeues what this worker never reported.
		r.stopGroup(env, job.GetId(), cmd.Process.Pid, exited)
		<-exited
		r.logSupervisorReports(env, job.GetId(), stderr.String())
		return worker.StatusError, nil, fmt.Errorf("stream runner events: %w", scanErr)
	}
	<-exited
	r.logSupervisorReports(env, job.GetId(), stderr.String())

	select {
	case <-cancelledCh:
		if stats != nil {
			return worker.StatusCancelled, buildStats(stats, job.GetConnections()), context.Canceled
		}
		return worker.StatusCancelled, nil, context.Canceled
	default:
	}

	status, statsMap, errText := summarize(cmd.ProcessState.ExitCode(), stats, waitErr, stderr.String(), job.GetConnections(), env.Config.PlayUID)
	if errText != "" {
		// The failure detail belongs to the result (the manager stores it
		// on the job row for the run view); the log names the outcome only.
		r.log().WarnContext(ctx, "runner run failed", "job_id", job.GetId(), "status", string(status))
	}
	// The run_end bookend carries the final status for the run view.
	if err := sink(runEvent(evStateRunEnd, "", "", runEndPayload(status))); err != nil {
		return worker.StatusError, nil, fmt.Errorf("send run end event: %w", err)
	}
	if status == worker.StatusError && errText != "" {
		// An errored run reports why (exit code or signal — never output)
		// instead of an empty error on the job.
		return status, statsMap, errors.New(errText)
	}
	return status, statsMap, nil
}

// newRunnerCmd builds the ansible-runner subprocess's *exec.Cmd (newPlayCmd, shared with ansible-galaxy).
//
// With Config.PlaySupervisor set (worker.Load sets it on Linux), the
// command runs the runner under the play supervisor (backlog 2.107):
//
//	<supervisor> __pulsix-play-supervisor --grace <grace> -- <abs runner bin> <args...>
//
// The supervisor is a child subreaper, so everything the play starts stays
// in its tree however it detaches, and it owns the play's TERM -> grace ->
// KILL: on the worker's TERM, and when the runner exits on its own, it stops
// every descendant and passes the runner's exit status through. The worker's
// own KILL (stopGroup) is only a backstop for a wedged supervisor. Without
// a supervisor — every other OS, and every Config built by hand — the
// command is exactly the direct spawn below.
//
// With PlayUID set, the command becomes
//
//	<helper> <uid> <runner bin> <args...>
//
// and the drop happens inside the setuid-root helper
// (deploy/worker/setuid-exec.c), NOT here. SysProcAttr.Credential would be
// the shorter route, but it requires CAP_SETUID on the worker process, and
// a process holding that capability can setuid(0): granting it would hand a
// compromised worker a path to root it does not have today. The helper can
// only ever become the single uid compiled into it, which is why the uid is
// passed along — the helper refuses when it disagrees, so the worker's
// PULSIX_WORKER_PLAY_UID and the image's PLAY_UID cannot drift apart
// silently. The helper setgid()s to the WORKER's own gid, deliberately not
// a group derived from the play uid, because the worker must still be able
// to read whatever the play writes back into the work dir — that is what
// keeps the event stream working. Under the supervisor as well, the helper
// execs the supervisor in the runner's place —
// <helper> <uid> <supervisor> __pulsix-play-supervisor … — so the
// supervisor runs as the play uid, the same uid as everything below it,
// and signals its own descendants with no helper round trip.
//
// The runner binary is resolved to an absolute path first. exec.Command
// would do that itself for the direct spawn, but the supervisor does no
// PATH lookup (it refuses a relative program), and the helper's argv[2] is
// handed to execv — deliberately not execvp, so that only argv decides
// which program runs — and execv does no PATH search at all. The default
// PULSIX_ANSIBLE_RUNNER_BIN is the bare name "ansible-runner", so without
// this every playbook job in the shipped image would die on ENOENT.
//
// Setpgid is unconditional regardless of PlayUID: the cancel path signals
// the whole process group and breaks without it. It is set on the
// outermost process: the supervisor or the runner, or the helper, which
// execs (not forks) either of them, so that process keeps the helper's pid
// and the new group, one process, not two. The supervisor starts the
// runner in that same group, so the worker's TERM still reaches the runner
// exactly as before.
func newRunnerCmd(bin string, args []string, env worker.RunEnv, subprocessEnv []string, grace time.Duration) (*exec.Cmd, error) {
	return newPlayCmd(bin, envRunnerBin, args, env.Config, env.WorkDir, subprocessEnv, grace)
}

// resolveRunnerBin turns the configured binary (binVar names its variable)
// into an absolute path for the setuid helper's execv. LookPath covers the bare
// name (the default) against the worker's own PATH; Abs covers a relative
// one, which execv would otherwise resolve against the subprocess's
// working directory — the run's work dir, where no binary of the
// operator's lives. A binary that cannot be found fails the job by name,
// naming the variable that chose it: ENOENT from inside a setuid helper is
// otherwise indistinguishable from the helper itself being absent.
func resolveRunnerBin(bin, binVar string) (string, error) {
	path, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("find the binary %q (%s): %w", bin, binVar, err)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("resolve the binary %q (%s) to an absolute path: %w", bin, binVar, err)
	}
	return abs, nil
}

// streamEvents forwards the runner's stdout event stream: each ansible
// event ONCE — a mapped event (task, ok, failed, ...) with its display text
// inside its own payload, a display-only event (a banner, the recap) as a
// stdout event carrying {"text": ...} — every payload redacted by red, and
// the last stats event's recap out. A malformed line is a warning, never
// fatal; a sink error (the stream is gone) aborts the scan and stops the
// run.
func (r *Runner) streamEvents(ctx context.Context, stdout io.Reader, sink func(*workerpb.RunEvent) error, red *redactor) (map[string]hostStat, error) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64<<10), 16<<20) // verbose results are big
	var lastStats map[string]hostStat
	for scanner.Scan() {
		ev, ok, err := ParseEvent(scanner.Bytes())
		if err != nil {
			// Malformed line: skip with a warning naming the start of it,
			// redacted before it is cut, so a secret cannot survive by
			// straddling the cut (backlog 2.115: the error alone left
			// nobody able to tell what printed the line).
			r.log().WarnContext(ctx, "skipping malformed runner event", "err", err,
				"line_prefix", malformedPrefix(red.text(scanner.Text())))
			continue
		}
		if ev.Stats != nil {
			lastStats = ev.Stats
		}
		switch {
		case ok && ev.State != "":
			if err := sink(runEvent(ev.State, red.text(ev.Host), red.text(ev.Task), red.eventPayload(ev))); err != nil {
				return lastStats, err
			}
		case ev.Stdout != "":
			if err := sink(runEvent(evStateStdout, "", "", red.textPayload(ev.Stdout))); err != nil {
				return lastStats, err
			}
		}
	}
	return lastStats, scanner.Err()
}

// subprocessEnv builds the runner subprocess's private environment: the
// worker's own environment minus every ANSIBLE_* and PULSIX_* variable (the
// worker's own settings must never leak into a run), plus the fixed private
// set. HOME points into the work dir so ansible's scratch files (connection
// sockets, the fact cache) land in the dir the loop wipes.
//
// A configured ansible-playbook (PULSIX_ANSIBLE_BIN) is found through PATH:
// its directory leads the run's PATH. It is deliberately NOT passed as
// ansible-runner's -b/--binary — ansible-runner 2.4.3 then invokes the
// binary without the playbook argument (the real-ansible E2E caught it).
func (r *Runner) subprocessEnv(env worker.RunEnv, ansibleBin string) []string {
	out := stripPrivateEnv(os.Environ())
	if dir := filepath.Dir(ansibleBin); ansibleBin != "" && strings.ContainsRune(ansibleBin, os.PathSeparator) {
		for i, kv := range out {
			if strings.HasPrefix(kv, "PATH=") {
				out[i] = "PATH=" + dir + string(os.PathListSeparator) + strings.TrimPrefix(kv, "PATH=")
			}
		}
	}
	return append(out,
		// Host key checking stays on: pinned hosts are checked strictly
		// against the run's known_hosts, everything else is trusted on
		// first use inside it (see pinHosts and sshConfigText).
		"ANSIBLE_HOST_KEY_CHECKING=True",
		"ANSIBLE_RETRY_FILES_ENABLED=False",
		"ANSIBLE_SSH_ARGS="+sshArgs(env.WorkDir),
		"ANSIBLE_CONFIG="+filepath.Join(env.WorkDir, ansibleCfgName),
		"ANSIBLE_LOCAL_TEMP="+filepath.Join(env.WorkDir, localTmpName),
		"HOME="+filepath.Join(env.WorkDir, homeDirName),
		pythonWarningsOff,
	)
}

// pythonWarningsOff silences Python's own warnings in every Ansible process
// the worker starts (backlog 2.155). ansible-runner runs the play in a pty,
// so a Python warning on stderr reaches the stdout the worker parses as
// events and is logged as a malformed one; cryptography 51.0.0's DSA
// deprecation, raised by ansible-core's own imports, did that on every run.
// Plain `ignore`, not a category filter: CryptographyDeprecationWarning is
// a UserWarning, and a module-qualified category makes Python print
// "Invalid -W option ignored" wherever that module is missing. Ansible's
// own warnings go through its Display, not Python's, and are unaffected.
// It also reaches Python a play starts on the worker itself (localhost
// tasks, scripts they run); modules on managed hosts are unaffected.
// Appended after the inherited environment, so it wins over an operator's.
const pythonWarningsOff = "PYTHONWARNINGS=ignore"

// log returns the runner's logger, defaulting to slog's.
// malformedPrefixLen bounds how much of a malformed runner line the
// warning shows: enough to recognise what printed it.
const malformedPrefixLen = 120

// malformedPrefix is s cut to malformedPrefixLen bytes on a rune boundary.
func malformedPrefix(s string) string {
	if len(s) <= malformedPrefixLen {
		return s
	}
	cut := malformedPrefixLen
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func (r *Runner) log() *slog.Logger {
	if r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

// ident is the ansible-runner artifacts identifier: the job id's short
// prefix — every run has a fresh work dir, so artifacts never collide.
func ident(jobID string) string {
	if len(jobID) > 8 {
		return jobID[:8]
	}
	return jobID
}

// killGrace returns the effective SIGTERM-to-SIGKILL grace.
func (r *Runner) killGrace() time.Duration {
	if r.KillGrace > 0 {
		return r.KillGrace
	}
	return defaultKillGrace
}

// supervisorBackstop returns the effective backstop past the kill grace.
func (r *Runner) supervisorBackstop() time.Duration {
	if r.SupervisorBackstop > 0 {
		return r.SupervisorBackstop
	}
	return defaultSupervisorBackstop
}

// signalHelperTimeout bounds one setuid-helper signal call (backlog 2.104)
// so a wedged helper cannot hold the cancel path open. Behind it is a
// handful of syscalls — the privilege drop (setgroups, setgid, setuid, each
// read back) and then one kill(2) — so this is generous already.
const signalHelperTimeout = 5 * time.Second

// signalGroup sends sig to the run's process group. Setpgid on the
// runner's exec.Cmd (newRunnerCmd) makes its pid double as its process
// group id, which is what the caller passes as pgid.
//
// With no play uid configured, the worker's own uid may signal the group
// directly. Once a play uid IS configured, the worker's own kill(2) gets
// EPERM — it runs under a different, unrelated uid now — so the signal has
// to cross the uid boundary through the setuid helper's signal mode
// instead (Task 1, deploy/worker/setuid-exec.c): the same privilege drop
// the run's own spawn uses, kill(2) only after it, so the helper never
// holds more than the play uid's own privilege at the moment it signals.
// Either way, ESRCH — the group having already finished — is success, not
// an error: it is the common race between the worker's decision to cancel
// and the signal actually landing.
func (r *Runner) signalGroup(env worker.RunEnv, pgid int, sig syscall.Signal) error {
	if env.Config.PlayUID == 0 {
		if err := syscall.Kill(-pgid, sig); err != nil && !errors.Is(err, syscall.ESRCH) {
			return fmt.Errorf("signal process group %d: %w", pgid, err)
		}
		return nil
	}
	word, err := signalWord(sig)
	if err != nil {
		return err
	}
	helper := env.Config.SetuidHelper
	if helper == "" {
		// Load always fills this; a Config assembled by hand (tests, the
		// embedded worker) may not.
		helper = defaultSetuidHelper
	}
	ctx, cancel := context.WithTimeout(context.Background(), signalHelperTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, helper,
		strconv.FormatUint(uint64(env.Config.PlayUID), 10),
		"--signal", word, strconv.Itoa(pgid))
	// The helper's own child (the drop happens inside it before the
	// kill(2)) is as dumpable as any other process at the play uid, so its
	// /proc/<pid>/environ is as readable as anything else the play leaves
	// behind — the worker's own settings have no business there (backlog
	// 2.105), same reasoning as the run spawn's own env.
	cmd.Env = stripPrivateEnv(os.Environ())
	out, err := cmd.CombinedOutput()
	if err != nil {
		line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
		// Best-effort: a cancel in flight must not fail the run over this.
		// Logged as a warning, never swallowed and never turned into the
		// run's status — summarize never sees this exec at all.
		r.log().Warn("setuid helper could not signal the run's process group",
			"pgid", pgid, "signal", word, "err", err, "stderr", line)
		return fmt.Errorf("%s %s --signal %s %d: %w", helper, strconv.FormatUint(uint64(env.Config.PlayUID), 10), word, pgid, err)
	}
	return nil
}

// signalWord maps a signal to the setuid helper's CLI word. The helper
// accepts exactly these two spellings (deploy/worker/setuid-exec.c); a
// fallthrough that invented a name instead of refusing would hand the
// helper an argument it does not understand.
func signalWord(sig syscall.Signal) (string, error) {
	switch sig {
	case syscall.SIGTERM:
		return "TERM", nil
	case syscall.SIGKILL:
		return "KILL", nil
	default:
		return "", fmt.Errorf("signal %v has no word in the setuid helper's CLI contract (only TERM and KILL)", sig)
	}
}

// stopGroup stops a run's process group: SIGTERM, then — once exited
// closes or the grace elapses, whichever comes first — SIGKILL, sent
// unconditionally. There is no liveness probe in between. With a play uid
// configured, syscall.Kill(pgid, 0) across the uid boundary returns EPERM
// whether the group is alive or already gone, so a probe built on it could
// never tell the two apart — misreading that EPERM as "the group already
// exited" is exactly how a cancelled run under a play uid used to hang
// forever: the probe gave up early, the unconditional KILL that would have
// ended the still-running group never went out, and the worker's own
// cmd.Wait() blocked on it indefinitely (backlog 2.104). The unconditional
// second signal below is what the old probe was reaching for in the first
// place: the group can outlive its leader through orphaned grandchildren,
// and a KILL into an already-empty group
// is a harmless ESRCH either way (signalGroup's own contract). Both
// signals are best-effort — a failure is logged by signalGroup and never
// turned into the run's status.
//
// Under the play supervisor (Config.PlaySupervisor set) the TERM reaches
// the supervisor, and the supervisor owns the play's TERM -> grace -> KILL
// across its whole tree, sessions and double forks included. The worker
// then owns no escalation of its own: it waits the grace plus the
// supervisor backstop, and its KILL is only for a supervisor that is
// wedged. That KILL is logged at warn level, naming the run (jobID), when
// it is what ended the wait, because a supervisor killed this way leaves
// the play's orphans to PID 1 again.
func (r *Runner) stopGroup(env worker.RunEnv, jobID string, pgid int, exited <-chan struct{}) {
	_ = r.signalGroup(env, pgid, syscall.SIGTERM)
	grace, supervised := r.killGrace(), env.Config.PlaySupervisor != ""
	wait := grace
	if supervised {
		wait += r.supervisorBackstop()
	}
	select {
	case <-exited:
	case <-time.After(wait):
		if supervised {
			r.log().Warn("play supervisor did not stop the run in time; killing its process group",
				"job_id", jobID, "pgid", pgid, "grace", grace, "backstop", r.supervisorBackstop())
		}
	}
	_ = r.signalGroup(env, pgid, syscall.SIGKILL)
}

// summarize maps the process exit onto the loop's terminal statuses.
// playUID is the configured play uid (0 = the feature is off): when it is
// set, the process that ran was the setuid helper, and a refusal of its own
// has to reach the operator instead of the generic exit-code text.
func summarize(rc int, stats map[string]hostStat, waitErr error, stderr string, connections map[string]string, playUID uint32) (worker.Status, map[string]any, string) {
	if rc < 0 {
		return worker.StatusError, nil, fmt.Sprintf("ansible-runner terminated by signal (%v)", waitErr)
	}
	switch rc {
	// 0 ok, 2 host failures (RUN_FAILED_HOSTS), 4 unreachable hosts
	// (RUN_UNREACHABLE_HOSTS — e.g. a host whose pinned key no longer
	// matches); 3 is kept for runner versions that report unreachable so.
	case 0, 2, 3, 4:
		if stats == nil {
			// No recap: the manager's run view would be empty. Fall back to
			// the artifacts stats before giving up.
			return worker.StatusError, nil, fmt.Sprintf("ansible-runner exited with code %d but reported no run stats", rc)
		}
		out := buildStats(stats, connections)
		if failedOrUnreachable(stats) || rc != 0 {
			return worker.StatusFailed, out, ""
		}
		return worker.StatusSucceeded, out, ""
	default:
		// Anything else (1: ansible error, 5: bad options, 250: internal
		// error, ...) is an infrastructure failure of the run itself.
		if reason := setuidHelperFailure(stderr, playUID); reason != "" {
			return worker.StatusError, nil, reason
		}
		if reason := supervisorFailure(stderr); reason != "" {
			return worker.StatusError, nil, reason
		}
		if reason := extraVarsLoadFailure(stderr); reason != "" {
			return worker.StatusError, nil, reason
		}
		return worker.StatusError, nil, fmt.Sprintf("ansible-runner exited with code %d", rc)
	}
}

// setuidHelperFailure recognises a refusal by the setuid helper and returns
// it as the run's error. Only a missing helper fails at cmd.Start() with a
// legible message; a helper that runs and refuses (a uid that disagrees
// with the one it was built for, a lost setuid bit, a drop the kernel did
// not make) exits 1 with its reason on stderr, which the generic branch
// below renders as "ansible-runner exited with code 1" — a message that
// sends an operator looking at Ansible for a problem in the image.
//
// The helper writes its line and never execs, so it is the whole of stderr
// when it speaks; anything else on stderr is the runner's and must keep
// taking the generic path, or a play that legitimately exits 1 would start
// reading as a privilege problem. The variable is named alongside, because
// not every refusal the helper can print names it itself.
func setuidHelperFailure(stderr string, playUID uint32) string {
	if playUID == 0 {
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	if !strings.HasPrefix(line, helperErrPrefix) {
		return ""
	}
	return fmt.Sprintf("%s (%s=%d)", strings.TrimSpace(line), envPlayUID, playUID)
}

// supervisorFailure recognises a play supervisor that refused to run the
// play (it could not become a subreaper, could not start the runner, ...)
// and returns its line as the run's error. The supervisor then ran no play
// and exits 1 with one line of its own, prefixed with
// supervisor.RefusedPrefix, which the generic branch would render as
// "ansible-runner exited with code 1" and so send the operator looking at
// Ansible. Only the FIRST line counts, as for the setuid helper: a refusal
// comes before anything the runner could write, and a prefix further down
// is the play's own output.
//
// Only the refused form counts. Every other supervisor line reports
// something that went wrong after the runner started, beside the runner's
// own status; with an exit 1 that status is a real Ansible failure, which
// such a line does not explain and must not relabel as the supervisor's.
// logSupervisorReports puts those lines in the log instead.
func supervisorFailure(stderr string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(stderr), "\n")
	if !strings.HasPrefix(line, supervisor.RefusedPrefix) {
		return ""
	}
	return strings.TrimSpace(line)
}

// logSupervisorReports logs, at warn level and naming the run, every stderr
// line that starts with supervisor.ErrPrefix: what the play supervisor wrote
// (the runner shares the pipe, and its own lines carry no such prefix). The
// supervisor never lets a problem of its own replace the runner's status
// (the worker must still read the run's real outcome), so a stop that did
// not drain, a signal or reap that failed, or a stdout it could not drop
// reaches the operator only through this log: summarize does not read
// stderr for a cancelled run or an exit it understands, and the job's error
// names only a refusal. It runs after the run has exited, on every path out
// of Run, once stderr is complete. Without a supervisor there is nothing of
// its own to report, and a prefixed line would be the play's output.
func (r *Runner) logSupervisorReports(env worker.RunEnv, jobID, stderr string) {
	if env.Config.PlaySupervisor == "" {
		return
	}
	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, supervisor.ErrPrefix) {
			r.log().Warn("play supervisor reported a problem", "job_id", jobID, "report", line)
		}
	}
}

// extraVarsLoadFailure recognises the one failure the extra-vars guard
// is there to cause, and names it (backlog 2.71). ansible-core loads
// "-e @file" as JSON and, when that fails for any reason, silently
// re-reads the file as YAML — where every {"__ansible_unsafe": …}
// marker becomes a plain dict whose strings are templated. The guard
// (extraVarsGuardVar, inventory.go) is a key YAML also refuses, written
// as the document's FIRST member, so a failed JSON load fails the run
// instead of running a webhook's lookup.
//
// What reached the operator was "ansible-runner exited with code 1" —
// this branch dropped stderr — while the run log carried Ansible's own
// YAML complaint pointing at the guard's column, with the hint "Colons
// in unquoted values must be followed by a non-space character".
// Neither says what is actually wrong, and the hint sends the reader
// looking for a quoting mistake in a document they did not write.
//
// Matching on the guard's name is sound precisely because it is ours:
// it appears in the error only because it is the first thing on the
// line Ansible quotes, and it is in no playbook or inventory of the
// operator's own.
func extraVarsLoadFailure(stderr string) string {
	if !strings.Contains(stderr, extraVarsGuardVar) {
		return ""
	}
	return "the run's extra vars are not a document Ansible can load as JSON, so the run was stopped rather than run with the values re-read as YAML; check the template's extra vars for an object with a key starting with \"__ansible\" that is not exactly {\"__ansible_unsafe\": \"<text>\"} or {\"__ansible_vault\": \"<text>\"}"
}

// failedOrUnreachable reports whether the recap carries host failures.
func failedOrUnreachable(stats map[string]hostStat) bool {
	for _, s := range stats {
		if s.Failed > 0 || s.Unreachable > 0 {
			return true
		}
	}
	return false
}

// runStartPayload is the run_start bookend's payload.
func runStartPayload(kind, playbook string) string {
	return fmt.Sprintf(`{"kind":%q,"playbook":%q}`, kind, filepath.Base(playbook))
}

// runEndPayload is the run_end bookend's payload.
func runEndPayload(status worker.Status) string {
	return fmt.Sprintf(`{"status":%q}`, string(status))
}

// runEvent builds one forwarded event: the loop stamps job id, seq and
// timestamp (and never mutates this one — Task 8's clone contract).
func runEvent(state, host, task, payload string) *workerpb.RunEvent {
	return &workerpb.RunEvent{State: state, Host: host, Task: task, Payload: payload}
}

// stripPrivateEnv drops every ANSIBLE_* and PULSIX_* variable.
func stripPrivateEnv(env []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(name, "ANSIBLE_") || strings.HasPrefix(name, "PULSIX_") {
			continue
		}
		out = append(out, kv)
	}
	return out
}
