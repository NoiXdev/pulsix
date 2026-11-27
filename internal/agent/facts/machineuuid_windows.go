//go:build windows

package facts

import (
	"context"

	"github.com/yusufpapurcu/wmi"
)

type wmiMachineUUID struct{}

type win32ComputerSystemProduct struct {
	UUID string
}

// MachineUUID reads Win32_ComputerSystemProduct.UUID, the SMBIOS product
// UUID as Windows decodes it.
func (wmiMachineUUID) MachineUUID(ctx context.Context) (string, error) {
	var dst []win32ComputerSystemProduct
	if err := wmi.QueryNamespace("SELECT UUID FROM Win32_ComputerSystemProduct", &dst, `root\cimv2`); err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if len(dst) == 0 {
		return "", nil
	}
	return dst[0].UUID, nil
}

func defaultMachineUUID() MachineUUIDer { return wmiMachineUUID{} }

func defaultPVE() PVEVersioner { return nil }
