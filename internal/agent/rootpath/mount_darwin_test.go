package rootpath

import (
	"syscall"
	"testing"
)

func TestMountReason(t *testing.T) {
	if got := mountReason(0); got != "" {
		t.Errorf("mounted by root: %q", got)
	}
	if got, want := mountReason(501), "on a file system mounted by uid 501"; got != want {
		t.Errorf("mounted by 501: %q, want %q", got, want)
	}
}

// TestUserMountOfTheSystemVolume: the root file system was mounted by
// root.
func TestUserMountOfTheSystemVolume(t *testing.T) {
	for _, p := range []string{"/", "/usr/bin", "/System"} {
		if reason, err := userMount(p); err != nil || reason != "" {
			t.Errorf("userMount(%s) = %q, %v", p, reason, err)
		}
	}
}

// TestUserMountRefusesAMountAUserMade: a mount on this Mac that a user
// made (a share, a disk image, an FSKit or macFUSE file system) is
// refused at its mount point; skipped when there is none.
func TestUserMountRefusesAMountAUserMade(t *testing.T) {
	n, err := syscall.Getfsstat(nil, 1) // MNT_WAIT
	if err != nil || n == 0 {
		t.Skipf("getfsstat: %v", err)
	}
	all := make([]syscall.Statfs_t, n)
	if n, err = syscall.Getfsstat(all, 1); err != nil {
		t.Skipf("getfsstat: %v", err)
	}
	for _, st := range all[:n] {
		if st.Owner == 0 {
			continue
		}
		on := cString(st.Mntonname[:])
		reason, err := userMount(on)
		if err != nil {
			continue // gone, or not ours to stat
		}
		if want := mountReason(st.Owner); reason != want {
			t.Fatalf("userMount(%s) = %q, want %q", on, reason, want)
		}
		return
	}
	t.Skip("no mount made by a user here")
}

func cString(b []int8) string {
	out := make([]byte, 0, len(b))
	for _, c := range b {
		if c == 0 {
			break
		}
		out = append(out, byte(c))
	}
	return string(out)
}
