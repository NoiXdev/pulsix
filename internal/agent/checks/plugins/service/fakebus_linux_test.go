//go:build linux

package service

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	sdbus "github.com/coreos/go-systemd/v22/dbus"
	"github.com/godbus/dbus/v5"
)

// fakeSystemBus is a minimal D-Bus message bus on a unix socket, enough for
// go-systemd's system connection: the SASL handshake, Hello, AddMatch and
// systemd's ListUnitsByNames, answered from units. It lets the real
// dbusLister run end to end without a systemd. The test points
// DBUS_SYSTEM_BUS_ADDRESS at it with t.Setenv, which restores the variable.
type fakeSystemBus struct {
	units map[string]sdbus.UnitStatus

	mu    sync.Mutex
	asked [][]string
	conns int
}

// startFakeSystemBus serves on a fresh socket until the test ends and sets
// DBUS_SYSTEM_BUS_ADDRESS to it.
func startFakeSystemBus(t *testing.T, units map[string]sdbus.UnitStatus) *fakeSystemBus {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "bus")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	bus := &fakeSystemBus{units: units}
	var wg sync.WaitGroup
	t.Cleanup(func() {
		_ = ln.Close()
		wg.Wait()
	})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			bus.mu.Lock()
			bus.conns++
			bus.mu.Unlock()
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer func() { _ = c.Close() }()
				bus.serve(c)
			}()
		}
	}()
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", "unix:path="+sock)
	return bus
}

// serve runs one connection: the handshake, then one reply per method call
// until the client hangs up.
func (b *fakeSystemBus) serve(c net.Conn) {
	in := bufio.NewReader(c)
	if !b.handshake(c, in) {
		return
	}
	var serial uint32
	for {
		msg, err := dbus.DecodeMessage(in)
		if err != nil {
			return
		}
		if msg.Type != dbus.TypeMethodCall {
			continue
		}
		serial++
		if err := b.reply(c, msg, serial); err != nil {
			return
		}
	}
}

// handshake answers the client's SASL lines: it rejects the bare AUTH with
// EXTERNAL on offer, accepts AUTH EXTERNAL, refuses unix fd passing and
// returns once the client says BEGIN.
func (b *fakeSystemBus) handshake(c net.Conn, in *bufio.Reader) bool {
	if nul, err := in.ReadByte(); err != nil || nul != 0 {
		return false
	}
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return false
		}
		var answer string
		switch line = strings.TrimSpace(line); {
		case line == "AUTH":
			answer = "REJECTED EXTERNAL"
		case strings.HasPrefix(line, "AUTH EXTERNAL"):
			answer = "OK 0123456789abcdef0123456789abcdef"
		case line == "NEGOTIATE_UNIX_FD":
			answer = "ERROR"
		case line == "BEGIN":
			return true
		default:
			answer = "ERROR"
		}
		if _, err := fmt.Fprintf(c, "%s\r\n", answer); err != nil {
			return false
		}
	}
}

// reply answers one method call: Hello with a unique name,
// ListUnitsByNames with the known units among the names asked, anything
// else (AddMatch) with an empty reply.
func (b *fakeSystemBus) reply(c net.Conn, call *dbus.Message, serial uint32) error {
	out := &dbus.Message{
		Type: dbus.TypeMethodReply,
		Headers: map[dbus.HeaderField]dbus.Variant{
			dbus.FieldReplySerial: dbus.MakeVariant(call.Serial()),
		},
	}
	switch member, _ := call.Headers[dbus.FieldMember].Value().(string); member {
	case "Hello":
		out.Body = []interface{}{fmt.Sprintf(":1.%d", serial)}
	case "ListUnitsByNames":
		names, _ := call.Body[0].([]string)
		b.mu.Lock()
		b.asked = append(b.asked, names)
		b.mu.Unlock()
		statuses := []sdbus.UnitStatus{}
		for _, n := range names {
			if u, ok := b.units[n]; ok {
				// An empty object path does not encode; systemd
				// answers "/" for a unit without a job.
				u.JobPath = "/"
				statuses = append(statuses, u)
			}
		}
		out.Body = []interface{}{statuses}
	}
	if len(out.Body) > 0 {
		out.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(out.Body...))
	}
	var buf bytes.Buffer
	if err := out.EncodeTo(&buf, binary.LittleEndian); err != nil {
		return err
	}
	// The serial is unexported in godbus; it sits at byte 8 of the fixed
	// header, so the encoded zero is replaced with this connection's count.
	raw := buf.Bytes()
	binary.LittleEndian.PutUint32(raw[8:12], serial)
	_, err := c.Write(raw)
	return err
}

// askedNames is every name list ListUnitsByNames was called with.
func (b *fakeSystemBus) askedNames() [][]string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([][]string(nil), b.asked...)
}

// connections is how many connections the bus accepted.
func (b *fakeSystemBus) connections() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conns
}
