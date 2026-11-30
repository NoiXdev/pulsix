package script

import "strings"

// unixPath is a command's PATH on Unix.
const unixPath = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// darwinRootPath is a command's PATH on a Mac when the agent runs as
// root: the system directories System Integrity Protection keeps, and no
// /usr/local, which Homebrew on Intel Macs and application installers
// (links into user-owned .app bundles) fill whoever owns it.
const darwinRootPath = "/usr/bin:/bin:/usr/sbin:/sbin"

// noPath is the PATH when no directory of unixPath passes the guard: a
// path that names nothing. An empty PATH would not do: an empty element
// is the working directory, and an unset PATH makes a shell use its own
// default, /usr/local/bin included.
const noPath = "/nonexistent"

// windowsVars are copied into a command's environment on Windows when the
// agent's own environment sets them.
var windowsVars = []string{"SystemRoot", "windir", "SystemDrive", "ComSpec", "PATHEXT", "TEMP", "TMP"}

// commandEnv is the environment a command runs with on goos. It is built,
// never inherited, so the agent's token and secrets never reach a script:
// on Unix a fixed PATH and the C locale; on Windows the system's own
// locations, read through lookup from the agent's environment, and a PATH
// of the system directories (from SystemRoot, or windir without it).
//
// safeDir, set when the agent runs as root (rootpath.Guard, backlog
// 7.125), narrows the Unix PATH (commandPath). nil keeps the whole PATH.
func commandEnv(goos string, lookup func(string) (string, bool), safeDir func(string) error) []string {
	if goos != "windows" {
		return []string{"PATH=" + commandPath(goos, safeDir), "LANG=C", "LC_ALL=C"}
	}
	env := make([]string, 0, len(windowsVars)+1)
	for _, name := range windowsVars {
		if v, ok := lookup(name); ok {
			env = append(env, name+"="+v)
		}
	}
	root, ok := lookup("SystemRoot")
	if !ok || root == "" {
		root, ok = lookup("windir")
	}
	if ok && root != "" {
		env = append(env, `PATH=`+root+`\System32;`+root+`;`+root+`\System32\WindowsPowerShell\v1.0`)
	}
	return env
}

// commandPath is a command's Unix PATH on goos. Without safeDir (the
// agent is not root) it is unixPath. As root it keeps only directories
// that pass safeDir, from darwinRootPath on a Mac and from unixPath
// elsewhere: a directory a user may write must not be searched by a
// command running as root. A directory that does not exist is dropped
// too; the PATH is built again for every run. A passing directory says
// nothing about the files in it (a root-owned /usr/local/bin may hold a
// link into a user's application): what env runs is checked
// (checkInterpreters), and what a script runs by name is its author's
// business. With nothing left it is noPath.
func commandPath(goos string, safeDir func(string) error) string {
	if safeDir == nil {
		return unixPath
	}
	dirs := unixPath
	if goos == "darwin" {
		dirs = darwinRootPath
	}
	var keep []string
	for _, dir := range strings.Split(dirs, ":") {
		if safeDir(dir) == nil {
			keep = append(keep, dir)
		}
	}
	if len(keep) == 0 {
		return noPath
	}
	return strings.Join(keep, ":")
}
