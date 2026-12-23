#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Owns, and guards, the rule that decides whether a pull request runs the upgrade drill.
#
# `.github/workflows/upgrade-gate.yml` runs the drill on a pull request only when that
# PR touches something which can change what an existing instance holds or how it is
# read. The dominant entry in that list is migrations: they are the direct cause of the
# class the drill exists to find.
#
# 🔴 THE LIST LIVES HERE, NOT IN THE WORKFLOW'S `on: paths:`, AND THAT IS THE POINT.
# The drill has to be a REQUIRED check to be worth anything — a red gate nobody is
# obliged to look at is discipline wearing a gate's clothes — and a required check that
# never reports leaves every unrelated pull request pending forever. So the workflow
# fires on every PR and this script decides, inside the run, whether the drill is
# warranted. One list, read by both the completeness check and the decision, because
# the alternative is two lists and a promise that they agree.
#
# 🔴 A LIST THAT STOPS MATCHING IS SILENT, AND SILENT IN THE WORST DIRECTION. Nothing
# fails. The PR goes green, the drill simply does not appear, and "the upgrade drill did
# not object" reads exactly like "the upgrade drill passed" to everyone including the
# person who merges it. That is the same shape of defect the drill was built to catch —
# an unchecked claim that reads as a checked one — so the list does not get to be an
# unchecked claim itself.
#
# Three claims are checked, and they are deliberately of different kinds:
#
#   1. COMPLETENESS. Every migration and baseline file in the tree is matched by at
#      least one pattern. This is the one set that can be enumerated without judgement;
#      the rest of the list (served schemas, models, the chart) is a coverage judgement
#      and is not second-guessed here.
#   2. SHAPE. The workflow still has a `pull_request` trigger, and that trigger declares
#      NO `paths:`/`paths-ignore:`. A filter reintroduced up there would AND with the
#      decision below, invisibly, and the decision would never see the files it filtered
#      out. Only scope may call the baseline picker, so all drills share its selection.
#   3. THE DECISION ITSELF (`--match-pr-files`), which is what the workflow calls.
#
# The most likely way claim 1 fires: a NEW functional area lands, with its schema under
# a directory shape the patterns do not reach. That area's migrations would then never
# trigger the drill, and nobody would learn it from a green PR.
#
# Usage:
#   hack/check-upgrade-gate-paths.sh                  # claims 1 and 2
#   hack/check-upgrade-gate-paths.sh --match-pr-files # gh api --paginate --slurp on stdin
#   hack/check-upgrade-gate-paths.sh --match-changed  # paths on stdin -> run=true|false
#   hack/check-upgrade-gate-paths.sh --match-merge-group HEAD MAINREF # everything in the group not on main
#   hack/check-upgrade-gate-paths.sh --self-test      # prove all three can fail

set -euo pipefail

cd "$(git rev-parse --show-toplevel)"

WORKFLOW=".github/workflows/upgrade-gate.yml"

# ---------------------------------------------------------------------------
# GATE_PATHS — the single source of truth for "can this change what an instance holds?"
# ---------------------------------------------------------------------------
# Priced rather than guessed: over the sixty merged commits before 2026-08-27 these
# patterns fire on twenty-five of them, and the drill costs about eight minutes on a
# runner. What the list has to cover is anything that can change what an existing
# instance holds or how it is read:
#
#   - migrations and baselines, the direct cause;
#   - a served schema, because the drill's read-backs select named fields;
#   - `model_*.go`, because a stored shape can move with NO migration at all — that is
#     3 of the 25, and it is the class the geofence-archive defect belonged to;
#   - apiprobe and the rig, so a change to the instrument is measured by the instrument;
#   - the chart, because it renders what an instance runs, and a chart change is what
#     broke the upgrade procedure in v0.11.0;
#   - core messaging and stream declarations, because the first new pod reconciles
#     them against the live broker's streams and consumers, and a refusal there is a
#     crash-loop at upgrade with no migration anywhere in the diff;
#   - 🔴 THE UPGRADE VERB ITSELF, which this list did not cover for one whole release.
#     The documented upgrade used to be a `helm upgrade`, so watching the chart watched
#     the procedure. It is now `dcctl upgrade`, which composes the release's values,
#     reads back every credential the instance runs on, writes the instance
#     configuration document, re-issues the broker's certificate and reconciles the
#     root-key escrow — and NONE of that lives in the chart. Measured, not assumed: the
#     release that built all of it changed only files under `backend/cli/bootstrap/`,
#     and this decider answered `run=false` for that changeset. The drill that exists
#     to validate upgrades did not watch the code that performs one.
#     🔑 The general shape, and it is this project's most expensive: a gate keeps
#     watching where the risk USED to be. When a procedure moves, move its gate.
#   - THIS FILE, because it now decides whether the drill runs at all. A change to the
#     decider that quietly narrowed the decision would otherwise be the one change the
#     drill never sees.
#
# 🔴 THREE ANSWERS, NOT TWO, AND THE THIRD IS WHY THE LIST CAN BE SHORT. Every changed
# file is classified as one of:
#   GATE        it matches GATE_PATHS and not GATE_EXCLUDE  -> the drill runs;
#   KNOWN       it is inside a workspace module (go.work), or matches NOT_UPGRADE
#                                                            -> no reason to run;
#   UNKNOWN     anything else: outside every module and on no list -> the drill RUNS.
# The list used to be the only answer, so a path nobody had thought about (a new top-level
# tree, VERSION, .ko.yaml) answered `run=false` by default. Now only code the workspace
# declares, or a tree written down as not reaching the drill, can be skipped; everything
# unrecognised is assumed to matter. The module list is read from go.work, and an unreadable
# go.work makes every unlisted path UNKNOWN, so that failure runs the drill too.
#
# Re-derived 2026-11-16 from what the drill builds and runs (deploy/local/build-images.sh
# builds every service, the operator, the broker and the console; dcctl and apiprobe are
# built from the tree; the rig sources hack/), adding dependency versions, the operator,
# configuration, KV and broker-auth declarations, secrets, schema packages, the install verb
# and all of hack/ — and dropping test files and fixtures, which no drill compiles. Replayed
# over the 80 merged commits before 2026-11-17, see the pull request that made the change.
#
# Syntax is GitHub's filter language, kept rather than switched to globs, so that the
# list stays copy-pasteable back into an `on: paths:` block if this design is ever
# reversed — and so `**` keeps meaning "crosses directories" while `*` does not.
GATE_PATHS=(
  # --- What an instance HOLDS -------------------------------------------------------
  # Migrations and baselines, the direct cause. Wherever an area keeps them (most in a
  # schema package, some in model).
  'backend/**/migration*.go'
  'backend/**/baseline*.go'
  # The rest of a schema package: seeds and snapshot structs whose file names are not
  # migration*/baseline*. A seed edit moves what a fresh row holds and passes
  # `migration-diff.sh verify`, which captures no rows; only a read-back sees it.
  'backend/services/*/schema/**'
  # A stored shape can move with NO migration at all — the geofence-archive class.
  'backend/services/*/model/model_*.go'
  # A service's wire contract (device-management/contract): the fact and request shapes
  # other services decode, moved out of model/model_*.go with their tags intact. A tag edit
  # here moves bytes old pods still read mid-upgrade.
  'backend/services/*/contract/**'
  # A model package carved into sub-packages (device-management's model/identity): the
  # entities that move there are stored shapes exactly as model_*.go's are. Matched one level
  # down, which also takes the code moved beside them; running the drill is the safe error.
  'backend/services/*/model/*/*.go'
  # The migration runner and the tenant-scope callback every read goes through.
  'backend/core/rdb/**'
  # Envelope-encrypted secrets are stored rows sealed under the instance root key, and
  # dcctl upgrade reconciles the root-key escrow (core/secrets/escrow): a change to
  # either can leave a stored secret that no longer opens after the upgrade.
  'backend/core/secrets/**'
  # --- How it is READ back ------------------------------------------------------------
  # A served schema, because the drill's read-backs select named fields.
  'backend/services/*/graphql/**'
  # apiprobe seeds and reads; a change to the instrument is measured by the instrument.
  'backend/tools/apiprobe/**'
  # --- What the first NEW pod does to a LIVE instance ----------------------------------
  # Core messaging and stream/KV declarations: the first new pod reconciles them against
  # the live broker's streams, consumers and buckets, and a declaration the running
  # broker refuses — or a consumer config it will not update in place — crash-loops that
  # pod at upgrade with no migration anywhere in the diff.
  'backend/core/streams/**'
  'backend/core/messaging/**'
  'backend/core/kv/**'
  # The broker accounts and credentials. The drill checks that the shared broker login
  # is kept by the first upgrade and retired by the second, which is natsauth's output.
  'backend/core/natsauth/**'
  # Configuration. An old pod and a new one read the SAME instance configuration
  # document during a rolling upgrade, so a new key, a changed default or a stricter
  # parse here is what crash-loops the pods the upgrade has not reached yet — the
  # failure the upgrade drill caught in a release-candidate drill (a defaulted new
  # config key plus an unconditional stream subject).
  'backend/core/config/**'
  'backend/services/*/config/**'
  # The message wire between old and new pods while both run.
  'backend/proto/**'
  'backend/services/*/proto/**'
  # Dependency versions: one go.work resolves one version of each dependency for every
  # image the drill builds (the database driver, the NATS client, the ORM), so a bump in
  # any go.mod can change how every service reads and writes an existing instance.
  'go.work'
  'go.work.sum'
  '**/go.mod'
  '**/go.sum'
  # The base image every ko-built image the drill runs is built on.
  '.ko.yaml'
  # --- The upgrade PROCEDURE --------------------------------------------------------
  # 🔴 THE UPGRADE VERB ITSELF, which this list did not cover for one whole release
  # (see the header). `dcctl upgrade` composes the release's values, reads back every
  # credential, writes the instance configuration document, re-issues the broker's
  # certificate and reconciles the root-key escrow. These are the packages it compiles
  # outside core: bootstrap and the two it imports, plus the three verbs.
  'backend/cli/bootstrap/**'
  'backend/cli/dcdir/**'
  'backend/cli/operator/**'
  'backend/cli/cmd/upgrade.go'
  'backend/cli/cmd/install.go'
  'backend/cli/cmd/bootstrap.go'
  # The operator: its image is built from this tree and the drill requires it to be
  # running the version the services were upgraded to; dcctl also compiles its API
  # types, manifests and functional-area table (k8s/api, apply, config, functionalarea).
  'backend/k8s/**'
  # The broker the drill restarts during the upgrade (dc-nats-server, built from this tree
  # with its own main) and the broker administrator the chart runs as its pre-upgrade hook
  # Job (dc-broker-admin). Either failing to start, or reconciling accounts differently, is
  # an upgrade failure with no service code in the diff.
  'backend/broker/**'
  'backend/admin/**'
  # The deploy module: the chart (it renders what an instance runs, and a chart change is
  # what broke the upgrade procedure in v0.11.0), the OpenTofu roots the chart is applied
  # on top of, the image build the drill runs (deploy/local/build-images.sh) and the
  # operand image it loads (deploy/images/).
  'deploy/**'
  # --- The instrument -------------------------------------------------------------------
  # Every script the drill or its workflow runs, sources or reads lives under hack/:
  # the rig, the baseline policy that decides WHICH drill runs, the stub identity
  # provider, the tofu-root discovery, the image-pin and pull helpers, and THIS FILE,
  # which decides whether the drill runs at all. A textual reference walk from the
  # workflow reaches forty of them, mostly through comments, so a hand list of the
  # "real" ones would be a judgement nobody can check. All of hack/ runs it instead.
  'hack/**'
  'backend/tools/drdrill/cmd/upgradeverdict/**'
  '.github/workflows/upgrade-gate.yml'
  '.github/actions/download-artifact-retry/**'
  '.github/actions/docker-mirror/**'
  # The drill's OpenTofu: the action that installs it, and the Dockerfile that is the one place its
  # version and SHA-256 are pinned (the action reads both from there).
  '.github/actions/setup-tofu/**'
  'backend/fleet/tofurun/image/Dockerfile'
)

# Inside the paths above, files that can never reach a drill: the drill compiles no test
# and reads no fixture (it builds images, dcctl and apiprobe, and none of their non-test
# code embeds a testdata file — checked when this list was written).
GATE_EXCLUDE=(
  'backend/**/*_test.go'
  'backend/**/testdata/**'
)

# Outside every workspace module, the trees that are KNOWN not to reach the drill. Any
# other path outside the modules RUNS it: an unrecognised file is assumed to matter
# (VERSION, a new top-level directory) rather than assumed not to.
#   docs, docs-drafts, branding, *.md, LICENSE...: prose and assets nothing builds into
#     an image the drill runs.
#   frontend: the drill does build the console image, but it serves static files; its
#     build is the frontend CI job's to fail, and nothing it holds survives an upgrade.
#   sdks, demos, examples, _legacy: not built by the drill.
#   backend/testdata: test fixtures (see GATE_EXCLUDE).
#   .github/** other than this gate's workflow: other workflows, templates and
#     dependabot config; the drill runs none of them.
NOT_UPGRADE=(
  'docs/**'
  'docs-drafts/**'
  'branding/**'
  'frontend/**'
  'sdks/**'
  'demos/**'
  'examples/**'
  '_legacy/**'
  'backend/testdata/**'
  '.github/**'
  '*.md'
  'LICENSE'
  'NOTICE'
  '.gitignore'
  '.gitattributes'
  'global.json'
  'widget-translations-added.txt'
)

usage() {
  echo "usage: $0 [--match-changed | --match-pr-files | --match-merge-group HEAD MAINREF | --self-test]" >&2
  exit 2
}

# ---------------------------------------------------------------------------
# matches: does any pattern in $2.. match the path in $1?
# ---------------------------------------------------------------------------
# GitHub's filter language is not fnmatch: `**` crosses directory separators and `*`
# does not. Translating to a regex is the only way to say that, and it is why this is
# python rather than a `case` statement.
matches() {
  python3 -I - "$@" <<'PY'
import re, sys
path, pats = sys.argv[1], sys.argv[2:]
def to_re(p):
    out, i = "", 0
    while i < len(p):
        if p[i:i+3] == "**/": out += "(?:.*/)?"; i += 3
        elif p[i:i+2] == "**": out += ".*"; i += 2
        elif p[i] == "*":    out += "[^/]*"; i += 1
        else:                out += re.escape(p[i]); i += 1
    return re.compile("^" + out + "$")
sys.exit(0 if any(to_re(p).match(path) for p in pats) else 1)
PY
}

# ---------------------------------------------------------------------------
# CLAIM 1 — completeness: every migration/baseline file must be matched.
# ---------------------------------------------------------------------------
# `_legacy/` is excluded because it is the archived pre-migration tree: not in the
# workspace, not built, and explicitly not maintained. Including it would make this
# check fail forever on files nobody is allowed to touch.
check_completeness() {
  local pats=("$@") f rc=0 checked=0

  if [ "${#pats[@]}" -eq 0 ]; then
    echo "::error::the pattern list is empty, so nothing would ever trigger the upgrade drill"
    return 1
  fi

  while read -r f; do
    checked=$((checked + 1))
    if ! matches "$f" "${pats[@]}"; then
      echo "::error file=${f}::not matched by any pattern in GATE_PATHS, so a PR touching it would NOT run the upgrade drill"
      rc=1
    fi
  done < <(git ls-files | grep -E '(^|/)(migration[^/]*|baseline[^/]*)\.go$' | grep -v '_test\.go$' | grep -v '^_legacy/')

  # 🔴 ZERO FILES CHECKED IS A FAILURE, NOT A PASS. If the enumeration above ever
  # returns nothing — a rename, a moved tree, a grep that stopped matching — every
  # file trivially passes and this script reports success having examined nothing.
  # That is precisely the vacuous green it exists to prevent elsewhere.
  if [ "$checked" -eq 0 ]; then
    echo "::error::found no migration or baseline files to check; this script examined nothing and its pass would mean nothing"
    return 1
  fi

  [ "$rc" -eq 0 ] && echo "GATE_PATHS covers all ${checked} migration/baseline files (${#pats[@]} patterns)"
  return "$rc"
}

# ---------------------------------------------------------------------------
# CLAIM 2 — shape: the workflow fires on every PR, and filters none of them away.
# ---------------------------------------------------------------------------
# Read with python's YAML parser rather than by grepping: the trigger sits in a block
# that also carries `branches:`, and a text scrape cannot tell those two lists apart.
check_workflow_shape() {
  local workflow="$1" verdict
  verdict="$(python3 -I - "$workflow" <<'PY'
import re, sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
# `on:` parses as the boolean True in YAML 1.1, which is a trap worth naming: the key
# is not the string "on" and a doc["on"] lookup returns nothing at all.
triggers = doc.get(True, doc.get("on", {})) or {}
if "pull_request" not in triggers:
    print("no-trigger"); raise SystemExit
pr = triggers.get("pull_request") or {}
if not {"opened", "synchronize", "reopened", "ready_for_review"}.issubset(pr.get("types") or []):
    print("missing-pr-types"); raise SystemExit
if "checks_requested" not in (triggers.get("merge_group") or {}).get("types", []):
    print("missing-merge-group"); raise SystemExit
bad = [k for k in ("paths", "paths-ignore") if k in pr]
if bad:
    print("filtered:" + ",".join(bad)); raise SystemExit
# --check-crd validates an already selected tag and does not pick a baseline.
picker = re.compile(r"""pick-upgrade-baseline\.sh\b(?!['"]?[ \t]+--check-crd(?:[ \t]|$))""")
for name, job in doc["jobs"].items():
    if name != "scope" and any(picker.search(step.get("run", "")) for step in job.get("steps", [])):
        print("picker:" + name); raise SystemExit
print("ok")
PY
)"

  case "$verdict" in
    ok)
      echo "${workflow} fires on every pull request and filters none of them away"
      return 0 ;;
    no-trigger)
      echo "::error::${workflow} has no pull_request trigger, so the upgrade drill never runs on a pull request at all"
      return 1 ;;
    filtered:*)
      echo "::error::${workflow}'s pull_request trigger declares ${verdict#filtered:}."
      echo "    That filter ANDs with the decision in this script, invisibly: a file it"
      echo "    excludes never reaches --match-changed, so the drill can be skipped for a"
      echo "    change GATE_PATHS says needs it. The workflow must fire on every PR and"
      echo "    let this script decide. Delete the filter, or move its patterns into"
      echo "    GATE_PATHS if they belong there."
      return 1 ;;
    picker:*)
      echo "::error::${workflow}'s ${verdict#picker:} job calls the baseline picker outside scope."
      return 1 ;;
    *)
      echo "::error::could not read ${workflow}'s triggers (got '${verdict}')"
      return 1 ;;
  esac
}

# ---------------------------------------------------------------------------
# CLAIM 3 — the decision. Paths on stdin, `run=true|false` on stdout.
# ---------------------------------------------------------------------------
# Output goes to stdout in $GITHUB_OUTPUT's own key=value form so the caller can append
# it directly; everything a human reads goes to stderr, so the two cannot be confused.
#
# 🔴 EVERY UNCERTAINTY RESOLVES TO `run=true`. Running the drill when it was not needed
# costs eight minutes. NOT running it when it was needed produces a green pull request
# that was never drilled — which is the exact outcome this whole file exists to prevent,
# and it is indistinguishable from a drill that passed.
match_changed() {
  local verdict
  # One python pass over the whole list, not one interpreter per file: a pull request can
  # touch hundreds of files and this runs on every one of them.
  verdict="$(GATE="$(printf '%s\n' "${GATE_PATHS[@]}")" \
             EXCL="$(printf '%s\n' "${GATE_EXCLUDE[@]}")" \
             INERT="$(printf '%s\n' "${NOT_UPGRADE[@]}")" \
             python3 -I -c '
import json, os, re, sys

def paths():
    if sys.argv[1] == "--match-git":
        entries = sys.stdin.buffer.read().decode("utf-8").split("\0")
        if entries.pop() or any(name.splitlines() != [name] for name in entries):
            sys.exit("::warning::invalid Git path list")
        yield from entries
        return
    if sys.argv[1] != "--match-pr-files":
        yield from (line.strip() for line in sys.stdin)
        return
    pages = json.load(sys.stdin)
    if not isinstance(pages, list) or not all(isinstance(p, list) and p for p in pages):
        sys.exit("::warning::incomplete PR file pages")
    if sum(map(len, pages)) >= 3000:
        sys.exit("::warning::PR file list reached the 3000-file API cap")
    for page in pages:
        for item in page:
            names = [item["filename"]]
            if item["status"] == "renamed" or "previous_filename" in item:
                names.append(item["previous_filename"])
            for name in names:
                if not isinstance(name, str) or not name.strip() or len(name.splitlines()) != 1:
                    sys.exit("::warning::invalid PR filename")
                yield name

def to_re(p):
    out, i = "", 0
    while i < len(p):
        if p[i:i+3] == "**/": out += "(?:.*/)?"; i += 3
        elif p[i:i+2] == "**": out += ".*"; i += 2
        elif p[i] == "*":    out += "[^/]*"; i += 1
        else:                out += re.escape(p[i]); i += 1
    return re.compile("^" + out + "$")

def pats(name):
    return [to_re(x) for x in os.environ[name].splitlines() if x]

gate, excl, inert = pats("GATE"), pats("EXCL"), pats("INERT")
hit = lambda f, ps: any(r.match(f) for r in ps)

# The workspace modules, from go.work: `use ./dir` lines and `use ( ... )` blocks. A go.work
# that cannot be read leaves this EMPTY, which makes every unlisted path "outside every
# module" and therefore unknown, so the failure runs the drill rather than skipping it.
mods = []
try:
    text = re.sub(r"//[^\n]*", "", open("go.work").read())
    for block in re.findall(r"^use\s*\((.*?)\)", text, re.M | re.S):
        mods += block.split()
    mods += re.findall(r"^use\s+([^\s(]+)", text, re.M)
except OSError as e:
    print("::warning::could not read go.work (%s); every unlisted path counts as unknown" % e, file=sys.stderr)
mods = [m[2:] if m.startswith("./") else m for m in mods]
if not mods:
    print("::warning::go.work names no modules; every unlisted path counts as unknown", file=sys.stderr)
inside = lambda f: any(f == m or f.startswith(m + "/") for m in mods)

total, gated, unknown = 0, [], []
for f in paths():
    if not f:
        continue
    total += 1
    if hit(f, gate) and not hit(f, excl):
        gated.append(f)
    elif inside(f) or hit(f, inert):
        pass
    else:
        unknown.append(f)

err = lambda *a: print(*a, file=sys.stderr)
if total == 0:
    err("::warning::no changed files were supplied; running the drill")
    print("run=true"); sys.exit(0)
if gated:
    err("%d of %d changed file(s) can change what an existing instance holds, how it is read, or how it is upgraded:" % (len(gated), total))
    for f in gated: err("    " + f)
if unknown:
    err("%d of %d changed file(s) are outside every workspace module and on no known list; running the drill rather than assuming they cannot matter:" % (len(unknown), total))
    for f in unknown: err("    " + f)
if gated or unknown:
    print("run=true")
else:
    err("None of the %d changed file(s) can change what an existing instance holds or how it is read. Skipping the drill." % total)
    print("run=false")
' "${1:-}")" || {
    # The classifier itself failed: "we do not know", which must not read as "nothing to drill".
    echo "::warning::the path classifier failed; running the drill rather than guessing" >&2
    verdict="run=true"
    drain_stdin
  }
  case "$verdict" in
    run=true|run=false) echo "$verdict" ;;
    *) echo "::warning::the path classifier produced '$verdict'; running the drill rather than guessing" >&2
       drain_stdin
       echo "run=true" ;;
  esac
}

# A classifier that failed may have stopped before reading the file list. Returning with the
# list unread closes the pipe under whatever is still writing it, and under pipefail that
# writer's SIGPIPE ("printf: write error: Broken pipe") fails the caller's pipeline even though
# this function answered run=true. So the fail-safe paths read the rest of the list first.
# A terminal is never read: run by hand with no list piped in, there is nothing to drain.
drain_stdin() {
  [ -t 0 ] || cat >/dev/null 2>&1 || true
}

check() {
  local rc=0
  check_completeness "${GATE_PATHS[@]}" || rc=1
  check_workflow_shape "$WORKFLOW" || rc=1
  return "$rc"
}

# ---------------------------------------------------------------------------
# self-test: each claim must be shown to FAIL, and each must be shown to PASS.
# ---------------------------------------------------------------------------
# The house rule, and it earns its keep here more than most: this script's whole job is
# to notice an absence, and a check for an absence that has never been seen to fire is
# indistinguishable from one that always passes. Each defect is planted ALONE — a
# self-test that plants all of them at once is satisfied by a checker that finds any one.
# A merge group is scoped on EVERYTHING in it that is not on the target branch yet:
# the diff runs from merge-base(<main ref>, <group head>), never from the event's base_sha.
# base_sha is the PREVIOUS QUEUE ENTRY, not main: the queue stacks up to five entries and
# merges a whole batch when its last entry is green, so an inert entry B stacked on a
# gated entry A would see only its own diff, skip the drill, and carry A into main without
# a passing drill. Measured from main, B's group still contains A, so the drill runs.
#
# Why a stale or advancing main is safe. The caller refreshes the main ref right before;
# if it cannot, or the ref does not resolve, or there is no merge base, the drill runs.
# An OLDER main only makes the diff LARGER (more commits count as "not on main yet"), and
# a larger diff can only turn a skip into a run. The reverse race, main advancing to
# include A after this group began, shrinks the diff, but a commit reaches main only
# through a merge group whose own diff (from main at that time) held it, so its drill
# passed on a tree containing it, or it was inert. Either way what main now holds has
# been judged, and the part this group adds on top is still in the diff.
match_merge_group() {
  local head="${1:-}" mainref="${2:-}" base verdict
  if [[ "$head" =~ ^[0-9a-f]{40}$ && -n "$mainref" ]] &&
     git rev-parse --verify --quiet "$mainref^{commit}" >/dev/null &&
     base="$(git merge-base "$mainref" "$head")" && [[ "$base" =~ ^[0-9a-f]{40}$ ]] &&
     verdict="$(git diff --no-renames --ignore-submodules=none --name-only -z "$base" "$head" -- | match_changed --match-git)"; then
    printf '%s\n' "$verdict"
  else
    echo "::warning::could not classify the complete merge group; running the drill" >&2
    echo "run=true"
  fi
}

self_test() {
  local tmp rc out
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN

  # Run the receipt wrapper against a no-op drill. Only the two release
  # runners own receipts, even if a queue shard runs the same command.
  (
    local wrapper="$PWD/hack/stamped-candidate.sh"
    export LC_ALL=C
    cd "$tmp"
    mkdir hack
    printf 'exit 0\n' > hack/upgrade-rig.sh
    # shellcheck disable=SC2329 # invoked by the exported-function child shell
    git() { echo "$GITHUB_SHA"; }
    export -f git
    export GITHUB_SHA=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa GITHUB_RUN_ID=11 GITHUB_RUN_ATTEMPT=2
    export GITHUB_REF_NAME=v2.0.0-rc.1 RUNNER_TEMP="$tmp" DC_UPGRADE_CANDIDATE=1
    for job in drill claims; do
      GITHUB_JOB="$job" bash "$wrapper" upgrade roll upgrade
    done
    GITHUB_JOB=claims bash "$wrapper" upgrade claims claims
    GITHUB_JOB=claims bash "$wrapper" upgrade claims-complete ranwhat
    for job in attributes bulkchange claims_cd claims_store; do
      DC_UPGRADE_CANDIDATE=0 GITHUB_JOB="$job" bash "$wrapper" upgrade claims claims
      if GITHUB_JOB="$job" bash "$wrapper" upgrade roll upgrade 2>/dev/null; then
        echo "queue shard $job admitted to release layout"; exit 1
      fi
    done
    [[ "$(printf '%s\n' rc-receipts/*.receipt | sed 's|rc-receipts/||')" == $'upgrade-claims-complete.receipt\nupgrade-claims.receipt\nupgrade-roll.receipt' ]]
  )

  # --- claim 1: completeness -------------------------------------------------
  local without_migrations=()
  for p in "${GATE_PATHS[@]}"; do
    [ "$p" = 'backend/**/migration*.go' ] || without_migrations+=("$p")
  done
  rc=0; check_completeness "${without_migrations[@]}" >/dev/null 2>&1 || rc=$?
  [ "$rc" -ne 0 ] || { echo "SELF-TEST FAILED: a list with no migration pattern was accepted" >&2; return 1; }
  echo "    a list that lost its migration pattern is REFUSED"

  rc=0; check_completeness >/dev/null 2>&1 || rc=$?
  [ "$rc" -ne 0 ] || { echo "SELF-TEST FAILED: an empty pattern list was accepted" >&2; return 1; }
  echo "    an empty pattern list is REFUSED"

  # THE COUNTERWEIGHT. Refusing everything would pass both cases above while being
  # completely broken, so the real list must still be accepted.
  rc=0; check_completeness "${GATE_PATHS[@]}" >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 0 ] || { echo "SELF-TEST FAILED: the real pattern list was refused (exit $rc)" >&2; return 1; }
  echo "    the real pattern list is ACCEPTED"

  # --- claim 2: workflow shape ----------------------------------------------
  python3 -I - "$WORKFLOW" "$tmp/notrigger.yml" <<'PY'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
key = True if True in doc else "on"
doc[key].pop("pull_request", None)
yaml.safe_dump(doc, open(sys.argv[2], "w"))
PY
  rc=0; check_workflow_shape "$tmp/notrigger.yml" >/dev/null 2>&1 || rc=$?
  [ "$rc" -ne 0 ] || { echo "SELF-TEST FAILED: a workflow with no pull_request trigger was accepted" >&2; return 1; }
  echo "    a workflow with no pull_request trigger is REFUSED"

  # The regression this design introduces the possibility of, so it is planted here
  # before anyone can introduce it for real.
  python3 -I - "$WORKFLOW" "$tmp/refiltered.yml" <<'PY'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
key = True if True in doc else "on"
doc[key]["pull_request"]["paths"] = ["backend/**/migration*.go"]
yaml.safe_dump(doc, open(sys.argv[2], "w"))
PY
  rc=0; check_workflow_shape "$tmp/refiltered.yml" >/dev/null 2>&1 || rc=$?
  [ "$rc" -ne 0 ] || { echo "SELF-TEST FAILED: a reintroduced paths: filter was accepted" >&2; return 1; }
  echo "    a reintroduced paths: filter is REFUSED"

  rc=0; check_workflow_shape "$WORKFLOW" >/dev/null 2>&1 || rc=$?
  [ "$rc" -eq 0 ] || { echo "SELF-TEST FAILED: the real workflow was refused (exit $rc)" >&2; return 1; }
  echo "    the real workflow is ACCEPTED"

  sed 's/ready_for_review/edited/' "$WORKFLOW" > "$tmp/noready.yml"
  if check_workflow_shape "$tmp/noready.yml" >/dev/null; then
    echo "FAIL: accepted a workflow that never wakes up on ready_for_review"; exit 1
  fi

  python3 -I - "$WORKFLOW" "$tmp/repick.yml" <<'PY'
import sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
job = doc["jobs"]["bulkchange"] = dict(doc["jobs"]["bulkchange"])
job["steps"] = [*job["steps"], {"run": "bash hack/pick-upgrade-baseline.sh"}]
yaml.safe_dump(doc, open(sys.argv[2], "w"))
PY
  rc=0; out="$(check_workflow_shape "$tmp/repick.yml")" || rc=$?
  if [[ "$rc" -ne 1 || "$out" != *"bulkchange job calls the baseline picker outside scope." ]]; then
    echo "SELF-TEST FAILED: the planted bulkchange picker was not rejected: $out" >&2
    return 1
  fi
  echo "    a second baseline pick in bulkchange is REFUSED"

  # Exercise the real scope and reporter on the same migration, changing only
  # draft state. No network calls, including on a rerun with stale event data.
  python3 -I - "$WORKFLOW" "$tmp" "$BASH" <<'PY'
import os, pathlib, re, subprocess, sys, yaml
jobs = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))["jobs"]
decide = next(step for step in jobs["scope"]["steps"] if step.get("id") == "decide")
gate = jobs["upgrade-gate"]
queue_jobs = {"target", "claims_cd", "claims_store", "attributes", "bulkchange"}
if gate["if"] != "always()" or set(gate["needs"]) != {"scope", "drill", "claims"} | queue_jobs:
    sys.exit("required check must judge scope and every upgrade runner")
report = gate["steps"][-1]
if report["env"]["NEEDS"] != "${{ toJSON(needs) }}" or "cmd/upgradeverdict/main.go" not in report["run"]:
    sys.exit("reporter must receive the actual direct dependencies")
for runner in sorted(queue_jobs | {"drill", "claims"}):
    condition = "needs.scope.outputs.run == 'true'"
    if runner in queue_jobs:
        condition += " && needs.scope.outputs.layout == 'queue'"
    job = jobs[runner]
    if job["needs"] != "scope" or job["if"] != condition or job["runs-on"] != "ubuntu-latest":
        sys.exit(f"{runner} must start directly after scope on a standard runner when selected")

# Pin where each phase is actually selected. The cluster verdict separately
# requires successful outcomes for the selected phases.
data = "env.DC_UPGRADE_MODE == 'data'"
drill = "github.job == 'drill'"
claims = "startsWith(github.job, 'claims')"
standard = "env.UPGRADE_LAYOUT == 'standard'"
selectors = {
    "seed": f"{drill} || {data}",
    "egress": drill,
    "shadow_seed": f"inputs.candidate && {drill}",
    "shadow_verify": f"inputs.candidate && {drill}",
    "bulkroll": "inputs.candidate",
    **dict.fromkeys(("before", "roll", "logins", "after", "verify_rows"), data),
    **dict.fromkeys(("readsweep", "tablesweep"), f"{data} && ({drill} || {claims})"),
    "claims_phase": f"{claims} && {data}",
    **dict.fromkeys(("controls", "operator", "infra", "oldpods", "executor", "stringmetric"), f"{drill} && {data}"),
    **dict.fromkeys(("review_seed", "attrlock", "attrguard", "reviewroll"),
                    f"{data} && (github.job == 'attributes' || ({drill} && {standard}))"),
    "bulkchange": f"{data} && (github.job == 'bulkchange' || ({drill} && {standard}))",
    **dict.fromkeys(("recreate", "controlverify"), f"{drill} && env.DC_UPGRADE_MODE == 'recreate'"),
    "rig_selftest": f"{drill} || {standard}",
}
by_id = {step.get("id"): step for step in jobs["drill"]["steps"]}
for phase, condition in selectors.items():
    if by_id.get(phase, {}).get("if") != condition:
        sys.exit(f"phase {phase} must run under {condition}")

# 🔴 A STEP'S OWN `env:` IS IN SCOPE WHEN ITS OWN `if:` IS EVALUATED. A step that sets
# UPGRADE_LAYOUT: '' for its command and gates itself on `env.UPGRADE_LAYOUT == 'standard'`
# reads its own empty value, so the gate is false on every job that would have passed it
# (the standard-layout `claims` job skipped rig_selftest and the gate went red). Clear a
# variable inside the command (`env NAME= cmd`), never in the step env, when the step's
# condition reads it.
for name, job in jobs.items():
    for step in job.get("steps", []):
        own = set((step.get("env") or {}).keys())
        read = set(re.findall(r"\benv\.([A-Za-z_][A-Za-z0-9_]*)", f"{step.get('if', '')} {step.get('continue-on-error', '')}"))
        if own & read:
            sys.exit(f"{name}: step {step.get('name') or step.get('id')!r} sets {sorted(own & read)} in its own env, "
                     "which its own if/continue-on-error reads; the step would see its own value")

# A job that runs the drill's steps must run them under the drill's job-level env: the steps read
# KIND_SHA256, KIND_VERSION and DC_CI_KO_RETRY from it, and an empty one fails the kind checksum.
for name, job in jobs.items():
    if name != "drill" and job.get("steps") == jobs["drill"]["steps"] and job.get("env") != jobs["drill"].get("env"):
        sys.exit(f"{name} runs the drill's steps without the drill's job-level env")
if not any("DC_UPGRADE_PREBUILD=head-" in step.get("run", "") for step in jobs["drill"]["steps"]):
    sys.exit("source builds must hand off the run-specific target")
# The scope calls `hack/ci-retry.sh gh ...`, which execs a gh from PATH and so never sees a shell
# function: stub gh as an executable first on PATH, and answer nothing else.
bindir = pathlib.Path(sys.argv[2]) / "bin"
bindir.mkdir(exist_ok=True)
fake = bindir / "gh"
fake.write_text("""#!/usr/bin/env bash
if [[ "$*" == */files ]]; then
    echo '[[{"status":"modified","filename":"backend/services/example/schema/migration.go"}]]'
elif [[ "$*" == *pulls/* ]]; then
    echo "$LIVE"
else
    echo "unexpected gh call: $*" >&2; exit 1
fi
""", encoding="utf-8", newline="\n")
fake.chmod(0o755)
stub = ""
out = pathlib.Path(sys.argv[2]) / "scope"
for event, payload, live, call, want in [
    ("pull_request", "true", "true", "", "deferred"),
    ("pull_request", "false", "false", "", "true"),
    ("pull_request", "true", "false", "", "true"),
    ("pull_request", "true", "unknown", "", "true"),
    ("pull_request", "true", "true", "false", "true"),
    ("merge_group", "true", "true", "", "true"),
    ("merge_group", "true", "true", "false", "true"),
    ("workflow_dispatch", "true", "true", "", "true"),
    ("push", "true", "true", "", "true"),
]:
    env = dict(os.environ, EVENT=event, PR="1", GITHUB_REPOSITORY="test/repo", LIVE=live,
               PAYLOAD_DRAFT=payload, CALL_BUILD=call, GITHUB_OUTPUT=str(out), RUNNER_TEMP=sys.argv[2],
               MERGE_HEAD="", MERGE_REF="",
               PATH=str(bindir) + os.pathsep + os.environ["PATH"])
    out.write_text("")
    subprocess.run([sys.argv[3], "-c", stub + decide["run"]], env=env, check=True,
                   stdin=subprocess.DEVNULL, timeout=30)
    layout = "queue" if event == "merge_group" and not call else "standard"
    if sorted(out.read_text().splitlines()) != ["layout=" + layout, "run=" + want]:
        sys.exit(f"wrong drill plan for {event}/{payload}/{live}/{call}: {out.read_text()}")

# The claims runner's wait for the image handoff: one "<builder status> <artifacts>" answer a round.
wait = next(s["run"] for s in jobs["claims"]["steps"] if s.get("name", "").startswith("Wait for this attempt"))
stub = """
set -e
sleep() { printf x >> "$ROUNDS"; }
gh() {
    local n; n="$(wc -c < "$ROUNDS")"
    [[ "$n" -lt 30 ]] || { echo "still waiting" >&2; kill "$$"; }
    set -- "$*" $(sed -n "$((n + 1))p" <<<"$ANSWERS")
    case "$1" in
        *"/attempts/$GITHUB_RUN_ATTEMPT/jobs"*"$BUILDER"*) set -- "$2" ;;
        *"artifacts?name=target-1-$GITHUB_RUN_ATTEMPT "*) set -- "$3" ;;
        *) echo "wrong request: $1" >&2; kill "$$" ;;
    esac
    case "$1" in
        error) return 1 ;;
        absent) return 0 ;;
        *) echo "$1" ;;
    esac
}
"""
rounds = pathlib.Path(sys.argv[2]) / "rounds"
for layout, builder in [("queue", "target"), ("standard", "drill")]:
    for attempt, answers, code, waits, reason in [
        ("1", "absent 0\nin_progress 1", 0, 1, ""),
        ("2", "in_progress 0\nin_progress 1", 0, 1, ""),
        ("2", "completed 1", 0, 0, ""),
        ("2", "error 0\nin_progress error\nerror 1", 0, 2, ""),
        ("2", "in_progress 0\ncompleted 0", 1, 1, "ended without handing over a target"),
        ("2", "in_progress 2", 1, 0, "Unexpected artifact count"),
        # A builder that is merely slow to be listed is waited for; only a lasting absence fails.
        ("2", "\n".join(["absent 0"] * 11 + ["in_progress 1"]), 0, 11, ""),
        ("2", "\n".join(["absent 0"] * 11 + ["error error"] + ["absent 0"] * 11 + ["in_progress 1"]), 0, 23, ""),
        ("2", "\n".join(["absent 0"] * 12), 1, 11, f"The {builder} job is absent from attempt 2"),
        ("1", "\n".join(["absent 0"] * 12 + ["in_progress 1"]), 0, 12, ""),
    ]:
        rounds.write_text("")
        env = dict(os.environ, GITHUB_REPOSITORY="test/repo", GITHUB_RUN_ID="1", GITHUB_RUN_ATTEMPT=attempt,
                   ANSWERS=answers, ROUNDS=str(rounds), UPGRADE_LAYOUT=layout, BUILDER=builder)
        result = subprocess.run([sys.argv[3], "-c", stub + wait], env=env, stdin=subprocess.DEVNULL,
                                capture_output=True, text=True, timeout=30)
        if (result.returncode, len(rounds.read_text())) != (code, waits) or reason not in result.stdout:
            sys.exit(f"wrong {layout} image wait for {answers!r}: exit {result.returncode} after "
                     f"{len(rounds.read_text())} waits\n{result.stdout}{result.stderr}")
PY

  # --- claim 3: the decision -------------------------------------------------
  out="$(match_changed --match-pr-files 2>/dev/null <<'JSON'
[[{"status":"modified","filename":"docs/help.md"}],
 [{"status":"renamed","previous_filename":"backend/services/device-management/schema/baseline.go","filename":"docs/old.md"}]]
JSON
)"
  [[ "$out" == run=true ]] || { echo "FAIL: rename out of a gated path skipped the drill"; exit 1; }
  out="$(match_changed --match-pr-files 2>/dev/null <<<'[[{"status":"renamed","filename":"docs/new.md"}]]')"
  [[ "$out" == run=true ]] || { echo "FAIL: rename missing its source was trusted"; exit 1; }
  out="$(match_changed --match-pr-files 2>/dev/null <<<'[[{"status":"renamed","previous_filename":"docs/old.md","filename":"docs/new.md"}]]')"
  [[ "$out" == run=false ]] || { echo "FAIL: inert rename forced the drill"; exit 1; }
  out="$(python3 -I -c 'import json; print(json.dumps([[{"status":"added","filename":"docs/a"}]*3000]))' |
    match_changed --match-pr-files 2>/dev/null)"
  [[ "$out" == run=true ]] || { echo "FAIL: capped PR file list was trusted"; exit 1; }
  echo "  ok: rename source, missing source, inert rename and API cap"
  out="$(printf 'backend/services/device-management/schema/baseline.go\ndocs/README.md\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a baseline change did not run the drill (got '$out')" >&2; return 1; }
  echo "    a changed baseline RUNS the drill"

  # How streams are declared and reconciled, and how consumers are configured, is
  # core code with no migration, schema or chart file in the diff — and a live
  # instance can crash-loop at upgrade on either. Both trees must run the drill.
  out="$(printf 'backend/core/messaging/nats.go\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a core messaging change did not run the drill (got '$out')" >&2; return 1; }
  echo "    a changed core messaging file RUNS the drill"

  out="$(printf 'backend/core/streams/streams.go\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a core stream declaration change did not run the drill (got '$out')" >&2; return 1; }
  echo "    a changed core stream declaration RUNS the drill"

  # THE COUNTERWEIGHT for claim 3, and the only case that proves the decision is a
  # decision. A --match-changed that answered run=true unconditionally would satisfy
  # every other case here while reinstating a drill on all sixty commits in sixty.
  out="$(printf 'docs/README.md\nfrontend/apps/console/src/main.tsx\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=false" ] || { echo "SELF-TEST FAILED: an unrelated change still ran the drill (got '$out')" >&2; return 1; }
  echo "    a change that cannot touch stored data SKIPS the drill"

  out="$(printf '' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: an empty file list did not fail closed (got '$out')" >&2; return 1; }
  echo "    an empty file list FAILS CLOSED and runs the drill"

  # `*` must not cross a directory separator, or `backend/services/*/model/model_*.go`
  # would quietly widen to every model file at any depth. This is the property that
  # makes the regex translation necessary; a plain fnmatch would get it wrong.
  # (A real module, so the path is module code rather than an unknown path outside it.)
  out="$(printf 'backend/services/device-management/x/model/model_x.go\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=false" ] || { echo "SELF-TEST FAILED: '*' crossed a directory separator (got '$out')" >&2; return 1; }
  echo "    a single '*' does not cross a directory separator"

  # A shape that moved out of model keeps the drill (the class model_*.go stood for).
  out="$(printf 'backend/services/device-management/contract/alarm_event.go
' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a changed wire-contract file did not run the drill (got '$out')" >&2; return 1; }
  echo "    a changed wire-contract file RUNS the drill"

  out="$(printf 'backend/services/device-management/model/identity/trust_anchors.go
' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a changed entity in a model sub-package did not run the drill (got '$out')" >&2; return 1; }
  echo "    a changed entity in a model sub-package RUNS the drill"

  # Each added class must RUN as itself (one file per call, so nothing else can carry it).
  local f
  for f in .github/workflows/upgrade-gate.yml .github/actions/docker-mirror/action.yml \
           .github/actions/download-artifact-retry/download.mjs \
           .github/actions/setup-tofu/action.yml backend/fleet/tofurun/image/Dockerfile hack/ci-setup-tofu.sh \
           hack/check-upgrade-gate-paths.sh backend/services/mcp/go.mod go.work.sum backend/k8s/controllers/instance_controller.go \
           backend/core/config/instance.go backend/services/device-state/config/config.go \
           backend/core/kv/buckets.go backend/services/user-management/schema/seed.go \
           backend/core/secrets/escrow/escrow.go backend/core/natsauth/x.go \
           backend/broker/dc-nats-server/main.go backend/admin/dc-broker-admin/main.go \
           deploy/local/build-images.sh hack/lib/sso-stub-idp.sh backend/cli/cmd/install.go; do
    out="$(printf '%s\n' "$f" | match_changed 2>/dev/null)"
    [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: $f did not run the drill (got '$out')" >&2; return 1; }
  done
  echo "    dependency versions, the operator, config, KV, secrets, seeds, the image build, hack/ and the install verb RUN the drill"

  # FAIL SAFE: a path outside every module that no list accounts for runs the drill.
  out="$(printf 'mystery/new-tree/file.txt\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: an unknown path outside the modules was skipped (got '$out')" >&2; return 1; }
  echo "    an unknown path outside every module RUNS the drill"

  # THE COUNTERWEIGHT: module code off the list, a test in a gated tree, a fixture and
  # another workflow skip. Without it, "always run" would pass every case above.
  out="$(printf 'backend/services/mcp/server/server.go\nbackend/cli/bootstrap/install_test.go\nbackend/core/rdb/testdata/x.sql\n.github/workflows/ci.yml\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=false" ] || { echo "SELF-TEST FAILED: module code off the list, a test file or another workflow ran the drill (got '$out')" >&2; return 1; }
  echo "    module code off the list, a test file, a fixture and another workflow SKIP the drill"

  # An unreadable go.work must not make module code look known: with no module list the
  # same file is outside every module, so it runs.
  out="$(cd "$tmp" && printf 'backend/services/mcp/server/server.go\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a missing go.work did not fail safe (got '$out')" >&2; return 1; }
  echo "    a missing go.work FAILS SAFE and runs the drill"

  # A classifier that cannot run means "we do not know", never "nothing to drill".
  out="$(python3() { return 1; }; printf 'docs/README.md\n' | match_changed 2>/dev/null)"
  [ "$out" = "run=true" ] || { echo "SELF-TEST FAILED: a failed classifier did not fail safe (got '$out')" >&2; return 1; }
  echo "    a classifier that fails FAILS SAFE and runs the drill"

  out="$(printf 'backend/services/mcp/odd\nname.go\0' | match_changed --match-git 2>/dev/null)"
  [[ "$out" == run=true ]] || { echo "SELF-TEST FAILED: unusual Git filename skipped the drill" >&2; exit 1; }

  # The queue's real shapes, built as commits: main M, a gated entry A stacked on it, an
  # inert entry B stacked on A (B's event base_sha is A's head). Invalid refs, a partial
  # diff and a main that cannot be read must all run the drill.
  (
    cd "$tmp"
    git init -q -b main
    git config user.name self-test
    git config user.email self-test@example.invalid
    git config commit.gpgsign false
    mkdir -p docs hack
    touch hack/upgrade-rig.sh
    git add hack
    git commit -qm main-base
    M="$(git rev-parse HEAD)"
    git checkout -q -b queue
    git rm -q hack/upgrade-rig.sh
    git commit -qm gated-A
    A="$(git rev-parse HEAD)"
    touch docs/example.md
    git add docs
    git commit -qm inert-B
    B="$(git rev-parse HEAD)"
    # THE STACKED CASE. B alone (base_sha = A) is inert, which is the hole; from main the
    # group holds A, so the drill must run.
    [[ "$(git diff --no-renames --name-only -z "$A" "$B" | match_changed --match-git 2>/dev/null)" == run=false ]] ||
      { echo "SELF-TEST FAILED: the stacked fixture is not inert beyond base_sha" >&2; exit 1; }
    [[ "$(match_merge_group "$B" main 2>/dev/null)" == run=true ]] ||
      { echo "SELF-TEST FAILED: an inert entry stacked on a gated one skipped the drill" >&2; exit 1; }
    # Docs-only group directly on main skips.
    git checkout -q -b docsonly "$M"
    mkdir -p docs
    echo x > docs/only.md
    git add docs
    git commit -qm docs-only
    [[ "$(match_merge_group "$(git rev-parse HEAD)" main 2>/dev/null)" == run=false ]] ||
      { echo "SELF-TEST FAILED: docs-only merge group on main did not skip" >&2; exit 1; }
    # Main advanced to include A (A merged elsewhere): only B's own change is left, so it skips.
    git branch -f main "$A"
    [[ "$(match_merge_group "$B" main 2>/dev/null)" == run=false ]] ||
      { echo "SELF-TEST FAILED: a group whose gated entry already merged still ran" >&2; exit 1; }
    git branch -f main "$M"
    # Cannot decide: bad head, empty or unknown main ref, no merge base, partial diff.
    for args in "" "1111111111111111111111111111111111111111 main" "$B" "$B nosuchref" "main main"; do
      # shellcheck disable=SC2086
      [[ "$(match_merge_group $args 2>/dev/null)" == run=true ]] ||
        { echo "SELF-TEST FAILED: undecidable merge group ('$args') skipped" >&2; exit 1; }
    done
    git checkout -q --orphan unrelated
    git commit -qm unrelated --allow-empty
    [[ "$(match_merge_group "$(git rev-parse HEAD)" main 2>/dev/null)" == run=true ]] ||
      { echo "SELF-TEST FAILED: a group with no merge base with main skipped" >&2; exit 1; }
    # Return a plausible harmless path and then fail, as a partial diff can do.
    git() {
      if [[ "$1" == diff ]]; then
        printf 'docs/example.md\0'
        return 1
      fi
      command git "$@"
    }
    [[ "$(match_merge_group "$B" main 2>/dev/null)" == run=true ]] ||
      { echo "SELF-TEST FAILED: partial git diff skipped the drill" >&2; exit 1; }
  )
  echo "    whole merge groups use the same path list and fail toward running"
  echo "SELF-TEST PASSED"
}

case "${1:-}" in
  "")               check ;;
  --match-changed|--match-pr-files) match_changed "$1" ;;
  --match-merge-group) match_merge_group "${2:-}" "${3:-}" ;;
  --self-test)      self_test ;;
  *)                usage ;;
esac
