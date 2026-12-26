#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The harborpulse rig: one compressed day of the harborpulse scenario against a real instance,
# judged by cmd/scenario-verify, and the same day with each planted defect, which must turn its
# own invariant red.
#
# WHAT THIS GATES
#
# harborpulse drives seven DETECT rule kinds, two command-carrying rules whose commands change the
# telemetry, an area correlation, a store-and-forward burst, a geofence rule, a calculated metric,
# LoRaWAN gauges decoded by tenant decoders, a signed webhook, an MQTT connector, an escalating
# mail notification, dynamic groups with a group-scoped rule, CALENDAR and SOLAR campaigns with a
# holiday, a maintenance window, an asset hierarchy and a typed relationship graph through one
# 24-minute sim day and the following night's rollout. scenario-verify reads the platform back over the
# tenant GraphQL APIs as the sim's own identity, and the in-cluster sink's record, and judges:
#
#   flood-escalates             one flood alarm per gauge, raised at MINOR, escalating in place to
#                               CRITICAL on East Quay only without clearing on the way, and clearing
#   pump-commanded              start-pump SUCCESSFUL, the pump running and its well falling, the
#                               well never reaching the pump's own float
#   derate-obeyed               derate SUCCESSFUL, the cap reported at 11 kW, the connector reading
#                               below the rule's level before the long session ends, the alarm cleared
#   air-lock-only-east          pump-air-lock for the East Quay pump only, inside its window
#   correlation-fires           previewRule of quay-flooding fires for East Quay only
#   correlation-control-is-red  the same preview with a count no quay reaches is judged red (the
#                               verifier runs this control itself, in the same day)
#   outage-blast-radius         light-silent / charger-offline for exactly the East Quay devices
#   backfill-stored             every reading a charger buffered in the outage is stored at the
#                               time it was taken, and nothing else in the outage: the exact set
#   ota-artifact-trusted        exact signed synthetic charger firmware and pinned ACTIVE signer
#   ota-targets-exact           rollout freezes exactly the six chargers in hp-all-chargers
#   ota-concurrency             platform limit and dispatch timeline peak at two; live samples <= 2
#   ota-outcomes                north-1 fails verification; every other frozen target updates
#   burst-rate-limited          real restore HTTP 429s while ordinary traffic fits hp-governed
#   burst-caught-up             refused entries are retried and stored exactly with original values
#   replacement-identity       one physical replacement preserves logical identity and readings
#   replacement-credential     retired credentials disabled and refused by ingress; new one enabled
#                              (while the replacement is refused, sim.HarborpulseReplacementWithheld,
#                              both instead hold that the refusal changed nothing: same gauge, no
#                              record, original credential enabled and accepted, readings throughout)
#   charger-mqtt-stored         token MQTT chargers store readings and have asserted ONLINE presence
#   charger-x509-admitted       pinned certificate chargers store; revoked charger is refused afterwards
#   connectivity-alarm         the planted MQTT disconnect raises, reconnect clears
#   config-applied             current desired revision/digest APPLIED; planted rejection REJECTED
#   pull-commands-complete     HTTP_PULL lamps act on and complete pulled commands
#   truck-fence                 truck-in-flood-plain while the truck is in the flood plain fence
#   well-fill-calculated        each pump's calculated well fill is its level over its well's depth
#   lora-decoded                each LoRaWAN gauge's uplinks decoded to exactly the level it sent
#   attribute-threshold-moves   pump alarms follow shared thresholds before/after the change
#   downlink-acknowledged       one confirmed gauge command succeeds and changes stored cadence
#   backfill-completes          a platform backfill fills a measured gap with correct values
#   decoder-failure-visible     the legacy gauge's undecodable uplinks recorded as DECODE_FAILED
#   webhook-signed              the flood webhook reached the sink for exactly the East Quay gauges,
#                               signed with the tenant's secret
#   webhook-signature-control-is-red  the same deliveries under a secret the platform never had are
#                               judged red (the verifier runs this control itself)
#   mqtt-bulletin               a flood bulletin on the tenant's MQTT topic for every gauge
#   notify-escalates            each gauge's flood alarm paged the duty officer and, unacknowledged,
#                               paged again; each page reached the sink as a mail naming that
#                               gauge and that trigger
#   notify-ack-control-is-red   the gauge the verifier acknowledged was paged and not escalated
#                               (the verifier runs this control itself)
#   groups-resolve              each dynamic group resolves to exactly the devices its attributes put in it
#   group-scoped-rule           wet-well-watch for the critical pumps only, though every well crossed it
#   night-dim-campaign          the day's CALENDAR dim reached exactly East Quay's lights, which reported 40 %
#   solar-wave                  every lamp's SOLAR instant is the sun at its platform-held position, east
#                               to west (judged on the PLANNED cycles: real dusk is not compressed)
#   holiday-skipped             the dusk campaign planned nothing for its holiday; the dawn one did
#   window-holds-flush          the DISRUPTIVE flush waited for the pump controllers' maintenance window
#   maintenance-holds-page     East Quay flicker page held through lamp service and released afterward
#   maintenance-control-pages  identical North Quay flicker pages promptly, with the hold check red
#   asset-hierarchy             meters under their buildings, pumps under their stations, each under its quay
#   feeder-blast-radius         each feeder feeds its own quay; every device the failed one feeds went silent
#   east-quay-hold              held campaign, REACT, queued pull and bulk effects succeed with SHADOW decisions
#
# THE SINK. The webhook, the MQTT bulletins and the mail go to ONE pod inside the cluster
# (cmd/scenario-sink in namespace harborpulse-sinks, service hp-sink), so the rig needs no route out
# of the cluster. The platform's egress guard refuses a private address unless the operator admits
# it, so `up` creates the sink BEFORE the instance and bootstraps it with
# --dev-allow-egress <the sink's ClusterIP> and --enable-area outbound-connectors. Every sim's
# deliveries land in the same sink; the verifier tells its own apart by the tenant's signing secret
# (webhooks), the tenant in the topic (MQTT) and in the recipient (mail).
#
# It is a manual rig like hack/outage-rig.sh and hack/ota-rig.sh, and it follows their one rule: a
# check is worth nothing until it has been shown to fail. So beside the clean day it runs one day
# per planted defect, each on a sim of its own (its own tenant), all at once:
#
#   control             planted as                          must turn red
#   flood-split-key     --scenario-defect flood-split-key   flood-escalates
#   flood-clear-between-tiers  --scenario-defect flood-clear-between-tiers  flood-escalates
#   no-far-end          --no-command-far-end                pump-commanded
#   refuse-derate       --scenario-defect refuse-derate     derate-obeyed
#   air-lock-basin      --scenario-defect air-lock-basin    air-lock-only-east
#   silence-north-lamp  --scenario-defect silence-north-lamp outage-blast-radius
#   drop-backfill       --scenario-defect drop-backfill     backfill-stored
#   unsigned-webhook    --scenario-defect unsigned-webhook  webhook-signed
#   mqtt-unreachable    --scenario-defect mqtt-unreachable  mqtt-bulletin
#   truck-stays-home    --scenario-defect truck-stays-home  truck-fence
#   wrong-well-depth    --scenario-defect wrong-well-depth  well-fill-calculated
#   lora-wrong-scale    --scenario-defect lora-wrong-scale  lora-decoded
#   legacy-decoder-fixed --scenario-defect legacy-decoder-fixed decoder-failure-visible
#   ota-signature-omitted --scenario-defect ota-signature-omitted ota-artifact-trusted
#   ota-group-missing-charger --scenario-defect ota-group-missing-charger ota-targets-exact
#   ota-cap-three       --scenario-defect ota-cap-three       ota-concurrency
#   ota-failure-disabled --scenario-defect ota-failure-disabled ota-outcomes
#   burst-unthrottled   --scenario-defect burst-unthrottled (hp-showcase tier) burst-rate-limited
#   burst-drop-on-429   --scenario-defect burst-drop-on-429   burst-caught-up
#   replacement-new-device --scenario-defect replacement-new-device replacement-identity
#   replacement-old-credential-left-live --scenario-defect replacement-old-credential-left-live replacement-credential
#   replacement-requested-credential-created --scenario-defect replacement-requested-credential-created replacement-credential
#     (replacement refused: new-device declares one although it was refused; left-live retires the
#     original credential after the refusal; requested-credential-created writes the incoming
#     credential the refused request named; each turns its invariant red)
#   attribute-not-updated --scenario-defect attribute-not-updated attribute-threshold-moves
#   downlink-nack       --scenario-defect downlink-nack       downlink-acknowledged
#   backfill-wrong-window --scenario-defect backfill-wrong-window backfill-completes
#   east-lamp-mislabelled --scenario-defect east-lamp-mislabelled groups-resolve
#   unscoped-watch      --scenario-defect unscoped-watch    group-scoped-rule
#   night-dim-all-lights --scenario-defect night-dim-all-lights night-dim-campaign
#   lamp-unsited        --scenario-defect lamp-unsited      solar-wave
#   holiday-dropped     --scenario-defect holiday-dropped   holiday-skipped
#   flush-ungated       --scenario-defect flush-ungated     window-holds-flush
#   lofts-under-basin   --scenario-defect lofts-under-basin asset-hierarchy
#   feeder-miswired     --scenario-defect feeder-miswired   feeder-blast-radius
#   suppression-wrong-device --scenario-defect suppression-wrong-device maintenance-holds-page
#   mqtt-wrong-topic    --scenario-defect mqtt-wrong-topic charger-mqtt-stored
#   x509-revocation-skipped --scenario-defect x509-revocation-skipped charger-x509-admitted
#   mqtt-never-disconnect --scenario-defect mqtt-never-disconnect connectivity-alarm
#   config-report-stale --scenario-defect config-report-stale config-applied
#   pull-polling-stopped --scenario-defect pull-polling-stopped pull-commands-complete
#
# S7 also runs a clean witness sim in tenant B, reusing every device token/external id.
# A per-run public OAuth client is registered through user-management; B's member
# completes login + consent + authorization-code/PKCE over HTTP. MCP always carries
# that user's resource-bound token. No service account or service token is used.
#   isolation-cross-read --scenario-defect isolation-cross-read tenant-isolation
#   mcp-wrong-answer   --scenario-defect mcp-wrong-answer mcp-fleet-qa
# S6 and S7 controls require EXACTLY their own invariant red; legacy controls retain their documented
# collateral failures. The existing MQTT host mapping and the default DeviceChain broker are
# required; run also verifies the broker build, MQTT TLS and client-certificate request gauges.
#
# The clean day must exit 0. Each control must exit 1 WITH its own invariant red; a control that
# exits 0 means the invariant cannot fail, and the rig fails. Other invariants a control turns red
# are reported, not judged (no-far-end also leaves derate unanswered, by design).
#
#   hack/harborpulse-rig.sh up        create the kind cluster dc-hprig (its own kubeconfig and host
#                                     ports) and install and bootstrap an instance: images built
#                                     from THIS tree, or a published release with DC_HPRIG_VERSION
#   hack/harborpulse-rig.sh run       the offline controls, then the clean day and every control, in batches
#   hack/harborpulse-rig.sh all       up + run
#   hack/harborpulse-rig.sh controls  the offline controls only (no cluster)
#   hack/harborpulse-rig.sh selftest  the shell judges and the hold judge on planted evidence (Go, no cluster)
#   hack/harborpulse-rig.sh down      delete the cluster and dcctl's local state for it
#
# USING AN INSTANCE YOU ALREADY HAVE. Set DC_HPRIG_KUBECONFIG and DC_HPRIG_KUBE_CONTEXT (and
# DC_HPRIG_INSTANCE) and skip `up`: `run` then uses that instance. The rig still refuses the shared
# developer cluster (kind devicechain) under any context name: it resolves the context's cluster
# entry, server and CA, and the nodes its API server reports. It never changes a kubeconfig's
# current context.
# `run` deploys the sink there too (it needs ko and the cluster's localhost:5000 registry), but it
# cannot admit the sink's address to that instance's egress: the instance must run
# automation, outbound-connectors with lpwanDownlink.enabled, event-management with calculatedBackfill.enabled
# and a TSDB pool holding persistence.writers + 1 + 4 connections, and allow the sink's ClusterIP (`dcctl upgrade --dev-allow-egress <ip>` on a
# local cluster), or every delivery is refused and the sink invariants are red.
#
# THE OBSERVER'S CREDENTIAL. A scene that watches a day (demos/harborpulse-unity) reads the platform
# with the token each sim's runner serves at /config.json, and the scene's "the platform tells it to
# derate" needs the cause the platform recorded with the command. The platform serves a command's
# cause only to a reader that holds device:read and alarm:read (and location:read where the rule is a
# geofence one) and is not scoped to a customer; to any other reader the cause is null, and the scene
# falls back to "alarm raised". `dcctl sim create` gives the runner a tenant-admin member, which is
# all of that, and `run` checks it on every sim before the day starts: a runner whose token could
# not read a cause fails the run instead of showing a day that can only fall back.
#
# OFFLINE CONTROLS (`controls`, and run first by `run`): the verifier's own unit controls (a clean
# day passes; each planted defect turns exactly its invariant red), this script's judge fed
# fabricated reports, and the observer-credential check fed fabricated tokens.
#
# Knobs: DC_HPRIG_CONTROLS=none runs the clean day alone, or a comma list of control names runs
# those; DC_HPRIG_BATCH is how many runs share the instance at once (default 12; at least 4, or 0
# for every run at once, which a --compact instance cannot carry: see "Batches" below);
# DC_HPRIG_PART=K/N runs only every Nth batch from the Kth on, so N clusters can share one plan
# (the clean day is in part 1; all N parts together are one full run);
# DC_HPRIG_EVIDENCE_DIR keeps a failed run's verify log, report and SHADOW evidence there, each only
# after a check for credentials (see keep_evidence); unset keeps them in the state directory alone;
# DC_HPRIG_KEEP=1 keeps the sims' tenants afterwards; DC_HPRIG_SIM_PORT is the first sim's control
# port (the rest of a batch follow); DC_HPRIG_SINK_PORT is the loopback port-forward to the sink.
#
# Requires: kind, kubectl, docker, jq, curl, go and ko (ko builds the sink image).
# A batch can take about 50 minutes: the verifier waits for a complete watch, continues through
# 02:00 the following night and then watches the once-per-run rollout (up to six more minutes).
# All 48 runs fit in four default batches of 12, or 12 stamped batches of four.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cluster="${DC_HPRIG_CLUSTER:-dc-hprig}"
instance="${DC_HPRIG_INSTANCE:-hprig}"
namespace="dci-$instance"
state_dir="${DC_HPRIG_STATE:-$repo_root/.harborpulse-rig}"
http_port="${DC_HPRIG_HTTP_PORT:-28180}"     # loopback port-forward to the ingress
ingest_port="${DC_HPRIG_INGEST_PORT:-28181}" # loopback port-forward to event-sources
mqtt_port="${DC_HPRIG_MQTT_PORT:-21983}"     # kind host port -> the broker's MQTT NodePort
sim_port="${DC_HPRIG_SIM_PORT:-18190}"
sink_port="${DC_HPRIG_SINK_PORT:-28182}" # loopback port-forward to the in-cluster sink
sink_ns=harborpulse-sinks
version="${DC_HPRIG_VERSION:-}"
controls="${DC_HPRIG_CONTROLS:-all}"
batch_size="${DC_HPRIG_BATCH:-12}"
part="${DC_HPRIG_PART:-1/1}"
evidence_dir="${DC_HPRIG_EVIDENCE_DIR:-}"
min_free_gb="${DC_HPRIG_MIN_FREE_GB:-60}"
exe=""
case "${1:-}" in up|run|all|down) exe="$(go env GOEXE 2>/dev/null || true)" ;; esac
dcctl="${DC_RIG_STAMPED_CLI:-$repo_root/backend/cli/build/dcctl$exe}"
simulator="$state_dir/bin/dc-simulator$exe"
verifier="$state_dir/bin/scenario-verify$exe"

winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }
mkdir -p "$state_dir"

if [[ -n "${DC_HPRIG_KUBECONFIG:-}" ]]; then
  kubeconfig="$DC_HPRIG_KUBECONFIG"
  kube_context="${DC_HPRIG_KUBE_CONTEXT:?DC_HPRIG_KUBE_CONTEXT is required with DC_HPRIG_KUBECONFIG}"
  own_cluster=0
else
  kubeconfig="$(winpath "$state_dir/kubeconfig")"
  kube_context="kind-$cluster"
  own_cluster=1
fi
export KUBECONFIG="$kubeconfig"

say() { printf '\n==> %s\n' "$*"; }
note() { printf '    %s\n' "$*"; }
pass() { printf '    PASS %s\n' "$*"; }
red() { printf '    RED (as designed) %s\n' "$*"; }
fail() { printf '\nFAIL: %s\n' "$*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }

k() { kubectl --kubeconfig "$kubeconfig" --context "$kube_context" "$@"; }
# shellcheck source=lib/instance-storage-receipt.sh
. "$repo_root/hack/lib/instance-storage-receipt.sh"

# ---------------------------------------------------------------------------
# The shared developer cluster (kind "devicechain") is never this rig's, under ANY name. A context
# is only a label: an alias for it in another kubeconfig reaches the same API server. So the guard
# resolves what the selected context actually points at (its cluster entry, server and CA) and
# compares that with the shared cluster's own (from kind, and from the default kubeconfig); and
# before changing anything it asks the API server for its nodes, which kind names
# <cluster>-control-plane whatever a kubeconfig calls the cluster.
# ---------------------------------------------------------------------------
refuse_shared() { echo "refusing: $* -- that is the shared developer cluster (kind devicechain)" >&2; exit 2; }

# ctx_identity <kubeconfig> <context>: "<cluster entry>|<server>|<CA data>" of what the context
# points at, or nothing when the kubeconfig has no such context.
ctx_identity() {
  kubectl config view --kubeconfig "$1" --context "$2" --minify --raw \
    -o jsonpath='{.contexts[0].context.cluster}|{.clusters[0].cluster.server}|{.clusters[0].cluster.certificate-authority-data}' 2>/dev/null || true
}

# norm_server: one spelling per loopback server, so localhost:N and 127.0.0.1:N compare equal.
norm_server() {
  local s="${1%/}"
  s="${s/:\/\/localhost:/://127.0.0.1:}"
  s="${s/:\/\/\[::1\]:/://127.0.0.1:}"
  printf '%s' "$s"
}

bounded() { if command -v timeout >/dev/null 2>&1; then timeout 60 "$@"; else "$@"; fi; }

guard_not_shared() {
  [[ "$cluster" != devicechain && "$kube_context" != kind-devicechain ]] || refuse_shared "cluster '$cluster', context '$kube_context'"
  [[ -f "$kubeconfig" ]] || return 0 # this rig's own cluster, not created yet
  local mine entry server ca
  mine="$(ctx_identity "$kubeconfig" "$kube_context")"
  [[ -n "$mine" ]] || return 0
  IFS='|' read -r entry server ca <<<"$mine"
  [[ "$entry" != kind-devicechain ]] || refuse_shared "context '$kube_context' points at the cluster entry kind-devicechain"
  local shared_cfg="$state_dir/shared-cluster.kubeconfig" src theirs s_entry s_server s_ca
  for src in default kind; do
    theirs=""
    if [[ "$src" == kind ]]; then
      # Bounded: kind asks docker, which can be slow to answer for a cluster that is stopped.
      if command -v kind >/dev/null 2>&1 && bounded kind get kubeconfig --name devicechain >"$shared_cfg" 2>/dev/null; then
        theirs="$(ctx_identity "$(winpath "$shared_cfg")" kind-devicechain)"
      fi
      rm -f "$shared_cfg"
    elif [[ -f "$HOME/.kube/config" ]]; then
      theirs="$(ctx_identity "$(winpath "$HOME/.kube/config")" kind-devicechain)"
    fi
    [[ -n "$theirs" ]] || continue
    IFS='|' read -r s_entry s_server s_ca <<<"$theirs"
    [[ -z "$s_server" || "$(norm_server "$server")" != "$(norm_server "$s_server")" ]] ||
      refuse_shared "context '$kube_context' points at $server, the shared cluster's server (from $src, entry $s_entry)"
    [[ -z "$s_ca" || "$ca" != "$s_ca" ]] ||
      refuse_shared "context '$kube_context' trusts the shared cluster's CA (from $src, entry $s_entry)"
  done
}

# guard_live: the API server the context reaches is not the shared cluster. Run before anything
# that changes a cluster. An unreachable one passes: nothing can be changed through it.
guard_live() {
  local nodes
  nodes="$(k get nodes -o name --request-timeout=10s 2>/dev/null || true)"
  if grep -Eq '^node/devicechain-(control-plane|worker[0-9]*)$' <<<"$nodes"; then
    refuse_shared "context '$kube_context' reaches nodes $(tr '\n' ' ' <<<"$nodes")"
  fi
}

guard_not_shared

# The runs: name | simulator flags | invariant (empty for clean) | optional tier | tier config.
runs=(
  "clean||"
  "attribute-not-updated|--scenario-defect attribute-not-updated|attribute-threshold-moves"
  "downlink-nack|--scenario-defect downlink-nack|downlink-acknowledged"
  "backfill-wrong-window|--scenario-defect backfill-wrong-window|backfill-completes"
  "flood-split-key|--scenario-defect flood-split-key|flood-escalates"
  "flood-clear-between-tiers|--scenario-defect flood-clear-between-tiers|flood-escalates"
  "no-far-end|--no-command-far-end|pump-commanded"
  "refuse-derate|--scenario-defect refuse-derate|derate-obeyed"
  "air-lock-basin|--scenario-defect air-lock-basin|air-lock-only-east"
  "silence-north-lamp|--scenario-defect silence-north-lamp|outage-blast-radius"
  "drop-backfill|--scenario-defect drop-backfill|backfill-stored"
  "unsigned-webhook|--scenario-defect unsigned-webhook|webhook-signed"
  "mqtt-unreachable|--scenario-defect mqtt-unreachable|mqtt-bulletin"
  "truck-stays-home|--scenario-defect truck-stays-home|truck-fence"
  "wrong-well-depth|--scenario-defect wrong-well-depth|well-fill-calculated"
  "lora-wrong-scale|--scenario-defect lora-wrong-scale|lora-decoded"
  "legacy-decoder-fixed|--scenario-defect legacy-decoder-fixed|decoder-failure-visible"
  "east-lamp-mislabelled|--scenario-defect east-lamp-mislabelled|groups-resolve"
  "unscoped-watch|--scenario-defect unscoped-watch|group-scoped-rule"
  "night-dim-all-lights|--scenario-defect night-dim-all-lights|night-dim-campaign"
  "lamp-unsited|--scenario-defect lamp-unsited|solar-wave"
  "holiday-dropped|--scenario-defect holiday-dropped|holiday-skipped"
  "flush-ungated|--scenario-defect flush-ungated|window-holds-flush"
  "lofts-under-basin|--scenario-defect lofts-under-basin|asset-hierarchy"
  "feeder-miswired|--scenario-defect feeder-miswired|feeder-blast-radius"
  "suppression-wrong-device|--scenario-defect suppression-wrong-device|maintenance-holds-page"
  "ota-signature-omitted|--scenario-defect ota-signature-omitted|ota-artifact-trusted"
  "ota-group-missing-charger|--scenario-defect ota-group-missing-charger|ota-targets-exact"
  "ota-cap-three|--scenario-defect ota-cap-three|ota-concurrency"
  "ota-failure-disabled|--scenario-defect ota-failure-disabled|ota-outcomes"
  'burst-unthrottled|--scenario-defect burst-unthrottled|burst-rate-limited|hp-showcase|{"calculatedMetricsPerProfile":1}'
  "burst-drop-on-429|--scenario-defect burst-drop-on-429|burst-caught-up"
  "replacement-new-device|--scenario-defect replacement-new-device|replacement-identity"
  "replacement-old-credential-left-live|--scenario-defect replacement-old-credential-left-live|replacement-credential"
  "replacement-requested-credential-created|--scenario-defect replacement-requested-credential-created|replacement-credential"
  "mqtt-wrong-topic|--scenario-defect mqtt-wrong-topic|charger-mqtt-stored"
  "x509-revocation-skipped|--scenario-defect x509-revocation-skipped|charger-x509-admitted"
  "mqtt-never-disconnect|--scenario-defect mqtt-never-disconnect|connectivity-alarm"
  "config-report-stale|--scenario-defect config-report-stale|config-applied"
  "pull-polling-stopped|--scenario-defect pull-polling-stopped|pull-commands-complete"
  "witness||"
  "isolation-cross-read|--scenario-defect isolation-cross-read|tenant-isolation"
  "mcp-wrong-answer|--scenario-defect mcp-wrong-answer|mcp-fleet-qa"
  "intent-plan-posted|--scenario-defect intent-plan-posted|intent-no-effect"
  "claim-stage-missing|--scenario-defect claim-stage-missing|east-quay-hold"
  "intent-shadow-report-wrong|--scenario-defect intent-shadow-report-wrong|intent-shadow-observes"
  "intent-group-off-by-one-zone|--scenario-defect intent-group-off-by-one-zone|intent-shadow-observes"
  "intent-manual-edit-skipped|--scenario-defect intent-manual-edit-skipped|intent-shadow-observes"
)

# ---------------------------------------------------------------------------
# The judge. Pure: it reads a verifier's exit status and report, and prints why it is wrong.
#   judge <invariant-or-empty> <exit-status> <report.json>
# ---------------------------------------------------------------------------
judge() {
  local want="$1" rc="$2" report="$3" passed
  if [[ -z "$want" ]]; then
    case "$rc" in
      0)
        jq -e '[.invariants[] | select(.name=="east-quay-hold") | .passed] == [true]' "$report" >/dev/null ||
          { echo "the clean day lacks a single passing east-quay-hold"; return 1; }
        return 0 ;;
      1) echo "the clean day FAILED: $(jq -r '[.invariants[] | select(.passed | not) | "\(.name): \(.detail)"] | join("; ")' "$report" 2>/dev/null)" ;;
      2) echo "the clean day has NO VERDICT: $(jq -r '.noVerdict // "no report"' "$report" 2>/dev/null)" ;;
      3) echo "the clean day stayed INCONCLUSIVE after its reruns, which is a failure: $(jq -r '[.invariants[] | select(.inconclusive == true) | "\(.name): \(.detail)"] | join("; ")' "$report" 2>/dev/null)" ;;
      *) echo "the verifier exited $rc" ;;
    esac
    return 1
  fi
  case "$rc" in
    0) echo "the control PASSED: $want cannot fail"; return 1 ;;
    1) ;;
    2) echo "the control has NO VERDICT, so it shows nothing: $(jq -r '.noVerdict // "no report"' "$report" 2>/dev/null)"; return 1 ;;
    3) echo "the control stayed INCONCLUSIVE after its reruns, which is a failure: $(jq -r '[.invariants[] | select(.inconclusive == true) | "\(.name): \(.detail)"] | join("; ")' "$report" 2>/dev/null)"; return 1 ;;
    *) echo "the verifier exited $rc"; return 1 ;;
  esac
  passed="$(jq -r --arg n "$want" '[.invariants[] | select(.name == $n) | .passed] | if length == 1 then .[0] else "missing" end' "$report" 2>/dev/null || echo unreadable)"
  case "$passed" in
    false)
      case "$want" in
        charger-mqtt-stored|charger-x509-admitted|connectivity-alarm|config-applied|pull-commands-complete|tenant-isolation|mcp-fleet-qa|intent-shadow-observes|intent-no-effect|east-quay-hold)
          local other
          other="$(jq -r --arg n "$want" '[.invariants[] | select(.passed == false and .name != $n) | "\(.name) red: \(.detail // "no detail")"] | join(" | ")' "$report")"
          [[ -z "$other" ]] || { echo "control also turned $other"; return 1; }
          ;;
      esac
      return 0 ;;
    true) echo "the control failed, but not on $want, which stayed green: $want cannot fail" ;;
    *) echo "the report has no single $want invariant ($passed)" ;;
  esac
  return 1
}

# keep_evidence <dir> <handshake> <file...>: copy a failed run's verdict files to <dir>, which a release
# job uploads to a public run. A file goes only if it holds neither the sim's password nor anything shaped
# like a credential: a JWT, a bearer or basic header, a private key, or a password, secret or token field.
# A refused file is named, never copied and never quoted. An unreadable handshake keeps nothing.
keep_evidence() {
  local dir="$1" hs="$2" f password
  shift 2
  password="$(jq -er '.simPassword | select(length > 0)' "$hs" 2>/dev/null)" ||
    { echo "evidence: no password to check against in the handshake, so nothing was kept"; return 0; }
  mkdir -p "$dir"
  for f in "$@"; do
    [[ -s "$f" ]] || continue
    if grep -qF -f <(printf '%s\n' "$password") -- "$f" ||
      grep -qiE 'eyJ[a-z0-9_-]{8,}\.eyJ|(bearer|basic) +[a-z0-9+/_.=-]{12,}|PRIVATE KEY|"?(sim)?(password|secret|api_?key|access_?token|refresh_?token|id_?token)"? *[:=]' -- "$f"; then
      echo "evidence: ${f##*/} was NOT kept: it holds something shaped like a credential"
      continue
    fi
    cp -- "$f" "$dir/" && echo "evidence: kept ${f##*/}"
  done
}

# run_want <run name>: the invariant that run's control must turn red (empty for the clean day).
run_want() {
  local r name flags want
  for r in "${runs[@]}"; do
    IFS='|' read -r name flags want _ <<<"$r"
    [[ "$name" != "$1" ]] || { printf '%s' "$want"; return 0; }
  done
  return 1
}

# ---------------------------------------------------------------------------
# An evidence gap is not a verdict. When the verifier could only name a SHADOW decision the platform
# failed to read (a report invariant with "inconclusive": true; exit 3 when nothing else failed), the
# run's day is run again, at most DC_HPRIG_GAP_RETRIES more times (default 2). A gap is never a pass:
# the judge refuses an exit 3, and the last attempt is judged as it stands.
#   gap_retry <report.json> <reruns so far> <most reruns>
# ---------------------------------------------------------------------------
gap_retry() {
  (($2 < $3)) || return 1
  jq -e '[.invariants[]? | select(.inconclusive == true)] | length > 0' "$1" >/dev/null 2>&1
}

# ---------------------------------------------------------------------------
# The observer's credential. Pure: it reads a token's claims and prints why they are not enough.
#   observer_grant <access token>
# A command's cause is served to a reader holding device:read and alarm:read (location:read too when
# the rule's firing depends on position), and never to one scoped to a customer.
# ---------------------------------------------------------------------------
observer_grant() {
  local payload claims missing
  payload="$(cut -s -d. -f2 <<<"$1" | tr '_-' '/+')"
  [[ -n "$payload" ]] || { echo "not a JWT"; return 1; }
  while ((${#payload} % 4)); do payload+="="; done
  claims="$(base64 -d <<<"$payload" 2>/dev/null)" && jq -e 'type == "object"' <<<"$claims" >/dev/null 2>&1 ||
    { echo "its claims are not readable"; return 1; }
  # An unscoped member's token carries no scp claim at all (the platform omits an empty one), so any scp claim is refused, whatever
  # it holds: the check must not have to know which values the platform would read as "no scope".
  if jq -e 'has("scp")' <<<"$claims" >/dev/null; then
    echo "it carries a customer scope ($(jq -c '.scp' <<<"$claims")): a scoped reader is never served a cause"
    return 1
  fi
  # The authorities are a list of strings or the check does not pass: a jq that fails on another shape prints nothing, and
  # "nothing is missing" would read as a pass.
  jq -e '(.authorities // []) | type == "array" and all(.[]; type == "string")' <<<"$claims" >/dev/null 2>&1 ||
    { echo "its authorities are not a list of strings"; return 1; }
  missing="$(jq -r '(.authorities // []) as $a | if ($a | index("*")) then [] else ["device:read", "alarm:read", "location:read"] - $a end | join(", ")' <<<"$claims")" ||
    { echo "its authorities could not be read"; return 1; }
  [[ -z "$missing" ]] || { echo "it lacks $missing"; return 1; }
}

offline_controls() {
  say "offline controls (no cluster)"
  (cd "$repo_root/backend/sims/dc-simulator" &&
    go test -count=1 -timeout 15m -run 'TestCleanDayPassesEveryInvariant|TestEachControlTurnsExactlyItsInvariantRed|TestEachS3ControlTurnsExactlyItsInvariantRed|TestEachS3bControlTurnsExactlyItsInvariantRed|TestEachS4ControlTurnsExactlyItsInvariantRed|TestEachS5OTAControlModelsLiveEvidence|TestEachS5BurstControlModelsLiveEvidence|TestEachS5ReplacementControlModelsLiveEvidence|TestS5ReplacementWithheldStateIsJudged|TestHarborpulseReplacementWithheld|TestHarborpulseReplacementWithheldDefectCreatesTheRequestedCredential|TestHarborpulseReplacementUnexpectedRefusalIsRetried|TestWithoutASinkTheSinkInvariantsAreNotJudged|TestCorrelationJudgesANonFiringRed|TestCoverageRefusesAGapATierCouldHideIn|TestFoldedDecodeFailures|TestFoldedGrowthOfOne|TestNotificationAttemptsAreJudgedOnTheWatchedDayOnly|TestDutyMailIsAttributed|TestMaintenance|TestHarborLamp|TestPreview' ./scenarioverify/ ./sim/ >/dev/null &&
    go test -count=1 -timeout 15m ./scenariosink/ >/dev/null) ||
    fail "the verifier's or the sink's own controls failed (go test ./scenarioverify/ ./scenariosink/ in backend/sims/dc-simulator)"
  (cd "$repo_root/backend/sims/dc-simulator" && go test -count=1 -timeout 15m -run 'TestEachS6ControlTurnsExactlyItsInvariantRed|TestS6|TestHarborpulseS6' ./scenarioverify/ ./sim/ >/dev/null) || fail "S6 controls failed"
  (cd "$repo_root/backend/sims/dc-simulator" && go test -count=1 -timeout 15m -run 'TestEachS7Control|TestS7|TestHarborpulseS7' ./scenarioverify/ ./sim/ >/dev/null) || fail "S7 controls failed"
  (cd "$repo_root/backend/sims/dc-simulator" && go test -count=1 -timeout 15m -run 'Test.*Harborpulse(Shadow|Hold)' ./scenarioverify/ ./sim/ >/dev/null) || fail "SHADOW controls failed"
  pass "the verifier: a clean day passes, each planted defect turns exactly its invariant red"
  pass "the sink: what real MQTT, SMTP and HTTP clients deliver is recorded exactly"
  shell_selftest
}

# The hold judge itself on planted evidence: an unread decision is a gap; a wrong decision, a missing
# one and a pre-queued command that did not end SUCCESSFUL are red.
hold_selftest() {
  local out
  out="$(cd "$repo_root/backend/sims/dc-simulator" && go test -count=1 -timeout 15m -v -run 'TestHarborpulseHold' ./scenarioverify/ ./sim/ 2>&1)" ||
    { printf '%s\n' "$out" | tail -40 >&2; fail "the hold judge's planted evidence failed"; }
  local case
  for case in the_held_bulk_line_unread:_TIMEOUT the_held_bulk_line_with_another_UNKNOWN_reason_is_a_failure:_GENERATION_RACED \
    the_pre-queued_command_ending_FAILED_is_a_failure ADMITTED_under_a_hold_is_a_failure; do
    grep -q -- "--- PASS: TestHarborpulseHoldEvidenceGap/$case" <<<"$out" || fail "hold: the case $case did not run"
    pass "hold: ${case//_/ }"
  done
}

# A planted follower that dies after one record, as the real one did after four hours. Without the
# reconnect the copy holds one record however long it runs; with it, the copy keeps growing, every
# restart reaches back over the gap, and stopping the group stops the loop and its follower.
follower_selftest() {
  local d="$1" log="$1/follower.log" seen="$1/follower.since" n why
  # shellcheck disable=SC2329 # run as the follower command
  dying_follower() { printf 'record\n'; printf '%s\n' "${1#--since=}" >>"$seen"; }
  : >"$seen"
  : >"$log"
  dying_follower --since=60s >>"$log" # the rig before the fix: one stream, then nothing
  n="$(wc -l <"$log")"
  ((n == 1)) || fail "follower: the planted follower did not die after one record"
  red "no reconnect: the copy holds $n record and never grows"
  : >"$seen"
  : >"$log"
  FOLLOW_FIRST_SINCE=60 FOLLOW_OVERLAP=30 start_bg "$log" follow_reconnect 0.2 dying_follower
  local pid="$last_bg" i
  for ((i = 0; i < 50; i++)); do
    (($(wc -l <"$log") >= 4)) && break
    sleep 0.2
  done
  n="$(wc -l <"$log")"
  stop_group "$pid"
  ((n >= 4)) || fail "follower: the reconnecting follower grew the copy to only $n records"
  [[ "$(sed -n 1p "$seen")" == 60s ]] || fail "follower: the first stream did not start from FOLLOW_FIRST_SINCE"
  while read -r i; do
    [[ "$i" == 60s ]] || { ((${i%s} >= 30)) || fail "follower: a restart reached back only $i, under the overlap, so a gap is possible"; }
  done <"$seen"
  kill -0 "$pid" 2>/dev/null && fail "follower: the follower outlived stop_group"
  local before
  before="$(wc -l <"$log")"
  sleep 0.6
  [[ "$(wc -l <"$log")" == "$before" ]] || fail "follower: the copy kept growing after the rig stopped it"
  pass "follower: a follower that dies is run again from before its last record, and stops with the rig ($n records)"
  : >"$log"
  [[ -z "$(callout_log_stale "$log" "$(($(date +%s) + 10))" 300)" ]] || fail "follower: a fresh copy was called stale"
  why="$(callout_log_stale "$log" "$(($(date +%s) + 3600))" 300)"
  [[ "$why" == *"OWN COPY OF THE SERVICE LOG IS STALE"* ]] || fail "follower: a copy an hour old was not called stale"
  red "a stale copy -> $why"
  [[ "$(callout_log_stale "$d/absent" "$(date +%s)" 300)" == *"no copy"* ]] || fail "follower: a missing copy was not named"
}

shell_selftest() {
  local d="$state_dir/judge" out
  mkdir -p "$d"
  follower_selftest "$d"
  printf '%s\n' '{"invariants":[{"name":"east-quay-hold","passed":true},{"name":"flood-escalates","passed":true},{"name":"backfill-stored","passed":true}]}' >"$d/green.json"
  printf '%s\n' '{"invariants":[{"name":"flood-escalates","passed":false,"detail":"x"},{"name":"backfill-stored","passed":true}]}' >"$d/flood-red.json"
  printf '%s\n' '{"noVerdict":"the day never started"}' >"$d/none.json"
  if judge "" 0 "$d/flood-red.json" >/dev/null; then fail "judge: a missing hold invariant passed"; fi
  judge "" 0 "$d/green.json" >/dev/null || fail "judge: a clean day that passed was judged wrong"
  judge flood-escalates 1 "$d/flood-red.json" >/dev/null || fail "judge: a control red on its own invariant was judged wrong"
  pass "judge: a passing clean day and a control red on its own invariant are accepted"
  local c
  for c in "|1|flood-red.json:a clean day that failed" "|2|none.json:a clean day with no verdict" \
    "flood-escalates|0|green.json:a control that passed" "backfill-stored|1|flood-red.json:a control red on another invariant" \
    "flood-escalates|2|none.json:a control with no verdict" "missing-inv|1|flood-red.json:a control whose invariant is absent"; do
    IFS='|' read -r want rc file <<<"${c%%:*}"
    if out="$(judge "$want" "$rc" "$d/$file")"; then fail "judge: ${c##*:} was accepted"; fi
    red "${c##*:} -> $out"
  done
  local invariant
  for invariant in charger-mqtt-stored charger-x509-admitted connectivity-alarm config-applied pull-commands-complete tenant-isolation mcp-fleet-qa intent-shadow-observes intent-no-effect east-quay-hold; do
    jq -n --arg n "$invariant" '{invariants:[{name:$n,passed:false},{name:"flood-escalates",passed:true}]}' >"$d/s6-red.json"
    judge "$invariant" 1 "$d/s6-red.json" >/dev/null || fail "S6 judge refused $invariant alone red"
    jq '.invariants[1].passed=false' "$d/s6-red.json" >"$d/s6-collateral.json"
    if judge "$invariant" 1 "$d/s6-collateral.json" >/dev/null; then fail "S6 judge accepted collateral red for $invariant"; fi
    if judge "$invariant" 0 "$d/s6-red.json" >/dev/null; then fail "S6 judge accepted a passing control"; fi
    if judge "$invariant" 1 "$d/flood-red.json" >/dev/null; then fail "S6 judge accepted a missing invariant"; fi
  done

  printf '%s\n' '{"invariants":[{"name":"east-quay-hold","passed":false,"inconclusive":true,"detail":"evidence gap: x"},{"name":"flood-escalates","passed":true}]}' >"$d/gap.json"
  printf '%s\n' '{"invariants":[{"name":"east-quay-hold","passed":false,"detail":"x"},{"name":"flood-escalates","passed":true}]}' >"$d/hold-red.json"
  gap_retry "$d/gap.json" 0 2 || fail "gap: a gap with reruns left was not rerun"
  gap_retry "$d/gap.json" 1 2 || fail "gap: the last rerun was refused"
  if gap_retry "$d/gap.json" 2 2; then fail "gap: reruns are not bounded"; fi
  if gap_retry "$d/hold-red.json" 0 2; then fail "gap: a plain failure was rerun"; fi
  if gap_retry "$d/green.json" 0 2; then fail "gap: a pass was rerun"; fi
  if judge "" 3 "$d/gap.json" >/dev/null; then fail "gap: a clean day that stayed a gap was accepted"; fi
  if judge east-quay-hold 3 "$d/gap.json" >/dev/null; then fail "gap: a control that stayed a gap was accepted"; fi
  judge east-quay-hold 1 "$d/hold-red.json" >/dev/null || fail "gap: a plain red hold was not accepted for claim-stage-missing"
  # Evidence for a public run: clean files are kept, and one planted credential of each shape is refused.
  local ev="$d/evidence" secret
  printf '{"simPassword":"planted-sim-pw"}\n' >"$d/hs.json"
  printf 'east-quay-hold red: claim=own token dcb4-000000\n' >"$d/ok.verify.log"
  out="$(keep_evidence "$ev" "$d/hs.json" "$d/ok.verify.log" "$d/absent.log")"
  [[ "$out" == "evidence: kept ok.verify.log" && -s "$ev/ok.verify.log" ]] || fail "evidence: a clean log was not kept: $out"
  for secret in 'login planted-sim-pw' 'x eyJhbGciOiJub25l.eyJzdWIiOiJ4' 'Authorization: Bearer abcdefghijklmnop' \
    '-----BEGIN PRIVATE KEY-----' '"password": "x"' 'access_token=abc'; do
    printf 'line\n%s\n' "$secret" >"$d/bad.report.json"
    out="$(keep_evidence "$ev" "$d/hs.json" "$d/bad.report.json")"
    [[ "$out" == *"was NOT kept"* && ! -e "$ev/bad.report.json" ]] || fail "evidence: a planted credential was kept"
  done
  out="$(keep_evidence "$d/none" "$d/absent.json" "$d/ok.verify.log")"
  [[ "$out" == *"nothing was kept"* && ! -e "$d/none" ]] || fail "evidence: files were kept with no password to check against: $out"
  red "evidence: a file with a planted credential, or no handshake to check against, is not kept"
  # The shape of the v2.0.0-rc.4 red: a control red on its own invariant, and the hold check beside it.
  printf '%s\n' '{"invariants":[{"name":"intent-no-effect","passed":false,"detail":"y"},{"name":"east-quay-hold","passed":false,"inconclusive":true,"detail":"evidence gap: held bulk line UNKNOWN/TIMEOUT"}]}' >"$d/no-effect-gap.json"
  gap_retry "$d/no-effect-gap.json" 1 2 || fail "gap: a gap beside a control's own red was not rerun"
  if gap_retry "$d/no-effect-gap.json" 2 2; then fail "gap: a gap beside a control's own red is rerun without end"; fi
  if out="$(judge intent-no-effect 1 "$d/no-effect-gap.json")"; then fail "gap: a gap that outlived its reruns was accepted beside a control's own red"; fi
  [[ "$out" == *"east-quay-hold red: evidence gap: held bulk line UNKNOWN/TIMEOUT"* ]] || fail "judge: an unexpected red was named without its detail: $out"
  red "gap: a gap that outlived its reruns -> $out"
  jq '.invariants[1] |= (del(.inconclusive) | .detail="pre-queued command FAILED")' "$d/no-effect-gap.json" >"$d/no-effect-red.json"
  if gap_retry "$d/no-effect-red.json" 0 2; then fail "gap: a plain red beside a control's own red was rerun"; fi
  if out="$(judge intent-no-effect 1 "$d/no-effect-red.json")"; then fail "judge: a plain red beside a control's own red was accepted"; fi
  red "judge: an unexpected red names its detail -> $out"
  pass "gap: an unread decision is rerun a bounded number of times and never passes"

  jwt() { printf 'h.%s.s' "$(printf '%s' "$1" | base64 | tr -d '=\n' | tr '/+' '_-')"; }
  observer_grant "$(jwt '{"tenant":"t","authorities":["*"]}')" >/dev/null || fail "observer: a tenant-admin token was refused"
  observer_grant "$(jwt '{"tenant":"t","authorities":["device:read","alarm:read","location:read","command:read"]}')" >/dev/null ||
    fail "observer: a token holding the three authorities was refused"
  pass "observer: a tenant-admin token and one holding device:read, alarm:read and location:read are accepted"
  for c in '{"tenant":"t","authorities":["*"],"scp":["customer-1"]}|a token scoped to a customer' \
    '{"tenant":"t","authorities":["device:read","location:read","command:read"]}|a token without alarm:read' \
    '{"tenant":"t","authorities":["alarm:read","location:read"]}|a token without device:read' \
    '{"tenant":"t","authorities":["device:read","alarm:read"]}|a token without location:read' \
    '{"tenant":"t","authorities":["*"],"scp":[]}|a token with an empty customer scope' \
    '{"tenant":"t","authorities":["*"],"scp":null}|a token with a null customer scope' \
    '{"tenant":"t","authorities":{}}|a token whose authorities are an object' \
    '{"tenant":"t","authorities":"*"}|a token whose authorities are one string' \
    '{"tenant":"t","authorities":["*",7]}|a token with an authority that is no string' \
    '{"tenant":"t"}|a token with no authorities'; do
    if out="$(observer_grant "$(jwt "${c%|*}")")"; then fail "observer: ${c##*|} was accepted"; fi
    red "${c##*|} -> $out"
  done
  local hs
  for hs in "held|" "SUCCESSFUL|was pulled" "SENT|was pulled" "FAILED|was pulled"; do
    out="$(hold_floor_state "${hs%%|*}")" || fail "hold floor: state '${hs%%|*}' did not end the wait"
    [[ "$out" == *"${hs#*|}"* ]] || fail "hold floor: state '${hs%%|*}' ended the wait without saying why: '$out'"
  done
  pass "hold floor: a CONTROL_HOLD verdict ends the wait, and so does a command the lamp already pulled"
  for hs in "" QUEUED HELD PARKED "QUEUED,SENT"; do
    if out="$(hold_floor_state "$hs")"; then fail "hold floor: state '$hs' (still waiting) ended the wait"; fi
    red "hold floor: '$hs' keeps waiting"
  done
  if out="$(observer_grant "not-a-token")"; then fail "observer: a string that is no JWT was accepted"; fi
  red "a string that is no JWT -> $out"

  # The batch plan `run` follows, for the real run table at every size it is likely to be given.
  local all_runs=() rr nm size plan why
  for rr in "${runs[@]}"; do
    IFS='|' read -r nm _ <<<"$rr"
    all_runs+=("$nm")
  done
  for size in 0 "$batch_min" 12 "$batch_size" "${#all_runs[@]}"; do
    plan="$(plan_batches "$size" "${all_runs[@]}")" || fail "batches: no plan for batch size $size"
    why="$(check_plan "$size" "$plan" "${all_runs[@]}")" || fail "batches: the plan for batch size $size is wrong: $why"
  done
  plan="$(plan_batches 12 "${all_runs[@]}")"
  [[ "$(wc -l <<<"$plan" | tr -d ' ')" == $(((${#all_runs[@]} + 11) / 12)) ]] ||
    fail "batches: ${#all_runs[@]} runs in batches of 12 should take $(((${#all_runs[@]} + 11) / 12)) batches, the plan has $(wc -l <<<"$plan" | tr -d ' ')"
  plan="$(plan_batches 12 clean flood-split-key witness)"
  why="$(check_plan 12 "$plan" clean flood-split-key witness)" || fail "batches: a short DC_HPRIG_CONTROLS selection is planned wrong: $why"
  pass "batches: every run is planned exactly once, no batch above its size, the witness's readers in the first"
  local f4=$'clean witness isolation-cross-read mcp-wrong-answer\na b c d\ne'
  why="$(check_plan 4 "$f4" clean a b c d e witness isolation-cross-read mcp-wrong-answer)" ||
    fail "batches: the hand-made plan the controls below break was refused: $why"
  for c in $'clean witness isolation-cross-read mcp-wrong-answer\na b c d|a run in no batch' \
    $'clean witness isolation-cross-read mcp-wrong-answer\na b c d\ne clean|a run in two batches' \
    $'clean witness isolation-cross-read mcp-wrong-answer\na b c d e|a batch above its size' \
    $'clean witness isolation-cross-read a\nb c d e\nmcp-wrong-answer|an S7 control away from the witness' \
    $'clean witness isolation-cross-read mcp-wrong-answer\na b c d\ne bogus|a run that was not selected' \
    $'clean witness isolation-cross-read mcp-wrong-answer\n\na b c d\ne|an empty batch' \
    '|no batch at all'; do
    if out="$(check_plan 4 "${c%|*}" clean a b c d e witness isolation-cross-read mcp-wrong-answer)"; then
      fail "batches: ${c##*|} was accepted"
    fi
    red "batches: ${c##*|} -> $out"
  done
  if out="$(check_plan 0 "$f4" clean a b c d e witness isolation-cross-read mcp-wrong-answer)"; then fail "batches: batch size 0 accepted three batches"; fi
  red "batches: batch size 0 split in three -> $out"
  if plan_batches 3 clean witness >/dev/null 2>&1; then fail "batches: a batch size below $batch_min was planned"; fi
  if out="$(check_plan 3 "clean witness" clean witness)"; then fail "batches: a batch size below $batch_min was accepted"; fi
  red "batches: batch size 3 -> $out"

  # The two parts of the release candidate's plan are that plan, whole and without a repeat.
  plan="$(plan_batches 4 "${all_runs[@]}")"
  [[ "$(plan_part 1/1 "$plan")" == "$plan" ]] || fail "batches: part 1/1 is not the whole plan"
  why="$(check_plan 4 "$(plan_part 1/2 "$plan"; plan_part 2/2 "$plan")" "${all_runs[@]}")" || fail "batches: parts 1/2 and 2/2 are not the plan: $why"
  pass "batches: parts 1/2 and 2/2 together run every batch once"
  if out="$(check_plan 4 "$(plan_part 1/2 "$plan")" "${all_runs[@]}")"; then fail "batches: half the plan passed for all of it"; fi
  red "batches: part 1/2 alone -> $out"
  for c in 0/2 3/2 2 a/b ""; do
    if plan_part "$c" "$plan" >/dev/null 2>&1; then fail "batches: part '$c' was accepted"; fi
  done
  if plan_part 2/2 "clean witness" >/dev/null 2>&1; then fail "batches: a part with no batch was accepted"; fi
  red "batches: a part that names no batch is refused"
}

require_s6_broker() {
  local pods p body metric
  pods="$(k get pods -n "$namespace" -l 'app.kubernetes.io/name=nats,app.kubernetes.io/component=nats' -o json | jq -r '.items[] | select(.status.phase=="Running") | "\(.metadata.namespace)/\(.metadata.name)"')"
  [[ -n "$pods" ]] || fail "S6: no running default broker"
  while IFS= read -r p; do
    body="$(k get --raw "/api/v1/namespaces/${p%%/*}/pods/${p##*/}:7778/proxy/metrics")" || fail "S6: broker metrics unavailable"
    for metric in dc_broker_info dc_broker_mqtt_tls dc_broker_mqtt_client_auth_request; do
      awk -v m="$metric" '$1==m || index($1,m"{")==1 {if ($NF==1) found=1} END {exit !found}' <<<"$body" || fail "S6: $p lacks $metric=1 (requires the default DeviceChain broker image with MQTT TLS and client certificates)"
    done
  done <<<"$pods"
}

# ---------------------------------------------------------------------------
# up / down
# ---------------------------------------------------------------------------
disk_guard() {
  local free
  free="$(df -Pk "$HOME" | awk 'NR==2 {printf "%d", $4/1024/1024}')"
  [[ "$free" -ge "$min_free_gb" ]] || fail "only ${free} GB free; the rig needs $min_free_gb (DC_HPRIG_MIN_FREE_GB)"
  note "disk: ${free} GB free (floor $min_free_gb)"
}

cluster_exists() { grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; }

# Release installs skip --build, but the sink still needs the cluster's localhost:5000 mirror.
ensure_registry() {
  local registry_container=kind-registry state img error config ref id published digests connected
  local registry_image="registry:3.1.2@sha256:01cd312e67026f06f5d89c3e133a4a9adc7cb9eeb9b1194e0b2954dfd770efd2"
  local -a lookup=(docker ps -a --filter "name=^/$registry_container$" --format '{{.State}}')
  local -a networks=(docker inspect -f '{{if index .NetworkSettings.Networks "kind"}}true{{end}}' "$registry_container")

  state="$("${lookup[@]}")" || fail "could not check $registry_container"
  if [[ -z $state ]]; then
    img="$("$repo_root/hack/docker-pull.sh" "$registry_image")" || fail "could not pull $registry_image"
    if ! error="$(docker run -d --restart=always -p 127.0.0.1:5000:5000 --name "$registry_container" "$img" 2>&1)"; then
      [[ $error == *'container name'*'already in use'* ]] || fail "$error"
      state="$("${lookup[@]}")" || fail "$error"
      [[ -n $state ]] || fail "$error"
    fi
  fi
  case "$state" in
    '') ;; # Newly started above.
    running|exited|created)
      # HostConfig includes the configured port even before docker start.
      config="$(docker inspect -f '{{.Config.Image}} {{.Image}}{{range index .HostConfig.PortBindings "5000/tcp"}} {{.HostIp}}:{{.HostPort}}{{end}}' "$registry_container")" ||
        fail "could not inspect $registry_container"
      read -r ref id published <<<"$config"
      [[ $published == 127.0.0.1:5000 ]] || fail "$registry_container must publish 5000/tcp on 127.0.0.1:5000, got '$published'"
      if [[ $ref == "${registry_image%@*}" ]]; then
        # docker-pull.sh tags mirror pulls locally. Verify the actual image ID.
        digests="$(docker image inspect -f '{{range .RepoDigests}}{{println .}}{{end}}' "$id")" ||
          fail "could not inspect $registry_container image"
        grep -q -- "@${registry_image#*@}$" <<<"$digests" || fail "$registry_container image does not match $registry_image"
      elif [[ $ref != "$registry_image" && $ref != "registry@${registry_image#*@}" ]]; then
        fail "$registry_container uses image $ref, expected $registry_image"
      fi
      if [[ $state != running ]]; then
        docker start "$registry_container" >/dev/null || fail "could not start $registry_container"
      fi ;;
    *) fail "unexpected $registry_container state '$state'" ;;
  esac

  connected="$("${networks[@]}")" || fail "could not check $registry_container network"
  if [[ $connected != true ]] && ! docker network connect kind "$registry_container"; then
    connected="$("${networks[@]}")" || fail "could not recheck $registry_container network"
    [[ $connected == true ]] || fail "could not connect $registry_container to kind"
  fi
}

# deploy_sinks builds the sink image into the cluster's local registry and runs it; prints nothing.
deploy_sinks() {
  need ko
  if ((own_cluster)); then
    need docker
    ensure_registry
  fi
  local tag image
  tag="hprig-sink-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)"
  image="localhost:5000/scenario-sink:$tag"
  (cd "$repo_root/backend/sims/dc-simulator" &&
    KO_DOCKER_REPO=localhost:5000/scenario-sink \
      "$repo_root/hack/ko-build.sh" --bare --tags "$tag" --platform linux/amd64 ./cmd/scenario-sink >/dev/null) ||
    fail "could not build or push the sink image (check ko and the local registry at localhost:5000)"
  k apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: $sink_ns
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: hp-sink
  namespace: $sink_ns
spec:
  replicas: 1
  selector:
    matchLabels: {app: hp-sink}
  template:
    metadata:
      labels: {app: hp-sink}
    spec:
      containers:
        - name: sink
          image: $image
          args: ["--http", ":8080", "--mqtt", ":1883", "--smtp", ":2525"]
          ports:
            - {name: http, containerPort: 8080}
            - {name: mqtt, containerPort: 1883}
            - {name: smtp, containerPort: 2525}
          readinessProbe:
            httpGet: {path: /healthz, port: 8080}
---
apiVersion: v1
kind: Service
metadata:
  name: hp-sink
  namespace: $sink_ns
spec:
  selector: {app: hp-sink}
  ports:
    - {name: http, port: 8080, targetPort: 8080}
    - {name: mqtt, port: 1883, targetPort: 1883}
    - {name: smtp, port: 2525, targetPort: 2525}
EOF
  k -n "$sink_ns" rollout status deploy/hp-sink --timeout 180s >/dev/null || fail "the sink did not become ready"
}

# sink_ip is the sink Service's ClusterIP: the address the platform dials, and so the one its egress
# guard must admit.
sink_ip() { k -n "$sink_ns" get svc hp-sink -o jsonpath='{.spec.clusterIP}'; }

cmd_up() {
  ((own_cluster)) || fail "DC_HPRIG_KUBECONFIG is set: this rig uses that instance and does not create one"
  need kind; need kubectl; need docker; need jq; need curl; need go
  need ko
  disk_guard
  if ! cluster_exists; then
    say "creating kind cluster $cluster"
    cat >"$state_dir/kind.yaml" <<EOF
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
      - containerPort: 31883
        hostPort: $mqtt_port
        listenAddress: "127.0.0.1"
        protocol: TCP
EOF
    kind create cluster --name "$cluster" --kubeconfig "$kubeconfig" --config "$(winpath "$state_dir/kind.yaml")" --wait 120s
  fi
  [[ -n "${DC_RIG_STAMPED_CLI:-}" ]] || make -C "$(winpath "$repo_root")/backend/cli" build >/dev/null
  local images=(--build --version "hprig-$(git -C "$repo_root" rev-parse --short=8 HEAD)-$(date -u +%Y%m%dT%H%M%SZ)")
  [[ -z "$version" ]] || images=(--version "$version")
  say "installing prerequisites (${images[*]})"
  # A reused cluster an earlier tree installed may still store Instances as v1beta1; this
  # install then flips storage and needs a verified snapshot receipt first.
  ensure_instance_storage_receipt "$repo_root" "$state_dir/instance-storage"
  "$dcctl" install local --yes --cluster "$cluster" --compact "${images[@]}"
  # The sink first: the instance's egress allowance names its address.
  say "deploying the scenario sink"
  deploy_sinks
  local ip
  ip="$(sink_ip)"
  [[ "$ip" =~ ^[0-9.]+$ ]] || fail "the sink has no ClusterIP ($ip)"
  note "sink at $ip; the instance admits it with --dev-allow-egress"
  # The chart derives command-delivery routing and event-sources' acknowledgement feed
  # from the outbound adapter switch. Never hand-set those derived flags.
  # The default profile includes update-management. On this managed kind cluster,
  # bootstrap supplies the shared filesystem object store (colocated pods) and
  # the ingress-derived download base automatically.
  # --compact changes resource sizing, not those area/storage/download defaults.
  # The default profile and --compact keep the service pool at 20 and writers at 10:
  # 10 writers + 1 backfill worker + 4 spare connections fit without a pool overlay.
  cat >"$state_dir/harborpulse-values.yaml" <<'VALUES'
functionalAreas:
  outbound-connectors:
    config:
      lpwanDownlink:
        enabled: true
  event-management:
    config:
      calculatedBackfill:
        enabled: true
# The replacement beat needs the writer census. dcctl supplies its image list only for a stamped
# release: DC_RIG_STAMPED_CLI with DC_HPRIG_VERSION.
claimReadinessCensus:
  enabled: true
VALUES
  say "bootstrapping $instance with LPWAN downlink, calculated backfill and Automation"
  "$dcctl" bootstrap local "$instance" --yes --no-escrow --cluster "$cluster" --host localhost --no-tls \
    --enable-area outbound-connectors --enable-area mcp --dev-allow-egress "$ip" --values "$(winpath "$state_dir/harborpulse-values.yaml")" "${images[@]}"
  # Automation is an area-bound area: the chart refuses it until the broker authenticates, which
  # bootstrap configures only after its pre-install render, so it is enabled on the bootstrapped
  # instance (the way hack/intent-rig.sh does), not named on the bootstrap itself.
  say "enabling Automation on $instance"
  "$dcctl" enable-area local "$instance" automation --kube-context "$kube_context"
  require_s6_broker
  forward forward-up-mcp.log traefik svc/traefik "$http_port:80"
  require_s7_mcp
  stop_forwards
  say "UP COMPLETE: run 'hack/harborpulse-rig.sh run'"
}

cmd_down() {
  ((own_cluster)) || fail "DC_HPRIG_KUBECONFIG is set: this rig did not create that cluster and will not delete it"
  need kind
  if cluster_exists; then
    guard_live
    k get ns kube-system >/dev/null 2>&1 ||
      fail "kind cluster $cluster exists but is not in $kubeconfig: not this rig's; refusing to delete it"
    local uid
    uid="$(k get ns kube-system -o jsonpath='{.metadata.uid}')"
    # --kube-context pins the destroy to this rig's cluster: without it dcctl falls back to the
    # cluster recorded at bootstrap, and a record from another run of the same instance name could
    # point elsewhere. dcctl refuses a context that differs from its record, which is the point.
    [[ -x "$dcctl" ]] && "$dcctl" destroy local "$instance" --yes --kube-context "$kube_context" || true
    kind delete cluster --name "$cluster" --kubeconfig "$kubeconfig"
    [[ -n "$uid" && "$uid" != */* ]] && rm -rf "${HOME:?}/.devicechain/clusters/$uid"
  fi
  rm -f "$state_dir/kubeconfig"
}

# ---------------------------------------------------------------------------
# a run
# ---------------------------------------------------------------------------
# Every background process starts in a process group of its own (job control is on while it
# starts; `setsid` is not in Git Bash) and is stopped as a group. Killing only a port-forward
# loop's bash leaves its foreground kubectl listening, which a later run's readiness probe then
# takes for its own forward. Sims and verifiers are stopped before the tenants are destroyed; the
# forwards, which the destroy goes through, after. The exit trap keeps that order, so a run that
# fails part-way still removes the tenants it created (unless DC_HPRIG_KEEP=1).
bg_pids=()      # sims and verifiers (of the current batch)
aux_pids=()     # followers that outlive every batch
fwd_pids=()     # port-forward loops
created_sims=() # every sim this run asked dcctl to create, whose tenant it must destroy
s7_oauth_client=""
s7_peer_handshake=""
s7_peer_port=""
last_bg=""
start_bg() { # start_bg <log> <command...>; leaves the pid (= its process group) in last_bg
  local log="$1"
  shift
  set -m
  "$@" </dev/null >"$log" 2>&1 &
  last_bg="$!"
  set +m
}
# follow_reconnect <pause-seconds> <command...>: run a log follower, and run it again whenever it ends.
# One `kubectl logs --follow` does not last a whole run: the stream ended exactly four hours after it began
# (a kubelet stream limit is the likely cause), and a judge that reads the copy then finds no record of what
# happened after. Each run of the command gets --since=<N>s appended, N reaching back past the moment the last
# stream ended by FOLLOW_OVERLAP seconds, so a record is read twice rather than missed (the readers of these
# logs count a repeated record harmlessly; a missing one they cannot supply). The first run uses
# FOLLOW_FIRST_SINCE. It ends with its process group, which stop_group terminates.
FOLLOW_OVERLAP="${DC_HPRIG_FOLLOW_OVERLAP:-30}"
FOLLOW_FIRST_SINCE="${DC_HPRIG_FOLLOW_FIRST_SINCE:-60}"
follow_reconnect() {
  local pause="$1" since="$FOLLOW_FIRST_SINCE" ended
  shift
  while :; do
    "$@" "--since=${since}s" || true
    ended="$(date +%s)"
    sleep "$pause"
    since=$(($(date +%s) - ended + FOLLOW_OVERLAP))
  done
}
# callout_log_stale <file> <now> <limit-seconds>: prints why when the rig's copy of the log stopped growing
# long before the check, and is silent otherwise. Judged by the copy's last write, which is its last record.
callout_log_stale() {
  local f="$1" now="$2" limit="$3" last
  last="$(stat -c %Y "$f" 2>/dev/null)" || { printf 'the rig has no copy of the service log at %s' "$f"; return 0; }
  if ((now - last > limit)); then
    printf "THE RIG'S OWN COPY OF THE SERVICE LOG IS STALE, not necessarily the product at fault: %s last grew %ds before this check (limit %ds), so its follower stopped. Judgements that read it (certificate rejections) are void; read the pod logs directly" \
      "$f" "$((now - last))" "$limit"
  fi
  return 0
}
stop_group() { # stop_group <pid...>: TERM each process group, then reap its leader
  local p
  for p in "$@"; do kill -TERM -- "-$p" 2>/dev/null || kill -TERM "$p" 2>/dev/null || true; done
  for p in "$@"; do wait "$p" 2>/dev/null || true; done
}
stop_procs() {
  ((${#bg_pids[@]} == 0)) || stop_group "${bg_pids[@]}"
  bg_pids=()
}
stop_forwards() {
  ((${#aux_pids[@]} == 0)) || stop_group "${aux_pids[@]}"
  aux_pids=()
  ((${#fwd_pids[@]} == 0)) || stop_group "${fwd_pids[@]}"
  fwd_pids=()
}
destroy_sims() { # destroy tenants; an unresolved OAuth client makes the rig fail
  local sname attempt recovery cleanup_rc=0 deleted=0
  if [[ -n "$s7_oauth_client" ]]; then
    recovery="$state_dir/$s7_oauth_client.oauth-client-id"
    # Keep the public client id before attempting deletion, including on EXIT.
    # Never overwrite another run's recovery record, or remove it before success.
    if ! printf '%s\n' "$s7_oauth_client" >"$recovery"; then
      printf '\nFAIL: could not save OAuth recovery id %s to %s\n' "$s7_oauth_client" "$recovery" >&2
      cleanup_rc=1
    fi
    for attempt in 1 2 3; do
      if [[ -n "$s7_peer_handshake" ]] && s7_registry delete; then
        deleted=1
        break
      fi
      ((attempt == 3)) || sleep 2
    done
    if ((deleted)); then
      rm -f "$recovery" || cleanup_rc=1
      s7_oauth_client=""
    else
      printf '\nFAIL: could not delete OAuth client %s; recovery id retained at %s\n' "$s7_oauth_client" "$recovery" >&2
      cleanup_rc=1
    fi
  fi
  if [[ "${DC_HPRIG_KEEP:-0}" != 1 ]]; then
    for sname in ${created_sims[@]+"${created_sims[@]}"}; do
      "$dcctl" sim destroy "$sname" -i "$instance" -s "localhost:$http_port" --kube-context "$kube_context" \
        >"$state_dir/$sname.destroy.log" 2>&1 || note "could not destroy $sname (see its destroy log)"
    done
  fi
  created_sims=()
  return "$cleanup_rc"
}
stop_all() {
  local original_rc=$? cleanup_rc=0
  stop_procs
  destroy_sims || cleanup_rc=1
  stop_forwards
  ((original_rc == 0)) || return "$original_rc"
  return "$cleanup_rc"
}
trap stop_all EXIT

forward() { # forward <log> <namespace> <target> <local:remote>; keeps the forward up across pod restarts
  local port="${4%%:*}"
  ! curl -s -o /dev/null --max-time 2 "http://localhost:$port/" ||
    fail "something already answers on localhost:$port before its port-forward started (a forward left by another run?)"
  start_bg "$state_dir/$1" bash -c "while :; do kubectl --kubeconfig '$kubeconfig' --context '$kube_context' -n '$2' port-forward '$3' '$4' || true; sleep 2; done"
  fwd_pids+=("$last_bg")
  for _ in $(seq 1 60); do
    curl -s -o /dev/null --max-time 2 "http://localhost:$port/" && return 0
    sleep 1
  done
  fail "nothing answered on localhost:$port (port-forward $3; see $state_dir/$1)"
}

build_tools() {
  mkdir -p "$state_dir/bin"
  (cd "$repo_root/backend/sims/dc-simulator" &&
    go build -o "$simulator" . && go build -o "$verifier" ./cmd/scenario-verify) || fail "could not build the simulator and the verifier"
  [[ -x "$dcctl" ]] || make -C "$(winpath "$repo_root")/backend/cli" build >/dev/null
}

require_s7_mcp() {
  k -n "$namespace" rollout status deployment/mcp --timeout=120s >/dev/null ||
    fail "S7: mcp deployment is not ready"
  local code
  code="$(curl -s --max-time 10 -o /dev/null -w '%{http_code}' "http://localhost:$http_port/api/mcp")" ||
    fail "S7: mcp is not serving"
  [[ "$code" == 401 ]] || fail "S7: MCP must serve an OAuth challenge (got HTTP $code)"
  curl -fsS --max-time 10 "http://localhost:$http_port/.well-known/oauth-protected-resource/api/mcp" |
    jq -e '.resource | type == "string" and endswith("/api/mcp")' >/dev/null ||
    fail "S7: mcp protected-resource metadata is not serving"
}

s7_registry() {
  local password="${DC_ADMIN_PASSWORD:-}"
  if [[ -z "$password" ]]; then
    password="$(k -n "$namespace" get secret "dci-$instance-superuser" -o jsonpath='{.data.password}' | base64 --decode)" || return 1
  fi
  [[ -n "$password" ]] || return 1
  DC_ADMIN_PASSWORD="$password" "$verifier" --handshake "$s7_peer_handshake" \
    --oauth-client "$s7_oauth_client" --oauth-client-action "$1" >/dev/null
}

selected() { # selected <run-name>: whether DC_HPRIG_CONTROLS includes it
  [[ "$1" == clean || "$1" == witness || "$controls" == all ]] && return 0
  [[ "$controls" == none ]] && return 1
  [[ ",$controls," == *",$1,"* ]]
}

# ---------------------------------------------------------------------------
# Batches. Every sim is a tenant writing into the instance's ONE resolved-events stream, and every
# verifier ends its day with two previewRule replays, each of which reads that stream - every
# tenant's events - across the storm. So what a set of concurrent runs asks of the instance grows
# with the square of its size, while the stream holds a fixed number of bytes: on a --compact
# instance (64 MiB a hot stream) the 41 runs S7 brings, started together, had evicted the storm
# before the previews read it ("history before the earliest retained event is unavailable") and
# made the replays outlast the verifier's 30-second wait for response headers, so most days had
# no verdict. That is the rig asking more of the instance than it is sized for; the preview
# reported it correctly.
#
# So `run` creates, runs, judges and destroys one batch before it creates the next. The clean
# day, the witness (S7's tenant B) and the S7 controls share the first batch, because their
# verifiers read the witness's live sim.
#   plan_batches <size> <run-name...>       one line per batch, its run names separated by spaces;
#                                           size 0 is one batch of every run
#   check_plan <size> <plan> <run-name...>  prints why plan is not a batching of exactly those runs
# ---------------------------------------------------------------------------
batch_min=4 # the first batch's own runs must fit it
first_batch_runs=(clean witness isolation-cross-read mcp-wrong-answer)

batch_size_ok() { [[ "$1" =~ ^[0-9]+$ ]] && { (($1 == 0)) || (($1 >= batch_min)); }; }

in_first_batch() {
  local f
  for f in "${first_batch_runs[@]}"; do [[ "$1" == "$f" ]] && return 0; done
  return 1
}

plan_batches() {
  local size="$1" r line="" n=0
  shift
  batch_size_ok "$size" || { echo "batch size '$size' is neither 0 (one batch) nor at least $batch_min" >&2; return 1; }
  for r in "$@"; do
    in_first_batch "$r" || continue
    line+="${line:+ }$r"
    n=$((n + 1))
  done
  for r in "$@"; do
    in_first_batch "$r" && continue
    if ((size > 0 && n >= size)); then
      printf '%s\n' "$line"
      line="" n=0
    fi
    line+="${line:+ }$r"
    n=$((n + 1))
  done
  [[ -z "$line" ]] || printf '%s\n' "$line"
}

# plan_part <K/N> <plan>: every Nth batch of the plan, from the Kth on.
plan_part() {
  local k n
  [[ "$1" =~ ^([1-9])/([1-9])$ ]] || { echo "part '$1' is not K/N" >&2; return 1; }
  k="${BASH_REMATCH[1]}" n="${BASH_REMATCH[2]}"
  ((k <= n && n <= $(wc -l <<<"$2"))) || { echo "part '$1' of a plan of $(wc -l <<<"$2") batches would run nothing" >&2; return 1; }
  awk -v k="$k" -v n="$n" '(NR - k) % n == 0 && NR >= k' <<<"$2"
}

check_plan() {
  local size="$1" plan="$2" line r b=0 count first="" seen=" "
  shift 2
  batch_size_ok "$size" || { echo "batch size '$size' is neither 0 (one batch) nor at least $batch_min"; return 1; }
  [[ -n "$plan" ]] || { echo "the plan has no batch"; return 1; }
  while IFS= read -r line; do
    b=$((b + 1))
    [[ -n "$line" ]] || { echo "batch $b is empty"; return 1; }
    ((b > 1)) || first=" $line "
    count=0
    for r in $line; do
      count=$((count + 1))
      [[ "$seen" != *" $r "* ]] || { echo "$r is in more than one batch"; return 1; }
      seen+="$r "
    done
    ((size == 0 || count <= size)) || { echo "batch $b holds $count runs, above the batch size $size"; return 1; }
  done <<<"$plan"
  ((size > 0 || b == 1)) || { echo "batch size 0 is one batch, but the plan has $b"; return 1; }
  for r in "$@"; do
    [[ "$seen" == *" $r "* ]] || { echo "$r is in no batch"; return 1; }
  done
  for r in $seen; do
    [[ " $* " == *" $r "* ]] || { echo "$r is in a batch but was not selected"; return 1; }
    ! in_first_batch "$r" || [[ "$first" == *" $r "* ]] ||
      { echo "$r is not in the first batch, which the readers of the witness share"; return 1; }
  done
}

shadow_psql() {
  k -n "$shadow_pg_ns" exec "$shadow_pg_pod" -c postgres -- psql -U postgres -d "$1" -v ON_ERROR_STOP=1 -Atqc "$2" | tr -d '\r'
}

shadow_find_db() {
  local db found=""
  for db in "${shadow_dbs[@]}"; do
    if [[ "$(shadow_psql "$db" "SELECT to_regclass('$1') IS NOT NULL")" == t ]]; then
      [[ -z "$found" ]] || return 1
      found="$db"
    fi
  done
  [[ -n "$found" ]] && printf '%s\n' "$found"
}

shadow_setup() {
  local pg db_rows
  pg="$(k get clusters.postgresql.cnpg.io -A -o json | jq -er '
    [.items[] | select(.metadata.name == "dc-rdb" and (.status.currentPrimary // "") != "")]
    | select(length == 1) | .[0] | "\(.metadata.namespace) \(.status.currentPrimary)"')" ||
    fail "SHADOW: could not locate the isolated cluster's Postgres primary"
  read -r shadow_pg_ns shadow_pg_pod <<<"$pg"
  db_rows="$(shadow_psql postgres "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'")"
  mapfile -t shadow_dbs <<<"$db_rows"
  shadow_auto_db="$(shadow_find_db 'automation.intent_plans')" || fail "SHADOW: no unique Automation database"
  shadow_dm_db="$(shadow_find_db '"device-management".device_configuration_revisions')" || fail "SHADOW: no unique device-management database"
  shadow_cd_db="$(shadow_find_db '"command-delivery".control_admission_journal')" || fail "SHADOW: no unique command-delivery journal database"
}

collect_hold_evidence() {
  local tenant="$1" cd dm
  cd="$(shadow_psql "$shadow_cd_db" "
    SELECT jsonb_build_object(
      'commands', (SELECT coalesce(jsonb_agg(jsonb_build_object(
        'token', c.token, 'batch', coalesce(b.token, ''), 'device', c.device_token,
        'name', c.name, 'status', c.status, 'class', c.origin_class, 'cause', c.cause_kind)), '[]')
        FROM \"command-delivery\".commands c LEFT JOIN \"command-delivery\".command_batches b
          ON b.id = c.batch_id AND b.tenant_id = c.tenant_id
        WHERE c.tenant_id = '$tenant' AND c.device_token IN ('hp-light-east-1', 'hp-pump-east', 'hp-light-pull-1')),
      'rows', (SELECT coalesce(jsonb_agg(to_jsonb(j)), '[]')
        FROM \"command-delivery\".control_admission_journal j
        WHERE j.tenant_id = '$tenant' AND j.device IN ('hp-light-east-1', 'hp-pump-east', 'hp-light-pull-1')))")" || return 1
  dm="$(shadow_psql "$shadow_dm_db" "
    WITH lines AS (
      SELECT l.*, 'fleet/' || l.id AS effect_id
      FROM \"device-management\".fleet_operation_lines l JOIN \"device-management\".fleet_operations o
        ON o.id = l.operation_id AND o.tenant_id = l.tenant_id
      WHERE l.tenant_id = '$tenant' AND o.token = 'hp-claim-bulk')
    SELECT jsonb_build_object(
      'lines', (SELECT coalesce(jsonb_agg(jsonb_build_object(
        'effectID', effect_id, 'target', target_key, 'posting', posting,
        'value', posted_value::jsonb->>'value', 'revision', posted_revision)), '[]') FROM lines),
      'rows', (SELECT coalesce(jsonb_agg(to_jsonb(j) || jsonb_build_object('device', d.token)), '[]')
        FROM lines l JOIN \"device-management\".control_admission_journal j
          ON j.tenant_id = l.tenant_id AND j.effect_id = l.effect_id
        JOIN \"device-management\".devices d ON d.tenant_id = j.tenant_id AND d.id::text = j.device))")" || return 1
  jq -nce --argjson cd "$cd" --argjson dm "$dm" '$cd + $dm + {rows:($cd.rows + $dm.rows)}'
}

# Capture stored plan samples, desired heads and the corresponding revision numbers.
collect_shadow_evidence() {
  local port="$1" hs="$2" file="$3" holds="$4" tenant plans heads hold=null
  tenant="$(jq -er '.tenant | select(test("^[a-zA-Z0-9_-]+$"))' "$hs")" || return 1
  # 23.5 is scenario-verify's WatchTo. The verifier reads after the usual settle interval.
  until curl -fsS --max-time 3 "http://127.0.0.1:$port/status" 2>/dev/null | jq -e '
    .scenario.started and (.scenario.day > 0 or .scenario.simHour >= 23.5)' >/dev/null; do
    sleep 2
  done
  plans="$(shadow_psql "$shadow_auto_db" "
    SET TIME ZONE 'UTC';
    SELECT coalesce(jsonb_agg(jsonb_build_object('evaluatedAt', p.evaluated_at, 'version', p.version,
      'epoch', p.epoch, 'devices', p.sample::jsonb)), '[]'::jsonb)
    FROM automation.intent_plans p JOIN automation.intents i ON i.id = p.intent_id AND i.tenant_id = p.tenant_id
    WHERE p.tenant_id = '$tenant' AND i.token = 'hp-east-quay-dim-pin'")" || return 1
  heads="$(shadow_psql "$shadow_dm_db" "
    SET TIME ZONE 'UTC';
    SELECT jsonb_build_object('tenant', '$tenant', 'at', now(),
      'posts', (SELECT count(*) FROM \"device-management\".fleet_operations
        WHERE tenant_id = '$tenant' AND NOT ($holds = 1 AND token = 'hp-claim-bulk')),
      'lines', (SELECT count(*) FROM \"device-management\".fleet_operation_lines l
        LEFT JOIN \"device-management\".fleet_operations o ON o.id = l.operation_id AND o.tenant_id = l.tenant_id
        WHERE l.tenant_id = '$tenant' AND NOT ($holds = 1 AND coalesce(o.token, '') = 'hp-claim-bulk')),
      'heads', coalesce(jsonb_object_agg(d.token, jsonb_build_object('value', a.value,
        'lastUpdated', a.last_updated, 'revision', coalesce(r.revision, 0))), '{}'::jsonb))
    FROM \"device-management\".devices d
    JOIN \"device-management\".entity_attributes a ON a.tenant_id = d.tenant_id AND a.entity_id = d.id
      AND a.entity_type = 'device' AND a.scope = 'SHARED' AND a.attr_key = 'dim' AND a.deleted_at IS NULL
    LEFT JOIN LATERAL (
      SELECT max(revision) AS revision FROM \"device-management\".device_configuration_revisions
      WHERE tenant_id = d.tenant_id AND device_id = d.id
    ) r ON true
    WHERE d.tenant_id = '$tenant' AND d.deleted_at IS NULL")" || return 1
  if ((holds)); then hold="$(collect_hold_evidence "$tenant")" || return 1; fi
  jq -e --argjson plans "$plans" --argjson hold "$hold" '. + {plans:$plans,hold:$hold}' <<<"$heads" >"$file.tmp" && mv -f -- "$file.tmp" "$file"
}

hold_run() {
  case "$1" in ""|east-quay-hold|intent-no-effect) printf '1' ;; *) printf '0' ;; esac
}

# hold_floor_state <state>: the pure judge of one wait_hold_floor sample. <state> is `held` when the
# pre-queued command is in a claimable status (QUEUED, HELD or PARKED) with a WOULD_REFUSE /
# CONTROL_HOLD verdict for that status, else the status(es) of the hp-claim-prequeued commands (""
# while none exists yet). Exit 0: the wait is over (a note on stdout says why, if it is not `held`);
# 1: keep waiting.
#
# 🔴 THE COMMAND IS NOT ALWAYS QUEUED, AND A PULLED ONE CANNOT ACQUIRE THE VERDICT AT ALL. The old
# wait demanded `status = 'QUEUED'`, and both halves of that were wrong on v1.14.0-rc.2. The command
# may sit HELD (claimable, with its own HELD / CONTROL_HOLD verdict: intent-plan-posted, 18:02:22),
# and the sim starts its tick loop as soon as it bootstraps, so hp-light-pull-1 claims the command
# within about ten seconds (queued 18:02:21, verdict 18:02:22, SUCCESSFUL by 18:02:32) while sims are
# waited on one at a time. Either way the wait asked for something that would never come, and its
# failure aborted the whole batch unjudged (claim-stage-missing: eleven controls never ran). What the pull recorded is the
# verifier's to judge: east-quay-hold requires the pre-hold batch's PULL_CLAIM row to be
# WOULD_REFUSE / CONTROL_HOLD, so a pull that beat the verdict still turns the day red there.
hold_floor_state() {
  case "$1" in
    held) return 0 ;;
    "" | *QUEUED* | *HELD* | *PARKED*) return 1 ;;
    *) printf 'the pre-queued command was pulled (%s) before this wait saw its CONTROL_HOLD verdict; east-quay-hold judges its PULL_CLAIM decision\n' "$1" ;;
  esac
}

wait_hold_floor() {
  local tenant attempt state why
  tenant="$(jq -er '.tenant | select(test("^[a-zA-Z0-9_-]+$"))' "$1")" || return 1
  for attempt in $(seq 1 45); do
    state="$(shadow_psql "$shadow_cd_db" "
      SELECT CASE WHEN EXISTS (
        SELECT 1 FROM \"command-delivery\".command_control_verdicts v
        JOIN \"command-delivery\".commands c ON c.tenant_id = v.tenant_id AND c.id = v.command_id
        JOIN \"command-delivery\".command_batches b ON b.tenant_id = c.tenant_id AND b.id = c.batch_id
        WHERE b.tenant_id = '$tenant' AND b.token = 'hp-claim-prequeued' AND c.status IN ('QUEUED', 'HELD', 'PARKED')
          AND v.status = c.status AND v.decision::jsonb->>'Result' = 'WOULD_REFUSE'
          AND v.decision::jsonb->>'Reason' = 'CONTROL_HOLD')
      THEN 'held' ELSE coalesce((SELECT string_agg(DISTINCT c.status, ',' ORDER BY c.status)
        FROM \"command-delivery\".commands c
        JOIN \"command-delivery\".command_batches b ON b.tenant_id = c.tenant_id AND b.id = c.batch_id
        WHERE b.tenant_id = '$tenant' AND b.token = 'hp-claim-prequeued' AND c.deleted_at IS NULL), '') END")" || return 1
    if why="$(hold_floor_state "$state")"; then
      [[ -z "$why" ]] || note "$why"
      return 0
    fi
    ((attempt == 45)) || sleep 1
  done
  return 1
}

# run_batch <n> <of> <run-name...>: create, run, judge and destroy one batch (see plan_batches).
# A run that fails its judgement sets rig_bad; a broken environment still fails at once. It is
# never called in a condition, which would switch errexit off for everything it runs.
rig_bad=0
gap_retries="${DC_HPRIG_GAP_RETRIES:-2}"
gap_rerun=0
gap_queue=()
run_batch() {
  local batch_no="$1" nbatches="$2"
  shift 2
  local members=" $* "
  local stamp r name flags want port i=0 sims=() hs tier tier_config holds
  stamp="$(date -u +%H%M%S)"
  say "batch $batch_no of $nbatches: $*"
  for r in "${runs[@]}"; do
    IFS='|' read -r name flags want tier tier_config <<<"$r"
    [[ "$members" == *" $name "* ]] || continue
    port=$((sim_port + i))
    i=$((i + 1))
    local sname="hprig-$name-$stamp"
    say "sim $sname${flags:+ ($flags)}"
    # Registered before the create: a create that fails part-way can still leave its tenant.
    created_sims+=("$sname")
    local tier_flags=()
    if [[ -n "$tier" ]]; then
      tier_flags=(--tier "$tier" --tier-config "$tier_config")
    fi
    "$dcctl" sim create "$sname" -i "$instance" -s "localhost:$http_port" --kube-context "$kube_context" \
      --ingress "http://localhost:$ingest_port" --mqtt-broker "ssl://localhost:$mqtt_port" \
      --manifest harborpulse "${tier_flags[@]}" --control-addr "http://127.0.0.1:$port" >"$state_dir/$sname.create.log" 2>&1 ||
      { tail -5 "$state_dir/$sname.create.log" >&2; fail "dcctl sim create $sname failed"; }
    hs="$(winpath "$HOME/.devicechain/sims/$sname.json")"
    if [[ "$name" == witness ]]; then s7_peer_handshake="$hs"; s7_peer_port="$port"; fi
    holds=0
    if [[ "$name" != witness ]]; then holds="$(hold_run "$want")"; fi
    # shellcheck disable=SC2086 # the flags are words on purpose
    start_bg "$state_dir/$sname.sim.log" env "DC_SIM_HARBORPULSE_SINK_URL=http://127.0.0.1:$sink_port" DC_SIM_HARBORPULSE_SHADOW=1 "DC_SIM_HARBORPULSE_HOLDS=$holds" "$simulator" --handshake "$hs" --port "$port" $flags
    bg_pids+=("$last_bg")
    sims+=("$sname|$port|$want|$hs")
  done

  say "starting every sim once it has bootstrapped"
  local s sname want_inv hsp state
  for s in "${sims[@]}"; do
    IFS='|' read -r sname port want_inv hsp <<<"$s"
    state=""
    for _ in $(seq 1 120); do
      state="$(curl -s --max-time 2 "http://127.0.0.1:$port/status" | jq -r '.state' 2>/dev/null || true)"
      [[ "$state" == BOOTSTRAPPED || "$state" == RUNNING ]] && break
      sleep 5
    done
    [[ "$state" == BOOTSTRAPPED || "$state" == RUNNING ]] ||
      { tail -20 "$state_dir/$sname.sim.log" >&2; fail "$sname did not bootstrap (state '$state')"; }
    # What a scene watching this sim would read with: it must be able to read a command's cause.
    local why_not
    why_not="$(observer_grant "$(curl -s --max-time 5 "http://127.0.0.1:$port/config.json" | jq -r '.token // empty')")" ||
      fail "$sname: the token its runner serves cannot read a command's cause: $why_not"
    if [[ "$hsp" != "$s7_peer_handshake" && "$(hold_run "$want_inv")" == 1 ]]; then
      wait_hold_floor "$hsp" || fail "$sname: queued command never acquired the post-hold dispatch verdict"
    fi
  done
  # Bootstrap and observer checks are a barrier: no fleet starts its compressed
  # clock while another fleet is still provisioning.
  for s in "${sims[@]}"; do
    IFS='|' read -r sname port want_inv hsp <<<"$s"
    # The simulator process starts its own tick loop once it has bootstrapped, so this POST is
    # refused with 409 for a sim that is already RUNNING. That is the state we want, not a failure:
    # only a sim that is neither started by this call nor already running is an error.
    state="$(curl -s --max-time 5 "http://127.0.0.1:$port/status" | jq -r '.state' 2>/dev/null || true)"
    if [[ "$state" != RUNNING ]]; then
      curl -fsS -X POST --max-time 10 "http://127.0.0.1:$port/start" >/dev/null || fail "could not start $sname"
    fi
    note "$sname running on :$port"
  done

  if [[ -n "$s7_peer_handshake" ]]; then
    s7_oauth_client="hprig-s7-$stamp-$$"
    s7_registry create || fail "could not register this run's PKCE client"
  fi
  say "verifying (the next whole sim day of each run; about 30 minutes)"
  local vpids=()
  for s in "${sims[@]}"; do
    IFS='|' read -r sname port want_inv hsp <<<"$s"
    [[ "$hsp" != "$s7_peer_handshake" ]] || continue
    local shadow_file="$state_dir/$sname.shadow.json"
    rm -f -- "$shadow_file"
    holds="$(hold_run "$want_inv")"
    start_bg "$state_dir/$sname.shadow.log" collect_shadow_evidence "$port" "$hsp" "$shadow_file" "$holds"
    bg_pids+=("$last_bg")
    # Only the clean run and S7 controls need the shared B session. This keeps
    # legacy control batches below MCP's per-caller session/rate ceilings.
    local s7_flags=()
    case "$want_inv" in
      ""|tenant-isolation|mcp-fleet-qa)
        s7_flags=(--peer-handshake "$s7_peer_handshake" --peer-sim "http://127.0.0.1:$s7_peer_port"
          --mcp "http://localhost:$http_port/api/mcp" --oauth-client "$s7_oauth_client") ;;
    esac
    start_bg "$state_dir/$sname.verify.log" env "DC_SIM_HARBORPULSE_HOLDS=$holds" "$verifier" --handshake "$hsp" --sim "http://127.0.0.1:$port" --day 0 \
      --shadow-evidence "$(winpath "$shadow_file")" \
      "${s7_flags[@]}" \
      --sink "http://127.0.0.1:$sink_port" --auth-callout-log "$(winpath "$auth_log")" --report "$(winpath "$state_dir/$sname.report.json")"
    bg_pids+=("$last_bg")
    vpids+=("$last_bg")
  done

  local bad=0 rc why idx=0 stale
  for s in "${sims[@]}"; do
    IFS='|' read -r sname port want_inv hsp <<<"$s"
    rc=0
    [[ "$hsp" != "$s7_peer_handshake" ]] || continue
    wait "${vpids[$idx]}" || rc=$?
    idx=$((idx + 1))
    if gap_retry "$state_dir/$sname.report.json" "$gap_rerun" "$gap_retries"; then
      note "$sname: an evidence gap, not a verdict ($(jq -r '[.invariants[] | select(.inconclusive == true) | .name + ": " + .detail] | join("; ")' "$state_dir/$sname.report.json")); running it again"
      gap_queue+=("${sname#hprig-}")
      continue
    fi
    if why="$(judge "$want_inv" "$rc" "$state_dir/$sname.report.json")"; then
      if [[ -z "$want_inv" ]]; then
        pass "$sname: every invariant holds"
      else
        red "$sname -> $want_inv: $(jq -r --arg n "$want_inv" '.invariants[] | select(.name == $n) | .detail' "$state_dir/$sname.report.json")"
        local others
        others="$(jq -r --arg n "$want_inv" '[.invariants[] | select((.passed | not) and .name != $n) | .name] | join(", ")' "$state_dir/$sname.report.json")"
        [[ -z "$others" ]] || note "  also red (reported, not judged): $others"
      fi
    else
      printf '    FAIL %s: %s (see %s)\n' "$sname" "$why" "$state_dir/$sname.verify.log" >&2
      bad=1
      if [[ -n "$evidence_dir" ]]; then
        while IFS= read -r why; do note "$why"; done < <(keep_evidence "$evidence_dir" "$hsp" \
          "$state_dir/$sname.verify.log" "$state_dir/$sname.report.json" "$state_dir/$sname.shadow.json")
      fi
      stale="$(callout_log_stale "$auth_log" "$(date +%s)" "${DC_HPRIG_CALLOUT_STALE:-300}")"
      [[ -z "$stale" ]] || printf '    NOTE %s\n' "$stale" >&2
    fi
  done

  stop_procs
  destroy_sims || bad=1
  s7_peer_handshake="" s7_peer_port=""
  ((bad == 0)) || rig_bad=1
}

cmd_run() {
  need kubectl; need jq; need curl; need go
  offline_controls
  guard_live
  k get ns "$namespace" >/dev/null 2>&1 || fail "no instance $instance on $kube_context: run 'hack/harborpulse-rig.sh up' first"
  require_s6_broker
  build_tools
  shadow_setup
  if ! k -n "$sink_ns" get deploy hp-sink >/dev/null 2>&1; then
    say "deploying the scenario sink"
    deploy_sinks
    note "the sink is at $(sink_ip): the instance must admit it (dcctl upgrade --dev-allow-egress) and run outbound-connectors"
  fi
  forward forward-http.log traefik svc/traefik "$http_port:80"
  forward forward-ingest.log "$namespace" svc/event-sources "$ingest_port:8081"
  forward forward-sink.log "$sink_ns" svc/hp-sink "$sink_port:8080"
  require_s7_mcp

  # The callout, rather than the sim's dial error, supplies certificate rejection evidence.
  # Derive the selector from this instance's deployment so every current replica is read.
  local auth_selector auth_log="$state_dir/auth-callout.jsonl"
  auth_selector="$(k -n "$namespace" get deployment device-management -o json | jq -r '.spec.selector.matchLabels | to_entries | map("\(.key)=\(.value)") | join(",")')"
  [[ -n "$auth_selector" ]] || fail "S6: no device-management pod selector"
  start_bg "$auth_log" follow_reconnect "${DC_HPRIG_FOLLOW_PAUSE:-3}" kubectl --kubeconfig "$kubeconfig" --context "$kube_context" \
    -n "$namespace" logs -l "$auth_selector" --all-containers=true --max-log-requests=50 --follow=true --prefix=false
  aux_pids+=("$last_bg")

  local selected_runs=() r name plan why b batches=()
  for r in "${runs[@]}"; do
    IFS='|' read -r name _ <<<"$r"
    if selected "$name"; then selected_runs+=("$name"); fi
  done
  plan="$(plan_batches "$batch_size" "${selected_runs[@]}")" || fail "DC_HPRIG_BATCH: batch size '$batch_size' is neither 0 (one batch) nor at least $batch_min"
  why="$(check_plan "$batch_size" "$plan" "${selected_runs[@]}")" || fail "the batch plan is wrong: $why"
  plan="$(plan_part "$part" "$plan")" || fail "DC_HPRIG_PART: '$part' selects no batch"
  # Read whole before any batch runs: a batch must not run with the plan on its stdin.
  mapfile -t batches <<<"$plan"
  rig_bad=0
  for b in "${!batches[@]}"; do
    # shellcheck disable=SC2086 # a batch line is its run names
    run_batch "$((b + 1))" "${#batches[@]}" ${batches[$b]}
  done
  # Each run that only had a gap runs again by itself, with the witness when its judgement needs the shared B session.
  while ((${#gap_queue[@]} > 0 && gap_rerun < gap_retries)); do
    gap_rerun=$((gap_rerun + 1))
    local again=() g w
    for g in "${gap_queue[@]}"; do
      w="${g%-*}"
      again+=("$w")
    done
    gap_queue=()
    say "evidence gap: running ${again[*]} again ($gap_rerun of $gap_retries)"
    for w in "${again[@]}"; do
      case "$(run_want "$w")" in
        ""|tenant-isolation|mcp-fleet-qa) run_batch "rerun $gap_rerun" "$gap_retries" witness "$w" ;;
        *) run_batch "rerun $gap_rerun" "$gap_retries" "$w" ;;
      esac
    done
  done

  stop_procs
  stop_forwards
  ((rig_bad == 0)) || fail "the harborpulse rig is red"
  say "ALL CHECKS PASSED"
}

rig_cmd="${1:-}"
case "$rig_cmd" in
  up) cmd_up ;;
  run) cmd_run ;;
  all) cmd_up; cmd_run ;;
  controls) offline_controls ;;
  selftest) hold_selftest; shell_selftest ;;
  down) cmd_down ;;
  *) fail "usage: hack/harborpulse-rig.sh up | run | all | controls | selftest | down" ;;
esac
