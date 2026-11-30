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
# The directories are made through make_root_dir, which refuses a planted
# symbolic link before any chown or chmod (backlog 7.125 fix round 2).
# shellcheck disable=SC2016 # the literal text of the scripts is searched
for want in 'make_root_dir "$bin_dir"' 'make_root_dir "$helper_dir"' 'helper_dir="$bin_dir/bin"'; do
	grep -Fq "$want" "$repo/deploy/agent/macos/pkg/postinstall" || bad "postinstall lacks: $want"
done
# shellcheck disable=SC2016 # the literal text of the scripts is searched
for want in 'make_root_dir "$BIN_DIR"' 'make_root_dir "$HELPER_DIR"' 'HELPER_DIR="/Library/PulsixAgent/bin"'; do
	grep -Fq "$want" "$repo/deploy/install.sh" || bad "install.sh lacks: $want"
done
# Nothing chowns or chmods those directories outside make_root_dir.
for f in "$repo/deploy/agent/macos/pkg/postinstall" "$repo/deploy/install.sh"; do
	# shellcheck disable=SC2016 # the literal text of the scripts is searched
	if grep -En '^[[:space:]]*(chown|chmod) .*"\$(bin_dir|helper_dir|BIN_DIR|HELPER_DIR)"' "$f"; then
		bad "$f changes a directory's owner or mode outside make_root_dir"
	fi
done

me="$(id -u)"

stat_mode() {
	case "$(uname -s)" in
	Darwin) stat -f '%Lp' "$1" ;;
	*) stat -c '%a' "$1" ;;
	esac
}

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
fn() { sed -n "/^$2() {\$/,/^}\$/p" "$1"; }
for f in root_only_path make_root_dir; do
	[ -n "$(fn "$lib" "$f")" ] || bad "no $f in $lib"
	[ "$(fn "$lib" "$f")" = "$(fn "$repo/deploy/install.sh" "$f")" ] || bad "install.sh's $f differs from pathcheck.sh's"
done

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

	case_name=make_root_dir_refuses_a_link
	mkdir "$base/target"
	chmod 700 "$base/target"
	ln -s "$base/target" "$base/planted"
	out="$(make_root_dir "$base/planted" 2>&1)" && bad "a planted link was accepted"
	case "$out" in *"is a symbolic link"*) ;; *) bad "message: $out" ;; esac
	[ "$(stat_mode "$base/target")" = 700 ] || bad "the link's target was chmodded: $(stat_mode "$base/target")"
	[ -L "$base/planted" ] || bad "the link was replaced"
fi

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "root-path-test: all cases ok"
