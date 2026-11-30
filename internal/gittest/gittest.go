// Package gittest gives tests that run git for a throwaway repository an
// environment that does not depend on the developer's own git setup. A
// global config can force commit signing with a key that is locked, which
// makes every `git commit` of a fixture fail (backlog 7.124).
package gittest

import "os"

// Env returns the process environment extended so that git ignores the
// user's and the system's configuration and uses a fixed identity. Assign
// it to exec.Cmd.Env of every git command a test runs.
func Env() []string {
	return append(os.Environ(),
		"GIT_AUTHOR_NAME=pulsix", "GIT_AUTHOR_EMAIL=pulsix@example.org",
		"GIT_COMMITTER_NAME=pulsix", "GIT_COMMITTER_EMAIL=pulsix@example.org",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
	)
}
