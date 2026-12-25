#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Check the device wire, topics and Instance v1 contracts.
#
#   hack/check-schema-compat.sh                 # every surface, baseline: hack/api-baseline.sh
#   hack/check-schema-compat.sh instance-v1     # one surface: contract | topics | instance-v1 | reports
#   hack/check-schema-compat.sh contract v0.24.0
#   hack/check-schema-compat.sh --self-test     # prove each surface can fail (or, for reports, cannot)
#   hack/check-schema-compat.sh --refresh-instance-v1 vX.Y.Z   # snapshot an intended addition after release
#
#   contract  backend/services/*/contract/*.schema.json   FAILS on a break not declared in
#             backend/tools/docsgql/apicompat/jsonschema/breaks.txt: a removed property, a
#             newly required one, a narrowed type or enum, a closed object that was open,
#             a tightened bound, a removed file.
#   topics    the MQTT topics one device may publish to and subscribe to, read from the
#             broker grant builder of the baseline release and of the working tree; FAILS on
#             a topic that is no longer granted, unless declared in apicompat/topics/breaks.txt.
#   instance-v1  compare the served v1 CRD with its tagged snapshot and, from v2.0 onward,
#                the last covered release. Breaking changes FAIL.
#   reports   Helm values and other CRD versions. Changes are PRINTED for the release highlights.
#
# Exit 1 is a break (or a stale or invalid declaration); anything that stops the comparison
# from happening - no tag, no baseline, an export that fails - is a different message.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$ROOT"
# shellcheck source=hack/api-baseline.sh
. "$ROOT/hack/api-baseline.sh"

BIN_DIR="$(mktemp -d)"
trap 'rm -rf "$BIN_DIR"' EXIT
build_apicompat "$BIN_DIR"
APICOMPAT="$BIN_DIR/apicompat"

CONTRACT_DIR=backend/services/event-sources/contract
CONTRACT=measurement-payload.schema.json
VALUES=deploy/helm/devicechain/values.schema.json
CRD=backend/k8s/config/crd/bases/core.devicechain.io_instances.yaml
INSTANCE_SNAPSHOT=backend/tools/docsgql/apicompat/jsonschema/testdata/instance-v1/schema.yaml
INSTANCE_FIRST_SNAPSHOT=v1.17.0

instance_snapshot_tag() {
  local tag
  tag="$(sed -n 's/^# Release: //p' "$ROOT/$INSTANCE_SNAPSHOT" | tr -d '\r')" || return 1
  [[ "$tag" =~ $API_STABLE_TAG_RE ]] &&
    git rev-parse --verify --quiet "refs/tags/${tag}^{commit}" >/dev/null || {
      echo "::error::Instance v1 snapshot needs a stable release tag in $INSTANCE_SNAPSHOT." >&2
      return 1
    }
  if [[ "$(printf '%s\n' "$INSTANCE_FIRST_SNAPSHOT" "$tag" | sort -V | sed -n 1p)" != "$INSTANCE_FIRST_SNAPSHOT" ]]; then
    echo "::error::Instance v1 snapshot cannot predate $INSTANCE_FIRST_SNAPSHOT." >&2
    return 1
  fi
  echo "$tag"
}

refresh_instance_v1() {
  local tag="$1" source_tag staged
  [[ "$tag" =~ $API_STABLE_TAG_RE ]] &&
    git rev-parse --verify --quiet "refs/tags/${tag}^{commit}" >/dev/null || {
      echo "::error::refresh needs an existing stable release tag." >&2
      return 1
    }
  source_tag="$(instance_snapshot_tag)" || return 1
  if [[ "$(printf '%s\n' "$source_tag" "$tag" | sort -V | tail -n1)" != "$tag" ]]; then
    echo "::error::Instance v1 snapshot cannot move back from $source_tag to $tag." >&2
    return 1
  fi
  mkdir "$BIN_DIR/source" "$BIN_DIR/next"
  extract_baseline "refs/tags/$source_tag" "$BIN_DIR/source" || return 1
  extract_baseline "refs/tags/$tag" "$BIN_DIR/next" || return 1
  "$APICOMPAT" instance-v1 -base "$INSTANCE_SNAPSHOT" -source "$BIN_DIR/source" -head "$BIN_DIR/next" || return 1
  "$APICOMPAT" export-instance-v1 -tree "$BIN_DIR/next" -out "$BIN_DIR/schema.yaml" || return 1
  # Replace the schema and its provenance together so a failed refresh leaves a usable baseline.
  staged="$(mktemp "$INSTANCE_SNAPSHOT.XXXXXX")" || return 1
  if ! sed "2a # Release: $tag" "$BIN_DIR/schema.yaml" > "$staged" ||
    ! chmod 0644 "$staged" || ! mv "$staged" "$INSTANCE_SNAPSHOT"; then
    rm -f "$staged"
    return 1
  fi
}

# plant_property <file> <name>: add a string property to the document's first "properties"
# object, the way a release that had one and a working tree that dropped it differ.
plant_property() {
  sed -i '0,/"properties": {/s//"properties": {\n    "'"$2"'": { "type": "string" },/' "$1"
  grep -q "\"$2\"" "$1" || { echo "self-test: could not plant $2 in $1" >&2; return 1; }
}

self_test_contract() {
  local tmp out rc c
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"; trap - RETURN' RETURN
  mkdir -p "$tmp/base"
  copy_workspace "$tmp/base"
  : > "$tmp/none.txt"
  c="$tmp/base/$CONTRACT_DIR/$CONTRACT"

  # 1. Identical trees pass with zero changes.
  rc=0; out="$("$APICOMPAT" contract -head "$ROOT" -baseline v0.0.0 -base "$tmp/base" -breaks "$tmp/none.txt" 2>&1)" || rc=$?
  check_rc "contract: identical trees" 0 "$rc" "$out" || return 1
  check_has "contract: identical trees" ' 0 breaking (0 declared), 0 dangerous, 0 safe; 0 failed' "$out" || return 1

  # 2. The baseline had a REQUIRED property the working tree does not, did not require one
  #    the working tree does, and had a whole contract file the working tree does not.
  plant_property "$c" zzSelfTestProbe || return 1
  sed -i 's/"required": \["entries"\]/"required": ["zzSelfTestProbe"]/' "$c"
  grep -q '"required": \["zzSelfTestProbe"\]' "$c" || { echo "self-test: could not plant the required list" >&2; return 1; }
  echo '{ "type": "object" }' > "$tmp/base/$CONTRACT_DIR/zz-selftest.schema.json"
  rc=0; out="$("$APICOMPAT" contract -head "$ROOT" -baseline v0.0.0 -base "$tmp/base" -breaks "$tmp/none.txt" 2>&1)" || rc=$?
  check_rc "contract: planted breaks" 1 "$rc" "$out" || return 1
  check_has "contract: removed property" "$CONTRACT: \$.zzSelfTestProbe property-removed" "$out" || return 1
  check_has "contract: newly required property" "$CONTRACT: \$.entries required-added" "$out" || return 1
  check_has "contract: removed file" 'zz-selftest.schema.json: $ schema-removed' "$out" || return 1
  check_has "contract: a relaxed requirement is only reported" "dangerous $CONTRACT: \$.zzSelfTestProbe required-removed" "$out" || return 1

  # 3. Declared against this baseline: passes.
  cat > "$tmp/declared.txt" <<TXT
v0.0.0 $CONTRACT \$.zzSelfTestProbe property-removed self-test probe
v0.0.0 $CONTRACT \$.entries required-added self-test probe
v0.0.0 zz-selftest.schema.json \$ schema-removed self-test probe
TXT
  rc=0; out="$("$APICOMPAT" contract -head "$ROOT" -baseline v0.0.0 -base "$tmp/base" -breaks "$tmp/declared.txt" 2>&1)" || rc=$?
  check_rc "contract: declared breaks" 0 "$rc" "$out" || return 1
  check_has "contract: declared breaks" '3 breaking (3 declared)' "$out" || return 1

  # 4. Declared against another baseline: expired, so the breaks fail again.
  rc=0; out="$("$APICOMPAT" contract -head "$ROOT" -baseline v0.0.1 -base "$tmp/base" -breaks "$tmp/declared.txt" 2>&1)" || rc=$?
  check_rc "contract: expired declarations" 1 "$rc" "$out" || return 1
  check_has "contract: expired declarations" 'expired' "$out" || return 1

  # 5. Declarations with nothing behind them are stale.
  rm -rf "$tmp/clean" && mkdir -p "$tmp/clean" && copy_workspace "$tmp/clean"
  rc=0; out="$("$APICOMPAT" contract -head "$ROOT" -baseline v0.0.0 -base "$tmp/clean" -breaks "$tmp/declared.txt" 2>&1)" || rc=$?
  check_rc "contract: stale declarations" 1 "$rc" "$out" || return 1
  check_has "contract: stale declarations" 'but that change is not in the device wire contract' "$out" || return 1
}

self_test_topics() {
  local tmp out rc
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"; trap - RETURN' RETURN
  : > "$tmp/none.txt"
  echo "self-test: exporting the working tree's topic layout ..."
  "$APICOMPAT" export-topics -tree "$ROOT" -out "$tmp/head.json" || return 1
  grep -q 'devices/{device}/events' "$tmp/head.json" || { echo "self-test: the layout holds no device events topic; it read nothing" >&2; return 1; }

  rc=0; out="$("$APICOMPAT" topics -baseline v0.0.0 -base-json "$tmp/head.json" -head-json "$tmp/head.json" -breaks "$tmp/none.txt" 2>&1)" || rc=$?
  check_rc "topics: identical layouts" 0 "$rc" "$out" || return 1
  check_has "topics: identical layouts" ' 0 breaking (0 declared), 0 dangerous, 0 safe; 0 failed' "$out" || return 1

  # The baseline spelled the events topic differently: the working tree changed a topic's
  # shape, which is one topic no longer granted (the break) and one newly granted.
  sed 's#devices/{device}/events#devices/{device}/event#' "$tmp/head.json" > "$tmp/base.json"
  rc=0; out="$("$APICOMPAT" topics -baseline v0.0.0 -base-json "$tmp/base.json" -head-json "$tmp/head.json" -breaks "$tmp/none.txt" 2>&1)" || rc=$?
  check_rc "topics: a changed shape" 1 "$rc" "$out" || return 1
  check_has "topics: a changed shape" 'topics: publish:{instance}/{tenant}/devices/{device}/event topic-removed' "$out" || return 1

  echo 'v0.0.0 topics publish:{instance}/{tenant}/devices/{device}/event topic-removed self-test probe' > "$tmp/declared.txt"
  rc=0; out="$("$APICOMPAT" topics -baseline v0.0.0 -base-json "$tmp/base.json" -head-json "$tmp/head.json" -breaks "$tmp/declared.txt" 2>&1)" || rc=$?
  check_rc "topics: declared" 0 "$rc" "$out" || return 1
  check_has "topics: declared" '1 breaking (1 declared)' "$out" || return 1

  rc=0; out="$("$APICOMPAT" topics -baseline v0.0.1 -base-json "$tmp/base.json" -head-json "$tmp/head.json" -breaks "$tmp/declared.txt" 2>&1)" || rc=$?
  check_rc "topics: expired" 1 "$rc" "$out" || return 1

  rc=0; out="$("$APICOMPAT" topics -baseline v0.0.0 -base-json "$tmp/head.json" -head-json "$tmp/head.json" -breaks "$tmp/declared.txt" 2>&1)" || rc=$?
  check_rc "topics: stale" 1 "$rc" "$out" || return 1
  check_has "topics: stale" 'but that change is not in the device topic layout' "$out" || return 1
}

# The report-only surfaces are the OPPOSITE negative control: a planted break must be
# PRINTED, naming the element, and the exit status must stay 0.
self_test_reports() {
  local tmp out rc
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"; trap - RETURN' RETURN
  mkdir -p "$tmp/base"
  copy_workspace "$tmp/base"

  rc=0; out="$("$APICOMPAT" reports -head "$ROOT" -base "$tmp/base" 2>&1)" || rc=$?
  check_rc "reports: identical trees" 0 "$rc" "$out" || return 1
  check_has "reports: identical trees" '0 change(s) to mention' "$out" || return 1

  plant_property "$tmp/base/$VALUES" zzSelfTestValue || return 1
  # Plant after the beta version header, outside the Instance v1 guard.
  sed -i '/^    name: v1beta1$/,/^        properties:$/s/^        properties:$/&\n          zzSelfTestField:\n            type: string/' "$tmp/base/$CRD"
  rc=0; out="$("$APICOMPAT" reports -head "$ROOT" -base "$tmp/base" 2>&1)" || rc=$?
  check_rc "reports: planted removals (must print, never fail)" 0 "$rc" "$out" || return 1
  check_has "reports: a removed values key" '$.zzSelfTestValue property-removed' "$out" || return 1
  check_has "reports: a removed CRD field" 'zzSelfTestField property-removed' "$out" || return 1
}

self_test_instance_v1() {
  local tmp out rc c
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"; trap - RETURN' RETURN
  c="$tmp/head/$CRD"
  mkdir -p "$(dirname "$c")"
  cp -R "$ROOT/backend/k8s/api" "$tmp/head/backend/k8s/"
  cp "$ROOT/$CRD" "$c"
  "$APICOMPAT" export-instance-v1 -tree "$tmp/head" -out "$tmp/base.yaml" || return 1

  sed '/^              profile:$/,/^              provider:$/ { /^              provider:$/!d; }' "$ROOT/$CRD" > "$c"
  rc=0; out="$("$APICOMPAT" instance-v1 -base "$tmp/base.yaml" -head "$tmp/head" 2>&1)" || rc=$?
  check_rc "Instance v1: field removed" 1 "$rc" "$out" || return 1
  check_has "Instance v1: field removed" '$.spec.profile property-removed' "$out" || return 1

  sed '/^              profile:$/,/^              provider:$/s/^                type: string$/                type: boolean/' "$ROOT/$CRD" > "$c"
  rc=0; out="$("$APICOMPAT" instance-v1 -base "$tmp/base.yaml" -head "$tmp/head" 2>&1)" || rc=$?
  check_rc "Instance v1: field retyped" 1 "$rc" "$out" || return 1
  check_has "Instance v1: field retyped" '$.spec.profile type-narrowed' "$out" || return 1

  sed '0,/^            - managed$/s//&\n            - profile/' "$ROOT/$CRD" > "$c"
  rc=0; out="$("$APICOMPAT" instance-v1 -base "$tmp/base.yaml" -head "$tmp/head" 2>&1)" || rc=$?
  check_rc "Instance v1: field became required" 1 "$rc" "$out" || return 1
  check_has "Instance v1: field became required" '$.spec.profile required-added' "$out" || return 1

  sed '0,/^              profile:$/s//              zzSelfTestOptional:\n                type: string\n&/' "$ROOT/$CRD" > "$c"
  rc=0; out="$("$APICOMPAT" instance-v1 -base "$tmp/base.yaml" -head "$tmp/head" 2>&1)" || rc=$?
  check_rc "Instance v1: optional field added" 0 "$rc" "$out" || return 1
  check_has "Instance v1: optional field added" '0 breaking, 0 dangerous, 1 safe' "$out" || return 1
}

self_test() {
  self_test_contract || return 1
  self_test_topics || return 1
  self_test_instance_v1 || return 1
  self_test_reports || return 1
  verdict_self_test || return 1
  echo "schema-compat self-test: contract and topic breaks fail; Instance v1 removal, retype and new requirement fail, optional addition passes; report-only removals print and exit 0; exit 1 and exit 2 both fail the wrapper"
}

case "${1:-}" in
  --self-test)
    if [ $# -eq 1 ]; then
      self_test
    elif [ $# -eq 2 ] && [ "$2" = instance-v1 ]; then
      self_test_instance_v1
      verdict_self_test
      echo "Instance v1 self-test: removal, retype and new requirement fail; optional addition passes"
    else
      echo "usage: $0 --self-test [instance-v1]" >&2
      exit 2
    fi
    exit
    ;;
  --refresh-instance-v1)
    [ $# -eq 2 ] || { echo "usage: $0 --refresh-instance-v1 vX.Y.Z" >&2; exit 2; }
    refresh_instance_v1 "$2"
    exit
    ;;
esac

surface="${1:-all}"
case "$surface" in
  all | contract | topics | instance-v1 | reports) ;;
  *) echo "usage: $0 [all|contract|topics|instance-v1|reports] [baseline-tag]" >&2; exit 2 ;;
esac
if [ $# -gt 2 ]; then
  echo "usage: $0 [all|contract|topics|instance-v1|reports] [baseline-tag]" >&2
  exit 2
fi

baseline="$(resolve_baseline "${2:-}")" || exit 1
echo "schema compatibility baseline: $baseline (surface: $surface)"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp" "$BIN_DIR"' EXIT
extract_baseline "$baseline" "$tmp" || exit 1

status=0
run() {
  local name="$1" tag="$2" rc=0 log
  shift 2
  log="$(mktemp -p "$tmp")"
  "$APICOMPAT" "$@" >"$log" 2>&1 || rc=$?
  cat "$log"
  summarize "$name against $tag" "$log"
  verdict "$name" "$tag" "$rc" || status=1
}

want() { [ "$surface" = all ] || [ "$surface" = "$1" ]; }
if want contract; then run "device wire contract" "$baseline" contract -head "$ROOT" -baseline "$baseline" -base "$tmp"; fi
if want topics; then run "device topic layout" "$baseline" topics -head "$ROOT" -baseline "$baseline" -base "$tmp"; fi
if want instance-v1; then
  snapshot_tag="$(instance_snapshot_tag)" || exit 1
  source_tree="$tmp"
  if [ "$snapshot_tag" != "$baseline" ]; then
    source_tree="$tmp/instance-source"
    mkdir "$source_tree"
    extract_baseline "refs/tags/$snapshot_tag" "$source_tree" || exit 1
  fi
  run "Instance v1 snapshot" "$snapshot_tag" instance-v1 -base "$INSTANCE_SNAPSHOT" \
    -source "$source_tree" -head "$ROOT"

  # The first covered release compares with the snapshot alone. Later releases must
  # also keep additions shipped by the selected v2+ predecessor, even before a refresh.
  if [[ "$baseline" =~ $API_STABLE_TAG_RE ]] && [[ "$baseline" =~ ^v([2-9]|[1-9][0-9]+)\. ]] && [ "$baseline" != "$snapshot_tag" ]; then
    "$APICOMPAT" export-instance-v1 -tree "$tmp" -out "$tmp/instance-release.yaml"
    run "Instance v1 release contract" "$baseline" instance-v1 -base "$tmp/instance-release.yaml" -head "$ROOT"
  fi
fi
if want reports; then run "values and CRD report" "$baseline" reports -head "$ROOT" -base "$tmp"; fi
exit "$status"
