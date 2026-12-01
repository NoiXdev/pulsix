#!/usr/bin/env bash
# agent-prebuilt-test.sh — proves scripts/agent-prebuilt.sh swaps the
# signed macOS agents into a dist only when the set is complete, was made
# for this release tag and from this build, and the Mach-O check
# (machosigcheck, here a fake that records its arguments) accepts each
# file as this build plus a signature. Anything off fails before a single
# file is replaced; a dist without a prebuilt directory is left alone
# unless signed files are required. The macOS package (backlog 3.137c)
# goes into the installers directory only when it matches its checksum
# and the package check (pkgcheck, a fake here too) accepts it as the
# signed package of exactly these agents; an unsigned one is left out.
# A live run requires it unless --pkg-optional (backlog 3.141) says the
# signing run skipped it.
#
# Usage: scripts/agent-prebuilt-test.sh

set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/agent-prebuilt.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

if command -v sha256sum > /dev/null 2>&1; then
	sha256_of() { sha256sum "$1" | cut -d ' ' -f1; }
else
	sha256_of() { shasum -a 256 "$1" | cut -d ' ' -f1; }
fi

checker="$work/machosigcheck"
cat > "$checker" <<'FAKE'
#!/bin/sh
echo "$*" >> "$FAKE_LOG"
[ -z "${FAKE_CHECK_FAIL:-}" ] || { echo "machosigcheck: $3: not the unsigned build plus a signature" >&2; exit 1; }
FAKE
chmod +x "$checker"
export FAKE_LOG="$work/checker.log"

pkg_checker="$work/pkgcheck"
cat > "$pkg_checker" <<'FAKE'
#!/bin/sh
echo "$*" >> "$FAKE_PKG_LOG"
exit "${FAKE_PKG_STATUS:-0}"
FAKE
chmod +x "$pkg_checker"
export FAKE_PKG_LOG="$work/pkgcheck.log"

tag=v1.2.0-rc.1
team=5V8ZCK434F

fail=0
bad() {
	echo "agent-prebuilt-test: $case_name: $*" >&2
	fail=1
}

setup() {
	rm -rf "$work/dist" "$work/prebuilt" "$work/installers"
	mkdir "$work/dist"
	: > "$FAKE_LOG"
	: > "$FAKE_PKG_LOG"
	unset FAKE_CHECK_FAIL FAKE_PKG_STATUS
}

pkg=pulsix-agent-darwin-universal.pkg

# prebuilt_pkg <bytes>: the package and its checksum in the prebuilt dir.
prebuilt_pkg() {
	printf '%s' "$1" > "$work/prebuilt/$pkg"
	(cd "$work/prebuilt" && printf '%s  %s\n' "$(sha256_of "$pkg")" "$pkg" > "$pkg.sha256")
}

# with_pkg_set: both agents signed, plus the package.
with_pkg_set() {
	dist_pair "$arm" "arm build"
	dist_pair "$intel" "intel build"
	prebuilt "$arm" "arm build+signature" "arm build"
	prebuilt "$intel" "intel build+signature" "intel build"
	prebuilt_pkg "the package"
}

dist_pair() { # <name> <bytes>: the dist's own build
	printf '%s' "$2" > "$work/dist/$1"
	(cd "$work/dist" && printf '%s  %s\n' "$(sha256_of "$1")" "$1" > "$1.sha256")
}

# prebuilt <name> <signed-bytes> <unsigned-bytes>: a signed binary, its
# checksum, the checksum of the binary it was signed from, and the tag.
prebuilt() {
	mkdir -p "$work/prebuilt"
	printf '%s' "$2" > "$work/prebuilt/$1"
	(cd "$work/prebuilt" && printf '%s  %s\n' "$(sha256_of "$1")" "$1" > "$1.sha256")
	printf '%s' "$3" > "$work/unsigned"
	printf '%s  %s\n' "$(sha256_of "$work/unsigned")" "$1" > "$work/prebuilt/$1.unsigned.sha256"
	echo "$tag" > "$work/prebuilt/release-tag"
}

snapshot() {
	for f in "$work/dist"/*; do
		echo "== ${f##*/}"
		cat "$f"
	done
}

# run_script [flags...]: the prebuilt and dist dirs come last.
run_script() {
	status=0
	out="$("$script" --checker "$checker" --tag "$tag" "$@" "$work/prebuilt" "$work/dist" 2>&1)" || status=$?
}

want_fail() {
	[ "$status" -ne 126 ] && [ "$status" -ne 127 ] || bad "script did not run: $out"
	[ "$status" -ne 0 ] || bad "expected a non-zero exit, got 0: $out"
}
want_ok() {
	[ "$status" -eq 0 ] || bad "expected exit 0, got $status: $out"
}
want_untouched() {
	[ "$(snapshot)" = "$before" ] || bad "the dist changed"
}
want_message() {
	case "$out" in *"$1"*) ;; *) bad "message does not say '$1': $out" ;; esac
}
want_no_check() {
	[ ! -s "$FAKE_LOG" ] || bad "ran the Mach-O check: $(cat "$FAKE_LOG")"
}

arm=pulsix-agent-darwin-arm64
intel=pulsix-agent-darwin-amd64
linux=pulsix-agent-linux-amd64

case_name=apply
setup
dist_pair "$arm" "arm build"
dist_pair "$linux" "linux build"
prebuilt "$arm" "arm build+signature" "arm build"
linux_before="$(cat "$work/dist/$linux" "$work/dist/$linux.sha256")"
run_script --require-signed
want_ok
[ "$(cat "$work/dist/$arm")" = "arm build+signature" ] || bad "did not embed the signed binary"
[ "$(cat "$work/dist/$arm.sha256")" = "$(sha256_of "$work/dist/$arm")  $arm" ] ||
	bad "the checksum is not the signed binary's: $(cat "$work/dist/$arm.sha256")"
[ "$(cat "$work/dist/$linux" "$work/dist/$linux.sha256")" = "$linux_before" ] || bad "touched the linux binary"
[ -z "$(find "$work/dist" -name '*.unsigned.sha256' -o -name release-tag)" ] || bad "left bookkeeping files in the dist"
# The check ran against the dist's own build, before it was replaced.
[ "$(cat "$FAKE_LOG")" = "-team $team $work/prebuilt/$arm $work/dist/$arm" ] ||
	bad "the Mach-O check was not run as expected: $(cat "$FAKE_LOG")"

case_name=checker_refuses
setup
export FAKE_CHECK_FAIL=1
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+other code" "arm build"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "not the unsigned build plus a signature"

case_name=no_prebuilt_dir
setup
dist_pair "$arm" "arm build"
before="$(snapshot)"
run_script
want_ok
want_untouched

case_name=no_prebuilt_dir_required
setup
dist_pair "$arm" "arm build"
before="$(snapshot)"
run_script --require-signed
want_fail
want_untouched

case_name=unsigned_skip_mode
# Without signing credentials the prebuilt binary is the build itself.
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build" "arm build"
before="$(snapshot)"
run_script
want_ok
want_untouched
want_no_check

case_name=unsigned_when_required
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build" "arm build"
before="$(snapshot)"
run_script --require-signed
want_fail
want_untouched
want_message "not signed"

case_name=incomplete_set
setup
dist_pair "$arm" "arm build"
dist_pair "$intel" "intel build"
prebuilt "$arm" "arm build+signature" "arm build"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "$intel"

case_name=tag_mismatch
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
echo v1.2.0-rc.2 > "$work/prebuilt/release-tag"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "v1.2.0-rc.2"
want_message "$tag"

case_name=missing_release_tag
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
rm "$work/prebuilt/release-tag"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "has no release-tag"

case_name=signed_from_another_build
setup
dist_pair "$arm" "arm build v2"
prebuilt "$arm" "arm build v1+signature" "arm build v1"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "$arm"
want_no_check

case_name=signed_checksum_mismatch
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
printf 'tampered' > "$work/prebuilt/$arm"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=missing_unsigned_checksum
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
rm "$work/prebuilt/$arm.unsigned.sha256"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message ".unsigned.sha256 next to it"

case_name=missing_checksum
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
rm "$work/prebuilt/$arm.sha256"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=orphan_checksum
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
cp "$work/prebuilt/$arm.sha256" "$work/prebuilt/$intel.sha256"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "has no binary next to it"

case_name=orphan_unsigned_checksum
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
cp "$work/prebuilt/$arm.unsigned.sha256" "$work/prebuilt/$intel.unsigned.sha256"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "has no binary next to it"

case_name=not_in_dist
setup
dist_pair "$linux" "linux build"
prebuilt "$arm" "arm build+signature" "arm build"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "no counterpart"

case_name=not_darwin
setup
dist_pair "$linux" "linux build"
prebuilt "$linux" "linux build+signature" "linux build"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=empty_prebuilt_dir
setup
dist_pair "$arm" "arm build"
mkdir "$work/prebuilt"
echo "$tag" > "$work/prebuilt/release-tag"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=prebuilt_is_a_file
setup
dist_pair "$arm" "arm build"
echo hi > "$work/prebuilt"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_message "not a directory"

case_name=dist_missing
setup
rm -rf "$work/dist"
prebuilt "$arm" "arm build+signature" "arm build"
run_script
want_fail
want_message "does not exist"

case_name=foreign_file
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
echo hi > "$work/prebuilt/notes.txt"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=all_or_nothing
# The second binary is bad: the first must not have been swapped in.
setup
dist_pair "$arm" "arm build"
dist_pair "$intel" "intel build"
prebuilt "$arm" "arm build+signature" "arm build"
prebuilt "$intel" "intel build+signature" "another intel build"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=two_binaries
setup
dist_pair "$arm" "arm build"
dist_pair "$intel" "intel build"
prebuilt "$arm" "arm build+signature" "arm build"
prebuilt "$intel" "intel build+signature" "intel build"
run_script --require-signed
want_ok
[ "$(cat "$work/dist/$arm")" = "arm build+signature" ] || bad "did not embed $arm"
[ "$(cat "$work/dist/$intel")" = "intel build+signature" ] || bad "did not embed $intel"
[ "$(wc -l < "$FAKE_LOG")" -eq 2 ] || bad "expected two Mach-O checks: $(cat "$FAKE_LOG")"

case_name=pkg_apply
setup
with_pkg_set
run_script --require-signed --pkg-checker "$pkg_checker" --installers "$work/installers"
want_ok
[ "$(cat "$work/installers/$pkg")" = "the package" ] || bad "did not embed the package"
[ "$(cat "$work/installers/$pkg.sha256")" = "$(sha256_of "$work/installers/$pkg")  $pkg" ] || bad "the package's checksum is wrong"
# Checked against the signed agents that end up in the dist.
[ "$(cat "$FAKE_PKG_LOG")" = "-team $team -require-signed $work/prebuilt/$pkg $work/prebuilt/$intel $work/prebuilt/$arm" ] ||
	bad "the package check was not run as expected: $(cat "$FAKE_PKG_LOG")"
[ "$(cat "$work/dist/$arm")" = "arm build+signature" ] || bad "did not embed $arm"

case_name=pkg_valid_now
setup
with_pkg_set
run_script --require-signed --pkg-checker "$pkg_checker" --installers "$work/installers" --pkg-valid-now
want_ok
[ "$(cat "$FAKE_PKG_LOG")" = "-team $team -require-signed -valid-now $work/prebuilt/$pkg $work/prebuilt/$intel $work/prebuilt/$arm" ] ||
	bad "the package check was not asked for a certificate valid now: $(cat "$FAKE_PKG_LOG")"

case_name=pkg_unsigned_not_embedded
setup
with_pkg_set
export FAKE_PKG_STATUS=3
run_script --pkg-checker "$pkg_checker" --installers "$work/installers"
want_ok
want_message "not embedding it"
[ ! -e "$work/installers/$pkg" ] || bad "embedded an unsigned package"
[ "$(cat "$FAKE_PKG_LOG")" = "-team $team $work/prebuilt/$pkg $work/prebuilt/$intel $work/prebuilt/$arm" ] ||
	bad "the package check was not run as expected: $(cat "$FAKE_PKG_LOG")"

case_name=pkg_refused
setup
with_pkg_set
export FAKE_PKG_STATUS=1
before="$(snapshot)"
run_script --pkg-checker "$pkg_checker" --installers "$work/installers"
want_fail
want_message "is not the signed package of these agents"
want_untouched
[ ! -e "$work/installers" ] || bad "created the installers directory"

case_name=pkg_checksum_mismatch
setup
with_pkg_set
printf 'x' >> "$work/prebuilt/$pkg"
run_script --pkg-checker "$pkg_checker" --installers "$work/installers"
want_fail
want_message "$pkg does not match its .sha256"
[ ! -s "$FAKE_PKG_LOG" ] || bad "checked a package with a wrong checksum"

case_name=pkg_orphan_checksum
setup
with_pkg_set
rm "$work/prebuilt/$pkg"
run_script --pkg-checker "$pkg_checker" --installers "$work/installers"
want_fail
want_message "has no package next to it"

case_name=pkg_without_installers
setup
with_pkg_set
run_script
want_fail
want_message "no --installers directory"

case_name=pkg_required_but_missing
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
run_script --require-signed --pkg-checker "$pkg_checker" --installers "$work/installers"
want_fail
want_message "a signed package is required"

# A release whose signing run skipped the package (backlog 3.141): the
# signed agents still go in, no installer does.
case_name=pkg_optional_missing
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
run_script --require-signed --pkg-checker "$pkg_checker" --installers "$work/installers" --pkg-optional
want_ok
want_message "without the macOS package"
[ "$(cat "$work/dist/$arm")" = "arm build+signature" ] || bad "did not embed the signed binary"
[ ! -e "$work/installers" ] || bad "created an installers directory without a package"
[ ! -s "$FAKE_PKG_LOG" ] || bad "ran the package check without a package: $(cat "$FAKE_PKG_LOG")"

# --pkg-optional never relaxes the check of a package that is there.
case_name=pkg_optional_present_still_checked
setup
with_pkg_set
run_script --require-signed --pkg-checker "$pkg_checker" --installers "$work/installers" --pkg-optional
want_ok
[ "$(cat "$work/installers/$pkg")" = "the package" ] || bad "did not embed the package"
[ "$(cat "$FAKE_PKG_LOG")" = "-team $team -require-signed $work/prebuilt/$pkg $work/prebuilt/$intel $work/prebuilt/$arm" ] ||
	bad "the package check was not run as expected: $(cat "$FAKE_PKG_LOG")"

case_name=pkg_optional_present_refused
setup
with_pkg_set
export FAKE_PKG_STATUS=1
before="$(snapshot)"
run_script --require-signed --pkg-checker "$pkg_checker" --installers "$work/installers" --pkg-optional
want_fail
want_message "is not the signed package of these agents"
want_untouched
[ ! -e "$work/installers" ] || bad "created the installers directory"

case_name=pkg_absent_is_fine
setup
dist_pair "$arm" "arm build"
prebuilt "$arm" "arm build+signature" "arm build"
run_script --pkg-checker "$pkg_checker" --installers "$work/installers"
want_ok
[ ! -e "$work/installers" ] || bad "created an installers directory without a package"

case_name=usage
for args in "" "--checker $checker --tag $tag onlyone" "--tag $tag a b" "--checker $checker a b" "--bogus a b" \
	"--checker $checker --tag $tag --installers x a b" "--checker $checker --tag $tag --pkg-checker x a b" \
	"--checker $checker --tag $tag --pkg-valid-now a b" "--checker $checker --tag $tag --pkg-optional a b"; do
	status=0
	# shellcheck disable=SC2086 # the argument list is split on purpose
	out="$("$script" $args 2>&1)" || status=$?
	[ "$status" -eq 2 ] || bad "expected exit 2 for '$args', got $status: $out"
done

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "agent-prebuilt-test: all cases ok"
