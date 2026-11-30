#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The intent-area LIFECYCLE rig: the automation area is enabled, enabled again, disabled, disabled
# again, enabled again over its kept data, and brought back after a restore, on a real instance,
# and every claim about that is judged by the platform's own state (Secrets, the database role, pods,
# the mint endpoint's counters, the stored rows), with fifteen families of planted defects, each of
# which must turn its judge red.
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
#   hack/intent-rig.sh verdict   refuses unless every stage passed AND every one of its controls went red
#                                in this session; prints the table
#   hack/intent-rig.sh all       up, run, control, verdict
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
#   S4b purge while disabled  disable, purge tenant B (which has intents), re-enable: B's intents are
#                         gone and tenant A's intact
#                         N7  a third tenant is purged instead, so B's rows remain
#   S5a restore, role lost, Secrets kept  (R1) sessions ended, the login dropped (nothing else), pods
#                         restarted: no automation pod is Ready and its log names <inst>_automation; then
#                         `dcctl upgrade` recreates the login from the kept Secret and the pods are Ready
#                         N9  `dcctl upgrade` first: the pods are Ready, so "pods not Ready" must go red
#   S5b restore, Secrets lost  (R5) the four Secrets and the role are deleted, pods restarted: no pod
#                         started, and a cluster event names the missing Secret; then `dcctl upgrade`:
#                         each Secret present+stamped (R2a-d), the role (R2e), the area Ready (R3), the
#                         DRAFT row (R4a), a mint returns a token (R4b), each its own judge
#                         N8  R2-R4 are judged BEFORE the upgrade: each goes red on its own
#                         N8b after the upgrade exactly one Secret is deleted (rotating through the four):
#                             only that Secret's judge goes red, and the stage with it
#   S6  retire leaves devices alone   (V11-2)   [AWAITS IL-4b + IL-5; skipped by name until then]
#                         N10 a person sets the pinned key on one remaining member mid-window
#                         N11 a person runs a one-device bulk change mid-window
#                         N12 the group is not shrunk (the precondition judge)
#   S7  a disabled area does not tick   (IL-5)   [AWAITS IL-4b + IL-5; skipped by name until then]
#                         N13 the window is judged BEFORE the disable
#
# WHAT IS NOT YET BUILT WHEN THIS RIG LANDED. The rig is written against the contracts in the build
# plan, not against code that has merged:
#   - `dcctl disable-area <provider> <instance> <area>`, its refusal on an owned object, its "Nothing to
#     do" and its action log (IL-11a): S3, S3b, S3c, S4, S4b, S5. The action-log line shape is the
#     DC_INTENT_RIG_ACTION_RE below; set it if the command names its actions otherwise.
#   - the 401 + bad_credential answer for a deliberately disabled area (IL-11b): S3b.
#   - the verify-only start naming the login (IL-11c): S5a's "log names the role" judge.
#   - a SHADOW intent that publishes (IL-4b) and a ticking evaluator (IL-5): S6, S7. They skip BY NAME,
#     and `verdict` lists the skip; DC_INTENT_RIG_REQUIRE_ALL=1 (the release candidate) turns a skip into
#     a failure, so a skipped stage can never read as a green one.
#
# ISOLATION. The cluster has its own kubeconfig under .run/intent-rig and every kubectl, kind and dcctl
# call names it; this rig never changes another kubeconfig's current context, never touches the shared
# `devicechain` cluster, and never runs a host-wide docker kill, stop or prune. The credentials it saves
# for its probes are throwaway, kept at mode 0600 in that directory, and never printed.
#
# Requires: kind, kubectl, docker, jq, curl, openssl, ko, `tofu` OR `terraform`, a Go toolchain. NOT RUN
# IN CI: it needs a real cluster and builds every image. Run it on dc-drill-vm or a box with the
# headroom, and on every release candidate. `selftest` needs bash and grep and nothing else.

# GraphQL documents are single-quoted on purpose: their $variables are GraphQL's, not the shell's.
# shellcheck disable=SC2016
set -euo pipefail

# ---------------------------------------------------------------------------
# Output
# ---------------------------------------------------------------------------

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '    %s\n' "$*"; }
pass() { printf '\033[1;32m    PASS %s\033[0m\n' "$*"; }
red() { printf '\033[1;33m    RED (as designed) %s\033[0m\n' "$*"; }
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$*" >&2; }
fail() {
  printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2
  exit 1
}

# ---------------------------------------------------------------------------
# The tables that bind stages to planted defects. They are data, so `selftest` can check them.
# ---------------------------------------------------------------------------

STAGES=(S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7)
# Stages that wait on slices that had not merged when this rig was written; they skip by name.
AWAITING_STAGES=(S6 S7)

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
  [S6]="N10 N11 N12"
  [S7]="N13"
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
  [N11]="j_count_eq"
  [N12]="j_count_eq"
  [N13]="j_count_eq"
  [N14]="j_rc_nonzero j_count_eq"
  [N15]="j_count_eq"
)

# Every judge. `selftest` requires each to have at least one recorded pass and one recorded fail.
JUDGES=(
  j_rc j_rc_nonzero j_text_has j_same j_differs j_secret_ok j_secret_absent j_role_login j_count_eq
  j_count_ge j_no_volume j_http j_counter_delta j_pods_ready j_pods_unready j_pods_unstarted j_token
  j_verdict
)

# ---------------------------------------------------------------------------
# THE JUDGES. Plain functions of plain evidence strings: no cluster, no kubectl, no global state beyond
# the tables above. Each prints one line of evidence and returns 0 (green) or 1 (red). EMPTY evidence is
# never green: a judge that read nothing has measured nothing, and "nothing changed" over two empty
# readings is the way a broken probe passes (the x509 rig's lesson).
# ---------------------------------------------------------------------------

is_num() { [[ "${1:-}" =~ ^[0-9]+$ ]]; }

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

# j_same <label> <before> <after>: two readings are present and identical.
j_same() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a reading is empty (before='${2:-}' after='${3:-}'); nothing was measured"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: changed ('$2' -> '$3')"; return 1; }
  echo "$1: unchanged ($2)"
}

# j_differs <label> <before> <after>: two readings are present and DIFFERENT. The comparator is never
# flipped to make a control: a defect is planted so that the same inequality goes red (N6a, N6b).
j_differs() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a reading is empty; nothing was measured"; return 1; }
  [[ "$2" != "$3" ]] || { echo "$1: the same value came back"; return 1; }
  echo "$1: differs from the saved one"
}

# j_secret_ok <name> <exists 0|1> <component label> <area> <owner references>: present and dcctl-stamped.
j_secret_ok() {
  [[ "${2:-}" == 1 ]] || { echo "Secret $1: absent"; return 1; }
  [[ "${3:-}" == "${4:-}" && -n "${4:-}" ]] || { echo "Secret $1: component label '${3:-}' is not '${4:-}'"; return 1; }
  is_num "${5:-}" && ((${5} >= 1)) || { echo "Secret $1: no owner reference (not stamped by dcctl)"; return 1; }
  echo "Secret $1: present, component=$3, owned by the instance"
}

# j_secret_absent <name> <exists 0|1>
j_secret_absent() {
  case "${2:-}" in
  0) echo "Secret $1: absent" ;;
  1) echo "Secret $1: still present"; return 1 ;;
  *) echo "Secret $1: existence reading '${2:-}' is neither 0 nor 1"; return 1 ;;
  esac
}

# j_role_login <role> <rolcanlogin as psql prints it: t|f|empty for no such role>
j_role_login() {
  case "${2:-}" in
  t) echo "role $1: exists and can log in" ;;
  f) echo "role $1: exists but cannot log in"; return 1 ;;
  *) echo "role $1: does not exist"; return 1 ;;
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

# j_pods_ready <label> <total> <ready>: there are pods and every one is Ready.
j_pods_ready() {
  is_num "${2:-}" && is_num "${3:-}" || { echo "$1: pod counts '${2:-}' '${3:-}' are not numbers"; return 1; }
  ((${2} >= 1)) || { echo "$1: no pods exist"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: $3 of $2 pods Ready"; return 1; }
  echo "$1: $3 of $2 pods Ready"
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

# j_token <label> <http status> <body>: a mint answered 200 with a token in its body. The body is never
# echoed (it is a bearer token).
j_token() {
  [[ "${2:-}" == 200 ]] || { echo "$1: HTTP '${2:-}', wanted 200"; return 1; }
  [[ -n "${3:-}" ]] && grep -qiE '"(access_?)?token"[[:space:]]*:[[:space:]]*"[^"]{8,}' <<<"$3" ||
    { echo "$1: the body carries no token"; return 1; }
  echo "$1: a token was issued"
}

# j_verdict <passed stages> <red controls> <skipped stages> <require_all 0|1>: the rig refuses a PASS whose
# controls have not been run. Space-separated lists.
j_verdict() {
  local passed=" ${1:-} " reds=" ${2:-} " skipped=" ${3:-} " require_all="${4:-0}" s c bad="" nskip=0 npass=0
  for s in "${STAGES[@]}"; do
    if [[ "$skipped" == *" $s "* ]]; then
      nskip=$((nskip + 1))
      [[ "$require_all" != 1 ]] || bad+="$s skipped (DC_INTENT_RIG_REQUIRE_ALL=1); "
      continue
    fi
    if [[ "$passed" != *" $s "* ]]; then bad+="$s did not pass; "; continue; fi
    npass=$((npass + 1))
    for c in ${STAGE_CONTROLS[$s]}; do
      [[ "$reds" == *" $c "* ]] || bad+="$s: control $c never went red; "
    done
  done
  ((npass >= 1)) || bad+="no stage passed; "
  if [[ -n "$bad" ]]; then echo "verdict: ${bad%; }"; return 1; fi
  echo "verdict: $npass stages passed, every control went red, $nskip skipped"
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
  st_pass "stamped Secret" j_secret_ok "dci-x-mint-automation" 1 automation automation 1
  st_fail "absent Secret" j_secret_ok "dci-x-mint-automation" 0 "" automation 0
  st_fail "unstamped Secret (no owner)" j_secret_ok "dci-x-mint-automation" 1 automation automation 0
  st_fail "wrong component" j_secret_ok "dci-x-mint-automation" 1 other automation 1
  st_pass "Secret gone" j_secret_absent "dci-x-mint-automation" 0
  st_fail "Secret recreated" j_secret_absent "dci-x-mint-automation" 1
  st_fail "unreadable existence" j_secret_absent "dci-x-mint-automation" ""
  st_pass "role can log in" j_role_login x_automation t
  st_fail "role cannot log in" j_role_login x_automation f
  st_fail "role absent" j_role_login x_automation ""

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

  # the verdict
  local all_stages="S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7" all_reds="N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b N10 N11 N12 N13"
  st_pass "everything passed, every control red" j_verdict "$all_stages" "$all_reds" "" 0
  st_pass "S6 and S7 skipped by name" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a S5b" "N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b" "S6 S7" 0
  st_fail "a skip under REQUIRE_ALL" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a S5b" "N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b" "S6 S7" 1
  st_fail "a stage did not pass" j_verdict "S1 S2 S3b S3c S4 S4b S5a S5b S6 S7" "$all_reds" "S3" 1
  st_fail "a control never ran (N5)" j_verdict "$all_stages" "N1 N2 N14 N15 N3 N4 N6a N6b N7 N9 N8 N8b N10 N11 N12 N13" "" 0
  st_fail "a stage missing from both lists" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a" "$all_reds" "" 0
  st_fail "nothing ran" j_verdict "" "" "S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7" 0
}

# The tables must be consistent: no control without a stage, no stage control without a judge, no judge
# without a recorded pass AND a recorded fail.
selftest_tables() {
  local want="N1 N2 N3 N4 N5 N6a N6b N7 N8 N8b N9 N10 N11 N12 N13 N14 N15" n s j seen="" fns found
  for s in "${STAGES[@]}"; do
    [[ -v "STAGE_CONTROLS[$s]" ]] || fail "selftest: stage $s has no STAGE_CONTROLS entry"
    seen+=" ${STAGE_CONTROLS[$s]}"
  done
  for n in $want; do
    [[ " $seen " == *" $n "* ]] || fail "selftest: planted defect $n belongs to no stage"
    [[ "$(tr ' ' '\n' <<<"$seen" | grep -cx -- "$n")" == 1 ]] || fail "selftest: planted defect $n belongs to more than one stage"
    [[ -n "${CONTROL_JUDGES[$n]:-}" ]] || fail "selftest: planted defect $n names no judge that must go red"
    for j in ${CONTROL_JUDGES[$n]}; do
      [[ " ${JUDGES[*]} " == *" $j "* ]] || fail "selftest: $n names $j, which is not a registered judge"
    done
  done
  for n in $seen; do [[ " $want " == *" $n "* ]] || fail "selftest: a stage names the unknown defect $n"; done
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
}

# The file itself: LF-only, so a shebang survives a Windows editor.
selftest_file() {
  local self="${BASH_SOURCE[0]}"
  [[ "$(tr -cd '\r' <"$self" | wc -c | tr -d ' ')" == 0 ]] || fail "selftest: $self has CR characters; it must be LF-only"
  [[ "$(head -c 19 "$self")" == '#!/usr/bin/env bash' ]] || fail "selftest: $self has no working shebang"
}

cmd_selftest() {
  say "selftest: every judge is fed recorded good and bad evidence; no cluster is touched"
  selftest_judges
  selftest_tables
  selftest_file
  local j total_p=0 total_f=0
  for j in "${JUDGES[@]}"; do
    total_p=$((total_p + ${SELFTEST_PASS[$j]:-0}))
    total_f=$((total_f + ${SELFTEST_FAIL[$j]:-0}))
    note "$j: ${SELFTEST_PASS[$j]:-0} recorded pass, ${SELFTEST_FAIL[$j]:-0} recorded fail"
  done
  pass "selftest: ${#JUDGES[@]} judges, $total_p recorded passes accepted, $total_f recorded fails refused; ${#CONTROL_JUDGES[@]} planted defects each bound to a stage and a registered judge"
}

if [[ "${1:-}" == selftest ]]; then
  cmd_selftest
  exit 0
fi

# ===========================================================================
# Everything below needs a cluster. Nothing above this line does.
# ===========================================================================

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cluster="${DC_INTENT_RIG_CLUSTER:-dc-intentrig}"
kube_context="kind-$cluster"
instance="${DC_INTENT_RIG_INSTANCE:-intentrig}"
namespace="dci-$instance"
host="${DC_INTENT_RIG_HOST:-$instance.devicechain.test}"
https_port="${DC_INTENT_RIG_HTTPS_PORT:-18643}"
state_dir="${DC_INTENT_RIG_STATE:-$repo_root/.run/intent-rig}"
min_free_gb="${DC_INTENT_RIG_MIN_FREE_GB:-60}"
area=automation
role="${instance}_${area}"
tenant_a="${DC_INTENT_RIG_TENANT:-intentrig}"
tenant_b="${tenant_a}-b"
tenant_c="${tenant_a}-c"
member_role="intent-rig-role"
um_internal_port="${DC_INTENT_RIG_UM_INTERNAL_PORT:-8082}"
curl_image="${DC_INTENT_RIG_CURL_IMAGE:-curlimages/curl:8.11.1}"
require_all="${DC_INTENT_RIG_REQUIRE_ALL:-0}"
# How disable-area's action log names a cleanup it performed (IL-11a contract). A line matching this,
# and not "Nothing to do", is one action. The second disable must print none.
action_re="${DC_INTENT_RIG_ACTION_RE:-(dropp|delet|ended|terminat|removed|revok)}"
# Labels on the area's retained failed hook Job that disable-area must clean (IL-11a contract).
hook_job_labels="${DC_INTENT_RIG_HOOK_JOB_LABELS:-app.kubernetes.io/component=automation}"
exe=""
case "$(uname -s)" in MINGW* | MSYS* | CYGWIN*) exe=".exe" ;; esac
dcctl="$repo_root/backend/cli/build/dcctl$exe"

[[ "$cluster" != devicechain ]] || { echo "refusing: DC_INTENT_RIG_CLUSTER=devicechain is the shared developer cluster" >&2; exit 2; }
[[ "$instance" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || fail "DC_INTENT_RIG_INSTANCE must be a DNS label, got '$instance'"

winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
umask 077
mkdir -p "$state_dir"
kubeconfig="$(winpath "$state_dir/kubeconfig")"
export KUBECONFIG="$kubeconfig"

run_log="$state_dir/run-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(tee -a "$run_log") 2>&1

rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-intent-rig.XXXXXX")"
rig_cmd="${1:-?}"
cleanup() {
  local rc=$?
  rm -rf "${rig_tmp:?}"
  printf 'intent-rig: %s exited with status %d\n' "$rig_cmd" "$rc" >>"$run_log"
}
trap cleanup EXIT

need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }

# Nothing this rig prints may carry a password.
redact() { sed -u -E 's/^([[:space:]]*password:[[:space:]]*).+$/\1[redacted]/'; }

# jq on Windows writes CRLF unless told not to.
if command jq -b -n 1 >/dev/null 2>&1; then jq() { command jq -b "$@"; }; fi

k() { kubectl --kubeconfig "$kubeconfig" --context "$kube_context" "$@"; }

# ---------------------------------------------------------------------------
# Verdict bookkeeping: stage passes, controls that went red, named skips. A PASS whose controls have
# not been run is refused by `verdict`.
# ---------------------------------------------------------------------------

marks="$state_dir/marks"
mark() { mkdir -p "$marks"; printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$(git -C "$repo_root" rev-parse --short=10 HEAD 2>/dev/null || echo unknown)" >"$marks/$1"; }
marked() { [[ -f "$marks/$1" ]]; }
clear_marks() { local p; for p in "$@"; do rm -f "${marks:?}/$p"; done; }

# green <label> <judge> <args...>: the judge must be GREEN.
green() {
  local label="$1" out
  shift
  out="$("$@")" || fail "$label: $out"
  pass "$label: $out"
}

# expect_red <Nid> <label> <judge> <args...>: the defect has been planted; the judge must go RED. A judge
# that stays green is a rig that cannot fail: that is the finding.
expect_red() {
  local n="$1" label="$2" out
  shift 2
  if out="$("$@")"; then fail "control $n ($label): the judge stayed GREEN on the planted defect: $out"; fi
  red "$n: $label: $out"
  mark "control-$n"
}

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
  (cd "$repo_root/backend/cli" && make build >/dev/null)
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
    tag="ir-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)"
    printf '%s\n' "$tag" >"$state_dir/image-tag"
    say "installing the cluster prerequisites (operator image $tag built from this tree)"
    "$dcctl" install local --yes --cluster "$cluster" --no-monitoring --build --version "$tag" 2>&1 | redact
    say "bootstrapping $instance on the DEFAULT profile (automation is NOT in it: S1 enables it)"
    "$dcctl" bootstrap local "$instance" --yes --no-escrow --cluster "$cluster" --host "$host" --build --version "$tag" 2>&1 | redact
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
  rm -f "${state_dir:?}/kubeconfig" "${state_dir:?}/image-tag"
}

# ---------------------------------------------------------------------------
# The platform's APIs
# ---------------------------------------------------------------------------

api="https://$host:$https_port"
um="$api/api/user-management"
auto="$api/api/automation"
ingress_ca=""
admin_token=""
member_email="intent-rig@$tenant_a.test"
member_password=""
tenant_token=""

curl_revoke=()
[[ "$(curl -V 2>/dev/null)" != *[Ss]channel* ]] || curl_revoke=(--ssl-no-revoke)
curl_api() { curl -sS "${curl_revoke[@]}" --resolve "$host:$https_port:127.0.0.1" --cacert "$(winpath "$ingress_ca")" "$@"; }

# gql <url> <token|-> <query> [variables-json] prints .data; a GraphQL error prints to stderr, returns 1.
gql() {
  local url="$1" token="$2" query="$3" vars="${4:-}" body resp auth=()
  [[ -n "$vars" ]] || vars='{}'
  [[ "$token" == "-" ]] || auth=(-H "Authorization: Bearer $token")
  body="$(jq -n --arg q "$query" --argjson v "$vars" '{query: $q, variables: $v}')"
  resp="$(curl_api -X POST "$url" -H 'Content-Type: application/json' "${auth[@]}" --data-binary @- <<<"$body")" || true
  if [[ -z "$resp" ]] || ! jq -e . >/dev/null 2>&1 <<<"$resp"; then
    echo "transport: no GraphQL response from $url: ${resp:0:200}" >&2
    return 1
  fi
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then
    jq -c '.errors' <<<"$resp" >&2
    return 1
  fi
  jq -c '.data' <<<"$resp"
}

adm() { gql "$um/admin/graphql" "$admin_token" "$@"; }
aq() { gql "$auto/graphql" "$tenant_token" "$@"; }
login() {
  gql "$um/graphql" - 'mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}' \
    "$(jq -n --arg e "$1" --arg p "$2" '{e:$e,p:$p}')" | jq -r '.login.identityToken'
}

load_ingress_ca() {
  local secret
  ingress_ca="$rig_tmp/ingress-ca.pem"
  secret="$(k -n "$namespace" get gateway -o json 2>/dev/null |
    jq -r --arg h "$host" '[.items[].spec.listeners[] | select(.hostname == $h and .tls) | .tls.certificateRefs[]?.name] | .[0] // empty')"
  [[ -n "$secret" ]] || secret="$(k -n "$namespace" get ingress -o json | jq -r '[.items[].spec.tls[]?.secretName] | unique | .[0] // empty')"
  [[ -n "$secret" ]] || fail "nothing in $namespace serves TLS for $host"
  k -n "$namespace" get secret "$secret" -o json | jq -r '.data["ca.crt"] // empty' | base64 -d >"$ingress_ca"
  [[ -s "$ingress_ca" ]] || fail "ingress TLS secret $secret has no ca.crt"
}

admin_login() {
  [[ -z "$admin_token" ]] || return 0
  local pw
  pw="$(k -n "$namespace" get secret "dci-$instance-superuser" -o jsonpath='{.data.password}' | base64 -d)"
  [[ -n "$pw" ]] || fail "Secret $namespace/dci-$instance-superuser holds no superuser password"
  admin_token="$(login "superuser@devicechain.local" "$pw")"
  [[ -n "$admin_token" && "$admin_token" != null ]] || fail "could not sign in as the superuser"
}

# make_tenant <token>: a tenant, a role holding only intent:read, intent:write and device:read, and a member
# who holds only that role. Credentials live in the state directory at 0600.
make_tenant() {
  local t="$1" tier email="intent-rig@$1.test" pw ident tok
  tier="$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')"
  [[ -n "$tier" && "$tier" != null ]] || fail "the instance has no tenant tier"
  adm 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$t" --arg tier "$tier" '{r:{token:$t,name:"Intent rig",tierToken:$tier}}')" >/dev/null || fail "could not create tenant $t"
  pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" >/dev/null || fail "could not create the member of $t"
  # The member first holds tenant-admin only to author the role; it is then left holding only the role.
  adm 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t}')" >/dev/null || fail "could not add the membership of $t"
  ident="$(login "$email" "$pw")"
  tok="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  gql "$um/graphql" "$tok" 'mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}' \
    "$(jq -n --arg t "$member_role" '{r:{token:$t,name:"Intent rig",authorities:["intent:read","intent:write","device:read"]}}')" >/dev/null ||
    fail "could not create the tenant role in $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){updateMembership(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" --arg r "$member_role" '{e:$e,t:$t,r:[$r]}')" >/dev/null ||
    fail "could not narrow the member of $t to the intent role"
  printf '%s\n%s\n' "$email" "$pw" >"$state_dir/member-$t"
}

setup_tenants() {
  need openssl
  load_ingress_ca
  admin_login
  say "tenants $tenant_a (the rig's), $tenant_b (purged by S4b), $tenant_c (the decoy of N7)"
  local t
  for t in "$tenant_a" "$tenant_b" "$tenant_c"; do
    if [[ -f "$state_dir/member-$t" ]]; then note "tenant $t already set up"; continue; fi
    make_tenant "$t"
  done
}

# enter <tenant>: a fresh access token for that tenant's member (tokens are short-lived; every stage
# that speaks GraphQL re-enters first).
enter() {
  local t="$1" email pw ident
  [[ -f "$state_dir/member-$t" ]] || fail "no saved member for tenant $t; run 'up'"
  email="$(sed -n 1p "$state_dir/member-$t")"
  pw="$(sed -n 2p "$state_dir/member-$t")"
  ident="$(login "$email" "$pw")"
  tenant_token="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tenant_token" && "$tenant_token" != null ]] || fail "could not enter tenant $t"
}

# A valid DRAFT spec (the shape core/intent accepts). The group need not exist to hold a draft.
draft_spec() {
  printf '%s' '{"target":{"groupToken":"intent-rig-group","groupVersion":1},"point":{"configKey":"dim"},"value":{"valueType":"LONG","value":"40"},"class":"SCHEDULE","ceiling":{"maxDevices":100},"reconcile":{"minIntervalSeconds":60,"maxLinesPerReconcile":50,"maxActuationsPerDevicePerDay":4,"manualDwellSeconds":3600}}'
}

create_draft() { # <tenant> <token>
  enter "$1"
  aq 'mutation($r:IntentCreateRequest!){createIntent(request:$r){token lifecycle}}' \
    "$(jq -n --arg t "$2" --arg s "$(draft_spec)" '{r:{token:$t,name:"Intent rig draft",spec:$s}}')" >/dev/null ||
    fail "createIntent $2 in $1"
}

# draft_digest <tenant> <token> prints the draft digest, or nothing when the area cannot answer.
draft_digest() {
  enter "$1" 2>/dev/null || return 0
  aq 'query($t:String!){intent(token:$t){lifecycle draftDigest}}' "$(jq -n --arg t "$2" '{t:$t}')" 2>/dev/null |
    jq -r '.intent | select(.lifecycle == "DRAFT") | .draftDigest // empty' || true
}

# ---------------------------------------------------------------------------
# Evidence: functions that read the cluster and print plain values for the judges.
# ---------------------------------------------------------------------------

mint_secret="dci-$instance-mint-$area"
rdb_secret="dci-$instance-rdb-$area"
cfg_secret="dci-$instance-config-$area"
cfgm_secret="dci-$instance-config-$area-migrate"
all_secrets=("$mint_secret" "$rdb_secret" "$cfg_secret" "$cfgm_secret")

# secret_ev <name> prints "exists|component|owners|resourceVersion|generation".
secret_ev() {
  local j
  j="$(k -n "$namespace" get secret "$1" --ignore-not-found -o json)" || fail "cannot read Secret $1"
  if [[ -z "$j" ]]; then echo "0||0||"; return; fi
  jq -r '"1|\(.metadata.labels["app.kubernetes.io/component"] // "")|\(.metadata.ownerReferences // [] | length)|\(.metadata.resourceVersion)|\(.metadata.annotations["devicechain.io/rdb-login-generation"] // "")"' <<<"$j"
}
ev_field() { cut -d'|' -f"$2" <<<"$1"; }
secret_digest() { # a digest of one key of a Secret, never the value; empty when absent
  k -n "$namespace" get secret "$1" --ignore-not-found -o json | jq -r --arg key "$2" 'if . == null or .data == null then "" else (.data[$key] // "") end' | sha256sum | cut -c1-16
}

mint_key="credential"
rdb_key="password"

helm_revision() {
  k -n "$namespace" get secret -l owner=helm -o json | jq -r '[.items[].metadata.labels.version | tonumber] | max // empty'
}

# pod_uids <name prefix> prints the sorted, comma-joined UIDs of live pods owned by a ReplicaSet of that name.
pod_uids() {
  k -n "$namespace" get pods -o json | jq -r --arg p "$1-" \
    '[.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.uid] | sort | join(",")'
}

# pods_ev <name prefix> prints "total ready started".
pods_ev() {
  k -n "$namespace" get pods -o json | jq -r --arg p "$1-" '
    [.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p))))] as $pods |
    "\($pods | length) \([$pods[] | select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))] | length) \([$pods[].status.containerStatuses[]? | select(.state.running or .lastState.terminated or .started)] | length)"'
}

# pod_words <name prefix> prints what the pods said: previous and current logs, termination messages.
pod_words() {
  local pod
  for pod in $(k -n "$namespace" get pods -o json | jq -r --arg p "$1-" '.items[] | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.name'); do
    k -n "$namespace" logs "$pod" --all-containers --previous --tail=60 2>/dev/null || true
    k -n "$namespace" logs "$pod" --all-containers --tail=60 2>/dev/null || true
    k -n "$namespace" get pod "$pod" -o json | jq -r '[.status.containerStatuses[]? | (.lastState.terminated.message // empty), (.state.waiting.message // empty)] | .[]'
  done
}

# pod_events <name prefix> prints the messages of the events of those pods.
pod_events() {
  k -n "$namespace" get events -o json | jq -r --arg p "$1-" '.items[] | select(.involvedObject.kind == "Pod" and (.involvedObject.name | startswith($p))) | .message'
}

# um_volumes prints the volume names of user-management's Deployment spec (the spec the chart applied).
um_volumes() {
  k -n "$namespace" get deploy user-management -o json | jq -r '.spec.template.spec.volumes[]?.name'
}

workloads_left() { # count of automation Deployments + migration Jobs
  local d j
  d="$(k -n "$namespace" get deploy "$area" --ignore-not-found -o name | wc -l)"
  j="$(k -n "$namespace" get jobs -o json | jq --arg p "$area" '[.items[] | select(.metadata.name | startswith($p))] | length')"
  echo $((d + j))
}

hook_jobs_left() {
  k -n "$namespace" get jobs -l "$hook_job_labels" -o json | jq '[.items[] | select(.status.failed != null and .status.failed > 0)] | length'
}

# --- the database -----------------------------------------------------------

pg_primary=""
pg_ns=""
find_pg() {
  [[ -z "$pg_primary" ]] || return 0
  local j
  j="$(k get clusters.postgresql.cnpg.io -A -o json | jq -r '[.items[] | select(.metadata.name == "dc-rdb")][0] // empty | "\(.metadata.namespace) \(.status.currentPrimary)"')"
  [[ -n "$j" ]] || fail "no CNPG cluster dc-rdb: cannot reach the relational database"
  pg_ns="${j% *}"
  pg_primary="${j#* }"
}
psql_in() { # <db> <sql>
  find_pg
  k -n "$pg_ns" exec "$pg_primary" -c postgres -- psql -U postgres -d "$1" -v ON_ERROR_STOP=1 -Atqc "$2" | tr -d '\r'
}
rdb_name=""
rdb_db() { # the database that holds the area's schema
  [[ -z "$rdb_name" ]] || { echo "$rdb_name"; return; }
  find_pg
  local d hit="" n
  for d in $(k -n "$pg_ns" exec "$pg_primary" -c postgres -- psql -U postgres -d postgres -Atqc "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'" | tr -d '\r'); do
    n="$(psql_in "$d" "SELECT count(*) FROM pg_namespace WHERE nspname = '$area'")" || continue
    if [[ "$n" == 1 ]]; then [[ -z "$hit" ]] || fail "more than one database holds the $area schema"; hit="$d"; fi
  done
  [[ -n "$hit" ]] || fail "no database holds the $area schema"
  rdb_name="$hit"
  echo "$hit"
}
role_login() { psql_in postgres "SELECT rolcanlogin::text FROM pg_roles WHERE rolname = '$role'" | sed 's/^true$/t/;s/^false$/f/'; }
role_count() { psql_in postgres "SELECT count(*) FROM pg_roles WHERE rolname = '$role'"; }
schema_count() { psql_in "$(rdb_db)" "SELECT count(*) FROM pg_namespace WHERE nspname = '$area'"; }
intent_rows() { psql_in "$(rdb_db)" "SELECT count(*) FROM $area.intents WHERE tenant_id = '$1'"; }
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

# mint_probe <path> <credential file> prints the HTTP status, then the body on the following lines, from a pod
# IN the cluster (the endpoint is on the internal listener only). The credential goes in on stdin.
mint_probe() {
  local path="$1" file="$2"
  k -n "$namespace" run "intent-rig-curl" --rm -i --quiet --restart=Never --image="$curl_image" --command -- sh -c \
    'read -r c; curl -s -o /tmp/b -w "%{http_code}\n" -X POST -H "X-DC-Area-Credential: $c" -H "Content-Type: application/json" -d "{\"authorities\":[\"device:read\"]}" "http://user-management.'"$namespace"'.svc:'"$um_internal_port$path"'"; cat /tmp/b' \
    <"$file" 2>/dev/null
}

# --- waits and commands -------------------------------------------------------

# wait_for <seconds> <description> <command...>: poll, bounded; a timeout is a FAIL naming what was awaited.
wait_for() {
  local secs="$1" what="$2" t=0
  shift 2
  until "$@" >/dev/null 2>&1; do
    t=$((t + 3))
    ((t <= secs)) || fail "timed out after ${secs}s waiting for $what"
    sleep 3
  done
}

automation_ready() { read -r total ready _ <<<"$(pods_ev "$area")"; [[ "${total:-0}" -ge 1 && "$total" == "$ready" ]]; }
# pods_settled_unready: every automation pod has crashed at least once or never started (the restart has had
# its effect), so the not-Ready judgement reads a state, not a clock.
pods_crashed() {
  k -n "$namespace" get pods -o json | jq -e --arg p "$area-" '
    [.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p))))] as $pods |
    ($pods | length) >= 1 and all($pods[]; any(.status.containerStatuses[]?; (.restartCount // 0) >= 1 or (.state.waiting.reason // "") == "CrashLoopBackOff" or (.state.waiting.reason // "") == "Error"))'
}
pods_stuck_creating() {
  k -n "$namespace" get pods -o json | jq -e --arg p "$area-" '
    [.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p))))] as $pods |
    ($pods | length) >= 1 and all($pods[]; (.status.phase == "Pending") and ((.status.containerStatuses // []) | all(.state.waiting.reason == "ContainerCreating" or .state.waiting.reason == "PodInitializing")))'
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

cleanup_actions() { # the number of cleanup actions a disable's own output reports
  { grep -iE -- "$action_re" <<<"$DC_OUT" | grep -viE 'nothing to do|nothing was changed' || true; } | wc -l | tr -d ' '
}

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
  ((DC_RC == 0)) || fail "enable-area exited $DC_RC: ${DC_OUT:0:400}"
  wait_for 300 "automation Ready" automation_ready
}

judge_enabled_state() { # the S1 / S4 / S5b "area is up" judgements, each its own judge
  local s ev
  for s in "${all_secrets[@]}"; do
    ev="$(secret_ev "$s")"
    green "Secret $s" j_secret_ok "$s" "$(ev_field "$ev" 1)" "$(ev_field "$ev" 2)" "$area" "$(ev_field "$ev" 3)"
  done
  green "database role" j_role_login "$role" "$(role_login)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  green "automation pods" j_pods_ready "$area" "$total" "$ready"
}

s1_enable() {
  stage_begin S1 "enable"
  [[ "$mode" == clean ]] || { note "S1 is a precondition stage; it has no control"; return; }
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
  S_UIDS="$(pod_uids "$area")|$(pod_uids user-management)"
  S_RV=()
  local s
  for s in "${all_secrets[@]}"; do S_RV+=("$(ev_field "$(secret_ev "$s")" 4)"); done
  S_GEN="$(ev_field "$(secret_ev "$rdb_secret")" 5)"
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
    expect_red N1 "the Helm revision after a second enable that had to re-apply" j_same "helm revision" "$rev" "$(helm_revision)"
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
  # A Job that fails at once (activeDeadlineSeconds) from the image automation already runs.
  local img lbl
  img="$(k -n "$namespace" get deploy "$area" -o json 2>/dev/null | jq -r '.spec.template.spec.containers[0].image // empty')"
  [[ -n "$img" ]] || img="$(cat "$state_dir/saved/area-image" 2>/dev/null || true)"
  [[ -n "$img" ]] || fail "no automation image known to build a failed hook Job from"
  mkdir -p "$state_dir/saved"; printf '%s\n' "$img" >"$state_dir/saved/area-image"
  lbl="${hook_job_labels%%=*}"
  k -n "$namespace" delete job intent-rig-failed-hook --ignore-not-found >/dev/null
  jq -n --arg img "$img" --arg lk "$lbl" --arg lv "${hook_job_labels#*=}" '{apiVersion:"batch/v1",kind:"Job",metadata:{name:"intent-rig-failed-hook",labels:{($lk):$lv}},spec:{backoffLimit:0,activeDeadlineSeconds:1,template:{metadata:{labels:{($lk):$lv}},spec:{restartPolicy:"Never",containers:[{name:"c",image:$img,command:["sleep","30"]}]}}}}' |
    k -n "$namespace" apply -f - >/dev/null
  wait_for 60 "the planted hook Job to fail" test "$(hook_jobs_left)" -ge 1
}

s3_disable() {
  stage_begin S3 "disable"
  local role_t probe
  if [[ "$mode" == control ]]; then
    # N14a: move the login's ownership away so the guard has nothing to refuse on: disable proceeds,
    # and "it must refuse" goes red. The area is then enabled again for the rest of the stage.
    psql_in "$(rdb_db)" "CREATE TABLE IF NOT EXISTS $area.$probe_table (x int); ALTER TABLE $area.$probe_table OWNER TO postgres" >/dev/null
    disable_area
    expect_red N14 "disable of a login that owns nothing is not a refusal" j_rc_nonzero "disable with the ownership guard unmet" "$DC_RC"
    ensure_enabled
    psql_in "$(rdb_db)" "DROP TABLE IF EXISTS $area.$probe_table" >/dev/null
    # N14b: a refusal is real, then the table is dropped by hand: "the table survives" goes red.
    psql_in "$(rdb_db)" "CREATE TABLE $area.$probe_table (x int); ALTER TABLE $area.$probe_table OWNER TO \"$role\"" >/dev/null
    disable_area
    green "disable refused while the login owns a table" j_rc_nonzero "disable with an owned table" "$DC_RC"
    psql_in "$(rdb_db)" "DROP TABLE $area.$probe_table" >/dev/null
    expect_red N14 "the owned table after a disable that destroyed it" j_count_eq "owned table survives" "$(probe_exists)" 1
    # N15 / N2 are planted after the real disable below.
    create_failed_hook_job
    save_credentials
    disable_area
    ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    create_failed_hook_job
    expect_red N15 "a failed hook Job left behind after disable" j_count_eq "failed hook Jobs left" "$(hook_jobs_left)" 0
    k -n "$namespace" delete job intent-rig-failed-hook --ignore-not-found >/dev/null
    jq 'del(.metadata.resourceVersion, .metadata.uid, .metadata.creationTimestamp, .metadata.managedFields)' "$state_dir/saved/mint-secret.json" | k -n "$namespace" apply -f - >/dev/null
    expect_red N2 "the mint Secret recreated after disable" j_secret_absent "$mint_secret" "$(ev_field "$(secret_ev "$mint_secret")" 1)"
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
  wait_for 300 "the automation workloads to go" test "$(workloads_left)" = 0
  green "no automation Deployment or Job" j_count_eq "automation workloads left" "$(workloads_left)" 0
  green "no failed hook Job" j_count_eq "failed hook Jobs left" "$(hook_jobs_left)" 0
  green "user-management mounts no mint-automation volume" j_no_volume "user-management spec" "$(um_volumes)" "mint-$area"
  for probe in "${all_secrets[@]}"; do
    green "Secret absent" j_secret_absent "$probe" "$(ev_field "$(secret_ev "$probe")" 1)"
  done
  role_t="$(role_count)"
  green "database role absent" j_count_eq "roles named $role" "$role_t" 0
  green "automation schema kept" j_count_eq "schemas named $area" "$(schema_count)" 1
  green "the DRAFT row kept" j_count_eq "intent rows of $tenant_a" "$(intent_rows "$tenant_a")" 1
  stage_end S3
}

# mint_probe_status <credential file> prints "status" and sets MINT_BODY.
MINT_BODY=""
mint_status() {
  local out
  out="$(mint_probe /auth/area-service-token "$1")" || out=""
  MINT_BODY="$(sed '1d' <<<"$out")"
  head -n1 <<<"$out" | tr -d '\r'
}

s3b_mint_after_disable() {
  stage_begin S3b "a mint after disable is refused and counted"
  local before after st
  if [[ "$mode" == control ]]; then
    # N3: the same probe before disable is issued, so "401" goes red. Needs the area enabled with the
    # credential saved; run against the saved credential on a freshly enabled area.
    ensure_enabled
    save_credentials
    st="$(mint_status "$state_dir/saved/mint")"
    expect_red N3 "the probe before disable is issued" j_http "mint before disable" "$st" 401
    # N4: the credential on the SHARED endpoint is 401 and counts nothing.
    before="$(um_mint_counter other bad_credential)"
    mint_probe /auth/service-token "$state_dir/saved/mint" >/dev/null || true
    after="$(um_mint_counter other bad_credential)"
    expect_red N4 "the shared endpoint refuses without moving the counter" j_counter_delta "bad_credential{area=other}" "$before" "$after" 1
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
    # N5: the role is recreated by hand between the two runs, so the second run must drop it.
    psql_in postgres "CREATE ROLE \"$role\" LOGIN" >/dev/null
    disable_area
    expect_red N5 "a second disable that had to drop a role" j_count_eq "cleanup actions of the second disable" "$(cleanup_actions)" 0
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
      expect_red "$id" "the $which credential restored from the saved Secret" j_differs "$which credential" "$(saved_digest "$which")" "$(secret_digest "$name" "$key")"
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
  wait_for 300 "tenant $t's intents to be purged" test "$(intent_rows "$t")" = 0
}

s4b_purge_while_disabled() {
  stage_begin S4b "a tenant purge reaches a disabled area's schema"
  # Tenant B and the decoy C each get an intent while the area is up; tenant A keeps its DRAFT.
  local a_rows
  create_draft "$tenant_b" "intent-rig-b"
  create_draft "$tenant_c" "intent-rig-c"
  disable_area
  ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
  a_rows="$(intent_rows "$tenant_a")"
  if [[ "$mode" == control ]]; then
    # N7: a third tenant is purged instead of B, so B's rows remain.
    purge_tenant "$tenant_c"
    expect_red N7 "tenant B's rows after the wrong tenant was purged" j_count_eq "intent rows of $tenant_b" "$(intent_rows "$tenant_b")" 0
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

restart_area() { k -n "$namespace" rollout restart "deploy/$area" >/dev/null; }

end_role_sessions_and_drop() {
  psql_in postgres "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE usename = '$role'" >/dev/null
  psql_in "$(rdb_db)" "DROP OWNED BY \"$role\"" >/dev/null
  psql_in postgres "DROP ROLE \"$role\"" >/dev/null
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
    expect_red N9 "the pods after dcctl upgrade" j_pods_unready "automation pods not Ready" "$total" "$ready" "$(pod_words "$area")" "$role"
    return
  fi
  green "no automation pod is Ready and the output names the login (R1)" j_pods_unready "automation pods" "$total" "$ready" "$words" "$role"
  upgrade_instance
  green "dcctl upgrade" j_rc "dcctl upgrade" "$DC_RC" 0
  wait_for 300 "automation Ready after upgrade" automation_ready
  green "the login is back" j_role_login "$role" "$(role_login)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  green "automation pods Ready again" j_pods_ready "$area" "$total" "$ready"
  stage_end S5a
}

judge_repaired() { # R2a-d, R2e, R3, R4a, R4b each their own judge
  local s ev st
  for s in "${all_secrets[@]}"; do
    ev="$(secret_ev "$s")"
    green "R2 Secret $s" j_secret_ok "$s" "$(ev_field "$ev" 1)" "$(ev_field "$ev" 2)" "$area" "$(ev_field "$ev" 3)"
  done
  green "R2e database role" j_role_login "$role" "$(role_login)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  green "R3 area Ready" j_pods_ready "$area" "$total" "$ready"
  green "R4a the DRAFT row" j_same "draft digest" "$(cat "$state_dir/saved/draft-digest")" "$(draft_digest "$tenant_a" intent-rig-draft)"
  mkdir -p "$state_dir/saved"
  k -n "$namespace" get secret "$mint_secret" -o json | jq -r --arg key "$mint_key" '.data[$key] // empty' | base64 -d >"$state_dir/saved/mint-now"
  st="$(mint_status "$state_dir/saved/mint-now")"
  green "R4b a mint returns a token" j_token "mint" "$st" "$MINT_BODY"
}

s5b_secrets_lost() {
  stage_begin S5b "restore: the Secrets lost"
  local total started events s i ev
  for s in "${all_secrets[@]}"; do k -n "$namespace" delete secret "$s" --ignore-not-found >/dev/null; done
  end_role_sessions_and_drop
  restart_area
  wait_for 240 "the restarted pods to be stuck on the missing Secrets" pods_stuck_creating
  read -r total _ started <<<"$(pods_ev "$area")"
  events="$(pod_events "$area")"
  if [[ "$mode" == control ]]; then
    # N8: judge R2-R4 BEFORE the upgrade; each goes red on its own.
    for s in "${all_secrets[@]}"; do
      ev="$(secret_ev "$s")"
      expect_red N8 "R2 $s before the upgrade" j_secret_ok "$s" "$(ev_field "$ev" 1)" "$(ev_field "$ev" 2)" "$area" "$(ev_field "$ev" 3)"
    done
    expect_red N8 "R2e role before the upgrade" j_role_login "$role" "$(role_login)"
    read -r total ready _ <<<"$(pods_ev "$area")"
    expect_red N8 "R3 area Ready before the upgrade" j_pods_ready "$area" "$total" "$ready"
    expect_red N8 "R4a the DRAFT row before the upgrade (the area cannot answer)" j_same "draft digest" "$(cat "$state_dir/saved/draft-digest")" "$(draft_digest "$tenant_a" intent-rig-draft)"
    expect_red N8 "R4b a mint before the upgrade (no credential to present)" j_token "mint" "" ""
    upgrade_instance
    ((DC_RC == 0)) || fail "dcctl upgrade exited $DC_RC: ${DC_OUT:0:400}"
    wait_for 300 "automation Ready after upgrade" automation_ready
    # N8b: after the upgrade, delete exactly one Secret, rotating through the four: only that Secret's judge
    # goes red, and the stage is red with it (a compound judge must never absorb it).
    i=0
    for s in "${all_secrets[@]}"; do
      k -n "$namespace" delete secret "$s" --ignore-not-found >/dev/null
      local other bad=0
      for other in "${all_secrets[@]}"; do
        ev="$(secret_ev "$other")"
        if [[ "$other" == "$s" ]]; then
          expect_red N8b "only $s is red after deleting exactly it" j_secret_ok "$other" "$(ev_field "$ev" 1)" "$(ev_field "$ev" 2)" "$area" "$(ev_field "$ev" 3)"
        else
          j_secret_ok "$other" "$(ev_field "$ev" 1)" "$(ev_field "$ev" 2)" "$area" "$(ev_field "$ev" 3)" >/dev/null || bad=1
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

# S6 and S7 await IL-4b (a SHADOW intent that publishes) and IL-5 (a ticking evaluator). They are written
# as named skips so that a run cannot read them as green; `verdict` lists them, and
# DC_INTENT_RIG_REQUIRE_ALL=1 turns the skip into a failure. The judges they will use are already
# registered and selftested (j_same, j_count_eq, j_count_ge).
s6_retire_leaves_devices() {
  stage_begin S6 "retire leaves devices alone"
  note "SKIPPED BY NAME: awaits IL-4b (publish needs the device-management seam) and IL-5 (evaluations must land)"
  mark "skip-S6"
}
s7_disabled_does_not_tick() {
  stage_begin S7 "a disabled area does not tick"
  note "SKIPPED BY NAME: awaits IL-4b and IL-5 (nothing ticks on main)"
  mark "skip-S7"
}

# ---------------------------------------------------------------------------
# run / control / verdict
# ---------------------------------------------------------------------------

mode=clean
draft_before=""

prepare_session() {
  need kubectl; need jq; need curl; need openssl; need sha256sum
  [[ -x "$dcctl" ]] || fail "no dcctl at $dcctl: run 'up' first"
  k get ns "$namespace" >/dev/null 2>&1 || fail "instance $instance is not on $cluster: run 'up' first"
  load_ingress_ca
  admin_login
  mkdir -p "$marks" "$state_dir/saved"
}

cmd_run() {
  prepare_session
  mode=clean
  local s
  for s in "${STAGES[@]}"; do clear_marks "stage-$s" "skip-$s"; done
  s1_enable; s2_second_enable; s3_disable; s3b_mint_after_disable; s3c_disable_twice
  s4_reenable; s4b_purge_while_disabled; s5a_role_lost; s5b_secrets_lost
  s6_retire_leaves_devices; s7_disabled_does_not_tick
  say "RUN COMPLETE: every clean judge was green. 'control' must now show each one can fail, then 'verdict'."
}

cmd_control() {
  prepare_session
  mode=control
  local n
  for n in $(printf '%s ' "${STAGE_CONTROLS[@]}"); do clear_marks "control-$n"; done
  ensure_enabled
  save_credentials
  s2_second_enable
  s3_disable
  s3b_mint_after_disable
  s3c_disable_twice
  s4_reenable
  ensure_enabled
  s4b_purge_while_disabled
  ensure_enabled
  s5a_role_lost
  s5b_secrets_lost
  say "CONTROL COMPLETE: every planted defect turned its judge red."
}

cmd_verdict() {
  local s c passed="" reds="" skipped=""
  for s in "${STAGES[@]}"; do
    if marked "stage-$s"; then passed+=" $s"; fi
    if marked "skip-$s"; then skipped+=" $s"; fi
    for c in ${STAGE_CONTROLS[$s]}; do if marked "control-$c"; then reds+=" $c"; fi; done
  done
  say "VERDICT"
  for s in "${STAGES[@]}"; do
    printf '    %-4s %-8s controls: %s\n' "$s" "$({ marked "stage-$s" && echo pass; } || { marked "skip-$s" && echo SKIPPED; } || echo -)" "${STAGE_CONTROLS[$s]:-none}"
  done
  green "the rig's own verdict" j_verdict "$passed" "$reds" "$skipped" "$require_all"
}

case "${1:-}" in
up) cmd_up ;;
run) cmd_run ;;
control) cmd_control ;;
verdict) cmd_verdict ;;
down) cmd_down ;;
all)
  cmd_up
  cmd_run
  cmd_control
  cmd_verdict
  ;;
*) fail "usage: $0 up|run|control|verdict|all|down|selftest" ;;
esac
