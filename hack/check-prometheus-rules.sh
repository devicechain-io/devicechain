#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Parse every PrometheusRule the chart renders, with promtool.
#
# WHY: A PROMQL TYPO DISABLES THE WHOLE GROUP, SILENTLY
#
# Prometheus loads rule groups atomically. One unparseable expression and the
# ENTIRE group is rejected — every other alert in it included — and the only
# evidence is a line in the Prometheus server's log and a bump in
# `prometheus_rule_group_load_failures_total`. Nothing in the cluster turns red,
# `kubectl get prometheusrule` shows the object present and healthy, and the
# alerts simply never fire.
#
# That is the same failure mode as an alert with no series, reached by a
# different route, and this repo ships a rule file per concern: the DETECT/REACT
# rules, the dead-letter rules, the JetStream replication rules (ADR-020 A0), the
# JetStream delivery rules (unread loss, stream fill, messages held past AckWait and
# the max-delivery record), the database backup rules (ADR-028, ADR-020 A2.5), the
# database storage rules (ADR-020 A2), the database control-plane rules (ADR-020
# A1.5), the command-delivery rules, the tenant-purge rules, the sign-in rules, the
# external MQTT source rules, the governance rules and the container-restart rule. A
# break in any one takes its neighbours with it. (No count is written here: the run
# prints how many alerts and files it read.)
#
# 🔴 THIS SCRIPT CANNOT SEE A MISSPELLED SERIES NAME. promtool parses PromQL; it
# has no idea whether `devicechain_commanddelivery_batch_refusals_total` is a
# metric this platform exports or a plausible-looking string nobody registers. A
# rule over a series that does not exist evaluates an empty vector, never fires,
# and passes every check in this file. hack/check-dashboards.sh is what closes
# that, by resolving every devicechain_* series named here back to the Go
# registration that creates it.
#
# 🔴 NOR CAN promtool SEE AN ALERT THAT CAN NEVER BE FALSE, which is the second
# instrument this script now fronts. promtool answers "is this valid PromQL?"; the
# question an always-firing alert asks is "can this expression ever return
# NOTHING?", because Prometheus fires on the PRESENCE of a sample rather than on
# its value. `sum(rate(x[5m])) or vector(0) > 0` reads as "the rate, defaulting to
# zero, above zero" and is not that — `>` binds tighter than `or`, so it parses as
# `sum(rate(x[5m])) or (vector(0) > 0)`, the right operand is empty, and a bare
# `sum(rate(x[5m]))` with no comparison is what remains. It shipped, it was valid,
# every series in it was spelled correctly, and it fired permanently on every
# instance at severity critical.
#
# That is answered by the PARSER rather than by matching the expression text, in
# backend/tools/promqlguard, which walks the AST and asks whether the top of the
# tree can be empty. A regex version of the same check was written and removed
# before merge: trivial respellings of the very defect it was written for —
# `or (vector(0)) > 0`, `or vector (0) > 0`, `> bool 0`, a PromQL `#` comment —
# walked past it, while legitimate alerts were rejected. Every one of those is the
# same tree to a parser.
#
# Nothing else catches any of this. `helm lint` checks YAML, not PromQL. The values
# schema does not see rendered output. The Prometheus Operator's own admission
# webhook DOES validate rules — but it is optional, it is not installed on every
# cluster, and by the time it speaks the release is already being applied. And no
# admission webhook anywhere has an opinion about whether an alert can be false.
#
# 🔴 promtool must be able to FAIL for a pass to mean anything. Verified by
# mutation while this was written: an unbalanced label selector
# (`{namespace="dc-system" > 900`) produces
#   `parse error: unexpected character inside braces: '>'`
# and a non-zero exit. Note the first attempt at that control did NOT mutate the
# file — a sed against the pre-render text missed because the YAML dump quotes the
# expression differently — and promtool reported SUCCESS on the UNCHANGED rules,
# which reads exactly like a check that cannot fail. Confirm the mutation applied
# before believing the result.
#
# That mutation is no longer a thing somebody did once by hand: `--self-test`
# plants it, and every other defect this file claims to catch, EACH ALONE, and
# requires this file's own checking functions to reject every one of them. It
# carries the lesson above forward too — every planted mutation is grep-asserted before the verdict is
# believed, because a mutation that did not apply produces a SUCCESS that reads
# exactly like a check that cannot fail.
#
#   hack/check-prometheus-rules.sh              # check
#   hack/check-prometheus-rules.sh --self-test  # prove each check can fail, ALONE

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="$repo_root/deploy/helm/devicechain"

say() { printf '\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '\033[0;37m    %s\033[0m\n' "$*"; }
fail() { printf '\033[1;31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }

# Reject anything unrecognised. A mistyped `--selftest` falling through to the
# real check would exit 0, so a CI step spelled that way would report a passing
# self-test that never ran — the check-that-cannot-fail shape, one level up.
case "${1:-}" in
  "" | --self-test) ;;
  *)
    echo "usage: $(basename "$0") [--self-test]" >&2
    exit 2
    ;;
esac

for tool in helm python3 go; do
  command -v "$tool" >/dev/null 2>&1 || fail "$tool is required but not on PATH"
done
python3 -c 'import yaml' 2>/dev/null || fail "python3 needs PyYAML (pip install pyyaml)"

# promtool, from wherever it is. The container is the fallback rather than the
# default so a developer with a local Prometheus does not pay for a pull.
#
# 🔴 PINNED BY DIGEST, tag kept beside it so a reader can see the version. A bare
# `v3.5.0` is still a pointer Docker Hub can repoint, which makes an unpinned tag a
# third-party dependency that can move under a release with no commit here to show
# for it — and this gate's verdict is exactly the thing that must not change
# without one. That is not theoretical for this script: the note below records the
# day this same pull failed and the failure was reported as promtool rejecting
# rules it had never seen.
#
# hack/check-image-pins.sh enforces the shape. To move the pin: resolve the digest
# from the tag you want (`crane digest prom/prometheus:<version>`) and write both.
promtool_image="${PROMTOOL_IMAGE:-prom/prometheus:v3.5.0@sha256:63805ebb8d2b3920190daf1cb14a60871b16fd38bed42b857a3182bc621f4996}"
if command -v promtool >/dev/null 2>&1; then
  run_promtool() { promtool check rules "$@"; }
else
  command -v docker >/dev/null 2>&1 ||
    fail "neither promtool nor docker is on PATH; this check cannot run and will not pretend it passed"

  # 🔴 OBTAINING THE TOOL IS A SEPARATE FAILURE FROM THE TOOL'S VERDICT, and the
  # two used to be the same message. Measured on PR #708: Docker Hub timed out,
  # the image never pulled, and this script reported
  #   "FAIL: promtool rejected a rule group."
  # about rules promtool had never seen.
  #
  # It fails CLOSED either way, so this was never a false pass. The damage is to
  # trust: a gate that blames your rules when a registry is slow teaches the next
  # maintainer that it is flaky, and "re-run it, probably docker again" is the
  # reflex that then gets applied to the run where a rule really is broken. That
  # is the same failure this whole script exists to prevent, one level up — a
  # result that does not mean what it says.
  #
  # So the pull happens HERE, once, with its own wording. Anything after this
  # point that exits non-zero is genuinely promtool speaking.
  if ! docker image inspect "$promtool_image" >/dev/null 2>&1; then
    say "pulling $promtool_image"
    # hack/docker-pull.sh retries Docker Hub, then pulls the SAME digest from a mirror
    # (a digest-verified pull cannot return other bytes) and prints the reference to run.
    # A PROMTOOL_IMAGE override with no digest has no mirror and keeps the plain pull.
    if [[ "$promtool_image" == *@sha256:* ]]; then
      pulled_ref="$("$(dirname "${BASH_SOURCE[0]}")/docker-pull.sh" "$promtool_image" 2>/dev/null)" &&
        promtool_image="$pulled_ref"
    else
      docker pull "$promtool_image" >/dev/null 2>&1
    fi ||
      fail "could not obtain promtool ($promtool_image) -- THE RULES WERE NOT CHECKED.

This is a failure to get the tool, not a verdict about the rules. Neither Docker
Hub nor its mirror answered, or the digest is gone. Re-run, or set PROMTOOL_IMAGE
to an image you already have."
  fi

  run_promtool() {
    # The mount is derived from the files' OWN directory rather than from the
    # script's work dir, so the self-test can point this at a synthetic bundle
    # and still be running the real invocation.
    local dir files mounted=() f
    dir="$(cd "$(dirname "$1")" && pwd)"
    files=("$@")
    for f in "${files[@]}"; do mounted+=("/w/$(basename "$f")"); done
    # -u 0 because the rendered files are written with the caller's umask and the
    # image's unprivileged user cannot necessarily read them.
    docker run --rm -u 0 -v "$dir:/w" --entrypoint /bin/promtool "$promtool_image" \
      check rules "${mounted[@]}"
  }
fi

work="$(mktemp -d)"
chmod 755 "$work"
trap 'rm -rf "$work"' EXIT

# 🔴 BUILT ONCE, HERE, WITH ITS OWN WORDING — the same separation the promtool pull
# above earned the expensive way. A failure to OBTAIN the instrument is not a verdict
# about the rules, and reporting it as one teaches the next maintainer that the gate
# is flaky. Anything the tool says after this point is genuinely the tool speaking.
#
# It is built rather than `go run`, and that is not a preference: `go run` collapses
# every non-zero program exit to 1 and prints `exit status N` as text, which would
# erase the difference between "this alert is always firing" (1) and "this check could
# not run at all" (2). A self-test written against `go run` measured exactly that and
# reported a broken instrument as a finding.
promqlguard="$work/promqlguard"
(cd "$repo_root/backend/tools/promqlguard" && go build -o "$promqlguard" ./cmd/promqlguard) ||
  fail "could not build promqlguard -- ALERTS WERE NOT CHECKED FOR AN ALWAYS-FIRING SHAPE.

This is a failure to build the tool, not a verdict about the rules."

# ---------------------------------------------------------------------------
# The checking logic, as functions over PATHS. 🔑 Every stage takes its inputs as
# arguments rather than reaching for the work dir, which is what lets the
# self-test run the REAL logic over a bundle it built to be broken. A self-test
# that re-implements the check tests the re-implementation.
# ---------------------------------------------------------------------------

# extract_rules <rendered-manifest> <out-dir> <required-group>...
#
# Splits every PrometheusRule out of a rendered manifest into its own promtool
# rule file, and enforces the positive control.
extract_rules() {
  local rendered="$1" outdir="$2"
  shift 2
  python3 - "$rendered" "$outdir" "$@" <<'PY'
import os, sys, yaml

rendered, outdir = sys.argv[1], sys.argv[2]
required = set(sys.argv[3:])

names = []
for doc in yaml.safe_load_all(open(rendered, encoding="utf-8")):
    if not doc or doc.get("kind") != "PrometheusRule":
        continue
    name = doc["metadata"]["name"]
    names.append(name)
    with open(os.path.join(outdir, "rule-%s.yaml" % name), "w", encoding="utf-8") as f:
        yaml.safe_dump({"groups": doc["spec"]["groups"]}, f)

# 🔴 THE POSITIVE CONTROL. Everything downstream is a loop over whatever was
# rendered, so a chart that emitted no PrometheusRules at all -- a broken gate, a
# renamed value, a template that stopped being included -- would produce zero
# files, zero failures, and a green run. Requiring the rules we know we ship is
# what stops this passing by rendering nothing.
missing = required - set(names)
if missing:
    sys.exit(
        "these PrometheusRules were not rendered: %s.\n"
        "  Either the chart stopped emitting them or their gating values changed.\n"
        "  Both make this check vacuous, which is why it fails rather than passing quietly."
        % ", ".join(sorted(missing))
    )

print("\n".join(names))
PY
}

# collect_rule_files <dir> — prints one extracted rule file per line, and FAILS
# when there are none. "Nothing to check" must never be spelled the same way as
# "nothing wrong".
collect_rule_files() {
  local dir="$1" files=()
  mapfile -t files < <(find "$dir" -maxdepth 1 -name 'rule-*.yaml' | sort)
  if [[ ${#files[@]} -eq 0 ]]; then
    echo "no rule files were written; nothing would have been checked" >&2
    return 1
  fi
  printf '%s\n' "${files[@]}"
}

# check_always_firing <min-alerts> <rule-file>...
#
# Refuses an alert whose expression has no reachable empty state. Fronts the Go tool
# the way hack/migration-diff.sh fronts migrationdiff, because the question — does
# the comparison bind to the WHOLE expression? — is a question about the parse tree,
# and the only honest way to ask it is with the parser Prometheus itself uses.
#
# 🔴 ITS EXIT CODES ARE THREE-VALUED AND THIS FUNCTION PRESERVES THEM. 0 clean,
# 1 findings, 2 the instrument is broken (no files, a file that will not parse, a
# file whose two independent alert counts disagree, or fewer alerts checked than
# the floor). A run that read nothing has no opinion about the rules, and spelling
# that as "clean" is an absence read as an answer.
#
# <min-alerts> is the liveness floor. Zero findings is what a clean corpus reports
# AND what a run over a directory that stopped containing rules reports; the floor
# is what separates them.
check_always_firing() {
  local min="$1"
  shift
  "$promqlguard" -min-alerts="$min" "$@"
}

# check_group_accounting <dir> <tested-group>... -- <known-untested-group>...
#
# Every rendered group must be accounted for on one of the two lists, and every
# listed name must correspond to a group that actually rendered.
check_group_accounting() {
  python3 - "$@" <<'PY'
import os, sys

work = sys.argv[1]
split = sys.argv.index("--")
tested = set(sys.argv[2:split])
known_untested = set(sys.argv[split + 1:])

rendered = {
    f[len("rule-"):-len(".yaml")]
    for f in os.listdir(work)
    if f.startswith("rule-") and f.endswith(".yaml")
}

unaccounted = rendered - tested - known_untested
if unaccounted:
    sys.exit(
        "these rendered PrometheusRule groups are in neither the unit-tested set nor the\n"
        "  known-untested list: %s.\n"
        "  A group nobody listed is a group this check skips WITHOUT SAYING SO. Add it to\n"
        "  rule_tests with a test file, or to untested_groups to record it as a known gap."
        % ", ".join(sorted(unaccounted))
    )

phantom = (tested | known_untested) - rendered
if phantom:
    sys.exit(
        "these groups are listed here but the chart renders no such rule: %s.\n"
        "  A stale name means the tests it points at run against nothing, or that a group\n"
        "  was renamed and its coverage quietly followed the old name into the void."
        % ", ".join(sorted(phantom))
    )

print("    %d rendered group(s): %d unit-tested, %d recorded as untested"
      % (len(rendered), len(tested), len(known_untested)))
PY
}

# check_alert_coverage <group> <rendered-rule-file> <tests-file>
#
# 🔴 EVERY RULE MUST BE NAMED IN THE TESTS, and this is not tidiness.
#
# Found by mutation: re-introducing a staleness-threshold rule -- the exact
# false-positive-on-an-idle-cluster shape the current design exists to avoid --
# did NOT fail the unit tests. The "idle cluster raises nothing" scenario asserts
# `exp_alerts: []` for the three rules that existed when it was written, so a
# FOURTH rule firing on that same synthetic idle cluster was invisible.
#
# A negative assertion can only name rules its author knew about. This turns
# "the tests cover what I remembered" into "the tests cover every rule", so a new
# alert is untested loudly rather than silently.
#
# 🔴 AND NAMED ON BOTH SIDES: every alert needs at least one assertion that it
# FIRES (a non-empty `exp_alerts`) and at least one that it stays QUIET (an empty
# or absent `exp_alerts`, which promtool reads the same way). One side alone
# proves nothing about the rule:
#
#   - quiet assertions only are satisfied by a rule that can never fire -- and by
#     a tests file that loaded NO RULES AT ALL. promtool, given a `rule_files`
#     entry naming a file that does not exist, or no `rule_files` at all, loads
#     zero rules with no error, and every `exp_alerts: []` then passes. Measured
#     against the pinned promtool, not assumed. A database-backup alert shipped in
#     exactly that state: asserted quiet twice, never asserted to fire.
#   - firing assertions only are satisfied by a rule that fires on everything,
#     which is the alert that gets switched off within a week.
#
# 🔴 THE `rule_files` IT NAMES MUST BE EXACTLY `rendered-rules.yaml`, the one name
# run_rule_tests stages beside it. A firing assertion would catch a misspelling
# too, but only by failing in promtool as "the rule does not fire", which sends
# its reader to the rule instead of to the typo. Refused here, by name.
check_alert_coverage() {
  python3 - "$1" "$2" "$3" <<'PY'
import os, sys, yaml

group, rendered, tests = sys.argv[1], sys.argv[2], sys.argv[3]

# A guard that cannot read its input must FAIL, not skip: an unreadable tests
# file would otherwise mean "no alert names found", which reads as full coverage
# of nothing.
for path in (rendered, tests):
    if not os.path.isfile(path):
        sys.exit("no such file: %s -- the %s coverage check read nothing, which is not a pass"
                 % (path, group))

defined = set()
for g in yaml.safe_load(open(rendered, encoding="utf-8"))["groups"]:
    for rule in g.get("rules", []):
        if "alert" in rule:
            defined.add(rule["alert"])

if not defined:
    sys.exit("the rendered %s group defines no alerts at all; this check would pass vacuously" % group)

doc = yaml.safe_load(open(tests, encoding="utf-8")) or {}

staged = "rendered-rules.yaml"
if doc.get("rule_files") != [staged]:
    sys.exit(
        "%s names rule_files %r; it must be exactly [%s], the one file run_rule_tests\n"
        "  stages beside it. promtool loads a rule file that does not exist -- or no\n"
        "  rule_files at all -- as ZERO rules without an error, and every quiet assertion\n"
        "  then passes against nothing."
        % (tests, doc.get("rule_files"), staged)
    )

covered, firing, quiet = set(), set(), set()
for case in doc.get("tests") or []:
    for assertion in case.get("alert_rule_test") or []:
        if "alertname" not in assertion:
            continue
        name = assertion["alertname"]
        covered.add(name)
        # promtool reads a missing exp_alerts as "no alerts expected", so it counts
        # as quiet here too, rather than as neither.
        (firing if assertion.get("exp_alerts") else quiet).add(name)

untested = defined - covered
if untested:
    sys.exit(
        "these %s alerts appear in no unit test: %s.\n"
        "  Every rule needs at least one scenario that fires it AND at least one that does\n"
        "  not, including the idle-cluster case -- a rule nobody asserts about is a rule that\n"
        "  can be silently wrong in either direction. Add cases to %s."
        % (group, ", ".join(sorted(untested)), tests)
    )

stale = covered - defined
if stale:
    sys.exit(
        "these %s unit tests name alerts the chart no longer renders: %s.\n"
        "  Their assertions still pass -- an alert that does not exist fires no alerts, so\n"
        "  every `exp_alerts: []` is trivially satisfied. Remove them or fix the name."
        % (group, ", ".join(sorted(stale)))
    )

never_fires = defined - firing
if never_fires:
    sys.exit(
        "these %s alerts are never asserted to FIRE: %s.\n"
        "  An alert with only quiet assertions passes against a file that loaded no rules,\n"
        "  and against a rule that can never fire. Add a case to %s whose exp_alerts names\n"
        "  the alert it expects."
        % (group, ", ".join(sorted(never_fires)), tests)
    )

never_quiet = defined - quiet
if never_quiet:
    sys.exit(
        "these %s alerts are never asserted to stay QUIET: %s.\n"
        "  An alert with only firing assertions passes a rule that fires on every state,\n"
        "  healthy and idle included. Add a case to %s asserting `exp_alerts: []`."
        % (group, ", ".join(sorted(never_quiet)), tests)
    )

print("    %s: %d alert(s) defined, each asserted to fire and to stay quiet" % (group, len(defined)))
PY
}

# check_alert_census <floor> <rule-file>...
#
# Prints how many alerts the render holds and which file holds the most, and
# refuses a floor that is not STRICTLY ABOVE that largest file. The floor passed
# to check_always_firing is a liveness probe: it separates "read every file and
# found nothing" from "read almost nothing". A floor at or below the largest one
# file can be cleared by a run that read only that file, so it would no longer say
# the whole render was read -- and rule files only grow, so this is the direction
# a once-correct floor goes stale in. The numbers are printed rather than written
# into a comment, where they were wrong within a release of being written.
check_alert_census() {
  python3 - "$@" <<'PY'
import os, sys, yaml

floor, files = int(sys.argv[1]), sys.argv[2:]
if not files:
    sys.exit("no rule files to count; the census read nothing, which is not a pass")

counts = {}
for path in files:
    n = 0
    for doc in yaml.safe_load_all(open(path, encoding="utf-8")):
        for g in (doc or {}).get("groups") or []:
            n += sum(1 for r in g.get("rules") or [] if "alert" in r)
    counts[os.path.basename(path)] = n

largest = max(counts, key=lambda k: counts[k])
total = sum(counts.values())
print("    %d alert(s) across %d rule file(s); the largest, %s, holds %d; the floor is %d"
      % (total, len(counts), largest, counts[largest], floor))
if counts[largest] >= floor:
    sys.exit(
        "the always-firing floor (%d) is not above the largest single rule file (%s, %d\n"
        "  alerts), so a run that read only that file would clear it and the floor would no\n"
        "  longer show the whole render was read. Raise the floor above %d."
        % (floor, largest, counts[largest], counts[largest])
    )
PY
}

# run_rule_tests <group> <stage-dir> <rendered-rule-file> <tests-file>
#
# 🔴 THE COVERAGE CHECK RUNS HERE, IN FRONT OF PROMTOOL, and not as a separate
# call beside it. It used to be a second line in the main loop, and deleting that
# line left every gate green: the self-test called check_alert_coverage directly,
# and the real run only ever exercised it on a tree that already passed. Found by
# mutation. Now there is no way to run a group's unit tests without first proving
# they name every alert on both sides and load the rules they were staged beside,
# and the self-test drives its one-sided and unloaded fixtures through THIS entry
# point. Returns 3 for a coverage refusal, so the caller can say which it was.
#
# Each group runs in its OWN directory. The tests name their rule file as
# `rendered-rules.yaml`, relative to the test file's own directory, so two groups
# staged into one work dir would overwrite each other's rules and the second
# would silently be checked against the first's -- a green run proving nothing
# about either.
run_rule_tests() {
  local group="$1" gwork="$2" rules="$3" tests="$4"
  check_alert_coverage "$group" "$rules" "$tests" || return 3
  mkdir -p "$gwork"
  cp "$tests" "$gwork/rules-tests.yaml"
  cp "$rules" "$gwork/rendered-rules.yaml"
  chmod 755 "$gwork"
  chmod 644 "$gwork/rules-tests.yaml" "$gwork/rendered-rules.yaml"

  if command -v promtool >/dev/null 2>&1; then
    (cd "$gwork" && promtool test rules rules-tests.yaml)
  else
    docker run --rm -u 0 -v "$gwork:/w" -w /w --entrypoint /bin/promtool "$promtool_image" \
      test rules rules-tests.yaml
  fi
}

# Prove the uniform-signal assertions reject broken subjects, using isolated copies
# of the rendered rules. A tool failure is not an assertion failure: require
# promtool's named alert mismatch, after the clean rules have passed above.
check_uniform_signal_controls() {
  local rules="$1" tests="$2" controls="$3"
  mkdir -p "$controls"
  python3 - "$rules" "$controls" <<'PY'
import copy, os, sys, yaml
doc = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))
mutations = [
    ("replica-min", "PeriodicTaskStalled", "max by (job, task)", "min by (job, task)"),
    ("inverted-staleness", "PeriodicTaskStalled", "> 3 *", "< 3 *"),
    ("never-succeeded", "PeriodicTaskStalled", "!=", "=="),
    ("success-interval-ignored", "PeriodicTaskStalled", "_pass_interval_seconds|devicechain_[a-z0-9]+_[a-z0-9_]+_expected_success_interval_seconds", "_pass_interval_seconds"),
    ("unwanted", "ProcessorLoopDropping", 'result="dropped"', 'result="unwanted"'),
    ("device-state", "ProcessorLoopDropping", '__name__!="devicechain_devicestate_state_messages_total",', ""),
    ("reset-blind", "ProcessorLoopDropping", "increase(", "delta("),
    ("job-grouping", "ProcessorLoopDropping", "sum by (job)", "sum by (instance)"),
    # The loops' names are no longer carried into a label, which is the v1.8.0-rc.1
    # defect: once increase() drops __name__, two loops on one target share every
    # label and Prometheus refuses the evaluation, so the alert never fires.
    ("name-collapse", "ProcessorLoopDropping", '"metric", "$1", "__name__", "(.+)"', '"metric", "$1", "job", "(.+)"'),
    ("replica-age", "PeriodicTaskStalled", 'on (job, instance) group_left ()\n      (time() - process_start_time_seconds{namespace="dci-devicechain"})', 'on (job) group_left ()\n      (time() - min by (job) (process_start_time_seconds{namespace="dci-devicechain"}))'),
]
for name, alert, old, new in mutations:
    mutant = copy.deepcopy(doc)
    rule = next(r for g in mutant["groups"] for r in g["rules"] if r.get("alert") == alert)
    if old not in rule["expr"]:
        sys.exit("uniform-signal control did not apply: " + name)
    rule["expr"] = rule["expr"].replace(old, new)
    with open(os.path.join(sys.argv[2], name + ".yaml"), "w", encoding="utf-8") as f:
        yaml.safe_dump(mutant, f)
PY
  local mutant output
  for mutant in "$controls"/*.yaml; do
    if output="$(run_rule_tests uniform-signals "$controls/stage" "$mutant" "$tests" 2>&1)"; then
      fail "uniform-signal tests accepted the $(basename "$mutant") defect"
    fi
    # The name-collapse mutant is refused by Prometheus itself, as on a real instance:
    # promtool reports the rule's evaluation error, not an alert mismatch. Only that
    # exact error, on that rule, counts -- any other tool failure is still not a verdict.
    if [ "$(basename "$mutant")" = name-collapse.yaml ]; then
      grep -q 'FAILED' <<<"$output" &&
        grep -q 'rule: ProcessorLoopDropping, .*err: vector cannot contain metrics with the same labelset' <<<"$output" ||
        fail "uniform-signal name-collapse control failed without the same-labelset evaluation error: $output"
    elif ! grep -q 'FAILED' <<<"$output" ||
       ! grep -Eq 'alertname: (PeriodicTaskStalled|ProcessorLoopDropping)' <<<"$output"; then
      fail "uniform-signal control failed without an alert assertion mismatch: $output"
    fi
    note "uniform-signal negative control rejected $(basename "$mutant")"
  done
}

# ---------------------------------------------------------------------------
# SELF-TEST. 🔴 EACH DEFECT IS PLANTED ALONE. A self-test that plants several at
# once is satisfied by a checker that finds any ONE of them and is blind to the
# rest — which is precisely the "green run proving nothing" shape this whole file
# exists to stop.
#
# 🔴 AND IT RUNS ON A SYNTHETIC BUNDLE, NOT ON A COPY OF THE REAL RENDER. Planting
# into the chart's own output would make every case read "the check failed" —
# including on the days the REPOSITORY is legitimately mid-change (a new rule file
# landing before its tests), when the self-test would report success for the wrong
# reason. A bundle this script writes itself is clean by construction, so "it
# failed" can only mean "it found what was planted".
#
# The cost is real and is named: a synthetic bundle proves the STAGES fire, not
# that the real invocation is pointed anywhere real. Cases 1 and 2 pin that from
# one side (a render missing a required group, and a render with no rules at all,
# both refused), and the real run below fails loudly from the other.
# ---------------------------------------------------------------------------

st_fail() { printf '\033[1;31mSELF-TEST FAILED: %s\033[0m\n' "$*" >&2; exit 1; }
# Counted rather than written down: the closing line reports how many checks ran,
# so it cannot drift from the cases below the way a hand-kept number did.
st_passed=0
st_ok() {
  st_passed=$((st_passed + 1))
  printf '  ok: %s\n' "$*"
}

# st_bundle <dir> — a clean synthetic bundle: a rendered manifest carrying two
# PrometheusRules and one document that is NOT one (so the kind filter is
# exercised rather than assumed), plus unit tests covering every alert in the
# first. Rewritten from scratch per case, so no case inherits the last one's
# damage.
st_bundle() {
  local dir="$1"
  rm -rf "$dir"
  mkdir -p "$dir"
  chmod 755 "$dir"

  cat >"$dir/rendered.yaml" <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata:
  name: selftest-not-a-rule
data:
  note: "a rendered document that is not a PrometheusRule"
---
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: selftest-alpha
spec:
  groups:
    - name: devicechain.selftest-alpha
      rules:
        - alert: SelfTestProbeFiring
          expr: dc_selftest_probe > 0
          for: 1m
          labels:
            severity: warning
          annotations:
            summary: "The self-test probe is above zero."
---
apiVersion: monitoring.coreos.com/v1
kind: PrometheusRule
metadata:
  name: selftest-beta
spec:
  groups:
    - name: devicechain.selftest-beta
      rules:
        - alert: SelfTestBetaFiring
          expr: dc_selftest_beta > 0
          labels:
            severity: critical
EOF

  # Both directions, as the coverage check demands of the real tests: a state
  # that fires, and a state that must stay quiet.
  cat >"$dir/alpha-tests.yaml" <<'EOF'
rule_files:
  - rendered-rules.yaml
evaluation_interval: 1m
tests:
  - interval: 1m
    input_series:
      - series: dc_selftest_probe
        values: "1+0x5"
    alert_rule_test:
      - eval_time: 3m
        alertname: SelfTestProbeFiring
        exp_alerts:
          - exp_labels:
              severity: warning
            exp_annotations:
              summary: "The self-test probe is above zero."
  - interval: 1m
    input_series:
      - series: dc_selftest_probe
        values: "0+0x5"
    alert_rule_test:
      - eval_time: 3m
        alertname: SelfTestProbeFiring
        exp_alerts: []
EOF
}

self_test() {
  local st="$work/self-test" d
  mkdir -p "$st"

  # -------------------------------------------------------------------------
  # Case 0 — THE COUNTERWEIGHT, and it runs first. Every "the defect was caught"
  # below is satisfied just as well by a checker that fails everything, so a
  # bundle with nothing wrong with it has to come back clean through EVERY
  # stage before any of them means anything.
  # -------------------------------------------------------------------------
  d="$st/clean"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "a clean synthetic render was rejected by the extractor"
  chmod 644 "$d"/rule-*.yaml
  collect_rule_files "$d" >/dev/null ||
    st_fail "a clean synthetic render produced no rule files"
  run_promtool "$d/rule-selftest-alpha.yaml" "$d/rule-selftest-beta.yaml" >/dev/null ||
    st_fail "promtool rejected clean synthetic rule groups"
  check_group_accounting "$d" selftest-alpha -- selftest-beta >/dev/null ||
    st_fail "a fully accounted-for set of groups was reported as unaccounted"
  check_alert_coverage selftest-alpha "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml" >/dev/null ||
    st_fail "fully covered alerts were reported as untested"
  check_alert_census 2 "$d/rule-selftest-alpha.yaml" "$d/rule-selftest-beta.yaml" >/dev/null ||
    st_fail "a floor above the largest rule file was refused by the census"
  run_rule_tests selftest-alpha "$d/stage" "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml" >/dev/null ||
    st_fail "the clean synthetic rules failed their own unit tests"
  st_ok "a clean bundle passes every stage, and a non-PrometheusRule document is ignored"

  # -------------------------------------------------------------------------
  # Case 1 — A REQUIRED GROUP STOPPED RENDERING, alone. The positive control:
  # this is the shape where a template quietly falls out of the chart and every
  # downstream loop then iterates over one fewer thing, in silence.
  # -------------------------------------------------------------------------
  d="$st/missing-required"
  st_bundle "$d"
  sed -i 's/^  name: selftest-alpha$/  name: selftest-renamed/' "$d/rendered.yaml"
  grep -q '^  name: selftest-renamed$' "$d/rendered.yaml" ||
    st_fail "the missing-required-group mutation did not apply"
  if extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null 2>&1; then
    st_fail "did not flag a required PrometheusRule that was not rendered"
  fi
  st_ok "a required group that stopped rendering is caught"

  # -------------------------------------------------------------------------
  # Case 2 — A RENDER CARRYING NO PrometheusRules AT ALL, alone. Reached with an
  # EMPTY required set on purpose, so the positive control above cannot be what
  # catches it: this pins the separate guard that refuses to report on zero files.
  # -------------------------------------------------------------------------
  d="$st/no-rules"
  st_bundle "$d"
  printf 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: only-a-configmap\n' >"$d/rendered.yaml"
  extract_rules "$d/rendered.yaml" "$d" >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  if collect_rule_files "$d" >/dev/null 2>&1; then
    st_fail "reported success with no rule files to check"
  fi
  st_ok "a render with no PrometheusRules is refused rather than passed"

  # -------------------------------------------------------------------------
  # Case 3 — UNPARSEABLE PromQL, alone. The mutation from the header comment, and
  # it is grep-asserted for the reason recorded there: a sed that misses produces
  # a promtool SUCCESS on unchanged rules, which reads exactly like a check that
  # cannot fail.
  # -------------------------------------------------------------------------
  d="$st/bad-promql"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  chmod 644 "$d"/rule-*.yaml
  sed -i 's/dc_selftest_probe > 0/dc_selftest_probe{namespace="dc-system" > 900/' \
    "$d/rule-selftest-alpha.yaml"
  grep -q 'namespace="dc-system" > 900' "$d/rule-selftest-alpha.yaml" ||
    st_fail "the unparseable-PromQL mutation did not apply -- believe no verdict from this run"
  if run_promtool "$d/rule-selftest-alpha.yaml" >/dev/null 2>&1; then
    st_fail "promtool accepted an unbalanced label selector"
  fi
  st_ok "an unparseable expression is rejected by promtool"

  # -------------------------------------------------------------------------
  # Case 4 — A RENDERED GROUP ON NEITHER LIST, alone. The new-rule-file moment:
  # without this the accounting loop is a loop over whatever has tests.
  # -------------------------------------------------------------------------
  d="$st/unaccounted"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  if check_group_accounting "$d" selftest-alpha -- >/dev/null 2>&1; then
    st_fail "did not flag a rendered group listed neither as tested nor as a known gap"
  fi
  st_ok "a rendered group accounted for nowhere is caught"

  # -------------------------------------------------------------------------
  # Case 5 — A LISTED GROUP THAT RENDERS NOTHING, alone. The same accounting from
  # the other end: coverage that quietly followed a renamed group into the void.
  # -------------------------------------------------------------------------
  if check_group_accounting "$d" selftest-alpha -- selftest-beta selftest-ghost >/dev/null 2>&1; then
    st_fail "did not flag a listed group the render does not produce"
  fi
  st_ok "a listed group that renders no such rule is caught"

  # -------------------------------------------------------------------------
  # Cases 6-9 exercise the coverage check over MINIMAL hand-written pairs rather
  # than the bundle, so each defect can be planted with the others genuinely
  # absent: mutating a name in the bundle's tests would trip BOTH the untested and
  # the stale arm at once, and either one firing would look like success.
  #
  # 🔴 EVERY FIXTURE HERE IS OTHERWISE VALID -- `rule_files` spelled right, each
  # covered alert asserted on both sides -- AND EVERY CASE ASSERTS ITS MESSAGE. The
  # coverage stage has several arms and exits on the first that trips, so a
  # fixture carrying a second, unintended defect is refused for THAT one, and an
  # exit-status-only assertion would read it as this case passing.
  # -------------------------------------------------------------------------
  d="$st/coverage"
  mkdir -p "$d"

  # st_expect_refusal <label> <message-fragment> <command>...
  st_expect_refusal() {
    local label="$1" want="$2" out
    shift 2
    if out="$("$@" 2>&1)"; then
      st_fail "$label: not refused"
    fi
    case "$out" in
    *"$want"*) ;;
    *) st_fail "$label: refused, but not for the reason under test ($want): $out" ;;
    esac
    st_ok "$label"
  }

  # Case 6 — AN ALERT NAMED IN NO UNIT TEST, alone.
  cat >"$d/two-alerts.yaml" <<'EOF'
groups:
  - name: selftest
    rules:
      - alert: CoveredAlert
        expr: up > 0
      - alert: UncoveredAlert
        expr: up > 1
EOF
  cat >"$d/covers-one.yaml" <<'EOF'
rule_files:
  - rendered-rules.yaml
tests:
  - alert_rule_test:
      - alertname: CoveredAlert
        exp_alerts:
          - exp_labels: {}
      - alertname: CoveredAlert
        exp_alerts: []
EOF
  st_expect_refusal "an alert named in no unit test is caught" \
    "appear in no unit test: UncoveredAlert" \
    check_alert_coverage selftest "$d/two-alerts.yaml" "$d/covers-one.yaml"

  # Case 7 — A UNIT TEST NAMING AN ALERT THAT NO LONGER RENDERS, alone. Its
  # assertions still pass: an alert that does not exist fires nothing.
  cat >"$d/one-alert.yaml" <<'EOF'
groups:
  - name: selftest
    rules:
      - alert: CoveredAlert
        expr: up > 0
EOF
  cat >"$d/covers-a-ghost.yaml" <<'EOF'
rule_files:
  - rendered-rules.yaml
tests:
  - alert_rule_test:
      - alertname: CoveredAlert
        exp_alerts:
          - exp_labels: {}
      - alertname: CoveredAlert
        exp_alerts: []
      - alertname: RemovedAlert
        exp_alerts: []
EOF
  st_expect_refusal "a stale unit test naming a removed alert is caught" \
    "no longer renders: RemovedAlert" \
    check_alert_coverage selftest "$d/one-alert.yaml" "$d/covers-a-ghost.yaml"

  # Case 8 — A GROUP WITH NO ALERTS AT ALL, alone. Recording rules only: every
  # set-difference below it is empty, so without this arm it passes vacuously.
  cat >"$d/no-alerts.yaml" <<'EOF'
groups:
  - name: selftest
    rules:
      - record: selftest:probe
        expr: up
EOF
  cat >"$d/empty-tests.yaml" <<'EOF'
rule_files:
  - rendered-rules.yaml
tests: []
EOF
  st_expect_refusal "a group defining no alerts is refused rather than passed vacuously" \
    "defines no alerts at all" \
    check_alert_coverage selftest "$d/no-alerts.yaml" "$d/empty-tests.yaml"

  # The counterweight for 6-8: the same minimal pair with nothing planted passes.
  # Without it, every refusal above is satisfied by a stage that refuses everything
  # hand-written.
  check_alert_coverage selftest "$d/one-alert.yaml" "$d/covers-one.yaml" >/dev/null ||
    st_fail "a minimal pair with every alert asserted on both sides was refused"
  st_ok "a minimal pair asserting each alert on both sides passes"

  # Case 9 — A MISSING UNIT-TEST FILE, alone. An unreadable tests file yields no
  # alert names, which is indistinguishable from full coverage unless it errors.
  #
  # 🔴 THIS ONE ASSERTS THE MESSAGE, NOT JUST THE EXIT STATUS, and that is the
  # difference between a control and a decoration. Measured by mutation: deleting
  # the explicit guard leaves the stage failing anyway — open() raises and python
  # exits non-zero — so an exit-status-only assertion SURVIVES the removal of the
  # thing it exists to pin, and would keep passing while the diagnosis degraded
  # into a stack trace nobody can act on.
  local out
  if out="$(check_alert_coverage selftest "$d/one-alert.yaml" "$d/does-not-exist.yaml" 2>&1)"; then
    st_fail "reported coverage against a unit-test file that does not exist"
  fi
  case "$out" in
  *"coverage check read nothing"*) ;;
  *) st_fail "a missing unit-test file failed, but not with a diagnosis naming it: $out" ;;
  esac
  st_ok "a missing unit-test file is refused with a diagnosis, not silent full coverage"

  # -------------------------------------------------------------------------
  # Case 10 — A SEMANTICALLY INVERTED RULE, alone. It parses, it renders, it is
  # fully covered by tests -- and it never fires on the state it exists to catch.
  # Everything above this line would pass it; only evaluating the expression does
  # not, which is why the unit tests exist at all.
  # -------------------------------------------------------------------------
  d="$st/inverted"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  chmod 644 "$d"/rule-*.yaml
  sed -i 's/dc_selftest_probe > 0/dc_selftest_probe < 0/' "$d/rule-selftest-alpha.yaml"
  grep -q 'dc_selftest_probe < 0' "$d/rule-selftest-alpha.yaml" ||
    st_fail "the inverted-rule mutation did not apply -- believe no verdict from this run"
  check_alert_coverage selftest-alpha "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml" >/dev/null ||
    st_fail "the inverted rule was caught by the COVERAGE check, so case 10 proves nothing about evaluation"
  if run_rule_tests selftest-alpha "$d/stage" "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml" >/dev/null 2>&1; then
    st_fail "a rule inverted so it can never fire still passed its own unit tests"
  fi
  st_ok "a rule that parses but can never fire is caught by the unit tests"

  # -------------------------------------------------------------------------
  # Cases 11-20 — THE ALWAYS-FIRING STAGE. Everything above this line accepts an
  # alert that can never be false: it is valid PromQL, every series in it is
  # spelled correctly, and a unit test asserting that it fires on the state it
  # names passes too, because it fires on every state.
  #
  # 🔴 CASE 11 IS THE REAL EXPRESSION, VERBATIM — the text that shipped in
  # v0.15.0 and fired permanently on every instance at severity critical, not a
  # probe written to resemble it. A guard tested only against expressions its own
  # author invented is tested against that author's model of the defect. The four
  # cases after it are the respellings that walked past the regex version of this
  # check before it was removed, each planted alone.
  # -------------------------------------------------------------------------
  d="$st/always-firing"
  rm -rf "$d"
  mkdir -p "$d"

  # st_af_file <path> <alert-name> <expr> — one rule file, one alert. The
  # expression is single-quoted because a bare `# comment` in YAML is a YAML
  # comment, which would truncate case 14 into something that is not the case.
  st_af_file() {
    printf "groups:\n  - name: selftest\n    rules:\n      - alert: %s\n        expr: '%s'\n" \
      "$2" "$3" >"$1"
  }

  # st_af_expect_finding <label> <alert-name> <expr> <message-fragment>
  #
  # Requires exit 1 specifically. 🔴 NOT "non-zero": exit 2 is this tool saying it
  # could not answer, and a self-test that accepts either would keep passing if
  # every case degraded into a broken instrument. The message is asserted for the
  # same reason — a guard that rejects everything satisfies the status alone.
  st_af_expect_finding() {
    local label="$1" name="$2" expr="$3" want="$4" rc=0 out
    st_af_file "$d/probe.yaml" "$name" "$expr"
    grep -q "alert: $name" "$d/probe.yaml" ||
      st_fail "the $label fixture did not write -- believe no verdict from this run"
    out="$(check_always_firing 1 "$d/probe.yaml" 2>&1)" || rc=$?
    [ "$rc" -eq 1 ] || st_fail "$label: expected exit 1 (a finding), got $rc: $out"
    case "$out" in
    *"$name"*) ;;
    *) st_fail "$label: the finding does not name the alert it is about: $out" ;;
    esac
    case "$out" in
    *"$want"*) ;;
    *) st_fail "$label: caught, but not for the reason it names ($want): $out" ;;
    esac
    st_ok "$label"
  }

  # 🔴 `namespace="devicechain"` IS HISTORY, NOT A LIVE NAMESPACE, AND IT MUST NOT BE
  # UPDATED. This string is the expression that shipped in v0.15.0, character for
  # character, and "verbatim" is the whole claim the case rests on — edited to match
  # today's conventions it becomes one more expression this author wrote to RESEMBLE the
  # defect, which is exactly what the paragraph above says is not good enough.
  #
  # An instance called `devicechain` did run in a namespace of that name then; instance
  # namespaces now carry a `dci-` prefix, so the same alert today would say
  # `dci-devicechain`. Nothing here evaluates the selector — check_always_firing reads the
  # SHAPE of the expression — so the stale label cannot change a verdict. It is called out
  # because a sweep for `namespace="devicechain"` will land here, and this is the one hit
  # that is meant to stay.
  st_af_expect_finding "the shipped always-firing expression, verbatim" DeadLetterStoreLosing \
    'sum(rate(devicechain_usermanagement_dead_letters_unstored_total{namespace="devicechain"}[5m])) or vector(0) > 0' \
    'left-hand side of the top-level `or`'

  st_af_expect_finding "a parenthesised vector operand" ParenthesisedVector \
    'sum(rate(x[5m])) or (vector(0)) > 0' \
    'left-hand side of the top-level `or`'

  st_af_expect_finding "a space before the vector argument list" SpacedVector \
    'sum(rate(x[5m])) or vector (0) > 0' \
    'left-hand side of the top-level `or`'

  st_af_expect_finding "a PromQL comment after the expression" CommentedExpr \
    'sum(rate(x[5m])) or vector(0) > 0 # defaulting to zero' \
    'left-hand side of the top-level `or`'

  st_af_expect_finding "a comparison carrying the bool modifier" BoolComparison \
    'sum(rate(x[5m])) > bool 0' \
    '`bool` modifier'

  # Case 16 — A FOLDED `expr: >` BLOCK, alone. The `>` here is a YAML block-scalar
  # marker and not a comparison at all; the regex version of this check read it as
  # one and passed the alert. A parser sees the folded string, so the shape it
  # actually contains is what gets checked.
  cat >"$d/probe.yaml" <<'EOF'
groups:
  - name: selftest
    rules:
      - alert: FoldedExpr
        expr: >
          sum(rate(x[5m])) or vector(0) > 0
EOF
  grep -q 'expr: >' "$d/probe.yaml" ||
    st_fail "the folded-block fixture did not write -- believe no verdict from this run"
  rc=0
  out="$(check_always_firing 1 "$d/probe.yaml" 2>&1)" || rc=$?
  [ "$rc" -eq 1 ] || st_fail "a folded expr block: expected exit 1, got $rc: $out"
  case "$out" in
  *FoldedExpr*'left-hand side of the top-level `or`'*) ;;
  *) st_fail "a folded expr block was not caught with a located diagnosis: $out" ;;
  esac
  st_ok "an always-firing expression written as a folded YAML block is caught"

  # -------------------------------------------------------------------------
  # Case 17 — THE COUNTERWEIGHT, and it carries as much weight as the six kills
  # above: every kill is satisfied just as well by a checker that rejects
  # everything. Each of these is a shape this chart ships or would legitimately
  # ship.
  #
  # 🔴 `(… or vector(0)) > 0` IS NOT A NEAR-MISS OF THE DEFECT, IT IS ITS
  # CORRECTLY PARENTHESISED FORM, and the sign-in rule ships it. The clause is
  # inert for alerting -- an empty result and a false one leave an alert in the
  # same state -- which is why the dead-letter rules dropped it; but a rule that
  # carries it is not wrong, and a gate that refused it would be refusing a
  # correct rule for resembling a broken one.
  # -------------------------------------------------------------------------
  cat >"$d/clean.yaml" <<'EOF'
groups:
  - name: selftest
    rules:
      - record: selftest:ratio
        expr: a / b
      - alert: CorrectlyParenthesised
        expr: (sum(rate(x[5m])) or vector(0)) > 0
      - alert: SummedAcrossServices
        expr: (sum(rate(a[5m])) or vector(0)) + (sum(rate(b[5m])) or vector(0)) > 0
      - alert: DeadMansSwitch
        expr: vector(1)
      - alert: SeriesIsAbsent
        expr: absent(up{job="dc"})
      - alert: UnlessGuarded
        expr: group by (pod) (a) unless group by (pod) (b)
      - alert: AndOnGuarded
        expr: max(a) < 3 and on() max(b) > 1
      - alert: OrBetweenTwoPredicates
        expr: max(a) == 0 or absent(a)
        keep_firing_for: 10m
EOF
  check_always_firing 7 "$d/clean.yaml" >/dev/null ||
    st_fail "a legitimate rule file was rejected -- a guard that flags the whole corpus is a guard nobody keeps"
  st_ok "correctly parenthesised, dead-man's-switch, absent, unless, and-on and or-between-predicates alerts all pass"

  # -------------------------------------------------------------------------
  # Case 18 — THE LIVENESS FLOOR, alone. Zero findings is what a clean corpus
  # reports AND what a run over rules that stopped being rendered reports. This
  # asks for one more alert than the clean file holds and requires exit 2, which
  # is the code that means "no opinion", distinct from both 0 and 1.
  # -------------------------------------------------------------------------
  rc=0
  out="$(check_always_firing 8 "$d/clean.yaml" 2>&1)" || rc=$?
  [ "$rc" -eq 2 ] || st_fail "a run that read fewer alerts than its floor exited $rc, not 2: $out"
  case "$out" in
  *"expected at least 8"*) ;;
  *) st_fail "the floor failed without saying what it expected: $out" ;;
  esac
  st_ok "a run that read fewer alerts than its floor reports a broken instrument, not a clean tree"

  # -------------------------------------------------------------------------
  # Case 19 — A FILE READ ONLY IN PART, alone. The removed regex version scraped
  # expressions by looking ahead to `for|labels|annotations|record`, so an alert
  # whose expr was last or was followed by `keep_firing_for:` was skipped in
  # silence — and it still PRINTED A COUNT, which reads as coverage. Here a second
  # YAML document holds an alert the tree walk never reaches, and the raw-text
  # count disagrees with the walk.
  # -------------------------------------------------------------------------
  cat >"$d/truncated.yaml" <<'EOF'
groups:
  - name: first
    rules:
      - alert: Reached
        expr: up == 0
---
groups:
  - name: second
    rules:
      - alert: NeverReached
        expr: sum(rate(x[5m])) or vector(0) > 0
EOF
  rc=0
  out="$(check_always_firing 1 "$d/truncated.yaml" 2>&1)" || rc=$?
  [ "$rc" -eq 2 ] || st_fail "a partially-read rule file exited $rc, not 2: $out"
  case "$out" in
  *'`alert:` key(s)'*) ;;
  *) st_fail "a partially-read file failed without naming the disagreeing counts: $out" ;;
  esac
  st_ok "a rule file the walk reads only part of is refused rather than reported on"

  # -------------------------------------------------------------------------
  # Case 20 — NO RULE FILES AT ALL, alone. "Nothing to check" must never be
  # spelled the same way as "nothing wrong", at either level.
  # -------------------------------------------------------------------------
  rc=0
  out="$(check_always_firing 1 2>&1)" || rc=$?
  [ "$rc" -eq 2 ] || st_fail "a run with no rule files exited $rc, not 2: $out"
  st_ok "a run with no rule files is refused rather than passed"

  # -------------------------------------------------------------------------
  # Cases 21-23 — A ONE-SIDED OR UNLOADED TESTS FILE, each planted alone on the
  # clean bundle, whose alpha tests assert SelfTestProbeFiring on both sides.
  # Every mutation is grep-asserted, for the reason the header gives.
  #
  # 🔴 DRIVEN THROUGH run_rule_tests, the entry point the real run uses, not
  # through check_alert_coverage alone. Calling the check directly proved the
  # check works and nothing about whether the real run calls it; with it wired
  # in there, deleting that call makes these three cases fail. Cases 21 and 22
  # pass promtool unrefused, so only the coverage arm can refuse them.
  # -------------------------------------------------------------------------

  # Case 21 — NO FIRING ASSERTION. The firing case is deleted, so only
  # `exp_alerts: []` remains -- the shape that passes promtool against a rule
  # that can never fire, and against a file that loaded no rules at all.
  d="$st/no-firing"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  python3 - "$d/alpha-tests.yaml" <<'PY'
import sys, yaml
p = sys.argv[1]
doc = yaml.safe_load(open(p, encoding="utf-8"))
doc["tests"] = [c for c in doc["tests"] if not any(a.get("exp_alerts") for a in c["alert_rule_test"])]
yaml.safe_dump(doc, open(p, "w", encoding="utf-8"))
PY
  grep -q 'exp_labels' "$d/alpha-tests.yaml" &&
    st_fail "the no-firing mutation did not apply -- believe no verdict from this run"
  grep -q 'exp_alerts: \[\]' "$d/alpha-tests.yaml" ||
    st_fail "the no-firing mutation removed the quiet case too, so it is not planted alone"
  st_expect_refusal "an alert asserted only to stay quiet is refused" \
    "never asserted to FIRE: SelfTestProbeFiring" \
    run_rule_tests selftest-alpha "$d/stage" "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml"

  # Case 22 — NO QUIET ASSERTION. The mirror image: a rule that fires on every
  # state satisfies a tests file that only ever asks it to fire.
  d="$st/no-quiet"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  python3 - "$d/alpha-tests.yaml" <<'PY'
import sys, yaml
p = sys.argv[1]
doc = yaml.safe_load(open(p, encoding="utf-8"))
doc["tests"] = [c for c in doc["tests"] if all(a.get("exp_alerts") for a in c["alert_rule_test"])]
yaml.safe_dump(doc, open(p, "w", encoding="utf-8"))
PY
  grep -q 'exp_alerts: \[\]' "$d/alpha-tests.yaml" &&
    st_fail "the no-quiet mutation did not apply -- believe no verdict from this run"
  grep -q 'exp_labels' "$d/alpha-tests.yaml" ||
    st_fail "the no-quiet mutation removed the firing case too, so it is not planted alone"
  st_expect_refusal "an alert asserted only to fire is refused" \
    "never asserted to stay QUIET: SelfTestProbeFiring" \
    run_rule_tests selftest-alpha "$d/stage" "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml"

  # Case 23 — A MISSPELLED `rule_files`, alone. promtool loads a file that is not
  # there as zero rules, without an error.
  d="$st/misspelled-rule-files"
  st_bundle "$d"
  extract_rules "$d/rendered.yaml" "$d" selftest-alpha selftest-beta >/dev/null ||
    st_fail "the extractor failed for a reason other than the one under test"
  sed -i 's/^  - rendered-rules.yaml$/  - rendered-rule.yaml/' "$d/alpha-tests.yaml"
  grep -q '^  - rendered-rule.yaml$' "$d/alpha-tests.yaml" ||
    st_fail "the misspelled-rule_files mutation did not apply -- believe no verdict from this run"
  st_expect_refusal "a tests file naming a rule file that is not staged is refused" \
    "must be exactly [rendered-rules.yaml]" \
    run_rule_tests selftest-alpha "$d/stage" "$d/rule-selftest-alpha.yaml" "$d/alpha-tests.yaml"

  # Case 24 — A LIVENESS FLOOR THAT ONE FILE CAN CLEAR, alone. The clean bundle's
  # alpha file holds one alert, so a floor of 1 is met by reading alpha alone and
  # no longer shows that the whole render was read.
  d="$st/clean"
  st_expect_refusal "a floor not above the largest rule file is refused" \
    "is not above the largest single rule file" \
    check_alert_census 1 "$d/rule-selftest-alpha.yaml" "$d/rule-selftest-beta.yaml"

  # -------------------------------------------------------------------------
  # Case 25 — A RANGE FUNCTION THAT COLLAPSES METRIC NAMES, alone, and verbatim:
  # ProcessorLoopDropping as it shipped in v1.8.0-rc.1. increase() drops __name__,
  # device-management runs several loops whose *_messages_total series share every
  # other label, and Prometheus refused the evaluation on every instance ("vector
  # cannot contain metrics with the same labelset"). promtool parsed it and its unit
  # tests passed, because their series carried one metric name per target.
  # Its counterweight, the same selector with the name carried into a label inside a
  # subquery, must come back clean through the same entry point.
  # -------------------------------------------------------------------------
  d="$st/always-firing"
  st_af_expect_finding "a range function collapsing several metric names, verbatim" ProcessorLoopDropping \
    'sum by (job) (increase({__name__=~"devicechain_[a-z0-9]+_[a-z0-9_]+_messages_total",__name__!="devicechain_devicestate_state_messages_total",result="dropped",namespace="dci-devicechain"}[15m])) > 0' \
    'cannot be evaluated because `increase(...)` drops the metric name'
  st_af_file "$d/probe.yaml" ProcessorLoopDropping \
    'sum by (job) (increase(label_replace({__name__=~"devicechain_[a-z0-9]+_[a-z0-9_]+_messages_total",__name__!="devicechain_devicestate_state_messages_total",result="dropped",namespace="dci-devicechain"}, "metric", "$1", "__name__", "(.+)")[15m:15s])) > 0'
  grep -q 'label_replace' "$d/probe.yaml" ||
    st_fail "the collapsed-names counterweight fixture did not write -- believe no verdict from this run"
  check_always_firing 1 "$d/probe.yaml" >/dev/null ||
    st_fail "the name-carrying form of ProcessorLoopDropping was refused"
  st_ok "the same selector with the name carried into a label passes"

  echo "self-test passed: $st_passed checks -- every planted defect caught, each alone, and every clean input passed"
}

if [ "${1:-}" = "--self-test" ]; then
  self_test
  exit 0
fi

# ---------------------------------------------------------------------------
# The real check.
# ---------------------------------------------------------------------------
say "rendering the chart's PrometheusRules"

# The chart refuses to render without an instance root key (ADR-059). A throwaway
# one is correct here: nothing is deployed and the rules do not reference it.
root_key="$(head -c 32 /dev/urandom | base64)"

helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" \
  >"$work/rendered.yaml" 2>"$work/render.err" ||
  fail "rendering the chart failed:$(printf '\n%s' "$(cat "$work/render.err")")"

# The rule files this repository knows it ships. Literal, not derived from what
# rendered: deriving it would restate the render's own output and assert nothing.
required_groups=(uniform-signals notification-management database-backup database-storage jetstream-replication database-control-plane command-delivery tenant-purge sign-in jetstream-delivery governance dead-letter event-processing event-sources device-management container-restarts area-availability safety-gates edge device-state update-management broker event-management token-audience payload-decoder bulk-changes area-mint control-admission)

extract_rules "$work/rendered.yaml" "$work" "${required_groups[@]}" ||
  fail "the chart did not render the PrometheusRules this check requires"

rule_list="$(collect_rule_files "$work")" || fail "no rule files were written; nothing would have been checked"
mapfile -t rule_files <<<"$rule_list"

chmod 644 "${rule_files[@]}"

say "checking ${#rule_files[@]} PrometheusRule(s) with promtool"
run_promtool "${rule_files[@]}" || fail "promtool rejected a rule group.

A group Prometheus cannot parse is rejected ENTIRELY -- every alert in it, not
just the broken one -- and it fails in the server's log rather than anywhere a
cluster operator would see. The object stays present and healthy-looking and the
alerts never fire."

note "every rendered rule group parses"

# ---------------------------------------------------------------------------
# ALWAYS-FIRING ALERTS. Parsing is not meaning, in the other direction from the
# unit tests below: an expression that can never return NOTHING is an alert that
# is permanently firing, because Prometheus fires on the PRESENCE of a sample.
#
# 🔴 THE FLOOR IS THE LIVENESS PROBE, and it is not decoration. Zero findings is
# what a clean corpus reports and also what a run over a chart that stopped
# rendering its rules reports.
#
# 🔴 IT IS SET BELOW TODAY'S CORPUS ON PURPOSE, and it is bounded on both sides by
# checks rather than by numbers in this comment (the numbers once written here
# went stale within a release). check_alert_census, just below, prints the count and
# REFUSES a floor that is not strictly above the largest single rule file -- so a
# run that read only one file can never clear it. And check_always_firing itself
# refuses a render holding fewer alerts than the floor. Between the two, what
# trips it is the corpus moving far enough to meet it from either side: the
# largest single file growing to the floor (the census asks for a higher one), or
# removals taking the whole render below it. Everyday churn well inside those
# bounds does not.
#
# A floor set AT the current count would be a tripwire on legitimate editing
# rather than a liveness probe. Every rule addition would have to raise it (this
# is a `>=` test, so in fact only removals trip it -- but the reflex it teaches is
# the same), and a probe people have to keep editing to get past is a probe people
# route around. What it must catch is the check going blind, not a maintainer
# deleting an alert on purpose.
#
# The other blindness modes are closed elsewhere, which is what lets this one stay
# loose: no rule files at all is refused outright, the extractor's required-groups
# control catches a group that stopped rendering, and the per-file cross-count
# catches a file the walk reads only part of.
always_firing_floor=40
say "counting the rendered alerts"
check_alert_census "$always_firing_floor" "${rule_files[@]}" ||
  fail "the always-firing check's liveness floor no longer proves the whole render was read"

say "checking every rendered alert for a reachable false state"
check_always_firing "$always_firing_floor" "${rule_files[@]}" || {
  status=$?
  if [ "$status" -eq 2 ]; then
    fail "the always-firing check could not run, so the rules were NOT checked.

This is the instrument reporting that it has no opinion, which is deliberately not
spelled the same way as a clean result."
  fi
  fail "promqlguard refused an alerting rule (its reason is printed above): either it
can never return nothing, which means it is always firing, or a range function in it
collapses several metric names into identical label sets, which means Prometheus
refuses to evaluate it on a real instance and it can never fire.

An always-firing alert is worse than a missing one: it trains whoever receives the
page to ignore the channel it arrives on, and the alerts that matter arrive there
too. A collapsing one is a missing alert that also keeps PrometheusRuleFailures
firing. Both are valid PromQL that promtool accepts."
}

# ---------------------------------------------------------------------------
# UNIT TESTS. Parsing is not meaning.
#
# `check rules` never evaluates an expression against a single sample, so a rule
# can parse perfectly and be semantically inverted. That is not hypothetical: the
# first version of the database-backup rules parsed, linted, rendered, and was
# GREEN on the exact failure it was written to catch -- a Cluster whose backup
# configuration had been deleted, where CloudNativePG's archive_command returns 0
# for every segment and pg_stat_archiver reports healthy archiving forever.
#
# The tests feed synthetic series for that state and for the healthy and idle
# states that must stay quiet.
# ---------------------------------------------------------------------------
# Which rendered group is exercised by which test file. Each pair runs on its own,
# against its own group -- NOT against a concatenation of them all, because these
# files encode one group's semantics each and an unrelated rule's labels showing up
# in the results would be a failure here for no reason.
declare -A rule_tests=(
  [uniform-signals]="$repo_root/hack/testdata/prometheus-rules-uniform-signals-tests.yaml"
  [notification-management]="$repo_root/hack/testdata/prometheus-rules-notification-management-tests.yaml"
  [database-backup]="$repo_root/hack/testdata/prometheus-rules-tests.yaml"
  [database-storage]="$repo_root/hack/testdata/prometheus-rules-storage-tests.yaml"
  [database-control-plane]="$repo_root/hack/testdata/prometheus-rules-control-plane-tests.yaml"
  [command-delivery]="$repo_root/hack/testdata/prometheus-rules-command-delivery-tests.yaml"
  [tenant-purge]="$repo_root/hack/testdata/prometheus-rules-tenant-purge-tests.yaml"
  [sign-in]="$repo_root/hack/testdata/prometheus-rules-sign-in-tests.yaml"
  [jetstream-delivery]="$repo_root/hack/testdata/prometheus-rules-jetstream-delivery-tests.yaml"
  [governance]="$repo_root/hack/testdata/prometheus-rules-governance-tests.yaml"
  [dead-letter]="$repo_root/hack/testdata/prometheus-rules-dead-letter-tests.yaml"
  [event-processing]="$repo_root/hack/testdata/prometheus-rules-event-processing-tests.yaml"
  [jetstream-replication]="$repo_root/hack/testdata/prometheus-rules-replication-tests.yaml"
  [event-sources]="$repo_root/hack/testdata/prometheus-rules-event-sources-tests.yaml"
  [container-restarts]="$repo_root/hack/testdata/prometheus-rules-container-restarts-tests.yaml"
  [area-availability]="$repo_root/hack/testdata/prometheus-rules-area-availability-tests.yaml"
  [safety-gates]="$repo_root/hack/testdata/prometheus-rules-safety-gates-tests.yaml"
  [edge]="$repo_root/hack/testdata/prometheus-rules-edge-tests.yaml"
  [device-management]="$repo_root/hack/testdata/prometheus-rules-device-management-tests.yaml"
  [device-state]="$repo_root/hack/testdata/prometheus-rules-device-state-tests.yaml"
  [update-management]="$repo_root/hack/testdata/prometheus-rules-update-management-tests.yaml"
  [broker]="$repo_root/hack/testdata/prometheus-rules-broker-tests.yaml"
  [event-management]="$repo_root/hack/testdata/prometheus-rules-event-management-tests.yaml"
  [token-audience]="$repo_root/hack/testdata/prometheus-rules-token-audience-tests.yaml"
  [payload-decoder]="$repo_root/hack/testdata/prometheus-rules-payload-decoder-tests.yaml"
  [bulk-changes]="$repo_root/hack/testdata/prometheus-rules-bulk-changes-tests.yaml"
  [area-mint]="$repo_root/hack/testdata/prometheus-rules-area-mint-tests.yaml"
  [control-admission]="$repo_root/hack/testdata/prometheus-rules-control-admission-tests.yaml"
)

# 🔴 AND THE GROUPS THAT ARE KNOWINGLY UNTESTED, NAMED. Without this list the loop
# below is a loop over whatever has tests, so a NEW rule file -- the moment most
# likely to ship a semantically inverted alert -- would be skipped in silence and
# the run would still be green. That is the same silent-exemption shape the
# `required` positive control above exists to close, reached from the other end:
# there, a group that stopped rendering; here, a group that never got tests.
#
# Adding a rule file therefore forces a decision. Write tests for it, or write it
# down here as a known gap. Both are fine; drifting past the question is not.
#
# EMPTY, and kept as an empty list rather than deleted: every rendered group is
# unit-tested, and the list is what makes the next rule file answer the question.
untested_groups=()

check_group_accounting "$work" "${!rule_tests[@]}" -- "${untested_groups[@]}" ||
  fail "the rendered rule groups and the coverage lists in this script do not line up"

for group in "${!rule_tests[@]}"; do
  tests_file="${rule_tests[$group]}"

  say "running the $group rule unit tests"
  status=0
  run_rule_tests "$group" "$work/t-$group" "$work/rule-$group.yaml" "$tests_file" || status=$?
  [ "$status" -eq 3 ] &&
    fail "the $group rule unit tests do not cover every alert both ways, or do not load the rendered rules"
  [ "$status" -eq 0 ] ||
    fail "a $group alerting rule does not behave as specified.

These tests are the only thing in the repository that evaluates an alert
expression. A failure here means a rule fires when it should not, or -- far worse
-- stays silent on a state this platform is supposed to catch."

  note "the $group rules fire on the states they claim to"
  if [ "$group" = uniform-signals ]; then
    check_uniform_signal_controls "$work/rule-$group.yaml" "$tests_file" "$work/uniform-controls"
  fi
done

# The held rollout owns the switch schema. Until it lands, supply just
# that property in the test chart. The default render above uses the real schema.
if grep -q 'alert: Parquet' "$work/rule-event-management.yaml"; then
  fail "the default render carries Parquet alerts"
fi
pqwork="$work/parquet"
mkdir -p "$pqwork/chart"
cp -R "$chart"/{Chart.yaml,values.yaml,templates,dashboards} "$pqwork/chart/"
python3 - "$chart/values.schema.json" "$pqwork/chart/values.schema.json" <<'PARQUET'
import json, sys
schema = json.load(open(sys.argv[1], encoding="utf-8"))
area = schema["properties"]["functionalAreas"]["additionalProperties"]["properties"]
area.setdefault("parquetExport", {"type": "object", "properties": {"enabled": {"type": "boolean"}}})
with open(sys.argv[2], "w", encoding="utf-8") as f:
    json.dump(schema, f)
PARQUET
helm template dc "$pqwork/chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" \
  --set functionalAreas.event-management.parquetExport.enabled=true >"$pqwork/enabled.yaml" ||
  fail "rendering the Parquet rules failed"
extract_rules "$pqwork/enabled.yaml" "$pqwork" event-management >/dev/null ||
  fail "missing event-management rules with Parquet enabled"
python3 - "$pqwork/rule-event-management.yaml" "$pqwork/export.yaml" <<'PARQUET'
import sys, yaml
groups = yaml.safe_load(open(sys.argv[1], encoding="utf-8"))["groups"]
with open(sys.argv[2], "w", encoding="utf-8") as f:
    yaml.safe_dump({"groups": [g for g in groups if g["name"] == "devicechain.parquet"]}, f)
PARQUET
run_rule_tests parquet "$pqwork/test" "$pqwork/export.yaml" \
  "$repo_root/hack/testdata/prometheus-rules-parquet-tests.yaml" ||
  fail "Parquet alert tests failed"

# ---------------------------------------------------------------------------
# VOLUME-SNAPSHOT BASE BACKUPS. Everything above runs against the DEFAULT render,
# where metrics.databaseBackupSnapshots is false -- so the snapshot rules are not in
# it, and PostgresNoRecentBaseBackup carries its daily threshold. Both have to be
# checked from a second render with the value on, or the snapshot rules ship having
# been parsed, tested and guarded by nothing.
# ---------------------------------------------------------------------------
say "rendering the chart with volume-snapshot base backups"
snapwork="$work/snapshots"
mkdir -p "$snapwork"
chmod 755 "$snapwork"
helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" \
  --set metrics.databaseBackupSnapshots=true >"$snapwork/rendered.yaml" 2>"$snapwork/render.err" ||
  fail "rendering the chart with metrics.databaseBackupSnapshots=true failed:$(printf '\n%s' "$(cat "$snapwork/render.err")")"
extract_rules "$snapwork/rendered.yaml" "$snapwork" database-backup database-snapshot-backup >/dev/null ||
  fail "the snapshot render did not render the snapshot-backup PrometheusRule"
# Opt-in, both ways: the default render must not carry it.
[ ! -e "$work/rule-database-snapshot-backup.yaml" ] ||
  fail "the DEFAULT render carries the snapshot-backup rules; they are for clusters installed with --backup-snapshot-class only"
snap_rules="$snapwork/rule-database-snapshot-backup.yaml"
chmod 644 "$snapwork"/rule-*.yaml
run_promtool "$snap_rules" || fail "promtool rejected the snapshot-backup rule group"
check_always_firing 3 "$snap_rules" || fail "a snapshot-backup alert can never return nothing or cannot be evaluated, or the check could not run"
status=0
run_rule_tests database-snapshot-backup "$snapwork/t" "$snap_rules" \
  "$repo_root/hack/testdata/prometheus-rules-snapshot-tests.yaml" || status=$?
[ "$status" -eq 3 ] &&
  fail "the snapshot-backup rule unit tests do not cover every alert both ways, or do not load the rendered rules"
[ "$status" -eq 0 ] || fail "a snapshot-backup alerting rule does not behave as specified"
note "the snapshot-backup rules fire on the states they claim to"

# PostgresNoRecentBaseBackup reads the barman plugin's series, which only the
# object-store base backup moves -- weekly when snapshots take the daily slot. Its
# threshold is read out of each render: 36h by default, 8.5 days with snapshots.
base_backup_threshold() { # <rule-file> -> the threshold in seconds, or nothing
  python3 - "$1" <<'PY'
import re, sys, yaml
for g in yaml.safe_load(open(sys.argv[1], encoding="utf-8"))["groups"]:
    for r in g.get("rules", []):
        if r.get("alert") == "PostgresNoRecentBaseBackup":
            m = re.search(r">\s*(\d+)\s*$", r["expr"].strip())
            print(m.group(1) if m else "")
PY
}
got="$(base_backup_threshold "$work/rule-database-backup.yaml")"
[ "$got" = "129600" ] ||
  fail "PostgresNoRecentBaseBackup's default threshold is '${got}', not 129600 (36h against a daily base backup)"
got="$(base_backup_threshold "$snapwork/rule-database-backup.yaml")"
[ "$got" = "734400" ] ||
  fail "with volume-snapshot base backups PostgresNoRecentBaseBackup's threshold is '${got}', not 734400 (8.5 days against the weekly object-store base backup); at 36h it fires six days a week"
note "the base-backup threshold follows the object-store schedule: 36h daily, 8.5 days weekly"

# ---------------------------------------------------------------------------
# A VALUE THE UNIT TESTS CANNOT REACH. They run against the DEFAULT render, and
# TenantPurgeStalled's threshold is derived from a value (twice the tenant-purge
# token hold) whose "0 means use the default" reading lives in the service. An
# explicit 0 once rendered the threshold as 0, which fires 15 minutes after every
# deletion opens. So both directions are rendered here: 0 must give the default
# threshold, and a set value must still be honoured -- the counterweight that keeps
# a `default` from swallowing every real value.
# ---------------------------------------------------------------------------
say "rendering TenantPurgeStalled with an explicit 0 and a set token hold"
purge_threshold() { # <tokenHoldSeconds> -> the rendered threshold, or nothing
  helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" \
    --set "functionalAreas.user-management.config.tenantPurge.tokenHoldSeconds=$1" \
    -s templates/prometheusrule-tenant-purge.yaml |
    sed -n 's/.*tenant_purge_oldest_age_seconds{[^}]*}) > \([0-9][0-9]*\)$/\1/p'
}
got="$(purge_threshold 0)"
[ "$got" = "86400" ] ||
  fail "tokenHoldSeconds: 0 rendered TenantPurgeStalled's threshold as '${got}', not 86400 (twice the 12h default)"
got="$(purge_threshold 3600)"
[ "$got" = "7200" ] ||
  fail "tokenHoldSeconds: 3600 rendered TenantPurgeStalled's threshold as '${got}', not 7200"
note "an explicit 0 renders the default threshold, and a set hold is still doubled"

# TenantPurgeCoordinatorFailing's window is three passes (never under 10m) and its `for`
# two windows (never under 30m), from the same service setting the coordinator ticks on.
# 0 means the default and a negative means disabled, and both must render the default
# rather than a zero-length window, which promtool would reject or which would never fire.
# The largest interval the schema accepts must still render durations Prometheus accepts.
say "rendering TenantPurgeCoordinatorFailing from the pass interval"
purge_fail_window() { # <intervalSeconds> -> "<window> <for>", or nothing
  helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" \
    --set "functionalAreas.user-management.config.tenantPurge.intervalSeconds=$1" \
    -s templates/prometheusrule-tenant-purge.yaml |
    awk '/alert: TenantPurgeCoordinatorFailing/{f=1} f&&/expr:/{match($0,/\[[0-9]+s\]/); w=substr($0,RSTART+1,RLENGTH-3)} f&&/for:/{sub(/.*for: /,""); sub(/s$/,""); print w" "$0; f=0}'
}
for want in "0:600 1800" "-1:600 1800" "60:600 1800" "600:1800 3600" "1537228672:4611686016 9223372032" "9223372036:9223372036 9223372036"; do
  got="$(purge_fail_window "${want%%:*}")"
  [ "$got" = "${want#*:}" ] ||
    fail "intervalSeconds: ${want%%:*} rendered TenantPurgeCoordinatorFailing's window/for as '${got}', not '${want#*:}'"
done
note "the coordinator-failure window follows the pass interval, and 0 or disabled render the default"

# The update-management rules render only when the area is part of the instance AND metrics
# and alerts are on. A rule over series nobody exports evaluates empty and never fires, so
# the ABSENT directions are asserted as firmly as the present ones, and the counterweight
# (the default and full profiles DO render it) keeps the gate from swallowing every render.
say "rendering the update-management rules under each gate"
update_alerts() { # <helm --set args...> -> number of Update* alerts rendered
  helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" "$@" |
    grep -c '^ *- alert: Update' || true
}
for want in "default:4:" "full:4:--set profile=full --set instance.areaDatabaseSecrets.automation=dci-devicechain-rdb-automation --set instance.config.infrastructure.nats.auth.areaLogins=true --set ingress.enabled=true --set ingress.host=dc.example.test" "telemetry:0:--set profile=telemetry" "ingest-only:0:--set profile=ingest-only" \
  "alerts-off:0:--set metrics.alerts=false" "metrics-off:0:--set metrics.enabled=false"; do
  label="${want%%:*}"; rest="${want#*:}"; n="${rest%%:*}"; args="${rest#*:}"
  # shellcheck disable=SC2086 # the --set arguments are deliberately word-split
  got="$(update_alerts $args)"
  [ "$got" = "$n" ] ||
    fail "the $label render holds $got update-management alert(s), want $n"
done
note "update-management alerts render in default and full, and in no other gate state"

# ---------------------------------------------------------------------------
# THE AUTOMATION AREA. It is opt-in: only the full profile (or --enable-area
# automation) runs it, so its rules are not in the DEFAULT render and everything
# above -- promtool, the always-firing guard, the unit tests, the group
# accounting -- has read none of them. They are checked from a render of the full
# profile, the way the snapshot rules are checked from a render of their own, or
# they ship having been parsed, tested and guarded by nothing.
# ---------------------------------------------------------------------------
say "rendering the chart with the automation area"
automation_alert_count=5
full_profile=(--set profile=full --set instance.areaDatabaseSecrets.automation=dci-devicechain-rdb-automation
  --set instance.config.infrastructure.nats.auth.areaLogins=true --set ingress.enabled=true --set ingress.host=dc.example.test)
autowork="$work/automation"
mkdir -p "$autowork"
chmod 755 "$autowork"
helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" \
  "${full_profile[@]}" >"$autowork/rendered.yaml" 2>"$autowork/render.err" ||
  fail "rendering the chart with the full profile failed:$(printf '\n%s' "$(cat "$autowork/render.err")")"
extract_rules "$autowork/rendered.yaml" "$autowork" automation >/dev/null ||
  fail "the full-profile render did not render the automation PrometheusRule"
# Opt-in, both ways: the default render must not carry it.
[ ! -e "$work/rule-automation.yaml" ] ||
  fail "the DEFAULT render carries the automation rules; the area is not part of the default profile, so they would watch series nobody exports"
auto_rules="$autowork/rule-automation.yaml"
chmod 644 "$autowork"/rule-*.yaml
run_promtool "$auto_rules" || fail "promtool rejected the automation rule group"
# The floor is this group's own alert count: a file read only in part does not clear it.
check_always_firing "$automation_alert_count" "$auto_rules" || fail "an automation alert can never return nothing or cannot be evaluated, or the check could not run"
status=0
run_rule_tests automation "$autowork/t" "$auto_rules" \
  "$repo_root/hack/testdata/prometheus-rules-automation-tests.yaml" || status=$?
[ "$status" -eq 3 ] &&
  fail "the automation rule unit tests do not cover every alert both ways, or do not load the rendered rules"
[ "$status" -eq 0 ] || fail "an automation alerting rule does not behave as specified"
note "the automation rules fire on the states they claim to"

# The gate, in every direction: present with the area, absent without it and with
# metrics or alerts off. The count is of the group's own alerts.
say "rendering the automation rules under each gate"
automation_alerts() { # <helm --set args...> -> number of alerts in the automation PrometheusRule
  local out
  out="$(mktemp -d)"
  helm template dc "$chart" --set "instance.config.infrastructure.secrets.rootKey=$root_key" "$@" >"$out/rendered.yaml" ||
    { rm -rf "$out"; echo "render-failed"; return; }
  extract_rules "$out/rendered.yaml" "$out" >/dev/null || { rm -rf "$out"; echo "extract-failed"; return; }
  if [ -e "$out/rule-automation.yaml" ]; then
    grep -c '^ *- alert: ' "$out/rule-automation.yaml" || true
  else
    echo 0
  fi
  rm -rf "$out"
}
for want in "full:${automation_alert_count}:${full_profile[*]}" "default:0:" "telemetry:0:--set profile=telemetry" \
  "enabled-area:${automation_alert_count}:--set enabledFunctionalAreas={user-management,device-management,automation} --set instance.areaDatabaseSecrets.automation=dci-devicechain-rdb-automation --set instance.config.infrastructure.nats.auth.areaLogins=true" \
  "alerts-off:0:${full_profile[*]} --set metrics.alerts=false" "metrics-off:0:${full_profile[*]} --set metrics.enabled=false"; do
  label="${want%%:*}"; rest="${want#*:}"; n="${rest%%:*}"; args="${rest#*:}"
  # shellcheck disable=SC2086 # the --set arguments are deliberately word-split
  got="$(automation_alerts $args)"
  [ "$got" = "$n" ] ||
    fail "the $label render holds $got automation alert(s), want $n"
done
note "automation alerts render when the area is part of the instance, and in no other gate state"
