#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
# shellcheck disable=SC2034,SC2154 # upgrade-rig owns the dynamically scoped helpers.

snapshot_roll_receipt() {
  python3 -B "$repo_root/hack/lib/bulk-change-roll.py" receipt "$1"
}

# N02 is isolated to a disposable old writer. The retained writer's deployment
# and its shared configuration are also what the subsequent clean window reads.
snapshot_roll_config_control() (
  [[ "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 && -s "${SR_DIR:?}/expected.json" ]] ||
    fail "snapshot restart control requires an active run"
  load_cluster_target
  [[ "$(k get namespace kube-system -o jsonpath='{.metadata.uid}')" == "${SR_CLUSTER_UID:?}" ]] ||
    fail "snapshot restart control found another cluster"
  local plant=snapshot-roll-invalid config template image logs stop
  template="$(au_k get deployment snapshot-roll-old -o json)"
  image="$(jq -er '.spec.template.spec.containers[0].image' <<<"$template")"
  config="$(jq -er '.spec.template.spec.volumes[] | select(.name=="instance-config").secret.secretName' <<<"$template")"
  trap 'au_k delete deployment "$plant" --ignore-not-found --wait --timeout=180s; au_k delete secret "$plant" --ignore-not-found' EXIT
  v118_secret_copy "$config" "$plant" '. + {zzSnapshotRollRestartControl:true}'
  oldpod_manifest "$template" "$plant" "$image" |
    jq --arg secret "$plant" "$v118_mount_filter" | au_k create -f - >/dev/null
  stop=$((SECONDS+180))
  while ((SECONDS < stop)); do
    logs="$(au_k logs "deployment/$plant" --tail=40 2>/dev/null || true)"
    if grep -Fq 'unknown field "zzSnapshotRollRestartControl"' <<<"$logs"; then
      printf '%s\n' "$logs" >"$SR_DIR/restart-config-control.log"
      return 0
    fi
    sleep 2
  done
  fail "N02 did not show the planted configuration rejection"
)

cmd_snapshot_roll() (
  [[ "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 && "$work" == /* && ! -e "$work" ]] ||
    fail "snapshot roll requires its own fresh absolute work directory"
  need_all
  need python3
  local existing pg db uid fixture old backup
  existing="$(kind get clusters)"
  ! grep -Fxq "$cluster" <<<"$existing" || fail "remove the existing $cluster rig before snapshot roll"
  umask 077
  mkdir -p "$work"/{snapshot-roll,bin}
  local sr_dir="$work/snapshot-roll"
  python3 -B "$repo_root/hack/lib/bulk-change-roll.py" verify "$sr_dir"
  cmd_up
  (cd "$repo_root/backend/tools/drdrill" && go build -o "$work/bin/bulkroll" ./cmd/bulkroll)

  local v118_copies=(snapshot-roll-old snapshot-roll-spare snapshot-roll-invalid)
  local v118_secrets=(snapshot-roll-invalid) bc_pids=() bc_nats_tls=()
  local v118_private="" bc_dir="$sr_dir" bc_nats_user bc_nats_pass bc_instance_id
  trap v118_clean EXIT
  old="$(v118_copy device-management snapshot-roll-old old .)"
  backup="$(v118_copy device-management snapshot-roll-spare old .)"
  pg="$(pg_pod)"
  db="$(rdb_database "$pg" fleet_operation_lines)"
  uid="$(k get namespace kube-system -o jsonpath='{.metadata.uid}')"
  fixture="sr$(openssl rand -hex 6)"
  local admin_pass
  admin_pass="$(superuser_password)"
  DC_ADMIN_PASSWORD="$admin_pass" "$apiprobe" bulkchange f6l-fixture --instance "$instance" --tenant "$fixture" \
    --server "$api_server" --scheme "$api_scheme" --count 100000 --receipt "$work/receipt.json" --env "$work/fixture.env"
  DC_ADMIN_PASSWORD="$admin_pass" "$apiprobe" bulkchange f6l-fixture --instance "$instance" --tenant "$fixture-race" \
    --server "$api_server" --scheme "$api_scheme" --count 80 --receipt "$work/race-receipt.json" --env "$work/race-fixture.env"
  bc_nats_setup
  export SR_DIR="$sr_dir" SR_KUBE_CONTEXT="$kube_context" SR_NAMESPACE="$namespace" SR_CLUSTER_UID="$uid"
  export SR_PG_POD="$pg" SR_DATABASE="$db" SR_INSTANCE="$instance" SR_FIXTURE="$fixture"
  export SR_INGRESS="$api_scheme://$api_server" SR_WORK="$work" SR_PROBE="$apiprobe"
  export SR_RETAINED SR_SPARE
  SR_RETAINED="$(jq -er .pod.uid <<<"$old")"
  SR_SPARE="$(jq -er .pod.uid <<<"$backup")"
  export SR_NATS_USER="$bc_nats_user" SR_NATS_INSTANCE="$bc_instance_id" SR_NATS_PORT="$bc_port_nats"
  export DC_BC_NATS_PASSWORD="$bc_nats_pass"
  python3 -B "$repo_root/hack/lib/bulk-change-roll.py" run "${bc_nats_tls[@]}"
)
