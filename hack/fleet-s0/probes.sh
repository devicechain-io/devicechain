#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# Called in the runner shell, so a Tier C probe cannot inherit a stale capability.
probe_a() {
  require_preflight
  curl --fail --silent --show-error 'https://container.googleapis.com/$discovery/rest?version=v1' >"$S0_OUT/discovery.json"
  local measured found
  measured="$(python3 - "$S0_OUT/discovery.json" <<'PY'
import json,sys
p=json.load(open(sys.argv[1]))["schemas"]["Cluster"]["properties"]
if not (p): raise SystemExit("empty Cluster schema")
fields=sorted(p)
found=[k for k in fields if "deletion" in k.lower() and "protect" in k.lower()]
print(json.dumps(dict(fields=fields,deletion_protection_fields=found)))
PY
)"
  found="$(python3 -c 'import json,sys; print(len(json.loads(sys.argv[1])["deletion_protection_fields"]))' "$measured")"
  if [[ $found != 0 ]]; then
    result E-a FAILS '["cloud"]' "$measured"
    return 1
  fi
  result E-a HOLDS '["cloud"]' "$measured"
}
probe_b() {
  require_preflight
  # Prove the identity can delete BEFORE attaching the deny.
  create_cluster s0-e-b-control
  s0_require_owned s0-e-b-control
  cluster_gc delete s0-e-b-control --impersonate-service-account="$FLEET_S0_TEST_IDENTITY"
  create_cluster s0-e-b
  deny_policy
  sleep "${FLEET_S0_DENY_SETTLE_SECONDS:-120}"
  s0_require_owned s0-e-b
  expect_denied cluster_gc delete s0-e-b --impersonate-service-account="$FLEET_S0_TEST_IDENTITY"
  [[ $(cluster_gc describe s0-e-b --format='value(status)') == RUNNING ]] ||
    die "E-b cluster is not RUNNING after refusal"
  remove_deny
  sleep "${FLEET_S0_DENY_SETTLE_SECONDS:-120}"
  s0_require_owned s0-e-b
  cluster_gc delete s0-e-b --impersonate-service-account="$FLEET_S0_TEST_IDENTITY"
  result E-b HOLDS '["cloud"]' '{"baseline_delete":true,"deny":"PERMISSION_DENIED","status":"RUNNING","remove_only_deny_delete":true}'
}
# E-b2 (replaces E-b and E-e, dropped by the 2026-12-16 ruling: IAM deny policies need an
# organization-level grant nobody will make). The ALLOW side instead: an identity holding only the
# console's intended roles (no container.clusters.delete) is refused a cluster delete with a
# missing-permission error; the control grants delete on THAT cluster only (an IAM condition on the
# resource name) and the same delete must then succeed, or the refusal proves nothing.
b2_permissions() { # identity -> prints the project-level permissions it holds among those asked
  local token code
  token="$(timeout 120 gcloud auth print-access-token --impersonate-service-account="$1")" || die "could not issue a token for $1"
  code="$(curl --silent --show-error --max-time 60 --output "$S0_OUT/b2-perms.json" --write-out '%{http_code}'     --header "Authorization: Bearer $token" --header 'Content-Type: application/json'     --data '{"permissions":["container.clusters.delete","container.clusters.create","container.clusters.update"]}'     "https://cloudresourcemanager.googleapis.com/v1/projects/$FLEET_S0_PROJECT:testIamPermissions")" || die "permission-probe transport failure"
  [[ $code == 200 ]] || die "testIamPermissions HTTP $code"
  python3 -c 'import json,sys; print(" ".join(sorted(json.load(open(sys.argv[1])).get("permissions",[]))))' "$S0_OUT/b2-perms.json"
}
probe_b2() {
  require_preflight
  required FLEET_S0_CONSOLE_IDENTITY
  local who="$FLEET_S0_CONSOLE_IDENTITY" held out rc=0 deadline refused_text granted_after=-1 start
  [[ $who =~ ^[a-zA-Z0-9._-]+@[a-zA-Z0-9.-]+\.iam\.gserviceaccount\.com$ && $who != "$S0_REAPER" ]] ||
    die "the console identity must be one service account, never the reaper"
  held="$(b2_permissions "$who")"
  local before="$held"
  echo "console identity holds (project level): $held"
  [[ " $held " != *" container.clusters.delete "* ]] || die "the console identity already holds container.clusters.delete: nothing to refuse"
  [[ " $held " == *" container.clusters.create "* ]] || die "the console identity cannot create clusters: not the console's intended roles"
  create_cluster s0-e-b2
  s0_require_owned s0-e-b2
  out="$(timeout 1800 gcloud container clusters delete s0-e-b2 --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION" --quiet --impersonate-service-account="$who" 2>&1)" || rc=$?
  printf '%s
' "$out"
  if (( rc == 0 )); then
    result E-b2 FAILS '["cloud"]' '{"refused_without_grant":false}'
    return 1
  fi
  grep -Eq 'Required "container\.clusters\.delete" permission|PERMISSION_DENIED' <<<"$out" ||
    die "the console identity's delete failed, but not with a missing-permission error"
  refused_text="$(grep -Eo 'Required "container\.clusters\.delete" permission\(s\)|PERMISSION_DENIED' <<<"$out" | sed -n '1p')"
  [[ $(timeout 300 gcloud container clusters describe s0-e-b2 --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION" --format='value(status)') == RUNNING ]] || die "s0-e-b2 is not RUNNING after the refusal"
  # Control: delete on THIS cluster only, through a condition on the resource name.
  check_delete_role fleetS0ClusterDelete container.clusters.delete "$FLEET_S0_PROJECT"
  S0_B2_CONDITION="expression=resource.name.endsWith('/clusters/s0-e-b2'),title=s0-e-b2-only-$S0_RUN"
  export S0_B2_CONDITION S0_B2_MEMBER="serviceAccount:$who"
  timeout 300 gcloud projects add-iam-policy-binding "$FLEET_S0_PROJECT" --member="$S0_B2_MEMBER"     --role="projects/$FLEET_S0_PROJECT/roles/fleetS0ClusterDelete" --condition="$S0_B2_CONDITION" --quiet >/dev/null
  held="$(b2_permissions "$who")"
  [[ " $held " != *" container.clusters.delete "* ]] || die "the conditional grant reads as project-wide delete"
  start="$(date +%s)"
  deadline=$((SECONDS + ${FLEET_S0_IAM_PROPAGATION_SECONDS:-420}))
  while :; do
    s0_require_owned s0-e-b2
    rc=0; out="$(timeout 1800 gcloud container clusters delete s0-e-b2 --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION" --quiet --impersonate-service-account="$who" 2>&1)" || rc=$?
    if (( rc == 0 )); then granted_after=$(( $(date +%s) - start )); break; fi
    grep -Eq 'Required "container\.clusters\.delete" permission|PERMISSION_DENIED' <<<"$out" ||
      { printf '%s
' "$out"; die "the granted delete failed for a reason other than permission"; }
    (( SECONDS < deadline )) || { printf '%s
' "$out"; die "the per-cluster grant never let the delete through: the refusal proves nothing"; }
    sleep "${FLEET_S0_POLL_SECONDS:-30}"
  done
  timeout 300 gcloud projects remove-iam-policy-binding "$FLEET_S0_PROJECT" --member="$S0_B2_MEMBER"     --role="projects/$FLEET_S0_PROJECT/roles/fleetS0ClusterDelete" --condition="$S0_B2_CONDITION" --quiet >/dev/null
  export S0_B2_CONDITION=
  result E-b2 HOLDS '["cloud"]' "$(python3 - "$before" "$refused_text" "$granted_after" <<'PY'
import json,sys
# Only what was measured: three permissions asked of testIamPermissions (not the identity's role set),
# and a grant conditioned on the cluster NAME (any location), which did not read as project-wide.
print(json.dumps(dict(
  permissions_checked=["container.clusters.create","container.clusters.delete","container.clusters.update"],
  permissions_held_without_grant=sys.argv[1].split(),
  permissions_method="testIamPermissions on the project, as the identity; its full role set was not measured",
  refused_without_grant=True, refusal=sys.argv[2], cluster_running_after_refusal=True,
  grant_condition="resource.name.endsWith('/clusters/s0-e-b2')",
  grant_scope="clusters named s0-e-b2 in any location of the project; the grant did not read as project-wide container.clusters.delete under testIamPermissions",
  control_delete_succeeded=True, control_effective_after_s=int(sys.argv[3]))))
PY
)"
}
probe_c() {
  require_preflight
  required FLEET_S0_UPDATE_ONLY_IDENTITY
  required FLEET_S0_UPDATE_ONLY_ROLE
  # The subject role is deliberately narrower than the candidate apply role.
  gcloud iam roles describe "$FLEET_S0_UPDATE_ONLY_ROLE" --project="$FLEET_S0_PROJECT" --format=json >"$S0_OUT/update-role.json"
  python3 - "$S0_OUT/update-role.json" <<'PY'
import json,sys
p=set(json.load(open(sys.argv[1]))["includedPermissions"])
if not ("container.clusters.update" in p): raise SystemExit("fleet-s0: check failed (probes.sh:116)")
if not (p <= {"container.clusters.update","container.clusters.get","container.operations.get"}): raise SystemExit("fleet-s0: check failed (probes.sh:117)")
PY
  create_cluster s0-e-c
  gcloud container node-pools create probe --cluster=s0-e-c --num-nodes=1 --machine-type="$S0_MACHINE_TYPE" --disk-size="$S0_DISK_GB"     --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION"
  gcloud container node-pools delete probe --cluster=s0-e-c --project="$FLEET_S0_PROJECT"     --location="$FLEET_S0_LOCATION" --impersonate-service-account="$FLEET_S0_UPDATE_ONLY_IDENTITY" --quiet
  # Remove ONLY the measured role, then repeat on a second node pool.
  gcloud container node-pools create control --cluster=s0-e-c --num-nodes=1 --machine-type="$S0_MACHINE_TYPE" --disk-size="$S0_DISK_GB"     --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION"
  export S0_RESTORE_UPDATE_ROLE=true
  gcloud projects remove-iam-policy-binding "$FLEET_S0_PROJECT"     --member="serviceAccount:$FLEET_S0_UPDATE_ONLY_IDENTITY"     --role="projects/$FLEET_S0_PROJECT/roles/$FLEET_S0_UPDATE_ONLY_ROLE" --condition=None --quiet
  sleep "${FLEET_S0_DENY_SETTLE_SECONDS:-120}"
  expect_denied gcloud container node-pools delete control --cluster=s0-e-c --project="$FLEET_S0_PROJECT"     --location="$FLEET_S0_LOCATION" --impersonate-service-account="$FLEET_S0_UPDATE_ONLY_IDENTITY" --quiet
  owned_cluster_delete s0-e-c
  result E-c HOLDS '["cloud"]' '{"update_only_pool_delete":true,"without_update":"PERMISSION_DENIED","scope":"control plane only"}'
}
iam_has_delete() {
  local token code answer
  token="$(gcloud auth print-access-token --impersonate-service-account="$FLEET_S0_TEST_IDENTITY")" || die "could not issue permission-probe token"
  code="$(curl --silent --show-error --output "$S0_OUT/permissions.json" --write-out '%{http_code}'     --header "Authorization: Bearer $token" --header 'Content-Type: application/json'     --data '{"permissions":["container.clusters.delete"]}'     "https://cloudresourcemanager.googleapis.com/v1/projects/$FLEET_S0_PROJECT:testIamPermissions")" || die "permission-probe transport failure"
  [[ $code == 200 ]] || die "testIamPermissions HTTP $code"
  answer="$(python3 - "$S0_OUT/permissions.json" <<'PY'
import json,sys
p=json.load(open(sys.argv[1]))
if not (isinstance(p,dict) and "error" not in p): raise SystemExit("fleet-s0: check failed (probes.sh:139)")
if not (isinstance(p.get("permissions",[]),list)): raise SystemExit("fleet-s0: check failed (probes.sh:140)")
print("allowed" if "container.clusters.delete" in p.get("permissions",[]) else "denied")
PY
)" || die "malformed testIamPermissions response"
  case "$answer" in allowed) return 0 ;; denied) return 1 ;; *) die "invalid permission result" ;; esac
}
probe_e() {
  require_preflight
  local start elapsed deadline
  : >"$S0_OUT/deny-latencies"
  for _ in 1 2 3 4 5; do
    iam_has_delete || die "E-e baseline lacks delete permission"
    start="$(date +%s)"
    deny_policy
    deadline=$((SECONDS + ${FLEET_S0_TIMEOUT_SECONDS:-900}))
    while iam_has_delete; do
      (( SECONDS < deadline )) || die "deny did not become effective"
      sleep "${FLEET_S0_POLL_SECONDS:-2}"
    done
    elapsed=$(( $(date +%s) - start ))
    echo "$elapsed" >>"$S0_OUT/deny-latencies"
    remove_deny
    deadline=$((SECONDS + ${FLEET_S0_TIMEOUT_SECONDS:-900}))
    until iam_has_delete; do
      (( SECONDS < deadline )) || die "removed deny did not restore baseline permission"
      sleep "${FLEET_S0_POLL_SECONDS:-2}"
    done
  done
  result E-e HOLDS '["cloud"]' "$(python3 - "$S0_OUT/deny-latencies" <<'PY'
import json,statistics,sys
samples=[int(x) for x in open(sys.argv[1])]
if not (len(samples)==5): raise SystemExit("fleet-s0: check failed (probes.sh:171)")
print(json.dumps(dict(samples_s=samples,median_s=statistics.median(samples),max_s=max(samples),
measurement="Resource Manager testIamPermissions for container.clusters.delete")))
PY
)"
}
probe_f2() {
  require_preflight
  # Do not disable the operator or either teardown identity.
  assert_deny
  create_cluster s0-e-f2
  local token start deadline code cached=-1 fresh=-1 pre_status post_status
  token="$(gcloud auth print-access-token --impersonate-service-account="$FLEET_S0_TEST_IDENTITY" --lifetime=3600)"
  local uri="https://container.googleapis.com/v1/projects/$FLEET_S0_PROJECT/locations/$FLEET_S0_LOCATION/clusters/s0-e-f2"
  token_status() {
    curl --silent --show-error --output "$S0_OUT/token-probe.json" --write-out '%{http_code}'       --header "Authorization: Bearer $token" "$uri"
  }
  pre_status="$(token_status)"
  [[ $pre_status == 200 ]] || die "cached-token baseline HTTP $pre_status"
  start="$(date +%s)"
  # EXIT restores containment even when a measurement fails; teardown does not use this identity.
  export S0_DISABLED_IDENTITY="$FLEET_S0_TEST_IDENTITY"
  gcloud iam service-accounts disable "$FLEET_S0_TEST_IDENTITY" --project="$FLEET_S0_PROJECT" --quiet
  deadline=$((SECONDS + 900))
  while (( cached < 0 || fresh < 0 )); do
    code="$(token_status)"
    case "$code" in
      200) ;;
      401|403)
        python3 - "$S0_OUT/token-probe.json" <<'PY'
import json,sys
if not (json.load(open(sys.argv[1]))["error"]["status"] in ("PERMISSION_DENIED","UNAUTHENTICATED")): raise SystemExit("fleet-s0: check failed (probes.sh:202)")
PY
        (( cached >= 0 )) || cached=$(( $(date +%s) - start ))
        ;;
      *) die "unexpected cached-token HTTP $code" ;;
    esac
    if ! gcloud auth print-access-token --impersonate-service-account="$FLEET_S0_TEST_IDENTITY" >"$S0_OUT/fresh-token" 2>"$S0_OUT/fresh-error"; then
      grep -Eq 'PERMISSION_DENIED|disabled' "$S0_OUT/fresh-error" || die "fresh issuance failed for an unrelated reason"
      (( fresh >= 0 )) || fresh=$(( $(date +%s) - start ))
    fi
    (( SECONDS < deadline )) || die "not observed before re-enable deadline; token must remain unexpired"
    (( cached >= 0 && fresh >= 0 )) || sleep "${FLEET_S0_POLL_SECONDS:-5}"
  done
  gcloud iam service-accounts enable "$FLEET_S0_TEST_IDENTITY" --project="$FLEET_S0_PROJECT" --quiet
  sleep "${FLEET_S0_DENY_SETTLE_SECONDS:-120}"
  (( $(date +%s) - start < 3300 )) || die "pre-disable token may have expired"
  post_status="$(token_status)"
  [[ $post_status == 200 || $post_status == 401 || $post_status == 403 ]] || die "unexpected re-enable HTTP $post_status"
  export S0_DISABLED_IDENTITY=
  owned_cluster_delete s0-e-f2
  result E-f2 HOLDS '["cloud"]' "{\"cached_refusal_s\":$cached,\"fresh_issuance_refusal_s\":$fresh,\"pre_disable_token_after_reenable_http\":$post_status,\"containment_only\":true}"
}
probe_g_gcs() {
  require_preflight
  local bucket="$FLEET_S0_PROJECT-s0-lock-$S0_RUN" pid rc=0
  export GOOGLE_OAUTH_ACCESS_TOKEN
  GOOGLE_OAUTH_ACCESS_TOKEN="$(gcloud auth print-access-token)"
  mkdir "$S0_OUT/gcs"
  gcloud storage buckets create "gs://$bucket" --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_SCHEDULER_LOCATION" --uniform-bucket-level-access
  cat >"$S0_OUT/gcs/main.tf" <<EOF
terraform {
  required_version = "= 1.10.10"
  backend "gcs" {
    bucket = "$bucket"
    prefix = "probe"
  }
}
resource "terraform_data" "probe" {
  provisioner "local-exec" {
    command = "touch started; while [ ! -f release ]; do sleep 1; done"
  }
}
EOF
  tofu -chdir="$S0_OUT/gcs" init -input=false
  tofu -chdir="$S0_OUT/gcs" apply -auto-approve -input=false >"$S0_OUT/gcs-apply.log" 2>&1 &
  pid=$!
  wait_file "$S0_OUT/gcs/started" "$pid"
  kill -KILL "$pid"
  wait "$pid" || rc=$?
  [[ $rc != 0 ]] || die "SIGKILL did not stop writer"
  gcloud storage cat "gs://$bucket/probe/default.tflock" >"$S0_OUT/gcs-lock.json"
  python3 - "$S0_OUT/gcs-lock.json" <<'PY'
import json,sys
p=json.load(open(sys.argv[1]))
if not (p["ID"] and p["Who"] and p["Operation"] and p["Created"]): raise SystemExit("fleet-s0: check failed (probes.sh:256)")
PY
  # Negative control: after holder verification, unlock only the killed writer, run to completion.
  # The gcs backend's lock id is the lock OBJECT's generation, not the "ID" inside it (the first real
  # run found force-unlock refusing the latter: "Lock ID should be numerical value").
  local lock
  lock="$(gcloud storage objects describe "gs://$bucket/probe/default.tflock" --format='value(generation)')"
  [[ $lock =~ ^[0-9]+$ ]] || die "no generation for the lock object"
  tofu -chdir="$S0_OUT/gcs" force-unlock -force "$lock"
  touch "$S0_OUT/gcs/release"
  tofu -chdir="$S0_OUT/gcs" apply -auto-approve -input=false
  if gcloud storage cat "gs://$bucket/probe/default.tflock" >"$S0_OUT/lock-control" 2>&1; then
    die "completed writer still has a lock"
  fi
  grep -Eq '404|not found|No URLs matched|matched no objects' "$S0_OUT/lock-control" || die "cannot prove lock absent"
  gcloud storage rm --recursive "gs://$bucket" --quiet
  result E-g-gcs HOLDS '["tofu","cloud"]' "$(python3 - "$S0_OUT/gcs-lock.json" <<'PY'
import json,sys
print(json.dumps(dict(sigkill_lock=json.load(open(sys.argv[1])),completed_apply_lock_absent=True)))
PY
)"
}
wait_file() {
  local deadline=$((SECONDS + 120))
  while [[ ! -f $1 ]]; do
    kill -0 "$2" 2>/dev/null || die "runner exited before checkpoint $1"
    (( SECONDS < deadline )) || die "checkpoint timed out: $1"
    sleep 1
  done
}
probe_k() {
  require_preflight
  create_cluster s0-e-k
  export KUBECONFIG="$S0_OUT/kubeconfig"
  cluster_gc get-credentials s0-e-k
  S0_KUBERNETES_VERSION="$(kubectl version -o json | python3 -c 'import json,sys; print(json.load(sys.stdin)["serverVersion"]["gitVersion"].removeprefix("v"))')"
  export S0_KUBERNETES_VERSION
  cat >"$S0_OUT/pvc.yaml" <<'YAML'
apiVersion: storage.k8s.io/v1
kind: StorageClass
metadata:
  name: s0-retain
provisioner: pd.csi.storage.gke.io
reclaimPolicy: Retain
volumeBindingMode: WaitForFirstConsumer
---
apiVersion: v1
kind: PersistentVolumeClaim
metadata:
  name: s0-data
spec:
  storageClassName: s0-retain
  accessModes: [ReadWriteOnce]
  resources:
    requests:
      storage: 1Gi
---
apiVersion: v1
kind: Pod
metadata:
  name: s0-writer
spec:
  containers:
    - name: writer
      image: busybox:1.37.0
      command: [sh, -c, 'echo s0 > /data/probe; sleep 86400']
      volumeMounts:
        - name: data
          mountPath: /data
  volumes:
    - name: data
      persistentVolumeClaim:
        claimName: s0-data
---
apiVersion: snapshot.storage.k8s.io/v1
kind: VolumeSnapshotClass
metadata:
  name: s0-retain
driver: pd.csi.storage.gke.io
deletionPolicy: Retain
---
apiVersion: snapshot.storage.k8s.io/v1
kind: VolumeSnapshot
metadata:
  name: s0-snapshot
spec:
  volumeSnapshotClassName: s0-retain
  source:
    persistentVolumeClaimName: s0-data
YAML
  kubectl apply -f "$S0_OUT/pvc.yaml"
  kubectl wait pod/s0-writer --for=condition=Ready --timeout=300s
  kubectl wait volumesnapshot/s0-snapshot --for=jsonpath='{.status.readyToUse}'=true --timeout=300s
  kubectl get pv -o json >"$S0_OUT/pv-before.json"
  kubectl get volumesnapshotcontent -o json >"$S0_OUT/snapshot-before.json"
  gcloud compute disks list --project="$FLEET_S0_PROJECT" --format=json >"$S0_OUT/disks-before.json"
  gcloud compute snapshots list --project="$FLEET_S0_PROJECT" --format=json >"$S0_OUT/snapshots-before.json"
  owned_cluster_delete s0-e-k
  gcloud compute disks list --project="$FLEET_S0_PROJECT" --format=json >"$S0_OUT/disks-after.json"
  gcloud compute snapshots list --project="$FLEET_S0_PROJECT" --format=json >"$S0_OUT/snapshots-after.json"
  result E-k HOLDS '["cloud","kubernetes"]' "$(python3 - "$S0_OUT" <<'PY'
import json,pathlib,sys
d=pathlib.Path(sys.argv[1])
pv=json.loads((d/"pv-before.json").read_text())["items"]
contents=json.loads((d/"snapshot-before.json").read_text())["items"]
disks={p["spec"]["csi"]["volumeHandle"].split("/")[-1] for p in pv}
snapshots={p["status"]["snapshotHandle"].split("/")[-1] for p in contents}
if not (disks and snapshots): raise SystemExit("disk and snapshot creation controls missing")
after_d=json.loads((d/"disks-after.json").read_text())
after_s=json.loads((d/"snapshots-after.json").read_text())
print(json.dumps(dict(disks=[x["name"] for x in after_d if x["name"] in disks],
snapshots=[x["name"] for x in after_s if x["name"] in snapshots],
disk_handles=sorted(disks),snapshot_handles=sorted(snapshots))))
PY
)"
  # The survivors are the measurement, and they bill: remove them once recorded. Only what this probe
  # made and saw survive: a resource whose FULL identity (project, zone, name) matches a handle its own
  # PV or snapshot content recorded, and that the post-delete listing still holds. A bare name is not
  # an identity, and a handle in another project or zone is not this probe's to delete.
  # Read the survivors BEFORE the loop: a process substitution drops the reader's exit status, and a
  # reader that failed would then look like nothing to clean up.
  local kind where survivor survivors
  survivors="$(python3 "$S0_HERE/instrument.py" k-survivors "$S0_OUT" "$FLEET_S0_PROJECT" "$FLEET_S0_LOCATION")" ||
    { s0_leaked "E-k survivors (could not be read back; check disks and snapshots by hand)"; return 1; }
  while read -r kind where survivor; do
    case "$kind" in
      disk) timeout 600 gcloud compute disks delete "$survivor" --zone="$where" --project="$FLEET_S0_PROJECT" --quiet ||
              s0_leaked "disk $survivor" ;;
      snapshot) timeout 600 gcloud compute snapshots delete "$survivor" --project="$FLEET_S0_PROJECT" --quiet ||
              s0_leaked "snapshot $survivor" ;;
    esac
  done <<<"$survivors"
}
experiment() {
  case "$1" in
    E-a) probe_a ;;
    E-b) probe_b ;;
    E-b2) probe_b2 ;;
    E-c) probe_c ;;
    E-d) probe_d ;;
    E-e) probe_e ;;
    E-f) probe_f ;;
    E-f2) probe_f2 ;;
    E-g) if [[ $S0_BACKEND == pg ]]; then probe_g_pg; else probe_g_gcs; fi ;;
    E-h) probe_h ;;
    E-i) probe_i ;;
    E-j) probe_j ;;
    E-k) probe_k ;;
    E-l) probe_l ;;
    *) die "unknown experiment $1" ;;
  esac
}
