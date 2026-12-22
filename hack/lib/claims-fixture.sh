# shellcheck shell=bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The tests that compile only under the `claimsfixture` build tag, and the checks on a run of them.
# Sourced by hack/go-race.sh (the unit tests, under the race detector) and hack/migration-diff.sh
# (every one of them, on each PostgreSQL major). Neither the `go` job nor hack/integration-tests.sh
# compiles the tag, so a test that falls out of both runs runs nowhere.
#
# hack/claims-fixture-tests.txt is the list both runs require by exact name. It is compared with
# what the tag really adds, so a new, renamed or deleted test fails here until the list is right.
# The caller sets ROOT.

claims_fixture_manifest() { printf '%s\n' "${CLAIMS_FIXTURE_MANIFEST:-$ROOT/hack/claims-fixture-tests.txt}"; }

# claims_fixture_modules: the modules the manifest names, one per line. Never an empty answer.
claims_fixture_modules() {
  local modules
  modules="$(awk '!/^#/ && NF {print $1}' "$(claims_fixture_manifest)" | tr -d '\r' | LC_ALL=C sort -u)" || return 1
  [ -n "$modules" ] || { echo "::error::$(claims_fixture_manifest) lists no tests" >&2; return 1; }
  printf '%s\n' "$modules"
}

# claims_fixture_names <module> <unit|postgres>: the listed test names, one per line. An empty,
# malformed or repeated list is refused: an empty one would select and require nothing.
claims_fixture_names() {
  local names
  names="$(tr -d '\r' < "$(claims_fixture_manifest)" | awk -v m="$1" -v k="$2" '
    /^#/ || !NF { next }
    NF != 3 || ($2 != "unit" && $2 != "postgres") || $3 !~ /^Test[A-Za-z0-9_]+$/ || seen[$1, $3]++ {
      print "::error::claims fixture test list: bad or repeated line: " $0 > "/dev/stderr"; exit 1
    }
    $1 == m && $2 == k { print $3 }')" || return 1
  [ -n "$names" ] || { echo "::error::no $2 claims fixture tests are listed for $1; refusing an empty run" >&2; return 1; }
  printf '%s\n' "$names"
}

# claims_fixture_list <tags> <import path>...: what `go test -list` prints, as `<package dir> <name>`.
claims_fixture_list() {
  local tags="$1" out
  shift
  [ "$#" -gt 0 ] || return 0
  out="$(go test -vet=off -tags "$tags" -list . "$@")" || { printf '%s\n' "$out" >&2; return 1; }
  tr -d '\r' <<<"$out" | awk '
    /^(Test|Benchmark|Example|Fuzz)[^[:space:]]*$/ { names[++n] = $0; next }
    $1 == "ok" { pkg = $2; sub(/.*\//, "", pkg); for (i = 1; i <= n; i++) print pkg, names[i]; n = 0 }
    END { if (n) { print "::error::go test -list named tests of no package" > "/dev/stderr"; exit 1 } }'
}

# claims_fixture_added <with-tags> <without-tags>: the tests the first tag set adds. Go's own list
# decides, not a reading of declarations. Only packages whose test files differ are asked, because
# each one is linked to ask it.
claims_fixture_added() {
  local format with without packages=() plain=() with_names without_names
  format='{{.ImportPath}} {{.TestGoFiles}} {{.XTestGoFiles}}'
  with="$(go list -tags "$1" -f "$format" ./... | tr -d '\r' | LC_ALL=C sort)" || return 1
  without="$(go list -tags "$2" -f "$format" ./... | tr -d '\r' | LC_ALL=C sort)" || return 1
  mapfile -t packages < <(LC_ALL=C comm -23 <(echo "$with") <(echo "$without") | awk 'NF {print $1}')
  # A package made only of tagged files does not exist without the tag.
  mapfile -t plain < <(awk 'NR == FNR { had[$1] = 1; next } NF && ($1 in had) {print $1}' <(echo "$without") <(printf '%s\n' "${packages[@]}"))
  with_names="$(claims_fixture_list "$1" "${packages[@]}" | LC_ALL=C sort)" || return 1
  without_names="$(claims_fixture_list "$2" "${plain[@]}" | LC_ALL=C sort)" || return 1
  LC_ALL=C comm -23 <(echo "$with_names") <(echo "$without_names") | sed '/^$/d'
}

# claims_fixture_inventory <module> <unit|all>: the manifest is exactly what the tag adds to
# ./model. `unit` looks at a build without `integration`, `all` at one with it, so together they
# also tell unit tests from PostgreSQL ones. A test in any other package fails too: no run selects it.
claims_fixture_inventory() {
  local module="$1" kind="$2" want got
  want="$(claims_fixture_names "$module" unit)" || return 1
  if [ "$kind" = unit ]; then
    got="$(cd "$ROOT/$module" && claims_fixture_added claimsfixture "")" || return 1
  else
    want+=$'\n'"$(claims_fixture_names "$module" postgres)" || return 1
    got="$(cd "$ROOT/$module" && claims_fixture_added integration,claimsfixture integration)" || return 1
  fi
  want="$(sed 's/^/model /' <<<"$want" | LC_ALL=C sort)"
  if [ "$want" != "$got" ]; then
    echo "::error::$module: hack/claims-fixture-tests.txt does not match the $kind tests the claimsfixture tag adds (< listed, > compiled):" >&2
    diff <(echo "$want") <(echo "$got") >&2 || true
    return 1
  fi
}

# require_named_passes <label> <go test -v output> <TestName>...: every name passed at the top
# level, and nothing under it was skipped. A skipped subtest leaves its parent passing.
require_named_passes() {
  local label="$1" output="$2" name skipped
  shift 2
  [ "$#" -gt 0 ] || { echo "no $label tests are required; refusing an empty list" >&2; return 1; }
  for name in "$@"; do
    if ! grep -q -- "^--- PASS: $name (" <<<"$output"; then
      echo "missing $label pass for $name" >&2
      return 1
    fi
  done
  skipped="$(grep -E '^[[:space:]]*--- SKIP: ' <<<"$output" || true)"
  if [ -n "$skipped" ]; then
    echo "$label run skipped tests it must run:" >&2
    echo "$skipped" >&2
    return 1
  fi
}
