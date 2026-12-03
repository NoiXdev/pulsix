//go:build !windows

package docker

import (
	"context"
	"testing"
)

// TestDialDockerRefusesANamedPipe: a Windows named pipe cannot be dialed
// here, and the refusal says so instead of trying a unix socket of that
// name.
func TestDialDockerRefusesANamedPipe(t *testing.T) {
	conn, err := dialDocker(context.Background(), `npipe:////./pipe/docker_engine`)
	if conn != nil || err == nil || err.Error() != "named pipes are only available on Windows" {
		t.Fatalf("dialDocker(npipe) = %v, %v", conn, err)
	}
}
