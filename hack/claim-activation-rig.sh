#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Run "shadow" through upgrade-rig.sh claims on its disposable kind instance.
# "selftest" needs only bash and jq. "activation" is the separate PR8 drill.
# shellcheck disable=SC2030,SC2031,SC2329 # self-test fixtures set globals in subshells on purpose and override cleanup()
set -euo pipefail
umask 077
dm="device-management"
cd_area="command-delivery"
um="user-management"
legacy_tag="${legacy_tag:-v1.18.0}"
die() { echo "claim rig: $*" >&2; exit 1; }

# Only script constants and numbers leave the rig. Compare complete blockers
# (including subjects and multiplicity) in memory, then emit only counts and known codes.
blocker_diff() {
  jq -nc --argjson expected "$1" --argjson actual "$2" '
    def public_code:
      (try .code catch null) as $c |
      ["WRITER_UNVERIFIED","WRITER_ENFORCEMENT_UNAVAILABLE","LIVE_OLD_WRITER",
       "DATABASE_GUARD_INCORRECT","DATABASE_GUARD_MISSING","PATH_OBSERVATION_MISSING",
       "CLAIM_FLOOR_STALE","COMMAND_VERDICT_STALE","POLICY_FLOOR_STALE","POLICY_UNAVAILABLE",
       "STORE_EVIDENCE_UNAVAILABLE"]
      | map(select(.==$c)) | first // "OTHER";
    if ($actual|type) != "array" then null else
      ([$expected[] | [.,1]] + [$actual[] | [.,-1]]
        | group_by(.[0]) | map({code:(.[0][0]|public_code), n:(map(.[1])|add)})) as $delta |
      {expected:($expected|length), actual:($actual|length),
       missing:[$delta[] | select(.n>0) | {code,count:.n}],
       unexpected:[$delta[] | select(.n<0) | {code,count:(-.n)}]}
    end'
}

record_phase() {
  jq -nc --arg phase "$phase" --arg scenario "$scenario" --arg service "$service" \
    --argjson seconds "$((SECONDS-phase_start))" --argjson attempts "$phase_attempts" \
    --arg gap "$gap_reason" --argjson diff "$phase_diff" --argjson observed "$observed" \
    --argjson status "$1" '{phase:$phase,wall_seconds:$seconds,writer_scenario:$scenario,
      service:$service,attempts:$attempts,evidence_gap_reason:$gap,blocker_diff:$diff,
      control_observed:$observed,exit_code:$status}' >>"$DC_CLAIMS_EVIDENCE"
}

begin_phase() {
  if [[ -n "$phase" ]]; then record_phase 0; fi
  phase="$1"; scenario="$2"; service="$3"; phase_start=$SECONDS
  phase_attempts=0; gap_reason=""; phase_diff=null; observed=false
}

finish_shadow() {
  local rc=$?
  trap '' INT TERM HUP
  trap - EXIT
  # Record the verdict before any restore, hold release or pod deletion.
  record_phase "$rc" || rc=1
  if [[ "$cleanup_ready" == true ]]; then cleanup || rc=1; fi
  if (( rc == 0 )); then
    [[ "$shadow_passed" == true ]] || die "shadow ended without a verdict"
    printf '%s\n' "${DC_CLAIMS_BINDING:?}" >"${DC_CLAIMS_MARKER:?}" || rc=1
  fi
  exit "$rc"
}

start_shadow() {
  phase=""; shadow_passed=false; cleanup_ready=false
  : >"${DC_CLAIMS_EVIDENCE:?}"
  begin_phase setup current all
  trap finish_shadow EXIT
  trap_signals
}

trap_signals() {
  trap 'exit 130' INT
  trap 'exit 143' TERM
  trap 'exit 129' HUP
}

selftest_evidence() (
  local dir
  dir="$(mktemp -d)"
  trap 'rm -rf "$dir"' EXIT
  DC_CLAIMS_EVIDENCE="$dir/phases"; DC_CLAIMS_MARKER="$dir/marker"; DC_CLAIMS_BINDING=test-run
  # Cleanup must already see the failing phase. A subject swap with equal
  # counts must be visible without either subject or any raw code leaking.
  cleanup() {
    jq -se 'last | .phase=="mixed" and .exit_code==1' "$DC_CLAIMS_EVIDENCE" >/dev/null && touch "$dir/recorded-first"
  }
  if ( start_shadow
       cleanup_ready=true
       begin_phase mixed wrong-uid "$dm"
       phase_attempts=3; gap_reason=CLAIM_STORE_UNAVAILABLE
       phase_diff="$(blocker_diff '[{"subject":"private-a","code":"private-code"}]' \
         '[{"subject":"private-b","code":"private-code"}]')"
       exit 1 ); then die "failed shadow passed"; fi
  [[ ! -e "$DC_CLAIMS_MARKER" && -e "$dir/recorded-first" ]] || die "failure marker or late evidence"
  jq -se 'length==2 and (tostring|contains("private")|not) and (.[1] |
    .phase=="mixed" and .writer_scenario=="wrong-uid" and .service=="device-management" and
    .attempts==3 and .wall_seconds>=0 and .evidence_gap_reason=="CLAIM_STORE_UNAVAILABLE" and
    .blocker_diff=={expected:1,actual:1,missing:[{code:"OTHER",count:1}],unexpected:[{code:"OTHER",count:1}]} and
    .control_observed==false and .exit_code==1)' "$DC_CLAIMS_EVIDENCE" >/dev/null || die "unsafe or incomplete evidence"
  if ( start_shadow; exit 0 ) 2>/dev/null || [[ -e "$DC_CLAIMS_MARKER" ]]; then
    die "shadow without a verdict certified success"
  fi
  if ( start_shadow; cleanup_ready=true; cleanup() { return 1; }; shadow_passed=true; exit 0 ); then
    die "failed cleanup passed"
  fi
  [[ ! -e "$DC_CLAIMS_MARKER" ]] || die "failed cleanup certified success"
  ( start_shadow; observed=true; shadow_passed=true; exit 0 )
  [[ "$(<"$DC_CLAIMS_MARKER")" == test-run ]] || die "wrong success marker"
  jq -e '.control_observed and .exit_code==0' "$DC_CLAIMS_EVIDENCE" >/dev/null || die "lost control"
  echo "Claim evidence passed: failed phase, redaction, cleanup order and success marker"
)

# Compare multisets, including subjects. A missing field, unavailable store,
# or one writer disappearing while a second appears must never count as a pass.
judge_readiness() {
  jq -e --arg tenant "$tenant" --argjson expected "$1" '
    (.errors // [] | length == 0) and
    (.data.tenantControlAdmissionReadiness |
      .tenant == $tenant and .effectiveMode == "SHADOW" and
      .active == false and .prepared == ($expected == []) and .ready == .prepared and
      (.blockers | sort_by(.area,.code,.subject)) == ($expected | sort_by(.area,.code,.subject)))' >/dev/null
}

# Every command route outside the send count blocks each tenant, and nothing this
# rig does clears one (it installs no release catalogue). Require all nine, once each and from the right area, then
# remove them so the cases judge the rest of the list. A subject names a setting
# and a count. The seeded tokens all start with "apiprobe-", so one that names a
# seeded object leaks a customer's identifier to a platform operator.
route_blockers='[["command-delivery","MARK_COMMAND_SENT"],["command-delivery","CONFIRM_COMMAND_DISPATCH"],
  ["command-delivery","HTTP_PULL"],["command-delivery","LORAWAN"],["command-delivery","LWM2M"],
  ["command-delivery","SPARKPLUG"],["update-management","OTA"],["event-sources","MQTT5"],
  ["device-management","DESIRED_CONFIGURATION"]]'
without_routes() {
  jq -ce --argjson routes "$route_blockers" '
    def route: .code | endswith("_EXCLUSION_UNPROVEN");
    select(.data.tenantControlAdmissionReadiness | .prepared == false and .ready == false and
      ([.blockers[] | select(route) | [.area,.code]] | sort) == ([$routes[] | [.[0], .[1]+"_EXCLUSION_UNPROVEN"]] | sort) and
      all(.blockers[] | select(route); (.subject | length) > 0 and (.subject | contains("apiprobe-") | not))) |
    .data.tenantControlAdmissionReadiness |= (.blockers |= map(select(route | not)) | .prepared = (.blockers == []) | .ready = .prepared)' <<<"$1" ||
    { echo "claim rig: wrong command route blockers in $1" >&2; return 1; }
}

selftest_routes() {
  local clean full rest change
  clean='{"data":{"tenantControlAdmissionReadiness":{"tenant":"east","prepared":false,"ready":false,"active":false,"effectiveMode":"SHADOW","blockers":[]}}}'
  full="$(jq -c --argjson routes "$route_blockers" '.data.tenantControlAdmissionReadiness.blockers =
    [$routes[] | {area:.[0],code:(.[1]+"_EXCLUSION_UNPROVEN"),subject:"setting: 1"}]' <<<"$clean")"
  tenant=east judge_readiness '[]' <<<"$(without_routes "$full")" || die "the nine route blockers were refused"
  rest='[{"area":"device-management","code":"ROUTE_UNRECOGNIZED","subject":"X"}]'
  tenant=east judge_readiness "$rest" <<<"$(without_routes "$(jq -c --argjson r "$rest" '.data.tenantControlAdmissionReadiness.blockers+=$r' <<<"$full")")" ||
    die "another blocker was lost with the routes"
  for change in '.blockers=[]' 'del(.blockers[0])' 'del(.blockers[8])' '.blockers+=[.blockers[0]]' '.blockers[6].area="device-management"' \
      '.blockers[1].subject=""' '.blockers[7].subject="device apiprobe-device"' '.blockers[0].code="NEW_EXCLUSION_UNPROVEN"' \
      '.prepared=true' '.ready=true'; do
    if without_routes "$(jq -c ".data.tenantControlAdmissionReadiness |= ($change)" <<<"$full")" >/dev/null 2>&1; then die "routes: $change"; fi
  done
}

selftest_overlap() {
  local tenant=east kind code expected reply
  for kind in bridge v1.18.0 relabeled wrong-uid isolated unreachable terminating; do
    [[ -z "${1:-}" || "$kind" == "$1" ]] || continue
    code=WRITER_UNVERIFIED
    case "$kind" in bridge|v1.18.0|relabeled) code=LIVE_OLD_WRITER ;; esac
    expected="$(jq -nc --arg p "$kind" --arg c "$code" \
      '[{area:"device-management",subject:$p,code:$c}]')"
    reply="$(jq -nc --argjson b "$expected" '{data:{tenantControlAdmissionReadiness:{
      tenant:"east",effectiveMode:"SHADOW",prepared:false,ready:false,active:false,blockers:$b}}}')"
    judge_readiness "$expected" <<<"$reply" || die "$kind rejected its exact blocker"
    if jq '.data.tenantControlAdmissionReadiness.blockers[0].subject="different-pod"' <<<"$reply" |
      judge_readiness "$expected"; then
      die "$kind accepted the wrong pod"
    fi
    if [[ "$kind" == v1.18.0 ]]; then selftest_bridge_writes; fi
  done
}

# One failure list for the clean effects and both controls. The receipt is
# joined to the committed generation/command ID, never merely to the device.
shadow_failures() {
  jq -ce '[
    if .success != true or .attempts != .controlAttempts or .revisionDelta != .controlDelta
       or (.attempts|type) != "number" or (.revisionDelta|type) != "number"
    then "effect" else empty end,
    if (.rows|length) != 1 or (.rows[0] |
        .mode != "SHADOW" or .action != "CONTINUE" or .baseline != "COMMITTED")
       or .rows[0].result != .result or .rows[0].reason != .reason
       or .rows[0].claim_token != .claim
    then "receipt" else empty end
  ]'
}

# A DM write whose evidence read did not finish is judged as an evidence gap.
# Every committed generation gets this judgment, not only the last one tried.
# The gap's reason is the receipt's own, one of dm_gap_reasons.
gap_sample() {
  jq -nc --argjson rows "$1" '{success:true,attempts:0,controlAttempts:0,revisionDelta:1,controlDelta:1,
    rows:$rows,result:"UNKNOWN",reason:($rows[0].reason // "WRITE_BOUNDARY_UNVERIFIED"),claim:""}'
}

# Writes tolerated while the evidence reader has no free slot (about a minute).
unavailable_budget=30

unavailable_gap() {
  jq -e 'length==1 and .[0].result=="UNKNOWN" and .[0].reason=="CLAIM_STORE_UNAVAILABLE"' <<<"$1" >/dev/null
}

# The UNKNOWN reasons a DM direct write records when its evidence read is
# missing rather than wrong: a busy evidence reader (CLAIM_STORE_UNAVAILABLE),
# a read still running at the deadline (TIMEOUT), a cancelled caller
# (BUDGET_EXHAUSTED), and the previous release's capture that did not wait
# (WRITE_BOUNDARY_UNVERIFIED). Any other UNKNOWN is a defect, never a gap. All
# are retried; CLAIM_STORE_UNAVAILABLE is never the final, judged answer.
dm_gap_reasons='["WRITE_BOUNDARY_UNVERIFIED","TIMEOUT","CLAIM_STORE_UNAVAILABLE","BUDGET_EXHAUSTED"]'
dm_gap_reason() {
  jq -er --argjson gaps "$dm_gap_reasons" 'if length==1 and .[0].result=="UNKNOWN" and (.[0].reason as $r | $gaps | index($r)) != null
    then .[0].reason else empty end' <<<"$1"
}

# The journal refuses a second readiness read inside its interval, so a retry
# after a moving path list must wait it out or it reports unavailable evidence.
readiness_gap=2
cd_evidence_missing='{"area":"command-delivery","code":"STORE_EVIDENCE_UNAVAILABLE","subject":""}'

# True when the blocker for an unobserved path is still listed: a deletion
# control run now would remove nothing, and prove nothing.
vacuous_control() {
  jq -e --argjson b "$1" 'index([$b])!=null' <<<"$2" >/dev/null
}

# True when the reply carries a *_STALE blocker the expectation does not.
stale_extra() {
  jq -e --argjson e "$1" '[.data.tenantControlAdmissionReadiness.blockers[]?
    | select(.code|endswith("_STALE")) | select(. as $b | $e | index([$b]) == null)] | length > 0' <<<"$2" >/dev/null
}

# A retry is allowed only when removing the unexpected *_STALE blockers leaves
# EXACTLY the expected multiset: stale stamps may be the only discrepancy.
stale_retry() {
  stale_extra "$1" "$2" || return 1
  jq -e --argjson e "$1" '.data.tenantControlAdmissionReadiness |=
    (.blockers |= [.[] | select((.code|endswith("_STALE")|not) or (. as $b | $e | index([$b]) != null))]
     | .prepared=($e==[]) | .ready=.prepared)' <<<"$2" |
    judge_readiness "$1"
}

# True when the reply lists this exact blocker: the planted defect was seen.
has_blocker() {
  jq -e --argjson b "$1" '.data.tenantControlAdmissionReadiness.blockers | index([$b]) != null' <<<"$2" >/dev/null
}

require_clean() {
  local failures
  failures="$(shadow_failures <<<"$1")"
  [[ "$failures" == '[]' ]] || die "$failures for $1"
}

controls() {
  local sample="$1" missing refused
  require_clean "$sample"
  missing="$(jq '.rows=[]' <<<"$sample" | shadow_failures)"
  refused="$(jq '.success=false' <<<"$sample" | shadow_failures)"
  [[ "$missing" == '["receipt"]' && "$refused" == '["effect"]' ]] ||
    die "independent controls failed: missing=$missing refused=$refused"
}

# PR8 supplies the served transitions and pause points. Judge observed facts
# separately from the driver. A recovery must preserve the stamp at every
# durable barrier and release only after both matching acknowledgements.
activation_failures() {
  jq -ce '
    . as $run |
    def stamp: [.tenant,.incarnation,.epoch,.revision];
    def positive: type=="number" and .>0 and floor==.;
    [
      if .guards != {dm:"A",cd:"A",coverage:"A"} then "guard" else empty end,
      if .oldWriteAcrossPrepare != true or .sentAcrossDrain != true or .otaAcrossDrain != true or
         .commitWhileBusy != false or .handoffWhileFenced != false or .drained != true
      then "drain" else empty end,
      [.barriers[].step] as $steps |
      if (.tenant|type!="string" or length==0) or (.incarnation|positive|not) or
         (.epoch|positive|not) or (.revision|positive|not) or
         ($steps[:3] != ["PREPARE","QUIESCE","COMMIT"] or
          ($steps[3:]|sort) != ["command-delivery","device-management"] or
          any(.barriers[]; stamp != ($run|stamp) or .recovered != true or
            (.beforeUID|type!="string" or length==0) or (.afterUID|type!="string" or length==0) or
            .beforeUID == .afterUID) or
          any(.barriers[]; .fenced != true) or .activeCount != 1 or
          .active != true or .peer == .tenant or (.peer|type!="string" or length==0) or
          .peerMode != "SHADOW" or .peerEpoch != null or (has("peerEpoch")|not))
      then "barrier" else empty end,
      if .heldBulk != "CONTROL_HOLD" or .heldCommand != "CONTROL_HOLD" or
         .missingEvidence != "DEFER" or .heldWrites != 0 or .heldHandoffs != 0
      then "admission" else empty end,
      if .legacySQLState != "DCC01" or .legacyClaims != 0 or .legacyHandoffs != 0
      then "legacy" else empty end,
      if .returnedMode != "SHADOW" or .returnedActive != false or .resumedPosts != 1 or
         .resumedHandoffs != 1 then "return" else empty end
    ]'
}

activation_controls() {
  local sample="$1" change want got
  [[ "$(activation_failures <<<"$sample")" == '[]' ]] || die "activation evidence failed"
  while read -r want change; do
    got="$(jq "$change" <<<"$sample" | activation_failures)"
    [[ "$got" == "[\"$want\"]" ]] || die "$change failed $got instead of $want"
  done <<'CASES'
guard .guards.dm="D"
barrier .barriers|=.[0:4]
barrier .barriers[3].incarnation+=1
barrier .barriers[1].afterUID=.barriers[1].beforeUID
barrier .barriers[3].fenced=false
barrier .activeCount=2
barrier .peerMode="ENFORCE"
drain .commitWhileBusy=true
drain .otaAcrossDrain=false
drain .sentAcrossDrain=false
legacy .legacySQLState=""
legacy .legacyClaims=1
legacy .legacyHandoffs=1
admission .heldBulk="POSTED"
admission .heldCommand="SENT"
admission .missingEvidence="CONTINUE"
return .resumedHandoffs=0
CASES
}

selftest_candidate() (
  local DC_CLAIMS_TARGET_REGISTRY=reg DC_CLAIMS_TARGET_TAG=rc ref=reg/device-management:rc digest
  printf -v digest '%064d' 1
  k() {
    if [[ -s "${late:-}" ]]; then : > "$late"; echo '{"items":[]}'; return; fi
    jq -n --arg ref "$ref@sha256:$digest" --arg id "containerd://sha256:$digest" '
      {items:[{metadata:{name:"rc"},spec:{containers:[{name:"device-management",image:$ref}]},
        status:{conditions:[{type:"Ready",status:"True"}],
        containerStatuses:[{name:"device-management",ready:true,imageID:$id}]}}]}'
  }
  [[ "$(candidate device-management)" == rc ]] || die "pinned candidate refused"
  if ref=reg/device-management:old candidate device-management; then die "pinned old claims writer admitted as candidate"; fi
  ref=reg/device-management:v1.18.0
  [[ "$(candidate "$dm" claim-copy=old "$ref")" == rc ]] || die "pinned bridge refused"
  if ref=reg/device-management:rc candidate "$dm" claim-copy=old reg/device-management:v1.18.0; then die "candidate stood in for bridge"; fi
  # Evidence that arrives late is waited for; a wrong image is still refused once the wait is over.
  local late; late="$(mktemp)"
  sleep() { :; }
  echo miss > "$late"; ref=reg/device-management:rc
  [[ "$(candidate_wait device-management)" == rc ]] || die "late image evidence not waited for"
  echo miss > "$late"; ref=reg/device-management:old
  if candidate_wait device-management; then die "wrong image admitted after the wait"; fi
  rm -f "$late"
)


selftest() {
  selftest_evidence
  selftest_overlap
  (
    mixed() { printf 'mixed %s\n' "$*"; }
    store_controls() { echo store; }
    [[ "$(DC_CLAIMS_PART='' shadow_phases)" == "mixed $dm $cd_area"$'\n'store ]] ||
      die "the full SHADOW drill lost a phase"
    [[ "$(DC_CLAIMS_PART="$dm" shadow_phases)" == "mixed $dm" &&
       "$(DC_CLAIMS_PART="$cd_area" shadow_phases)" == "mixed $cd_area" &&
       "$(DC_CLAIMS_PART=store shadow_phases)" == store ]] ||
      die "the queue SHADOW legs lost or duplicated a phase"
    [[ "$(mixed_kinds)" == "v1.18.0 relabeled v1.15.0 v1.16.0 $(DC_CLAIMS_OLD_WRITERS=0 mixed_kinds)" ]] ||
      die "leaving out the old writers changed another overlap case"
    if ( DC_CLAIMS_OLD_WRITERS=no mixed_kinds ) 2>/dev/null; then die "an unknown old-writer setting passed"; fi
    if ( DC_CLAIMS_PART=unknown shadow_phases ) 2>/dev/null; then
      die "an unknown SHADOW leg passed"
    fi
  )
  local tenant=east clean blocked extra sample change
  local actual
  actual="$(expected_writers dci-test-config <<'PODS'
{"items":[
  {"metadata":{"name":"new","labels":{"devicechain.io/functional-area":"device-management"}},
   "spec":{"containers":[{"env":[{"name":"DC_RDB_USER","valueFrom":{"secretKeyRef":{"name":"dm-login"}}}]}]}},
  {"metadata":{"name":"copy"},"spec":{"containers":[{"envFrom":[{"secretRef":{"name":"dm-login"}}]}]}},
  {"metadata":{"name":"shared"},"spec":{"volumes":[{"secret":{"secretName":"dci-test-config-mount-0123456789abcdef"}}]}},
  {"metadata":{"name":"direct"},"spec":{"volumes":[{"projected":{"sources":[{"secret":{"name":"dci-test-config"}}]}}]}},
  {"metadata":{"name":"other"},"spec":{"containers":[{}]}}
]}
PODS
)"
  jq -e '[.[]|[.area,.subject,.code]]|sort == ([
    ["device-management","new","OWNER"],
    ["device-management","copy","WRITER_UNVERIFIED"],
    ["device-management","shared","WRITER_UNVERIFIED"],
    ["command-delivery","shared","WRITER_UNVERIFIED"],
    ["device-management","direct","WRITER_UNVERIFIED"],
    ["command-delivery","direct","WRITER_UNVERIFIED"]]|sort)' <<<"$actual" >/dev/null || die "writer census"
  jq -e --argjson all "$actual" '. == [$all[]|select(.subject!="new")] and length==5' \
    <<<"$(blocking <<<"$actual")" >/dev/null || die "an owner's own pod counts as a blocker"
  clean='{"data":{"tenantControlAdmissionReadiness":{"tenant":"east","prepared":true,"ready":true,"active":false,"effectiveMode":"SHADOW","blockers":[]}}}'
  judge_readiness '[]' <<<"$clean" || die "clean readiness"
  extra='[{"area":"device-management","code":"LIVE_OLD_WRITER","subject":"old-dm"}]'
  blocked="$(jq --argjson b "$extra" '.data.tenantControlAdmissionReadiness |= (.prepared=false | .ready=false | .blockers=$b)' <<<"$clean")"
  judge_readiness "$extra" <<<"$blocked" || die "blocked readiness"
  for change in '.active=true' '.prepared=true' '.blockers=[]' '.blockers+=.blockers' \
      '.blockers[0].subject="other"' '.blockers[0].code="WRITER_UNVERIFIED"' '.blockers[0].area="command-delivery"'; do
    if jq ".data.tenantControlAdmissionReadiness |= ($change)" <<<"$blocked" | judge_readiness "$extra"; then die "$change"; fi
  done
  # Losing the guard alone, or substituting unavailable evidence, must stay red.
  local guard='{"area":"device-management","code":"DATABASE_GUARD_INCORRECT","subject":""}'
  if judge_readiness "$(jq -c --argjson g "$guard" '.+[$g]' <<<"$extra")" <<<"$blocked"; then die "missing guard blocker accepted"; fi
  (
    local tmp=. admin_url=fixture diagnostics
    blocked="$(jq -c '.data.tenantControlAdmissionReadiness.blockers=[{area:"device-management",code:"STORE_EVIDENCE_UNAVAILABLE",subject:""}]' <<<"$blocked")"
    curl() {
      cat >/dev/null
      jq -c --argjson routes "$route_blockers" '.data.tenantControlAdmissionReadiness.blockers +=
        [$routes[] | {area:.[0],code:(.[1]+"_EXCLUSION_UNPROVEN"),subject:"setting: 1"}]' <<<"$blocked"
    }
    k() { echo '{"stage":"floor","readiness_error":"command_evidence_busy","detail":"private"}'; }
    diagnostics="$(readiness 2>&1 >/dev/null)"
    [[ "$diagnostics" == *command_evidence_busy* && "$diagnostics" != *private* ]] || die "missing or unsafe readiness diagnostic"
    [[ "$(readiness 2>/dev/null)" == "$blocked" ]] || die "diagnostic changed readiness"
    if ( curl() { cat >/dev/null; echo "$blocked"; }; readiness >/dev/null 2>&1 ); then die "a reply without the route blockers was accepted"; fi
    if judge_readiness "[$guard]" <<<"$blocked"; then die "unavailable evidence accepted"; fi
    if stale_retry "[$guard]" "$blocked"; then die "unavailable evidence retried"; fi
  )
  sample='{"success":true,"attempts":0,"controlAttempts":0,"revisionDelta":1,"controlDelta":1,
    "result":"WOULD_REFUSE","reason":"CONTROL_HOLD","claim":"hold",
    "rows":[{"mode":"SHADOW","action":"CONTINUE","baseline":"COMMITTED","result":"WOULD_REFUSE","reason":"CONTROL_HOLD","claim_token":"hold"}]}'
  controls "$sample"
  for change in '.attempts+=1' '.revisionDelta=0' '.rows[0].action="REFUSE"' '.rows[0].mode="ENFORCE"' \
      '.rows[0].result="ADMITTED"' '.rows[0].claim_token="other"' '.rows+=.rows'; do
    [[ "$(jq "$change" <<<"$sample" | shadow_failures)" != '[]' ]] || die "$change"
  done
  sample="$(jq -nc '
    {tenant:"east",incarnation:3,epoch:17,revision:7} as $id |
    $id + {guards:{dm:"A",cd:"A",coverage:"A"},oldWriteAcrossPrepare:true,sentAcrossDrain:true,
      otaAcrossDrain:true,commitWhileBusy:false,handoffWhileFenced:false,drained:true,
      barriers:(["PREPARE","QUIESCE","COMMIT","device-management","command-delivery"] |
        map($id + {step:.,beforeUID:"a",afterUID:"b",recovered:true,fenced:true})),
      activeCount:1,active:true,peer:"west",peerMode:"SHADOW",peerEpoch:null,
      heldBulk:"CONTROL_HOLD",heldCommand:"CONTROL_HOLD",missingEvidence:"DEFER",heldWrites:0,heldHandoffs:0,
      legacySQLState:"DCC01",legacyClaims:0,legacyHandoffs:0,returnedMode:"SHADOW",returnedActive:false,
      resumedPosts:1,resumedHandoffs:1}')"
  activation_controls "$sample"
  [[ "$(jq '.barriers[-1].fenced=false' <<<"$sample" | activation_failures)" == '["barrier"]' ]] ||
    die "release before the second owner ACK passed"
  # A stale path list is replaced, not merged: writers stay, paths come from the journals.
  [[ "$(with_paths '[{"area":"a","code":"LIVE_OLD_WRITER","subject":"p"},{"area":"a","code":"PATH_OBSERVATION_MISSING","subject":"old"}]'       '[{"area":"a","code":"PATH_OBSERVATION_MISSING","subject":"new"}]')" ==     '[{"area":"a","code":"LIVE_OLD_WRITER","subject":"p"},{"area":"a","code":"PATH_OBSERVATION_MISSING","subject":"new"}]' ]] ||
    die "with_paths kept a stale path or dropped a writer"
  # A briefly unavailable claim store is a retried gap too; an unrelated reason is not.
  dm_gap_reason '[{"result":"UNKNOWN","reason":"CLAIM_STORE_UNAVAILABLE"}]' >/dev/null || die "an unavailable claim store was not retried"
  dm_gap_reason '[{"result":"UNKNOWN","reason":"WRITE_BOUNDARY_UNVERIFIED"}]' >/dev/null || die "a lost prefetch race was not retried"
  unavailable_gap '[{"result":"UNKNOWN","reason":"CLAIM_STORE_UNAVAILABLE"}]' || die "a busy evidence reader was not recognised"
  ! unavailable_gap '[{"result":"UNKNOWN","reason":"WRITE_BOUNDARY_UNVERIFIED"}]' || die "a lost prefetch race was called a busy reader"
  (( unavailable_budget >= 20 )) || die "the evidence-reader wait is shorter than the reads it waits for"
  [[ "$(declare -f write_effect)" == *'unavailable_gap "$rows"'* && "$(declare -f write_effect)" == *'try=$((try-1))'* ]] ||
    die "write_effect does not wait for a busy evidence reader"
  ! dm_gap_reason '[{"result":"ADMITTED","reason":"NONE"}]' >/dev/null || die "a decided receipt was retried"
  ! dm_gap_reason '[{"result":"UNKNOWN","reason":"POLICY_UNAVAILABLE"}]' >/dev/null || die "an unrelated gap was retried"
  [[ "$(shadow_failures <<<"$(gap_sample '[{"mode":"SHADOW","action":"CONTINUE","baseline":"COMMITTED","result":"UNKNOWN","reason":"CLAIM_STORE_UNAVAILABLE","claim_token":""}]')")" == '[]' ]] ||
    die "a clean store-unavailable gap was refused"
  # A retried DM write is judged as a gap before it is forgotten.
  sample="$(gap_sample '[{"mode":"SHADOW","action":"CONTINUE","baseline":"COMMITTED","result":"UNKNOWN","reason":"WRITE_BOUNDARY_UNVERIFIED","claim_token":""}]')"
  [[ "$(shadow_failures <<<"$sample")" == '[]' ]] || die "a clean gap receipt was refused"
  for change in '.baseline="CHECKED"' '.mode="ENFORCE"' '.action="REFUSE"' '.claim_token="hold"'; do
    [[ "$(gap_sample "$(jq -c "[.rows[0] | $change]" <<<"$sample")" | shadow_failures)" != '[]' ]] ||
      die "a gap receipt with $change was accepted"
  done
  # Only a missing evidence read is a gap; a wrong one is a defect.
  for reason in WRITE_BOUNDARY_UNVERIFIED TIMEOUT CLAIM_STORE_UNAVAILABLE BUDGET_EXHAUSTED; do
    [[ "$(dm_gap_reason "[{\"result\":\"UNKNOWN\",\"reason\":\"$reason\"}]")" == "$reason" ]] ||
      die "a $reason gap was not recognised"
    [[ "$(gap_sample "$(jq -c ".rows[0].reason=\"$reason\" | .rows" <<<"$sample")" | shadow_failures)" == '[]' ]] ||
      die "a clean $reason gap receipt was refused"
  done
  for row in '{"result":"UNKNOWN","reason":"INVALID_EVIDENCE"}' '{"result":"UNKNOWN","reason":"READER_PANIC"}' '{"result":"ADMITTED","reason":"NONE"}'; do
    [[ -z "$(dm_gap_reason "[$row]" || true)" ]] || die "$row was taken for an evidence gap"
  done
  # A deletion control over an unobserved path is vacuous and must not pass.
  extra='{"area":"device-management","code":"PATH_OBSERVATION_MISSING","subject":"shared_attribute"}'
  vacuous_control "$extra" "[$extra]" || die "an unobserved path was not called vacuous"
  ! vacuous_control "$extra" '[]' || die "an observed path was called vacuous"
  # A transient stale stamp is retried; any other difference is not.
  clean='{"data":{"tenantControlAdmissionReadiness":{"blockers":[{"area":"a","code":"COMMAND_VERDICT_STALE","subject":""}]}}}'
  stale_extra '[]' "$clean" || die "a stale extra blocker was not recognised"
  ! stale_extra '[{"area":"a","code":"COMMAND_VERDICT_STALE","subject":""}]' "$clean" || die "an expected stale blocker was retried"
  ! stale_extra '[]' '{"data":{"tenantControlAdmissionReadiness":{"blockers":[{"area":"a","code":"LIVE_OLD_WRITER","subject":"p"}]}}}' ||
    die "a non-stale blocker was retried"
  # A stale blocker never excuses another discrepancy: a missing writer plus a stale stamp is not retried.
  clean='{"data":{"tenantControlAdmissionReadiness":{"tenant":"east","effectiveMode":"SHADOW","active":false,"prepared":false,"ready":false,
    "blockers":[{"area":"a","code":"COMMAND_VERDICT_STALE","subject":""}]}}}'
  tenant=east
  stale_retry '[]' "$clean" || die "a lone stale blocker was not retried"
  ! stale_retry '[{"area":"a","code":"LIVE_OLD_WRITER","subject":"p"}]' "$clean" || die "a missing writer was hidden by a stale blocker"
  ! stale_retry '[{"area":"a","code":"LIVE_OLD_WRITER","subject":"p"}]'     "$(jq '.data.tenantControlAdmissionReadiness.blockers+=[{"area":"a","code":"LIVE_OLD_WRITER","subject":"q"}]' <<<"$clean")" ||
    die "a wrong writer subject was hidden by a stale blocker"
  # The planted blocker must be in the accepted reply, whatever the path list says by then.
  extra='{"area":"device-management","code":"PATH_OBSERVATION_MISSING","subject":"shared_attribute"}'
  has_blocker "$extra" "$(jq --argjson b "$extra" '.data.tenantControlAdmissionReadiness.blockers=[$b]' <<<"$clean")" || die "a planted blocker was not found"
  ! has_blocker "$extra" "$(jq '.data.tenantControlAdmissionReadiness.blockers=[]' <<<"$clean")" || die "a repaired path passed as the planted blocker"
  [[ "$(declare -f defect)" == *'probe "$expected" "$blocker"'* ]] || die "a planted defect is not required in the accepted reply"
  # A terminating writer is refreshed BEFORE its deletion, and nothing slow runs between the delete and the census.
  local body
  body="$(declare -f mixed)"
  body="${body#*terminating\)}"
  body="${body%%;;*}"
  [[ "$body" == *'write_effect'*'wait_policy'*'terminate_copy'* && "$body" != *'terminate_copy'*'write_effect'* ]] ||
    die "the terminating writer is not refreshed before its deletion"
  # The retry must wait out the readiness interval (the journal's is one second).
  (( readiness_gap > 1 )) || die "readiness retries are not spaced"
  [[ "$(declare -f probe)" == *'sleep "$readiness_gap"'* ]] || die "probe retries without waiting"
  selftest_routes
  selftest_cd
  selftest_policy
  selftest_readiness_recovery
  selftest_stale
  echo "Claim rig judges passed (fixtures only)"
}

# Drive the same pod-specific requests, winner reads, and rolled-back plant
# as mixed(). A candidate verdict or an ineffective deletion must fail.
selftest_bridge_writes() (
  local tenant=east device=7 run=r sequence=0 phase_attempts=0 hold=h dm_db=dm cd_db=cd cd_url=current
  local dm_decided=0 control_delta=1 control_attempts=0 area outcome got rc expected reply
  request() {
    [[ "$1" == old ]] || die "wrong pod"
    if [[ "$area" == "$dm" ]]; then
      jq -e '.variables.r.value=="r-1"' >/dev/null || die "wrong value"
      echo '{"setEntityAttribute":{"attrKey":"apiprobe-config-mode"}}'
    else
      jq -e '.variables.r.token=="r-1"' >/dev/null || die "wrong batch"
      echo '{"createCommandBatch":{"batch":{"accepted":1}}}'
    fi
  }
  sql() {
    local row="" action=CONTINUE
    if [[ "$area" == "$dm" ]]; then
      case "$2" in
        *device_configuration_revisions*) if [[ -z "${prior:-}" ]]; then echo 8; else echo 9; fi; return ;;
        *entity_attribute_generations*) [[ "$2" == *"a.value='r-1'"* ]] || die "wrong value"; echo 9; return ;;
        *attribute/7/SHARED/9*) row='"result":"ADMITTED","reason":"NONE","claim_token":""' ;;
        *) die "wrong generation" ;;
      esac
    else
      [[ "$2" == *"b.token='r-1'"* ]] || die "wrong batch"
      if [[ "$2" == *delivery_attempts* ]]; then echo 0; return; fi
      [[ "$2" == *"j.attempt=c.id"* && "$2" == *"j.kind='BULK'"* ]] || die "wrong enqueue"
      row='"result":"WOULD_REFUSE","reason":"CONTROL_HOLD","claim_token":"h"'
    fi
    if [[ "$outcome" == refused ]]; then action=REFUSE; fi
    if [[ "$2" == *DELETE* ]]; then
      [[ "$2" == *ROLLBACK* ]] || die "missing rollback"
      printf P >&2
      if [[ "$outcome" != survived ]]; then printf '1\n[]\n'; return; fi
    fi
    echo '[{"mode":"SHADOW","action":"'"$action"'","baseline":"COMMITTED",'"$row"'}]'
  }
  for area in "$dm" "$cd_area"; do
    expected="$(jq -nc --arg a "$area" '[{area:$a,subject:"old",code:"WRITER_ENFORCEMENT_UNAVAILABLE"}]' |
      mixed_additions "$area" old v1.18.0 | jq -c --arg a "$area" '.+[{area:$a,subject:"new",code:"WRITER_ENFORCEMENT_UNAVAILABLE"}]')"
    reply="$(jq -nc --arg a "$area" '{data:{tenantControlAdmissionReadiness:{tenant:"east",effectiveMode:"SHADOW",
      active:false,ready:false,prepared:false,blockers:[{area:$a,subject:"old",code:"LIVE_OLD_WRITER"},
      {area:$a,subject:"new",code:"WRITER_ENFORCEMENT_UNAVAILABLE"}]}}}')"
    judge_readiness "$expected" <<<"$reply" || die "bridge $area refused"
    if jq '.data.tenantControlAdmissionReadiness.blockers[0].code="WRITER_ENFORCEMENT_UNAVAILABLE"' <<<"$reply" |
      judge_readiness "$expected"; then die "bridge $area accepted a protocol-2 blocker"; fi
    for outcome in clean refused survived; do
      rc=0
      got="$(write_effect "$area" old v1.18.0 2>&1 >/dev/null)" || rc=$?
      case "$outcome:$rc:$got" in
        clean:0:P|refused:1:'claim rig: ["receipt"] for '*|survived:1:"Pclaim rig: $area winner deletion did not take") ;;
        *) die "bridge $area $outcome: $rc:$got" ;;
      esac
    done
  done
)

# Exercise the real enqueue loop. Record each submitted token on stderr so
# even a failure followed by a successful retry cannot hide a bad decision.
selftest_cd() (
  local run=r sequence=0 phase_attempts=0 hold=h cd_db=cd cd_url=endpoint planted=true
  local control_attempts=0 unavailable_budget=1 outcome rc got want
  request() {
    jq -jr '.variables.r.token' >&2
    echo '{"createCommandBatch":{"batch":{"accepted":1}}}'
  }
  sleep() { [[ "$1" == 2 || ( "$outcome" == missing && "$1" == .3 ) ]] || die "wrong retry wait"; }
  sql() {
    [[ "$1" == cd && "$2" == *"b.token='r-$sequence'"* ]] || die "wrong command"
    if [[ "$2" == *delivery_attempts* ]]; then
      if [[ "$outcome" == attempts ]]; then echo 1; else echo 0; fi
      return
    fi
    [[ "$2" == *"j.effect_id=c.token AND j.attempt=c.id"* ]] || die "wrong receipt"
    local row='"result":"UNKNOWN","reason":"CLAIM_STORE_UNAVAILABLE","claim_token":""'
    case "$outcome:$sequence" in
      missing:*) return 0 ;;
      wrong:*|wrong_final:2) row='"result":"ADMITTED","reason":"NONE","claim_token":""' ;;
      timeout:*) row='"result":"UNKNOWN","reason":"TIMEOUT","claim_token":""' ;;
      token:*) row='"result":"UNKNOWN","reason":"CLAIM_STORE_UNAVAILABLE","claim_token":"h"' ;;
      clean:*|busy:2) row='"result":"WOULD_REFUSE","reason":"CONTROL_HOLD","claim_token":"h"' ;;
    esac
    echo '[{"mode":"SHADOW","action":"CONTINUE","baseline":"COMMITTED",'"$row"'}]'
  }
  for outcome in clean busy stuck wrong wrong_final timeout token attempts missing; do
    rc=0
    got="$(write_effect "$cd_area" "$cd_url" 2>&1 >/dev/null)" || rc=$?
    case "$outcome" in
      missing) want='1:r-1claim rig: no winning receipt for r-1' ;;
      clean) want='0:r-1' ;;
      busy) want='0:r-1r-2' ;;
      stuck) want='1:r-1r-2claim rig: the claim store stayed unavailable for r-2 (2 writes)' ;;
      wrong_final) want='1:r-1r-2claim rig: ["receipt"]' ;;
      attempts) want='1:r-1claim rig: ["effect"]' ;;
      *) want='1:r-1claim rig: ["receipt"]' ;;
    esac
    [[ "${rc}:${got%% for \{*}" == "$want" ]] || die "CD $outcome: expected $want, got $rc:$got"
  done
)

selftest_policy() (
  local dm_db=dm cd_db=cd dm_url=d cd_url=c elapsed=0 scenario rc got
  local dm_fresh cd_fresh
  [[ "$(declare -f probe)" == *'wait_policy'*'reply="$(readiness)"'* ]] || die "probe did not wait for policy refresh"
  sleep() {
    elapsed=$((elapsed+$1))
    if [[ "$scenario" == delayed && "$elapsed" -ge 33 ]]; then cd_fresh=t; fi
  }
  sql() {
    [[ "$2" == *"synced_at > now()-interval '40 seconds'"*"WHERE tenant_id='east'"* ]] || die "wrong policy read"
    case "$1" in
      dm) echo "$dm_fresh" ;;
      cd) echo "$cd_fresh" ;;
      *) die "wrong policy database" ;;
    esac
  }
  write_effect() {
    case "$1:$2" in
      "$dm:d")
        dm_fresh=t
        if [[ "$scenario" == aging ]]; then cd_fresh=f; fi
        ;;
      "$cd_area:c")
        if [[ "$scenario" != stuck && "$scenario" != delayed ]]; then cd_fresh=t; fi
        ;;
      *) die "wrong owner refreshed" ;;
    esac
    printf '%s@%s ' "$2" "$elapsed" >&2
  }
  for scenario in clean dm-stale both-stale aging delayed stuck; do
    dm_fresh=t cd_fresh=t
    case "$scenario" in
      dm-stale|aging) dm_fresh=f ;;
      both-stale) dm_fresh=f cd_fresh=f ;;
      delayed|stuck) cd_fresh=f ;;
    esac
    rc=0
    got="$(wait_policy 2>&1)" || rc=$?
    case "$scenario" in
      clean) [[ "$rc:$got" == 0: ]] ;;
      dm-stale) [[ "$rc:$got" == '0:d@0 ' ]] ;;
      both-stale) [[ "$rc:$got" == '0:d@0 c@0 ' ]] ;;
      aging) [[ "$rc:$got" == '0:d@0 c@3 ' ]] ;;
      delayed) [[ "$rc:$got" == '0:c@0 c@3 c@6 c@9 c@12 c@15 c@18 c@21 c@24 c@27 c@30 ' ]] ;;
      stuck) [[ "$rc:$got" == '1:c@0 c@3 c@6 c@9 c@12 c@15 c@18 c@21 c@24 c@27 c@30 c@33 claim rig: policy projections did not refresh (DM fresh=t, CD fresh=f)' ]] ;;
    esac || die "policy $scenario: $rc:$got"
  done
  local extra='{"area":"command-delivery","code":"POLICY_FLOOR_STALE","subject":""}'
  if jq --argjson b "$extra" '.data.tenantControlAdmissionReadiness.blockers+=[$b]' <<<"$blocked" |
    judge_readiness '[{"area":"device-management","code":"LIVE_OLD_WRITER","subject":"old-dm"}]'; then
    die "accepted an extra stale policy"
  fi
)

selftest_readiness_recovery() (
  local tenant=east phase=recovery phase_attempts=0 gap_reason='' phase_diff=null observed=false
  local tmp=. admin_url=fixture case_name expected want_paths clean gap got rc scenario
  expected='[{"area":"command-delivery","code":"WRITER_ENFORCEMENT_UNAVAILABLE","subject":"current-cd"}]'
  want_paths='[{"area":"command-delivery","code":"PATH_OBSERVATION_MISSING","subject":"campaign_firing"}]'
  clean="$(jq -nc --argjson b "$(with_paths "$expected" "$want_paths")" '{data:{
    tenantControlAdmissionReadiness:{tenant:"east",effectiveMode:"SHADOW",prepared:false,ready:false,active:false,blockers:$b},
    tenantControlAdmissionPolicy:{effectiveMode:"SHADOW",activationRevision:"0"}}}')"
  gap="$(jq -c --argjson missing "$cd_evidence_missing" '.data.tenantControlAdmissionReadiness.blockers |=
    ([.[] | select(.code!="PATH_OBSERVATION_MISSING")] + [$missing,{area:"command-delivery",code:"WRITER_UNVERIFIED",subject:"current-cd"}])' <<<"$clean")"
  current_paths() { echo "$want_paths"; }
  wait_policy() { :; }
  sleep() { SECONDS=$((SECONDS+$1)); }
  readiness() {
    if [[ "$case_name" == persistent || "$phase_attempts" == 1 ]]; then echo "$gap"; else echo "$clean"; fi
  }
  k() { echo '{"stage":"verdicts","readiness_error":"deadline_exceeded","detail":"private"}'; }
  curl() { cat >/dev/null; echo '{"data":{"setTenantControlAdmissionPolicy":null},"errors":[{"message":"requestedMode must be INHERIT or SHADOW"}]}'; }
  unchanged() { echo "checked after $phase_attempts reads"; }

  case_name=recovers
  got="$(probe "$expected" 2>&1)" || { echo '--- FAIL: readiness recovery requires an exact census' >&2; die "$got"; }
  [[ "$got" == 'checked after 2 reads' ]] || { echo '--- FAIL: readiness recovery requires an exact census' >&2; die "$got"; }

  case_name=persistent
  rc=0
  got="$(probe "$expected" 2>&1)" || rc=$?
  [[ "$rc" == 1 && "$got" == *'readiness deadline: wanted'* && "$got" == *deadline_exceeded* &&
     "$got" != *checked* && "$got" != *private* ]] || die "persistent CD evidence gap: $rc: $got"

  # A store gap in a mixed-writer observation must never be retried past the
  # pod whose presence the probe is supposed to establish.
  phase=mixed; scenario=v1.15.0; case_name=recovers
  rc=0
  got="$(probe "$expected" 2>&1)" || rc=$?
  [[ "$rc" == 1 && "$got" == *'claim rig: wanted'* && "$got" != *checked* ]] || die "mixed writer evidence gap: $rc: $got"
)

# The stale controls end to end, through stale, defect and probe, with the
# cluster replaced by files. The race this guards: the floor sync rewrites
# synced_at every second, and probe re-reads readiness whenever the observed
# paths move, so an unpinned plant was gone by the re-read and the drill failed
# with CLAIM_FLOOR_STALE missing. Every scenario but the clean one must go red.
selftest_stale() {
  local scenario got rc want fixture missing
  # The pin is in place before the plant's UPDATE, in its transaction, and
  # catches the refreshers' upserts and the verdict expiry's delete, recording
  # the stamp each refresh offered; the restore drops it, then writes back the
  # later of the saved stamp and the newest refresh the pin swallowed.
  local plant undo held args=() table='"command-delivery".command_control_floors'
  mapfile -d '' args < <(
    run=r tenant=east dm_db=dm cd_db=cd
    sql() { if [[ "$1" == dm ]]; then echo CREATE; else echo 1; fi; }
    defect() {
      case "$2" in
        CLAIM_FLOOR_STALE|COMMAND_VERDICT_STALE) printf '%s\0%s\0%s\0' "$4" "$5" "$6" ;;
      esac
    }
    store_controls
    # Distinct sentinels catch a swap between selection and continued activity.
    stale "$cd_area" COMMAND_VERDICT_STALE command_control_verdicts refresh_after tenant_id,placement_epoch,incarnation,command_id \
      "AND command_id IN (41)" "AND bool_or(b.command_id IN (42))"
  )
  plant="${args[0]:-}"; undo="${args[1]:-}"; held="${args[2]:-}"
  [[ "$plant" =~ ^BEGIN\;.*"CREATE TRIGGER \"r-pin\" BEFORE UPDATE OR DELETE ON $table FOR EACH ROW".*"UPDATE $table t SET synced_at='2000-01-01 00:00:00+00'"[^\;]*"; COMMIT;"$ &&
     "$plant" != *COMMIT\;*COMMIT\;* && "$plant" == *"NEW.synced_at := OLD.synced_at"* && "$plant" == *"THEN RETURN NULL"* &&
     "$plant" == *"SET offered = greatest(b.offered, NEW.synced_at) WHERE b.tenant_id=OLD.tenant_id AND b.placement_epoch=OLD.placement_epoch AND b.incarnation=OLD.incarnation;"*"NEW.synced_at := OLD.synced_at"* ]] ||
    die "the planted stale floor is not pinned in the plant's own transaction: $plant"
  local backup='"command-delivery"."r-stamps"' pin='"command-delivery"."r-pin"'
  [[ "$plant" == *"LOCK TABLE $table IN SHARE ROW EXCLUSIVE MODE;"*"CREATE TABLE $backup AS SELECT"* ]] ||
    die "the snapshot precedes writer exclusion"
  local guard="IF to_regclass('$backup') IS NOT NULL THEN"
  [[ "$undo" == "BEGIN;"*"DROP TRIGGER IF EXISTS \"r-pin\" ON $table;"*"DROP FUNCTION IF EXISTS $pin();"* &&
     "$undo" == *"DROP FUNCTION IF EXISTS $pin();"*"$guard"* &&
     "$undo" == *"$guard"*"UPDATE $table t SET synced_at=greatest(b.stamp, b.offered)"*"AND t.synced_at='2000-01-01 00:00:00+00';"*"END IF;"*"DROP TABLE IF EXISTS $backup; COMMIT;" ]] ||
    die "the pin restore is incomplete or unsafe to replay"
  [[ "$held" == "SELECT count(*) > 0 AND "* ]] || die "the pinned floor has no hold check: $held"
  local active="SELECT id FROM \"$cd_area\".commands WHERE tenant_id='east' AND deleted_at IS NULL AND status IN ('QUEUED','HELD','PARKED','SENT')"
  [[ "${args[3]:-}" == *"AND command_id IN ($active);"* && "${args[5]:-}" == *"AND bool_or(b.command_id IN ($active))"* ]] ||
    die "a pinned verdict must belong to a command that is still active"
  [[ "${args[6]:-}" == *"FROM \"command-delivery\".command_control_verdicts WHERE tenant_id='east' AND command_id IN (41);"* &&
     "${args[8]:-}" == *"false)) AND bool_or(b.command_id IN (42))"*"FROM $backup b LEFT JOIN"* ]] ||
    die "the verdict lost its selection or continued activity check"
  fixture='{"data":{"tenantControlAdmissionPolicy":{"effectiveMode":"SHADOW","activationRevision":"1"},
    "tenantControlAdmissionReadiness":{"tenant":"east","effectiveMode":"SHADOW","active":false,"prepared":true,"ready":true,"blockers":[]}}}'
  missing='claim rig: wanted [{"area":"command-delivery","code":"CLAIM_FLOOR_STALE","subject":""}], got '"$(jq -c . <<<"$fixture")"
  # P = path sample, R = readiness. Include recovery in the clean trace.
  for scenario in clean absent moved lost unpinned; do
    rc=0
    got="$(stale_scenario "$scenario" "$fixture" 2>&1 >/dev/null)" || rc=$?
    case "$scenario" in
      clean)    want="0:PRPPRP" ;;
      absent)   want="1:PRP$missing" ;;
      moved)    want="1:PRPPRP$missing" ;;
      lost)     want="1:PRPclaim rig: the planted CLAIM_FLOOR_STALE did not hold through every readiness read" ;;
      unpinned) want="1:claim rig: the planted CLAIM_FLOOR_STALE is not pinned against its refresher" ;;
    esac
    [[ "$rc:$got" == "$want" ]] || die "$scenario: expected $want, got $rc:$got"
  done
  selftest_pin_blockers
  selftest_undo
  selftest_pin_exit
  selftest_activation_exit
  selftest_candidate
  echo "Stale controls passed: pinned, held through every read, and red when the blocker is absent"
}

# Only a pin on a table the v2.0 guard inspects adds the guard's blocker, only
# where that guard is installed, and an unreadable store is never "not there".
selftest_pin_blockers() (
  local dm_db=dm cd_db="cd" installed area code want got rc
  sql() {
    [[ "$1 $2" == "dm SELECT to_regclass('\"$dm\".control_activation_identities') IS NOT NULL" ||
       "$1 $2" == "cd SELECT to_regclass('\"$cd_area\".control_activation_identities') IS NOT NULL" ]] || return 1
    [[ "$installed" != unreadable ]] || return 1
    echo "$installed"
  }
  for installed in t f unreadable; do
    while read -r area code; do
      want='0:[]'
      case "$code $installed" in
        CLAIM_FLOOR_STALE*|DATABASE_GUARD_MISSING*|*" f") ;;
        *" t") want="0:[{\"area\":\"$area\",\"code\":\"DATABASE_GUARD_INCORRECT\",\"subject\":\"\"}]" ;;
        *) want="1:claim rig: could not read the $area guard version" ;;
      esac
      rc=0
      got="$(pin_blockers "$area" "$code" 2>&1)" || rc=$?
      [[ "$rc:$got" == "$want" ]] || die "pin on $area $code, guard $installed: expected $want, got $rc:$got"
    done <<EOF
$dm POLICY_FLOOR_STALE
$cd_area COMMAND_VERDICT_STALE
$cd_area CLAIM_FLOOR_STALE
$dm DATABASE_GUARD_MISSING
EOF
  done
)

# Disconnect at each non-stale plant. The pending cleanup must already
# point at the right database and be safe before or after a committed undo.
selftest_undo() (
  local run=r tenant=east dm_db=dm cd_db=cd base='[]' restore="" phase_attempts=0
  local backup table area code db
  begin_phase() { :; }
  current_paths() { echo '[]'; }
  sleep() { :; }
  wait_policy() { :; }
  sql() {
    case "$2" in
      SELECT*pg_get_triggerdef*) echo 'CREATE TRIGGER fixture' ;;
      SELECT*pg_trigger*) echo 1 ;;
      *)
        [[ "$restore" == "$undo" && -n "$restore" && "$1" == "$db" ]] || die "unarmed $code"
        return 1 ;;
    esac
  }
  local args=() i got rc
  mapfile -d '' args < <(
    defect() { if [[ "$2" != *_STALE ]]; then printf '%s\0' "$@"; fi; }
    store_controls
  )
  [[ "${#args[@]}" == 30 ]] || die "missing non-stale control"
  for ((i=0;i<30;i+=5)); do
    area="${args[i]}"; code="${args[i+1]}"; db="dm"
    if [[ "$area" == "$cd_area" ]]; then db="cd"; fi
    case "$code" in
      PATH_OBSERVATION_MISSING)
        backup="\"$area\".\"r-backup\""; table="\"$area\".control_admission_journal"
        [[ "${args[i+4]}" == *"IF to_regclass('$backup') IS NOT NULL THEN"*"INSERT INTO $table SELECT * FROM $backup;"*"DROP TABLE $backup;"*"END IF;"* ]] ||
          die "path restore is not replayable" ;;
      DATABASE_GUARD_MISSING)
        [[ "${args[i+4]}" == 'BEGIN; DROP TRIGGER IF EXISTS dc_enforce_control_write ON "device-management".entity_attributes; CREATE TRIGGER fixture; ALTER TABLE "device-management".entity_attributes ENABLE ALWAYS TRIGGER dc_enforce_control_write; COMMIT;' ]] ||
          die "guard restore is not replayable" ;;
    esac
    rc=0
    got="$(defect "${args[@]:i:5}" 2>&1)" || rc=$?
    [[ "$rc:$got" == "1:claim rig: could not plant $code" ]] || die "$area $code: $rc:$got"
  done
)

selftest_activation_exit() (
  local event expected rc got
  CLAIM_BRIDGE_DEPLOYMENTS=/dev/null CLAIM_PG=fixture CLAIM_DM_DB=fixture
  judge_readiness() { cat >/dev/null; }
  clone() { kill -s "$event" "$BASHPID"; exit 77; }
  k() {
    [[ "$*" == "delete deployment -l claim-rig=$run --cascade=foreground --wait=true --timeout=120s" ]] || exit 78
    kill -s "$event" "$BASHPID"
    echo deleted
  }
  for event in INT TERM HUP; do
    case "$event" in INT) expected=130 ;; TERM) expected=143 ;; HUP) expected=129 ;; esac
    rc=0
    got="$(activation /bin/true kind-test dci-test east west 2>&1)" || rc=$?
    [[ "$rc:$got" == "$expected:deleted" ]] || die "activation $event: $rc:$got"
  done
)

selftest_pin_exit() (
  local dir event rc expected error
  dir="$(mktemp -d)"
  trap 'rm -rf "$dir"' EXIT
  DC_CLAIMS_EVIDENCE="$dir/evidence"; DC_CLAIMS_MARKER="$dir/marker"; DC_CLAIMS_BINDING="test"
  dm_db=dm; cd_db="cd"; run=r; tenant=east; base='[]'; hold=h; dm_url=original; pids=(101)
  wait_policy() { :; }
  candidate() { [[ "$1" == "$dm" ]] && echo replacement; }
  forward() { [[ "$1" == replacement ]] || return 1; url=new; pids+=(102); }
  request() {
    if [[ "$1" == original && ( "$event" == TERM || "$event" == HUP ) ]]; then return 1; fi
    jq -e '.variables.t=="h" and (.query|contains("releaseControlHold"))' >/dev/null || return 1
    echo "$1" >>"$dir/$event.released"
    echo '{"releaseControlHold":{"token":"h"}}'
  }
  kill() {
    if [[ "$1" == -s ]]; then builtin kill "$@"; else echo "$1" >>"$dir/$event.killed"; fi
  }
  k() {
    [[ "$*" == "delete deployment,role,rolebinding,serviceaccount -l claim-rig=r --cascade=foreground --wait=true --timeout=120s" ]] ||
      die "unexpected cleanup: $*"
    touch "$dir/$event.deleted"
  }
  sleep() { :; }
  sql() {
    case "$2" in
      *"CREATE TRIGGER"*)
        if [[ "$event" == disconnect ]]; then return 1; fi
        kill -s "$event" "$BASHPID"
        exit 77 ;;
      *"DROP TRIGGER"*) echo "$1" >>"$dir/$event" ;;
      *) exit 78 ;;
    esac
  }
  for event in disconnect INT TERM HUP; do
    case "$event" in
      disconnect) expected=1 ;; INT) expected=130 ;; TERM) expected=143 ;; HUP) expected=129 ;;
    esac
    rc=0
    ( start_shadow
      tmp="$(mktemp -d "$dir/work.XXXXXX")"; restore=""; cleanup_ready=true
      stale "$cd_area" CLAIM_FLOOR_STALE command_control_floors synced_at tenant_id,placement_epoch,incarnation ""
      exit 79
    ) 2>"$dir/error" || rc=$?
    error=""
    if [[ "$event" == disconnect ]]; then error="claim rig: could not plant CLAIM_FLOOR_STALE"; fi
    [[ "$(<"$dir/error")" == "$error" ]] || die "$event: unexpected stderr: $(<"$dir/error")"
    if compgen -G "$dir/work.*" >/dev/null; then die "$event left the temporary directory"; fi
    [[ -f "$dir/$event.released" && -f "$dir/$event.killed" ]] || die "$event skipped hold or forward cleanup"
    if [[ "$event" == TERM || "$event" == HUP ]]; then
      [[ "$(<"$dir/$event.released")" == new && "$(<"$dir/$event.killed")" == $'101\n102' ]] || die "$event lost the hold or forward"
    else
      [[ "$(<"$dir/$event.released")" == original && "$(<"$dir/$event.killed")" == 101 ]] || die "$event skipped hold or forward cleanup"
    fi
    [[ "$rc" == "$expected" && ! -e "$DC_CLAIMS_MARKER" && -f "$dir/$event" && "$(<"$dir/$event")" == cd ]] ||
      die "$event failed to undo the pin exactly once (rc=$rc)"
    [[ -f "$dir/$event.deleted" ]] || die "$event left the run's resources behind"
    jq -se --argjson rc "$expected" 'last | .phase=="defect" and .exit_code==$rc' "$DC_CLAIMS_EVIDENCE" >/dev/null ||
      die "$event did not record the failure"
  done
)

# stale_scenario <clean|absent|moved|lost|unpinned> <fixture> runs the CLAIM_FLOOR_STALE
# control against fixtures and fails wherever the drill would:
#   clean    the blocker is listed until the restore, and the pin holds;
#   absent   readiness never lists the blocker (a floor that is not stale);
#   moved    the paths move after the first read, and the re-read lacks it;
#   lost     every read lists it, but the planted stamp did not survive them;
#   unpinned the stale defect is planted without a pin.
stale_scenario() (
  local dir
  dir="$(mktemp -d)"
  trap 'rm -rf "$dir"' EXIT
  local scenario="$1" fixture="$2"
  tenant=east; dm_db="dm"; cd_db="cd"; dm_url="dm"; cd_url="cd"; tmp="$dir"; admin_url=fixture; run=selftest
  phase=""; phase_attempts=0; base='[]'; restore=""; observed=false
  begin_phase() { :; }
  sleep() { :; }
  wait_policy() { :; }
  # The recovery writes drive the refreshers, so they must not run under the pin.
  write_effect() {
    if [[ -f "$dir/planted" && ! -f "$dir/restored" ]]; then die "a recovery write ran under the pin"; fi
  }
  unchanged() { :; }
  curl() { cat >/dev/null; echo '{"data":{"setTenantControlAdmissionPolicy":null},"errors":[{"message":"requestedMode must be INHERIT or SHADOW"}]}'; }
  # count <name> increments a counter kept on disk: readiness and the path
  # list are read in command substitutions, which cannot set variables.
  count() {
    local n=0
    if [[ -f "$dir/$1" ]]; then n="$(<"$dir/$1")"; fi
    echo $((n+1)) >"$dir/$1"
    echo $((n+1))
  }
  sql() {
    case "$2" in
      *"CREATE TRIGGER"*) touch "$dir/planted" ;;
      *"DROP TRIGGER"*) touch "$dir/restored" ;;
      "SELECT count(*) > 0"*) if [[ "$scenario" == lost && "$(count held)" -gt 1 ]]; then echo f; else echo t; fi ;;
      *) die "unexpected statement $2" ;;
    esac
  }
  current_paths() {
    printf P >&2
    if [[ "$scenario" == moved && "$(count paths)" == 1 ]]; then
      echo '[{"area":"command-delivery","code":"PATH_OBSERVATION_MISSING","subject":"command_dispatch"}]'
    else
      echo '[]'
    fi
  }
  readiness() {
    printf R >&2
    local listed=false
    if [[ -f "$dir/planted" && ! -f "$dir/restored" ]]; then listed=true; fi
    case "$scenario" in
      absent) listed=false ;;
      moved) if [[ "$(count reads)" != 1 ]]; then listed=false; fi ;;
    esac
    if [[ "$listed" == true ]]; then
      jq -c '.data.tenantControlAdmissionReadiness |= (.blockers=[{area:"command-delivery",code:"CLAIM_FLOOR_STALE",subject:""}] | .prepared=false | .ready=false)' <<<"$fixture"
    else
      jq -c . <<<"$fixture"
    fi
  }
  if [[ "$scenario" == unpinned ]]; then
    defect "$cd_area" CLAIM_FLOOR_STALE "" "BEGIN; CREATE TRIGGER x; COMMIT;" "BEGIN; DROP TRIGGER x; COMMIT;"
  else
    stale "$cd_area" CLAIM_FLOOR_STALE command_control_floors synced_at tenant_id,placement_epoch,incarnation ""
  fi
  [[ -f "$dir/restored" ]] || die "the planted stamp was not restored"
)

k() { kubectl --context "$context" -n "$ns" "$@"; }
sql() {
  kubectl --context "$context" -n dc-system exec -i "$pg" -- psql -XAtq -v ON_ERROR_STOP=1 \
    -U postgres -d "$1" <<<"$2" | tr -d '\r'
}

release_hold() {
  local mutation reply target
  mutation="$(jq -nc --arg t "$hold" '{query:"mutation($t:String!){releaseControlHold(token:$t){token}}",variables:{t:$t}}')" || return 1
  # A group TERM or HUP can take down the original forward before EXIT.
  if ! reply="$(request "$dm_url" access <<<"$mutation")"; then
    target="$(candidate "$dm")" || return 1
    forward "$target" || return 1
    reply="$(request "$url" access <<<"$mutation")" || return 1
  fi
  jq -e --arg h "$hold" '.releaseControlHold.token==$h' <<<"$reply" >/dev/null
}

cleanup() {
  local rc=0 pid
  if [[ -n "$restore" ]]; then sql "$restore_db" "$restore" || rc=1; fi
  if [[ -n "$hold" ]]; then release_hold || rc=1; fi
  for pid in "${pids[@]}"; do kill "$pid" 2>/dev/null || true; done
  k delete deployment,role,rolebinding,serviceaccount -l "claim-rig=$run" --cascade=foreground --wait=true --timeout=120s >/dev/null || rc=1
  rm -f "$tmp"/{identity,access,forward} || rc=1
  rmdir "$tmp" || rc=1
  return "$rc"
}

# Use a pod-specific forward even for UM. Never let a Service select the writer.
forward() {
  local pod="$1" port i pid
  : >"$tmp/forward"
  # EXIT ignores signals during cleanup. Its replacement forward must
  # still respond to the TERM sent to every tracked child.
  ( trap - TERM HUP; exec kubectl --context "$context" -n "$ns" port-forward "pod/$pod" :8080 ) >"$tmp/forward" 2>&1 &
  pid=$!
  pids+=("$pid")
  for ((i=0; i<80; i++)); do
    kill -0 "$pid" || { echo "claim rig: forward lost for $pod" >&2; return 1; }
    port="$(sed -nE 's/^Forwarding from 127\.0\.0\.1:([0-9]+) .*/\1/p' "$tmp/forward")"
    if [[ "$port" =~ ^[0-9]+$ ]]; then url="http://127.0.0.1:$port/graphql"; return; fi
    sleep .25
  done
  echo "claim rig: no forward for $pod" >&2
  return 1
}

request() {
  curl -fsS --max-time 15 -H "Content-Type: application/json" -H "@$tmp/$2" --data-binary @- "$1" |
    jq -ce 'select((.errors // []) == [] and .data != null) | .data'
}

login() {
  # shellcheck disable=SC2016 # a GraphQL document; its $ names are GraphQL variables
  local query='mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}'
  jq -Rnc --arg q "$query" '{query:$q,variables:{e:"superuser@devicechain.local",p:input}}' <<<"$admin_pw" |
    curl -fsS --max-time 15 -H 'Content-Type: application/json' --data-binary @- "$um_url" |
    jq -er '.data.login.identityToken | select(length>0) | "Authorization: Bearer "+.' >"$tmp/identity"
  jq -c --arg q "$query" '{query:$q,variables:{e:.identity.email,p:.identity.password}}' "$seed" |
    curl -fsS --max-time 15 -H 'Content-Type: application/json' --data-binary @- "$um_url" |
    jq -ce --arg t "$tenant" '.data.login.identityToken | select(length>0) |
      {query:"mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}",variables:{t:$t,i:.}}' |
    curl -fsS --max-time 15 -H 'Content-Type: application/json' --data-binary @- "$um_url" |
    jq -er '.data.selectTenant.accessToken | select(length>0) | "Authorization: Bearer "+.' >"$tmp/access"
}

# Temporary copy of UM with the opt-in census projection. No permissions
# change for the instance's shared account or any existing Deployment.
census() {
  local name="$run-census"
  for resource in serviceaccount role rolebinding; do
    local args=()
    case "$resource" in
      role) args=(--verb=list --resource=pods) ;;
      rolebinding) args=(--role="$name" --serviceaccount="$ns:$name") ;;
    esac
    k create "$resource" "$name" "${args[@]}" --dry-run=client -o json |
      jq --arg run "$run" '.metadata.labels["claim-rig"]=$run' | k create -f -
  done
  clone "$um" census
  [[ "$(candidate_wait "$um" "claim-copy=$name")" == "$pod" ]] || die "census pod has no candidate image evidence"
  forward "$pod"
  um_url="$url"
  admin_url="${url%/graphql}/admin/graphql"
}

candidate() {
  local selector="${2:-devicechain.io/functional-area=$1,!claim-rig}"
  local expected_image="${3:-${DC_CLAIMS_TARGET_REGISTRY:?}/$1:${DC_CLAIMS_TARGET_TAG:?}}"
  k get pods -l "$selector" -o json |
    jq -er -L "$(dirname "${BASH_SOURCE[0]}")/lib" \
      --arg ref "$expected_image" '
      include "upgrade-image";
      [.items[] | select(.metadata.deletionTimestamp==null and
        any(.status.conditions[]; .type=="Ready" and .status=="True"))
      | .spec.containers[0] as $app
      | if ($app.image|release_image($ref)) and
          any(.status.containerStatuses[]?; .name==$app.name and .ready and (.imageID|runtime_digest)!=null)
        then .metadata.name else error("unexpected writer image: " + $app.image) end] | first' | tr -d '\r'
}

# A pod reports Ready and its image digest in one status update, but a single read made the instant a rollout
# returns can still come back empty (queue run 51471207630). Ask again for a bounded time; a pod with another
# image still fails, with candidate's own error, once the time is up.
candidate_wait() {
  local out i
  for i in {1..20}; do
    if out="$(candidate "$@" 2>/dev/null)" && [[ -n "$out" ]]; then printf '%s\n' "$out"; return 0; fi
    sleep .5
  done
  candidate "$@"
}

clone() {
  local area="$1" kind="$2" name="$run-$2" image=""
  case "$kind" in
    v*) image="$registry/$area:$kind"; name="${name//./-}" ;;
    relabeled) image="$registry/$area:$legacy_tag" ;;
  esac
  copy_template "$area" "$kind" |
    jq --arg n "$name" --arg run "$run" --arg kind "$kind" --arg image "$image" --arg secret "$config" '
    {apiVersion,kind,metadata:{name:$n,labels:{"claim-rig":$run}},
      spec:{replicas:1,selector:{matchLabels:{"claim-copy":$n}},template:.spec.template}} |
    .spec.template.metadata.labels += {"claim-rig":$run,"claim-copy":$n} |
    .spec.template.spec |= (
      if $image!="" then .containers[0].image=$image else . end |
      if $kind=="census" then
        .serviceAccountName=$n | .automountServiceAccountToken=false |
        .containers[0].env += [{name:"DC_CLAIM_READINESS_CONFIG_SECRET",value:$secret}] |
        .containers[0].volumeMounts += [{name:"census",mountPath:"/var/run/devicechain/claim-readiness",readOnly:true}] |
        .volumes += [{name:"census",projected:{sources:[
          {serviceAccountToken:{path:"token",expirationSeconds:3600}},
          {configMap:{name:"kube-root-ca.crt"}},
          {downwardAPI:{items:[{path:"namespace",fieldRef:{fieldPath:"metadata.namespace"}}]}}]}}]
      elif $kind=="wrong-uid" then
        .containers[0].env |= (
          if any(.[]; .name=="DC_POD_UID") then
            map(if .name=="DC_POD_UID" then {name:.name,value:"wrong-uid"} else . end)
          else error("writer template has no pod UID binding") end)
      elif $kind=="unreachable" then
        .containers[0] |= (.image="registry.k8s.io/pause:3.10" | del(.args,.command,.readinessProbe,.livenessProbe,.startupProbe))
      elif $kind=="terminating" then
        .terminationGracePeriodSeconds=45 | .containers[0].lifecycle.preStop={sleep:{seconds:30}}
      else . end) |
    if $kind=="relabeled" or $kind=="bridge-relabeled" or $kind=="unreachable"
      then del(.spec.template.metadata.labels["devicechain.io/functional-area"]) else . end' |
    k create -f -
  k rollout status "deployment/$name" --timeout=240s
  pod="$(k get pods -l "claim-copy=$name" -o json | jq -er '.items|select(length==1)|.[0].metadata.name')"
  copy="$name"
}

copy_template() {
  local area="$1" kind="$2"
  if [[ "$kind" == bridge || "$kind" == bridge-relabeled ]]; then
    jq -ce --arg a "$area" '[.items[] | select(.metadata.name==$a)] | select(length==1) | .[0]' \
      "${CLAIM_BRIDGE_DEPLOYMENTS:?}"
  else
    k get deployment "$area" -o json
  fi
}

snapshot() {
  local area db state
  sql "$um_db" "SELECT jsonb_build_array(
    (SELECT coalesce(jsonb_agg(p ORDER BY tenant_id,revision),'[]') FROM \"$um\".iam_control_admission_policy_revisions p
      WHERE tenant_id IN ('','$tenant','$peer')),
    (SELECT count(*) FROM \"$um\".iam_control_activation_events WHERE tenant_id IN ('$tenant','$peer')))" |
    jq -ce 'select(.[1]==0)' || return 1
  for area in "$dm" "$cd_area"; do
    db="$dm_db"; if [[ "$area" == "$cd_area" ]]; then db="$cd_db"; fi
    state="$(sql "$db" "SET search_path=\"$area\";
      SELECT jsonb_build_object('policies',(SELECT jsonb_agg(to_jsonb(p)-'synced_at' ORDER BY tenant_id)
        FROM control_admission_policies p WHERE tenant_id IN ('$tenant','$peer')),
        'stages',(SELECT count(*) FROM control_activation_stages WHERE tenant_id IN ('$tenant','$peer')))")" || return 1
    jq -ce --arg t "$tenant" 'select(.stages==0 and any(.policies[]; .tenant_id==$t) and
      all(.policies[]; .effective=="SHADOW" and has("activation_epoch") and .activation_epoch==null))' <<<"$state" || return 1
  done
  sql "$cd_db" "SELECT count(*) FROM \"$cd_area\".command_control_verdicts
    WHERE tenant_id IN ('$tenant','$peer') AND activation_epoch IS NOT NULL" | grep -x 0
}

readiness() {
  local reply
  reply="$(jq -nc --arg t "$tenant" '{query:"query($t:String!){tenantControlAdmissionReadiness(tenant:$t){tenant effectiveMode prepared ready active blockers{area code subject}} tenantControlAdmissionPolicy(tenant:$t){activationRevision effectiveMode}}",variables:{t:$t}}' |
    curl -fsS --max-time 10 -H "@$tmp/identity" -H 'Content-Type: application/json' --data-binary @- "$admin_url")" || return 1
  # Diagnostics go only to stderr. Preserve the exact reply even if pod logs are unavailable.
  if has_blocker '{"area":"device-management","code":"STORE_EVIDENCE_UNAVAILABLE","subject":""}' "$reply"; then
    k logs -l "devicechain.io/functional-area=$dm,!claim-rig" --since=10s --tail=-1 --request-timeout=5s |
      jq -Rce 'fromjson? | select(.readiness_error) | {time,stage,readiness_error}' >&2 ||
      echo "claim rig: no recent device-management readiness error available" >&2
  fi
  without_routes "$reply"
}

readiness_diagnostics() {
  if has_blocker "$cd_evidence_missing" "$1"; then
    k logs -l "devicechain.io/functional-area=$cd_area,!claim-rig" --since=30s --tail=-1 --request-timeout=5s |
      jq -Rce 'fromjson? | select(.readiness_error) | {time,stage,readiness_error}' >&2 ||
      echo "claim rig: no recent command-delivery readiness error available" >&2
  fi
}

# Background dispatches keep committing receipts, so a path can become
# observed at any moment. Derive the path blockers from the journals on both
# sides of the readiness read and require them to agree, instead of carrying
# a list derived once at the start.
current_paths() {
  local d c
  d="$(missing_paths "$dm" "$dm_db" "('shared_attribute','attribute_observation','DIRECT','COMMITTED'),('bulk_attribute','attribute_observation','BULK','COMMITTED')")" || return 1
  c="$(missing_paths "$cd_area" "$cd_db" "('command_enqueue','command_enqueue','','COMMITTED'),('command_dispatch','command_dispatch','','COMMITTED'),('campaign_firing','campaign_firing','','DISPATCHED')")" || return 1
  jq -nce --argjson d "$d" --argjson c "$c" '$d+$c'
}

with_paths() {
  jq -ce --argjson p "$2" '[.[] | select(.code!="PATH_OBSERVATION_MISSING")] + $p' <<<"$1"
}

# Policy refresh runs only on journal traffic and can skip a turn for
# 30 seconds. Leave 20 seconds of the 60-second lifetime for the census.
# Check both owners again after each write, since the other can age out.
wait_policy() {
  local d c i
  for ((i=0;i<=12;i++)); do
    d="$(sql "$dm_db" "SELECT synced_at > now()-interval '40 seconds' FROM \"$dm\".control_admission_policies WHERE tenant_id='$tenant'")"
    c="$(sql "$cd_db" "SELECT synced_at > now()-interval '40 seconds' FROM \"$cd_area\".control_admission_policies WHERE tenant_id='$tenant'")"
    [[ "$d" == t && "$c" == t ]] && return 0
    [[ "$d" =~ ^[tf]$ && "$c" =~ ^[tf]$ ]] || die "missing policy projection"
    (( i < 12 )) || die "policy projections did not refresh (DM fresh=$d, CD fresh=$c)"
    if [[ "$d" == f ]]; then write_effect "$dm" "$dm_url"; fi
    if [[ "$c" == f ]]; then write_effect "$cd_area" "$cd_url"; fi
    sleep 3
  done
}

probe() {
  local want="$1" must="${2:-}" expected reply revision before after i n=0 deadline
  # These two windows are primed before deletion or planting. Traffic
  # inside them could outlive the pod or recreate the removed observations.
  if [[ -z "$must" && ! ( "$phase" == mixed && "$scenario" == terminating ) ]]; then wait_policy; fi
  deadline=$((SECONDS+20))
  while :; do
    for ((i=0;i<5;i++)); do
      before="$(current_paths)"
      phase_attempts=$((phase_attempts+1))
      reply="$(readiness)"
      after="$(current_paths)"
      [[ "$before" != "$after" ]] || break
      (( SECONDS + readiness_gap < deadline )) || break
      sleep "$readiness_gap"
    done
    if [[ "$before" != "$after" ]]; then
      readiness_diagnostics "$reply"
      die "observed paths kept moving: $before then $after"
    fi
    expected="$(with_paths "$want" "$after")"
    phase_diff="$(blocker_diff "$expected" "$(jq -c '.data.tenantControlAdmissionReadiness.blockers' <<<"$reply")")"
    if (( SECONDS >= deadline )); then
      readiness_diagnostics "$reply"
      die "readiness deadline: wanted $expected, got $reply"
    fi
    if judge_readiness "$expected" <<<"$reply"; then
      # The path list is derived afresh, so a planted path defect must still be IN the answer.
      [[ -z "$must" ]] || has_blocker "$must" "$reply" || die "inconclusive: the planted blocker $must was repaired before it was read"
      if [[ -n "$must" || "$phase" == mixed ]]; then observed=true; fi
      break
    fi
    # A full CD read can spend its journal budget during recovery. Poll for a
    # complete census, rechecking the path observations around every read.
    # Writer and planted-defect probes still require the original observation window.
    if [[ "$phase" == recovery && -z "$must" ]] && has_blocker "$cd_evidence_missing" "$reply"; then
      gap_reason=STORE_EVIDENCE_UNAVAILABLE
    elif (( n >= 5 )) || ! stale_retry "$expected" "$reply"; then
      readiness_diagnostics "$reply"
      die "wanted $expected, got $reply"
    fi
    if (( SECONDS + readiness_gap >= deadline )); then
      readiness_diagnostics "$reply"
      die "readiness deadline: wanted $expected, got $reply"
    fi
    n=$((n+1))
    sleep "$readiness_gap"
  done
  revision="$(jq -er '.data.tenantControlAdmissionPolicy | select(.effectiveMode=="SHADOW") | .activationRevision' <<<"$reply")"
  jq -nc --arg t "$tenant" --arg r "$revision" '{query:"mutation($t:String!,$r:String!){setTenantControlAdmissionPolicy(tenant:$t,requestedMode:\"ENFORCE\",expectedRevision:$r,reason:\"mixed writer drill\"){effectiveMode}}",variables:{t:$t,r:$r}}' |
    curl -fsS --max-time 10 -H "@$tmp/identity" -H 'Content-Type: application/json' --data-binary @- "$admin_url" |
    jq -e '.data.setTenantControlAdmissionPolicy==null and (.errors|length)==1 and
      (.errors[0].message|contains("requestedMode must be INHERIT or SHADOW"))' >/dev/null || die "wrong refusal"
  unchanged
}

# The authoritative history and the event count must match exactly. An owner
# projection may gain a row for a tenant it had not yet seen (its refresher
# creates rows on first traffic); snapshot already requires every row to be
# SHADOW with a NULL epoch. Every row present before must be unchanged.
unchanged() {
  local after b a i
  after="$(snapshot)" || die "missing policy, stage or activation epoch changed"
  mapfile -t b <<<"$policy_before"
  mapfile -t a <<<"$after"
  [[ "${#a[@]}" == "${#b[@]}" && "${a[0]}" == "${b[0]}" && "${a[-1]}" == "${b[-1]}" ]] ||
    die "policy history or verdict epochs changed: before $policy_before after $after"
  for ((i=1; i<${#b[@]}-1; i++)); do
    jq -e --argjson after "${a[i]}" '
      .stages == $after.stages and
      all(.policies[]; . as $p | any($after.policies[]; . == $p))' <<<"${b[i]}" >/dev/null ||
      die "an owner projection changed: before ${b[i]} after ${a[i]}"
  done
}

# One device, one declared key, one batch member. Compare actual deltas
# against the same candidate's unheld control, not against wall-clock totals.
head_revision() {
  sql "$dm_db" "SELECT max(revision) FROM \"$dm\".device_configuration_revisions
    WHERE tenant_id='$tenant' AND device_id=$device"
}

# The DM prefetch reads claims beside the write. The write joins it before
# its transaction, within one 100 ms deadline from its launch, and a read that
# is refused or still running records an evidence gap (UNKNOWN, see
# dm_gap_reasons) by design. That is routine while the evidence reader (two
# connections) is still busy with the preceding bulk-change stage, or with the
# coverage reads a queued command keeps asking for. Retry the EFFECT, never the
# judgment: each attempt is its own write and generation, judged in full. A
# write still gapped after five is judged as a gap with its own reason. One
# write may gap every try on a slow runner, but a run in which NO direct write
# was decided is a capture that never judges, and the run fails on it. The CD
# leg carries the raw would-refuse evidence, and Harborpulse the DM bulk path's.
receipt_rows() {
  local db="$1" query="$2" i rows=""
  for ((i=0;i<30;i++)); do
    rows="$(sql "$db" "$query")"
    [[ -z "$rows" ]] || break
    sleep .3
  done
  printf '%s' "$rows"
}

write_effect() {
  local unavailable=0 area="$1" endpoint="$2" id prior delta=0 attempts=0 db query rows="" result=ADMITTED reason=NONE claim="" try generation gap sample
  local writer="${3:-current}" winner
  # The hold refuses the command. An operator's direct SHARED write is
  # admitted under it, so the DM leg expects ADMITTED either way.
  if [[ -n "$hold" && "$area" == "$cd_area" ]]; then result=WOULD_REFUSE; reason=CONTROL_HOLD; claim="$hold"; fi
  if [[ "$area" == "$dm" ]]; then
    db="$dm_db"
    for ((try=1;try<=5;try++)); do
      phase_attempts=$((phase_attempts+1))
      sequence=$((sequence+1)); id="$run-$sequence"
      prior="$(head_revision)"
      jq -nc --arg id "$id" '{query:"mutation($r:EntityAttributeSetRequest!){setEntityAttribute(request:$r){attrKey}}",
        variables:{r:{entityType:"device",entity:"apiprobe-device",scope:"SHARED",attrKey:"apiprobe-config-mode",valueType:"STRING",value:$id}}}' |
        request "$endpoint" access | jq -e '.setEntityAttribute.attrKey=="apiprobe-config-mode"' >/dev/null
      delta=$(( $(head_revision) - prior ))
      [[ "$delta" == 1 ]] || die "desired revision advanced by $delta"
      generation="$(sql "$db" "SELECT g.generation FROM \"$dm\".entity_attribute_generations g
        JOIN \"$dm\".entity_attributes a ON a.tenant_id=g.tenant_id AND a.entity_id=g.device_id
          AND a.scope=g.scope AND a.attr_key=g.attr_key
        WHERE g.tenant_id='$tenant' AND g.device_id=$device AND g.scope='SHARED' AND g.attr_key='apiprobe-config-mode'
          AND a.entity_type='device' AND a.deleted_at IS NULL AND a.value='$id'")"
      [[ "$generation" =~ ^[0-9]+$ ]] || die "no generation for $id"
      winner="FROM \"$dm\".control_admission_journal j
        WHERE j.tenant_id='$tenant' AND j.point='apiprobe-config-mode' AND j.effect_id='attribute/$device/SHARED/$generation'
        AND j.stage='attribute_observation' AND j.kind='DIRECT'"
      query="SELECT jsonb_agg(j) $winner"
      rows="$(receipt_rows "$db" "$query")"
      [[ -n "$rows" ]] || die "no winning receipt for $id"
      gap="$(dm_gap_reason "$rows" || true)"
      if [[ -z "$gap" ]]; then
        dm_decided=$((dm_decided+1))
        break
      fi
      gap_reason=WRITE_BOUNDARY_UNVERIFIED
      if unavailable_gap "$rows"; then
        gap_reason=CLAIM_STORE_UNAVAILABLE
        # The evidence reader has two slots and refuses a third read instead of
        # queueing it. Slots stay held while the preceding stages' reads finish,
        # which can outlast five quick writes. Wait for them, judging every
        # receipt in full; a store that never frees a slot fails loudly.
        unavailable=$((unavailable+1))
        (( unavailable <= unavailable_budget )) || die "the claim store stayed unavailable for $id ($unavailable writes)"
        require_clean "$(gap_sample "$rows")"
        echo "$id: the evidence reader is busy (claim store unavailable); writing again"
        sleep 2
        try=$((try-1))
        continue
      fi
      if [[ "$try" -eq 5 ]]; then
        # Still a gap: judge it AS a gap. The effect, SHADOW / CONTINUE and the
        # receipt's identity are still required; only the raw verdict is absent.
        dm_gaps=$((dm_gaps+1))
        result=UNKNOWN; reason="$gap"; claim=""
        echo "$id: evidence gap after $try writes; judged as a gap"
        break
      fi
      # A retry must not launder a bad receipt: judge this gap in full, as the
      # final one is, before its generation is forgotten.
      require_clean "$(gap_sample "$rows")"
      echo "$id: no evidence read for its write ($gap, an evidence gap); writing again"
      sleep 2
    done
    if [[ -z "$hold" ]]; then control_delta="$delta"; fi
    sample="$(jq -nc --argjson rows "$rows" --arg result "$result" --arg reason "$reason" \
      --argjson delta "$delta" --argjson cd "$control_delta" \
      '{success:true,rows:$rows,result:$result,reason:$reason,claim:"",revisionDelta:$delta,controlDelta:$cd,attempts:0,controlAttempts:0}')"
  else
    local from where
    db="$cd_db"
    while :; do
      phase_attempts=$((phase_attempts+1))
      sequence=$((sequence+1)); id="$run-$sequence"
      jq -nc --arg id "$id" '{query:"mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r){batch{accepted} rejection{code}}}",
        variables:{r:{token:$id,name:"reboot",payload:"{\"delaySeconds\":5}",deviceTokens:["apiprobe-device"],allowPartial:false}}}' |
        request "$endpoint" access | jq -e '.createCommandBatch | .rejection==null and .batch.accepted==1' >/dev/null
      from="FROM \"$cd_area\".commands c JOIN \"$cd_area\".command_batches b ON b.tenant_id=c.tenant_id AND b.id=c.batch_id"
      where="WHERE c.tenant_id='$tenant' AND b.token='$id' AND c.device_token='apiprobe-device' AND c.name='reboot'"
      attempts="$(sql "$db" "SELECT coalesce(c.delivery_attempts,0) $from $where")"
      [[ "$attempts" =~ ^[0-9]+$ ]] || die "missing command"
      winner="$from JOIN \"$cd_area\".control_admission_journal j ON j.tenant_id=c.tenant_id
        AND j.effect_id=c.token AND j.attempt=c.id AND j.point=c.name AND j.stage='command_enqueue' AND j.kind='BULK' $where"
      query="SELECT jsonb_agg(j) $winner"
      rows="$(receipt_rows "$db" "$query")"
      [[ -n "$rows" ]] || die "no winning receipt for $id"
      # Establish the unheld baseline once. Every retry is a new committed
      # command and must match that baseline, even when evidence was busy.
      if [[ -z "$hold" && "$unavailable" == 0 ]]; then control_attempts="$attempts"; fi
      sample="$(jq -nc --argjson rows "$rows" --arg result "$result" --arg reason "$reason" --arg claim "$claim" \
        --argjson attempts "$attempts" --argjson ca "$control_attempts" \
        '{success:true,rows:$rows,result:$result,reason:$reason,claim:$claim,revisionDelta:0,controlDelta:0,attempts:$attempts,controlAttempts:$ca}')"
      unavailable_gap "$rows" || break
      require_clean "$(jq -c '.result="UNKNOWN" | .reason="CLAIM_STORE_UNAVAILABLE" | .claim=""' <<<"$sample")"
      gap_reason=CLAIM_STORE_UNAVAILABLE
      unavailable=$((unavailable+1))
      (( unavailable <= unavailable_budget )) || die "the claim store stayed unavailable for $id ($unavailable writes)"
      echo "$id: the evidence reader is busy (claim store unavailable); enqueueing again"
      sleep 2
    done
  fi
  require_clean "$sample"
  if [[ "$writer" == v1.18.0 ]]; then
    # A decision from the candidate cannot fill in for the bridge.
    [[ "$result" != UNKNOWN ]] || die "no decided v1.18.0 $area write"
    missing_winner "$area" "$db" "$sample" "$winner"
  fi
  if [[ "$area" == "$cd_area" && -n "$hold" && "$endpoint" == "$cd_url" && "$planted" == false ]]; then
    missing_winner "$area" "$db" "$sample" "$winner"
    refused_batch "$sample" "$id"
    planted=true
    observed=true
  fi
}

# Reuse the exact winning join for the plant and both reads. The tuple ID
# never leaves the DELETE statement. A failed SQL read is not a missing row.
missing_winner() {
  local area="$1" db="$2" sample="$3" winner="$4" removed got
  removed="$(sql "$db" "BEGIN;
    WITH gone AS (DELETE FROM \"$area\".control_admission_journal WHERE ctid IN (SELECT j.ctid $winner) RETURNING 1)
      SELECT count(*) FROM gone;
    SELECT coalesce(jsonb_agg(j),'[]'::jsonb) $winner; ROLLBACK;")"
  [[ "$removed" == $'1\n[]' ]] || die "$area winner deletion did not take"
  got="$(jq --argjson rows "${removed#*$'\n'}" '.rows=$rows' <<<"$sample" | shadow_failures)"
  [[ "$got" == '["receipt"]' ]] || die "deleted winner failed $got"
}

# Preserve the good receipt so it cannot explain the refusal's failure.
refused_batch() {
  local sample="$1" id="$2" got response
  response="$(jq -nc --arg t "$id-refused" '{query:"mutation($r:CommandBatchCreateRequest!){createCommandBatch(request:$r){batch{accepted} rejection{code}}}",
    variables:{r:{token:$t,name:"reboot",allowPartial:false}}}' | request "$cd_url" access |
    jq -ce '.createCommandBatch | select(.batch==null and .rejection.code=="BATCH_TARGET_AMBIGUOUS")')"
  got="$(jq --argjson response "$response" '.success=($response.batch.accepted==1 and $response.rejection==null)' \
    <<<"$sample" | shadow_failures)"
  [[ "$got" == '["effect"]' ]] || die "refused request failed $got"
}

# The apiprobe campaign is intentionally disabled. Derive absent paths
# independently from committed observations, not from the readiness answer.
# The conditions restate controljournal.ObservedPath. A lone command is sent before
# its verdict is computed, so its dispatch is journalled as WOULD_DEFER for a late
# verdict or floor. That committed send counts, provided it had read a floor.
missing_paths() {
  local area="$1" db="$2" paths="$3"
  sql "$db" "SELECT coalesce(jsonb_agg(jsonb_build_object('area','$area','code','PATH_OBSERVATION_MISSING','subject',path)),'[]')
    FROM (VALUES $paths) AS required(path,stage,kind,baseline)
    WHERE NOT EXISTS (SELECT 1 FROM \"$area\".control_admission_journal j
      WHERE tenant_id='$tenant' AND j.stage=required.stage AND (required.kind='' OR j.kind=required.kind)
      AND j.inserted_at > now()-interval '7 days' AND j.baseline=required.baseline AND mode='SHADOW' AND action='CONTINUE'
      AND (result IN ('ADMITTED','MANUAL_OVER_HOLD','WOULD_REFUSE')
        OR (j.stage='command_dispatch' AND result='WOULD_DEFER' AND reason IN ('VERDICT_EXPIRED','FLOOR_STALE')
          AND generation IS NOT NULL)))"
}

# Each shared instance document is a possible login to BOTH stores. A
# different service cannot answer the UID/area-bound question for that store.
inventory() { k get pods -o json | expected_writers "$config"; }

# blocking drops the owners' own pods: this build can enforce, so they block nothing.
# inventory still lists them as OWNER, because an old or damaged copy counts there.
blocking() { jq -c 'map(select(.code!="OWNER"))'; }

expected_writers() {
  jq -ce --arg dm "$dm" --arg cd "$cd_area" --arg config "$1" '
    def owner: .metadata.labels["devicechain.io/functional-area"];
    def containers: (.spec.containers[]?,.spec.initContainers[]?,.spec.ephemeralContainers[]?);
    def credentials:
      (containers | .env[]?.valueFrom.secretKeyRef.name, .envFrom[]?.secretRef.name),
      (.spec.volumes[]? | .secret.secretName, .projected.sources[]?.secret.name);
    [($dm,$cd) as $area |
      [.items[] | select(owner==$area) | containers | .env[]? |
        select(.name=="DC_RDB_USER") | .valueFrom.secretKeyRef.name // empty] as $logins |
      .items[] | select(.status.phase!="Succeeded" and .status.phase!="Failed") |
      select(owner==$area or any(credentials | strings; . as $s |
        $s==$config or startswith($config+"-mount-") or ($logins|index($s))!=null)) |
      {area:$area,subject:.metadata.name,code:(if owner==$area
        then "OWNER" else "WRITER_UNVERIFIED" end)}] |
    select(length>0)'
}

terminate_copy() {
  k delete deployment "$copy" --cascade=foreground --wait=false
  k wait --for=jsonpath='{.metadata.deletionTimestamp}' "pod/$pod" --timeout=10s
}

remove_copy() {
  k delete deployment "$copy" --ignore-not-found --wait=true --timeout=120s
  k wait --for=delete "pod/$pod" --timeout=120s
}

# v1.15/16 lack the query or fields. v1.18 answers for its UID:
# WriterBlocker checks protocol 1 before CanEnforce. The container name
# still identifies the owner after its label is removed. Shared credentials
# for the other store continue to count there as WRITER_UNVERIFIED.
mixed_additions() {
  local code=WRITER_UNVERIFIED
  case "$3" in
    v1.18.0|relabeled|v1.15.0|v1.16.0) code=LIVE_OLD_WRITER ;;
  esac
  jq -ce --arg p "$2" --arg a "$1" --arg c "$code" '
    [.[] | select(.subject==$p) | if .area==$a then .code=$c else . end] |
    select(any(.[]; .area==$a and .code==$c))'
}

# The overlap cases. DC_CLAIMS_OLD_WRITERS=0 leaves out the copies of earlier releases: a v1 pod of these
# areas cannot run beside v2.0, whose upgrade moved their schemas to logins of their own.
mixed_kinds() {
  case "${DC_CLAIMS_OLD_WRITERS:-1}" in
    1) echo "v1.18.0 relabeled v1.15.0 v1.16.0 wrong-uid unreachable terminating" ;;
    0) echo "wrong-uid unreachable terminating" ;;
    *) die "DC_CLAIMS_OLD_WRITERS must be 0 or 1" ;;
  esac
}

mixed() {
  local area kind kinds expected additions tag
  kinds="$(mixed_kinds)" || exit 1
  [[ "$kinds" == v1.18.0* ]] || echo "v1.18.0, relabeled, v1.15.0 and v1.16.0 writers: SKIPPED BY NAME, no such pod can run beside v2.0"
  for area in "$@"; do
    for kind in $kinds; do
      begin_phase mixed "$kind" "$area"
      clone "$area" "$kind"
      case "$kind" in
        v*|relabeled)
          tag="$kind"
          if [[ "$kind" == relabeled ]]; then tag="$legacy_tag"; fi
          [[ "$(candidate_wait "$area" "claim-copy=$copy" "$registry/$area:$tag")" == "$pod" ]] ||
            die "no ready $tag $area image evidence for $pod"
          forward "$pod"
          write_effect "$area" "$url" "$tag" ;;
        terminating)
          # Refresh both owners first: nothing slow may run between the
          # deletion request and the census, or the pod could be gone.
          write_effect "$dm" "$dm_url"
          write_effect "$cd_area" "$cd_url"
          wait_policy
          terminate_copy ;;
      esac
      if [[ "$kind" != terminating ]]; then
        # Journal traffic drives both policy refreshers. A long image pull
        # must not leave the untouched owner with a stale projection.
        write_effect "$dm" "$dm_url"
        write_effect "$cd_area" "$cd_url"
      fi
      additions="$(inventory | mixed_additions "$area" "$pod" "$kind")"
      expected="$(jq -c --argjson x "$additions" '.+$x' <<<"$base")"
      sleep 2
      probe "$expected"
      begin_phase recovery "$kind" "$area"
      remove_copy
      # A terminating copy can hold remove_copy for its whole grace period,
      # long enough for an owner's policy floor to age past its window.
      write_effect "$dm" "$dm_url"
      write_effect "$cd_area" "$cd_url"
      probe "$base"
      echo "$area $kind: exact blockers and no transition"
    done
  done
}

# pin_blockers <area> <code> prints the blockers a stale control's own pin adds.
# The v2.0 guard accepts only its exact trigger set on the tables it inspects,
# and a pin is a trigger: on one of those tables the guard must report it too.
# Earlier guards do not, and this rig also judges v1.18, so the store is asked:
# the owner's identity table arrives with its v2.0 guard.
pin_blockers() {
  local area="$1" db="$cd_db" successor
  if [[ "$area" == "$dm" ]]; then db="$dm_db"; fi
  case "$area $2" in
    "$dm POLICY_FLOOR_STALE"|"$cd_area COMMAND_VERDICT_STALE") ;;
    *) echo '[]'; return ;;
  esac
  successor="$(sql "$db" "SELECT to_regclass('\"$area\".control_activation_identities') IS NOT NULL")" ||
    die "could not read the $area guard version"
  case "$successor" in
    t) jq -nc --arg a "$area" '[{area:$a,code:"DATABASE_GUARD_INCORRECT",subject:""}]' ;;
    f) echo '[]' ;;
    *) die "unexpected $area guard version: $successor" ;;
  esac
}

defect() {
  local area="$1" code="$2" subject="$3" plant="$4" undo="$5" held="${6:-}" expected pinned
  begin_phase defect "$code" "$area"
  restore_db="$dm_db"
  if [[ "$area" == "$cd_area" ]]; then restore_db="$cd_db"; fi
  # A stamp's refresher rewrites it within a second, and probe re-reads
  # readiness whenever the observed paths move, seconds after the plant. A
  # stale stamp is therefore PINNED (see stale) and checked to have held from
  # before the first read to after the last: retrying until one read happens
  # to land before the refresher does is a race, not a control.
  [[ "$code" != *_STALE || -n "$held" ]] || die "the planted $code is not pinned against its refresher"
  pinned="$(pin_blockers "$area" "$code")" || die "could not tell what the $code pin adds"
  expected="$(jq -c --arg a "$area" --arg c "$code" --arg s "$subject" --argjson pin "$pinned" \
    '.+[{area:$a,code:$c,subject:$s}]+$pin' <<<"$base")"
  local blocker
  blocker="$(jq -nc --arg a "$area" --arg c "$code" --arg s "$subject" '{area:$a,code:$c,subject:$s}')"
  if [[ "$code" == PATH_OBSERVATION_MISSING ]]; then
    # Removing receipts for a path that is unobserved proves nothing, so first
    # make a qualifying observation. A path that cannot be observed leaves the
    # drill inconclusive, never green.
    local round
    for ((round=0;round<6;round++)); do
      vacuous_control "$blocker" "$(current_paths)" || break
      write_effect "$dm" "$dm_url"
      write_effect "$cd_area" "$cd_url"
      sleep 2
    done
    if vacuous_control "$blocker" "$(current_paths)"; then
      die "inconclusive: $area $subject was never observed, so its deletion control would be vacuous"
    fi
  fi
  phase_attempts=$((phase_attempts+1))
  sleep 2
  wait_policy
  # Even a disconnected exec may have committed. Every undo is replayable.
  restore="$undo"
  sql "$restore_db" "$plant" || die "could not plant $code"
  if [[ "$code" == PATH_OBSERVATION_MISSING ]]; then
    vacuous_control "$blocker" "$(current_paths)" ||
      die "removing the $subject receipts did not leave the path unobserved"
  fi
  if [[ -n "$held" ]]; then
    [[ "$(sql "$restore_db" "$held")" == t ]] || die "the planted $code is not in place"
  fi
  probe "$expected" "$blocker"
  if [[ -n "$held" ]]; then
    [[ "$(sql "$restore_db" "$held")" == t ]] || die "the planted $code did not hold through every readiness read"
  fi
  begin_phase recovery "$code" "$area"
  # A pin swallows every refresh that lands while it is installed, so it comes
  # off BEFORE the recovery writes that drive the refreshers, which then land
  # on the restored row. Other defects keep their order.
  if [[ -n "$held" ]]; then
    sql "$restore_db" "$restore"
    restore=""
  fi
  write_effect "$dm" "$dm_url"
  write_effect "$cd_area" "$cd_url"
  if [[ -n "$restore" ]]; then
    sql "$restore_db" "$restore"
    restore=""
  fi
  sleep 3
  probe "$base"
  echo "$area $code $subject: detected and restored"
}

store_controls() {
  local area table trigger definition path filter backup
  for path in shared_attribute command_enqueue command_dispatch; do
    area="$cd_area"; filter="stage='$path'"
    if [[ "$path" == shared_attribute ]]; then area="$dm"; filter="stage='attribute_observation' AND kind='DIRECT'"; fi
    table="\"$area\".control_admission_journal"
    backup="\"$area\".\"$run-backup\""
    defect "$area" PATH_OBSERVATION_MISSING "$path" \
      "BEGIN; CREATE TABLE $backup AS WITH removed AS (DELETE FROM $table WHERE tenant_id='$tenant' AND $filter RETURNING *) SELECT * FROM removed; COMMIT;" \
      "DO \$restore\$
       BEGIN
         IF to_regclass('$backup') IS NOT NULL THEN
           INSERT INTO $table SELECT * FROM $backup;
           DROP TABLE $backup;
         END IF;
       END \$restore\$;"
  done
  table="\"$dm\".entity_attributes"
  trigger=dc_enforce_control_write
  # The guards are ARMED (ENABLE ALWAYS) since the arming migrations; with no
  # tenant in ENFORCE the armed bodies pass every write.
  definition="$(sql "$dm_db" "SELECT pg_get_triggerdef(oid) FROM pg_trigger WHERE tgrelid='$table'::regclass AND tgname='$trigger' AND tgenabled='A'")"
  [[ "$definition" == CREATE* ]] || die "missing armed DM guard"
  defect "$dm" DATABASE_GUARD_MISSING "" "DROP TRIGGER $trigger ON $table" \
    "BEGIN; DROP TRIGGER IF EXISTS $trigger ON $table; $definition; ALTER TABLE $table ENABLE ALWAYS TRIGGER $trigger; COMMIT;"
  # An armed guard demoted to origin-only firing is neither state readiness accepts.
  defect "$dm" DATABASE_GUARD_INCORRECT "" "ALTER TABLE $table ENABLE TRIGGER $trigger" \
    "ALTER TABLE $table ENABLE ALWAYS TRIGGER $trigger"
  # The v1.16 guard stays installed and disabled beside the armed writer
  # triggers, because overlapping v1.16 probes compare it.
  table="\"$cd_area\".commands"
  trigger=dc_enforce_dispatch_control
  [[ "$(sql "$cd_db" "SELECT count(*) FROM pg_trigger WHERE tgrelid='$table'::regclass AND tgname='$trigger' AND tgenabled='D'")" == 1 ]] ||
    die "missing disabled v1.16 CD guard"
  defect "$cd_area" DATABASE_GUARD_INCORRECT "" "ALTER TABLE $table ENABLE TRIGGER $trigger" \
    "ALTER TABLE $table DISABLE TRIGGER $trigger"
  # The normal refreshers repair these stamps, so each is pinned while it is judged.
  stale "$dm" POLICY_FLOOR_STALE control_admission_policies synced_at tenant_id ""
  stale "$cd_area" CLAIM_FLOOR_STALE command_control_floors synced_at tenant_id,placement_epoch,incarnation ""
  # Readiness judges the verdicts of the commands active when it reads, so a
  # pinned verdict counts only while its command is still active.
  local active="SELECT id FROM \"$cd_area\".commands WHERE tenant_id='$tenant' AND deleted_at IS NULL AND status IN ('QUEUED','HELD','PARKED','SENT')"
  stale "$cd_area" COMMAND_VERDICT_STALE command_control_verdicts refresh_after tenant_id,placement_epoch,incarnation,command_id \
    "AND command_id IN ($active)" "AND bool_or(b.command_id IN ($active))"
}

# stale <area> <code> <table> <stamp column> <key columns> <predicate> [<still>]
# plants an expired stamp on the tenant's rows and PINS it until the restore.
# Every refresher is an upsert (a policy refresh, the floor sync, a verdict
# refresh) or the verdict expiry's delete, so a row trigger that keeps the
# planted stamp on UPDATE and skips the DELETE of a pinned row holds the stale
# state for as long as readiness is read, while every other column still moves.
# A row lock would hold it too, but each area's evidence pool is ONE connection
# shared with readiness, and a refresher queued on the lock would starve the read.
# Exclude writers before saving the stamps, then install the trigger and expire
# the stamps under that same lock. Commit before probing readiness so workers
# can use the evidence pool again. A refresh the pin swallows is not
# lost: the trigger records the newest stamp it was offered, and the restore
# drops the pin and writes back the later of that and the saved stamp. (A policy
# refresh is throttled for 30 s after it runs, so restoring only the saved stamp
# could leave it to expire before the refresher may run again.) Rows are matched
# on their keys, since every pinned update moves a row's ctid. <still> is an
# extra condition the planted rows must keep meeting while they are judged.
stale() {
  local area="$1" code="$2" table="\"$1\".$3" col="$4" keys="$5" predicate="$6" still="${7:-}"
  local expired="2000-01-01 00:00:00+00" backup="\"$1\".\"$run-stamps\"" pin="\"$1\".\"$run-pin\"" trigger="\"$run-pin\""
  local join="" own="" key
  for key in ${keys//,/ }; do
    join+="${join:+ AND }t.$key=b.$key"
    own+="${own:+ AND }b.$key=OLD.$key"
  done
  defect "$area" "$code" "" \
    "BEGIN;
     SET LOCAL lock_timeout = '200ms';
     SET LOCAL statement_timeout = '400ms';
     SET LOCAL idle_in_transaction_session_timeout = '1s';
     LOCK TABLE $table IN SHARE ROW EXCLUSIVE MODE;
     CREATE TABLE $backup AS SELECT $keys,$col AS stamp,NULL::timestamptz AS offered FROM $table WHERE tenant_id='$tenant' $predicate;
     GRANT SELECT, UPDATE ON $backup TO PUBLIC;
     CREATE FUNCTION $pin() RETURNS trigger LANGUAGE plpgsql AS \$pin\$
     BEGIN
       IF OLD.tenant_id = '$tenant' AND OLD.$col = '$expired' THEN
         IF TG_OP = 'DELETE' THEN RETURN NULL; END IF;
         UPDATE $backup b SET offered = greatest(b.offered, NEW.$col) WHERE $own;
         NEW.$col := OLD.$col;
       END IF;
       IF TG_OP = 'DELETE' THEN RETURN OLD; END IF;
       RETURN NEW;
     END \$pin\$;
     CREATE TRIGGER $trigger BEFORE UPDATE OR DELETE ON $table FOR EACH ROW EXECUTE FUNCTION $pin();
     UPDATE $table t SET $col='$expired' FROM $backup b WHERE $join; COMMIT;" \
    "BEGIN;
     SET LOCAL lock_timeout = '2s';
     DROP TRIGGER IF EXISTS $trigger ON $table;
     DROP FUNCTION IF EXISTS $pin();
     DO \$restore\$
     BEGIN
       IF to_regclass('$backup') IS NOT NULL THEN
         UPDATE $table t SET $col=greatest(b.stamp, b.offered) FROM $backup b WHERE $join AND t.$col='$expired';
       END IF;
     END \$restore\$;
     DROP TABLE IF EXISTS $backup; COMMIT;" \
    "SELECT count(*) > 0 AND bool_and(coalesce(t.$col = '$expired', false)) $still
     FROM $backup b LEFT JOIN $table t ON $join"
}

shadow_phases() {
  # Each runner establishes current-writer evidence and the hold before any
  # overlap or store case. Each mixed case still probes both owners.
  case "${DC_CLAIMS_PART:-}" in
    "") mixed "$dm" "$cd_area"; store_controls ;;
    "$dm"|"$cd_area") mixed "$DC_CLAIMS_PART" ;;
    store) store_controls ;;
    *) die "unknown SHADOW phase: $DC_CLAIMS_PART" ;;
  esac
}

# The controls plant their defects as the database superuser, which the raised writer floor refuses.
# Admit it here only. A raise would refuse the registration, so a floor that is still at 0 stops the rig.
admit_controls() {
  [[ "$(sql "$1" "INSERT INTO \"$2\".control_writer_generations (role_name, principal, protocol)
    SELECT r.rolname, r.oid, f.minimum_protocol FROM pg_roles r, \"$2\".control_writer_admission f
    WHERE r.rolname = session_user AND f.minimum_protocol > 0
    ON CONFLICT (role_name) DO UPDATE SET protocol = excluded.protocol RETURNING 1")" == 1 ]] || die "the $2 writer floor is not raised"
}

shadow() {
  start_shadow
  context="$1"; ns="$2"; pg="$3"; dm_db="$4"; cd_db="$5"; um_db="$6"; seed="$7"; registry="$9"
  [[ "$context" == kind-* && "$ns" == dci-* ]] || die "expected the upgrade rig kind instance"
  tenant="$(jq -er .tenant "$seed")"
  peer="$(jq -er .tenant "$8")"
  [[ "$tenant" =~ ^[a-zA-Z0-9_-]+$ && "$peer" =~ ^[a-zA-Z0-9_-]+$ && "$tenant" != "$peer" ]] || die "bad tenants"
  IFS= read -r admin_pw
  config="$ns-config"
  run="claims-$$-$RANDOM"
  tmp="$(mktemp -d)"
  pids=(); restore=""; hold=""
  cleanup_ready=true
  device="$(sql "$dm_db" "SELECT id FROM \"$dm\".devices WHERE tenant_id='$tenant' AND token='apiprobe-device' AND deleted_at IS NULL")"
  [[ "$device" =~ ^[0-9]+$ ]] || die "no seeded device"
  admit_controls "$dm_db" "$dm"
  admit_controls "$cd_db" "$cd_area"
  census
  login
  forward "$(candidate "$dm")"; dm_url="$url"
  forward "$(candidate "$cd_area")"; cd_url="$url"
  control_delta=0; control_attempts=0; planted=false; sequence=0; dm_decided=0; dm_gaps=0
  begin_phase baseline current all
  write_effect "$dm" "$dm_url"
  write_effect "$cd_area" "$cd_url"
  policy_before="$(snapshot)"
  begin_phase hold current all
  hold="$(jq -nc '{query:"mutation($r:ControlHoldPlaceRequest!){placeControlHold(request:$r){token}}",
    variables:{r:{scope:{kind:"DEVICE",token:"apiprobe-device"},points:[{kind:"ALL"}],
      expiresAt:(now+7200|todate),reason:"mixed writer SHADOW rehearsal"}}}' |
    request "$dm_url" access | jq -er '.placeControlHold.token | select(length>0)')"
  sleep 3
  write_effect "$dm" "$dm_url"
  write_effect "$cd_area" "$cd_url"
  local writers
  writers="$(inventory | blocking)"
  base="$(with_paths "$writers" "$(current_paths)")"
  probe "$base"
  shadow_phases
  begin_phase final current all
  unchanged
  [[ "$planted" == true ]] || die "live controls did not run"
  observed=true
  shadow_passed=true
  echo "DM direct writes: $dm_decided decided, $dm_gaps judged as evidence gaps"
  (( dm_decided > 0 )) || die "no DM direct write was decided: every one of $dm_gaps was an evidence gap"
  echo "SHADOW ${DC_CLAIMS_PART:-mixed writers and independent controls} passed"
}

# The RC driver supplies operations on the serving coordinator and owners. The rig
# controls the pod lifecycle, barrier order, fault schedule and verdict.
activation_sample() {
  local operation="$1" sample
  shift
  sample="$("$driver" "$operation" "$@" | jq -cse 'select(length==1) | .[0] |
    select(type=="object" and (has("skipped")|not))')" || return 1
  if [[ -n "${CLAIM_EVIDENCE:-}" ]]; then
    jq -nc --arg op "$operation" --argjson row "$sample" '{operation:$op,evidence:$row}' \
      >>"$CLAIM_EVIDENCE/activation-steps.jsonl"
  fi
  printf '%s\n' "$sample"
}

activation_fixture() {
  "${CLAIM_PYTHON:-python3}" "$(dirname "${BASH_SOURCE[0]}")/claim_fault_fixtures.py" "$@"
}

isolate_writer() {
  local source dest owner
  owner="$(k get pods -l "devicechain.io/functional-area=$um,!claim-rig" -o json |
    jq -er '.items | select(length==1) | .[0].metadata.name')"
  source="$(k get pod "$owner" -o json | jq -er '.status.podIP | select(test("^[0-9.]+$"))')"
  dest="$(k get pod "$pod" -o json | jq -er '.status.podIP | select(test("^[0-9.]+$"))')"
  firewall_node="$(k get pod "$pod" -o jsonpath='{.spec.nodeName}')"
  [[ "$firewall_node" == "${context#kind-}-control-plane" ]] || die "writer is outside the disposable kind node"
  firewall=(-s "$source" -d "$dest" -p tcp --dport 8080 -m comment --comment "$run" -j DROP)
  docker exec "$firewall_node" iptables -w -I FORWARD "${firewall[@]}"
}

restore_writer_network() {
  if (( ${#firewall[@]} )); then
    docker exec "$firewall_node" iptables -w -D FORWARD "${firewall[@]}" || return 1
    firewall=()
  fi
}

activation() {
  local driver="$1" area kind expected step owner uid replacement ack facts barriers='[]' evidence
  local held contention both ota drained additions waiter blocker pg
  local firewall_node="" firewall=()
  context="$2"; ns="$3"; tenant="$4"; peer="$5"
  [[ -x "$driver" && "$context" == kind-* && "$ns" == dci-* && -n "$tenant" && -n "$peer" && "$peer" != "$tenant" ]] ||
    die "activation requires the RC adapter and two distinct tenants in a disposable kind instance"
  [[ -r "${CLAIM_BRIDGE_DEPLOYMENTS:-}" ]] || die "activation requires the released bridge's pinned pod templates"
  [[ -n "${CLAIM_PG:-}" && -n "${CLAIM_DM_DB:-}" ]] || die "activation requires access to the DM PostgreSQL store"
  pg="$CLAIM_PG"
  export CLAIM_CONTEXT="$context" CLAIM_NAMESPACE="$ns" CLAIM_TENANT="$tenant" CLAIM_PEER="$peer"
  run="claims-$$-$RANDOM"
  config="$ns-config"
  registry=ghcr.io/devicechain-io
  trap 'trap "" INT TERM HUP; rc=0; restore_writer_network || rc=1
    k delete deployment -l "claim-rig=$run" --cascade=foreground --wait=true --timeout=120s || rc=1
    if (( rc )); then exit "$rc"; fi' EXIT
  trap_signals
  activation_sample readiness | judge_readiness '[]'
  for area in "$dm" "$cd_area"; do
    for kind in bridge bridge-relabeled wrong-uid isolated unreachable terminating; do
      clone "$area" "$kind"
      case "$kind" in
        isolated)
          activation_sample readiness | judge_readiness '[]'
          isolate_writer ;;
        terminating)
          activation_sample readiness | judge_readiness '[]'
          terminate_copy ;;
      esac
      expected=WRITER_UNVERIFIED
      case "$kind" in bridge|bridge-relabeled) expected=LIVE_OLD_WRITER ;; esac
      sleep 2
      additions="$(inventory | jq -ce --arg p "$pod" --arg a "$area" --arg c "$expected" '
        [.[] | select(.subject==$p) | .code=(if .area==$a then $c else "WRITER_UNVERIFIED" end)] |
        select(any(.[]; .area==$a and .code==$c))')"
      activation_sample readiness | judge_readiness "$additions"
      activation_sample request-blocked | activation_fixture blocked
      restore_writer_network
      remove_copy
      activation_sample readiness | judge_readiness '[]'
    done
  done
  held="$(activation_sample hold-old-sql-and-grants)"
  jq -e '.oldSQLPID | type=="number" and .>0 and floor==.' <<<"$held" >/dev/null
  activation_fixture grants HELD sent ota <<<"$held"
  "$driver" request-enforce
  contention="$(activation_sample wait-prepare-contention)"
  jq -e --argjson held "$held" '.blockedBy==$held.oldSQLPID and
    (.preparePID | type=="number" and .>0 and floor==.) and .preparePID!=.blockedBy' <<<"$contention" >/dev/null
  activation_fixture grants PREPARE sent ota <<<"$contention"
  jq -e --argjson held "$held" '.outstanding==$held.outstanding' <<<"$contention" >/dev/null
  waiter="$(jq -er .preparePID <<<"$contention")"
  blocker="$(jq -er .blockedBy <<<"$contention")"
  [[ "$waiter" =~ ^[0-9]+$ && "$blocker" =~ ^[0-9]+$ ]] || die "invalid PostgreSQL PID"
  [[ "$(sql "$CLAIM_DM_DB" "SELECT $blocker = ANY(pg_blocking_pids($waiter))")" == t ]] ||
    die "PostgreSQL did not observe PREPARE waiting for the held bridge transaction"
  "$driver" release-old-sql
  for step in PREPARE QUIESCE COMMIT "$dm" "$cd_area"; do
    owner="$("$driver" wait-barrier "$step")"
    uid="$(coordinator_uid "$owner")"
    k delete pod "$owner" --grace-period=0 --force --wait=true
    replacement="$("$driver" wait-recovery "$step")"
    ack="$(activation_sample read-barrier "$step" | jq -ce --arg s "$step" --arg old "$uid" \
      --arg new "$(coordinator_uid "$replacement")" \
      'select(.step==$s and .workerUID==$new) + {beforeUID:$old,afterUID:$new}')"
    barriers="$(jq -ce --argjson row "$ack" '.+[$row]' <<<"$barriers")"
    "$driver" resume "$step"
    if [[ "$step" == PREPARE ]]; then
      both="$(activation_sample wait-drain sent ota)"
      activation_fixture grants DRAIN sent ota <<<"$both"
      jq -e --argjson held "$held" '.outstanding==$held.outstanding' <<<"$both" >/dev/null
      "$driver" release-sent
      ota="$(activation_sample wait-drain ota)"
      activation_fixture grants DRAIN ota <<<"$ota"
      jq -e --argjson held "$held" '.outstanding.ota==$held.outstanding.ota' <<<"$ota" >/dev/null
      "$driver" release-ota
      drained="$(activation_sample wait-drain)"
      activation_fixture grants DRAIN <<<"$drained"
      jq -e --argjson held "$held" '.observedAt >= $held.otaExpiresAt' <<<"$drained" >/dev/null
    fi
  done
  "$driver" held-bulk-command-and-missing-evidence
  for area in "$dm" "$cd_area"; do
    clone "$area" bridge
    activation_sample legacy-write "$area" "$pod" | activation_fixture legacy "$area" "$pod"
    remove_copy
  done
  "$driver" return-shadow-and-retry
  facts="$(activation_sample observations)"
  evidence="$(jq -ce --arg t "$tenant" --arg p "$peer" --argjson b "$barriers" \
    'select(.tenant==$t and .peer==$p) + {barriers:$b}' <<<"$facts")"
  activation_controls "$evidence"
  activation_fixture effects <<<"$evidence"
  if [[ -n "${CLAIM_EVIDENCE:-}" ]]; then printf '%s\n' "$evidence" >"$CLAIM_EVIDENCE/activation.json"; fi
  echo "Activation, recovery and return to SHADOW passed"
}

coordinator_uid() {
  k get pod "$1" -o json | jq -er --arg um "$um" \
    'select(.metadata.labels["devicechain.io/functional-area"]==$um) | .metadata.uid | select(length>0)'
}

case "${1:-}" in
  selftest) selftest ;;
  selftest-overlap)
    case "${2:-}" in
      bridge|v1.18.0|relabeled|wrong-uid|isolated|unreachable|terminating) selftest_overlap "$2" ;;
      *) die "unknown overlap fixture" ;;
    esac ;;
  shadow) shift; shadow "$@" ;;
  activation) shift; activation "$@" ;;
  *) die "usage: bash hack/claim-activation-rig.sh selftest | shadow (via upgrade-rig.sh claims) | activation ADAPTER CONTEXT NAMESPACE TENANT PEER" ;;
esac
