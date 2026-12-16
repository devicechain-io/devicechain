#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# NEGATIVE CONTROL for the GKE sandbox reaper: a reaper is worth nothing until it has been seen to
# delete something on its own. Creates two of the smallest zonal clusters GKE accepts,
#   reaper-nc-expired  ttl=1 (1970: already expired)  -> must be DELETED by the next scheduled tick
#   reaper-nc-keep     ttl=now+3h                      -> must SURVIVE that tick (a reaper that deletes
#                                                         everything is as broken as one that deletes nothing)
# then waits for the first execution the Scheduler job itself starts after both exist (never
# `jobs execute` or `scheduler jobs run`: the schedule is what is under test), requires that
# execution to have COMPLETED successfully, and judges it by its own log lines: a `delete` decision
# for the expired control and a `keep` decision for the valid one, plus the cloud's view (the
# expired control STOPPING or gone, the valid one still there). Any observation that fails is a
# failure, never read as absence.
#
#   bash hack/gke-sandbox-reaper/prove.sh PROJECT [ZONE] [REGION]
#
# Costs two e2-small single-node clusters. Upper bound on wall clock: about 75 minutes (creation,
# up to 60 minutes for a scheduled execution to complete, then teardown). An EXIT trap deletes both
# controls whatever happens, waits for the deletes, and fails the run if either remains. Needs gcloud
# logged in as a user (no key file); every gcloud call is bounded by `timeout`.
set -euo pipefail
project="${1:?usage: prove.sh PROJECT [ZONE] [REGION]}"
zone="${2:-us-central1-a}"
region="${3:-us-central1}"
controls=(reaper-nc-expired reaper-nc-keep)
g() { timeout 300 gcloud "$@" --project="$project" --quiet; }
die() { echo "prove: $*" >&2; exit 1; }
# Prints a cluster's status, or ABSENT; exits non-zero when the cloud could not be asked.
state() {
  local out
  out="$(g container clusters list --filter="name=$1" --format='value(status)')" || return 1
  echo "${out:-ABSENT}"
}
created=()
teardown() {
  local rc=$? c left=() deadline
  trap - EXIT
  set +e
  # GKE refuses a delete while the cluster's create is still in flight, so a one-shot delete fired from
  # an early exit is silently lost; re-issue it on every poll until the cluster is going or gone.
  deadline=$((SECONDS + 1800))
  for c in "${created[@]}"; do
    until [[ $(state "$c") == ABSENT ]]; do
      if (( SECONDS >= deadline )); then left+=("$c"); break; fi
      [[ $(state "$c") == STOPPING ]] || g container clusters delete "$c" --zone="$zone" --async >/dev/null 2>&1
      sleep 20
    done
  done
  if (( ${#left[@]} )); then
    echo "prove: TEARDOWN INCOMPLETE, still present: ${left[*]}" >&2
    rc=1
  fi
  exit "$rc"
}
trap teardown EXIT

[[ $(g scheduler jobs describe gke-reaper --location="$region" --format='value(state)') == ENABLED ]] ||
  die "the reaper schedule is not ENABLED"
for c in "${controls[@]}"; do [[ $(state "$c") == ABSENT ]] || die "$c already exists"; done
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
keep_ttl=$(( $(date +%s) + 3 * 3600 ))
for spec in "reaper-nc-expired:1" "reaper-nc-keep:$keep_ttl"; do
  created+=("${spec%%:*}")
  g container clusters create "${spec%%:*}" --zone="$zone" --num-nodes=1 --machine-type=e2-small \
    --disk-type=pd-standard --disk-size=16 --labels="ttl=${spec##*:},purpose=reaper-negative-control" --async >/dev/null
done
# Both controls must be RUNNING before the execution that judges them starts: GKE refuses to delete a
# cluster whose create is still in flight (CLUSTER_ALREADY_HAS_OPERATION), and the reaper reports that
# as a failed sweep and retries on the next tick, so judging a tick that met a PROVISIONING control
# would measure GKE's create latency, not the reaper (the first hardened run found exactly that).
deadline=$((SECONDS + 1200))
for c in "${controls[@]}"; do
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
  --freshness=2h --format=json >"${TMPDIR:-/tmp}/prove-$execution.json"
python3 - "${TMPDIR:-/tmp}/prove-$execution.json" <<'PY' || die "the execution's own decisions are wrong or missing"
import json,sys
entries=[e.get("jsonPayload",{}) for e in json.load(open(sys.argv[1]))]
for e in entries: print("  ", json.dumps(e, sort_keys=True))
decided={e.get("cluster"):e.get("event") for e in entries if e.get("cluster")}
sweep=[e for e in entries if e.get("event")=="sweep"]
assert sweep and sweep[-1].get("failed") is False, "no successful sweep line"
assert decided.get("reaper-nc-expired")=="delete", "expired control: %s" % decided.get("reaper-nc-expired")
assert decided.get("reaper-nc-keep")=="keep", "valid control: %s" % decided.get("reaper-nc-keep")
PY
expired="$(state reaper-nc-expired)" || die "cannot observe reaper-nc-expired"
kept="$(state reaper-nc-keep)" || die "cannot observe reaper-nc-keep"
echo "after the tick: reaper-nc-expired=$expired reaper-nc-keep=$kept"
[[ $expired == ABSENT || $expired == STOPPING ]] || die "the expired control was NOT deleted"
[[ $kept == RUNNING || $kept == PROVISIONING || $kept == RECONCILING ]] || die "the valid control did not survive"
echo "prove: PASS (the scheduled execution deleted the expired control and kept the valid one)"
