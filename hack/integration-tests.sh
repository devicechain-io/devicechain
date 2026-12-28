#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Runs every `integration`-tagged Go test in the workspace against a throwaway PostgreSQL.
#
# These suites exist because sqlite cannot answer the questions they ask — row locking and real
# concurrency (device-management's geofence TOCTOU), hypertables, chunks and columnar compression
# (event-management), a real catalog and a real second database (core/rdb, migrationdiff). Until
# this script existed CI only ever VETTED them: `go vet -tags "integration interop"` compiles a
# test without running it, so every one of them could have been failing for months in silence.
#
#   hack/integration-tests.sh              # start a container, run everything, tear it down
#   DC_IT_PGPORT=5432 hack/integration-tests.sh --no-container   # against a server you started
#   hack/integration-tests.sh --matrix     # print CI legs using cheap discovery only
#   hack/integration-tests.sh --modules "backend/core"  # run only these discovered modules
#   DC_IT_SHARD=model-1 hack/integration-tests.sh --modules backend/services/device-management
#   hack/integration-tests.sh --self-test  # prove the test and plan guards (no docker or go)
# --modules and --no-container can be combined in either order.
#
# The -run expression comes from test identities, never a naming convention.
# DC_IT_RUN_ALL=1 runs the same packages without the filter.
# The first version of this filtered by name (`-run Integration`, `-run PurgeDrill`) and covered
# 8 of the 13 tagged tests — core/rdb's two are named TestAGuestConnects... and
# TestARealMissingDatabase..., neither of which contains "Integration", so BOTH were skipped while
# the module reported rc=0. A green result from a filter that matches nothing is the most
# expensive kind of pass, which is also why the guard below exists.
#
# CI passes the full DC_IT_PLAN and sets DC_IT_AUDIT=true on just the first selected PG16 leg.
# Local runs keep the full discovery checks. The test filter below is independent of discovery.
#
# 🔴 "RAN SOMETHING" IS NOT "RAN EVERYTHING". Before the run, the script derives every
# tagged test and required untagged PostgreSQL test and requires each to have PASSED
# (except reviewed tagged skips). Tests left to the unit job must occur in its compiled inventory.
# The file set is cross-checked against the package loader's own view (`go list` with and without
# the tag), so a build-constraint spelling the text match does not know is a failure rather than
# an untested file. Tagged Benchmarks are measurement rigs and are listed, not run.
set -uo pipefail

# Heavy modules have their own legs. Batch command-delivery with the shorter event-processing
# leg so its three suites run off small's serial path, sharing Go and PostgreSQL setup.
# An unlisted module still runs in small.
HEAVY=(backend/core backend/services/device-management backend/services/event-management backend/services/user-management backend/services/event-processing)
REBALANCED=backend/services/command-delivery
DM_MODULE=backend/services/device-management
DM_SHARDS=(rest processor model-1 model-2 model-3)

# Compare independently derived newline lists and name every coverage difference.
check_plan_covers() {
  local planned discovered missing extra
  planned=$(sort -u <<<"$1") || return 1
  discovered=$(sort -u <<<"$2") || return 1
  missing=$(comm -23 <(printf '%s\n' "$discovered") <(printf '%s\n' "$planned")) || return 1
  extra=$(comm -13 <(printf '%s\n' "$discovered") <(printf '%s\n' "$planned")) || return 1
  [ -z "$missing" ] || printf 'discovered but unplanned: %s\n' "$missing"
  [ -z "$extra" ] || printf 'planned but undiscovered: %s\n' "$extra"
  [ -z "$missing$extra" ]
}

# Pure grouping of discovered workspace-relative modules; coverage is checked before JSON leaves.
build_plan() {
  local h m found heavy name shard cache plan planned discovered
  local legs=() small=() batch=()
  [ $# -gt 0 ] || { echo "no discovered integration modules; refusing an empty plan" >&2; return 1; }
  discovered=$(printf '%s\n' "$@")
  for h in "${HEAVY[@]}"; do
    found=0
    for m in "$@"; do [ "$m" != "$h" ] || found=1; done
    [ "$found" = 1 ] || { echo "stale HEAVY entry: $h lost its tagged tests or moved; edit HEAVY" >&2; return 1; }
    batch=("$h")
    if [ "$h" = backend/services/event-processing ]; then
      for m in "$@"; do [ "$m" != "$REBALANCED" ] || batch+=("$m"); done
    fi
    cache=$(for m in "${batch[@]}"; do printf '%s/go.mod\n%s/go.sum\n' "$m" "$m"; done)
    if [ "$h" = "$DM_MODULE" ]; then
      for shard in "${DM_SHARDS[@]}"; do
        name=device-management
        # Keep the original PG16 and PG17 check names on the remaining packages.
        if [ "$shard" != rest ]; then name+=" $shard"; fi
        legs+=("$(jq -cn --arg name "$name" --arg modules "$h" --arg cache "$cache" --arg shard "$shard" '{ $name, $modules, $cache, $shard }')") || return 1
      done
    else
      legs+=("$(jq -cn --arg name "${h##*/}" --arg modules "${batch[*]}" --arg cache "$cache" '{ $name, $modules, $cache }')") || return 1
    fi
  done
  for m in "$@"; do
    [ "$m" != "$REBALANCED" ] || continue
    heavy=0
    for h in "${HEAVY[@]}"; do [ "$m" != "$h" ] || heavy=1; done
    [ "$heavy" = 1 ] || small+=("$m")
  done
  if [ ${#small[@]} -gt 0 ]; then
    cache=$(for m in "${small[@]}"; do printf '%s/go.mod\n%s/go.sum\n' "$m" "$m"; done)
    legs+=("$(jq -cn --arg modules "${small[*]}" --arg cache "$cache" '{name:"small",modules:$modules,cache:$cache}')") || return 1
  fi
  plan=$(printf '%s\n' "${legs[@]}" | jq -cs '.') || return 1
  jq -e --arg dm "$DM_MODULE" --args '
    (map(.name) | length == (unique | length))
    and ([.[] | select(.modules == $dm) | .shard] == $ARGS.positional)
    and ([.[] | select(.modules != $dm) | .modules | split(" ")[]] | length == (unique | length))
  ' "${DM_SHARDS[@]}" <<<"$plan" >/dev/null || { echo "duplicate or missing integration assignments" >&2; return 1; }
  planned=$(jq -r '.[].modules | split(" ")[]' <<<"$plan") || return 1
  check_plan_covers "${planned//$'\r'/}" "$discovered" >&2 || return 1
  printf '%s\n' "$plan"
}

CONTAINER=1
MODE=run
SELECTED=0
requested=()
while [ $# -gt 0 ]; do
  case "$1" in
    --no-container) CONTAINER=0 ;;
    --self-test) MODE=self-test ;;
    --matrix) MODE=matrix ;;
    --modules)
      [ $# -ge 2 ] || { echo "--modules needs a value" >&2; exit 1; }
      shift
      read -r -a requested <<<"$1"
      [ ${#requested[@]} -gt 0 ] || { echo "--modules must not be empty" >&2; exit 1; }
      SELECTED=1 ;;
    *) echo "unknown option: $1" >&2; exit 1 ;;
  esac
  shift
done

# ran_count reads a `go test -v` transcript on stdin and reports how many tests actually STARTED.
# It is a function so --self-test can exercise the same expression the run below trusts.
ran_count() { grep -c '^=== RUN' || true; }

# A file is integration-tagged when its constraint NAMES the tag positively: `integration`,
# `integration && unix`, `unix && integration`, or the legacy `// +build` form. `!integration`
# does not match. ONE definition, used by module discovery and by the per-test guard below, so the
# two cannot disagree about which files count.
TAG_RE='^(//go:build (.* )?integration( .*)?|// \+build .*integration.*)$'

# tagged_files lists (relative to the current directory, ./-prefixed) the integration-tagged
# *_test.go files. Run it from a module root.
#
# A file whose constraint also names `perf` (`integration && perf`) is the perf lane's, run by
# .github/workflows/perf.yml; it does not compile under `-tags integration`, so it is not one of
# this script's tests. The same holds for `claimsfixture` (`integration && claimsfixture`): the
# claims owner qualification fixture, which hack/migration-diff.sh verify runs under
# `-tags integration,claimsfixture` and requires by name. `integration && claims_dormant` is the
# switched-off build's, run and required the same way.
FOREIGN_TAG_RE='^//go:build .*\b(perf|claimsfixture|claims_dormant)\b'
tagged_files() {
  local f matches status
  matches=$(grep -rlE "$TAG_RE" . --include='*_test.go') || { [ "$?" -eq 1 ] && return 0; return 1; }
  while IFS= read -r f; do
    if grep -qE "$FOREIGN_TAG_RE" "$f"; then
      continue
    else
      status=$?
      [ "$status" -eq 1 ] || return "$status"
      printf '%s\n' "$f"
    fi
  done <<<"$matches"
}

# gated_files prints the *_test.go files (./-relative, like tagged_files) that exist ONLY with the
# integration tag, as the compiler's package loader sees it: the test files `go list` reports with
# the tag minus those it reports without. It shares no code with tagged_files, so a build-constraint
# spelling the grep does not know (a parenthesised or `||` expression, say) shows up as a file this
# lists and that does not. Run it from a module root.
# Request unsafe last as an end marker. Even a clean exit after a whole package record
# cannot pass for complete output. Package headers also distinguish no tests from no packages.
gated_files() (
  set -o pipefail
  local t side fmt args
  t=$(mktemp -d) || exit 1
  trap 'rm -rf "$t"' EXIT
  fmt='{{.ImportPath}}{{range .TestGoFiles}}{{"\n"}}{{$.Module.Path}} {{$.ImportPath}} {{.}}{{end}}{{range .XTestGoFiles}}{{"\n"}}{{$.Module.Path}} {{$.ImportPath}} {{.}}{{end}}'
  for side in on off; do
    args=()
    if [ "$side" = on ]; then args=(-tags integration); fi
    if ! go list "${args[@]}" -f "$fmt" ./... unsafe > "$t/raw" 2> "$t/err" || [ -s "$t/err" ]; then
      echo "go list failed in $PWD (integration $side)" >&2
      cat "$t/err" >&2
      exit 1
    fi
    tr -d '\r' < "$t/raw" > "$t/list" || exit 1
    if ! tail -c 8 "$t/list" | cmp -s - <(printf '\nunsafe\n'); then
      echo "empty or truncated go list in $PWD (integration $side)" >&2
      exit 1
    fi
    awk 'NF == 1 { next } NF != 3 { exit 1 } { print "." substr($2, length($1)+1) "/" $3 }' "$t/list" | sort -u > "$t/$side" || exit 1
  done
  comm -23 "$t/on" "$t/off"
)

# names_in prints the top-level Test functions declared in the files given as arguments.
names_in() { [ $# -eq 0 ] || sed -n 's/^func \(Test[A-Za-z0-9_]*\)(.*\*testing\.T).*/\1/p' "$@" | sort -u; }

# env_gated_files lists (./-relative, run from a module root) the UNTAGGED *_test.go files that read
# the DC_IT_PG* connection variables this script exports. Their tests skip without a database in the
# go job and run only here, so the integration run keeps them even though no build tag names them.
env_gated_files() {
  local f
  { grep -rlE 'DC_IT_PG' . --include='*_test.go' || [ $? = 1 ]; } | sort | while IFS= read -r f; do
    # The purge measurement is compiled only by hack/purge-measure.sh.
    if grep -qE "$TAG_RE|^//go:build purgemeasure$" "$f"; then continue; else [ $? = 1 ] || return 1; fi
    printf '%s\n' "$f"
  done
}

# This test may skip in the unit job. Pin its identity independently of where
# the connection helper lives, and never apply the unit skip exception here.
PG_REQUIRED='github.com/devicechain-io/dc-event-management/processor TestANewRelationshipRedeliveryIsStoredOnceOnPostgres'
required_pairs() {
  local module=$1
  shift
  pairs_in "$@" || return 1
  if [ "$module" = backend/services/event-management ]; then echo "$PG_REQUIRED"; fi
}

# run_regexp turns test names (one per line, on stdin) into the anchored -run alternation that selects
# exactly them: ^(A|B|C)$. It fails on an empty list, because `-run '^()$'` would match nothing and
# a run that selects nothing is how a gate stays green over coverage it lost.
run_regexp() {
  local joined
  joined=$(sed '/^$/d' | sort -u | paste -sd'|' -)
  [ -n "$joined" ] || return 1
  printf '^(%s)$
' "$joined"
}

# pairs_in prints `package TestName` for every top-level Test function declared in the files given
# as arguments (./-relative, run from a module root): a file's package is the module path joined
# with the file's directory.
pairs_in() {
  local module f dir pkg names
  module=$(sed -n 's/^module[[:space:]]\{1,\}\([^[:space:]]*\).*/\1/p' go.mod | tr -d '\r') || return 1
  [ -n "$module" ] || return 1
  for f in "$@"; do
    dir=$(dirname "${f#./}")
    pkg=$module
    [ "$dir" = "." ] || pkg="$module/$dir"
    names=$(names_in "$f") || return 1
    if [ -n "$names" ]; then printf '%s\n' "$names" | sed "s|^|$pkg |"; fi
  done | sort -u
}

# by_package reads a `go test -v` transcript on stdin and prefixes every line with the package it
# belongs to and a tab. go test never interleaves packages: each one's output is printed whole and
# closed by its summary line (`ok`, `FAIL` or `?`, then the import path). Lines with no summary
# after them (a truncated transcript) belong to "?", which no expected package matches.
by_package() {
  awk '{ buf[n++] = $0 }
    /^(ok|FAIL|\?)[ \t]+[^ \t]/ { for (i = 0; i < n; i++) print $2 "\t" buf[i]; n = 0 }
    END { for (i = 0; i < n; i++) print "?\t" buf[i] }'
}

# Shards must actually start every assigned top-level test once, including
# same-name matches in other packages that the old module-wide filter ran.
check_shard_run() {
  local started
  started=$(by_package | awk -F '\t' '$2 ~ /^=== RUN +Test[^ /]+$/ {
    split($2, fields, " "); print $1 " " fields[3]
  }' | LC_ALL=C sort) || return 1
  diff -u --label assigned --label started <(LC_ALL=C sort <<<"$1") <(printf '%s\n' "$started")
}

# Require a start and a PASS in the same package. A passing parent cannot
# hide a skipped assertion-bearing child. Only reviewed tagged top-level
# skips are exempt, and they must still start.
never_started() {
  local transcript e pkg n verdict
  transcript=$(by_package) || return 1
  for e in "$@"; do
    pkg=${e%% *} n=${e#* }
    verdict=$(awk -F'\t' -v p="$pkg" -v n="$n" '
      $1 == p {
        if ($2 ~ ("^=== RUN +" n "$")) started = 1
        if ($2 ~ ("^--- PASS: " n " ")) passed = 1
        if ($2 ~ ("^--- SKIP: " n " ")) skipped = 1
        if ($2 ~ ("^ *--- SKIP: " n "/")) child = 1
      }
      END {
        if (!started) print "never started"
        else if (child) print "skipped subtest"
        else if (skipped) print "skipped"
        else if (!passed) print "no pass"
      }' <<<"$transcript") || return 1
    if [ "$verdict" = skipped ] && [ "$e" != "$PG_REQUIRED" ] && grep -qxF "$e" <<<"${SKIP_OK:-}"; then continue; fi
    if [ -n "$verdict" ]; then echo "$e ($verdict)"; fi
  done
}

# recovered_stacks reads a `go test` transcript on stdin and handles each goroutine stack that
# graphql-go's default logger prints for a resolver panic it RECOVERED. MODE is `strip` (print
# the transcript without those stacks) or `keep` (print ONLY the stacks logged while a test named
# in NAMES, a newline-separated list, was running). A stack is recognised by the logger's REAL
# shape: a line that starts with the standard log timestamp, then `graphql: panic occurred:`, and
# whose very next line is a `goroutine N [..]:` header. Anything else that merely contains that
# text (a test's own `_test.go:12: unexpected error: graphql: panic occurred: ...` assertion, or
# a logger line with no stack under it) is not a stack and is never dropped. The stack then runs
# through its function and `\t/path.go:N` frame lines to the `context:` line that closes it. A
# stack NOT under that logger line, from a test that panicked for real, is kept whole.
# (Explicit digit classes, not {n}: mawk, which CI's runner may use, has no interval expressions.)
recovered_stacks() {
  # Read the roster as input so it can exceed the kernel's argument limit.
  awk -v mode="$1" '
    FILENAME == ARGV[1] { if ($0 != "") failing[$0] = 1; next }
    # The test that is running once test n has finished: its parent, or none. A sequential
    # subtest completing hands the transcript back to its parent, whose later output (and the
    # logger lines it causes, which do not repeat a `=== NAME` header) still belongs to the parent.
    function parentof(n,   i) { i = match(n, /\/[^\/]*$/); return i ? substr(n, 1, i - 1) : "" }
    function emit(line) { if (mode == "strip") print line }
    function emit_stack(line) { if (mode == "keep" && (cur in failing)) print line }
    /^=== (RUN|CONT|NAME) / { cur = $3 }
    /^[[:space:]]*--- (FAIL|PASS|SKIP): / { cur = parentof($3) }
    held != "" {
      h = held; held = ""
      if ($0 ~ /^goroutine [0-9]+ \[.*\]:$/) { skip = 1; emit_stack(h); emit_stack($0); next }
      emit(h)
    }
    skip && (/^\t/ || /^$/ || /^created by / ||
             /^\.\.\.[0-9]+ (additional )?frames/ || /^[A-Za-z_][^ \t]*\(.*\)$/) { emit_stack($0); next }
    skip && /^context: / { skip = 0; emit_stack($0); next }
    { skip = 0 }
    /^[0-9][0-9][0-9][0-9]\/[0-9][0-9]\/[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9](\.[0-9]+)? graphql: panic occurred: / { held = $0; next }
    { emit($0) }
    END { if (held != "") emit(held) }' <(printf '%s\n' "$2") -
}
strip_recovered_stacks() { recovered_stacks strip ""; }

# failing_test_output reads a `go test` transcript on stdin and prints what the FAILING tests
# themselves printed: each failing test's own stretch of the transcript, from its
# `=== RUN|CONT|NAME` header (or its `--- FAIL` line, where non -v output lands) to the next
# header, each stretch introduced by `> <test>`. Under -v that is where the `_test.go:N:`
# assertion lines are, and they come BEFORE the `--- FAIL` line rather than under it, which is
# why reading only what follows `--- FAIL` found nothing. A stretch longer than BLOCK_HEAD +
# BLOCK_CAP lines keeps its first BLOCK_HEAD lines and its last BLOCK_CAP, with an explicit
# marker between: the assertion is usually near one end (before the noise, or last), but a
# t.Cleanup that logs after a t.Fatal pushes it off the tail and a noisy test pushes it off the
# head, so neither end alone is enough. Run it on a stripped transcript.
BLOCK_CAP=${BLOCK_CAP:-25}
BLOCK_HEAD=${BLOCK_HEAD:-10}
# head_tail H T copies stdin, but when it is longer than H+T lines keeps the first H and the last T
# with a marker for what was left out between them.
head_tail() {
  awk -v h="$1" -v t="$2" '{ b[NR] = $0 } END {
    if (NR <= h + t) { for (i = 1; i <= NR; i++) print b[i]; exit }
    for (i = 1; i <= h; i++) print b[i]
    print "  ... (" (NR - h - t) " line(s) left out between the first " h " and the last " t ")"
    for (i = NR - t + 1; i <= NR; i++) print b[i] }'
}
failing_test_output() {
  local transcript names
  transcript=$(cat) || return 1
  names=$(sed -n 's/^[[:space:]]*--- FAIL: \([^ ]*\) .*/\1/p' <<<"$transcript") || return 1
  [ -n "$names" ] || return 0
  awk -v cap="$BLOCK_CAP" -v head="$BLOCK_HEAD" '
    function parentof(n,   i) { i = match(n, /\/[^\/]*$/); return i ? substr(n, 1, i - 1) : "" }
    FILENAME == ARGV[1] { if ($0 != "") failing[$0] = 1; next }
    function flush(   from, i) {
      if (cur == "" || len == 0) { len = 0; return }
      print "  > " cur
      if (len <= head + cap) { for (i = 1; i <= len; i++) print buf[i] }
      else {
        for (i = 1; i <= head; i++) print buf[i]
        print "  ... (" (len - head - cap) " line(s) of " cur " left out between its first " head " and its last " cap ")"
        for (i = len - cap + 1; i <= len; i++) print buf[i]
      }
      len = 0
    }
    /^=== (RUN|CONT|NAME|PAUSE) / { flush(); cur = ($2 != "PAUSE" && ($3 in failing)) ? $3 : ""; next }
    /^[[:space:]]*--- (FAIL|PASS|SKIP): / { flush(); p = parentof($3); cur = ($2 == "FAIL:" && ($3 in failing)) ? $3 : ((p in failing) ? p : ""); next }
    /^(PASS|FAIL|ok )/ { flush(); cur = ""; next }
    cur != "" { buf[++len] = $0 }
    END { flush() }' <(printf '%s\n' "$names") - <<<"$transcript"
}

# failing_only reads a `go test -v` transcript on stdin and drops what tests that PASSED (or were
# skipped) printed: each line from such a test's `=== RUN|CONT|NAME` header to the next header or
# `--- ` result line. Only a test with a `--- PASS` or `--- SKIP` line loses its lines, so a failing
# test keeps them, and so does one that never finished: a timeout or a runtime crash (`panic:`,
# `fatal error:`) prints no result for the test it interrupted, so its crash stays in the dump.
# Lines no test owns are kept. Without it the dump below showed a passing
# test's `_test.go:N:` lines straight after an unrelated `--- FAIL`, where they read as the
# failure: a negative control that logs the excess it was built to produce looked like the main
# test's assertion. Without `=== RUN` headers (non -v output) nothing is dropped.
failing_only() {
  local transcript passed
  transcript=$(cat) || return 1
  passed=$(sed -n 's/^[[:space:]]*--- \(PASS\|SKIP\): \([^ ]*\) .*/\2/p' <<<"$transcript") || return 1
  awk '
    function parentof(n,   i) { i = match(n, /\/[^\/]*$/); return i ? substr(n, 1, i - 1) : "" }
    FILENAME == ARGV[1] { if ($0 != "") passed[$0] = 1; next }
    /^=== (RUN|CONT|NAME) / { quiet = ($3 in passed); print; next }
    /^[[:space:]]*--- (FAIL|PASS|SKIP): / { quiet = (parentof($3) in passed); print; next }
    !quiet { print }' <(printf '%s\n' "$passed") - <<<"$transcript"
}

# failure_roster lists failed tests and starts with no terminal verdict, including paused
# parallel tests and subtests. A truncated final package has no import path in the -v stream.
failure_roster() {
  by_package | awk '
    {
      pkg = substr($0, 1, index($0, "\t") - 1)
      sub(/^[^\t]*\t/, "")
      if (/^(ok|\?)[ \t]/) passed[pkg] = 1
      if (/^=== RUN / || /^[[:space:]]*--- FAIL: /) {
        key = pkg SUBSEP $3
        if (!(key in verdict)) order[++n] = key
        verdict[key] = ($2 == "FAIL:") ? "failed" : "unfinished"
      }
      if (/^[[:space:]]*--- (PASS|SKIP): /) verdict[pkg SUBSEP $3] = ""
    }
    END {
      for (i = 1; i <= n; i++) {
        key = order[i]
        split(key, pair, SUBSEP)
        if (verdict[key] != "" && !passed[pair[1]])
          printf "  %s: %s %s\n", verdict[key], pair[1], pair[2]
      }
    }'
}

# Keep each failed package's first crash header and its context even when stack frames would
# fill the dump cap. With no crash, show its first FAIL block; failing_test_output below also
# finds the assertion lines that -v prints before that verdict.
first_failure_block() {
  by_package | awk '
    function emit(   i) {
      if (!n || passed) return
      print crash ? "  First panic or runtime fatal error:" : "  First test failure:"
      for (i = 1; i <= n; i++) print block[i]
    }
    {
      nextPkg = substr($0, 1, index($0, "\t") - 1)
      if (nextPkg != pkg) {
        emit()
        pkg = nextPkg
        crash = fail = closed = passed = n = 0
      }
      sub(/^[^\t]*\t/, "")
    }
    /^(ok|\?)[ \t]/ { passed = 1; next }
    !crash && /^(panic:|fatal error:)/ { crash = NR; closed = n = 0 }
    crash {
      if (/^FAIL([[:space:]]|$)/) closed = 1
      if (!closed && n < 20) block[++n] = $0
      next
    }
    !fail && /^[[:space:]]*--- FAIL: / { fail = NR }
    fail && NR > fail && /^(=== |--- |PASS$|FAIL([[:space:]]|$)|ok[[:space:]])/ { closed = 1 }
    fail && !closed && n < 20 { block[++n] = $0 }
    END { emit() }'
}

# failure_evidence reads a `go test -v` transcript on stdin and prints what a red module shows.
# The test roster comes first. The other parts have separate caps: the first crash or FAIL
# block per package, the `--- FAIL` lines, what each failing test printed, and the filtered dump (every
# `_test.go:N:` line no passing test printed, and the frames of a panic that was not recovered;
# see failing_only). Recovered graphql panic
# stacks are stripped from all of it first, and counted.
failure_evidence() {
  local raw clean recovered names kept
  raw=$(cat)
  recovered=$(printf '%s\n' "$raw" | grep -cE '^[0-9][0-9][0-9][0-9]/[0-9][0-9]/[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9](\.[0-9]+)? graphql: panic occurred: ' || true)
  clean=$(printf '%s\n' "$raw" | strip_recovered_stacks)
  names=$(sed -n 's/^[[:space:]]*--- FAIL: \([^ ]*\) .*/\1/p' <<<"$raw") || return 1
  failure_roster <<<"$clean"
  first_failure_block <<<"$clean"
  printf '%s\n' "$clean" | grep -E '^\s*--- FAIL' | sed -n '1,40p'
  printf '%s\n' "$clean" | failing_test_output | sed -n '1,80p'
  # A recovered panic is not by itself a failure, but one logged while a test that FAILED was
  # running may be why it failed (a resolver panic answers null, the assertion says "got null"),
  # so those stacks, and only those, are kept, in a section of their own with its own cap.
  kept=""
  [ -z "$names" ] || kept=$(printf '%s\n' "$raw" | recovered_stacks keep "$names")
  if [ -n "$kept" ]; then
    echo "  (resolver panics graphql-go recovered while a failing test was running:)"
    printf '%s\n' "$kept" | sed -n '1,60p'
    [ "$(printf '%s\n' "$kept" | wc -l)" -le 60 ] || echo "  (more recovered stack lines of failing tests left out)"
  fi
  printf '%s\n' "$clean" | failing_only | grep -E '^--- FAIL|_test\.go:[0-9]+:|^panic|^\s+/.*\.go:[0-9]+' | head_tail 20 40
  if [ -n "$kept" ]; then
    recovered=$((recovered - $(printf '%s
' "$kept" | grep -cE '^[0-9][0-9][0-9][0-9]/[0-9][0-9]/[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9](\.[0-9]+)? graphql: panic occurred: ' || true)))
  fi
  [ "$recovered" -le 0 ] || echo "  ($recovered stack(s) of resolver panics graphql-go recovered and logged left out)"
}

# allowed_skips_here prints the `package TestName` pairs, of the tagged files given as arguments,
# that the silent-skip allowlist lists exactly and with a reason. Run it from a module root.
allowed_skips_here() {
  local pair allow
  allow=$(tr -d '\r' < "${SKIP_ALLOWLIST:-$root/hack/silent-skip-allowlist.txt}" | awk '!/^[[:space:]]*(#|$)/ {
      split($0, part, "#"); n = split(part[1], f, " ")
      if (n == 2 && index($0, "#") && part[2] ~ /[^[:space:]]/) print f[1] " " f[2] }')
  while IFS= read -r pair; do
    if [ -n "$pair" ] && grep -qxF "$pair" <<<"$allow"; then echo "$pair"; fi
  done < <(pairs_in "$@")
}

# 🔴 ONLY THE PACKAGES THE TAG CHANGES, AND THAT IS NOT A CUT. The tag is a build constraint and
# nothing else: a package whose test binary links no file the tag adds or removes (in itself, its
# tests, or any package it links) compiles to the SAME binary with `-tags integration` as without
# it, and the `go` job already runs that binary for every package of every module (and under
# -race on the nightly and dispatched runs). Running it here again only bought time: integration (core) spent ~19 of its 21 minutes
# re-running untagged packages (core/messaging alone ~17) and was the last job of the run to finish.
# The only environment this script adds is the DC_IT_PG*
# server. The run below also includes packages of required untagged PostgreSQL tests.
#
# tag_changed <on> <off> <roots> is pure, so --self-test can drive it: <on> and <off> are
# `ImportPath|files` lines of `go list -deps -test` with and without the tag (GoFiles of a test
# variant `p [p.test]` carry its test files), <roots> is `ImportPath|dep,dep` lines of
# `go list -test` with the tag. A listing that differs is a changed package, matched by its exact
# import path: a changed TEST variant `p [p.test]` changes only p's own binary, never that of a
# package linking plain p. It prints each package whose test main `p.test` is, or links, a changed one.
tag_changed() {
  awk -F'|' '
    FILENAME == ARGV[1] { on[$0] = 1; next }
    FILENAME == ARGV[2] { off[$0] = 1; next }
    !ready {
      for (k in on) if (!(k in off)) { split(k, a, "|"); changed[a[1]] = 1 }
      for (k in off) if (!(k in on)) { split(k, a, "|"); changed[a[1]] = 1 }
      ready = 1
    }
    $1 ~ /\.test$/ {
      hit = ($1 in changed)
      n = split($2, d, ",")
      for (i = 1; i <= n && !hit; i++) if (d[i] in changed) hit = 1
      if (hit) { p = $1; sub(/\.test$/, "", p); print p }
    }' "$1" "$2" "$3" | sort -u
}

# tag_changed_here runs tag_changed on the module in the current directory; it fails when the
# package loader does.
tag_changed_here() {
  local t rc=0 fmt='{{.ImportPath}}|{{if .Error}}error {{end}}{{.GoFiles}}{{.CgoFiles}}'
  t=$(mktemp -d) || return 1
  { go list -deps -test -tags integration -f "$fmt" ./... > "$t/on.raw" &&
    go list -deps -test -f "$fmt" ./... > "$t/off.raw" &&
    go list -test -tags integration -f '{{.ImportPath}}|{{join .Deps ","}}' ./... > "$t/roots.raw" &&
    [ -s "$t/on.raw" ] && [ -s "$t/off.raw" ] && [ -s "$t/roots.raw" ] &&
    tr -d '\r' < "$t/on.raw" > "$t/on" && tr -d '\r' < "$t/off.raw" > "$t/off" && tr -d '\r' < "$t/roots.raw" > "$t/roots" &&
    tag_changed "$t/on" "$t/off" "$t/roots"; } || rc=1
  rm -rf "$t"
  return "$rc"
}

large_failure_evidence_selftest() {
  local out
  # Check the filter directly because the earlier sections can still print evidence if it crashes.
  out=$(
    set -o pipefail
    awk 'BEGIN {
      for (i = 1; i <= 200001; i++) {
        printf "=== RUN   TestPassed%06d\n", i
        if (i == 1) print "    passed_test.go:5: passing log"
        printf "--- PASS: TestPassed%06d (0.00s)\n", i
      }
      print "=== RUN   TestLargeFailure"
      print "    large_test.go:42: expected 1, got 2"
      print "--- FAIL: TestLargeFailure (0.00s)"
      print "FAIL"
    }' | failing_only | grep -E '^--- FAIL:|_test\.go:[0-9]+:'
  ) || { echo "self-test FAILED: failing_only could not filter a transcript with 200001 passed tests"; return 1; }
  [[ "$out" == $'    large_test.go:42: expected 1, got 2\n--- FAIL: TestLargeFailure (0.00s)' ]] || {
    echo "self-test FAILED: failing_only lost the failure or kept passing output: [$out]"; return 1;
  }

  # The two helpers that use failed-test names must also handle a roster beyond the argument limit.
  out=$(
    awk 'BEGIN {
      print "=== RUN   TestLargeFailure"
      print "2026/11/29 09:44:00 graphql: panic occurred: boom"
      print "goroutine 1 [running]:"
      print "\t/w/dm/large_resolver.go:7 +0x58"
      print "context: context.Background"
      print "    large_test.go:42: expected 1, got 2"
      print "--- FAIL: TestLargeFailure (0.00s)"
      for (i = 1; i <= 20000; i++) printf "--- FAIL: TestOtherFailure%06d (0.00s)\n", i
      print "FAIL"
    }' | failure_evidence
  )
  [[ "$out" == *$'  > TestLargeFailure\n    large_test.go:42: expected 1, got 2'* ]] || {
    echo "self-test FAILED: failing_test_output lost the assertion with a large failing roster"; return 1;
  }
  [[ "$out" == *"  (resolver panics graphql-go recovered while a failing test was running:)"*"/w/dm/large_resolver.go:7"* ]] || {
    echo "self-test FAILED: recovered_stacks lost the resolver frame with a large failing roster"; return 1;
  }
}

# The negative control, in the shape the other hack/ gates use: a guard is worth nothing until it
# has been shown to fire. This one exists because a `-run` filter that matches nothing exits 0 with
# "no tests to run", which is indistinguishable from a pass — the exact way the first draft of this
# script reported success while skipping 5 of 13 tagged tests.
if [ "$MODE" = "self-test" ]; then
  large_failure_evidence_selftest || exit 1
  empty=$(printf 'testing: warning: no tests to run\nPASS\nok  \tfoo\t0.001s\n' | ran_count)
  if [ "$empty" -ne 0 ]; then
    echo "self-test FAILED: the guard counted $empty started tests in a transcript that ran none"
    exit 1
  fi
  # The counterweight. A guard that always reports zero would pass the check above and then fail
  # every real module, which is a different broken instrument with the same green summary.
  real=$(printf '=== RUN   TestOne\n--- PASS: TestOne (0.00s)\n=== RUN   TestTwo\n--- PASS: TestTwo (0.00s)\nPASS\n' | ran_count)
  if [ "$real" -ne 2 ]; then
    echo "self-test FAILED: the guard counted $real started tests in a transcript that ran 2"
    exit 1
  fi
  # The per-test guard gets the same pair of controls: it must name a test that never started and
  # one that skipped, and must stay silent when every expected test ran. It reads tests as
  # `package TestName`, attributing each transcript line to the package whose summary closes it.
  ok_p='ok  \texample/p\t0.01s\n'
  gone=$(printf "=== RUN   TestOne\n--- PASS: TestOne (0.00s)\n=== RUN   TestSkipped\n--- SKIP: TestSkipped (0.00s)\nPASS\n%b" "$ok_p" \
    | never_started 'example/p TestOne' 'example/p TestMissing' 'example/p TestSkipped' | tr '\n' ';')
  if [ "$gone" != "example/p TestMissing (never started);example/p TestSkipped (skipped);" ]; then
    echo "self-test FAILED: the per-test guard reported [$gone] for a missing and a skipped test"
    exit 1
  fi
  # A reviewed skip is excused, and only the skip: an allowlisted test that never started is not.
  gone=$(printf "=== RUN   TestOne\n--- PASS: TestOne (0.00s)\n=== RUN   TestSkipped\n--- SKIP: TestSkipped (0.00s)\nPASS\n%b" "$ok_p" \
    | SKIP_OK='example/p TestSkipped' never_started 'example/p TestOne' 'example/p TestSkipped' | tr '\n' ';')
  if [ -n "$gone" ]; then
    echo "self-test FAILED: the per-test guard reported [$gone] for an allowlisted skip"
    exit 1
  fi
  gone=$(printf "=== RUN   TestOne\n--- PASS: TestOne (0.00s)\nPASS\n%b" "$ok_p" \
    | SKIP_OK='example/p TestMissing' never_started 'example/p TestOne' 'example/p TestMissing' | tr '\n' ';')
  if [ "$gone" != "example/p TestMissing (never started);" ]; then
    echo "self-test FAILED: an allowlisted test that never started was excused: [$gone]"
    exit 1
  fi
  # Two packages declare the same names. Package a's skip of TestShared is allowlisted and b's is
  # not; a ran TestRunsInA and b's never started. Each is judged in its own package, so
  # a's RUN and allowed SKIP lines excuse nothing in b.
  two=$(printf '=== RUN   TestShared\n--- SKIP: TestShared (0.00s)\n=== RUN   TestRunsInA\n--- PASS: TestRunsInA (0.00s)\nPASS\nok  \texample/a\t0.01s\n=== RUN   TestShared\n--- SKIP: TestShared (0.00s)\nPASS\nok  \texample/b\t0.01s\n')
  gone=$(printf '%s\n' "$two" | SKIP_OK='example/a TestShared' never_started 'example/a TestShared' 'example/a TestRunsInA' \
    'example/b TestShared' 'example/b TestRunsInA' | tr '\n' ';')
  if [ "$gone" != "example/b TestShared (skipped);example/b TestRunsInA (never started);" ]; then
    echo "self-test FAILED: a same-named test in another package was excused: [$gone]"
    exit 1
  fi
  # A transcript cut off before its package summary proves nothing ran there.
  gone=$(printf '=== RUN   TestOne\n--- PASS: TestOne (0.00s)\n' | never_started 'example/p TestOne' | tr '\n' ';')
  if [ "$gone" != "example/p TestOne (never started);" ]; then
    echo "self-test FAILED: a test with no package summary after it was taken as started: [$gone]"
    exit 1
  fi
  gone=$(printf "=== RUN   TestOne\n    --- SKIP: TestOne/only (0.00s)\n--- PASS: TestOne (0.00s)\n%b" "$ok_p" |
    never_started 'example/p TestOne') || exit 1
  [ "$gone" = 'example/p TestOne (skipped subtest)' ] || { echo "self-test FAILED: skipped child accepted"; exit 1; }
  gone=$(printf "=== RUN   TestOne\n%b" "$ok_p" | never_started 'example/p TestOne') || exit 1
  [ "$gone" = 'example/p TestOne (no pass)' ] || { echo "self-test FAILED: mere start accepted"; exit 1; }
  # Simulate the connection check moving out of the test file. The PG
  # expectation survives independently, and even the unit allowance cannot excuse it.
  pg_pkg=${PG_REQUIRED%% *} pg_name=${PG_REQUIRED#* }
  gone=$(printf '=== RUN   %s\n--- SKIP: %s (0.00s)\nok  \t%s\t0.01s\n' "$pg_name" "$pg_name" "$pg_pkg" |
    SKIP_OK="$PG_REQUIRED" never_started "$PG_REQUIRED") || exit 1
  [ "$gone" = "$PG_REQUIRED (skipped)" ] || { echo "self-test FAILED: required PG skip accepted"; exit 1; }
  # pairs_in and the allowlist resolve by exact package and name, and an entry without a reason
  # counts for nothing: only example.com/m/sub TestListed is excused.
  st=$(mktemp -d) || exit 1
  mkdir -p "$st/sub"
  printf 'module example.com/m\n\ngo 1.27\n' > "$st/go.mod"
  printf 'package sub\n\nfunc TestListed(t *testing.T) {}\nfunc TestNoReason(t *testing.T) {}\nfunc TestOtherPackage(t *testing.T) {}\n' > "$st/sub/a_test.go"
  printf 'package m\n\nfunc TestRoot(t *testing.T) {}\n' > "$st/b_test.go"
  printf '# header\nexample.com/m/sub TestListed # opt-in measurement\nexample.com/m/sub TestNoReason\nexample.com/m/sub TestNoReason #  \nexample.com/m TestOtherPackage # wrong package\n' > "$st/allow"
  pinned=$(cd "$st" && required_pairs backend/services/event-management ./b_test.go) || exit 1
  grep -qxF "$PG_REQUIRED" <<<"$pinned" || { echo "self-test FAILED: PG test lost after helper extraction"; exit 1; }
  pairs=$(cd "$st" && pairs_in ./sub/a_test.go ./b_test.go | tr '\n' ';')
  ok=$(cd "$st" && SKIP_ALLOWLIST="$st/allow" allowed_skips_here ./sub/a_test.go ./b_test.go | tr '\n' ';')
  rm -rf "${st:?}"
  if [ "$pairs" != "example.com/m TestRoot;example.com/m/sub TestListed;example.com/m/sub TestNoReason;example.com/m/sub TestOtherPackage;" ]; then
    echo "self-test FAILED: pairs_in resolved [$pairs]"
    exit 1
  fi
  if [ "$ok" != "example.com/m/sub TestListed;" ]; then
    echo "self-test FAILED: allowed_skips_here resolved [$ok], want [example.com/m/sub TestListed;]"
    exit 1
  fi
  quiet=$(printf "=== RUN   TestOne\n--- PASS: TestOne (0.00s)\n=== RUN   TestOneMore\nPASS\n%b" "$ok_p" | never_started 'example/p TestOne')
  if [ -n "$quiet" ]; then
    echo "self-test FAILED: the per-test guard named [$quiet] although every expected test ran"
    exit 1
  fi
  # And the tag matcher, because a pattern that misses a syntax silently drops a file from every
  # check built on it.
  for ok in '//go:build integration' '//go:build integration && unix' '//go:build unix && integration' '// +build integration'; do
    grep -qE "$TAG_RE" <<<"$ok" || { echo "self-test FAILED: tag matcher missed [$ok]"; exit 1; }
  done
  for no in '//go:build !integration' '//go:build interop' '//go:build integrationx' '// integration notes'; do
    if grep -qE "$TAG_RE" <<<"$no"; then echo "self-test FAILED: tag matcher accepted [$no]"; exit 1; fi
  done
  # A file another job runs is not this script's: perf and the claims fixture, and nothing else.
  for ok in '//go:build integration && perf' '//go:build integration && claimsfixture' '//go:build claimsfixture && integration' '//go:build integration && claims_dormant'; do
    grep -qE "$FOREIGN_TAG_RE" <<<"$ok" || { echo "self-test FAILED: foreign-tag matcher missed [$ok]"; exit 1; }
  done
  for no in '//go:build integration' '//go:build integration && claimsfixturex' '//go:build integration && unix'; do
    if grep -qE "$FOREIGN_TAG_RE" <<<"$no"; then echo "self-test FAILED: foreign-tag matcher accepted [$no]"; exit 1; fi
  done
  # Plan counterweights prove grouping, ordering and cache inputs, not merely rejection.
  plan=$(build_plan "${HEAVY[@]}" "$REBALANCED" backend/other-one backend/other-two) || exit 1
  jq -e 'length == 10
    and (map(select(.shard) | .shard) == ["rest","processor","model-1","model-2","model-3"])
    and .[1].name == "device-management" and .[-1].name == "small"
    and .[-2].name == "event-processing"
    and .[-2].modules == "backend/services/event-processing backend/services/command-delivery"
    and .[-2].cache == "backend/services/event-processing/go.mod\nbackend/services/event-processing/go.sum\nbackend/services/command-delivery/go.mod\nbackend/services/command-delivery/go.sum"
    and .[-1].modules == "backend/other-one backend/other-two"
    and .[-1].cache == "backend/other-one/go.mod\nbackend/other-one/go.sum\nbackend/other-two/go.mod\nbackend/other-two/go.sum"
  ' <<<"$plan" >/dev/null || { echo "self-test FAILED: mixed plan"; exit 1; }
  plan=$(build_plan "${HEAVY[@]}") || exit 1
  jq -e 'length == 9 and all(.name != "small")' <<<"$plan" >/dev/null || { echo "self-test FAILED: heavy-only plan"; exit 1; }
  if out=$(build_plan "${HEAVY[@]:1}" 2>&1); then echo "self-test FAILED: stale HEAVY accepted"; exit 1; fi
  [[ "$out" == *"${HEAVY[0]}"* ]] || { echo "self-test FAILED: stale entry not named"; exit 1; }
  if build_plan >/dev/null 2>&1; then echo "self-test FAILED: empty plan accepted"; exit 1; fi
  ok_run=$(printf '=== RUN   TestShared\n=== RUN   TestShared/child\nok  example/a\n')
  check_shard_run 'example/a TestShared' <<<"$ok_run" || exit 1
  if check_shard_run 'example/b TestShared' <<<"$ok_run" >/dev/null ||
     check_shard_run 'example/a TestShared' <<<"$ok_run"$'\n'"$ok_run" >/dev/null; then
    echo "self-test FAILED: shard transcript accepted the wrong package or a duplicate start"
    exit 1
  fi
  out=$(check_plan_covers $'one\ntwo' $'two\none') || { echo "self-test FAILED: identical coverage rejected"; exit 1; }
  [ -z "$out" ] || { echo "self-test FAILED: identical coverage noisy"; exit 1; }
  if out=$(check_plan_covers one $'one\nmissing'); then echo "self-test FAILED: missing module accepted"; exit 1; fi
  [[ "$out" == *missing* ]] || { echo "self-test FAILED: missing module not named"; exit 1; }
  if out=$(check_plan_covers $'one\nextra' one); then echo "self-test FAILED: extra module accepted"; exit 1; fi
  [[ "$out" == *extra* ]] || { echo "self-test FAILED: extra module not named"; exit 1; }
  # The package selection. Selected: x/a (a tagged test file), x/b (links x/h, whose tagged NON-test
  # file the tag adds) and x/o (a package that has tests only under the tag). Not selected: x/c,
  # which links plain x/a — only x/a's TEST variant changed, and a match by package path rather
  # than exact import path selected 12 of core's 99 packages instead of 5 — nor x/a's plain line.
  t=$(mktemp -d)
  printf '%s\n' 'x/a|[a.go]' 'x/a [x/a.test]|[a.go a_test.go a_it_test.go]' 'x/a.test|[_testmain.go]' \
    'x/h|[h.go h_pg.go]' 'x/b|[b.go]' 'x/b [x/b.test]|[b.go b_test.go]' 'x/b.test|[_testmain.go]' \
    'x/c|[c.go]' 'x/c [x/c.test]|[c.go c_test.go]' 'x/c.test|[_testmain.go]' \
    'x/o_test [x/o.test]|[o_it_test.go]' 'x/o.test|[_testmain.go]' > "$t/on"
  printf '%s\n' 'x/a|[a.go]' 'x/a [x/a.test]|[a.go a_test.go]' 'x/a.test|[_testmain.go]' \
    'x/h|[h.go]' 'x/b|[b.go]' 'x/b [x/b.test]|[b.go b_test.go]' 'x/b.test|[_testmain.go]' \
    'x/c|[c.go]' 'x/c [x/c.test]|[c.go c_test.go]' 'x/c.test|[_testmain.go]' > "$t/off"
  printf '%s\n' 'x/a|fmt' 'x/a.test|x/a [x/a.test],fmt' 'x/b.test|x/b [x/b.test],x/h,fmt' \
    'x/c.test|x/c [x/c.test],x/a,fmt' 'x/o.test|x/o_test [x/o.test],x/o' > "$t/roots"
  got=$(tag_changed "$t/on" "$t/off" "$t/roots" | tr '\n' ' ')
  [ "$got" = "x/a x/b x/o " ] || { echo "self-test FAILED: tag_changed selected [$got], want [x/a x/b x/o ]"; rm -rf "$t"; exit 1; }
  # The counterweight: when the tag changes nothing, nothing is selected (a selection that always
  # named every package would pass the check above as a no-op).
  cp "$t/off" "$t/off2"
  got=$(tag_changed "$t/off" "$t/off2" "$t/roots")
  [ -z "$got" ] || { echo "self-test FAILED: tag_changed selected [$got] when the tag changes nothing"; rm -rf "$t"; exit 1; }
  rm -rf "$t"
  # The failure evidence, against a planted transcript in the shape that once hid an assertion: a
  # PASSING package logging 40 resolver panics graphql-go recovered (each a full goroutine stack,
  # one frame of it in a _test.go file) and 70 t.Log lines of its own, then a FAILING package whose -v output puts its
  # assertion line BEFORE its `--- FAIL`.
  planted=$(
    printf '=== RUN   TestAutomationWriteWalk\n'
    for i in $(seq 1 40); do
      printf '2026/11/29 09:44:00 graphql: panic occurred: runtime error: invalid memory address or nil pointer dereference\n'
      printf 'goroutine %d [running]:\n' "$((100 + i))"
      printf 'github.com/graph-gophers/graphql-go/log.(*DefaultLogger).LogPanic(0x0?, {0x2fe5f30, 0x22648e06f710}, {0x2b8dd20, 0x2fe5f30})\n'
      printf '\t/go/pkg/mod/github.com/graph-gophers/graphql-go@v1.11.1/log/log.go:29 +0x65\n'
      printf 'github.com/graph-gophers/graphql-go/internal/exec.execFieldSelection.func2.1()\n'
      printf '\t/go/pkg/mod/github.com/graph-gophers/graphql-go@v1.11.1/internal/exec/exec.go:259 +0x84\n'
      printf 'panic({0x2d58968?, 0x2fe5f30?})\n\t/usr/local/go/src/runtime/panic.go:859 +0x125\n'
      printf 'example.com/dm/model.(*Api).CreateArea(0x0, {0x2fe5f30, 0x22648e06f710})\n\t/w/dm/model/api_areas.go:173 +0x58\n'
      printf 'example.com/dm/graphql.walk(0x22648dcc27b0)\n\t/w/dm/graphql/automation_write_walk_test.go:82 +0x490\n'
      printf 'created by testing.(*T).Run in goroutine 1\n\t/usr/local/go/src/testing/testing.go:2260 +0x4d4\n\n'
      printf 'context: context.Background.WithValue(tenant, acme)\n'
    done
    for i in $(seq 1 70); do printf '    automation_write_walk_test.go:%d: walked mutation %d\n' "$((90 + i))" "$i"; done
    printf -- '--- PASS: TestAutomationWriteWalk (3.20s)\nPASS\nok  \texample.com/dm/graphql\t50.017s\n'
    printf '=== RUN   TestAStatementOverItsTimeoutGivesNoAnswer\n'
    printf '    seam_integration_test.go:842: a statement over its timeout answered: got 1 row(s), want none\n'
    printf -- '--- FAIL: TestAStatementOverItsTimeoutGivesNoAnswer (1.47s)\nFAIL\nFAIL\texample.com/dm/internal/intentseam\t23.604s\nFAIL\n'
  )
  want='seam_integration_test.go:842: a statement over its timeout answered'
  # The control: the capped dump this script printed before reproduces the incident on the plant,
  # spending its 60 lines on recovered frames and never reaching the assertion. Without that, the
  # check below could pass on a plant too small to hide anything.
  old=$(printf '%s\n' "$planted" | grep -E '^--- FAIL|_test\.go:[0-9]+:|^panic|^\s+/.*\.go:[0-9]+' | sed -n '1,60p')
  if [[ "$old" == *"$want"* ]]; then echo "self-test FAILED: the planted transcript does not hide the assertion from the old capped dump"; exit 1; fi
  ev=$(printf '%s\n' "$planted" | failure_evidence)
  [[ "$ev" == *"--- FAIL: TestAStatementOverItsTimeoutGivesNoAnswer"* ]] || { echo "self-test FAILED: the evidence does not name the failing test"; exit 1; }
  [[ "$ev" == *"$want"* ]] || { echo "self-test FAILED: the evidence does not show the failing test's assertion line"; exit 1; }
  if [[ "$ev" == *"log/log.go:29"* || "$ev" == *"automation_write_walk_test.go:82"* ]]; then
    echo "self-test FAILED: the evidence still carries frames of a recovered panic"; exit 1
  fi
  [[ "$ev" == *"(40 stack(s) of resolver panics"* ]] || { echo "self-test FAILED: the evidence does not count the recovered stacks it left out"; exit 1; }
  # The counterweight: a test that panicked for real keeps its panic line and its own frames, so the
  # filter is not simply dropping every stack.
  ev=$(printf '=== RUN   TestBoom\n--- FAIL: TestBoom (0.00s)\npanic: boom [recovered]\n\tpanic: boom\n\ngoroutine 7 [running]:\ntesting.tRunner.func1.2({0x5a1e20, 0x6b9a10})\n\t/usr/local/go/src/testing/testing.go:1734 +0x21c\nexample.com/x.TestBoom(0xc000102340)\n\t/w/x/boom_test.go:12 +0x25\nFAIL\texample.com/x\t0.011s\n' | failure_evidence)
  [[ "$ev" == *"panic: boom"* && "$ev" == *"/w/x/boom_test.go:12 +0x25"* ]] || { echo "self-test FAILED: the evidence dropped the stack of a test that panicked for real: [$ev]"; exit 1; }
  # (a) A recovered resolver panic that CAUSES a failure: the stack belongs to a failing test, so
  # its resolver frame is kept (in its own capped section) while a passing test's identical stack
  # is still left out.
  stack() { # stack <resolver frame file:line>
    printf '2026/11/29 09:44:00 graphql: panic occurred: runtime error: invalid memory address or nil pointer dereference\n'
    printf 'goroutine 77 [running]:\ngithub.com/graph-gophers/graphql-go/log.(*DefaultLogger).LogPanic(0x0?, {0x1, 0x2}, {0x3, 0x4})\n'
    printf '\t/go/pkg/mod/github.com/graph-gophers/graphql-go@v1.11.1/log/log.go:29 +0x65\n'
    printf 'example.com/dm/model.(*Api).Resolve(0x0)\n\t%s +0x58\ncontext: context.Background\n' "$1"
  }
  caused=$(
    printf '=== RUN   TestPassing\n'; stack /w/passing/only_here.go:1
    printf -- '--- PASS: TestPassing (0.01s)\n=== RUN   TestCaused\n'; stack /w/dm/model/resolver_cause.go:173
    printf '    caused_test.go:9: expected response data, got null\n--- FAIL: TestCaused (0.02s)\nFAIL\nFAIL\texample.com/dm\t0.5s\n')
  ev=$(printf '%s\n' "$caused" | failure_evidence)
  [[ "$ev" == *"resolver_cause.go:173"* ]] || { echo "self-test FAILED: the recovered stack that caused a failure was discarded: [$ev]"; exit 1; }
  [[ "$ev" == *"expected response data, got null"* ]] || { echo "self-test FAILED: the assertion of a test with a recovered stack was lost"; exit 1; }
  [[ "$ev" != *"only_here.go:1"* ]] || { echo "self-test FAILED: a passing test's recovered stack is still shown"; exit 1; }
  # ...and the section is capped: thirty failing-test stacks cannot spend more than its lines.
  many=$( printf '=== RUN   TestMany\n'; for _ in $(seq 1 30); do stack /w/dm/model/resolver_many.go:5; done; printf '    many_test.go:3: boom\n--- FAIL: TestMany (0.1s)\nFAIL\n')
  n=$(printf '%s\n' "$many" | failure_evidence | grep -c 'resolver_many.go:5' || true)
  { [ "$n" -gt 0 ] && [ "$n" -le 15 ]; } || { echo "self-test FAILED: the failing-test stack section holds $n resolver frames (want 1..15, its cap)"; exit 1; }
  # (c) The dump carries no line a PASSING test printed. The plant is the incident's shape: the
  # main test fails on a coverage assertion, then its negative control PASSES and logs the excess
  # it exists to produce, which the unscoped dump printed straight under the main test's
  # `--- FAIL`, where it read as the failure.
  incident=$(
    printf '=== RUN   TestBounds\n    rig_test.go:611: setup took 64ms\n    rig_test.go:611: \n'
    printf '        \tError Trace:\t/w/em/model/rig_test.go:586\n        \tError:      \t"0" is not positive\n'
    printf -- '--- FAIL: TestBounds (4.76s)\n=== RUN   TestControl\n'
    printf '    rig_test.go:618: 407 admissions; worst interval: 228 in 0.785s, excess 38.5\n'
    printf -- '--- PASS: TestControl (4.70s)\n=== RUN   TestOuter\n=== RUN   TestOuter/inner\n'
    printf -- '    --- PASS: TestOuter/inner (0.00s)\n    outer_test.go:7: a passing parent after its subtest\n'
    printf -- '--- PASS: TestOuter (0.00s)\n=== RUN   TestParent\n=== RUN   TestParent/passes\n'
    printf '    parent_test.go:5: a passing subtest of a failing parent\n'
    printf -- '    --- PASS: TestParent/passes (0.00s)\n=== RUN   TestParent/fails\n'
    printf '    parent_test.go:9: the failing subtest\n    --- FAIL: TestParent/fails (0.00s)\n'
    printf -- '--- FAIL: TestParent (0.00s)\nFAIL\nFAIL\texample.com/em/model\t300.0s\nFAIL\n')
  old=$(printf '%s\n' "$incident" | grep -E '^--- FAIL|_test\.go:[0-9]+:|^panic|^\s+/.*\.go:[0-9]+')
  [[ "$old" == *"excess 38.5"* ]] || { echo "self-test FAILED: the plant does not reproduce the passing control's line in the unscoped dump"; exit 1; }
  ev=$(printf '%s\n' "$incident" | failure_evidence)
  [[ "$ev" == *"failed: example.com/em/model TestParent/fails"* &&
     "$ev" == *"failed: example.com/em/model TestParent"$'\n'* &&
     "$ev" == *"First test failure:"$'\n'*"--- FAIL:"* ]] || { echo "self-test FAILED: the evidence lost the failure roster or first block: [$ev]"; exit 1; }
  [[ "$ev" != *"excess 38.5"* ]] || { echo "self-test FAILED: the evidence still shows a passing test's log line: [$ev]"; exit 1; }
  [[ "$ev" != *"a passing subtest of a failing parent"* ]] || { echo "self-test FAILED: the evidence shows a passing subtest's line"; exit 1; }
  [[ "$ev" != *"a passing parent after its subtest"* ]] || { echo "self-test FAILED: the evidence shows a passing parent's line"; exit 1; }
  [[ "$ev" == *'"0" is not positive'* && "$ev" == *"the failing subtest"* ]] || { echo "self-test FAILED: the evidence lost a failing test's assertion: [$ev]"; exit 1; }
  # ...a test timeout, which names no test failing, keeps its panic and the hung test's frame...
  hung=$(printf '=== RUN   TestOk\n    ok_test.go:2: fine\n--- PASS: TestOk (0.00s)\n=== RUN   TestHang\n    hang_test.go:4: waiting\npanic: test timed out after 10m0s\n\trunning tests:\n\t\tTestHang (10m0s)\n\ngoroutine 9 [chan receive]:\nexample.com/x.TestHang(0xc000102340)\n\t/w/x/hang_test.go:5 +0x25\nFAIL\texample.com/x\t600.0s\n' | failure_evidence)
  [[ "$hung" == *"unfinished: example.com/x TestHang"* &&
     "$hung" == *"First panic or runtime fatal error:"$'\n'"panic: test timed out"* &&
     "$hung" != *"unfinished: example.com/x TestOk"* ]] || { echo "self-test FAILED: the evidence lost the unfinished test or first panic block: [$hung]"; exit 1; }
  unfinished=$(printf '=== RUN   TestParent\n=== RUN   TestParent/child\n    --- PASS: TestParent/child (0.00s)\n--- PASS: TestParent (0.00s)\nok\texample.com/green\t0.01s\n=== RUN   TestParent\n=== RUN   TestParent/child\n=== PAUSE TestParent/child\n' | failure_roster)
  [[ "$unfinished" == $'  unfinished: ? TestParent\n  unfinished: ? TestParent/child' ]] || { echo "self-test FAILED: the evidence lost paused tests in a truncated package: [$unfinished]"; exit 1; }
  [[ "$hung" == *"panic: test timed out"* && "$hung" == *"/w/x/hang_test.go:5 +0x25"* && "$hung" == *"hang_test.go:4: waiting"* ]] || { echo "self-test FAILED: the evidence dropped a test timeout's panic or its last log: [$hung]"; exit 1; }
  [[ "$hung" != *"ok_test.go:2: fine"* ]] || { echo "self-test FAILED: the timeout evidence shows a passing test's line"; exit 1; }
  # ...and so does a runtime crash, which is not a panic and names no test.
  crash=$(printf '=== RUN   TestRace\n    race_test.go:3: writing\nfatal error: concurrent map writes\n\ngoroutine 12 [running]:\nexample.com/x.TestRace.func1()\n\t/w/x/race_test.go:8 +0x45\nFAIL\texample.com/x\t0.2s\n' | failure_evidence)
  [[ "$crash" == *"unfinished: example.com/x TestRace"* &&
     "$crash" == *"First panic or runtime fatal error:"$'\n'"fatal error: concurrent map writes"* ]] || { echo "self-test FAILED: the evidence lost the runtime fatal header: [$crash]"; exit 1; }
  [[ "$crash" == *"race_test.go:3: writing"* && "$crash" == *"/w/x/race_test.go:8 +0x45"* ]] || { echo "self-test FAILED: the evidence dropped a runtime crash: [$crash]"; exit 1; }
  blocks=$(printf '%s\n' 'panic: logged by green package' $'ok\texample.com/green\t0.01s' \
    '--- FAIL: TestFailed (0.00s)' $'FAIL\texample.com/red\t0.01s' \
    'panic: first crash' 'panic: repanic' $'FAIL\texample.com/crash\t0.01s' | first_failure_block)
  [[ "$blocks" == $'  First test failure:\n--- FAIL: TestFailed (0.00s)\n  First panic or runtime fatal error:\npanic: first crash\npanic: repanic' ]] || {
    echo "self-test FAILED: first blocks were not scoped to failed packages: [$blocks]"; exit 1;
  }
  # ...and without -v headers nothing is dropped.
  plain=$(printf -- '--- FAIL: TestX (0.00s)\n    x_test.go:3: boom\nFAIL\n' | failing_only)
  [[ "$plain" == *"x_test.go:3: boom"* ]] || { echo "self-test FAILED: failing_only dropped non -v output: [$plain]"; exit 1; }
  # (b) The matcher is anchored to the logger's real line and the stack shape that follows: an
  # assertion that merely CONTAINS the text, and a timestamped logger line with no stack under it,
  # are kept, not stripped.
  asserted=$(printf '=== RUN   TestErr\n    error_test.go:12: unexpected error: graphql: panic occurred: nil pointer\n--- FAIL: TestErr (0.00s)\nFAIL\n')
  ev=$(printf '%s\n' "$asserted" | failure_evidence)
  [[ "$ev" == *"error_test.go:12: unexpected error: graphql: panic occurred: nil pointer"* ]] || { echo "self-test FAILED: an assertion line containing the logger text was stripped: [$ev]"; exit 1; }
  bare=$(printf '=== RUN   TestBare\n2026/11/29 09:44:00 graphql: panic occurred: no stack follows\n    bare_test.go:3: after\n--- FAIL: TestBare (0.00s)\nFAIL\n')
  out=$(printf '%s\n' "$bare" | strip_recovered_stacks)
  [[ "$out" == *"graphql: panic occurred: no stack follows"* && "$out" == *"bare_test.go:3: after"* ]] || { echo "self-test FAILED: a logger line with no stack under it was dropped: [$out]"; exit 1; }
  # The anchor on its own: an assertion that contains the text and is followed by a REAL panic's
  # goroutine header (shape alone would take it for a recovered stack) is still kept.
  hit=$(printf '=== RUN   TestBoth\n    both_test.go:4: got graphql: panic occurred: boom\ngoroutine 7 [running]:\nexample.com/x.TestBoth(0x1)\n\t/w/x/both_test.go:9 +0x25\n--- FAIL: TestBoth (0.00s)\nFAIL\n' | strip_recovered_stacks)
  [[ "$hit" == *"both_test.go:4: got graphql: panic occurred: boom"* && "$hit" == *"both_test.go:9"* ]] || { echo "self-test FAILED: an unanchored match stripped an assertion line and a real panic's stack: [$hit]"; exit 1; }
  # (c) A noisy FAILING test: 90 t.Log lines, then the assertion. Its tail survives, behind an
  # explicit marker, and a short failing test is shown whole with no marker.
  noisy=$( printf '=== RUN   TestNoisy\n'; for i in $(seq 1 90); do printf '    noisy_test.go:%d: log line %d\n' "$i" "$i"; done
    printf '    noisy_test.go:999: ASSERTION-SENTINEL want 1 got 2\n--- FAIL: TestNoisy (0.1s)\nFAIL\n')
  ev=$(printf '%s\n' "$noisy" | failure_evidence)
  [[ "$ev" == *"ASSERTION-SENTINEL want 1 got 2"* ]] || { echo "self-test FAILED: a noisy failing test lost its assertion"; exit 1; }
  [[ "$ev" == *"line(s) of TestNoisy left out"* ]] || { echo "self-test FAILED: the truncation of a noisy failing test is not marked"; exit 1; }
  ev=$(printf '%s\n' "$asserted" | failure_evidence)
  [[ "$ev" != *"left out between its first"* ]] || { echo "self-test FAILED: a short failing test was marked truncated"; exit 1; }
  # A sequential subtest that finishes hands the transcript back to its parent: a recovered panic
  # the PARENT then causes is logged before any `=== NAME` line for it, and its stack is kept.
  parentchild=$( printf '=== RUN   TestParent\n=== RUN   TestParent/child\n--- PASS: TestParent/child (0.00s)\n'; stack /w/dm/model/resolver_parent.go:173
    printf '    parent_test.go:9: expected response data, got null\n--- FAIL: TestParent (0.02s)\nFAIL\n')
  ev=$(printf '%s\n' "$parentchild" | failure_evidence)
  [[ "$ev" == *"resolver_parent.go:173"* ]] || { echo "self-test FAILED: the stack a parent caused after its subtest finished was discarded: [$ev]"; exit 1; }
  # A passing sibling subtest's stack is still not attributed to the failing parent's output.
  sibling=$( printf '=== RUN   TestP\n=== RUN   TestP/a\n'; stack /w/dm/model/only_in_a.go:1; printf -- '--- PASS: TestP/a (0.00s)\n'
    printf '=== RUN   TestOther\n--- FAIL: TestOther (0.00s)\n    other_test.go:2: boom\nFAIL\n')
  ev=$(printf '%s\n' "$sibling" | failure_evidence)
  [[ "$ev" != *"only_in_a.go:1"* ]] || { echo "self-test FAILED: a stack of a passing test under a passing parent is shown"; exit 1; }
  # t.Cleanup logging after a t.Fatal pushes the assertion off the block's tail, and earlier
  # passing output spends the filtered dump's lines: the head of the block keeps the assertion.
  cleanup=$( printf '=== RUN   TestPass\n'; for i in $(seq 1 70); do printf '    pass_test.go:%d: passing log %d\n' "$i" "$i"; done
    printf -- '--- PASS: TestPass (0.1s)\n=== RUN   TestFatal\n    fatal_test.go:5: FATAL-SENTINEL want 1 got 2\n'
    for i in $(seq 1 90); do printf '    cleanup_test.go:%d: cleanup log %d\n' "$i" "$i"; done
    printf -- '--- FAIL: TestFatal (0.1s)\nFAIL\n')
  ev=$(printf '%s\n' "$cleanup" | failure_evidence)
  [[ "$ev" == *"FATAL-SENTINEL want 1 got 2"* ]] || { echo "self-test FAILED: cleanup logging after the assertion erased it"; exit 1; }
  [[ "$ev" == *"line(s) of TestFatal left out between its first"* ]] || { echo "self-test FAILED: the middle omission of a failing block is not marked"; exit 1; }
  [[ "$ev" == *"cleanup_test.go:90: cleanup log 90"* ]] || { echo "self-test FAILED: the tail of a failing block was dropped"; exit 1; }
  [[ "$ev" == *"left out between the first 20 and the last 40"* ]] || { echo "self-test FAILED: the filtered dump does not mark its omission"; exit 1; }
  # failing_test_output directly: what a failing PARENT printed after its subtest passed
  # appears under the parent even when no filtered-dump pattern (`_test.go:N:`, panic, frame)
  # would catch it, so removing the parent restoration there is not hidden by failure_evidence.
  parentmsg=$( printf '=== RUN   TestPar\n=== RUN   TestPar/kid\n--- PASS: TestPar/kid (0.00s)\n'
    printf 'PARENT-ONLY-SENTINEL plain message after the subtest\n--- FAIL: TestPar (0.01s)\nFAIL\n')
  out=$(printf '%s\n' "$parentmsg" | failing_test_output)
  [[ "$out" == *"> TestPar"$'\n'*"PARENT-ONLY-SENTINEL plain message after the subtest"* ]] || { echo "self-test FAILED: a parent's own message after a passing subtest is missing under the parent in failing_test_output: [$out]"; exit 1; }
  # head_tail directly: distinct head and tail sentinels, the omitted middle and exact counts.
  out=$(seq 1 30 | sed -e '1s/.*/HEAD-SENTINEL/' -e '30s/.*/TAIL-SENTINEL/' -e '15s/.*/MIDDLE-SENTINEL/' | head_tail 3 4)
  [[ "$out" == *HEAD-SENTINEL* && "$out" == *TAIL-SENTINEL* ]] || { echo "self-test FAILED: head_tail lost its head or tail sentinel: [$out]"; exit 1; }
  [[ "$out" != *MIDDLE-SENTINEL* ]] || { echo "self-test FAILED: head_tail kept the omitted middle: [$out]"; exit 1; }
  [[ "$out" == *"(23 line(s) left out between the first 3 and the last 4)"* ]] || { echo "self-test FAILED: head_tail omission count is not exact (30-3-4=23): [$out]"; exit 1; }
  [ "$(printf '%s\n' "$out" | wc -l)" -eq 8 ] || { echo "self-test FAILED: head_tail kept the wrong number of lines: [$out]"; exit 1; }
  out=$(seq 1 7 | head_tail 3 4)
  [[ "$out" != *"left out"* && "$(printf '%s\n' "$out" | wc -l)" -eq 7 ]] || { echo "self-test FAILED: head_tail marked or cut an exactly-fitting input: [$out]"; exit 1; }
  # failing_test_output's block truncation: its own head and tail, the omitted middle, exact count.
  blk=$( printf '=== RUN   TestBig\n    big: HEAD-SENTINEL\n'; for i in $(seq 1 20); do printf '    big: mid %d\n' "$i"; done
    printf '    big: MIDDLE-SENTINEL\n'; for i in $(seq 1 20); do printf '    big: mid2 %d\n' "$i"; done
    printf '    big: TAIL-SENTINEL\n--- FAIL: TestBig (0.00s)\nFAIL\n')
  out=$(printf '%s\n' "$blk" | BLOCK_HEAD=3 BLOCK_CAP=4 failing_test_output)
  [[ "$out" == *"big: HEAD-SENTINEL"* && "$out" == *"big: TAIL-SENTINEL"* ]] || { echo "self-test FAILED: failing_test_output lost its head or tail sentinel: [$out]"; exit 1; }
  [[ "$out" != *"big: MIDDLE-SENTINEL"* ]] || { echo "self-test FAILED: failing_test_output kept the omitted middle: [$out]"; exit 1; }
  [[ "$out" == *"(36 line(s) of TestBig left out between its first 3 and its last 4)"* ]] || { echo "self-test FAILED: failing_test_output omission count is not exact (43-3-4=36): [$out]"; exit 1; }
  # The -run filter: anchored alternation, de-duplicated, and an empty list is refused.
  [ "$(printf 'TestB
TestA
TestB
' | run_regexp)" = '^(TestA|TestB)$' ] || { echo "self-test FAILED: run_regexp built [$(printf 'TestB
TestA
' | run_regexp)]"; exit 1; }
  if printf '
' | run_regexp >/dev/null 2>&1; then echo "self-test FAILED: run_regexp accepted an empty test list"; exit 1; fi
  # env_gated_files: an untagged file reading DC_IT_PG* is kept, a tagged one is not double-listed, a plain one is not.
  eg=$(mktemp -d)
  ( cd "$eg" && printf '// x

package a
// DC_IT_PGHOST
' > env_test.go && printf '//go:build integration

package a
// DC_IT_PGHOST
' > tagged_test.go && printf 'package a
' > plain_test.go &&
    [ "$(env_gated_files)" = './env_test.go' ] ) || { rm -rf "$eg"; echo "self-test FAILED: env_gated_files selected the wrong files"; exit 1; }
  rm -rf "$eg"
  echo "self-test passed: no-tests-ran, per-test, plan and package-selection checks and the failure evidence reject bad inputs and accept real coverage"
  exit 0
fi

root=$(git rev-parse --show-toplevel) || exit 1
cd "$root" || exit 1
shard=${DC_IT_SHARD:-}
if [ -n "$shard" ]; then
  if [[ "${requested[*]}" != "$DM_MODULE" || " ${DM_SHARDS[*]} " != *" $shard "* ||
        "${DC_IT_RUN_ALL:-}" == 1 ]]; then
    echo "invalid device-management shard or module selection: $shard" >&2
    exit 1
  fi
elif [[ "${DC_IT_PLAN+x}" == x && "${requested[*]}" == "$DM_MODULE" ]]; then
  echo "CI requires a device-management shard" >&2
  exit 1
fi
# Only CI provides a plan. Validate assignments before invoking the downloader, whose
# zero-argument default is the current directory. Local runs still audit the workspace.
audit=true
modules=()
if [ "${DC_IT_PLAN+x}" = x ]; then
  [ "$SELECTED" = 1 ] || { echo "CI requires --modules" >&2; exit 1; }
  planned=$(jq -er '[.[].modules | split(" ")[]] | join("\n")' <<<"$DC_IT_PLAN") || exit 1
  planned=${planned//$'\r'/}
  mapfile -t modules <<<"$planned"
  audit=${DC_IT_AUDIT:-}
  case "$audit" in
    true|false) ;;
    *) echo "CI requires DC_IT_AUDIT=true or false" >&2; exit 1 ;;
  esac
fi

if [ "$audit" = true ]; then
  # Discover already checks this reader against go list -m. Use the same paths as prefetch.
  workspace=$(hack/list-workspace-modules.sh) || exit 1
  modules=()
  while IFS= read -r m; do
    tagged=$(cd "$m" && tagged_files) || exit 1
    if [ -n "$tagged" ]; then modules+=("${m#./}"); fi
  done <<<"$workspace"
  if [ "$MODE" = matrix ]; then
    build_plan "${modules[@]}"
    exit $?
  fi
  [ ${#modules[@]} -gt 0 ] || { echo "no discovered integration modules" >&2; exit 1; }
  discovered=$(printf '%s\n' "${modules[@]}")
  if [ "${DC_IT_PLAN+x}" = x ]; then
    check_plan_covers "$planned" "$discovered" >&2 || exit 1
    hack/go-mod-download.sh --workspace || exit 1
  else
    planned=$discovered
  fi
  # Compare file identities, too: the tag may remove one test file while adding another.
  loaded=()
  while IFS= read -r m; do
    gated=$(cd "$m" && gated_files) || exit 1
    if [ -n "$gated" ]; then loaded+=("${m#./}"); fi
  done <<<"$workspace"
  check_plan_covers "$planned" "$(printf '%s\n' "${loaded[@]}")" >&2 || exit 1
fi
if [ "$SELECTED" = 1 ]; then
  for m in "${requested[@]}"; do
    found=0
    for discovered in "${modules[@]}"; do [ "$m" != "$discovered" ] || found=1; done
    [ "$found" = 1 ] || { echo "requested module is not integration-discovered: $m" >&2; exit 1; }
  done
  modules=("${requested[@]}")
fi

if [ "$audit" = false ]; then
  hack/go-mod-download.sh "${modules[@]}" || exit 1
fi

NAME=dc-integration-tests
pg_container=${DC_IT_PG_CONTAINER:-}
# The SAME digest-pinned image hack/migration-diff.sh uses. Pinned rather than tracking
# `latest-pg16` because a moving tag can change what this gate means without a commit, and
# identical to migration-diff's so the two gates never disagree about which server they mean.
IMAGE=${DC_IT_IMAGE:-timescale/timescaledb:latest-pg16@sha256:61f891691050da6032023c01ea885730eeeba06b7c17b403e7d0b9c49c37dfe9}

if [ "$CONTAINER" = "1" ]; then
  pg_container=$NAME
  docker rm -fv "$NAME" >/dev/null 2>&1
  # The password is "postgres" everywhere. hack/migration-diff.sh starts its server with it and
  # core/rdb's and migrationdiff's suites hardcode it; event-management's alone DEFAULTS to
  # "devicechain" but honours DC_IT_PGPASSWORD, which is why that is exported below rather than
  # left to each suite's default.
  # Pulled explicitly, retried, and mirrored: this reaches a third-party registry on every pull
  # request, and a Docker Hub outage would otherwise red-line a run that has nothing to do with
  # it. hack/docker-pull.sh falls back to a mirror BY DIGEST (so the bytes are the pinned ones)
  # and prints the reference to run, which is a local tag when a mirror served it. An override
  # without a digest has no mirror and keeps the plain retried pull.
  if [[ "$IMAGE" == *@sha256:* ]]; then
    IMAGE="$("$(dirname "${BASH_SOURCE[0]}")/docker-pull.sh" "$IMAGE")" || exit 1
  else
    pulled=0
    for attempt in 1 2 3; do
      if docker pull --quiet "$IMAGE" >/dev/null 2>&1; then pulled=1; break; fi
      echo "docker pull attempt $attempt failed; retrying"
      sleep $((attempt * 10))
    done
    [ "$pulled" = "1" ] || { echo "could not pull $IMAGE after 3 attempts"; exit 1; }
  fi
  trap 'docker rm -fv "$NAME" >/dev/null 2>&1' EXIT
  # TCP avoids the entrypoint's socket-only temporary init server. Require a real query too.
  start_and_wait() {
    docker run -d --name "$NAME" -e POSTGRES_PASSWORD=postgres -P "$IMAGE" >/dev/null || return 1
    DC_IT_PGPORT=$(docker port "$NAME" 5432/tcp | sed -n '1s/.*://p')
    for _ in $(seq 1 90); do
      if docker exec "$NAME" pg_isready -h 127.0.0.1 -U postgres >/dev/null 2>&1 &&
         [ "$(docker exec "$NAME" psql -h 127.0.0.1 -U postgres -tAc 'select 1' 2>/dev/null)" = 1 ]; then
        return 0
      fi
      sleep 2
    done
    return 1
  }
  ready=0
  for attempt in 1 2; do
    echo "starting postgres (attempt $attempt of 2)"
    if start_and_wait; then ready=1; break; fi
    # 🔴 ON FAILURE, KEEP THE EVIDENCE before replacing the failed container.
    docker ps -a --filter "name=$NAME"
    docker inspect -f '{{.State.Status}} exit={{.State.ExitCode}} oom={{.State.OOMKilled}}' "$NAME"
    docker logs "$NAME" 2>&1 | tail -80
    docker rm -fv "$NAME" >/dev/null 2>&1
  done
  [ "$ready" = 1 ] || { echo "postgres never became ready"; exit 1; }
fi

# Both CI matrices verify the server after startup and before running any tests.
if [ -n "${DC_IT_EXPECT_PG_MAJOR:-}" ]; then
  if [ -z "$pg_container" ] ||
     ! server_version="$(docker exec "$pg_container" psql -h 127.0.0.1 -U postgres -d postgres -X -tAc 'SHOW server_version_num')"; then
    echo "::error::could not query the PostgreSQL $DC_IT_EXPECT_PG_MAJOR integration server version" >&2
    exit 1
  fi
  server_version=${server_version%$'\r'}
  if [[ ! "$server_version" =~ ^[0-9]{5,}$ || "${server_version:0:-4}" != "$DC_IT_EXPECT_PG_MAJOR" ]]; then
    echo "::error::expected PostgreSQL $DC_IT_EXPECT_PG_MAJOR, got server_version_num=$server_version" >&2
    exit 1
  fi
  echo "Verified integration server PostgreSQL $DC_IT_EXPECT_PG_MAJOR (server_version_num=$server_version)"
fi

export DC_IT_PGPORT="${DC_IT_PGPORT:-5432}"
export DC_IT_PGHOST="${DC_IT_PGHOST:-127.0.0.1}"
export DC_IT_PGUSER="${DC_IT_PGUSER:-postgres}"
export DC_IT_PGPASSWORD="${DC_IT_PGPASSWORD:-postgres}"
echo "postgres on ${DC_IT_PGHOST}:${DC_IT_PGPORT}"
echo "  integration runner setup=${SECONDS}s"

rc=0
total_ran=0
for m in "${modules[@]}"; do
  module_start=$SECONDS
  name=$m
  m="$root/$m"
  echo "=== $name ==="
  # Failed selection cannot prove the filtered inventory complete.
  if ! sel=$(cd "$m" && tag_changed_here) || [ -z "$sel" ]; then
    echo "  FAILED: $name has no usable integration package inventory"
    rc=1
    continue
  fi
  if ! tagged=$(cd "$m" && tagged_files) || [ -z "$tagged" ] ||
     ! gated=$(cd "$m" && gated_files) || [ -z "$gated" ] ||
     ! env_files=$(cd "$m" && env_gated_files); then
    echo "  FAILED: $name has no usable integration file inventory"
    rc=1
    continue
  fi
  missed=$(comm -23 <(sort -u <<<"$gated") <(sort -u <<<"$tagged")) || exit 1
  if [ -n "$missed" ]; then
    printf '  FAILED: unrecognised integration constraints in %s:\n%s\n' "$name" "$missed"
    rc=1
    continue
  fi
  mapfile -t files <<<"$tagged"
  sel_files=("${files[@]}")
  if [ -n "$env_files" ]; then mapfile -t -O "${#sel_files[@]}" sel_files <<<"$env_files"; fi
  if ! expected=$(cd "$m" && required_pairs "$name" "${sel_files[@]}" | sort -u) || [ -z "$expected" ]; then
    echo "  FAILED: $name has no expected integration tests"
    rc=1
    continue
  fi
  # Include the explicitly required packages even if the tag no longer
  # changes them. The compiler must find each selected pair under the tag.
  sel=$(printf '%s\n%s\n' "$sel" "$expected" | cut -d' ' -f1 | sort -u) || exit 1
  mapfile -t pkgs <<<"$sel"
  echo "  packages: ${pkgs[*]}"
  assigned=$expected
  if [ -n "$shard" ]; then
    assigned=$(cd "$m" && "${PYTHON:-python3}" "$root/hack/ci-test-inventory.py" dm-shard "$shard" "${pkgs[@]}" <<<"$expected") || exit 1
    assigned=${assigned//$'\r'/}
    [ -n "$assigned" ] || { echo "empty integration shard: $shard" >&2; exit 1; }
    shard_packages=$(cut -d' ' -f1 <<<"$assigned" | sort -u) || exit 1
    mapfile -t pkgs <<<"$shard_packages"
    printf '  shard %s: %s\n' "$shard" "${pkgs[*]}"
  elif ! (cd "$m" && "${PYTHON:-python3}" "$root/hack/ci-test-inventory.py" integration "${pkgs[@]}" <<<"$expected"); then
    echo "  FAILED: $name integration inventory disagrees with the test binaries"
    rc=1
    continue
  fi
  runre=""
  if [ "${DC_IT_RUN_ALL:-}" != 1 ]; then
    runre=$(cut -d' ' -f2 <<<"$assigned" | run_regexp) || exit 1
  fi
  # -timeout: go test's default of 10 minutes is per PACKAGE, and event-management's model
  # package builds tables of hundreds of chunks to test the chunk ceiling of its startup
  # migrations, which takes several minutes on its own. A package that hits the default dies
  # with a panic naming whichever test happened to be running, which reads as that test's fault.
  test_start=$SECONDS
  if [ -n "$runre" ]; then
    out=$(cd "$m" && go test -tags integration -count=1 -p 2 -timeout 30m -v -run "$runre" "${pkgs[@]}" 2>&1)
  else
    out=$(cd "$m" && go test -tags integration -count=1 -p 2 -timeout 30m -v "${pkgs[@]}" 2>&1)
  fi
  status=$?
  ran=$(printf '%s\n' "$out" | ran_count)
  total_ran=$((total_ran + ran))
  echo "  inventory=$((test_start - module_start))s go_test=$((SECONDS - test_start))s"
  # Summaries always; PASS lines are not summaries — core alone emits 1131 of them and they
  # bury everything worth reading.
  printf '%s\n' "$out" | grep -E '^(ok|FAIL|panic)' | sed -n '1,40p'
  # Keep the top-level model timings needed to rebalance device-management on either major.
  if [ -n "$shard" ]; then
    printf '%s\n' "$out" | by_package | awk -F '\t' '
      $1 == "github.com/devicechain-io/dc-device-management/model" &&
      $2 ~ /^--- PASS: Test[[:alnum:]_]+ \([0-9]+\.[0-9]+s\)$/ { print $2 }'
  else
    printf '%s\n' "$out" | by_package | awk -F '\t' '
      $2 ~ /^--- PASS: Test[[:alnum:]_]+ \([0-9]+\.[0-9]+s\)$/ {
        split($2, fields, " "); print substr(fields[4], 2) + 0, $1, fields[3]
      }' | sort -nr | sed -n '1,5{s/^/  test seconds: /;p;}'
  fi
  echo "  rc=$status tests_run=$ran"
  # 🔴 ON FAILURE, PRINT THE EVIDENCE. The first version showed a filtered head -40 and nothing
  # else, so a module with 643 tests failed with its `--- FAIL` past the cut and a lone
  # `panic(...)` header for a stack that had been discarded. A gate whose red result does not
  # say WHY sends its reader to reproduce the run by hand, which is most of what it was for.
  if [ $status -ne 0 ]; then
    echo "  ---- failures in $name ----"
    # 🔴 THE TEST ROSTER AND FIRST CRASH COME BEFORE THE FILTERED OUTPUT. The evidence is
    # capped, and a PASSING package that logs a recovered panic (graphql-go prints the stack of
    # every resolver panic it catches, ~20 frame lines each) once spent the whole cap before the
    # failing package's output began: a red job that named its test and then showed 60 lines of
    # another package's stacks instead of the assertion (#1803 lost a message the same way). So
    # those stacks are stripped, and each part has its own cap; see failure_evidence.
    printf '%s
' "$out" | failure_evidence
  fi
  # 🔴 THE GUARD. A module whose tests all failed to MATCH, or whose build tag was mistyped,
  # exits 0 with "no tests to run" — indistinguishable from a pass in every summary. A module
  # in this list has an integration test by construction, so running none of them is a failure
  # of this script, not a quiet success.
  if [ "$ran" -eq 0 ]; then
    echo "  FAILED: $name ran NO tests despite carrying an integration-tagged file"
    rc=1
  fi
  [ $status -eq 0 ] || { echo "  FAILED: $name"; rc=1; }
  if [ -n "$shard" ]; then
    if ! check_shard_run "$assigned" <<<"$out"; then
      echo "  FAILED: $name $shard ran a different test inventory" >&2
      rc=1
    fi
    # Preserve the previous required passes and skip rules within this shard.
    expected=$(LC_ALL=C comm -12 <(LC_ALL=C sort <<<"$expected") <(LC_ALL=C sort <<<"$assigned")) || exit 1
  fi
  names=()
  if [ -n "$expected" ]; then mapfile -t names <<<"$expected"; fi
  skip_ok=$(cd "$m" && allowed_skips_here "${files[@]}") || exit 1
  gone=$(SKIP_OK="$skip_ok" never_started "${names[@]}" <<<"$out") || exit 1
  echo "  integration tests expected=${#names[@]}"
  if [ -n "$gone" ]; then
    printf '  FAILED: %s integration tests without pass evidence:\n%s\n' "$name" "$gone"
    rc=1
  fi
  benches=$(cd "$m" && grep -hoE '^func Benchmark[A-Za-z0-9_]*' "${files[@]}" 2>/dev/null | sed 's/^func //' | sort -u | tr '\n' ' ')
  if [ -n "${benches// /}" ]; then echo "  note: tagged benchmarks, measurement rigs this script does not run: $benches"; fi
done
if [ "$rc" = 0 ] && [ -n "${DC_IT_RECEIPT:-}" ]; then
  [ "$total_ran" -gt 0 ] || { echo "no integration tests ran" >&2; exit 1; }
  jq -cn --arg job "$GITHUB_JOB" --arg name "$DC_IT_LEG" --arg modules "${modules[*]}" \
    --arg shard "$shard" --argjson tests "$total_ran" \
    '{ $job, $name, $modules, $shard, $tests }' > "$DC_IT_RECEIPT" || exit 1
fi
echo "INTEGRATION_OVERALL_RC=$rc"
exit "$rc"
