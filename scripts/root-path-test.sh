#!/usr/bin/env bash
# root-path-test.sh — proves root_only_path (deploy/agent/macos/pkg/
# pathcheck.sh, and the identical copy in deploy/install.sh) accepts a
# path only when every component is a real directory owned by root (or
# the uid a test names) that neither group nor others can write: the
# check that keeps the root agent's binary out of reach of other users
# (backlog 3.137c, review finding 4).
#
# Usage: scripts/root-path-test.sh

set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd)"
lib="$repo/deploy/agent/macos/pkg/pathcheck.sh"
# shellcheck source=/dev/null # pathcheck.sh is checked on its own
. "$lib"

fail=0
bad() {
	echo "root-path-test: $case_name: $*" >&2
	fail=1
}

case_name=postinstall_uses_it
# shellcheck disable=SC2016 # the literal text of the scripts is searched
grep -Fq '. "$scripts/pathcheck.sh"' "$repo/deploy/agent/macos/pkg/postinstall" || bad "postinstall does not source the check"
# shellcheck disable=SC2016 # the literal text of the scripts is searched
grep -Fq 'root_only_path "$bin_dir"' "$repo/deploy/agent/macos/pkg/postinstall" || bad "postinstall does not check its binary directory"
# shellcheck disable=SC2016 # the literal text of the scripts is searched
grep -Fq 'root_only_path "$BIN_DIR"' "$repo/deploy/install.sh" || bad "install.sh does not check its binary directory"
# The helper directory the root agent searches (backlog 7.125).
# shellcheck disable=SC2016 # the literal text of the scripts is searched
grep -Fq 'root_only_path "$helper_dir"' "$repo/deploy/agent/macos/pkg/postinstall" || bad "postinstall does not check the helper directory"
# shellcheck disable=SC2016 # the literal text of the scripts is searched
grep -Fq 'helper_dir="$bin_dir/bin"' "$repo/deploy/agent/macos/pkg/postinstall" || bad "postinstall's helper directory is not /Library/PulsixAgent/bin"
# shellcheck disable=SC2016 # the literal text of the scripts is searched
grep -Fq 'root_only_path "$HELPER_DIR"' "$repo/deploy/install.sh" || bad "install.sh does not check the helper directory"
grep -Fq 'HELPER_DIR="/Library/PulsixAgent/bin"' "$repo/deploy/install.sh" || bad "install.sh's helper directory is not /Library/PulsixAgent/bin"

me="$(id -u)"

# A base whose every ancestor passes for this user: temp dirs under /tmp
# do not (sticky, world-writable), so try a few places.
base=""
for cand in "${TMPDIR:-}" "$HOME" "$repo"; do
	[ -n "$cand" ] && [ -d "$cand" ] || continue
	dir="$(mktemp -d "$cand/rpt.XXXXXX")"
	chmod 755 "$dir"
	if root_only_path "$dir" "$me" 2> /dev/null; then
		base="$dir"
		break
	fi
	rm -rf "$dir"
done
trap '[ -z "$base" ] || rm -rf "$base"' EXIT

case_name=same_function_in_install_sh
fn() { sed -n '/^root_only_path() {$/,/^}$/p' "$1"; }
[ -n "$(fn "$lib")" ] || bad "no root_only_path in $lib"
[ "$(fn "$lib")" = "$(fn "$repo/deploy/install.sh")" ] || bad "install.sh's root_only_path differs from pathcheck.sh's"

case_name=root_path
root_only_path / || bad "/ refused"

if [ -z "$base" ]; then
	echo "root-path-test: no directory with clean ancestors found; the cases below are skipped"
else
	case_name=clean_path
	mkdir -p "$base/a/b"
	chmod 755 "$base/a" "$base/a/b"
	root_only_path "$base/a/b" "$me" || bad "a clean path was refused"

	case_name=other_owner
	out="$(root_only_path "$base/a/b" 2>&1)" && bad "a path this user owns passed as root's"
	case "$out" in *"not root"*) ;; *) bad "message: $out" ;; esac

	case_name=group_writable
	chmod 775 "$base/a"
	out="$(root_only_path "$base/a/b" "$me" 2>&1)" && bad "a group-writable parent passed"
	case "$out" in *"$base/a can be written"*) ;; *) bad "message: $out" ;; esac
	chmod 755 "$base/a"

	case_name=other_writable
	chmod 757 "$base/a/b"
	root_only_path "$base/a/b" "$me" 2> /dev/null && bad "an other-writable directory passed"
	chmod 755 "$base/a/b"

	case_name=sticky_world_writable
	chmod 1777 "$base/a"
	root_only_path "$base/a/b" "$me" 2> /dev/null && bad "a sticky, world-writable parent passed"
	chmod 755 "$base/a"

	case_name=symlink
	ln -s "$base/a" "$base/link"
	out="$(root_only_path "$base/link/b" "$me" 2>&1)" && bad "a path through a symlink passed"
	case "$out" in *"not a real directory"*) ;; *) bad "message: $out" ;; esac
	out="$(root_only_path "$base/link" "$me" 2>&1)" && bad "a symlinked directory passed"

	case_name=missing
	root_only_path "$base/nope" "$me" 2> /dev/null && bad "a missing directory passed"
fi

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "root-path-test: all cases ok"
