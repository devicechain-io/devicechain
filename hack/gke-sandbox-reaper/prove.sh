#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# NEGATIVE CONTROL for the GKE sandbox reaper: a reaper is worth nothing until it has been seen to
# delete something on its own. Creates two of the smallest zonal clusters GKE accepts, named for THIS
# invocation (reaper-nc-exp-ID and reaper-nc-keep-ID) and labelled prove-run=ID:
#   reaper-nc-exp-ID   ttl=1 (1970: already expired)   -> must be DELETED by the next scheduled tick
#   reaper-nc-keep-ID  ttl=now+50min                    -> must SURVIVE that tick (a reaper that deletes
#                                                          everything is as broken as one that deletes nothing)
# then waits for the first execution the Scheduler job itself starts after both exist (never
# `jobs execute` or `scheduler jobs run`: the schedule is what is under test), requires that
# execution to have COMPLETED successfully, and judges it by its own log lines: a `delete` decision
# for the expired control and a `keep` decision for the valid one, plus the cloud's view (the
# expired control STOPPING or gone, the valid one still there). Any observation that fails is a
# failure, never read as absence.
#
#   bash hack/gke-sandbox-reaper/prove.sh PROJECT [ZONE] [REGION]
#   bash hack/gke-sandbox-reaper/prove.sh --self-test      the teardown's ownership rules, offline
#
# Costs two e2-small single-node clusters. Upper bound on wall clock: about 100 minutes (up to 30 to
# line up with a tick, creation, up to 60 minutes for a scheduled execution to complete, teardown).
# An EXIT trap deletes the controls this invocation CREATED, and only those: a control joins the
# teardown list only once its create was accepted, and is deleted only while the cluster of that name
# still carries this invocation's prove-run label. A cluster it cannot observe is not deleted on that
# pass. The trap waits for the deletes and fails the run if any control remains. Needs gcloud logged
# in as a user (no key file); every gcloud call is bounded by `timeout`.
set -euo pipefail
g() { timeout 300 gcloud "$@" --project="$project" --quiet; }
die() { echo "prove: $*" >&2; exit 1; }
poll="${PROVE_POLL_SECONDS:-20}"
teardown_seconds="${PROVE_TEARDOWN_SECONDS:-1800}"
created=()
# Prints a cluster's status, or ABSENT; exits non-zero when the cloud could not be asked. A describe in
# the control's own zone, never a list: the all-locations list answers an unreachable zone with exit 0
# and an empty view, which would read as absence. Only GKE's own not-found for THIS cluster is ABSENT.
state() {
  local out err
  err="$(mktemp)"
  if out="$(g container clusters describe "$1" --zone="$zone" --format='value(status)' 2>"$err")"; then
    rm -f "$err"
    [[ -n $out ]] || return 1
    echo "$out"
    return 0
  fi
  # gcloud names a zonal cluster by zones/ today and may name it by locations/: either is THIS cluster.
  if grep -qF -e "code=404, message=Not found: projects/$project/zones/$zone/clusters/$1." \
      -e "code=404, message=Not found: projects/$project/locations/$zone/clusters/$1." "$err"; then
    rm -f "$err"
    echo ABSENT
    return 0
  fi
  rm -f "$err"
  return 1
}
# Succeeds only when the cluster of this name carries THIS invocation's prove-run label.
owned() {
  local mark
  mark="$(g container clusters describe "$1" --zone="$zone" --format='value(resourceLabels.prove-run)')" || return 1
  [[ -n $mark && $mark == "$run_id" ]]
}
create_control() { # name ttl
  g container clusters create "$1" --zone="$zone" --num-nodes=1 --machine-type=e2-small \
    --disk-type=pd-standard --disk-size=16 \
    --labels="ttl=$2,purpose=reaper-negative-control,prove-run=$run_id" --async >/dev/null || return 1
  # Only now is it ours: a refused create (a name taken, quota) leaves nothing for the trap to delete.
  created+=("$1")
}
# One teardown pass: send a delete for each control that is ours and not yet going; print the ones
# still present. GKE refuses a delete while the cluster's create is still in flight, so a delete sent
# on one pass may be lost; the caller repeats passes until every control is gone.
teardown_pass() {
  local c st
  for c in "${created[@]}"; do
    st="$(state "$c")" || { echo "$c"; continue; }
    [[ $st != ABSENT ]] || continue
    echo "$c"
    [[ $st != STOPPING ]] || continue
    if owned "$c"; then
      g container clusters delete "$c" --zone="$zone" --async >/dev/null 2>&1 || true
    fi
  done
}
teardown() {
  local rc=$? left=() deadline
  trap - EXIT
  rm -f "${logs:-}"
  set +e
  deadline=$((SECONDS + teardown_seconds))
  while :; do
    mapfile -t left < <(teardown_pass)
    (( ${#left[@]} )) || break
    (( SECONDS < deadline )) || break
    sleep "$poll"
  done
  if (( ${#left[@]} )); then
    echo "prove: TEARDOWN INCOMPLETE, still present: ${left[*]}" >&2
    rc=1
  fi
  exit "$rc"
}

self_test() {
  # A stand-in for gcloud: a table of clusters (name -> "STATUS label"), a log of the deletes sent, and
  # planted faults. Each case runs the real create_control / teardown_pass against it. teardown_pass
  # runs in the current shell (output to a file), so the deletes it sends are visible here.
  local bad=0 out
  out="$(mktemp)"
  declare -gA cloud=()
  declare -ga deleted=()
  fail_create="" blind="" blind_owner=""
  g() {
    case "$1 $2 $3" in
      "container clusters list")
        # GKE's all-locations list: an unreachable zone is a warning, an exit 0 and a partial view.
        local name="${4#--filter=name=}"
        [[ $name == "$blind" || -z ${cloud[$name]:-} ]] || echo "${cloud[$name]%% *}" ;;
      "container clusters describe")
        if [[ $4 == "$blind" || ( $4 == "$blind_owner" && $* == *resourceLabels* ) ]]; then
          echo "ERROR: (gcloud.container.clusters.describe) ResponseError: code=503, message=zone unavailable" >&2; return 1
        fi
        if [[ -z ${cloud[$4]:-} ]]; then
          echo "ERROR: (gcloud.container.clusters.describe) ResponseError: code=404, message=Not found: projects/$project/zones/$zone/clusters/$4." >&2; return 1
        fi
        if [[ $* == *resourceLabels* ]]; then echo "${cloud[$4]#* }"; else echo "${cloud[$4]%% *}"; fi ;;
      "container clusters create")
        [[ $4 != "$fail_create" ]] || return 1
        cloud[$4]="RUNNING $run_id" ;;
      "container clusters delete")
        deleted+=("$4"); cloud[$4]="STOPPING ${cloud[$4]#* }" ;;
      *) echo "self-test: unexpected gcloud $*" >&2; return 1 ;;
    esac
  }
  check() { # label got want
    if [[ $2 == "$3" ]]; then echo "ok    $1"; else echo "WRONG $1: got [$2] want [$3]"; bad=1; fi
  }
  pass() { teardown_pass >"$out"; tr '\n' ' ' <"$out" | sed 's/ $//'; }
  reset() { cloud=(); deleted=(); created=(); fail_create=""; blind=""; blind_owner=""; }
  zone=z run_id=self project=p

  reset
  create_control a 1; create_control b 2; pass >/dev/null
  check "both created: both deleted" "${deleted[*]}" "a b"

  # The second create is refused because another invocation's cluster holds the name: never ours.
  reset
  cloud[b]="RUNNING other"; fail_create=b
  create_control a 1; create_control b 2 || true; pass >"$out.r"
  check "refused create: only the created control is deleted" "${deleted[*]}" "a"
  check "refused create: only the created control is pending" "$(cat "$out.r")" "a"

  # Same name, different owner (the control was replaced under us): left alone, reported present.
  reset
  create_control a 1; cloud[a]="RUNNING other"
  pass >"$out.r"
  check "replaced control: reported still present" "$(cat "$out.r")" "a"
  check "replaced control: not deleted" "${deleted[*]}" ""

  # The control's zone does not answer (the all-locations list would show it as gone): nothing is
  # deleted on that pass, and the control counts as present.
  reset
  create_control a 1; blind=a
  pass >"$out.r"
  check "unreachable zone: reported present" "$(cat "$out.r")" "a"
  check "unreachable zone: not deleted" "${deleted[*]}" ""
  if state a >/dev/null; then check "unreachable zone: state fails" "answered" "failed"; else check "unreachable zone: state fails" "failed" "failed"; fi

  # The status is readable but the owner label is not: present, and no delete on that pass.
  reset
  create_control a 1; blind_owner=a
  pass >"$out.r"
  check "unreadable owner: reported present" "$(cat "$out.r")" "a"
  check "unreadable owner: not deleted" "${deleted[*]}" ""

  # Only GKE's not-found for this very cluster is absence.
  reset
  check "not found: ABSENT" "$(state gone)" "ABSENT"

  # A control already STOPPING gets no second delete, and one that is gone is done.
  reset
  create_control a 1; create_control b 2; cloud[a]="STOPPING self"; unset 'cloud[b]'
  pass >"$out.r"
  check "stopping and gone: only the stopping one is pending" "$(cat "$out.r")" "a"
  check "stopping and gone: no delete sent" "${deleted[*]}" ""

  rm -f "$out" "$out.r"
  if (( bad == 0 )); then echo "self-test: PASS"; else echo "self-test: FAIL"; return 1; fi
}

if [[ ${1:-} == --self-test ]]; then self_test; exit; fi

project="${1:?usage: prove.sh PROJECT [ZONE] [REGION] | --self-test}"
zone="${2:-us-central1-a}"
region="${3:-us-central1}"
# Names and label unique to this invocation: a concurrent or earlier proof never shares a control.
# 32 random bits beside the second: two invocations in one second must not share a label or a name.
rand="$(od -An -N4 -tx1 /dev/urandom | tr -d ' \n')"
[[ $rand =~ ^[0-9a-f]{8}$ ]] || die "cannot read 4 random bytes for the run id"
run_id="$(date +%s)-$rand"
expired="reaper-nc-exp-$run_id"
keep="reaper-nc-keep-$run_id"
logs="$(mktemp)" # the judged execution's log lines; removed by the EXIT trap
trap teardown EXIT

[[ $(g scheduler jobs describe gke-reaper --location="$region" --format='value(state)') == ENABLED ]] ||
  die "the reaper schedule is not ENABLED"
# Start the controls just after a tick (the schedule fires at :00 and :30 UTC), so they are created
# and RUNNING well before the next one. A control created minutes before a tick is met by that tick
# mid-create, and the job's own retry can then delete the expired control before this proof starts
# watching (the second hardened run found exactly that).
offset=$(( $(date +%s) % 1800 ))
if (( offset < 240 || offset > 600 )); then
  wait_s=$(( (1800 + 240 - offset) % 1800 ))
  echo "waiting ${wait_s}s so the controls are created just after a tick"
  sleep "$wait_s"
fi
create_control "$expired" 1 || die "could not create $expired"
# 50 minutes: past the tick this proof judges (at most about 26 minutes away, see above), and below the
# smallest ttl ceiling the reaper accepts (one hour), so the keep control is valid under any deployment.
create_control "$keep" $(( $(date +%s) + 3000 )) || die "could not create $keep"
# Both controls must be RUNNING before the execution that judges them starts: GKE refuses to delete a
# cluster whose create is still in flight (CLUSTER_ALREADY_HAS_OPERATION), and the reaper defers that
# delete to the next tick, so judging a tick that met a PROVISIONING control would measure GKE's create
# latency, not the reaper (the first hardened run found exactly that).
deadline=$((SECONDS + 1200))
for c in "$expired" "$keep"; do
  until [[ $(state "$c") == RUNNING ]]; do
    (( SECONDS < deadline )) || die "$c never reached RUNNING"
    sleep 20
  done
done
since="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
(( $(date +%s) % 1800 < 1620 )) || die "the controls became RUNNING too close to the next tick to judge it"
echo "both controls exist at $since; waiting for a scheduled execution created after it to complete"
deadline=$((SECONDS + 3600))
execution=""
while [[ -z $execution ]]; do
  (( SECONDS < deadline )) || die "no scheduled execution completed within 60 minutes"
  sleep 30
  execution="$(g run jobs executions list --job=gke-reaper --region="$region" --format=json | python3 -c '
import json,sys
since=sys.argv[1]
done=[e for e in json.load(sys.stdin) if e["metadata"]["creationTimestamp"]>since and e.get("status",{}).get("completionTime")]
done.sort(key=lambda e: e["metadata"]["creationTimestamp"])
if done:
    e=done[0]
    print(e["metadata"]["name"] if e["status"].get("succeededCount",0)>=1 else "FAILED:"+e["metadata"]["name"])
' "$since")"
done
[[ $execution != FAILED:* ]] || die "scheduled execution ${execution#FAILED:} did not succeed"
echo "judging execution $execution"
sleep 60 # its log lines reach Cloud Logging shortly after it completes
g logging read "resource.type=cloud_run_job AND labels.\"run.googleapis.com/execution_name\"=\"$execution\" AND jsonPayload.event:*" \
  --freshness=2h --order=asc --format=json >"$logs"
python3 - "$logs" "$expired" "$keep" <<'PY' || die "the execution's own decisions are wrong or missing"
import json,sys
path,expired,keep=sys.argv[1:]
entries=[e.get("jsonPayload",{}) for e in json.load(open(path))]
for e in entries: print("  ", json.dumps(e, sort_keys=True))
decided={e.get("cluster"):e.get("event") for e in entries if e.get("cluster")}
sweep=[e for e in entries if e.get("event")=="sweep"]
if not (sweep and sweep[-1].get("failed") is False): sys.exit("no successful sweep line")
if decided.get(expired)!="delete": sys.exit("expired control: %s" % decided.get(expired))
if decided.get(keep)!="keep": sys.exit("valid control: %s" % decided.get(keep))
PY
expired_state="$(state "$expired")" || die "cannot observe $expired"
kept_state="$(state "$keep")" || die "cannot observe $keep"
echo "after the tick: $expired=$expired_state $keep=$kept_state"
[[ $expired_state == ABSENT || $expired_state == STOPPING ]] || die "the expired control was NOT deleted"
[[ $kept_state == RUNNING || $kept_state == PROVISIONING || $kept_state == RECONCILING ]] || die "the valid control did not survive"
echo "prove: PASS (the scheduled execution deleted the expired control and kept the valid one)"
