package proxmox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Source is everything the plugin reads from the node: the local API
// through pvesh, and a few files of the cluster file system (/etc/pve).
// The default adapter (execSource) is deliberately thin — one pvesh
// process per path, its JSON handed back untouched — so the tests' fixtures
// stand in for it file for file.
type Source interface {
	// Node reports whether this host is a Proxmox VE node.
	Node() bool
	// Get runs `pvesh get <path> [args…] --output-format json` and returns
	// its standard output.
	Get(ctx context.Context, path string, args ...string) ([]byte, error)
	// ReadFile reads a file of /etc/pve; a missing file is fs.ErrNotExist.
	ReadFile(path string) ([]byte, error)
}

const (
	// callTimeout bounds one pvesh call; a backup listing of a slow
	// Proxmox Backup Server is the longest expected.
	callTimeout = 20 * time.Second
	// maxOutput caps the output read per call (a large cluster's
	// /cluster/resources is a few hundred KiB).
	maxOutput = 4 << 20
	// maxFile caps a file read from /etc/pve (a guest configuration with
	// snapshots, the root CA).
	maxFile = 1 << 20
	// waitDelay bounds the wait for the output pipe after pvesh was stopped.
	waitDelay = 2 * time.Second
)

// pveshPath is where Proxmox VE installs pvesh; it is never looked up on
// PATH, which the agent runs with as root.
const pveshPath = "/usr/bin/pvesh"

// nodeMarker exists on every Proxmox VE node: the symlink pmxcfs keeps to
// the node's own directory.
const nodeMarker = "/etc/pve/local"

var errOutputTooLarge = errors.New("pvesh output exceeds 4 MiB")

type execSource struct {
	pvesh string
	// safe vets pvesh before every call (rootpath.Guard, backlog 7.125):
	// set when the agent runs as root, so a pvesh someone other than root
	// could replace is never run. nil runs it unchecked.
	safe func(string) error
	// timeout overrides callTimeout; zero means the default.
	timeout time.Duration
}

func (s execSource) Node() bool {
	if _, err := os.Stat(nodeMarker); err != nil {
		return false
	}
	st, err := os.Stat(s.pvesh)
	return err == nil && !st.IsDir()
}

func (s execSource) Get(ctx context.Context, path string, args ...string) ([]byte, error) {
	timeout := s.timeout
	if timeout <= 0 {
		timeout = callTimeout
	}
	if s.safe != nil {
		if err := s.safe(s.pvesh); err != nil {
			return nil, fmt.Errorf("pvesh at %s is not safe to run as root (%w)", s.pvesh, err)
		}
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	argv := append([]string{"get", path}, args...)
	argv = append(argv, "--output-format", "json")
	cmd := exec.CommandContext(ctx, s.pvesh, argv...) //nolint:gosec // fixed binary, argv elements, no shell
	out := &cappedWriter{max: maxOutput}
	errOut := &cappedWriter{max: 512}
	cmd.Stdout, cmd.Stderr = out, errOut
	cmd.WaitDelay = waitDelay
	ownGroup(cmd)
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("pvesh get %s: %w", path, ctx.Err())
	}
	if err != nil {
		if msg := strings.TrimSpace(string(errOut.buf)); msg != "" {
			return nil, fmt.Errorf("pvesh get %s: %s", path, msg)
		}
		return nil, fmt.Errorf("pvesh get %s: %w", path, err)
	}
	if out.overflow {
		return nil, fmt.Errorf("pvesh get %s: %w", path, errOutputTooLarge)
	}
	return out.buf, nil
}

func (execSource) ReadFile(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // fixed /etc/pve paths built from the API's own names
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxFile {
		return nil, fmt.Errorf("%s exceeds 1 MiB", path)
	}
	return b, nil
}

// cappedWriter keeps the first max bytes and notes whether more came.
type cappedWriter struct {
	max      int
	buf      []byte
	overflow bool
}

func (w *cappedWriter) Write(p []byte) (int, error) {
	if room := w.max - len(w.buf); len(p) > room {
		w.buf = append(w.buf, p[:max(room, 0)]...)
		w.overflow = true
	} else {
		w.buf = append(w.buf, p...)
	}
	return len(p), nil
}
