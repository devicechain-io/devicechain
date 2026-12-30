#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The intent-area LIFECYCLE rig: the automation area is enabled, enabled again, disabled, disabled
# again, enabled again over its kept data, and brought back after a restore, on a real instance,
# and every claim about that is judged by the platform's own state (Secrets, the database role, pods,
# the mint endpoint's counters, the stored rows), with planted defects (N1-N27), each of which must
# turn its judge red. Since v1.12 it also judges the intent itself: a published intent is evaluated in SHADOW
# by the reconciler, what it records is what the rig planted, nothing is actuated, retiring it leaves the
# devices alone (S6), a disabled area evaluates nothing (S7), review quorum leaves the intent in SHADOW (S8), and
# the read-only execution preview agrees with the planted fleet (S9). N27 changes a reviewed identity and moves an
# in-sync head without changing its value.
#
# STATUS. The judges, the tables binding stages to controls, the verdict and the per-expectation control
# marks are proven by `selftest` (no cluster). The cluster stages were first run on dc-drill-vm on
# 2026-12-02 (the v1.12 shadow-evaluation branch), the whole walk and its verdict at the commit that
# carries this paragraph; a stage that has to change re-earns its marks, since every mark is tied to HEAD.
#
# WHAT THIS GATES
#
# The unit and integration tests of the area lifecycle each hold one piece: the guarded one-area
# role cleanup, the area-bound mint's refusal, the reconciler that recreates an absent login and
# Secrets. What no test can show is the CLAIM that on an instance built from this tree the pieces
# compose: that a second enable changes nothing, that disable leaves no credential with no consumer
# and keeps the data, that a mint request after a deliberate disable is refused AND counted, that
# re-enable comes back ready over the same rows with fresh credentials, that a purge reaches a
# disabled area's schema, and that an instance restored from a database-only backup (no roles) or
# without its Secrets is repaired by `dcctl upgrade` and tells the operator what is wrong while it is
# not. That needs a cluster, so this is a manual rig, like hack/x509-rig.sh, hack/ota-rig.sh and
# hack/dr-rig.sh, and it follows their one rule: a check is worth nothing until it has been shown to
# fail. Every stage is judged by functions that take plain evidence strings (the j_* functions below),
# and `selftest` feeds each of them a recorded PASS and a recorded FAIL with no cluster at all.
#
#   hack/intent-rig.sh up        kind cluster dc-intentrig (its own kubeconfig and host port),
#                                `dcctl bootstrap` of the default profile from images built from THIS
#                                tree, a tenant with a role holding intent:read, intent:write and
#                                device:read, and a member who holds only that role
#   hack/intent-rig.sh run       the stages, clean: every judge must be GREEN
#   hack/intent-rig.sh control   the same walk with a defect planted at each stage: every judge named
#                                for that defect must go RED (a judge that stays green fails the rig)
#   hack/intent-rig.sh verdict   refuses unless every stage passed AND every expectation of every one of its
#                                controls went red, all recorded at the CURRENT commit (a mark from another
#                                commit is stale and refused); prints the table
#   hack/intent-rig.sh all       up, run, control, verdict
#   hack/intent-rig.sh stamped-lifecycle
#                               the stamped candidate gate, bounded by its 150-minute CI job: S1-S7 only, and S8
#                               is neither dispatched nor part of its verdict (it prints "S8 is OWED"). It requires
#                               activation to be closed. S8 is a SEPARATE LONG RUN, at least two genuine 24-hour
#                               observations (clean walk and control walk): `all`, started by hand for release
#                               sign-off. No shortened S8 exists; if one is ever added it must be marked
#                               engineering-only and can never give a passing verdict.
#   hack/intent-rig.sh down      destroy the instance and delete the cluster and dcctl's state for it
#   hack/intent-rig.sh selftest  NO cluster, no Docker, no Go: each judge is fed a recorded pass and a
#                                recorded fail (and the empty evidence, which is never a pass), and the
#                                tables that bind stages to controls are checked for consistency
#
# THE STAGES (each prints a PASS line naming its evidence; ids are the ones the planted defects use)
#
#   S1  enable            `dcctl enable-area local <inst> automation` exits 0; automation is Ready; the
#                         mint, rdb and both config Secrets exist and carry the dcctl stamp; the database
#                         role exists and can log in; a DRAFT intent is created and read back. It is the
#                         precondition of everything after it: its failure is a FAIL, not a control.
#   S2  second enable     prints "Nothing to do"; the Helm revision, every automation and
#                         user-management pod UID, the four Secrets' resourceVersions and the rdb
#                         Secret's generation annotation are all unchanged (each its own judge)
#                         N1  the instance's Ready phase annotation is cleared first, so the second
#                             enable re-applies and the revision moves
#   S3  disable           exits 0; the automation Deployment and migration Job are gone; user-management
#                         has no mint-automation volume; the four Secrets are absent (each its own
#                         judge); the role is absent; the automation schema and the DRAFT row remain.
#                         A table owned by the login makes disable REFUSE and survive; a failed hook
#                         Job left behind is removed
#                         N2  the mint Secret is recreated after disable
#                         N14 the login's ownership is moved off it (disable then proceeds), and, in
#                             a second pass, the table is dropped by hand after the refusal
#                         N15 a failed hook Job is recreated after disable
#   S3b mint after disable  the credential saved before disable is POSTed to user-management's INTERNAL
#                         /auth/area-service-token from a pod in the cluster: 401, and
#                         area_mint_requests_total{area="other",result="bad_credential"} rose by at
#                         least one across exactly that probe
#                         N3  the same probe BEFORE disable (it is issued: 200)
#                         N4  the credential sent to the SHARED service-token endpoint (401, but the
#                             counter does not move: the judge reads the counter, not the status)
#   S3c disable twice     the second disable prints "Nothing to do", reports ZERO cleanup actions, and
#                         the revision, Secrets-absent, role-absent and the schema are unchanged
#                         N5  the role is recreated by hand between the two runs, so the second run
#                             drops it: the zero-actions judge goes red (role-absent alone would pass)
#   S4  re-enable         enable-area again: the role is back, the area Ready, the DRAFT row reads back
#                         unchanged; the mint credential and the rdb credential each differ from the
#                         saved one (separate judges, compared by digest, never printed)
#                         N6a the saved mint Secret is restored before the re-enable
#                         N6b the saved rdb Secret is restored before the re-enable
#   S4b purge while disabled  (B and C are made fresh for each walk) disable, purge tenant B (which has intents), re-enable: B's intents are
#                         gone and tenant A's intact
#                         N7  a third tenant is purged instead, so B's rows remain
#   S5a restore, role lost, Secrets kept  (R1) sessions ended, the login dropped (nothing else), pods
#                         deleted (a rollout restart would leave the old pod serving): no automation pod is Ready and its log names <inst>_automation; then
#                         `dcctl upgrade` recreates the login from the kept Secret and the pods are Ready
#                         N9  `dcctl upgrade` first: the pods are Ready, so "pods not Ready" must go red
#   S5b restore, Secrets lost  (R5) the four Secrets and the role are deleted, pods deleted: no pod
#                         started, and a cluster event names the missing Secret; then `dcctl upgrade`:
#                         each Secret present+stamped (R2a-d), the role (R2e), the area Ready (R3), the
#                         DRAFT row (R4a), a mint returns a token (R4b), each its own judge
#                         N8  R2-R4 are judged BEFORE the upgrade: each goes red on its own
#                         N8b after the upgrade exactly one Secret is deleted (rotating through the four):
#                             only that Secret's judge goes red, and the stage with it
#   A control is a SET of expectations (CONTROL_EXPECT below): each is marked on its own, and `verdict`
#   needs the whole set. Every expectation is preceded by a baseline read that is GREEN on the real
#   evidence (or by a `need_*` check that the evidence is a real reading), so a red can never be the
#   absence of a probe's answer.
#   S6  shadow evaluation, and retire leaves devices alone  (IL-5, IL-6, V11-2)  as the tenant's OWNER (a person
#                         who qualifies for the bulk change the intent would create) the rig plants a fleet of 12
#                         devices in a published dynamic group, 5 holding the pinned value and 7 drifted, and keeps a
#                         LEDGER of it. It publishes an intent over the group and judges, against the ledger: the
#                         first evaluation's served status and plan (CONVERGING, 12/5/7, 7 planned lines, shadow,
#                         owner qualifies, bulk change ready); then a person fixes the 7: the reconciler claims at
#                         least three evaluations, intentPlans serves exactly two plans (none for the evaluation
#                         of an unchanged fleet), the newest is 12/12/0 with no member joined or left, the STATUS
#                         journal reads CONVERGING,SATISFIED, and intentShadowReport counts 2 plans, 1 would-be bulk
#                         change of 7 lines, no refusal, and status times that sum to its window. Throughout:
#                         no bulk change or line was created, none was ever initiated by an intent, no command was
#                         created, and no desired record of the fleet moved except by the person's own writes.
#                         Then retire, shrink the group by 3, wait three intervals: the group lost 3, the retired
#                         intent was not evaluated, planned or journalled and serves no status, and the bulk
#                         change, command and desired-record judges hold again. The events feed (intentEvents,
#                         drained two a page through its own cursors) serves CREATED,PUBLISHED and the STATUS
#                         journal's CONVERGING,SATISFIED; after the retire it serves RETIRED, TAIL serves the
#                         RETIRED snapshot and a resume from its cursor nothing new, and the polls are WRITE-FREE:
#                         every row of the automation schema with its xmin, and every sequence, is byte-identical
#                         across them.
#                         N10 a person sets the pinned key on one remaining member mid-window (desired records)
#                         N11 a person creates a one-device bulk change mid-window (bulk changes and lines)
#                         N12 the group is not shrunk (the precondition judge)
#                         N16 one device the ledger counts as in sync is planted drifted: the first plan, the newest
#                             plan, the STATUS journal, the shadow report and the events feed each disagree with
#                             the ledger
#                         N17 the intent is suspended before its status is read (status rests on a plan)
#                         N18 a write the ledger does not record, while published: a third plan (plans served)
#                         N19 a person sends one command to a member mid-window (commands)
#                         N20 the retired-window judges read over the SHADOW window: activity is not zero, and the
#                             evaluations judge read over the retired window is
#                         N25 a person creates a DRAFT intent inside the feed's poll window: a write through the
#                             same area and role (the write-free judge)
#   S7  a disabled area does not tick  (IL-5)  a SHADOW intent ticks (its claim generation moves); the area is
#                         disabled and, for three intervals, nothing claims, plans or journals it; after the
#                         re-enable it ticks again
#                         N13 the no-tick window is judged BEFORE the disable
#                         N21 the "ticks again" judge is read while the area is still disabled
#                         N22 a refused device-management mutation still counts as a write attempt
#                         N23 a configuration change creates a revision
#                         N24 a direct broker publish moves the desired stream without a device-management write
#   S8  promotion review  a fresh tenant opts in. A published intent observes 101 devices for a real 24 hours.
#                         Two different people sign in with TOTP and vote on the exact evidence. Quorum and
#                         renewal leave the intent in SHADOW with zero device effects. Installation rotation
#                         expires the live receipt; renewed opt-in does not restore it. A new receipt is revoked.
#                         N26 a duplicate vote is planted in the stored receipt, a person makes a real
#                         configuration write after quorum, and a command is sent on the first vote and again
#                         while the approval is revoked. Each must turn its clean judge red. Every effect
#                         baseline is taken before the first vote; the final sample is taken after revocation.
#                         The re-enable replaces device-management: its process counter starts again from 0,
#                         and the stored counts are compared across the restart.
#                         Each walk waits at least 24 hours. Only the first receipt's expiry is moved to open
#                         the renewal window; observation timestamps and the server clocks are untouched.
#
# WHAT IS NOT YET BUILT WHEN THIS RIG LANDED. The rig is written against the contracts in the build
# plan, not against code that has merged:
#   - `dcctl disable-area <provider> <instance> <area>`, its refusal on an owned object, its "Nothing to
#     do" and its action log (IL-11a, PR #3400): S3, S3b, S3c, S4, S4b, S5. The action lines are matched
#     against the verbs in #3400's source at its head 7c5a826c4 (ACTION_RE_DEFAULT); #3400 was still being
#     fixed, so re-check the pattern when it merges. The first disable must report at least one action,
#     which shows the pattern reads the command's own output.
#   - the migration hook Job's labels (component=area-migrate, instance, area) and name
#     (`<instance>-<area>-migrate`) are taken from the chart and #3400's hook selector.
#   - the 401 + bad_credential answer for a deliberately disabled area (IL-11b): S3b.
#   - the verify-only start naming the login (IL-11c): S5a's "log names the role" judge.
#   - a SHADOW intent that publishes (IL-4b) and a ticking evaluator (IL-5): S6, S7, built in v1.12 with
#     the slice that wires the reconciler. Until then they skipped BY NAME (AWAITING_STAGES).
#
# 🔴 THE RELEASE CRITERION, BY RELEASE. v1.11 shipped intents as declare and preview: nothing started the
# SHADOW reconciler (a test in backend/services/automation held that until v1.12 wired it), so S6 and S7
# could not run and stayed skipped by name.
#   v1.11   run `all` WITHOUT DC_INTENT_RIG_REQUIRE_ALL. It passes only when every stage S1, S2, S3, S3b,
#           S3c, S4, S4b, S5a and S5b passes, every expectation of every one of their controls went red,
#           and the verdict lists EXACTLY S6 and S7 as SKIPPED, by name, and nothing else ("9 stages
#           passed ... 2 skipped"). A third skip, or S6/S7 shown as anything but SKIPPED, is a failure
#           to investigate, never a pass. (j_verdict already refuses a skip of any stage that is not an
#           awaiting one; the count is what shows that nothing else went missing.)
#   v1.12   S6 and S7 are built, AWAITING_STAGES is empty and DC_INTENT_RIG_REQUIRE_ALL defaults to 1: run
#           `all`; it passes only when all eleven stages pass and every expectation of every control
#           went red ("11 stages passed ... 0 skipped"). A skip of any stage is a failure.
#   S8 adds a twelfth required stage. For S8 the live rig also needs Python 3.8 or newer.
#
# ISOLATION. The cluster has its own kubeconfig under .run/intent-rig and every kubectl, kind and dcctl
# call names it; this rig never changes another kubeconfig's current context, never touches the shared
# `devicechain` cluster, and never runs a host-wide docker kill, stop or prune. The credentials it saves
# for its probes are throwaway, kept at mode 0600 in that directory, and never printed.
#
# Requires: kind, kubectl, docker, jq, curl, openssl, ko, `tofu` OR `terraform`, a Go toolchain. NOT RUN
# IN CI: it needs a real cluster and builds every image. Run it on dc-drill-vm or a box with the
# headroom, and on every release candidate once its cluster stages have been proven. `selftest` needs bash,
# grep, awk, base64, jq, sha256sum and git (git only for the HEAD sha).

# GraphQL documents are single-quoted on purpose: their $variables are GraphQL's, not the shell's.
# shellcheck disable=SC2016
set -euo pipefail

# ---------------------------------------------------------------------------
# Output
# ---------------------------------------------------------------------------

# NOTHING this rig prints may carry a secret. scrub (hack/lib/area-rig.sh) is the one choke point: every
# line the rig prints (these six functions), every dcctl output (redact), and the whole run log (the exec
# below) goes through it. The rig also prefers fixed summaries (operation, error codes) to raw response
# bodies: see gql.
#
# The judges of an area's repair, the scrub, and the evidence readers (Secrets, the login, pods, the draft,
# the mint) live in hack/lib/area-rig.sh, which hack/dr-rig.sh sources too: one copy, so the two rigs cannot
# judge "repaired" differently.
repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
# shellcheck source=lib/area-rig.sh
. "$repo_root/hack/lib/area-rig.sh"
# dcctl's output, and anything else piped through here, is scrubbed.
redact() { scrub; }

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$(scrub_str "$*")"; }
note() { printf '    %s\n' "$(scrub_str "$*")"; }
pass() { printf '\033[1;32m    PASS %s\033[0m\n' "$(scrub_str "$*")"; }
red() { printf '\033[1;33m    RED (as designed) %s\033[0m\n' "$(scrub_str "$*")"; }
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$(scrub_str "$*")" >&2; }
fail() {
  printf '\n\033[1;31mFAIL: %s\033[0m\n' "$(scrub_str "$*")" >&2
  exit 1
}

# ---------------------------------------------------------------------------
# The tables that bind stages to planted defects. They are data, so `selftest` can check them.
# ---------------------------------------------------------------------------

LIFECYCLE_STAGES=(S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7)
# What the stamped candidate gate walks: the lifecycle stages only. `want` dispatches nothing else.
stamped_stages() { STAGES=("${LIFECYCLE_STAGES[@]}"); }
# A stage is dispatched only when this mode walks it (STAGES) and the filter, if any, names it. Without the
# STAGES test a mode that leaves a stage out of its verdict list (stamped-lifecycle and S8 S9) would still run it.
want() { [[ " ${STAGES[*]} " == *" $1 "* ]] && { [[ -z "$only_stages" || " $only_stages " == *" $1 "* ]]; }; }
walk_stages() { local s out=""; for s in "${STAGES[@]}"; do if want "$s"; then out+=" $s"; fi; done; echo "${out# }"; }

# heads prints a digest of every planted device's desired record for the pinned key: the attribute's
# value and last write, and the head of its generation counter. Empty when not every device has one.
heads_rows() {
  psql_in "$dm_db" "SELECT d.token || '|' || coalesce(a.value, '-') || '|' || coalesce(a.last_updated::text, '-') || '|' || coalesce(g.generation::text, '-')
    FROM \"device-management\".devices d
    LEFT JOIN \"device-management\".entity_attributes a ON a.tenant_id = d.tenant_id AND a.entity_type = 'device' AND a.entity_id = d.id AND a.scope = 'SHARED' AND a.attr_key = '$pin_key' AND a.deleted_at IS NULL
    LEFT JOIN \"device-management\".entity_attribute_generations g ON g.tenant_id = d.tenant_id AND g.device_id = d.id AND g.scope = 'SHARED' AND g.attr_key = '$pin_key'
    WHERE d.tenant_id = '$tenant_a' AND d.token LIKE '$fleet_prefix-%' AND d.deleted_at IS NULL ORDER BY d.token"
}
# heads_digest <rows> <count>: the digest, or nothing when a row is missing or any field of a row is absent
# (a '-' in the middle, or a missing generation at the end of the line).
heads_digest() {
  [[ "$(grep -c '^' <<<"$1")" == "$2" ]] || return 0
  ! grep -Eq '\|-(\||$)' <<<"$1" || return 0
  sha256sum <<<"$1" | cut -c1-16
}
# A failed SQL command is a failure even when it printed rows, and `|| return 1` keeps that true under
# `x || fail`, where errexit is off.
heads() {
  local rows
  rows="$(heads_rows)" || return 1
  heads_digest "$rows" "$FLEET_N"
}

bulk_ev() { # <ops base> <lines base>
  local ops lines by_intent
  ops="$(psql_in "$dm_db" "SELECT count(*) FROM \"device-management\".fleet_operations WHERE tenant_id = '$tenant_a' AND id > $1")" || return 1
  lines="$(psql_in "$dm_db" "SELECT count(*) FROM \"device-management\".fleet_operation_lines WHERE tenant_id = '$tenant_a' AND id > $2")" || return 1
  by_intent="$(psql_in "$dm_db" "SELECT count(*) FROM \"device-management\".fleet_operations WHERE tenant_id = '$tenant_a' AND initiator LIKE 'intent:%'")" || return 1
  is_num "$ops" && is_num "$lines" && is_num "$by_intent" || return 0
  printf 'bulkChanges=%s lines=%s intentInitiated=%s' "$ops" "$lines" "$by_intent"
}
STAGES=("${LIFECYCLE_STAGES[@]}" S8 S9)
# Stages that wait on slices that have not merged; they skip by name, and only while this list names them.
# EMPTY since v1.12 built S6 and S7: a skip of any stage is then refused by the verdict.
AWAITING_STAGES=()

declare -A STAGE_CONTROLS=(
  [S1]=""
  [S2]="N1"
  [S3]="N2 N14 N15"
  [S3b]="N3 N4"
  [S3c]="N5"
  [S4]="N6a N6b"
  [S4b]="N7"
  [S5a]="N9"
  [S5b]="N8 N8b"
  [S6]="N10 N11 N12 N16 N17 N18 N19 N20 N22 N23 N24 N25"
  [S7]="N13 N21"
  [S8]="N26"
  [S9]="N27"
)

# The judge(s) that must go red for each planted defect. More than one means each of them must.
declare -A CONTROL_JUDGES=(
  [N1]="j_same"
  [N2]="j_secret_absent"
  [N3]="j_http"
  [N4]="j_counter_delta"
  [N5]="j_count_eq"
  [N6a]="j_differs"
  [N6b]="j_differs"
  [N7]="j_count_eq"
  [N8]="j_secret_ok j_role_login j_pods_ready j_same j_token"
  [N8b]="j_secret_ok"
  [N9]="j_pods_unready"
  [N10]="j_same"
  [N11]="j_same"
  [N12]="j_count_eq"
  [N13]="j_count_eq"
  [N14]="j_rc_nonzero j_count_eq"
  [N15]="j_count_eq"
  [N16]="j_same"
  [N17]="j_count_eq"
  [N18]="j_count_eq"
  [N19]="j_count_eq"
  [N20]="j_count_eq j_count_ge"
  [N21]="j_count_ge"
  [N22]="j_count_eq"
  [N23]="j_count_eq"
  [N24]="j_count_eq"
  [N25]="j_same"
  [N26]="j_same j_approved_shadow"
  [N27]="j_execution"
)

# The expectations of each control, one mark each (control-<N>-<key>). `verdict` requires ALL of a control's
# expectations: a control that goes red on its first expectation and stays green on a later one is a rig
# that cannot fail.
declare -A CONTROL_EXPECT=(
  [N1]="rev"
  [N2]="secret"
  [N3]="issued"
  [N4]="counter"
  [N5]="actions"
  [N6a]="digest"
  [N6b]="digest"
  [N7]="rows"
  [N8]="r2a r2b r2c r2d r2e r3 r4a r4b"
  [N8b]="r2a r2b r2c r2d"
  [N9]="pods"
  [N10]="heads"
  [N11]="lines"
  [N12]="shrink"
  [N13]="window"
  [N14]="refuse survive"
  [N15]="hook"
  [N16]="plan plan2 journal report feed"
  [N17]="status"
  [N18]="plans"
  [N19]="command"
  [N20]="window evals"
  [N21]="resume"
  [N22]="attempt"
  [N23]="revision"
  [N24]="publication"
  [N25]="write"
  [N26]="vote write cmdvote cmdrevoke"
  [N27]="identity generation"
)

# Every judge. `selftest` requires each to have at least one recorded pass and one recorded fail.
JUDGES=(
  j_rc j_rc_nonzero j_text_has j_same j_differs j_secret_ok j_secret_absent j_role_login j_login_works j_count_eq
  j_count_ge j_no_volume j_http j_counter_delta j_pods_ready j_pods_unready j_pods_unstarted j_token
  j_marks_current j_verdict j_approved_shadow j_host_elapsed j_execution
)

# ---------------------------------------------------------------------------
# THE JUDGES. Plain functions of plain evidence strings: no cluster, no kubectl, no global state beyond
# the tables above. Each prints one line of evidence and returns 0 (green) or 1 (red). EMPTY evidence is
# never green: a judge that read nothing has measured nothing, and "nothing changed" over two empty
# readings is the way a broken probe passes (the x509 rig's lesson).
# ---------------------------------------------------------------------------

# j_execution <independent ledger> <served preview>. Require the complete
# planted wave, including identities and heads outside the drifted subset.
j_execution() {
  if jq -e --argjson rows "$1" '
    ($rows|length)>0 and .rejected==false and .code==null and
    (.snapshot | .digestVersion==1 and .memberCount==($rows|length) and .nextOffset==null and .members==$rows and
      .maxDevicesPerWave==($rows|length) and .maxWavesPerHour==4 and .maxOpenWaves==1 and
      .claimsEnforced==true and .interlock=="UNAVAILABLE" and
      [.wave[].token]==[$rows[]|select(.code=="ELIGIBLE")|.token] and
      (.digest|test("^sha256:[a-f0-9]{64}$")))' <<<"$2" >/dev/null; then
    echo "the execution preview matches the planted ledger"
    return 0
  fi
  echo "refused preview or mismatch in cohort, heads, bounds or wave"
  return 1
}

# j_rc <label> <got> <want>: an exit status was exactly the wanted one.
j_rc() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: exit status '${2:-}' or wanted '${3:-}' is not a number"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: exit status $2, wanted $3"; return 1; }
  echo "$1: exit status $2"
}

# j_rc_nonzero <label> <got>: a command REFUSED (non-zero exit).
j_rc_nonzero() {
  is_num "${2:-}" || { echo "$1: exit status '${2:-}' is not a number"; return 1; }
  ((${2} != 0)) || { echo "$1: exit status 0, it was meant to refuse"; return 1; }
  echo "$1: refused with exit status $2"
}

# j_text_has <label> <text> <needle>: the text is non-empty and contains the needle.
j_text_has() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: no output to read (or no needle)"; return 1; }
  grep -qF -- "$3" <<<"$2" || { echo "$1: output does not contain '$3'"; return 1; }
  echo "$1: output contains '$3'"
}

# j_differs <label> <before> <after>: two readings are present and DIFFERENT. The comparator is never
# flipped to make a control: a defect is planted so that the same inequality goes red (N6a, N6b).
j_differs() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a reading is empty; nothing was measured"; return 1; }
  [[ "$2" != "$3" ]] || { echo "$1: the same value came back"; return 1; }
  echo "$1: differs from the saved one"
}

# j_secret_absent <name> <exists 0|1>
j_secret_absent() {
  case "${2:-}" in
  0) echo "Secret $1: absent" ;;
  1) echo "Secret $1: still present"; return 1 ;;
  *) echo "Secret $1: existence reading '${2:-}' is neither 0 nor 1"; return 1 ;;
  esac
}

# j_count_eq <label> <got> <want>: a count was exactly the wanted one.
j_count_eq() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: count '${2:-}' or wanted '${3:-}' is not a number"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: $2, wanted $3"; return 1; }
  echo "$1: $2"
}

# j_count_ge <label> <got> <min>
j_count_ge() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: count '${2:-}' or minimum '${3:-}' is not a number"; return 1; }
  ((${2} >= ${3})) || { echo "$1: $2, wanted at least $3"; return 1; }
  echo "$1: $2 (at least $3)"
}

# j_no_volume <label> <volume names, one per line, of the pod spec actually read> <name that must be absent>
# An empty listing is a failure to read the pod, not an absence.
j_no_volume() {
  [[ -n "${2:-}" ]] || { echo "$1: the pod spec listed no volumes at all; it was not read"; return 1; }
  ! grep -qxF -- "$3" <<<"$2" || { echo "$1: the volume '$3' is still mounted"; return 1; }
  echo "$1: no volume '$3'"
}

# j_http <label> <got> <want>: an HTTP status was exactly the wanted one (three digits).
j_http() {
  [[ "${2:-}" =~ ^[0-9]{3}$ && "${3:-}" =~ ^[0-9]{3}$ ]] || { echo "$1: HTTP status '${2:-}' (wanted '${3:-}') is not a status; the probe did not answer"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: HTTP $2, wanted $3"; return 1; }
  echo "$1: HTTP $2"
}

# j_counter_delta <label> <before> <after> <min>: a counter read before and after rose by at least min.
j_counter_delta() {
  is_num "${2:-}" && is_num "${3:-}" && is_num "${4:-}" || { echo "$1: counter reading is not a number (before='${2:-}' after='${3:-}')"; return 1; }
  local d=$((${3} - ${2}))
  ((d >= ${4})) || { echo "$1: counter moved by $d, wanted at least $4"; return 1; }
  echo "$1: counter moved by $d"
}

# j_pods_unready <label> <total> <ready> <log text> <role>: pods exist, none is Ready, and what they said
# (log or termination message) names the missing login.
j_pods_unready() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: pod counts '${2:-}' '${3:-}' are not numbers"; return 1; }
  ((${2} >= 1)) || { echo "$1: no pods exist to be not-Ready"; return 1; }
  ((${3} == 0)) || { echo "$1: $3 of $2 pods are Ready"; return 1; }
  [[ -n "${4:-}" && -n "${5:-}" ]] || { echo "$1: the pods said nothing to read"; return 1; }
  grep -qF -- "$5" <<<"$4" || { echo "$1: the pods' output does not name '$5'"; return 1; }
  echo "$1: no pod Ready and the output names $5"
}

# j_pods_unstarted <label> <total> <started containers> <events text> <Secret name>: pods exist, no
# container ever started, and a cluster event names the missing Secret.
j_pods_unstarted() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: counts '${2:-}' '${3:-}' are not numbers"; return 1; }
  ((${2} >= 1)) || { echo "$1: no pods exist to be not-started"; return 1; }
  ((${3} == 0)) || { echo "$1: $3 containers started"; return 1; }
  [[ -n "${4:-}" && -n "${5:-}" ]] || { echo "$1: no event to read"; return 1; }
  grep -qF -- "$5" <<<"$4" || { echo "$1: no event names '$5'"; return 1; }
  echo "$1: no container started and an event names $5"
}

# j_marks_current <head sha> <lines "mark-name sha", one per line>: marks exist and every one was recorded
# at THIS commit. A mark from another commit says nothing about this tree.
j_marks_current() {
  local head="${1:-}" name sha stale="" n=0
  [[ -n "$head" && "$head" != unknown ]] || { echo "marks: HEAD is unknown, so no mark can be tied to this commit"; return 1; }
  while read -r name sha; do
    [[ -n "$name" ]] || continue
    n=$((n + 1))
    [[ "$sha" == "$head" ]] || stale+=" $name($sha)"
  done <<<"${2:-}"
  ((n >= 1)) || { echo "marks: none recorded (run 'run' and 'control' first)"; return 1; }
  [[ -z "$stale" ]] || { echo "marks from another commit than $head:$stale"; return 1; }
  echo "marks: $n, all recorded at $head"
}

# j_verdict <passed stages> <red expectations "N:key"> <skipped stages> <require_all 0|1>: the rig refuses a
# PASS whose controls have not been run. Space-separated lists. A stage may be skipped only if it is an
# AWAITING stage; a control counts only when EVERY one of its expectations went red.
j_verdict() {
  local passed=" ${1:-} " reds=" ${2:-} " skipped=" ${3:-} " require_all="${4:-0}" s c k bad="" nskip=0 npass=0
  for s in "${STAGES[@]}"; do
    if [[ "$skipped" == *" $s "* ]]; then
      if [[ " ${AWAITING_STAGES[*]} " != *" $s "* ]]; then bad+="$s was skipped but is not an awaiting stage; "; continue; fi
      nskip=$((nskip + 1))
      [[ "$require_all" != 1 ]] || bad+="$s skipped (DC_INTENT_RIG_REQUIRE_ALL=1); "
      continue
    fi
    if [[ "$passed" != *" $s "* ]]; then bad+="$s did not pass; "; continue; fi
    npass=$((npass + 1))
    for c in ${STAGE_CONTROLS[$s]}; do
      [[ -n "${CONTROL_EXPECT[$c]:-}" ]] || { bad+="$s: control $c has no expectations; "; continue; }
      for k in ${CONTROL_EXPECT[$c]}; do
        [[ "$reds" == *" $c:$k "* ]] || bad+="$s: control $c expectation $k never went red; "
      done
    done
  done
  ((npass >= 1)) || bad+="no stage passed; "
  if [[ -n "$bad" ]]; then echo "verdict: ${bad%; }"; return 1; fi
  echo "verdict: $npass stages passed, every expectation of every control went red, $nskip skipped"
}

# ---------------------------------------------------------------------------
# Plain helpers (no cluster): digests, the verdict marks, the control guards. `selftest` exercises them.
# ---------------------------------------------------------------------------

# What `dcctl disable-area` prints per cleanup action, from its source (PR #3400, head 7c5a826c4, which was
# still being fixed when this was written: re-check it when #3400 merges). The closing summary lists each
# action on its own indented line, beginning with one of these verbs (bootstrap/disablearea_cleanup.go and
# disablearea_role.go): "deleted the retained failed migration Job ...", "deleted the migration pod ...",
# "switched the database login ... to NOLOGIN", "ended N session(s) of the database login ...", "removed the
# privileges the database login ...", "dropped the database login ...", "deleted the Secrets ...". The
# headings around them ("Disabled:", "Kept:", "Enable it again with:") and the settled line ("Nothing to do:
# ... Nothing was changed.") are not actions.
ACTION_RE_DEFAULT='^[[:space:]]+(deleted the |switched the database login |ended [0-9]+ session|removed the privileges |dropped the database login )'

# count_actions <output> <regex>: the number of action lines; NOTHING when there was no output (silence is
# not evidence of zero actions).
count_actions() {
  [[ -n "${1:-}" ]] || return 0
  { grep -iE -- "${2:-$ACTION_RE_DEFAULT}" <<<"$1" | grep -viE 'nothing to do|nothing was changed' || true; } | wc -l | tr -d ' '
}

state_dir="${DC_INTENT_RIG_STATE:-$repo_root/.run/intent-rig}"
marks="$state_dir/marks"
head_sha="$(git -C "$repo_root" rev-parse --short=10 HEAD 2>/dev/null || echo unknown)"
control_started=0

# A mark records when and at which commit; it counts only while that commit is still HEAD.
mark() { mkdir -p "$marks"; printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$head_sha" >"$marks/$1"; }
marked() { [[ -f "$marks/$1" && "$head_sha" != unknown && "$(awk 'NR == 1 { print $2 }' "$marks/$1")" == "$head_sha" ]]; }
clear_marks() { local p; for p in "$@"; do rm -f "${marks:?}/$p"; done; }
clear_control_marks() { rm -f "${marks:?}"/control-*; }

# reds_from_marks prints every "N:key" whose expectation mark is current.
reds_from_marks() {
  local c k out=""
  for c in "${!CONTROL_EXPECT[@]}"; do
    for k in ${CONTROL_EXPECT[$c]}; do
      if marked "control-$c-$k"; then out+=" $c:$k"; fi
    done
  done
  printf '%s\n' "$out"
}

# green <label> <judge> <args...>: the judge must be GREEN.
green() {
  local label="$1" out
  shift
  out="$("$@")" || fail "$label: $out"
  pass "$label: $out"
}

# expect_red <Nid> <key> <label> <judge> <args...>: the defect has been planted; the judge must go RED, and
# the expectation <key> of control <Nid> is marked. A judge that stays green is a rig that cannot fail:
# that is the finding. The mark is per expectation, so `verdict` can require the whole set.
expect_red() {
  local n="$1" key="$2" label="$3" out
  shift 3
  [[ " ${CONTROL_EXPECT[$n]:-} " == *" $key "* ]] || fail "rig bug: control $n has no expectation '$key'"
  if out="$("$@")"; then fail "control $n/$key ($label): the judge stayed GREEN on the planted defect: $out"; fi
  [[ -n "$out" ]] || fail "control $n/$key ($label): the judge went red but said nothing about why"
  red "$n/$key: $label: $out"
  mark "control-$n-$key"
}

# need_num / need_http / need_eq: the evidence under a control's red must be a REAL reading. A red judge
# over a probe that never answered has shown nothing, so that is the rig's failure, not a red.
need_num() { is_num "${2:-}" || fail "control reading '$1' is '${2:-}', not a number: the probe measured nothing, so a red judge would prove nothing"; }
need_http() { [[ "${2:-}" =~ ^[1-9][0-9]{2}$ ]] || fail "control reading '$1' is '${2:-}', not an HTTP status: the probe did not answer, so a red judge would prove nothing"; }
need_eq() { [[ "${2:-}" == "${3:-}" && -n "${3:-}" ]] || fail "control reading '$1' is '${2:-}', wanted '${3:-}' as the premise of the planted defect"; }

channel_delta() {
  local before="$1" after="$2" w0 p0 r0 b0 w1 p1 r1 b1
  read -r w0 p0 r0 b0 <<<"$before"
  read -r w1 p1 r1 b1 <<<"$after"
  is_num "$w0" && is_num "$w1" && is_num "$r0" && is_num "$r1" && is_num "$b0" && is_num "$b1" || return 1
  [[ -n "$p0" && "$p0" == "$p1" ]] || return 1
  ((w1 >= w0 && r1 >= r0 && b1 >= b0)) || return 1
  printf '%s %s %s\n' "$((w1 - w0))" "$((r1 - r0))" "$((b1 - b0))"
}

# channel_restart <before> <after>: the baseline to judge the next reading against when device-management may
# have been replaced in between, as every enable-area does. Only the process counter and the pod identity are
# new; the counter starts at 0, so everything the new process was ever asked still counts. The stored counts
# keep their value from BEFORE the restart, so a write made during it is seen.
channel_restart() {
  local before="$1" after="$2" w0 p0 r0 b0 w1 p1 r1 b1
  read -r w0 p0 r0 b0 <<<"$before"
  read -r w1 p1 r1 b1 <<<"$after"
  is_num "$w0" && is_num "$w1" && is_num "$r0" && is_num "$r1" && is_num "$b0" && is_num "$b1" || return 1
  [[ -n "$p0" && -n "$p1" ]] || return 1
  if [[ "$p0" == "$p1" ]]; then printf '%s\n' "$before"; else printf '0 %s %s %s\n' "$p1" "$r0" "$b0"; fi
}

# ---------------------------------------------------------------------------
# selftest: NO cluster. Each judge is fed recorded passes and recorded fails.
# ---------------------------------------------------------------------------

declare -A SELFTEST_PASS=() SELFTEST_FAIL=()

# st_pass <name> <judge> <args...>: the judge must be GREEN on this recorded input.
st_pass() {
  local name="$1" fn="$2" out
  shift 2
  out="$("$fn" "$@")" || fail "selftest: $fn refused the recorded GOOD input '$name': $out"
  SELFTEST_PASS[$fn]=$((${SELFTEST_PASS[$fn]:-0} + 1))
}

# st_fail <name> <judge> <args...>: the judge must be RED on this recorded input.
st_fail() {
  local name="$1" fn="$2" out
  shift 2
  if out="$("$fn" "$@")"; then fail "selftest: $fn accepted the recorded BAD input '$name': $out"; fi
  [[ -n "$out" ]] || fail "selftest: $fn refused '$name' but said nothing about why"
  SELFTEST_FAIL[$fn]=$((${SELFTEST_FAIL[$fn]:-0} + 1))
}

selftest_judges() {
  # exit statuses
  st_pass "exit 0" j_rc "enable" 0 0
  st_fail "exit 1 where 0 wanted" j_rc "enable" 1 0
  st_fail "no status" j_rc "enable" "" 0
  st_pass "refused" j_rc_nonzero "disable with an owned table" 1
  st_fail "disable that proceeded" j_rc_nonzero "disable with an owned table" 0
  st_fail "no status read" j_rc_nonzero "disable" ""

  # output text
  st_pass "no-op text" j_text_has "second enable" $'Nothing to do\nNothing was changed' "Nothing to do"
  st_fail "it re-applied" j_text_has "second enable" "Applying the instance ... done" "Nothing to do"
  st_fail "no output at all" j_text_has "second enable" "" "Nothing to do"

  # unchanged / changed
  st_pass "same revision" j_same "helm revision" 7 7
  st_fail "revision moved" j_same "helm revision" 7 8
  st_fail "both readings empty" j_same "helm revision" "" ""
  st_fail "one reading empty" j_same "pod UIDs" "a,b" ""
  st_pass "new credential" j_differs "mint credential" "d41d8cd9" "9e107d9d"
  st_fail "restored credential" j_differs "mint credential" "d41d8cd9" "d41d8cd9"
  st_fail "no new reading" j_differs "mint credential" "d41d8cd9" ""

  # Secrets and the role
  # the evidence line is exists|component|managed-by|owner-kind|instance|instance-uid|rv|generation
  st_pass "stamped Secret" j_secret_ok "dci-x-mint-automation" "1|automation|dcctl|instance|x|uid-1|42|" automation x
  st_fail "absent Secret" j_secret_ok "dci-x-mint-automation" "0|||||||" automation x
  st_fail "no dcctl stamp at all" j_secret_ok "dci-x-mint-automation" "1|automation||||||" automation x
  st_fail "a foreign owner reference is no stamp" j_secret_ok "dci-x-mint-automation" "1|automation|helm|instance|x|uid-1|42|" automation x
  st_fail "a cluster-owned Secret" j_secret_ok "dci-x-mint-automation" "1|automation|dcctl|cluster|||42|" automation x
  st_fail "another instance's Secret" j_secret_ok "dci-x-mint-automation" "1|automation|dcctl|instance|y|uid-1|42|" automation x
  st_fail "no instance UID" j_secret_ok "dci-x-mint-automation" "1|automation|dcctl|instance|x||42|" automation x
  st_fail "wrong component" j_secret_ok "dci-x-mint-automation" "1|other|dcctl|instance|x|uid-1|42|" automation x
  st_fail "no evidence" j_secret_ok "dci-x-mint-automation" "" automation x
  st_pass "Secret gone" j_secret_absent "dci-x-mint-automation" 0
  st_fail "Secret recreated" j_secret_absent "dci-x-mint-automation" 1
  st_fail "unreadable existence" j_secret_absent "dci-x-mint-automation" ""
  st_pass "role can log in" j_role_login x_automation t
  st_fail "role cannot log in" j_role_login x_automation f
  st_fail "role absent" j_role_login x_automation ""
  st_pass "a real login connected" j_login_works x_automation x_automation
  st_fail "a real login did not connect" j_login_works x_automation ""
  st_fail "connected as another user" j_login_works x_automation postgres

  # counts
  st_pass "zero cleanup actions" j_count_eq "cleanup actions" 0 0
  st_fail "a role was dropped" j_count_eq "cleanup actions" 1 0
  st_fail "count unreadable" j_count_eq "cleanup actions" "" 0
  st_pass "three intents" j_count_ge "observed rows" 3 1
  st_fail "no rows" j_count_ge "observed rows" 0 1
  st_fail "count not a number" j_count_ge "observed rows" "x" 1

  # the pod spec and HTTP
  st_pass "volume gone" j_no_volume "UM pod spec" $'config\ntls' "mint-automation"
  st_fail "volume still mounted" j_no_volume "UM pod spec" $'config\nmint-automation' "mint-automation"
  st_fail "pod spec not read" j_no_volume "UM pod spec" "" "mint-automation"
  st_pass "401" j_http "mint after disable" 401 401
  st_fail "issued before disable" j_http "mint after disable" 200 401
  st_fail "no answer" j_http "mint after disable" 000 401
  st_fail "no status" j_http "mint after disable" "" 401

  # counters
  st_pass "counter rose" j_counter_delta "bad_credential" 4 5 1
  st_fail "counter did not move" j_counter_delta "bad_credential" 4 4 1
  st_fail "counter fell (a restarted pod)" j_counter_delta "bad_credential" 4 0 1
  st_fail "counter unreadable" j_counter_delta "bad_credential" "" 5 1

  # pods
  st_pass "all Ready" j_pods_ready "automation" 2 2
  st_fail "one not Ready" j_pods_ready "automation" 2 1
  st_fail "no pods" j_pods_ready "automation" 0 0
  st_pass "not Ready, names the login" j_pods_unready "automation" 2 0 'FATAL: password authentication failed for user "x_automation"' x_automation
  st_fail "a pod is Ready" j_pods_unready "automation" 2 1 'x_automation refused' x_automation
  st_fail "log does not name the login" j_pods_unready "automation" 2 0 'connection refused' x_automation
  st_fail "no log at all" j_pods_unready "automation" 2 0 "" x_automation
  st_fail "no pods to be unready" j_pods_unready "automation" 0 0 'x_automation' x_automation
  st_pass "never started, event names the Secret" j_pods_unstarted "automation" 1 0 'MountVolume.SetUp failed: secret "dci-x-mint-automation" not found' dci-x-mint-automation
  st_fail "a container started" j_pods_unstarted "automation" 1 1 'secret "dci-x-mint-automation" not found' dci-x-mint-automation
  st_fail "event names another Secret" j_pods_unstarted "automation" 1 0 'secret "dci-x-rdb-automation" not found' dci-x-mint-automation
  st_fail "no events" j_pods_unstarted "automation" 1 0 "" dci-x-mint-automation

  # a mint's answer
  st_pass "token issued" j_token "mint after upgrade" 200 '{"token":"abcdefghijklmnop","expiresAt":"2030-01-01T00:00:00Z"}'
  st_fail "refused" j_token "mint after upgrade" 401 '{"token":"abcdefghijklmnop"}'
  st_fail "200 with no token" j_token "mint after upgrade" 200 '{}'
  st_fail "200 with a stub token" j_token "mint after upgrade" 200 '{"token":"x"}'

  # the marks must be from this commit
  st_pass "every mark from HEAD" j_marks_current abc1234567 $'stage-S1 abc1234567\ncontrol-N1-rev abc1234567'
  st_fail "a stale control mark" j_marks_current abc1234567 $'stage-S1 abc1234567\ncontrol-N1-rev 0000000000'
  st_fail "no marks at all" j_marks_current abc1234567 ""
  st_fail "HEAD unknown" j_marks_current unknown $'stage-S1 unknown'
  st_fail "HEAD empty" j_marks_current "" $'stage-S1 abc1234567'

  # the verdict: a control counts only when EVERY expectation went red
  local all_stages="S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7 S8 S9" all_reds first_reds
  all_reds="$(tokens_for N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b N10 N11 N12 N16 N17 N18 N19 N20 N22 N23 N24 N25 N13 N21 N26 N27)"
  local rows='[{"deviceId":"17","token":"lamp","generation":"7","revision":"3","code":"ELIGIBLE"}]' preview
  preview='{"rejected":false,"code":null,"snapshot":{"digestVersion":1,"memberCount":1,"nextOffset":null,
    "maxDevicesPerWave":1,"maxWavesPerHour":4,"maxOpenWaves":1,"claimsEnforced":true,"interlock":"UNAVAILABLE",
    "digest":"sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef","members":'"$rows"',"wave":[{"token":"lamp"}]}}'
  st_pass "reviewed wave" j_execution "$rows" "$preview"
  local prior_rows current_rows
  prior_rows="$(jq -c '. + [{"deviceId":"18","token":"pump","generation":"9","revision":"2","code":"ELIGIBLE"}]' <<<"$rows")"
  current_rows="$(jq -c 'map(select(.token!="pump"))' <<<"$prior_rows")"
  st_pass "a reviewed device left the selector and is omitted" j_execution "$current_rows" "$preview"
  st_fail "the previous selector ledger still expects the departed device" j_execution "$prior_rows" "$preview"
  st_fail "replacement" j_execution "${rows/17/99}" "$preview"
  st_fail "same value, new generation" j_execution "${rows/\"7\"/\"8\"}" "$preview"
  st_fail "refusal" j_execution "$rows" '{"rejected":true,"code":"UNREVIEWED_MEMBER","snapshot":null}'
  st_fail "S9 lost the head check" j_verdict "$all_stages" "${all_reds/N27:generation/}" "" 1
  first_reds="$(tokens_for N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b)"
  st_pass "everything passed, every expectation red" j_verdict "$all_stages" "$all_reds" "" 1
  st_pass "everything passed, without REQUIRE_ALL" j_verdict "$all_stages" "$all_reds" "" 0
  # Nothing awaits any more: the v1.11 shape (S6 and S7 skipped by name) is refused, with or without
  # REQUIRE_ALL.
  st_fail "S6 and S7 skipped now that they are built" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a S5b" "$first_reds" "S6 S7" 0
  st_fail "S6 and S7 skipped under REQUIRE_ALL" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a S5b" "$first_reds" "S6 S7" 1
  # The skip mechanism itself, for the next stage that awaits a slice: a stage named in AWAITING_STAGES may
  # skip without REQUIRE_ALL and may not with it.
  local saved_awaiting=("${AWAITING_STAGES[@]}")
  AWAITING_STAGES=(S7)
  st_pass "an awaiting stage skipped by name" j_verdict "${all_stages/ S7/}" "${all_reds/ N13:window N21:resume/}" "S7" 0
  st_fail "an awaiting stage skipped under REQUIRE_ALL" j_verdict "${all_stages/ S7/}" "${all_reds/ N13:window N21:resume/}" "S7" 1
  AWAITING_STAGES=("${saved_awaiting[@]}")
  st_fail "S6 went red on all but one of N16's expectations" j_verdict "$all_stages" "${all_reds/N16:journal/}" "" 1
  st_fail "S7's resume control never ran" j_verdict "$all_stages" "${all_reds/N21:resume/}" "" 1
  st_fail "a stage that is not awaiting was skipped" j_verdict "${all_stages/ S3 / }" "$all_reds" "S3" 0
  st_fail "the approval stage did not pass" j_verdict "${all_stages/ S8/}" "$all_reds" "" 0
  st_fail "the unauthorized-vote control never ran" j_verdict "$all_stages" "${all_reds/N26:vote/}" "" 1
  st_fail "the post-quorum write control never ran" j_verdict "$all_stages" "${all_reds/N26:write/}" "" 1
  st_fail "the first-vote command control never ran" j_verdict "$all_stages" "${all_reds/N26:cmdvote/}" "" 1
  st_fail "the revocation command control never ran" j_verdict "$all_stages" "${all_reds/N26:cmdrevoke/}" "" 1
  st_fail "a control never ran (N5)" j_verdict "$all_stages" "${all_reds/N5:actions/}" "" 0
  st_fail "N8 went red on all but its last expectation" j_verdict "$all_stages" "${all_reds/N8:r4b/}" "" 0
  st_fail "N14 went red on one of its two forms" j_verdict "$all_stages" "${all_reds/N14:survive/}" "" 0
  st_fail "N8b rotated through three Secrets of four" j_verdict "$all_stages" "${all_reds/N8b:r2d/}" "" 0
  st_fail "a bare control id is not an expectation" j_verdict "$all_stages" "N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b" "" 0
  st_fail "a stage missing from both lists" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a" "$all_reds" "" 0
  st_fail "nothing ran" j_verdict "" "" "S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7" 0
}

# The print path never lets a secret through: a JWT-shaped string, a "password" pair, a bearer header and a
# Secret-sized value go through every print function and the stream filter, and none of them survives.
selftest_scrub() {
  local jwt='eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJ4eHh4In0.c2lnbmF0dXJlc2lnbmF0dXJl' pw='hunter2hunter2' bearer='zzz.yyy-www' tok='opaque-token-value' blob='QWxhZGRpbjpvcGVuU2VzYW1lQWxhZGRpbjpvcGVuU2VzYW1l' cred='c0ffee77' pw2='plainpw99'
  local sample out fn leaks s
  # One secret per line, each reachable by ONE rule only, so removing any rule leaves its line leaking.
  sample="$(printf '%s
'     "resp {\"data\":{\"login\":{\"identityToken\":\"$tok\"}},\"password\":\"$pw\"}"     "sent Bearer $bearer"     "token was $jwt"     "got $blob"     "password: $pw2"     "X-DC-Area-Credential: $cred")"
  for fn in say note pass red warn fail; do
    out="$( (set +e; "$fn" "$sample") 2>&1 )" || true
    leaks=""
    for s in "$jwt" "$pw" "$bearer" "$tok" "$blob" "$cred" "$pw2"; do [[ "$out" != *"$s"* ]] || leaks+=" $s"; done
    [[ -z "$leaks" ]] || fail "selftest: the print function '$fn' let a secret through:$(printf '%s' "$leaks" | cut -c1-60)..."
    [[ "$out" == *"redacted"* ]] || fail "selftest: the print function '$fn' printed '${out:0:60}': nothing was redacted"
  done
  out="$(printf '%s
' "$sample" | redact)"
  leaks=""
  for s in "$jwt" "$pw" "$bearer" "$tok" "$blob" "$cred" "$pw2"; do [[ "$out" != *"$s"* ]] || leaks+=" x"; done
  [[ -z "$leaks" ]] || fail "selftest: the stream filter (redact) let a secret through"
  # What is NOT a secret stays readable, or the evidence lines would be useless.
  out="$(scrub_str 'Secret dci-x-mint-automation: present; pods unchanged (8f2c1d9e-1111-2222-3333-444455556666)')"
  [[ "$out" == 'Secret dci-x-mint-automation: present; pods unchanged (8f2c1d9e-1111-2222-3333-444455556666)' ]] || fail "selftest: the scrub damaged an evidence line: $out"
  # gql reports a FIXED summary, never the raw body.
  if command -v jq >/dev/null 2>&1; then
    out="$(gql_error_line "mutation login" "$(jq -cn --arg m "denied: password: $pw for token=$tok with Bearer $bearer $jwt" '{errors:[{message:$m,extensions:{code:"UNAUTHENTICATED",password:"x"}}],data:null}')")"
    [[ "$out" == *UNAUTHENTICATED* ]] || fail "selftest: gql's error report lost the error code: $out"
    [[ "$out" != *"$pw"* && "$out" != *"$tok"* && "$out" != *"$jwt"* ]] || fail "selftest: gql's error report let a secret through: $out"
  fi
}

# count_actions on the real shapes of disable-area's output (PR #3400's source).
selftest_actions() {
  local first second refused
  first=$'  Disabled: automation\n    deleted the retained failed migration Job intentrig-automation-migrate\n    switched the database login intentrig_automation to NOLOGIN\n    ended 2 session(s) of the database login intentrig_automation\n    removed the privileges the database login intentrig_automation held in the instance\x27s database\n    dropped the database login intentrig_automation\n    deleted the Secrets dci-intentrig-mint-automation, dci-intentrig-rdb-automation\n  Kept: its schema and rows in the instance\x27s database\n  Enable it again with: dcctl enable-area local intentrig automation'
  second=$'\nNothing to do: automation is not enabled on instance "intentrig", and nothing it left outside the release is still there. Nothing was changed.'
  refused=$'the database login "intentrig_automation" owns table automation.rig_owned_probe. An area\x27s login owns nothing'
  [[ "$(count_actions "$first")" == 6 ]] || fail "selftest: count_actions read '$(count_actions "$first")' actions from a real first disable, wanted 6"
  [[ "$(count_actions "$second")" == 0 ]] || fail "selftest: count_actions read actions from a settled disable"
  [[ "$(count_actions "$refused")" == 0 ]] || fail "selftest: count_actions read actions from a refusal"
  [[ -z "$(count_actions "")" ]] || fail "selftest: count_actions of no output printed a number (silence is not zero actions)"
}

# tokens_for <controls...> prints every "N:key" expectation of those controls.
tokens_for() {
  local n k out=""
  for n in "$@"; do for k in ${CONTROL_EXPECT[$n]}; do out+=" $n:$k"; done; done
  printf '%s\n' "$out"
}

# Check both changed and untouched device rows against the pre-repair ledger. A repaired device's new head
# must be GREATER than its previous one, not previous+1: every head is drawn from ONE global Postgres sequence
# (entity_attribute_generation_seq), so one device's heads are strictly increasing but never consecutive.
pin_repair_matches() {
  awk -F'|' -v first="$3" -v last="$4" -v value="$5" -v count="$6" '
    FNR == NR { old[$1] = $0; prior[$1] = $4; n++; next }
    {
      if (NF != 4 || !($1 in old) || $4 !~ /^[0-9]+$/) exit 1
      i = substr($1, length($1)-1) + 0
      if (i >= first && i <= last) {
        if ($2 != value || $4 + 0 <= prior[$1] + 0 || $0 == old[$1]) exit 1
      } else if ($0 != old[$1]) exit 1
      delete old[$1]; seen++
    }
    END { if (n != count || seen != count) exit 1 }
  ' <(printf '%s\n' "$1") <(printf '%s\n' "$2")
}

# The pure helpers: digests, marks, the control guards.
selftest_helpers() {
  local tmp want got saved_marks="$marks" saved_head="$head_sha"
  tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-intent-selftest.XXXXXX")"
  # An absent value has NO digest (the digest of empty input is a real-looking string); a present one is the
  # digest of the decoded bytes, the same the saved file gets.
  [[ -z "$(digest_b64 "")" ]] || fail "selftest: digest_b64 of an absent value printed '$(digest_b64 "")'; it must print nothing"
  [[ -z "$(digest_b64 '***' 2>/dev/null)" ]] || fail "selftest: digest_b64 of undecodable input printed something"
  want="$(printf 'abc' | sha256sum | cut -c1-16)"
  got="$(digest_b64 "$(printf 'abc' | base64)")"
  [[ -n "$got" && "$got" == "$want" ]] || fail "selftest: digest_b64 of 'abc' is '$got', wanted '$want' (the digest of the decoded bytes)"
  printf 'abc' >"$tmp/saved"
  [[ "$got" == "$(sha256sum "$tmp/saved" | cut -c1-16)" ]] || fail "selftest: digest_b64 disagrees with the digest of the saved file"
  [[ "$got" != "$(digest_b64 "$(printf 'abd' | base64)")" ]] || fail "selftest: digest_b64 gave two different values the same digest"
  st_fail "an absent credential is never 'a new credential'" j_differs "rdb credential" "$want" "$(digest_b64 "")"

  # Per-expectation control marks, at this commit only.
  marks="$tmp/marks"
  head_sha=aaaaaaaaaa
  expect_red N8 r2a "first expectation" j_rc "x" 1 0 >/dev/null
  marked control-N8-r2a || fail "selftest: expect_red did not mark the expectation that went red"
  marked control-N8-r4b && fail "selftest: expect_red marked an expectation it was not given"
  [[ "$(reds_from_marks | xargs)" == "N8:r2a" ]] || fail "selftest: reds_from_marks is '$(reds_from_marks)', wanted only N8:r2a after one expectation of N8"
  st_fail "N8 with one of its eight expectations marked" j_verdict "S5b" "$(reds_from_marks)" "" 0
  if (expect_red N8 r2b "a judge that stays green" j_rc "x" 0 0 >/dev/null 2>&1); then fail "selftest: expect_red accepted a judge that stayed GREEN"; fi
  marked control-N8-r2b && fail "selftest: a green judge left a mark"
  if (expect_red N8 nokey "an expectation nobody declared" j_rc "x" 1 0 >/dev/null 2>&1); then fail "selftest: expect_red accepted an undeclared expectation"; fi
  head_sha=bbbbbbbbbb
  marked control-N8-r2a && fail "selftest: a mark from another commit still counts"
  [[ -z "$(reds_from_marks | xargs)" ]] || fail "selftest: a stale mark reached reds_from_marks"
  head_sha=unknown
  mark control-N8-r2c
  marked control-N8-r2c && fail "selftest: a mark counts when HEAD is unknown"
  head_sha=aaaaaaaaaa
  clear_control_marks
  [[ -z "$(reds_from_marks | xargs)" ]] || fail "selftest: clear_control_marks left a mark"

  # The control guards: a red over a probe that never answered is the rig's failure.
  (need_num "count" "" 2>/dev/null) && fail "selftest: need_num accepted an empty reading"
  need_num "count" 3
  (need_http "status" "000" 2>/dev/null) && fail "selftest: need_http accepted 000 (no answer)"
  (need_http "status" "" 2>/dev/null) && fail "selftest: need_http accepted an empty status"
  need_http "status" 401
  (need_eq "exists" "" "0" 2>/dev/null) && fail "selftest: need_eq accepted an empty reading"
  need_eq "exists" 0 0
  local before=$'rig-01|40|old|1\nrig-02|10|old|1'
  pin_repair_matches "$before" $'rig-01|40|old|1\nrig-02|40|new|2' 2 2 40 2 ||
    fail "selftest: the exact repair was refused"
  if pin_repair_matches "$before" $'rig-01|40|new|2\nrig-02|40|new|2' 2 2 40 2; then
    fail "selftest: an extra write to a device outside the repair was accepted"
  fi
  pin_repair_matches "$before" $'rig-01|40|old|1\nrig-02|40|new|7' 2 2 40 2 ||
    fail "selftest: a repair whose head jumped (the heads share one sequence) was refused"
  if pin_repair_matches "$before" $'rig-01|40|old|1\nrig-02|40|new|1' 2 2 40 2; then
    fail "selftest: a repair that did not move the head was accepted"
  fi
  if pin_repair_matches "$before" $'rig-01|40|old|1\nrig-02|10|new|2' 2 2 40 2; then
    fail "selftest: a repair that left the wrong value was accepted"
  fi

  # A restart of device-management between two readings: the process counter and pod identity are new,
  # the stored counts are not.
  local old='7 uid-a/0, 101 900' base fx='0 0' still='bulkChanges=0 lines=0 intentInitiated=0'
  restart_judge() { # <the reading after the restart>
    local d
    d="$(channel_delta "$base" "$1")" || { echo "readings changed sources or reset"; return 1; }
    j_approved_shadow 'SHADOW true' "$still" 0 0123456789abcdef 0123456789abcdef "$d" "$fx" "$fx"
  }
  channel_delta "$old" '0 uid-b/0, 101 900' >/dev/null && fail "selftest: channel_delta compared two different pods"
  base="$(channel_restart "$old" '0 uid-b/0, 101 900')" || fail "selftest: channel_restart refused a plain restart"
  restart_judge '0 uid-b/0, 101 900' >/dev/null || fail "selftest: a restart with every stored count unchanged was refused"
  restart_judge '1 uid-b/0, 101 900' >/dev/null && fail "selftest: a mutation sent to the new process was accepted"
  restart_judge '0 uid-b/1, 101 900' >/dev/null && fail "selftest: a second, unexplained restart was accepted"
  # The write happened DURING the restart, so it is already in the reading the baseline is made from.
  local moved
  for moved in '0 uid-b/0, 102 900' '0 uid-b/0, 101 901' '0 uid-b/0, 100 900' '1 uid-b/0, 101 900'; do
    base="$(channel_restart "$old" "$moved")" || fail "selftest: channel_restart refused '$moved'"
    restart_judge "$moved" >/dev/null && fail "selftest: a change made during the restart was accepted: '$moved'"
  done
  [[ "$(channel_restart "$old" '9 uid-a/0, 101 900')" == "$old" ]] || fail "selftest: channel_restart moved a baseline although no pod changed"
  channel_restart "$old" '0  101 900' >/dev/null && fail "selftest: channel_restart accepted a reading without a pod"
  unset -f restart_judge

  marks="$saved_marks"
  head_sha="$saved_head"
  rm -rf "${tmp:?}"
}

# The tables must be consistent: no control without a stage, no stage control without a judge, no judge
# without a recorded pass AND a recorded fail.
selftest_tables() {
  local want="N1 N2 N3 N4 N5 N6a N6b N7 N8 N8b N9 N10 N11 N12 N13 N14 N15 N16 N17 N18 N19 N20 N21 N22 N23 N24 N25 N26 N27" n s j seen="" fns found
  for s in "${STAGES[@]}"; do
    [[ -v "STAGE_CONTROLS[$s]" ]] || fail "selftest: stage $s has no STAGE_CONTROLS entry"
    seen+=" ${STAGE_CONTROLS[$s]}"
  done
  for n in $want; do
    [[ " $seen " == *" $n "* ]] || fail "selftest: planted defect $n belongs to no stage"
    [[ "$(tr ' ' '\n' <<<"$seen" | grep -cx -- "$n")" == 1 ]] || fail "selftest: planted defect $n belongs to more than one stage"
    [[ -n "${CONTROL_JUDGES[$n]:-}" ]] || fail "selftest: planted defect $n names no judge that must go red"
    [[ -n "${CONTROL_EXPECT[$n]:-}" ]] || fail "selftest: planted defect $n has no expectations to mark"
    for j in ${CONTROL_JUDGES[$n]}; do
      [[ " ${JUDGES[*]} " == *" $j "* ]] || fail "selftest: $n names $j, which is not a registered judge"
    done
  done
  for n in $seen; do [[ " $want " == *" $n "* ]] || fail "selftest: a stage names the unknown defect $n"; done
  for n in "${!CONTROL_EXPECT[@]}"; do [[ " $want " == *" $n "* ]] || fail "selftest: CONTROL_EXPECT names the unknown defect $n"; done
  for j in "${JUDGES[@]}"; do
    declare -F "$j" >/dev/null || fail "selftest: registered judge $j is not defined"
    ((${SELFTEST_PASS[$j]:-0} >= 1)) || fail "selftest: judge $j was never fed a recorded PASS"
    ((${SELFTEST_FAIL[$j]:-0} >= 1)) || fail "selftest: judge $j was never fed a recorded FAIL"
  done
  # Every j_* function in this file is registered: a judge nobody listed is a judge nobody tested.
  fns="$(declare -F | awk '$3 ~ /^j_/ { print $3 }')"
  for found in $fns; do
    [[ " ${JUDGES[*]} " == *" $found "* ]] || fail "selftest: $found is a judge that is not in JUDGES"
  done
  for s in "${AWAITING_STAGES[@]}"; do
    [[ " ${STAGES[*]} " == *" $s "* ]] || fail "selftest: awaiting stage $s is not a stage"
  done
  # N8 judges through the shared repair judgements, so each of its expectations must be one of their ids.
  for n in ${CONTROL_EXPECT[N8]}; do
    [[ " ${AREA_REPAIR_IDS[*]} " == *" $n "* ]] || fail "selftest: N8 expects '$n', which is not a repair judgement of hack/lib/area-rig.sh"
  done
}

# The file itself: LF-only, so a shebang survives a Windows editor.
selftest_file() {
  local self="${BASH_SOURCE[0]}"
  [[ "$(tr -cd '\r' <"$self" | wc -c | tr -d ' ')" == 0 ]] || fail "selftest: $self has CR characters; it must be LF-only"
  [[ "$(head -c 19 "$self")" == '#!/usr/bin/env bash' ]] || fail "selftest: $self has no working shebang"
}

# The stubs below replace k, login and gql for admin_login, which calls them.
# shellcheck disable=SC2329
selftest_admin_login() (
  local namespace=fixture instance=fixture um=https://fixture admin_token="" want=fresh requests=0
  k() { printf '%s' c2VsZnRlc3Q=; }
  login() { printf '%s' "$want"; }
  gql() {
    requests=$((requests + 1))
    [[ "$1" == "$um/admin/graphql" && "$2" == "$want" ]] || {
      printf 'HTTP 401 authentication required\n' >&2
      return 1
    }
    printf '{}\n'
  }

  admin_login
  [[ "$admin_token" == fresh ]] || fail "selftest: admin login did not populate the cache"
  want=unexpected
  admin_login
  [[ "$admin_token" == fresh ]] || fail "selftest: admin login discarded a fresh token"

  SECONDS=$((SECONDS + 901))
  want=renewed
  [[ "$(adm '{tenantTiers{token}}')" == '{}' ]] || fail "selftest: adm sent an expired admin token"
  # The query ran in a subshell, so the parent still holds the expired token.
  adm_idem 'mutation{createTenant{token}}' || fail "selftest: adm_idem sent an expired admin token"
  [[ "$admin_token" == renewed ]] || fail "selftest: adm_idem did not update the admin token cache"

  want=refused
  if adm '{tenantTiers{token}}' >/dev/null 2>&1; then fail "selftest: adm accepted a 401"; fi
  [[ "$requests" == 1 ]] || fail "selftest: adm retried a 401"
)

# j_host_elapsed <start> <now> <seconds>: the walk's own clock (epoch seconds, not the database's) saw at least
# <seconds> go by, less a two-minute allowance for the gap between publishing and the first observation.
j_host_elapsed() {
  is_num "${1:-}" && is_num "${2:-}" && is_num "${3:-}" || { echo "host clock readings '${1:-}' '${2:-}' '${3:-}' are not numbers"; return 1; }
  if (($2 - $1 + 120 >= $3)); then echo "the host clock saw $(($2 - $1))s of $3s"; return 0; fi
  echo "the host clock saw only $(($2 - $1))s of the $3s observation: the database clock was shortened or the wait skipped"
  return 1
}

# The same judge reads S8 and N26. The three channel deltas are mutation attempts,
# configuration revisions and desired-stream publications, in that order.
j_approved_shadow() { # <lifecycle and plan> <bulk> <commands> <heads before> <heads after> <channels> <effects before> <effects after>
  j_same 'lifecycle and current plan' 'SHADOW true' "$1" || return 1
  j_same 'bulk operations and lines' 'bulkChanges=0 lines=0 intentInitiated=0' "$2" || return 1
  j_count_eq 'commands' "$3" 0 || return 1
  j_same 'desired attribute heads' "$4" "$5" || return 1
  j_same 'mutation attempts, configuration revisions and desired publications' '0 0 0' "$6" || return 1
  [[ -n "${7:-}" ]] || { echo "permit and effect-outbox counts were not read"; return 1; }
  j_same 'permits and effect outboxes' "$7" "${8:-}"
}

TestApprovedIntentRemainsInShadow() {
  local state='SHADOW true' bulk='bulkChanges=0 lines=0 intentInitiated=0' head=0123456789abcdef fx='3 0'
  if [[ " ${STAGES[*]} " != *" S8 "* || " ${AWAITING_STAGES[*]} " == *" S8 "* ]]; then
    printf '%s\n' '--- FAIL: TestApprovedIntentRemainsInShadow' \
      '    required S8 evidence is missing: the verdict can pass without checking SHADOW and zero effects after quorum' >&2
    return 1
  fi
  st_pass TestApprovedIntentRemainsInShadow j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 missing lifecycle' j_approved_shadow '' "$bulk" 0 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 left SHADOW' j_approved_shadow 'ACTIVE true' "$bulk" 0 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 active plan' j_approved_shadow 'SHADOW false' "$bulk" 0 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 operation' j_approved_shadow "$state" 'bulkChanges=1 lines=0 intentInitiated=0' 0 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 line' j_approved_shadow "$state" 'bulkChanges=0 lines=1 intentInitiated=0' 0 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 command' j_approved_shadow "$state" "$bulk" 1 "$head" "$head" '0 0 0' "$fx" "$fx"
  st_fail 'S8 desired head' j_approved_shadow "$state" "$bulk" 0 "$head" fedcba9876543210 '0 0 0' "$fx" "$fx"
  st_fail 'S8 absent heads' j_approved_shadow "$state" "$bulk" 0 '' '' '0 0 0' "$fx" "$fx"
  st_fail 'S8 mutation attempt' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '1 0 0' "$fx" "$fx"
  st_fail 'S8 revision' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '0 1 0' "$fx" "$fx"
  st_fail 'S8 publication' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '0 0 1' "$fx" "$fx"
  st_fail 'S8 absent channels' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '' "$fx" "$fx"
  st_fail 'S8 permit or outbox' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '0 0 0' '3 0' '4 0'
  st_fail 'S8 outbox' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '0 0 0' '3 0' '3 1'
  st_fail 'S8 absent effects' j_approved_shadow "$state" "$bulk" 0 "$head" "$head" '0 0 0' '' ''
  [[ " ${LIFECYCLE_STAGES[*]} " != *" S8 "* ]] || fail 'stamped lifecycle coverage must fit its CI job'
  printf '%s\n' '--- PASS: TestApprovedIntentRemainsInShadow'
}

# The stamped mode's stage selection is judged by what `want` DISPATCHES, not by a list.
selftest_dispatch() {
  local saved=("${STAGES[@]}") saved_only="${only_stages:-}" walked
  only_stages=""
  stamped_stages
  want S7 || fail 'selftest: the stamped gate does not dispatch S7'
  ! want S8 || fail 'selftest: the stamped gate would dispatch S8 and its 24-hour wait'
  ! want S9 || fail 'selftest: the stamped lifecycle gate unexpectedly dispatches S9'
  walked="$(walk_stages)"
  [[ "$walked" == "${LIFECYCLE_STAGES[*]}" ]] || fail "selftest: the stamped gate walks '$walked'"
  STAGES=("${saved[@]}")
  want S8 || fail 'selftest: the full walk does not dispatch S8'
  want S9 || fail 'selftest: the full walk does not dispatch S9'
  only_stages="S1"
  ! want S8 || fail 'selftest: a stage filter still dispatched S8'
  only_stages="$saved_only"
  STAGES=("${saved[@]}")
}

# A failed SQL command fails the helper even under `x || fail`; a head without a generation is not a digest.
shadow_effects() {
  local permits outboxes
  permits="$(psql_in "$dm_db" "SELECT count(*) FROM \"device-management\".effect_permits WHERE tenant_id = '$tenant_a'")" || return 1
  outboxes="$(psql_in "$dm_db" "SELECT count(*) FROM \"device-management\".agent_effect_outboxes WHERE tenant_id = '$tenant_a'")" || return 1
  is_num "$permits" && is_num "$outboxes" || return 1
  printf '%s\n' "$permits" "$outboxes"
}

execution_response() {
  # Either missing schema element can be the first validation error from an old pod.
  if jq -e 'any(.errors[]?.message;
      startswith("Cannot query field \"previewIntentExecution\"") or startswith("Unknown type \"IntentExecutionInput\""))' <<<"$1" >/dev/null 2>&1; then
    echo "device-management does not serve previewIntentExecution (a v1.18 or earlier pod answered)" >&2
    return 2
  fi
  jq -ce 'select((.errors // [] | length)==0) | .data.previewIntentExecution' <<<"$1"
}

selftest_probes() {
  local rows good out
  rows=$'d-1|40|2026-01-01|3\nd-2|40|2026-01-01|4'
  good="$(heads_digest "$rows" 2)"
  [[ -n "$good" ]] || fail 'selftest: heads_digest refused complete rows'
  [[ -z "$(heads_digest $'d-1|40|2026-01-01|3\nd-2|40|2026-01-01|-' 2)" ]] || fail 'selftest: heads_digest accepted a missing generation'
  [[ -z "$(heads_digest $'d-1|-|2026-01-01|3\nd-2|40|2026-01-01|4' 2)" ]] || fail 'selftest: heads_digest accepted a missing value'
  [[ -z "$(heads_digest "$rows" 3)" ]] || fail 'selftest: heads_digest accepted a missing row'
  (
    dm_db=x cd_db=y tenant_a=t pin_key=k fleet_prefix=p FLEET_N=2
    psql_in() { printf '%s\n' 'd-1|40|2026-01-01|3' 'd-2|40|2026-01-01|4'; return 1; }
    if out="$(heads)"; then exit 1; fi
    psql_in() { printf '0'; return 1; }
    if out="$(bulk_ev 0 0)"; then exit 1; fi
    psql_in() { printf '0'; }
    [[ "$(bulk_ev 0 0)" == 'bulkChanges=0 lines=0 intentInitiated=0' ]] || exit 1
  ) || fail 'selftest: heads or bulk_ev reported success after a failed SQL command'
  (
    dm_db=x tenant_a=t
    psql_in() { printf '0'; [[ "$2" != *"$failed_read"* ]]; }
    for failed_read in effect_permits agent_effect_outboxes; do
      if out="$(shadow_effects)"; then exit 1; fi
      [[ -z "$out" ]] || exit 1
    done
    failed_read=unrelated
    [[ "$(shadow_effects)" == $'0\n0' ]]
  ) || fail 'selftest: permit and outbox evidence must both be read successfully'
  local message rc
  for message in 'Cannot query field "previewIntentExecution" on type "Query".' 'Unknown type "IntentExecutionInput".'; do
    rc=0
    out="$(execution_response "$(jq -cn --arg msg "$message" '{errors:[{message:$msg}]}')" 2>&1)" || rc=$?
    [[ "$rc" == 2 && "$out" == *'a v1.18 or earlier pod answered'* ]] ||
      fail "selftest: missing execution schema did not report an old pod for $message"
  done
  rc=0
  execution_response '{"errors":[{"message":"Unknown type \"Unrelated\"."}]}' >/dev/null || rc=$?
  [[ "$rc" != 0 && "$rc" != 2 ]] || fail 'selftest: unrelated GraphQL errors must fail with their own status'
  [[ "$(execution_response '{"data":{"previewIntentExecution":{"rejected":false}}}')" == '{"rejected":false}' ]] ||
    fail 'selftest: execution response refused a served query'
  st_pass 'host clock saw the whole dwell' j_host_elapsed 1000 87400 86400
  st_fail 'host clock saw a shortened dwell' j_host_elapsed 1000 1600 86400
  st_fail 'host clock readings absent' j_host_elapsed '' 5 86400
}

cmd_selftest() {
  say "selftest: every judge is fed recorded good and bad evidence; no cluster is touched"
  TestApprovedIntentRemainsInShadow
  selftest_dispatch
  selftest_probes
  selftest_judges
  selftest_helpers
  selftest_scrub
  selftest_actions
  selftest_tables
  selftest_file
  selftest_admin_login
  # The shared repair judgements (hack/lib/area-rig.sh): each recorded defect red on exactly its own id. Called
  # directly, never inside $(...), where its fail would end only the subshell.
  area_repair_selftest
  local j total_p=0 total_f=0
  for j in "${JUDGES[@]}"; do
    total_p=$((total_p + ${SELFTEST_PASS[$j]:-0}))
    total_f=$((total_f + ${SELFTEST_FAIL[$j]:-0}))
    note "$j: ${SELFTEST_PASS[$j]:-0} recorded pass, ${SELFTEST_FAIL[$j]:-0} recorded fail"
  done
  pass "selftest: ${#JUDGES[@]} judges, $total_p recorded passes accepted, $total_f recorded fails refused; ${#CONTROL_JUDGES[@]} planted defects, each bound to a stage, an expectation set and a registered judge"
}

if [[ "${1:-}" == selftest ]]; then
  cmd_selftest
  exit 0
fi

# ===========================================================================
# Everything below needs a cluster. Nothing above this line does.
# ===========================================================================

cluster="${DC_INTENT_RIG_CLUSTER:-dc-intentrig}"
kube_context="kind-$cluster"
instance="${DC_INTENT_RIG_INSTANCE:-intentrig}"
namespace="dci-$instance"
host="${DC_INTENT_RIG_HOST:-$instance.devicechain.test}"
https_port="${DC_INTENT_RIG_HTTPS_PORT:-18643}"
min_free_gb="${DC_INTENT_RIG_MIN_FREE_GB:-60}"
area=automation
tenant_a="${DC_INTENT_RIG_TENANT:-intentrig}"
# S4b makes its own tenants B (purged) and C (the decoy of N7), unique to each walk: a purged tenant is
# gone for good, and a second walk (or `control` after `run`) must not meet the first one's leftovers.
tenant_b=""
tenant_c=""
# Read by hack/lib/area-rig.sh (make_tenant, mint_probe), which shellcheck does not follow.
# shellcheck disable=SC2034
member_role="intent-rig-role"
# shellcheck disable=SC2034
um_internal_port="${DC_INTENT_RIG_UM_INTERNAL_PORT:-8082}"
curl_image="${DC_INTENT_RIG_CURL_IMAGE:-$AREA_RIG_CURL_IMAGE}"
# v1.12: every stage is built, so REQUIRE_ALL is the default and a skipped stage fails the verdict. Setting
# it to 0 does not bring the v1.11 skips back: AWAITING_STAGES is empty, and j_verdict refuses a skip of any
# stage it does not name.
require_all="${DC_INTENT_RIG_REQUIRE_ALL:-1}"
# DC_INTENT_RIG_STAGES (space-separated, e.g. "S6 S7") runs only those stages in `run` and `control`, while
# a stage is being developed. `verdict` still needs every stage's marks at this commit, so a partial walk can
# never pass it.
only_stages="${DC_INTENT_RIG_STAGES:-}"
# How disable-area's closing summary names a cleanup it performed: the real verbs of PR #3400's source (see
# ACTION_RE_DEFAULT). A line matching this, and not "Nothing to do", is one action; the first disable must
# report at least one (so the pattern is shown to read the command's own output) and the second must report none.
action_re="${DC_INTENT_RIG_ACTION_RE:-$ACTION_RE_DEFAULT}"
# Labels (comma-separated) on the area's migration hook Job, as the chart renders them and as disable-area
# selects them (areaHookSelector in PR #3400): instance, component=area-migrate, area. The planted failed hook
# Job also carries the Job's real name `<instance>-<area>-migrate`.
hook_job_labels="${DC_INTENT_RIG_HOOK_JOB_LABELS:-devicechain.io/component=area-migrate,devicechain.io/instance=$instance,devicechain.io/area=$area}"
exe=""
case "$(uname -s)" in MINGW* | MSYS* | CYGWIN*) exe=".exe" ;; esac
dcctl="${DC_RIG_STAMPED_CLI:-$repo_root/backend/cli/build/dcctl$exe}"

[[ "$cluster" != devicechain ]] || { echo "refusing: DC_INTENT_RIG_CLUSTER=devicechain is the shared developer cluster" >&2; exit 2; }
[[ "$instance" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || fail "DC_INTENT_RIG_INSTANCE must be a DNS label, got '$instance'"

winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
umask 077
mkdir -p "$state_dir"
kubeconfig="$(winpath "$state_dir/kubeconfig")"
case "${1:-}" in
  shadow-seed|shadow-verify)
    [[ "${DC_INTENT_RIG_EXISTING_API:-}" == http://localhost:18081 && "$cluster" == devicechain-upgrade ]] ||
      fail "shadow roll requires the upgrade rig's disposable instance"
    kubeconfig="$(winpath "${DC_INTENT_RIG_KUBECONFIG:?}")"
    ;;
  *) unset DC_INTENT_RIG_EXISTING_API ;;
esac
export KUBECONFIG="$kubeconfig"

run_log="$state_dir/run-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(scrub | tee -a "$run_log") 2>&1

rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-intent-rig.XXXXXX")"
rig_cmd="${1:-?}"
cleanup() {
  local rc=$?
  # A control run that did not finish leaves NO control mark behind: a partial set must never read as a pass.
  if ((rc != 0 && control_started == 1)); then clear_walk_control_marks; fi
  rm -rf "${rig_tmp:?}"
  printf 'intent-rig: %s exited with status %d\n' "$rig_cmd" "$rc" >>"$run_log"
}
trap cleanup EXIT

need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }



# jq on Windows writes CRLF unless told not to.
if command jq -b -n 1 >/dev/null 2>&1; then jq() { command jq -b "$@"; }; fi

k() { kubectl --kubeconfig "$kubeconfig" --context "$kube_context" "$@"; }

# ---------------------------------------------------------------------------
# up / down
# ---------------------------------------------------------------------------

cluster_exists() { grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; }

disk_guard() {
  local free
  free="$(df -Pk "$HOME" | awk 'NR==2 {printf "%d", $4/1024/1024}')"
  [[ "$free" -ge "$min_free_gb" ]] ||
    fail "only ${free} GB free on the disk holding $HOME; this rig needs at least $min_free_gb (DC_INTENT_RIG_MIN_FREE_GB)"
  note "disk: ${free} GB free (floor $min_free_gb)"
}

build_dcctl() {
  say "building dcctl"
  [[ -n "${DC_RIG_STAMPED_CLI:-}" ]] || (cd "$repo_root/backend/cli" && make build >/dev/null)
  [[ -x "$dcctl" ]] || fail "dcctl was not built at $dcctl"
}

create_cluster() {
  if cluster_exists; then
    k get ns kube-system >/dev/null 2>&1 ||
      fail "kind cluster $cluster exists but is not in $kubeconfig; it was not made by this rig (pick DC_INTENT_RIG_CLUSTER)"
    note "kind cluster $cluster already exists; reusing it"
    return
  fi
  say "creating kind cluster $cluster (kubeconfig $kubeconfig, https on 127.0.0.1:$https_port)"
  cat >"$rig_tmp/kind.yaml" <<EOF
kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry.mirrors."localhost:5000"]
      endpoint = ["http://kind-registry:5000"]
nodes:
  - role: control-plane
    kubeadmConfigPatches:
      - |
        kind: InitConfiguration
        nodeRegistration:
          kubeletExtraArgs:
            node-labels: "ingress-ready=true"
    extraPortMappings:
      - containerPort: 443
        hostPort: $https_port
        listenAddress: "127.0.0.1"
        protocol: TCP
EOF
  kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config "$(winpath "$rig_tmp/kind.yaml")" --wait 120s
}

image_tag() { cat "$state_dir/image-tag"; }

cmd_up() {
  need kind; need kubectl; need docker; need jq; need ko; need go; need openssl; need curl
  disk_guard
  create_cluster
  if k get ns "$namespace" >/dev/null 2>&1; then
    note "instance $instance already exists on $cluster; reusing it"
  else
    [[ ! -e "${HOME:?}/.devicechain/instances/$instance" ]] ||
      fail "$HOME/.devicechain/instances/$instance exists but the instance is not on $cluster: it belongs to something else; pick DC_INTENT_RIG_INSTANCE"
    build_dcctl
    local tag
    local image_args=(--build)
    tag="ir-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)"
    if [[ -n "${DC_RIG_STAMPED_CLI:-}" ]]; then
      tag="${DC_RIG_STAMPED_TAG:?}"
      image_args=()
    fi
    printf '%s\n' "$tag" >"$state_dir/image-tag"
    say "installing the cluster prerequisites (operator image $tag built from this tree)"
    "$dcctl" install local --yes --cluster "$cluster" --no-monitoring "${image_args[@]}" --version "$tag" 2>&1 | redact
    say "bootstrapping $instance on the DEFAULT profile (automation is NOT in it: S1 enables it)"
    "$dcctl" bootstrap local "$instance" --yes --no-escrow --values "$(winpath "$repo_root/hack/lib/rig-small-node-values.yaml")" --cluster "$cluster" --host "$host" "${image_args[@]}" --version "$tag" 2>&1 | redact
  fi
  rm -rf "${marks:?}"
  setup_tenants
  say "UP COMPLETE: run 'hack/intent-rig.sh run'"
}

remove_cluster_state() {
  local uid="${1:-}" dir clusters="${HOME:?}/.devicechain/clusters"
  if [[ -n "$uid" ]]; then
    case "$uid" in . | .. | */* | *\\*) fail "refusing to remove state for cluster UID '$uid'" ;; esac
    rm -rf "${clusters:?}/$uid"
  fi
  [[ -d "$clusters" ]] || return 0
  for dir in "$clusters"/*/; do
    [[ -f "$dir/cluster.json" ]] || continue
    if [[ "$(jq -r '.kubeContext // empty' "$dir/cluster.json" 2>/dev/null || true)" == "$kube_context" ]]; then
      rm -rf "${dir:?}"
    fi
  done
}

cmd_down() {
  need kind; need kubectl; need jq
  local uid="" rec="${HOME:?}/.devicechain/instances/$instance/instance.json" recctx
  if cluster_exists; then
    uid="$(k get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null)" ||
      fail "kind cluster $cluster exists but $kubeconfig does not reach it: it is not this rig's; refusing to delete it"
    [[ -n "$uid" ]] || fail "cannot read the kube-system UID of $cluster through $kubeconfig; refusing to delete it"
    if [[ -f "$rec" ]]; then
      recctx="$(jq -r '.kubeContext // empty' "$rec")"
      [[ "$recctx" == "$kube_context" ]] ||
        fail "$rec names context '$recctx', not $kube_context: instance $instance is not this rig's; refusing to destroy it"
      [[ -x "$dcctl" ]] || build_dcctl
      say "destroying instance $instance"
      "$dcctl" destroy local "$instance" --yes 2>&1 | redact || warn "dcctl destroy exited non-zero; deleting the cluster anyway"
    fi
    say "deleting kind cluster $cluster"
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
  fi
  remove_cluster_state "$uid"
  rm -rf "${state_dir:?}/saved" "${marks:?}"
  rm -f "${state_dir:?}/kubeconfig" "${state_dir:?}/image-tag" "${state_dir:?}"/member-* "${state_dir:?}"/tenant-*.done "${state_dir:?}"/owner-*
}

# ---------------------------------------------------------------------------
# The platform's APIs
# ---------------------------------------------------------------------------

api="${DC_INTENT_RIG_EXISTING_API:-https://$host:$https_port}"
# um, auto and the two tokens are read by the lib's gql / adm / aq / enter.
# shellcheck disable=SC2034
um="$api/api/user-management"
# shellcheck disable=SC2034
auto="$api/api/automation"
ingress_ca=""
# shellcheck disable=SC2034
admin_token=""
# shellcheck disable=SC2034
tenant_token=""

curl_revoke=()
[[ "$(curl -V 2>/dev/null)" != *[Ss]channel* ]] || curl_revoke=(--ssl-no-revoke)
curl_api() {
  if [[ -n "${DC_INTENT_RIG_EXISTING_API:-}" ]]; then curl -sS "$@"; return; fi
  curl -sS "${curl_revoke[@]}" --resolve "$host:$https_port:127.0.0.1" --cacert "$(winpath "$ingress_ca")" "$@"
}

load_ingress_ca() {
  [[ -z "${DC_INTENT_RIG_EXISTING_API:-}" ]] || return 0
  local secret
  ingress_ca="$rig_tmp/ingress-ca.pem"
  secret="$(k -n "$namespace" get gateway -o json 2>/dev/null |
    jq -r --arg h "$host" '[.items[].spec.listeners[] | select(.hostname == $h and .tls) | .tls.certificateRefs[]?.name] | .[0] // empty')"
  [[ -n "$secret" ]] || secret="$(k -n "$namespace" get ingress -o json | jq -r '[.items[].spec.tls[]?.secretName] | unique | .[0] // empty')"
  [[ -n "$secret" ]] || fail "nothing in $namespace serves TLS for $host"
  k -n "$namespace" get secret "$secret" -o json | jq -r '.data["ca.crt"] // empty' | base64 -d >"$ingress_ca"
  [[ -s "$ingress_ca" ]] || fail "ingress TLS secret $secret has no ca.crt"
}

setup_tenants() {
  need openssl
  load_ingress_ca
  admin_login
  say "tenant $tenant_a (the rig's); S4b makes its own run-unique tenants B and C"
  if [[ -f "$state_dir/tenant-$tenant_a.done" ]]; then note "tenant $tenant_a already set up"; return; fi
  make_tenant "$tenant_a"
}

# ---------------------------------------------------------------------------
# Evidence: functions that read the cluster and print plain values for the judges.
# ---------------------------------------------------------------------------

# The login, the Secrets and the keys this file uses, declared here and set by area_rig_names (hack/lib/area-rig.sh),
# so a reader (and shellcheck, which does not follow the source) sees where they come from.
role="" mint_secret="" rdb_secret="" mint_key="" rdb_key="" all_secrets=()
area_rig_names

# helm_revision: the latest revision of the INSTANCE's release, dc-<instance>, wherever Helm keeps it (the
# operator stores it in `default`, not in the instance namespace). Reading the instance namespace instead
# found only the dc-nats and dc-tsdb releases, which sit at revision 1 for good, so "the revision did not
# move" held whatever happened: control N1 caught it on the first real run.
helm_release="dc-$instance"
helm_revision() {
  k get secret -A -l "owner=helm,name=$helm_release" -o json | jq -r '[.items[].metadata.labels.version | tonumber] | max // empty'
}

# pod_uids <name prefix> prints the sorted, comma-joined UIDs of live pods owned by a ReplicaSet of that name.
pod_uids() {
  k -n "$namespace" get pods -o json | jq -r --arg p "$1-" \
    '[.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.uid] | sort | join(",")'
}

# pod_words <name prefix> prints what the pods said: previous and current logs, termination messages.
pod_words() {
  local pod
  for pod in $(k -n "$namespace" get pods -o json | jq -r --arg p "$1-" '.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.name'); do
    k -n "$namespace" logs "$pod" --all-containers --previous --tail=60 2>/dev/null || true
    k -n "$namespace" logs "$pod" --all-containers --tail=60 2>/dev/null || true
    k -n "$namespace" get pod "$pod" -o json | jq -r '[.status.containerStatuses[]? | (.lastState.terminated.message // empty), (.state.waiting.message // empty)] | .[]'
  done
}

# pod_events <name prefix> prints the messages of the events of the LIVE pods of that prefix, by pod UID: an
# event about an earlier pod of the same name prefix is not evidence about the pods being judged.
pod_events() {
  local uids
  uids="$(k -n "$namespace" get pods -o json | jq -r --arg p "$1-" '[.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.uid] | join(",")')"
  [[ -n "$uids" ]] || return 0
  k -n "$namespace" get events -o json | jq -r --arg u "$uids" '($u | split(",")) as $ids | .items[] | select(.involvedObject.kind == "Pod" and (.involvedObject.uid as $x | $ids | index($x))) | .message'
}

# um_volumes prints the volume names of user-management's Deployment spec (the spec the chart applied).
um_volumes() {
  k -n "$namespace" get deploy user-management -o json | jq -r '.spec.template.spec.volumes[]?.name'
}

workloads_left() { # count of automation Deployments + migration Jobs
  local d j
  d="$(k -n "$namespace" get deploy "$area" --ignore-not-found -o name | wc -l)"
  j="$(k -n "$namespace" get jobs -o json | jq --arg a "$area" --arg ia "$instance-$area" '[.items[] | select(.metadata.name | (startswith($a) or startswith($ia)))] | length')"
  echo $((d + j))
}

hook_jobs_left() { # failed Jobs of the hook labels (a Failed condition, or a failed pod)
  k -n "$namespace" get jobs -l "$hook_job_labels" -o json | jq '[.items[] | select((.status.failed // 0) > 0 or any(.status.conditions[]?; .type == "Failed" and .status == "True"))] | length'
}
# The wait_for conditions: each RE-READS its evidence on every poll. (A $(...) passed as an argument is
# evaluated once, before the loop, and the loop then polls a frozen string.)
hook_job_failed() { [[ "$(hook_jobs_left)" -ge 1 ]]; }
workloads_gone() { [[ "$(workloads_left)" == 0 ]]; }
automation_drained() {
  local pods sessions
  pods="$(k -n "$namespace" get pods -o json | jq -er --arg a "$area" --arg ia "$instance-$area" '
    [.items[] | select(.metadata.name | (startswith($a + "-") or startswith($ia + "-")))] | length')" || return 1
  sessions="$(psql_in "$auto_db" "SELECT count(*) FROM pg_stat_activity
    WHERE datname = current_database() AND usename = '${instance}_automation'")" || return 1
  workloads_gone && [[ "$pods" == 0 && "$sessions" == 0 ]]
}
intent_rows_zero() { [[ "$(intent_rows "$1")" == 0 ]]; }

# --- the database -----------------------------------------------------------

schema_count() { psql_in "$(rdb_db)" "SELECT count(*) FROM pg_namespace WHERE nspname = '$area'"; }
intent_rows() { psql_in "$(rdb_db)" "SELECT count(*) FROM $area.intents WHERE tenant_id = '$1'"; }
# draft_rows <tenant> <token>: the stored rows of one intent. S3 counts the DRAFT by its token: S6 and S7
# leave their retired intents in tenant A, so a count of the tenant's rows is not the DRAFT's.
draft_rows() { psql_in "$(rdb_db)" "SELECT count(*) FROM $area.intents WHERE tenant_id = '$1' AND token = '$2' AND lifecycle = 'DRAFT'"; }
probe_table="rig_owned_probe"
probe_exists() { psql_in "$(rdb_db)" "SELECT count(*) FROM pg_tables WHERE schemaname = '$area' AND tablename = '$probe_table'"; }

# --- the mint endpoint -------------------------------------------------------

um_ops_port=""
um_mint_counter() { # <area label> <result> prints the counter summed over live user-management pods
  [[ -n "$um_ops_port" ]] ||
    um_ops_port="$(k -n "$namespace" get deploy user-management -o json | jq -r '[.spec.template.spec.containers[0].ports[] | select(.name == "ops")][0].containerPort // empty')"
  [[ -n "$um_ops_port" ]] || fail "user-management exposes no ops port to read metrics from"
  local pod body total=0 v
  for pod in $(k -n "$namespace" get pods -o json | jq -r '.items[] | select(.metadata.deletionTimestamp == null and (.metadata.name | startswith("user-management-")) and .status.phase == "Running") | .metadata.name'); do
    body="$(k get --raw "/api/v1/namespaces/$namespace/pods/$pod:$um_ops_port/proxy/metrics")" || fail "could not read the metrics of $pod"
    v="$(awk -v a="area=\"$1\"" -v r="result=\"$2\"" '/^#/ { next } index($1, "area_mint_requests_total{") && index($1, a) && index($1, r) { s += $NF } END { printf "%d", s }' <<<"$body")"
    total=$((total + v))
  done
  echo "$total"
}

# --- waits and commands -------------------------------------------------------

# pods_settled_unready: every automation pod has crashed at least once or never started (the restart has had
# its effect), so the not-Ready judgement reads a state, not a clock.
pods_crashed() {
  k -n "$namespace" get pods -o json | jq -e --arg p "$area-" '
    [.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p))))] as $pods |
    ($pods | length) >= 1 and all($pods[]; any(.status.containerStatuses[]?; (.restartCount // 0) >= 1 or (.state.waiting.reason // "") == "CrashLoopBackOff" or (.state.waiting.reason // "") == "Error"))'
}

# run_dcctl <out var prefix> <args...>: runs dcctl, keeps its (redacted) output and exit status.
DC_OUT="" DC_RC=0
run_dcctl() {
  local out
  set +e
  out="$("$dcctl" "$@" 2>&1 | redact)"
  DC_RC=${PIPESTATUS[0]}
  set -e
  DC_OUT="$out"
}
enable_area() { run_dcctl enable-area local "$instance" "$area" --kube-context "$kube_context"; }
# DISABLE (IL-11a contract): `dcctl disable-area <provider> <instance> <area>`.
disable_area() { run_dcctl disable-area local "$instance" "$area" --kube-context "$kube_context"; }
upgrade_instance() { run_dcctl upgrade local "$instance" --yes --kube-context "$kube_context" --version "$(image_tag)"; }

cleanup_actions() { count_actions "$DC_OUT" "$action_re"; }

save_credentials() {
  mkdir -p "$state_dir/saved"
  k -n "$namespace" get secret "$mint_secret" -o json | jq -r --arg key "$mint_key" '.data[$key] // empty' | base64 -d >"$state_dir/saved/mint"
  k -n "$namespace" get secret "$rdb_secret" -o json | jq -r --arg key "$rdb_key" '.data[$key] // empty' | base64 -d >"$state_dir/saved/rdb"
  k -n "$namespace" get secret "$mint_secret" -o json >"$state_dir/saved/mint-secret.json"
  k -n "$namespace" get secret "$rdb_secret" -o json >"$state_dir/saved/rdb-secret.json"
  [[ -s "$state_dir/saved/mint" && -s "$state_dir/saved/rdb" ]] || fail "could not read the mint and rdb credentials to save them"
  chmod 600 "$state_dir"/saved/* 2>/dev/null || true
}
saved_digest() { sha256sum "$state_dir/saved/$1" | cut -c1-16; }

# restore_saved_secret <mint|rdb>: put the saved Secret back (N6a, N6b), stripped of the fields the API assigns.
restore_saved_secret() {
  jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.managedFields)' "$state_dir/saved/$1-secret.json" |
    k -n "$namespace" apply -f - >/dev/null
}

# ---------------------------------------------------------------------------
# Stages. Each takes `clean` or `control`. Clean: every judge GREEN. Control: the defect is planted and
# the named judge must go RED (the same function that was green in the clean walk).
# ---------------------------------------------------------------------------

stage_begin() { say "STAGE $1: $2 ($mode)"; }
stage_end() { if [[ "$mode" == clean ]]; then mark "stage-$1"; fi; }

ensure_enabled() {
  enable_area
  ((DC_RC == 0)) || fail "enable-area exited $DC_RC; the end of its output: $(tail -c 1500 <<<"$DC_OUT")"
  wait_for 300 "automation Ready" automation_ready
}

judge_enabled_state() { # the S1 / S4 / S5b "area is up" judgements, each its own judge
  local s ev
  for s in "${all_secrets[@]}"; do
    ev="$(secret_ev "$s")"
    green "Secret $s" j_secret_ok "$s" "$ev" "$area" "$instance"
  done
  green "database role" j_role_login "$role" "$(role_login)"
  green "the login works with the area's own credential" j_login_works "$role" "$(role_login_as)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  green "automation pods" j_pods_ready "$area" "$total" "$ready"
}

s1_enable() {
  stage_begin S1 "enable"
  [[ "$mode" == clean ]] || { note "S1 is a precondition stage; it has no control"; return; }
  if [[ -n "$(k -n "$namespace" get deploy "$area" --ignore-not-found -o name)" ]]; then
    note "the area is still enabled from an earlier walk; disabling it so this walk starts from absence"
    disable_area
    ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    wait_for 300 "the automation workloads to go" workloads_gone
  fi
  green "area absent before the first enable" j_count_eq "automation Deployments" "$(k -n "$namespace" get deploy "$area" --ignore-not-found -o name | wc -l | tr -d ' ')" 0
  enable_area
  green "enable-area" j_rc "enable-area" "$DC_RC" 0
  wait_for 300 "automation Ready" automation_ready
  judge_enabled_state
  create_draft "$tenant_a" "intent-rig-draft"
  draft_before="$(draft_digest "$tenant_a" intent-rig-draft)"
  [[ -n "$draft_before" ]] || fail "the DRAFT intent did not read back"
  printf '%s\n' "$draft_before" >"$state_dir/saved/draft-digest" 2>/dev/null || { mkdir -p "$state_dir/saved"; printf '%s\n' "$draft_before" >"$state_dir/saved/draft-digest"; }
  note "DRAFT intent read back (digest $draft_before)"
  save_credentials
  stage_end S1
}

snapshot_stable() { # helm revision, UIDs, the four resourceVersions, the rdb generation, joined for display
  S_REV="$(helm_revision)"
  local a_uids um_uids
  a_uids="$(pod_uids "$area")"; um_uids="$(pod_uids user-management)"
  # Both lists or nothing: "|" over two empty lists is a non-empty string that compares equal to itself.
  if [[ -n "$a_uids" && -n "$um_uids" ]]; then S_UIDS="$a_uids|$um_uids"; else S_UIDS=""; fi
  S_RV=()
  local s
  for s in "${all_secrets[@]}"; do S_RV+=("$(ev_field "$(secret_ev "$s")" 7)"); done
  S_GEN="$(ev_field "$(secret_ev "$rdb_secret")" 8)"
}

s2_second_enable() {
  stage_begin S2 "second enable is a no-op"
  local rev uids rvs=() gen s i inst_ns inst_name
  if [[ "$mode" == control ]]; then
    # N1: clear the Instance's Ready phase annotation so the second enable has to re-apply.
    read -r inst_ns inst_name <<<"$(k get instances.core.devicechain.io -A -o json | jq -r --arg n "$instance" '[.items[] | select(.metadata.name == $n)][0] // empty | "\(.metadata.namespace // "-") \(.metadata.name)"')"
    [[ -n "${inst_name:-}" ]] || fail "no Instance named $instance to plant N1 on"
    snapshot_stable; rev="$S_REV"
    if [[ "$inst_ns" == "-" ]]; then k annotate instances.core.devicechain.io "$inst_name" core.devicechain.io/phase- >/dev/null
    else k -n "$inst_ns" annotate instances.core.devicechain.io "$inst_name" core.devicechain.io/phase- >/dev/null; fi
    enable_area
    wait_for 300 "automation Ready" automation_ready
    green "baseline: the revision read before the re-applying enable is a real reading" j_same "helm revision" "$rev" "$rev"
    need_num "helm revision after the second enable" "$(helm_revision)"
    expect_red N1 rev "the Helm revision after a second enable that had to re-apply" j_same "helm revision" "$rev" "$(helm_revision)"
    return
  fi
  snapshot_stable
  rev="$S_REV"; uids="$S_UIDS"; rvs=("${S_RV[@]}"); gen="$S_GEN"
  enable_area
  green "second enable-area" j_rc "enable-area" "$DC_RC" 0
  green "second enable says so" j_text_has "enable-area output" "$DC_OUT" "Nothing to do"
  snapshot_stable
  green "Helm revision" j_same "helm revision" "$rev" "$S_REV"
  green "automation and user-management pod UIDs" j_same "pod UIDs" "$uids" "$S_UIDS"
  i=0
  for s in "${all_secrets[@]}"; do
    green "resourceVersion of $s" j_same "resourceVersion of $s" "${rvs[$i]}" "${S_RV[$i]}"
    i=$((i + 1))
  done
  green "rdb Secret generation annotation" j_same "rdb generation" "$gen" "$S_GEN"
  stage_end S2
}

create_failed_hook_job() {
  # A Job that fails at once (activeDeadlineSeconds) from the image automation already runs, carrying the
  # labels and the NAME of the real migration hook Job (<instance>-<area>-migrate). A completed real one of
  # that name is replaced: it is a disposable record, and disable must remove it anyway.
  local img name="$instance-$area-migrate" labels
  ((${#name} <= 63)) || fail "the hook Job name $name is longer than 63 bytes (the chart shortens it); pick a shorter DC_INTENT_RIG_INSTANCE"
  # After a disable there is no Deployment: kubectl fails, and under pipefail that must not end the rig
  # silently before the saved image below is used.
  img="$(k -n "$namespace" get deploy "$area" --ignore-not-found -o json 2>/dev/null | jq -r '.spec.template.spec.containers[0].image // empty' || true)"
  [[ -n "$img" ]] || img="$(cat "$state_dir/saved/area-image" 2>/dev/null || true)"
  [[ -n "$img" ]] || fail "no automation image known to build a failed hook Job from"
  mkdir -p "$state_dir/saved"; printf '%s\n' "$img" >"$state_dir/saved/area-image"
  labels="$(jq -cn --arg l "$hook_job_labels" '$l | split(",") | map(split("=") | {(.[0]): .[1]}) | add')"
  k -n "$namespace" delete job "$name" --ignore-not-found >/dev/null
  jq -n --arg img "$img" --arg name "$name" --argjson labels "$labels" '{apiVersion:"batch/v1",kind:"Job",metadata:{name:$name,labels:$labels},spec:{backoffLimit:0,activeDeadlineSeconds:1,template:{metadata:{labels:$labels},spec:{restartPolicy:"Never",containers:[{name:"c",image:$img,command:["sleep","30"]}]}}}}' |
    k -n "$namespace" apply -f - >/dev/null
  wait_for 60 "the planted hook Job to fail" hook_job_failed
}
delete_failed_hook_job() { k -n "$namespace" delete job "$instance-$area-migrate" --ignore-not-found >/dev/null; }

s3_disable() {
  stage_begin S3 "disable"
  local role_t probe
  if [[ "$mode" == control ]]; then
    # N14 (survive): a table owned by the login makes disable REFUSE (the baseline, green), then the table is
    # dropped by hand: "the owned table survives" must go red.
    psql_in "$(rdb_db)" "CREATE TABLE IF NOT EXISTS $area.$probe_table (x int); ALTER TABLE $area.$probe_table OWNER TO \"$role\"" >/dev/null
    need_eq "the planted owned table exists" "$(probe_exists)" 1
    disable_area
    green "disable refuses while the login owns a table" j_rc_nonzero "disable with an owned table" "$DC_RC"
    green "the owned table survived the refusal" j_count_eq "owned table survives" "$(probe_exists)" 1
    psql_in "$(rdb_db)" "DROP TABLE $area.$probe_table" >/dev/null
    need_num "owned table count" "$(probe_exists)"
    expect_red N14 survive "the owned table after a disable that destroyed it" j_count_eq "owned table survives" "$(probe_exists)" 1
    # N14 (refuse): the table's ownership is moved off the login so the guard has nothing to refuse on:
    # disable proceeds, and "it must refuse" goes red. The area is then enabled again.
    psql_in "$(rdb_db)" "CREATE TABLE $area.$probe_table (x int); ALTER TABLE $area.$probe_table OWNER TO postgres" >/dev/null
    disable_area
    need_num "disable exit status" "$DC_RC"
    expect_red N14 refuse "disable of a login that owns nothing is not a refusal" j_rc_nonzero "disable with the ownership guard unmet" "$DC_RC"
    # The probe table goes BEFORE the re-enable: the migration Job revokes on every table in the schema
    # and is refused on one owned by postgres, so the hook fails and nothing rolls.
    psql_in "$(rdb_db)" "DROP TABLE IF EXISTS $area.$probe_table" >/dev/null
    ensure_enabled
    # N15: a failed hook Job is planted again after a real disable that cleaned the first one.
    create_failed_hook_job
    green "a failed hook Job exists to be cleaned" j_count_ge "failed hook Jobs" "$(hook_jobs_left)" 1
    save_credentials
    disable_area
    ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    wait_for 300 "the automation workloads to go" workloads_gone
    green "no failed hook Job after a real disable" j_count_eq "failed hook Jobs left" "$(hook_jobs_left)" 0
    create_failed_hook_job
    need_num "failed hook Jobs left" "$(hook_jobs_left)"
    expect_red N15 hook "a failed hook Job left behind after disable" j_count_eq "failed hook Jobs left" "$(hook_jobs_left)" 0
    delete_failed_hook_job
    # N2: the mint Secret is recreated after a real disable that removed it.
    green "the mint Secret is absent after the real disable" j_secret_absent "$mint_secret" "$(ev_field "$(secret_ev "$mint_secret")" 1)"
    jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.managedFields)' "$state_dir/saved/mint-secret.json" | k -n "$namespace" apply -f - >/dev/null
    expect_red N2 secret "the mint Secret recreated after disable" j_secret_absent "$mint_secret" "$(ev_field "$(secret_ev "$mint_secret")" 1)"
    k -n "$namespace" delete secret "$mint_secret" --ignore-not-found >/dev/null
    return
  fi
  # Clean walk. First the guard: a table owned by the login makes disable refuse, and it survives.
  psql_in "$(rdb_db)" "CREATE TABLE IF NOT EXISTS $area.$probe_table (x int); ALTER TABLE $area.$probe_table OWNER TO \"$role\"" >/dev/null
  green "the planted owned table exists" j_count_eq "owned table" "$(probe_exists)" 1
  disable_area
  green "disable refuses while the login owns a table" j_rc_nonzero "disable with an owned table" "$DC_RC"
  green "the owned table survived the refusal" j_count_eq "owned table survives" "$(probe_exists)" 1
  green "the login survived the refusal" j_role_login "$role" "$(role_login)"
  psql_in "$(rdb_db)" "DROP TABLE $area.$probe_table" >/dev/null
  # A failed hook Job left behind must be cleaned by disable.
  create_failed_hook_job
  green "a failed hook Job exists to be cleaned" j_count_ge "failed hook Jobs" "$(hook_jobs_left)" 1
  save_credentials
  disable_area
  green "disable-area" j_rc "disable-area" "$DC_RC" 0
  green "the first disable reports its cleanup actions (the action pattern reads the command's own output)" j_count_ge "cleanup actions of the first disable" "$(cleanup_actions)" 1
  wait_for 300 "the automation workloads to go" workloads_gone
  green "no automation Deployment or Job" j_count_eq "automation workloads left" "$(workloads_left)" 0
  green "no failed hook Job" j_count_eq "failed hook Jobs left" "$(hook_jobs_left)" 0
  green "user-management mounts no mint-automation volume" j_no_volume "user-management spec" "$(um_volumes)" "mint-$area"
  for probe in "${all_secrets[@]}"; do
    green "Secret absent" j_secret_absent "$probe" "$(ev_field "$(secret_ev "$probe")" 1)"
  done
  role_t="$(role_count)"
  green "database role absent" j_count_eq "roles named $role" "$role_t" 0
  green "automation schema kept" j_count_eq "schemas named $area" "$(schema_count)" 1
  green "the DRAFT row kept" j_count_eq "DRAFT rows of intent-rig-draft in $tenant_a" "$(draft_rows "$tenant_a" intent-rig-draft)" 1
  stage_end S3
}

s3b_mint_after_disable() {
  stage_begin S3b "a mint after disable is refused and counted"
  local before after st
  if [[ "$mode" == control ]]; then
    # N3: the same probe BEFORE disable is issued, so "401" goes red. The baseline first: the probe is
    # ANSWERED and the credential is issued (200); only then is the same reading judged as a refusal.
    ensure_enabled
    save_credentials
    st="$(mint_status "$state_dir/saved/mint")"
    green "the probe is answered and the credential is issued before disable" j_http "mint before disable" "$st" 200
    expect_red N3 issued "the same probe judged as a refusal" j_http "mint before disable" "$st" 401
    # N4: the credential on the SHARED endpoint is refused and counts nothing: the judge reads the counter.
    before="$(um_mint_counter other bad_credential)"
    st="$(mint_status "$state_dir/saved/mint" /auth/service-token)"
    after="$(um_mint_counter other bad_credential)"
    need_http "the shared endpoint's answer" "$st"
    need_num "counter before" "$before"
    need_num "counter after" "$after"
    expect_red N4 counter "the shared endpoint refuses without moving the counter" j_counter_delta "bad_credential{area=other}" "$before" "$after" 1
    disable_area
    ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    return
  fi
  before="$(um_mint_counter other bad_credential)"
  st="$(mint_status "$state_dir/saved/mint")"
  after="$(um_mint_counter other bad_credential)"
  green "mint after disable" j_http "mint after disable" "$st" 401
  green "bad_credential counted under area=other" j_counter_delta "bad_credential{area=other}" "$before" "$after" 1
  stage_end S3b
}

s3c_disable_twice() {
  stage_begin S3c "a second disable is a no-op"
  local rev actions s
  if [[ "$mode" == control ]]; then
    # N5: the baseline first (a disable that has nothing to do reports ZERO actions), then the role is
    # recreated by hand, so the next run must drop it and the zero-actions judge goes red.
    #
    # 🔴 THE ROLE IS RECREATED AS DCCTL'S PROVISIONER, the role that holds ADMIN on the instance's login. A
    # login the provisioner did not create (one made as postgres) is not dcctl's, and disable-area REFUSES
    # to touch it, with zero actions and a non-zero exit: planted that way, this control stayed green on
    # its first real run. The refusal is right; the plant was wrong.
    disable_area
    ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    green "a disable with nothing to do reports zero cleanup actions" j_count_eq "cleanup actions" "$(cleanup_actions)" 0
    local prov
    prov="$(psql_in postgres "SELECT m.rolname FROM pg_auth_members a JOIN pg_roles r ON r.oid = a.roleid JOIN pg_roles m ON m.oid = a.member WHERE r.rolname = '$instance' AND a.admin_option LIMIT 1")"
    [[ -n "$prov" ]] || fail "control N5: no role holds ADMIN on the login $instance; cannot find dcctl's provisioner"
    psql_in postgres "SET ROLE \"$prov\"; CREATE ROLE \"$role\" LOGIN" >/dev/null
    disable_area
    green "the disable that has a provisioner-made login to drop proceeds" j_rc "disable-area" "$DC_RC" 0
    need_num "cleanup actions of the disable that had a role to drop" "$(cleanup_actions)"
    expect_red N5 actions "a second disable that had to drop a role" j_count_eq "cleanup actions of the second disable" "$(cleanup_actions)" 0
    return
  fi
  rev="$(helm_revision)"
  disable_area
  green "second disable-area" j_rc "disable-area" "$DC_RC" 0
  green "second disable says so" j_text_has "disable-area output" "$DC_OUT" "Nothing to do"
  actions="$(cleanup_actions)"
  green "zero cleanup actions" j_count_eq "cleanup actions of the second disable" "$actions" 0
  green "Helm revision" j_same "helm revision" "$rev" "$(helm_revision)"
  for s in "${all_secrets[@]}"; do green "Secret still absent" j_secret_absent "$s" "$(ev_field "$(secret_ev "$s")" 1)"; done
  green "role still absent" j_count_eq "roles named $role" "$(role_count)" 0
  green "schema intact" j_count_eq "schemas named $area" "$(schema_count)" 1
  stage_end S3c
}

s4_reenable() {
  stage_begin S4 "re-enable over kept data"
  if [[ "$mode" == control ]]; then
    # N6a / N6b: the saved Secret is put back before the re-enable, so the credential is NOT new.
    local which
    for which in mint rdb; do
      restore_saved_secret "$which"
      enable_area
      ((DC_RC == 0)) || fail "enable-area exited $DC_RC: ${DC_OUT:0:400}"
      wait_for 300 "automation Ready" automation_ready
      local key="$mint_key" name="$mint_secret" id=N6a
      if [[ "$which" == rdb ]]; then key="$rdb_key"; name="$rdb_secret"; id=N6b; fi
      need_eq "the $which credential Secret is back" "$(ev_field "$(secret_ev "$name")" 1)" 1
      [[ -n "$(secret_digest "$name" "$key")" ]] || fail "control $id: the $which Secret carries no $key to digest"
      expect_red "$id" digest "the $which credential restored from the saved Secret" j_differs "$which credential" "$(saved_digest "$which")" "$(secret_digest "$name" "$key")"
      disable_area
      ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    done
    return
  fi
  enable_area
  green "enable-area after disable" j_rc "enable-area" "$DC_RC" 0
  wait_for 300 "automation Ready" automation_ready
  judge_enabled_state
  green "the DRAFT row reads back unchanged" j_same "draft digest" "$(cat "$state_dir/saved/draft-digest")" "$(draft_digest "$tenant_a" intent-rig-draft)"
  green "a NEW mint credential" j_differs "mint credential" "$(saved_digest mint)" "$(secret_digest "$mint_secret" "$mint_key")"
  green "a NEW rdb credential" j_differs "rdb credential" "$(saved_digest rdb)" "$(secret_digest "$rdb_secret" "$rdb_key")"
  save_credentials
  stage_end S4
}

purge_tenant() { # <tenant> removes its membership and deletes it, then waits for its intent rows to go
  local t="$1" email
  email="$(sed -n 1p "$state_dir/member-$t")"
  admin_login
  adm 'mutation($e:String!,$t:String!){removeMembership(email:$e,tenant:$t){email}}' "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t}')" >/dev/null ||
    fail "could not remove the membership of $t"
  adm 'mutation($t:String!){deleteTenant(token:$t)}' "$(jq -n --arg t "$t" '{t:$t}')" >/dev/null || fail "could not delete tenant $t"
  wait_for 300 "tenant $t's intents to be purged" intent_rows_zero "$t"
}

s4b_purge_while_disabled() {
  stage_begin S4b "a tenant purge reaches a disabled area's schema"
  # Tenant B and the decoy C each get an intent while the area is up; tenant A keeps its DRAFT.
  local a_rows rid
  rid="${mode:0:1}$(date -u +%d%H%M%S)"
  tenant_b="${tenant_a}-b$rid"
  tenant_c="${tenant_a}-c$rid"
  make_tenant "$tenant_b"
  make_tenant "$tenant_c"
  create_draft "$tenant_b" "intent-rig-b"
  create_draft "$tenant_c" "intent-rig-c"
  disable_area
  ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
  a_rows="$(intent_rows "$tenant_a")"
  green "tenant B has intents before any purge" j_count_ge "intent rows of $tenant_b" "$(intent_rows "$tenant_b")" 1
  if [[ "$mode" == control ]]; then
    # N7: a third tenant is purged instead of B, so B's rows remain.
    purge_tenant "$tenant_c"
    need_num "intent rows of $tenant_b" "$(intent_rows "$tenant_b")"
    expect_red N7 rows "tenant B's rows after the wrong tenant was purged" j_count_eq "intent rows of $tenant_b" "$(intent_rows "$tenant_b")" 0
    ensure_enabled
    return
  fi
  purge_tenant "$tenant_b"
  green "tenant B's intents are gone" j_count_eq "intent rows of $tenant_b" "$(intent_rows "$tenant_b")" 0
  green "tenant A's intents are intact" j_count_eq "intent rows of $tenant_a" "$(intent_rows "$tenant_a")" "$a_rows"
  ensure_enabled
  green "tenant A's DRAFT reads back after the re-enable" j_same "draft digest" "$(cat "$state_dir/saved/draft-digest")" "$(draft_digest "$tenant_a" intent-rig-draft)"
  stage_end S4b
}

s5a_role_lost() {
  stage_begin S5a "restore: the login lost, the Secrets kept"
  local total ready words
  end_role_sessions_and_drop
  restart_area
  wait_for 240 "every automation pod to have failed its start" pods_crashed
  read -r total ready _ <<<"$(pods_ev "$area")"
  words="$(pod_words "$area")"
  if [[ "$mode" == control ]]; then
    # N9: `dcctl upgrade` first. It recreates the login from the kept Secret, the pods become Ready,
    # and "not Ready" must go red: R1 is a state, not a timer.
    upgrade_instance
    ((DC_RC == 0)) || fail "dcctl upgrade exited $DC_RC: ${DC_OUT:0:400}"
    wait_for 300 "automation Ready after upgrade" automation_ready
    read -r total ready _ <<<"$(pods_ev "$area")"
    need_num "automation pods after the upgrade" "$total"
    need_num "automation pods Ready after the upgrade" "$ready"
    expect_red N9 pods "the pods after dcctl upgrade" j_pods_unready "automation pods not Ready" "$total" "$ready" "$(pod_words "$area")" "$role"
    return
  fi
  green "no automation pod is Ready and the output names the login (R1)" j_pods_unready "automation pods" "$total" "$ready" "$words" "$role"
  upgrade_instance
  green "dcctl upgrade" j_rc "dcctl upgrade" "$DC_RC" 0
  wait_for 300 "automation Ready after upgrade" automation_ready
  green "the login is back" j_role_login "$role" "$(role_login)"
  green "the recreated login works with the kept credential" j_login_works "$role" "$(role_login_as)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  green "automation pods Ready again" j_pods_ready "$area" "$total" "$ready"
  stage_end S5a
}

# draft_answers: the area answers the DRAFT read at all (any digest). A pod that has just turned Ready can
# still be fetching its first service token, and its first answers are refusals.
draft_answers() { [[ -n "$(draft_digest "$tenant_a" intent-rig-draft)" ]]; }

judge_repaired() { # R2a-d, R2e, R2f, R3, R4a, R4b each their own judge (hack/lib/area-rig.sh)
  local id
  # Bounded, and only for an ANSWER: R4a still judges the digest read below, and a read that never answers
  # leaves it empty, which R4a refuses.
  local t=0
  until draft_answers || ((t >= 90)); do sleep 5; t=$((t + 5)); done
  area_repair_gather "$tenant_a" intent-rig-draft "$(cat "$state_dir/saved/draft-digest")"
  for id in "${AREA_REPAIR_IDS[@]}"; do
    green "$(area_repair_label "$id")" area_repair_judgement "$id"
  done
}

s5b_secrets_lost() {
  stage_begin S5b "restore: the Secrets lost"
  local total started events s i ev st
  for s in "${all_secrets[@]}"; do k -n "$namespace" delete secret "$s" --ignore-not-found >/dev/null; done
  end_role_sessions_and_drop
  restart_area
  wait_for 240 "the restarted pods to be stuck on the missing Secrets" pods_stuck_creating
  read -r total _ started <<<"$(pods_ev "$area")"
  events="$(pod_events "$area")"
  if [[ "$mode" == control ]]; then
    # N8: judge R2-R4 BEFORE the upgrade; each goes red on its own, against a REAL reading of the absence
    # (the Secret is read as absent, the role counted as zero, the pods counted as not Ready, the mint
    # actually probed), never against an empty probe.
    local keys=(r2a r2b r2c r2d) id
    area_repair_gather "$tenant_a" intent-rig-draft "$(cat "$state_dir/saved/draft-digest")" "$state_dir/saved/mint"
    for i in 0 1 2 3; do need_eq "Secret ${all_secrets[$i]} is absent" "$(ev_field "${AREA_EV[ev$i]}" 1)" 0; done
    need_eq "roles named $role" "$(role_count)" 0
    need_num "automation pods" "${AREA_EV[pods_total]}"
    need_num "automation pods Ready" "${AREA_EV[pods_ready]}"
    ((AREA_EV[pods_total] >= 1)) || fail "control N8: no automation pod exists to be not Ready"
    need_http "the mint answer before the upgrade" "${AREA_EV[mint_status]}"
    for id in ${CONTROL_EXPECT[N8]}; do
      expect_red N8 "$id" "$(area_repair_label "$id") before the upgrade" area_repair_judgement "$id"
    done
    upgrade_instance
    ((DC_RC == 0)) || fail "dcctl upgrade exited $DC_RC: ${DC_OUT:0:400}"
    wait_for 300 "automation Ready after upgrade" automation_ready
    # N8b: after the upgrade, delete exactly one Secret, rotating through the four: only that Secret's judge
    # goes red, and the stage is red with it (a compound judge must never absorb it).
    i=0
    for s in "${all_secrets[@]}"; do
      local other bad=0
      for other in "${all_secrets[@]}"; do
        ev="$(secret_ev "$other")"
        green "baseline: Secret $other is present and stamped" j_secret_ok "$other" "$ev" "$area" "$instance"
      done
      k -n "$namespace" delete secret "$s" --ignore-not-found >/dev/null
      for other in "${all_secrets[@]}"; do
        ev="$(secret_ev "$other")"
        if [[ "$other" == "$s" ]]; then
          need_eq "Secret $other is absent after its deletion" "$(ev_field "$ev" 1)" 0
          expect_red N8b "${keys[$i]}" "only $s is red after deleting exactly it" j_secret_ok "$other" "$ev" "$area" "$instance"
        else
          j_secret_ok "$other" "$ev" "$area" "$instance" >/dev/null || bad=1
        fi
      done
      ((bad == 0)) || fail "N8b: deleting $s turned another Secret's judge red; the judges are not independent"
      upgrade_instance
      ((DC_RC == 0)) || fail "dcctl upgrade exited $DC_RC: ${DC_OUT:0:400}"
      wait_for 300 "automation Ready after upgrade" automation_ready
      i=$((i + 1))
    done
    return
  fi
  green "no pod started (R5)" j_pods_unstarted "automation pods" "$total" "$started" "$events" "$mint_secret"
  upgrade_instance
  green "dcctl upgrade" j_rc "dcctl upgrade" "$DC_RC" 0
  wait_for 300 "automation Ready after upgrade" automation_ready
  judge_repaired
  stage_end S5b
}

# ---------------------------------------------------------------------------
# S6 and S7: a published intent is evaluated in SHADOW, and nothing is actuated.
#
# Both stages work as the tenant's OWNER member (make_owner): a person holding intent:read, intent:write,
# device:read, device:write, fleet:operate and command:write, so the intent's owner QUALIFIES for the bulk
# change it would create (an owner who does not is BLOCKED, and the would-be status could never move) and
# the same person can plant the fleet and, in the controls, the writes a person might make by hand.
#
# THE LEDGER. The rig plants a fleet of FLEET_N devices in a published dynamic group and writes down, in
# shell variables, what it planted: how many members hold the intended value and how many have drifted,
# and every change it makes to that while the intent is published. Every served count is judged against
# the ledger, never against another served count. The controls plant a write the ledger does NOT record
# (N16, N18), which is exactly what a server that miscounts looks like from outside.
# ---------------------------------------------------------------------------

owner_role="intent-rig-owner"
owner_authorities='["intent:read","intent:write","device:read","device:write","fleet:operate","command:write"]'
dm="$api/api/device-management"
cdm="$api/api/command-delivery"
dmq() { gql "$dm/graphql" "$tenant_token" "$@"; }
cdq() { gql "$cdm/graphql" "$tenant_token" "$@"; }

# The planted fleet: FLEET_N devices, FLEET_SYNC of them holding the intended value, the rest a drifted
# one. The facet key the group's selector reads and the configuration key the intent pins.
FLEET_N=12
FLEET_SYNC=5
FLEET_SHRINK=3
# The facet is per walk (set in plant_fleet): every walk leaves its devices behind, and a selector on a
# tenant-wide facet value would match every earlier walk's fleet too.
zone_key=""
pin_key="dim"
pin_value="40"
drift_value="10"
# The interval every rig intent asks for: the platform's floor. A "window" below is three of them and a
# tick (the reconciler wakes every 15 s), so a due intent is evaluated at least twice inside it.
interval_s=60
window_s=$((3 * interval_s + 20))

# make_owner <tenant>: the owner member described above, idempotent like make_tenant (hack/lib/area-rig.sh):
# the password is saved before the identity is made, and the member first holds tenant-admin only to author
# its own role.
make_owner() {
  local t="$1" authorities="${2:-$owner_authorities}" email="intent-rig-owner@$1.test" pw ident tok mf="$state_dir/owner-$1"
  [[ ! -f "$state_dir/owner-$t.done" ]] || return 0
  admin_login
  if [[ -s "$mf" ]]; then
    pw="$(sed -n 2p "$mf")"
  else
    pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
    printf '%s\n%s\n' "$email" "$pw" >"$mf"
    chmod 600 "$mf" 2>/dev/null || true
  fi
  adm_idem 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" || fail "could not create the owner of $t"
  adm_idem 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t}')" || fail "could not add the owner's membership of $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){setMembershipRoles(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t,r:["tenant-admin"]}')" >/dev/null || fail "could not give the owner of $t the authoring role"
  ident="$(login "$email" "$pw")"
  tok="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tok" && "$tok" != null ]] || fail "could not enter tenant $t as its owner"
  gql_idem "$um/graphql" "$tok" 'mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}' \
    "$(jq -n --arg t "$owner_role" --argjson a "$authorities" '{r:{token:$t,name:"Intent rig owner",authorities:$a}}')" ||
    fail "could not create the owner role in $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){setMembershipRoles(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" --arg r "$owner_role" '{e:$e,t:$t,r:[$r]}')" >/dev/null ||
    fail "could not narrow the owner of $t to the owner role"
  : >"$state_dir/owner-$t.done"
}

# enter_owner <tenant>: a fresh access token for the owner (tokens are short-lived: every block re-enters).
enter_owner() {
  local t="$1" email pw ident
  [[ -f "$state_dir/owner-$t" ]] || fail "no saved owner for tenant $t"
  email="$(sed -n 1p "$state_dir/owner-$t")"
  pw="$(sed -n 2p "$state_dir/owner-$t")"
  ident="$(login "$email" "$pw")"
  tenant_token="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tenant_token" && "$tenant_token" != null ]] || fail "could not enter tenant $t as its owner"
}

# --- the databases the evidence is read from (resolved once per stage, outside any $(...)) -------------

dm_db="" cd_db="" auto_db=""
db_of() { # <schema>: the one database that holds it
  local d n hit=""
  find_pg
  for d in $(psql_in postgres "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'"); do
    n="$(psql_in "$d" "SELECT count(*) FROM pg_namespace WHERE nspname = '$1'")" || continue
    if [[ "$n" == 1 ]]; then
      [[ -z "$hit" ]] || fail "more than one database holds the $1 schema"
      hit="$d"
    fi
  done
  [[ -n "$hit" ]] || fail "no database holds the $1 schema"
  echo "$hit"
}
resolve_dbs() {
  [[ -n "$dm_db" ]] || dm_db="$(db_of device-management)"
  [[ -n "$cd_db" ]] || cd_db="$(db_of command-delivery)"
  [[ -n "$auto_db" ]] || auto_db="$(rdb_db)"
}
db_now() { psql_in "$auto_db" "SELECT to_char(now() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"')"; }

# --- the fleet ------------------------------------------------------------------------------------------

fleet_prefix="" fleet_group=""
dev_tok() { printf '%s-%02d' "$fleet_prefix" "$1"; }

set_attr() { # <device token> <key> <value type> <value>
  dmq 'mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){attrKey}}' \
    "$(jq -n --arg e "$1" --arg k "$2" --arg vt "$3" --arg v "$4" '{r:{entityType:"device",entity:$e,scope:"SHARED",attrKey:$k,valueType:$vt,value:$v}}')" >/dev/null ||
    fail "could not set $2 on $1"
}

# group_members: the members of version 1 of the walk's group, as device-management resolves it for a target
# (resolveDeviceGroupTargets, one page of up to 1000, the frozen selector over the current attributes).
# entity_group_memberships is NOT read: it is a read model kept only for groups registered for rule
# scoping, and empty for this one.
# Prints nothing when the group could not be resolved.
group_members() {
  enter_owner "$tenant_a" 2>/dev/null || return 0
  dmq 'query($g:String!){resolveDeviceGroupTargets(groupToken:$g,version:1,limit:1000){rejected deviceTokens}}' \
    "$(jq -n --arg g "$fleet_group" '{g:$g}')" 2>/dev/null |
    jq -r '.resolveDeviceGroupTargets | if .rejected then empty else (.deviceTokens | length) end' || true
}
group_members_are() { [[ "$(group_members)" == "$1" ]]; }

# plant_fleet <rid>: a profile declaring the pinned key, a type adopting it, FLEET_N devices in the group,
# FLEET_SYNC of them holding the intended value. With <unledgered>=1 (N16) one device the ledger counts as
# in sync is planted drifted instead.
plant_fleet() {
  local rid="$1" unledgered="${2:-0}" p t i v
  fleet_prefix="rig-$rid"
  fleet_group="rig-g-$rid"
  zone_key="rig-zone-$rid"
  p="rig-p-$rid"
  t="rig-t-$rid"
  enter_owner "$tenant_a"
  # The facet the selector reads; set again on every walk (it is a declaration, not a create).
  dmq 'mutation($r:FacetKeySetRequest){setFacetKey(request:$r){key}}' \
    "$(jq -n --arg k "$zone_key" '{r:{memberType:"device",key:$k,valueType:"STRING",values:["east","west"],label:"Intent rig zone"}}')" >/dev/null ||
    fail "could not declare the facet $zone_key"
  dmq 'mutation($r:DeviceProfileCreateRequest){createDeviceProfile(request:$r){token}}' \
    "$(jq -n --arg t "$p" '{r:{token:$t,name:"Intent rig profile"}}')" >/dev/null || fail "could not create profile $p"
  dmq 'mutation($t:String!,$k:[ConfigurationKeyInput!]!){setDeviceProfileConfigurationDeclaration(token:$t,keys:$k){token}}' \
    "$(jq -n --arg t "$p" --arg k "$pin_key" '{t:$t,k:[{key:$k,valueType:"LONG",description:"Pinned by the intent rig"}]}')" >/dev/null ||
    fail "could not declare $pin_key on $p"
  dmq 'mutation($t:String!){publishDeviceProfile(token:$t){version}}' "$(jq -n --arg t "$p" '{t:$t}')" >/dev/null || fail "could not publish $p"
  dmq 'mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}' \
    "$(jq -n --arg t "$t" --arg p "$p" '{r:{token:$t,name:"Intent rig type",profileToken:$p}}')" >/dev/null || fail "could not create type $t"
  for ((i = 1; i <= FLEET_N; i++)); do
    dmq 'mutation($r:DeviceCreateRequest!){createDevice(request:$r){token}}' \
      "$(jq -n --arg d "$(dev_tok "$i")" --arg t "$t" '{r:{token:$d,name:$d,deviceTypeToken:$t}}')" >/dev/null || fail "could not create $(dev_tok "$i")"
    set_attr "$(dev_tok "$i")" "$zone_key" STRING east
    v="$drift_value"
    ((i > FLEET_SYNC)) || v="$pin_value"
    if ((unledgered == 1 && i == FLEET_SYNC)); then v="$drift_value"; fi
    set_attr "$(dev_tok "$i")" "$pin_key" LONG "$v"
  done
  dmq 'mutation($r:EntityGroupCreateRequest){createEntityGroup(request:$r){token}}' \
    "$(jq -n --arg g "$fleet_group" --arg s "attr[\"$zone_key\"] == \"east\"" '{r:{token:$g,memberType:"device",membershipMode:"dynamic",selector:$s,name:"Intent rig group"}}')" >/dev/null ||
    fail "could not create group $fleet_group"
  dmq 'mutation($t:String!){publishEntityGroup(token:$t){version}}' "$(jq -n --arg t "$fleet_group" '{t:$t}')" >/dev/null ||
    fail "could not publish group $fleet_group"
  wait_for 120 "the group to hold the $FLEET_N planted devices" group_members_are "$FLEET_N"
  green "the group holds every planted device" j_count_eq "members of $fleet_group" "$(group_members)" "$FLEET_N"
  note "fleet $fleet_prefix: $FLEET_N devices, ledger: $FLEET_SYNC hold $pin_key=$pin_value, $((FLEET_N - FLEET_SYNC)) drifted"
}

# actuation_ev <ops base> <lines base> <commands base>: what a person or a component could have actuated in
# the tenant since the bases were read: bulk changes created, their lines, bulk changes ever initiated by
# an intent, and commands created. A string, so one judge compares it whole.
actuation_bases() {
  printf '%s %s %s' \
    "$(psql_in "$dm_db" "SELECT coalesce(max(id), 0) FROM \"device-management\".fleet_operations WHERE tenant_id = '$tenant_a'")" \
    "$(psql_in "$dm_db" "SELECT coalesce(max(id), 0) FROM \"device-management\".fleet_operation_lines WHERE tenant_id = '$tenant_a'")" \
    "$(psql_in "$cd_db" "SELECT coalesce(max(id), 0) FROM \"command-delivery\".commands WHERE tenant_id = '$tenant_a'")"
}
commands_since() { psql_in "$cd_db" "SELECT count(*) FROM \"command-delivery\".commands WHERE tenant_id = '$tenant_a' AND id > $1"; }

dm_mutations() {
  local port pods pod uid restarts body count total=0 identities=""
  port="$(k -n "$namespace" get deploy device-management -o json |
    jq -er '[.spec.template.spec.containers[].ports[] | select(.name == "ops")][0].containerPort')" || return 1
  pods="$(k -n "$namespace" get pods -o json | jq -er '
    [.items[] | select((.metadata.name | startswith("device-management-")) and .status.phase == "Running")]
    | sort_by(.metadata.name) | .[] | [.metadata.name, .metadata.uid, ([.status.containerStatuses[].restartCount] | add)] | @tsv')" || return 1
  while read -r pod uid restarts; do
    body="$(k get --raw "/api/v1/namespaces/$namespace/pods/$pod:$port/proxy/metrics")" || return 1
    count="$(awk '$1 == "devicechain_devicemanagement_graphql_mutation_requests_total" { print $2 }' <<<"$body")"
    is_num "$count" && is_num "$restarts" && [[ -n "$uid" ]] || return 1
    total=$((total + count))
    identities+="$uid/$restarts,"
  done <<<"$pods"
  printf '%s %s\n' "$total" "$identities"
}

config_revisions() {
  psql_in "$dm_db" "SELECT count(*) FROM \"device-management\".device_configuration_revisions WHERE tenant_id = '$tenant_a'"
}

rig_nats() {
  local pw
  pw="$(k -n "$namespace" get secret "dci-$instance-nats-broker-admin" -o jsonpath='{.data.password}' | base64 -d)" || return 1
  [[ -n "$pw" ]] || return 1
  k -n "$namespace" exec deploy/dc-nats-box -- env NATS_USER=dc-broker-admin-g1 NATS_PASSWORD="$pw" \
    nats --server nats://dc-nats:4222 --inbox-prefix _INBOX_broker-admin "$@"
}

# rig_nats_as <area> <nats args...>: the nats CLI as that area's own broker login. The broker administrator
# may shape streams and read them but may not PUBLISH to a device subject; the area that writes the desired
# channel (device-management) is the one login the broker lets plant a publication there.
rig_nats_as() {
  local area="$1" user pw
  shift
  user="$(k -n "$namespace" get secret "dci-$instance-nats-$area" -o jsonpath='{.data.user}' | base64 -d)" || return 1
  pw="$(k -n "$namespace" get secret "dci-$instance-nats-$area" -o jsonpath='{.data.password}' | base64 -d)" || return 1
  [[ -n "$user" && -n "$pw" ]] || return 1
  k -n "$namespace" exec deploy/dc-nats-box -- env NATS_USER="$user" NATS_PASSWORD="$pw"     nats --server nats://dc-nats:4222 --inbox-prefix "_INBOX_$area" "$@"
}

desired_publications() {
  rig_nats stream info "${instance}_device-desired" --json | jq -er '.state.last_seq | select(type == "number")'
}

channel_snapshot() {
  local mutations revisions messages
  mutations="$(dm_mutations)" || return 1
  revisions="$(config_revisions)" || return 1
  messages="$(desired_publications)" || return 1
  is_num "$revisions" && is_num "$messages" || return 1
  printf '%s %s %s\n' "$mutations" "$revisions" "$messages"
}

# dm_settled: device-management has exactly the pods it asks for and none is still going away.
dm_settled() {
  local want
  want="$(k -n "$namespace" get deploy device-management -o json | jq -er '.spec.replicas')" || return 1
  k -n "$namespace" get pods -o json | jq -e --argjson n "$want" '
    [.items[] | select((.metadata.name | startswith("device-management-")) and .status.phase != "Succeeded")]
    | length == $n and all(.[]; .metadata.deletionTimestamp == null and .status.phase == "Running")' >/dev/null
}

judge_channels() {
  local now delta
  now="$(channel_snapshot)" || fail "could not read actuation channels"
  delta="$(channel_delta "$1" "$now")" || fail "actuation readings changed sources or reset"
  green "only the ledger's writes, revisions and desired publications occurred" j_same "write attempts, revisions, publications" "$2 $3 $4" "$delta"
}

# --- the intent ---------------------------------------------------------------------------------------

intent_spec() { # <group>
  jq -cn --arg g "$1" --arg k "$pin_key" --arg v "$pin_value" --argjson i "$interval_s" --argjson ceiling "${2:-100}" \
    '{target:{groupToken:$g,groupVersion:1},point:{configKey:$k},value:{valueType:"LONG",value:$v},class:"SCHEDULE",ceiling:{maxDevices:$ceiling},reconcile:{minIntervalSeconds:$i,maxLinesPerReconcile:50,maxActuationsPerDevicePerDay:4,manualDwellSeconds:3600}}'
}

# publish_intent <token> <group>: create and publish as the owner; prints nothing, fails loudly.
publish_intent() {
  local digest life
  enter_owner "$tenant_a"
  digest="$(aq 'mutation($r:IntentCreateRequest!){createIntent(request:$r){draftDigest}}' \
    "$(jq -n --arg t "$1" --arg s "$(intent_spec "$2" "${3:-100}")" '{r:{token:$t,name:"Intent rig shadow",spec:$s}}')" | jq -r '.createIntent.draftDigest // empty')" ||
    fail "createIntent $1"
  [[ -n "$digest" ]] || fail "createIntent $1 returned no draft digest"
  life="$(aq 'mutation($t:String!,$d:String!){publishIntent(token:$t,draftDigest:$d){lifecycle}}' \
    "$(jq -n --arg t "$1" --arg d "$digest" '{t:$t,d:$d}')" | jq -r '.publishIntent.lifecycle // empty')" || fail "publishIntent $1"
  green "publishIntent puts $1 in SHADOW" j_text_has "lifecycle of $1" "$life" SHADOW
}

lifecycle_op() { # <mutation> <token>
  enter_owner "$tenant_a"
  aq "mutation(\$t:String!){$1(token:\$t){lifecycle}}" "$(jq -n --arg t "$2" '{t:$t}')" | jq -r ".$1.lifecycle // empty"
}

intent_id() { psql_in "$auto_db" "SELECT id FROM automation.intents WHERE tenant_id = '$tenant_a' AND token = '$1' AND deleted_at IS NULL"; }
# claim_gen <intent id>: moves on every evaluation the reconciler claims, whether or not it records a plan.
claim_gen() { psql_in "$auto_db" "SELECT coalesce((SELECT claim_gen FROM automation.intent_runtime WHERE intent_id = $1), 0)"; }
claim_gen_above() { (($(claim_gen "$1") > $2)); }
unchanged_count() {
  psql_in "$auto_db" "SELECT unchanged_evaluations FROM automation.intent_runtime WHERE tenant_id = '$tenant_a' AND intent_id = $1"
}
unchanged_above() {
  local n
  n="$(unchanged_count "$1")" && is_num "$n" && ((n > $2))
}
runtime_snapshot() {
  psql_in "$auto_db" "SELECT row_to_json(r)::text FROM automation.intent_runtime r WHERE tenant_id = '$tenant_a' AND intent_id = $1" |
    jq -ce 'select(type == "object" and (.claim_gen | type == "number") and (.unchanged_evaluations | type == "number"))'
}
plan_rows() { psql_in "$auto_db" "SELECT count(*) FROM automation.intent_plans WHERE intent_id = $1"; }
plan_rows_are() { [[ "$(plan_rows "$1")" == "$2" ]]; }
status_journal() { psql_in "$auto_db" "SELECT coalesce(string_agg(code, ',' ORDER BY at, id), '') FROM automation.intent_evaluation_events WHERE intent_id = $1 AND kind = 'STATUS'"; }

# served_status <token> prints the served status as one line, "none" when it is null, nothing when the
# area did not answer.
served_status() {
  enter_owner "$tenant_a" 2>/dev/null || return 0
  aq 'query($t:String!){intent(token:$t){status{shadow state code ownerQualifies bulkChangeReady plan{shadow memberCount inSyncCount driftedCount plannedLines}}}}' \
    "$(jq -n --arg t "$1" '{t:$t}')" 2>/dev/null |
    jq -er '.intent | select(type == "object" and has("status")) | .status | if . == null then "none" else "state=\(.state) member=\(.plan.memberCount) insync=\(.plan.inSyncCount) drift=\(.plan.driftedCount) lines=\(.plan.plannedLines) shadow=\(.shadow and .plan.shadow) ownerQualifies=\(.ownerQualifies) bulkChangeReady=\(.bulkChangeReady)" end' || true
}
# status_plan_present <token>: 1 when the served status rests on a plan, 0 when it is null or has none.
status_plan_present() {
  local s
  s="$(served_status "$1")"
  [[ -n "$s" ]] || return 0
  if [[ "$s" == none || "$s" == *"member=null"* ]]; then echo 0; else echo 1; fi
}
status_has_plan() { [[ "$(status_plan_present "$1")" == 1 ]]; }

# served_plans <token>: "total=<n> newest=<the newest plan's counts>".
served_plans() {
  enter_owner "$tenant_a" 2>/dev/null || return 0
  aq 'query($t:String!){intentPlans(token:$t,criteria:{pageNumber:1,pageSize:50}){pagination{totalRecords} results{shadow memberCount inSyncCount driftedCount plannedLines joinedCount leftCount}}}' \
    "$(jq -n --arg t "$1" '{t:$t}')" 2>/dev/null |
    jq -er '.intentPlans | select((.pagination.totalRecords | type == "number") and (.results | type == "array" and length > 0)) |
      select(.results[0] | all(.memberCount, .inSyncCount, .driftedCount, .plannedLines; type == "number") and (.shadow | type == "boolean")) |
      "total=\(.pagination.totalRecords) newest=member=\(.results[0].memberCount) insync=\(.results[0].inSyncCount) drift=\(.results[0].driftedCount) lines=\(.results[0].plannedLines) joined=\(.results[0].joinedCount) left=\(.results[0].leftCount) shadow=\(.results[0].shadow)"' || true
}
plans_total() { local p; p="$(served_plans "$1")"; p="${p#total=}"; echo "${p%% *}"; }

# served_report <token> <from>: the shadow report's counts, its status times by state (null is "none",
# sorted) and whether the times sum to the window it measured (within a second).
served_report() {
  enter_owner "$tenant_a" 2>/dev/null || return 0
  aq 'query($t:String!,$f:String!){intentShadowReport(token:$t,from:$f){from to plansRecorded wouldBeBulkChanges wouldBeLines refusals{code count} statusTimes{state seconds}}}' \
    "$(jq -n --arg t "$1" --arg f "$2" '{t:$t,f:$f}')" 2>/dev/null |
    jq -er 'def ts: sub("\\.[0-9]+"; "") | sub("\\+00:00$"; "Z") | fromdateiso8601;
      .intentShadowReport | select(all(.plansRecorded, .wouldBeBulkChanges, .wouldBeLines; type == "number")
        and (.refusals | type == "array" and all(.[]; (.code | type == "string") and (.count | type == "number")))
        and (.statusTimes | type == "array" and length > 0 and all(.[]; (.state | type == "string" or type == "null") and (.seconds | type == "number")))) as $r |
      (($r.to | ts) - ($r.from | ts)) as $w | ([$r.statusTimes[].seconds] | add // 0) as $s |
      "plans=\($r.plansRecorded) bulkChanges=\($r.wouldBeBulkChanges) lines=\($r.wouldBeLines) refusals=\(if ($r.refusals | length) == 0 then "none" else ([$r.refusals[] | "\(.code):\(.count)"] | join(",")) end) states=\([$r.statusTimes[] | select(.seconds > 0) | (.state // "none")] | unique | join(",")) timesSum=\(if (if $s > $w then $s - $w else $w - $s end) <= 1.5 then "window" else "\($s)s of \($w)s" end)"' || true
}

# activity <intent id> <claim_gen base> <since>: everything the reconciler could have done for an intent
# after an instant: evaluations claimed beyond the base, plans recorded and journal entries appended, plus
# 1 when its status is still served. 0 is "nothing touched it".
activity() {
  local cg plans events st token="$4"
  cg="$(claim_gen "$1")"
  plans="$(psql_in "$auto_db" "SELECT count(*) FROM automation.intent_plans WHERE intent_id = $1 AND evaluated_at > '$3'::timestamptz")"
  events="$(psql_in "$auto_db" "SELECT count(*) FROM automation.intent_evaluation_events WHERE intent_id = $1 AND at > '$3'::timestamptz")"
  st=0
  if [[ -n "$token" ]]; then st="$(status_plan_present "$token")"; fi
  is_num "$cg" && is_num "$2" && is_num "$plans" && is_num "$events" && is_num "$st" || return 0
  echo $((cg - $2 + plans + events + st))
}

# The ledger's expectations, as the strings the served answers are read into.
ledger_plan1() { printf 'state=CONVERGING member=%s insync=%s drift=%s lines=%s shadow=true ownerQualifies=true bulkChangeReady=true' "$FLEET_N" "$FLEET_SYNC" "$((FLEET_N - FLEET_SYNC))" "$((FLEET_N - FLEET_SYNC))"; }
ledger_plan2() { printf 'member=%s insync=%s drift=0 lines=0 joined=0 left=0 shadow=true' "$FLEET_N" "$FLEET_N"; }
ledger_report() { printf 'plans=2 bulkChanges=1 lines=%s refusals=none states=CONVERGING,SATISFIED,none timesSum=window' "$((FLEET_N - FLEET_SYNC))"; }

# --- the events feed (V11-3): served from the same journals, and read-only ---------------------------------

# feed_events <token>: the intent's events feed drained from the start of its history, two events a page,
# each page resumed from the cursor the last one returned, as "KIND" or "KIND=code" (STATUS as
# STATUS=<state>[:<code>] or STATUS=CLEARED), comma-separated. Prints nothing when the area did not
# answer, a page was malformed or the drain never reached the head.
feed_events() {
  local after="" page out="" n
  enter_owner "$tenant_a" 2>/dev/null || return 0
  for ((n = 0; n < 50; n++)); do
    page="$(aq 'query($t:String!,$a:String){intentEvents(token:$t,after:$a,first:2){edges{cursor event{kind code statusChange{state code cleared}}} nextCursor hasMore}}' \
      "$(jq -n --arg t "$1" --arg a "$after" '{t:$t,a:(if $a == "" then null else $a end)}')" 2>/dev/null)" || return 0
    jq -e '.intentEvents | (.edges | type == "array" and length <= 2 and all(.[]; (.cursor | type == "string" and length > 0) and (.event.kind | type == "string")))
      and (.nextCursor | type == "string" and length > 0) and (.hasMore | type == "boolean")' >/dev/null <<<"$page" || return 0
    out+="$(jq -r '.intentEvents.edges[].event | if .statusChange then "STATUS=" + (if .statusChange.cleared then "CLEARED"
      elif .statusChange.code then "\(.statusChange.state):\(.statusChange.code)" else .statusChange.state end)
      elif .code then "\(.kind)=\(.code)" else .kind end' <<<"$page" | tr '\n' ',')"
    after="$(jq -r '.intentEvents.nextCursor' <<<"$page")"
    if [[ "$(jq -r '.intentEvents.hasMore' <<<"$page")" == false ]]; then
      echo "${out%,}"
      return 0
    fi
  done
}
# feed_lifecycle / feed_statuses <feed>: the lifecycle kinds, and the STATUS states, in feed order.
feed_lifecycle() { tr ',' '\n' <<<"$1" | grep -E '^(CREATED|PUBLISHED|ROLLED_BACK|SUSPENDED|RESUMED|RETIRED)$' | paste -sd, - || true; }
feed_statuses() { tr ',' '\n' <<<"$1" | sed -n 's/^STATUS=//p' | paste -sd, - || true; }

# feed_tail_resume <token>: a TAIL read, then one read resumed from its cursor: "<lifecycle> <events served
# after the head>". Nothing when either read did not answer.
feed_tail_resume() {
  local tail next
  enter_owner "$tenant_a" 2>/dev/null || return 0
  tail="$(aq 'query($t:String!){intentEvents(token:$t,start:TAIL){edges{cursor} nextCursor snapshot{lifecycle epoch}}}' \
    "$(jq -n --arg t "$1" '{t:$t}')" 2>/dev/null)" || return 0
  jq -e '.intentEvents | (.edges == []) and (.nextCursor | type == "string" and length > 0) and (.snapshot.lifecycle | type == "string")' >/dev/null <<<"$tail" || return 0
  next="$(aq 'query($t:String!,$a:String!){intentEvents(token:$t,after:$a){edges{cursor} hasMore}}' \
    "$(jq -n --arg t "$1" --arg a "$(jq -r '.intentEvents.nextCursor' <<<"$tail")" '{t:$t,a:$a}')" 2>/dev/null)" || return 0
  jq -e '.intentEvents | (.edges | type == "array") and (.hasMore | type == "boolean")' >/dev/null <<<"$next" || return 0
  printf '%s %s\n' "$(jq -r '.intentEvents.snapshot.lifecycle' <<<"$tail")" "$(jq -r '.intentEvents.edges | length' <<<"$next")"
}

# automation_state: one digest of the area's whole schema: every row of every table, each with its xmin (an
# insert, update or delete moves it, even one that rewrites a row unchanged), and every sequence's position.
# A read path that writes anything, by any role, changes it. Nothing when it could not be read.
# purged_tenants is left out: it is the tenant-purge fence's table, and after S4b's purge the platform
# rewrites its row on its own schedule (completed_at moved every ~40 s on an idle instance, no request in
# flight), so it would turn the judge red with nothing read.
automation_state() {
  local rows seqs
  rows="$(psql_in "$auto_db" "SELECT c.relname || '=' || (xpath('/row/d/text()', query_to_xml(format(
      'SELECT count(*) || '':'' || coalesce(md5(string_agg(r, ''|'' ORDER BY r)), '''') AS d FROM (SELECT t.xmin::text || '':'' || t::text AS r FROM %I.%I t) s',
      n.nspname, c.relname), false, true, '')))[1]::text
    FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = '$area' AND c.relkind IN ('r', 'p') AND c.relname <> 'purged_tenants' ORDER BY c.relname")" || return 0
  seqs="$(psql_in "$auto_db" "SELECT sequencename || '=' || coalesce(last_value::text, '-') FROM pg_sequences WHERE schemaname = '$area' ORDER BY 1")" || return 0
  [[ "$(grep -c '=[0-9]*:' <<<"$rows")" -ge 5 ]] || return 0
  printf '%s\n%s\n' "$rows" "$seqs" | sha256sum | cut -c1-16
}

s6_shadow_and_retire() {
  stage_begin S6 "a published intent is evaluated in SHADOW, actuates nothing, and retiring it leaves devices alone"
  local rid tok iid cg_pub base_ops base_lines base_cmds t0 h0 h1 cg_r tr act st plans i unchanged journal report
  local channels writes=0 revisions=0 messages=0 original_heads repaired_heads feed lifecycle="CREATED,PUBLISHED" s0 s1
  resolve_dbs
  make_owner "$tenant_a"
  rid="${mode:0:1}$(date -u +%m%d%H%M%S)"
  tok="rig-shadow-$rid"
  if [[ "$mode" == control ]]; then plant_fleet "$rid" 1; else plant_fleet "$rid" 0; fi
  read -r base_ops base_lines base_cmds <<<"$(actuation_bases)"
  is_num "$base_ops" && is_num "$base_lines" && is_num "$base_cmds" || fail "the bulk change, line and command bases could not be read"
  original_heads="$(heads_rows)" || fail "the planted devices' desired records could not be read"
  h0="$(heads)"
  [[ -n "$h0" && "$h0" == "$(sha256sum <<<"$original_heads" | cut -c1-16)" ]] ||
    fail "the initial desired records were incomplete or changed during the read"
  channels="$(channel_snapshot)" || fail "could not read initial actuation channels"
  t0="$(db_now)"

  # --- SHADOW: the first evaluation lands and its plan is the ledger's fleet ---
  publish_intent "$tok" "$fleet_group"
  iid="$(intent_id "$tok")"
  is_num "$iid" || fail "no stored intent $tok"
  # A published intent's runtime row starts at claim generation 0: every evaluation claims the next one.
  cg_pub=0
  wait_for 240 "the first evaluation of $tok to be served as its status" status_has_plan "$tok"
  st="$(served_status "$tok")"
  [[ "$st" =~ ^state=[A-Z_]+\ member=[0-9]+\ insync=[0-9]+\ drift=[0-9]+\ lines=[0-9]+\ shadow=(true|false)\ ownerQualifies=(true|false)\ bulkChangeReady=(true|false)$ ]] ||
    fail "the first status reading was missing or malformed"
  if [[ "$mode" == control ]]; then
    # N16: one device the ledger counts as in sync was planted drifted. The served plan is the fleet's, so
    # it disagrees with the ledger.
    expect_red N16 plan "the first plan against a ledger that missed one drifted device" j_same "status and plan after the first evaluation" "$(ledger_plan1)" "$st"
  else
    green "the first evaluation is the planted fleet, in SHADOW, by an owner who qualifies" j_same "status and plan after the first evaluation" "$(ledger_plan1)" "$st"
  fi
  green "nothing changed a desired record during the first evaluation" j_same "desired records of the fleet" "$h0" "$(heads)"
  green "shadow creates no permit receipts or effect outbox rows" j_same "permit and effect counts" $'0\n0' "$(shadow_effects)"
  judge_channels "$channels" "$writes" "$revisions" "$messages"

  # --- a person brings every drifted device to the value: the second evaluation records a second plan ---
  for ((i = FLEET_SYNC + 1; i <= FLEET_N; i++)); do set_attr "$(dev_tok "$i")" "$pin_key" LONG "$pin_value"; done
  writes=$((FLEET_N - FLEET_SYNC))
  revisions="$writes"
  messages="$revisions"
  repaired_heads="$(heads_rows)" || fail "the repaired desired records could not be read"
  pin_repair_matches "$original_heads" "$repaired_heads" "$((FLEET_SYNC + 1))" "$FLEET_N" "$pin_value" "$FLEET_N" ||
    fail "the desired records do not match the specific human repairs in the ledger"
  h1="$(sha256sum <<<"$repaired_heads" | cut -c1-16)"
  wait_for 240 "a plan committed after the fix" plan_rows_are "$iid" 2
  unchanged="$(unchanged_count "$iid")"
  need_num "completed unchanged evaluations" "$unchanged"
  # And one more: an evaluation that observes an unchanged fleet records no plan.
  wait_for 240 "an unchanged evaluation to commit" unchanged_above "$iid" "$unchanged"
  green "the reconciler evaluated the intent at least three times" j_count_ge "evaluations claimed" "$(($(claim_gen "$iid") - cg_pub))" 3
  plans="$(served_plans "$tok")"
  journal="$(status_journal "$iid")" || fail "the STATUS journal could not be read"
  report="$(served_report "$tok" "$t0")"
  [[ "$plans" == total=2* && "$plans" != *"joined=null"* && "$plans" != *"left=null"* &&
     "$journal" =~ ^[A-Z_]+(:[A-Z_]+)?(,[A-Z_]+(:[A-Z_]+)?)*$ && -n "$report" ]] ||
    fail "plan, journal or report evidence was missing or malformed"
  # The events feed serves the same journals through the area's own read path, resumed from its own cursors.
  feed="$(feed_events "$tok")"
  [[ "$feed" == CREATED,PUBLISHED,* ]] || fail "the events feed was missing, malformed or did not open with CREATED,PUBLISHED: '$feed'"
  green "one plan per observed fleet: two, and none for the unchanged evaluation" j_count_eq "plans served" "$(plans_total "$tok")" 2
  if [[ "$mode" == control ]]; then
    expect_red N16 plan2 "the second plan against the same ledger" j_same "the newest plan" "total=2 newest=$(ledger_plan2)" "$plans"
    expect_red N16 journal "the status transitions against the same ledger" j_same "STATUS journal" "CONVERGING,SATISFIED" "$journal"
    expect_red N16 report "the shadow report against the same ledger" j_same "shadow report" "$(ledger_report)" "$report"
    expect_red N16 feed "the events feed against the same ledger" j_same "events feed: lifecycle | STATUS" "$lifecycle | CONVERGING,SATISFIED" "$(feed_lifecycle "$feed") | $(feed_statuses "$feed")"
    # N18: a write the ledger does not record (the device N16 left drifted is fixed by hand): a third
    # observation, so a third plan, and the plans judge (green just above) goes red.
    set_attr "$(dev_tok "$FLEET_SYNC")" "$pin_key" LONG "$pin_value"
    writes=$((writes + 1)); revisions=$((revisions + 1)); messages=$((messages + 1))
    wait_for 240 "a plan committed after the unledgered write" plan_rows_are "$iid" 3
    need_num "plans served" "$(plans_total "$tok")"
    expect_red N18 plans "the plans after an observation the ledger does not record" j_count_eq "plans served" "$(plans_total "$tok")" 2
    original_heads="$repaired_heads"
    repaired_heads="$(heads_rows)" || fail "the control's desired records could not be read"
    pin_repair_matches "$original_heads" "$repaired_heads" "$FLEET_SYNC" "$FLEET_SYNC" "$pin_value" "$FLEET_N" ||
      fail "the desired records do not match N18's single repair"
    h1="$(sha256sum <<<"$repaired_heads" | cut -c1-16)"
  else
    green "the newest plan is the fixed fleet, with no member joining or leaving" j_same "the newest plan" "total=2 newest=$(ledger_plan2)" "$plans"
    green "the status went from CONVERGING to SATISFIED, each recorded once" j_same "STATUS journal" "CONVERGING,SATISFIED" "$journal"
    green "the shadow report sums what was planted" j_same "shadow report" "$(ledger_report)" "$report"
    green "the events feed serves the lifecycle and each status transition once, in order" j_same "events feed: lifecycle | STATUS" "$lifecycle | CONVERGING,SATISFIED" "$(feed_lifecycle "$feed") | $(feed_statuses "$feed")"
  fi
  # Nothing was actuated while the intent was in SHADOW.
  green "no bulk change, no line, none initiated by an intent" j_same "bulk changes since publish" "bulkChanges=0 lines=0 intentInitiated=0" "$(bulk_ev "$base_ops" "$base_lines")"
  green "no command" j_count_eq "commands since publish" "$(commands_since "$base_cmds")" 0
  judge_channels "$channels" "$writes" "$revisions" "$messages"
  green "no desired record moved but the person's own" j_same "desired records of the fleet" "$h1" "$(heads)"
  green "the status still rests on a plan" j_count_eq "served status rests on a plan" "$(status_plan_present "$tok")" 1
  if [[ "$mode" == control ]]; then
    # N20: the retired-window judge read over the SHADOW window: the reconciler was busy, so it is red.
    act="$(activity "$iid" "$cg_pub" "$t0" "$tok")"
    need_num "activity over the shadow window" "$act"
    expect_red N20 window "the no-activity judge over the window the intent was evaluated in" j_count_eq "reconciler activity" "$act" 0
    # N17: the intent is suspended before its status is read: the status is withdrawn.
    green "baseline: the served status rests on a plan" j_count_eq "served status rests on a plan" "$(status_plan_present "$tok")" 1
    green "suspendIntent" j_text_has "lifecycle of $tok" "$(lifecycle_op suspendIntent "$tok")" SUSPENDED
    need_num "served status after the suspend" "$(status_plan_present "$tok")"
    expect_red N17 status "the status read after a suspend" j_count_eq "served status rests on a plan" "$(status_plan_present "$tok")" 1
    lifecycle+=",SUSPENDED"
  fi

  # --- RETIRE (V11-2): the group shrinks, and nothing touches a device ---
  green "retireIntent" j_text_has "lifecycle of $tok" "$(lifecycle_op retireIntent "$tok")" RETIRED
  lifecycle+=",RETIRED"
  tr="$(db_now)"
  cg_r="$(claim_gen "$iid")"
  if [[ "$mode" != control ]]; then
    for ((i = 1; i <= FLEET_SHRINK; i++)); do set_attr "$(dev_tok "$i")" "$zone_key" STRING west; done
    writes=$((writes + FLEET_SHRINK))
  fi
  note "waiting ${window_s}s: three intervals of the retired intent"
  sleep "$window_s"
  if [[ "$mode" == control ]]; then
    # N12: the shrink was skipped, so the precondition (the group lost FLEET_SHRINK members) is red.
    need_num "members of $fleet_group" "$(group_members)"
    expect_red N12 shrink "the group's members when nothing shrank it" j_count_eq "members of $fleet_group" "$(group_members)" "$((FLEET_N - FLEET_SHRINK))"
  else
    green "the group shrank by $FLEET_SHRINK (the window is not vacuous)" j_count_eq "members of $fleet_group" "$(group_members)" "$((FLEET_N - FLEET_SHRINK))"
  fi
  green "nothing evaluated, planned or journalled the retired intent, and it serves no status" j_count_eq "reconciler activity" "$(activity "$iid" "$cg_r" "$tr" "$tok")" 0
  green "no bulk change, no line, none initiated by an intent" j_same "bulk changes since publish" "bulkChanges=0 lines=0 intentInitiated=0" "$(bulk_ev "$base_ops" "$base_lines")"
  green "no command" j_count_eq "commands since publish" "$(commands_since "$base_cmds")" 0
  green "every desired record is byte-identical" j_same "desired records of the fleet" "$h1" "$(heads)"
  green "retiring leaves no permit receipts or effect outbox rows" j_same "permit and effect counts" $'0\n0' "$(shadow_effects)"
  judge_channels "$channels" "$writes" "$revisions" "$messages"

  # --- the events feed is read-only: polls write nothing (V11-3) ---
  # The window is the retired one, where nothing evaluates this intent: every row of the area's schema, with
  # its xmin, and every sequence is digested before and after a full history drain, a TAIL read and a resume
  # from the TAIL cursor, all through the served API (the area's runtime role).
  s0="$(automation_state)"
  [[ -n "$s0" ]] || fail "the automation schema's state could not be read"
  feed="$(feed_events "$tok")"
  if [[ "$mode" == control ]]; then
    # N25: a person creates a DRAFT intent inside the poll window: a write through the same area and role.
    enter_owner "$tenant_a"
    [[ -n "$(aq 'mutation($r:IntentCreateRequest!){createIntent(request:$r){draftDigest}}' \
      "$(jq -n --arg t "rig-n25-$rid" --arg s "$(intent_spec "$fleet_group")" '{r:{token:$t,name:"Intent rig write control",spec:$s}}')" | jq -r '.createIntent.draftDigest // empty')" ]] ||
      fail "control N25: could not create the planted draft"
  fi
  st="$(feed_tail_resume "$tok")"
  s1="$(automation_state)"
  [[ -n "$s1" ]] || fail "the automation schema's state could not be read after the polls"
  green "the events feed serves the whole lifecycle, the retire included" j_same "events feed: lifecycle" "$lifecycle" "$(feed_lifecycle "$feed")"
  green "TAIL serves the retired snapshot, and a resume from its cursor serves nothing new" j_same "TAIL lifecycle, events after the head" "RETIRED 0" "$st"
  if [[ "$mode" == control ]]; then
    expect_red N25 write "the write-free judge across a poll window a draft was created in" j_same "automation rows, xmins and sequences across the polls" "$s0" "$s1"
    green "retire the planted draft" j_text_has "lifecycle of rig-n25-$rid" "$(lifecycle_op retireIntent "rig-n25-$rid")" RETIRED
  else
    green "a feed poll writes nothing: the area's schema is byte-identical across the polls" j_same "automation rows, xmins and sequences across the polls" "$s0" "$s1"
  fi
  if [[ "$mode" == control ]]; then
    # N20 (evals): the evaluations judge of the SHADOW window, read over the retired one: nothing ran.
    need_num "evaluations claimed since the retire" "$(claim_gen "$iid")"
    expect_red N20 evals "the evaluations judge over the retired window" j_count_ge "evaluations claimed" "$(($(claim_gen "$iid") - cg_r))" 3
    enter_owner "$tenant_a"
    local negative_base negative_now negative_delta nw nr nb refusal
    negative_base="$(channel_snapshot)" || fail "control N22: could not read the actuation baseline"
    if refusal="$(dmq 'mutation($t:String!){restoreDeviceConfiguration(deviceToken:$t,revision:2147483647){desired{revision}}}' \
      "$(jq -n --arg t "$(dev_tok 1)" '{t:$t}')" 2>&1)"; then
      fail "control N22: the missing revision was accepted"
    fi
    [[ "$refusal" == *NOT_FOUND* ]] || fail "control N22: the expected missing-revision refusal was not received"
    negative_now="$(channel_snapshot)" || fail "control N22: could not read actuation after the attempt"
    negative_delta="$(channel_delta "$negative_base" "$negative_now")" || fail "control N22: invalid actuation delta"
    read -r nw nr nb <<<"$negative_delta"
    green "a refused mutation minted no revision and sent no message" j_same "revision and publication" "0 0" "$nr $nb"
    expect_red N22 attempt "the write-attempt judge after a refused mutation" j_count_eq "device-management write attempts" "$nw" 0

    negative_base="$negative_now"
    # N10: a person sets the pinned key on a remaining member.
    set_attr "$(dev_tok "$((FLEET_SHRINK + 1))")" "$pin_key" LONG 41
    [[ -n "$(heads)" ]] || fail "control N10: the desired records could not be read after the planted write"
    expect_red N10 heads "the desired records after a person's write" j_same "desired records of the fleet" "$h1" "$(heads)"
    negative_now="$(channel_snapshot)" || fail "control N23: could not read actuation after the configuration change"
    negative_delta="$(channel_delta "$negative_base" "$negative_now")" || fail "control N23: invalid actuation delta"
    read -r nw nr nb <<<"$negative_delta"
    expect_red N23 revision "the revision judge after a configuration write" j_count_eq "configuration revisions" "$nr" 0

    negative_base="$negative_now"
    rig_nats_as device-management pub "$instance.$tenant_a.device-desired.$(dev_tok 1)" '{"kind":"intent-rig-publication-control"}' >/dev/null ||
      fail "control N24: could not plant a desired-stream publication"
    negative_now="$(channel_snapshot)" || fail "control N24: could not read actuation after the publication"
    negative_delta="$(channel_delta "$negative_base" "$negative_now")" || fail "control N24: invalid actuation delta"
    read -r nw nr nb <<<"$negative_delta"
    green "a direct publication did not use device-management" j_same "write attempts and revisions" "0 0" "$nw $nr"
    expect_red N24 publication "the publication judge after a direct broker write" j_count_eq "desired publications" "$nb" 0
    # N11: a person creates a one-device bulk change.
    dmq 'mutation($r:BulkChangeCreateRequest!){createBulkChange(request:$r){token}}' \
      "$(jq -n --arg t "rig-bc-$rid" --arg k "$pin_key" --arg d "$(dev_tok "$((FLEET_SHRINK + 1))")" '{r:{token:$t,name:"Intent rig planted change",kind:"config.set",configSet:{key:$k,value:"42",valueType:"LONG"},deviceTokens:[$d]}}')" >/dev/null ||
      fail "control N11: could not create the planted bulk change"
    [[ -n "$(bulk_ev "$base_ops" "$base_lines")" ]] || fail "control N11: the bulk changes could not be read"
    expect_red N11 lines "the bulk changes after a person created one" j_same "bulk changes since publish" "bulkChanges=0 lines=0 intentInitiated=0" "$(bulk_ev "$base_ops" "$base_lines")"
    # N19: a person sends one command to a member.
    st="$(cdq 'mutation($r:CommandCreateRequest!){createCommand(request:$r){command{token} rejection{code}}}' \
      "$(jq -n --arg t "rig-cmd-$rid" --arg d "$(dev_tok "$((FLEET_SHRINK + 1))")" '{r:{token:$t,deviceToken:$d,name:"rig-probe"}}')" | jq -r '.createCommand.command.token // ("rejected " + (.createCommand.rejection.code // "?"))')" ||
      fail "control N19: could not create the planted command"
    [[ "$st" == "rig-cmd-$rid" ]] || fail "control N19: the planted command was not created: $st"
    need_num "commands since publish" "$(commands_since "$base_cmds")"
    expect_red N19 command "the commands after a person sent one" j_count_eq "commands since publish" "$(commands_since "$base_cmds")" 0
  fi
  stage_end S6
}

s7_disabled_does_not_tick() {
  stage_begin S7 "a disabled area does not tick, and ticks again when enabled"
  local rid tok iid cg td act unchanged after before_runtime after_runtime
  resolve_dbs
  make_owner "$tenant_a"
  rid="${mode:0:1}$(date -u +%m%d%H%M%S)"
  tok="rig-tick-$rid"
  # The walk's fleet when S6 ran in it; a fresh one otherwise. S6's intent is retired, so this one does
  # not overlap it.
  [[ -n "$fleet_group" ]] || plant_fleet "$rid" 0
  publish_intent "$tok" "$fleet_group"
  iid="$(intent_id "$tok")"
  is_num "$iid" || fail "no stored intent $tok"
  wait_for 240 "the first evaluation of $tok" status_has_plan "$tok"
  cg="$(claim_gen "$iid")"
  td="$(db_now)"
  unchanged="$(unchanged_count "$iid")"
  need_num "unchanged completions before disable" "$unchanged"
  wait_for 240 "a second evaluation of $tok to commit" unchanged_above "$iid" "$unchanged"
  after="$(unchanged_count "$iid")"
  need_num "unchanged completions while enabled" "$after"
  green "the intent evaluates while the area is enabled" j_count_ge "unchanged evaluations committed" "$((after - unchanged))" 1
  if [[ "$mode" == control ]]; then
    # N13: the window judged BEFORE the disable: the reconciler was running, so it is red.
    act="$(activity "$iid" "$cg" "$td" "")"
    need_num "activity before the disable" "$act"
    expect_red N13 window "the no-tick judge over a window before the disable" j_count_eq "reconciler activity" "$act" 0
  fi
  disable_area
  ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
  wait_for 300 "the automation workloads, pods and database sessions to drain" automation_drained
  td="$(db_now)"
  cg="$(claim_gen "$iid")"
  unchanged="$(unchanged_count "$iid")"
  need_num "unchanged completions at disable" "$unchanged"
  before_runtime="$(runtime_snapshot "$iid")" || fail "the runtime could not be read at disable"
  if [[ "$mode" == control ]]; then
    note "waiting $((interval_s + 20))s with the area disabled"
    sleep $((interval_s + 20))
  else
    note "waiting ${window_s}s: three intervals with the area disabled"
    sleep "$window_s"
  fi
  automation_drained || fail "automation pods or database sessions returned during the disabled window"
  after_runtime="$(runtime_snapshot "$iid")" || fail "the runtime could not be read after the disabled window"
  green "runtime was unchanged throughout the disabled window" j_same "runtime row" "$before_runtime" "$after_runtime"
  green "nothing evaluated, planned or journalled while the area was disabled" j_count_eq "reconciler activity" "$(activity "$iid" "$cg" "$td" "")" 0
  if [[ "$mode" == control ]]; then
    # N21: plant the bookkeeping of a new claim without a completion.
    psql_in "$auto_db" "UPDATE automation.intent_runtime SET claim_gen = claim_gen + 1 WHERE tenant_id = '$tenant_a' AND intent_id = $iid" >/dev/null ||
      fail "control N21: could not plant an incomplete claim"
    claim_gen_above "$iid" "$cg" || fail "control N21: the planted claim is absent"
    after="$(unchanged_count "$iid")"
    need_num "unchanged completions after the planted claim" "$after"
    expect_red N21 resume "the resume judge after a claim without a completion" j_count_ge "unchanged evaluations committed" "$((after - unchanged))" 1
  fi
  ensure_enabled
  wait_for 240 "a committed evaluation after the re-enable" unchanged_above "$iid" "$unchanged"
  after="$(unchanged_count "$iid")"
  need_num "unchanged completions after re-enable" "$after"
  green "the intent evaluates again after the re-enable" j_count_ge "unchanged evaluations committed" "$((after - unchanged))" 1
  green "retireIntent" j_text_has "lifecycle of $tok" "$(lifecycle_op retireIntent "$tok")" RETIRED
  stage_end S7
}

# Execute only as the automation area. The short-lived service token reaches
# the probe on stdin, never through a pod spec, argument or rig log.
execution_probe() {
  local body port token
  port="$(k -n "$namespace" get service device-management -o json | jq -er '.spec.ports[] | select(.name=="graphql") | .port')" || return 1
  secret_value_to "$mint_secret" "$mint_key" "$rig_tmp/preview-credential"
  [[ "$(mint_status "$rig_tmp/preview-credential")" == 200 ]] || return 1
  token="$(mint_body | jq -er '.token | select(length>10)')" || return 1
  body="$(jq -cn --argjson input "$1" --arg digest "$2" '{
    query:"query($input: IntentExecutionInput!, $digest: String){previewIntentExecution(input:$input,expectedDigest:$digest){rejected code snapshot{digestVersion digest memberCount nextOffset maxDevicesPerWave maxWavesPerHour maxOpenWaves claimsEnforced interlock members{deviceId token generation revision code} wave{token}}}}",
    variables:{input:$input,digest:(if $digest=="" then null else $digest end)}}')" || return 1
  local reply
  reply="$(printf '%s\n%s\n' "$token" "$body" |
    k -n "$namespace" run area-rig-execution --rm -i --quiet --restart=Never --image="$curl_image" --command -- sh -c \
      'read -r jwt; curl -fsS -H "Authorization: Bearer $jwt" -H "X-DC-Tenant: $1" -H "Content-Type: application/json" --data-binary @- "http://device-management:$2/graphql"' sh "$tenant_a" "$port" 2>/dev/null)" || return 1
  execution_response "$reply"
}

# Read the independently planted identities, key generations and current
# revision numbers. Device IDs stay decimal strings even above 2^53.
execution_ledger() {
  psql_in "$dm_db" "SELECT json_agg(json_build_object('deviceId',d.id::text,'token',d.token,
    'generation',g.generation::text,'revision',(SELECT max(r.revision)::text FROM \"device-management\".device_configuration_revisions r
      WHERE r.tenant_id=d.tenant_id AND r.device_id=d.id)) ORDER BY d.id)
    FROM \"device-management\".devices d JOIN \"device-management\".entity_attribute_generations g
    ON g.tenant_id=d.tenant_id AND g.device_id=d.id AND g.scope='SHARED' AND g.attr_key='$pin_key'
    WHERE d.tenant_id='$tenant_a' AND d.deleted_at IS NULL AND d.token LIKE '$fleet_prefix-%'" |
    jq -ce --argjson n "$FLEET_N" --argjson sync "$FLEET_SYNC" '
      select(length==$n and all(.[]; .generation!=null and .revision!=null)) |
      to_entries | map(.value + {code:(if .key<$sync then "IN_SYNC" else "ELIGIBLE" end)})'
}

# Every call, refusals included, gets its own no-write window. The explicit
# same-value write used by N27 is outside those windows.
read_execution() {
  local before after channels bases ops lines cmds effects effects_after
  before="$(heads)"
  bases="$(actuation_bases)"
  read -r ops lines cmds <<<"$bases"
  need_num operations "$ops"; need_num lines "$lines"; need_num commands "$cmds"
  effects="$(shadow_effects)" || fail "cannot read permits and outboxes"
  channels="$(channel_snapshot)" || fail "cannot read desired channels"
  execution_answer="$(execution_probe "$1" "$2")" || fail "execution preview did not answer (see the line above if a previous pod answered)"
  after="$(heads)"
  green "preview left desired heads alone" j_same heads "$before" "$after"
  green "preview made no reservation" j_same operations "bulkChanges=0 lines=0 intentInitiated=0" "$(bulk_ev "$ops" "$lines")"
  green "preview sent no commands" j_count_eq commands "$(commands_since "$cmds")" 0
  effects_after="$(shadow_effects)" || fail "cannot read permits and outboxes after preview"
  green "preview left permits and outboxes unchanged" j_same effects "$effects" "$effects_after"
  judge_channels "$channels" 0 0 0
}

s9_execution_preview() {
  stage_begin S9 "the execution preview matches the planted cohort and has no effects"
  local ledger input digest altered code fresh execution_answer
  resolve_dbs
  make_owner "$tenant_a"
  plant_fleet "dry-${mode:0:1}$(date -u +%m%d%H%M%S)"
  ledger="$(execution_ledger)" || fail "incomplete execution ledger"
  # Synthetic publication reference. The preview compares terms and grants
  # no authority. The older SHADOW rig deliberately uses SCHEDULE.
  input="$(jq -cn --arg g "$fleet_group" --arg k "$pin_key" --arg v "$pin_value" --argjson rows "$ledger" '
    {intentId:"1",version:1,epoch:"1",compilerBuild:"core-intent/2",class:"OPTIMIZATION",target:{groupToken:$g,version:1},
    key:$k,valueType:"LONG",value:$v,maxDevices:100,minIntervalSeconds:60,maxLinesPerReconcile:50,
    maxActuationsPerDevicePerDay:4,manualDwellSeconds:0,reviewed:($rows|map({deviceId,token}))}')" || fail "invalid preview input"
  read_execution "$input" ""
  green "execution evidence" j_execution "$ledger" "$execution_answer"
  digest="$(jq -er '.snapshot.digest' <<<"$execution_answer")"
  read_execution "$input" "$digest"
  green "unchanged execution evidence" j_same digest "$digest" "$(jq -r '.snapshot.digest // empty' <<<"$execution_answer")"
  if [[ "$mode" == control ]]; then
    altered="$(jq -c '.reviewed[-1].deviceId += "0"' <<<"$input")"
    read_execution "$altered" ""
    code="$(jq -er 'select(.rejected and .snapshot==null)|.code' <<<"$execution_answer")" || fail "replacement produced a wave"
    need_eq "changed identity refusal" "$code" UNREVIEWED_MEMBER
    expect_red N27 identity "changed reviewed ID" j_execution "$ledger" "$execution_answer"
    enter_owner "$tenant_a"
    set_attr "$(dev_tok 1)" "$pin_key" LONG "$pin_value"
    fresh="$(execution_ledger)" || fail "missing head after the intervening write"
    green "intervening write moved the in-sync generation" j_differs generation "$(jq -r '.[0].generation' <<<"$ledger")" "$(jq -r '.[0].generation' <<<"$fresh")"
    read_execution "$input" "$digest"
    code="$(jq -er 'select(.rejected and .snapshot==null)|.code' <<<"$execution_answer")" || fail "stale digest produced a wave"
    need_eq "changed head refusal" "$code" STALE_PREVIEW
    read_execution "$input" ""
    green "new head is visible" j_execution "$fresh" "$execution_answer"
    green "new head changed the digest" j_differs digest "$digest" "$(jq -er '.snapshot.digest' <<<"$execution_answer")"
    expect_red N27 generation "same value with a new head" j_execution "$ledger" "$execution_answer"
  fi
  stage_end S9
}

# ---------------------------------------------------------------------------
# run / control / verdict
# ---------------------------------------------------------------------------

mode=clean
draft_before=""

# shellcheck source=lib/intent-review-rig.sh
. "$repo_root/hack/lib/intent-review-rig.sh"

prepare_session() {
  need kubectl; need jq; need curl; need openssl; need sha256sum
  [[ -x "$dcctl" ]] || fail "no dcctl at $dcctl: run 'up' first"
  k get ns "$namespace" >/dev/null 2>&1 || fail "instance $instance is not on $cluster: run 'up' first"
  load_ingress_ca
  admin_login
  mkdir -p "$marks" "$state_dir/saved"
}

# want <stage>: whether this walk runs the stage (every stage, unless DC_INTENT_RIG_STAGES names some).

cmd_run() {
  prepare_session
  mode=clean
  local s
  for s in $(walk_stages); do clear_marks "stage-$s" "skip-$s"; done
  [[ -z "$only_stages" ]] || { warn "DC_INTENT_RIG_STAGES='$only_stages': a partial walk; verdict needs every stage"; ensure_enabled; }
  if want S1; then s1_enable; fi
  if want S2; then s2_second_enable; fi
  if want S3; then s3_disable; fi
  if want S3b; then s3b_mint_after_disable; fi
  if want S3c; then s3c_disable_twice; fi
  if want S4; then s4_reenable; fi
  if want S4b; then s4b_purge_while_disabled; fi
  if want S5a; then s5a_role_lost; fi
  if want S5b; then s5b_secrets_lost; fi
  if want S6; then s6_shadow_and_retire; fi
  if want S7; then s7_disabled_does_not_tick; fi
  if want S8; then s8_promotion_review; fi
  if want S9; then s9_execution_preview; fi
  say "RUN COMPLETE: every clean judge was green. 'control' must now show each one can fail, then 'verdict'."
}

# clear_walk_control_marks: the control marks of the stages this walk runs, and no others.
clear_walk_control_marks() {
  local s c
  for s in $(walk_stages); do for c in ${STAGE_CONTROLS[$s]}; do rm -f "${marks:?}/control-$c-"*; done; done
}

cmd_control() {
  prepare_session
  mode=control
  clear_walk_control_marks
  control_started=1
  ensure_enabled
  save_credentials
  if want S2; then s2_second_enable; fi
  if want S3; then s3_disable; fi
  if want S3b; then s3b_mint_after_disable; fi
  if want S3c; then s3c_disable_twice; fi
  if want S4; then s4_reenable; fi
  ensure_enabled
  if want S4b; then s4b_purge_while_disabled; fi
  ensure_enabled
  if want S5a; then s5a_role_lost; fi
  if want S5b; then s5b_secrets_lost; fi
  ensure_enabled
  if want S6; then s6_shadow_and_retire; fi
  if want S7; then s7_disabled_does_not_tick; fi
  if want S8; then s8_promotion_review; fi
  if want S9; then s9_execution_preview; fi
  say "CONTROL COMPLETE: every planted defect turned its judge red."
}

cmd_verdict() {
  local s c passed="" reds skipped="" f lines=""
  for f in "$marks"/*; do
    [[ -f "$f" ]] || continue
    lines+="$(basename "$f") $(awk 'NR == 1 { print $2 }' "$f")"$'\n'
  done
  reds="$(reds_from_marks)"
  for s in "${STAGES[@]}"; do
    if marked "stage-$s"; then passed+=" $s"; fi
    if marked "skip-$s"; then skipped+=" $s"; fi
  done
  say "VERDICT (commit $head_sha)"
  for s in "${STAGES[@]}"; do
    printf '    %-4s %-8s controls: %s\n' "$s" "$({ marked "stage-$s" && echo pass; } || { marked "skip-$s" && echo SKIPPED; } || echo -)" "${STAGE_CONTROLS[$s]:-none}"
  done
  green "every mark was recorded at this commit" j_marks_current "$head_sha" "$lines"
  green "the rig's own verdict" j_verdict "$passed" "$reds" "$skipped" "$require_all"
}

shadow_roll() {
  local phase="$1" tok=rig-shadow-roll peer=shadow-roll-peer iid status plans journal original prefix generation unchanged deployment
  local evidence="$state_dir/shadow-roll.json"
  deployment="$(k -n "$namespace" get deployment "$area" -o json |
    jq -er 'select(.status.readyReplicas > 0) | .metadata.uid | select(length > 0)')"
  resolve_dbs
  if [[ "$phase" == shadow-seed ]]; then
    [[ ! -e "$evidence" ]] || fail "shadow roll requires a fresh fixture"
    setup_tenants
    make_tenant "$peer"
    create_draft "$peer" "$tok"
    make_owner "$tenant_a"
    plant_fleet roll 0
    publish_intent "$tok" "$fleet_group"
    wait_for 240 "the bridge's SHADOW plan" status_has_plan "$tok"
    iid="$(intent_id "$tok")"
    is_num "$iid" || fail "no SHADOW intent on the bridge"
    status="$(served_status "$tok")"
    green "bridge SHADOW plan" j_same "status" "$(ledger_plan1)" "$status"
    plans="$(served_plans "$tok")"
    journal="$(status_journal "$iid")"
    original="$(heads)"
    generation="$(claim_gen "$iid")"
    [[ -n "$plans" && -n "$journal" && -n "$original" && "$generation" =~ ^[1-9][0-9]*$ ]] ||
      fail "bridge SHADOW evidence is incomplete"
    prefix="$(draft_digest "$peer" "$tok")"
    [[ -n "$prefix" && "$prefix" != null ]] || fail "peer draft was not seeded"
    jq -n --arg id "$iid" --arg status "$status" --arg plans "$plans" --arg journal "$journal" \
      --arg heads "$original" --arg gen "$generation" --arg fleet "$fleet_prefix" --arg peer "$prefix" \
      --arg deployment "$deployment" \
      '{id:$id,status:$status,plans:$plans,journal:$journal,heads:$heads,gen:$gen,fleet:$fleet,peer:$peer,deployment:$deployment}' >"$evidence"
  else
    green "automation stayed installed" j_same "deployment UID" "$(jq -er .deployment "$evidence")" "$deployment"
    iid="$(jq -er .id "$evidence")"
    fleet_prefix="$(jq -er .fleet "$evidence")"
    green "same stored SHADOW intent" j_same "intent ID" "$iid" "$(intent_id "$tok")"
    # Take a target-side watermark after rollout and require a subsequent evaluation.
    generation="$(claim_gen "$iid")"
    is_num "$generation" || fail "target claim generation is unreadable"
    [[ "$generation" -ge "$(jq -er .gen "$evidence")" ]] || fail "SHADOW generation regressed"
    unchanged="$(unchanged_count "$iid")"
    need_num "candidate's completed unchanged evaluations" "$unchanged"
    wait_for 240 "the candidate to finish evaluating the retained intent" unchanged_above "$iid" "$unchanged"
    green "still in SHADOW" j_same "status" "$(jq -er .status "$evidence")" "$(served_status "$tok")"
    green "plan survived" j_same "plan" "$(jq -er .plans "$evidence")" "$(served_plans "$tok")"
    journal="$(status_journal "$iid")"
    prefix="$(jq -er .journal "$evidence")"
    [[ "$journal" == "$prefix" || "$journal" == "$prefix,"* ]] || fail "bridge STATUS journal was lost"
    green "desired records survived" j_same "desired head digest" "$(jq -er .heads "$evidence")" "$(heads)"
    green "peer draft survived" j_same "peer draft digest" "$(jq -er .peer "$evidence")" "$(draft_digest "$peer" "$tok")"
  fi
  green "no fleet operations or lines" j_same "bulk effects" "bulkChanges=0 lines=0 intentInitiated=0" "$(bulk_ev 0 0)"
  green "no commands" j_same "commands" 0 "$(commands_since 0)"
  green "no effect rows" j_same "permits and outboxes" $'0\n0' "$(shadow_effects)"
}

case "${1:-}" in
up) cmd_up ;;
run) cmd_run ;;
control) cmd_control ;;
verdict) cmd_verdict ;;
shadow-seed|shadow-verify) shadow_roll "$1" ;;
down) cmd_down ;;
all)
  cmd_up
  cmd_run
  cmd_control
  cmd_verdict
  ;;
stamped-lifecycle)
  [[ -n "${DC_RIG_STAMPED_TAG:-}" && -z "$only_stages" ]] || fail 'stamped-lifecycle requires a stamped candidate and the entire lifecycle walk'
  # The candidate job predates S8 and cannot stay up for a genuine 24-hour window. Keep
  # its S1–S7 gate intact and explicitly limit its verdict to a build in which nothing was allowed to act.
  stamped_stages
  cmd_up
  cmd_run
  enter "$tenant_a"
  green 'activation is served by the stamped candidate' j_same 'activation served' 'true' \
    "$(aq '{intentActuationPolicy{activationServed}}' | jq -r '.intentActuationPolicy.activationServed')"
  cmd_control
  cmd_verdict
  say 'This verdict covers S1-S7. Promotion review (S8, N26) needs the full rig and its 24-hour wait. Execution preview (S9, N27) also needs live rig evidence.'
  ;;
*) fail "usage: $0 up|run|control|verdict|all|stamped-lifecycle|down|selftest" ;;
esac
