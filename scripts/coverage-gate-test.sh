#!/usr/bin/env bash
# coverage-gate-test.sh — proves scripts/coverage-gate.sh hands its
# exclusions to the per-file ratchet (backlog 7.126): cmd/..., the test
# harnesses and generated files never fail the per-file floor, an ordinary
# file under 80 % does unless the legacy list names it, and a failing go
# test skips the ratchet. It runs the gate on a saved go test output and a
# hand-written profile, so no test suite runs; the rules themselves are
# tested in internal/covgate.
#
# Usage: scripts/coverage-gate-test.sh

set -euo pipefail

repo="$(cd "$(dirname "$0")/.." && pwd)"
cd "$repo"
module=$(go list -m)

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

fail=0
bad() {
	echo "coverage-gate-test: $case_name: $*" >&2
	fail=1
}

# One passing package line, so the per-package table has something to pass.
printf 'ok  \t%s/internal/covgate\t0.2s\tcoverage: 97.0%% of statements\n' "$module" >"$work/ok.txt"
printf 'FAIL\t%s/internal/covgate\t0.2s\n' "$module" >"$work/fail.txt"

# Uncovered blocks in an entry point, a harness and a generated file, a
# fully covered file, and internal/covgate/percent.go at 50 %.
mkdir -p "$work/profiles"
cat >"$work/profiles/rest.out" <<EOF
mode: atomic
$module/cmd/manager/main.go:1.1,2.2 40 0
$module/internal/api/apitest/apitest.go:1.1,2.2 40 0
$module/internal/db/gen/accounts.sql.go:1.1,2.2 40 0
$module/internal/covgate/main.go:1.1,2.2 90 1
$module/internal/covgate/percent.go:1.1,2.2 5 1
$module/internal/covgate/percent.go:3.1,4.2 5 0
EOF
echo "90.0" >"$work/baseline"

gate() {
	COVERAGE_GATE_RATCHET="${mode:-enforce}" COVERAGE_GATE_GO_TEST_OUTPUT="$1" COVERAGE_GATE_PROFILE_DIR="$work/profiles" \
		COVERAGE_GATE_OUT_DIR="$work/out" COVERAGE_GATE_GO_LEGACY="$work/legacy" \
		COVERAGE_GATE_GO_BASELINE="$work/baseline" COVERAGE_GATE_BASE_REF=refs/heads/no-such-ref \
		scripts/coverage-gate.sh >"$work/stdout" 2>&1
}

case_name=exclusions_written
echo "# none" >"$work/legacy"
gate "$work/ok.txt" || true
for want in "pkg $module/cmd/manager" "pkg $module/internal/api/apitest" \
	"pkg $module/internal/db/gen" "file $module/internal/db/gen/accounts.sql.go"; do
	grep -qxF "$want" "$work/out/exclusions.txt" || bad "exclusions.txt lacks: $want"
done

case_name=unlisted_file_under_floor_fails
echo "# none" >"$work/legacy"
if gate "$work/ok.txt"; then
	bad "gate passed"
fi
grep -q "FAIL  internal/covgate/percent.go at 50.00 % is under the 80 % floor" "$work/stdout" || bad "no failure for percent.go"
if grep -E "FAIL  (cmd/|internal/api/apitest|internal/db/gen)" "$work/stdout"; then
	bad "an excluded file was checked"
fi
grep -q "list-grew warning is skipped" "$work/stdout" || bad "no note about the skipped warning"

case_name=report_mode_does_not_fail
echo "# none" >"$work/legacy"
mode=report gate "$work/ok.txt" || bad "report mode failed: $(cat "$work/stdout")"
grep -q "FAIL  internal/covgate/percent.go at 50.00 %" "$work/stdout" || bad "report mode hid the failure"
grep -q "coverage ratchet, Go: report only" "$work/stdout" || bad "no report-only line"

case_name=report_mode_still_fails_bad_input
echo "nonsense" >"$work/legacy"
if mode=report gate "$work/ok.txt"; then
	bad "report mode passed a malformed list"
fi

case_name=listed_file_passes
printf '50.0\tinternal/covgate/percent.go\n' >"$work/legacy"
gate "$work/ok.txt" || bad "gate failed: $(cat "$work/stdout")"
grep -q "coverage ratchet, Go: pass" "$work/stdout" || bad "no pass line"

case_name=failing_tests_skip_the_ratchet
echo "# none" >"$work/legacy"
if gate "$work/fail.txt"; then
	bad "gate passed with a failing package"
fi
grep -q "coverage ratchet, Go: skipped, go test failed" "$work/stdout" || bad "ratchet not skipped"

if [ "$fail" -ne 0 ]; then
	echo "--- last gate output:" >&2
	cat "$work/stdout" >&2
	exit 1
fi
echo "coverage-gate-test: ok"
