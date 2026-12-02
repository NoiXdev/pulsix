#!/usr/bin/env bash
# coverage-spa.sh — the SPA's per-file floor and global ratchet (backlog
# 7.126), run after `npm test -- --coverage` has written
# web/coverage/coverage-summary.json (vitest's json-summary reporter,
# web/vitest.config.ts). cmd/covgate checks it file by file: every file at
# 80 % statement coverage or more, except the ones on
# scripts/coverage/spa-legacy.tsv, which may not drop below their recorded
# value and must leave the list once they reach 80 %; and the global
# statement coverage at or above scripts/coverage/spa-baseline.txt (0.1
# points tolerance), with the value to raise it to printed once the
# measurement is 0.5 points above. Which files count is vitest.config.ts's
# coverage include/exclude; nothing is excluded here on top. When
# origin/main resolves, the list is compared with main's copy and an entry
# that is new or lowered there prints a warning (CI fetches main for this).
#
# vitest's own thresholds (70 % for lines, functions, branches and
# statements) stay in vitest.config.ts; this is in addition.
#
# Regenerating the list and the baseline (a manual, reviewed edit — CI
# never rewrites them), from the coverage-spa artifact of a CI run or a
# local `npm test -- --coverage` (the SPA measures the same on every
# platform), from the repository root:
#   go run ./cmd/covgate -side spa -root web \
#     -write-legacy scripts/coverage/spa-legacy.tsv \
#     -write-baseline scripts/coverage/spa-baseline.txt \
#     web/coverage/coverage-summary.json
# For an artifact downloaded elsewhere, -root is the web directory of the
# runner that wrote it (the summary's paths are absolute):
# /home/runner/work/pulsix/pulsix/web.
#
# Usage: scripts/coverage-spa.sh (from anywhere)
#   COVERAGE_GATE_RATCHET=enforce|report (default report), as in
#   scripts/coverage-gate.sh: CI sets enforce; in report mode a rule failure
#   prints "report only" and exits 0, while bad input still fails.
# Exit status: 0 when the ratchet passes (or only reports), 1 when it fails,
# 2 on bad input.

set -euo pipefail

cd "$(dirname "$0")/.."
legacy=scripts/coverage/spa-legacy.tsv
base_ref="${COVERAGE_GATE_BASE_REF:-origin/main}"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

base_args=()
if git rev-parse -q --verify "$base_ref" >/dev/null 2>&1 &&
	git show "$base_ref:$legacy" >"$tmp/legacy-main.tsv" 2>/dev/null; then
	base_args=(-legacy-base "$tmp/legacy-main.tsv")
else
	echo "coverage ratchet, SPA: $base_ref:$legacy not readable, the list-grew warning is skipped"
fi

rc=0
# Built, not `go run`: go run turns every non-zero exit into 1, and report
# mode must tell a rule failure (1) from bad input (2).
go build -o "$tmp/covgate" ./cmd/covgate
"$tmp/covgate" -side spa -root web -legacy "$legacy" \
	-baseline scripts/coverage/spa-baseline.txt ${base_args[@]+"${base_args[@]}"} \
	web/coverage/coverage-summary.json || rc=$?
mode="${COVERAGE_GATE_RATCHET:-report}"
if [ "$rc" -eq 1 ] && [ "$mode" != enforce ]; then
	echo "coverage ratchet, SPA: report only (COVERAGE_GATE_RATCHET=$mode); CI decides"
	rc=0
fi
exit "$rc"
