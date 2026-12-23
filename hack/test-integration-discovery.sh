#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Exercise the real runner on a tiny workspace without Go, Docker or a database.
set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp"/{hack,a,b,c,.github/workflows}
cp hack/{list-workspace-modules,check-ci-gate-complete}.sh hack/{ci-test-inventory,ci-postgres-scope}.py "$tmp/hack/"
printf 'use ./a\nuse ./b\nuse ./c\n' > "$tmp/go.work"
for m in a b; do
  echo "module $m" > "$tmp/$m/go.mod"
  printf '//go:build integration\n\npackage %s\nfunc TestOne(t *testing.T) {}\n' "$m" > "$tmp/$m/it_test.go"
done

cat > "$tmp/hack/go-mod-download.sh" <<'EOF'
#!/usr/bin/env bash
echo "download $*" >> "$fixture/log"
EOF
chmod +x "$tmp/hack/go-mod-download.sh"
export fixture="$tmp"
# The inventory helper runs `go test -json -list` as a child process, which sees
# a program on PATH, not the shell function below.
mkdir -p "$tmp/bin"
cat > "$tmp/bin/go" <<'EOF'
#!/usr/bin/env bash
[ "$1 $2 $3 $4" = 'test -count=1 -json -list' ] || { echo "unexpected go $*" >&2; exit 1; }
for p in "${@:8}"; do
  printf '{"Action":"output","Package":"%s","Output":"TestOne\\n"}\n{"Action":"pass","Package":"%s"}\n' "$p" "$p"
done
EOF
chmod +x "$tmp/bin/go"
export PATH="$tmp/bin:$PATH"
git() { echo "$fixture"; }
go() {
  local m=${PWD##*/}
  echo "$m $*" >> "$fixture/log"
  case "$*" in
    "list "*'./... unsafe')
      echo "$m"
      if [[ "$*" == *'-tags integration'* && " $FAKE_MODULES " == *" $m "* ]]; then
        echo "$m $m it_test.go"
      fi
      if [[ "$m" = c && "$FAULT" = truncated ]]; then return 0; fi
      echo unsafe
      if [ "$m" = c ]; then
        case "$FAULT" in
          exit) return 17 ;;
          stderr) echo "loader warning" >&2 ;;
        esac
      fi ;;
    'list -deps -test -tags '*) echo "$m.test|[it_test.go]" ;;
    'list -deps '*) echo "$m|[]" ;;
    'list -test '*) echo "$m.test|" ;;
    'list ./...') echo "$m" ;;
    'test '*)
      if [ "$FAULT" = empty ]; then printf 'testing: warning: no tests to run\nok  %s\n' "$m"
      else printf '=== RUN   TestOne\n--- PASS: TestOne (0.00s)\nok  %s\n' "$m"; fi ;;
    *) echo "unexpected go $*" >&2; return 1 ;;
  esac
}
export -f git go
export DC_IT_PLAN='[{"modules":"a"},{"modules":"b"}]' DC_IT_RUN_ALL=1
run() {
  : > "$tmp/log"
  DC_IT_AUDIT="$1" FAKE_MODULES="$2" FAULT="$3" bash hack/integration-tests.sh --no-container --modules "$4" > "$tmp/out" 2>&1
}
fail() { cat "$tmp/out" "$tmp/log" >&2; echo "FAILED: $*" >&2; exit 1; }
reject() {
  if run "$1" "$2" "$3" "$4"; then fail "accepted $5"; fi
  grep -Fq -- "$5" "$tmp/out" || fail "missing diagnostic: $5"
  echo "rejected $5"
}

run true 'a b' ok a || fail "valid audit"
grep -qx 'download --workspace' "$tmp/log" || fail "no workspace prefetch"
reject true 'a c' ok a 'discovered but unplanned: c'
grep -Fq 'planned but undiscovered: b' "$tmp/out" || fail "swap did not name b"
reject true 'a b' exit a 'go list failed'
reject true 'a b' stderr a 'loader warning'
reject true 'a b' truncated a 'truncated go list'
reject true a ok a 'planned but undiscovered: b'
reject true 'a b c' ok a 'discovered but unplanned: c'
reject false 'a b' ok '  ' '--modules must not be empty'
run false 'a b' exit 'a b' || fail "assigned leg"
[ "$(grep '^download ' "$tmp/log")" = 'download a b' ] || fail "wrong prefetch"
if grep -q '^c ' "$tmp/log"; then fail "unassigned probe"; fi

# The required check must reject a missing matrix child even if the aggregate job
# reported success. Use the runner's actual receipts and the workflow's actual verifier.
workflow=.github/workflows/ci.yml
verdict=$(python3 -I - "$workflow" <<'PY'
import sys, yaml
with open(sys.argv[1], encoding="utf-8") as f:
    steps = yaml.safe_load(f)["jobs"]["ci-complete"]["steps"]
step, = [s for s in steps if s.get("name") == "Verify integration coverage"]
print(step["run"])
PY
)
export RUNNER_TEMP="$tmp" GITHUB_JOB=integration INTEGRATION_PG17_PLAN='[]'
# Windows MSYS paths do not reach native Python correctly through environment variables.
if command -v cygpath >/dev/null; then RUNNER_TEMP=$(cygpath -am "$tmp"); fi
export INTEGRATION_PLAN='[{"name":"a","modules":"a"},{"name":"b","modules":"b"}]'
# download-artifact names one directory per artifact: integration-receipt-<run>-<job>-<index>-<attempt>.
declare -A artifact=([a]=integration-receipt-${GITHUB_RUN_ID:-9}-integration-0-1 [b]=integration-receipt-${GITHUB_RUN_ID:-9}-integration-1-1)
mkdir -p "$tmp/integration-evidence/${artifact[a]}" "$tmp/integration-evidence/${artifact[b]}"
for leg in a b; do
  export DC_IT_LEG="$leg" DC_IT_RECEIPT="$tmp/integration-evidence/${artifact[$leg]}/integration-receipt.json"
  run false 'a b' ok "$leg" || fail "receipt for $leg"
done
bash -c "$verdict" || fail 'complete receipts'
jq '.tests = 0' "$DC_IT_RECEIPT" > "$tmp/empty.json"
rm "$DC_IT_RECEIPT"
if bash -c "$verdict" > "$tmp/out" 2>&1; then fail 'missing leg was accepted'; fi
grep -Fq "missing=[('integration', 'b', 'b', '')]" "$tmp/out" || fail 'wrong missing-leg verdict'
echo 'required check rejected a missing leg'
reject false 'a b' empty b 'b ran NO tests'
[ ! -e "$DC_IT_RECEIPT" ] || fail 'empty runner emitted a receipt'
mv "$tmp/empty.json" "$DC_IT_RECEIPT"
if bash -c "$verdict" > "$tmp/out" 2>&1; then fail 'receipt for the empty leg was accepted'; fi
grep -Fq 'integration receipt ran no tests' "$tmp/out" || fail 'wrong empty-leg verdict'
echo 'required check rejected a zero-test leg'

# Check the actual fan-out wiring, then plant each regression independently.
check_scope() {
  python3 -I - "$1" <<'PY'
import sys, yaml
with open(sys.argv[1], encoding="utf-8") as f:
    jobs = yaml.safe_load(f)["jobs"]
for job, audit in [("integration", "${{ strategy.job-index == 0 }}"), ("integration-pg17", "false")]:
    steps = jobs[job]["steps"]
    runner, = [s for s in steps if "hack/integration-tests.sh" in s.get("run", "")]
    env = runner["env"]
    if (env["DC_IT_AUDIT"] != audit or env["DC_IT_PLAN"] != "${{ needs.discover.outputs.integration_all }}"
            or env["DC_IT_SHARD"] != "${{ matrix.leg.shard }}"
            or env["DC_IT_LEG"] != "${{ matrix.leg.name }}"
            or env["DC_IT_RECEIPT"] != "${{ runner.temp }}/integration-receipt.json"
            or env["LEG_MODULES"] != "${{ matrix.leg.modules }}" or '--modules "$LEG_MODULES"' not in runner["run"]):
        sys.exit("wrong audit or assignment in " + job)
    for step in steps:
        if any(cmd in step.get("run", "") for cmd in ("go list", "--workspace", "--matrix")):
            sys.exit("workspace work in " + job)
PY
}
check_scope "$workflow"
for bad in 'hack/go-mod-download.sh --workspace' 'go list ./...'; do
  sed "/^  integration-pg17:/,/^  [^ ]/s|^          source deploy/images|          $bad\n          source deploy/images|" "$workflow" > "$tmp/bad.yml"
  if check_scope "$tmp/bad.yml" 2> "$tmp/out"; then fail "accepted $bad"; fi
  grep -q 'workspace work in integration-pg17' "$tmp/out" || fail "unexpected scope failure"
  echo "rejected $bad"
done

gate() { bash "$tmp/hack/check-ci-gate-complete.sh"; }
cp "$workflow" "$tmp/$workflow"
# The gate reads the fleet-runner test names from the sources to prove each runs in exactly one leg.
for pkg in tofurun tofurun/slotfence; do
  mkdir -p "$tmp/backend/fleet/$pkg"
  cp backend/fleet/$pkg/*_test.go "$tmp/backend/fleet/$pkg/"
done
gate
reject_gate() {
  sed "$1" "$workflow" > "$tmp/$workflow"
  if gate > "$tmp/out" 2>&1; then fail "gate accepted $1"; fi
  grep -Fxq "FAILED: $2" "$tmp/out" || fail "wrong gate error"
  cat "$tmp/out"
}
reject_gate '/^      - integration$/d' "unguarded jobs: ['integration']"
reject_gate '/^      - integration-pg17$/d' "unguarded jobs: ['integration-pg17']"
reject_gate '/^  integration:$/a\    continue-on-error: true' 'unreviewed continue-on-error: integration'
echo 'Integration discovery self-test passed'
