#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Shared S0 primitives. Creation is possible only inside the current runner's shell.
set -euo pipefail
S0_HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# Several safety checks in the embedded Python are asserts (the delete-role scope, the localhost-only
# Postgres fixture, the private-JWK check). PYTHONOPTIMIZE would strip every one of them: never inherit it.
unset PYTHONOPTIMIZE
S0_CLUSTER_NAMES=(s0-e-b-control s0-e-b s0-e-b2 s0-e-c s0-e-e s0-e-f2 s0-e-k s0-e-h-1 s0-e-h-2 s0-e-h-3 s0-e-h-4 s0-e-h-5 s0-e-h-fc s0-e-h-dp s0-e-h-dq s0-e-i)
die() { echo "fleet-s0 ERROR[PRECONDITION]: $*" >&2; exit 2; }
# The run id is this run's ownership mark (the s0run label). It carries 48 random bits: a start second
# and a pid are not unique across containers, where every run is pid 1.
s0_new_run() {
  local rand
  rand="$(od -An -N6 -tx1 /dev/urandom | tr -d ' \n')"
  [[ $rand =~ ^[0-9a-f]{12}$ ]] || die "cannot read 6 random bytes for the run id"
  S0_RUN="$S0_STARTED-$rand"
}
# True when NAME is a cluster one of this run's experiments (the ids array) creates.
s0_name_in_run() {
  local id prefix
  for id in "${ids[@]:-}"; do
    [[ -n $id ]] || continue
    prefix="s0-$(tr '[:upper:]' '[:lower:]' <<<"$id")"
    [[ $1 == "$prefix" || $1 == "$prefix"-* ]] && return 0
  done
  return 1
}
not_implemented() { echo "fleet-s0 ERROR[NOT_IMPLEMENTED]: not implemented: $*" >&2; exit 78; }
required() { [[ -n ${!1:-} ]] || die "required: $1"; }
require_preflight() {
  [[ ${S0_PREFLIGHT:-} == "$$" ]] || die "reaper preflight has not passed in this run"
}
# Bounded: a create or delete GKE has not finished in 30 minutes is a failure, not a hang.
cluster_gc() { timeout 1800 gcloud container clusters "$@" --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION" --quiet; }
# In sandbox mode the project is shared, so a cluster name is not ownership: a concurrent run of the same
# experiment can hold the name. True when NAME carries this run's s0run label; a failed read is not ownership.
s0_owns_cluster() {
  [[ ${FLEET_S0_REAPER:-} == sandbox ]] || return 0
  local mark
  mark="$(cluster_gc describe "$1" --format='value(resourceLabels.s0run)')" || return 1
  [[ -n $mark && $mark == "${S0_RUN:-}" ]]
}
# Every delete of a named cluster, including the ones a probe MEASURES (an impersonated delete that must
# be refused, or must succeed), goes through this first.
s0_require_owned() {
  s0_owns_cluster "$1" || die "cluster $1 does not carry this run's s0run label: not deleting it"
}
owned_cluster_delete() {
  s0_require_owned "$1"
  cluster_gc delete "$@"
}
# A location is one zone or region, never '-' (GKE's all-locations alias answers an unreachable zone
# with exit 0 and a partial view, which is what the location scoping exists to avoid).
s0_check_location() {
  [[ $FLEET_S0_LOCATION =~ ^[a-z][a-z0-9-]+$ ]] || die "FLEET_S0_LOCATION must name one zone or region: $FLEET_S0_LOCATION"
}
create_cluster() {
  require_preflight
  local name="$1" allowed=false item
  for item in "${S0_CLUSTER_NAMES[@]}"; do [[ $item != "$name" ]] || allowed=true; done
  [[ $allowed == true ]] || die "cluster has no armed deterministic DELETE target: $name"
  # The sandbox reaper deletes a cluster with no valid ttl label on its next tick: label every one. The
  # s0run label is this run's ownership mark: finish() deletes only clusters that carry it.
  cluster_gc create "$name" --num-nodes=1 --machine-type="$S0_MACHINE_TYPE" --disk-size="$S0_DISK_GB"     --labels="fleet-s0=throwaway${S0_TTL:+,ttl=$S0_TTL}${S0_RUN:+,s0run=$S0_RUN}"
}
# Node size for every S0 cluster and pool. The default is the original fixture; a sandbox run may pick the
# smallest machine GKE accepts (e2-small, disk >= 16 GB): the probes measure IAM and API behaviour, not load.
S0_MACHINE_TYPE="${FLEET_S0_MACHINE_TYPE:-e2-standard-2}"
S0_DISK_GB="${FLEET_S0_DISK_GB:-20}"
assert_no_lien() {
  local liens
  # Liens are an alpha-track command group in current gcloud; the GA spelling is "Invalid choice".
  liens="$(gcloud alpha resource-manager liens list --project="$1" --format='value(name)')"
  [[ -z $liens ]] || die "project $1 carries a lien"
}
assert_deny() {
  required FLEET_S0_TEST_IDENTITY
  local denied="${FLEET_S0_DENIED_PRINCIPAL:-$FLEET_S0_TEST_IDENTITY}"
  [[ $denied == "$FLEET_S0_TEST_IDENTITY" && $denied != "$S0_REAPER" && $denied != "$S0_CLUSTER_REAPER" ]] ||
    die "E-b deny principal set must equal only the test identity, excluding both reapers"
  [[ $denied =~ ^[a-zA-Z0-9._-]+@[a-zA-Z0-9.-]+\.iam\.gserviceaccount\.com$ ]] ||
    die "test identity must be one service-account email"
}
check_delete_role() { # role permission target-project
  local role="$1" permission="$2" project="$3" rc=0
  gcloud iam roles describe "$role" --project="$project" --format=json >"$S0_OUT/role.json" 2>"$S0_OUT/role-error" || rc=$?
  if (( rc != 0 )); then
    grep -Eq 'NOT_FOUND|not found' "$S0_OUT/role-error" || die "cannot inspect reaper role"
    gcloud iam roles create "$role" --project="$project" --title="S0 scoped deletion" --permissions="$permission" --stage=GA --quiet
    gcloud iam roles describe "$role" --project="$project" --format=json >"$S0_OUT/role.json"
  fi
  python3 - "$S0_OUT/role.json" "$permission" <<'PY'
import json,sys
p=json.load(open(sys.argv[1]))
if not (p.get("includedPermissions")==[sys.argv[2]] and not p.get("deleted",False)): raise SystemExit("reaper role must have exactly one delete permission")
PY
}
scheduler_delete() { # job URI identity delay-seconds; yearly cron retries after scheduled time.
  local job="$1" uri="$2" identity="$3" delay="$4" base="${5:-$S0_STARTED}" schedule
  schedule="$(python3 - "$base" "$delay" <<'PY'
import datetime,sys
at=datetime.datetime.fromtimestamp(int(sys.argv[1])+int(sys.argv[2]),datetime.timezone.utc)
# Round UP to a minute: never fire before the requested deadline.
at=(at+datetime.timedelta(seconds=59)).replace(second=0,microsecond=0)
print(at.strftime("%M %H %d %m *"))
PY
)"
  gcloud scheduler jobs create http "$job" --project="$FLEET_S0_ADMIN_PROJECT"     --location="$FLEET_S0_SCHEDULER_LOCATION" --schedule="$schedule" --time-zone=Etc/UTC     --uri="$uri" --http-method=DELETE --oauth-service-account-email="$identity"     --oauth-token-scope=https://www.googleapis.com/auth/cloud-platform     --attempt-deadline=180s --max-retry-attempts=5 --quiet
}
arm_outer() {
  local target="$1" seconds="$2" number
  number="$(gcloud projects describe "$target" --format='value(projectNumber)')"
  [[ $number =~ ^[0-9]+$ ]] || die "missing project number for $target"
  check_delete_role fleetS0ProjectDelete resourcemanager.projects.delete "$target"
  gcloud projects add-iam-policy-binding "$target" --member="serviceAccount:$S0_REAPER"     --role="projects/$target/roles/fleetS0ProjectDelete" --condition=None --quiet >/dev/null
  scheduler_delete "s0-outer-$target-$S0_RUN"     "https://cloudresourcemanager.googleapis.com/v3/projects/$number" "$S0_REAPER" "$seconds" "${3:-$S0_STARTED}"
}
# FLEET_S0_REAPER=sandbox: ONE dedicated project whose clusters are swept by the scheduled reaper of
# hack/gke-sandbox-reaper (every cluster whose ttl label is missing, invalid or past is deleted,
# whoever created it; a valid ttl is never overridden by age). Instead of arming per-name deletes and a canary project, the preflight proves
# that reaper is armed AND has recently fired and succeeded on its own schedule, then stamps every
# cluster this run creates with a ttl. The reaper's own negative control (an expired cluster deleted
# by a scheduled tick, a valid one kept) is evidence recorded when it was built, not repeated here.
sandbox_reaper_preflight() {
  unset S0_PREFLIGHT
  local key account label existing name
  for key in FLEET_S0_PROJECT FLEET_S0_LOCATION FLEET_S0_SCHEDULER_LOCATION FLEET_S0_TEST_IDENTITY; do required "$key"; done
  s0_check_location
  S0_REAPER="${FLEET_S0_SANDBOX_REAPER:-gke-reaper@$FLEET_S0_PROJECT.iam.gserviceaccount.com}"
  S0_CLUSTER_REAPER="$S0_REAPER"
  assert_deny
  [[ -z ${GOOGLE_APPLICATION_CREDENTIALS:-} && -z ${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-} ]] ||
    die "Tier C requires short-lived user credentials, no credential key file"
  account="$(timeout 300 gcloud auth list --filter=status:ACTIVE --format='value(account)')"
  if [[ -z $account && -n ${CLOUDSDK_AUTH_ACCESS_TOKEN_FILE:-} ]]; then
    # A short-lived user token handed in by file (a container has no login): ask Google whose it is.
    curl --silent --show-error --max-time 60 --output "$S0_OUT/tokeninfo.json" --data-urlencode "access_token@$CLOUDSDK_AUTH_ACCESS_TOKEN_FILE"       https://oauth2.googleapis.com/tokeninfo >/dev/null || die "cannot identify the access token"
    account="$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("email",""))' "$S0_OUT/tokeninfo.json")"
    rm -f "$S0_OUT/tokeninfo.json"
  fi
  [[ -n $account && $account != *gserviceaccount.com* && $account != *$'
'* ]] ||
    die "Tier C requires exactly one active user identity"
  label="$(timeout 300 gcloud projects describe "$FLEET_S0_PROJECT" --format='value(labels.fleet-s0)')"
  [[ $label == throwaway ]] || die "spike project must carry fleet-s0=throwaway"
  assert_no_lien "$FLEET_S0_PROJECT"
  local where=(--project="$FLEET_S0_PROJECT")
  timeout 300 gcloud scheduler jobs describe gke-reaper "${where[@]}" --location="$FLEET_S0_SCHEDULER_LOCATION" --format=json >"$S0_OUT/reaper-schedule.json"
  timeout 300 gcloud run jobs describe gke-reaper "${where[@]}" --region="$FLEET_S0_SCHEDULER_LOCATION" --format=json >"$S0_OUT/reaper-job.json"
  timeout 300 gcloud run jobs executions list --job=gke-reaper "${where[@]}" --region="$FLEET_S0_SCHEDULER_LOCATION" --limit=5     --sort-by=~metadata.creationTimestamp --format=json >"$S0_OUT/reaper-executions.json"
  python3 - "$S0_OUT" "$FLEET_S0_PROJECT" "$FLEET_S0_SCHEDULER_LOCATION" "$S0_REAPER" "${FLEET_S0_REAPER_FRESH_SECONDS:-2700}" "${FLEET_S0_RUN_TTL_SECONDS:-21600}" <<'PY' || die "the sandbox reaper is not armed, not ticking, or not this project's"
import datetime,json,pathlib,sys
d,project,region,reaper,fresh,run_ttl=pathlib.Path(sys.argv[1]),sys.argv[2],sys.argv[3],sys.argv[4],int(sys.argv[5]),sys.argv[6]
def need(ok, why):
    # Not assert: python -O strips asserts, and this check must not be optional.
    if not ok:
        sys.exit("fleet-s0 preflight: " + why)
now=datetime.datetime.now(datetime.timezone.utc)
t=lambda s: datetime.datetime.fromisoformat(s.replace("Z","+00:00"))
s=json.loads((d/"reaper-schedule.json").read_text())
target=s["httpTarget"]
need(s["state"]=="ENABLED", "scheduler job is %s" % s["state"])
need(target["uri"]=="https://run.googleapis.com/v2/projects/%s/locations/%s/jobs/gke-reaper:run" % (project,region), "scheduler targets %s" % target["uri"])
need(target["oauthToken"]["serviceAccountEmail"]==reaper, "scheduler acts as the wrong identity")
need((now-t(s["lastAttemptTime"])).total_seconds()<=fresh, "scheduler has not fired recently")
need(not s.get("status",{}).get("code"), "last scheduled attempt failed: %s" % s["status"])
j=json.loads((d/"reaper-job.json").read_text())
spec=j["spec"]["template"]["spec"]["template"]["spec"]
need(spec["serviceAccountName"]==reaper, "reaper job runs as the wrong identity")
env={e["name"]:e.get("value") for e in spec["containers"][0].get("env",[])}
need(env.get("REAPER_PROJECT")==project, "reaper job sweeps another project")
ceiling=env.get("REAPER_MAX_TTL_SECONDS","")
need(isinstance(ceiling,str) and ceiling.isascii() and ceiling.isdigit() and 3600<=int(ceiling)<=28800, "reaper ttl ceiling %r is not between 1 and 8 hours" % (ceiling,))
need(run_ttl.isascii() and run_ttl.isdigit() and int(run_ttl)>=300, "this run's ttl %r is not a whole number of at least 300 seconds" % run_ttl)
need(int(run_ttl)<=int(ceiling), "this run's ttl (%ss) exceeds the reaper's ceiling (%ss): its clusters would be reaped mid-run" % (run_ttl, ceiling))
need(env.get("REAPER_DRY_RUN","") in ("","0"), "reaper job is in dry-run mode: it deletes nothing")
e=json.loads((d/"reaper-executions.json").read_text())
need(e, "reaper job has never run")
# Judge the newest FINISHED execution: the newest one may still be running (a tick that just fired).
done=sorted((x for x in e if x.get("status",{}).get("completionTime")), key=lambda x: x["metadata"]["creationTimestamp"])
need(done, "reaper job has never finished a run")
st=done[-1]["status"]
need(st.get("succeededCount",0)>=1 and (now-t(st["completionTime"])).total_seconds()<=fresh, "latest reaper execution did not succeed recently")
print("sandbox reaper: armed, last fired", s["lastAttemptTime"], "last succeeded", st["completionTime"])
PY
  # Only the names THIS run's experiments create must be absent (the reaper here is not name-based, so a
  # concurrent run's clusters are no hazard): a probe must never measure a cluster it did not create.
  # Location-scoped: the all-locations list answers an unreachable zone with an exit 0 and a partial view.
  existing="$(timeout 300 gcloud container clusters list --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION" --format='value(name)')"
  for name in "${S0_CLUSTER_NAMES[@]}"; do
    s0_name_in_run "$name" || continue
      [[ $'
'$existing$'
' != *$'
'$name$'
'* ]] || die "cluster $name already exists in the spike project"
  done
  S0_STARTED="$(date +%s)"
  s0_new_run
  # Absolute expiry for every cluster of this run, and the authority on its life: the reaper never
  # deletes a cluster with a valid ttl for its age, and the check above keeps this ttl under its ceiling.
  S0_TTL=$(( S0_STARTED + 10#${FLEET_S0_RUN_TTL_SECONDS:-21600} ))
  assert_deny
  S0_PREFLIGHT="$$"
}
reaper_preflight() {
  if [[ ${FLEET_S0_REAPER:-} == sandbox ]]; then sandbox_reaper_preflight; return; fi
  # Clear any inherited or previous-run capability before checking anything.
  unset S0_PREFLIGHT
  for key in FLEET_S0_ADMIN_PROJECT FLEET_S0_PROJECT FLEET_S0_FOLDER FLEET_S0_LOCATION       FLEET_S0_SCHEDULER_LOCATION FLEET_S0_TEST_IDENTITY FLEET_S0_CANARY_PROJECT; do required "$key"; done
  s0_check_location
  [[ $FLEET_S0_PROJECT != "$FLEET_S0_ADMIN_PROJECT" &&
     $FLEET_S0_CANARY_PROJECT != "$FLEET_S0_PROJECT" &&
     $FLEET_S0_CANARY_PROJECT != "$FLEET_S0_ADMIN_PROJECT" ]] || die "admin, spike and canary projects must differ"
  S0_REAPER="s0-reaper@$FLEET_S0_ADMIN_PROJECT.iam.gserviceaccount.com"
  S0_CLUSTER_REAPER="s0-cluster-reaper@$FLEET_S0_ADMIN_PROJECT.iam.gserviceaccount.com"
  assert_deny
  [[ -z ${GOOGLE_APPLICATION_CREDENTIALS:-} && -z ${CLOUDSDK_AUTH_CREDENTIAL_FILE_OVERRIDE:-} ]] ||
    die "Tier C requires short-lived user credentials, no credential key file"
  local account label name state deadline
  account="$(gcloud auth list --filter=status:ACTIVE --format='value(account)')"
  [[ -n $account && $account != *gserviceaccount.com* && $account != *dc-perf-runner* && $account != *$'\n'* ]] ||
    die "Tier C requires exactly one active user identity"
  label="$(gcloud projects describe "$FLEET_S0_PROJECT" --format='value(labels.fleet-s0)')"
  [[ $label == throwaway ]] || die "spike project must carry fleet-s0=throwaway"
  assert_no_lien "$FLEET_S0_PROJECT"
  check_delete_role fleetS0ClusterDelete container.clusters.delete "$FLEET_S0_PROJECT"
  # The reaper is armed against fixed cluster names: it must never be armed against a cluster this run did not create.
  existing="$(gcloud container clusters list --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION" --format='value(name)')"
  for name in "${S0_CLUSTER_NAMES[@]}"; do
    [[ $'
'$existing$'
' != *$'
'$name$'
'* ]] || die "cluster $name already exists in the spike project; the reaper would delete one this run did not create"
  done
  S0_STARTED="$(date +%s)"
  s0_new_run
  arm_outer "$FLEET_S0_PROJECT" 21600
  gcloud projects add-iam-policy-binding "$FLEET_S0_PROJECT"     --member="serviceAccount:$S0_CLUSTER_REAPER"     --role="projects/$FLEET_S0_PROJECT/roles/fleetS0ClusterDelete" --condition=None --quiet >/dev/null
  for name in "${S0_CLUSTER_NAMES[@]}"; do
    scheduler_delete "s0-inner-$name-$S0_RUN"       "https://container.googleapis.com/v1/projects/$FLEET_S0_PROJECT/locations/$FLEET_S0_LOCATION/clusters/$name"       "$S0_CLUSTER_REAPER" 14400
  done
  # The canary and its reaper are the only bootstrap creations before the capability is issued.
  # Never use Scheduler 'run': the scheduled job itself must actually fire.
  # The parent is a folder ID, or organizations/ID when the projects sit directly under the organization.
  local parent=(--folder="$FLEET_S0_FOLDER")
  [[ $FLEET_S0_FOLDER != organizations/* ]] || parent=(--organization="${FLEET_S0_FOLDER#organizations/}")
  gcloud projects create "$FLEET_S0_CANARY_PROJECT" "${parent[@]}" --labels=fleet-s0=canary --quiet
  assert_no_lien "$FLEET_S0_CANARY_PROJECT"
  arm_outer "$FLEET_S0_CANARY_PROJECT" 300 "$(date +%s)"
  deadline=$((SECONDS + ${FLEET_S0_TIMEOUT_SECONDS:-900}))
  while :; do
    state="$(gcloud projects describe "$FLEET_S0_CANARY_PROJECT" --format='value(lifecycleState)')"
    if [[ $state == DELETE_REQUESTED ]]; then echo "canary: DELETE_REQUESTED observed"; break; fi
    (( SECONDS < deadline )) || die "canary never reached DELETE_REQUESTED"
    sleep "${FLEET_S0_POLL_SECONDS:-10}"
  done
  assert_no_lien "$FLEET_S0_PROJECT"
  assert_deny
  S0_PREFLIGHT="$$"
}
deny_policy() {
  require_preflight
  assert_deny
  assert_no_lien "$FLEET_S0_PROJECT"
  python3 - "$FLEET_S0_TEST_IDENTITY" >"$S0_OUT/deny.json" <<'PY'
import json,sys
print(json.dumps({"displayName":"fleet-s0 E-b","rules":[{"denyRule":{
"deniedPrincipals":["principal://iam.googleapis.com/projects/-/serviceAccounts/"+sys.argv[1]],
"deniedPermissions":["container.googleapis.com/clusters.delete"]}}]}))
PY
  S0_PROJECT_NUMBER="$(gcloud projects describe "$FLEET_S0_PROJECT" --format='value(projectNumber)')"
  gcloud iam policies create "s0-eb-$S0_RUN" --attachment-point="cloudresourcemanager.googleapis.com/projects/$S0_PROJECT_NUMBER"     --kind=denypolicies --policy-file="$S0_OUT/deny.json"
}
remove_deny() {
  gcloud iam policies delete "s0-eb-$S0_RUN"     --attachment-point="cloudresourcemanager.googleapis.com/projects/$S0_PROJECT_NUMBER" --kind=denypolicies --quiet
}
expect_denied() {
  local output code=0
  output="$("$@" 2>&1)" || code=$?
  printf '%s\n' "$output"
  # gcloud spells a GKE refusal either PERMISSION_DENIED or "code=403 ... Required \"perm\" permission(s)"
  # (the first sandbox run of E-c found the second); anything else is not a refusal.
  [[ $code != 0 ]] && grep -Eq 'PERMISSION_DENIED|code=403|Required "[a-z.]+" permission' <<<"$output" ||
    die "expected PERMISSION_DENIED (exit $code)"
}
# A billable resource a probe could not remove after recording it: the run still fails, by name.
s0_leaked() { echo "fleet-s0 LEAKED: $*" >&2; echo "$*" >>"$S0_OUT/leaked"; }
result() { # ID verdict binds-json measurements-json
  printf '%s %s\n' "$1" "$2"
  python3 - "$S0_OUT/results.jsonl" "$@" "${S0_KUBERNETES_VERSION:-}" <<'PY'
import json,sys
with open(sys.argv[1],"a") as f:
    p=dict(id=sys.argv[2],verdict=sys.argv[3],binds=json.loads(sys.argv[4]),measured=json.loads(sys.argv[5]))
    if "kubernetes" in p["binds"]:
        if not (sys.argv[6]): raise SystemExit("missing measured Kubernetes version")
        p["kubernetes_version"]=sys.argv[6]
    f.write(json.dumps(p)+"\n")
PY
  [[ $2 != FAILS ]] || return 1
}

if [[ ${BASH_SOURCE[0]} == "$0" ]]; then
  [[ ${1:-} == --self-test ]] || die "lib.sh is a sourced library"
  exec bash "$S0_HERE/self-test.sh" lib
fi
