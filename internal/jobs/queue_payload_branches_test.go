package jobs

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/noixdev/pulsix/internal/credentials"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/pb/workerpb"
	"github.com/noixdev/pulsix/internal/sshconf"
)

// seqRenderer answers its snapshots in turn and records each scope asked.
type seqRenderer struct {
	results []render.Inventory
	errs    []error
	scopes  *[]render.Scope
}

func (s seqRenderer) Snapshot(_ context.Context, _ uuid.UUID, scope render.Scope) (render.Inventory, error) {
	i := len(*s.scopes)
	*s.scopes = append(*s.scopes, scope)
	if i < len(s.errs) && s.errs[i] != nil {
		return render.Inventory{}, s.errs[i]
	}
	return s.results[min(i, len(s.results)-1)], nil
}

// failingPubs pins its bastions but cannot read their full public keys.
type failingPubs struct{ fakePins }

func (failingPubs) PinnedBastionPublicKeys(context.Context, uuid.UUID, []uuid.UUID) (map[uuid.UUID]string, error) {
	return nil, errors.New("pub keys unavailable")
}

// fakeSealed is a job payload in the sealed-string form fakeBox opens.
func fakeSealed(t *testing.T, v any) json.RawMessage {
	t.Helper()
	plain, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(base64.StdEncoding.EncodeToString(append([]byte("sealed:"), plain...)))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestBuildPayloadRunRefusesBrokenExtraVars: a template's extra vars or
// schema that cannot be read fails the claim with what is wrong, before any
// host is rendered.
func TestBuildPayloadRunRefusesBrokenExtraVars(t *testing.T) {
	org, templateID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	ov := fakeSealed(t, RunOverrides{ExtraVars: map[string]any{"release": "1.2"}})
	for name, tc := range map[string]struct {
		tmpl    TemplateRow
		payload json.RawMessage
		want    string
	}{
		"extra vars that are not an object": {
			TemplateRow{ExtraVars: json.RawMessage(`[1,2]`)}, nil, "template extra vars: ",
		},
		"extra vars that are not an object under overrides": {
			TemplateRow{ExtraVars: json.RawMessage(`[1,2]`)}, ov, "template extra vars are not a JSON object",
		},
		"a schema that is not an object": {
			TemplateRow{ExtraVars: json.RawMessage(`{"a":1}`), ExtraVarsSchema: json.RawMessage(`"fields"`)}, nil, "template extra vars schema",
		},
	} {
		t.Run(name, func(t *testing.T) {
			tc.tmpl.ID, tc.tmpl.PlaybookInline = templateID, "- hosts: all\n"
			var scopes []render.Scope
			q := newTestQueue(seqRenderer{results: []render.Inventory{{}}, scopes: &scopes}, fakeCreds{},
				fakeTemplates{byID: map[uuid.UUID]TemplateRow{templateID: tc.tmpl}}, fakeBastions{})
			job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindRun, TemplateID: &templateID, HostIDs: testHosts, Payload: tc.payload}
			err := q.buildPayload(context.Background(), job, &workerpb.Job{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("buildPayload = %v, want %q", err, tc.want)
			}
			if len(scopes) != 0 {
				t.Fatalf("rendered %d snapshots for a claim refused on its extra vars", len(scopes))
			}
		})
	}
}

// TestBuildPayloadRunRefusesMissingPieces: a run row without its template,
// a template credential that no longer exists, or a repository playbook
// whose vault identities cannot be resolved fails the claim, naming what is
// missing.
func TestBuildPayloadRunRefusesMissingPieces(t *testing.T) {
	org, templateID, repoID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	goneCred, vaultCred := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	inline := TemplateRow{ID: templateID, PlaybookInline: "- hosts: all\n", CredentialID: &goneCred}
	repoTmpl := TemplateRow{ID: templateID, PlaybookRepo: &repoID, PlaybookPath: "site.yml",
		VaultIdentities: []VaultIdentity{{CredentialID: vaultCred, Label: "prod"}}}

	q := newTestQueue(fakeRenderer{}, fakeCreds{}, fakeTemplates{}, fakeBastions{})
	err := q.buildPayload(context.Background(), Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindRun, HostIDs: testHosts}, &workerpb.Job{})
	if err == nil || !strings.Contains(err.Error(), "carries no template") {
		t.Fatalf("a run row without a template = %v", err)
	}

	q = newTestQueue(fakeRenderer{}, fakeCreds{}, fakeTemplates{byID: map[uuid.UUID]TemplateRow{templateID: inline}}, fakeBastions{})
	job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindRun, TemplateID: &templateID, HostIDs: testHosts}
	if err := q.buildPayload(context.Background(), job, &workerpb.Job{}); !errors.Is(err, credentials.ErrNotFound) ||
		!strings.Contains(err.Error(), "look up template credential") {
		t.Fatalf("a deleted template credential = %v", err)
	}

	q = newTestQueue(fakeRenderer{}, fakeCreds{}, fakeTemplates{byID: map[uuid.UUID]TemplateRow{templateID: repoTmpl}}, fakeBastions{})
	q.SetRepoSource(fakeRepos{byID: map[uuid.UUID]RepoRef{repoID: {ID: repoID, URL: "ssh://git@example.org/x.git", Branch: "main"}}})
	if err := q.buildPayload(context.Background(), job, &workerpb.Job{}); err == nil || !strings.Contains(err.Error(), "no vault resolver wired") {
		t.Fatalf("vault identities without a resolver = %v", err)
	}
}

// TestBuildPayloadRunDropsOnlyTheHostBehindAChangedBastion: of two hosts,
// the one whose route dials a jump host with a changed key is dropped and
// the claim renders the other alone; a jump host without a credential
// ships an empty credential id in its place. A failing second render fails
// the claim.
func TestBuildPayloadRunDropsOnlyTheHostBehindAChangedBastion(t *testing.T) {
	org, templateID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	blockedHost, keptHost := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	changed, plainHop, keyedHop, hopCred := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	both := render.Inventory{Doc: map[string]any{"all": map[string]any{}}, Connections: map[string]render.Connection{
		"blocked": {HostID: blockedHost, Bastions: []uuid.UUID{changed}},
		"kept":    {HostID: keptHost, Bastions: []uuid.UUID{plainHop, keyedHop}},
	}}
	keptOnly := render.Inventory{Doc: map[string]any{"all": map[string]any{}}, Connections: map[string]render.Connection{
		"kept": {HostID: keptHost, Bastions: []uuid.UUID{plainHop, keyedHop}},
	}}
	templates := fakeTemplates{byID: map[uuid.UUID]TemplateRow{templateID: {ID: templateID, PlaybookInline: "- hosts: all\n"}}}
	bastions := fakeBastions{byID: map[uuid.UUID]sshconf.Bastion{
		plainHop: {ID: plainHop}, keyedHop: {ID: keyedHop, CredentialID: &hopCred},
	}}
	creds := fakeCreds{secrets: map[uuid.UUID]credentials.Secret{hopCred: {Password: "hop-pw"}}}
	job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindRun, TemplateID: &templateID, HostIDs: []uuid.UUID{blockedHost, keptHost}}

	var scopes []render.Scope
	q := newTestQueue(seqRenderer{results: []render.Inventory{both, keptOnly}, scopes: &scopes}, creds, templates, bastions)
	q.SetKeyPins(fakePins{changedBastions: map[uuid.UUID]bool{changed: true}})
	out := &workerpb.Job{}
	if err := q.buildPayload(context.Background(), job, out); err != nil {
		t.Fatalf("buildPayload: %v", err)
	}
	if len(scopes) != 2 || len(scopes[1].HostIDs) != 1 || scopes[1].HostIDs[0] != keptHost {
		t.Fatalf("scopes rendered = %+v, want the second with the kept host alone", scopes)
	}
	if _, ok := out.Connections["blocked"]; ok || out.Connections["kept"] == "" {
		t.Fatalf("connections = %v, want the kept host only", out.Connections)
	}
	var conn claimConnection
	if err := json.Unmarshal([]byte(out.Connections["kept"]), &conn); err != nil {
		t.Fatal(err)
	}
	if len(conn.BastionCredentialIDs) != 2 || conn.BastionCredentialIDs[0] != "" || conn.BastionCredentialIDs[1] != hopCred.String() {
		t.Fatalf("bastion credential ids = %q, want an empty one for the hop without a credential", conn.BastionCredentialIDs)
	}
	if out.Credentials[hopCred.String()] == "" {
		t.Fatalf("the keyed hop's credential does not ship: %v", out.Credentials)
	}

	scopes = nil
	q = newTestQueue(seqRenderer{results: []render.Inventory{both}, errs: []error{nil, errors.New("renderer down")}, scopes: &scopes},
		creds, templates, bastions)
	q.SetKeyPins(fakePins{changedBastions: map[uuid.UUID]bool{changed: true}})
	if err := q.buildPayload(context.Background(), job, &workerpb.Job{}); err == nil || !strings.Contains(err.Error(), "render snapshot: renderer down") {
		t.Fatalf("a failing second render = %v", err)
	}
}

// TestBuildPayloadRefusesUnenforceableBastionPins: a route through a jump
// host needs the bastion pin source, and a pinned jump host needs its full
// public key; a claim missing either fails closed.
func TestBuildPayloadRefusesUnenforceableBastionPins(t *testing.T) {
	org, hostID, hopID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	inv := render.Inventory{Doc: map[string]any{}, Connections: map[string]render.Connection{
		"web1": {HostID: hostID, Bastions: []uuid.UUID{hopID}},
	}}
	bastions := fakeBastions{byID: map[uuid.UUID]sshconf.Bastion{hopID: {ID: hopID}}}
	job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindAdhoc, HostIDs: []uuid.UUID{hostID}}

	q := newTestQueue(fakeRenderer{inv: inv}, fakeCreds{}, fakeTemplates{}, bastions)
	q.pins, q.knownHosts = fakePins{}, fakePins{}
	if err := q.buildPayload(context.Background(), job, &workerpb.Job{}); err == nil || !strings.Contains(err.Error(), "no bastion key pin source wired") {
		t.Fatalf("no bastion pin source = %v", err)
	}

	q = newTestQueue(fakeRenderer{inv: inv}, fakeCreds{}, fakeTemplates{}, bastions)
	q.pins, q.knownHosts = fakePins{}, fakePins{}
	q.bastionPins = failingPubs{fakePins{bastionByID: map[uuid.UUID]string{hopID: "SHA256:hop"}}}
	if err := q.buildPayload(context.Background(), job, &workerpb.Job{}); err == nil || !strings.Contains(err.Error(), "resolve pinned bastion public keys: pub keys unavailable") {
		t.Fatalf("unreadable bastion public keys = %v", err)
	}
}

// TestBuildPayloadConnectionTestEdges: the probe falls back to the host's
// name when the snapshot holds no usable address, reads a port the
// snapshot decoded as a float, ships each pinned hop's fingerprint, and
// fails closed on a hop without a pin source or a payload that does not
// open.
func TestBuildPayloadConnectionTestEdges(t *testing.T) {
	org, hostID, hopID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	inv := render.Inventory{
		Doc: map[string]any{"_meta": map[string]any{"hostvars": map[string]any{
			"web1": map[string]any{"ansible_host": 42, "ansible_port": float64(2200), "ansible_user": "probe"},
		}}},
		Connections: map[string]render.Connection{"web1": {HostID: hostID, Bastions: []uuid.UUID{hopID}}},
	}
	bastions := fakeBastions{byID: map[uuid.UUID]sshconf.Bastion{hopID: {ID: hopID, Address: "10.0.0.9", Port: 22}}}
	job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindConnectionTest, HostIDs: []uuid.UUID{hostID}}

	q := newTestQueue(fakeRenderer{inv: inv}, fakeCreds{}, fakeTemplates{}, bastions)
	q.SetKeyPins(fakePins{bastionByID: map[uuid.UUID]string{hopID: "SHA256:hop"}})
	out := &workerpb.Job{}
	if err := q.buildPayload(context.Background(), job, out); err != nil {
		t.Fatalf("buildPayload: %v", err)
	}
	var payload struct {
		Host struct {
			Address  string `json:"address"`
			Port     int    `json:"port"`
			Username string `json:"username"`
		} `json:"host"`
	}
	if err := json.Unmarshal([]byte(out.KindPayload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Host.Address != "web1" || payload.Host.Port != 2200 || payload.Host.Username != "probe" {
		t.Fatalf("host = %+v, want the name as address and port 2200", payload.Host)
	}
	if out.BastionHostKeys[hopID.String()] != "SHA256:hop" {
		t.Fatalf("bastion host keys = %v", out.BastionHostKeys)
	}

	q = newTestQueue(fakeRenderer{inv: inv}, fakeCreds{}, fakeTemplates{}, bastions)
	q.pins = fakePins{}
	if err := q.buildPayload(context.Background(), job, &workerpb.Job{}); err == nil || !strings.Contains(err.Error(), "no bastion key pin source wired") {
		t.Fatalf("a hop without a pin source = %v", err)
	}

	q = newTestQueue(fakeRenderer{inv: inv}, fakeCreds{}, fakeTemplates{}, bastions)
	q.SetKeyPins(fakePins{})
	for name, payload := range map[string]string{
		"not base64":         `"!!not base64!!"`,
		"not sealed by this": `"` + base64.StdEncoding.EncodeToString([]byte("plain")) + `"`,
	} {
		bad := job
		bad.Payload = json.RawMessage(payload)
		if err := q.buildPayload(context.Background(), bad, &workerpb.Job{}); err == nil || !strings.Contains(err.Error(), "job payload") {
			t.Errorf("%s: buildPayload = %v, want the payload refused", name, err)
		}
	}
}

// TestResolveClaimVaultIdentitiesFailures: the claim's pre-commit record
// of the vault identities reports why it cannot resolve them (the claim
// then records nothing and the payload build fails the job).
func TestResolveClaimVaultIdentitiesFailures(t *testing.T) {
	org, templateID, repoID, cred := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	templates := fakeTemplates{byID: map[uuid.UUID]TemplateRow{templateID: {ID: templateID, PlaybookRepo: &repoID, PlaybookPath: "site.yml",
		VaultIdentities: []VaultIdentity{{CredentialID: cred, Label: "prod"}}}}}
	job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, Kind: KindRun, TemplateID: &templateID}

	q := newTestQueue(fakeRenderer{}, fakeCreds{}, templates, fakeBastions{})
	if _, err := q.resolveClaimVaultIdentities(context.Background(), job); err == nil || !strings.Contains(err.Error(), "no repo source wired") {
		t.Fatalf("no repo source = %v", err)
	}
	q.SetRepoSource(fakeRepos{err: errors.New("repos down")})
	if _, err := q.resolveClaimVaultIdentities(context.Background(), job); err == nil || !strings.Contains(err.Error(), "resolve repo "+repoID.String()+": repos down") {
		t.Fatalf("a failing repo source = %v", err)
	}
	q.SetRepoSource(fakeRepos{byID: map[uuid.UUID]RepoRef{repoID: {ID: repoID}}})
	if _, err := q.resolveClaimVaultIdentities(context.Background(), job); err == nil || !strings.Contains(err.Error(), "no vault resolver wired") {
		t.Fatalf("no vault resolver = %v", err)
	}
	q.SetVaultResolver(fakeVaultResolver{})
	got, err := q.resolveClaimVaultIdentities(context.Background(), job)
	if err != nil || len(got) != 1 || got[0].Label != "prod" || !got[0].FromTemplate {
		t.Fatalf("resolved = %+v, %v", got, err)
	}
}

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) { return 0, errors.New("no entropy") }

func TestNewTokenReportsAFailingSource(t *testing.T) {
	q := newTestQueue(fakeRenderer{}, fakeCreds{}, fakeTemplates{}, fakeBastions{})
	q.rand = failingReader{}
	if _, err := q.newToken(); err == nil || !strings.Contains(err.Error(), "generate binding token: no entropy") {
		t.Fatalf("newToken = %v", err)
	}
}

func TestParsePlaybookRefMalformedRepoRefs(t *testing.T) {
	id := uuid.Must(uuid.NewV7())
	for ref, want := range map[string]struct {
		id     uuid.UUID
		sub    string
		isRepo bool
	}{
		"- hosts: all":                     {uuid.Nil, "", false},
		"repo:" + id.String() + ":a/b.yml": {id, "a/b.yml", true},
		"repo:" + id.String():              {uuid.Nil, "", true},
		"repo:not-a-uuid:site.yml":         {uuid.Nil, "", true},
	} {
		gotID, gotSub, gotRepo := parsePlaybookRef(ref)
		if gotID != want.id || gotSub != want.sub || gotRepo != want.isRepo {
			t.Errorf("parsePlaybookRef(%q) = %v, %q, %v; want %v, %q, %v", ref, gotID, gotSub, gotRepo, want.id, want.sub, want.isRepo)
		}
	}
}
