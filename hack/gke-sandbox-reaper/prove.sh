#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# NEGATIVE CONTROL for the GKE sandbox reaper: a reaper is worth nothing until it has been seen to
# delete something on its own. Creates two of the smallest zonal clusters GKE accepts,
#   reaper-nc-expired  ttl=1 (1970: already expired)  -> must be DELETED by the next scheduled tick
#   reaper-nc-keep     ttl=now+3h                      -> must SURVIVE that tick (a reaper that deletes
#                                                         everything is as broken as one that deletes nothing)
# then waits for a tick of the Scheduler job itself (never `jobs run` or `scheduler jobs run`: the
# schedule is what is under test), prints the reaper's own log lines for that execution, deletes the
# keep cluster and exits non-zero unless both halves held.
#
#   bash hack/gke-sandbox-reaper/prove.sh PROJECT [ZONE] [REGION]
#
# Costs two e2-small single-node clusters for up to ~40 minutes. Needs gcloud logged in as a user
# (no key file); every gcloud call is bounded by `timeout`.
set -euo pipefail
project="${1:?usage: prove.sh PROJECT [ZONE] [REGION]}"
zone="${2:-us-central1-a}"
region="${3:-us-central1}"
g() { timeout 300 gcloud "$@" --project="$project" --quiet; }
die() { echo "prove: $*" >&2; exit 1; }
state() { g container clusters list --filter="name=$1" --format='value(status)' 2>/dev/null || true; }

[[ $(g scheduler jobs describe gke-reaper --location="$region" --format='value(state)') == ENABLED ]] ||
  die "the reaper schedule is not ENABLED"
for c in reaper-nc-expired reaper-nc-keep; do [[ -z $(state "$c") ]] || die "$c already exists"; done
keep_ttl=$(( $(date +%s) + 3 * 3600 ))
for spec in "reaper-nc-expired:1" "reaper-nc-keep:$keep_ttl"; do
  g container clusters create "${spec%%:*}" --zone="$zone" --num-nodes=1 --machine-type=e2-small \
    --disk-type=pd-standard --disk-size=16 --labels="ttl=${spec##*:},purpose=reaper-negative-control" --async >/dev/null
done
created="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
echo "created both controls at $created; waiting for a scheduled tick after it"
deadline=$((SECONDS + 3000))
until [[ $(g scheduler jobs describe gke-reaper --location="$region" --format='value(lastAttemptTime)') > "$created" ]]; do
  (( SECONDS < deadline )) || die "no scheduled tick within 50 minutes"
  sleep 30
done
sleep 90 # let the execution finish and its log lines land
g scheduler jobs describe gke-reaper --location="$region" --format='value(state,lastAttemptTime,status)'
g logging read "resource.type=cloud_run_job AND resource.labels.job_name=gke-reaper AND jsonPayload.event:*" \
  --freshness=1h --order=asc --format='value(timestamp,jsonPayload)'
expired="$(state reaper-nc-expired)"
kept="$(state reaper-nc-keep)"
echo "after the tick: reaper-nc-expired=${expired:-ABSENT} reaper-nc-keep=${kept:-ABSENT}"
g container clusters delete reaper-nc-keep --zone="$zone" --async >/dev/null 2>&1 || true
[[ -z $expired || $expired == STOPPING ]] || die "the expired control was NOT deleted"
[[ $kept == RUNNING || $kept == PROVISIONING ]] || die "the valid control did not survive"
echo "prove: PASS (expired deleted by the schedule, valid kept)"
