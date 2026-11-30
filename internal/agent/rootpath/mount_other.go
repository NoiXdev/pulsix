//go:build !linux && !darwin && !windows

package rootpath

// userMount recognises no user mount: only Linux's FUSE and macOS's
// "mounted by" are read.
func userMount(string) (string, error) { return "", nil }
