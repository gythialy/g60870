#!/bin/sh
#
# scripts/bench-gate.sh — performance regression gate (issues #36 and #48).
#
# Runs the committed codec benchmarks (iec, apci), compares the medians against
# scripts/bench-baseline.txt with benchstat, and fails when either
#
#   * a benchmark is more than the threshold (default 20 %) slower, once the
#     time gate is active — see "Calibration" below, and
#   * a benchmark gains any allocation (allocs/op), which is exact and not
#     statistical — the F12.1/F12.3 gate in docs/design/performance-baseline.md,
#   * a benchmark that the baseline records disappears from the run, because a
#     deleted benchmark cannot regress and must not read as an improvement.
#
# Measurement protocol (#48). Fixed iteration counts, and every run of the gate
# measures the same amount of work so that two runs are two runs of one thing:
# -benchtime=100x -count=10 -benchmem, preceded by a warmed-up, discarded run.
# 100x over 10 samples is the same 1000 iterations per benchmark that 200x over
# 5 used to be, spent on twice as many samples, so the median of a 3 ns
# benchmark is a median of ten measurements instead of five. The first sample of
# every benchmark is dropped: it is the one that pays for cold code, cold pages
# and a CPU that has not ramped up, and at a few nanoseconds of work per
# iteration that is a large fraction of the number. The protocol is written into
# the baseline header and a baseline recorded under a different one is refused,
# because a median of ten 100x samples is not comparable with a median of five
# 200x samples and pretending otherwise is how a gate starts lying.
#
# Calibration (#48). A number the machine can move on its own cannot be
# enforced, so on the machine that recorded the baseline the gate measures its
# own noise first: two runs of the same, unchanged tree, and the noise floor is
# the largest per-benchmark change between them — same code, so any difference
# is the machine. If that floor is larger than half the budget the time column
# cannot tell a regression from a busy CPU, and the gate says so and skips it:
#
#     time gate: skipped (measurement noise X% > budget/2)
#
# The allocation gate is exact and stays enforced either way. Only a passing
# calibration turns the 20 % time budget on, and the run it judges is the second
# of the pair, so the measured run is always at least as warm as the one the
# baseline came from. --time forces the comparison (and skips the calibration);
# --no-time skips it outright and is the escape hatch on a machine that cannot
# sit still. The two contradict each other and are rejected together.
#
# Evidence (#48). Measured on the machine that recorded the baseline — Apple
# M5 Pro, 18 cores, load average 1.6-2.0 while other builds ran — against the
# committed HEAD tree, five runs each way:
#
#   * the gate as #48 found it (-benchtime=200x -count=5, no warm-up, no
#     calibration): 4 of the 5 runs failed on unchanged code, every failure in
#     the time column, 2-12 benchmarks at a time, +20.3 % to +66.6 %. The
#     allocation column was clean in all five.
#   * this gate (-benchtime=100x -count=10, warm-up, first sample dropped,
#     calibration): 5 of 5 passed, and the calibration refused the time column
#     every time — noise floors of 17.5 %, 29.8 %, 32.7 %, 72.5 % and 132.1 %
#     against a budget/2 of 10 %.
#
# So the measurement is fixed and the gate no longer fails on an unchanged tree,
# but the five green runs are green with the time column reported, not enforced.
# Fixed iteration counts are the limit: at 100 iterations a 4 ns benchmark is
# measured over 400 ns, which on this machine is scheduling noise rather than
# code — benchmark medians that were 600 ns moved 12-17 % between runs too. The
# same pair of runs with -benchtime=100ms instead of 100x measured a 7.5 % (and
# once 5.7 %) noise floor and the time gate went active and passed, so the next
# increment for the time column is a duration-based benchtime and a re-recorded
# baseline, not a looser threshold.
#
# CI policy (#48). The job stays warn-only, for a reason that is structural
# rather than temporary: CI runs on a shared ubuntu-latest runner, which is not
# the machine that recorded the baseline, so the machine policy below switches
# the time gate off there no matter how quiet the measurement is. What CI
# enforces today is the allocation half plus "every benchmark the baseline knows
# is still here". Making the job blocking would therefore add nothing to the time
# column — it would make the allocation gate blocking, which is a policy decision
# with its own cost, and the time column needs a runner pinned to the recording
# machine before it means anything there. The one-line switch lives in
# .github/workflows/ci.yaml (BENCH_GATE_BLOCKING), and the precondition for
# flipping it is five consecutive green runs of an unchanged tree *with the time
# gate active*, which the evidence above does not yet show.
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
# Usage: scripts/bench-gate.sh [-b FILE] [-t PCT] [--time | --no-time]
#                              [--write-baseline]
#
# Exit status: 0 when the gate passes, 1 when it fails, 2 on a usage or
# environment error.

set -eu

root=$(CDPATH='' cd -- "$(dirname -- "$0")/.." && pwd)
cd "$root"

baseline=scripts/bench-baseline.txt
threshold=20
force_time=0
no_time=0
write_baseline=0

# Fixed so every run is comparable with every other: a variable benchmark time
# measures a different thing each time. See "Measurement protocol" above for why
# the sample count and the iteration count are what they are.
benchtime=100x
count=10
# Written into the baseline header and compared before anything is judged: a
# baseline measured differently is not a reference, it is a different experiment.
protocol="benchtime=$benchtime count=$count drop-first=1 benchmem=1"

die() {
	printf 'bench-gate: %s\n' "$*" >&2
	exit 2
}

usage() {
	cat <<'USAGE'
usage: scripts/bench-gate.sh [-b FILE] [-t PCT] [--time | --no-time]
                             [--write-baseline]

Runs ./iec/ and ./apci/ benchmarks, compares them with scripts/bench-baseline.txt
through benchstat, and fails on a time regression above the threshold or on any
allocation gain. The time gate only goes active when this machine is the machine
that recorded the baseline and two runs of the unchanged tree agree to within
half the budget; the allocation gate is always enforced.

  -b, --baseline FILE  baseline to compare against (default: scripts/bench-baseline.txt)
  -t, --threshold PCT  time regression budget in percent (default: 20)
      --time           compare time even without the calibration and across machines
      --no-time        never compare time; enforce the allocation gate only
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
	--no-time)
		no_time=1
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

[ "$force_time" -eq 1 ] && [ "$no_time" -eq 1 ] &&
	die "--time and --no-time contradict each other; pass one"

# Half the budget, printed and compared as one number so the message can never
# disagree with the verdict.
half=$(awk -v t="$threshold" 'BEGIN { printf "%g", t / 2 }')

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

# --- acquiring a run --------------------------------------------------------

# Strip the -<GOMAXPROCS> suffix Go appends to benchmark names, so rows pair up
# across machines and benchstat compares instead of listing two configs.
normalize() {
	sed 's/^\(Benchmark[^[:space:]]*\)-[0-9]\{1,\}\([[:space:]]\)/\1\2/'
}

# Drop the first sample of every benchmark: it is the cold one. Go keeps the
# samples of one benchmark together, so today this drops the first block; if a
# future toolchain interleaves the samples instead, one per name still goes.
drop_first_sample() {
	awk '
		$1 ~ /^Benchmark/ {
			# seen[name]++ is 0 on the first sample and 1 afterwards, so
			# the first sample is the one that falls through to `next`
			# without printing.
			if (seen[$1]++) print
			next
		}
		{ print }
	'
}

# run_bench BASE [SAMPLES] — one run of the benchmark set, normalized and with
# the first sample of each benchmark dropped, into $tmp/BASE.txt.
run_bench() {
	run_base=$1
	run_samples=${2:-$count}
	set +e
	go test -run '^$' -bench . -benchmem -benchtime="$benchtime" -count="$run_samples" ./iec/ ./apci/ \
		>"$tmp/$run_base.raw" 2>"$tmp/$run_base.err"
	run_status=$?
	set -e

	if [ "$run_status" -ne 0 ]; then
		cat "$tmp/$run_base.err" >&2
		die "benchmark run failed (exit $run_status)"
	fi
	grep -q '^Benchmark' "$tmp/$run_base.raw" || die "the run produced no benchmark results"

	drop_first_sample <"$tmp/$run_base.raw" | normalize >"$tmp/$run_base.txt"

	# A filter that dropped every sample would compare nothing and, on the
	# --write-baseline path, commit an empty reference. The warm-up run has a
	# single sample and no file is read from it, so it is exempt.
	if [ "$run_samples" -gt 1 ]; then
		grep -q '^Benchmark' "$tmp/$run_base.txt" ||
			die "the $run_base run produced no samples after dropping the first one"
	fi
}

# --- reading the baseline ---------------------------------------------------

base_machine=
base_protocol=
if [ "$write_baseline" -eq 0 ]; then
	[ -f "$baseline" ] || die "no baseline at $baseline (record one: scripts/bench-gate.sh --write-baseline)"
	grep -q '^Benchmark' "$baseline" || die "$baseline has no benchmark results"

	normalize <"$baseline" >"$tmp/baseline.txt"
	base_machine=$(sed -n 's/^# bench-gate: //p' "$tmp/baseline.txt" | head -n 1)
	base_protocol=$(sed -n 's/^# protocol: //p' "$tmp/baseline.txt" | head -n 1)

	[ "$base_protocol" = "$protocol" ] ||
		die "$baseline was recorded as '${base_protocol:-no protocol header}', this gate measures '$protocol' — those medians are two different experiments; re-record it: scripts/bench-gate.sh --write-baseline"
fi

# --- run --------------------------------------------------------------------

printf 'bench-gate: %s, %s\n' "$(go version)" "$machine"
printf 'bench-gate: %s\n' "$protocol"

# One discarded run first: it compiles the test binary, faults in its pages and
# gives the CPU its first chance to ramp up, all of which the measured run would
# otherwise pay for. One sample is enough to do that, and it keeps the cost of
# the protocol at three runs of the set rather than three full ones.
printf 'bench-gate: warming the binary (discarded run)\n' >&2
run_bench warm 1

if [ "$write_baseline" -eq 1 ]; then
	run_bench current
	{
		printf '# bench-gate: %s\n' "$machine"
		printf '# protocol: %s\n' "$protocol"
		printf '# recorded by scripts/bench-gate.sh after a discarded warm-up run; names are\n'
		printf '# normalized (the -GOMAXPROCS suffix is stripped) so benchstat compares them\n'
		printf '# on any machine. Re-record with: scripts/bench-gate.sh --write-baseline\n'
		cat "$tmp/current.txt"
	} >"$tmp/baseline.txt"
	mv "$tmp/baseline.txt" "$baseline"
	printf 'bench-gate: recorded %s\n' "$baseline"
	exit 0
fi

# --- deciding whether the time column can be judged -------------------------

timecmp=0
timenote='not comparable'
calibrate=0

if [ "$no_time" -eq 1 ]; then
	timenote='skipped (--no-time)'
elif [ "$force_time" -eq 1 ]; then
	timecmp=1
	if [ -n "$base_machine" ] && [ "$base_machine" != "$machine" ]; then
		printf 'bench-gate: time gate forced by --time although the baseline is from another machine (%s)\n' "$base_machine"
	fi
elif [ -n "$base_machine" ] && [ "$base_machine" = "$machine" ]; then
	# Same machine as the baseline: measure the noise before trusting a delta.
	calibrate=1
else
	printf 'bench-gate: time gate NOT comparable — baseline %s / current %s\n' \
		"${base_machine:-unknown}" "$machine"
	printf 'bench-gate: allocation gate active, time compared for information only (--time forces it)\n'
fi

# The calibration pair: two runs of this unchanged tree, back to back. The
# second one is also the run the gate judges, so what is measured is never
# colder than what the noise floor was measured on.
if [ "$calibrate" -eq 1 ]; then
	printf 'bench-gate: calibrating, two runs of the unchanged tree\n' >&2
	run_bench calib
fi
run_bench current

# Worst per-benchmark change between the calibration pair: same code on both
# sides, so every point of it is the machine.
cat >"$tmp/noise.awk" <<'AWK'
# $1 and $2 are two runs of the same tree. The noise floor is the largest
# relative change of a benchmark's median between them. Means are not used and
# neither is the spread: benchstat compares medians, so the question "can a
# median move this much on its own" is answered on medians.
function median(list,   n, arr, i, j, t) {
	n = split(list, arr, " ")
	if (n == 0) {
		return -1
	}
	for (i = 2; i <= n; i++) {
		t = arr[i] + 0
		for (j = i - 1; j >= 1 && arr[j] + 0 > t; j--) {
			arr[j + 1] = arr[j]
		}
		arr[j + 1] = t
	}
	if (n % 2) {
		return arr[(n + 1) / 2] + 0
	}
	return (arr[n / 2] + arr[n / 2 + 1]) / 2
}
{
	# go test always prints ns/op in nanoseconds, so no unit conversion is
	# needed and none is guessed at.
	if ($1 !~ /^Benchmark/ || $4 != "ns/op") {
		next
	}
	side = (FNR == NR) ? "a" : "b"
	key = side SUBSEP $1
	vals[key] = (key in vals) ? vals[key] " " $3 : $3
	if (!(key in seen)) {
		seen[key] = 1
		order[++rows] = key
	}
}
END {
	worst = -1
	worstname = ""
	for (i = 1; i <= rows; i++) {
		key = order[i]
		split(key, parts, SUBSEP)
		if (parts[1] != "a") {
			continue
		}
		name = parts[2]
		a = median(vals[key])
		b = median(vals["b" SUBSEP name])
		# A benchmark present in one run and not in the other is a broken
		# run, not noise: report it as a full-scale difference, which keeps
		# the time gate off instead of comparing whatever is left.
		if (a <= 0 || b <= 0) {
			printf "100.0 %s\n", name
			exit 0
		}
		d = (b - a) / a
		if (d < 0) {
			d = -d
		}
		if (d > worst) {
			worst = d
			worstname = name
		}
	}
	if (worst < 0) {
		print "no benchmark rows in the calibration runs" > "/dev/stderr"
		exit 2
	}
	printf "%.1f %s\n", worst * 100, worstname
}
AWK

if [ "$calibrate" -eq 1 ]; then
	if ! noise_line=$(awk -f "$tmp/noise.awk" "$tmp/calib.txt" "$tmp/current.txt"); then
		die "the calibration runs share no benchmark rows, so the noise floor is unmeasurable"
	fi
	noise=${noise_line%% *}
	noise_worst=${noise_line#* }
	printf 'bench-gate: noise floor %s%% (worst: %s) over two runs of the unchanged tree\n' \
		"$noise" "$noise_worst"

	if awk -v n="$noise" -v h="$half" 'BEGIN { exit !(n + 0 <= h + 0) }'; then
		timecmp=1
		printf 'bench-gate: time gate active — same machine as the baseline, noise %s%% <= %s%% (budget/2)\n' \
			"$noise" "$half"
	else
		printf 'time gate: skipped (measurement noise %s%% > budget/2)\n' "$noise"
		printf 'bench-gate: %s moved %s%% between two runs of unchanged code; the time column cannot separate that from a regression, so it is reported and not enforced. The allocation gate is enforced.\n' \
			"$noise_worst" "$noise"
		timenote='skipped (noise > budget/2)'
	fi
else
	printf 'bench-gate: time gate %s\n' "$timenote"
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
			printf "%-34s %-11s %14s %14s %10s  %s\n", name, label, fmt(metric, b), fmt(metric, c), text, timenote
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
awk -v threshold="$threshold" -v timecmp="$timecmp" -v timenote="$timenote" \
	-f "$tmp/gate.awk" "$tmp/cmp.csv" >"$tmp/verdict.txt"
verdict_status=$?
set -e

cat "$tmp/verdict.txt"

[ "$verdict_status" -ne 2 ] || die "the benchstat comparison produced no benchmark rows"

if [ "$verdict_status" -ne 0 ]; then
	if grep -q 'FAIL slower' "$tmp/verdict.txt"; then
		printf '\nbench gate: the time column only reaches a verdict once the gate is active,\n'
		printf 'bench gate: so this delta is above the measured noise floor. Re-run to confirm\n'
		printf 'bench gate: before treating it as a settled regression.\n'
	fi
	printf '\nbench gate: FAIL — %s\n' "$baseline"
	exit 1
fi

if [ "$timecmp" -eq 0 ]; then
	printf '\nbench gate: PASS — %s (allocations enforced, time %s)\n' "$baseline" "$timenote"
else
	printf '\nbench gate: PASS — %s\n' "$baseline"
fi
