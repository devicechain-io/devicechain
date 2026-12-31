#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# hack/pre-pr.sh -- run, before pushing, the repo-wide CI guards that a per-module
# `gofmt / tidy / build / vet / test` never reaches.
#
# A module that is formatted, tidy, built, vetted and tested can still fail CI, because a
# good part of CI is not about any one module: grep- and AST-guards over the whole tree
# (data-access, the docs ADR guard, locale parity), tests in one module that read every
# other module's source (core/test's repo scanners, apiprobe's sweeps, the purge catalog),
# and generated artifacts that must be regenerated beside the change that moves them (the
# published SDL, the alert runbook). None of that runs when only the touched module is
# gated, so it fails AFTER the push. This runs exactly the commands the CI jobs run (see
# the job/step named beside each check), selected by what the branch changed.
#
#   hack/pre-pr.sh                 checks the diff against origin/main selects
#   hack/pre-pr.sh --all           every check
#   hack/pre-pr.sh --only a,b      just these checks (names from --list)
#   hack/pre-pr.sh --list          the checks, their CI job and what selects them
#   hack/pre-pr.sh --base REF      diff against REF instead of origin/main
#   hack/pre-pr.sh --require-all   a SKIPPED check (missing tool) fails the run
#   hack/pre-pr.sh --select        print the checks the diff selects (one per line), run none
#   hack/pre-pr.sh --selection-test  prove the diff-to-checks selection on three throwaway git trees
#   hack/pre-pr.sh --self-test     plant one defect per cheap check in a temp copy, prove it goes red
#   DC_PREPR_TIMEOUT=10m           per check, including tool probes (positive Go duration)
#
# Running checks requires Go to build the process-tree supervisor once per run.
# What changed = `git diff --name-only <merge-base of REF and HEAD>..HEAD`, plus staged and
# unstaged edits, plus untracked files that are not ignored. A guard's own --self-test runs
# when that guard (or what it builds) changed, and under --all. With no git metadata (the
# mcp-gate container mounts a worktree whose .git points at a host path) every check is
# selected, without the guard self-tests, and the script says so.
#
# A check whose tool is missing (helm, node, shellcheck, release tags...) is SKIPPED
# with the reason on its own line and named again in the summary as NOT verified. A skip is
# not a pass: CI will still run it. Pass --require-all to make a skip fail the run.
# A selected YAML check fails if no Python can import PyYAML.
#
# Platform notes: fleet-release-plans needs a Linux network namespace. The bare-table,
# index-helper and lifecycle-phase guards' --self-tests (run only when the guard or its
# analyzer changes, or under --all) also skip on Windows. Needs no network beyond what CI's own
# commands need (Go module downloads into your module cache, when it is cold).
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
SELF="$ROOT/hack/pre-pr.sh"

# CI runs these guards in workspace mode with no GOFLAGS. The mcp-gate container presets
# GOWORK=off and GOFLAGS=-mod=mod for its per-module gate, and -mod=mod is refused outright
# in workspace mode; the commands that want GOWORK=off (the mint skew test) set it themselves.
unset GOWORK GOFLAGS

is_windows() {
  case "$(uname -s)" in MINGW* | MSYS* | CYGWIN*) return 0 ;; esac
  return 1
}

# ---------------------------------------------------------------------------------------
# The checks. One line each: name | CI job/step it mirrors | needs | selecting path regex.
# The command for each is the function run_<name with - replaced by _> below.
# ---------------------------------------------------------------------------------------
GO_SRC='^(backend|deploy)/.*\.go$'
SDL='\.(graphql|graphqls)$'
CHECK_TABLE=$(
  cat <<'EOF'
inline-id-conditions|data-access|go|^(backend|deploy)/.*\.go$|^hack/check-inline-id-conditions\.sh$
bare-table|data-access|go|^(backend|deploy)/.*\.go$|^backend/tools/rdbguard/|^hack/check-bare-table-statements\.sh$
raw-sql|data-access|go|^(backend|deploy)/.*\.go$|^backend/tools/rdbguard/|^hack/check-raw-sql-statements\.sh$
raw-joins|data-access|go|^(backend|deploy)/.*\.go$|^backend/tools/rdbguard/|^hack/check-raw-joins\.sh$
index-helper-callers|data-access|go|^(backend|deploy)/.*\.go$|^backend/tools/rdbguard/|^hack/check-index-helper-callers\.sh$
rejection-code-labels|data-access|go|^backend/services/command-delivery/|^backend/core/.*\.go$|^hack/check-rejection-code-labels\.sh$
partial-update-guards|data-access|go|^backend/.*\.go$|\.(graphql|graphqls)$|^hack/check-partial-update-guards\.sh$
core-repo-scanners|go (backend/core): core/test *_repo_test.go|go|^(backend|deploy)/.*\.go$|^backend/.*/go\.mod$|^go\.work$
service-scanners|go (backend/services, backend/core/backupset): repo-wide scan tests outside core/test|go|^backend/.*\.go$|^hack/pre-pr\.sh$
mint-skew|self-tests: service-token ceiling release skew|go git-history|^backend/.*\.go$
served-codes|go (backend/core): userclient lists every served refusal code|go|^backend/(core|services)/.*\.go$
apiprobe|go (backend/tools/apiprobe): read/table sweep coverage|go|^backend/(core|services|fleet)/.*\.(go|graphql|graphqls)$|^backend/tools/apiprobe/
tenant-purge|go (backend/core/tenantpurge + backend/tools/migrationdiff)|go|^backend/(core|services|fleet)/.*\.go$|^backend/tools/migrationdiff/
rdbguard-golden|go (backend/tools/rdbguard): its tests read the frozen golden schemas|go|^backend/tools/rdbguard/|^backend/tools/migrationdiff/golden/
f6s-build|migrations: bulk-change tagged build and vet|go python3|^backend/(core|services/device-management)/|^hack/(f6s-pg-controls\.py|migration-diff\.sh)$|^go\.work$
docsgql|docs: GraphQL examples + sdldesc coverage; go (backend/tools/docsgql)|go|\.(graphql|graphqls)$|^docs/|^backend/tools/docsgql/|^backend/.*decoder.*\.go$
published-sdl|frontend: codegen drift (published-sdl.mjs --check)|node|\.(graphql|graphqls)$|^frontend/apps/console/(scripts/published-sdl\.mjs|public/published-sdl/)
ci-select|discover: leg selection self-tests and tables|python3 go git|^backend/.*\.go$|/go\.mod$|^go\.work$|^hack/(ci-select\.py|go-leg\.sh|lib/claims-fixture\.sh|claims-fixture-tests\.txt)$|^\.github/workflows/
release-notes|docs: release-notes fragments|python3|^docs/release-notes/|^hack/(assemble-release-notes\.py|test_assemble_release_notes\.py)$
docs-adr-refs|docs: no ADR references in published docs|go|^docs/|^deploy/helm/|^sdks/|^frontend/|(^|/)README\.md$|^hack/check-docs-adr-refs\.sh$
release-highlights|docs: no ADR references in the published release highlights; release page self-test|jq git|^\.github/release-(highlights\.json|page\.md)$|^hack/(check-release-highlights|build-release-notes|changelog-base)\.sh$
docs-locale-parity|docs: locale parity + structure parity|node|^docs/|^hack/check-docs-locale-parity\.sh$
alert-runbooks|docs: every shipped alert links to its runbook entry|helm yaml|^deploy/helm/|^docs/|^hack/check-alert-runbooks\.sh$
dashboards|helm: dashboards parse and name real series|helm yaml|^deploy/helm/|^backend/.*\.go$|^hack/check-dashboards\.sh$
egress-ranges|helm: egress deny-list drift check|helm go|^deploy/helm/|^backend/core/egress/|^hack/check-egress-ranges\.sh$
chart-render-tests|go (backend/cli / bootstrap): tests that render the chart, without the API-server ones|go|^deploy/helm/|^backend/cli/bootstrap/
helm|helm: helm lint + a render with a throwaway root key|helm openssl|^deploy/helm/
shellcheck|actions: shellcheck every tracked script, refuse early-closing pipes|shellcheck git|\.sh$|^hack/shellcheck\.sh$
credential-compare|http-routing: no secret compare outside core/credential (credguard)|go|^(backend|deploy)/.*\.go$|^backend/tools/credguard/|^hack/check-credential-compare\.sh$
shared-patterns|http-routing: shared-helper catalog and practice references current|go|^backend/.*\.go$|^backend/tools/patterns/|^backend/(PRACTICES\.md|core/PATTERNS\.md)$|^\.claude/skills/devicechain-shared-patterns/|^hack/(check-shared-patterns\.sh|shared-patterns-baseline\.txt)$
reuse-helpers|http-routing: no re-invented duration / sleep-sync / IN-list helper in new code|go|^backend/.*\.go$|^backend/tools/patterns/|^hack/(check-reuse-helpers\.sh|reuse-lint-allowlist\.txt)$
default-servemux|http-routing: no registration on http.DefaultServeMux (muxguard)|go|^(backend|deploy)/.*\.go$|^backend/tools/muxguard/|^hack/check-default-servemux\.sh$
lifecycle-phase|http-routing: nothing constructed in the wrong lifecycle phase, every Start has a Stop (phaseguard)|go|^backend/.*\.go$|^backend/tools/phaseguard/|^hack/check-lifecycle-phase\.sh$
redlines|http-routing: declarative-only and remediation red lines|go|^(backend|deploy)/.*\.go$|(^|/)go\.(mod|sum|work)$|^hack/check-redlines\.sh$
mojibake|http-routing: no cp1252 mojibake in tracked text|git|\.(go|md|mdx|ts|tsx|js|mjs|json|ya?ml|sh|py|graphql|graphqls|cs|txt)$|^hack/check-mojibake\.sh$
duplicate-indexes|migrations: no duplicate index in a golden schema|git python3|^backend/.*(golden|schema|migrat|baseline).*|^hack/check-duplicate-indexes\.sh$
action-pins|actions: every action reference pinned to a SHA|git|^\.github/|^hack/check-action-pins\.sh$
workflow-script-modes|actions: every hack/ script a workflow runs directly is executable|git python3|^\.github/|^hack/
go-test-timeouts|actions: every go test has an explicit -timeout below its job's timeout-minutes|git yaml|^\.github/workflows/|^hack/
image-pins|actions: every image a script pulls pinned by digest|git yaml|\.sh$|^\.github/|^hack/check-image-pins\.sh$
loadtest-l3-tenants|actions: load-test gate tenant count|git|^\.github/workflows/|^hack/check-loadtest-l3-tenants\.sh$
osm-tile-policy|actions: the console keeps sending a Referer for map tiles|git|^frontend/|^hack/check-osm-tile-policy\.sh$
ci-gate-complete|actions: ci-complete lists every other job|git yaml|^\.github/workflows/ci\.yml$|^hack/check-ci-gate-complete\.sh$
go-version-source|actions: every setup-go step takes its version from go.work|git yaml|^\.github/|^go\.work$|^hack/check-go-version-source\.sh$
upgrade-gate-paths|actions: the upgrade-drill path rule|git yaml|^\.github/workflows/upgrade-gate\.yml$|^hack/check-upgrade-gate-paths\.sh$
unity-metas|sim-traffic, demo-platform, demo-hud, towerpulse-model, harborpulse-model: committed .meta for every Unity asset|git|^(demos|sdks)/|^hack/check-unity-metas\.sh$
docs-alert-coverage|docs: every shipped alert is named in every locale|git|^deploy/helm/|^docs/|^hack/check-docs-alert-coverage\.sh$
transport-matrix|docs: transport capability matrix cells match the conformance results|git|^docs/|^hack/check-transport-matrix\.sh$
dependabot-modules|self-tests: Dependabot covers every workspace module|git|^\.github/dependabot\.yml$|^go\.work$|/go\.mod$|^hack/check-dependabot-modules\.sh$
go-mod-tidy|go: every module's go.mod and go.sum tidy on their own (all modules, so a dependent of a changed module is judged)|go|/go\.(mod|sum)$|^go\.work$|^hack/check-go-mod-tidy\.sh$|^<go-imports-changed>$
license-headers|license: SPDX header on every source file (addlicense, one ignore list shared with CI)|addlicense|^(backend|sdks|demos|examples)/|^hack/(check-license-headers\.sh|license-header\.txt)$
evidence-pack-workflow|self-tests: evidence-pack workflow properties|git|^\.github/workflows/evidence-pack\.yml$|^hack/check-evidence-pack-workflow\.sh$
oauth-discovery-routing|helm: OAuth discovery routing and issuer derivation|helm go yaml|^deploy/helm/|^hack/check-oauth-discovery-routing\.sh$
profile-workloads|helm: the workloads each profile renders|helm|^deploy/helm/|^hack/(check-profile-workloads\.sh|testdata/profile-workloads\.txt)$
sparkplug-commands-chart|helm: Sparkplug command flag derivation|helm|^deploy/helm/|^hack/check-sparkplug-commands-chart\.sh$
cnpg-chart-schema|helm: rendered CloudNativePG chart against the real CRD schemas|helm yaml|^deploy/opentofu/modules/cnpg-cluster/|^hack/check-cnpg-chart-schema\.sh$
broker-version-skew|opentofu: one nats-server version everywhere|go|^backend/broker/|^deploy/|/go\.mod$|^hack/check-broker-version-skew\.sh$
chart-pins|opentofu: third-party charts pinned to an exact version|git|^deploy/opentofu/|^hack/check-chart-pins(-self-test)?\.sh$
helm-release-history|opentofu: every helm_release bounds its history|git|^deploy/opentofu/|^hack/check-helm-release-history\.sh$
nats-config-adoption|opentofu: NATS config changes reach the running broker|git|^deploy/opentofu/|^hack/check-nats-config-adoption\.sh$
tofu-destroy-outputs|opentofu: destroy output notice|tofu|^deploy/opentofu/|^hack/check-tofu-destroy-outputs\.sh$
security-txt|supply-chain guards: security.txt valid and not near expiry|git|^docs/static/\.well-known/|^hack/check-security-txt\.sh$
graphql-compat|api-compat: served GraphQL schemas against the release baseline|go git-history|\.(graphql|graphqls)$|^hack/check-graphql-compat\.sh$
release-baselines|api-compat: release baseline refresh self-test|python3|^hack/((test-)?refresh-release-baselines\.sh|release-baselines/|previous-release-sdl\.sh|api-baseline\.sh|capture-fleet-release-state\.sh|check-fleet-release-plans\.sh)
deprecation-window|api-compat: deprecation windows|go git-history python3|\.(graphql|graphqls)$|^hack/(check-deprecation-window\.sh|deprecation-window\.py|deprecation-evidence\.tsv|api-declared-breaks\.sh)$|^frontend/api/breaks\.txt$|^backend/tools/docsgql/(sdlcompat|apicompat/[^/]+)/breaks\.txt$|^sdks/csharp/src/DeviceChain\.Sdk/PublicAPI\.Unshipped\.txt$
csharp-api|api-compat: C# SDK public surface against the release baseline|dotnet git-history|^sdks/csharp/|^hack/check-csharp-api\.sh$
unity-shared-sources|sim-traffic: Unity package source rules shared with the dotnet sidecar|git|^demos/shared/io\.devicechain\.sim-traffic/|^hack/check-unity-shared-sources\.sh$
gke-extraction-plans|opentofu: GKE extraction no-op plan gate|tofu python3|^deploy/(gke|opentofu)/|^hack/check-gke-extraction-plans\.sh$
fleet-release-plans|opentofu: fleet prior-release no-op plans|linux tofu python3 go git|^deploy/(fleet/|opentofu/modules/gke-cluster/|internal/fleetrelease/)|^hack/(fixtures/fleet-release-state/|(check-fleet-release-plans|capture-fleet-release-state|api-baseline|changelog-base|tofu-roots)\.sh$)|^\.github/workflows/ci\.yml$
perf-wallclock|perf and integration inventory guards|python3 git|_test\.go$|^\.github/workflows/(perf|ci|release)\.yml$|^hack/(check-no-untagged-wallclock\.(py|sh)|wallclock-allowlist\.txt|ci-test-inventory(-selftest)?\.py|check-perf-count\.sh|integration-tests\.sh|list-services\.sh)$
stamped-selftest|self-tests: Stamped release workflow and jq self-test|python3 jq git|^hack/(stamped-candidate(-selftest)?\.py|stamped-candidate(-selftest)?\.sh|release-cli-candidate\.sh|upgrade-rig\.sh|lib/provider-console-receipt\.jq|lib/provider-console-evidence\.jq|lib/candidate-jobs\.jq|lib/upgrade-v20\.sh|instance-storage-rewrite-rig\.sh|bulk-change-f6l\.sh|intent-rig\.sh)$|^\.github/workflows/(ci|release)\.yml$|^backend/cli/internal/v118rig/testdata/
pre-pr-coverage|self-tests: every CI guard runs here or is excluded with a reason|python3|^\.github/workflows/|^hack/(pre-pr\.sh|check-pre-pr-coverage\.py)$
actionlint|actions: actionlint (with shellcheck)|actionlint|^\.github/workflows/
f6m-plants|migrations: bulk-change planner source plants still match|python3|^backend/services/device-management/model/|^hack/f6[sm]-pg-controls\.py$
bulk-roll-rig|self-tests: 100k snapshot bulk change roll self-test|go python3|^backend/services/device-management/model/|^backend/tools/drdrill/|^hack/(bulk-change-roll-rig\.sh|lib/bulk-change-roll|f6[sm]-pg-controls\.py)
sharelink-rig|self-tests: sharelink-rig self-test (its source plants still apply)|jq git|^backend/services/dashboard-management/|^frontend/Dockerfile$|^hack/(sharelink-rig\.sh|lib/(bridge-oauth-enforced\.jq|rig-registry\.sh))$
replay-rig|self-tests: replay-rig self-test (reads the event-management purge catalogue)|jq|^backend/tools/migrationdiff/purge_coverage_area_event_management_test\.go$|^hack/(replay-rig\.sh|lib/rig-registry\.sh)$
unit-swap-rig|self-tests: unit-swap-rig self-test (its source plants still apply)|python3 jq git|^backend/core/unitswap/|^backend/services/(command-delivery|device-management|update-management)/(main\.go$|model/|graphql/)|^hack/(unit-swap-rig\.sh|lib/unit_swap\.py)$
npm-api|api-compat: the npm packages export everything they exported at the last release|node git-history npm-deps|^frontend/(packages|api)/|^frontend/(package(-lock)?|tsconfig[^/]*)\.json$|^hack/(check-npm-api\.sh|api-baseline\.sh|api-report/)
deploy-tests|go (deploy): go test ./...|go|^deploy/
cli-documents|go (backend/cli): packages that hold their documents to the served schemas|go|^backend/services/[^/]+/graphql/[^/]*\.graphqls?$
EOF
)
# The two regexes above are spelled out inline in the table, which is what is matched; the
# variables document the shapes most rows share.
: "$GO_SRC" "$SDL"

# ---------------------------------------------------------------------------------------
# Guards CI runs that this script deliberately does NOT. One line each: file | reason.
# hack/check-pre-pr-coverage.py (itself a check above, and a CI step) fails when CI invokes
# a hack/check-*.sh|py that is neither run by a run_<name> below nor listed here, when a
# line here has no reason, and when a line here names a guard CI dropped or this script
# also runs. A guard belongs here only for a reason a maintainer can act on.
# ---------------------------------------------------------------------------------------
EXCLUDED_GUARDS=$(
  cat <<'EOF'
check-govulncheck-coverage.py|reads DISCOVERED_MODULES, which CI's discover job exports; it fails without it
check-ko-base-used.sh|its --lint walks every tracked script and takes ~70s in Git Bash; CI runs it on Linux
check-cli-compat.sh|dcctl command tree against the release baseline: builds two dcctl trees, ~80s in Git Bash; run it by hand when a dcctl command or flag changes
check-schema-compat.sh|wire/topic/report schema compat against the release baseline: ~50s in Git Bash, takes a surface argument CI loops over; run it by hand when a wire contract changes
check-detected-license.sh|asks the GitHub API what license it detects on the default branch; needs network and a token
check-image-pulls.sh|pulls images from registries; needs network and a container runtime
check-ko-base-pin.sh|its liveness half needs a gh token and the bump workflow's state; offline it only reports SKIPPED
check-fleetpg-count.sh|a stdin filter over a real-Postgres `go test -tags fleetpg -json` stream (needs DC_FLEET_PG_DSN); CI runs it inside hack/migration-diff.sh verify
check-no-silent-skips.sh|a stdin filter over a go test -json stream, run after every go leg; there is no stream to filter here
check-go-work-sum.sh|per-module and resolves modules over the network; the full sweep in CLAUDE.md runs it
check-subscribe-confirmed.sh|analyzer over every workspace module, over 100s in Git Bash; CI runs it on Linux
check-docs-drafts-rot.sh|walks the git history of every draft, over 100s in Git Bash; CI runs it on Linux
check-prometheus-rules.sh|promtool rule tests for every alert, over 100s in Git Bash; CI runs it on Linux
check-fleet-roots.sh|builds and walks every fleet root, ~80s in Git Bash; run it by hand when a fleet root changes
check-reproducible-build.sh|builds the release binaries twice and compares them, over 100s; CI runs it on Linux
check-tofu-validations.sh|tofu init + validate over every module, over 100s in Git Bash; CI runs it on Linux
check-tofu-module-tests.sh|runs every OpenTofu module test (tofu test), over 100s in Git Bash; CI runs it on Linux
check-migration-chains.py|judges the PR event payload (--github-event); there is no event outside CI
EOF
)
# Read by hack/check-pre-pr-coverage.py, not by this script.
: "$EXCLUDED_GUARDS"

check_names() { cut -d'|' -f1 <<<"$CHECK_TABLE"; }
check_field() { # <name> <field#>
  awk -F'|' -v n="$1" -v f="$2" '$1 == n { print $f }' <<<"$CHECK_TABLE"
}
check_regex() { # everything after the third |, re-joined: the selecting alternatives
  awk -F'|' -v n="$1" '$1 == n { r = $4; for (i = 5; i <= NF; i++) r = r "|" $i; print r }' <<<"$CHECK_TABLE"
}

# ---------------------------------------------------------------------------------------
# What changed.
# ---------------------------------------------------------------------------------------
CHANGED=""
changed() { # <regex>: did the branch touch a path matching it?
  [ -n "$CHANGED" ] && grep -Eq -- "$1" <<<"$CHANGED"
}

collect_changed() { # <base ref>; prints the file list, or fails when git cannot answer
  local base mb imports
  base="$1"
  git rev-parse --git-dir >/dev/null 2>&1 || return 1
  git rev-parse --verify --quiet "$base^{commit}" >/dev/null || return 1
  mb="$(git merge-base "$base" HEAD)" || return 1
  # Three outcomes, kept apart: 0 changed (add the marker), 1 not changed (still a success here),
  # 2 git failed (this function fails, as its comment promises). A bare `a && echo` as the last
  # command of the group below would turn "not changed" into the group's, and so the pipeline's,
  # failure, and the caller would then run EVERY check.
  imports=0
  go_imports_changed "$mb" || imports=$?
  [ "$imports" -le 1 ] || return 1
  {
    git diff --name-only "$mb" HEAD
    git diff --name-only HEAD
    git ls-files --others --exclude-standard
    if [ "$imports" = 0 ]; then echo '<go-imports-changed>'; fi
  } | sort -u
}

# Did the branch add, drop or alter a Go import, or add a Go file? A new import in a shared module
# (backend/core) leaves the go.mod of a DEPENDENT module stale without touching it, and no path
# regex sees that. Cheaper than running tidy on every .go edit: only an import-shaped line (a
# bare quoted path, with or without an alias) in the diff, or a new .go file, selects it.
go_imports_changed() { # <merge base>; 0 changed, 1 not changed, 2 git could not answer
  local lines added untracked
  lines="$(git diff -U0 "$1" -- '*.go')" || return 2
  grep -Eq '^[-+][[:space:]]*(import[[:space:]]+)?([A-Za-z_.][A-Za-z0-9_]*[[:space:]]+)?"[^"]+"[[:space:]]*$' <<<"$lines" && return 0
  added="$(git diff --name-only --diff-filter=A "$1" -- '*.go')" || return 2
  [ -n "$added" ] && return 0
  untracked="$(git ls-files --others --exclude-standard -- '*.go')" || return 2
  [ -z "$untracked" ] || return 0
  return 1
}

# ---------------------------------------------------------------------------------------
# Requirements. Prints the first skip reason and selects the tools each check needs.
# ---------------------------------------------------------------------------------------
ACTIONLINT=""
find_actionlint() {
  if command -v actionlint >/dev/null 2>&1; then
    ACTIONLINT="$(command -v actionlint)"
  elif command -v go >/dev/null 2>&1 && [ -x "$(go env GOPATH 2>/dev/null)/bin/actionlint" ]; then
    ACTIONLINT="$(go env GOPATH)/bin/actionlint"
  elif command -v go >/dev/null 2>&1 && [ -x "$(go env GOPATH 2>/dev/null)/bin/actionlint.exe" ]; then
    ACTIONLINT="$(go env GOPATH)/bin/actionlint.exe"
  fi
  [ -n "$ACTIONLINT" ]
}

# addlicense on PATH, or in GOPATH/bin (put on PATH for the check, which only runs the binary).
find_addlicense() {
  local bin
  command -v addlicense >/dev/null 2>&1 && return 0
  command -v go >/dev/null 2>&1 || return 1
  bin="$(go env GOPATH 2>/dev/null)/bin"
  for f in "$bin/addlicense" "$bin/addlicense.exe"; do
    [ -x "$f" ] && { export PATH="$bin:$PATH"; return 0; }
  done
  return 1
}

find_python() { # <module to import>
  local probe="import $1" candidate
  while IFS= read -r candidate; do
    case "${candidate,,}" in */windowsapps/* | *\\windowsapps\\*) continue ;; esac
    if "$candidate" -I -c "$probe" </dev/null >/dev/null 2>&1; then
      printf '%s\n' "$candidate"
      return 0
    fi
  done < <(
    if [ -n "${PYTHON:-}" ]; then type -P -- "$PYTHON" || :; fi
    if is_windows; then type -aP python3 python || :; else type -P python3 || :; fi
  )
  if is_windows && candidate="$(py -3 -I -c "$probe; import sys; print(sys.executable)" </dev/null 2>/dev/null)"; then
    printf '%s\n' "${candidate%$'\r'}"
    return 0
  fi
  return 1
}

unmet() { # <needs...>; stdout is the skip reason, a hard prerequisite failure goes to stderr
  local n module interpreter
  for n in "$@"; do
    case "$n" in
      go | node | helm | shellcheck | openssl | jq | tofu | dotnet)
        command -v "$n" >/dev/null 2>&1 || { echo "$n is not on PATH"; return; } ;;
      python3 | yaml)
        module=sys
        if [ "$n" = yaml ]; then module=yaml; fi
        if ! interpreter="$(find_python "$module")"; then
          if [ "$n" = yaml ]; then
            echo "No Python 3 can import PyYAML. Run 'python -m pip install PyYAML' in your Python environment and set PYTHON to its executable." >&2
            return 1
          fi
          echo "Python 3 is not runnable (set PYTHON to its executable)"
          return 0
        fi
        export PYTHON="$interpreter" ;;
      git)
        git rev-parse --git-dir >/dev/null 2>&1 || { echo "no git metadata (the script enumerates tracked files)"; return; } ;;
      linux)
        [ "$(uname -s)" = Linux ] || { echo "needs a Linux network namespace"; return; } ;;
      git-history)
        if [ -n "${DC_BASELINE_TAG:-}" ]; then
          git rev-parse --verify --quiet "${DC_BASELINE_TAG}^{commit}" >/dev/null 2>&1 \
            || { echo "DC_BASELINE_TAG=$DC_BASELINE_TAG does not resolve here"; return; }
        else
          git describe --tags --abbrev=0 --match 'v[0-9]*' >/dev/null 2>&1 \
            || { echo "no release tag reachable (git fetch --tags, or set DC_BASELINE_TAG)"; return; }
        fi ;;
      addlicense)
        find_addlicense || { echo "addlicense is not installed (go install github.com/google/addlicense@$(hack/check-license-headers.sh --version))"; return; } ;;
      npm-deps)
        command -v npm >/dev/null 2>&1 || { echo "npm is not on PATH"; return; }
        [ -d frontend/node_modules ] || { echo "frontend/node_modules is missing (cd frontend && npm ci)"; return; }
        [ -f hack/api-report/node_modules/typescript/package.json ] \
          || { echo "hack/api-report/node_modules is missing (cd hack/api-report && npm ci)"; return; } ;;
      actionlint)
        if is_windows; then
          command -v docker >/dev/null 2>&1 || { echo "Docker with Linux containers is required for actionlint on Windows; CI runs this check"; return; }
        else
          find_actionlint || { echo "actionlint is not installed (go install github.com/rhysd/actionlint/cmd/actionlint@v1.7.12)"; return; }
          command -v shellcheck >/dev/null 2>&1 || { echo "shellcheck is not on PATH"; return; }
        fi ;;
      *) echo "unknown requirement $n (a bug in this script)"; return ;;
    esac
  done
}

# ---------------------------------------------------------------------------------------
# The commands. Each is what the named CI step runs; a guard's --self-test is added when the
# guard itself (or the analyzer it builds) changed, which is the only way to break it.
# These run in a child bash (see run_one), so set -e holds inside them.
# ---------------------------------------------------------------------------------------
selftest_if_changed() { # <regex> <command...>
  local re="$1"; shift
  if [ "${PREPR_ALL:-0}" = 1 ] || changed "$re"; then
    echo "+ $* (the guard or what it builds changed)"
    "$@"
  fi
}

run_inline_id_conditions() {
  selftest_if_changed '^hack/check-inline-id-conditions\.sh$' hack/check-inline-id-conditions.sh --self-test
  hack/check-inline-id-conditions.sh
}
# These guards' self-tests match "file:line" in the finding text, and a Windows temp path
# ("C:/Users/...") carries a drive colon the match does not expect, so they fail in Git Bash
# whatever the tree holds. Skipped there, loudly; CI runs them on Linux.
linux_only_selftest() { # <regex> <command...>
  if is_windows; then
    if [ "${PREPR_ALL:-0}" = 1 ] || changed "$1"; then
      echo "SKIPPED ON WINDOWS (NOT verified): $2 --self-test -- it cannot pass in Git Bash; CI runs it on Linux." \
        | tee -a "${PREPR_NOTES:-/dev/null}"
    fi
    return 0
  fi
  selftest_if_changed "$@"
}

run_bare_table() {
  linux_only_selftest '^(hack/check-bare-table-statements\.sh|backend/tools/rdbguard/)' hack/check-bare-table-statements.sh --self-test
  hack/check-bare-table-statements.sh
}
run_raw_sql() {
  selftest_if_changed '^(hack/check-raw-sql-statements\.sh|backend/tools/rdbguard/)' hack/check-raw-sql-statements.sh --self-test
  hack/check-raw-sql-statements.sh
}
run_raw_joins() {
  selftest_if_changed '^(hack/check-raw-joins\.sh|backend/tools/rdbguard/)' hack/check-raw-joins.sh --self-test
  hack/check-raw-joins.sh
}
run_index_helper_callers() {
  linux_only_selftest '^(hack/check-index-helper-callers\.sh|backend/tools/rdbguard/)' hack/check-index-helper-callers.sh --self-test
  hack/check-index-helper-callers.sh
}
run_rejection_code_labels() {
  selftest_if_changed '^hack/check-rejection-code-labels\.sh$' hack/check-rejection-code-labels.sh --self-test
  hack/check-rejection-code-labels.sh
}
run_partial_update_guards() {
  selftest_if_changed '^hack/check-partial-update-guards\.sh$' hack/check-partial-update-guards.sh --self-test
  hack/check-partial-update-guards.sh
}

# Every test in backend/core/test that reads the whole repository (the *_repo_test.go
# files: the undeclared-WithSystemContext scan, the authority catalog, ...). They run in
# core's `go` leg, which a change to another module does not select.
run_core_repo_scanners() {
  local names
  names="$(sed -n -E 's/^func (Test[A-Za-z0-9_]+)\(t \*testing\.T\).*/\1/p' backend/core/test/*_repo_test.go | sort -u | paste -sd'|' -)"
  [ -n "$names" ] || { echo "found no Test functions in backend/core/test/*_repo_test.go"; return 1; }
  (cd backend/core && go test -count=1 -timeout 15m -run "^($names)\$" ./test/)
}

# Repo-wide scan tests that live inside a service module or a core package: they walk other services' production Go
# (a change in update-management can break command-delivery's actuation scan, as #4699 did), so the
# module's own tests never select them. Run by NAME only; each must print --- PASS, so a rename, a
# build tag or a -run filter that matches nothing fails here instead of passing with "no tests to
# run". The list is kept by hand: a new repo-wide scanner inside a service module must be added here.
run_service_scanners() {
  local entry dir pkg names out name rc bad=0
  for entry in \
    "backend/core|backupset|TestOnlyKnownFilesCreateJetStreamState" \
    "backend/services/command-delivery|model|TestEveryActuationPathConsultsControlClaims TestAO4EffectEntryPointCoverage TestUnknownCommandSendersNeedReview TestCommandHandoffSiteInventory" \
    "backend/services/event-sources|processor|TestNothingOutsideTheMarkWritesBrokerAsserted TestNothingOutsideTheMarkWritesTheGatewayOfAnEvent TestNothingOutsideTheIntegrationRouteWritesTheIntegrationMarks TestTheWorkspaceGuardSeesEveryFormOfWrite TestNothingOutsideTheIntegrationPathNamesTheIntegrationUplinkType TestTheIntegrationUplinkGuardSeesEachSpellingAndIgnoresAComment"; do
    IFS='|' read -r dir pkg names <<<"$entry"
    rc=0
    out="$(cd "$dir" && go test -count=1 -timeout 10m -v -run "^($(tr ' ' '|' <<<"$names"))\$" "./$pkg/" 2>&1)" || rc=$?
    if [ "$rc" != 0 ]; then
      printf '%s\n' "$out" | tail -40
      echo "service-scanners: go test failed in $dir/$pkg"
      return 1
    fi
    for name in $names; do
      grep -q -- "^--- PASS: $name " <<<"$out" || { echo "service-scanners: $name in $dir/$pkg did not run and pass (renamed, skipped or behind a tag?)"; bad=1; }
    done
  done
  [ "$bad" = 0 ]
}

# The exact self-tests step: GOWORK=off, the four files, against the previous release tag.
run_mint_skew() {
  (cd backend/core/test && GOWORK=off DC_MINT_SKEW_CHECK=1 go test -count=1 -timeout 15m -v -run '^TestServiceMintSkew' \
    servicemint.go systemcontext.go logsink.go servicemint_skew_repo_test.go)
}

run_served_codes() { (cd backend/core && go test -count=1 -timeout 15m -run '^TestEveryServedCodeIsKnown$' ./userclient/); }
run_apiprobe() { (cd backend/tools/apiprobe && go test -count=1 -timeout 15m ./...); }

run_tenant_purge() {
  (cd backend/core && go test -count=1 -timeout 15m ./tenantpurge/...)
  (cd backend/tools/migrationdiff && go test -count=1 -timeout 15m ./...)
}

run_rdbguard_golden() { (cd backend/tools/rdbguard && go test -count=1 -timeout 15m ./...); }

run_f6s_build() {
  python3 hack/f6s-pg-controls.py --self-test
  (
    cd backend/services/device-management
    local binary
    binary="$(mktemp)"
    trap 'rm -f "$binary"' EXIT
    go test -tags fleetpg -c -o "$binary" ./model
    go vet -tags fleetpg ./model
  )
}

run_docsgql() {
  (cd backend/tools/docsgql && go test -count=1 -timeout 15m ./...)
  (cd backend/tools/docsgql && go run . ../../..)
  (cd backend/tools/docsgql && go run ./cmd/sdldesc -coverage ../../..)
}

run_published_sdl() { (cd frontend && node apps/console/scripts/published-sdl.mjs --check); }

run_ci_select() {
  if [ "${PREPR_ALL:-0}" = 1 ] || changed '^hack/(ci-select\.py|go-leg\.sh|lib/claims-fixture\.sh|claims-fixture-tests\.txt)$'; then
    python3 hack/ci-select.py --self-test
    hack/go-leg.sh --self-test
  fi
  python3 hack/ci-select.py check
}

run_release_notes() {
  if [ "${PREPR_ALL:-0}" = 1 ] || changed '^hack/(assemble-release-notes\.py|test_assemble_release_notes\.py)$'; then
    (cd hack && python3 -m unittest -v test_assemble_release_notes)
    python3 hack/assemble-release-notes.py --self-test
  fi
  python3 hack/assemble-release-notes.py --check
}

run_docs_adr_refs() {
  selftest_if_changed '^hack/check-docs-adr-refs\.sh$' hack/check-docs-adr-refs.sh --self-test
  hack/check-docs-adr-refs.sh
}

run_release_highlights() { hack/check-release-highlights.sh --publish-safety && hack/build-release-notes.sh --self-test; }

run_docs_locale_parity() {
  selftest_if_changed '^hack/check-docs-locale-parity\.sh$' hack/check-docs-locale-parity.sh --self-test
  hack/check-docs-locale-parity.sh
  node docs/scripts/check-structure-parity.mjs
}

run_alert_runbooks() {
  selftest_if_changed '^hack/check-alert-runbooks\.sh$' hack/check-alert-runbooks.sh --self-test
  hack/check-alert-runbooks.sh
}

run_dashboards() {
  selftest_if_changed '^hack/check-dashboards\.sh$' hack/check-dashboards.sh --self-test
  hack/check-dashboards.sh
}

# CI's step runs only --self-test, which includes the real comparison.
run_egress_ranges() { hack/check-egress-ranges.sh --self-test; }

run_perf_wallclock() {
  python3 hack/check-no-untagged-wallclock.py --self-test
  python3 hack/check-no-untagged-wallclock.py
  python3 hack/ci-test-inventory.py routes
  python3 hack/ci-test-inventory-selftest.py
  bash hack/check-perf-count.sh --self-test
  bash hack/list-services.sh --self-test
}

# --- guards added so that pre-pr.sh runs what CI runs (see hack/check-pre-pr-coverage.py) ---
run_credential_compare() {
  selftest_if_changed '^hack/check-credential-compare\.sh$' hack/check-credential-compare.sh --self-test
  hack/check-credential-compare.sh
}
run_shared_patterns() {
  selftest_if_changed '^(backend/tools/patterns/|hack/check-shared-patterns\.sh$)' hack/check-shared-patterns.sh --self-test
  hack/check-shared-patterns.sh
}
run_reuse_helpers() {
  selftest_if_changed '^(backend/tools/patterns/|hack/check-reuse-helpers\.sh$)' hack/check-reuse-helpers.sh --self-test
  hack/check-reuse-helpers.sh
}
run_default_servemux() {
  selftest_if_changed '^hack/check-default-servemux\.sh$' hack/check-default-servemux.sh --self-test
  hack/check-default-servemux.sh
}
run_lifecycle_phase() {
  linux_only_selftest '^(backend/tools/phaseguard/|hack/check-lifecycle-phase\.sh$)' hack/check-lifecycle-phase.sh --self-test
  hack/check-lifecycle-phase.sh
}
run_redlines() {
  selftest_if_changed '^hack/check-redlines\.sh$' hack/check-redlines.sh --self-test
  hack/check-redlines.sh
}
run_mojibake() {
  selftest_if_changed '^hack/check-mojibake\.sh$' hack/check-mojibake.sh --self-test
  hack/check-mojibake.sh
}
run_duplicate_indexes() {
  selftest_if_changed '^hack/check-duplicate-indexes\.sh$' hack/check-duplicate-indexes.sh --self-test
  hack/check-duplicate-indexes.sh
}
run_workflow_script_modes() {
  selftest_if_changed '^hack/check-workflow-script-modes\.sh$' hack/check-workflow-script-modes.sh --self-test
  hack/check-workflow-script-modes.sh
}

run_action_pins() {
  selftest_if_changed '^hack/check-action-pins\.sh$' hack/check-action-pins.sh --self-test
  hack/check-action-pins.sh
}
run_go_test_timeouts() {
  selftest_if_changed '^hack/(check-go-test-timeouts\.sh|go_test_timeouts\.py)$' hack/check-go-test-timeouts.sh --self-test
  hack/check-go-test-timeouts.sh
}
run_image_pins() {
  selftest_if_changed '^hack/check-image-pins\.sh$' hack/check-image-pins.sh --self-test
  hack/check-image-pins.sh
}
run_loadtest_l3_tenants() {
  selftest_if_changed '^hack/check-loadtest-l3-tenants\.sh$' hack/check-loadtest-l3-tenants.sh --self-test
  hack/check-loadtest-l3-tenants.sh
}
run_osm_tile_policy() {
  selftest_if_changed '^hack/check-osm-tile-policy\.sh$' hack/check-osm-tile-policy.sh --self-test
  hack/check-osm-tile-policy.sh
}
run_ci_gate_complete() {
  selftest_if_changed '^hack/check-ci-gate-complete\.sh$' hack/check-ci-gate-complete.sh --self-test
  hack/check-ci-gate-complete.sh
}
run_go_version_source() {
  selftest_if_changed '^hack/check-go-version-source\.sh$' hack/check-go-version-source.sh --self-test
  hack/check-go-version-source.sh
}
run_upgrade_gate_paths() {
  selftest_if_changed '^hack/check-upgrade-gate-paths\.sh$' hack/check-upgrade-gate-paths.sh --self-test
  hack/check-upgrade-gate-paths.sh
}
# CI runs this once per Unity package directory (the three shared packages and the two demo models).
run_unity_metas() {
  local d
  selftest_if_changed '^hack/check-unity-metas\.sh$' hack/check-unity-metas.sh --self-test
  for d in demos/shared/io.devicechain.sim-traffic demos/shared/io.devicechain.demo-platform \
    demos/shared/io.devicechain.demo-hud demos/towerpulse-unity/Assets/Towerpulse \
    demos/harborpulse-unity/Assets/Harborpulse; do
    [ -d "$d" ] || { echo "unity package directory $d is gone; update run_unity_metas and CI together"; return 1; }
    hack/check-unity-metas.sh "$d"
  done
}
run_unity_shared_sources() {
  selftest_if_changed '^hack/check-unity-shared-sources\.sh$' hack/check-unity-shared-sources.sh --self-test
  hack/check-unity-shared-sources.sh demos/shared/io.devicechain.sim-traffic
}
run_gke_extraction_plans() {
  selftest_if_changed '^hack/check-gke-extraction-plans\.sh$' hack/check-gke-extraction-plans.sh --self-test
  hack/check-gke-extraction-plans.sh deploy/gke/fixtures
}
run_fleet_release_plans() {
  bash hack/check-fleet-release-plans.sh
}
run_docs_alert_coverage() {
  selftest_if_changed '^hack/check-docs-alert-coverage\.sh$' hack/check-docs-alert-coverage.sh --self-test
  hack/check-docs-alert-coverage.sh
}
run_transport_matrix() {
  selftest_if_changed '^hack/check-transport-matrix\.sh$' hack/check-transport-matrix.sh --self-test
  hack/check-transport-matrix.sh
}
# Every module, not just the one whose go.mod changed: a module that replaces a changed one
# (device-state gaining a requirement, event-processing replacing device-state) goes untidy
# in ITS go.sum while its own files are untouched. CI judges each module on its own.
run_go_mod_tidy() {
  selftest_if_changed '^hack/check-go-mod-tidy\.sh$' hack/check-go-mod-tidy.sh --self-test
  hack/check-go-mod-tidy.sh
}
run_license_headers() {
  selftest_if_changed '^hack/check-license-headers\.sh$' hack/check-license-headers.sh --self-test
  hack/check-license-headers.sh
}
run_dependabot_modules() {
  selftest_if_changed '^hack/check-dependabot-modules\.sh$' hack/check-dependabot-modules.sh --self-test
  hack/check-dependabot-modules.sh
}
run_evidence_pack_workflow() {
  selftest_if_changed '^hack/check-evidence-pack-workflow\.sh$' hack/check-evidence-pack-workflow.sh --self-test
  hack/check-evidence-pack-workflow.sh
}
run_oauth_discovery_routing() {
  selftest_if_changed '^hack/check-oauth-discovery-routing\.sh$' hack/check-oauth-discovery-routing.sh --self-test
  hack/check-oauth-discovery-routing.sh
}
run_profile_workloads() { hack/check-profile-workloads.sh; }
run_sparkplug_commands_chart() {
  selftest_if_changed '^hack/check-sparkplug-commands-chart\.sh$' hack/check-sparkplug-commands-chart.sh --self-test
  hack/check-sparkplug-commands-chart.sh
}
run_cnpg_chart_schema() { hack/check-cnpg-chart-schema.sh; }
run_broker_version_skew() {
  selftest_if_changed '^hack/check-broker-version-skew\.sh$' hack/check-broker-version-skew.sh --self-test
  hack/check-broker-version-skew.sh
}
run_chart_pins() {
  selftest_if_changed '^hack/check-chart-pins(-self-test)?\.sh$' bash hack/check-chart-pins.sh --self-test
  hack/check-chart-pins.sh
}
run_helm_release_history() {
  selftest_if_changed '^hack/check-helm-release-history\.sh$' hack/check-helm-release-history.sh --self-test
  hack/check-helm-release-history.sh
}
run_nats_config_adoption() { hack/check-nats-config-adoption.sh; }
run_tofu_destroy_outputs() { hack/check-tofu-destroy-outputs.sh; }
run_security_txt() {
  selftest_if_changed '^hack/check-security-txt\.sh$' hack/check-security-txt.sh --self-test
  hack/check-security-txt.sh
}
run_release_baselines() {
  bash hack/test-refresh-release-baselines.sh
}

run_graphql_compat() {
  selftest_if_changed '^hack/check-graphql-compat\.sh$' hack/check-graphql-compat.sh --self-test
  hack/check-graphql-compat.sh
}
run_deprecation_window() {
  selftest_if_changed '^hack/(check-deprecation-window\.sh|deprecation-window\.py)$' hack/check-deprecation-window.sh --self-test
  hack/check-deprecation-window.sh
}
run_csharp_api() {
  selftest_if_changed '^hack/check-csharp-api\.sh$' hack/check-csharp-api.sh --self-test
  hack/check-csharp-api.sh
}
run_stamped_selftest() {
  python3 -I hack/stamped-candidate-selftest.py
}

# Self-tests of rigs that need no cluster. Each holds text the rig plants in, or reads from, product
# source, so an ordinary edit to that source turns it red.
run_f6m_plants() { python3 hack/f6m-pg-controls.py --check-plants; }
run_bulk_roll_rig() { bash hack/bulk-change-roll-rig.sh selftest; }
run_sharelink_rig() { hack/sharelink-rig.sh selftest; }
run_replay_rig() { hack/replay-rig.sh selftest; }
run_unit_swap_rig() { hack/unit-swap-rig.sh selftest; }

# The check reads the BUILT packages, so build them first, as CI does: a stale dist would pass.
run_npm_api() {
  npm run build:packages --prefix frontend
  selftest_if_changed '^hack/api-report/' node --test hack/api-report/compat.test.mjs
  selftest_if_changed '^hack/(check-npm-api\.sh|api-baseline\.sh|api-report/)' hack/check-npm-api.sh --self-test
  hack/check-npm-api.sh
}

run_deploy_tests() { (cd deploy && go test -count=1 -timeout 9m ./...); }

# The dcctl packages that read services' served schemas. A schema change does not select the
# backend/cli module here, and these are the fast part of it (bootstrap needs an API server).
run_cli_documents() {
  (cd backend/cli && go test -count=1 -timeout 9m ./attr ./bulkchange ./cmd ./failedevents ./intent ./product)
}

run_pre_pr_coverage() {
  python3 -I hack/check-pre-pr-coverage.py --self-test
  python3 -I hack/check-pre-pr-coverage.py
  bash hack/pre-pr.sh --selection-test
}

# The bootstrap tests that read or render the chart: a template edit breaks them, and no module
# gate runs them for a change under deploy/helm. Files built only off Windows hold the tests
# that need a local API server (KUBEBUILDER_ASSETS), so those stay with CI.
run_chart_render_tests() {
  local files names
  files="$(grep -l 'renderChart' backend/cli/bootstrap/*_test.go | xargs grep -L '^//go:build !windows')"
  names="$(xargs sed -n -E 's/^func (Test[A-Za-z0-9_]+)\(t \*testing\.T\).*/\1/p' <<<"$files" | sort -u | paste -sd'|' -)"
  [ -n "$names" ] || { echo "found no chart-rendering tests in backend/cli/bootstrap"; return 1; }
  (cd backend/cli && go test -count=1 -timeout 8m -run "^($names)\$" ./bootstrap)
}

run_helm() {
  local key
  key="$(openssl rand -base64 32)"
  helm lint deploy/helm/devicechain
  helm template deploy/helm/devicechain --set "instance.config.infrastructure.secrets.rootKey=$key" >/dev/null
  echo "helm template rendered with a throwaway root key"
  helm lint deploy/helm/devicechain-fleet --set-string image.tag=v0.0.0
  helm template devicechain-fleet deploy/helm/devicechain-fleet --namespace dc-fleet --include-crds --set-string image.tag=v0.0.0 >/dev/null
  echo "fleet manager chart linted and rendered"
}

run_shellcheck() {
  selftest_if_changed '^hack/shellcheck\.sh$' hack/shellcheck.sh --self-test
  hack/shellcheck.sh
}

# CI lints every workflow. Here only the changed ones, when the diff is known.
run_actionlint() {
  local files=() f sc
  if [ "${PREPR_ALL:-0}" != 1 ] && [ -n "$CHANGED" ]; then
    while IFS= read -r f; do
      [ -f "$f" ] && files+=("$f")
    done <<<"$(grep -E '^\.github/workflows/.*\.ya?ml$' <<<"$CHANGED" || true)"
    [ "${#files[@]}" -gt 0 ] || { echo "no changed workflow file left to lint (deleted only)"; return 0; }
    echo "+ actionlint on the ${#files[@]} changed workflow file(s); CI lints them all"
  fi
  if is_windows; then
    # v1.7.12 writes each script into the pipe before starting ShellCheck (upstream #651).
    # A large run: block fills the Windows pipe and stalls. Use the same release with
    # bundled ShellCheck in a Linux container, as the Windows lane gate does.
    local image='rhysd/actionlint:1.7.12@sha256:b1934ee5f1c509618f2508e6eb47ee0d3520686341fec936f3b79331f9315667'
    MSYS2_ARG_CONV_EXCL='*' docker run --rm --network none \
      -v "$(cygpath -am "$ROOT"):/repo:ro" -w /repo "$image" \
      -shellcheck=/usr/local/bin/shellcheck "${files[@]}"
  else
    sc="$(command -v shellcheck)"
    "$ACTIONLINT" -shellcheck="$sc" "${files[@]}"
  fi
}

# ---------------------------------------------------------------------------------------
# Running.
# ---------------------------------------------------------------------------------------
usage() {
  sed -n '17,24p' "$SELF" | sed 's/^# \{0,1\}//'
  exit 2
}

list_checks() {
  local n
  printf '%-24s %-6s %s\n' CHECK NEEDS "CI JOB / STEP"
  while IFS= read -r n; do
    printf '%-24s %-6s %s\n' "$n" "$(check_field "$n" 3 | tr ' ' ',')" "$(check_field "$n" 2)"
    printf '%-24s        selected by: %s\n' "" "$(check_regex "$n")"
  done <<<"$(check_names)"
}

build_runner() {
  runner="$logs/prepr.exe"
  go build -C backend/cli -buildvcs=false -o "$runner" ./internal/prepr </dev/null
}

# A foreground command delays Bash's traps until it exits. Wait on a coprocess
# instead. Its stdin is a private cancellation pipe, never the caller's stdin.
# Keep stdout on the original file (fd 3), not the unread coprocess pipe.
supervise() {
  local pid fd interrupted=0 rc=0
  : >"$logs/skip" || return
  rm -f "$logs/done" || return
  coproc { exec "$runner" "$BASH" hack/pre-pr.sh --exec-one "$1" "$logs/skip" "$logs/done" >&3; }
  pid=$!
  # shellcheck disable=SC2034 # read by the trap, which closes the private cancellation pipe
  fd=${COPROC[1]}
  trap 'exec {fd}>&-; wait "$pid" || :; interrupted=1' INT TERM HUP
  wait "$pid" || rc=$?
  trap - INT TERM HUP
  if [ "$interrupted" = 1 ]; then return 130; fi
  # A child can end before the check completes even when wait reports success.
  if [ "$rc" = 0 ] && [ ! -e "$logs/done" ] && [ ! -s "$logs/skip" ]; then
    echo "check exited before recording completion" >&2
    return 1
  fi
  return "$rc"
} 3>&1

# Internal: run one check's commands in a fresh bash, so set -e applies inside them (a
# function invoked under `||` or `if` would run with -e silently off).
run_one() { # <name> <skip reason file> <completion file>
  local fn="run_${1//-/_}" needs=() shim
  CHANGED="${PREPR_CHANGED:-}"
  declare -F "$fn" >/dev/null || { echo "no such check: $1" >&2; exit 2; }
  # Windows Python reads files as cp1252 by default; CI (Linux) is UTF-8. Make the guards agree.
  export PYTHONUTF8=1
  read -ra needs <<<"$(check_field "$1" 3)"
  unmet "${needs[@]}" >"$2"
  if [ -s "$2" ]; then return 0; fi
  case " ${needs[*]} " in
    *" python3 "* | *" yaml "*)
      # Some guards exec python3. A shell function alone does not reach them.
      if [ "$PYTHON" != "$(type -P python3 || :)" ]; then
        shim="$(dirname "$2")"
        printf '%s\n' '#!/usr/bin/env bash' 'exec "$PYTHON" "$@"' >"$shim/python3"
        chmod +x "$shim/python3"
        export PATH="$shim:$PATH"
      fi ;;
  esac
  "$fn"
  : >"$3"
}

hint_for() { # <log>: one line of help for the failures that are about the machine, not the change
  if grep -Eq 'GOPROXY=off|module lookup disabled|missing go\.sum entry' "$1"; then
    echo "      hint: the Go module cache is missing a dependency. Locally: go mod download in the"
    echo "            module named above. Under mcp-gate: warm_modules for that module, then re-run."
  fi
}

main() {
  local all=0 select_only=0 only="" base="${DC_PREPR_BASE:-origin/main}" require_all=0 logs runner rc
  while [ $# -gt 0 ]; do
    case "$1" in
      --all) all=1 ;;
      --only) [ $# -ge 2 ] || usage; only="$2"; shift ;;
      --only=*) only="${1#--only=}" ;;
      --base) [ $# -ge 2 ] || usage; base="$2"; shift ;;
      --base=*) base="${1#--base=}" ;;
      --require-all) require_all=1 ;;
      --select) select_only=1 ;;
      --selection-test) selection_test; exit $? ;;
      --list) list_checks; exit 0 ;;
      --self-test) self_test; exit $? ;;
      --exec-one) shift; run_one "$@"; exit $? ;;
      --run-one)
        [ $# -ge 2 ] || usage
        logs="$(mktemp -d)"
        # shellcheck disable=SC2064
        trap "rm -rf '$logs'" EXIT
        build_runner
        rc=0
        supervise "$2" || rc=$?
        if [ "$rc" = 124 ]; then echo "FAIL  $2 (TIMED OUT after ${DC_PREPR_TIMEOUT-10m})" >&2
        elif [ "$rc" != 0 ]; then echo "FAIL  $2 (exit $rc)" >&2
        elif [ -s "$logs/skip" ]; then echo "SKIP  $2 NOT verified here: $(<"$logs/skip")"
        fi
        exit "$rc" ;;
      -h | --help) usage ;;
      *) echo "unknown argument: $1" >&2; usage ;;
    esac
    shift
  done

  local n selected=()
  if [ -n "$only" ]; then
    local o
    for o in ${only//,/ }; do
      grep -qx -- "$o" <<<"$(check_names)" || { echo "unknown check: $o (see --list)" >&2; exit 2; }
      selected+=("$o")
    done
  elif [ "$all" = 1 ]; then
    while IFS= read -r n; do selected+=("$n"); done <<<"$(check_names)"
  else
    if CHANGED="$(collect_changed "$base")"; then
      if [ -z "$CHANGED" ]; then
        echo "pre-pr: nothing changed against $base -- no check selected (use --all to run them anyway)"
        exit 0
      fi
      echo "pre-pr: $(wc -l <<<"$CHANGED" | tr -d ' ') changed file(s) against $base"
      while IFS= read -r n; do
        if changed "$(check_regex "$n")"; then selected+=("$n"); fi
      done <<<"$(check_names)"
    else
      echo "pre-pr: cannot ask git what changed against $base (no git metadata, or no such ref)"
      # Every check, but not the guards' own --self-tests: those can only be broken by an
      # edit to the guard, CI runs them regardless, and the slowest copies the backend tree
      # once per planted case (tens of minutes on a container bind mount).
      echo "pre-pr: running EVERY check instead (guard --self-tests only under --all)"
      while IFS= read -r n; do selected+=("$n"); done <<<"$(check_names)"
    fi
  fi
  if [ "$select_only" = 1 ]; then # what the diff selects, one name per line, and nothing is run
    [ "${#selected[@]}" -eq 0 ] || printf '%s\n' "${selected[@]}"
    exit 0
  fi
  export PREPR_ALL="$all" PREPR_CHANGED="$CHANGED"

  local passed=() failed=() skipped=() total
  total="$(check_names | wc -l | tr -d ' ')"
  logs="$(mktemp -d)"
  export PREPR_NOTES="$logs/notes" # a check's partial skips, printed under its PASS/FAIL line
  : >"$PREPR_NOTES"
  # shellcheck disable=SC2064 # expand now: the path is fixed
  trap "rm -rf '$logs'" EXIT
  [ "${#selected[@]}" -gt 0 ] || { echo "pre-pr: no check selected by this diff ($total available; --all runs them)"; exit 0; }

  build_runner
  local start log detail
  for n in "${selected[@]}"; do
    log="$logs/$n.log"
    start=$SECONDS
    rc=0
    supervise "$n" >"$log" 2>&1 || rc=$?
    if [ "$rc" = 0 ] && [ -s "$logs/skip" ]; then
      printf 'SKIP  %-24s NOT verified here: %s\n' "$n" "$(<"$logs/skip")"
      skipped+=("$n")
    elif [ "$rc" = 0 ]; then
      printf 'PASS  %-24s (%ss)\n' "$n" "$((SECONDS - start))"
      passed+=("$n")
    else
      detail=""
      if [ "$rc" = 124 ]; then detail=', TIMED OUT'; fi
      printf 'FAIL  %-24s (%ss, exit %s%s) -- %s; last 40 lines:\n' "$n" "$((SECONDS - start))" "$rc" "$detail" "$(check_field "$n" 2)"
      tail -n 40 "$log" | sed 's/^/      | /'
      if [ "$n" = apiprobe ]; then
        # Go can print enough output after a failed test to push its name out of the tail.
        sed -n -E 's/^[[:blank:]]*--- FAIL: ([^[:blank:]]+).*/      ! Failed test: \1/p' "$log"
      fi
      hint_for "$log"
      failed+=("$n")
    fi
    if [ -s "$PREPR_NOTES" ]; then
      sed 's/^/      ! /' "$PREPR_NOTES"
      : >"$PREPR_NOTES"
    fi
    if [ "$rc" = 130 ]; then return 130; fi
  done

  echo
  echo "pre-pr: ${#passed[@]} passed, ${#failed[@]} failed, ${#skipped[@]} skipped, $((total - ${#selected[@]})) not selected by this diff"
  [ "${#failed[@]}" -eq 0 ] || echo "pre-pr: FAILED: ${failed[*]}"
  if [ "${#skipped[@]}" -gt 0 ]; then
    echo "pre-pr: SKIPPED (NOT verified -- CI will still run them): ${skipped[*]}"
  fi
  [ "${#failed[@]}" -eq 0 ] || return 1
  if [ "$require_all" = 1 ] && [ "${#skipped[@]}" -gt 0 ]; then
    echo "pre-pr: --require-all: a skipped check fails the run"
    return 1
  fi
  return 0
}

# ---------------------------------------------------------------------------------------
# --self-test: a check is worth nothing until it has been shown to fail. Copy the tree,
# prove the cheap checks PASS on the clean copy (the positive control: a check that fails
# on everything would pass the plants below too), then plant ONE defect per check, alone,
# and require that check -- and only that run -- to go red, naming the check.
# ---------------------------------------------------------------------------------------
# The diff-to-checks selection against a real (throwaway) git tree: a docs-only change, a Go edit
# with no import change, and a Go import change. The first two must not select go-mod-tidy, and
# NONE may fall back to "cannot ask git", which would select every check.
selection_test() {
  local tmp repo bad=0 out entry name path command
  # Entries that nothing else would miss if they were dropped: the check is listed, a file it is
  # about selects it, and its function still runs the command.
  for entry in \
    "f6m-plants|backend/services/device-management/model/api_fleet_operation_drive.go|f6m-pg-controls.py --check-plants" \
    "bulk-roll-rig|backend/services/device-management/model/api_fleet_operation_drive.go|bulk-change-roll-rig.sh selftest" \
    "f6s-build|backend/services/device-management/model/api_fleet_operation_drive.go|f6s-pg-controls.py --self-test" \
    "sharelink-rig|backend/services/dashboard-management/model/share_links.go|sharelink-rig.sh selftest" \
    "replay-rig|backend/tools/migrationdiff/purge_coverage_area_event_management_test.go|replay-rig.sh selftest" \
    "unit-swap-rig|backend/core/unitswap/gate.go|unit-swap-rig.sh selftest" \
    "npm-api|frontend/packages/client/src/index.ts|hack/check-npm-api.sh" \
    "deploy-tests|deploy/helm/devicechain/values.yaml|go test -count=1 -timeout 9m ./..." \
    "cli-documents|backend/services/device-management/graphql/schema.graphql|./bulkchange" \
    "service-scanners|backend/services/event-processing/processor/x.go|TestOnlyKnownFilesCreateJetStreamState"; do
    IFS='|' read -r name path command <<<"$entry"
    if ! grep -qx -- "$name" <<<"$(check_names)"; then echo "selection-test: BAD  check $name is not listed"; bad=1
    elif ! grep -Eq -- "$(check_regex "$name")" <<<"$path"; then echo "selection-test: BAD  $path does not select $name"; bad=1
    elif ! grep -qF -- "$command" <<<"$(declare -f "run_${name//-/_}")"; then echo "selection-test: BAD  $name no longer runs: $command"; bad=1
    else echo "selection-test: ok   $name is selected by $path"; fi
  done
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064 # expand now: the path is fixed
  trap "rm -rf '$tmp'" EXIT
  repo="$tmp/repo"
  mkdir -p "$repo/hack" "$repo/backend/core/x" "$repo/docs"
  cp "$SELF" "$repo/hack/pre-pr.sh"
  printf 'package x\n\nimport (\n\t"fmt"\n)\n\nvar _ = fmt.Sprint\n' >"$repo/backend/core/x/x.go"
  printf '# doc\n' >"$repo/docs/page.md"
  (
    cd "$repo"
    git init -q . && git config user.email t@example.invalid && git config user.name t
    git add -A && git commit -q -m base && git update-ref refs/remotes/origin/main HEAD
  ) || { echo "selection-test: could not build the throwaway repository"; return 1; }
  select_case() { # <label> <expect tidy: yes|no>
    out="$(cd "$repo" && bash hack/pre-pr.sh --select 2>&1)" || { echo "selection-test: BAD  $1: --select failed: $out"; bad=1; return; }
    if grep -q "cannot ask git" <<<"$out"; then echo "selection-test: BAD  $1: fell back to running every check"; bad=1
    elif [ "$2" = yes ] && ! grep -qx go-mod-tidy <<<"$out"; then echo "selection-test: BAD  $1: go-mod-tidy was not selected"; bad=1
    elif [ "$2" = no ] && grep -qx go-mod-tidy <<<"$out"; then echo "selection-test: BAD  $1: go-mod-tidy was selected"; bad=1
    else echo "selection-test: ok   $1 (go-mod-tidy selected: $2)"; fi
  }
  printf '# doc\nmore\n' >"$repo/docs/page.md"
  select_case "a docs-only change" no
  git -C "$repo" checkout -q -- docs/page.md
  printf 'package x\n\nimport (\n\t"fmt"\n)\n\nvar _ = fmt.Sprint\n\nvar y = 1\n' >"$repo/backend/core/x/x.go"
  select_case "a Go edit with no import change" no
  printf 'package x\n\nimport (\n\t"fmt"\n\t"os"\n)\n\nvar _ = fmt.Sprint\nvar _ = os.Args\n' >"$repo/backend/core/x/x.go"
  select_case "a Go import change" yes
  [ "$bad" = 0 ] || { echo "selection-test FAILED"; return 1; }
  echo "selection-test passed"
}

self_test() {
  local tmp copy bad=0
  (cd backend/cli && go test -count=1 -timeout 1m ./internal/prepr)
  (selection_test) || bad=1
  tmp="$(mktemp -d)"
  # shellcheck disable=SC2064 # expand now: the path is fixed
  trap "rm -rf '$tmp'" EXIT
  copy="$tmp/repo"
  mkdir -p "$copy"
  echo "self-test: copying the working tree to $copy"
  if git rev-parse --git-dir >/dev/null 2>&1; then
    git ls-files -z --cached --others --exclude-standard \
      | tar --null --ignore-failed-read -cf - -T - 2>/dev/null | tar -xf - -C "$copy"
  else
    tar --exclude=./.git --exclude=node_modules -cf - . | tar -xf - -C "$copy"
  fi
  # The copy has no .git, so it must not find an enclosing repository either.
  export GIT_CEILING_DIRECTORIES="$tmp"

  local cheap=(inline-id-conditions bare-table raw-sql raw-joins core-repo-scanners docsgql
    published-sdl release-notes docs-adr-refs docs-locale-parity helm)
  local runnable=() n why
  for n in "${cheap[@]}"; do
    # shellcheck disable=SC2046
    why="$(unmet $(check_field "$n" 3))"
    if [ -n "$why" ]; then
      echo "self-test: SKIP $n -- $why (its negative control does not run here)"
    else
      runnable+=("$n")
    fi
  done
  [ "${#runnable[@]}" -gt 0 ] || { echo "self-test FAILED: no check is runnable here"; return 1; }
  local list
  list="$(IFS=,; echo "${runnable[*]}")"

  # Positive control.
  local out rc=0
  out="$(bash "$copy/hack/pre-pr.sh" --only "$list" 2>&1)" || rc=$?
  if [ "$rc" != 0 ]; then
    echo "self-test FAILED: the clean copy does not pass ($list):"
    echo "$out" | sed 's/^/  | /'
    return 1
  fi
  echo "self-test: ok   clean copy passes: $list"

  local pkg="$copy/backend/services/ai-inference/model"
  local gofile="$pkg/prepr_planted.go"
  local hdr='// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model
'
  # plant <check> <description> <file> <content> [append]: write (or append), expect red, undo.
  plant() {
    local check="$1" what="$2" file="$3" content="$4" mode="${5:-new}" saved="" prc=0 pout
    case " ${runnable[*]} " in *" $check "*) ;; *) return 0 ;; esac
    if [ "$mode" = append ]; then
      saved="$tmp/saved"
      cp "$file" "$saved"
      printf '%s\n' "$content" >>"$file"
    else
      mkdir -p "$(dirname "$file")"
      printf '%s\n' "$content" >"$file"
    fi
    pout="$(bash "$copy/hack/pre-pr.sh" --only "$check" 2>&1)" || prc=$?
    if [ "$mode" = append ]; then cp "$saved" "$file"; else rm -f "$file"; fi
    if [ "$prc" = 0 ]; then
      echo "self-test: BAD  $check stayed green on: $what"
      bad=1
    elif ! grep -Eq "^FAIL +$check " <<<"$pout"; then
      echo "self-test: BAD  $check exited $prc on '$what' without reporting FAIL for it:"
      echo "$pout" | tail -n 15 | sed 's/^/  | /'
      bad=1
    else
      echo "self-test: ok   $check goes red on: $what"
    fi
  }

  plant inline-id-conditions "a bare value passed to Where" "$gofile" "$hdr
import \"gorm.io/gorm\"

func prePrPlanted(db *gorm.DB, ids []uint, out *[]AIProvider) error { return db.Where(ids).Find(out).Error }"

  plant bare-table "a statement naming its table as a string" "$gofile" "$hdr
import \"gorm.io/gorm\"

func prePrPlanted(db *gorm.DB, out *[]AIProvider) error { return db.Table(\"devices\").Find(out).Error }"

  plant raw-sql "raw SQL over a tenant-scoped table" "$gofile" "$hdr
import \"gorm.io/gorm\"

func prePrPlanted(db *gorm.DB) error { return db.Exec(\"DELETE FROM devices WHERE token = ?\", \"x\").Error }"

  plant raw-joins "a join with no tenant equality" "$gofile" "$hdr
import \"gorm.io/gorm\"

func prePrPlanted(db *gorm.DB) *gorm.DB { return db.Joins(\"JOIN devices d ON d.id = x.device_id\") }"

  plant core-repo-scanners "an undeclared core.WithSystemContext" "$gofile" "$hdr
import (
	\"context\"

	\"github.com/devicechain-io/dc-microservice/core\"
)

func prePrPlanted(ctx context.Context) context.Context { return core.WithSystemContext(ctx) }"

  local sdl="$copy/backend/services/device-state/graphql/schema.graphql"
  plant docsgql "an undescribed type in a served schema" "$sdl" '
type PrePrPlanted {
  planted: Int
}' append

  plant published-sdl "a served schema edited without regenerating the published SDL" "$sdl" '
"""Planted by hack/pre-pr.sh --self-test."""
type PrePrPlanted {
  """Planted."""
  planted: Int
}' append

  plant release-notes "a fragment with only one locale" "$copy/docs/release-notes/unreleased/prepr-planted.md" '---
section: whats-new
---

## en

- Planted by hack/pre-pr.sh --self-test.'

  local page
  page="$(find "$copy/docs/docs" -name '*.md' | sort)"
  page="${page%%$'\n'*}"
  plant docs-adr-refs "an ADR citation in a published page" "$page" '
This is secured at the broker (ADR-025).' append

  plant docs-locale-parity "an English page with no translations" "$copy/docs/docs/prepr-planted.md" '# Planted

Planted by hack/pre-pr.sh --self-test.'

  plant helm "a template that cannot render" "$copy/deploy/helm/devicechain/templates/prepr-planted.yaml" \
    '{{ .Values.prePrPlanted.nope.nope }}'

  # The selection itself: a docs-only diff must not select a Go check, a Go change must.
  local re
  re="$(check_regex core-repo-scanners)"
  if grep -Eq -- "$re" <<<"docs/docs/intro.md"; then
    echo "self-test: BAD  a docs page selects core-repo-scanners"; bad=1
  elif ! grep -Eq -- "$re" <<<"backend/services/ai-inference/model/api.go"; then
    echo "self-test: BAD  a services Go file does not select core-repo-scanners"; bad=1
  else
    echo "self-test: ok   selection: a docs page skips the Go scanners, a Go file selects them"
  fi

  # A golden schema is read by rdbguard's own tests, which no script of theirs runs.
  re="$(check_regex rdbguard-golden)"
  if ! grep -Eq -- "$re" <<<"backend/tools/migrationdiff/golden/update-management.sql"; then
    echo "self-test: BAD  a golden schema does not select rdbguard-golden"; bad=1
  elif grep -Eq -- "$re" <<<"docs/docs/intro.md"; then
    echo "self-test: BAD  a docs page selects rdbguard-golden"; bad=1
  else
    echo "self-test: ok   selection: a golden schema selects the rdbguard tests"
  fi

  [ "$bad" = 0 ] || { echo "self-test FAILED"; return 1; }
  echo "self-test passed: ${#runnable[@]} checks green on the clean copy, each red on its own planted defect"
}

main "$@"
