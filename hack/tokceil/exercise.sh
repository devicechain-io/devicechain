# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

# S7/S8 legs. The main rig supplies the sampler and the S5/S6 drivers.
#
# This file is sourced by hack/tokceil-rig.sh, never run on its own. The globals it reads
# (root, dcctl, instance, out, state, sites, exempt, ...) are set by that rig before it sources
# this file, so a standalone check reports them as unassigned.
# shellcheck shell=bash disable=SC2154

deployment_images() {
  ns get deployments -o json | jq -ce --argjson areas "$1" '
    [.items[] | .metadata.name as $area | select($areas | index($area)) |
     .spec.template.spec.containers[] | select(.name == $area) | {key: $area, value: .image}]
    | from_entries | select(length == ($areas | length))
  '
}

exercise_areas() { jq -c 'map(.caller) | unique' "$sites"; }

# instance_trusted_proxies <secret>: reads a `get secret -o json` list on stdin and prints the
# fewest infrastructure.http.trustedProxies entries in that Secret's documents (its instance and
# instance-runtime keys), or 0 when the Secret, both keys or the block are absent. Only the
# instance Secret is read, by name: the automation area's migrate Secret carries an `instance`
# key too, and its reduced document has no http block by design, so the fewest over every
# Secret in the namespace is 0 on any instance that runs that area.
instance_trusted_proxies() {
  jq -r --arg name "$1" '
    [.items[] | select(.metadata.name == $name) | .data // {} | to_entries[] |
     select(.key == "instance" or .key == "instance-runtime") |
     (try (.value | @base64d | fromjson) catch {}) |
     (.infrastructure.http.trustedProxies // []) | length] | min // 0'
}

check_ready() {
  jq -e --argjson images "$1" --slurpfile deployments "$2" '
    .items as $pods | $deployments[0].items as $deploys |
    all($images | to_entries[];
      .key as $area | .value as $image |
      ($deploys | map(select(.metadata.name == $area)) | .[0].spec.replicas) as $replicas |
      ($pods | map(select(.metadata.labels["devicechain.io/functional-area"] == $area))) as $selected |
      $replicas > 0 and ($selected | length) == $replicas and
      all($selected[];
        .metadata.deletionTimestamp == null and
        any(.status.conditions[]?; .type == "Ready" and .status == "True") and
        any(.status.containerStatuses[]?; .name == $area and .ready and .state.running != null) and
        any(.spec.containers[]; .name == $area and .image == $image)))
  ' "$3" >/dev/null
}

wait_ready_images() {
  local images="$1" label="$2" deadline=$((SECONDS + 300))
  ns get deployments -o json >"$out/$label.deployments.json"
  until (( SECONDS >= deadline )); do
    ns get pods -l "devicechain.io/instance=$instance" -o json >"$out/$label.pods.json"
    if check_ready "$images" "$out/$label.deployments.json" "$out/$label.pods.json"; then return 0; fi
    sleep 2
  done
  fail "$label: every expected image must have its full replica count Ready"
}

pin_images() {
  local images="$1" label="$2" area image pin entries
  entries="$(jq -er 'to_entries[] | [.key, .value] | @tsv' <<<"$images")"
  while IFS=$'\t' read -r area image; do
    pin="$(ns get deploy "$area" -o json |
      jq -er --arg area "$area" '.spec.template.spec.containers[] | select(.name == $area) | .image')"
    if [[ "$image" != "$pin" ]]; then ns set image "deploy/$area" "$area=$image"; fi
  done <<<"$entries"
  wait_ready_images "$images" "$label"
}

identity_config_digest() {
  local secret
  secret="$(ns get deploy user-management -o json |
    jq -er '.spec.template.spec.volumes[] | select(.name == "instance-config") | .secret.secretName')"
  ns get secret "$secret" -o json | jq -er '.data["instance-runtime"] | select(length > 0)' |
    git hash-object --stdin
}

exercise_judge() {
  local record="$1" rc=0
  printf 'Evidence %s\n' "$out"
  show_judgement "$record" "$sites" "$exempt" || rc=$?
  # judged_status is a tokceil-rig.sh global it reads after the judge returns.
  # shellcheck disable=SC2034
  judged_status="$rc"
  return "$rc"
}

exercise_seed() {
  workflows_file="$out/workflows.txt"
  : >"$workflows_file"
  seed_fixtures
}

record_driver_leg() {
  local leg="$1" mode="$2" images="$3" pace="$4" initial workflows
  stage_begin "$leg $mode"
  : >"$workflows_file"
  if [[ "$pace" == fresh ]]; then stop_callers; fi
  begin_record "$leg"
  initial="$(scrape)"
  if [[ "$mode" == enforce ]]; then
    write_record "$out/$leg.start.json" "$leg" "$leg_start" "$initial"
    jq -e '[.legs[0].samples[] | select(.area == "user-management")] |
      length > 0 and all(.[]; .mode == "enforce")' "$out/$leg.start.json" >/dev/null ||
      fail "$leg: user-management must already report enforce before callers restart"
  fi
  if [[ "$pace" == fresh ]]; then start_callers; fi
  wait_ready_images "$images" "$leg-before-drivers"
  start_sampler
  if [[ "$pace" == refresh ]]; then sleep "$refresh_wait"; fi
  run_drivers "${leg,,}"
  stop_sampler
  scrape >/dev/null
  wait_ready_images "$images" "$leg-after-drivers"
  finish_record "$out/$leg.raw.json" "$leg"
  workflows="$(workflows_json "$workflows_file")"
  jq --arg mode "$mode" --argjson images "$images" --argjson workflows "$workflows" '
    .legs[0] | .mode = $mode | .strategy = "pinned" | .workflows = $workflows |
    .caller_images = ($images | del(.["user-management"])) |
    .identity_image = $images["user-management"]
  ' "$out/$leg.raw.json" >"$out/$leg.leg.json"
}

record_probe_leg() {
  local id="$1" mode="$2" subject="$3" authority="$4" caller="$5" verdict="$6" before after
  stage_begin "$id $mode $verdict for $caller"
  begin_record "$id"
  before="$(scrape)"
  mint_probe "$subject" "$authority" "$id" "$out/$id.response.json"
  after="$(scrape)"
  finish_record "$out/$id.raw.json" "$id"
  jq --arg mode "$mode" --arg caller "$caller" --arg verdict "$verdict" \
    --argjson start "$(cat "$before/at")" --argjson end "$(cat "$after/at")" \
    --slurpfile response "$out/$id.response.json" '
      .legs[0] | .mode = $mode | .strategy = "probes" | .response = $response[0] |
      .plants = [{caller: $caller, verdict: $verdict, start: $start, end: $end, count: 1}]
  ' "$out/$id.raw.json" >"$out/$id.leg.json"
}

upgrade_mode_overlay() {
  local mode="$1" tag="$2"
  sed "s/serviceTokenCeilingMode: observe/serviceTokenCeilingMode: $mode/" \
    "$state/values.yaml" >"$out/$mode.values.yaml"
  "$dcctl" upgrade local "$instance" --yes --registry localhost:5000 --version "$tag" \
    --skip-infrastructure --values "$(winpath "$out/$mode.values.yaml")" 2>&1 | scrub
}

enforce_legs() {
  local leg="$1" tag="$2" images="$3"
  record_probe_leg N7 observe event-sources device:write event-sources over_ceiling
  jq -e '.status == 200 and .token_present == true' "$out/N7.response.json" >/dev/null ||
    fail 'N7 requires an observe-mode token issuance'
  jq '{required_legs: ["N7"], legs: [.]}' "$out/N7.leg.json" >"$out/N7.record.json"
  expect_red N7 FAIL "$out/N7.record.json" "$exempt" \
    'N7: expected HTTP 403 SERVICE_TOKEN_CEILING_VIOLATION without a token'
  jq -e '.reasons | length == 1' "$out/N7.judge.json" >/dev/null ||
    fail 'N7 failed an additional check'

  stage_begin 'roll user-management into enforce'
  upgrade_mode_overlay enforce "$tag"
  ns rollout status deploy/user-management --timeout=300s
  wait_ready_images "$images" enforce-upgrade
  record_driver_leg "$leg" enforce "$images" fresh
  record_probe_leg N1 enforce event-sources device:write event-sources over_ceiling
  record_probe_leg N2 enforce device-state '*' device-state wildcard
  record_probe_leg N3 enforce tokceil-probe tenant:read other unknown_caller
}

cmd_enforce() {
  local images tag
  prepare
  tag="$(cat "$state/image-tag")"
  images="$(deployment_images "$(exercise_areas)")"
  # Normalize the starting mode so the control also runs on a repeated invocation.
  upgrade_mode_overlay observe "$tag"
  ns rollout status deploy/user-management --timeout=300s
  wait_ready_images "$images" observe-upgrade
  exercise_seed
  enforce_legs enforce "$tag" "$images"
  jq -s '{required_legs: ["enforce", "N1", "N2", "N3"], legs: .}' \
    "$out"/{enforce,N1,N2,N3}.leg.json >"$out/record.json"
  exercise_judge "$out/record.json"
}

baseline_feature() {
  local tag="$1" pattern="$2" path="$3" rc=0
  git -C "$root" grep -q -F -e "$pattern" "refs/tags/$tag" -- "$path" || rc=$?
  case "$rc" in
    0) echo true ;;
    1) echo false ;;
    *) fail "cannot read baseline metric capability for $tag" ;;
  esac
}

record_s9() {
  local baseline="$1" verdict=FAIL
  if (cd "$root/backend/core/test" &&
    GOWORK=off DC_MINT_SKEW_CHECK=1 DC_BASELINE_TAG="$baseline" go test -count=1 -timeout 10m -v -run '^TestServiceMintSkewRelease$' \
      servicemint.go systemcontext.go logsink.go servicemint_skew_repo_test.go) \
      >"$out/s9.log" 2>&1 && grep -Fq -- '--- PASS: TestServiceMintSkewRelease ' "$out/s9.log"; then
    verdict=PASS
  fi
  jq -n --arg baseline "$baseline" --arg verdict "$verdict" \
    '{$baseline, $verdict}' >"$out/s9.json"
  say "S9 for $baseline: $verdict (see $out/s9.log)"
}

restore_overlap_rollout() {
  ns patch deploy/event-sources --type=merge --patch "$overlap_restore" >/dev/null && overlap_restore=""
}

record_overlap() {
  local tag="$1" old_images="$2" head_images image ip="" deadline workflows
  # The rig's sampler reads interval through dynamic scope; this leg samples every 2 s.
  # shellcheck disable=SC2034
  local interval=2
  # scrape in tokceil-rig.sh reads this dynamically scoped switch for terminating pods.
  # shellcheck disable=SC2034
  local rollout_scrape=1
  # A HEAD service refuses to start on broker streams that lack what it declares, and only
  # the chart's pre-upgrade broker administration adds them. So upgrade first (that is what
  # an operator's upgrade does before any pod rolls), then put every area back on its
  # baseline image: K3 starts from baseline pods on the HEAD streams and configuration.
  stage_begin 'K3 prepare: HEAD broker streams under baseline pods'
  "$dcctl" upgrade local "$instance" --yes --registry localhost:5000 --version "$tag"     --values "$(winpath "$state/values.yaml")" 2>&1 | scrub
  pin_images "$old_images" K3-baseline-pods
  stage_begin 'K3 event-sources rolling upgrade against the baseline issuer'
  : >"$workflows_file"
  # HEAD is built into the local registry; the baseline may come from the published one.
  image="$client_registry/event-sources:$tag"
  overlap_restore="$(ns get deploy/event-sources -o json | jq -c '{spec: {minReadySeconds: (.spec.minReadySeconds // 0),
    progressDeadlineSeconds: (.spec.progressDeadlineSeconds // 600)}}')"
  # The new pod can serve as soon as it is Ready. Keep the old pod available
  # through the evidence boundary so both replicas can provide terminal samples.
  ns patch deploy/event-sources --type=merge \
    --patch '{"spec":{"minReadySeconds":900,"progressDeadlineSeconds":1200}}' >/dev/null
  begin_record K3
  scrape >/dev/null
  start_sampler
  ns set image deploy/event-sources "event-sources=$image" >/dev/null
  deadline=$((SECONDS + 300))
  until (( SECONDS >= deadline )); do
    ip="$(ns get pods -l devicechain.io/functional-area=event-sources -o json | jq -r --arg image "$image" '
      [.items[] | select(.metadata.deletionTimestamp == null and
        any(.status.containerStatuses[]?; .name == "event-sources" and .ready) and
        any(.spec.containers[]; .name == "event-sources" and .image == $image)) | .status.podIP] | first // empty')"
    if [[ -n "$ip" ]]; then break; fi
    sleep 2
  done
  [[ -n "$ip" ]] || fail 'K3 HEAD event-sources did not become Ready'
  driver_job k3 overlap "$ip"
  stop_sampler
  scrape >/dev/null
  finish_record "$out/K3.raw.json" K3
  restore_overlap_rollout

  stage_begin 'complete the unpinned upgrade'
  "$dcctl" upgrade local "$instance" --yes --registry localhost:5000 --version "$tag" \
    --values "$(winpath "$state/values.yaml")" 2>&1 | scrub
  head_images="$(deployment_images "$(exercise_areas)")"
  jq -e --arg tag "$tag" 'all(.[]; endswith(":" + $tag))' <<<"$head_images" >/dev/null ||
    fail 'unpinned upgrade did not select HEAD images'
  wait_ready_images "$head_images" K3-upgraded
  workflows="$(workflows_json "$workflows_file")"
  jq --argjson old "$old_images" --argjson head "$head_images" --argjson workflows "$workflows" '
    .legs[0] | .strategy = "overlap" | .baseline_images = $old | .head_images = $head | .workflows = $workflows
  ' "$out/K3.raw.json" >"$out/K3.leg.json"
}

cmd_skew() {
  local baseline="${DC_BASELINE_TAG:-}" tag areas old_images head_images old_callers k1 k2 cluster_name
  local baseline_has_grants baseline_has_mode baseline_has_overlay baseline_has_share_links baseline_values head_config old_config tool ip
  local k2_share_links=on
  for tool in kind kubectl docker jq ko go make git openssl helm curl python3; do need "$tool"; done
  if [[ -z "$baseline" ]]; then
    baseline="$(git -C "$root" tag --list --sort=-version:refname | awk '
      /^v[0-9]+\.[0-9]+\.[0-9]+$/ && !found { print; found=1 }')"
  fi
  [[ "$baseline" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]] ||
    fail 'set DC_BASELINE_TAG to a release tag'
  git -C "$root" rev-parse --verify "refs/tags/$baseline^{commit}" >/dev/null
  baseline_has_grants="$(baseline_feature "$baseline" '"service_token_grant_mints_total"' backend/core/svcclient/mint_metrics.go)"
  baseline_has_mode="$(baseline_feature "$baseline" '"service_token_ceiling_mode"' backend/services/user-management/main.go)"
  baseline_has_overlay="$(baseline_feature "$baseline" '"functionalAreas.user-management.serviceTokenCeilingMode"' \
    backend/cli/bootstrap/valuesoverlay.go)"
  baseline_has_share_links="$(baseline_feature "$baseline" '"DC_DASHBOARD_SHARE_LINK_TENANTS"'     backend/services/dashboard-management/share_links.go)"
  prepare_evidence
  record_s9 "$baseline"
  make -C "$(winpath "$root/backend/cli")" build >/dev/null
  init_cluster
  [[ ! -e "${rec:?tokceil-rig must set the instance record path}" ]] ||
    fail 'skew requires a fresh rig instance; use down or a different rig instance'
  cluster_name="${cluster:?tokceil-rig must set the cluster name}"
  stage_fixtures
  ip="$(sink_ip)"
  baseline_values="$state/values.yaml"
  if [[ "$baseline_has_overlay" == false || "$baseline_has_share_links" == false ]]; then
    baseline_values="$out/baseline.values.yaml"
    cp "$state/values.yaml" "$baseline_values"
  fi
  if [[ "$baseline_has_overlay" == false ]]; then
    sed -i '/serviceTokenCeilingMode:/d' "$baseline_values"
  fi
  # A baseline without share links does not know shareLinks; the HEAD upgrades put it back.
  if [[ "$baseline_has_share_links" == false ]]; then
    sed -i '/# tokceil:share-links$/d' "$baseline_values"
  fi
  stage_begin "baseline install $baseline"
  DC_BASELINE_TAG="$baseline" DC_INSTANCE="$instance" DC_UPGRADE_WORK="$out/upgrade" \
    bash "$root/hack/upgrade-rig.sh" up --tokceil "$cluster_name" "$instance.devicechain.test" \
    --profile full --enable-area lwm2m-ingest,sparkplug-ingest,ai-inference,outbound-connectors \
    --values "$(winpath "$baseline_values")" --sparkplug-source "$(winpath "$state/sparkplug.json")" \
    --lwm2m-identities "$(winpath "$state/lwm2m-identities.json")" --dev-allow-egress "$ip" 2>&1 | scrub
  own_instance
  ensure_clients
  # K0 and K1 run every caller on the baseline image, so the judge requires the baseline's own
  # mint sites on those legs, dumped from the source upgrade-rig built the baseline from.
  [[ -f "$out/upgrade/src/go.work" ]] || fail "no baseline source at $out/upgrade/src to dump its mint sites from"
  (cd "$out/upgrade/src/backend/core" &&
    DC_MINT_SITES_OUT="$(winpath "$out/baseline-sites.json")" go test ./test -run '^TestServiceMintSitesDump$' -count=1)
  jq -e 'type == "array" and length > 0' "$out/baseline-sites.json" >/dev/null ||
    fail "the $baseline mint site dump is empty"
  # share_links is the tokceil-rig.sh global that share_links_ready and driver_job read.
  # shellcheck disable=SC2034
  if [[ "$baseline_has_share_links" == false ]]; then share_links=0; fi
  areas="$(exercise_areas)"
  old_images="$(deployment_images "$areas")"
  [[ "$(ns get deploy user-management -o jsonpath='{.spec.replicas}')" == 1 ]] ||
    fail 'skew requires exactly one user-management replica'
  jq -e --arg baseline "$baseline" 'all(.[]; endswith(":" + $baseline))' <<<"$old_images" >/dev/null ||
    fail "baseline deployments do not run $baseline"
  old_callers="$(jq -c 'del(.["user-management"])' <<<"$old_images")"
  # write_record in tokceil-rig.sh reads these allowances for the old images.
  if [[ "$baseline_has_grants" == false ]]; then
    # shellcheck disable=SC2034
    legacy_grant_images="$old_callers"
  fi
  if [[ "$baseline_has_mode" == false ]]; then
    # shellcheck disable=SC2034
    legacy_mode_image="$(jq -er '.["user-management"]' <<<"$old_images")"
  fi
  wait_ready_images "$old_images" baseline
  exercise_seed
  restart_identity
  record_driver_leg K0 observe "$old_images" fresh

  tag="tc-$(head_commit | cut -c1-8)-$(date -u +%Y%m%dT%H%M%SZ)"
  REGISTRY=localhost:5000 TAG="$tag" bash "$root/deploy/local/build-images.sh"
  bash "$root/hack/ensure-operand-image.sh" "$cluster_name"
  # The baseline's CRD stores v1beta1, so this install is a storage flip: it needs a verified
  # control-plane snapshot receipt first (hack/lib/instance-storage-receipt.sh).
  ensure_instance_storage_receipt "$root" "$out/instance-storage"
  "$dcctl" install local --yes --cluster "$cluster_name" --no-monitoring --registry localhost:5000 --version "$tag" 2>&1 | scrub
  # K3 starts at K0 on the original install. The remaining directions use image
  # pins on its upgraded configuration and database.
  record_overlap "$tag" "$old_images"
  head_images="$(deployment_images "$areas")"
  [[ "$(ns get deploy user-management -o jsonpath='{.spec.replicas}')" == 1 ]] ||
    fail 'skew requires exactly one user-management replica'
  head_config="$(identity_config_digest)"
  printf '%s\n' "$tag" >"$state/image-tag"
  build_inputs >"$state/commit"
  cp "$state/cluster-uid" "$state/installed"

  k1="$(jq -c --argjson callers "$old_callers" '. + $callers' <<<"$head_images")"
  pin_images "$k1" K1-pinned
  restart_identity
  record_driver_leg K1-observe observe "$k1" fresh
  ns set env deploy/user-management DC_SERVICE_TOKEN_CEILING_MODE=enforce
  ns rollout status deploy/user-management --timeout=300s
  wait_ready_images "$k1" K1-mode-rollout
  record_driver_leg K1-enforce enforce "$k1" fresh

  # From K2 on dashboard-management runs HEAD, on the HEAD values, which name the rig tenant.
  # shellcheck disable=SC2034
  share_links=1
  share_links_ready
  # K2's identity is the baseline's. Without share links it has no share issuer, so issuing a
  # link must be refused there, writing no row and minting no {share-link:read}.
  if [[ "$baseline_has_share_links" == false ]]; then
    k2_share_links=refused
    # shellcheck disable=SC2034
    share_links=refused
  fi

  # The old image is the only changed field in the identity pod template here.
  # Restore observe for a baseline that already ships the mode setting.
  ns set env deploy/user-management DC_SERVICE_TOKEN_CEILING_MODE=observe
  k2="$(jq -c --argjson old "$old_images" '.["user-management"] = $old["user-management"]' <<<"$head_images")"
  pin_images "$k2" K2-pinned
  old_config="$(identity_config_digest)"
  record_driver_leg K2 observe "$k2" fresh
  jq --arg head "$head_config" --arg baseline "$old_config" \
    '.identity_config = {$head, $baseline}' "$out/K2.leg.json" >"$out/K2-checked.leg.json"

  pin_images "$head_images" K4-pinned
  # shellcheck disable=SC2034
  share_links=1
  if [[ "$k2_share_links" == refused ]]; then
    # Listing asks the share issuer too, so the refused issue is checked for a row only now that
    # the identity runs HEAD. The outcome joins K2's workflows, where the judge requires it.
    stage_begin 'K2 refused share link left no row'
    : >"$workflows_file"
    driver_job k2-rows share-rows "$(leg_suffix k2)"
    jq --argjson rows "$(workflows_json "$workflows_file")" '.workflows += $rows' \
      "$out/K2-checked.leg.json" >"$out/K2-rows.leg.json"
    mv "$out/K2-rows.leg.json" "$out/K2-checked.leg.json"
  fi
  restart_identity
  record_driver_leg K4-fresh observe "$head_images" fresh
  record_driver_leg K4-refresh observe "$head_images" refresh
  enforce_legs K4-enforce "$tag" "$head_images"
  if ! git -C "$root" show "$baseline:hack/tokceil/exempt.json" >"$out/baseline-exempt.json" 2>/dev/null; then
    cp "$root/hack/tokceil/exempt.json" "$out/baseline-exempt.json"
  fi
  jq -s --arg baseline "$baseline" --argjson grants "$baseline_has_grants" --argjson mode "$baseline_has_mode" \
    --slurpfile s9 "$out/s9.json" --slurpfile bsites "$out/baseline-sites.json" \
    --slurpfile bexempt "$out/baseline-exempt.json" --arg k2share "$k2_share_links" '
      {required_legs: ["K0", "K1-observe", "K1-enforce", "K2", "K3", "K4-fresh", "K4-refresh",
                       "K4-enforce", "N1", "N2", "N3"],
       skew: {$baseline, baseline_has_grants: $grants, baseline_has_mode: $mode, s9: $s9[0],
              baseline_sites: $bsites[0], baseline_exemptions: $bexempt[0], k2_share_links: $k2share}, legs: .}
  ' "$out"/{K0,K1-observe,K1-enforce,K2-checked,K3,K4-fresh,K4-refresh,K4-enforce,N1,N2,N3}.leg.json >"$out/record.json"
  exercise_judge "$out/record.json"
}
