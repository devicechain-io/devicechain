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

# claims_fixture_added <with-tags> <without-tags>: tests declared in the files the first tag set
# adds, as `<package dir> <TestName>`. The go command picks the files, not a reading of build lines.
claims_fixture_added() {
  local format with without file added
  # shellcheck disable=SC2016 # a Go template, not shell
  format='{{$d := .Dir}}{{range .TestGoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}{{range .XTestGoFiles}}{{$d}}/{{.}}{{"\n"}}{{end}}'
  with="$(go list -tags "$1" -f "$format" ./...)" || return 1
  without="$(go list -tags "$2" -f "$format" ./...)" || return 1
  added="$(LC_ALL=C comm -23 <(tr -d '\r' <<<"$with" | tr '\134' / | LC_ALL=C sort -u) \
    <(tr -d '\r' <<<"$without" | tr '\134' / | LC_ALL=C sort -u))"
  while IFS= read -r file; do
    [ -n "$file" ] || continue
    awk -v pkg="$(basename "$(dirname "$file")")" '
      /^func Test[A-Za-z0-9_]*\([A-Za-z0-9_]+ \*testing\.T\)/ { sub(/^func /, ""); sub(/\(.*/, ""); print pkg, $0 }' "$file" || return 1
  done <<<"$added"
}

# claims_fixture_inventory <module>: the manifest is exactly what the tag adds to ./model, unit
# tests and PostgreSQL ones apart. Any other package fails too: no run selects it.
claims_fixture_inventory() {
  local module="$1" unit all want got
  unit="$(cd "$ROOT/$module" && claims_fixture_added claimsfixture "")" || return 1
  all="$(cd "$ROOT/$module" && claims_fixture_added integration,claimsfixture integration)" || return 1
  want="$({ claims_fixture_names "$module" unit | sed 's/^/unit model /' &&
    claims_fixture_names "$module" postgres | sed 's/^/postgres model /'; } | LC_ALL=C sort)" || return 1
  got="$({ sed '/^$/d; s/^/unit /' <<<"$unit"
    LC_ALL=C comm -13 <(LC_ALL=C sort <<<"$unit") <(LC_ALL=C sort <<<"$all") | sed '/^$/d; s/^/postgres /'; } | LC_ALL=C sort)"
  if [ "$want" != "$got" ]; then
    echo "::error::$module: hack/claims-fixture-tests.txt does not match the tests the claimsfixture tag adds (< listed, > compiled):" >&2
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
