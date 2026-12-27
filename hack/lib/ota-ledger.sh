# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
# Sourced by ota-rig.sh; it reads and writes that script's variables, which this file cannot see assigned.
# shellcheck disable=SC2034,SC2154

# Each label owns its own assertions. jq/IO errors are gate errors, never a planted red.
ledger_problems() {
  jq -r "$RFC3339_JQ"'
    def check($tag; condition): if condition then empty else $tag end;
    def closed($state): .bulkChange | .dispatch == $state and .evidence == "CLOSED";
    def occupied: .dispatching + .awaitingEvidence + .ambiguous;
    def result($line; $state):
      .deviceToken == $line.targetToken and .token == $line.otaAssignmentToken
      and .attempt.token == $line.otaAttemptToken and .attempt.state == $state;
    def confirmed: .posting == "POSTED" and .settlement == "CONFIRMED"
      and .code == "UPDATED" and .evidenceRevision > 0;
    # Only the canary has a place in the order: the lines behind it post concurrently.
    def canaryfirst: sort_by(.createdAt | inst) | .[0].deviceToken == "ota-dev-4";
    # maxInFlight is 1: no assignment begins before the one ahead of it made its last report.
    def serial:
      sort_by(.createdAt | inst) as $a
      | all($a[]; (.createdAt | inst) <= (.attempt.lastReportAt | inst))
        and all(range(1; $a | length); ($a[.].createdAt | inst) >= ($a[.-1].attempt.lastReportAt | inst));
    # The first history entry of each confirmed line, so a replay cannot hide behind the original.
    def assigned: . as $c | [$c.samples[-1].bulkChangeLines.results[] as $line
      | select($line | confirmed) | first($c.history[] | select(result($line; "UPDATED")))];
    def denied:
      (.data == null or all(.data[]; . == null)) and
      (.errors | type == "array" and length == 1 and .[0].message == "forbidden: missing required authority");
    # After the canary the lines post concurrently: either held device may be the one that goes.
    def unheard: .bulkChangeLines.results[1:][] | select((.targetToken | IN("ota-dev-2","ota-dev-4"))
      and .posting == "POSTED" and .settlement == "AMBIGUOUS" and .code == "UNKNOWN");
    def silent:
      .bulkChange.evidence == "OPEN" and .bulkChange.progress.ambiguous == 1
      and (.bulkChange.progress | occupied) == 1
      and ([.bulkChangeLines.results[].posting] | sort) == ["PLANNED","POSTED","POSTED"]
      and (.bulkChangeLines.results[0] | confirmed)
      and ([unheard] | length == 1);
    check("L1"; .complete as $c
      | ($c.samples[-1] | closed("DISPATCHED"))
        and any($c.samples[].bulkChange.progress; (occupied) == 1)
        and ($c.samples[-1].bulkChange.progress.confirmed == 4)
        and ($c.samples[-1].bulkChangeLines.results | map(.targetToken)) == ["ota-dev-4","ota-dev-1","ota-dev-2","ota-dev-3"]
        and ($c | assigned | length == 4)
        and ($c.binaries | length == 4 and all(.[]; .version == "1.0.1" and .digest == $c.digest))
        and $c.exportState == "CLOSED"),
    check("L2"; .restart as $r
      | ($r.reserved.bulkChangeLines.results | map(.posting)) == ["DISPATCHING","PLANNED","PLANNED","PLANNED"]
        and ($r.reserved.bulkChangeLines.results[0] | .targetToken == "ota-dev-4" and .otaAssignmentToken == null)
        and ($r.before | type == "string" and length > 0) and ($r.after | type == "string" and length > 0)
        and $r.before != $r.after
        and ([.complete.history[].deviceToken] | sort) == ["ota-dev-1","ota-dev-2","ota-dev-3","ota-dev-4"]
        and ([.complete.history[].attempt.state] | all(. == "UPDATED"))
        and (.complete.binaries | map(.boots)) == [1,1,1,1]),
    check("L3"; .unknown as $u
      | first(($u.held[-1] | unheard), {targetToken: ""}) as $line
      | ($u.held | length == 2 and all(.[]; silent))
        and ($u.history | map(.deviceToken) | sort) == (["ota-dev-1", $line.targetToken] | sort)
        and any($u.history[]; result($line; "UNKNOWN"))
        and $u.running == "" and $u.canaryVersion == "1.0.4" and $u.queuedVersion == "1.0.1"),
    check("L4"; .abort as $a
      | ($a.before.state | IN("UPDATING","REBOOTING"))
        and ($a.cut | .dispatch == "ABORTED" and .evidence == "OPEN")
        and ($a.final | closed("ABORTED"))
        and ($a.final.bulkChangeLines.results | map(.posting)) == ["POSTED","CANCELLED"]
        and ($a.final.bulkChangeLines.results[0] | confirmed)
        and ($a.final.bulkChangeLines.results[0] as $line
          | $a.history | length == 1 and all(.[]; result($line; "UPDATED") and .attempt.token == $a.before.token))
        and $a.runningVersion == "1.0.4" and $a.queuedVersion == "1.0.1"),
    check("L5"; .visibility
      | .readerDevice == "ota-dev-1"
        and (.detail | denied)
        and (.lines | denied)
        and all(.list, .filtered; .pagination.totalRecords == 0 and .results == [])
        and (.export | .ready == false and .code == "forbidden" and .downloadRoute == null and .evidenceState == "")
        and .http == "403" and .body == "forbidden"),
    check("L6"; .complete | assigned | canaryfirst),
    check("L7"; .complete
      | all(.samples[].bulkChange.progress; (occupied) <= 1) and (assigned | serial))
  ' "$1"
}

ledger_controls() {
  local good="$1" dir="$2" defect got i
  local -a defects=(
    '.complete.binaries[0].version = "1.0.0"'                        # a device still runs the old image
    '.complete.history += [.complete.history[0] | .token = "duplicate" | .attempt.token = "duplicate-attempt"]'                    # replay creates a second assignment
    '.unknown.held[1].bulkChangeLines.results[2].posting = "DISPATCHING"'             # another line reserves the occupied slot
    '.abort.history += [{deviceToken:"ota-dev-4"}]'                  # assigns the cancelled line
    '.visibility.list.pagination.totalRecords = 1'                   # reveals the hidden row in a total
    # another device goes before the canary, still one at a time
    '.complete.history |= (.[0] as $a | .[3] as $b
      | .[0].createdAt = $b.createdAt | .[0].attempt.lastReportAt = $b.attempt.lastReportAt
      | .[3].createdAt = $a.createdAt | .[3].attempt.lastReportAt = $a.attempt.lastReportAt)'
    '.complete.history[1].createdAt = .complete.history[0].createdAt'   # two devices open at once
  )
  got="$(ledger_problems "$good")" || fail "ledger judge could not read $good"
  [[ -z "$got" ]] || fail "ledger evidence $good failed $got"
  for i in "${!defects[@]}"; do
    defect="L$((i+1))"
    jq "${defects[i]}" "$good" >"$dir/bad-$defect.json"
    got="$(ledger_problems "$dir/bad-$defect.json")" || fail "$defect control crashed"
    [[ "$got" == "$defect" ]] || fail "$defect control expected only $defect, got '${got:-green}'"
    red "$defect planted evidence defect -> only $defect rejected"
  done
}

ledger_vars() { jq -nc --arg t "$ledger_change" '{t:$t}'; }
ledger_snapshot() {
  dmq 'query($t:String!){
    bulkChange(token:$t){dispatch evidence progress{planned dispatching awaitingEvidence ambiguous confirmed}}
    bulkChangeLines(token:$t,criteria:{pageNumber:1,pageSize:10}){
      results{ordinal targetToken posting settlement code evidenceRevision otaAssignmentToken otaAttemptToken}}}' "$(ledger_vars)"
}

ledger_wait() {
  local condition="$1" deadline=$((SECONDS + 240))
  while ((SECONDS < deadline)); do
    ledger_latest="$(ledger_snapshot)" || fail "ledger $ledger_change snapshot failed"
    printf '%s\n' "$ledger_latest" >>"$ledger_dir/$ledger_change.ndjson"
    if jq -e "$condition" >/dev/null <<<"$ledger_latest"; then return; fi
    sleep 2
  done
  fail "ledger $ledger_change timed out waiting for $condition; see $ledger_dir"
}

ledger_create() {
  ledger_change="$1"
  local artifact="$2" request
  shift 2
  request="$(jq -nc --arg t "$ledger_change" --arg a "$artifact" '$ARGS.positional | {r:{
    token:$t,name:$t,kind:"ota.assign",deviceTokens:.,otaAssign:{artifactToken:$a,canaryFirst:true,maxInFlight:1}}}' --args "$@")"
  ledger_approval="$(dmq 'mutation($r:BulkChangeCreateRequest!){createBulkChange(request:$r){dispatch contractDigest}}' "$request")"
  jq -e '.createBulkChange | .dispatch == "READY" and (.contractDigest | length > 0)' >/dev/null <<<"$ledger_approval" ||
    fail "ledger $ledger_change did not seal in READY"
}
ledger_start() {
  dmq 'mutation($t:String!,$d:String!){startBulkChange(token:$t,contractDigest:$d){dispatch}}' \
    "$(jq -c --arg t "$ledger_change" '{t:$t,d:.createBulkChange.contractDigest}' <<<"$ledger_approval")" >/dev/null
}
ledger_history() {
  local artifact="$1" history
  history="$(updq '{updateAssignments(criteria:{pageNumber:1,pageSize:100}){
    pagination{totalRecords} results{deviceToken token createdAt artifact{token} attempt{token state lastReportAt}}}}')"
  jq -ec --arg a "$artifact" '.updateAssignments | select(.pagination.totalRecords == (.results | length))
    | [.results[] | select(.artifact.token == $a)] | sort_by(.deviceToken)' <<<"$history"
}
ledger_version() { describe_running "$(wait_payload "$1")" | jq -er .version; }
ledger_hold_reboot() {
  ledger_stopped="$(dx cat "/dev$1/boot.pid")"
  [[ "$ledger_stopped" =~ ^[1-9][0-9]*$ ]] || fail "device $1 has no launcher PID"
  # The old binary reports INSTALLING and REBOOTING; the replacement cannot report RUNNING.
  dx kill -STOP "$ledger_stopped"
}

ledger_dm_container() {
  k -n "$namespace" get pods -l "$ledger_dm_selector" -o json |
    jq -er '[.items[].status.containerStatuses[]? | select(.name == "device-management" and .ready)
      | .containerID | split("://")[1]] | select(length == 1) | .[0]'
}
ledger_restart() {
  local before after="" deadline
  # Seal with a healthy peer. Take it down before start to hold the committed reservation
  # without racing the remote assignment or changing the driver's transaction.
  ledger_peer_replicas="$(k -n "$namespace" get deploy update-management -o jsonpath='{.spec.replicas}')"
  [[ "$ledger_peer_replicas" =~ ^[1-9][0-9]*$ ]] || fail "update-management has no replicas to restore"
  k -n "$namespace" scale deploy/update-management --replicas=0 >/dev/null
  k -n "$namespace" wait --for=delete pod -l "$um_selector" --timeout=180s >/dev/null
  ledger_start
  ledger_wait '.bulkChangeLines.results[0].posting == "DISPATCHING"'
  printf '%s\n' "$ledger_latest" >"$ledger_dir/reserved.json"
  before="$(ledger_dm_container)" || fail "ledger needs one Ready device-management container on the rig node"
  dk exec "$cluster-control-plane" crictl stop --timeout 0 "$before"
  deadline=$((SECONDS + 240))
  while ((SECONDS < deadline)); do
    after="$(ledger_dm_container)" || after=""
    if [[ -n "$after" && "$after" != "$before" ]]; then break; fi
    sleep 2
  done
  [[ -n "$after" && "$after" != "$before" ]] || fail "device-management did not restart"
  jq -n --arg before "$before" --arg after "$after" --slurpfile r "$ledger_dir/reserved.json" \
    '{before:$before,after:$after,reserved:$r[0]}' >"$ledger_dir/restart.json"
  k -n "$namespace" scale deploy/update-management --replicas="$ledger_peer_replicas" >/dev/null
  ledger_peer_replicas=""
  wait_downloads_configured true
}
ledger_export() {
  local meta route trust issuer
  gql "$dm/admin/graphql" "$admin_token" 'mutation{initializeBulkChangeEvidenceIssuer}' >/dev/null
  trust="$(gql "$dm/admin/graphql" "$admin_token" '{bulkChangeEvidenceTrust{issuerId document}}')"
  issuer="$(jq -er .bulkChangeEvidenceTrust.issuerId <<<"$trust")"
  # The document is canonical JSON ending in its own LF, and verify accepts exactly one.
  printf '%s\n' "$(jq -er .bulkChangeEvidenceTrust.document <<<"$trust" | tr -d '\r')" >"$ledger_dir/trust.json"
  meta="$(dmq 'query($t:String!){bulkChangeEvidenceExport(token:$t){ready downloadRoute}}' "$(ledger_vars)")"
  route="$(jq -er '.bulkChangeEvidenceExport | select(.ready) | .downloadRoute' <<<"$meta")"
  [[ "$route" == "/api/device-management/bulk-change-evidence?token=$ledger_change" ]] || fail "unexpected evidence route: $route"
  ledger_export_route="$route"
  curl_api --fail -H "Authorization: Bearer $tenant_token" "$api$route" -o "$(winpath "$ledger_dir/change.dcevidence")"
  "$dcctl" bulk-change evidence verify "$(winpath "$ledger_dir/change.dcevidence")" \
    --trust "$(winpath "$ledger_dir/trust.json")" --issuer "$issuer" --tenant "$tenant" --change "$ledger_change" \
    >"$ledger_dir/verify.txt" || fail "ledger evidence verification failed"
}

ledger_visibility() {
  local email="reader@$tenant.test" pw ident access vars detail lines list filtered meta code
  pw="$(openssl rand -base64 24 | tr -d '/+=')Aa1"
  adm 'mutation($r:AdminRoleCreateRequest!){createRole(request:$r){token}}' \
    "$(jq -nc --arg t "$tenant" '{r:{scope:"tenant",token:$t,authorities:["device:read","fleet:export-evidence"]}}')" >/dev/null
  adm 'mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}' \
    "$(jq -nc --arg e "$email" --arg p "$pw" '{e:$e,p:$p}')" >/dev/null
  adm 'mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:[$t]){email}}' \
    "$(jq -nc --arg e "$email" --arg t "$tenant" '{e:$e,t:$t}')" >/dev/null
  ident="$(login "$email" "$pw")"
  access="$(gql "$um/graphql" - 'mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}' \
    "$(jq -nc --arg i "$ident" --arg t "$tenant" '{i:$i,t:$t}')" | jq -er .selectTenant.accessToken)"
  vars="$(ledger_vars)"
  detail="$(gql_response "$dm/graphql" "$access" 'query($t:String!){bulkChange(token:$t){token progress{confirmed}}}' "$vars")"
  lines="$(gql_response "$dm/graphql" "$access" 'query($t:String!){bulkChangeLines(token:$t,criteria:{pageNumber:1,pageSize:10}){results{targetToken}}}' "$vars")"
  list="$(gql "$dm/graphql" "$access" '{devicesByToken(tokens:["ota-dev-1"]){token}
    bulkChanges(criteria:{pageNumber:1,pageSize:10}){results{token} pagination{totalRecords}}}')"
  filtered="$(gql "$dm/graphql" "$access" '{bulkChanges(criteria:{pageNumber:1,pageSize:10,kind:"ota.assign"}){results{token} pagination{totalRecords}}}')"
  meta="$(gql "$dm/graphql" "$access" 'query($t:String!){bulkChangeEvidenceExport(token:$t){ready evidenceState code downloadRoute}}' "$vars")"
  code="$(curl_api -H "Authorization: Bearer $access" "$api$ledger_export_route" -w '%{http_code}' -o "$(winpath "$ledger_dir/reader-response")")"
  jq -n --argjson detail "$detail" --argjson lines "$lines" --argjson list "$list" --argjson filtered "$filtered" \
    --argjson meta "$meta" --arg http "$code" --arg body "$(tr -d '\r\n' <"$ledger_dir/reader-response")" \
    '{readerDevice:$list.devicesByToken[0].token,detail:$detail,lines:$lines,list:$list.bulkChanges,
      filtered:$filtered.bulkChanges,export:$meta.bulkChangeEvidenceExport,http:$http,body:$body}' >"$ledger_dir/visibility.json"
}

ledger_abort() {
  ledger_create abort fw-104 ota-dev-3 ota-dev-4
  ledger_hold_reboot 3
  ledger_start
  ledger_wait '.bulkChangeLines.results[0].code | IN("UPDATING","REBOOTING")'
  local before cut
  before="$(assignment_json "$(jq -er '.bulkChangeLines.results[0].otaAssignmentToken' <<<"$ledger_latest")")"
  cut="$(dmq 'mutation($t:String!){abortBulkChange(token:$t){dispatch evidence}}' "$(ledger_vars)")"
  dx kill -CONT "$ledger_stopped"
  ledger_stopped=""
  ledger_wait '.bulkChange.evidence == "CLOSED"'
  jq -n --argjson before "$before" --argjson cut "$cut" --argjson final "$ledger_latest" \
    --argjson history "$(ledger_history fw-104)" --arg running "$(ledger_version 3)" --arg queued "$(ledger_version 4)" \
    '{before:$before.attempt,cut:$cut.abortBulkChange,final:$final,history:$history,runningVersion:$running,queuedVersion:$queued}' >"$ledger_dir/abort.json"
}
ledger_unknown() {
  # Default install and reboot deadlines are an hour. Like M6, shorten the window on this rig
  # instance; the production reducer still makes the timeout decision.
  helm_ns="$(helm --kubeconfig "$kubeconfig" --kube-context "$kube_context" list -A -o json |
    jq -er --arg r "$helm_release" '.[] | select(.name == $r) | .namespace')"
  [[ -n "$helm_ns" ]] || fail "no helm release $helm_release on $cluster"
  n7_restore_rev="$(helm --kubeconfig "$kubeconfig" --kube-context "$kube_context" -n "$helm_ns" \
    history "$helm_release" -o json | jq -er '.[-1].revision')"
  helm --kubeconfig "$kubeconfig" --kube-context "$kube_context" -n "$helm_ns" upgrade "$helm_release" \
    "$(winpath "$repo_root/deploy/helm/devicechain")" --reuse-values \
    --set-json 'functionalAreas.update-management.config.updates.sweepIntervalSeconds=5' \
    --set-json 'functionalAreas.update-management.config.updates.deadlines={"installSeconds":30,"confirmSeconds":30}' >/dev/null
  wait_downloads_configured true
  ledger_create unknown fw-104 ota-dev-1 ota-dev-2 ota-dev-4
  # Hold both devices behind the canary: whichever the driver sends first takes the only slot.
  ledger_hold_reboot 2
  ledger_stopped2="$ledger_stopped"
  ledger_hold_reboot 4
  ledger_start
  ledger_wait 'any(.bulkChangeLines.results[]; .code == "UNKNOWN")'
  local first="$ledger_latest" running canaryVersion queuedVersion held queued
  held="$(jq -er '[.bulkChangeLines.results[] | select(.code == "UNKNOWN") | .targetToken][0] | ltrimstr("ota-dev-")' <<<"$first")"
  queued=$((6 - held))
  sleep 20
  ledger_wait 'true'
  running="$(payload_pid "$held")"
  canaryVersion="$(ledger_version 1)"
  queuedVersion="$(ledger_version "$queued")"
  jq -n --argjson first "$first" --argjson last "$ledger_latest" --argjson history \
    "$(ledger_history fw-104 | jq -c '[.[] | select(.deviceToken != "ota-dev-3")]')" \
    --arg running "$running" --arg canary "$canaryVersion" --arg queued "$queuedVersion" \
    '{held:[$first,$last],history:$history,running:$running,canaryVersion:$canary,queuedVersion:$queued}' >"$ledger_dir/unknown.json"
  dx kill -KILL "$ledger_stopped" "$ledger_stopped2"
  ledger_stopped=""
  ledger_stopped2=""
  helm --kubeconfig "$kubeconfig" --kube-context "$kube_context" -n "$helm_ns" rollback "$helm_release" "$n7_restore_rev" >/dev/null
  n7_restore_rev=""
  wait_downloads_configured true
}

step9_ledger() {
  need helm
  [[ -x "$dcctl" ]] || fail "ledger needs dcctl from the rig build"
  local n pid digest base tag area image
  [[ -f "$state_dir/image-tag" ]] || fail "ledger needs an instance from rig 'up'"
  tag="$(tr -d '\r\n' <"$state_dir/image-tag")"
  for area in device-management user-management update-management; do
    image="$(k -n "$namespace" get deploy "$area" -o jsonpath='{.spec.template.spec.containers[0].image}')"
    [[ -n "$tag" && "$(image_tag "$image")" == "$tag" ]] || fail "$area image $image is not the rig build $tag"
    note "$area image: $image"
  done
  tenant="ledger-$(date -u +%Y%m%d%H%M%S)-$RANDOM"
  member_email="ota-rig@$tenant.test"
  ledger_dir="$state_dir/$tenant"
  mkdir "$ledger_dir"
  say "STEP 9: fleet ledger on $tenant; evidence in $ledger_dir"
  note "git HEAD $(git -C "$repo_root" rev-parse HEAD); ledger script blob $(git -C "$repo_root" hash-object hack/lib/ota-ledger.sh)"
  step2_provision
  dmq '{bulkChangeReadiness{kindAvailability{kind requiredDriverProtocol available}}}' >"$ledger_dir/readiness.json"
  jq -e '.bulkChangeReadiness.kindAvailability | any(.[]; .kind == "ota.assign" and .requiredDriverProtocol == 4 and .available)' \
    "$ledger_dir/readiness.json" >/dev/null || fail "ota.assign is unavailable; see $ledger_dir/readiness.json"
  ledger_dm_selector="$(k -n "$namespace" get deploy device-management -o json |
    jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")')"
  publish fw-101 ota-device 1.0.1 "$images/ota-device-1.0.1" ecdsa
  publish fw-104 ota-device 1.0.4 "$images/ota-device-1.0.4" ecdsa
  start_container
  base="$(reports_total)"
  for n in 1 2 3 4; do create_device "$n"; start_device "$n"; done
  for n in 1 2 3 4; do [[ "$(ledger_version "$n")" == 1.0.0 ]] || fail "device $n baseline"; done
  wait_heard "$base" 4

  ledger_create complete fw-101 ota-dev-4 ota-dev-1 ota-dev-2 ota-dev-3
  ledger_restart
  ledger_wait '.bulkChange.evidence == "CLOSED"'
  for n in 1 2 3 4; do
    pid="$(wait_payload "$n")"
    digest="$(dx sha256sum "/proc/$pid/exe" | cut -d' ' -f1)"
    jq -nc --arg version "$(describe_running "$pid" | jq -er .version)" --arg digest "$digest" \
      --argjson boots "$(dx grep -c 'version 1[.]0[.]1 .* bootId ' "/dev$n/device.log" || true)" \
      '{version:$version,digest:$digest,boots:$boots}' >>"$ledger_dir/binaries.ndjson"
  done
  ledger_export
  jq -n --slurpfile samples "$ledger_dir/complete.ndjson" --slurpfile binaries "$ledger_dir/binaries.ndjson" \
    --argjson history "$(ledger_history fw-101)" --arg digest "$(openssl dgst -sha256 -r "$images/ota-device-1.0.1" | cut -d' ' -f1)" \
    --arg exportState "$(sed -n 's/^Evidence state //p' "$ledger_dir/verify.txt" | tr -d '\r')" \
    '{samples:$samples,binaries:$binaries,history:$history,digest:$digest,exportState:$exportState}' >"$ledger_dir/complete.json"
  ledger_visibility
  ledger_abort
  ledger_unknown
  jq -n --slurpfile complete "$ledger_dir/complete.json" --slurpfile restart "$ledger_dir/restart.json" \
    --slurpfile unknown "$ledger_dir/unknown.json" --slurpfile abort "$ledger_dir/abort.json" --slurpfile visibility "$ledger_dir/visibility.json" \
    '{complete:$complete[0],restart:$restart[0],unknown:$unknown[0],abort:$abort[0],visibility:$visibility[0]}' >"$ledger_dir/good.json"
  ledger_controls "$ledger_dir/good.json" "$ledger_dir"
  pass "L1-L7 fleet ledger evidence verified in $ledger_dir"
}

cmd_ledger() {
  need kind; need kubectl; need docker; need jq; need curl; need openssl; need helm
  cluster_exists || fail "kind cluster $cluster does not exist; run 'hack/ota-rig.sh up'"
  offline_controls
  discover
  step1_download_base
  build_images
  step9_ledger
}
