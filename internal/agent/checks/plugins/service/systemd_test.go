package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestSystemdUnitName(t *testing.T) {
	cases := []struct{ in, want string }{
		{"sshd", "sshd.service"},
		{"sshd.service", "sshd.service"},
		{"ssh.socket", "ssh.socket"},
		{"apt-daily.timer", "apt-daily.timer"},
		{"getty@tty1", "getty@tty1.service"},
		{"getty@tty1.service", "getty@tty1.service"},
		{"php8.2-fpm", "php8.2-fpm.service"},
		{"var-lib.mount", "var-lib.mount"},
		{"user.slice", "user.slice"},
		{"foo.Service", "foo.Service.service"}, // systemd suffixes are case-sensitive
		{"", ".service"},
	}
	for _, tc := range cases {
		if got := systemdUnitName(tc.in); got != tc.want {
			t.Errorf("systemdUnitName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// fakeSystemd answers like ListUnitsByNames for one name: names absent
// from units are skipped (found false), as systemd skips a name it does
// not accept as a unit name.
type fakeSystemd struct {
	units map[string]systemdUnit
	err   error
	asked []string
}

func (f *fakeSystemd) query(_ context.Context, name string) (systemdUnit, bool, error) {
	f.asked = append(f.asked, name)
	if f.err != nil {
		return systemdUnit{}, false, f.err
	}
	u, ok := f.units[name]
	return u, ok, nil
}

func TestSystemdStates(t *testing.T) {
	active := systemdUnit{LoadState: "loaded", ActiveState: "active"}
	failed := systemdUnit{LoadState: "loaded", ActiveState: "failed"}
	notFound := systemdUnit{LoadState: "not-found", ActiveState: "inactive"}
	cases := []struct {
		name      string
		units     map[string]systemdUnit
		requested []string
		want      map[string]string
		wantAsked []string
	}{
		{
			name:      "no suffix",
			units:     map[string]systemdUnit{"sshd.service": active},
			requested: []string{"sshd"},
			want:      map[string]string{"sshd": "active"},
			wantAsked: []string{"sshd.service"},
		},
		{
			// systemd answers an alias under the unit's real id
			// (ssh.service); the fake's key is what was asked, the
			// answer carries no name the mapping could depend on.
			name:      "alias",
			units:     map[string]systemdUnit{"sshd.service": active},
			requested: []string{"sshd.service"},
			want:      map[string]string{"sshd.service": "active"},
			wantAsked: []string{"sshd.service"},
		},
		{
			name:      "not found",
			units:     map[string]systemdUnit{"ghost.service": notFound},
			requested: []string{"ghost"},
			want:      map[string]string{"ghost": "unknown"},
			wantAsked: []string{"ghost.service"},
		},
		{
			name:      "skipped by systemd",
			units:     map[string]systemdUnit{},
			requested: []string{"bad name"},
			want:      map[string]string{"bad name": "unknown"},
			wantAsked: []string{"bad name.service"},
		},
		{
			name: "mixed",
			units: map[string]systemdUnit{
				"sshd.service":       active,
				"cron.service":       failed,
				"ghost.service":      notFound,
				"php8.2-fpm.service": active,
			},
			requested: []string{"sshd", "bad name", "cron.service", "ghost", "php8.2-fpm"},
			want: map[string]string{
				"sshd": "active", "bad name": "unknown", "cron.service": "failed",
				"ghost": "unknown", "php8.2-fpm": "active",
			},
			wantAsked: []string{"sshd.service", "bad name.service", "cron.service", "ghost.service", "php8.2-fpm.service"},
		},
		{
			name:      "same unit two spellings",
			units:     map[string]systemdUnit{"sshd.service": active},
			requested: []string{"sshd", "sshd.service"},
			want:      map[string]string{"sshd": "active", "sshd.service": "active"},
			wantAsked: []string{"sshd.service"},
		},
		{
			name:      "duplicate name",
			units:     map[string]systemdUnit{"cron.service": failed},
			requested: []string{"cron", "cron"},
			want:      map[string]string{"cron": "failed"},
			wantAsked: []string{"cron.service"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeSystemd{units: tc.units}
			got, err := systemdStates(context.Background(), f.query, tc.requested)
			if err != nil {
				t.Fatalf("systemdStates: %v", err)
			}
			labels := make(map[string]string, len(got))
			for k, r := range got {
				if r.Err != nil {
					t.Fatalf("%q: unexpected error %v", k, r.Err)
				}
				labels[k] = r.Label
			}
			if !reflect.DeepEqual(labels, tc.want) {
				t.Errorf("labels = %v, want %v", labels, tc.want)
			}
			if !reflect.DeepEqual(f.asked, tc.wantAsked) {
				t.Errorf("asked = %v, want %v", f.asked, tc.wantAsked)
			}
		})
	}
}

func TestSystemdStatesQueryErrorFailsTheBatch(t *testing.T) {
	f := &fakeSystemd{err: errors.New("bus gone")}
	_, err := systemdStates(context.Background(), f.query, []string{"sshd", "cron"})
	if err == nil || !strings.Contains(err.Error(), "bus gone") || !strings.Contains(err.Error(), "sshd.service") {
		t.Fatalf("err = %v, want the query error naming the unit", err)
	}
	if len(f.asked) != 1 {
		t.Errorf("asked = %v, want to stop at the first error", f.asked)
	}
}

func TestSystemdStatesStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f := &fakeSystemd{}
	if _, err := systemdStates(ctx, f.query, []string{"sshd"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if len(f.asked) != 0 {
		t.Errorf("asked = %v, want nothing after cancel", f.asked)
	}
}
