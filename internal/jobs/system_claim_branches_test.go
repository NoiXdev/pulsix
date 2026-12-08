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
	"github.com/noixdev/pulsix/internal/db"
	"github.com/noixdev/pulsix/internal/inventory/render"
	"github.com/noixdev/pulsix/internal/pb/workerpb"
	"github.com/noixdev/pulsix/internal/sshconf"
)

// sealFor seals plain for job with q's box, in the stored sealed-string form.
func sealFor(t *testing.T, q *SQLQueue, job Job, plain []byte) json.RawMessage {
	t.Helper()
	sealed, err := q.box.SealAAD(plain, JobAAD(job.OrgID, job.ID))
	if err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(`"` + base64.StdEncoding.EncodeToString(sealed) + `"`)
}

// TestBuildPayloadSystemKindsRefuseUnreadablePayloads: a bootstrap,
// revocation or sync whose stored payload does not open, or opens to
// something that is not JSON, fails the claim instead of running with
// half a payload.
func TestBuildPayloadSystemKindsRefuseUnreadablePayloads(t *testing.T) {
	org, hostID, repoID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	renderer := fakeRenderer{inv: render.Inventory{
		Doc:         map[string]any{"all": map[string]any{}},
		Connections: map[string]render.Connection{"web1": {HostID: hostID}},
	}}
	newQ := func() *SQLQueue {
		q := newTestQueue(renderer, fakeCreds{}, fakeTemplates{}, fakeBastions{})
		q.SetKeyPins(fakePins{})
		q.SetRepoSource(fakeRepos{byID: map[uuid.UUID]RepoRef{repoID: {ID: repoID}}})
		return q
	}
	notBase64 := json.RawMessage(`"!!not base64!!"`)
	for name, tc := range map[string]struct {
		kind    Kind
		hosts   []uuid.UUID
		payload func(q *SQLQueue, job Job) json.RawMessage
		want    string
	}{
		"bootstrap, not base64": {KindBootstrap, []uuid.UUID{hostID},
			func(*SQLQueue, Job) json.RawMessage { return notBase64 }, "decode job payload"},
		"bootstrap, not JSON": {KindBootstrap, []uuid.UUID{hostID},
			func(q *SQLQueue, j Job) json.RawMessage { return sealFor(t, q, j, []byte("not json")) }, "kind payload"},
		"revocation, not base64": {KindRevokeKey, []uuid.UUID{hostID},
			func(*SQLQueue, Job) json.RawMessage { return notBase64 }, "decode job payload"},
		"sync, not base64": {KindSyncRepo, []uuid.UUID{},
			func(*SQLQueue, Job) json.RawMessage { return notBase64 }, "decode job payload"},
	} {
		t.Run(name, func(t *testing.T) {
			q := newQ()
			job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: uuid.Must(uuid.NewV7()), Kind: tc.kind, HostIDs: tc.hosts}
			job.Payload = tc.payload(q, job)
			err := q.buildPayload(db.WithOrgScope(context.Background(), org), job, &workerpb.Job{})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("buildPayload = %v, want %q", err, tc.want)
			}
		})
	}
}

// TestBuildPayloadRotateHostRefusesAChangedJumpHost: a rotation of a host
// routed through a jump host whose key changed is not dialed.
func TestBuildPayloadRotateHostRefusesAChangedJumpHost(t *testing.T) {
	org, hostID, credID, hopID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	q := newTestQueue(fakeRenderer{inv: render.Inventory{
		Doc:         map[string]any{"all": map[string]any{}},
		Connections: map[string]render.Connection{"web1": {HostID: hostID, CredentialID: &credID, Bastions: []uuid.UUID{hopID}}},
	}}, fullProbeCreds{}, fakeTemplates{}, fakeBastions{byID: map[uuid.UUID]sshconf.Bastion{hopID: {ID: hopID, Address: "10.0.0.1", Port: 22}}})
	q.SetKeyPins(fakePins{changedBastions: map[uuid.UUID]bool{hopID: true}})
	raw, err := json.Marshal(rotationJobPayload{CredentialID: credID, Target: rotationTarget{Kind: rotationTargetHost, ID: hostID},
		NewPublicKey: "pub", NewPrivateKey: credentials.Secret{PrivateKey: "pem"}})
	if err != nil {
		t.Fatal(err)
	}
	job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: uuid.Must(uuid.NewV7()), Kind: KindRotateKey, HostIDs: []uuid.UUID{hostID}}
	job.Payload = sealFor(t, q, job, raw)
	err = q.buildPayload(db.WithOrgScope(context.Background(), org), job, &workerpb.Job{})
	if !errors.Is(err, ErrHostKeyChanged) || !strings.Contains(err.Error(), hopID.String()) {
		t.Fatalf("buildPayload = %v, want the changed jump host refused", err)
	}
}

// TestBuildPayloadRotateBastionTargetNeedsItsHopsFullKeys: a jump host
// target reached through a pinned hop ships that hop's pin only with its
// full public key; a hop pinned without one, or whose keys cannot be read,
// fails the claim with the remedy or the cause.
func TestBuildPayloadRotateBastionTargetNeedsItsHopsFullKeys(t *testing.T) {
	org, credID, hopCredID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	targetID, outerID := uuid.Must(uuid.NewV7()), uuid.Must(uuid.NewV7())
	bastions := fakeBastions{byID: map[uuid.UUID]sshconf.Bastion{
		targetID: {ID: targetID, Name: "jump-01", Address: "10.0.0.9", Port: 22, CredentialID: &credID, ViaBastionID: &outerID},
		outerID:  {ID: outerID, Name: "edge-01", Address: "10.0.0.8", Port: 22, CredentialID: &hopCredID},
	}}
	creds := fakeCreds{
		secrets: map[uuid.UUID]credentials.Secret{credID: {Password: "old"}, hopCredID: {Password: "edge"}},
		metas:   map[uuid.UUID]credentials.Credential{credID: {ID: credID, Kind: credentials.KindSSHKey, Username: "ansible"}},
	}
	rotate := func(pins BastionPinSource) (*workerpb.Job, error) {
		q := newTestQueue(fakeRenderer{}, creds, fakeTemplates{}, bastions)
		q.bastionPins = pins
		raw, err := json.Marshal(rotationJobPayload{CredentialID: credID, Target: rotationTarget{Kind: rotationTargetBastion, ID: targetID},
			NewPublicKey: "pub", NewPrivateKey: credentials.Secret{PrivateKey: "pem"}})
		if err != nil {
			t.Fatal(err)
		}
		job := Job{ID: uuid.Must(uuid.NewV7()), OrgID: org, ZoneID: uuid.Must(uuid.NewV7()), Kind: KindRotateKey, HostIDs: []uuid.UUID{}}
		job.Payload = sealFor(t, q, job, raw)
		out := &workerpb.Job{}
		return out, q.buildPayload(db.WithOrgScope(context.Background(), org), job, out)
	}

	out, err := rotate(fakePins{bastionByID: map[uuid.UUID]string{outerID: "SHA256:edge"}, bastionPubByID: map[uuid.UUID]string{outerID: "ssh-ed25519 EDGE"}})
	if err != nil {
		t.Fatalf("buildPayload: %v", err)
	}
	if out.BastionHostKeys[outerID.String()] != "SHA256:edge" || out.BastionKnownHosts[outerID.String()] != "ssh-ed25519 EDGE" {
		t.Fatalf("hop pins = %v / %v", out.BastionHostKeys, out.BastionKnownHosts)
	}
	if _, err := rotate(fakePins{bastionByID: map[uuid.UUID]string{outerID: "SHA256:edge"}}); err == nil ||
		!strings.Contains(err.Error(), "pinned before full jump host keys were recorded") {
		t.Fatalf("a hop pinned without its full key = %v", err)
	}
	if _, err := rotate(failingPubs{fakePins{bastionByID: map[uuid.UUID]string{outerID: "SHA256:edge"}}}); err == nil ||
		!strings.Contains(err.Error(), "resolve pinned bastion public keys: pub keys unavailable") {
		t.Fatalf("unreadable hop keys = %v", err)
	}
}
