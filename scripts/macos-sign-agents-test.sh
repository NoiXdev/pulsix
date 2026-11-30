#!/usr/bin/env bash
# macos-sign-agents-test.sh — proves scripts/macos-sign-agents.sh signs
# and notarizes the darwin agent binaries the way a release relies on:
# only darwin binaries are touched, nothing unverified is signed, a
# signature must carry the Developer ID authority and the hardened
# runtime, notarization must be accepted, and the checksums are rewritten
# from the signed bytes only then. A live run without credentials fails;
# a dry run and a skipped run change nothing.
#
# It runs against fakes of codesign, security, ditto and xcrun on PATH,
# so it needs neither a Mac nor credentials. The fake codesign "signs" a
# file by appending a marker line naming the identity; the fake ditto
# writes the files it was given into the "zip" one after another, so the
# test can see what was submitted.
#
# Usage: scripts/macos-sign-agents-test.sh

set -euo pipefail

script="$(cd "$(dirname "$0")" && pwd)/macos-sign-agents.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

mkdir "$work/bin"

cat > "$work/bin/codesign" <<'FAKE'
#!/bin/sh
set -eu
echo "codesign $*" >> "$FAKE_LOG"
case "$1" in
--force)
	# codesign --force --options runtime --timestamp --sign <id> <file>
	[ "$2 $3 $4 $5" = "--options runtime --timestamp --sign" ] || exit 2
	printf '\n#signed-by:%s\n' "$6" >> "$7"
	;;
--verify)
	[ "$2" = "--strict" ] || exit 2
	tail -n 1 "$3" | grep -q '^#signed-by:' || { echo "$3: code object is not signed at all" >&2; exit 1; }
	;;
-dvv)
	{
		echo "Executable=$2"
		if [ -n "${FAKE_NO_RUNTIME:-}" ]; then
			echo "CodeDirectory v=20400 size=100 flags=0x0(none) hashes=1+2 location=embedded"
		else
			echo "CodeDirectory v=20500 size=100 flags=0x10000(runtime) hashes=1+2 location=embedded"
		fi
		echo "Authority=${FAKE_AUTHORITY:-Developer ID Application: Example Org (TEAMID1234)}"
		echo "Authority=Developer ID Certification Authority"
	} >&2
	;;
*) exit 2 ;;
esac
FAKE

cat > "$work/bin/security" <<'FAKE'
#!/bin/sh
set -eu
echo "security $*" >> "$FAKE_LOG"
[ "$*" = "find-identity -v -p codesigning" ] || exit 2
printf '%s' "${FAKE_IDENTITIES:-}"
echo "     N valid identities found"
FAKE

cat > "$work/bin/ditto" <<'FAKE'
#!/bin/sh
set -eu
echo "ditto $*" >> "$FAKE_LOG"
[ "$1 $2" = "-c -k" ] || exit 2
for f in "$3"/*; do
	echo "== ${f##*/}"
	cat "$f"
done > "$4"
FAKE

cat > "$work/bin/xcrun" <<'FAKE'
#!/bin/sh
set -eu
echo "xcrun $*" >> "$FAKE_LOG"
case "$1 $2" in
"notarytool submit")
	cp "$3" "$FAKE_SUBMITTED"
	if [ -n "${FAKE_NOTARY_GARBAGE:-}" ]; then
		echo "Error: HTTP status code: 401. Unable to authenticate."
		exit 1
	fi
	status="${FAKE_NOTARY_STATUS:-Accepted}"
	printf '{"id":"0000-1111","message":"Processing complete","status":"%s"}\n' "$status"
	[ "$status" = Accepted ]
	;;
"notarytool log")
	echo "fake notary log for $3"
	;;
*) exit 2 ;;
esac
FAKE

chmod +x "$work/bin/"*

export PATH="$work/bin:$PATH"
export FAKE_LOG="$work/tools.log"
export FAKE_SUBMITTED="$work/submitted.zip"

one_identity='  1) 0123456789ABCDEF0123456789ABCDEF01234567 "Developer ID Application: Example Org (TEAMID1234)"
  2) 89ABCDEF0123456789ABCDEF0123456789ABCDEF "Developer ID Installer: Example Org (TEAMID1234)"
'

if command -v sha256sum > /dev/null 2>&1; then
	sha256_of() { sha256sum "$1" | cut -d ' ' -f1; }
else
	sha256_of() { shasum -a 256 "$1" | cut -d ' ' -f1; }
fi

fail=0
bad() {
	echo "macos-sign-agents-test: $case_name: $*" >&2
	fail=1
}

# Each case starts from a fresh dist, call log and the default fakes,
# with credentials present.
setup() {
	rm -rf "$work/dist" "$FAKE_LOG" "$FAKE_SUBMITTED" "$work/key.p8"
	mkdir "$work/dist"
	: > "$FAKE_LOG"
	echo "fake key" > "$work/key.p8"
	export APPLE_API_KEY="$work/key.p8" APPLE_API_KEY_ID=KEYID APPLE_API_ISSUER=ISSUER
	export FAKE_IDENTITIES="$one_identity"
	unset MACOS_SIGN_IDENTITY FAKE_NO_RUNTIME FAKE_NOTARY_STATUS FAKE_NOTARY_GARBAGE FAKE_AUTHORITY
}

dist_pair() { # <name> <binary-bytes>
	printf '%s' "$2" > "$work/dist/$1"
	(cd "$work/dist" && printf '%s  %s\n' "$(sha256_of "$1")" "$1" > "$1.sha256")
}

snapshot() { # the dist's names and bytes, to prove nothing changed
	for f in "$work/dist"/*; do
		echo "== ${f##*/}"
		cat "$f"
	done
}

# run_script [args...]: stores status in $status and output in $out.
run_script() {
	status=0
	out="$("$script" "$@" "$work/dist" 2>&1)" || status=$?
}

want_fail() {
	# 126/127 mean the script could not even start: not a rejection.
	[ "$status" -ne 126 ] && [ "$status" -ne 127 ] || bad "script did not run: $out"
	[ "$status" -ne 0 ] || bad "expected a non-zero exit, got 0: $out"
}
want_ok() {
	[ "$status" -eq 0 ] || bad "expected exit 0, got $status: $out"
}
want_signed() { # <name>: signed, and its .sha256 is the signed bytes'
	tail -n 1 "$work/dist/$1" | grep -q '^#signed-by:' || bad "$1 is not signed"
	[ "$(cat "$work/dist/$1.sha256")" = "$(sha256_of "$work/dist/$1")  $1" ] ||
		bad "$1.sha256 does not match the signed file: $(cat "$work/dist/$1.sha256")"
}
want_untouched() { # compare with a snapshot taken before the run
	[ "$(snapshot)" = "$before" ] || bad "the dist changed"
}
want_no_apple_tool() {
	if grep -Eq '^(codesign|xcrun|ditto|security) ' "$FAKE_LOG"; then
		bad "called an Apple tool: $(cat "$FAKE_LOG")"
	fi
}

arm=pulsix-agent-darwin-arm64
intel=pulsix-agent-darwin-amd64
linux=pulsix-agent-linux-amd64

case_name=sign_ok
setup
dist_pair "$arm" "arm payload"
dist_pair "$intel" "intel payload"
dist_pair "$linux" "linux payload"
linux_before="$(cat "$work/dist/$linux" "$work/dist/$linux.sha256")"
run_script
want_ok
want_signed "$arm"
want_signed "$intel"
[ "$(cat "$work/dist/$linux" "$work/dist/$linux.sha256")" = "$linux_before" ] || bad "touched the linux binary"
grep -Fxq "codesign --force --options runtime --timestamp --sign 0123456789ABCDEF0123456789ABCDEF01234567 $work/dist/$arm" "$FAKE_LOG" ||
	bad "did not sign $arm with hardened runtime, timestamp and the identity's hash: $(cat "$FAKE_LOG")"
if grep -q "$linux" "$FAKE_LOG"; then bad "passed the linux binary to a tool"; fi
[ "$(grep -c '^xcrun notarytool submit' "$FAKE_LOG")" -eq 1 ] || bad "expected one notarization submission"
grep -Eq "^xcrun notarytool submit .* --key $work/key.p8 --key-id KEYID --issuer ISSUER --wait --timeout 45m --output-format json\$" "$FAKE_LOG" ||
	bad "notarytool was not called with the API key and --wait: $(cat "$FAKE_LOG")"
# The submission holds exactly the signed darwin binaries.
for name in "$arm" "$intel"; do
	grep -Fxq "== $name" "$FAKE_SUBMITTED" || bad "$name was not submitted"
done
grep -Fq "linux payload" "$FAKE_SUBMITTED" && bad "submitted the linux binary"
[ "$(grep -c '^#signed-by:' "$FAKE_SUBMITTED")" -eq 2 ] || bad "submitted unsigned bytes"

case_name=explicit_identity
setup
export MACOS_SIGN_IDENTITY="Developer ID Application: Someone (X)"
export FAKE_IDENTITIES=""
dist_pair "$arm" "arm payload"
run_script
want_ok
want_signed "$arm"
grep -Fq -- "--sign Developer ID Application: Someone (X) $work/dist/$arm" "$FAKE_LOG" || bad "ignored MACOS_SIGN_IDENTITY"
if grep -q '^security ' "$FAKE_LOG"; then bad "searched the keychain despite MACOS_SIGN_IDENTITY"; fi

case_name=dry_run
setup
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script --dry-run
want_ok
want_untouched
want_no_apple_tool
case "$out" in *"$arm"*) ;; *) bad "dry run does not name what it would sign: $out" ;; esac

case_name=dry_run_still_validates
setup
dist_pair "$arm" "arm payload"
echo "deadbeef  $arm" > "$work/dist/$arm.sha256"
run_script --dry-run
want_fail

case_name=missing_credentials
setup
unset APPLE_API_KEY APPLE_API_KEY_ID APPLE_API_ISSUER
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_no_apple_tool
case "$out" in *APPLE_API_KEY*) ;; *) bad "message does not name the missing credential: $out" ;; esac

case_name=skip_without_credentials
setup
unset APPLE_API_KEY APPLE_API_KEY_ID APPLE_API_ISSUER
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script --skip-without-credentials
want_ok
want_untouched
want_no_apple_tool

case_name=skip_with_partial_credentials
setup
unset APPLE_API_ISSUER
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script --skip-without-credentials
want_fail
want_untouched
want_no_apple_tool
case "$out" in *APPLE_API_ISSUER*) ;; *) bad "message does not name the missing credential: $out" ;; esac

case_name=skip_with_credentials_signs
setup
dist_pair "$arm" "arm payload"
run_script --skip-without-credentials
want_ok
want_signed "$arm"

case_name=key_file_missing
setup
rm "$work/key.p8"
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script
want_fail
want_untouched
want_no_apple_tool

case_name=checksum_mismatch
setup
dist_pair "$arm" "arm payload"
printf 'tampered' > "$work/dist/$arm"
before="$(snapshot)"
run_script
want_fail
want_untouched
if grep -q '^codesign ' "$FAKE_LOG"; then bad "signed a binary that does not match its checksum"; fi

case_name=missing_checksum
setup
dist_pair "$arm" "arm payload"
rm "$work/dist/$arm.sha256"
run_script
want_fail
if grep -q '^codesign ' "$FAKE_LOG"; then bad "signed a binary without a checksum"; fi

case_name=no_darwin_binaries
setup
dist_pair "$linux" "linux payload"
run_script
want_fail
want_no_apple_tool

case_name=identity_none
setup
export FAKE_IDENTITIES='  1) 89ABCDEF0123456789ABCDEF0123456789ABCDEF "Developer ID Installer: Example Org (TEAMID1234)"
'
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=identity_two
setup
export FAKE_IDENTITIES="$one_identity  3) FEDCBA9876543210FEDCBA9876543210FEDCBA98 \"Developer ID Application: Other Org (OTHER12345)\"
"
dist_pair "$arm" "arm payload"
before="$(snapshot)"
run_script
want_fail
want_untouched

case_name=no_runtime
setup
export FAKE_NO_RUNTIME=1
dist_pair "$arm" "arm payload"
run_script
want_fail
case "$out" in *runtime*) ;; *) bad "message does not name the hardened runtime: $out" ;; esac
if grep -q '^xcrun ' "$FAKE_LOG"; then bad "submitted a binary without the hardened runtime"; fi

case_name=wrong_authority
setup
export FAKE_AUTHORITY="Apple Development: Someone (X)"
dist_pair "$arm" "arm payload"
run_script
want_fail
if grep -q '^xcrun ' "$FAKE_LOG"; then bad "submitted a binary not signed with Developer ID"; fi

case_name=notary_rejected
setup
export FAKE_NOTARY_STATUS=Invalid
dist_pair "$arm" "arm payload"
sum_before="$(cat "$work/dist/$arm.sha256")"
run_script
want_fail
# The checksum still names the unsigned bytes: a half-done run is rejected
# by every consumer that verifies it.
[ "$(cat "$work/dist/$arm.sha256")" = "$sum_before" ] || bad "rewrote the checksum after a rejected notarization"
# Apple's log says why; it is printed, read with the same key.
case "$out" in *"fake notary log for 0000-1111"*) ;; *) bad "did not print the notary log: $out" ;; esac
grep -Fxq "xcrun notarytool log 0000-1111 --key $work/key.p8 --key-id KEYID --issuer ISSUER" "$FAKE_LOG" ||
	bad "did not fetch the log with the API key: $(cat "$FAKE_LOG")"

# --wait gave up (--timeout): notarytool exits non-zero with the
# submission still in progress.
case_name=notary_timeout
setup
export FAKE_NOTARY_STATUS="In Progress"
dist_pair "$arm" "arm payload"
run_script
want_fail
case "$out" in *"fake notary log for 0000-1111"*) ;; *) bad "did not print the notary log: $out" ;; esac
case "$out" in *"In Progress"*) ;; *) bad "did not print the submission status: $out" ;; esac

# No JSON at all (an authentication error): fails, and there is no
# submission whose log could be fetched.
case_name=notary_error_without_id
setup
export FAKE_NOTARY_GARBAGE=1
dist_pair "$arm" "arm payload"
run_script
want_fail
case "$out" in *"Unable to authenticate"*) ;; *) bad "did not print notarytool's output: $out" ;; esac
if grep -q '^xcrun notarytool log' "$FAKE_LOG"; then bad "fetched a log without a submission id"; fi

case_name=foreign_darwin_file
setup
dist_pair "$arm" "arm payload"
echo hi > "$work/dist/pulsix-agent-darwin-arm64.bak"
run_script
want_fail
if grep -q '^codesign ' "$FAKE_LOG"; then bad "signed despite a foreign file"; fi

case_name=usage
setup
status=0
out="$("$script" 2>&1)" || status=$?
[ "$status" -eq 2 ] || bad "expected exit 2 without arguments, got $status: $out"

if [ "$fail" -ne 0 ]; then
	exit 1
fi
echo "macos-sign-agents-test: all cases ok"
