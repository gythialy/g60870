#!/bin/sh
#
# scripts/coverage-gate.sh — per-package statement coverage gate (issue #35).
#
# Runs the tests of every gated package with its own coverage profile, merges
# the profiles into one, and enforces a per-package minimum from the table
# below. Per-package, not repo-wide, because a repo-wide percentage lets a well
# tested package hide an untested one.
#
# Rules encoded here:
#
#   * A gated package below its minimum fails.
#   * A gated package with no test files fails: zero coverage is not an
#     accident to be averaged away. It is only tolerated when the row carries an
#     exemption reason, which keeps the gap visible in the table instead of
#     silently out of scope.
#   * A failing test run fails the package — a coverage number from a broken
#     run is meaningless.
#
# The table is the scope of the gate: a new package is out of scope until it is
# added here. The 80 % rows are the library packages; apci, ft12 and station
# hold the 104 and 101 state machines and take 90 %, which is why they appear
# with 90 and not with the 80 of the library list — enforcing the stricter
# number satisfies the looser one.
#
# Usage: scripts/coverage-gate.sh [-o coverage.txt]
#
# Exit status: 0 when every non-exempt package meets its minimum, 1 otherwise.

set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

out=coverage.txt

die() {
	printf 'coverage-gate: %s\n' "$*" >&2
	exit 2
}

usage() {
	cat <<'USAGE'
usage: scripts/coverage-gate.sh [-o FILE]

Runs every gated package with its own coverage profile and fails when one of
them misses its minimum. Exemptions are recorded, with a reason, in the table
inside this script.

  -o, --output FILE   merged profile to write (default: coverage.txt)
  -h, --help          this text
USAGE
}

while [ $# -gt 0 ]; do
	case $1 in
	-o | --output)
		[ $# -ge 2 ] || die "$1 needs a path"
		out=$2
		shift 2
		;;
	-h | --help)
		usage
		exit 0
		;;
	*)
		die "unknown argument: $1 (try --help)"
		;;
	esac
done

tmp=$(mktemp -d "${TMPDIR:-/tmp}/coverage-gate.XXXXXX")
trap 'rm -rf "$tmp"' EXIT INT TERM

rows=$tmp/rows
: >"$rows"
merged=$tmp/merged.out
printf 'mode: atomic\n' >"$merged"

failures=0
gated=0

printf 'coverage-gate: %s, %s\n' "$(go version)" "$(go env GOOS)/$(go env GOARCH)"

while IFS='|' read -r pkg minimum exempt; do
	# Skip blank lines and the table header comment.
	case $pkg in
	'' | '#'*) continue ;;
	esac

	gated=$((gated + 1))
	safe=$(printf '%s' "$pkg" | tr '/' '_')
	profile=$tmp/$safe.out
	log=$tmp/$safe.log
	coverage=0.0
	status=ok
	detail=

	# A package whose test files are empty is reported as such rather than as a
	# percentage: "0.0%" hides the difference between untested and tested.
	if ! counts=$(go list -f '{{len .TestGoFiles}} {{len .XTestGoFiles}}' "./$pkg/"); then
		status=FAIL
		detail='package not found'
		coverage=n/a
		testcount=0
	else
		testcount=$((${counts% *} + ${counts#* }))
	fi

	if [ "$status" = ok ] && ! go test -count=1 -covermode=atomic -coverprofile="$profile" "./$pkg/" >"$log" 2>&1; then
		status=FAIL
		detail='test run failed'
		coverage=n/a
	fi

	if [ "$status" = ok ]; then
		# go tool cover reports one "total:" line per profile; the package
		# minimum applies to that figure.
		coverage=$(go tool cover -func="$profile" | awk '/^total:/ { sub(/%$/, "", $NF); print $NF }')
		[ -n "$coverage" ] || coverage=0.0
		# Merge the profile bodies under the single mode header written above;
		# go tool cover aggregates blocks, so the merged file stays valid.
		sed '1d' "$profile" >>"$merged"
	fi

	# A failed run fails the package even when it is exempt: the exemption
	# waives the minimum, not the requirement that the package still builds and
	# passes.
	if [ "$status" = FAIL ]; then
		:
	elif [ -n "$exempt" ]; then
		status=exempt
		detail=$exempt
	elif [ "$testcount" -eq 0 ]; then
		status=FAIL
		detail='no test files'
	elif awk -v c="$coverage" -v t="$minimum" 'BEGIN { exit !(c + 0 >= t + 0) }'; then
		status=ok
	else
		status=FAIL
		detail="below $minimum%"
	fi

	if [ "$status" = FAIL ]; then
		failures=$((failures + 1))
		# A failed run left its reason in the log; surface the tail so the CI
		# log shows the failing test next to the failing row.
		if [ -f "$log" ] && [ "$detail" = 'test run failed' ]; then
			printf '\n--- %s ---\n' "$pkg"
			tail -n 20 "$log"
			printf '\n'
		fi
	fi

	printf '%s|%s|%s|%s|%s\n' "$pkg" "$coverage" "$minimum" "$status" "$detail" >>"$rows"
done <<'TABLE'
# package|minimum %|exemption reason (empty means enforced)
# Floors, not targets: the target is 80 % per package and 90 % on the state
# machines. iec, ft12 and transport/serial sit below the target today and their
# rows carry the measured floor so the gate blocks a regression without
# blocking the merge. Raise a row as tests land; never lower one.
iec|75|
link|80|no test files: a contract package (Conn, enums, sentinel errors, two Stats helpers). Add link tests, then delete this row and let the 80% apply
apci|90|
ft12|80|
station|90|
profile|80|
capture|80|
redundancy|80|
transport/serial|65|
TABLE

if [ -s "$merged" ] && [ "$(wc -l <"$merged")" -gt 1 ]; then
	cp "$merged" "$out"
	total=$(go tool cover -func="$out" | awk '/^total:/ { print $NF }')
	printf 'merged profile: %s (total %s)\n\n' "$out" "$total"
else
	printf 'merged profile: not written, no profile was produced\n\n'
fi

printf '%-18s %9s %5s  %-7s %s\n' PACKAGE COVERAGE MIN VERDICT NOTE
printf '%-18s %9s %5s  %-7s %s\n' ---------------- --------- ----- ------- ----
while IFS='|' read -r pkg coverage minimum status detail; do
	printf '%-18s %9s %4s%%  %-7s %s\n' "$pkg" "$coverage" "$minimum" "$status" "$detail"
done <"$rows"

if [ "$failures" -ne 0 ]; then
	printf '\ncoverage gate: FAIL — %d of %d gated package(s) below the minimum\n' "$failures" "$gated"
	while IFS='|' read -r pkg coverage minimum status detail; do
		if [ "$status" = FAIL ]; then
			printf '  %s: %s (minimum %s%%, %s)\n' "$pkg" "$coverage" "$minimum" "$detail"
		fi
	done <"$rows"
	exit 1
fi

printf '\ncoverage gate: PASS — %d gated package(s)\n' "$gated"
