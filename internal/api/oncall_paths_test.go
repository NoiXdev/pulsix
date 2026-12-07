package api_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"testing"

	"github.com/noixdev/pulsix/internal/api/apitest"
)

// TestOncallRotationListUpdateAndRefusals: the list shows what was
// created; an update at the current revision is answered with the new
// values, a stale one with 412; a taken name is 409, a malformed roster
// bound 400; a deleted rotation leaves the list.
func TestOncallRotationListUpdateAndRefusals(t *testing.T) {
	s := apitest.New(t)
	org, tok := s.OrgWithToken(t)
	ch := s.SeedChannel(t, org)
	base := "/api/v1/orgs/" + org.String() + "/oncall-rotations"
	body := func(name string) map[string]any {
		return map[string]any{"name": name, "period_days": 7, "anchor": "2026-01-05T09:00:00+01:00", "timezone": "Europe/Berlin", "channels": []string{ch.String()}}
	}
	type rotation struct {
		ID         string `json:"id"`
		Name       string `json:"name"`
		PeriodDays int    `json:"period_days"`
		Revision   int64  `json:"revision"`
	}
	create := func(name string) rotation {
		t.Helper()
		resp := s.Post(t, tok, base, body(name))
		if resp.Code != http.StatusCreated {
			t.Fatalf("create %s = %d: %s", name, resp.Code, resp.Body)
		}
		var out struct {
			Rotation rotation `json:"rotation"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Rotation
	}
	db, ops := create("db team"), create("ops team")

	list := func() []rotation {
		t.Helper()
		resp := s.Get(t, tok, base)
		if resp.Code != http.StatusOK {
			t.Fatalf("list = %d: %s", resp.Code, resp.Body)
		}
		var out struct {
			Rotations []rotation `json:"rotations"`
		}
		if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out.Rotations
	}
	if got := list(); len(got) != 2 {
		t.Fatalf("list = %+v, want both", got)
	}

	if resp := s.Post(t, tok, base, body("db team")); resp.Code != http.StatusConflict {
		t.Fatalf("taken name = %d: %s", resp.Code, resp.Body)
	}
	updated := body("db team")
	updated["period_days"] = 14
	if resp := s.Patch(t, tok, base+"/"+db.ID, `"999"`, updated); resp.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale revision = %d: %s", resp.Code, resp.Body)
	}
	resp := s.Patch(t, tok, base+"/"+db.ID, `"`+strconv.FormatInt(db.Revision, 10)+`"`, updated)
	if resp.Code != http.StatusOK {
		t.Fatalf("update = %d: %s", resp.Code, resp.Body)
	}
	var out struct {
		Rotation rotation `json:"rotation"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &out); err != nil || out.Rotation.PeriodDays != 14 {
		t.Fatalf("updated = %+v, %v", out.Rotation, err)
	}
	if resp := s.Get(t, tok, base+"/"+db.ID+"/shifts?from=2026-01-05T00:00:00Z&to=soon"); resp.Code != http.StatusBadRequest {
		t.Fatalf("malformed to = %d: %s", resp.Code, resp.Body)
	}
	if resp := s.Delete(t, tok, base+"/"+ops.ID, ""); resp.Code != http.StatusOK {
		t.Fatalf("delete = %d: %s", resp.Code, resp.Body)
	}
	if got := list(); len(got) != 1 || got[0].ID != db.ID {
		t.Fatalf("list after the delete = %+v", got)
	}
}
