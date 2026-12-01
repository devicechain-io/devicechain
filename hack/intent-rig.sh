#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The intent-area LIFECYCLE rig: the automation area is enabled, enabled again, disabled, disabled
# again, enabled again over its kept data, and brought back after a restore, on a real instance,
# and every claim about that is judged by the platform's own state (Secrets, the database role, pods,
# the mint endpoint's counters, the stored rows), with thirteen planted defects (N1-N9, N14, N15; N10-N13
# are reserved for S6/S7 and plant nothing yet), each of which must turn its judge red.
#
# STATUS. The judges, the tables binding stages to controls, the verdict and the per-expectation control
# marks are proven by `selftest` (no cluster). The CLUSTER STAGES HAVE NOT YET BEEN RUN: they are written
# against the contracts of slices that had not merged (see WHAT IS NOT YET BUILT), and every cluster-side
# assumption in them (flag names, label values, message shapes) is unvalidated until a first real run.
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
#     do" and its action log (IL-11a, PR #3400): S3, S3b, S3c, S4, S4b, S5. The action lines are matched
#     against the verbs in #3400's source at its head 7c5a826c4 (ACTION_RE_DEFAULT); #3400 was still being
#     fixed, so re-check the pattern when it merges. The first disable must report at least one action,
#     which shows the pattern reads the command's own output.
#   - the migration hook Job's labels (component=area-migrate, instance, area) and name
#     (`<instance>-<area>-migrate`) are taken from the chart and #3400's hook selector.
#   - the 401 + bad_credential answer for a deliberately disabled area (IL-11b): S3b.
#   - the verify-only start naming the login (IL-11c): S5a's "log names the role" judge.
#   - a SHADOW intent that publishes (IL-4b) and a ticking evaluator (IL-5): S6, S7. They skip BY NAME,
#     and `verdict` lists the skip; DC_INTENT_RIG_REQUIRE_ALL=1 turns a skip into a failure, so a skipped
#     stage can never read as a green one (until S6/S7 are built that mode can only fail: it is the
#     release-candidate mode FROM THE SLICE THAT BUILDS THEM, not before).
#
# ISOLATION. The cluster has its own kubeconfig under .run/intent-rig and every kubectl, kind and dcctl
# call names it; this rig never changes another kubeconfig's current context, never touches the shared
# `devicechain` cluster, and never runs a host-wide docker kill, stop or prune. The credentials it saves
# for its probes are throwaway, kept at mode 0600 in that directory, and never printed.
#
# Requires: kind, kubectl, docker, jq, curl, openssl, ko, `tofu` OR `terraform`, a Go toolchain. NOT RUN
# IN CI: it needs a real cluster and builds every image. Run it on dc-drill-vm or a box with the
# headroom, and on every release candidate once its cluster stages have been proven. `selftest` needs bash,
# grep, awk, base64, sha256sum and git (git only for the HEAD sha) and nothing else.

# GraphQL documents are single-quoted on purpose: their $variables are GraphQL's, not the shell's.
# shellcheck disable=SC2016
set -euo pipefail

# ---------------------------------------------------------------------------
# Output
# ---------------------------------------------------------------------------

# NOTHING this rig prints may carry a secret. scrub is the one choke point: every line the rig prints (these
# six functions), every dcctl output (redact), and the whole run log (the exec below) goes through it. It
# removes bearer headers, JWT-shaped strings, "password"/"token"/... JSON pairs, password lines, credential
# headers and any long base64-looking run (a value read from a Secret). The rig also prefers fixed summaries
# (operation, error codes) to raw response bodies: see gql.
SCRUB_RULES=(
  -e 's#([Bb]earer|[Bb]asic)[[:space:]]+[A-Za-z0-9._~+/=-]+#\1 [redacted]#g'
  -e 's#[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}#[redacted-jwt]#g'
  -e 's#("(password|passwd|pass|secret|token|accessToken|identityToken|refreshToken|credential|apiKey|api_key|authorization|privateKey)"[[:space:]]*:[[:space:]]*)"[^"]*"#\1"[redacted]"#Ig'
  -e 's#((password|passwd|pwd|token|apikey|api_key|secret)[[:space:]]*[:=][[:space:]]*)[^[:space:]",}]+#\1[redacted]#Ig'
  -e 's#((x-dc-area-credential|authorization)[[:space:]]*:[[:space:]]*).+$#\1[redacted]#Ig'
  -e 's#[A-Za-z0-9+/=]{32,}#[redacted-blob]#g'
)
scrub() { sed -u -E "${SCRUB_RULES[@]}"; }
scrub_str() { printf '%s' "$*" | scrub; }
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

# The expectations of each control, one mark each (control-<N>-<key>). `verdict` requires ALL of a control's
# expectations: a control that goes red on its first expectation and stays green on a later one is a rig
# that cannot fail. N10-N13 are reserved for S6/S7 (skipped by name) and plant nothing yet.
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
  [N10]="reserved"
  [N11]="reserved"
  [N12]="reserved"
  [N13]="reserved"
  [N14]="refuse survive"
  [N15]="hook"
)

# Every judge. `selftest` requires each to have at least one recorded pass and one recorded fail.
JUDGES=(
  j_rc j_rc_nonzero j_text_has j_same j_differs j_secret_ok j_secret_absent j_role_login j_login_works j_count_eq
  j_count_ge j_no_volume j_http j_counter_delta j_pods_ready j_pods_unready j_pods_unstarted j_token
  j_marks_current j_verdict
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

# j_secret_ok <name> <evidence> <area> <instance>: the Secret is present and carries the stamp dcctl itself
# writes (writeOwnedSecret / setAnnotations in backend/cli/bootstrap/ownedsecret.go): the annotations
# devicechain.io/managed-by=dcctl, owner-kind=instance, instance=<this instance> and a non-empty
# instance-uid, and the component label of the area. (These are ANNOTATIONS, and a Secret dcctl writes has
# no ownerReference.) The evidence is secret_ev's line: exists|component|managed-by|owner-kind|instance|uid|...
j_secret_ok() {
  local exists comp managed kind inst uid
  IFS='|' read -r exists comp managed kind inst uid _ <<<"${2:-}" || true
  [[ "$exists" == 1 ]] || { echo "Secret $1: absent"; return 1; }
  [[ -n "${3:-}" && "$comp" == "$3" ]] || { echo "Secret $1: component label '$comp' is not '${3:-}'"; return 1; }
  [[ "$managed" == dcctl ]] || { echo "Secret $1: managed-by is '$managed', not dcctl (not written by dcctl)"; return 1; }
  [[ "$kind" == instance ]] || { echo "Secret $1: owner-kind is '$kind', not instance"; return 1; }
  [[ -n "${4:-}" && "$inst" == "$4" ]] || { echo "Secret $1: it belongs to instance '$inst', not '${4:-}'"; return 1; }
  [[ -n "$uid" ]] || { echo "Secret $1: no instance-uid stamp"; return 1; }
  echo "Secret $1: present, component=$comp, stamped by dcctl for instance $inst"
}

# j_secret_absent <name> <exists 0|1>
j_secret_absent() {
  case "${2:-}" in
  0) echo "Secret $1: absent" ;;
  1) echo "Secret $1: still present"; return 1 ;;
  *) echo "Secret $1: existence reading '${2:-}' is neither 0 nor 1"; return 1 ;;
  esac
}

# j_role_login <role> <rolcanlogin as psql prints it: t|f|empty for no such role>: a CATALOG check only
# (pg_roles.rolcanlogin). That a login WORKS is judged by j_login_works, from a real connection.
j_role_login() {
  case "${2:-}" in
  t) echo "role $1: exists and can log in" ;;
  f) echo "role $1: exists but cannot log in"; return 1 ;;
  *) echo "role $1: does not exist"; return 1 ;;
  esac
}

# j_login_works <role> <current_user as a REAL connection with the area credential reported>: the login
# authenticated and is the role. Nothing reported is a failed login (or a probe that never connected).
j_login_works() {
  [[ -n "${2:-}" ]] || { echo "role $1: a real login with its credential did not connect"; return 1; }
  [[ "$2" == "$1" ]] || { echo "role $1: the connection reported user '$2'"; return 1; }
  echo "role $1: a real login with its credential connected"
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

# digest_b64 <base64 of a Secret value>: the first 16 hex digits of the SHA-256 of the DECODED bytes (the
# same bytes `saved_digest` hashes from the saved file). NOTHING for an absent value: the digest of empty
# input is a perfectly good-looking string, and a judge that compares it reads "a new credential".
digest_b64() {
  local out
  [[ -n "${1:-}" ]] || return 0
  out="$(printf '%s' "$1" | base64 -d | sha256sum | cut -c1-16)" || return 0
  printf '%s\n' "$out"
}

# What `dcctl disable-area` prints per cleanup action, from its source (PR #3400, head 7c5a826c4, which was
# still being fixed when this was written: re-check it when #3400 merges). The closing summary lists each
# action on its own indented line, beginning with one of these verbs (bootstrap/disablearea_cleanup.go and
# disablearea_role.go): "deleted the retained failed migration Job ...", "deleted the migration pod ...",
# "switched the database login ... to NOLOGIN", "ended N session(s) of the database login ...", "removed the
# privileges the database login ...", "dropped the database login ...", "deleted the Secrets ...". The
# headings around them ("Disabled:", "Kept:", "Enable it again with:") and the settled line ("Nothing to do:
# ... Nothing was changed.") are not actions.
ACTION_RE_DEFAULT='^[[:space:]]+(deleted the |switched the database login |ended [0-9]+ session|removed the privileges |dropped the database login )'
# gql_error_line <operation> <response json>: the FIXED summary of a GraphQL error response: the operation,
# the error codes and the scrubbed, truncated message. Never the raw body.
gql_error_line() {
  local codes msgs
  codes="$(jq -r '[.errors[] | (.extensions.code // .extensions.type // "-")] | unique | join(",")' <<<"${2:-}" 2>/dev/null || true)"
  msgs="$(jq -r '[.errors[] | (.message // "")] | join("; ")' <<<"${2:-}" 2>/dev/null | scrub | cut -c1-200 || true)"
  echo "gql ${1:-?}: error code(s) [${codes:-?}]: $msgs"
}

# count_actions <output> <regex>: the number of action lines; NOTHING when there was no output (silence is
# not evidence of zero actions).
count_actions() {
  [[ -n "${1:-}" ]] || return 0
  { grep -iE -- "${2:-$ACTION_RE_DEFAULT}" <<<"$1" | grep -viE 'nothing to do|nothing was changed' || true; } | wc -l | tr -d ' '
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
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
  local all_stages="S1 S2 S3 S3b S3c S4 S4b S5a S5b S6 S7" all_reds first_reds
  all_reds="$(tokens_for N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b N10 N11 N12 N13)"
  first_reds="$(tokens_for N1 N2 N14 N15 N3 N4 N5 N6a N6b N7 N9 N8 N8b)"
  st_pass "everything passed, every expectation red" j_verdict "$all_stages" "$all_reds" "" 0
  st_pass "S6 and S7 skipped by name" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a S5b" "$first_reds" "S6 S7" 0
  st_fail "a skip under REQUIRE_ALL" j_verdict "S1 S2 S3 S3b S3c S4 S4b S5a S5b" "$first_reds" "S6 S7" 1
  st_fail "a stage that is not awaiting was skipped" j_verdict "S1 S2 S3b S3c S4 S4b S5a S5b S6 S7" "$all_reds" "S3" 0
  st_fail "a stage did not pass" j_verdict "S1 S2 S3b S3c S4 S4b S5a S5b S6 S7" "$all_reds" "" 0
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
  # gql reports a FIXED summary, never the raw body (needs jq, which only the cluster stages otherwise use).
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

  marks="$saved_marks"
  head_sha="$saved_head"
  rm -rf "${tmp:?}"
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
  selftest_helpers
  selftest_scrub
  selftest_actions
  selftest_tables
  selftest_file
  local j total_p=0 total_f=0
  for j in "${JUDGES[@]}"; do
    total_p=$((total_p + ${SELFTEST_PASS[$j]:-0}))
    total_f=$((total_f + ${SELFTEST_FAIL[$j]:-0}))
    note "$j: ${SELFTEST_PASS[$j]:-0} recorded pass, ${SELFTEST_FAIL[$j]:-0} recorded fail"
  done
  pass "selftest: ${#JUDGES[@]} judges, $total_p recorded passes accepted, $total_f recorded fails refused; ${#CONTROL_JUDGES[@]} planted defects (13 implemented) each bound to a stage, an expectation set and a registered judge"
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
role="${instance}_${area}"
tenant_a="${DC_INTENT_RIG_TENANT:-intentrig}"
# S4b makes its own tenants B (purged) and C (the decoy of N7), unique to each walk: a purged tenant is
# gone for good, and a second walk (or `control` after `run`) must not meet the first one's leftovers.
tenant_b=""
tenant_c=""
member_role="intent-rig-role"
um_internal_port="${DC_INTENT_RIG_UM_INTERNAL_PORT:-8082}"
curl_image="${DC_INTENT_RIG_CURL_IMAGE:-curlimages/curl:8.10.1@sha256:d9b4541e214bcd85196d6e92e2753ac6d0ea699f0af5741f8c6cccbfcf00ef4b}"
require_all="${DC_INTENT_RIG_REQUIRE_ALL:-0}"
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
dcctl="$repo_root/backend/cli/build/dcctl$exe"

[[ "$cluster" != devicechain ]] || { echo "refusing: DC_INTENT_RIG_CLUSTER=devicechain is the shared developer cluster" >&2; exit 2; }
[[ "$instance" =~ ^[a-z0-9]([a-z0-9-]*[a-z0-9])?$ ]] || fail "DC_INTENT_RIG_INSTANCE must be a DNS label, got '$instance'"

winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
umask 077
mkdir -p "$state_dir"
kubeconfig="$(winpath "$state_dir/kubeconfig")"
export KUBECONFIG="$kubeconfig"

run_log="$state_dir/run-$(date -u +%Y%m%dT%H%M%SZ).log"
exec > >(scrub | tee -a "$run_log") 2>&1

rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-intent-rig.XXXXXX")"
rig_cmd="${1:-?}"
cleanup() {
  local rc=$?
  # A control run that did not finish leaves NO control mark behind: a partial set must never read as a pass.
  if ((rc != 0 && control_started == 1)); then clear_control_marks; fi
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
  rm -f "${state_dir:?}/kubeconfig" "${state_dir:?}/image-tag" "${state_dir:?}"/member-* "${state_dir:?}"/tenant-*.done
}

# ---------------------------------------------------------------------------
# The platform's APIs
# ---------------------------------------------------------------------------

api="https://$host:$https_port"
um="$api/api/user-management"
auto="$api/api/automation"
ingress_ca=""
admin_token=""
tenant_token=""

curl_revoke=()
[[ "$(curl -V 2>/dev/null)" != *[Ss]channel* ]] || curl_revoke=(--ssl-no-revoke)
curl_api() { curl -sS "${curl_revoke[@]}" --resolve "$host:$https_port:127.0.0.1" --cacert "$(winpath "$ingress_ca")" "$@"; }

# gql <url> <token|-> <query> [variables-json] prints .data; a GraphQL error prints to stderr, returns 1.
gql() {
  local url="$1" token="$2" query="$3" vars="${4:-}" body resp auth=() op
  [[ -n "$vars" ]] || vars='{}'
  [[ "$token" == "-" ]] || auth=(-H "Authorization: Bearer $token")
  body="$(jq -n --arg q "$query" --argjson v "$vars" '{query: $q, variables: $v}')"
  resp="$(curl_api -X POST "$url" -H 'Content-Type: application/json' "${auth[@]}" --data-binary @- <<<"$body")" || true
  # What is reported is a FIXED summary: the operation, the response size, the error codes and the
  # scrubbed, truncated message. Never the raw body (a response can echo a token or a password).
  op="$(sed -nE 's/^[[:space:]]*(mutation|query)?[^{]*\{[[:space:]]*([A-Za-z_]+).*/\1 \2/p' <<<"$query")"
  read -r op <<<"$op" || true   # first line only; no pipe into head under pipefail
  if [[ -z "$resp" ]] || ! jq -e . >/dev/null 2>&1 <<<"$resp"; then
    echo "gql ${op:-?}: no GraphQL response from $url ($(printf '%s' "$resp" | wc -c | tr -d ' ') bytes)" >&2
    return 1
  fi
  if jq -e '.errors' >/dev/null 2>&1 <<<"$resp"; then
    gql_error_line "${op:-?}" "$resp" >&2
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

# gql_idem <gql args...>: like gql, but an "already exists" answer is success, so a make_tenant that died
# half-way can be run again instead of stranding the rig.
gql_idem() {
  local err rc=0
  err="$(gql "$@" 2>&1 >/dev/null)" || rc=$?
  ((rc == 0)) && return 0
  if grep -qiE 'already|exist|duplicate|conflict|unique' <<<"$err"; then note "already in place (${err:0:100})"; return 0; fi
  scrub_str "${err:0:300}" >&2; echo >&2
  return 1
}
adm_idem() { gql_idem "$um/admin/graphql" "$admin_token" "$@"; }

# make_tenant <token>: a tenant, a role holding only intent:read, intent:write and device:read, and a member
# who holds only that role. Credentials live in the state directory at 0600. Every step is idempotent and
# the member's password is saved BEFORE the identity is created, so a half-done run is simply run again.
make_tenant() {
  local t="$1" tier email="intent-rig@$1.test" pw ident tok mf="$state_dir/member-$1"
  tier="$(adm '{tenantTiers{token}}' | jq -r '.tenantTiers[0].token')"
  [[ -n "$tier" && "$tier" != null ]] || fail "the instance has no tenant tier"
  adm_idem 'mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}' \
    "$(jq -n --arg t "$t" --arg tier "$tier" '{r:{token:$t,name:"Intent rig",tierToken:$tier}}')" || fail "could not create tenant $t"
  if [[ -s "$mf" ]]; then
    pw="$(sed -n 2p "$mf")"
  else
    pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
    printf '%s\n%s\n' "$email" "$pw" >"$mf"
  fi
  adm_idem 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -n --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" || fail "could not create the member of $t"
  # The member first holds tenant-admin only to author the role; it is then left holding only the role.
  adm_idem 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:["tenant-admin"]){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t}')" || fail "could not add the membership of $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){setMembershipRoles(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" '{e:$e,t:$t,r:["tenant-admin"]}')" >/dev/null || fail "could not give the member of $t the authoring role"
  ident="$(login "$email" "$pw")"
  tok="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -n --arg i "$ident" --arg t "$t" '{i:$i,t:$t}')" | jq -r '.selectTenant.accessToken')"
  [[ -n "$tok" && "$tok" != null ]] || fail "could not enter tenant $t as its member"
  gql_idem "$um/graphql" "$tok" 'mutation($r:TenantRoleCreateRequest!){createTenantRole(request:$r){token}}' \
    "$(jq -n --arg t "$member_role" '{r:{token:$t,name:"Intent rig",authorities:["intent:read","intent:write","device:read"]}}')" ||
    fail "could not create the tenant role in $t"
  adm 'mutation($e:String!,$t:String!,$r:[String!]!){setMembershipRoles(email:$e,tenant:$t,roleTokens:$r){email}}' \
    "$(jq -n --arg e "$email" --arg t "$t" --arg r "$member_role" '{e:$e,t:$t,r:[$r]}')" >/dev/null ||
    fail "could not narrow the member of $t to the intent role"
  : >"$state_dir/tenant-$t.done"
}

setup_tenants() {
  need openssl
  load_ingress_ca
  admin_login
  say "tenant $tenant_a (the rig's); S4b makes its own run-unique tenants B and C"
  if [[ -f "$state_dir/tenant-$tenant_a.done" ]]; then note "tenant $tenant_a already set up"; return; fi
  make_tenant "$tenant_a"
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

create_draft() { # <tenant> <token>: idempotent, so a second walk meets the first one's draft and moves on
  enter "$1"
  if aq 'query($t:String!){intent(token:$t){lifecycle}}' "$(jq -n --arg t "$2" '{t:$t}')" 2>/dev/null | jq -e '.intent != null' >/dev/null 2>&1; then
    note "intent $2 already exists in $1"
    return 0
  fi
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

# secret_ev <name> prints "exists|component|managed-by|owner-kind|instance|instance-uid|resourceVersion|generation".
secret_ev() {
  local j
  j="$(k -n "$namespace" get secret "$1" --ignore-not-found -o json)" || fail "cannot read Secret $1"
  if [[ -z "$j" ]]; then echo "0|||||||"; return; fi
  jq -r '(.metadata.annotations // {}) as $a | (.metadata.labels // {}) as $l | "1|\($l["app.kubernetes.io/component"] // "")|\($a["devicechain.io/managed-by"] // "")|\($a["devicechain.io/owner-kind"] // "")|\($a["devicechain.io/instance"] // "")|\($a["devicechain.io/instance-uid"] // "")|\(.metadata.resourceVersion)|\($a["devicechain.io/rdb-login-generation"] // "")"' <<<"$j"
}
ev_field() { cut -d'|' -f"$2" <<<"$1"; }
secret_digest() { # a digest of the DECODED value of one key of a Secret, never the value; NOTHING when absent
  local v
  v="$(k -n "$namespace" get secret "$1" --ignore-not-found -o json | jq -r --arg key "$2" '(.data // {})[$key] // empty')" || return 0
  digest_b64 "$v"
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
intent_rows_zero() { [[ "$(intent_rows "$1")" == 0 ]]; }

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
# role_login_as prints current_user as seen by a REAL connection that authenticates with the area's rdb
# Secret (over TCP from the CNPG primary's own pod, the password on stdin, never in an argument or a log);
# NOTHING when the login does not work.
role_login_as() {
  local pw out
  find_pg
  pw="$(k -n "$namespace" get secret "$rdb_secret" -o json | jq -r --arg key "$rdb_key" '.data[$key] // empty' | base64 -d)" || return 0
  [[ -n "$pw" ]] || return 0
  out="$(printf '%s\n' "$pw" | k -n "$pg_ns" exec -i "$pg_primary" -c postgres -- sh -c 'read -r PGPASSWORD; export PGPASSWORD; psql -h 127.0.0.1 -U "$1" -d "$2" -Atqc "SELECT current_user"' sh "$role" "$(rdb_db)" 2>/dev/null)" || return 0
  tr -d '\r' <<<"$out"
}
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
  ((DC_RC == 0)) || fail "enable-area exited $DC_RC: ${DC_OUT:0:400}"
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
  img="$(k -n "$namespace" get deploy "$area" -o json 2>/dev/null | jq -r '.spec.template.spec.containers[0].image // empty')"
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
    ensure_enabled
    psql_in "$(rdb_db)" "DROP TABLE IF EXISTS $area.$probe_table" >/dev/null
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
  green "the DRAFT row kept" j_count_eq "intent rows of $tenant_a" "$(intent_rows "$tenant_a")" 1
  stage_end S3
}

# mint_status <credential file> [path] prints the HTTP status; the body goes to a file (a variable set inside
# the $(...) that captures the status would never reach the caller).
mint_status() {
  local out path="${2:-/auth/area-service-token}"
  out="$(mint_probe "$path" "$1")" || out=""
  sed '1d' <<<"$out" >"$rig_tmp/mint-body"
  head -n1 <<<"$out" | tr -d '\r'
}
mint_body() { cat "$rig_tmp/mint-body" 2>/dev/null || true; }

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
    disable_area
    ((DC_RC == 0)) || fail "disable-area exited $DC_RC: ${DC_OUT:0:400}"
    green "a disable with nothing to do reports zero cleanup actions" j_count_eq "cleanup actions" "$(cleanup_actions)" 0
    psql_in postgres "CREATE ROLE \"$role\" LOGIN" >/dev/null
    disable_area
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

# restart_area deletes the area's live pods. NOT `rollout restart`: the chart renders RollingUpdate with
# maxUnavailable 0 / maxSurge 1, so at replicas 1 the old pod keeps serving while the new one cannot become
# Ready, and every judge below would be reading the surviving old pod.
restart_area() {
  local pods pod
  pods="$(k -n "$namespace" get pods -o json | jq -r --arg p "$area-" '.items[] | select(.metadata.deletionTimestamp == null) | select(any(.metadata.ownerReferences[]?; .kind == "ReplicaSet" and (.name | startswith($p)))) | .metadata.name')"
  [[ -n "$pods" ]] || fail "no live automation pod to delete"
  for pod in $pods; do k -n "$namespace" delete pod "$pod" --wait=true >/dev/null; done
}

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

judge_repaired() { # R2a-d, R2e, R3, R4a, R4b each their own judge
  local s ev st
  for s in "${all_secrets[@]}"; do
    ev="$(secret_ev "$s")"
    green "R2 Secret $s" j_secret_ok "$s" "$ev" "$area" "$instance"
  done
  green "R2e database role" j_role_login "$role" "$(role_login)"
  green "R2e the login works with the recreated credential" j_login_works "$role" "$(role_login_as)"
  read -r total ready _ <<<"$(pods_ev "$area")"
  green "R3 area Ready" j_pods_ready "$area" "$total" "$ready"
  green "R4a the DRAFT row" j_same "draft digest" "$(cat "$state_dir/saved/draft-digest")" "$(draft_digest "$tenant_a" intent-rig-draft)"
  mkdir -p "$state_dir/saved"
  k -n "$namespace" get secret "$mint_secret" -o json | jq -r --arg key "$mint_key" '.data[$key] // empty' | base64 -d >"$state_dir/saved/mint-now"
  st="$(mint_status "$state_dir/saved/mint-now")"
  green "R4b a mint returns a token" j_token "mint" "$st" "$(mint_body)"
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
    local keys=(r2a r2b r2c r2d) key_i=0
    for s in "${all_secrets[@]}"; do
      ev="$(secret_ev "$s")"
      need_eq "Secret $s is absent" "$(ev_field "$ev" 1)" 0
      expect_red N8 "${keys[$key_i]}" "R2 $s before the upgrade" j_secret_ok "$s" "$ev" "$area" "$instance"
      key_i=$((key_i + 1))
    done
    need_eq "roles named $role" "$(role_count)" 0
    expect_red N8 r2e "R2e role before the upgrade" j_role_login "$role" "$(role_login)"
    read -r total ready _ <<<"$(pods_ev "$area")"
    need_num "automation pods" "$total"
    need_num "automation pods Ready" "$ready"
    ((total >= 1)) || fail "control N8: no automation pod exists to be not Ready"
    expect_red N8 r3 "R3 area Ready before the upgrade" j_pods_ready "$area" "$total" "$ready"
    enter "$tenant_a"
    expect_red N8 r4a "R4a the DRAFT row before the upgrade (the area cannot answer)" j_same "draft digest" "$(cat "$state_dir/saved/draft-digest")" "$(draft_digest "$tenant_a" intent-rig-draft)"
    st="$(mint_status "$state_dir/saved/mint")"
    need_http "the mint answer before the upgrade" "$st"
    expect_red N8 r4b "R4b a mint before the upgrade (the saved credential is not issued)" j_token "mint" "$st" "$(mint_body)"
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
  clear_control_marks
  control_started=1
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
