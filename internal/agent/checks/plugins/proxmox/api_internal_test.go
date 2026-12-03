package proxmox

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestFlexValuesReadTheirForms pins what the API's loose booleans and
// numbers accept, and that anything else is refused with the raw value.
func TestFlexValuesReadTheirForms(t *testing.T) {
	bools := []struct {
		in      string
		want    bool
		wantErr string
	}{
		{in: `true`, want: true},
		{in: `"1"`, want: true},
		{in: `0`, want: false},
		{in: `null`, want: false},
		{in: `""`, want: false},
		{in: `"yes"`, wantErr: `not a boolean: "yes"`},
	}
	for _, tc := range bools {
		var b flexBool
		err := json.Unmarshal([]byte(tc.in), &b)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("flexBool(%s) err = %v; want %q", tc.in, err, tc.wantErr)
			}
			continue
		}
		if err != nil || bool(b) != tc.want {
			t.Fatalf("flexBool(%s) = %v, %v; want %v", tc.in, b, err, tc.want)
		}
	}

	nums := []struct {
		in      string
		want    float64
		wantErr string
	}{
		{in: `12.5`, want: 12.5},
		{in: `"101"`, want: 101},
		{in: `null`, want: 0},
		{in: `""`, want: 0},
		{in: `"lots"`, wantErr: `not a number: "lots"`},
	}
	for _, tc := range nums {
		n := flexNum(7) // a value that must be overwritten
		err := json.Unmarshal([]byte(tc.in), &n)
		if tc.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("flexNum(%s) err = %v; want %q", tc.in, err, tc.wantErr)
			}
			continue
		}
		if err != nil || float64(n) != tc.want {
			t.Fatalf("flexNum(%s) = %v, %v; want %v", tc.in, n, err, tc.want)
		}
	}
}

// TestDecodeNamesThePath: an answer that is not the expected JSON names
// the API path it came from.
func TestDecodeNamesThePath(t *testing.T) {
	if _, err := decode[[]backupEntry]([]byte(`{"not":"a list"}`), "/nodes/pve1/storage/pbs/content"); err == nil || !strings.HasPrefix(err.Error(), "read /nodes/pve1/storage/pbs/content: ") {
		t.Fatalf("decode err = %v", err)
	}
	got, err := decode[[]backupEntry]([]byte(`[{"vmid":"101","ctime":1700000000}]`), "/x")
	if err != nil || len(got) != 1 || vmidString(got[0].VMID) != "101" || got[0].CTime != 1700000000 {
		t.Fatalf("decode = %+v, %v", got, err)
	}
}
