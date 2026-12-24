#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
# The parent rig owns the deployment, CLI and receipt settings.
# shellcheck disable=SC2154,SC2034,SC2030,SC2031,SC2329

v20_watch_pid=''
overlap_pid='' overlap_forward='' overlap_dir=''
overlap_probe="$repo_root/hack/lib/upgrade-overlap.py"

# From v1.18 the upgrade stops the instance, so no old pod serves beside a new one and dcctl refuses a
# retained copy. The live overlap probe is for a rolling upgrade.
v20_stops_first() { [[ "$baseline_tag" == v1.18.* ]]; }

v20_pause_count() {
  python3 "$repo_root/hack/lib/upgrade-pause-count.py" "$@"
}

selftest_v20() {
  selftest_v20_shell
  (cd "$repo_root/backend/cli" && go test -count=1 -timeout 10m ./internal/v118rig -run 'TestV20RecordedEvidence|TestMissingEvidence')
}

selftest_v20_shell() (
  python3 "$overlap_probe" selftest
  local v20_dir target_tag=v2.0.0-rc.1 baseline_tag=v1.18.0
  local instance=fixture oldpod_label=fixture-copy image=ghcr.io/devicechain-io/automation:v2.0.0-rc.1 digest
  v20_dir="$(mktemp -d)"
  trap 'rm -rf "$v20_dir"' EXIT
  helm_fingerprint() { echo 'dc-fixture 1 deployed'; }
  v20_release_sample() {
    local tag="$baseline_tag" status=deployed revision=1
    if [[ -e "$v20_dir/retry-ok" ]]; then
      tag="$target_tag" revision=2
    elif [[ -e "$v20_dir/step-ran" ]]; then
      tag="$target_tag"
    elif [[ -e "$v20_dir/first-started" ]]; then
      tag="$target_tag" status=pending-upgrade revision=2
    fi
    jq -nc --arg tag "$tag" --arg status "$status" --argjson revision "$revision" \
      '{uid:"fixture",declared:$tag,status:$status,revision:$revision}'
  }
  kubectl() { [[ "$*" == '--context=kind-fixture -n dc-system delete secret sh.helm.release.v1.dc-fixture.v2' ]] && touch "$v20_dir/step-ran"; }
  wait_for_every_api() { :; }
  v20_record() {
    [[ "$*" == 'interrupted-upgrade INTERRUPTED_UPGRADE_NOT_RECOVERED' ]] || fail "wrong control dispatched"
    jq -e '.killed == 137 and .retried == 0 and .ready and .cut.status == "pending-upgrade" and .after.status == "deployed" and
      .refusal.exit == 1 and .refusal.named and .refusal.state == .cut and .stepExit == 0 and
      .stepped.status == "deployed" and .stepped.revision == .before.revision' \
      "$v20_dir/interrupted-upgrade.json" >/dev/null || fail "wrong interruption observations"
    jq -e '.after == .cut and .retried == 1 and (.ready | not)' "$v20_dir/interrupted-upgrade.control.json" >/dev/null ||
      fail "wrong stuck-retry control"
    [[ "$(<"$v20_dir/printed-step.txt")" == 'kubectl --context=kind-fixture -n dc-system delete secret sh.helm.release.v1.dc-fixture.v2' ]] ||
      fail "the printed step was not the one run"
  }
  v20_interrupt bash -c '
    dir=$1; shift
    n=$(cat "$dir/count" 2>/dev/null || echo 0); n=$((n + 1)); echo "$n" >"$dir/count"
    printf "%s\n" "$@" >"$dir/argv.$n"
    case $n in
    1) touch "$dir/first-started"; exec sleep 60 ;;
    2) cat <<'"'"'MSG'"'"'
release dc-fixture in namespace dc-system is pending-upgrade at revision 2: a Helm apply of it has not finished, and Helm refuses another upgrade over it. Do NOT run `helm rollback` and do not use `--atomic`. Make sure no other dcctl run is applying it; if it was abandoned, delete the stuck revision record (`kubectl --context=kind-fixture -n dc-system delete secret sh.helm.release.v1.dc-fixture.v2`), which leaves the last deployed revision in place. Then rerun the dcctl command you ran with the same arguments and flags. Nothing has been changed
MSG
       exit 1 ;;
    *) touch "$dir/retry-ok" ;;
    esac
  ' fixture "$v20_dir" upgrade local fixture --kube-context kind-fixture --version "$target_tag"
  cmp "$v20_dir/argv.1" "$v20_dir/argv.2" && cmp "$v20_dir/argv.1" "$v20_dir/argv.3" || fail "a rerun argv differed from the interrupted command"

  printf -v digest 'sha256:%064d' 1
  instance_namespace() { echo dci-fixture; }
  k() {
    case " $* " in
      *" get instances.core.devicechain.io "*) echo '{"spec":{"extraFunctionalAreas":["automation"]}}' ;;
      *" get deployments "*) jq -nc --arg ref "$image@$digest" \
        '{items:[{metadata:{uid:"deployment"},spec:{template:{spec:{containers:[{name:"automation",image:$ref}]}}}}]}' ;;
      *" get pods "*) jq -nc --arg ref "$image@$digest" --arg id "containerd://$digest" \
        '{items:[{metadata:{ownerReferences:[{kind:"ReplicaSet"}]},spec:{containers:[{name:"automation",image:$ref}]},
          status:{conditions:[{type:"Ready",status:"True"}],containerStatuses:[{name:"automation",ready:true,imageID:$id}]}}]}' ;;
      *) return 1 ;;
    esac
  }
  v20_automation_deployment | jq -e --arg image "$image" --arg id "$digest" \
    '. == {uid:"deployment",image:$image,enabled:true,ready:[{image:$image,imageID:$id}]}' >/dev/null ||
    fail "automation capture did not preserve the tag and runtime digest of a pinned image"
)

v20_stop_watch() {
  if [[ -n "$v20_watch_pid" ]]; then
    kill "$v20_watch_pid" 2>/dev/null || true
    wait "$v20_watch_pid" 2>/dev/null || true
    v20_watch_pid=''
  fi
  v20_overlap_stop || true
}

v20_stages() {
  case "$1" in
    continuity) printf '%s\n' held-replay signed-carry automation-carry ;;
    interrupt) printf '%s\n' interrupted-upgrade ;;
    *) return 1 ;;
  esac
}

v20_record() {
  local stage="$1" reason="$2" positive=0 control=0 got
  got="$("$work/bin/v118rig" "$stage" <"$v20_dir/$stage.control.json")" || control=$?
  [[ "$control" == 1 && "$got" == "$reason" ]] ||
    fail "$stage control wanted $reason, exit=$control reason=$got"
  note "$stage control detected $reason"
  got="$("$work/bin/v118rig" "$stage" <"$v20_dir/$stage.json")" || positive=$?
  jq -n --arg stage "$stage" --arg reason "$got" --arg control "$reason" --argjson exit "$positive" \
    --slurpfile run "$v20_dir/run.json" \
    '$run[0] + {stage:$stage, passed:($exit == 0), reason:$reason, control:$control}' >"$v20_dir/$stage.verdict.json" ||
    fail "could not write the $stage verdict"
  [[ "$positive" == 0 ]] || fail "$stage failed ($positive $got). See $v20_dir"
  note "$stage passed"
}

v20_session() {
  jq -n --arg session "$(<"$work/claims-session")" --arg instance "$instance" \
    --arg baseline "$baseline_tag" --arg target "$upgrade_tag" \
    --arg commit "$(git -C "$repo_root" rev-parse HEAD)" \
    '{session:$session, instance:$instance, baseline:$baseline, target:$target, commit:$commit}
      | select(all(.[]; length > 0))'
}

cmd_v20_report() {
  local mode="$1" stages stage v20_dir="$work/v20-$1" session trial verdict
  stages="$(v20_stages "$mode")" || fail "use 'v20-report continuity' or 'v20-report interrupt'"
  [[ -s "$work/claims-session" && -s "$v20_dir/run.json" ]] || fail "no v2.0 $mode run to report"
  session="$(v20_session)"
  [[ -n "$session" ]] || fail "could not identify this v2.0 session"
  v118_build
  local rc=0
  if [[ "$mode" == continuity ]] && ! v20_stops_first; then
    python3 "$overlap_probe" report "$v20_dir" "$session" || rc=1
  fi
  for stage in $stages; do
    verdict="$v20_dir/$stage.verdict.json"
    if [[ ! -s "$verdict" ]] || ! jq -e --argjson run "$session" --arg stage "$stage" \
      'del(.stage,.passed,.reason,.control) == $run and .stage == $stage' "$verdict" >/dev/null; then
      warn "$stage has no verdict for this session ($v20_dir)"
      rc=1
      continue
    fi
    cat "$verdict"
    trial="$(jq -er '.control' "$verdict")"
    (v20_record "$stage" "$trial") || rc=1
  done
  return "$rc"
}

v20_release_sample() {
  local release="$1" history
  history="$(helm --kube-context "$kube_context" -n "$helm_namespace" history "$release" -o json)" || return 1
  k get instances.core.devicechain.io "$instance" -o json |
    jq -ce --argjson history "$history" '($history | max_by(.revision)) as $head |
      {uid:.metadata.uid, declared:.spec.imageVersion, status:$head.status, revision:$head.revision}
      | select(.uid and .declared and .status and .revision)'
}

v20_interrupt() (
  local release baseline cut after evidence first_rc=0 retry_rc=0 ready=false deadline pid=''
  baseline="$(helm_fingerprint)" || fail "could not find the baseline Helm release"
  [[ "$baseline" != *$'\n'* && "$baseline" == *" deployed" ]] || fail "expected one deployed Instance release"
  release="${baseline%% *}"
  v20_release_sample "$release" >"$v20_dir/before.json" || fail "could not read the baseline declaration"
  jq -e --arg baseline "$baseline_tag" '.declared == $baseline and .status == "deployed"' \
    "$v20_dir/before.json" >/dev/null || fail "the Instance must still declare $baseline_tag"

  printf '%q ' "$@" >"$v20_dir/command.txt"
  trap 'if [[ -n "$pid" ]]; then kill -KILL "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; fi' EXIT
  "$@" >"$v20_dir/first.log" 2>&1 &
  pid=$!
  deadline=$((SECONDS + 1800))
  while kill -0 "$pid" 2>/dev/null; do
    if cut="$(v20_release_sample "$release")" &&
      jq -e --arg tag "$target_tag" '.declared == $tag and .status == "pending-upgrade"' <<<"$cut" >/dev/null; then
      printf '%s\n' "$cut" >"$v20_dir/before-kill.json"
      kill -KILL "$pid" || fail "dcctl exited before it could be interrupted"
      break
    fi
    ((SECONDS < deadline)) || fail "dcctl never reached the declared pending-upgrade checkpoint"
    sleep 0.2
  done
  wait "$pid" || first_rc=$?
  pid=
  [[ "$first_rc" == 137 ]] || fail "did not kill the upgrade at pending-upgrade (exit $first_rc)"
  cut="$(v20_release_sample "$release")" || fail "could not read Helm after killing dcctl"
  printf '%s\n' "$cut" >"$v20_dir/after-kill.json"
  jq -e --argjson before "$(cat "$v20_dir/before-kill.json")" '. == $before' <<<"$cut" >/dev/null ||
    fail "the pending Helm revision changed across the kill"

  # From v1.18 dcctl REFUSES a Helm revision an earlier run left pending, on purpose, and prints the step that
  # clears it; a killed run also leaves the cluster claim until it is reclaimed. So the unchanged rerun is
  # expected to be refused. The drill reads the refusal, takes only the steps dcctl printed, and reruns the
  # same argv until it succeeds. It never rolls Helm back and never edits the Helm records itself.
  local attempt rc log step holder named=false step_rc='' refused_rc='' refusal=null stepped=null reclaimed=0
  for attempt in 1 2 3 4 5 6; do
    log="$v20_dir/retry-$attempt.log"
    rc=0
    "$@" >"$log" 2>&1 || rc=$?
    if [[ "$rc" == 0 ]]; then retry_rc=0; break; fi
    retry_rc=$rc
    if grep -q 'has not finished' "$log" && grep -q 'Do NOT run `helm rollback`' "$log"; then
      if [[ -z "$refused_rc" ]]; then
        refused_rc=$rc
        refusal="$(v20_release_sample "$release")" || fail "could not read Helm after the refusal"
        step="$(grep -Eo 'kubectl --context=[A-Za-z0-9_.:@-]+ -n [A-Za-z0-9_.-]+ delete secret sh\.helm\.release\.v1\.[A-Za-z0-9_.-]+' "$log" || true)"
        step="${step%%$'\n'*}"
        [[ -n "$step" ]] || fail "dcctl refused the pending revision without a command to clear it (see $log)"
        named=true
        printf '%s\n' "$step" >"$v20_dir/printed-step.txt"
        # Run the step exactly as printed.
        read -r -a step_argv <<<"$step"
        step_rc=0
        "${step_argv[@]}" >"$v20_dir/printed-step.log" 2>&1 || step_rc=$?
        stepped="$(v20_release_sample "$release")" || fail "could not read Helm after the printed step"
        continue
      fi
      fail "dcctl refused a pending revision a second time after its printed step (see $log)"
    elif grep -Eq 'is claimed by|is being worked on by' "$log"; then
      ((reclaimed == 0)) || fail "dcctl still reports the cluster lock after a reclaim (see $log)"
      # The lock the killed run left. A holder that renewed less than a lease ago is waited out; the stranded
      # one is taken with the reclaim command dcctl names, typing its holder back as that command asks.
      sleep 70
      holder="$(read_lease_holder dc-k8s-system lease/dcctl)" || fail "could not read the cluster lock"
      [[ -n "$holder" ]] || fail "the cluster lock has no holder to type back"
      printf '%s\n' "$holder" | "$1" instances reclaim --kube-context "$kube_context" >"$v20_dir/reclaim.log" 2>&1 ||
        fail "dcctl instances reclaim failed (see $v20_dir/reclaim.log)"
      reclaimed=1
    else
      fail "the rerun failed for a reason this stage does not expect (see $log)"
    fi
  done
  [[ -n "$refused_rc" ]] || fail "the unchanged rerun was never refused for the pending revision (retry exit $retry_rc)"
  after="$(v20_release_sample "$release")" || fail "could not read Helm after retry"
  if [[ "$retry_rc" == 0 ]] && (wait_for_every_api) >"$v20_dir/retry-readiness.log" 2>&1; then ready=true; fi
  evidence="$v20_dir/interrupted-upgrade"
  jq -n --arg target "$target_tag" --slurpfile before "$v20_dir/before.json" --argjson cut "$cut" \
    --argjson after "$after" --argjson killed "$first_rc" --argjson retried "$retry_rc" --argjson ready "$ready" \
    --argjson refusedExit "${refused_rc:-0}" --argjson named "$named" --argjson refusal "$refusal" \
    --argjson stepExit "${step_rc:-1}" --argjson stepped "$stepped" \
    '{target:$target, before:$before[0], cut:$cut, refusal:{exit:$refusedExit, named:$named, state:$refusal},
      stepExit:$stepExit, stepped:$stepped, after:$after, killed:$killed, retried:$retried, ready:$ready}' >"$evidence.json"
  # The control is a defective product: the rerun after the printed step leaves Helm pending, as a stuck retry.
  jq '.after = .cut | .retried = 1 | .ready = false' "$evidence.json" >"$evidence.control.json"
  v20_record interrupted-upgrade INTERRUPTED_UPGRADE_NOT_RECOVERED
)

v20_gql() {
  local area="$1" query="$2" variables="$3"
  jq -nc --arg query "$query" --argjson variables "$variables" '{query:$query,variables:$variables}' |
    curl -fsS --max-time 20 "$api_scheme://$api_server/api/$area/graphql" \
      -H @"$au_dir/auth.hdr" -H 'Content-Type: application/json' --data-binary @- |
    jq -ce 'select(((.errors // []) | length) == 0) | .data'
}

# Open an ephemeral forward so an unrelated process cannot impersonate a witness.
v20_forward() {
  local target="$1" remote="$2" log="$3" deadline=$((SECONDS + 30))
  : >"$log" # the first read can come before the background job has created it
  kubectl --context "$kube_context" -n "$(instance_namespace)" port-forward --address 127.0.0.1 "$target" ":$remote" >"$log" 2>&1 &
  forward_pid=$!
  while kill -0 "$forward_pid" 2>/dev/null && ((SECONDS < deadline)); do
    forward_port="$(pf_port_from "$log")"
    [[ -z "$forward_port" ]] || return 0
    sleep 0.2
  done
  fail "port-forward to $target failed (see $log)"
}

v20_evidence_online() (
  local phase="$1" cli="$2" bc_dir="$v20_dir/evidence" evidence_server endpoint deploy admin_pw
  local forward_pid='' forward_port relay_pid=''
  local evidence_main=rc-carry-evidence evidence_email evidence_password bc_tenant
  local bc_api=(--server "$api_server" --scheme "$api_scheme" --receipt "$receipt") bc_new_url
  evidence_email="$(jq -er '.identity.email' "$receipt")"
  evidence_password="$(jq -er '.identity.password' "$receipt")"
  bc_tenant="$(jq -er '.tenant' "$receipt")"
  admin_pw="$(superuser_password)"
  mkdir -p "$bc_dir/$phase"
  trap 'if [[ -n "$relay_pid" ]]; then kill "$relay_pid" 2>/dev/null || true; wait "$relay_pid" 2>/dev/null || true; fi
        if [[ -n "$forward_pid" ]]; then kill "$forward_pid" 2>/dev/null || true; wait "$forward_pid" 2>/dev/null || true; fi
        rm -f "$bc_dir/relay.key"' EXIT
  deploy="$(au_live_deploy device-management)"
  [[ -n "$deploy" ]] || fail "no device-management Deployment to fetch signed evidence"
  v20_forward "deployment/$deploy" 8080 "$bc_dir/$phase/forward.log"
  endpoint="http://127.0.0.1:$forward_port"
  bc_new_url="$endpoint/graphql"
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 \
    -addext subjectAltName=IP:127.0.0.1 -keyout "$bc_dir/relay.key" -out "$bc_dir/relay.crt" >"$bc_dir/$phase/tls.log" 2>&1
  "$apiprobe" bulkchange evidence-relay --auth "$api_scheme://$api_server" \
    --baseline "$endpoint" --candidate "$endpoint" --cert "$bc_dir/relay.crt" --key "$bc_dir/relay.key" \
    --control "$bc_dir/$phase" >"$bc_dir/$phase/address" 2>"$bc_dir/$phase/relay.log" &
  relay_pid=$!
  evidence_wait_file "$bc_dir/$phase/address"
  read -r evidence_server <"$bc_dir/$phase/address"

  # evidence_cli targets the CLI in this subshell only.
  local target_dcctl="$cli"
  if [[ "$phase" == before ]]; then
    evidence_cli bulk-change evidence initialize --email superuser@devicechain.local --password "$admin_pw" >"$bc_dir/initialize.txt"
    "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$bc_new_url" --out "$bc_dir/fleet.json" --count 1 --prefix rc-carry
    "$apiprobe" bulkchange start "${bc_api[@]}" --url "$bc_new_url" --bulk "$bc_dir/fleet.json" \
      --token "$evidence_main" --value rc-carry >"$bc_dir/start.json"
    bc_wait "$evidence_main" dispatched 5m
    evidence_export "$evidence_main" "$bc_dir/before.dcevidence" >"$bc_dir/export.log"
    printf '%s\n' "$bc_tenant" >"$bc_dir/tenant.txt"
    sha256sum <"$bc_dir/before.dcevidence" | cut -d' ' -f1 >"$bc_dir/before.sha256"
  fi
  evidence_cli bulk-change evidence trust --email superuser@devicechain.local --password "$admin_pw" \
    --out "$bc_dir/$phase/trust.json" >"$bc_dir/$phase/trust.log"
)

v20_verify_evidence() {
  local cli="$1" phase="$2" issuer="$3" change="$4" log="$5" bc_dir="$v20_dir/evidence"
  "$cli" bulk-change evidence verify "$bc_dir/before.dcevidence" --trust "$bc_dir/$phase/trust.json" \
    --issuer "$issuer" --tenant "$(<"$bc_dir/tenant.txt")" --change "$change" >"$bc_dir/$log" 2>&1
}

v20_signed_before() {
  local issuer
  v20_evidence_online before "$baseline_dcctl"
  issuer="$(jq -er '.issuerId | select(length > 0)' "$v20_dir/evidence/before/trust.json")"
  v20_verify_evidence "$baseline_dcctl" before "$issuer" rc-carry-evidence before-verify.log ||
    fail "the baseline verifier did not accept the pre-roll export"
}

v20_signed_after() (
  local bc_dir="$v20_dir/evidence" before after hash rc=0 control=0
  v20_evidence_online after "$target_dcctl"
  before="$(jq -er '.issuerId | select(length > 0)' "$bc_dir/before/trust.json")" || fail "missing baseline issuer"
  after="$(jq -er '.issuerId | select(length > 0)' "$bc_dir/after/trust.json")" || fail "missing candidate issuer"
  hash="$(sha256sum <"$bc_dir/before.dcevidence" | cut -d' ' -f1)" || fail "could not hash the original export"
  v20_verify_evidence "$target_dcctl" after "$before" rc-carry-evidence after-verify.log || rc=$?
  # A valid pre-roll bundle for the wrong change must fail candidate verification.
  v20_verify_evidence "$target_dcctl" after "$before" rc-carry-other-change control.log || control=$?
  grep -qi 'evidence change mismatch' "$bc_dir/control.log" || fail "candidate verifier did not explain the wrong change"
  jq -n --arg beforeHash "$(<"$bc_dir/before.sha256")" --arg afterHash "$hash" \
    --arg beforeIssuer "$before" --arg afterIssuer "$after" --argjson rc "$rc" \
    '{beforeHash:$beforeHash,afterHash:$afterHash,beforeIssuer:$beforeIssuer,afterIssuer:$afterIssuer,beforeVerify:0,afterVerify:$rc}' \
    >"$v20_dir/signed-carry.json" || fail "could not save signed evidence verdict input"
  jq --argjson rc "$control" '.afterVerify = $rc' "$v20_dir/signed-carry.json" \
    >"$v20_dir/signed-carry.control.json" || fail "could not save the wrong-change control"
  v20_record signed-carry PRE_ROLL_EVIDENCE_UNVERIFIED
)

v20_automation_deployment() {
  local declaration pods selector="devicechain.io/functional-area=automation,!$oldpod_label"
  declaration="$(k --request-timeout=5s get instances.core.devicechain.io "$instance" -o json)" || return 1
  pods="$(k --request-timeout=5s -n "$(instance_namespace)" get pods -l "$selector" -o json)" || return 1
  k --request-timeout=5s -n "$(instance_namespace)" get deployments \
    -l "$selector" -o json |
    jq -ce -L "$repo_root/hack/lib" --argjson declaration "$declaration" --argjson pods "$pods" '
      include "upgrade-image";
      def automation_ref:
        .spec.containers[] | select(.name == "automation") | .image |
        (split("@")[0]) as $ref | select(release_image($ref)) | $ref;
      [$pods.items[] | select(.metadata.deletionTimestamp == null and
        any(.metadata.ownerReferences[]?; .kind == "ReplicaSet") and
        any(.status.conditions[]?; .type == "Ready" and .status == "True")) |
        automation_ref as $image |
        .status.containerStatuses[]? | select(.name == "automation" and .ready) |
        (.imageID | runtime_digest) as $digest | select($digest != null) | {image:$image,imageID:$digest}] as $ready |
      if (.items | length) == 1 then .items[0] |
        {uid:.metadata.uid, image:([.spec.template | automation_ref][0] // ""),
         enabled:(($declaration.spec.extraFunctionalAreas // []) | index("automation") != null), ready:$ready}
      else {uid:"",image:"",enabled:false,ready:[]} end'
}

v20_automation_watch() {
  local au_dir="$v20_dir/overlap/refresh" renew=$((SECONDS + 180))
  while [[ ! -e "$v20_dir/automation.stop" ]]; do
    v20_automation_deployment >>"$v20_dir/automation.during.jsonl" ||
      printf '%s\n' '{"uid":"","image":"","enabled":false,"ready":[]}' >>"$v20_dir/automation.during.jsonl"
    if [[ -s "$v20_dir/overlap/ready" && $SECONDS -ge $renew ]]; then
      if au_login; then
        mv "$au_dir/auth.hdr" "$v20_dir/overlap/auth.hdr"
        renew=$((SECONDS + 180))
      fi
    fi
    sleep 2
  done
}

v20_automation_sample() (
  # Share the database-login witness with the area lifecycle and restore rigs.
  # shellcheck source=hack/lib/area-rig.sh
  source "$repo_root/hack/lib/area-rig.sh"
  local namespace area=automation login=false db_login=false data='{}'
  namespace="$(instance_namespace)"
  area_rig_names
  rdb_name="$(rdb_db)" || fail "could not locate the automation database"
  if [[ "$(role_login_as)" == "$role" ]]; then db_login=true; fi
  if au_login; then
    login=true
    data="$(v20_gql automation 'query($t:String!){intent(token:$t){token lifecycle publishedVersion}}' \
      '{"t":"rc-carry-intent"}')" || data='{}'
  fi
  jq -cn --argjson data "$data" --argjson login "$login" --argjson db "$db_login" \
    '{login:$login, dbLogin:$db, token:($data.intent.token // ""), lifecycle:($data.intent.lifecycle // ""),
      version:($data.intent.publishedVersion // 0)}'
)

v20_automation_before() (
  local au_dir="$v20_dir/automation-auth" token=rc-carry-intent draft published
  mkdir -m 700 "$au_dir"
  trap 'rm -f "$au_dir/auth.hdr"' EXIT
  au_login || fail "could not sign in to publish the baseline intent"
  draft="$(au_create_draft "$token" "$(au_seed_spec publishable)")"
  [[ -n "$draft" ]] || fail "could not create the baseline intent"
  published="$(au_publish "$token" "$draft")"
  jq -e --arg token "$token" '((.errors // []) | length) == 0 and
    .data.publishIntent == {token:$token,lifecycle:"SHADOW",publishedVersion:1}' <<<"$published" >/dev/null ||
    fail "baseline did not publish $token into SHADOW"
  v20_automation_deployment >"$v20_dir/automation.before-pod.json"
  v20_automation_sample >"$v20_dir/automation.before.json"
)

v20_automation_after() (
  local au_dir="$v20_dir/automation-auth"
  trap 'rm -f "$au_dir/auth.hdr"' EXIT
  v20_automation_deployment >"$v20_dir/automation.after-pod.json" || fail "could not read the candidate automation Deployment"
  v20_automation_sample >"$v20_dir/automation.after.json" || fail "could not sample candidate automation"
  jq -n --arg baseline "$baseline_tag" --arg target "$target_tag" \
    --slurpfile before "$v20_dir/automation.before.json" --slurpfile after "$v20_dir/automation.after.json" \
    --slurpfile b "$v20_dir/automation.before-pod.json" --slurpfile a "$v20_dir/automation.after-pod.json" \
    --slurpfile during "$v20_dir/automation.during.jsonl" \
    '{token:"rc-carry-intent", baseline:$baseline,target:$target,before:$before[0],after:$after[0],deployments:($b+$during+$a)}' \
    >"$v20_dir/automation-carry.json" || fail "could not save automation evidence"

  # Retiring the carried intent plants a real lifecycle change. Re-read it using
  # the same endpoint and judge. The positive record above stays intact.
  [[ "$(au_retire rc-carry-intent)" == RETIRED ]] || fail "could not plant the retired-intent control"
  v20_automation_sample >"$v20_dir/automation.retired.json" || fail "could not read the retired intent"
  jq --slurpfile retired "$v20_dir/automation.retired.json" '.after = $retired[0]' "$v20_dir/automation-carry.json" \
    >"$v20_dir/automation-carry.control.json" || fail "could not save the retired-intent control"
  v20_record automation-carry AUTOMATION_INTENT_NOT_CARRIED
)

v20_held_create() {
  local token="$1" ttl="$2" vars
  vars="$(jq -nc --arg token "$token" --arg expires "$(date -u -d "+$ttl seconds" +%Y-%m-%dT%H:%M:%SZ)" \
    '{r:{token:$token,deviceToken:"rc-held-device",name:"rc.ping",payload:"{}",expiresAt:$expires}}')" || return 1
  v20_gql command-delivery 'mutation($r:CommandCreateRequest!){createCommand(request:$r){command{token} rejection{code}}}' "$vars" |
    jq -e --arg token "$token" '.createCommand.command.token == $token and .createCommand.rejection == null' >/dev/null
}

v20_held_status() {
  v20_gql command-delivery 'query($t:[String!]!){commandsByToken(tokens:$t){token status sentTime}}' \
    "$(jq -nc --arg token "$1" '{t:[$token]}')" |
    jq -ce --arg token "$1" '.commandsByToken[] | select(.token == $token and has("sentTime"))'
}

v20_held_wait() {
  local sample deadline=$((SECONDS + $3))
  while ((SECONDS < deadline)); do
    if sample="$(v20_held_status "$1")" &&
      jq -e --arg status "$2" '.status == $status and .sentTime == null' <<<"$sample" >/dev/null; then
      printf '%s\n' "$sample"
      return 0
    fi
    sleep 2
  done
  fail "command $1 did not reach $2 without a sent time"
}

v20_mqtt() {
  local log="$1" tenant instance_id deadline=$((SECONDS + 45))
  tenant="$(jq -er '.tenant' "$receipt")"
  instance_id="$(k -n "$(instance_namespace)" get deployment "$(au_live_deploy command-delivery)" -o json |
    jq -er '.spec.template.spec.containers[] | .env[]? | select(.name=="DC_INSTANCE_ID") | .value')" ||
    fail "could not identify the broker's instance ID"
  k -n "$(instance_namespace)" get configmap dc-nats-ca -o jsonpath='{.data.ca\.crt}' >"$v20_dir/mqtt-ca.pem"
  [[ -s "$v20_dir/mqtt-ca.pem" ]] || fail "could not read the local broker CA"
  v20_forward statefulset/dc-nats 1883 "$log.forward"
  # Keep a QoS 1 subscription across the offline interval. Broker-delivered
  # frames are counted without deduplicating by token.
  stdbuf -oL mosquitto_sub -d -F 'frame:%p' -V mqttv311 -c -q 1 \
    -h 127.0.0.1 -p "$forward_port" --cafile "$v20_dir/mqtt-ca.pem" --insecure \
    -i "$instance_id:$tenant:rc-held-device" -u "$tenant:rc-held-device" -P "$(<"$v20_dir/mqtt.password")" \
    -t "$instance_id/$tenant/device-commands/rc-held-device" >"$log" 2>&1 &
  mqtt_pid=$!
  while kill -0 "$mqtt_pid" 2>/dev/null && ((SECONDS < deadline)); do
    grep -Eq '^Subscribed \(mid: [0-9]+\): 1$' "$log" && return 0
    sleep 0.2
  done
  fail "MQTT witness has no QoS 1 subscription acknowledgment (see $log)"
}

v20_stop_mqtt() {
  if [[ -n "$mqtt_pid" ]]; then kill "$mqtt_pid" 2>/dev/null || true; wait "$mqtt_pid" 2>/dev/null || true; fi
  if [[ -n "$forward_pid" ]]; then kill "$forward_pid" 2>/dev/null || true; wait "$forward_pid" 2>/dev/null || true; fi
  rm -f "$au_dir/auth.hdr"
}

v20_held_setup() (
  local au_dir="$v20_dir/held-auth" mqtt_pid='' forward_pid='' forward_port=''
  mkdir -m 700 "$au_dir"
  trap v20_stop_mqtt EXIT
  au_login || fail "could not sign in to create the held-command fixture"
  v20_gql device-management 'mutation($r:DeviceProfileCreateRequest!){createDeviceProfile(request:$r){token}}' \
    '{"r":{"token":"rc-held-profile","name":"RC hold replay"}}' >/dev/null
  v20_gql device-management 'mutation($r:CommandDefinitionCreateRequest!){createCommandDefinition(request:$r){token}}' \
    '{"r":{"token":"rc-held-ping","deviceProfileToken":"rc-held-profile","commandKey":"rc.ping","name":"Ping","impact":"NORMAL"}}' >/dev/null
  v20_gql device-management 'mutation{publishDeviceProfile(token:"rc-held-profile"){version}}' '{}' >/dev/null
  v20_gql device-management 'mutation($r:DeviceTypeCreateRequest!){createDeviceType(request:$r){token}}' \
    '{"r":{"token":"rc-held-type","name":"RC hold replay","profileToken":"rc-held-profile"}}' >/dev/null
  v20_gql device-management 'mutation($r:DeviceCreateRequest!){createDevice(request:$r){token}}' \
    '{"r":{"token":"rc-held-device","name":"RC hold replay","deviceTypeToken":"rc-held-type"}}' >/dev/null
  openssl rand -hex 24 | tr -d '\n' >"$v20_dir/mqtt.password"
  v20_gql device-management 'mutation($r:DeviceCredentialCreateRequest!){createDeviceCredential(request:$r){token}}' \
    "$(jq -nc --rawfile pw "$v20_dir/mqtt.password" '{r:{token:"rc-held-credential",deviceToken:"rc-held-device",
      credentialType:"MQTT_BASIC",credentialId:"rc-held-device",credentialValue:$pw,enabled:true}}')" >/dev/null
  v20_mqtt "$v20_dir/mqtt-prime.log"
)

v20_queue_held() (
  local au_dir="$v20_dir/held-auth"
  trap 'rm -f "$au_dir/auth.hdr"' EXIT
  au_login || fail "could not sign in to queue the held commands"
  v20_held_create rc-held-live 7200 || fail "could not queue the command that should survive"
  v20_held_create rc-held-expire 180 || fail "could not queue the short-lived command"
  v20_held_wait rc-held-live HELD 120 >"$v20_dir/held.live-before.json"
  v20_held_wait rc-held-expire HELD 120 >"$v20_dir/held.expired-before.json"
)

v20_held_before() {
  if v20_stops_first; then
    v20_queue_held
    return
  fi
  local au_dir="$v20_dir/overlap" au_names=() forward_pid forward_port pg deadline
  need python3
  mkdir -m 700 "$au_dir" "$au_dir/refresh"
  overlap_dir="$au_dir"
  # The v2 writer drain must replace every device-management pod. Retain
  # command-delivery only, with a separate target outside the MQTT capture.
  au_copy command-delivery rc-overlap
  au_login || fail "could not sign in for v1.18 batch traffic"
  v20_gql device-management 'mutation($r:DeviceCreateRequest!){createDevice(request:$r){token}}' \
    '{"r":{"token":"rc-overlap-device","name":"RC batch overlap","deviceTypeToken":"rc-held-type"}}' >/dev/null
  v20_forward deployment/rc-overlap 8080 "$au_dir/forward.log"
  overlap_forward=$forward_pid
  pg="$(pg_pod)"
  local dm cd
  dm="$(rdb_database "$pg" fleet_operation_lines)"
  cd="$(rdb_database "$pg" command_batches)"
  python3 "$overlap_probe" live "$v20_dir" "$kube_context" "$(instance_namespace)" \
    "$pg" "$dm" "$cd" "$forward_port" "$receipt" "$published_registry" "$target_registry" "$oldpod_label" &
  overlap_pid=$!
  deadline=$((SECONDS + 90))
  until [[ -s "$au_dir/ready" ]]; do
    kill -0 "$overlap_pid" 2>/dev/null && ((SECONDS < deadline)) || fail "overlap did not warm up"
    sleep 0.2
  done
  v20_queue_held
}

v20_overlap_stop() {
  local rc=0
  [[ -n "$overlap_dir" ]] || return 0
  touch "$overlap_dir/stop"
  if [[ -n "$overlap_pid" ]]; then wait "$overlap_pid" || rc=1; fi
  if [[ -n "$overlap_forward" ]]; then
    kill "$overlap_forward" 2>/dev/null || true
    wait "$overlap_forward" 2>/dev/null || true
  fi
  rm -f "$overlap_dir/auth.hdr" "$overlap_dir/refresh/auth.hdr"
  oldpod_cleanup rc-overlap
  overlap_dir=''
  return "$rc"
}

v20_held_after() (
  local au_dir="$v20_dir/held-auth" mqtt_pid='' forward_pid='' forward_port='' deadline start window log="$v20_dir/mqtt-replay.log"
  trap v20_stop_mqtt EXIT
  au_login || fail "could not sign in to read command recovery"
  v20_held_wait rc-held-expire EXPIRED 240 >"$v20_dir/held.expired-after.json"
  v20_held_status rc-held-live >"$v20_dir/held.live-at-recovery.json"
  v20_mqtt "$log"
  v20_held_create rc-held-probe 300 || fail "could not send the capture-liveness probe"
  deadline=$((SECONDS + 120))
  until sed -n 's/^frame://p' "$log" | jq -se 'any(.[]; .token == "rc-held-probe")' >/dev/null; do
    kill -0 "$mqtt_pid" 2>/dev/null && ((SECONDS < deadline)) || fail "the MQTT witness did not receive its probe"
    sleep 2
  done
  start=$SECONDS
  sleep 30
  kill -0 "$mqtt_pid" 2>/dev/null || fail "the MQTT witness ended before its observation window"
  [[ "$(grep -c 'sending CONNECT' "$log")" == 1 ]] || fail "the MQTT witness reconnected during the capture"
  window=$((SECONDS - start))
  v20_stop_mqtt
  mqtt_pid='' forward_pid=''
  sed -n 's/^frame://p' "$log" |
    jq -se 'map(.token) | select(length > 0 and all(.[]; type=="string" and length > 0))' >"$v20_dir/held.tokens.json"
  jq -n --slurpfile live "$v20_dir/held.live-before.json" --slurpfile recovery "$v20_dir/held.live-at-recovery.json" \
    --slurpfile before "$v20_dir/held.expired-before.json" \
    --slurpfile after "$v20_dir/held.expired-after.json" --slurpfile received "$v20_dir/held.tokens.json" \
    --argjson window "$window" '{liveBefore:$live[0],liveAtRecovery:$recovery[0],expiredBefore:$before[0],expiredAfter:$after[0],
      received:$received[0],probe:"rc-held-probe",windowSeconds:$window}' >"$v20_dir/held-replay.json"
  # Inject an expired resend in the recorded device stream. The clean stream is
  # retained, and the control goes through the very same token-counting judge.
  jq '.received += [.expiredBefore.token]' "$v20_dir/held-replay.json" >"$v20_dir/held-replay.control.json"
  v20_record held-replay EXPIRED_COMMAND_DELIVERED
)

v20_finish() {
  local rc=0 pid
  touch "$v20_dir/automation.stop"
  wait "$v20_watch_pid" || fail "the automation monitor did not complete"
  v20_watch_pid=''
  v20_overlap_stop || rc=1
  # Run each collection in an errexit-enabled subshell, even if another stage
  # has gone red. Capture failures and verdicts independently.
  v20_automation_after & pid=$!
  wait "$pid" || rc=1
  v20_held_after & pid=$!
  wait "$pid" || rc=1
  v20_signed_after & pid=$!
  wait "$pid" || rc=1
  rm -f "$v20_dir/mqtt.password"
  return "$rc"
}

v20_prepare() {
  local mode="$1"
  [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 && "$bulkroll" == 0 &&
     "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 0 && "${DC_V118_SNAPSHOT:-0}" == 0 ]] ||
    fail "the v2.0 gap stages need the verified candidate pair and the full baseline seed"
  [[ -s "$work/claims-session" ]] || fail "run 'up' first"
  mkdir -m 700 "$v20_dir" || fail "use a fresh work directory for a v2.0 gap run"
  v20_session >"$v20_dir/run.json"
  [[ -s "$v20_dir/run.json" ]] || fail "could not record the v2.0 session"
  v118_build
  if [[ "$mode" == continuity ]]; then
    need mosquitto_sub
    v20_signed_before
    v20_held_setup
    v20_automation_before
    v20_automation_watch &
    v20_watch_pid=$!
  fi
}
