package pairing

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// TestPeerUIDOnLinux: the peer of a connected socket is this process's
// user; a connection that is closed, or none at all, is an error, never
// uid 0.
func TestPeerUIDOnLinux(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	accepted := make(chan *net.UnixConn, 1)
	go func() {
		c, _ := ln.AcceptUnix()
		accepted <- c
	}()
	client, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	server := <-accepted
	if server == nil {
		t.Fatal("no connection accepted")
	}
	if uid, err := peerUID(server); err != nil || uid != uint32(os.Getuid()) {
		t.Fatalf("peerUID = %d, %v; want %d", uid, err, os.Getuid())
	}
	_ = server.Close()
	if uid, err := peerUID(server); err == nil {
		t.Fatalf("peerUID of a closed connection = %d, nil; want an error", uid)
	}
	if uid, err := peerUID(&net.UnixConn{}); err == nil {
		t.Fatalf("peerUID of no connection = %d, nil; want an error", uid)
	}
}
