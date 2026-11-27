//go:build linux

package facts

import (
	"context"
	"errors"
	"io/fs"
	"os"
)

// dpkgStatusPath is dpkg's database of installed packages.
const dpkgStatusPath = "/var/lib/dpkg/status"

// productUUIDPath is the SMBIOS product UUID; root can read it.
const productUUIDPath = "/sys/class/dmi/id/product_uuid"

type sysMachineUUID struct{}

// MachineUUID reads the DMI product UUID. A machine without one, or an
// agent that may not read it (not root), reports none.
func (sysMachineUUID) MachineUUID(context.Context) (string, error) {
	b, err := os.ReadFile(productUUIDPath)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func defaultMachineUUID() MachineUUIDer { return sysMachineUUID{} }

func defaultPVE() PVEVersioner { return dpkgPVE{path: dpkgStatusPath} }
