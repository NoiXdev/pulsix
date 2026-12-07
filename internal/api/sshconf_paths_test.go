package api_test

import (
	"net/http"
	"testing"
)

// TestBastionReadsAndRefusals: the jump host list and read show what was
// created, an update is answered with the new values, and malformed or
// unknown ids, a taken name and a key pin without an observation are
// refused with the matching status and change nothing.
func TestBastionReadsAndRefusals(t *testing.T) {
	f := newSSHFixture(t, "bastion-paths-org")
	var a, b bastionBody
	decodeInto(t, postJSON(t, f.c, f.org+"/bastions", map[string]any{"name": "a", "address": "a.example", "username": "ops"}), &a)
	decodeInto(t, postJSON(t, f.c, f.org+"/bastions", map[string]any{"name": "b", "address": "b.example", "username": "ops"}), &b)

	var list struct {
		Bastions []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"bastions"`
	}
	decodeInto(t, requestJSON(t, f.c, http.MethodGet, f.org+"/bastions", nil), &list)
	if len(list.Bastions) != 2 {
		t.Fatalf("list = %+v, want a and b", list)
	}
	seen := map[string]string{}
	for _, x := range list.Bastions {
		seen[x.ID] = x.Name
	}
	if seen[a.Bastion.ID] != "a" || seen[b.Bastion.ID] != "b" {
		t.Fatalf("list = %+v", list)
	}

	var got bastionBody
	decodeInto(t, requestJSON(t, f.c, http.MethodGet, f.org+"/bastions/"+a.Bastion.ID, nil), &got)
	if got.Bastion.Name != "a" || got.Bastion.Port != 22 {
		t.Fatalf("read a = %+v", got)
	}

	var updated bastionBody
	resp := requestJSON(t, f.c, http.MethodPatch, f.org+"/bastions/"+a.Bastion.ID, map[string]any{"name": "a2", "address": "a2.example", "port": 2200, "username": "root", "via_bastion_id": b.Bastion.ID})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("update: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	decodeInto(t, resp, &updated)
	if updated.Bastion.Name != "a2" || updated.Bastion.Port != 2200 || updated.Bastion.ViaBastionID == nil || *updated.Bastion.ViaBastionID != b.Bastion.ID {
		t.Fatalf("updated = %+v", updated)
	}

	const unknown = "00000000-0000-7000-8000-000000000000"
	fp := "SHA256:" + "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	cases := []struct {
		name, method, url string
		body              any
		want              int
	}{
		{"read a malformed id", http.MethodGet, f.org + "/bastions/nope", nil, http.StatusBadRequest},
		{"read an unknown id", http.MethodGet, f.org + "/bastions/" + unknown, nil, http.StatusNotFound},
		{"create with a malformed credential", http.MethodPost, f.org + "/bastions", map[string]any{"name": "c", "address": "c.example", "username": "ops", "credential_id": "nope"}, http.StatusBadRequest},
		{"create via a malformed jump host", http.MethodPost, f.org + "/bastions", map[string]any{"name": "c", "address": "c.example", "username": "ops", "via_bastion_id": "nope"}, http.StatusBadRequest},
		{"create with a taken name", http.MethodPost, f.org + "/bastions", map[string]any{"name": "b", "address": "c.example", "username": "ops"}, http.StatusConflict},
		{"update with a malformed credential", http.MethodPatch, f.org + "/bastions/" + b.Bastion.ID, map[string]any{"name": "b", "address": "b.example", "username": "ops", "credential_id": "nope"}, http.StatusBadRequest},
		{"update a malformed id", http.MethodPatch, f.org + "/bastions/nope", map[string]any{"name": "b", "address": "b.example", "username": "ops"}, http.StatusBadRequest},
		{"pin on a malformed id", http.MethodPut, f.org + "/bastions/nope/host-key", map[string]any{"fingerprint": fp}, http.StatusBadRequest},
		{"pin on an unknown jump host", http.MethodPut, f.org + "/bastions/" + unknown + "/host-key", map[string]any{"fingerprint": fp}, http.StatusNotFound},
		{"pin with no observation", http.MethodPut, f.org + "/bastions/" + b.Bastion.ID + "/host-key", map[string]any{"fingerprint": fp}, http.StatusUnprocessableEntity},
		{"clear the pin of a malformed id", http.MethodDelete, f.org + "/bastions/nope/host-key", nil, http.StatusBadRequest},
		{"clear the pin of an unknown jump host", http.MethodDelete, f.org + "/bastions/" + unknown + "/host-key", nil, http.StatusNotFound},
		{"zone default with a malformed jump host", http.MethodPut, f.org + "/zones/" + f.zoneID + "/bastion", map[string]any{"bastion_id": "nope"}, http.StatusBadRequest},
		{"host ssh of a malformed id", http.MethodGet, f.org + "/hosts/nope/ssh", nil, http.StatusBadRequest},
		{"host ssh with a malformed jump host", http.MethodPut, f.org + "/hosts/" + f.hostID + "/ssh", map[string]any{"bastion_mode": "explicit", "bastion_id": "nope"}, http.StatusBadRequest},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if resp := requestJSON(t, f.c, c.method, c.url, c.body); resp.StatusCode != c.want {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, c.want, mustReadBody(t, resp))
			}
		})
	}

	// The pin cleared on a jump host that has none is still a success.
	if resp := requestJSON(t, f.c, http.MethodDelete, f.org+"/bastions/"+b.Bastion.ID+"/host-key", nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("clear an absent pin: %d %s", resp.StatusCode, mustReadBody(t, resp))
	}
	decodeInto(t, requestJSON(t, f.c, http.MethodGet, f.org+"/bastions", nil), &list)
	if len(list.Bastions) != 2 {
		t.Fatalf("after the refusals: %+v", list)
	}
}
