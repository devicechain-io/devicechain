#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck disable=SC2030,SC2031 # the rehearsal and its self-test rebind repo_root inside subshells on purpose
#
# THE LTS-TO-LTS UPGRADE DRILL -- does an instance on the long-term-support line keep its data when
# its operator skips the intermediate minors?
#
#   hack/lts-upgrade-drill.sh plan FROM TO       check the hop is a drillable LTS hop; needs no cluster
#   hack/lts-upgrade-drill.sh run FROM TO        the drill: seed on FROM, upgrade to this checkout, read back
#   hack/lts-upgrade-drill.sh control FROM TO    the same drill on a tree with a PLANTED defect; it must FAIL
#   hack/lts-upgrade-drill.sh both FROM TO       run the control, then the clean drill
#   hack/lts-upgrade-drill.sh rehearse        drill the fixed v1.12.0 -> v1.14.0 hop while dormant
#   hack/lts-upgrade-drill.sh --self-test
#
#   FROM  a stable release tag ON the designated LTS line (hack/lts-policy), e.g. v1.2.4
#   TO    the release this checkout is the candidate for, e.g. v1.5.0-rc.1. It names the hop; the images
#         under test are this checkout's (or, with --pull, the published TO tag).
#
# WHY A SEPARATE DRILL. hack/upgrade-rig.sh derives its baseline as the highest stable tag below the target,
# so the gate every release runs only ever drills ADJACENT releases. An operator on the LTS line does not
# upgrade one minor at a time -- that is the point of a long-term line -- and the claim an LTS makes is that
# the jump works. Every migration of every skipped minor runs in one go, in order, on a database that has
# never seen the code that wrote its neighbours. This drill is the rig, pointed at that hop: it adds no
# new way of seeding or reading back, so it cannot disagree with the gate about what survival means.
#
# 🔴 A PASS IS WORTH NOTHING UNTIL THE DRILL HAS FAILED ON PURPOSE. `control` copies this tree, plants one
# migration that quietly rewrites every device's name (hack/lts-drill/planted_defect_migration.go.txt), and runs
# the same drill. It must fail, and it must fail for the RIGHT reason: the rig's own read-back reporting a field
# that CHANGED. A rig that dies for any other reason (a cluster that would not start, a setup error) proves
# nothing about the defect and is reported as INCONCLUSIVE, not as the control holding.
#
# Exit codes: 0 ok; 1 the drill (or plan) failed; 3 the control FAILED to fail (the drill is blind to the
# planted defect); 4 the control was INCONCLUSIVE.

set -euo pipefail

repo_root="${DC_LTS_REPO:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)}"
this_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lts.sh
source "$this_dir/lts.sh"
# lts.sh derives its own repo_root; the drill's may be redirected (self-test), so pin ours again.
repo_root="${DC_LTS_REPO:-$(cd "$this_dir/.." && pwd)}"

rig_rel="hack/upgrade-rig.sh"
planted_src="$this_dir/lts-drill/planted_defect_migration.go.txt"
planted_dest_rel="backend/services/device-management/schema/zz_planted_lts_drill.go"

exit_control_blind=3
exit_control_inconclusive=4

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
fail() { printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }

# plan FROM TO: refuse a hop this drill is not for.
cmd_plan() {
  local from="${1:-}" to="${2:-}" lts
  [[ -n "$from" && -n "$to" ]] || fail "usage: lts-upgrade-drill.sh plan FROM TO"
  lts="$(cmd_policy)" || fail "the LTS policy could not be read"
  [[ "$lts" != none ]] || fail "no LTS line is designated (hack/lts-policy says current-lts: none), so there is no LTS hop to drill. Designate a line first."
  local from_line
  from_line="$(line_of "$from")" || fail "FROM is not a release tag"
  [[ "$from_line" == "$lts" ]] ||
    fail "FROM $from is on line $from_line, but the designated LTS line is $lts. This drill is for the hop that LEAVES the LTS line."
  cmd_skip_minor "$from" "$to" || fail "$from -> $to is not a skip-minor hop"
  git -C "$repo_root" rev-parse --verify -q "refs/tags/$from^{commit}" >/dev/null ||
    fail "tag $from is not in this checkout (the rig builds the baseline's own dcctl from it); fetch tags with full history"
  say "plan: $from -> $to leaves LTS line $lts and skips $((10#$(minor_of "$to") - 10#$(minor_of "$from") - 1)) whole minor(s)"
}

# shellcheck disable=SC2154 # any_re comes from hack/lts.sh, sourced above
minor_of() { [[ "$1" =~ $any_re ]] && printf '%s\n' "${BASH_REMATCH[2]}"; }

# Pin the rig's inputs even if the calling shell has settings for another run.
pull_flag=0
# The rig's DC_INSTANCE below; rig_down also removes this instance's dcctl state.
drill_instance=ltsdrill

rig_env() {
  local from="$1" to="$2" work="$3" allow="$4"
  printf 'DC_BASELINE_TAG=%s\nDC_UPGRADE_WORK=%s\nDC_INSTANCE=ltsdrill\n' "$from" "$work"
  printf 'DC_UPGRADE_ALLOW_SKIPPED_MINOR=%s\n' "$allow"
  if ((pull_flag)); then
    printf 'DC_UPGRADE_IMAGES=pull\nDC_UPGRADE_TAG=%s\n' "$to"
  else
    printf 'DC_UPGRADE_IMAGES=build\nDC_UPGRADE_TAG=\n'
  fi
}

rig_step() {
  local tree="$1" from="$2" to="$3" work="$4" allow="$5" phase="$6"
  local -a envs
  mapfile -t envs < <(rig_env "$from" "$to" "$work" "$allow")
  env "${envs[@]}" bash "$tree/$rig_rel" "$phase"
}

preflight() {
  local clusters
  docker info --format '{{.ServerVersion}}' >/dev/null || fail "Docker is unavailable"
  clusters="$(kind get clusters)" || fail "kind could not list its clusters"
  if grep -Fxq devicechain-upgrade <<<"$clusters"; then
    fail "kind cluster devicechain-upgrade already exists; use a fresh runner for this drill"
  fi
}

capture_images() {
  kubectl --context kind-devicechain-upgrade -n dci-ltsdrill get pods -o json |
    jq -ce '
      [.items[] | select(.status.phase == "Running") as $pod |
       $pod.status.containerStatuses[] |
       {pod: $pod.metadata.name, container: .name, image: .image, imageID: .imageID}] |
      select(length > 0 and all(.[]; .imageID | length > 0)) |
      sort_by(.pod, .container)'
}

judge_refusal() {
  local from="$1" to="$2" rc="$3" log="$4"
  ((rc != 0)) &&
    grep -Fq "moving from $from to $to skips a minor release, which is not supported" "$log" &&
    grep -Fq -- "--allow-skipped-minor overrides this (unsupported). Nothing has been changed" "$log"
}

check_refusal() {
  local tree="$1" from="$2" to="$3" work="$4" before="$5" after rc=0
  say "CONTROL: upgrade $from -> $to with the override absent"
  rig_step "$tree" "$from" "$to" "$work" 0 upgrade >"$work/refusal.log" 2>&1 || rc=$?
  cat "$work/refusal.log"
  judge_refusal "$from" "$to" "$rc" "$work/refusal.log" ||
    fail "the flagless upgrade did not give the expected skip-minor refusal (exit $rc)"
  after="$(capture_images)" || return 1
  [[ "$before" == "$after" ]] || fail "instance pod images changed during the refused move"
  say "REFUSAL HELD: the skip-minor guard refused the move and baseline pod images stayed in place"
}

check_pull_source() {
  local tree="$1" to="$2" target head
  target="$(git -C "$tree" rev-parse --verify "refs/tags/$to^{commit}")" || return 1
  head="$(git -C "$tree" rev-parse --verify HEAD)" || return 1
  [[ "$head" == "$target" ]] || fail "--pull requires the $to checkout so dcctl and the published images match"
}

run_phases() {
  local tree="$1" from="$2" to="$3" work="$4" before after
  local source baseline mode=build
  source="$(git -C "$tree" rev-parse --verify HEAD)" || return 1
  baseline="$(git -C "$tree" rev-parse --verify "refs/tags/$from^{commit}")" || return 1
  if ((pull_flag)); then mode=pull; fi
  printf 'FROM %s commit=%s\nTO %s source=%s mode=%s\n' "$from" "$baseline" "$to" "$source" "$mode"

  rig_step "$tree" "$from" "$to" "$work" 1 up || return
  mask_secrets "$work"
  before="$(capture_images)" || return 1
  printf 'Baseline pod images: %s\n' "$before"
  sha256sum "$work/src/backend/cli/build/dcctl" || return
  if ((pull_flag)); then
    check_refusal "$tree" "$from" "$to" "$work" "$before" || return
  fi
  rig_step "$tree" "$from" "$to" "$work" 1 upgrade || return
  after="$(capture_images)" || return 1
  printf 'Upgraded pod images: %s\n' "$after"
  sha256sum "$tree/backend/cli/build/dcctl" "$work/bin/apiprobe" || return
  rig_step "$tree" "$from" "$to" "$work" 1 verify
}

run_rig() {
  local tree="$1" from="$2" to="$3" scratch="$4" rc=0
  (run_phases "$tree" "$from" "$to" "$scratch/work") 2>&1 | tee "$scratch/drill.log" || rc=$?
  # The historical rig's seed writes the drill tenant's password into its receipt, and its verify
  # logs in with it, so the receipt must hold it until verify is over -- and not one step longer.
  # The run's own log is in the scratch directory too; strip any password the rig printed into it.
  local v text
  while IFS= read -r v; do
    [[ -n "$v" && -f "$scratch/drill.log" ]] || continue
    text="$(<"$scratch/drill.log")"
    printf '%s\n' "${text//"$v"/<redacted>}" >"$scratch/drill.log"
  done < <(secret_values "$scratch/work")
  redact_secrets "$scratch/work"
  return "$rc"
}

# secret_values DIR prints every value stored under a "password" key in the JSON files below DIR.
secret_values() {
  local f
  [[ -d "$1" ]] || return 0
  while IFS= read -r -d '' f; do
    jq -r '.. | objects | select(has("password")) | .password | strings | select(. != "" and . != "<redacted>")' "$f" 2>/dev/null | tr -d '\r' || true
  done < <(find "$1" -type f -name '*.json' -print0)
}

# mask_secrets DIR: on GitHub Actions, mask every password the rig has written so far, so a later
# phase that prints one cannot put it in the run's log, which outlives the runner.
mask_secrets() {
  [[ "${GITHUB_ACTIONS:-}" == true ]] || return 0
  local v
  while IFS= read -r v; do
    [[ -n "$v" ]] && printf '::add-mask::%s\n' "$v"
  done < <(secret_values "$1")
}

# redact_secrets DIR replaces every "password" value in the JSON files below DIR. A file that
# cannot be rewritten is deleted instead: no plaintext credential survives either way.
redact_secrets() {
  local f tmp
  [[ -d "$1" ]] || return 0
  while IFS= read -r -d '' f; do
    grep -q '"password"' "$f" 2>/dev/null || continue
    tmp="$f.redacting"
    if jq 'walk(if type == "object" and has("password") then .password = "<redacted>" else . end)' "$f" >"$tmp" 2>/dev/null; then
      chmod 600 "$tmp" 2>/dev/null || true
      mv -f "$tmp" "$f"
    else
      rm -f "$tmp" "$f"
    fi
  done < <(find "$1" -type f -name '*.json' -print0)
}

rig_down() {
  local tree="$1" from="$2" to="$3" scratch="$4"
  rig_step "$tree" "$from" "$to" "$scratch/work" 0 down >/dev/null 2>&1 || true
  # The rig's down destroys the instance, deletes the kind cluster (and with it its kubeconfig
  # context) and removes dcctl's per-instance state. Outside the scratch directory that state is the
  # only thing that holds a credential, so make sure it is gone even if down stopped early.
  local state="${HOME:?}/.devicechain/instances/$drill_instance"
  if [[ -e "$state" ]]; then
    printf 'lts-upgrade-drill: removing %s, which the rig left behind\n' "$state" >&2
    rm -rf "${state:?}"
  fi
}

cmd_run() (
  local from="$1" to="$2" scratch
  if ((pull_flag)); then
    check_pull_source "$repo_root" "$to" || fail "could not verify the target checkout"
  fi
  preflight
  scratch="$(mktemp -d)" || fail "could not allocate a drill work directory"
  trap 'rig_down "$repo_root" "$from" "$to" "$scratch"; rm -rf "$scratch"' EXIT
  say "THE DRILL: seed on $from, upgrade straight to $to, read the seed back"
  run_rig "$repo_root" "$from" "$to" "$scratch" ||
    fail "the LTS upgrade drill FAILED ($from -> $to); see the rig output above"
  say "LTS DRILL PASSED: rows written on $from read back unchanged after a direct upgrade to $to"
)

# judge_planted RC LOGFILE: classify the planted run. Prints a verdict line; returns
#   0 the control HELD     (the rig failed, because a field CHANGED)
#   1 the control FAILED   (the rig passed over a planted defect: the drill is blind)
#   2 INCONCLUSIVE         (the rig failed for some other reason, or said something unrecognised)
judge_planted() {
  local rc="$1" log="$2" text got legend
  if ((rc == 0)); then
    echo "CONTROL FAILED: the drill PASSED on a tree that rewrites every device name. It cannot see this class of defect."
    return 1
  fi
  # Strip terminal colour so the matches below see the words.
  text="$(sed 's/\x1b\[[0-9;]*m//g' "$log")"
  # The rig prints "(apiprobe exit N)" in its did-not-survive headline and, under it, a legend that names
  # which code means which. The headline's N must be the code the legend calls "a field CHANGED". Reading
  # the number from the rig's own legend (rather than hard-coding 3) is what stops a renumbering from
  # turning this into a check of the wrong thing.
  if grep -q 'THE DRILL COULD NOT RUN' <<<"$text"; then
    echo "CONTROL INCONCLUSIVE: the drill could not run (setup failure). That says nothing about the planted defect."
    return 2
  fi
  got="$(sed -n 's/.*did NOT survive the upgrade (apiprobe exit \([0-9][0-9]*\)).*/\1/p' <<<"$text" | sed -n '1p')"
  legend="$(sed -n 's/^[[:space:]]*\([0-9][0-9]*\)[[:space:]]*a field CHANGED.*/\1/p' <<<"$text" | sed -n '1p')"
  if [[ -z "$got" || -z "$legend" ]]; then
    echo "CONTROL INCONCLUSIVE: the rig failed (exit $rc) without the read-back's did-not-survive headline, so it did not fail on the data."
    return 2
  fi
  if [[ "$got" != "$legend" ]]; then
    echo "CONTROL INCONCLUSIVE: the read-back failed with code $got, not the 'a field CHANGED' code $legend the planted defect should produce."
    return 2
  fi
  # The failure must be the PLANTED rewrite, not any corruption: apiprobe prints the row it read back, and the
  # planted migration is the only thing that appends this suffix to a device name.
  if ! grep -Eq '^[[:space:]]*read:.*[(]planted[)]' <<<"$text"; then
    echo "CONTROL INCONCLUSIVE: a field CHANGED, but the read-back does not show the planted rewrite, so it cannot be credited to the planted migration."
    return 2
  fi
  echo "CONTROL HELD: the read-back failed with code $got -- a field CHANGED, and it is the planted rewrite -- on the tree with the planted migration."
  return 0
}

cmd_control() (
  local from="$1" to="$2" scratch rc=0 verdict jr=0
  pull_flag=0
  preflight
  [[ -f "$planted_src" ]] || fail "the planted-defect source $planted_src is missing"
  scratch="$(mktemp -d)" || fail "could not allocate a control checkout"
  trap 'rm -rf "$scratch"' EXIT
  clone_tree "$scratch/tree" HEAD
  [[ -d "$scratch/tree/$(dirname "$planted_dest_rel")" ]] ||
    fail "the schema directory the planted migration belongs in is gone from this tree; update planted_dest_rel"
  cp "$planted_src" "$scratch/tree/$planted_dest_rel" || fail "could not plant the defective migration"
  trap 'rig_down "$scratch/tree" "$from" "$to" "$scratch"; rm -rf "$scratch"' EXIT
  say "THE CONTROL: the same drill on a tree with a migration that rewrites every device name"
  run_rig "$scratch/tree" "$from" "$to" "$scratch" || rc=$?
  verdict="$(judge_planted "$rc" "$scratch/drill.log")" || jr=$?
  printf '\n%s\n' "$verdict"
  case "$jr" in
  0) ;;
  1) exit "$exit_control_blind" ;;
  *) exit "$exit_control_inconclusive" ;;
  esac
)

clone_tree() {
  local dest="$1" ref="$2" commit
  commit="$(git -C "$repo_root" rev-parse --verify "$ref^{commit}")" || fail "could not resolve $ref"
  git clone --shared --quiet --no-checkout "$repo_root" "$dest" || fail "could not make the drill checkout"
  git -C "$dest" checkout --quiet --detach "$commit" || fail "could not check out $commit"
}

cmd_rehearse() (
  local scratch
  local from=v1.12.0 to=v1.14.0
  [[ $# == 0 ]] || fail "rehearse takes no arguments; its tag pair is fixed"
  git -C "$repo_root" rev-parse --verify "refs/tags/$from^{commit}" >/dev/null ||
    fail "the rehearsal needs the $from tag"
  git -C "$repo_root" rev-parse --verify "refs/tags/$to^{commit}" >/dev/null ||
    fail "the rehearsal needs the $to tag"
  preflight
  scratch="$(mktemp -d)" || fail "could not allocate a rehearsal checkout"
  trap 'rm -rf "$scratch"' EXIT
  clone_tree "$scratch/tree" "refs/tags/$to"
  repo_root="$scratch/tree"
  pull_flag=1
  # Run the control before accepting the historical hop as evidence.
  cmd_control "$from" "$to" || exit $?
  cmd_run "$from" "$to"
)

self_test() {
  local fails=0 tmp
  tmp="$(mktemp -d)"
  expect() {
    local name="$1" want="$2" rc=0
    shift 2
    ("$@") >/dev/null 2>&1 || rc=$?
    if [[ "$rc" == "$want" ]]; then printf 'ok   %s\n' "$name"; else
      printf 'FAIL %s (exit %s, wanted %s)\n' "$name" "$rc" "$want" >&2
      fails=$((fails + 1))
    fi
  }

  # --- judge_planted: the verdict is read from the rig's words, not from "it failed"
  local held="$tmp/held" setup="$tmp/setup" other="$tmp/other" wrongcode="$tmp/wrong" nolegend="$tmp/nolegend" noplant="$tmp/noplant"
  cat >"$held" <<'EOF'
device "apiprobe-token" CHANGED across the upgrade:
   written: {"name":"apiprobe device"}
   read:    {"name":"apiprobe device (planted)"}
FAIL: rows written on v1.2.4 did NOT survive the upgrade (apiprobe exit 3).
Read apiprobe's output above, and note that the code says which KIND of defect:
  2  a row is GONE — a migration dropped data, and a schema-only diff cannot see it
  3 a field CHANGED — a migration rewrote data, which is the failure this drill exists for
  4  the QUERY was rejected — the schema moved; the row may be perfectly intact
EOF
  sed 's/exit 3/exit 2/' "$held" >"$wrongcode"
  grep -v '(planted)' "$held" >"$noplant"
  grep '^FAIL' "$held" >"$nolegend"
  printf 'FAIL: THE DRILL COULD NOT RUN, and this says NOTHING about the upgrade either way\n' >"$setup"
  printf 'kind: could not create cluster\n' >"$other"
  expect "judge: failed on a changed field -> held" 0 judge_planted 1 "$held"
  expect "judge: colour codes are stripped" 0 judge_planted 1 <(sed 's/^FAIL/\x1b[1;31mFAIL/' "$held")
  expect "judge: a PASS over the defect -> control failed" 1 judge_planted 0 "$held"
  expect "judge: setup failure -> inconclusive" 2 judge_planted 1 "$setup"
  expect "judge: unrelated failure -> inconclusive" 2 judge_planted 1 "$other"
  expect "judge: a row GONE is not the planted defect -> inconclusive" 2 judge_planted 1 "$wrongcode"
  expect "judge: headline without the legend -> inconclusive" 2 judge_planted 1 "$nolegend"
  expect "judge: a changed field that is not the planted rewrite -> inconclusive" 2 judge_planted 1 "$noplant"

  # --- the planted file still fits the tree it will be copied into
  expect "planted source is present" 0 test -f "$planted_src"
  expect "planted source declares package schema" 0 grep -q '^package schema$' "$planted_src"
  expect "planted source registers on the migration chain" 0 grep -Fq 'MigrationChain.Register(' "$planted_src"
  expect "planted source rewrites devices" 0 grep -q '"device-management"."devices"' "$planted_src"
  expect "the schema dir it lands in exists" 0 test -d "$repo_root/$(dirname "$planted_dest_rel")"
  expect "the real rig prints the headline the judge reads" 0 grep -q 'did NOT survive the upgrade (apiprobe exit' "$repo_root/$rig_rel"
  expect "the real rig prints the legend the judge reads" 0 grep -q 'a field CHANGED' "$repo_root/$rig_rel"
  expect "the real rig prints the setup headline the judge reads" 0 grep -q 'THE DRILL COULD NOT RUN' "$repo_root/$rig_rel"

  # --- plan, against a throwaway repository and policy
  local r="$tmp/repo" pol="$tmp/pol" polnone="$tmp/polnone"
  git init -q "$r"
  git -C "$r" -c user.name=t -c user.email=t@t -c commit.gpgsign=false commit -q --allow-empty -m base
  git -C "$r" -c user.name=t -c user.email=t@t -c tag.gpgsign=false tag v1.2.4
  # a real tag on the WRONG line, so "FROM not on the LTS line" is refused for that reason and not for a missing tag
  git -C "$r" -c user.name=t -c user.email=t@t -c tag.gpgsign=false tag v1.3.0
  printf 'current-lts: 1.2\n' >"$pol"
  printf 'current-lts: none\n' >"$polnone"
  plan_in() { (repo_root="$r"; policy_file="$1"; shift; cmd_plan "$@"); }
  expect "plan: an LTS hop that skips a minor" 0 plan_in "$pol" v1.2.4 v1.4.0
  expect "plan: a candidate target" 0 plan_in "$pol" v1.2.4 v1.5.0-rc.1
  expect "plan: no LTS designated" 1 plan_in "$polnone" v1.2.4 v1.4.0
  expect "plan: FROM not on the LTS line" 1 plan_in "$pol" v1.3.0 v1.5.0
  expect "plan: adjacent minor skips nothing" 1 plan_in "$pol" v1.2.4 v1.3.0
  expect "plan: FROM tag missing from the checkout" 1 plan_in "$pol" v1.2.9 v1.5.0

  # The refusal must be the named guard for this exact hop.
  local refused="$tmp/refused"
  printf '%s\n' 'moving from v1.12.0 to v1.14.0 skips a minor release, which is not supported: upgrade to v1.13 first, then to v1.14.0. --allow-skipped-minor overrides this (unsupported). Nothing has been changed' >"$refused"
  expect "refusal: the flagless skip is refused" 0 judge_refusal v1.12.0 v1.14.0 1 "$refused"
  expect "refusal: a successful command cannot be a refusal" 1 judge_refusal v1.12.0 v1.14.0 0 "$refused"
  expect "refusal: an unrelated failure does not count" 1 judge_refusal v1.12.0 v1.14.0 1 "$other"
  expect "refusal: a different hop does not count" 1 judge_refusal v1.12.0 v1.15.0 1 "$refused"

  # Run the real wrapper against a fixture. The rig requires the explicit override
  # for both upgrade paths, except for the flagless refusal check.
  local c="$tmp/ctl"
  git init -q "$c"
  mkdir -p "$c/hack/lts-drill" "$c/backend/services/device-management/schema"
  cp "$planted_src" "$c/hack/lts-drill/planted_defect_migration.go.txt"
  cp "$held" "$c/held.txt"
  cp "$refused" "$c/refused.txt"
  cat >"$c/hack/upgrade-rig.sh" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
case "$1" in
up)
  [[ ! -f "$here/broken" ]] || exit 1
  mkdir -p "$DC_UPGRADE_WORK/src/backend/cli/build" "$DC_UPGRADE_WORK/bin" "$here/backend/cli/build"
  touch "$DC_UPGRADE_WORK/src/backend/cli/build/dcctl" "$DC_UPGRADE_WORK/bin/apiprobe"
  ;;
upgrade)
  if [[ "$DC_UPGRADE_IMAGES" == pull ]]; then
    [[ "$DC_UPGRADE_TAG" == v1.14.0 && "$DC_BASELINE_TAG" == v1.12.0 ]]
    if [[ "$DC_UPGRADE_ALLOW_SKIPPED_MINOR" == 0 ]]; then
      cat "$here/refused.txt"
      exit 1
    fi
  fi
  [[ "$DC_UPGRADE_ALLOW_SKIPPED_MINOR" == 1 ]]
  touch "$here/backend/cli/build/dcctl"
  ;;
verify)
  if [[ -f "$here/backend/services/device-management/schema/zz_planted_lts_drill.go" && ! -f "$here/blind" ]]; then
    [[ "$DC_UPGRADE_IMAGES" == build ]]
    cat "$here/held.txt"
    exit 1
  fi
  echo "DRILL PASSED"
  ;;
down) ;;
*) exit 1 ;;
esac
EOF
  touch "$c/backend/services/device-management/schema/doc.go"
  gc() { git -C "$c" -c user.name=t -c user.email=t@t -c commit.gpgsign=false -c tag.gpgsign=false "$@"; }
  gc add -A
  gc commit -q -m tree
  gc tag v1.12.0
  gc commit -q --allow-empty -m target
  gc tag v1.14.0
  preflight() { :; }
  capture_images() { echo '[{"imageID":"fixture-image"}]'; }
  ctl_in() { (repo_root="$c"; cmd_control "$@"); }
  # shellcheck disable=SC2034 # policy_file is read by the sourced hack/lts.sh
  rehearse_in() { (repo_root="$c"; policy_file="$polnone"; cmd_rehearse "$@"); }
  expect "control: holds when the plant reaches the rig's tree" 0 ctl_in v1.12.0 v1.14.0
  expect "control: the real tree is not planted" 1 test -e "$c/backend/services/device-management/schema/zz_planted_lts_drill.go"
  expect "rehearsal: fixed published hop works with a dormant policy" 0 rehearse_in
  changed_refusal() { (repo_root="$c"; pull_flag=1; check_refusal "$c" v1.12.0 v1.14.0 "$tmp" '{"different":"baseline"}'); }
  expect "refusal: changed pod images invalidate the verdict" 1 changed_refusal
  expect "rehearsal: cannot bypass policy for a caller-supplied hop" 1 rehearse_in v1.2.4 v1.5.0
  expect "pull: matching tag checkout" 0 check_pull_source "$c" v1.14.0
  expect "pull: refuses mismatched source and published target" 1 check_pull_source "$c" v1.12.0
  touch "$c/blind"
  gc add blind
  gc commit -q -m blind
  expect "control: a blind drill exits 3" "$exit_control_blind" ctl_in v1.12.0 v1.14.0
  touch "$c/broken"
  gc add broken
  gc commit -q -m broken
  expect "control: a rig that dies elsewhere exits 4" "$exit_control_inconclusive" ctl_in v1.12.0 v1.14.0

  # --- no plaintext credential outlives the drill's verify, and none is left outside the scratch dir
  local sec="$tmp/secrets" pw='drill-Pa55-plain'
  mkdir -p "$sec/work/sub"
  # the shape the historical rig writes: the seed's receipt, mid-run
  fake_phases() { printf '{"identity":{"email":"e@x","password":"%s"},"rows":[{"password":"%s"}]}\n' "$pw" "$pw" >"$4/receipt.json"; printf '{"n":1}\n' >"$4/sub/other.json"; echo "the rig printed $pw"; }
  rig_redacts() { (run_phases() { fake_phases "$@"; }; run_rig "$c" v1.12.0 v1.14.0 "$sec" >/dev/null); ! grep -rqF "$pw" "$sec"; }
  expect "credentials: run_rig leaves no plaintext password in the scratch dir after verify" 0 rig_redacts
  expect "credentials: the redacted receipt is still JSON" 0 jq -e '.identity.password == "<redacted>"' "$sec/work/receipt.json"
  expect "credentials: an unrelated JSON file is untouched" 0 jq -e '.n == 1' "$sec/work/sub/other.json"
  rig_fails_redacts() { (run_phases() { fake_phases "$@"; return 5; }; run_rig "$c" v1.12.0 v1.14.0 "$sec" >/dev/null); }
  expect "credentials: a failed run still returns its own status" 5 rig_fails_redacts
  expect "credentials: ...and is redacted too" 1 grep -rqF "$pw" "$sec"
  printf '{"identity":{"password":"%s"}}\n' "$pw" >"$sec/work/receipt.json"
  masks() { grep -qxF "::add-mask::$pw" <<<"$(GITHUB_ACTIONS=true mask_secrets "$sec/work")"; }
  expect "credentials: on Actions every written password is masked" 0 masks
  no_mask_off_actions() { [[ -z "$(GITHUB_ACTIONS='' mask_secrets "$sec/work")" ]]; }
  expect "credentials: nothing is printed off Actions" 0 no_mask_off_actions
  local home="$tmp/home"
  mkdir -p "$home/.devicechain/instances/$drill_instance" "$home/.devicechain/instances/other"
  down_cleans() { (HOME="$home"; rig_step() { :; }; rig_down "$c" v1.12.0 v1.14.0 "$sec" 2>/dev/null); [[ ! -e "$home/.devicechain/instances/$drill_instance" && -d "$home/.devicechain/instances/other" ]]; }
  expect "credentials: rig_down removes the drill instance's dcctl state, and only that" 0 down_cleans

  rm -rf "$tmp"
  if ((fails > 0)); then
    printf 'lts-upgrade-drill self-test: %d failed\n' "$fails" >&2
    return 1
  fi
  echo "lts-upgrade-drill self-test: all passed"
}

main() {
  if [[ "${1:-}" == --pull ]]; then
    pull_flag=1
    shift
  fi
  case "${1:-}" in
  plan) shift; cmd_plan "$@" ;;
  run | control | both)
    local mode="$1"
    shift
    cmd_plan "$@"
    if [[ "$mode" != run ]]; then cmd_control "$@" || return $?; fi
    if [[ "$mode" != control ]]; then cmd_run "$@"; fi
    ;;
  rehearse) shift; cmd_rehearse "$@" ;;
  --self-test) self_test ;;
  *) fail "usage: lts-upgrade-drill.sh [--pull] plan|run|control|both FROM TO | rehearse | --self-test" ;;
  esac
}

main "$@"
