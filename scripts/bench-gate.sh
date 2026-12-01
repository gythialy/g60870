#!/bin/sh
#
# scripts/bench-gate.sh — performance regression gate (issue #36).
#
# Runs the committed codec benchmarks (iec, apci) with the fixed sample count,
# compares the medians against scripts/bench-baseline.txt with benchstat, and
# fails when either
#
#   * a benchmark is more than the threshold (default 20 %) slower, or
#   * a benchmark gains any allocation (allocs/op), which is exact and not
#     statistical — the F12.1/F12.3 gate in docs/design/performance-baseline.md,
#   * a benchmark that the baseline records disappears from the run, because a
#     deleted benchmark cannot regress and must not read as an improvement.
#
# Noise. -benchtime=200x fixes the iteration count, so a benchmark that costs a
# few nanoseconds is measured over about a microsecond of work and its ns/op
# becomes a property of the machine's moment rather than of the code. Measured
# on the machine that recorded the baseline, with other builds running: five
# consecutive runs of the unchanged tree failed the 20 % budget every time, on
# the apci Parse/AppendTo benchmarks (3-6 ns/op, +35 % to +57 %), and on
# different larger benchmarks from run to run. The allocation column matched
# exactly in every one of those runs.
#
# So: an allocation FAIL is an answer, and CI enforces that half everywhere. A
# time FAIL is a question — re-run on an idle machine before believing it, and
# expect nothing from it on sub-10 ns benchmarks until the benchtime is raised
# or the gate runs on a quiet, dedicated runner. That asymmetry is the reason
# the CI job is warn-only today.
#
# Machine policy. Absolute timings are only comparable on the machine that
# recorded the baseline (performance-baseline.md §6). The Go toolchain appends
# the GOMAXPROCS count to every benchmark name (-18 on the recording machine,
# -4 on a CI runner), and benchstat treats that suffix as part of the config, so
# two machines would print two column groups instead of an A/B comparison. The
# script therefore strips the suffix from both sides before comparing, and
# records goos/goarch/cpus/cpu in the baseline header. When the current run does
# not match that header, the allocation gate still applies — allocation counts
# are machine-independent — but the time gate is reported as not comparable
# instead of failing on a different CPU. --time forces the time gate anyway.
#
# How benchstat is obtained. There is no released binary to download:
# golang.org/x/perf publishes no module tags and no GitHub releases ("There
# aren't any releases"), so the official tarball route has nothing to fetch
# today. BENCHSTAT_TARBALL_URL is honoured first and is the route to use the day
# a release artefact exists; until then the documented fallback is
#
#     go install golang.org/x/perf/cmd/benchstat@latest
#
# which downloads golang.org/x/perf once into the module cache and builds the
# single small command. The binary lands in BENCHSTAT_BIN_DIR (default
# ~/.cache/go60870/bin) and is reused by later runs, so CI pays the build once
# per cache generation.
#
# Usage: scripts/bench-gate.sh [-b FILE] [-t PCT] [--time] [--write-baseline]
#
# Exit status: 0 when the gate passes, 1 when it fails, 2 on a usage or
# environment error.

set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

baseline=scripts/bench-baseline.txt
threshold=20
force_time=0
write_baseline=0

# Fixed so every run is comparable with every other: a variable benchmark time
# measures a different thing each time.
benchtime=200x
count=5

die() {
	printf 'bench-gate: %s\n' "$*" >&2
	exit 2
}

usage() {
	cat <<'USAGE'
usage: scripts/bench-gate.sh [-b FILE] [-t PCT] [--time] [--write-baseline]

Runs ./iec/ and ./apci/ benchmarks, compares them with scripts/bench-baseline.txt
through benchstat, and fails on a time regression above the threshold or on any
allocation gain.

  -b, --baseline FILE  baseline to compare against (default: scripts/bench-baseline.txt)
  -t, --threshold PCT  time regression budget in percent (default: 20)
      --time           compare time even when this machine is not the baseline machine
  -w, --write-baseline record this run as the new baseline and exit
  -h, --help           this text
USAGE
}

while [ $# -gt 0 ]; do
	case $1 in
	-b | --baseline)
		[ $# -ge 2 ] || die "$1 needs a path"
		baseline=$2
		shift 2
		;;
	-t | --threshold)
		[ $# -ge 2 ] || die "$1 needs a value"
		threshold=$2
		shift 2
		;;
	--time)
		force_time=1
		shift
		;;
	-w | --write-baseline)
		write_baseline=1
		shift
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

case $threshold in
'' | *[!0-9]*) die "threshold must be a number of percent, got: $threshold" ;;
esac

tmp=$(mktemp -d "${TMPDIR:-/tmp}/bench-gate.XXXXXX")
trap 'rm -rf "$tmp"' EXIT INT TERM

# --- machine identity -------------------------------------------------------

cpu_model() {
	if [ -r /proc/cpuinfo ]; then
		awk -F': ' '/^model name/ { sub(/[ \t]+$/, "", $2); print $2; exit }' /proc/cpuinfo
	elif command -v sysctl >/dev/null 2>&1; then
		sysctl -n machdep.cpu.brand_string 2>/dev/null || uname -m
	else
		uname -m
	fi
}

cpus=$(getconf _NPROCESSORS_ONLN 2>/dev/null || echo unknown)
machine="goos=$(go env GOOS) goarch=$(go env GOARCH) cpus=$cpus cpu=$(cpu_model)"

# --- benchstat --------------------------------------------------------------

install_benchstat() {
	bin_dir=${BENCHSTAT_BIN_DIR:-${HOME:-/tmp}/.cache/go60870/bin}
	target=$bin_dir/benchstat
	if [ -x "$target" ]; then
		printf '%s\n' "$target"
		return 0
	fi
	mkdir -p "$bin_dir"

	# Release artefact first, when one is known: a tarball needs no toolchain
	# and no module download.
	url=${BENCHSTAT_TARBALL_URL:-}
	if [ -n "$url" ] && command -v curl >/dev/null 2>&1; then
		printf 'bench-gate: installing benchstat from %s\n' "$url" >&2
		if curl -fsSL -o "$tmp/benchstat.tar.gz" "$url" &&
			mkdir -p "$tmp/tarball" &&
			tar -xzf "$tmp/benchstat.tar.gz" -C "$tmp/tarball"; then
			found=$(find "$tmp/tarball" -type f -name benchstat | head -n 1)
			if [ -n "$found" ]; then
				cp "$found" "$target"
				chmod +x "$target"
				printf '%s\n' "$target"
				return 0
			fi
		fi
		printf 'bench-gate: %s yielded no benchstat binary, falling back\n' "$url" >&2
	fi

	printf 'bench-gate: no benchstat release artefact exists, installing golang.org/x/perf/cmd/benchstat@latest\n' >&2
	GOBIN=$bin_dir go install golang.org/x/perf/cmd/benchstat@latest
	[ -x "$target" ] || die "go install produced no $target"
	printf '%s\n' "$target"
}

benchstat_bin() {
	if [ -n "${BENCHSTAT:-}" ]; then
		[ -x "$BENCHSTAT" ] || die "BENCHSTAT=$BENCHSTAT is not executable"
		printf '%s\n' "$BENCHSTAT"
	elif command -v benchstat >/dev/null 2>&1; then
		command -v benchstat
	else
		install_benchstat
	fi
}

benchstat=$(benchstat_bin)
# The gate reads medians out of the CSV form: percentages in the text form are
# rounded and go flat ("~") whenever the difference is not statistically
# significant, which is not the same question as "did it get 20 % slower".
"$benchstat" -h 2>&1 | grep -q -- '-format' || die "$benchstat has no -format flag; it is too old for the gate, use a current golang.org/x/perf"

# --- run --------------------------------------------------------------------

# Strip the -<GOMAXPROCS> suffix Go appends to benchmark names, so rows pair up
# across machines and benchstat compares instead of listing two configs.
normalize() {
	sed 's/^\(Benchmark[^[:space:]]*\)-[0-9]\{1,\}\([[:space:]]\)/\1\2/' "$1"
}

printf 'bench-gate: %s, %s\n' "$(go version)" "$machine"

set +e
go test -run '^$' -bench . -benchmem -benchtime="$benchtime" -count="$count" ./iec/ ./apci/ \
	>"$tmp/current.raw" 2>"$tmp/current.err"
run_status=$?
set -e

if [ "$run_status" -ne 0 ]; then
	cat "$tmp/current.err" >&2
	die "benchmark run failed (exit $run_status)"
fi
grep -q '^Benchmark' "$tmp/current.raw" || die "the run produced no benchmark results"

normalize "$tmp/current.raw" >"$tmp/current.txt"

if [ "$write_baseline" -eq 1 ]; then
	{
		printf '# bench-gate: %s\n' "$machine"
		printf '# recorded by scripts/bench-gate.sh with -benchtime=%s -count=%s; names are\n' "$benchtime" "$count"
		printf '# normalized (the -GOMAXPROCS suffix is stripped) so benchstat compares them\n'
		printf '# on any machine. Re-record with: scripts/bench-gate.sh --write-baseline\n'
		cat "$tmp/current.txt"
	} >"$tmp/baseline.txt"
	mv "$tmp/baseline.txt" "$baseline"
	printf 'bench-gate: recorded %s\n' "$baseline"
	exit 0
fi

[ -f "$baseline" ] || die "no baseline at $baseline (record one: scripts/bench-gate.sh --write-baseline)"
grep -q '^Benchmark' "$baseline" || die "$baseline has no benchmark results"

normalize "$baseline" >"$tmp/baseline.txt"
base_machine=$(sed -n 's/^# bench-gate: //p' "$tmp/baseline.txt" | head -n 1)

timecmp=0
if [ "$force_time" -eq 1 ]; then
	timecmp=1
elif [ -n "$base_machine" ] && [ "$base_machine" = "$machine" ]; then
	timecmp=1
fi

if [ "$force_time" -eq 1 ] && [ -n "$base_machine" ] && [ "$base_machine" != "$machine" ]; then
	printf 'bench-gate: time gate forced by --time although the baseline is from another machine (%s)\n' "$base_machine"
elif [ "$timecmp" -eq 1 ]; then
	printf 'bench-gate: time gate active, same machine as the baseline (%s)\n' "$machine"
else
	printf 'bench-gate: time gate NOT comparable — baseline %s / current %s\n' \
		"${base_machine:-unknown}" "$machine"
	printf 'bench-gate: allocation gate active, time compared for information only (--time forces it)\n'
fi

# --- compare ----------------------------------------------------------------

# Run from the temporary directory with relative names: benchstat prints its
# arguments as column headers, and "/tmp/bench-gate.XXXX/baseline.txt" twice
# makes a table too wide to read in a CI log.
(
	cd "$tmp" && "$benchstat" baseline.txt current.txt >report.txt 2>benchstat.err
) || die "benchstat failed: $(cat "$tmp/benchstat.err")"
cat "$tmp/report.txt"

set +e
( cd "$tmp" && "$benchstat" -format csv baseline.txt current.txt >cmp.csv 2>benchstat-csv.err )
csv_status=$?
set -e
[ "$csv_status" -eq 0 ] || die "benchstat -format csv failed: $(cat "$tmp/benchstat-csv.err")"

cat >"$tmp/gate.awk" <<'AWK'
# Turn benchstat's CSV medians into gate verdicts. Sections are introduced by a
# ",<metric>,CI,<metric>,CI,vs base,P" header; data rows are
# "<name>,<base>,<CI>,<current>,<CI>,<vs base>,<P>". A benchmark present in only
# one file leaves the other column empty.
BEGIN {
	FS = ","
	metric = ""
	rows = 0
	fails = 0
}
$1 == "" && $2 ~ /\/op$/ { metric = $2; next }
$1 == "" || $1 == "geomean" { next }
metric == "" { next }
# A benchmark only the baseline has is printed with three fields and no current
# value; that row must reach verdict() so a vanished benchmark fails.
NF < 3 { next }
{
	name = $1
	gsub(/"/, "", name)
	key = metric SUBSEP name
	if (!(key in base)) {
		order[++rows] = key
	} else {
		# Two packages using one benchmark name: the rows would be silently
		# mixed, so the gate refuses to judge them.
		fail(name " (" metric "): benchmark name is not unique across packages")
		next
	}
	base[key] = $2
	cur[key] = $4
}
function verdict(key, name, metric, label, is_time,   b, c, text, ratio) {
	b = base[key]
	c = cur[key]
	if (b == "") {
		printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, "-", fmt(metric, c), "-", "no baseline (new)"
		return 0
	}
	if (c == "") {
		# Recorded once, on the time row: the allocation row of the same
		# benchmark is missing for the same reason.
		if (is_time) {
			fail(name " (" label "): missing from this run")
		}
		printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, fmt(metric, b), "-", "-", "FAIL missing"
		return 0
	}
	ratio = (b + 0 > 0) ? (c + 0) / (b + 0) : 1
	text = "-"
	if (is_time && b + 0 > 0) {
		text = sprintf("%+.1f%%", (ratio - 1) * 100)
	}
	if (is_time) {
		if (timecmp == 0) {
			printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, fmt(metric, b), fmt(metric, c), text, "not comparable"
			return 0
		}
		# Cross-multiplied so the budget is compared without rounding the ratio.
		if ((c + 0) * 100 > (b + 0) * (100 + threshold)) {
			fail(name " (time): " text " over the " threshold "% budget")
			printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, fmt(metric, b), fmt(metric, c), text, "FAIL slower"
			return 1
		}
	} else if ((c + 0) > (b + 0)) {
		fail(name " (allocs): " fmt(metric, b) " -> " fmt(metric, c))
		printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, fmt(metric, b), fmt(metric, c), text, "FAIL alloc gain"
		return 1
	}
	printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, fmt(metric, b), fmt(metric, c), text, "ok"
	return 0
}
function fmt(metric, v) {
	if (metric == "sec/op") {
		return sprintf("%.3fns", (v + 0) * 1e9)
	}
	return sprintf("%.0f", v + 0)
}
function fail(text) {
	failures[++fails] = text
}
END {
	# No rows means the CSV shape is not what this program expects, and a gate
	# that compared nothing must not report a pass.
	if (rows == 0) {
		print "no benchmark rows in the benchstat CSV — nothing was compared"
		exit 2
	}
	printf "%-34s %-11s %14s %14s %10s  %s\n", "BENCHMARK", "METRIC", "BASELINE", "CURRENT", "DELTA", "VERDICT"
	printf "%-34s %-11s %14s %14s %10s  %s\n", "----------------------------------", "-----------", "--------------", "--------------", "----------", "-------"
	for (i = 1; i <= rows; i++) {
		key = order[i]
		split(key, parts, SUBSEP)
		name = parts[2]
		metric = parts[1]
		if (metric == "sec/op") {
			verdict(key, name, metric, "time", 1)
		} else if (metric == "allocs/op") {
			verdict(key, name, metric, "allocs", 0)
		}
	}
	if (fails > 0) {
		printf "\n"
		for (i = 1; i <= fails; i++) {
			printf "FAIL %s\n", failures[i]
		}
		exit 1
	}
	exit 0
}
AWK

set +e
awk -v threshold="$threshold" -v timecmp="$timecmp" -f "$tmp/gate.awk" "$tmp/cmp.csv" >"$tmp/verdict.txt"
verdict_status=$?
set -e

cat "$tmp/verdict.txt"

[ "$verdict_status" -ne 2 ] || die "the benchstat comparison produced no benchmark rows"

if [ "$verdict_status" -ne 0 ]; then
	# An allocation failure is an answer, a time failure is a question: say so
	# instead of letting a noisy sample read as a settled verdict.
	if grep -q 'FAIL slower' "$tmp/verdict.txt"; then
		printf '\nbench gate: at -benchtime=%s the time column also measures machine load;\n' "$benchtime"
		printf 'bench gate: re-run on an idle machine before treating a time FAIL as a regression.\n'
	fi
	printf '\nbench gate: FAIL — %s\n' "$baseline"
	exit 1
fi

printf '\nbench gate: PASS — %s\n' "$baseline"
