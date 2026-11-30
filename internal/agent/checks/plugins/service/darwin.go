//go:build darwin

package service

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

const (
	maxStderr     = 200
	launchctlPath = "/bin/launchctl"
)

// launchctlLister reads `launchctl list` once per call and looks each label
// up exactly in its output.
type launchctlLister struct {
	// safe vets launchctl before every call (rootpath.Guard, backlog
	// 7.125): set when the agent runs as root. nil runs it unchecked.
	safe func(string) error
}

func newUnitLister() unitLister { return launchctlLister{safe: rootpath.ForProcess()} }

func (l launchctlLister) States(ctx context.Context, units []string) (map[string]unitResult, error) {
	if l.safe != nil {
		if err := l.safe(launchctlPath); err != nil {
			return nil, fmt.Errorf("launchctl at %s is not safe to run as root (%w)", launchctlPath, err)
		}
	}
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, launchctlPath, "list")
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := bytes.TrimSpace(stderr.Bytes())
		if len(msg) > maxStderr {
			msg = msg[:maxStderr]
		}
		return nil, fmt.Errorf("launchctl list: %w: %s", err, msg)
	}
	jobs, err := parseLaunchctlList(stdout.Bytes())
	if err != nil {
		return nil, fmt.Errorf("launchctl list: %w", err)
	}
	out := make(map[string]unitResult, len(units))
	for _, u := range units {
		job, found := jobs[u]
		out[u] = unitResult{Label: launchdLabel(job, found)}
	}
	return out, nil
}
