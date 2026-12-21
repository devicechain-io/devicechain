#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# shellcheck shell=bash
# The rig’s parent owns the dynamically scoped bc_* and au_* inputs.
# The phases run in subshells on purpose, so the variables they set stay local.
# shellcheck disable=SC2034,SC2154,SC2030,SC2031

v118_build() {
  mkdir -p "$work/bin"
  (cd "$repo_root/backend/cli" && go build -o "$work/bin/v118rig" ./internal/v118rig)
}

selftest_v118() {
  selftest_v118_sources
  (cd "$repo_root/backend/cli" && go test -count=1 -timeout=5m ./internal/v118rig)
}

v118_green() {
  "$work/bin/v118rig" "$1" <"$2" || fail "v1.18 $1: $2"
}

v118_red() {
  local got rc=0
  got="$("$work/bin/v118rig" "$1" <"$2")" || rc=$?
  [[ "$rc" == 1 && "$got" == "$3" ]] || fail "v1.18 $1 control wanted $3, exit=$rc reason=$got"
  note "v1.18 CONTROL KILLED $3 ($2)"
}

v118_context() {
  need_all
  load_cluster_target
  [[ -s "$receipt" && -s "$target_file" ]] || fail "run up and upgrade before v118"
  target_registry="$(sed -n '1p' "$target_file")"
  target_tag="$(sed -n '2p' "$target_file")"
  [[ "$baseline_tag" == v1.17.0 && "$target_registry" == "$published_registry" && "$target_tag" =~ ^v1\.18\.0-rc\.[0-9]+$ ]] ||
    fail "v118 requires v1.17.0 → a published v1.18.0 RC"
  build_apiprobe
  v118_build
}

v118_deployment() {
  au_k get deployments -l "devicechain.io/functional-area=$1,!$oldpod_label" -o json |
    jq -er '.items | select(length==1) | .[0].metadata.name'
}

v118_ref() {
  case "$2" in
    old) printf '%s/%s:%s' "$published_registry" "$1" "$baseline_tag" ;;
    new) printf '%s/%s:%s' "$target_registry" "$1" "$target_tag" ;;
    *) return 2 ;;
  esac
}

v118_pod() {
  local expected
  expected="$(v118_ref "$2" "$3")" || return
  au_k get pods -l "$1" -o json | jq -ec -L "$repo_root/hack/lib" --arg ref "$expected" '
    include "upgrade-image";
    [.items[] | select(.metadata.deletionTimestamp == null and
      any(.status.conditions[]?; .type == "Ready" and .status == "True"))
    | .spec.containers[0] as $app
    | ([.status.containerStatuses[]? | select(.name==$app.name and .ready) | .imageID | runtime_digest][0]) as $id
    | if ($app.image|release_image($ref)) and $id!=null then
        {name:.metadata.name,ip:.status.podIP,pod:{uid:.metadata.uid,imageID:$id},
         ports:($app.ports // [] | map({key:.name,value:.containerPort}) | from_entries)}
      else error("unexpected pod image or runtime ID: " + $app.image) end]
    | sort_by(.name) | first'
}

v118_live() {
  v118_pod "devicechain.io/functional-area=$1,!$oldpod_label" "$1" new
}

v118_copy() {
  local area="$1" name="$2" version="$3" filter="$4" json image
  shift 4
  json="$(au_k get deployment "$(v118_deployment "$area")" -o json)"
  image="$(jq -er '.spec.template.spec.containers[0].image' <<<"$json")"
  if [[ "$version" == old ]]; then image="$(oldpod_image "$image" "$baseline_tag")"; fi
  oldpod_manifest "$json" "$name" "$image" | jq "$@" "$filter" | au_k apply -f - >/dev/null ||
    fail "could not create copy $name"
  oldpod_wait "$name" 300 || fail "copy $name failed startup"
  v118_pod "$oldpod_label=$name" "$area" "$version"
}

v118_clean() {
  local pid
  for pid in "${bc_pids[@]}"; do
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  done
  oldpod_cleanup "${v118_copies[@]}"
  if (("${#v118_secrets[@]}")); then
    au_k delete secret "${v118_secrets[@]}" --ignore-not-found >/dev/null || true
  fi
  if [[ -n "${v118_restore_deploy:-}" ]]; then
    au_k scale deployment "$v118_restore_deploy" --replicas="$v118_restore_count" >/dev/null || true
  fi
  k delete namespace dci-v118oauth --ignore-not-found --wait=false >/dev/null 2>&1 || true
  if [[ -n "${v118_private:-}" ]]; then rm -rf "$v118_private"; fi
}

v118_login() {
  au_dir="$v118_private"
  au_login || fail "cannot sign in as the drill tenant administrator"
}

v118_gql() {
  local url="$1" doc="$2" vars="$3" hdr="${4:-$v118_private/auth.hdr}"
  jq -cn --arg query "$doc" --argjson variables "$vars" '{query:$query,variables:$variables}' |
    curl -ksS --max-time 30 -H @"$hdr" -H 'Content-Type: application/json' --data-binary @- "$url"
}

v118_mutate() {
  local url="$1" field="$2" type="$3" vars="$4" selection="${5:-token}"
  v118_gql "$url" "mutation(\$r:$type!){result:$field(request:\$r){$selection}}" "$vars" |
    jq -ec 'select((.errors // [])|length==0) | .data.result | select(.!=null)'
}

# Both instance and instance-runtime can be mounted, depending on the area.
v118_secret_copy() {
  local src="$1" dest="$2" filter="$3"
  shift 3
  au_k get secret "$src" -o json |
    jq --arg name "$dest" "$@" "
      {apiVersion:\"v1\",kind:\"Secret\",type:\"Opaque\",metadata:{name:\$name},
       data:(.data | with_entries(if (.key|test(\"^instance(-runtime)?$\")) then
         .value |= (@base64d | fromjson | ($filter) | tojson | @base64) else . end))}" |
    au_k create -f - >/dev/null
}

v118_mount_filter='(.spec.template.spec.volumes[] | select(.name=="instance-config").secret.secretName) = $secret'

v118_config_secret() {
  au_k get deployment "$(v118_deployment "$1")" -o json |
    jq -er '.spec.template.spec.volumes[] | select(.name=="instance-config").secret.secretName'
}

v118_meter() {
  local url="$1" metric="$2" label="$3" body
  body="$(curl -fsS --max-time 10 "$url/metrics")"
  awk -v m="$metric" -v l="$label" '$1 ~ ("^" m "[{]") && index($0,l) {sum+=$2} END {printf "%.0f\n",sum}' <<<"$body"
}

v118_oauth_mint() {
  local url="$1" creds="$2" kind="$3" resource="$4" out="$v118_private/mint.json" status
  status="$(
    jq -r --arg kind "$kind" --arg resource "$resource" '
      "grant_type=client_credentials&client_id=" + (.clientId|@uri) + "&client_secret=" + (.clientSecret|@uri)
      + (if $kind=="unbound" then "" else "&resource="+($resource|@uri) end)
      + (if $kind=="scoped" then "&scope=read-only" else "" end)' "$creds" |
      tr -d '\n' | curl -sS --max-time 15 -o "$out" -w '%{http_code}' \
        -H 'Content-Type: application/x-www-form-urlencoded' --data-binary @- "$url/oauth/token"
  )"
  jq -ec --argjson status "$status" '{status:$status,error:(.error // ""),issued:((.access_token // "")|length>0)}' "$out"
}

v118_oauth_case() {
  local name="$1" mode="$2" port="$3" copy="$4" old="$5" candidate="$6"
  local url="http://127.0.0.1:$port" ops="http://127.0.0.1:$((port+10))"
  local metric=devicechain_usermanagement_oauth_unscoped_client_credentials_total
  local o r oo rr unscoped scoped unbound
  bc_forward "pod/$(jq -er .name <<<"$copy")" "$port" 8080 "$v118_dir/$name-http.log"
  bc_forward "pod/$(jq -er .name <<<"$copy")" "$((port+10))" "$(jq -er '.ports.ops' <<<"$copy")" "$v118_dir/$name-ops.log"
  o="$(v118_meter "$ops" "$metric" 'verdict="would_reject"')"
  r="$(v118_meter "$ops" "$metric" 'verdict="rejected"')"
  unscoped="$(v118_oauth_mint "$url" "$creds" unscoped "$resource")"
  [[ "$name" != old ]] || cp "$v118_private/mint.json" "$v118_private/preissued.json"
  scoped="$(v118_oauth_mint "$url" "$creds" scoped "$resource")"
  unbound="$(v118_oauth_mint "$url" "$creds" unbound "$resource")"
  oo="$(v118_meter "$ops" "$metric" 'verdict="would_reject"')"
  rr="$(v118_meter "$ops" "$metric" 'verdict="rejected"')"
  jq -n --argjson old "$old" --argjson candidate "$candidate" --arg mode "$mode" \
    --argjson unscoped "$unscoped" --argjson scoped "$scoped" --argjson unbound "$unbound" \
    --argjson o "$((oo-o))" --argjson r "$((rr-r))" --argjson placement "$placement" \
    '{old:$old.pod,candidate:$candidate.pod,mode:$mode,
      unscoped:$unscoped,scoped:$scoped,unbound:$unbound,observeDelta:$o,rejectDelta:$r,candidateOnly:$placement}' >"$v118_dir/$name.json"
  v118_green oauth "$v118_dir/$name.json"
}

# Fill the caller's chart array for helm template.
v118_chart_args() {
  local tag tree
  case "$1" in
    old) tag="$baseline_tag"; tree="$baseline_src" ;;
    new) tag="$target_tag"; tree="$repo_root" ;;
    *) return 2 ;;
  esac
  if [[ "$release_target_cli" == 1 ]]; then
    [[ "$tag" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$ ]] || return 2
    chart=("oci://$published_registry/charts/devicechain" --version "${tag#v}")
  else
    chart=("$tree/deploy/helm/devicechain")
  fi
}

v118_oauth_render_guards() {
  local root_key shape values diagnostic
  local -a chart
  v118_chart_args new || fail "cannot select the candidate OAuth chart"
  root_key="$(openssl rand -base64 32)"
  for shape in wrong-area null duplicate; do
    case "$shape" in
      wrong-area) values='functionalAreas: {device-management: {unscopedClientCredentials: enforce}}'
                  diagnostic='functionalAreas.device-management.unscopedClientCredentials' ;;
      null) values='functionalAreas: {user-management: {unscopedClientCredentials: null}}'
            # The published chart refuses null in its values schema, which names the setting by path.
            diagnostic="at '/functionalAreas/user-management/unscopedClientCredentials': got null" ;;
      duplicate) values='functionalAreas: {user-management: {extraEnv: [{name: DC_UNSCOPED_CLIENT_CREDENTIALS, value: enforce}]}}'
                 diagnostic=DC_UNSCOPED_CLIENT_CREDENTIALS ;;
    esac
    printf '%s\n' "$values" >"$v118_private/invalid.yaml"
    if helm template v118-oauth "${chart[@]}" -f "$v118_private/invalid.yaml" \
      --set "instance.config.infrastructure.secrets.rootKey=$root_key" >"$v118_private/invalid-render.yaml" 2>"$v118_dir/$shape.log"; then
      fail "candidate chart accepted invalid OAuth placement: $shape"
    fi
    grep -F "$diagnostic" "$v118_dir/$shape.log" >/dev/null || fail "unrelated OAuth chart error: $shape"
  done

  # An external Secret must carry the name the chart derives from the instance id, and a server-side render reads it
  # live. So the guards run against a disposable instance id in a throwaway namespace, never the live instance's
  # objects: its own root-key Secret, and its own config Secret copied from the live one.
  local gns=dci-v118oauth gcfg=dci-v118oauth-config gsum variant
  local -a ext_render
  k delete namespace "$gns" --ignore-not-found --wait=true >/dev/null
  k create namespace "$gns" >/dev/null
  au_k get secret "dci-$instance-root-key" -o json |
    jq '{apiVersion:"v1",kind:"Secret",type:"Opaque",metadata:{name:"dci-v118oauth-root-key"},data:.data}' |
    k -n "$gns" create -f - >/dev/null
  for variant in ok bad; do
    au_k get secret "dci-$instance-config" -o json |
      jq --arg n "$gcfg" --arg v "$variant" '{apiVersion:"v1",kind:"Secret",type:"Opaque",metadata:{name:$n},
        data:(.data | with_entries(select(.key|test("^instance(-runtime)?$"))) | with_entries(.value |= (@base64d | fromjson |
          (if $v=="bad" then (.infrastructure.tokenAudience |= (del(.unscopedClientCredentials) + {UnscopedClientCredentials:"enforce"})) else . end)
          | tojson | @base64)))}' |
      k -n "$gns" apply -f - >/dev/null
    if [[ "$variant" == ok ]]; then
      gsum="$(k -n "$gns" get secret "$gcfg" -o json | jq -er '.data["instance-runtime"]' | base64 -d | sha256sum | cut -d' ' -f1)"
      ext_render=(helm template v118-oauth "${chart[@]}" --kube-context "$kube_context" --dry-run=server
        --set instance.id=v118oauth --set "instance.existingSecretChecksum=$gsum"
        --set "instance.areaMigrateConfigChecksums.device-management=$gsum"
        --set instance.existingRootKeySecret=dci-v118oauth-root-key --set metrics.natsBrokerHost=dc-nats)
      "${ext_render[@]}" --set "instance.existingSecret=$gcfg" >"$v118_private/observe-external.yaml" 2>"$v118_dir/external-observe.log" ||
        fail "candidate chart refused the legacy observe field on a live external Secret"
    fi
  done
  if "${ext_render[@]}" --set "instance.existingSecret=$gcfg" >"$v118_private/bad-external.yaml" 2>"$v118_dir/external-refusal.log"; then
    fail "candidate chart accepted mixed-case enforce on an external Secret"
  fi
  grep -F "Secret $gns/$gcfg entry instance sets infrastructure.tokenAudience.UnscopedClientCredentials to \"enforce\"" \
    "$v118_dir/external-refusal.log" >/dev/null || fail "unrelated chart error while checking the external Secret"
  # Control: the name the rig used before is refused for its name, not for the field.
  if "${ext_render[@]}" --set instance.existingSecret=v118-oauth-shared >/dev/null 2>"$v118_dir/external-naming.log"; then
    fail "candidate chart accepted an external Secret under the wrong name"
  fi
  grep -F 'instance.existingSecret must be named "dci-v118oauth-config" and is "v118-oauth-shared"' "$v118_dir/external-naming.log" >/dev/null ||
    fail "the wrong external Secret name was refused for another reason"
  k delete namespace "$gns" --wait=false >/dev/null
}

v118_oauth() (
  local v118_dir="$work/v118/oauth" v118_private au_dir bc_pids=()
  local v118_copies=(v118-oauth-old v118-oauth-observe v118-oauth-enforce v118-oauth-bad)
  local v118_secrets=(v118-oauth-shared v118-oauth-bad)
  local live old candidate observed plant root source resource creds placement ready_log name
  local -a chart
  v118_chart_args new || fail "cannot select the candidate OAuth chart"
  mkdir -p "$v118_dir"
  v118_private="$(mktemp -d "$work/v118/private.XXXXXX")"
  trap v118_clean EXIT
  umask 077
  v118_login
  root="$api_scheme://$api_server/api/user-management"
  creds="$v118_private/service-account.json"
  name="v118-oauth-$(openssl rand -hex 4)"
  v118_mutate "$root/graphql" createServiceAccount ServiceAccountCreateRequest \
    "$(jq -n --arg t "$name" '{r:{token:$t,roleTokens:["viewer"]}}')" 'clientId clientSecret' >"$creds"
  live="$(au_k get deployment "$(v118_deployment user-management)" -o json)"
  source="$(v118_config_secret user-management)"
  resource="$(au_k get secret "$source" -o jsonpath='{.data.instance}' | base64 -d |
    jq -er '.infrastructure.tokenAudience.areaBaseUrl | select(length>0)')/device-management"
  v118_secret_copy "$source" v118-oauth-shared '.infrastructure.tokenAudience.unscopedClientCredentials="observe"'
  old="$(v118_copy user-management v118-oauth-old old "$v118_mount_filter" --arg secret v118-oauth-shared)"
  observed="$(v118_copy user-management v118-oauth-observe new "$v118_mount_filter" --arg secret v118-oauth-shared)"
  helm template v118-oauth "${chart[@]}" --set instance.config.infrastructure.secrets.rootKey="$(openssl rand -base64 32)" \
    --set functionalAreas.user-management.unscopedClientCredentials=enforce >"$v118_private/enforce.yaml"
  placement="$(
    awk '
      /^---/ {area=""}
      /devicechain.io\/functional-area:/ {area=$2; gsub(/"/,"",area)}
      /name: DC_UNSCOPED_CLIENT_CREDENTIALS/ {n++; getline; if (area=="user-management" && $0 ~ /"enforce"/) e++}
      END {print (n==1 && e==1 ? "true" : "false")}' "$v118_private/enforce.yaml"
  )"
  [[ "$placement" == true ]] || fail "OAuth chart did not render a single enforce setting"
  candidate="$(v118_copy user-management v118-oauth-enforce new "$v118_mount_filter |
    .spec.template.spec.containers[0].env |= ((. // []) | map(select(.name!=\"DC_UNSCOPED_CLIENT_CREDENTIALS\")) +
      [{name:\"DC_UNSCOPED_CLIENT_CREDENTIALS\",value:\"enforce\"}])" --arg secret v118-oauth-shared)"
  jq -n --argjson old "$old" '{ready:($old.pod.uid|length>0)}' >"$v118_dir/shared-observe.json"
  v118_green oauth-restart "$v118_dir/shared-observe.json"
  v118_oauth_case old observe 19510 "$old" "$old" "$candidate"
  v118_oauth_case candidate-observe observe 19511 "$observed" "$old" "$observed"
  v118_oauth_case candidate-enforce enforce 19512 "$candidate" "$old" "$candidate"
  jq -er '"Authorization: Bearer " + .access_token' "$v118_private/preissued.json" >"$v118_private/preissued.hdr"
  v118_gql "$api_scheme://$api_server/api/device-management/graphql" '{devicesByToken(tokens:[]){token}}' '{}' "$v118_private/preissued.hdr" |
    jq -e '(.errors // []) == [] and (.data.devicesByToken | type == "array")' >/dev/null ||
    fail "the pre-issued token no longer reads its bound resource"

  # Plant enforce in the shared document on an isolated baseline pod.
  plant=v118-oauth-bad
  v118_secret_copy "$source" "$plant" '.infrastructure.tokenAudience |= (del(.unscopedClientCredentials) + {UnscopedClientCredentials:"enforce"})'
  v118_oauth_render_guards
  oldpod_manifest "$live" "$plant" "$(oldpod_image "$(jq -er '.spec.template.spec.containers[0].image' <<<"$live")" "$baseline_tag")" |
    jq --arg secret "$plant" "$v118_mount_filter" | au_k apply -f - >/dev/null
  if oldpod_wait "$plant" 45; then fail "old user-management accepted enforce in the shared document"; fi
  ready_log="$(au_k logs "deployment/$plant" --tail=50)"
  grep -Ei 'unscopedClientCredentials.*(observe|invalid)|(observe|invalid).*unscopedClientCredentials' <<<"$ready_log" \
    >"$v118_dir/shared-enforce.log" || fail "old pod failed for an unrelated reason"
  printf '{"ready":false}\n' >"$v118_dir/shared-enforce.json"
  v118_red oauth-restart "$v118_dir/shared-enforce.json" OAUTH_SHARED_RESTART

  au_k set env deployment/v118-oauth-enforce DC_UNSCOPED_CLIENT_CREDENTIALS=observe >/dev/null
  oldpod_wait v118-oauth-enforce 300
  candidate="$(v118_pod "$oldpod_label=v118-oauth-enforce" user-management new)"
  v118_oauth_case restored observe 19513 "$candidate" "$old" "$candidate"
  jq '.mode="enforce"' "$v118_dir/restored.json" >"$v118_dir/disabled-enforcement.json"
  v118_red oauth "$v118_dir/disabled-enforcement.json" OAUTH_ENFORCE
)


v118_scale() {
  local deploy="$1" selector="$2" replicas="$3"
  au_k scale deployment "$deploy" --replicas="$replicas" >/dev/null
  if (( replicas > 0 )); then
    oldpod_wait "$deploy" 300 || fail "$deploy did not come back"
  else
    local deadline=$((SECONDS+120)) pods
    while :; do
      pods="$(au_k get pods -l "$selector" -o name)" || fail "could not read pod inventory for $deploy"
      [[ -n "$pods" ]] || break
      (( SECONDS < deadline )) || fail "$deploy still has pods (including terminating ones)"
      sleep 2
    done
  fi
}

v118_state_sample() {
  bc_sql "WITH s AS (SELECT * FROM \"device-state\".device_states WHERE tenant_id='$tenant' AND device_token='$device')
    SELECT json_build_object(
      'live',(SELECT count(*) FROM s WHERE deleted_at IS NULL),
      'hidden',(SELECT count(*) FROM s WHERE deleted_at IS NOT NULL),
      'pending',(SELECT count(*) FROM \"device-state\".pending_ownerships WHERE tenant_id='$tenant' AND device_token='$device'),
      'incarnation',coalesce((SELECT incarnation FROM s WHERE deleted_at IS NULL),0),
      'owners',coalesce((SELECT array_to_json(scope_anchors) FROM s WHERE deleted_at IS NULL),'[]'::json),
      'reading',coalesce((SELECT trim_scale(value)::text FROM \"device-state\".latest_measurements
        WHERE tenant_id='$tenant' AND device_token='$device' AND name='v118-reading' AND deleted_at IS NULL),'')
    )"
}

v118_scoped_reader() {
  local anchor="$1" hdr="$2" account creds="$v118_private/reader.json"
  account="v118-read-$(openssl rand -hex 4)"
  v118_mutate "$api_scheme://$api_server/api/user-management/graphql" createServiceAccount ServiceAccountCreateRequest \
    "$(jq -n --arg t "$account" --arg a "$anchor" '{r:{token:$t,roleTokens:["viewer"],scope:[{kind:"CUSTOMER",token:$a}]}}')" \
    'clientId clientSecret' >"$creds"
  v118_oauth_mint "$oauth_url" "$creds" unbound "" | jq -e '.status==200 and .issued' >/dev/null
  jq -er '"Authorization: Bearer " + .access_token' "$v118_private/mint.json" >"$hdr"
}

v118_visibility() {
  v118_gql "$1" 'query($t:String!){latestMeasurements(deviceToken:$t){name value}}' \
    "$(jq -n --arg t "$device" '{t:$t}')" "$2" |
    tee "${v118_dir:?}/last-visibility-body.txt" |
    jq -er 'select((.errors // [])==[] and (.data.latestMeasurements|type=="array")) |
      any(.data.latestMeasurements[]; .name=="v118-reading" and .value==731.25) | tostring'
}

v118_state_evidence() {
  jq -n --argjson fact "$fact" --argjson report "$report" --argjson inc "$inc" --arg owner "customer:$customer" \
    --argjson before "$before" --argjson first "$first" --argjson settled "$1" \
    --argjson old "$old_visible" --argjson new "$new_visible" --argjson iso "$isolated" \
    '{fact:$fact.pod,report:$report.pod,incarnation:$inc,newOwner:$owner,before:$before,first:$first,settled:$settled,
      oldVisible:$old,newVisible:$new,isolated:$iso}'
}

v118_owner_order() {
  local order="$1" fact_copy="$2" report_copy="$3" fact report device inc before first final vars at deadline
  local old_visible new_visible isolated candidate state_url=http://127.0.0.1:19540/graphql state_pf
  local fact_version=old report_version=new
  if [[ "$order" == rc-first ]]; then fact_version=new; report_version=old; fi
  device="$(jq -er '(.devices[0] | if type=="string" then . else .token end) | select(test("^[a-zA-Z0-9_-]+$"))' "$v118_dir/$order-fixture.json")"
  inc="$(bc_sql "SELECT id FROM \"device-management\".devices WHERE tenant_id='$tenant' AND token='$device' AND deleted_at IS NULL")"
  [[ "$inc" =~ ^[1-9][0-9]*$ ]] || fail "cannot identify $device"
  v118_scale "$report_copy" "$oldpod_label=$report_copy" 0
  v118_scale "$fact_copy" "$oldpod_label=$fact_copy" 1
  fact="$(v118_pod "$oldpod_label=$fact_copy" device-state "$fact_version")"
  vars="$(jq -n --arg d "$device" --arg c "$former" --arg t "$relationship" \
    '{r:{token:($d+"-former"),sourceType:"device",source:$d,targetType:"customer",target:$c,relationshipType:$t}}')"
  v118_mutate "$dm" createEntityRelationship EntityRelationshipCreateRequest "$vars" >/dev/null
  at="$(bc_sql "SELECT to_char(clock_timestamp() AT TIME ZONE 'UTC','YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"')")"
  v118_gql "$dm" 'mutation($t:String!){removeEntityRelationship(token:$t)}' \
    "$(jq -n --arg t "$device-former" '{t:$t}')" |
    jq -e '(.errors // [])==[] and .data.removeEntityRelationship==true' >/dev/null ||
    fail "the former owner relationship was not removed"
  vars="$(jq -n --arg d "$device" --arg c "$customer" --arg t "$relationship" \
    '{r:{token:$d,sourceType:"device",source:$d,targetType:"customer",target:$c,relationshipType:$t}}')"
  v118_mutate "$dm" createEntityRelationship EntityRelationshipCreateRequest "$vars" >/dev/null
  deadline=$((SECONDS+120))
  while ! au_k logs "$(jq -er .name <<<"$fact")" |
    jq -Rse --arg device "$device" --arg owner "customer:$customer" 'split("\n") |
      any(try (fromjson | .device==$device and .anchors==[$owner] and .message=="Device ownership-changed fact handled") catch false)' >/dev/null; do
    (( SECONDS < deadline )) || fail "no ownership fact handled on $fact_copy for $device"
    sleep 2
  done
  before="$(v118_state_sample)"
  if [[ "$order" == rc-first ]]; then
    jq -e '.live==0 and .hidden==0 and .pending==1' <<<"$before" >/dev/null ||
      fail "RC fact did not stage ownership ahead of the first report"
  else
    jq -e '.live==0 and .hidden==0 and .pending==0' <<<"$before" >/dev/null ||
      fail "baseline unexpectedly staged a live row or retained the fact"
  fi

  # A stale incarnation and a same-token fact under another tenant must
  # never acquire this tenant's first projection.
  bc_sql "INSERT INTO \"device-state\".pending_ownerships
    (tenant_id,device_token,incarnation,scope_anchors,scope_anchors_at)
    VALUES ('$tenant','$device',$inc+1000000000,ARRAY['customer:stale'],clock_timestamp()+interval '1 day'),
           ('$tenant-sentinel','$device',$inc,ARRAY['customer:foreign'],clock_timestamp()+interval '1 day');" >/dev/null
  v118_scale "$fact_copy" "$oldpod_label=$fact_copy" 0
  v118_scale "$report_copy" "$oldpod_label=$report_copy" 1
  report="$(v118_pod "$oldpod_label=$report_copy" device-state "$report_version")"
  # The historical report is held until the other version is the sole
  # consumer. Its event timestamp and old anchor are retained on replay.
  V118_NATS_USER="$bc_nats_user" V118_NATS_PASSWORD="$bc_nats_pass" \
    jq -n --arg url "nats://127.0.0.1:$bc_port_nats" --arg instance "$bc_instance_id" --arg tenant "$tenant" \
      --arg device "$device" --argjson inc "$inc" --arg at "$at" --arg owner "$former" \
      --arg ca "$v118_ca" --arg server "$v118_server" \
      '{url:$url,user:env.V118_NATS_USER,password:env.V118_NATS_PASSWORD,instance:$instance,tenant:$tenant,
        device:$device,incarnation:$inc,at:$at,oldOwner:$owner,ca:$ca,serverName:$server}' |
    "$work/bin/v118rig" report
  deadline=$((SECONDS+90))
  while :; do
    first="$(v118_state_sample)"
    [[ "$(jq -r .reading <<<"$first")" == 731.25 ]] && break
    (( SECONDS < deadline )) || fail "first measurement never became live on $report_copy: $first"
    sleep 2
  done
  printf '%s\n' "$first" >"$v118_dir/$order-first.json"
  bc_forward "pod/$(jq -er .name <<<"$report")" 19539 8080 "$v118_dir/$order-first-view.log"
  state_pf="${bc_pids[-1]}"
  jq -n --argjson old "$(v118_visibility http://127.0.0.1:19539/graphql "$v118_private/former.hdr")" \
    --argjson new "$(v118_visibility http://127.0.0.1:19539/graphql "$v118_private/current.hdr")" \
    '{oldVisible:$old,newVisible:$new}' >"$v118_dir/$order-first-visibility.json"
  kill "$state_pf"; wait "$state_pf" 2>/dev/null || true
  unset 'bc_pids[-1]'

  if [[ "$order" == rc-first ]]; then v118_scale "$fact_copy" "$oldpod_label=$fact_copy" 1; fi
  deadline=$((SECONDS+660))
  while :; do
    final="$(v118_state_sample)"
    jq -e --arg owner "customer:$customer" '.pending==0 and .owners==[$owner]' <<<"$final" >/dev/null && break
    (( SECONDS < deadline )) || fail "ownership still unsettled after one sweep interval: $final"
    sleep 3
  done
  # The settle wait can run a sweep interval, so the readers' access tokens (15 min) may be spent: mint them again.
  v118_scoped_reader "$former" "$v118_private/former.hdr"
  v118_scoped_reader "$customer" "$v118_private/current.hdr"
  candidate="$(v118_pod "$oldpod_label=v118-state-rc" device-state new)"
  bc_forward "pod/$(jq -er .name <<<"$candidate")" 19540 8080 "$v118_dir/$order-view.log"
  state_pf="${bc_pids[-1]}"
  old_visible="$(v118_visibility "$state_url" "$v118_private/former.hdr")"
  new_visible="$(v118_visibility "$state_url" "$v118_private/current.hdr")"
  isolated="$(bc_sql "SELECT CASE WHEN count(*)=1 AND min(scope_anchors[1])='customer:foreign' THEN 'true' ELSE 'false' END
    FROM \"device-state\".pending_ownerships WHERE tenant_id='$tenant-sentinel' AND device_token='$device' AND incarnation=$inc")"
  v118_state_evidence "$final" >"$v118_dir/$order.json"
  v118_green "$order" "$v118_dir/$order.json"

  if [[ "$order" == rc-first ]]; then
    # Recreate the old broken staging shape in a transaction on the disposable
    # line and sample what the old upsert would see at its unique key.
    local expected
    expected="$(bc_sql "BEGIN;
      UPDATE \"device-state\".device_states SET deleted_at=clock_timestamp()
        WHERE tenant_id='$tenant' AND device_token='$device';
      SELECT count(*) FROM \"device-state\".device_states WHERE tenant_id='$tenant' AND device_token='$device' AND deleted_at IS NOT NULL;
      ROLLBACK;")"
    jq --argjson hidden "$expected" '.before.hidden=$hidden' "$v118_dir/$order.json" >"$v118_dir/$order-plant.json"
    v118_red "$order" "$v118_dir/$order-plant.json" OWNERSHIP_BEFORE_REPORT
  else
    # Reintroduce the effect of a missing sweep on the same tenant row.
    local planted
    planted="$(bc_sql "BEGIN;
      UPDATE \"device-state\".device_states SET scope_anchors=ARRAY['customer:$former'] WHERE tenant_id='$tenant' AND device_token='$device';
      SELECT json_build_object('live',1,'hidden',0,'pending',0,'incarnation',incarnation,'owners',scope_anchors,'reading','731.25')
        FROM \"device-state\".device_states WHERE tenant_id='$tenant' AND device_token='$device';
      ROLLBACK;")"
    v118_state_evidence "$planted" >"$v118_dir/$order-plant.json"
    v118_red "$order" "$v118_dir/$order-plant.json" OWNERSHIP_SWEEP
  fi
  jq --argjson observed "$(v118_visibility "$state_url" "$v118_private/auth.hdr")" '.oldVisible=$observed' \
    "$v118_dir/$order.json" >"$v118_dir/$order-scope-plant.json"
  v118_red "$order" "$v118_dir/$order-scope-plant.json" OWNERSHIP_VISIBILITY
  kill "$state_pf"; wait "$state_pf" 2>/dev/null || true
  unset 'bc_pids[-1]'
  bc_sql "DELETE FROM \"device-state\".pending_ownerships WHERE tenant_id='$tenant-sentinel' AND device_token='$device' AND incarnation=$inc" >/dev/null
}

v118_ownership() (
  local v118_dir="$work/v118/ownership" bc_dir="$work/v118/ownership" v118_private au_dir bc_pids=()
  local v118_copies=(v118-state-old v118-state-rc) v118_secrets=(v118-state-debug)
  local v118_restore_deploy v118_restore_count v118_ca="" v118_server="" dm prefix tenant customer former relationship customer_type oauth_url identity
  local bc_pg rdb_db bc_tenant bc_instance_id bc_nats_user bc_nats_pass bc_nats_tls=() order
  mkdir -p "$v118_dir"
  v118_private="$(mktemp -d "$work/v118/private.XXXXXX")"
  trap v118_clean EXIT
  v118_login
  dm="$api_scheme://$api_server/api/device-management/graphql"
  tenant="$(jq -er '.tenant | select(test("^[A-Za-z0-9_-]+$"))' "$receipt")"
  bc_tenant="$tenant" # bc_nats_setup names it in its note; unset under set -u
  customer="$(jq -er '.entities[] | select(.name=="customer") | .token | select(test("^[A-Za-z0-9_-]+$"))' "$receipt")"
  former="v118-former-$(openssl rand -hex 4)"
  relationship="v118-owner-$(openssl rand -hex 4)"
  customer_type="$(jq -er '.entities[] | select(.name=="customer-type") | .token' "$receipt")"
  v118_mutate "$dm" createCustomer CustomerCreateRequest \
    "$(jq -n --arg t "$former" --arg c "$customer_type" '{r:{token:$t,name:$t,customerTypeToken:$c}}')" >/dev/null
  identity="$(v118_live user-management)"
  bc_forward "pod/$(jq -er .name <<<"$identity")" 19541 8080 "$v118_dir/identity-forward.log"
  oauth_url=http://127.0.0.1:19541
  v118_scoped_reader "$former" "$v118_private/former.hdr"
  v118_scoped_reader "$customer" "$v118_private/current.hdr"
  v118_mutate "$dm" createEntityRelationshipType EntityRelationshipTypeCreateRequest \
    "$(jq -n --arg t "$relationship" '{r:{token:$t,name:$t,tracked:true}}')" >/dev/null
  for order in rc-first old-first; do
    prefix="v118-$(openssl rand -hex 4)"
    "$apiprobe" bulkchange seed --server "$api_server" --scheme "$api_scheme" --receipt "$receipt" \
      --url "$dm" --out "$v118_dir/$order-fixture.json" --count 1 --prefix "$prefix"
  done
  bc_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$bc_pg" device_states)"
  bc_nats_setup device-management
  if (("${#bc_nats_tls[@]}")); then v118_ca="${bc_nats_tls[1]}"; v118_server="${bc_nats_tls[3]}"; fi
  v118_restore_deploy="$(v118_deployment device-state)"
  v118_restore_count="$(au_k get deployment "$v118_restore_deploy" -o jsonpath='{.spec.replicas}')"
  v118_secret_copy "$(v118_config_secret device-state)" v118-state-debug '.infrastructure.logging.level="debug"'
  v118_copy device-state v118-state-old old "$v118_mount_filter" --arg secret v118-state-debug >"$v118_dir/old-pod.json"
  v118_copy device-state v118-state-rc new "$v118_mount_filter" --arg secret v118-state-debug >"$v118_dir/rc-pod.json"
  v118_scale "$v118_restore_deploy" "devicechain.io/functional-area=device-state,!$oldpod_label" 0
  v118_owner_order rc-first v118-state-rc v118-state-old
  v118_owner_order old-first v118-state-old v118-state-rc
  v118_scale "$v118_restore_deploy" "devicechain.io/functional-area=device-state,!$oldpod_label" "$v118_restore_count"
  v118_restore_deploy=""
)


v118_kept_secret() {
  local ns="$1" name="$2" json digest
  json="$(k -n "$ns" get secret "$name" --ignore-not-found -o json)"
  if [[ -z "$json" ]]; then printf '{}\n'; return; fi
  digest="$(jq -cS '.data' <<<"$json" | sha256sum | cut -d' ' -f1)"
  jq -c --arg digest "$digest" '{uid:.metadata.uid,digest:$digest}' <<<"$json"
}

# Keep the chart-owned deletion test isolated from the instance. The fixture
# release installs the exact Secret manifests rendered by the v1.17 chart;
# its next revision has the entries removed, as the v1.18 chart requires.
v118_keep_case() (
  local mode="$1" ns="v118-keep-$1" d="$work/v118/keep" private runtime migrate before after s
  local -a chart
  local khelm=(helm --kube-context "$kube_context" -n "$ns")
  mkdir -p "$d"
  private="$(mktemp -d "$d/chart.XXXXXX")"
  trap 'k delete namespace "$ns" --ignore-not-found --wait=false >/dev/null; rm -rf "$private"' EXIT
  v118_chart_args new || fail "cannot select the candidate keep chart"
  runtime=dci-v118-keep-config-automation
  migrate="$runtime-migrate"
  cat >"$private/values.yaml" <<YAML
instance:
  id: v118-keep
  config:
    infrastructure:
      secrets:
        rootKey: "$(openssl rand -base64 32)"
      nats: {auth: {user: broker-user}}
  areaDatabaseSecrets: {automation: dci-v118-keep-db-automation}
metrics: {natsBrokerHost: dc-nats}
enabledFunctionalAreas: [user-management, device-management, automation]
extraSecrets:
  - name: $runtime
    stringData:
      instance: runtime-fixture
  - name: $migrate
    stringData:
      instance: migrate-fixture
YAML
  if helm template probe "${chart[@]}" -f "$private/values.yaml" >"$private/candidate.yaml" 2>"$d/$mode-refusal.log"; then
    fail "v1.18 chart accepted reserved automation names in extraSecrets"
  fi
  grep -F 'extraSecrets cannot write the reserved Secret' "$d/$mode-refusal.log" | grep -F "$runtime" >/dev/null ||
    fail "v1.18 chart refused the fixture for an unrelated reason"
  mkdir -p "$private/mini/templates"
  v118_chart_args old || fail "cannot select the baseline keep chart"
  helm template probe "${chart[@]}" -f "$private/values.yaml" --show-only templates/extra-secrets.yaml |
    sed "s/namespace: dci-v118-keep$/namespace: $ns/" >"$private/mini/templates/secrets.yaml"
  printf 'apiVersion: v2\nname: v118-keep\nversion: 0.1.0\n' >"$private/mini/Chart.yaml"
  "${khelm[@]}" install handoff "$private/mini" --create-namespace >/dev/null
  before="$(jq -n --argjson r "$(v118_kept_secret "$ns" "$runtime")" \
    --argjson m "$(v118_kept_secret "$ns" "$migrate")" '{runtime:$r,migrate:$m}')"
  jq -e '.runtime.uid!="" and .runtime.uid!=null and .migrate.uid!="" and .migrate.uid!=null' <<<"$before" >/dev/null ||
    fail "baseline Helm fixture did not create both reserved Secrets"
  for s in "$runtime" "$migrate"; do
    if [[ ( "$mode" != plant-runtime || "$s" != "$runtime" ) && ( "$mode" != plant-migrate || "$s" != "$migrate" ) ]]; then
      k -n "$ns" annotate secret "$s" helm.sh/resource-policy=keep >/dev/null
    fi
  done
  # The new revision still owns a resource in the namespace.
  cat >"$private/mini/templates/secrets.yaml" <<'YAML'
apiVersion: v1
kind: ConfigMap
metadata:
  name: handoff-complete
YAML
  "${khelm[@]}" upgrade handoff "$private/mini" >/dev/null
  after="$(jq -n --argjson r "$(v118_kept_secret "$ns" "$runtime")" \
    --argjson m "$(v118_kept_secret "$ns" "$migrate")" '{runtime:$r,migrate:$m}')"
  jq -n --argjson b "$before" --argjson a "$after" '{before:$b,after:$a}' >"$d/$mode.json"
  if [[ "$mode" == clean ]]; then
    v118_green keep "$d/$mode.json"
  else
    jq -e --arg dropped "${mode#plant-}" '. as $e | $e.after[$dropped]=={} and
      all(["runtime","migrate"][]; .==$dropped or $e.before[.]==$e.after[.])' "$d/$mode.json" >/dev/null ||
      fail "Helm control did not remove exactly the unannotated Secret"
    v118_red keep "$d/$mode.json" AUTOMATION_SECRET_KEEP
  fi
)

v118_keep() {
  extract_baseline
  v118_keep_case clean
  v118_keep_case plant-runtime
  v118_keep_case plant-migrate
}


v118_command_clean() {
  v118_clean
  au_k delete configmap v118-evidence-proxy --ignore-not-found >/dev/null || true
}

v118_command_pair() (
  local caller="$1" reader="$2" mode="$3" name="v118-cmd-$1-$2-$3" device type copy selected
  local before after enqueue refresh deadline logs file vars
  local port=19520
  local -a bc_pids=()
  local bc_hold_app=v118-command-reader
  trap 'bc_release_hold "$bc_pg" || true; for pid in "${bc_pids[@]}"; do kill "$pid" 2>/dev/null || true; done' EXIT
  selected="$new_reader"
  [[ "$reader" != old ]] || selected="$old_reader"
  device="$name-$(openssl rand -hex 3)"
  type="$(jq -er 'first(.entities[]|select(.name=="device-type")|.token)' "$receipt")"
  v118_mutate "$dm" createDevice DeviceCreateRequest \
    "$(jq -n --arg t "$device" --arg d "$type" '{r:{token:$t,deviceTypeToken:$d}}')" >/dev/null
  v118_secret_copy "$(v118_config_secret command-delivery)" "$name" \
    '.infrastructure.deviceManagement |= (.hostname="127.0.0.1" | .port=18081)'
  copy="$(v118_copy command-delivery "$name" "$caller" "$v118_mount_filter"'
    | .spec.template.spec.volumes += [{name:"v118-proxy",configMap:{name:"v118-evidence-proxy"}}]
    | .spec.template.spec.containers += [{name:"v118-proxy",image:$image,
       command:["python","/rig/proxy.py"],securityContext:(.spec.template.spec.containers[0].securityContext // {}),
       env:[{name:"V118_READER",value:$reader},{name:"V118_DEVICE",value:$device},{name:"V118_DROP",value:$drop}],
       volumeMounts:[{name:"v118-proxy",mountPath:"/rig",readOnly:true}]}]' \
    --arg secret "$name" --arg image "${DC_V118_PROXY_IMAGE:-python:3.12-alpine}" \
    --arg reader "$(jq -er .ip <<<"$selected")" --arg device "$device" --arg drop "$([[ "$mode" == plant ]] && echo 1 || echo 0)")"
  bc_forward "pod/$(jq -er .name <<<"$copy")" "$port" 8080 "$v118_dir/$name-http.log"
  kubectl --context "$kube_context" -n dc-system exec -i "$bc_pg" -- env PGAPPNAME="$bc_hold_app" \
    psql -U postgres -d "$rdb_db" -v ON_ERROR_STOP=1 -Atq \
    -c 'BEGIN; LOCK TABLE "device-management".control_claim_heads IN ACCESS EXCLUSIVE MODE' -c 'SELECT pg_sleep(45)' \
    >"$v118_dir/$name-reader-lock.log" 2>&1 &
  bc_pids+=("$!")
  deadline=$((SECONDS+15))
  until bc_hold_held; do
    (( SECONDS < deadline )) || fail "command evidence reader lock was not acquired"
    sleep 1
  done
  before="$(v118_meter "$dm_ops" dc_command_evidence_slot_total 'outcome="waited"')"
  vars="$(jq -n --arg t "$device" '{r:{token:$t,deviceToken:$t,name:"reboot",payload:"{\"delaySeconds\":5}"}}')"
  v118_mutate "http://127.0.0.1:$port/graphql" createCommand CommandCreateRequest \
    "$vars" 'command{token} rejection{code}' |
    jq -e --arg d "$device" '.command.token==$d and .rejection==null' >/dev/null ||
    fail "command enqueue failed for $caller → $reader"
  after="$(v118_meter "$dm_ops" dc_command_evidence_slot_total 'outcome="waited"')"
  bc_release_hold "$bc_pg" || fail "could not release command evidence reader lock"
  deadline=$((SECONDS+90))
  file="$v118_dir/$name.json"
  while :; do
    logs="$(au_k logs "$(jq -er .name <<<"$copy")" -c v118-proxy)"
    enqueue="$(jq -cs '[.[]|select(.phase=="enqueue" and .status==200 and .answered)|.wait]' <<<"$logs")"
    refresh="$(jq -cs '[.[]|select(.phase=="refresh" and .status==200 and .answered)|.wait]' <<<"$logs")"
    jq -e 'length>0' <<<"$refresh" >/dev/null && break
    (( SECONDS < deadline )) || fail "no dispatch refresh for $device via $caller → $reader"
    sleep 2
  done
  printf '%s\n' "$logs" >"$v118_dir/$name.jsonl"
  jq -es '[.[]|select(.phase=="refresh" and .status==200 and .answered)|.ms] | length>0 and all(.>=0 and .<=350)' \
    "$v118_dir/$name.jsonl" >/dev/null || fail "dispatch evidence reader missed the 350ms rehearsal bound"
  jq -n --argjson oldCaller "$old_caller" --argjson newCaller "$new_caller" \
    --argjson oldReader "$old_reader" --argjson newReader "$new_reader" \
    --arg caller "$caller" --arg reader "$reader" --argjson copy "$copy" \
    --argjson enqueue "$enqueue" --argjson refresh "$refresh" --argjson delta "$((after-before))" \
    '{oldCaller:(if $caller=="old" then $copy.pod else $oldCaller.pod end),
      newCaller:(if $caller=="new" then $copy.pod else $newCaller.pod end),
      oldReader:$oldReader.pod,newReader:$newReader.pod,caller:$caller,reader:$reader,
      enqueued:true,enqueue:$enqueue,refresh:$refresh,readerWaitDelta:$delta}' >"$file"
  if [[ "$mode" == plant ]]; then
    v118_red command "$file" EVIDENCE_ENQUEUE_HEADER
  else
    v118_green command "$file"
  fi
  local pid
  for pid in "${bc_pids[@]}"; do kill "$pid" 2>/dev/null || true; wait "$pid" 2>/dev/null || true; done
  au_k delete deployment "$name" --cascade=foreground --timeout=120s >/dev/null
)

v118_commands() (
  local v118_dir="$work/v118/command" v118_private au_dir bc_pids=() v118_restore_deploy v118_restore_count
  local v118_copies=(v118-evidence-old-dm v118-evidence-old-cd)
  local v118_secrets=()
  local old_reader new_reader old_caller new_caller caller reader dm bc_pg rdb_db dm_ops=http://127.0.0.1:19522
  local name
  for name in old-old-clean old-new-clean new-old-clean new-new-clean new-new-plant; do
    v118_copies+=("v118-cmd-$name")
    v118_secrets+=("v118-cmd-$name")
  done
  mkdir -p "$v118_dir"
  v118_private="$(mktemp -d "$work/v118/private.XXXXXX")"
  trap v118_command_clean EXIT
  v118_login
  dm="$api_scheme://$api_server/api/device-management/graphql"
  bc_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$bc_pg" control_claim_heads)"
  au_k create configmap v118-evidence-proxy --from-file="proxy.py=$repo_root/hack/lib/upgrade-v118-evidence-proxy.py" >/dev/null
  old_reader="$(v118_copy device-management v118-evidence-old-dm old .)"
  new_reader="$(v118_live device-management)"
  old_caller="$(v118_copy command-delivery v118-evidence-old-cd old .)"
  new_caller="$(v118_live command-delivery)"
  # Ensure the command's dispatch refresh runs on the caller under measurement.
  au_k delete deployment v118-evidence-old-cd --cascade=foreground --timeout=120s >/dev/null
  v118_restore_deploy="$(v118_deployment command-delivery)"
  v118_restore_count="$(au_k get deployment "$v118_restore_deploy" -o jsonpath='{.spec.replicas}')"
  v118_scale "$v118_restore_deploy" "devicechain.io/functional-area=command-delivery,!$oldpod_label" 0
  for reader in old new; do
    local selected="$new_reader" ops_pid
    [[ "$reader" != old ]] || selected="$old_reader"
    bc_forward "pod/$(jq -er .name <<<"$selected")" 19522 "$(jq -er '.ports.ops' <<<"$selected")" "$v118_dir/reader-$reader.log"
    ops_pid="${bc_pids[-1]}"
    for caller in old new; do v118_command_pair "$caller" "$reader" clean; done
    if [[ "$reader" == new ]]; then v118_command_pair new new plant; fi
    kill "$ops_pid"; wait "$ops_pid" 2>/dev/null || true
    unset 'bc_pids[-1]'
  done
  v118_scale "$v118_restore_deploy" "devicechain.io/functional-area=command-delivery,!$oldpod_label" "$v118_restore_count"
  v118_restore_deploy=""
)


v118_fleet_setup() {
  v118_private="$(mktemp -d "$work/v118/private.XXXXXX")"
  v118_login
  bc_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$bc_pg" fleet_operation_lines)"
  bc_tenant="$(jq -er '.tenant | select(test("^[a-zA-Z0-9_-]+$"))' "$receipt")"
  bc_prefix="$bc_tenant"
}

v118_fleet_caps() {
  v118_gql "$1" '{bulkChangeSnapshotCapabilities{startActivated contractVersion driverProtocol supportedKinds}}' '{}' |
    jq -ec 'select((.errors // [])==[]) | .data.bulkChangeSnapshotCapabilities |
      select(.contractVersion==2 and .driverProtocol==2 and (.supportedKinds|index("config.set")))'
}

v118_fleet_activation() {
  local url="$1" want="$2" got deadline=$((SECONDS+180))
  while :; do
    got="$(v118_fleet_caps "$url")"
    jq -e --argjson want "$want" '.startActivated==$want' <<<"$got" >/dev/null && return 0
    (( SECONDS < deadline )) || fail "fleet activation failed to become $want at $url"
    sleep 3
  done
}

v118_fleet_request() {
  jq -n --arg t "$1" --arg snap "$snapshot" --arg key "$key" --argjson rate "$2" '
    {r:{token:$t,name:$t,kind:"config.set",snapshotToken:$snap,deviceTokens:[],
        configSet:{key:$key,value:$t,valueType:"STRING"},
        safety:{maxPostsPerSecond:$rate,settleDeadlineSeconds:3600}}}'
}

v118_fleet_status() {
  v118_gql "$1" 'query($t:String!){bulkChange(token:$t){token dispatch evidence contractDigest targetCount progress{planned posted}}}' \
    "$(jq -n --arg t "$2" '{t:$t}')" |
    jq -ec 'select((.errors // [])==[]) | .data.bulkChange | select(.token!="" and .targetCount>0)'
}

v118_fleet_wait() {
  local url="$1" t="$2" field="$3" deadline=$((SECONDS+360)) got
  while :; do
    # A status read can fail for a moment while a writer restarts: keep reading until the deadline.
    got="$(v118_fleet_status "$url" "$t")" || got=""
    jq -e "$field" <<<"$got" >/dev/null 2>&1 && { printf '%s\n' "$got"; return 0; }
    (( SECONDS < deadline )) || fail "$t did not reach $field: $got"
    sleep 2
  done
}

# v118_fleet_call <out> <url> <doc> <vars>: one guarded bulk-change mutation made after a rollout or an env change.
# It retries ONLY the exact transient refusals of that window (no data, one error: BULK_CHANGES_NOT_ACTIVATED with
# "snapshot writers have not converged", or OPERATION_NEWER_THAN_SERVER), at most 180 s, keeps every raw answer in
# <out>-attempts.jsonl, the final one in <out>, and the wait in <out>.wait-seconds. Any other answer fails at once.
# The deliberate refusal checks (mixed resume, early create) must not use it.
v118_fleet_call() {
  local out="$1" url="$2" doc="$3" vars="$4" start=$SECONDS resp
  while :; do
    resp="$(v118_gql "$url" "$doc" "$vars")" || resp=""
    printf '%s\n' "$resp" >>"${out%.json}-attempts.jsonl"
    printf '%s\n' "$resp" >"$out"
    if jq -e '(.errors // [])==[] and .data != null' <<<"$resp" >/dev/null 2>&1; then
      printf '%s\n' "$((SECONDS - start))" >"$out.wait-seconds"
      return 0
    fi
    jq -e '.data==null and (.errors|length)==1 and
      ((.errors[0].extensions.code=="BULK_CHANGES_NOT_ACTIVATED" and .errors[0].message=="snapshot writers have not converged")
       or .errors[0].extensions.code=="OPERATION_NEWER_THAN_SERVER")' <<<"$resp" >/dev/null 2>&1 ||
      fail "guarded call refused (raw answer in $out): $(head -c 400 <<<"$resp")"
    (( SECONDS - start < 180 )) || fail "guarded call still refused after 180 s (raw answers in ${out%.json}-attempts.jsonl)"
    sleep 2
  done
}

v118_fleet_transition() {
  local url="$1" verb="$2" token="$3" digest="$4" raw="$v118_dir/$2-${3##*-}-raw.json"
  v118_fleet_call "$raw" "$url" "mutation(\$t:String!,\$d:String!){change:$verb(token:\$t,contractDigest:\$d){token dispatch}}" \
    "$(jq -n --arg t "$token" --arg d "$digest" '{t:$t,d:$d}')"
  jq -ec --arg t "$token" 'select((.errors // [])==[]) | .data.change | select(.token==$t)' "$raw"
}

# The independent projection comes from the journal's line states. Compare
# each of the eleven buckets per wave and operation in one MVCC snapshot.
v118_fleet_accounting() {
  local t="$1" mode="$2" plant="${3:-clean}" cols expr sum buckets stripe_src
  cols='planned,posted,refused,skipped,cancelled,dispatching,posting_unknown,post_time_refusals,awaiting_evidence,failures,ambiguities'
  expr="count(*) FILTER (WHERE posting='PLANNED') AS planned,
    count(*) FILTER (WHERE posting='POSTED') AS posted,
    count(*) FILTER (WHERE posting='REFUSED') AS refused,
    count(*) FILTER (WHERE posting='SKIPPED') AS skipped,
    count(*) FILTER (WHERE posting='CANCELLED') AS cancelled,
    count(*) FILTER (WHERE posting='DISPATCHING') AS dispatching,
    count(*) FILTER (WHERE posting='POSTING_UNKNOWN') AS posting_unknown,
    count(*) FILTER (WHERE posting='REFUSED' AND NOT refused_at_plan) AS post_time_refusals,
    count(*) FILTER (WHERE posting='POSTED' AND settlement IS NULL AND code<>'TARGET_ERASED') AS awaiting_evidence,
    count(*) FILTER (WHERE (posting='POSTED' AND settlement='FAILED') OR (posting='REFUSED' AND NOT refused_at_plan)) AS failures,
    count(*) FILTER (WHERE posting='POSTED' AND settlement='AMBIGUOUS' AND code<>'TARGET_ERASED') AS ambiguities"
  stripe_src='SELECT s.* FROM fleet_operation_stripes s JOIN o ON s.operation_id=o.id AND s.tenant_id=o.tenant_id'
  sum="$(sed 's/[^,]*/sum(&) AS &/g' <<<"$cols")"
  if [[ "$mode" == striped ]]; then
    [[ "$plant" == clean ]] || stripe_src+=" WHERE NOT (s.wave_no=-1 AND s.stripe=0)"
    buckets="SELECT wave_no,$sum FROM stripes GROUP BY wave_no"
  else
    buckets="SELECT -1 AS wave_no,$cols FROM fleet_operation_counters JOIN o USING (tenant_id) WHERE operation_id=o.id
      UNION ALL SELECT wave_no,$cols FROM fleet_operation_waves JOIN o USING (tenant_id) WHERE operation_id=o.id"
  fi
  local edit=""
  if [[ "$mode" == legacy && "$plant" == plant ]]; then
    edit="jsonb_set((SELECT jsonb_object_agg(wave_no,jsonb_build_array($cols)) FROM counters),'{-1,1}',to_jsonb(o.target_count-1))"
  else
    edit="(SELECT jsonb_object_agg(wave_no,jsonb_build_array($cols)) FROM counters)"
  fi
  bc_sql "SET search_path TO \"device-management\";
    WITH o AS (SELECT id,tenant_id,contract_digest,dispatch,evidence,target_count FROM fleet_operations
               WHERE tenant_id='$bc_tenant' AND token='$t' AND target_kind='SNAPSHOT'),
      stripes AS ($stripe_src),
      lines AS (SELECT coalesce(wave_no,-1) AS wave_no,$expr FROM fleet_operation_lines l JOIN o
                ON l.operation_id=o.id AND l.tenant_id=o.tenant_id GROUP BY GROUPING SETS ((wave_no),())),
      counters AS ($buckets),
      stripe_ids AS (SELECT wave_no,json_agg(stripe ORDER BY stripe) ids FROM stripes GROUP BY wave_no)
    SELECT json_build_object('digest',o.contract_digest,'dispatch',o.dispatch,'evidence',o.evidence,'targets',o.target_count,
      'formats',(SELECT count(*) FROM fleet_operation_formats f WHERE f.operation_id=o.id AND f.tenant_id=o.tenant_id),
      'lines',(SELECT json_object_agg(wave_no,json_build_array($cols)) FROM lines),
      'counters',$edit,'stripeIDs',coalesce((SELECT json_object_agg(wave_no,ids) FROM stripe_ids),'{}'::json)) FROM o;"
}

# Freeze immutable reviewed rows and the progress already committed. The
# paused copy uses this projection before and after the old/RC census window.
v118_fleet_lines() {
  bc_sql "SET search_path TO \"device-management\";
    SELECT json_agg(json_build_array(l.ordinal,l.target_key,l.target_incarnation,l.wave_no,l.attempts,l.posting,l.prior,l.posted_revision)
      ORDER BY l.ordinal)
    FROM fleet_operation_lines l JOIN fleet_operations o ON l.tenant_id=o.tenant_id AND l.operation_id=o.id
    WHERE o.tenant_id='$bc_tenant' AND o.token='$1'"
}

v118_fleet_prepare() (
  local v118_dir="$work/v118/fleet" bc_dir="$work/v118/fleet" v118_private="" au_dir bc_pids=() v118_secrets=() upgrade_receipt="$receipt"
  local v118_copies=(v118-fleet-old) bc_pg rdb_db bc_prefix bc_tenant group snapshot key token status digest old admin_pass
  local url=http://127.0.0.1:19530/graphql
  need_all
  resolve_baseline_tag
  load_cluster_target
  [[ "$baseline_tag" == v1.17.0 && "${DC_V118_SNAPSHOT:-0}" == 1 && "$bulkroll" == 0 && ! -e "$target_file" ]] ||
    fail "v118-fleet-seed follows a fresh snapshot-enabled v1.17.0 up, before upgrade"
  build_apiprobe
  mkdir -p "$v118_dir"
  trap v118_clean EXIT
  group="v118snap$(openssl rand -hex 4)"
  snapshot="$group-frozen"
  key="$group-mode"
  token="$group-legacy"
  admin_pass="$(superuser_password)"
  DC_ADMIN_PASSWORD="$admin_pass" "$apiprobe" bulkchange f6l-fixture --instance "$instance" --tenant "$group" \
    --server "$api_server" --scheme "$api_scheme" --count 80 \
    --receipt "$v118_dir/tenant.json" --env "$v118_dir/fixture.env"
  local receipt="$v118_dir/tenant.json"
  v118_fleet_setup
  old="$(v118_copy device-management v118-fleet-old old .)"
  printf '%s\n' "$old" >"$v118_dir/old-pod.json"
  bc_forward "pod/$(jq -er .name <<<"$old")" 19530 8080 "$v118_dir/base-forward.log"
  v118_fleet_activation "$url" true
  v118_mutate "$url" createFleetTargetSnapshot FleetTargetSnapshotRequest \
    "$(jq -n --arg s "$snapshot" --arg g "$group-group" '{r:{token:$s,groupToken:$g}}')" 'token complete deviceCount' |
    jq -e '.complete and .deviceCount==80' >"$v118_dir/snapshot.json"
  v118_mutate "$url" createBulkChange BulkChangeCreateRequest "$(v118_fleet_request "$token" 1)" \
    'token dispatch' >"$v118_dir/created.json"
  status="$(v118_fleet_wait "$url" "$token" '.dispatch=="READY"')"
  digest="$(jq -er '.contractDigest | select(length>0)' <<<"$status")"
  v118_fleet_transition "$url" startBulkChange "$token" "$digest" >"$v118_dir/start.json"
  v118_fleet_wait "$url" "$token" '.progress.posted>=8 and .progress.posted<40' >"$v118_dir/partial.json"
  v118_gql "$url" 'mutation($t:String!){pauseBulkChange(token:$t){dispatch contractDigest}}' \
    "$(jq -n --arg t "$token" '{t:$t}')" >"$v118_dir/pause.json"
  jq -e --arg d "$digest" '.data.pauseBulkChange | .dispatch=="PAUSED" and .contractDigest==$d' "$v118_dir/pause.json" >/dev/null
  v118_fleet_lines "$token" >"$v118_dir/base-lines.json"
  jq -e '([.[] | select(.[5]=="POSTED")] | length) >= 8 and ([.[] | select(.[5]=="PLANNED")] | length)>0' \
    "$v118_dir/base-lines.json" >/dev/null
  jq -n --arg snapshot "$snapshot" --arg key "$key" --arg token "$token" --arg digest "$digest" \
    '{snapshot:$snapshot,key:$key,token:$token,digest:$digest}' >"$v118_dir/run.json"
  # The writer itself survives into the upgrade and is removed by v118 fleet.
  cp "$receipt" "$upgrade_receipt"
  v118_copies=()
)

v118_fleet() (
  local v118_dir="$work/v118/fleet" bc_dir="$work/v118/fleet" v118_private="" au_dir bc_pids=()
  local v118_copies=(v118-fleet-old) v118_secrets=() receipt="$work/v118/fleet/tenant.json" fleet_deploy=""
  local bc_pg rdb_db bc_prefix bc_tenant bc_nats_user bc_nats_pass bc_instance_id bc_nats_tls=()
  local run snapshot key token digest candidate old mode t status active code reserved deploy file live uid survivors
  local mixed=http://127.0.0.1:19531/graphql ingress="$api_scheme://$api_server/api/device-management/graphql"
  [[ -s "$v118_dir/run.json" ]] || fail "v118 fleet needs v118-fleet-seed before upgrade"
  # On a failure the retained old writer stays, so a stop can be resumed without rebuilding the instance.
  trap 'rc=$?; if [[ -n "$fleet_deploy" ]]; then au_k set env "deployment/$fleet_deploy" DC_FLEET_STRIPED_ACCOUNTING- >/dev/null || true; fi; if ((rc != 0)); then v118_copies=(); fi; v118_clean' EXIT
  v118_fleet_setup
  run="$(cat "$v118_dir/run.json")"
  snapshot="$(jq -er '.snapshot|select(test("^[a-zA-Z0-9_-]+$"))' <<<"$run")"
  key="$(jq -er .key <<<"$run")"
  token="$(jq -er '.token|select(test("^[a-zA-Z0-9_-]+$"))' <<<"$run")"
  digest="$(jq -er .digest <<<"$run")"
  old="$(v118_pod "$oldpod_label=v118-fleet-old" device-management old)"
  [[ "$(jq -c .pod "$v118_dir/old-pod.json")" == "$(jq -c .pod <<<"$old")" ]] || fail "retained baseline writer changed identity"
  candidate="$(v118_live device-management)"
  printf '%s\n' "$candidate" >"$v118_dir/candidate-overlap.json"
  bc_forward "pod/$(jq -er .name <<<"$candidate")" 19531 8080 "$v118_dir/mixed-forward.log"
  v118_fleet_activation "$mixed" false
  v118_fleet_status "$mixed" "$token" >"$v118_dir/mixed.json"
  jq -e --arg d "$digest" '.dispatch=="PAUSED" and .contractDigest==$d' "$v118_dir/mixed.json" >/dev/null
  v118_fleet_lines "$token" >"$v118_dir/mixed-lines.json"
  cmp "$v118_dir/base-lines.json" "$v118_dir/mixed-lines.json" || fail "snapshot targets, waves, attempts or priors moved under overlap"
  bc_forward "pod/$(jq -er .name <<<"$old")" 19532 8080 "$v118_dir/old-forward.log"
  v118_fleet_status http://127.0.0.1:19532/graphql "$token" >"$v118_dir/old-mixed.json"
  cmp "$v118_dir/mixed.json" "$v118_dir/old-mixed.json" || fail "old and RC counters disagree over the old snapshot"
  v118_gql "$mixed" 'mutation($t:String!,$d:String!){resumeBulkChange(token:$t,contractDigest:$d){token}}' \
    "$(jq -n --arg t "$token" --arg d "$digest" '{t:$t,d:$d}')" |
    tee "$v118_dir/mixed-resume-response.json" |
    jq -e '.data == null and (.errors | length) == 1 and .errors[0].extensions.code == "OPERATION_NEWER_THAN_SERVER"' >/dev/null ||
    fail "resume during mixed census did not refuse with OPERATION_NEWER_THAN_SERVER and no data"
  # Ruling: a snapshot operation whose activation is closed is refused by the server's newer-than-server guard, a
  # retryable code, before the activation check can answer. v1.17.0 has the same guard. It must stay paused, unchanged.
  v118_fleet_status "$mixed" "$token" |
    jq -e --arg d "$digest" '.dispatch=="PAUSED" and .contractDigest==$d' >/dev/null ||
    fail "the refused resume left the operation not PAUSED or with another digest"
  sleep 30
  v118_fleet_lines "$token" >"$v118_dir/drained-lines.json"
  cmp "$v118_dir/mixed-lines.json" "$v118_dir/drained-lines.json" || fail "a paused snapshot moved during mixed census"

  deploy="$(v118_deployment device-management)"
  fleet_deploy="$deploy"
  # Try an early enable on the still mixed cohort, through a pinned RC pod.
  au_k set env "deployment/$deploy" DC_FLEET_STRIPED_ACCOUNTING=true >/dev/null
  oldpod_wait "$deploy" 300
  candidate="$(v118_live device-management)"
  bc_forward "pod/$(jq -er .name <<<"$candidate")" 19533 8080 "$v118_dir/premature-forward.log"
  mixed=http://127.0.0.1:19533/graphql
  active="$(v118_fleet_caps "$mixed" | jq -er '.startActivated|tostring')"
  t="$bc_tenant-early"
  v118_gql "$mixed" 'mutation($r:BulkChangeCreateRequest!){createBulkChange(request:$r){token}}' \
    "$(v118_fleet_request "$t" 20)" >"$v118_dir/early-response.json"
  code="$(jq -er '.errors[0].extensions.code' "$v118_dir/early-response.json")"
  reserved="$(bc_sql "SELECT count(*) FROM \"device-management\".fleet_operations WHERE tenant_id='$bc_tenant' AND token='$t'")"
  jq -n --argjson old "$old" --argjson rc "$candidate" --argjson active "$active" --arg code "$code" --argjson n "$reserved" \
    '{old:$old.pod,candidate:$rc.pod,active:$active,code:$code,reservations:$n}' >"$v118_dir/early.json"
  v118_green fleet-refusal "$v118_dir/early.json"

  # Restore the opt-in to off before continuing the legacy operation.
  au_k set env "deployment/$deploy" DC_FLEET_STRIPED_ACCOUNTING- >/dev/null
  oldpod_wait "$deploy" 300
  au_k delete deployment v118-fleet-old --cascade=foreground --wait=true --timeout=180s >/dev/null
  v118_fleet_activation "$ingress" true
  v118_fleet_transition "$ingress" resumeBulkChange "$token" "$digest" >"$v118_dir/resume.json"
  # Remove the RC writer after new work resumes; the replacement must finish
  # the same operation and leave the reviewed identity and counts intact.
  v118_fleet_wait "$ingress" "$token" ".progress.posted > $(jq -er '.progress.posted' "$v118_dir/mixed.json") and .dispatch==\"RUNNING\"" \
    >"$v118_dir/progress.json"
  live="$(v118_live device-management)"
  uid="$(jq -er .pod.uid <<<"$live")"
  survivors="$(au_k get pods -l "devicechain.io/functional-area=device-management,!$oldpod_label" -o json |
    jq -ce --arg uid "$uid" '[.items[] | select(.metadata.uid!=$uid and .metadata.deletionTimestamp==null and
      any(.status.conditions[]?; .type=="Ready" and .status=="True")) | .metadata.uid] | select(length>0)')"
  printf '%s\n' "$survivors" >"$v118_dir/writer-survivors.json"
  au_k delete pod "$(jq -er .name <<<"$live")" --wait=true --timeout=180s >/dev/null
  oldpod_wait "$deploy" 300
  au_k get pods -l "devicechain.io/functional-area=device-management,!$oldpod_label" -o json |
    jq -e --arg uid "$uid" --argjson survivors "$survivors" '
      [.items[] | select(.metadata.deletionTimestamp==null and
        any(.status.conditions[]?; .type=="Ready" and .status=="True")) | .metadata.uid] as $now |
      ($now|index($uid))==null and any($survivors[]; . as $old | $now|index($old))' >/dev/null ||
    fail "did not observe writer removal with another RC writer surviving"
  v118_fleet_wait "$ingress" "$token" '.dispatch=="DISPATCHED"' >"$v118_dir/legacy-dispatched.json"
  bc_nats_setup
  bc_answer legacy
  v118_fleet_wait "$ingress" "$token" '.evidence=="CLOSED"' >"$v118_dir/legacy-closed.json"
  v118_fleet_lines "$token" >"$v118_dir/final-lines.json"
  jq -en --slurpfile base "$v118_dir/base-lines.json" --slurpfile final "$v118_dir/final-lines.json" '
    def reviewed: map(.[0:4]);
    ($base[0]|reviewed)==($final[0]|reviewed) and
    ([$base[0][]|select(.[5]=="POSTED")] | all(. as $l | $final[0][$l[0]-1]==$l))' >/dev/null ||
    fail "continuation changed reviewed or previously committed lines"

  au_k set env "deployment/$deploy" DC_FLEET_STRIPED_ACCOUNTING=true >/dev/null
  oldpod_wait "$deploy" 300
  v118_fleet_activation "$ingress" true
  t="$bc_tenant-striped"
  # Right after a rollout the create can be refused for up to ~35 s while the writers converge: see v118_fleet_call.
  v118_fleet_call "$v118_dir/striped-create-raw.json" "$ingress" \
    'mutation($r:BulkChangeCreateRequest!){result:createBulkChange(request:$r){token dispatch}}' "$(v118_fleet_request "$t" 20)"
  jq -ec '.data.result | select(.token != null)' "$v118_dir/striped-create-raw.json" >"$v118_dir/striped-created.json"
  status="$(v118_fleet_wait "$ingress" "$t" '.dispatch=="READY"')"
  v118_fleet_transition "$ingress" startBulkChange "$t" "$(jq -er .contractDigest <<<"$status")" >"$v118_dir/striped-start.json"
  v118_fleet_wait "$ingress" "$t" '.dispatch=="DISPATCHED"' >"$v118_dir/striped-dispatched.json"
  bc_answer striped
  v118_fleet_wait "$ingress" "$t" '.evidence=="CLOSED"' >"$v118_dir/striped-closed.json"
  for mode in legacy striped; do
    if [[ "$mode" == legacy ]]; then t="$token"; else t="$bc_tenant-striped"; fi
    file="$v118_dir/$mode-accounting"
    v118_fleet_accounting "$t" "$mode" >"$file.json"
    # The pass must have read THIS mode's operation: its digest is the one that operation closed with.
    jq -e --arg d "$(jq -er .contractDigest "$v118_dir/$mode-closed.json")" '.digest==$d' "$file.json" >/dev/null ||
      fail "the $mode accounting pass read another operation than $t"
    v118_green "$mode" "$file.json"
    v118_fleet_accounting "$t" "$mode" plant >"$file-plant.json"
    if [[ "$mode" == legacy ]]; then
      v118_red "$mode" "$file-plant.json" FLEET_COUNTERS
    else
      v118_red "$mode" "$file-plant.json" FLEET_STRIPE_MISSING
    fi
  done
  # The successful reservation above is the shape a bypass would leave
  # during overlap. Replay the actual reservation count through that judge.
  reserved="$(bc_sql "SELECT count(*) FROM \"device-management\".fleet_operations WHERE tenant_id='$bc_tenant' AND token='$bc_tenant-striped'")"
  jq --argjson n "$reserved" '.reservations=$n' "$v118_dir/early.json" >"$v118_dir/early-plant.json"
  v118_red fleet-refusal "$v118_dir/early-plant.json" FLEET_PREMATURE_RESERVATION
  au_k set env "deployment/$deploy" DC_FLEET_STRIPED_ACCOUNTING- >/dev/null
  oldpod_wait "$deploy" 300
)


cmd_v118() {
  local phase="$1" session
  resolve_baseline_tag
  v118_context
  session="$(claims_binding)"
  mkdir -p "$work/v118"
  case "$phase" in
    all)
      local part
      for part in ownership oauth command keep; do cmd_v118 "$part"; done
      return
      ;;
    ownership|oauth|keep|fleet)
      rm -f "$work/v118/$phase.passed"
      "v118_$phase"
      ;;
    command)
      rm -f "$work/v118/command.passed"
      v118_commands
      ;;
    *) fail "unknown v118 phase '$phase'" ;;
  esac
  printf '%s %s\n' "$session" "$target_tag" >"$work/v118/$phase.passed"
  say "v1.18 $phase passed with its planted controls"
}

selftest_v118_sources() (
  local published_registry=reg target_registry=reg baseline_tag=v1.17.0 target_tag=v1.18.0-rc.1
  local release_target_cli=1 ref=reg/device-state:v1.18.0-rc.1 digest id
  local -a chart
  printf -v digest '%064d' 1
  id="containerd://reg/device-state@sha256:$digest"
  au_k() {
    jq -nc --arg ref "$ref@sha256:$digest" --arg id "$id" '
      {items:[{metadata:{uid:"rc",name:"rc"},spec:{containers:[{name:"app",image:$ref}]},
        status:{conditions:[{type:"Ready",status:"True"}],
        containerStatuses:[{name:"sidecar",ready:true,imageID:"other"},{name:"app",ready:true,imageID:$id}]}}]}'
  }
  v118_pod copy device-state new | jq -e --arg id "sha256:$digest" '.pod.imageID==$id' >/dev/null ||
    fail "v1.18 pinned pod was refused"
  if ref=reg/device-state:v1.17.0 v118_pod copy device-state new; then fail "old pin passed as candidate"; fi
  if id=missing v118_pod copy device-state new; then fail "missing application digest accepted"; fi
  v118_chart_args new && [[ "${chart[*]}" == "oci://reg/charts/devicechain --version 1.18.0-rc.1" ]] ||
    fail "wrong candidate chart"
  v118_chart_args old && [[ "${chart[*]}" == "oci://reg/charts/devicechain --version 1.17.0" ]] ||
    fail "wrong baseline chart"
  if target_tag=latest v118_chart_args new; then fail "accepted an unversioned candidate chart"; fi

  local work target_file DC_V118_REQUIRE=1 DC_V118_SNAPSHOT=0 phase
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  target_file="$work/target"
  mkdir "$work/v118"
  claims_binding() { printf session; }
  printf '%s\n%s\n' "$target_registry" "$target_tag" >"$target_file"
  for phase in ownership oauth command keep; do
    printf 'session %s\n' "$target_tag" >"$work/v118/$phase.passed"
  done
  v118_ranwhat
  printf 'stale %s\n' "$target_tag" >"$work/v118/keep.passed"
  if (v118_ranwhat) 2>/dev/null; then fail "v1.18 accepted a stale phase verdict"; fi
)

v118_ranwhat() {
  case "${DC_V118_REQUIRE:-0}" in
    0) return 0 ;;
    1) ;;
    *) fail "DC_V118_REQUIRE must be 0 or 1" ;;
  esac
  local phase want phases=(ownership oauth command keep)
  if [[ "${DC_V118_SNAPSHOT:-0}" == 1 ]]; then phases=(fleet); fi
  want="$(claims_binding) $(sed -n 2p "$target_file")"
  for phase in "${phases[@]}"; do
    [[ -s "$work/v118/$phase.passed" && "$(<"$work/v118/$phase.passed")" == "$want" ]] ||
      fail "v1.18 $phase has no verdict for the current upgrade session"
  done
}
