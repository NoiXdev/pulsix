package api_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/hosts"
)

// TestBootstrapRefusesWhatItCannotInstall: a host with no SSH settings at
// all has no credential to install, a host whose credential is not an SSH
// key cannot be bootstrapped, and an unknown host is not found; none of
// them queues a job.
func TestBootstrapRefusesWhatItCannotInstall(t *testing.T) {
	f := seedSysOrg(t)
	body := map[string]any{"user": "root", "password": "one-time-pw-9"}
	url := func(host string) string { return f.s.HTTP.URL + "/api/v1/orgs/sys-org/hosts/" + host + "/bootstrap" }

	zones, err := f.s.Deps.Hosts.ListZones(hctx, f.orgID)
	if err != nil {
		t.Fatal(err)
	}
	bare, err := f.s.Deps.Hosts.CreateHost(hctx, f.orgID, hosts.HostInput{Name: "bare-01", Address: "10.0.0.2", ZoneID: zones[0].ID, Managed: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp := postJSON(t, f.ownerC, url(bare.ID.String()), body); resp.StatusCode < 400 || resp.StatusCode >= 500 ||
		!strings.Contains(mustReadBody(t, resp), "credential") {
		t.Fatalf("host without SSH settings = %d", resp.StatusCode)
	}

	vault, err := f.s.Deps.Credentials.Create(hctx, f.orgID, credentials.CreateInput{
		Name: "vault", Kind: credentials.KindVaultPassword, Material: credentials.Material{Password: "vault-passphrase-1234"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.DB.Pool().Exec(hctx, `UPDATE host_ssh SET credential_id = $1 WHERE host_id = $2`, vault.ID, mustUUID(t, f.hostID)); err != nil {
		t.Fatal(err)
	}
	if resp := postJSON(t, f.ownerC, f.bootstrapURL(), body); resp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("credential that is not an SSH key = %d: %s", resp.StatusCode, mustReadBody(t, resp))
	}

	if resp := postJSON(t, f.ownerC, url(uuid.NewString()), body); resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown host = %d: %s", resp.StatusCode, mustReadBody(t, resp))
	}
	var jobs int
	if err := f.s.DB.Pool().QueryRow(hctx, `SELECT count(*) FROM jobs WHERE org_id = $1`, f.orgID).Scan(&jobs); err != nil {
		t.Fatal(err)
	}
	if jobs != 0 {
		t.Fatalf("%d jobs queued by refused bootstraps", jobs)
	}
}
