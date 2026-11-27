package proxmox

// The shapes of the pvesh answers the plugin reads, after the Proxmox VE
// API schema (pve-docs/api-viewer). pvesh prints booleans as 0/1 and some
// numbers as strings (loadavg), so both are read leniently.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// flexBool reads true/false, 0/1 and "0"/"1".
type flexBool bool

func (b *flexBool) UnmarshalJSON(data []byte) error {
	switch strings.Trim(string(bytes.TrimSpace(data)), `"`) {
	case "1", "true":
		*b = true
	case "0", "false", "", "null":
		*b = false
	default:
		return fmt.Errorf("not a boolean: %s", data)
	}
	return nil
}

// flexNum reads a number or a numeric string.
type flexNum float64

func (n *flexNum) UnmarshalJSON(data []byte) error {
	s := strings.Trim(string(bytes.TrimSpace(data)), `"`)
	if s == "" || s == "null" {
		*n = 0
		return nil
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return fmt.Errorf("not a number: %s", data)
	}
	*n = flexNum(f)
	return nil
}

// statusEntry is one row of /cluster/status.
type statusEntry struct {
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Local   flexBool `json:"local"`
	Online  flexBool `json:"online"`
	Quorate flexBool `json:"quorate"`
	Nodes   flexNum  `json:"nodes"`
}

// resource is one row of /cluster/resources.
type resource struct {
	Type       string   `json:"type"`
	Node       string   `json:"node"`
	Status     string   `json:"status"`
	Name       string   `json:"name"`
	VMID       flexNum  `json:"vmid"`
	CPU        flexNum  `json:"cpu"`
	MaxCPU     flexNum  `json:"maxcpu"`
	Mem        flexNum  `json:"mem"`
	MaxMem     flexNum  `json:"maxmem"`
	Disk       flexNum  `json:"disk"`
	MaxDisk    flexNum  `json:"maxdisk"`
	Uptime     flexNum  `json:"uptime"`
	Template   flexBool `json:"template"`
	HAState    string   `json:"hastate"`
	Storage    string   `json:"storage"`
	PluginType string   `json:"plugintype"`
	Shared     flexBool `json:"shared"`
	Content    string   `json:"content"`
}

// nodeStatus is /nodes/{node}/status.
type nodeStatus struct {
	CPU        flexNum   `json:"cpu"`
	LoadAvg    []flexNum `json:"loadavg"`
	PVEVersion string    `json:"pveversion"`
	Memory     struct {
		Total flexNum `json:"total"`
		Used  flexNum `json:"used"`
	} `json:"memory"`
}

// haEntry is one row of /cluster/ha/status/current.
type haEntry struct {
	Type         string `json:"type"`
	SID          string `json:"sid"`
	State        string `json:"state"`
	CRMState     string `json:"crm_state"`
	RequestState string `json:"request_state"`
}

// replicationJob is one row of /nodes/{node}/replication.
type replicationJob struct {
	ID        string  `json:"id"`
	Guest     flexNum `json:"guest"`
	Target    string  `json:"target"`
	LastSync  flexNum `json:"last_sync"`
	FailCount flexNum `json:"fail_count"`
	Error     string  `json:"error"`
}

// cephStatus is the part of /cluster/ceph/status the plugin reads.
type cephStatus struct {
	Health struct {
		Status string `json:"status"`
	} `json:"health"`
}

// storageConfig is one row of /storage (the storage configuration).
type storageConfig struct {
	Storage      string   `json:"storage"`
	Type         string   `json:"type"`
	Shared       flexBool `json:"shared"`
	Disable      flexBool `json:"disable"`
	IsMountpoint string   `json:"is_mountpoint"`
}

// subscription is /nodes/{node}/subscription.
type subscription struct {
	Status string `json:"status"`
}

// backupEntry is one row of a storage's backup content.
type backupEntry struct {
	VMID  flexNum `json:"vmid"`
	CTime flexNum `json:"ctime"`
}

// decode unmarshals one pvesh answer.
func decode[T any](b []byte, path string) (T, error) {
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return v, fmt.Errorf("read %s: %w", path, err)
	}
	return v, nil
}

// vmidString renders a VMID as the API's integer.
func vmidString(n flexNum) string { return strconv.FormatInt(int64(n), 10) }
