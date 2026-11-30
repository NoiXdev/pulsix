// Command agent is the Pulsix host agent (v0.3a): it enrolls with a
// one-time enrollment token on first start, then keeps one AgentStream
// open to the manager — heartbeats (last_seen + version) and host facts.
// The identity lives in the data dir and survives restarts; a reconnect
// never re-enrolls.
//
// Configuration comes from the environment (see internal/agent/config.go
// for the authoritative list and defaults):
//
//	PULSIX_MANAGER_ADDR        manager's gRPC endpoint, host:port (required)
//	PULSIX_MANAGER_SERVER_NAME overrides the TLS ServerName verified against the manager
//	PULSIX_ENROLL_TOKEN        one-time pxa1 token; required only until a valid identity exists
//	PULSIX_AGENT_NAME          agent name (default: the OS hostname)
//	PULSIX_DATA_DIR            identity home, default /etc/pulsix
//	PULSIX_HEARTBEAT_INTERVAL  default 30s (clamped into [5s, 10m])
//	PULSIX_FACTS_INTERVAL      default 6h (clamped into [30m, 24h])
//
// Flags (for Windows and macOS, where there is no journald and the service
// manager brings no environment):
//
//	--env-file <path>  read KEY=VALUE configuration from a file; the process
//	                   environment wins over the file
//	--log-file <path>  write the log to a size-rotated file instead of stderr
//	--config <path>    the configuration file holding the agent's named
//	                   secrets (default: agent.yaml in the data directory;
//	                   optional, see internal/agent/secrets)
//	--pairing          without an identity, a token and a manager address,
//	                   wait to be paired through the loopback pairing page
//	                   instead of stopping (the macOS package sets it;
//	                   backlog 3.137c)
//
// Subcommand:
//
//	pulsix-agent pair [--stdin]
//	                   hand a pulsix-agent:// link, read from stdin with
//	                   --stdin (never from the command line, where ps shows
//	                   its single-use code), to the running agent and print
//	                   the page to open ("open <url>"), or the reason it was
//	                   refused ("error <code>"). Without --stdin it opens the
//	                   paste form. The URL-handler app runs it as the
//	                   logged-in user.
//	pulsix-agent pair --forget
//	                   (root) remove the pairing record of a device whose
//	                   connection lapsed, so it can be paired with another
//	                   server (owner decision on R20).
//
// Exit codes: 2 on a configuration error (the operator must act — a bad
// config value, a missing token where none is on disk, a refused
// enrollment; each names the fix), 0 on a clean shutdown
// (SIGTERM/SIGINT), 1 on anything else. Manager downtime is deliberately
// NOT an error exit: the loop waits it out with backoff; systemd's
// Restart=on-failure covers crashes, and the service keeps running (and
// reconnecting) through everything an operator would not have to fix.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/noixdev/pulsix/internal/agent"
	"github.com/noixdev/pulsix/internal/agent/facts"
	"github.com/noixdev/pulsix/internal/agent/logfile"
	"github.com/noixdev/pulsix/internal/agent/logring"
	"github.com/noixdev/pulsix/internal/agent/pairing"
)

// version is the agent's build version, reported on every heartbeat and
// enrollment so an operator can tell exactly what is running. It stays
// "dev" for a local `go build`; the release build (Makefile's
// agent-binaries target, the manager Dockerfile) stamps it with
// `-ldflags "-X main.version=..."`, the same mechanism cmd/manager and
// cmd/worker use.
var version = "dev"

// collector adapts the facts package's collection function to the loop's
// Collector port.
type collector struct{}

func (collector) Collect(ctx context.Context) (map[string]string, error) {
	return facts.Collect(ctx)
}

// main only translates runPlatform's exit code; the indirection keeps run's
// deferred closes executing (os.Exit from inside a function with pending
// defers skips them).
func main() {
	os.Exit(runPlatform(os.Args[1:], os.Environ()))
}

// run is the foreground entrypoint: it cancels the agent on SIGTERM
// (systemd's and launchd's stop) or SIGINT (Ctrl-C during local
// development).
func run(args, env []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return runWithContext(ctx, args, env)
}

// runWithContext wires the agent process: parse the flags, open the log
// file, load the env file, load the configuration, run the loop until ctx
// ends and map the outcome to the exit code.
func runWithContext(ctx context.Context, args, env []string) int {
	if len(args) == 2 && args[0] == "pair" && args[1] == "--forget" {
		return runForget(env, os.Geteuid(), os.Stdout, identityValid)
	}
	if len(args) > 0 && args[0] == "pair" {
		return runPair(ctx, args[1:], os.Stdin, os.Stdout, pairing.DefaultHandoffSocket)
	}
	fs := flag.NewFlagSet("pulsix-agent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	envFile := fs.String("env-file", "", "read configuration from this KEY=VALUE file")
	logPath := fs.String("log-file", "", "write the log to this file instead of stderr")
	configPath := fs.String("config", "", "read the agent's secrets from this file (default: agent.yaml in the data directory)")
	pairingMode := fs.Bool("pairing", false, "without an identity, token and manager address, wait to be paired")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintln(os.Stderr, "pulsix-agent:", err)
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "pulsix-agent: unexpected argument %q\n", fs.Arg(0))
		return 2
	}

	var out io.Writer = os.Stderr
	if *logPath != "" {
		w, err := logfile.Open(*logPath, logfile.DefaultMaxBytes)
		if err != nil {
			fmt.Fprintln(os.Stderr, "pulsix-agent: open log file:", err)
			return 2
		}
		defer func() { _ = w.Close() }()
		out = w
	}
	logger, ring := newLogger(out)

	if *envFile != "" {
		fileEnv, err := agent.LoadEnvFile(*envFile)
		if err != nil {
			logger.Error("configuration error", "err", err)
			return 2
		}
		env = agent.MergeEnv(env, fileEnv)
	}

	load := agent.Load
	if *pairingMode {
		load = agent.LoadPairing
	}
	cfg, err := load(env)
	if err != nil {
		logger.Error("configuration error", "err", err)
		return 2
	}
	if *configPath != "" {
		cfg.SecretsPath = *configPath
	}
	cfg.Version = version
	facts.AgentVersion = version

	return runAgent(ctx, cfg, logger, ring)
}

// pairTimeout bounds the hand-off: the agent previews the link first.
const pairTimeout = 30 * time.Second

// maxPairInput bounds the link read from stdin.
const maxPairInput = 4 << 10

// runPair is the pair subcommand: it hands the link from stdin (--stdin;
// none opens the paste form) to the agent's socket and prints one line for
// the URL-handler app: "open <url>" with exit 0, or "error <code>" with
// exit 1 (2 for a wrong command line). A link on the command line is
// refused: ps shows any local user the arguments (re-review C).
func runPair(ctx context.Context, args []string, stdin io.Reader, out io.Writer, socket string) int {
	link := ""
	switch {
	case len(args) == 0:
	case len(args) == 1 && args[0] == "--stdin":
		b, err := io.ReadAll(io.LimitReader(stdin, maxPairInput+1))
		if err != nil || len(b) > maxPairInput {
			_, _ = fmt.Fprintln(out, "error", pairing.CodeInvalidLink)
			return 1
		}
		link = strings.TrimSpace(string(b))
	default:
		_, _ = fmt.Fprintln(out, "error usage")
		return 2
	}
	ctx, cancel := context.WithTimeout(ctx, pairTimeout)
	defer cancel()
	url, err := pairing.RequestPage(ctx, socket, link)
	if err != nil {
		code := pairing.CodeInternal
		var he *pairing.HandoffError
		if errors.As(err, &he) {
			code = he.Code
		}
		_, _ = fmt.Fprintln(out, "error", code)
		return 1
	}
	_, _ = fmt.Fprintln(out, "open", url)
	return 0
}

// runForget is `pair --forget`: root removes the pairing record a lapsed
// pairing left, after which the device takes any server's link (owner
// decision on R20, 2026-11-30). A connected device keeps its record: it
// would no longer know where to connect.
func runForget(env []string, euid int, out io.Writer, connected func(dataDir string) bool) int {
	if euid != 0 {
		_, _ = fmt.Fprintln(out, "pulsix-agent: pair --forget must run as root (sudo)")
		return 1
	}
	dir := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PULSIX_DATA_DIR="); ok {
			dir = v
		}
	}
	if dir == "" {
		dir = agent.DefaultDataDir(runtime.GOOS, os.Getenv("ProgramData"))
	}
	if connected(dir) {
		_, _ = fmt.Fprintln(out, "pulsix-agent: this device is connected; pair --forget is for a device whose connection has expired")
		return 1
	}
	rec, err := pairing.LoadRecord(dir)
	name := "an unreadable record"
	switch {
	case err == nil && rec == nil:
		_, _ = fmt.Fprintln(out, "pulsix-agent: nothing to forget; this device takes a link from any server")
		return 0
	case err == nil:
		name = rec.DisplayName
	}
	if err := os.Remove(filepath.Join(dir, pairing.RecordFile)); err != nil {
		_, _ = fmt.Fprintln(out, "pulsix-agent: remove the pairing record:", err)
		return 1
	}
	_, _ = fmt.Fprintf(out, "pulsix-agent: forgot the pairing with %s; this device now takes a link from any server\n", name)
	return 0
}

// identityValid reports a valid agent identity in dir.
func identityValid(dir string) bool {
	id, err := agent.LoadIdentity(dir)
	return err == nil && id.Valid(time.Now())
}

// logRingLines is how many log lines the status page shows.
const logRingLines = 100

// newLogger is the agent's logger: text lines to out, teed into the ring
// the local status page shows (backlog 3.132). The ring never fails a
// write, so out sees every line it would have seen alone.
func newLogger(out io.Writer) (*slog.Logger, *logring.Ring) {
	ring := logring.New(logRingLines)
	return slog.New(slog.NewTextHandler(io.MultiWriter(out, ring), nil)), ring
}

// runAgent runs the loop until ctx ends and maps the outcome to the exit
// code: 0 clean, 1 failure, 2 operator action needed.
func runAgent(ctx context.Context, cfg agent.Config, logger *slog.Logger, ring *logring.Ring) int {
	logger.Info("pulsix-agent starting", "manager", cfg.ManagerAddr, "data_dir", cfg.DataDir, "secrets_file", cfg.SecretsPath)
	loop := agent.NewLoop(cfg, agent.NewDialer(cfg), collector{}, agent.WithLogger(logger), agent.WithLogRing(ring))
	if err := loop.Run(ctx); err != nil {
		// Both enrollment sentinels carry the remediation ("create a new
		// enrollment token"); the loop has already logged the details. A
		// local setup failure (read-only data dir, unparseable key) names
		// its own fix — all three are operator actions, hence exit 2.
		if errors.Is(err, agent.ErrNoEnrollment) || errors.Is(err, agent.ErrEnrollRefused) ||
			errors.Is(err, agent.ErrSetupFailed) {
			logger.Error("agent needs operator attention", "err", err)
			return 2
		}
		logger.Error("agent loop stopped", "err", err)
		return 1
	}
	return 0
}
