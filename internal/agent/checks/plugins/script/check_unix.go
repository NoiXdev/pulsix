//go:build !windows

package script

import (
	"errors"
	"strings"

	"github.com/noixdev/pulsix/internal/agent/rootpath"
)

// Check walks path with rootpath (Inspect): every directory a name is
// looked up in, links and their targets included, and the regular file
// the path names must be owned by root and writable by neither group nor
// others, and lie on no file system a user mounted (Linux FUSE, a macOS
// mount whose owner is not root). Only owner and mode bits are read; an
// access control list that grants another user write access (macOS ACLs,
// Linux POSIX ACLs beyond the group bits) is not seen. Network file
// systems (NFS, SMB) mounted by root report owners the agent cannot
// verify; they are judged by what they report.
//
// A path that names no regular file (missing, a directory, a device, a
// path below a file) is errNotFile once the directories on its way, and a
// directory it names, passed. A refusal says why without a path:
// "owned by uid 1000, not by root" for the file, "its directory is …",
// "a directory on its way is …" or "the directory it names is …" for a
// directory.
func (fileChecker) Check(path string, _ pathForm) error {
	if !strings.HasPrefix(path, "/") {
		return contextFor("check "+path, errors.New("not an absolute path"))
	}
	kind, err := rootpath.Inspect(path)
	var unsafe *rootpath.UnsafeError
	switch {
	case errors.As(err, &unsafe):
		return refuse(unixReason(unsafe))
	case err != nil:
		return contextFor("check "+path, err)
	case kind == rootpath.File:
		return nil
	}
	return errNotFile
}

// unixReason words a rootpath refusal by the part the refused place plays.
func unixReason(u *rootpath.UnsafeError) string {
	switch u.Role {
	case rootpath.RoleFile:
		return u.Reason
	case rootpath.RoleHolder:
		return "its directory is " + u.Reason
	case rootpath.RoleNamed:
		return "the directory it names is " + u.Reason
	}
	return "a directory on its way is " + u.Reason
}
