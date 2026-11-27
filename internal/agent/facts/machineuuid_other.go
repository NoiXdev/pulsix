//go:build !linux && !windows

package facts

// Elsewhere (macOS, the BSDs) no machine UUID is reported: no Proxmox VE
// guest runs those, and Proxmox VE itself runs only on Debian.
func defaultMachineUUID() MachineUUIDer { return nil }

func defaultPVE() PVEVersioner { return nil }
