#!/usr/bin/env bash
# coverage-gate.sh — per-package statement coverage gate.
#
# Policy (plan Global Constraints): every Go package must be at or above
# 80% statement coverage, and the packages listed in the awk block below --
# the ones carrying auth, tenancy, the database layer, the CA and the
# job and check engines -- at or above 90%. A single blended number
# across the whole module cannot express two different floors and lets
# a weak package hide behind a strong one, so this checks every package
# individually.
#
# The 90% list lives in ONE place, the condition further down, and is
# deliberately not repeated here: this header used to name nine
# packages while the gate enforced twenty-two, and a comment that
# disagrees with the code it introduces is worse than no comment
# (backlog 2.68).
#
# cmd/... is entry-point wiring (main.go, ListenAndServe) with no test
# files by design (see task-1 brief/report) and is explicitly excluded
# below — never silently, always printed as SKIP so the exclusion is
# visible in CI output.
#
# The test harnesses are excluded the same way (backlog 1.36):
# internal/api/apitest, internal/db/testdb,
# internal/worker/requirements/requirementstest, internal/probe/probetest,
# internal/grouptree/grouptreetest (the shared precedence case table,
# backlog 4.1b) and, under internal/agent/checks/plugins/internal/,
# fastcgi/fastcgitest, testpki and webcheck/webchecktest. They are infrastructure other
# packages' tests run on, measured through those tests; none has a
# non-test importer (a harness that gains one belongs back under the
# floor). The list lives in the harness_pkgs array below.
#
# Machine-generated packages (sqlc, protoc, mockgen, ...) are excluded
# too, but the exclusion is EARNED BY EVIDENCE IN THE FILES, never
# granted by package path: a package counts as generated only when it
# has at least one non-test .go file and every non-test .go file in it
# carries a "Code generated ... DO NOT EDIT." header before its package
# clause, per Go's own convention (https://go.dev/s/generatedcode). Drop
# a single hand-written file into a generated directory without that
# header and the whole package falls back under the normal floor on the
# next run — see task-4-report.md "Fix round 2" for why internal/db/gen
# qualifies today and for the guard being exercised against a planted
# hand-written file. The one allowance: a hand-written file that declares
# no function at all (the word "func" never appears in it — constants and
# types only, like internal/pb/workerpb/limits.go) carries no coverable
# statement, so it cannot hide untested code and does not disqualify an
# otherwise generated package. At least one generated file is still
# required.
#
# A package whose coverage line reads "[no statements]" (test files only,
# e.g. internal/pb, whose tests exercise the generated workerpb) has
# nothing to measure and is printed as SKIP too.
#
# A package whose tests FAIL is reported as such (not as "0.0%"), and the
# go test output of every failing package is printed after the table, so
# a CI log shows why — the table alone hides it.
#
# Portable across awk implementations (GNU awk, mawk, BSD awk on macOS):
# no multi-line -v assignments, no gawk-only functions.
#
# Per-file floor and global ratchet (backlog 7.126). The same go test
# invocations also write one -coverprofile per group, and cmd/covgate
# checks the merged profile file by file: every file at 80 % or more,
# except the ones on scripts/coverage/go-legacy.tsv, which may not drop
# below their recorded value and must leave the list once they reach 80 %;
# and the global statement coverage at or above
# scripts/coverage/go-baseline.txt (0.1 points tolerance), with the value
# to raise it to printed once the measurement is 0.5 points above. The
# exclusions are the ones above, decided here and handed to covgate as
# exclusions.txt: "pkg" lines for cmd/..., the harnesses and the wholly
# generated packages, and "file" lines for every file carrying the
# generated-code header, wherever it lives. The ratchet runs only when
# every go test invocation passed: failing tests lower the numbers and
# would bury the real failure under coverage noise. When origin/main
# resolves, the legacy list is compared with main's copy and an entry that
# is new or lowered there prints a warning (CI fetches main for this).
#
# Regenerating the list and the baseline (a manual, reviewed edit — CI
# never rewrites them): take the coverage-go artifact of a CI run (the
# three profiles and exclusions.txt; or set COVERAGE_GATE_OUT_DIR on a
# Linux run) and run, from the repository root,
#   go run ./cmd/covgate -side go -module github.com/noixdev/pulsix \
#     -exclude <dir>/exclusions.txt \
#     -write-legacy scripts/coverage/go-legacy.tsv \
#     -write-baseline scripts/coverage/go-baseline.txt <dir>/*.out
# CI runs on Linux, and the platform files (*_linux.go, *_other.go, ...)
# measure differently on a Mac, so seed from Linux numbers only.
#
# Usage: scripts/coverage-gate.sh
#   COVERAGE_GATE_GO_TEST_OUTPUT=<file> evaluates a saved
#   `go test -cover ./...` output instead of running the tests (used to
#   check the gate's own parsing without a full test run); the ratchet
#   then reads the *.out profiles in COVERAGE_GATE_PROFILE_DIR, and is
#   skipped when that is unset.
#   COVERAGE_GATE_OUT_DIR=<dir> keeps the profiles and exclusions.txt
#   there (CI uploads them); a temporary directory otherwise.
#   COVERAGE_GATE_RATCHET=enforce|report (default report): whether a
#   per-file or global rule failure fails the script. Linux CI decides and
#   sets enforce; platform files (*_linux.go, *_darwin.go, *_other.go)
#   measure differently elsewhere, so other runs print the result as
#   "report only". A malformed list, baseline or profile fails either way.
#   COVERAGE_GATE_GO_LEGACY, COVERAGE_GATE_GO_BASELINE and
#   COVERAGE_GATE_BASE_REF override the list, the baseline and the ref
#   whose list the warning compares with (scripts/coverage-gate-test.sh).
# Exit status: 0 if every non-excluded package meets its floor, the
# ratchet passes and go test succeeded, 1 otherwise.

set -euo pipefail

module=$(go list -m)
legacy="${COVERAGE_GATE_GO_LEGACY:-scripts/coverage/go-legacy.tsv}"
baseline="${COVERAGE_GATE_GO_BASELINE:-scripts/coverage/go-baseline.txt}"
base_ref="${COVERAGE_GATE_BASE_REF:-origin/main}"

# Test harnesses (backlog 1.36): internal/api/apitest, internal/db/testdb,
# internal/worker/requirements/requirementstest (the fake galaxy and the
# tarball builder, 7.88), internal/probe/probetest (the probe packages'
# loopback guard and assertions) and the check plugins' fastcgitest (an
# in-process FastCGI responder), testpki (throwaway CAs) and webchecktest
# (a status page server and assertions) are infrastructure the tests of
# other packages run on, the way cmd/... is wiring; those tests exercise
# them, no suite of their own measures them, and only _test.go files import
# them. The per-package table and the per-file ratchet both read this list.
harness_pkgs=(
	"$module/internal/api/apitest"
	"$module/internal/db/testdb"
	"$module/internal/worker/requirements/requirementstest"
	"$module/internal/probe/probetest"
	"$module/internal/grouptree/grouptreetest"
	"$module/internal/agent/checks/plugins/internal/fastcgi/fastcgitest"
	"$module/internal/agent/checks/plugins/internal/testpki"
	"$module/internal/agent/checks/plugins/internal/webcheck/webchecktest"
)

# Find packages that are wholly machine-generated, by inspecting their own
# files rather than trusting their path. A package qualifies only if it has
# at least one non-test .go file and every such file has a
# "Code generated ... DO NOT EDIT." line somewhere before its package
# clause. The same test also names each generated file on its own, for the
# per-file ratchet, so the loop looks at every file instead of stopping at
# the first hand-written one. cmd/... packages are collected on the way.
generated_pkgs=()
generated_files=()
cmd_pkgs=()
while IFS=$'\t' read -r import_path dir; do
	case "$import_path" in
		"$module/cmd" | "$module/cmd/"*) cmd_pkgs+=("$import_path") ;;
	esac
	has_generated_file=0
	all_generated=1
	for f in "$dir"/*.go; do
		[ -e "$f" ] || continue
		case "$f" in
			*_test.go) continue ;;
		esac
		if sed -n '1,/^package /p' "$f" | grep -qE '^// Code generated .* DO NOT EDIT\.$'; then
			has_generated_file=1
			generated_files+=("$import_path/$(basename "$f")")
		elif grep -qw 'func' "$f"; then
			all_generated=0
		fi
	done
	if [ "$has_generated_file" -eq 1 ] && [ "$all_generated" -eq 1 ]; then
		generated_pkgs+=("$import_path")
	fi
done < <(go list -f $'{{.ImportPath}}\t{{.Dir}}' ./...)

# Space-separated: import paths never contain spaces, and BSD awk rejects
# a -v value that spans lines ("newline in string").
generated_list="${generated_pkgs[*]:-}"
harness_list="${harness_pkgs[*]}"
# The cmd/... packages, collected once above; the table and exclusions.txt
# both read this list.
cmd_list="${cmd_pkgs[*]:-}"

tmp_dir=$(mktemp -d)
test_output="$tmp_dir/go-test.txt"
out_dir="${COVERAGE_GATE_OUT_DIR:-}"
if [ -z "$out_dir" ]; then
	out_dir="$tmp_dir/out"
	mkdir -p "$out_dir"
else
	mkdir -p "$out_dir"
	rm -f "$out_dir"/*.out
fi
trap 'rm -rf "$tmp_dir"' EXIT
test_rc=0

# The exclusions as cmd/covgate reads them. ${a[@]+...} keeps bash 3.2
# (macOS) from calling an empty array unbound under set -u.
{
	echo "# Written by scripts/coverage-gate.sh: what the per-file ratchet leaves out."
	for p in ${cmd_pkgs[@]+"${cmd_pkgs[@]}"} "${harness_pkgs[@]}" ${generated_pkgs[@]+"${generated_pkgs[@]}"}; do
		echo "pkg $p"
	done
	for f in ${generated_files[@]+"${generated_files[@]}"}; do
		echo "file $f"
	done
} >"$out_dir/exclusions.txt"

# The race suite runs as package groups, never one whole-module
# invocation. scripts/test-groups.sh owns which packages are in which
# group and what timeout each gets, so this gate and the Makefile's `test`
# target cannot drift apart; that file's own comment carries the
# measurements behind the three numbers. In short: internal/e2e needs an
# otherwise-idle invocation or its SSH loopback fixtures time out under
# load (backlog 2.83), and internal/api needs a timeout the other 56
# packages should not have to wait out (backlog 3.21) — go test's
# -timeout applies to each package's own binary, so one number for the
# whole module is sized for the slowest package and is then also what a
# hung five-second package waits out.
#
# The groups are disjoint (test-groups.sh checks that), so appending every
# group's output still gives the coverage table one line per package.
#
# Each group also writes its own -coverprofile into $out_dir for the
# per-file ratchet: the same run, so CI time does not double.
profile_dir="$out_dir"
if [ -n "${COVERAGE_GATE_GO_TEST_OUTPUT:-}" ]; then
	cp "$COVERAGE_GATE_GO_TEST_OUTPUT" "$test_output"
	profile_dir="${COVERAGE_GATE_PROFILE_DIR:-}"
	# A saved output has no exit status; a FAIL line stands in for one.
	if grep -q '^FAIL' "$test_output"; then
		test_rc=1
	fi
else
	while read -r group timeout pkgs; do
		echo "==== $group group, -timeout $timeout" >>"$test_output"
		# shellcheck disable=SC2086 # the package list is intentionally split
		go test -race -cover -coverprofile "$out_dir/$group.out" -timeout "$timeout" $pkgs >>"$test_output" 2>&1 || test_rc=$?
	done < <(scripts/test-groups.sh)
fi

gate_rc=0
awk -v module="$module" -v generated="$generated_list" -v harness="$harness_list" -v cmd="$cmd_list" '
	BEGIN {
		FS = "\t"
		default_floor = 80
		fail = 0
		n = split(generated, gen_arr, " ")
		for (i = 1; i <= n; i++) {
			if (gen_arr[i] != "") generated_set[gen_arr[i]] = 1
		}
		n = split(harness, harness_arr, " ")
		for (i = 1; i <= n; i++) {
			if (harness_arr[i] != "") harness_set[harness_arr[i]] = 1
		}
		n = split(cmd, cmd_arr, " ")
		for (i = 1; i <= n; i++) {
			if (cmd_arr[i] != "") cmd_set[cmd_arr[i]] = 1
		}
	}

	# Only lines shaped like "<result>\t<package>\t<duration>\t<coverage>"
	# (or the no-test-files variant, whose result field is empty) carry a
	# package name in field 2; anything else (race notes, build errors,
	# already surfaced by the earlier lint/test steps) is ignored here.
	NF < 2 || $2 !~ ("^" module "/") { next }

	{
		pkg = $2

		if (pkg in cmd_set) {
			printf "SKIP  %-55s (cmd/... entry-point wiring, excluded from gate)\n", pkg
			next
		}

		if (pkg in generated_set) {
			printf "SKIP  %-55s (machine-generated: DO NOT EDIT header on every file with code, excluded from gate)\n", pkg
			next
		}

		# go test prints "FAIL\t<pkg>\t<duration>" (or "[build failed]" /
		# "[setup failed]") with no coverage figure for a failing package.
		if ($1 ~ /^FAIL/) {
			printf "FAIL  %-55s tests failed (output below)\n", pkg
			fail = 1
			next
		}

		# Test harnesses (backlog 1.36; the list and its reasons are the
		# harness_pkgs array at the top). Placed after the FAIL check, so a
		# failing harness test still fails the gate. (No apostrophes in
		# this awk program: it sits inside single quotes.)
		if (pkg in harness_set) {
			printf "SKIP  %-55s (test harness, exercised by the tests of other packages, excluded from gate)\n", pkg
			next
		}

		if ($0 ~ /coverage: \[no statements\]/) {
			printf "SKIP  %-55s (no statements to cover, excluded from gate)\n", pkg
			next
		}

		floor = default_floor
		if (pkg == module "/internal/auth" || pkg == module "/internal/tenancy" || pkg == module "/internal/db" ||
		    pkg == module "/internal/inventory/schema" || pkg == module "/internal/inventory/grouptree" ||
		    pkg == module "/internal/inventory/render" || pkg == module "/internal/credentials" ||
		    pkg == module "/internal/ca" || pkg == module "/internal/jobs" ||
		    pkg == module "/internal/agentapi" || pkg == module "/internal/agent" ||
		    pkg == module "/internal/worker/runner" || pkg == module "/internal/worker/sshprobe" ||
		    pkg == module "/internal/clientip" || pkg == module "/internal/cronexpr" ||
		    pkg == module "/internal/enrolltoken" || pkg == module "/internal/outbound" ||
		    pkg == module "/internal/maintenance" || pkg == module "/internal/calendar" ||
		    pkg == module "/internal/checks" || pkg == module "/internal/rules" ||
		    pkg == module "/internal/items" || pkg == module "/internal/personaltokens") {
			floor = 90
		}

		pct = 0
		if (match($0, /[0-9]+\.[0-9]+% of statements/)) {
			pct = substr($0, RSTART, RLENGTH) + 0
		}

		if (pct >= floor) {
			printf "PASS  %-55s %6.1f%%  (floor %d%%)\n", pkg, pct, floor
		} else {
			printf "FAIL  %-55s %6.1f%%  (floor %d%%)\n", pkg, pct, floor
			fail = 1
		}
	}

	END {
		if (fail) {
			print "coverage gate: one or more packages failed or are below their required floor"
			exit 1
		}
	}
' "$test_output" || gate_rc=$?

# The per-file floor and the global ratchet (backlog 7.126; see the
# header).
ratchet_mode="${COVERAGE_GATE_RATCHET:-report}"
ratchet_rc=0
echo
if [ "$test_rc" -ne 0 ]; then
	echo "coverage ratchet, Go: skipped, go test failed"
elif [ -z "$profile_dir" ] || ! ls "$profile_dir"/*.out >/dev/null 2>&1; then
	echo "coverage ratchet, Go: skipped, no coverage profiles (COVERAGE_GATE_PROFILE_DIR)"
else
	base_args=()
	if git rev-parse -q --verify "$base_ref" >/dev/null 2>&1 &&
		git show "$base_ref:$legacy" >"$out_dir/legacy-main.tsv" 2>/dev/null; then
		base_args=(-legacy-base "$out_dir/legacy-main.tsv")
	else
		echo "coverage ratchet, Go: $base_ref:$legacy not readable, the list-grew warning is skipped"
	fi
	# Built, not `go run`: go run turns every non-zero exit into 1, and
	# report mode must tell a rule failure (1) from bad input (2).
	go build -o "$tmp_dir/covgate" ./cmd/covgate
	"$tmp_dir/covgate" -side go -module "$module" -exclude "$out_dir/exclusions.txt" \
		-legacy "$legacy" -baseline "$baseline" ${base_args[@]+"${base_args[@]}"} \
		"$profile_dir"/*.out || ratchet_rc=$?
	# Only status 1 (rule failures) depends on the platform; status 2 (bad
	# input) fails everywhere.
	if [ "$ratchet_rc" -eq 1 ] && [ "$ratchet_mode" != enforce ]; then
		echo "coverage ratchet, Go: report only (COVERAGE_GATE_RATCHET=$ratchet_mode); Linux CI decides"
		ratchet_rc=0
	fi
fi

if [ "$ratchet_rc" -ne 0 ] && [ "$test_rc" -eq 0 ] && [ "$gate_rc" -eq 0 ]; then
	exit 1
fi

if [ "$test_rc" -ne 0 ] || [ "$gate_rc" -ne 0 ]; then
	# Passing packages print only their "ok" line (a package without tests
	# a "?" or a tab-led "coverage:" line), so everything else is the
	# failing packages' own output (test failures, panics, build errors).
	echo
	echo "==== go test output (passing packages omitted) ===="
	grep -vE -e $'^ok  \t' -e $'^[?]   \t' -e $'^\t[^\t]+\t+coverage: ' "$test_output" || true
	if [ "$gate_rc" -eq 0 ]; then
		echo "coverage gate: go test exited with status $test_rc"
	fi
	exit 1
fi
