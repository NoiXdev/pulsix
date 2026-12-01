package api

import (
	"slices"
	"testing"

	"github.com/noixdev/pulsix/internal/tenancy"
)

// TestMaintenanceWritePerms (plan 5A-3 R5): publishing a window also needs
// statuspages.write; making it internal, or leaving visibility out, needs
// maintenance.write alone.
func TestMaintenanceWritePerms(t *testing.T) {
	for vis, want := range map[string][]tenancy.Permission{
		"":         {tenancy.PermMaintenanceWrite},
		"internal": {tenancy.PermMaintenanceWrite},
		"public":   {tenancy.PermMaintenanceWrite, tenancy.PermStatusPagesWrite},
	} {
		if got := maintenanceWritePerms(MaintenanceWindowBody{Visibility: vis}); !slices.Equal(got, want) {
			t.Errorf("%q = %v, want %v", vis, got, want)
		}
	}
}
