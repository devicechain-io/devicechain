#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
if [[ ${1:-} == --self-test ]]; then exec bash "$here/self-test.sh" run; fi
source "$here/lib.sh"
source "$here/probes.sh"
source "$here/local.sh"
source "$here/kind.sh"
source "$here/instrument.sh"
unset S0_PREFLIGHT S0_RUN S0_TTL S0_B2_CONDITION S0_B2_MEMBER S0_DISABLED_IDENTITY S0_RESTORE_UPDATE_ROLE S0_KIND_NAME S0_PG_DB S0_PG_OWNER S0_PG_RUNNER S0_PG_ROLES_OWNED S0_WRITER_PID
S0_BACKEND=pg
S0_REAPER_ONLY=false
ids=()
for arg in "$@"; do
  case "$arg" in
    --backend=pg) S0_BACKEND=pg ;;
    --backend=gcs) S0_BACKEND=gcs ;;
    --reaper-only) S0_REAPER_ONLY=true ;;
    E-a|E-b|E-b2|E-c|E-d|E-e|E-f|E-f2|E-g|E-h|E-i|E-j|E-k|E-l) ids+=("$arg") ;;
    *) die "usage: run.sh [--backend=pg|gcs] E-a ... E-l" ;;
  esac
done
(( ${#ids[@]} > 0 )) || [[ $S0_REAPER_ONLY == true ]] || die "choose at least one experiment"
umask 077
export TF_CLI_ARGS=-no-color
exec 3>&1 4>&2
S0_OUT="${FLEET_S0_OUTPUT_DIR:-$(mktemp -d)}"
mkdir -p "$S0_OUT"
[[ ! -e $S0_OUT/transcript.log ]] || die "output directory already contains a run"
S0_OUT="$(cd "$S0_OUT" && pwd)"
finish() {
  local rc=$? cleanup_rc=0
  trap - EXIT
  set +e
  # die inside main exits with its redirect still live; restore the console first.
  exec 1>&3 2>&4
  [[ ! -d $S0_OUT/pg ]] || touch "$S0_OUT/pg/release"
  [[ ! -d $S0_OUT/gcs ]] || touch "$S0_OUT/gcs/release"
  if [[ -n ${S0_WRITER_PID:-} ]]; then kill "$S0_WRITER_PID" 2>/dev/null; wait "$S0_WRITER_PID"; fi
  if [[ -n ${S0_DISABLED_IDENTITY:-} ]]; then
    timeout 300 gcloud iam service-accounts enable "$S0_DISABLED_IDENTITY" --project="$FLEET_S0_PROJECT" --quiet >>"$S0_OUT/transcript.log" 2>&1 || cleanup_rc=$?
  fi
  if [[ -n ${S0_B2_CONDITION:-} ]]; then
    timeout 300 gcloud projects remove-iam-policy-binding "$FLEET_S0_PROJECT" --member="$S0_B2_MEMBER"       --role="projects/$FLEET_S0_PROJECT/roles/fleetS0ClusterDelete" --condition="$S0_B2_CONDITION" --quiet >>"$S0_OUT/transcript.log" 2>&1 || cleanup_rc=$?
  fi
  if [[ ${S0_RESTORE_UPDATE_ROLE:-} == true ]]; then
    timeout 300 gcloud projects add-iam-policy-binding "$FLEET_S0_PROJECT" --member="serviceAccount:$FLEET_S0_UPDATE_ONLY_IDENTITY"       --role="projects/$FLEET_S0_PROJECT/roles/$FLEET_S0_UPDATE_ONLY_ROLE" --condition=None --quiet >>"$S0_OUT/transcript.log" 2>&1 || cleanup_rc=$?
  fi
  # A step that died between its create and its own delete leaves its cluster behind. In sandbox mode
  # delete the clusters THIS run created, and count any that will not go as leaked; the reaper's ttl
  # stays the backstop, not the plan. Ownership is the s0run label every cluster of this run carries,
  # read back from the cloud: a name is not ownership (a refused preflight, or another run of the same
  # experiment, must never lose its cluster here), and a run whose preflight did not pass owns nothing.
  # The list is scoped to the location the delete targets (the all-locations list answers an unreachable
  # zone with exit 0 and a partial view, and a name read elsewhere would be deleted here), and a name
  # must also be one this run's own experiments create.
  if [[ ${FLEET_S0_REAPER:-} == sandbox && -n ${FLEET_S0_PROJECT:-} && ${S0_PREFLIGHT:-} == "$$" && -n ${S0_RUN:-} ]]; then
    local owned name item listed=true
    owned="$(timeout 300 gcloud container clusters list --project="$FLEET_S0_PROJECT" --location="$FLEET_S0_LOCATION"       --filter="resourceLabels.s0run=$S0_RUN" --format='value(name)' 2>>"$S0_OUT/transcript.log")" || listed=false
    if [[ $listed != true ]]; then
      echo "fleet-s0: cannot list this run's clusters; deleting none" >>"$S0_OUT/transcript.log"
      cleanup_rc=1
    else
      # fd 3, not stdin: nothing a gcloud call inside the loop reads can consume the list.
      while read -r name <&3; do
        [[ -n $name ]] || continue
        for item in "${S0_CLUSTER_NAMES[@]}"; do
          [[ $item == "$name" ]] || continue
          s0_name_in_run "$name" || continue
          # Read the label again just before this delete: an earlier delete in this loop can take minutes.
          if ! s0_owns_cluster "$name" 2>>"$S0_OUT/transcript.log"; then
            echo "fleet-s0: $name no longer reads as this run's (s0run=$S0_RUN); not deleting it" >>"$S0_OUT/transcript.log"
            cleanup_rc=1
            continue
          fi
          echo "fleet-s0: deleting $name (s0run=$S0_RUN), left behind by a step that did not finish" >>"$S0_OUT/transcript.log"
          timeout 1800 gcloud container clusters delete "$name" --project="$FLEET_S0_PROJECT"             --location="$FLEET_S0_LOCATION" --quiet >>"$S0_OUT/transcript.log" 2>&1 || s0_leaked "cluster $name"
        done
      done 3<<<"$owned"
    fi
  fi
  pg_cleanup >>"$S0_OUT/transcript.log" 2>&1 || cleanup_rc=$?
  kind_cleanup >>"$S0_OUT/transcript.log" 2>&1 || cleanup_rc=$?
  if [[ -s $S0_OUT/leaked ]]; then
    echo "fleet-s0 ERROR: billable resources were left behind and must be removed by hand:" >>"$S0_OUT/transcript.log"
    cat "$S0_OUT/leaked" >>"$S0_OUT/transcript.log"
    cleanup_rc=1
  fi
  (( cleanup_rc == 0 || rc != 0 )) || rc=$cleanup_rc
  if [[ -s $S0_OUT/results.jsonl ]]; then
    python3 - "$S0_OUT" "$S0_TOFU_VERSION" "$FLEET_S0_PROVIDER_VERSION" <<'PY'
import datetime,hashlib,json,pathlib,sys
d=pathlib.Path(sys.argv[1])
digest=hashlib.sha256((d/"transcript.log").read_bytes()).hexdigest()
premises=[]
for line in (d/"results.jsonl").read_text().splitlines():
    p=json.loads(line)
    p.update(tofu_version=sys.argv[2],provider_version=sys.argv[3],
        date=datetime.datetime.now(datetime.timezone.utc).date().isoformat(),transcript_sha256=digest)
    premises.append(p)
(d/"gke.json").write_text(json.dumps(dict(schema_version=1,experiments=premises),indent=2)+"\n")
PY
    (( $? == 0 )) || rc=2
  fi
  cat "$S0_OUT/transcript.log"
  echo "private evidence directory: $S0_OUT"
  exit "$rc"
}
trap finish EXIT
main() {
  local needs_cloud=false id
  for id in "${ids[@]}"; do
    case "$id" in
      E-j|E-l) ;;
      E-g) [[ $S0_BACKEND != gcs ]] || needs_cloud=true ;;
      *) needs_cloud=true ;;
    esac
  done
  if [[ $needs_cloud == true || $S0_REAPER_ONLY == true ]]; then reaper_preflight; fi
  [[ $S0_REAPER_ONLY != true ]] || return 0
  required FLEET_S0_PROVIDER_VERSION
  [[ $FLEET_S0_PROVIDER_VERSION =~ ^[0-9]+\.[0-9]+\.[0-9]+$ ]] || die "provider version must be an exact pin"
  S0_TOFU_VERSION="$(tofu version -json | python3 -c 'import json,sys; print(json.load(sys.stdin)["terraform_version"])')"
  [[ $S0_TOFU_VERSION == 1.10.10 ]] || die "S0 requires tofu 1.10.10"
  for id in "${ids[@]}"; do experiment "$id"; done
}
main >"$S0_OUT/transcript.log" 2>&1
