package pairing

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/noixdev/pulsix/internal/atomicfile"
)

// RecordFile is the pairing record's name in the agent's data directory.
const RecordFile = "pairing.json"

// Record is what a confirmed pairing leaves behind (plan R2): where the
// agent connects, and whether the device's user agreed to probing other
// hosts (owner decision 1). Written before enrolment, so an identity never
// exists without its manager address.
type Record struct {
	ManagerAddr string `json:"manager_addr"`
	ServerName  string `json:"server_name,omitempty"`
	Probing     bool   `json:"probing"`
	DisplayName string `json:"display_name"`
	RolloutHost string `json:"rollout_host"`
	// CAFingerprint is the paired server's CA (owner decision on R20): a
	// device whose connection lapsed pairs again only with it. Records
	// written before it was kept have none, and then pair again only
	// after a local reset (pulsix-agent pair --forget).
	CAFingerprint string    `json:"ca_fingerprint,omitempty"`
	PairedAt      time.Time `json:"paired_at"`
}

// LoadRecord reads the record in dir; no file is (nil, nil).
func LoadRecord(dir string) (*Record, error) {
	b, err := os.ReadFile(filepath.Join(dir, RecordFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", RecordFile, err)
	}
	var r Record
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, fmt.Errorf("parse %s: %w", RecordFile, err)
	}
	if !validHostPort(r.ManagerAddr) || (r.ServerName != "" && !validServerName(r.ServerName)) {
		return nil, fmt.Errorf("%s names no usable manager address", RecordFile)
	}
	return &r, nil
}

// SaveRecord writes the record into dir, readable by its owner only.
func SaveRecord(dir string, r Record) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encode %s: %w", RecordFile, err)
	}
	if err := atomicfile.Write(dir, RecordFile, append(b, '\n'), 0o600); err != nil {
		return fmt.Errorf("write %s: %w", RecordFile, err)
	}
	return nil
}
