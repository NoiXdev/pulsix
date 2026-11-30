package main

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/noixdev/pulsix/internal/config"
)

// TestServeRolloutServesAndDrains: the rollout listener serves its handler
// and closes its channel once ctx ends; a certificate that cannot be read
// fails the start.
func TestServeRolloutServesAndDrains(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	h := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "rollout") })
	done, addr, err := serveRollout(ctx, config.Config{RolloutListen: "127.0.0.1:0"}, h)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get("http://" + addr.String() + "/rollout/l/x")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if string(body) != "rollout" {
		t.Fatalf("body = %q", body)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the rollout listener did not stop")
	}
	if _, _, err := serveRollout(context.Background(), config.Config{RolloutListen: "127.0.0.1:0", RolloutTLSCert: "/nonexistent/c", RolloutTLSKey: "/nonexistent/k"}, h); err == nil {
		t.Fatal("started without its certificate")
	}
}
