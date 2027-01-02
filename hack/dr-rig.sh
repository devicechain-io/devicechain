#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The ADR-028 / ADR-020 A5 RESTORE DRILL — both halves of an instance.
#
# WHAT THIS GATES
#
# Not the merge. The escrow primitive, the dcctl wiring and the DR runbook are
# all landable and CI-tested without a cluster, and they are. What needs a real
# disaster is the CLAIM they make — that an instance rebuilt from an escrow
# artifact can read the secrets in a database backup taken before it existed.
#
# AN INSTANCE HAS TWO DATABASES, AND "WE CAN RESTORE" IS A CLAIM ABOUT BOTH
#
# The relational store holds tenants, devices, profiles, rules, dashboards and
# every stored secret; TimescaleDB holds event history. They are separate CNPG
# Clusters, separate buckets and separate restores, deliberately: a
# core-only restore yields an operational instance with no history, and an
# event-only restore yields history with no control plane.
#
# The drill covers both, because a release note that says "we can restore" is
# false if half of it has never been tried. The event half is not a copy of the
# secret half with different nouns — TimescaleDB brings its own ways to come back
# WRONG while every ordinary check reports success:
#
#   - the extension's catalog rehydrates with the data, but its resource manager
#     is loaded at SERVER START. Measured on a live cluster with timescaledb
#     removed from shared_preload_libraries: the Cluster reported "Cluster in
#     healthy state", the API answered, and every row in a compressed chunk came
#     back as nothing at all — silently, with no error anywhere;
#   - a hypertable can return as a plain table holding every row, which passes any
#     count-based check and cannot be undone in place;
#   - a continuous aggregate can return as a definition with no materialization;
#   - the background jobs that maintain both are rows, so they restore whether or
#     not anything will ever run them again.
#
# So the event half checks the MACHINERY, not just the rows, and it seeds a
# pre-compression-window cohort — the platform compresses every event hypertable
# after 7 days, so an instance older than a week is mostly compressed chunks, and
# a drill that only seeds fresh data restores the shape production mostly is not.
#
# 🔴 THE RESTORE IS TWO COMMANDS, BECAUSE THE TWO STORES BELONG TO DIFFERENT THINGS.
#
# The relational store is CLUSTER-level: `dcctl install` provisions it and every
# instance on the cluster shares it, so `dcctl install --restore-rdb-from` recovers
# it. The event store is one INSTANCE's, so `dcctl bootstrap --restore-tsdb-from`
# recovers that. A rebuild here therefore restores in two steps, in that order —
# see install_cluster and rebuild, which is the real procedure rather than a
# rehearsal-only shortcut.
#
# Both halves of every verdict this drill reaches read the relational store: the
# sealed secret lives there, and even the event half's verify logs in as the seeded
# identity, which lives there too. That is why `restore` and `control` recover it
# rather than treating it as optional — a rebuild without it would produce exit 1s
# and "not found"s that read as a restore that did not work, and a negative control
# that "holds" for a reason unrelated to the key.
#
# 🔴 dcctl PICKS THE RECOVERED STORE'S OWN ARCHIVE PATH; THIS RIG MUST NOT. A
# recovered CNPG cluster keeps archiving, and CloudNativePG refuses to archive into
# a non-empty archive — a store pointed back at the path it read comes up and then
# HANGS in `Setting up primary`, which is not an apply failure, it is a wedged
# database discovered while restoring. dcctl derives a stamped path of its own
# (dc-rdb-restored-<UTC instant>) from the live cluster rather than from argv, so
# there is deliberately no flag for it and nothing for this rig to pass. A serverName
# named here would be a second opinion about a value that must not move.
#
# Until this passes, WITH its negative control, nothing in the docs should tell
# an operator their instance is recoverable. Every restore procedure that skips
# the root key looks exactly like one that includes it, right up until the day it
# matters: the rows rehydrate, the restore reports success, and the secrets are
# gone. That is the failure this drill exists to make visible in a rehearsal
# instead of an incident.
#
#   hack/dr-rig.sh up         off-cluster object store + cluster + install WITH
#                             backups + bootstrap WITH escrow; take a base backup of EACH
#                             store, THEN seed a real secret and real telemetry,
#                             then force both into the WAL
#   hack/dr-rig.sh archive    force a WAL switch and re-run the completeness gate
#                             (resume a run whose `up` got as far as seeding)
#   hack/dr-rig.sh disaster   destroy the cluster and the local cluster and instance state,
#                             keeping only what an off-site backup would have
#   hack/dr-rig.sh restore    fresh cluster recovered from the escrow artifact +
#                             BOTH off-cluster archives; the secret MUST decrypt
#                             and the telemetry MUST come back intact, and the rebuilt
#                             areas MUST authenticate with broker logins that were
#                             minted again (none carried over, no shared login)
#   hack/dr-rig.sh control    THE NEGATIVE CONTROLS, one per half, on two rebuilds.
#                             The EVENT half first: the relational restore under
#                             the ESCROWED key with the event store NOT restored,
#                             and the telemetry must be reported MISSING. Then the
#                             SECRET half: the identical relational restore under
#                             a DIFFERENT root key, which fails TWICE, at two
#                             different depths — the areas that seal under the
#                             key (user-management and notification-management)
#                             REFUSE TO START, naming it, and the ciphertext then
#                             fails AT THE DECRYPT — each with its own exact exit
#                             code
#   hack/dr-rig.sh all        up → disaster → restore → disaster → control
#   hack/dr-rig.sh fences     opt-in tenant-deletion drill on a fresh default-profile rig. A pre-delete
#                             registry with the latest events must be held before Helm.
#                             A planted dcctl must get through Helm on that same pair.
#                             Both stores at latest must start and refuse token reuse.
#   hack/dr-rig.sh down       dcctl destroy the instance (when it still has local
#                             state), then delete the cluster, the object store and
#                             the rig's working directory
#   hack/dr-rig.sh selftest   NO cluster, no Docker, no Go: the area variant's repair judgements
#                             (hack/lib/area-rig.sh, each recorded defect red on exactly its own
#                             judgement), the three area controls on recorded evidence, the two
#                             independent area plants, the kubectl absence check and the
#                             tenant-deletion restore judge and plant
#
# DC_DRRIG_AREAS=automation turns on the AREA-ENABLED VARIANT: the instance is bootstrapped (and
# recovered) with the area, a DRAFT intent is seeded through it before the WAL is forced, and straight
# after the recovery bootstrap the area's four Secrets, its database login (present AND opened by the
# new password: a physical restore brings the login back with its OLD verifier), its readiness, the
# draft and a mint are each judged; then its credentials are removed and `dcctl upgrade` must repair
# them. With NO upgrade every judgement must be red. In `control` two more rebuilds omit one repair
# each. The missing mint Secret stops the chart. Skipping login repair leaves a role that allows LOGIN
# but rejects the new password. See "THE AREA-ENABLED VARIANT" below. A database-only restore (no roles) is not a
# procedure the product has; hack/intent-rig.sh simulates that shape in place (S5a/S5b).
#
# DC_DRRIG_BUILDINGS=1 turns on the BUILDING VARIANT: the instance gets buildings (a preview) and a
# volume for its objects. Before the disaster two versions of one building are published, each with its
# own picture, and `dcctl backup` exports the objects to the off-site directory. After the restore the
# judge (hack/lib/building-restore.py) must find the lab in buildingView even while only the databases
# are back. It must be red on both pictures then, green once `dcctl restore --only object-store`
# has run, red on the older picture alone when that file
# is taken away, and green after the same restore is run again. It needs python3.
#
# `all` is the one worth running. `restore` on its own reports a pass from a check
# whose ability to FAIL has not been demonstrated in this session — and a drill
# that cannot fail is the thing this rig exists to argue against.
#
# THIS IS A PHYSICAL RESTORE, AND THE ORDERING IS THE POINT
#
# The drill used to take a pg_dump and replay it with psql. That tests a logical
# export/import and says nothing about what the platform actually ships, which is
# CloudNativePG's Barman Cloud archive: a base backup plus a continuous stream of
# WAL, recovered by standing a new cluster up FROM the archive.
#
# So the base backup is taken BEFORE the secret is seeded, deliberately. If the
# order were reversed, the restore would be satisfied by the base backup alone and
# would never replay a single WAL segment — the drill would pass without ever
# exercising the mechanism it exists to test. Two things enforce it, because the
# order the code is written in is not an enforcement:
#
#   - scheduled base backups are SUSPENDED before the seed, and anything already
#     in flight is waited out. The chart's ScheduledBackup carries
#     `immediate: true`, so without this a second base backup can land after the
#     seed and quietly make the whole run vacuous;
#   - `up` refuses to continue unless a WAL segment that did not exist at the
#     moment of the forced switch has appeared in the bucket, AND no base backup
#     has appeared since the seed. The first is the segment carrying the seeded
#     row; the second is what stops anything else from being able to supply it.
#
# The object store is a MinIO container on the `kind` docker network — OUTSIDE
# the cluster, which is what makes it a backup at all. `disaster` deletes the
# cluster and leaves the container standing, exactly as an off-site bucket would
# outlive a datacentre.
#
# WHY THE CONTROL IS THE HARD PART
#
# It is easy to write a negative control that fails for the wrong reason. If the
# wrong-key run fails because the cluster did not come up, or the archive did not
# restore, or a flag was misspelled, the control "held" while testing nothing —
# and would hold just as happily against a positive path that was also broken.
#
# So the control asserts an EXACT exit code, imported from the tool rather than
# written out here (see load_exit_codes). drdrill separates its outcomes, and its
# decrypt-failure code means "the row is here, the run was not interrupted, the
# database still answers, the envelope is well formed, and this instance's key
# still cannot open it". Every other failure — no database, no key, no row, a
# damaged envelope — gets a different code, and the rig reports those as
# INCONCLUSIVE rather than as a control that held.
#
# The control's own premise is asserted BOTH ways with `dcctl secrets escrow
# verify`: the control instance must verify against the decoy artifact and must
# FAIL to verify against the real one. Without both, a decoy that was silently
# ignored would look exactly like a control that held.
#
# Requires: kind, kubectl, docker, jq, curl, `tofu` OR `terraform` on PATH (dcctl
# shells out to it), and a Go toolchain (the script builds dcctl and drdrill
# itself). A full run brings up four clusters (six with automation) and builds images for
# each — budget well over an hour, and run `down` afterwards.

set -euo pipefail

# Git Bash (MSYS) rewrites any argument that looks like a POSIX path before a native
# program sees it, so `docker run --mount ...,dst=/data` and `docker exec ... /data/x`
# reach docker as `C:/Program Files/Git/data/...` ("mount path must be absolute", rc 125).
# Exclude exactly the arguments this rig passes. A no-op on every other platform.
case "$(uname -s)" in
  MINGW* | MSYS* | CYGWIN*) export MSYS2_ARG_CONV_EXCL="type=volume;/data" ;;
esac

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '\033[0;37m    %s\033[0m\n' "$*"; }
fail() { printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }
# warn says something went wrong WITHOUT exiting — for the few steps (see cmd_down)
# where stopping would strand more than carrying on does.
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$*" >&2; }

# remove_instance_state deletes an instance's local state from BOTH layouts.
#
# 🔴 BOTH, AND THAT IS NOT BELT-AND-BRACES. Instances now live under
# ~/.devicechain/instances/<name>; a dcctl predating that wrote ~/.devicechain/<name>,
# and this rig runs both — it installs a BASELINE RELEASE and upgrades to the branch
# build. Removing only one location leaves the other behind, and a leftover state
# directory is precisely what makes the NEXT run's bootstrap incremental over
# infrastructure that no longer exists.
#
# The name is checked before it is interpolated: ${HOME:?} guards the home directory
# and says nothing about the instance, so an empty or path-shaped name would expand
# to the whole tree.
remove_instance_state() {
  local name="${1:-}"
  case "$name" in
    "" | . | .. | */* | *\\*) fail "refusing to remove state for instance name '$name'" ;;
  esac
  rm -rf "${HOME:?}/.devicechain/instances/$name" "${HOME:?}/.devicechain/$name"
}

# remove_cluster_state deletes dcctl's local state for the rig's kind cluster:
# ~/.devicechain/clusters/<kube-system UID>, where `dcctl install` keeps the cluster
# root's OpenTofu state and the cluster.json record.
#
# 🔴 IT IS KEYED ON THE CLUSTER'S UID, NOT ITS NAME, so it cannot be found by the name
# the rig knows. A deleted-and-recreated kind cluster wears the same context name and
# a new UID, which is exactly why dcctl keys it that way. So the directory is found two
# ways, both of which are needed:
#
#   - the UID of the cluster about to be deleted, passed in by delete_cluster while
#     the cluster still exists to be asked;
#   - every record whose cluster.json names this rig's context. That covers a cluster
#     deleted by an earlier run, or by hand, whose UID nobody can read any more.
#
# This rig owns its context name outright (devicechain-dr exists for nothing else), so
# once that cluster is gone no record naming it can describe a live cluster. A real
# total loss takes this state with the laptop; keeping it would leave `disaster`
# simulating less than it says.
remove_cluster_state() {
  local uid="${1:-}" dir clusters="${HOME:?}/.devicechain/clusters"
  if [[ -n "$uid" ]]; then
    case "$uid" in
      . | .. | */* | *\\*) fail "refusing to remove state for cluster UID '$uid'" ;;
    esac
    rm -rf "${clusters:?}/$uid"
  fi
  [[ -d "$clusters" ]] || return 0
  for dir in "$clusters"/*/; do
    [[ -f "$dir/cluster.json" ]] || continue
    if [[ "$(jq -r '.kubeContext // empty' "$dir/cluster.json" 2>/dev/null || true)" == "$kube_context" ]]; then
      rm -rf "${dir:?}"
    fi
  done
}

need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }
need_all() {
  local t
  if [[ -n "${buildings:-}" ]]; then building_py >/dev/null; need tar; fi
  for t in kind kubectl docker jq curl go make; do need "$t"; done
  # The area variant also makes a tenant member (openssl mints its password) and compares digests.
  if [[ -n "${area:-}" ]]; then need openssl; need sha256sum; fi
  # Either name will do — dcctl looks for both. Checked here rather than left to
  # surface from inside a bootstrap, where it reads as an infrastructure failure.
  command -v tofu >/dev/null 2>&1 || command -v terraform >/dev/null 2>&1 ||
    fail "neither tofu nor terraform is on PATH; dcctl install and bootstrap shell out to one of them"
}

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# ---------------------------------------------------------------------------
# THE AREA-ENABLED VARIANT (DC_DRRIG_AREAS=automation): the pure half
# ---------------------------------------------------------------------------
#
# An area-bound area (automation) holds four things of its own that a physical restore treats
# differently: its DATABASE LOGIN is a role on the relational store, so it comes back from the
# archive WITH THE VERIFIER IT HAD before the disaster; its four Secrets (mint credential, rdb login,
# runtime config, migrate config) lived in the old cluster's etcd, so they are simply GONE. The
# recovery bootstrap is what has to put that right: mint the Secrets again and re-password the login
# to match. The claim this variant tests is that it does, judged straight after the recovery
# bootstrap and before anything else touches the instance, and then that `dcctl upgrade` repairs the
# same credentials when they are lost again on the recovered instance.
#
# The judges are hack/lib/area-rig.sh's, shared with hack/intent-rig.sh (which simulates the OTHER
# shape of loss, a database-only restore with no roles, in place: its S5a/S5b). There is no logical
# (pg_dump) restore procedure in the product, and this rig does not invent one.
#
# shellcheck source=lib/area-rig.sh
. "$repo_root/hack/lib/area-rig.sh"
# The lib's evidence record, an associative array (declared again here so a reader of this file sees it).
declare -A AREA_EV

# The areas the variant knows how to seed and judge. automation is the one area-bound area with a stored
# object (a DRAFT intent) to seed through its own API; anything else is refused rather than half-judged.
DR_AREAS_SUPPORTED=(automation)

# The judgements each of the variant's negative controls must turn RED (ids of hack/lib/area-rig.sh).
#
#   MINT       omit ensureAreaMintSecrets. The chart refuses the missing mint Secret (r2a) before
#              applying a release. No login judgement can be inferred from that refusal.
#   LOGIN      omit only ensureAreaLogin, for automation's login alone. The archived role allows LOGIN
#              (r2e) but its old verifier rejects the new rdb password (r2f). The area cannot start or
#              serve the draft (r3, r4a).
#              The mint probe calls user-management directly with the new credential, so r4b stays green.
#   NOUPGRADE  the area's credentials (the four Secrets and the login) removed on the recovered
#              instance and `dcctl upgrade` NOT run: everything is red.
DR_PLANT_EXPECT="r2a"
DR_LOGINPLANT_EXPECT="r2f r3 r4a"
DR_LOGINPLANT_GREEN="r2a r2b r2c r2d r2e r4b"
DR_NOUPGRADE_EXPECT="r2a r2b r2c r2d r2e r2f r3 r4a r4b"

# dr_fn_body <name>: the source text of one top-level function of this file (the selftest runs before the
# later functions are defined, so it reads them rather than declare -f).
dr_fn_body() { sed -n "/^$1() {/,/^}/p" "${BASH_SOURCE[0]}"; }

# dr_variant_line <area>: the closing message says which drill this was, so an evidence collector cannot take
# the plain drill for the area-enabled one.
dr_variant_line() {
  if [[ -n "${1:-}" ]]; then
    echo "AREA-ENABLED VARIANT RAN: $1 (mint and login controls, repair upgrade and no-upgrade control judged)."
  else
    echo "AREA-ENABLED VARIANT DID NOT RUN (DC_DRRIG_AREAS is unset): this was the plain drill; it is NOT area evidence."
  fi
}

# dr_buildings_line <1|nothing>: the same for the building variant.
dr_buildings_line() {
  if [[ -n "${1:-}" ]]; then
    echo "BUILDING VARIANT RAN: two published versions, both pictures and the live lab judged, with both controls."
  else
    echo "BUILDING VARIANT DID NOT RUN (DC_DRRIG_BUILDINGS is not 1): this is NOT evidence about buildings."
  fi
}

# building_py <args...>: the building seed and judge; with no argument it only names the interpreter.
building_py() {
  local py
  py="$(command -v python3 || command -v python || true)"
  [[ -n "$py" ]] || fail "python3 is required but not on PATH"
  if (($# == 0)); then printf '%s' "$py"; return 0; fi
  "$py" -I -B "$repo_root/hack/lib/building-restore.py" "$@"
}

# dr_parse_areas <DC_DRRIG_AREAS> prints the one area the variant runs, or nothing for the plain drill.
# Comma or space separated; an unknown area, or more than one, is refused (status 1, the reason printed).
dr_parse_areas() {
  local raw="${1:-}" a out="" seen=" "
  for a in ${raw//,/ }; do
    [[ " ${DR_AREAS_SUPPORTED[*]} " == *" $a "* ]] ||
      { echo "DC_DRRIG_AREAS names '$a'; this drill seeds and judges only: ${DR_AREAS_SUPPORTED[*]}"; return 1; }
    [[ "$seen" != *" $a "* ]] || continue
    seen+="$a "
    [[ -z "$out" ]] || { echo "DC_DRRIG_AREAS names more than one area ('$raw'); the variant judges one"; return 1; }
    out="$a"
  done
  printf '%s' "$out"
}

# dr_plant_go <go file> <function> [<Go condition>]: the file with `return nil` planted as the first statement
# of that function (a one-line signature returning only error), so the function does nothing and reports
# success. With a condition, only for the calls it is true for.
# Exactly one site, or status 1: a plant that hit nothing is a control that tests nothing.
dr_plant_go() {
  awk -v fn="$2" -v cond="${3:-}" '
    { print }
    index($0, "func " fn "(") == 1 {
      n++
      if ($0 !~ /\) error \{[[:space:]]*$/) { bad = 1; next }
      plant = cond == "" ? "return nil" : "if " cond " { return nil }"
      print "\t" plant " // PLANTED by hack/dr-rig.sh: skip " fn
    }
    END {
      if (n != 1 || bad) {
        printf "dr_plant_go: %d site(s) for func %s%s\n", n, fn, (bad ? ", not returning only error" : "") > "/dev/stderr"
        exit 1
      }
    }
  ' "$1"
}

# The two steps a recovery bootstrap repairs an area-bound area with (backend/cli/bootstrap): the
# mint Secret is written when absent (helmInstall, before the release), and the login is (re)created
# with the rdb Secret's password (ensureInstanceDatabase, and every upgrade's admission).
# Each entry is a file, a function and, optionally, the condition of the omission. ensureAreaLogin serves every
# login of the instance, device-management's own included, so the omission names automation: skipping them all
# leaves device-management unready as well, and then nothing shows that the area's own repair matters.
DR_PLANT_SITES=(
  "backend/cli/bootstrap/areamintsecret.go ensureAreaMintSecrets"
  'backend/cli/bootstrap/areadbrole.go ensureAreaLogin l.Area == "automation"'
)
DR_FENCE_PLANT_SITE="backend/cli/bootstrap/restore_fences.go checkRestoreFences"
DR_FENCE_TENANT=dr-rig-fence

# Isolate the missing Secret. The chart refusal and the absence of a Deployment are checked separately.
dr_fixture_mint_planted() {
  area_ev_fixture_good
  AREA_EV[ev0]="0|||||||"
}
dr_fixture_planted() { # only the login repair was skipped
  area_ev_fixture_good
  AREA_EV[login_as]=""    # the restored role still has LOGIN but rejects the new password
  AREA_EV[pods_ready]=0
  AREA_EV[draft_now]=""
}
dr_fixture_noupgrade() { # the credentials removed on the recovered instance, no upgrade
  local i
  area_ev_fixture_good
  for i in 0 1 2 3; do AREA_EV[ev$i]="0|||||||"; done
  AREA_EV[role_login]=""
  AREA_EV[login_as]=""
  AREA_EV[pods_ready]=0
  AREA_EV[draft_now]=""
  AREA_EV[mint_status]=401
  AREA_EV[mint_body]='{}'
}

# dr_ids_all_in <ids> <reds>: every id of the first list is in the second.
dr_ids_all_in() {
  local id
  for id in $1; do [[ " $2 " == *" $id "* ]] || return 1; done
}

# dr_refused_for_missing_area_repair <area> <instance> <bootstrap output>: the recovery bootstrap whose area
# repair is planted out is refused AT THE CHART STEP, by the check that the mint Secret dcctl is supposed to
# have written before the release is there. Any other failure (a timeout, a different Secret, a wrong
# credential, a network error) is not this control's cause and must not be accepted as its evidence.
dr_refused_for_missing_area_repair() {
  local area="$1" instance="$2" out="$3" name="dci-$2-mint-$1"
  grep -qF -- "Install instance (Helm)" <<<"$out" &&
    grep -qE -- "reading the mint credential of ${area} from Secret [^ ]*/${name}, which dcctl writes before the release: .*secrets \"${name}\" not found" <<<"$out"
}

# awaitAreaMintRollouts names every stalled Deployment. Require only this area, with its one updated
# replica unready. A generic Helm deadline or a restart note from restartAreasOnNewLogins proves nothing.
dr_login_rollout_stalled() {
  local area="$1" instance="$2" out="$3" expected minted
  # The heading lists every mint credential that is new to the release, and each release may add one (fleet-ota,
  # board-report and fleet-commands are minted beside the area's). Require this area among them; the lines under
  # it name the Deployments that are unready.
  [[ "$out" =~ "by the mint credential of "([a-z0-9-]+(", "[a-z0-9-]+)*)" did not finish rolling in time:" ]] || return 1
  minted="${BASH_REMATCH[1]}"
  [[ ", $minted, " == *", $area, "* ]] || return 1
  expected="step \"Install instance (Helm)\": instance chart: the release succeeded, but the Deployments affected by the mint credential of $minted did not finish rolling in time:
  $area: 0 of 1 updated replicas ready (kubectl -n dci-$instance rollout status deployment/$area)"
  # dcctl can append its restart note after a blank line.
  local restart="area $area's database login generation changed, so dcctl patched its Deployment's pod template"
  local tail="${out#*"$expected"}"
  [[ "$out" == *"$expected" ]] && return 0
  [[ "$out" == *"$expected"$'\n\n'"$restart"* ]] || return 1
  [[ "$tail" =~ ^$'\n\n'"$restart"\ \(devicechain\.io/rdb-login-generation=[0-9a-f]+\)\ to\ restart\ its\ pods\ onto\ it,\ and\ did\ not\ wait\ for\ them\;\ follow\ it\ with\ kubectl\ -n\ dci-"$instance"\ rollout\ status\ deployment/"$area"$ ]]
}

# dr_password_rejected <role> <psql stderr>: the r2f red is the restored verifier refusing the NEW password,
# i.e. PostgreSQL's own password-authentication failure for THAT role. A transport failure (exec refused,
# no route, a pod that is not the primary, an empty read) also leaves r2f red, and is not this evidence.
dr_password_rejected() {
  grep -qF -- "password authentication failed for user \"$1\"" <<<"${2:-}"
}

# dr_login_cause <role> <exit status> <stdout> <stderr>: the verdict on ONE login attempt. The r2f red is only
# this control's if THAT attempt failed (a nonzero status, nothing on stdout) AND its stderr is PostgreSQL's
# own refusal of the password; a success, or a failure that never reached the database, is neither.
dr_login_cause() {
  [[ "${2:-}" =~ ^[0-9]+$ && "$2" != 0 && -z "${3:-}" ]] && dr_password_rejected "$1" "${4:-}"
}

# dr_login_attempt: the same real connection r2f makes (hack/lib/area-rig.sh role_login_as: the rdb Secret's
# password on stdin, over TCP from the CNPG primary), made ONCE, with its exit status, stdout and stderr kept
# in DR_LOGIN_RC, DR_LOGIN_OUT and DR_LOGIN_ERR. The judged evidence (r2f) and the cause both come from this
# one attempt. A failure to read the Secret or to start the exec is INCONCLUSIVE.
DR_LOGIN_RC="" DR_LOGIN_OUT="" DR_LOGIN_ERR=""
dr_login_attempt() {
  local pw errf
  find_pg
  pw="$(k -n "$namespace" get secret "$rdb_secret" -o json | jq -r --arg key "$rdb_key" '(.data // {})[$key] // empty' | base64 -d)" ||
    fail "AREA CONTROL INCONCLUSIVE: could not read the password in $rdb_secret"
  [[ -n "$pw" ]] || fail "AREA CONTROL INCONCLUSIVE: $rdb_secret holds no password"
  errf="$(mktemp "$rig_tmp/login-err.XXXXXX")"
  # pg_ns and pg_primary are set by find_pg (hack/lib/area-rig.sh); the psql script is single-quoted on purpose.
  # shellcheck disable=SC2154,SC2016
  DR_LOGIN_OUT="$(printf '%s\n' "$pw" | k -n "$pg_ns" exec -i "$pg_primary" -c postgres -- sh -c 'read -r PGPASSWORD; export PGPASSWORD; psql -h 127.0.0.1 -U "$1" -d "$2" -Atqc "SELECT current_user"' sh "$role" "$(rdb_db)" 2>"$errf")" && DR_LOGIN_RC=0 || DR_LOGIN_RC=$?
  DR_LOGIN_OUT="$(tr -d '\r' <<<"$DR_LOGIN_OUT")"
  DR_LOGIN_ERR="$(cat "$errf")"
  rm -f "$errf"
}

# dr_mint_absence_red <instance> <area> <mint Secret> <secret_ev line>: loads what was OBSERVED about the mint
# Secret into the shared judge's evidence and succeeds only if r2a (hack/lib/area-rig.sh) is RED on it.
dr_mint_absence_red() {
  AREA_EV=([instance]="$1" [area]="$2" [secret0]="$3" [ev0]="$4")
  ! area_repair_judgement r2a >/dev/null
}

# k_absent <kind> <name>: --ignore-not-found makes only a successful empty read evidence of absence.
k_absent() {
  local got
  got="$(k -n "$namespace" get "$1" "$2" --ignore-not-found -o name)" ||
    fail "AREA CONTROL INCONCLUSIVE: kubectl could not read $namespace/$1/$2"
  [[ -z "$got" ]]
}

# dr_restore_fence_held <tenant> <bootstrap exit> <bootstrap output> <Helm release records>.
# A completed deletion can have a standing or lifted event fence. Each has its own conflict message.
dr_restore_fence_held() {
  local tenant="$1" rc="$2" out="$3" releases="$4" line
  [[ "$rc" =~ ^[1-9][0-9]*$ && -z "$releases" ]] || return 1
  while IFS= read -r line; do
    case "$line" in
      *"restore held before Helm: standing event-store deletion fence for tenant \"$tenant\" at epoch "*" conflicts with the tenant registry"* | \
      *"restore held before Helm: lifted event-store deletion fence for tenant \"$tenant\" at epoch "*" has no deletion journal row in the tenant registry"*)
        return 0 ;;
    esac
  done <<<"$out"
  return 1
}

cmd_selftest() {
  say "selftest: area repair and restore fence judges, controls and plants; no cluster, no Docker, no Go"
  local reds out site file fn cond tmp
  area_repair_selftest
  building_py selftest || fail "selftest: the building judge"
  [[ "$(dr_buildings_line 1)" == *" RAN: "* && "$(dr_buildings_line "")" == *"DID NOT RUN"* ]] ||
    fail "selftest: the closing message does not say whether the building variant ran"
  grep -qxF '$(dr_buildings_line "$buildings")' "${BASH_SOURCE[0]}" || fail "selftest: the completion message does not call dr_buildings_line"
  # Every bootstrap that builds or recovers the instance carries the variant's flags.
  for fn in prepare_archive rebuild; do
    site="$(dr_fn_body "$fn")"
    [[ "$site" == *'building_args[@]'* && "$site" == *'cluster_args[@]'* ]] || fail "selftest: $fn bootstraps without the building variant's flags"
  done
  # The variant's areas.
  [[ -z "$(dr_parse_areas "")" ]] || fail "selftest: no DC_DRRIG_AREAS is not the plain drill"
  [[ "$(dr_parse_areas automation)" == automation ]] || fail "selftest: DC_DRRIG_AREAS=automation is not the automation variant"
  [[ "$(dr_parse_areas "automation,automation")" == automation ]] || fail "selftest: a repeated area is not one area"
  if out="$(dr_parse_areas "outbound-connectors")"; then fail "selftest: an area the variant cannot seed was accepted: '$out'"; fi
  if out="$(dr_parse_areas "automation,mcp")"; then fail "selftest: a second, unknown area was accepted: '$out'"; fi
  # Only a successful, empty get proves absence. Keep the stub local to this subshell.
  (
    local namespace=dci-drdrill
    k() { return 1; }
    if (k_absent secret missing) 2>/dev/null; then fail "selftest: a failed kubectl get proved absence"; fi
    k() { echo deployment.apps/automation; }
    if (k_absent deploy automation) 2>/dev/null; then fail "selftest: an existing Deployment was reported absent"; fi
    k() { return 0; }
    k_absent secret missing || fail "selftest: a successful empty get did not prove absence"
  )
  # The mint refusal stops before the release. Only the login plant reaches the live login probe.
  dr_fixture_mint_planted
  reds="$(area_repair_reds)"
  [[ "$reds" == "$DR_PLANT_EXPECT" ]] || fail "selftest: mint-only evidence red on '$reds', expected '$DR_PLANT_EXPECT'"
  dr_fixture_planted
  reds="$(area_repair_reds)"
  [[ "$reds" == "$DR_LOGINPLANT_EXPECT" ]] || fail "selftest: login-only evidence red on '$reds', expected '$DR_LOGINPLANT_EXPECT'"
  for site in $DR_LOGINPLANT_GREEN; do
    area_repair_judgement "$site" >/dev/null || fail "selftest: the login-only evidence turned the premise $site red"
  done
  dr_ids_all_in "${AREA_REPAIR_IDS[*]}" "$DR_LOGINPLANT_GREEN $DR_LOGINPLANT_EXPECT" ||
    fail "selftest: the login control omitted a repair judgement"
  dr_fixture_noupgrade
  reds="$(area_repair_reds)"
  dr_ids_all_in "$DR_NOUPGRADE_EXPECT" "$reds" || fail "selftest: the no-upgrade evidence is red on '$reds', not on all of '$DR_NOUPGRADE_EXPECT'"
  # A control whose plant did not take (the instance is in fact repaired) must NOT read as held.
  area_ev_fixture_good
  reds="$(area_repair_reds)"
  if dr_ids_all_in "$DR_PLANT_EXPECT" "$reds"; then fail "selftest: a repaired instance satisfies the mint-only control"; fi
  if dr_ids_all_in "$DR_LOGINPLANT_EXPECT" "$reds"; then fail "selftest: a repaired instance satisfies the login-only control"; fi
  if dr_ids_all_in "$DR_NOUPGRADE_EXPECT" "$reds"; then fail "selftest: a repaired instance satisfies the no-upgrade control"; fi
  # Each id a control names is a real judgement (a typo would be an expectation that can never be met).
  for site in $DR_PLANT_EXPECT $DR_LOGINPLANT_EXPECT $DR_LOGINPLANT_GREEN $DR_NOUPGRADE_EXPECT; do
    [[ " ${AREA_REPAIR_IDS[*]} " == *" $site "* ]] || fail "selftest: a control names '$site', which is not a repair judgement"
  done
  # The plant: exactly one site in each real source file, and a fixture with none, two, or a signature that
  # returns more than error, refused.
  for site in "${DR_PLANT_SITES[@]}" "$DR_FENCE_PLANT_SITE"; do
    read -r file fn cond <<<"$site"
    out="$(dr_plant_go "$repo_root/$file" "$fn" "$cond")" || fail "selftest: the plant does not take in $file ($fn)"
    [[ "$(grep -c 'PLANTED by hack/dr-rig.sh' <<<"$out")" == 1 ]] || fail "selftest: the plant in $file is not exactly one statement"
    [[ "$(wc -l <<<"$out")" == "$(($(wc -l <"$repo_root/$file") + 1))" ]] || fail "selftest: the plant changed more of $file than one inserted line"
  done
  # Every login of the instance goes through ensureAreaLogin, device-management's own too. The login plant
  # skips the area under test and nobody else.
  read -r file fn cond <<<"${DR_PLANT_SITES[1]}"
  out="$(dr_plant_go "$repo_root/$file" "$fn" "$cond")"
  for site in "${DR_AREAS_SUPPORTED[@]}"; do
    grep -qxF $'\tif l.Area == "'"$site"$'" { return nil } // PLANTED by hack/dr-rig.sh: skip '"$fn" <<<"$out" ||
      fail "selftest: the login plant is not limited to $site's login"
  done
  tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-dr-selftest.XXXXXX")"
  printf 'package x\n\nfunc other() error {\n\treturn nil\n}\n' >"$tmp/none.go"
  printf 'package x\n\nfunc f(a int) error {\n\treturn nil\n}\n\nfunc f(b int) error {\n\treturn nil\n}\n' >"$tmp/two.go"
  printf 'package x\n\nfunc f(a int) (int, error) {\n\treturn 0, nil\n}\n' >"$tmp/pair.go"
  if dr_plant_go "$tmp/none.go" f >/dev/null 2>&1; then fail "selftest: a plant with no site was accepted"; fi
  if dr_plant_go "$tmp/two.go" f >/dev/null 2>&1; then fail "selftest: a plant with two sites was accepted"; fi
  if dr_plant_go "$tmp/pair.go" f >/dev/null 2>&1; then fail "selftest: a plant into a function returning more than error was accepted"; fi
  # The area control's cause check: the real refusal is accepted, any other failure is not.
  local refusal='failed.
Error: step "Install instance (Helm)": instance chart: reading the mint credential of automation from Secret dci-drdrill/dci-drdrill-mint-automation, which dcctl writes before the release: secrets "dci-drdrill-mint-automation" not found'
  dr_refused_for_missing_area_repair automation drdrill "$refusal" || fail "selftest: the chart step's refusal for the missing mint Secret was not accepted"
  if dr_refused_for_missing_area_repair automation drdrill 'Error: step "Install instance (Helm)": context deadline exceeded'; then fail "selftest: a timeout was accepted as the missing-repair refusal"; fi
  if dr_refused_for_missing_area_repair automation drdrill "${refusal//automation/mcp}"; then fail "selftest: another area's refusal was accepted"; fi
  if dr_refused_for_missing_area_repair automation drdrill "${refusal//drdrill/other}"; then fail "selftest: another instance's refusal was accepted"; fi
  if dr_refused_for_missing_area_repair automation drdrill 'Error: step "Create the instance namespace": reading the mint credential of automation from Secret dci-drdrill/dci-drdrill-mint-automation, which dcctl writes before the release: secrets "dci-drdrill-mint-automation" not found'; then fail "selftest: a refusal at another step was accepted"; fi
  if dr_refused_for_missing_area_repair automation drdrill ''; then fail "selftest: no output was accepted as a refusal"; fi
  # Only the rollout wait naming this Deployment alone can explain the login plant's failure.
  local stalled='Error: step "Install instance (Helm)": instance chart: the release succeeded, but the Deployments affected by the mint credential of automation, fleet-ota did not finish rolling in time:
  automation: 0 of 1 updated replicas ready (kubectl -n dci-drdrill rollout status deployment/automation)'
  dr_login_rollout_stalled automation drdrill "$stalled" || fail "selftest: the automation readiness failure was refused"
  dr_login_rollout_stalled automation drdrill "${stalled/automation, fleet-ota/automation, board-report, fleet-commands, fleet-ota}" || fail "selftest: a release that mints more credentials was refused"
  local restart="area automation's database login generation changed, so dcctl patched its Deployment's pod template (devicechain.io/rdb-login-generation=0123456789abcdef) to restart its pods onto it, and did not wait for them; follow it with kubectl -n dci-drdrill rollout status deployment/automation"
  dr_login_rollout_stalled automation drdrill "$stalled"$'\n\n'"$restart" || fail "selftest: readiness failure with restart note was refused"
  # A plant of a stamped candidate carries the candidate's own stamps: an upgrade by the candidate refuses a cluster
  # installed by an older dcctl, and Deployments that do not pin the digests of its release.
  (
    local work="$tmp" flags="-X x/cmd.Version=2.0.0-rc.2 -X x/bootstrap.DefaultReleaseManifest=a-manifest"
    eval "$(dr_fn_body build_planted_dcctl)"
    eval "$(dr_fn_body winpath)"
    # shellcheck disable=SC2329 # called by build_planted_dcctl
    go() { if [[ "$1" == version ]]; then printf '\tbuild\t-compiler=gc\n\tbuild\t-ldflags="%s"\n\tbuild\tGOOS=linux\n' "$flags"; fi; }
    # shellcheck disable=SC2329 # called by build_planted_dcctl
    make() {
      printf '%s\n' "$@" >"$tmp/make-args"
      printf '#!/bin/sh\n' >"$tmp/planted/bin/dcctl"
      chmod +x "$tmp/planted/bin/dcctl"
    }
    DC_RIG_STAMPED_CLI=candidate build_planted_dcctl "${DR_PLANT_SITES[1]}"
    grep -qxF -- "LDFLAGS=$flags" "$tmp/make-args" || fail "selftest: a planted build of a stamped candidate does not carry its stamps"
    DC_RIG_STAMPED_CLI="" build_planted_dcctl "${DR_PLANT_SITES[1]}"
    if grep -q LDFLAGS "$tmp/make-args"; then fail "selftest: a planted source build was given stamps"; fi
    flags="-s -w"
    if (DC_RIG_STAMPED_CLI=candidate build_planted_dcctl "${DR_PLANT_SITES[1]}") 2>/dev/null; then fail "selftest: a candidate without a release manifest was planted"; fi
  )
  # The mint control feeds its OBSERVATION into the shared judge: absence is red on r2a, a present stamped Secret is not.
  dr_mint_absence_red drdrill automation dci-drdrill-mint-automation "0|||||||" || fail "selftest: an observed absent mint Secret did not turn r2a red"
  if dr_mint_absence_red drdrill automation dci-drdrill-mint-automation "1|automation|dcctl|instance|drdrill|uid-1|41|"; then fail "selftest: a present, stamped mint Secret turned r2a red"; fi
  if dr_mint_absence_red drdrill automation dci-drdrill-mint-automation ""; then :; else fail "selftest: an empty observation was not red on r2a"; fi
  [[ "$(dr_fn_body area_plant_control)" == *dr_mint_absence_red* && "$(dr_fn_body area_plant_control)" == *"area_red"*"area_repair_judgement r2a"* ]] ||
    fail "selftest: the live mint control no longer runs the shared judge r2a"
  # One login attempt is the evidence for both r2f and the cause.
  local pwerr='psql: error: connection to server at "127.0.0.1", port 5432 failed: FATAL:  password authentication failed for user "automation_login"'
  dr_login_cause automation_login 2 "" "$pwerr" || fail "selftest: a failed attempt with PostgreSQL's refusal was not accepted"
  if dr_login_cause automation_login 0 "" "$pwerr"; then fail "selftest: a SUCCEEDED attempt was accepted as the password refusal"; fi
  if dr_login_cause automation_login 0 "automation_login" "$pwerr"; then fail "selftest: a login that returned a user was accepted as refused"; fi
  if dr_login_cause automation_login "" "" "$pwerr"; then fail "selftest: an attempt with no exit status was accepted"; fi
  if dr_login_cause automation_login 1 "" 'error: unable to upgrade connection: container not found ("postgres")'; then fail "selftest: a transport failure was accepted as the password refusal"; fi
  [[ "$(dr_fn_body dr_login_attempt)" != *"exit 0"* ]] || fail "selftest: the login attempt discards psql's exit status"
  [[ "$(dr_fn_body area_login_plant_control)" == *dr_login_attempt* && "$(dr_fn_body area_login_plant_control)" != *dr_login_attempt_stderr* ]] ||
    fail "selftest: the login control does not use its single judged attempt"
  [[ "$(dr_variant_line automation)" == *"VARIANT RAN: automation"* && "$(dr_variant_line "")" == *"DID NOT RUN"* ]] || fail "selftest: the final message does not say whether the area variant ran"
  grep -qxF '$(dr_variant_line "$area")"' "${BASH_SOURCE[0]}" || fail "selftest: the completion message does not call dr_variant_line"
  dr_password_rejected automation_login 'psql: error: connection to server at "127.0.0.1", port 5432 failed: FATAL:  password authentication failed for user "automation_login"' ||
    fail "selftest: PostgreSQL's own password refusal was not accepted"
  for out in "" 'error: unable to upgrade connection: container not found ("postgres")' \
    'psql: error: connection to server at "127.0.0.1", port 5432 failed: Connection refused' \
    'psql: error: connection to server at "127.0.0.1", port 5432 failed: FATAL:  password authentication failed for user "other"' \
    'psql: error: FATAL:  role "automation_login" does not exist'; do
    if dr_password_rejected automation_login "$out"; then fail "selftest: accepted a non-password failure as the restored verifier's refusal: $out"; fi
  done
  for out in "$restart" "$stalled"$'\n\n'"$restart"$'\nother failure' "$stalled"$'\n\n'"${restart/(devicechain.io\/rdb-login-generation=0123456789abcdef)/(anything at all)}" "" "$refusal" 'Error: step "Install instance (Helm)": instance chart: context deadline exceeded' \
    "${stalled/automation, fleet-ota/board-report, fleet-ota}" "${stalled//automation/mcp}" "${stalled//drdrill/other}" "${stalled/0 of 1/1 of 1}" \
    "${stalled/Install instance (Helm)/Other}" "$stalled"$'\n  user-management: 0 of 1 updated replicas ready' \
    "$stalled"$'\n  device-management: 0 of 1 updated replicas ready (kubectl -n dci-drdrill rollout status deployment/device-management)'; do
    if dr_login_rollout_stalled automation drdrill "$out"; then fail "selftest: accepted an unrelated readiness failure: $out"; fi
  done
  # Offline records in the same shape as the live judgement. Even a failed release counts as present.
  local lifted='Error: restore held before Helm: lifted event-store deletion fence for tenant "dr-rig-fence" at epoch 1798027200.000000 has no deletion journal row in the tenant registry.'
  local standing='Error: restore held before Helm: standing event-store deletion fence for tenant "dr-rig-fence" at epoch 1798027200.000000 conflicts with the tenant registry.'
  local release='secret/sh.helm.release.v1.dc-drdrill.v1'
  dr_restore_fence_held dr-rig-fence 1 "$lifted" '' || fail "selftest: lifted fence refusal was missed"
  dr_restore_fence_held dr-rig-fence 1 "$standing" '' || fail "selftest: standing fence refusal was missed"
  if dr_restore_fence_held dr-rig-fence 0 'DeviceChain bootstrap summary' "$release"; then
    fail "selftest: bootstrap reaching Helm after the fence check was planted out passed the judge"
  fi
  if dr_restore_fence_held dr-rig-fence 1 "$lifted" "$release"; then fail "selftest: a release survived the held restore"; fi
  if dr_restore_fence_held dr-rig-fence 0 "$lifted" ''; then fail "selftest: a successful bootstrap passed as held"; fi
  for out in "${lifted/dr-rig-fence/other-tenant}" 'Error: restore held before Helm: waiting for a promoted primary' "${standing/restore held before Helm: /}"; do
    if dr_restore_fence_held dr-rig-fence 1 "$out" ''; then fail "selftest: accepted an unrelated restore failure: $out"; fi
  done
  rm -rf "${tmp:?}"
  # The file itself: LF-only, so a shebang survives a Windows editor.
  [[ "$(tr -cd '\r' <"${BASH_SOURCE[0]}" | wc -c | tr -d ' ')" == 0 ]] || fail "selftest: ${BASH_SOURCE[0]} has CR characters"
  say "SELFTEST PASSED: area repair and restore fence judgements, plants and kubectl absence"
}

if [[ "${1:-}" == selftest ]]; then
  cmd_selftest
  exit 0
fi
# NOT configurable: kind takes the cluster name from the top-level `name:` in the
# config file in preference to --name, so a variable here would name the context
# one thing and the cluster another. Change both or neither.
cluster="devicechain-dr"
kind_config="$repo_root/deploy/local/kind-cluster-dr.yaml"
instance="${DC_DR_INSTANCE:-drdrill}"
kube_context="kind-$cluster"

# The ingress host:port the drill reaches the platform's API on, and the scheme.
#
# 🔴 HTTPS, and that is load-bearing rather than cosmetic. `dcctl install
# --compact` sets NoTLS by itself, and NoTLS means no cert-manager, and the
# database backup plugin needs cert-manager — so a compact install without an
# explicit `--no-tls=false` reports `Backups: NONE` and archives nothing, and every
# instance bootstrapped onto it inherits that. The old rig passed
# `--compact --no-tls` and every drill it ever ran had backups switched off.
# Keeping TLS on is what makes this drill possible at all, and the port and scheme
# here have to follow it.
api_server="localhost:18443"
api_scheme="https"
# Local port the Postgres forward binds for the drill's own connection.
pg_local_port="${DC_DR_PG_PORT:-15432}"
# ...and the event store's, which is a SECOND server on a second forward. Two
# ports, never one reused: the halves are separate connections to separate
# databases, and sharing a port would make a stale forward from one half look like
# a live one to the other.
event_pg_port="${DC_DR_TSDB_PORT:-15433}"

# The CNPG Cluster whose archive the drill restores from, and the archive's
# serverName within the bucket. They are the same string on a first install: the
# barman plugin defaults serverName to the cluster name, so the objects land under
# <bucket>/dc-rdb/. A RESTORED cluster deliberately archives to a different
# serverName, which is why a relational restore has to name the SOURCE explicitly
# rather than infer it. dcctl chooses the recovered store's own DESTINATION by itself
# and offers no flag for it, so this is the only half the rig supplies.
rdb_cluster="dc-rdb"
rdb_source="$rdb_cluster"

# The event store is the SECOND half of the instance, and the second half of the
# drill (ADR-028). It is a separate CNPG Cluster, in a separate bucket, restored
# by a separate operation — because they really are two operations: a core-only restore
# yields an operational instance with no history, and an event-only restore yields
# history with no control plane. This rig now does both at once, which is the
# harder case and the one an operator rebuilding after a total loss performs.
tsdb_cluster="dc-tsdb"
# 🔴 THE EVENT STORE'S SOURCE IS READ FROM THE CLUSTER, NOT NAMED HERE. Unlike the
# relational store, which archives under its own name, a fresh event store archives
# under a path of its own instance AND generation (dc-tsdb-<instance>-<uid>): every
# instance's event store shares one bucket, and a rebuilt instance must not meet the
# archive its previous generation left there. So `up` reads the path the live Cluster
# archives under and records it with the other off-site material; every later phase
# reads it back. See tsdb_source.

# 🔴 Everything the rig does to an archive is now per-STORE, and these three
# lookups are how. The alternative — a second copy of take_base_backup,
# force_wal_archive and the completeness gate with `rdb` swapped for `tsdb` — is
# the shape that lets one copy silently stop covering what the other does. The
# event half was added by parameterising, not by duplicating, for exactly that
# reason.
#
# store_service is the Service each store's primary is reached through, and it is
# NOT derivable from the cluster name: `dc-postgresql` and `dc-timescaledb-single`
# are the aliases the platform has always used, declared as CNPG managed services
# so the operator keeps them pointed at the primary (see pg_pod).
#
# They RETURN NON-ZERO on an unknown store rather than calling `fail`. `fail`
# exits, and these are called almost entirely inside command substitution where an
# exit kills only the subshell — so it would abort nothing and report nothing. The
# startup check below is what turns an unknown store into a stopped run.
store_bucket() { case "$1" in rdb) printf '%s' "$bucket_rdb" ;; tsdb) printf '%s' "$bucket_tsdb" ;; *) return 1 ;; esac; }
store_source() { case "$1" in rdb) printf '%s' "$rdb_source" ;; tsdb) tsdb_source ;; *) return 1 ;; esac; }
store_cluster() { case "$1" in rdb) printf '%s' "$rdb_cluster" ;; tsdb) printf '%s' "$tsdb_cluster" ;; *) return 1 ;; esac; }
store_service() { case "$1" in rdb) printf '%s' "dc-postgresql" ;; tsdb) printf '%s' "dc-timescaledb-single" ;; *) return 1 ;; esac; }
# instance_namespace is the one place this rig spells an instance's namespace, mirroring
# instanceNamespace() in backend/cli/bootstrap/instancenamespace.go: the instance id behind
# a `dci-` prefix, so an instance can never be named onto a namespace the cluster itself
# owns (`monitoring`, `cert-manager`, …).
#
# 🔴 THE ID IS NOT THE NAMESPACE, AND IT KEEPS ITS OTHER JOBS. The relational database and
# its login, the `dc-<id>` Helm release, the `dci-<id>-…` Secret names, the WAL archive
# path, the `devicechain.io/instance` label VALUE and ~/.devicechain/instances/<id> are all
# still the bare id. Only a NAMESPACE comes through here.
#
# 🔴 IT IS NOT THE `dci-` IN `dci-<instance>-config`. That prefixes object NAMES, is older,
# and means something else — `dci-drdrill-config` is not "the namespace plus -config". Both
# appear on one line in instance_config below; they are two prefixes that are spelled alike
# and are not the same thing.
instance_namespace() { printf '%s' "dci-$instance"; }

# store_namespace is where each store's Cluster, pods, backups and Services live: the
# relational store is the CLUSTER's, in the shared namespace; the event store is the
# INSTANCE's, in the instance's own. Every kubectl call about a store goes through it —
# a store looked for in the wrong namespace reads as a store that is not there.
store_namespace() { case "$1" in rdb) printf '%s' "dc-system" ;; tsdb) instance_namespace ;; *) return 1 ;; esac; }

# The stores the drill seeds, archives, destroys and restores. Written as a list
# so that adding a third store is one entry rather than an audit of every loop.
stores=(rdb tsdb)

# The rig's working directory stands in for OFF-SITE storage: the escrow artifact,
# the receipt and the object store's credentials all have to survive the
# destruction of both the cluster and ~/.devicechain/instances/<instance>. It
# therefore lives outside both, and `disaster` deliberately does not touch it.
work="${DC_DR_WORK:-$HOME/.devicechain-dr-rig}"
tsdb_source_file="$work/tsdb-archive-path"

# The event store's recorded archive path. Before `up` has recorded one it prints a
# placeholder that names no archive, so a phase run too early fails on a path that
# plainly does not exist instead of on `dc-tsdb`, which looks like it should.
tsdb_source() {
  if [[ -s "$tsdb_source_file" ]]; then
    cat "$tsdb_source_file"
  else
    printf '%s' "unrecorded-run-up-first"
  fi
}

# record_tsdb_source reads the serverName the live event store's WAL archiver uses.
record_tsdb_source() {
  local path
  path="$(kubectl --context "$kube_context" -n "$(store_namespace tsdb)" get clusters.postgresql.cnpg.io "$tsdb_cluster" -o json |
    jq -r '[.spec.plugins[]? | select(.isWALArchiver == true) | .parameters.serverName // empty][0] // empty')" ||
    fail "could not read the event store's archive path from Cluster $tsdb_cluster"
  [[ -n "$path" ]] || fail "Cluster $tsdb_cluster names no archive path of its own; the restore
would have nothing to recover from"
  printf '%s' "$path" >"$tsdb_source_file"
  note "event store archives under: $path"
}
escrow_file="$work/rootkey.escrow"
decoy_file="$work/decoy.escrow"
receipt_file="$work/receipt.json"
# Per-store, because the two archives advance independently and a shared baseline
# would let one store's fresh segment satisfy the other store's completeness gate
# — which is a false pass in the direction that matters.
wal_baseline_file() { printf '%s/wal-at-seed-%s.txt' "$work" "$1"; }
base_baseline_file() { printf '%s/base-backups-at-seed-%s.txt' "$work" "$1"; }
minio_env_file="$work/minio.env"
backup_creds_file="$work/backup-credentials.json"

# The off-cluster object store. A container on the `kind` docker network, so the
# cluster can reach it by name and it survives `kind delete cluster`.
minio_container="devicechain-dr-minio"
# 🔴 THE SAME IMAGE A DEFAULT INSTALL RUNS IN-CLUSTER, read from the object store
# module's own default rather than copied. This rig's whole claim is that a secret
# seeded before a restore still decrypts after one; that claim is only about a
# known object store if the store is the same bytes twice, and a drill of
# different bytes proves nothing about the ones production runs. A second copy of
# the pin is exactly how that went wrong before: this file held its own digest of
# an image the registry later withdrew, and the drill could not start.
#
# hack/lib/object-store-image.sh is the one shell reader of that default. It is
# called HERE, in the main shell, not inside `$(...)`: `fail` in a command
# substitution kills only the subshell (see the store-table note below), and the
# drill would then go on to hand docker an empty reference far from the cause.
# shellcheck source=lib/object-store-image.sh
. "$repo_root/hack/lib/object-store-image.sh"
object_store_module="$repo_root/$OBJECT_STORE_MODULE_REL"
read_object_store_image() {
  minio_image="$(object_store_image_from "$object_store_module")"
  [[ "$minio_image" =~ $OBJECT_STORE_IMAGE_PATTERN ]] ||
    fail "could not read a digest-pinned image from the object store module ($object_store_module);
read \"$minio_image\". The drill runs the image a default install runs, so it will not guess one."
}
read_object_store_image
# Data on a named volume, never the container's own filesystem: the image ships
# /data/.minio.sys inside its layers, and MinIO run on that reports "Rename across
# devices not allowed ... drive may be faulty" at start. A DR drill must not start
# on a store logging that. The volume is created from the image's /data (docker
# copies it in), which is also what makes /data writable for the image's user —
# do NOT add volume-nocopy. `down` removes it with the container. Same bytes is
# not same runtime: this container runs as the image's own user (65532), the
# in-cluster pod as 1000, which is immaterial to what the drill measures.
minio_volume="${minio_container}-data"
minio_network="kind"
bucket_rdb="$instance-rdb"
bucket_tsdb="$instance-tsdb"

# 🔴 THE STORE TABLE IS VALIDATED HERE, and it has to be HERE — after the bucket
# names above, because store_bucket reads them and `set -u` makes an early call a
# fatal "unbound variable" at startup. That is not hypothetical: this block was
# first placed next to $stores, 50 lines before bucket_rdb exists, and it broke
# every subcommand. It was caught by trying to MUTATE it — `bash -n` cannot see a
# runtime unbound variable, and no amount of reading it had.
#
# It exists because the `fail` inside those four lookups cannot stop anything
# where they are actually used.
#
# They are called almost exclusively inside command substitution, and `fail`'s
# `exit 1` kills only the subshell. In archive_base_backups/archive_wal_segments a
# trailing `|| true` then swallows it and the path becomes `/data//…`, so the
# listing comes back empty and the caller misdiagnoses ("no base backup", or a WAL
# wait that times out). The worst case is quiesce_base_backups: a failed
# store_cluster expands to empty, jq happily counts the in-flight backups of a
# cluster named "" (always zero), and the ordering gate — the one whose comment
# says it "closes the race that would make this whole drill VACUOUS" — waives
# itself for that store while a red FAIL banner scrolls past unacted-on.
#
# Unreachable while this list matches the case arms. But the comment above invites
# adding a third entry, which is exactly the action that arms it, so the list is
# checked against the lookups once, here, in the main shell where `fail` works.
for _store in "${stores[@]}"; do
  for _lookup in store_bucket store_source store_cluster store_service store_namespace; do
    "$_lookup" "$_store" >/dev/null ||
      fail "store \"$_store\" is in \$stores but $_lookup does not know it. Add it to that
case statement: left as it is, the lookup fails inside a command substitution,
which cannot abort the run — it yields an empty string and the drill proceeds
against a path or a cluster name that does not exist."
  done
done
unset _store _lookup

# A fixed throwaway passphrase. This is a rig whose instances exist to be
# destroyed; the passphrase is not protecting anything, and prompting would stop
# the run dead in CI. A real instance takes this from a secret manager — see
# docs/deployment/disaster-recovery.md.
export DCCTL_ESCROW_PASSPHRASE="${DCCTL_ESCROW_PASSPHRASE:-dr-rig-throwaway-passphrase}"

# GOEXE is ".exe" on Windows and empty elsewhere, matching backend/cli/Makefile.
dcctl="${DC_RIG_STAMPED_CLI:-$repo_root/backend/cli/build/dcctl$(go env GOEXE)}"
drdrill="$work/bin/drdrill"

# load_exit_codes imports drdrill's exit-code taxonomy instead of repeating it.
#
# The codes are the interface between the tool and this script, and an interface
# written out as bare literals in shell is not one: renaming the decrypt-failure
# code in Go would leave every Go test green, every build clean, and this script's
# negative control reporting INCONCLUSIVE forever — which reads as an environment
# problem, not as a broken rig.
load_exit_codes() {
  local defs
  defs="$("$drdrill" codes)" || fail "drdrill could not report its exit codes"
  eval "$defs"
  [[ -n "${DRDRILL_EXIT_DECRYPT_FAILED:-}" ]] || fail "drdrill reported no decrypt-failure exit code"
  # The event half's two, checked for the same reason: both are compared against
  # in cmd_control, and an unset one expands to the empty string, which no exit
  # code ever equals — so every branch would fall through to INCONCLUSIVE forever,
  # silently, and read as an environment problem.
  [[ -n "${DRDRILL_EXIT_NOT_FOUND:-}" ]] || fail "drdrill reported no not-found exit code"
  [[ -n "${DRDRILL_EXIT_TIMESCALE_BROKEN:-}" ]] || fail "drdrill reported no timescale-broken exit code"
}

# Image source: HEAD, built from source, BY DEFAULT — for the same reason the A0
# HA rig gives. The drill's positive result depends on the deployed services
# holding the ADR-059 secret store as it exists in the working tree; running
# published images would test a different platform than the one under review, and
# the confound would be invisible in the output. DC_VERSION=<tag> deliberately
# checks a published release instead, which is a different and also useful run.
#
# 🔑 There is no third option. `--version dev` is REFUSED — "this dcctl build has
# no pinned image version" — so the rig cannot skip the build by reusing images it
# already pushed to the local registry under a tag. Every bootstrap in a full run
# pays for a ko build.
if [[ -n "${DC_VERSION:-}" ]]; then
  image_args=(--version "$DC_VERSION")
else
  image_args=(--build)
fi

# ---------------------------------------------------------------------------
# THE AREA-ENABLED VARIANT (DC_DRRIG_AREAS=automation): configuration and the cluster half
# ---------------------------------------------------------------------------
#
# Off unless DC_DRRIG_AREAS names an area; with it unset this drill is exactly what it was. With it:
#
#   up        bootstraps WITH --enable-area automation, then (after the telemetry seed, before the WAL
#             is forced, so the row lives only in archived WAL like everything else seeded) creates a
#             tenant with an intent-authoring role and a DRAFT intent through automation's own API, and
#             judges the ORIGINAL instance green on every repair judgement (so a red later is the
#             restore's, not the instance's)
#   restore   the recovery bootstrap also names the area. STRAIGHT AFTER IT, before any other step: the
#             four Secrets present and stamped (r2a-d), the login present (r2e) AND opened by the new
#             rdb Secret's password (r2f), the area Ready (r3), the DRAFT read back unchanged (r4a), a
#             mint returning a token (r4b), and the mint credential a NEW one. After the drill passes:
#             the four Secrets and the login are removed, the pods restarted, every judgement must be
#             RED (the no-upgrade control), then `dcctl upgrade` and every judgement GREEN again
#   control   two more rebuilds (four total), each with one omission built by go build -overlay.
#             MINT: the chart refuses the missing mint Secret. Both the Secret and Deployment must be
#             absent. LOGIN: all four Secrets, the restored role and the direct mint must be green.
#             The new password, pod readiness and draft read must be red. A clean upgrade must turn
#             every judgement green again, including the original draft digest.
#
# With maxUnavailable=1 on the fresh login-only install, Helm hands off to dcctl's rollout wait, which names
# automation alone as unready. A generic timeout is inconclusive.
area="$(dr_parse_areas "${DC_DRRIG_AREAS:-}")" || fail "$area"
area_args=()
if [[ -n "$area" ]]; then
  area_args=(--enable-area "$area")
  namespace="$(instance_namespace)"
  # The ones this file uses, declared here and set by area_rig_names (hack/lib/area-rig.sh).
  role="" mint_secret="" mint_key="" rdb_secret="" rdb_key="" all_secrets=()
  area_rig_names
  # Off-site, like the escrow artifact: the member's password and the draft's digest outlive the cluster.
  state_dir="$work/area"
  area_tenant="${DC_DR_AREA_TENANT:-drdrill-intents}"
  area_draft="dr-rig-draft"
  # Read by hack/lib/area-rig.sh (gql, make_tenant, enter, mint_probe), which shellcheck does not follow.
  # shellcheck disable=SC2034
  member_role="dr-rig-intent-role"
  # shellcheck disable=SC2034
  um="$api_scheme://$api_server/api/user-management"
  # shellcheck disable=SC2034
  auto="$api_scheme://$api_server/api/$area"
  # shellcheck disable=SC2034
  um_internal_port="${DC_DR_UM_INTERNAL_PORT:-8082}"
  # shellcheck disable=SC2034
  curl_image="${DC_DR_CURL_IMAGE:-$AREA_RIG_CURL_IMAGE}"
  # shellcheck disable=SC2034
  admin_token=""
  # shellcheck disable=SC2034
  tenant_token=""
  rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-dr-area.XXXXXX")"
  # One tag for every image this run builds, so `dcctl upgrade --version` can name the release the recovery
  # bootstrap deployed (upgrade has no --build). Kept with the off-site material: it outlives the disaster.
  if [[ -z "${DC_VERSION:-}" ]]; then
    mkdir -p "$work"
    [[ -s "$work/image-tag" ]] || printf 'dr-%s-%s\n' "$(git -C "$repo_root" rev-parse --short=8 HEAD)" "$(date -u +%Y%m%dT%H%M%SZ)" >"$work/image-tag"
    image_args=(--build --version "$(cat "$work/image-tag")")
  fi
fi
upgrade_version() { if [[ -n "${DC_VERSION:-}" ]]; then printf '%s' "$DC_VERSION"; else cat "$work/image-tag"; fi; }

# The lib's cluster half reads the cluster through these.
k() { kubectl --context "$kube_context" "$@"; }
# -k, as wait_for_api and drdrill do: the instance's certificate is cert-manager's self-signed issuer's, and
# what is under test here is the area's repair, not TLS trust.
curl_api() { curl -sS -k "$@"; }
winpath() { if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s' "$1"; fi; }

area_cleanup() { [[ -z "${rig_tmp:-}" ]] || rm -rf "${rig_tmp:?}"; }

# area_green <label> <judge...>: the judge must be GREEN. area_red: the planted defect is in place and the
# judge must be RED; a judge that stays green is a control that did not hold, which stops the run.
area_green() {
  local label="$1" out
  shift
  out="$("$@")" || fail "$label: $out"
  note "PASS $(scrub_str "$label: $out")"
}
area_red() {
  local label="$1" out
  shift
  if out="$("$@")"; then fail "THE AREA CONTROL DID NOT HOLD: $label: the judge stayed GREEN on the planted defect: $out"; fi
  [[ -n "$out" ]] || fail "$label: the judge went red but said nothing about why"
  note "RED (as designed) $(scrub_str "$label: $out")"
}
# area_premise <label> <got> <want>: the evidence under a control is the planted state and not something else.
area_premise() {
  [[ -n "${3:-}" && "${2:-}" == "$3" ]] || fail "AREA CONTROL INCONCLUSIVE: $1 is '${2:-}', wanted '$3'. A red below would be about that, not about the repair."
}
area_saved_draft() { cat "$state_dir/draft-digest" 2>/dev/null || true; }
area_judge_all_green() { # <context> [credential file]
  local id
  area_repair_gather "$area_tenant" "$area_draft" "$(area_saved_draft)" "${2:-}"
  for id in "${AREA_REPAIR_IDS[@]}"; do area_green "$1: $(area_repair_label "$id")" area_repair_judgement "$id"; done
}
cred_digest() { if [[ -s "$1" ]]; then sha256sum "$1" | cut -c1-16; fi; }

# area_seed (up): the tenant, its DRAFT, the credential as it is before the disaster, and the baseline.
area_seed() {
  [[ -n "$area" ]] || return 0
  say "seeding a DRAFT intent through $area's own API (DC_DRRIG_AREAS=$area)"
  mkdir -p "$state_dir"
  chmod 700 "$state_dir" 2>/dev/null || true
  wait_for 300 "$area Ready" automation_ready
  wait_for_api "$area"
  admin_login
  make_tenant "$area_tenant"
  create_draft "$area_tenant" "$area_draft"
  local d
  d="$(draft_digest "$area_tenant" "$area_draft")"
  [[ -n "$d" ]] || fail "the DRAFT intent $area_draft did not read back from $area"
  printf '%s\n' "$d" >"$state_dir/draft-digest"
  secret_value_to "$mint_secret" "$mint_key" "$state_dir/mint-before"
  [[ -s "$state_dir/mint-before" ]] || fail "could not keep the $area mint credential as it is before the disaster"
  note "DRAFT $area_draft in tenant $area_tenant (digest $d)"
  area_judge_all_green "the ORIGINAL instance"
}

# area_after_recovery (restore): judged STRAIGHT AFTER the recovery bootstrap, with no wait of its own. The
# bootstrap's release waited for readiness; a judge that waited here would let a later reconcile take the
# credit for a repair the bootstrap did not make.
area_after_recovery() {
  [[ -n "$area" ]] || return 0
  say "THE AREA — did the recovery bootstrap repair $area's credentials over the restored login?"
  area_forget_db
  area_judge_all_green "after the recovery bootstrap"
  secret_value_to "$mint_secret" "$mint_key" "$state_dir/mint-recovered"
  local was now
  was="$(cred_digest "$state_dir/mint-before")"
  now="$(cred_digest "$state_dir/mint-recovered")"
  [[ -n "$was" && -n "$now" ]] || fail "a mint credential digest is empty (before='$was' after='$now'); nothing was compared"
  [[ "$was" != "$now" ]] || fail "the recovered $area mint credential is the one from BEFORE the disaster; it was carried, not minted"
  note "PASS the recovered $area mint credential is a new one (digests compared, values never printed)"
}

# area_remove_and_upgrade (restore, after the drill): the credentials lost again on the recovered instance.
# The no-upgrade control first (every judgement RED, over real readings of the absence), then the remedy.
area_remove_and_upgrade() {
  [[ -n "$area" ]] || return 0
  say "THE AREA — its credentials removed on the recovered instance: \`dcctl upgrade\` must repair them"
  local s i
  for s in "${all_secrets[@]}"; do k -n "$namespace" delete secret "$s" --ignore-not-found >/dev/null; done
  end_role_sessions_and_drop
  restart_area
  wait_for 240 "the restarted $area pods to be stuck on the missing Secrets" pods_stuck_creating
  # The mint is probed with what the cluster holds for the area NOW (nothing): the probe must still be
  # ANSWERED (a status, checked below), so the red is a refusal and not a probe that never ran.
  area_repair_gather "$area_tenant" "$area_draft" "$(area_saved_draft)"
  for i in 0 1 2 3; do area_premise "the existence of Secret ${all_secrets[$i]}" "$(ev_field "${AREA_EV[ev$i]}" 1)" 0; done
  area_premise "the number of logins named $role" "$(role_count)" 0
  if ! is_num "${AREA_EV[pods_total]}" || ((AREA_EV[pods_total] < 1)); then
    fail "AREA CONTROL INCONCLUSIVE: no $area pod exists to be not Ready"
  fi
  [[ "${AREA_EV[mint_status]}" =~ ^[1-9][0-9]{2}$ ]] || fail "AREA CONTROL INCONCLUSIVE: the mint probe did not answer ('${AREA_EV[mint_status]}')"
  for s in $DR_NOUPGRADE_EXPECT; do area_red "UPGRADE NOT RUN: $(area_repair_label "$s")" area_repair_judgement "$s"; done
  area_upgrade_and_judge
}

# Both controls use the clean binary and the same convergence and draft checks.
area_upgrade_and_judge() {
  say "dcctl upgrade (the remedy after any restore)"
  "$dcctl" upgrade local "$instance" --yes --kube-context "$kube_context" \
    --escrow-file "$escrow_file" --version "$(upgrade_version)" "$@" ||
    fail "dcctl upgrade exited non-zero while repairing $area on the recovered instance"
  wait_for 300 "$area Ready after the upgrade" automation_ready
  # The upgrade minted the mint Secret AGAIN, and user-management was not restarted: it reads its mounted
  # copy on every request, and the kubelet carries a changed Secret volume into a running pod only on its
  # own sync period (about a minute). Until then the area is Ready but its credential is refused, so its
  # fail-closed tenant-lifecycle gate refuses tenant work and the DRAFT reads back as nothing. The first
  # live run judged inside that window and went red on r4a with the row intact. So wait, bounded and timed,
  # for the credential to be accepted and the area to answer at all; the judgements below still decide
  # WHAT it answers (the same draft, a token). A window that never closes is still a FAIL.
  local t0
  t0="$(date +%s)"
  wait_for 240 "user-management to accept $area's re-minted credential and $area to answer for its tenant" area_converged
  note "user-management accepted the re-minted $area credential $(($(date +%s) - t0))s after $area was Ready"
  area_judge_all_green "after dcctl upgrade"
}

# area_converged: a mint with the credential the area's Secret holds NOW is issued, and the DRAFT reads back
# as something (whether it is the SAME draft is r4a's to judge).
area_converged() {
  secret_value_to "$mint_secret" "$mint_key" "$rig_tmp/mint-converge"
  [[ -s "$rig_tmp/mint-converge" && "$(mint_status "$rig_tmp/mint-converge")" == 200 ]] || return 1
  [[ -n "$(draft_digest "$area_tenant" "$area_draft")" ]]
}

# build_planted_dcctl <one DR_PLANT_SITES entry> builds with a single-file overlay under $work.
# Set a global so a build failure stops the rig, even before rebuild.
# With a stamped candidate the planted build takes the candidate's own link flags (its version and its release
# manifest), so the omission is all that differs: the clean upgrade afterwards refuses a cluster installed by an
# older dcctl, and an instance whose Deployments do not pin the digests of the release.
planted_dcctl=""
build_planted_dcctl() {
  local dir="$work/planted" file fn cond stamps
  local stamp_args=()
  read -r file fn cond <<<"$1"
  rm -rf "${dir:?}"
  mkdir -p "$dir/src" "$dir/bin"
  local patched="$dir/src/${file##*/}"
  dr_plant_go "$repo_root/$file" "$fn" "$cond" >"$patched" ||
    fail "could not plant the omission into $file ($fn); the control would test nothing"
  jq -n --arg from "$(winpath "$repo_root/$file")" --arg to "$(winpath "$patched")" \
    '{Replace: {($from): $to}}' >"$dir/overlay.json"
  if [[ -n "${DC_RIG_STAMPED_CLI:-}" ]]; then
    stamps="$(go version -m "$DC_RIG_STAMPED_CLI" | sed -n 's/^[[:space:]]*build[[:space:]]*-ldflags="\(.*\)"$/\1/p')"
    [[ "$stamps" == *DefaultReleaseManifest=?* ]] ||
      fail "could not read the release stamps of $DC_RIG_STAMPED_CLI; a planted build without them is not the candidate"
    stamp_args=("LDFLAGS=$stamps")
  fi
  GOFLAGS="-overlay=$(winpath "$dir/overlay.json")" make -C "$repo_root/backend/cli" build BUILDDIR="$dir/bin" \
    ${stamp_args[@]+"${stamp_args[@]}"} >/dev/null ||
    fail "could not build the planted dcctl"
  planted_dcctl="$dir/bin/dcctl$(go env GOEXE)"
  [[ -x "$planted_dcctl" ]] || fail "the planted dcctl was not built at $planted_dcctl"
}

# The missing mint Secret stops the chart before there is an area to probe.
area_plant_control() {
  [[ -n "$area" ]] || return 0
  say "AREA CONTROL — recovery without the mint Secret"
  delete_cluster
  remove_instance_state "$instance"
  local clean="$dcctl"
  build_planted_dcctl "${DR_PLANT_SITES[0]}"
  dcctl="$planted_dcctl"
  rebuild "$escrow_file" "the ESCROWED root key, without mint repair" "" \
    "the chart must refuse the missing mint Secret of $area before applying the release" mint
  dcctl="$clean"
  area_forget_db
  k_absent secret "$mint_secret" ||
    fail "AREA CONTROL INCONCLUSIVE: the mint Secret of $area exists despite the missing-Secret refusal"
  k_absent deploy "$area" ||
    fail "AREA CONTROL INCONCLUSIVE: a $area Deployment exists although the chart was refused"
  AREA_EV=()
  dr_mint_absence_red "$instance" "$area" "$mint_secret" "$(secret_ev "$mint_secret")" ||
    fail "AREA CONTROL INCONCLUSIVE: the shared judge r2a did not go red on the observed state of $mint_secret"
  area_red "MINT NOT REPAIRED: $(area_repair_label r2a)" area_repair_judgement r2a
  note "the chart refused the missing mint Secret ($DR_PLANT_EXPECT), and nothing of $area was applied"
}

area_login_plant_control() {
  [[ -n "$area" ]] || return 0
  say "AREA CONTROL — recovery without re-passwording the restored login"
  delete_cluster
  remove_instance_state "$instance"
  local clean="$dcctl" id
  build_planted_dcctl "${DR_PLANT_SITES[1]}"
  dcctl="$planted_dcctl"
  rebuild "$escrow_file" "the ESCROWED root key, without login repair" "" \
    "the restored login rejects the new password, so $area cannot finish rolling out" login
  dcctl="$clean"
  area_forget_db
  area_repair_gather "$area_tenant" "$area_draft" "$(area_saved_draft)"
  # r2f is judged from ONE login attempt, the same one the cause is read from.
  dr_login_attempt
  AREA_EV[login_as]=""
  [[ "$DR_LOGIN_RC" != 0 ]] || AREA_EV[login_as]="$DR_LOGIN_OUT"
  area_premise "$area pods" "${AREA_EV[pods_total]}" 1
  area_premise "$area Ready pods" "${AREA_EV[pods_ready]}" 0
  [[ -n "${AREA_EV[draft_saved]}" && -z "${AREA_EV[draft_now]}" ]] ||
    fail "AREA CONTROL INCONCLUSIVE: expected a saved draft and no reply from $area"
  [[ -n "$(secret_digest "$rdb_secret" "$rdb_key")" ]] ||
    fail "AREA CONTROL INCONCLUSIVE: no readable password in $rdb_secret"
  for id in $DR_LOGINPLANT_GREEN; do
    area_green "LOGIN NOT REPAIRED: $(area_repair_label "$id")" area_repair_judgement "$id"
  done
  for id in $DR_LOGINPLANT_EXPECT; do
    area_red "LOGIN NOT REPAIRED: $(area_repair_label "$id")" area_repair_judgement "$id"
  done
  # r2f red is only this control's if PostgreSQL itself refused the new password for the restored role, on the
  # very attempt that was judged.
  dr_login_cause "$role" "$DR_LOGIN_RC" "$DR_LOGIN_OUT" "$DR_LOGIN_ERR" ||
    fail "AREA CONTROL INCONCLUSIVE: r2f is red, but the judged attempt (exit $DR_LOGIN_RC) was not refused for its password: ${DR_LOGIN_ERR:-<no output>}"
  note "PostgreSQL refused the new password for the restored $role: $(head -c 200 <<<"$DR_LOGIN_ERR")"
  area_upgrade_and_judge --reset-values
}

# ---------------------------------------------------------------------------
# building
# ---------------------------------------------------------------------------

# --- the building variant (DC_DRRIG_BUILDINGS=1) --------------------------------

# Two services mount the object volume. dcctl keeps them on one node only on a cluster named with
# --cluster, which it adopts as its own; with --kube-context it refuses the shared volume.
building_args=()
cluster_args=(--kube-context "$kube_context")
case "${DC_DRRIG_BUILDINGS:-0}" in
  0) buildings="" ;;
  1)
    buildings=1
    cluster_args=(--cluster "$cluster")
    building_args=(--object-store filesystem --values "$(winpath "$repo_root/hack/lib/building-restore-values.yaml")")
    ;;
  *) fail "DC_DRRIG_BUILDINGS is '$DC_DRRIG_BUILDINGS'; set it to 1 or leave it unset" ;;
esac
building_record="$work/building.json"
building_backup="$work/object-backup"

building_judge() { # <context> [the ids that must be red]
  note "judging the building: $1${2:+ (must be red on $2)}"
  building_py judge --server "$api_server" --scheme "$api_scheme" --receipt "$(winpath "$receipt_file")" \
    --record "$(winpath "$building_record")" --expect-red "${2:-}" || fail "building judge, $1: see above"
}

# object_volume sets object_node and object_path: the kind node, and the directory on it, that hold the
# instance's object volume.
object_volume() {
  local pv
  pv="$(k -n "$(instance_namespace)" get pvc "dci-$instance-blob" -o jsonpath='{.spec.volumeName}')"
  [[ -n "$pv" ]] || fail "the object volume claim dci-$instance-blob is not bound"
  object_path="$(k get pv "$pv" -o jsonpath='{.spec.hostPath.path}{.spec.local.path}')"
  object_node="$(k get pv "$pv" -o json | jq -r '[.spec.nodeAffinity.required.nodeSelectorTerms[].matchExpressions[].values[]][0] // empty')"
  [[ "$object_path" == /?* && -n "$object_node" ]] || fail "volume $pv is not a directory on a kind node"
}

# objects_out <dir> copies the instance's objects to this machine, and objects_in <dir> puts them back as the
# services' user (podSecurityContext in the chart). dcctl reads and writes the copy, as an operator's mount.
objects_out() {
  mkdir -p "$1/$instance"
  docker exec "$object_node" test -d "$object_path/$instance" || return 0
  docker exec "$object_node" tar -C "$object_path" -cf - "$instance" | tar -C "$1" -xf - || fail "could not copy the objects out"
}
objects_in() {
  tar -C "$1" --owner=65532 --group=65532 --numeric-owner -cf - "$instance" |
    docker exec -i "$object_node" tar -C "$object_path" -xf - || fail "could not copy the objects in"
}

buildings_seed() {
  [[ -n "$buildings" ]] || return 0
  say "publishing a building twice, each version with its own picture (DC_DRRIG_BUILDINGS=1)"
  wait_for_api device-management
  building_py seed --server "$api_server" --scheme "$api_scheme" --receipt "$(winpath "$receipt_file")" \
    --record "$(winpath "$building_record")" || fail "could not publish the drill building"
  building_judge "the ORIGINAL instance"
  say "exporting the instance's objects with dcctl backup"
  object_volume
  objects_out "$work/objects-before"
  "$dcctl" backup "$instance" --destination "$(winpath "$building_backup")" --kube-context "$kube_context" \
    --blob-directory "$(winpath "$work/objects-before")" || fail "dcctl backup could not export the objects"
  "$dcctl" backup inspect "$(winpath "$building_backup")" --verify || fail "the object backup does not verify"
  # Only the backup set may serve the restore.
  rm -rf "${work:?}/objects-before"
}

restore_objects() {
  rm -rf "${work:?}/objects-target"
  objects_out "$work/objects-target"
  "$dcctl" restore "$instance" --from "$(winpath "$building_backup")" --apply --only object-store \
    --kube-context "$kube_context" --blob-directory "$(winpath "$work/objects-target")" || fail "dcctl restore could not write the objects"
  objects_in "$work/objects-target"
  rm -rf "${work:?}/objects-target"
}

buildings_after_recovery() {
  [[ -n "$buildings" ]] || return 0
  say "THE BUILDING DRILL — did both versions, both pictures and the live lab survive?"
  [[ -s "$building_record" && -s "$building_backup/manifest.json" ]] ||
    fail "no building record or object backup in $work; run 'up' with DC_DRRIG_BUILDINGS=1 first"
  wait_for_api device-management
  object_volume
  building_judge "CONTROL: the databases are back and the objects are not" "b4 b5"
  restore_objects
  building_judge "after dcctl restore --only object-store"

  local older gone
  older="$(jq -r '.tokens["1"]' "$building_record")"
  [[ "$older" =~ ^[A-Za-z0-9_-]+$ ]] || fail "the building record names no older picture"
  gone="$(docker exec "$object_node" find "$object_path/$instance" -type f -name "*-$older.png" -print -delete)"
  [[ "$(grep -c . <<<"$gone")" == 1 ]] || fail "expected one file for the older picture, got: '$gone'"
  building_judge "CONTROL: the older version's picture is missing" "b5"
  restore_objects
  building_judge "after the same restore was run again"
}

build_tools() {
  say "building dcctl and drdrill"
  [[ -n "${DC_RIG_STAMPED_CLI:-}" ]] || make -C "$repo_root/backend/cli" build >/dev/null
  [[ -x "$dcctl" ]] || fail "dcctl was not built at $dcctl"
  mkdir -p "$work/bin"
  (cd "$repo_root/backend/tools/drdrill" && go build -o "$drdrill" .)
  [[ -x "$drdrill" ]] || fail "drdrill was not built at $drdrill"
}

create_cluster() {
  if grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; then
    say "kind cluster $cluster already exists; reusing it"
    return
  fi
  say "creating kind cluster $cluster"
  kind create cluster --name "$cluster" --config "$kind_config" --wait 120s
}

# delete_cluster deletes the kind cluster AND dcctl's local state for it. The UID is
# read first, because once the cluster is gone nothing can say what it was; see
# remove_cluster_state.
delete_cluster() {
  local uid=""
  if grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; then
    uid="$(kubectl --context "$kube_context" get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    say "deleting kind cluster $cluster"
    kind delete cluster --name "$cluster"
  fi
  remove_cluster_state "$uid"
}

# ---------------------------------------------------------------------------
# the off-cluster object store
#
# This is the half of the drill that makes it a drill. A backup written inside the
# cluster it is backing up is not a backup, and every earlier version of this rig
# effectively had one: it dumped to a file on the developer's laptop and called
# that off-site.
# ---------------------------------------------------------------------------

# rand_token prints a URL-safe random string. Used for the object store's
# credentials, which are generated per working directory rather than hardcoded —
# a hardcoded pair would end up copied into a real deployment eventually.
rand_token() {
  # tr strips the characters S3 signing and shell quoting are fussiest about.
  # base64 of 24 bytes is 32 characters on one line, and the command
  # substitution eats the trailing newline, so there is none to remove — writing
  # \n into a single-quoted tr set would delete the letter n instead.
  dd if=/dev/urandom bs=1 count=24 2>/dev/null | base64 | tr -d '=+/'
}

# write_credentials mints the object store's credentials ONCE per working
# directory and records them in two files, both 0600.
#
# 🔴 Credentials never appear in a command line. `docker run -e MINIO_ROOT_USER=…`
# puts them in the process table, where every user on the box can read them for
# the container's whole lifetime; --env-file does not. drdrill refuses to take the
# root key as a flag for the same reason, and the rig should not be looser with
# the store holding every backup.
#
# The destination reaches the install through dcctl's own
# --backup-credentials-file, which is a SHIPPED interface: the same file an
# operator writes to archive off-site. It used to be a TF_VAR_ env file, which
# worked only because tofu inherits the environment, and which stopped working the
# moment those credentials became a Secret rather than a variable. The rig
# exercising the supported path is worth more than the rig having its own.
write_credentials() {
  [[ -s "$minio_env_file" && -s "$backup_creds_file" ]] && return 0

  local user pass
  user="dr$(rand_token)"
  pass="$(rand_token)$(rand_token)"

  umask 077
  cat >"$minio_env_file" <<EOF
MINIO_ROOT_USER=$user
MINIO_ROOT_PASSWORD=$pass
EOF
  cat >"$backup_creds_file" <<EOF
{
  "endpointUrl": "http://$minio_container:9000",
  "bucketRdb": "$bucket_rdb",
  "bucketTsdb": "$bucket_tsdb",
  "accessKeyId": "$user",
  "secretAccessKey": "$pass"
}
EOF
}

# backup_args yields the --backup-credentials-file argument every `dcctl install`
# in the rig must carry — the original, the restore and the control. It goes to the
# INSTALL and not to the bootstrap: the archive destination is a property of the
# cluster, both stores' backups are configured from it, and a bootstrap follows
# whatever its install chose (bootstrap no longer accepts the flag at all). Without
# it the cluster comes up archiving to an in-cluster store it just created, and the
# phase after it tests something else entirely.
#
# 🔴 A LATER PHASE CANNOT INVENT THIS FILE. The bucket the restore reads was written
# under exactly these credentials, so a regenerated one points at an archive it
# cannot open.
backup_args() {
  [[ -s "$backup_creds_file" ]] || fail "no object-store credentials at $backup_creds_file.
The archive destination is generated by 'up'; a later phase cannot invent it,
because the bucket it has to read was written under those exact credentials."
  printf '%s' "--backup-credentials-file=$backup_creds_file"
}

minio_up() {
  write_credentials

  # `docker ps -a`, not `docker ps`. A container STOPPED by a host reboot still
  # holds the archive, and the old form did not see it — it went straight to
  # `rm -f` and created an empty one, destroying the only off-site copy without
  # the "run down first" refusal the rig gives everywhere else.
  if grep -qx -- "$minio_container" <<<"$(docker ps -a --format '{{.Names}}')"; then
    # 🔴 Reuse only the SAME image. A container created by an earlier version of
    # this rig runs whatever it was created from, and starting it would run the
    # drill against bytes a default install no longer runs — silently. Refused
    # rather than recreated: the container may hold the only off-site archive.
    local running_image
    running_image="$(docker inspect -f '{{.Config.Image}}' "$minio_container")"
    [[ "$running_image" == "$minio_image" ]] ||
      fail "object store $minio_container exists but runs $running_image,
not $minio_image — the image a default install runs. Run 'hack/dr-rig.sh down' first."
    say "object store $minio_container already exists; reusing it"
    docker start "$minio_container" >/dev/null 2>&1 || true
  else
    say "starting the off-cluster object store"
    # MinIO starts before kind creates the first cluster on a clean host.
    docker network inspect "$minio_network" >/dev/null 2>&1 || docker network create "$minio_network" >/dev/null
    docker run -d --name "$minio_container" --network "$minio_network" \
      --env-file "$minio_env_file" \
      --mount "type=volume,src=$minio_volume,dst=/data" \
      "$minio_image" server /data >/dev/null
  fi

  # A bucket is a directory under /data. There is no `mc` or `curl` in this image,
  # and no reason to pull a second one: mkdir makes a bucket, and bash's /dev/tcp
  # makes the probe below.
  docker exec "$minio_container" mkdir -p "/data/$bucket_rdb" "/data/$bucket_tsdb"

  wait_for_minio
  assert_bucket_empty
}

# wait_for_minio probes with an UNAUTHENTICATED S3 ListBuckets and expects 403.
#
# 403 is a real answer from a working backend. The obvious probe —
# /minio/health/live — is worse than useless here: it returns 200 on a backend
# that cannot serve objects, and in a live run of this rig it printed nothing at
# all while the 403 came back immediately.
wait_for_minio() {
  local code waited=0
  while true; do
    # bash's /dev/tcp, because the image has no curl. The status line's second
    # field is the code; a refused connection prints nothing, which reads as "not
    # yet" below. 🔴 `Host:` is REQUIRED: without it MinIO answers 400 (measured),
    # and this loop would wait out its 30 tries on a store that was ready.
    # `|| true`, NOT `|| echo 000`: see the note on wait_for_api.
    code="$(docker exec "$minio_container" bash -c '
      exec 3<>/dev/tcp/127.0.0.1/9000 || exit 0
      printf "GET / HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n" >&3
      IFS=" " read -r -t 5 _ status _ <&3 && printf %s "$status"' 2>/dev/null || true)"
    [[ "${code:-000}" == "403" ]] && return 0
    waited=$((waited + 1))
    [[ $waited -lt 30 ]] || fail "the object store never answered an S3 request (last status $code)"
    sleep 2
  done
}

# assert_bucket_empty refuses to start a drill on top of a previous run's archive.
#
# A leftover base backup and WAL would satisfy the completeness gate below without
# this run having archived anything — and the restore would then recover somebody
# else's data and report a pass. `down` clears this; removing the container alone
# does NOT — the archive is on the $minio_volume volume, which outlives it.
assert_bucket_empty() {
  # 🔴 EVERY store's bucket. Checking only the relational one left the event
  # store's archive able to survive into a new run, where it would satisfy the
  # event completeness gate on a previous run's data — the exact false pass this
  # refusal exists to prevent, in the half that was added later.
  local existing store bucket
  for store in "${stores[@]}"; do
    bucket="$(store_bucket "$store")"
    existing="$(docker exec "$minio_container" ls -1 "/data/$bucket" 2>/dev/null || true)"
    [[ -z "$existing" ]] && continue
    fail "bucket $bucket already holds objects:
$existing

That is a previous run's archive. The completeness gate would pass on it without
this run having backed anything up, and the restore would recover data this drill
never seeded. Run 'hack/dr-rig.sh down' first."
  done
  return 0
}

minio_down() {
  if grep -qx -- "$minio_container" <<<"$(docker ps -a --format '{{.Names}}')"; then
    say "removing the object store $minio_container"
    docker rm -f "$minio_container" >/dev/null
  fi
  # Outside the `if`: a volume orphaned by a container removed by hand, or by a
  # `down` interrupted between these two lines, is still cleared by the next one.
  docker volume rm "$minio_volume" >/dev/null 2>&1 || true
}

# archive_base_backups / archive_wal_segments list what is actually in the bucket
# under the SOURCE archive path. MinIO stores each object as a directory, so
# `ls -1d <parent>/*` names the objects themselves.
archive_base_backups() {
  local store="${1:-rdb}"
  docker exec "$minio_container" \
    sh -c 'ls -1 "$1"/base 2>/dev/null' _ "/data/$(store_bucket "$store")/$(store_source "$store")" || true
}

# 🔴 The grep is not tidying. MinIO represents an object as a DIRECTORY holding an
# `xl.meta`, so `wals/*/*` matches two different kinds of thing: the segments
# inside a timeline prefix (`wals/0000000100000000/…0007.zst`, or `.gz` in an
# archive written before zstd) and the metadata
# inside any object stored directly under `wals/` — which is what a timeline
# history file is. A recovered cluster promotes to timeline 2 and uploads
# `wals/00000002.history`, so the unfiltered listing on that path returns a bare
# `xl.meta` alongside the real segments.
#
# That is a FALSE PASS waiting to happen, not a cosmetic wart: wait_for_new_wal
# declares success when a path appears that was not in the baseline, and an
# `xl.meta` arriving from a history file would satisfy it without a single WAL
# segment having been archived. Requiring the leaf to begin with a 24-hex segment
# name keeps the two apart. It was found by running this against a restored
# cluster, where the pollution is visible; on a first-bootstrap archive there is
# no history file and the bug is invisible.
archive_wal_segments() {
  local store="${1:-rdb}"
  docker exec "$minio_container" \
    sh -c 'ls -1d "$1"/wals/*/* 2>/dev/null' _ "/data/$(store_bucket "$store")/$(store_source "$store")" 2>/dev/null |
    grep -E '/[0-9A-F]{24}[^/]*$' || true
}

# ---------------------------------------------------------------------------
# reading the instance's own configuration
#
# Read database credentials from the instance config Secret and the root key
# from its dedicated Secret, with a fallback for instances built before v1.12.
# ---------------------------------------------------------------------------

# 🔴 TWO `dci-` ON ONE LINE, AND THEY ARE DIFFERENT PREFIXES. The first is the instance's
# NAMESPACE (instance_namespace, new); the second is the config Secret's own NAME, which is
# older and unchanged. Merging them would rename one of them.
instance_config() {
  kubectl --context "$kube_context" -n "$(instance_namespace)" get secret "dci-$instance-config" \
    -o jsonpath='{.data.instance}' | base64 -d
}

# cfg_get REFUSES a missing value rather than returning jq's "null".
#
# The first live run of this rig died inside pg_dump with `role "null" does not
# exist`, because the paths below were written in the Go field names and the
# rendered config uses lowerCamelCase. jq answered "null", the shell passed it on
# as a username, and the error surfaced three layers from the mistake. Anything
# read from the instance config is load-bearing here, so a miss stops the rig
# where it happened and names the path.
cfg_get() {
  local value
  value="$(instance_config | jq -r "$1")"
  if [[ -z "$value" || "$value" == "null" ]]; then
    fail "the instance config has no value at $1.
The rig reads the deployed instance's own credentials from Secret
dci-$instance-config; a missing path means that Secret's shape has changed and
every credential below it is wrong too."
  fi
  printf '%s' "$value"
}

db_user() { cfg_get '.persistence.rdb.configuration.username'; }
db_password() { cfg_get '.persistence.rdb.configuration.password'; }
root_key() {
  local secret config dedicated="" legacy=""
  secret="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get secret "dci-$instance-root-key" \
    --ignore-not-found -o json)" || fail "could not read Secret dci-$instance-root-key"
  if [[ -n "$secret" ]]; then
    dedicated="$(jq -er '.data.rootKey | strings | select(length > 0) | @base64d' <<<"$secret" 2>/dev/null)" ||
      fail "could not read Secret dci-$instance-root-key entry rootKey"
    dedicated="$(canonical_root_key "$dedicated")" ||
      fail "invalid root key in Secret dci-$instance-root-key entry rootKey"
  fi
  config="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get secret "dci-$instance-config" \
    --ignore-not-found -o json)" || fail "could not read Secret dci-$instance-config"
  if [[ -n "$config" ]]; then
    legacy="$(jq -er '
      if (.data // {} | has("instance")) then
        [.data.instance | @base64d | fromjson | to_entries[]
          | select(.key | ascii_downcase == "infrastructure") | .value // {} | to_entries[]
          | select(.key | ascii_downcase == "secrets") | .value // {} | to_entries[]
          | select(.key | ascii_downcase == "rootkey") | .value | select(. != null and . != "")]
        | unique
        | if length == 0 then ""
          elif length == 1 and (.[0] | type == "string") then .[0]
          else error("ambiguous or malformed root key")
          end
      else "" end' <<<"$config" 2>/dev/null)" ||
      fail "could not read the root key from Secret dci-$instance-config entry instance"
    if [[ -n "$legacy" ]]; then
      legacy="$(canonical_root_key "$legacy")" ||
        fail "invalid root key in Secret dci-$instance-config entry instance"
    fi
  fi
  if [[ -n "$dedicated" && -n "$legacy" && "$dedicated" != "$legacy" ]]; then
    fail "Secret dci-$instance-root-key entry rootKey and Secret dci-$instance-config entry instance have different root keys. Recover the original key and make both locations agree."
  fi
  [[ -n "$dedicated" || -n "$legacy" ]] || fail "neither deployed Secret contains the instance root key"
  printf '%s' "${dedicated:-$legacy}"
}

canonical_root_key() {
  local key="$1"
  key="${key//$'\r'/}"
  key="${key//$'\n'/}"
  [[ "$key" =~ ^[A-Za-z0-9+/]{43}=$ ]] || return 1
  printf '%s' "$key" | base64 -d | base64 | tr -d '\n'
}

# The EVENT store's own credentials. Read from the same Secret and by the same
# rule, and they are genuinely different values — an instance runs two Postgres
# servers with two independently generated application passwords. Handing one
# store's password to the other fails as `password authentication failed`, which
# reads as a database that did not come back.
tsdb_user() { cfg_get '.persistence.tsdb.configuration.username'; }
tsdb_password() { cfg_get '.persistence.tsdb.configuration.password'; }

# pg_pod finds the relational Postgres pod. The rig execs psql inside it to force
# a WAL switch, so it needs no Postgres client on the host — only the drill's own
# verify needs a port-forward.
#
# It resolves the pod through the `dc-postgresql` SERVICE rather than through a
# pod label, and that is deliberate (ADR-020 A2.1). The label this used to select
# on — `app.kubernetes.io/name=dc-postgresql` — was authored by the OpenTofu
# module that provisioned the old single-node StatefulSet. Under the A2 topology
# the store is a CloudNativePG Cluster whose pods carry `cnpg.io/*` labels
# instead, and this lookup would find nothing while the service name is unchanged
# — so the rig would break on a topology change that is invisible from here.
#
# The service is the thing both topologies actually agree on. Under A2 the CNPG
# Cluster declares a `managed.services.additional` entry with `selectorType: rw`
# and this exact name, so the operator keeps it pointed at the primary. Confirmed
# on a live CNPG cluster during the A2.5 restore drill: `dc-postgresql` is a real
# ClusterIP Service with EndpointSlices (an ExternalName alias would have none,
# and this lookup would find nothing), and it resolved to the primary `dc-rdb-1`.
#
# EndpointSlice, not the older Endpoints API, which is deprecated. Only READY
# endpoints count: a terminating or unready pod has a name but cannot serve, and
# picking one would fail later and further away.
pg_pod() {
  local store="${1:-rdb}" svc slices pod
  svc="$(store_service "$store")"
  slices="$(kubectl --context "$kube_context" -n "$(store_namespace "$store")" get endpointslices \
    -l "kubernetes.io/service-name=$svc" -o json)" ||
    fail "could not list endpointslices for the $svc service"

  # `|| fail` is load-bearing. pg_pod is only ever called as `pod="$(pg_pod)"`,
  # and bash suppresses errexit for the whole dynamic extent of a command
  # substitution — so a jq blow-up here does NOT abort, it yields an empty
  # string, which the refusal below then reports as "no READY pod". That is the
  # same misdiagnosis cfg_get's scar comment was written about: a parse failure
  # wearing the costume of an absent object.
  #
  # `.conditions.ready != false` rather than `== true`: the EndpointSlice API
  # says a nil `ready` must be interpreted as ready.
  pod="$(printf '%s' "$slices" |
    jq -r 'first(.items[].endpoints[]
             | select(.conditions.ready != false)
             | .targetRef.name // empty)')" ||
    fail "could not parse the endpointslices for $svc (jq failed)"

  # Same refusal as cfg_get: an empty answer here is a broken instance, not a
  # pod named "". Say which of the two it is, because they are fixed differently.
  if [[ -z "$pod" || "$pod" == "null" ]]; then
    fail "no READY pod backs the $svc service in $(store_namespace "$store").$(
      printf '\n  endpointslices found: %s' \
        "$(printf '%s' "$slices" | jq -r '.items | length')"
    )"
  fi
  printf '%s' "$pod"
}

# wait_for_cluster_healthy asserts on the DATABASE, not on dcctl's exit code.
#
# 🔴 This exists because of a live finding: dcctl's infrastructure apply does not
# wait for the database. In the drill's first successful restore
# that step returned and the bootstrap moved on to the chart install and the admin
# seed while BOTH CNPG Clusters were still 14 seconds into `Setting up primary`. It converged that time — but it
# means a WEDGED restore would not fail the bootstrap. It would surface later, or
# not at all, as a running instance with an empty database. A recovering cluster
# that cannot reach its archive sits in `Setting up primary` indefinitely, and
# that is precisely the failure this drill is supposed to catch.
wait_for_cluster_healthy() {
  local store="$1" name phase="" waited=0
  name="$(store_cluster "$store")"
  say "waiting for CNPG Cluster $name to reach a healthy phase"
  while true; do
    phase="$(kubectl --context "$kube_context" -n "$(store_namespace "$store")" \
      get clusters.postgresql.cnpg.io "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    [[ "$phase" == "Cluster in healthy state" ]] && {
      note "$name: $phase"
      return 0
    }
    waited=$((waited + 1))
    if [[ $waited -ge 120 ]]; then
      fail "CNPG Cluster $name never became healthy; its phase is stuck at ${phase:-<none>}.

'Setting up primary' here means the recovery could not complete — most often the
archive is unreachable, or the restore names a serverName that does not exist in
the bucket. Note that dcctl ITSELF may have reported success:
it does not wait for the database, which is why this check is not optional."
    fi
    sleep 5
  done
}

# wait_for_api blocks until the instance's ingress actually routes to a live
# backend for one functional area.
#
# `dcctl bootstrap` waits for the workloads to become READY, which is not the same
# claim: the ingress controller still has to pick the now-ready pod up as a healthy
# upstream. A live run of this rig seeded immediately after a successful bootstrap,
# got a 503 from nginx, and lost the entire bring-up to a race that had nothing to
# do with the drill.
#
# Readiness is what the platform asserts; being reachable through the ingress is
# what the drill depends on, so the rig waits for the thing it depends on.
wait_for_api() {
  local area="$1" url code waited=0
  url="$api_scheme://$api_server/api/$area/graphql"
  while true; do
    # A trivial introspection POST. Any HTTP answer at all means the request
    # reached the service — 400 and 401 are answers, and only a gateway error or a
    # dead connection means there is nothing behind the ingress yet.
    #
    # -k: the instance's certificate is issued by cert-manager's self-signed
    # issuer. Verifying it would need the CA out of the cluster, and this probe is
    # asking "is anything listening", not "is this the right server".
    #
    # 🔴 `|| true`, NOT `|| echo 000`. -w '%{http_code}' prints 000 by itself when
    # the connection never lands, so the old `|| echo 000` APPENDED a second one
    # and produced the two-line string "000\n000" — which matches neither the
    # retry list nor 502/503/504, falls through to `*`, and returns success. This
    # loop's entire job is to wait for an ingress that is not there yet, and it
    # was returning immediately for exactly that case: measured against a closed
    # port, it reported the API reachable. Every wait in the rig sat on top of it.
    code="$(curl -sk -o /dev/null -w '%{http_code}' --max-time 5 \
      -X POST "$url" -H 'Content-Type: application/json' \
      -d '{"query":"{__typename}"}' 2>/dev/null || true)"
    # 404 is a RETRY, not an answer. ingress-nginx serves its default backend —
    # a 404 — until the Ingress route is admitted, so accepting it would return
    # success before anything routes to this area at all, which is precisely the
    # race this loop exists to absorb. The cost of being wrong is a wait that
    # times out with a diagnosis instead of a bring-up lost three steps later.
    case "${code:-000}" in
      000 | 404 | 502 | 503 | 504) ;;
      *) return 0 ;;
    esac
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "the $area API never became reachable at $url (last status $code)"
    sleep 5
  done
}

# ---------------------------------------------------------------------------
# the archive
# ---------------------------------------------------------------------------

# take_base_backup asks CNPG for a base backup on demand and waits for it.
#
# WAL alone restores nothing — recovery starts from a base backup and replays
# forward — so the drill needs both, and the scheduled backup the chart installs
# is on a timer nobody wants to wait for.
take_base_backup() {
  # 🔴 pgcluster, not `cluster` and not `rdb_cluster`. Both of those names are
  # already taken at global scope — `cluster` is the KIND cluster and shadowing it
  # here would point kubectl at the wrong context for the rest of the function.
  local store="${1:-rdb}" pgcluster name stamp phase waited=0
  pgcluster="$(store_cluster "$store")"
  stamp="$(date -u +%Y%m%dt%H%M%S)"
  name="dr-rig-base-$store-$stamp"

  say "taking a base backup of $pgcluster ($name) — BEFORE anything is seeded"
  kubectl --context "$kube_context" apply -f - >/dev/null <<YAML
apiVersion: postgresql.cnpg.io/v1
kind: Backup
metadata:
  name: $name
  namespace: $(store_namespace "$store")
spec:
  cluster:
    name: $pgcluster
  method: plugin
  pluginConfiguration:
    name: barman-cloud.cloudnative-pg.io
YAML

  while true; do
    phase="$(kubectl --context "$kube_context" -n "$(store_namespace "$store")" get backup "$name" \
      -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    case "$phase" in
      completed) break ;;
      failed)
        fail "the base backup $name FAILED. Without it there is nothing to recover
from, and every phase after this one would be testing an empty archive.
  $(kubectl --context "$kube_context" -n "$(store_namespace "$store")" get backup "$name" -o jsonpath='{.status.error}' 2>/dev/null)"
        ;;
    esac
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "the base backup $name never completed (phase ${phase:-<none>})"
    sleep 5
  done

  note "base backup complete; $(archive_wal_segments "$store" | wc -l | tr -d ' ') WAL segment(s) archived at that point"
}

# force_wal_archive makes the seeded row reach the archive.
#
# An idle Postgres archives nothing: the row is committed and sits in the current
# WAL segment, which is not shipped until it fills or is switched. A drill that
# skipped this would destroy the cluster with the only copy of the seed still
# inside it, and then correctly report that the restore could not find the row —
# a real failure, for a reason that has nothing to do with the escrow.
#
# `-U postgres` with no password: the CNPG pod sets PGHOST=/controller/run, which
# forces the local socket, and pg_hba there is `peer` — so the connection is
# authenticated by uid (26 = postgres) and no secret enters the process table.
# Twice, because the switch archives the segment that was current when it ran.
force_wal_archive() {
  local store="${1:-rdb}" pod
  pod="$(pg_pod "$store")"

  # 🔴 THE BASELINE IS TAKEN HERE, immediately before the switch — NOT when the
  # base backup was taken.
  #
  # It used to be recorded at base-backup time, which is minutes before the seed:
  # wait_for_api runs twice in between, and an instance with services running is
  # writing leases and heartbeats the whole while. Any segment that filled on its
  # own during that window would satisfy "a path appeared that was not in the
  # baseline" WITHOUT the seeded row having been archived — and `all` proceeds to
  # destroy the cluster seconds later, taking the row with it. That fails in the
  # safe direction (the restore reports exit 4) but it blames the restore for a
  # backup that was never taken, which is the misdiagnosis this gate exists to
  # prevent.
  #
  # Snapshotting here makes the claim exact rather than probable: pg_switch_wal
  # archives the segment that is CURRENT when it runs, the seed committed before
  # that, so any segment appearing after this line necessarily contains the
  # seed's commit. The residual window is between this snapshot and the switch on
  # the next line, against an archive_timeout of five minutes.
  archive_wal_segments "$store" >"$(wal_baseline_file "$store")"

  say "forcing the $store seed into the WAL archive"
  # `_` rather than `i`: the body does not use the counter, it just runs twice.
  for _ in 1 2; do
    kubectl --context "$kube_context" -n "$(store_namespace "$store")" exec -i "$pod" -- \
      psql -U postgres -d postgres -q -c 'checkpoint' -c 'select pg_switch_wal()' >/dev/null ||
      fail "could not force a WAL switch on $pod ($store)"
  done
}

# wait_for_new_wal is THE COMPLETENESS GATE, and it is the check the old rig did
# not have an equivalent of.
#
# It does not ask "is there WAL in the bucket" — there always is, from the base
# backup itself. It asks whether a segment that did NOT exist at the moment of the
# forced switch has arrived since. Because the seed committed before that switch,
# such a segment necessarily carries the seeded row, and only replaying it can
# produce a pass. Without this the drill would happily destroy the cluster,
# recover the base backup, find no row, and report exit 4.
wait_for_new_wal() {
  local store="${1:-rdb}" waited=0 now fresh baseline
  baseline="$(wal_baseline_file "$store")"
  # -f, not -s. An EMPTY baseline is legitimate — nothing had been archived yet
  # when the switch was forced — and treating that as "missing" would refuse the
  # one case where every segment counts as new.
  [[ -f "$baseline" ]] ||
    fail "no WAL baseline at $baseline; force_wal_archive did not run for $store, so
there is nothing to compare against and 'newer than the seed' has no meaning"

  say "waiting for a $store WAL segment archived after the seed"
  while true; do
    now="$(archive_wal_segments "$store")"
    fresh="$(comm -13 <(sort "$baseline") <(printf '%s\n' "$now" | sort) || true)"
    if [[ -n "$fresh" ]]; then
      note "archived since the seed:"
      printf '%s\n' "$fresh" | sed 's|.*/|      |'
      return 0
    fi
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "no new WAL segment reached $(store_bucket "$store") after the seed.

The row is committed inside a cluster that is about to be destroyed, and the
archive does not have it. Restoring would find no row and report that as a failed
restore rather than as a backup that was never taken."
    sleep 5
  done
}

# quiesce_base_backups closes the race that would make this whole drill VACUOUS.
#
# Recovery replays WAL onto the LATEST base backup it can use. So if a base backup
# lands after the secret is seeded, the restore is satisfied by that backup alone,
# never replays a segment, and passes — while the rig's own comments claim WAL
# replay is what was proved. The drill would be measuring nothing and saying so
# confidently, which is worse than not running it.
#
# It is not hypothetical. The chart's ScheduledBackup carries `immediate: true`,
# so it fires during the Helm install and completes on its own schedule. In the
# first full live run of this rig the two base backups landed at 21:18:22 and
# 21:18:40 and the seed at 21:18:51 — eleven seconds of margin, on an unloaded
# machine, entirely by luck. A slower box loses that race silently.
#
# So the schedule is suspended and anything already running is allowed to finish
# BEFORE the seed. Suspending is safe: this cluster is about to be destroyed, and
# the restored cluster gets its own schedule.
quiesce_base_backups() {
  local sb names running waited=0 store
  say "suspending scheduled base backups for the seed window"
  for store in "${stores[@]}"; do
    names="$(kubectl --context "$kube_context" -n "$(store_namespace "$store")" \
      get scheduledbackups.postgresql.cnpg.io -o name 2>/dev/null || true)"
    for sb in $names; do
      kubectl --context "$kube_context" -n "$(store_namespace "$store")" patch "$sb" \
        --type=merge -p '{"spec":{"suspend":true}}' >/dev/null ||
        fail "could not suspend $sb; a base backup landing after the seed would make this drill vacuous"
    done
  done

  # Suspending stops new ones; it does not stop one already in flight. A backup
  # with no phase yet counts as running — the conservative reading.
  #
  # 🔴 EVERY store, and this used to be $rdb_cluster only. The comment justifying
  # that said dc-tsdb's base backups are large and slow "and this drill does not
  # restore it at all" — which stopped being true the moment the event half was
  # added. A store that is restored has to have the same ordering guarantee as the
  # other one, or its half of the drill is the vacuous one: a base backup landing
  # after the event seed satisfies the event restore without replaying a segment.
  # The wait is the price, and it is now buying something.
  local backups
  while true; do
    running=0
    for store in "${stores[@]}"; do
      backups="$(kubectl --context "$kube_context" -n "$(store_namespace "$store")" \
        get backups.postgresql.cnpg.io -o json 2>/dev/null)" ||
        fail "could not read the backups in $(store_namespace "$store")"
      # Captured into a variable and defaulted before the arithmetic. Inlining the
      # substitution would make a jq failure expand to nothing, and `$((n + ))` is
      # an arithmetic SYNTAX error rather than a zero — so a broken query would
      # abort the rig with a bash diagnostic instead of naming what went wrong.
      local n
      n="$(printf '%s' "$backups" |
        jq --arg c "$(store_cluster "$store")" '[.items[]
             | select(.spec.cluster.name == $c)
             | .status.phase // "pending"
             | select(. != "completed" and . != "failed")] | length')" ||
        fail "could not read the backup phases for $(store_cluster "$store")"
      [[ "$n" =~ ^[0-9]+$ ]] ||
        fail "the backup-phase query for $(store_cluster "$store") returned ${n:-<nothing>}, not a count"
      running=$((running + n))
    done
    [[ "${running:-0}" -eq 0 ]] && break
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "$running base backup(s) are still running after five minutes.
Seeding now would risk one of them completing AFTER the seed is written, which
makes the restore satisfiable without replaying any WAL — a drill that passes
without exercising what it claims to prove."
    sleep 5
  done

  # The set the completeness gate compares against. Recorded as a SET rather than
  # a timestamp on purpose: barman names a base backup for when it STARTED, and
  # what actually matters is when it ended, so no clock comparison here would be
  # sound. "Did this set grow after the seed" needs no such assumption.
  for store in "${stores[@]}"; do
    archive_base_backups "$store" >"$(base_baseline_file "$store")"
    note "$store: $(wc -l <"$(base_baseline_file "$store")" | tr -d ' ') base backup(s) exist, all of them before the seed"
  done
}

# assert_archive_complete is the last look before the disaster. Both halves have
# to be there: a base backup to start from and WAL to replay onto it — and no
# base backup may have appeared since the seed.
assert_archive_complete() {
  local store="${1:-rdb}" bases wals late baseline
  baseline="$(base_baseline_file "$store")"
  bases="$(archive_base_backups "$store")"
  wals="$(archive_wal_segments "$store")"

  if [[ -f "$baseline" ]]; then
    late="$(comm -13 <(sort "$baseline") <(printf '%s\n' "$bases" | sort) || true)"
    if [[ -n "$late" ]]; then
      fail "a base backup appeared AFTER the secret was seeded:
$(printf '%s\n' "$late" | sed 's/^/  /')

Recovery starts from the latest usable base backup, so this one would satisfy the
restore on its own and no WAL would ever be replayed. The drill would pass while
proving nothing about the mechanism it exists to test. Re-run: quiesce_base_backups
suspends the schedule before the seed, so this means one slipped through."
    fi
  fi

  [[ -n "$bases" ]] || fail "no base backup under $(store_bucket "$store")/$(store_source "$store")/base.
Recovery starts from a base backup; WAL alone restores nothing."
  [[ -n "$wals" ]] || fail "no WAL under $(store_bucket "$store")/$(store_source "$store")/wals.
The base backup predates the seeded data by design, so without WAL to replay the
restore cannot possibly find it."

  note "archive $(store_bucket "$store")/$(store_source "$store"): $(printf '%s\n' "$bases" | wc -l | tr -d ' ') base backup(s), $(printf '%s\n' "$wals" | wc -l | tr -d ' ') WAL segment(s)"
}

# install_cluster runs `dcctl install` on the rig's kind cluster: the cluster-level
# half of the platform, which since the install/bootstrap split includes the
# relational store and the backup configuration of BOTH stores.
#
# --compact --no-tls=false, and the second flag is NOT redundant. See the api_server
# comment: --compact turns TLS off by itself, and no TLS means no cert-manager, which
# means the backup plugin is not installed and this whole drill silently becomes a
# test of an instance with no archive at all. The bootstrap that follows inherits
# both choices from this install rather than restating them.
#
# The cluster itself is created by create_cluster, from the rig's own kind config, so
# this installs into it by context rather than letting dcctl create a stock one.
#
# $1, when non-empty, is the RELATIONAL store's source serverName: this install
# recovers the shared store from that archive instead of initialising an empty one.
# `up` passes nothing (there is nothing to recover from yet); every rebuild passes it.
# $2 optionally stops relational replay at an RFC3339 timestamp.
#
# 🔴 THE DESTINATION IS NOT PASSED, AND MUST NOT BE. dcctl mints a stamped archive
# path of its own for the recovered store, read back off the live cluster on every
# later re-run so it cannot move. Naming one here would be a second opinion about a
# value whose whole property is that it does not move — and getting it equal to the
# source is the wedge the root's restore_guard exists to refuse.
install_cluster() {
  local rdb_from="${1:-}" rdb_at="${2:-}"
  say "installing the cluster prerequisites WITH backups"
  note "archive:  $bucket_rdb + $bucket_tsdb (on $minio_container, outside the cluster)"
  local restore_args=()
  if [[ -n "$rdb_from" ]]; then
    note "relational store: recovering from $rdb_from"
    restore_args+=(--restore-rdb-from "$rdb_from")
  fi
  if [[ -n "$rdb_at" ]]; then
    note "relational store: stopping replay at $rdb_at"
    restore_args+=(--restore-rdb-at "$rdb_at")
  fi
  # 🔴 image_args reaches install as well as bootstrap: install deploys the
  # operator now, and a working-tree dcctl has no pinned image version to fall
  # back on, so without them the install is refused before the cluster is touched.
  "$dcctl" install local --yes --compact --no-tls=false \
    "${cluster_args[@]}" \
    "$(backup_args)" "${restore_args[@]+"${restore_args[@]}"}" "${image_args[@]}"
}

# ---------------------------------------------------------------------------
# up: a real instance, a real secret, a real off-cluster archive
# ---------------------------------------------------------------------------

# Prepare the two original archives before either drill seeds its tenant.
prepare_archive() {
  local store
  need_all
  build_tools
  mkdir -p "$work"

  if [[ -e "$escrow_file" ]]; then
    fail "$escrow_file already exists — a previous run's artifact is still here.
Run 'hack/dr-rig.sh down' first. Continuing would either refuse mid-bootstrap or
drill against an artifact that belongs to a cluster that no longer exists."
  fi

  minio_up
  create_cluster
  install_cluster

  say "bootstrapping $instance WITH a root-key escrow"
  note "artifact: $escrow_file"
  "$dcctl" bootstrap local "$instance" --yes \
    "${cluster_args[@]}" --host localhost \
    --escrow-file "$escrow_file" "${image_args[@]}" ${area_args[@]+"${area_args[@]}"} ${building_args[@]+"${building_args[@]}"} "$@"

  [[ -s "$escrow_file" ]] || fail "bootstrap reported success but wrote no escrow artifact at $escrow_file"

  wait_for_cluster_healthy rdb
  wait_for_cluster_healthy tsdb
  record_tsdb_source
  for store in "${stores[@]}"; do take_base_backup "$store"; done
  quiesce_base_backups
}

superuser_seed() {
  k -n "$(instance_namespace)" get secret "dci-${instance}-superuser" \
    -o jsonpath='{.data.password}' | base64 -d
}

cmd_up() {
  prepare_archive
  local store

  say "waiting for the instance API to route"
  wait_for_api user-management
  wait_for_api notification-management

  # The login Secrets as they are NOW, before the disaster, so the restore can be shown to have
  # minted them again. See assert_area_logins.
  login_fingerprints >"$logins_before_file" || fail "could not fingerprint the instance's broker logins"
  [[ "$(wc -l <"$logins_before_file" | tr -d '[:space:]')" -ge 3 ]] ||
    fail "the instance has fewer than 3 broker login Secrets before the disaster, so there is nothing to compare"

  say "seeding a secret through the platform's own API"
  # Through the ingress, as a tenant, into the deployed service — so the
  # ciphertext in the archive below is sealed by the real KEK, not manufactured by
  # the drill.
  #
  # As the superuser, whose password the bootstrap above generated and kept in the
  # instance's own Secret — there is no default to fall back to. Read here, BEFORE the
  # disaster: nothing after the restore signs in as the superuser, and a recovered
  # instance's Secret would hold a fresh seed its restored superuser was never given.
  local admin_pw
  admin_pw="$(superuser_seed 2>/dev/null)" || true
  [[ -n "$admin_pw" ]] || fail "Secret $(instance_namespace)/dci-${instance}-superuser holds no superuser password,
so the drill cannot sign in to seed anything. The bootstrap above should have written it."
  DC_ADMIN_PASSWORD="$admin_pw" "$drdrill" seed --server "$api_server" --scheme "$api_scheme" \
    --instance "$instance" --receipt "$receipt_file" ||
    fail "could not seed the drill secret; there is nothing to restore"

  # The EVENT half, into the other database. It goes after the secret because it
  # reuses that seed's tenant — one tenant across both stores, so a single
  # tenant-scoped session reads both halves back and a receipt from a different
  # disaster cannot satisfy either.
  say "seeding telemetry into the event store"
  run_event seed-events ||
    fail "could not seed the drill telemetry; the event half of the restore would
have nothing to look for, and verify-events would report that as an event store
that did not come back."

  # The area variant's DRAFT, BEFORE the WAL is forced below: like the secret and the telemetry, its row
  # must exist only in WAL archived after every base backup. A no-op without DC_DRRIG_AREAS.
  area_seed
  # The building's rows too. Its pictures are objects, which no database archive holds.
  buildings_seed

  for store in "${stores[@]}"; do
    force_wal_archive "$store"
    wait_for_new_wal "$store"
    assert_archive_complete "$store"
  done

  say "UP COMPLETE — instance $instance holds a secret AND telemetry whose rows
exist ONLY in WAL archived after every base backup in either bucket, so neither
restore can find its data without replaying. $work holds the two things a real
operator would keep off-site: the escrow artifact and the archive's credentials."
}

# cmd_archive exists so a run that seeded successfully and then tripped over the
# archive does not have to pay for a whole bring-up again. It is also the only way
# to exercise the completeness gate without one.
cmd_archive() {
  need_all
  local receipt="${1:-$receipt_file}" store
  [[ -s "$receipt" ]] || fail "no receipt at $receipt; there is nothing seeded to archive"
  for store in "${stores[@]}"; do
    force_wal_archive "$store"
    wait_for_new_wal "$store"
    assert_archive_complete "$store"
  done
}

# ---------------------------------------------------------------------------
# disaster: lose everything except the off-cluster archive and the artifact
# ---------------------------------------------------------------------------

cmd_disaster() {
  need kind; need docker
  local receipt="${1:-$receipt_file}" f store
  # Check BEFORE destroying. A disaster that discovers the archive was missing
  # afterwards is a real disaster rather than a drill.
  for f in "$escrow_file" "$receipt" "$backup_creds_file"; do
    [[ -s "$f" ]] || fail "refusing to simulate a disaster: $f is missing or empty. Run 'up' first."
  done
  grep -qx -- "$minio_container" <<<"$(docker ps --format '{{.Names}}')" ||
    fail "refusing to simulate a disaster: the object store $minio_container is not running,
so there is nothing holding the archive the restore would read."
  # 🔴 EVERY store, because this check's entire purpose is to be BEFORE the
  # destruction. It was a bare `assert_archive_complete` — which, once the function
  # took a store argument defaulting to rdb, silently narrowed to half the instance:
  # a missing or incomplete EVENT archive would have been discovered only after the
  # cluster was gone, which is a real disaster rather than a drill.
  for store in "${stores[@]}"; do
    assert_archive_complete "$store"
  done

  say "SIMULATING TOTAL LOSS of the cluster and the local cluster and instance state"
  # delete_cluster also removes ~/.devicechain/clusters/<uid>, the install's state.
  delete_cluster
  # ~/.devicechain/instances/<instance> holds the instance's OpenTofu state and
  # nothing recoverable. A real disaster takes it too, and keeping it — or the
  # cluster state above — would make the rebuild a test of `tofu apply` convergence
  # rather than of a runbook an operator can follow on a new laptop.
  remove_instance_state "$instance"
  note "kept (as an off-site copy would be): the $bucket_rdb archive, $escrow_file, $receipt"
}

# ---------------------------------------------------------------------------
# rebuilding, restoring, verifying
# ---------------------------------------------------------------------------

# require_no_instance enforces the premise BOTH rebuild paths depend on: a cluster
# that is not already running this instance.
#
# create_cluster reuses an existing cluster, and `dcctl install` is re-runnable over
# one, which is right after `disaster` has destroyed it and catastrophic when it has
# not. A surviving instance still holds its ORIGINAL root key, and `dcctl bootstrap`
# deliberately preserves the key of an instance that already exists (that is the
# guard in ExistingRootKey). So without
# this check:
#
#   `up` then `restore` prints DRILL PASSED having decrypted a secret that was
#       never lost, in a cluster whose etcd never went away — which is precisely
#       the restore-in-place rehearsal this whole workstream exists to discredit.
#   `up` then `control` prints the loudest banner in the script, claiming the root
#       key does not protect the data, over an operator-sequencing mistake.
#
# `all` was safe because it runs `disaster` between phases, but the standalone
# phases are documented and both were wrong. The precondition belongs here, not in
# the caller.
#
# 🔴🔴 IT ASKS A QUESTION THAT CAN STILL BE ANSWERED YES. It used to be
# `kubectl get ns "$instance"` — the bare id. Once an instance's namespace gained the
# `dci-` prefix that name is one nothing creates any more, so the lookup would answer
# "not there" for a fully running instance, every time, for ever. A guard that cannot
# fire does not protect the premise, it just stops mentioning it: `up` then `restore`
# would print DRILL PASSED over a cluster that never lost anything, which is the one
# outcome this whole rig exists to make impossible. A rename must not be able to do
# that again, which is why the question below is asked by LABEL and not only by name.
#
# What it actually means is "is this instance still in this cluster?", and there are
# three ways for the answer to be yes:
#
#   1. a namespace carrying devicechain.io/instance=<id>, WHATEVER it is called. Both
#      dcctl (ensureNamespaceForRelease) and the chart write that label on the
#      namespace, so this is the name-independent form of the question and the one
#      that survives the next rename.
#   2. dci-<id>, the namespace this release builds — belt and braces with (1), for a
#      namespace whose labels were stripped by hand.
#   3. <id>, the UNPREFIXED namespace an instance built by an EARLIER release lives
#      in. Nothing here builds one, so it is never a target; it is checked because
#      such an instance is exactly as alive, and exactly as fatal to the premise, as a
#      prefixed one. Walking past it would be the old bug with extra steps.
#
# 🔑 (3) IS QUALIFIED AND (1)/(2) ARE NOT, and that asymmetry is the point of the
# prefix. `dci-<id>` is a name only an instance can hold — dcctl refuses to build into
# one that is not this instance's — but the BARE id is a name an instance is now
# deliberately allowed to share with a namespace the cluster owns (`monitoring`,
# `default`, `cert-manager`). Refusing on the bare name alone would fail the drill on
# a cluster component that has nothing to do with it. So (3) counts only when that
# namespace holds this instance's config Secret — which is not an arbitrary tell, it
# is the object carrying the ROOT KEY, i.e. the exact thing that makes the premise
# false.
#
# It names what it found, so the operator is told which namespace to deal with rather
# than being told the phase refuses.
instance_namespaces_present() {
  {
    kubectl --context "$kube_context" get ns \
      -l "devicechain.io/instance=$instance" -o name 2>/dev/null || true
    kubectl --context "$kube_context" get ns "$(instance_namespace)" -o name 2>/dev/null || true
    # (3): the bare id, qualified by this instance's config Secret being in it.
    if kubectl --context "$kube_context" -n "$instance" get secret "dci-$instance-config" \
      >/dev/null 2>&1; then
      printf 'namespace/%s\n' "$instance"
    fi
  } | sed 's#^namespace/##' | sort -u
}

require_no_instance() {
  local found
  found="$(instance_namespaces_present)"
  if [[ -n "$found" ]]; then
    fail "cluster $cluster is still running instance $instance, in namespace(s):

$(sed 's/^/  /' <<<"$found")

This phase rebuilds the instance from the archive, and its whole premise is a
cluster that lost everything. A surviving instance keeps its original root key, so
the drill would decrypt a secret it never lost (a meaningless PASS) and the
negative control would blame the crypto for a sequencing mistake.

Run 'hack/dr-rig.sh disaster' first, or 'hack/dr-rig.sh all' to do it in order."
  fi
}

judge_fence_rebuild() {
  local rc="$1" out="$2" plant="$3" releases
  # dcctl's instance chart stores every revision as a Helm Secret in default, including failed ones.
  releases="$(k -n default get secrets -l "owner=helm,name=dc-$instance" -o name)" ||
    fail "restore fence verdict is inconclusive: could not read the instance's Helm release records"
  if dr_restore_fence_held "$DR_FENCE_TENANT" "$rc" "$out" "$releases"; then
    [[ "$plant" != fence ]] || fail "the planted dcctl still passed the restore fence judge"
    note "PASS: bootstrap named $DR_FENCE_TENANT's event-store fence and left no instance Helm release"
  elif [[ "$plant" == fence && "$rc" == 0 && -n "$releases" ]]; then
    note "CONTROL CAUGHT: with the check omitted, bootstrap installed the instance release and the same judge turned red"
  else
    fail "restore fence judge turned red (bootstrap exit $rc, instance Helm records: ${releases:-none})"
  fi
}

# rebuild stands a fresh cluster up and RECOVERS the instance into it from the
# off-cluster archive, seeded with whichever root key it is given.
#
# There is no separate restore step, and that is the shape of the real procedure:
# the database is recovered by CNPG as the cluster is created, from the archive,
# before any service connects to it. `--restore-root-key` is what makes that
# recovered ciphertext readable — a recovery that mints a fresh key reports success
# and leaves every secret permanently unreadable.
#
# 🔴 IT RESTORES IN TWO STEPS, AND THE ORDER IS THE PROCEDURE, NOT A CONVENIENCE. The
# disaster deleted the cluster, so the rebuild has to `dcctl install` again before it
# can bootstrap — and the install is where the RELATIONAL restore belongs, because
# that store is the cluster's and is shared by every instance on it. The bootstrap
# that follows restores the EVENT store, which is this instance's. An install that
# skipped the first half would stand up an empty relational store and every verdict
# below would be about that, not about the archive.
rebuild() {
  # $3 is the EVENT store's source serverName, and an EMPTY value means "do not
  # restore the event store". That is not a convenience flag — it is how the
  # event half's negative control is expressed. See cmd_control.
  #
  # $4 requires bootstrap to fail and explains why for the original controls.
  # $5 selects a plant. $6 sets the relational replay target for the fence judgement.
  local artifact="$1" what="$2" tsdb_from="${3:-}" expected_failure="${4:-}" plant="${5:-}"
  local rdb_at="${6:-}"
  create_cluster
  require_no_instance
  # The relational half. Always restored, in both phases: see the header — every
  # verdict this drill reaches reads that store, so a rebuild without it reports on
  # something else.
  install_cluster "$rdb_source" "$rdb_at"

  # 🔴 THE GUARD, SHOWN TO FIRE, BEFORE THE RECOVERY THAT DEPENDS ON IT.
  #
  # The relational store is back and it holds this instance's database; the cluster is
  # brand new and holds no declaration for it. That is exactly the state in which a
  # bootstrap without --restore-root-key would mint a fresh key and seal every recovered
  # row shut forever, and dcctl refuses it at step 4 for that reason. A refusal nobody
  # has watched fail is not a guard, so it is exercised here, in the one place the real
  # conditions exist — against a REAL restored store on a REAL cluster, which no unit
  # test can reach.
  #
  # --no-escrow rather than a passphrase: the run must reach step 4 to be refused, and
  # minting without one would stop in the command layer asking for an escrow passphrase
  # it has no terminal to read — a failure that looks identical from the outside and
  # would prove nothing. It is also the honest shape of the case, an operator with no
  # artifact to pass.
  say "checking that a bootstrap WITHOUT --restore-root-key is refused"
  local guard_rc=0 guard_out
  guard_out="$("$dcctl" bootstrap local "$instance" --yes --no-escrow \
    "${cluster_args[@]}" --host localhost "${image_args[@]}" ${area_args[@]+"${area_args[@]}"} 2>&1)" || guard_rc=$?
  if (( guard_rc == 0 )); then
    fail "dcctl bootstrap SUCCEEDED without --restore-root-key, onto a relational store that
was just recovered from the archive. That instance is running a freshly minted root
key over rows sealed by the old one, and every secret in them is now unreadable for
good. The guard that should have stopped this at step 4 did not."
  fi
  # 🔴 MATCHED ON WHAT ONLY THIS REFUSAL SAYS, NOT ON THE FLAG NAME. Several other
  # refusals mention --restore-root-key — describeBlockingArtifact offers it as a
  # remedy — so a grep for the flag alone would accept a bootstrap that stopped for
  # an unrelated reason and report the guard as working. This sentence is emitted by
  # the store check and nothing else.
  grep -q 'does not hold the credentials dcctl writes beside that database' <<<"$guard_out" || fail \
    "dcctl bootstrap failed without --restore-root-key, but not for the reason this
control exists to demonstrate: its output does not carry the store check's own
sentence. It may have stopped for an unrelated reason — a missing passphrase, a
blocking escrow artifact, a claim it could not take — any of which would leave the
guard untested while this phase reported it working.

$guard_out"
  note "refused by the store check (exit $guard_rc)"
  # 🔴 AND IT LEFT NOTHING — IN THE CLUSTER AND ON THIS MACHINE, which are two claims.
  # The refusal is raised before the operator install and before the declaration, so no
  # namespace should exist; require_no_instance covers that. But the namespace was never
  # going to exist at step 4 whether or not the rest worked, so that check alone would
  # pass over a broken unwind. The local record is the half that is actually at risk: it
  # is written BEFORE the pipeline runs, and only the refusal being TYPED makes the
  # command layer take it back. Untyped, `dcctl instances list` would show an instance
  # that exists nowhere and no dcctl path could clear it.
  require_no_instance
  if [[ -e "$HOME/.devicechain/instances/$instance" ]]; then
    fail "the refused bootstrap left its local record at ~/.devicechain/instances/$instance.

Nothing was installed, so that record names an instance which exists nowhere, and
\`dcctl instances list\` will keep showing it. The refusal is supposed to be typed
(ErrStoreAndKeyDisagree) so unwindLocalRecordWhenNothingWasWritten takes it back;
either it is no longer typed, or it is no longer in that function's list."
  fi
  note "nothing was left behind: no namespace, no local record"

  say "recovering $instance from the archive, under $what"
  # No --escrow-file here, and dcctl refuses the combination outright: a restored
  # instance keeps the artifact it was restored from rather than writing a second
  # one. The first live run of this rig passed both and was stopped by that guard,
  # which is the guard working.
  local restore_args=(--restore-root-key "$artifact")
  if [[ -n "$tsdb_from" ]]; then
    note "event store: recovering from $tsdb_from"
    restore_args+=(--restore-tsdb-from "$tsdb_from")
  else
    note "event store: NOT restored — it comes up empty, and that is deliberate"
  fi

  # On the login-only fresh install, let Helm hand off to dcctl's stricter awaitAreaMintRollouts.
  # Otherwise Helm waits for the single replica itself and returns a generic deadline. The dcctl
  # wait requires every replica Ready and names the stalled Deployment. Upgrade resets this overlay.
  if [[ "$plant" == login ]]; then
    printf 'rollingUpdate:\n  maxUnavailable: 1\n' >"$rig_tmp/login-rollout.yaml"
    restore_args+=(--values "$(winpath "$rig_tmp/login-rollout.yaml")")
  fi
  local boot_rc=0 boot_out=""
  boot_out="$(mktemp "${TMPDIR:-/tmp}/dc-dr-bootstrap.XXXXXX")"
  "$dcctl" bootstrap local "$instance" --yes \
    "${cluster_args[@]}" --host localhost \
    "${restore_args[@]}" "${image_args[@]}" ${area_args[@]+"${area_args[@]}"} ${building_args[@]+"${building_args[@]}"} >"$boot_out" 2>&1 || boot_rc=$?
  cat "$boot_out"

  # 🔴 A TOLERATED FAILURE IS ASSERTED IN BOTH DIRECTIONS, and the second direction
  # is the one that matters. A bare `|| true` would let the negative control accept
  # a bootstrap that SUCCEEDED — and under a decoy root key a clean bring-up means
  # the decoy was never installed, or the archive did not bring the sealed row back,
  # or the startup check did not run. Each of those leaves an instance that is not a
  # control, and the phase would carry on and report a verdict from it. So an
  # unexpected SUCCESS stops the run exactly as an unexpected failure does.
  if [[ -n "$rdb_at" ]]; then
    judge_fence_rebuild "$boot_rc" "$(cat "$boot_out")" "$plant"
  elif [[ -n "$expected_failure" ]]; then
    if (( boot_rc == 0 )); then
      [[ -z "$plant" ]] || fail "AREA CONTROL DID NOT HOLD: bootstrap succeeded, but $expected_failure"
      fail "the bootstrap SUCCEEDED, and this phase requires that it not.

$expected_failure

An instance that came up cleanly here is not a control, and every explanation is
unwelcome: --restore-root-key did not take effect and this instance is running a key
of its own, the archive did not restore the sealed row so the key was checked
against nothing, or the startup check that should have refused did not run. Nothing
below this point would be evidence."
    fi
    note "bootstrap exited $boot_rc, which this phase expects (see below)"
    case "$plant" in
      mint)
        dr_refused_for_missing_area_repair "$area" "$instance" "$(cat "$boot_out")" || {
          rm -f "$boot_out"
          fail "AREA CONTROL INCONCLUSIVE: the chart did not refuse the missing mint Secret of $area"
        }
        note "refused at the chart step for the missing mint Secret of $area"
        ;;
      login)
        dr_login_rollout_stalled "$area" "$instance" "$(cat "$boot_out")" || {
          rm -f "$boot_out"
          fail "AREA CONTROL INCONCLUSIVE: bootstrap did not name $area alone as unready in the rollout wait"
        }
        note "the release succeeded but $area alone failed its readiness wait"
        ;;
      "") ;; # the decoy's two startup refusals are checked in cmd_control
      *) fail "unknown area plant '$plant'" ;;
    esac
  elif (( boot_rc != 0 )); then
    fail "dcctl bootstrap exited $boot_rc; the instance was not recovered."
  fi

  # The bootstrap's exit code is not evidence that either database recovered. See
  # wait_for_cluster_healthy. BOTH are waited on: a recovering cluster that cannot
  # reach its archive sits in `Setting up primary` indefinitely, and the event
  # store is now half the claim.
  rm -f "$boot_out"
  wait_for_cluster_healthy rdb
  wait_for_cluster_healthy tsdb
}

# run_verify runs the drill and echoes drdrill's exit code. It does NOT decide
# what the code means — the caller does, because the same code is a pass in one
# phase and a failure in the other.
pf_pid=""
stop_port_forward() {
  [[ -n "$pf_pid" ]] || return 0
  kill "$pf_pid" 2>/dev/null || true
  # Wait, so the socket is released before the next phase tries to bind it.
  # Without this a later phase can find the port still held by the forward this
  # one just asked to stop.
  wait "$pf_pid" 2>/dev/null || true
  pf_pid=""
}
# The forward is a background child of this shell, so it outlives any `fail`
# unless something reaps it. An EXIT trap covers every way out, including the
# ones that abort mid-drill.
trap 'stop_port_forward; area_cleanup' EXIT

# port_forward_alive refuses if OUR kubectl is not the thing holding the port.
pf_port=""
port_forward_alive() {
  kill -0 "$pf_pid" 2>/dev/null && return 0
  fail "the port-forward to Postgres is not running, but port ${pf_port:-$pg_local_port} answered anyway.

Something else is listening there — a forward leaked by a run that was SIGKILLed
(the EXIT trap does not fire on SIGKILL), a parallel rig, or an unrelated local
database. The drill would read its verdict out of a database this rig did not
choose. Free the port, or set DC_DR_PG_PORT to one that is free, and re-run."
}

# $@ are extra flags handed to `drdrill verify`. Only the negative control passes
# any: --secret-area-refused, because user-management and the area that stores the
# secret are expected not to be serving there. See checkRestoredWithoutSecretArea in
# the tool.
run_verify() {
  local rc=0 waited=0
  local extra=("$@")
  # Read the credentials FIRST, and CHECK THEM. Neither half is optional.
  #
  # 🔴 `set -e` does not protect this, and a comment here used to claim it did.
  # cfg_get's `fail` runs inside a $( ), so its `exit 1` kills the subshell and
  # leaves the variable empty; and because both callers invoke this function as
  # `run_verify || rc=$?`, errexit is suppressed for run_verify's ENTIRE dynamic
  # extent — so the failing assignment does not abort either. Measured: the red
  # FAIL banner prints, the function continues with key='', and returns 0.
  #
  # Today drdrill refuses an empty root key and an empty user cannot authenticate,
  # so the outcome degrades to an INCONCLUSIVE exit 1 rather than a false verdict.
  # That protection lives in the TOOL, not here, and it is not something this
  # function should be relying on. So the values are checked where they are read.
  local key user password
  key="$(root_key)" || true
  user="$(db_user)" || true
  password="$(db_password)" || true
  local name
  for name in key user password; do
    [[ -n "${!name}" ]] || fail "run_verify could not read the instance's $name from its Secrets.
The banner above says which path was missing. Nothing below this point would be
evidence: an empty credential fails the decrypt for a reason that has nothing to
do with the escrow, which in the control phase is a control that 'held' while
testing nothing."
  done

  # 🔴 A FRESH FORWARD PER INVOCATION, every time.
  #
  # A `kubectl port-forward` to this database survives exactly ONE drdrill run.
  # The second connect through the same forward hangs with no output, and the
  # forward's own log shows `lost connection to pod`. That cost two debugging
  # sessions during the A2.5 drill and briefly looked like a defect in the
  # wrong-key path — it is not, and with a fresh forward that case returns
  # instantly. Reusing a forward makes a dead tunnel and a refused decrypt
  # indistinguishable, which is the exact false control this rig exists to avoid.
  stop_port_forward
  pf_port="$pg_local_port"
  kubectl --context "$kube_context" -n "$(store_namespace rdb)" port-forward \
    --address 127.0.0.1 "svc/$(store_service rdb)" "$pg_local_port":5432 >/dev/null 2>&1 &
  pf_pid=$!

  # "Something is listening" is not "my forward is up". A stale forward from an
  # aborted run, or anyone else's tunnel on this port, satisfies a bare TCP probe
  # while kubectl dies on a bind conflict — and the drill then verifies against a
  # database this rig did not choose, which in the control phase means an exit 0
  # and the catastrophic banner. So the liveness of OUR process is checked too.
  #
  # 🔴 AND THE CHECK IS AFTER THE LOOP, not only inside it. Inside the body it
  # runs only while the connect is FAILING — which is exactly the case where the
  # port is free and there is nothing to be confused by. The scenario the guard
  # was written for is the opposite one: a foreign listener answers on the first
  # attempt, the loop body never executes once, and the rig drives the whole
  # verdict through a stranger's tunnel. An EXIT trap does not fire on SIGKILL, so
  # a leaked forward from a previous run is a realistic way to arrive here.
  until (exec 3<>/dev/tcp/127.0.0.1/"$pg_local_port") 2>/dev/null; do
    port_forward_alive
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "the port-forward to Postgres never came up"
    sleep 1
  done
  port_forward_alive

  # A hard bound, with --kill-after so a child that ignores the TERM is still
  # reaped. Plain `timeout` waits forever in that case, which is how an earlier
  # attempt at this check hung instead of reporting anything.
  DRDRILL_ROOT_KEY="$key" PGPASSWORD="$password" \
    timeout --kill-after=10 300 "$drdrill" verify --receipt "$receipt_file" \
    --db-host 127.0.0.1 --db-port "$pg_local_port" \
    --db-user "$user" \
    --server "$api_server" --scheme "$api_scheme" "${extra[@]+"${extra[@]}"}" || rc=$?

  stop_port_forward

  # 🔴 A TIMEOUT IS NOT A VERDICT. 124 and 137 are `timeout`'s, not drdrill's, and
  # they mean the drill never reached an opinion. Letting either reach the caller
  # would make the negative control "hold" on a hung port-forward — a control that
  # passes when nothing was tested is worse than no control.
  if [[ $rc -eq 124 || $rc -eq 137 ]]; then
    fail "the drill TIMED OUT (exit $rc). That says nothing about the data: a dead
port-forward and a refused decrypt are indistinguishable from here, so this run is
INCONCLUSIVE and no result may be recorded from it. Re-run."
  fi

  return "$rc"
}

# run_event runs one half of the EVENT drill — `seed-events` or `verify-events` —
# against the instance's TimescaleDB, and echoes drdrill's exit code without
# deciding what it means. Same contract as run_verify, and same three scars:
#
#   - the credentials are read and CHECKED before anything else, because an empty
#     one produces a failure that looks like an event store that did not come back;
#   - a FRESH port-forward per invocation. A forward to this database survives
#     exactly one drdrill run — measured on the event store as well as on the
#     relational one, where the finding was first paid for. The second connect
#     hangs with no output and the forward logs `lost connection to pod`;
#   - a timeout is NOT a verdict, so 124/137 stop the rig rather than reaching the
#     caller as an outcome.
run_event() {
  local sub="$1"; shift
  local rc=0 waited=0 user password name

  user="$(tsdb_user)" || true
  password="$(tsdb_password)" || true
  for name in user password; do
    [[ -n "${!name}" ]] || fail "run_event could not read the event store's $name from the
instance config Secret. The banner above says which path was missing. Nothing
below this point would be evidence: a bad credential fails the connection for a
reason that has nothing to do with the restore."
  done

  stop_port_forward
  pf_port="$event_pg_port"
  kubectl --context "$kube_context" -n "$(store_namespace tsdb)" port-forward \
    --address 127.0.0.1 "svc/$(store_service tsdb)" "$event_pg_port":5432 >/dev/null 2>&1 &
  pf_pid=$!

  until (exec 3<>/dev/tcp/127.0.0.1/"$event_pg_port") 2>/dev/null; do
    port_forward_alive
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "the port-forward to the event store never came up"
    sleep 1
  done
  port_forward_alive

  DRDRILL_EVENT_PGPASSWORD="$password" \
    timeout --kill-after=10 300 "$drdrill" "$sub" --receipt "$receipt_file" \
    --db-host 127.0.0.1 --db-port "$event_pg_port" --db-user "$user" "$@" || rc=$?

  stop_port_forward

  if [[ $rc -eq 124 || $rc -eq 137 ]]; then
    fail "drdrill $sub TIMED OUT (exit $rc). A timeout is not a verdict: a dead
port-forward and an event store that lost its data are indistinguishable from
here, so this run is INCONCLUSIVE. Re-run."
  fi

  return "$rc"
}

# require_relational_restore asserts that the dcctl surface this drill's relational
# half rests on still EXISTS, before any work is done.
#
# 🔴 THIS USED TO BE A REFUSAL, AND THE REASON IT EXISTED IS THE REASON IT IS STILL
# HERE. Both verdicts of this drill read the relational store: the secret half
# decrypts a row that lives there, and the event half's verify-events logs in as the
# seeded identity, which lives there too. Rebuilding without restoring it would not
# produce a weaker pass — it would produce exit 1s and "not found"s that read as a
# restore that did not work, and a negative control that "holds" for a reason
# unrelated to the key.
#
# The flag has gone missing once already: recovering the relational store was a
# `dcctl bootstrap` flag, and the install/bootstrap split moved the store to the
# cluster without moving the flag with it — which nothing noticed, because every
# phase that needed it was the phase nobody could run. An unknown flag now would be
# rejected by dcctl in the middle of a rebuild, an hour into `all`; this asks first.
#
# It is called FIRST in each phase that rebuilds — before creating a cluster — so a
# missing surface stops the run before the bring-up rather than after it.
relational_restore_flag="--restore-rdb-from"
require_relational_restore() {
  grep -q -- "$relational_restore_flag" <<<"$("$dcctl" install --help 2>&1)" || fail \
    "dcctl install does not offer $relational_restore_flag, so this drill cannot recover the
RELATIONAL store — and both of its verdicts read that store: the sealed secret lives
there, and the event half's verify logs in as an identity that lives there too.

Recovering it was a 'dcctl bootstrap' flag once, and the install/bootstrap split moved
the store to the cluster without moving the flag. If that has happened again, running
on would report a failure that is not a finding.

Still runnable without it: up, archive, disaster, down."
}

# ---------------------------------------------------------------------------
# the broker logins of a restored instance
# ---------------------------------------------------------------------------
#
# WHAT A RESTORE DOES TO THEM. Nothing is carried. The escrow artifact holds the ROOT KEY alone, and
# the broker is not restored from anything: a restore is a fresh bootstrap that mints every broker
# credential again, so the rebuilt instance's areas present logins that did not exist before the
# disaster, and the old ones authenticate nowhere. The claim this drill makes about them is the one
# an operator rebuilding after a disaster depends on: THE REBUILT AREAS AUTHENTICATE, WITH THEIR OWN
# FRESHLY MINTED LOGINS, AND NOTHING ON THE REBUILT BROKER IS THE OLD SHARED ONE.
#
# 🔴 "FRESH" IS MEASURED, NOT ASSUMED. The login Secrets are fingerprinted (sha256 of the password,
# never the password) before the disaster and again after the restore, and every principal's must
# differ. A restore that quietly reused the old Secrets, or a rig that restored the wrong cluster's
# state, would otherwise pass every check below: the areas would authenticate with logins that were
# never re-minted.
logins_before_file="$work/logins-before-disaster"

# login_fingerprints prints "<secret> <sha256 of its password>" for every broker login Secret of the
# instance, sorted. An empty password is refused: a Secret with none authenticates nothing.
login_fingerprints() {
  local name pw
  kubectl --context "$kube_context" -n "$(instance_namespace)" get secrets -o json |
    jq -r --arg prefix "dci-${instance}-nats-" \
      '.items[] | select(.metadata.name | startswith($prefix)) | [.metadata.name, (.data.password // "")] | @tsv' |
    sort |
    while IFS=$'\t' read -r name pw; do
      [[ -n "$pw" ]] || {
        echo "Secret $name holds no password" >&2
        exit 1
      }
      printf '%s %s\n' "$name" "$(printf '%s' "$pw" | sha256sum | cut -d' ' -f1)"
    done
}

# logins_fresh_problems <before> <after> prints one line per way <after> is not a fresh set of
# logins for the same principals as <before>, and nothing when it is.
logins_fresh_problems() {
  local before="$1" after="$2" name same
  if [[ "$(cut -d' ' -f1 "$before")" != "$(cut -d' ' -f1 "$after")" ]]; then
    echo "the rebuilt instance has a different set of login Secrets than the original"
  fi
  [[ "$(wc -l <"$after" | tr -d '[:space:]')" -ge 3 ]] || echo "the rebuilt instance has fewer than 3 login Secrets"
  same="$(join "$before" "$after" | awk '$2 == $3 { print $1 }')"
  for name in $same; do
    echo "$name carries the SAME password as before the disaster: it was not minted again"
  done
}

assert_area_logins() {
  local after="$work/logins-after-restore" doc conf problems n bad
  [[ -s "$logins_before_file" ]] || fail "$logins_before_file is missing; run 'up' first. Without the
fingerprints taken before the disaster, nothing can say the logins were minted again."
  login_fingerprints >"$after" || fail "could not read the rebuilt instance's login Secrets"

  say "THE BROKER LOGINS — do the rebuilt areas authenticate with freshly minted per-area logins?"

  # The document tells every area to use its own login, and names no shared one.
  doc="$(instance_config)"
  [[ "$(jq -r '.infrastructure.nats.auth.areaLogins // false' <<<"$doc")" == true ]] ||
    fail "the rebuilt instance's document does not tell the areas to use their own logins (areaLogins)"
  [[ -z "$(jq -r '.infrastructure.nats.auth.user // empty' <<<"$doc")" &&
    -z "$(jq -r '.infrastructure.nats.auth.password // empty' <<<"$doc")" ]] ||
    fail "the rebuilt instance's document names a shared broker login; a fresh bootstrap never mints one"

  # ...and the rebuilt broker has no such user, but a login for every area.
  conf="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get configmap dc-nats-config -o jsonpath='{.data}')" ||
    fail "could not read the rebuilt broker's configuration"
  if grep -q 'dc_service' <<<"$conf"; then
    fail "the rebuilt broker's configuration names dc_service"
  fi
  n="$(grep -o 'dc-[a-z0-9-]*-g[0-9][0-9]*' <<<"$conf" | sort -u | wc -l | tr -d '[:space:]')"
  [[ "$n" -ge 3 ]] || fail "the rebuilt broker holds only $n per-area logins, so the check above is a statement about an empty configuration"
  note "the document names no shared login, and the broker holds $n per-area logins and no dc_service ✓"

  # Every login is new.
  problems="$(logins_fresh_problems "$logins_before_file" "$after")"
  [[ -z "$problems" ]] || fail "THE REBUILT LOGINS ARE NOT FRESH:
$problems"
  note "every one of $(wc -l <"$after" | tr -d '[:space:]') login Secrets differs from the one before the disaster ✓"
  # THE NEGATIVE CONTROL: the freshness check, given a restore that carried the old logins over.
  if [[ -z "$(logins_fresh_problems "$logins_before_file" "$logins_before_file")" ]]; then
    fail "NEGATIVE CONTROL FAILED: the freshness check passed a set of logins identical to the original"
  fi
  note "the same check rejects an unchanged set, so it can fail ✓"

  # ...and the areas that mount them are up, which is the authentication itself: a service refused
  # by the broker fails closed at start and never becomes ready.
  bad="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get deployments -o json |
    jq -r '[.items[] | select([.spec.template.spec.containers[].env[]? | select(.name == "DC_NATS_USER")] | length > 0)]
      | (if length < 3 then "only \(length) Deployment(s) mount a broker login" else empty end),
        (.[] | select((.status.readyReplicas // 0) < (.spec.replicas // 1)) | "\(.metadata.name) is not ready (\(.status.readyReplicas // 0)/\(.spec.replicas // 1))")')" ||
    fail "could not read the rebuilt instance's Deployments"
  [[ -z "$bad" ]] || fail "AN AREA THAT MOUNTS A BROKER LOGIN IS NOT UP on the rebuilt instance:
$bad"
  note "every area that mounts a broker login is ready ✓"

  # ...and none was refused.
  # The log is captured before it is searched: piped into `grep -q`, a match closes the pipe early,
  # kubectl dies of the broken pipe, and under pipefail that turns the very match into "no match".
  local pod podlog refused=""
  for pod in $(kubectl --context "$kube_context" -n "$(instance_namespace)" get pods -o name); do
    podlog="$(kubectl --context "$kube_context" -n "$(instance_namespace)" logs "$pod" --all-containers --tail=500 2>/dev/null || true)"
    if grep -qi 'authorization violation' <<<"$podlog"; then
      refused+=" $pod"
    fi
  done
  [[ -z "$refused" ]] || fail "the broker refused a login on the rebuilt instance (Authorization Violation in:$refused)"
  note "no pod's log records a refused broker login ✓"
}

cmd_restore() {
  need_all
  build_tools
  require_relational_restore
  load_exit_codes
  for f in "$escrow_file" "$receipt_file" "$backup_creds_file"; do
    [[ -s "$f" ]] || fail "$f is missing or empty; run 'up' then 'disaster' first"
  done

  rebuild "$escrow_file" "the ESCROWED root key" "$(tsdb_source)"

  # The premise, asserted with the shipped tool rather than assumed: this instance
  # really is running the key the artifact holds. `escrow verify` compares the
  # artifact's fingerprint against the key the instance is live on, so a restore
  # that silently seeded something else is caught here rather than being blamed on
  # the decrypt two steps later.
  say "confirming the rebuilt instance runs the ESCROWED key"
  "$dcctl" secrets escrow verify "$escrow_file" --instance "$instance" \
    --kube-context "$kube_context" ||
    fail "the rebuilt instance is NOT running the key in $escrow_file, so nothing
after this point would be a test of the escrow"

  say "waiting for the recovered instance API to route"
  wait_for_api user-management
  wait_for_api notification-management

  # The area variant, judged before any other step can repair what the recovery bootstrap did not.
  area_after_recovery

  assert_area_logins

  say "THE DRILL — can this cluster read the old cluster's secret?"
  local rc=0
  run_verify || rc=$?
  if [[ $rc -ne 0 ]]; then
    fail "the restored instance could NOT read the secret (drdrill exit $rc).
This is the finding the whole A5 workstream exists to prevent, reproduced in a
rehearsal. Read drdrill's output above: exit 3 means the escrowed key did not fit,
exit 4 means the row never came back, exit 1 means the drill could not run."
  fi
  say "THE EVENT DRILL — did the telemetry, and TimescaleDB's own machinery, survive?"
  rc=0
  run_event verify-events --server "$api_server" --scheme "$api_scheme" || rc=$?
  if [[ $rc -ne 0 ]]; then
    fail "the restored instance did NOT bring the event store back (drdrill exit $rc).
Read drdrill's output above: exit 4 means the telemetry never came back, exit 5
means it came back incomplete or changed, exit 6 means the rows are fine and
TimescaleDB's own machinery is not — the partitioning, the aggregate's
materialization, a compressed chunk or the job scheduler. Exit 1 means the drill
could not run and this says nothing either way."
  fi

  buildings_after_recovery

  # Last, because it changes the instance: the area's credentials lost again and repaired by upgrade.
  area_remove_and_upgrade

  say "DRILL PASSED — a secret sealed by a cluster that no longer exists was read by
the cluster that replaced it, and the telemetry that cluster recorded is served by
its replacement, from two archives and an escrow artifact alone."
}

# 🔴 THE SENTENCE THE NEGATIVE CONTROL'S FIRST LEG RESTS ON.
#
# A literal copy of part of core/secrets' refusal, carried across a process and a
# language boundary — which is the shape load_exit_codes exists to avoid. Rewording
# the Go message would leave every Go test green and every build clean while this
# rig stopped finding its sentence forever, and "the refusal never appeared" reads
# as a broken cluster rather than as a stale string.
#
# There is no `drdrill codes` equivalent to import it from: the refusal is produced
# by a SERVICE running inside the cluster, not by a tool this rig executes. So the
# coupling is pinned from the other side instead — TestRigGrepsForTheRefusalItAsserts
# in backend/core/secrets reads THIS assignment out of THIS file and fails if the
# real refusal no longer contains it. Change either and the Go suite says so.
root_key_refusal="the configured instance root key does not open this service"

# assert_startup_refusal is the negative control's FIRST leg, and it is new. Until a
# service checked its root key against its own stored ciphertext at startup, the
# control's only evidence arrived at the end, from a failed decrypt.
#
# It asserts the SPECIFIC refusal, from the SPECIFIC area, in that area's own log.
# "The area never became ready" is not evidence: an image that would not pull, a node
# under memory pressure and a database that never came back all produce it, and a
# control that holds for any of those has tested nothing. That is the exact shape
# this rig exists to argue against, so the assertion names the cause or stops.
assert_startup_refusal() {
  local area="$1" waited=0 limit=300 pods pod logs state
  say "asserting $area refused to start, and refused ON THE ROOT KEY"
  while true; do
    pods="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get pods \
      -l "devicechain.io/functional-area=$area" -o name 2>/dev/null || true)"
    for pod in $pods; do
      # BOTH the current container's log and the last TERMINATED one, concatenated.
      # A service that exits during startup is restarted, so the evidence usually
      # lives in a container that no longer exists; and while the pod sits in
      # CrashLoopBackOff there may be no current container to read at all. Reading
      # only one of the two makes the verdict depend on where in the backoff cycle
      # this call happened to land, which is a control that passes intermittently.
      logs="$(kubectl --context "$kube_context" -n "$(instance_namespace)" logs "$pod" --tail=-1 2>/dev/null || true)
$(kubectl --context "$kube_context" -n "$(instance_namespace)" logs "$pod" --previous --tail=-1 2>/dev/null || true)"
      if grep -qF -- "$root_key_refusal" <<<"$logs"; then
        say "REFUSAL OBSERVED — $area named the instance root key and did not start.
The self-test unwrapped this instance's stored DEK with the key it was given, failed,
and said so once at startup instead of serving a credential it cannot open. That is
the first half of the control, and it is the half that did not exist before."
        return 0
      fi
      # A READY pod ends this immediately rather than after the timeout: a service
      # that is serving has built its secret store, so the key it was given opens the
      # ciphertext and the decoy did not take. Waiting five more minutes to report
      # that as "no refusal found" would describe it as the wrong problem.
      if [[ "$(kubectl --context "$kube_context" -n "$(instance_namespace)" get "$pod" \
        -o 'jsonpath={.status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)" == "True" ]]; then
        fail "$area is READY, and this phase requires that it refuse to start.

It built its secret store, so the root key this instance is running DOES open the
ciphertext recovered from the archive. Either the decoy artifact was not honoured, or
the archive restored something other than the sealed row. This is not a control."
      fi
    done
    if (( waited >= limit )); then
      state="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get pods \
        -l "devicechain.io/functional-area=$area" -o wide 2>&1 || true)"
      [[ -n "$pods" ]] || fail "no $area pod exists in namespace $(instance_namespace) after ${waited}s.

The control needs that service to START and REFUSE. One that was never scheduled
refuses nothing, so there is no evidence here in either direction — the deploy did
not get far enough to run the thing under test.

$state"
      fail "$area did not refuse on the root key within ${waited}s.

Its log — current container and previous — does not contain:

  $root_key_refusal

🔴 That is INCONCLUSIVE, not a control that held. Either the service is down for some
other reason, in which case the check under test never ran, or the sentence has moved
and this rig is now grepping for something nobody emits. Read its state and its log
before reading anything below.

$state"
    fi
    sleep 5
    waited=$((waited + 5))
  done
}

# cmd_control is the check on the check.
#
# 🔴 IT REBUILDS TWICE, AND THE EVENT HALF RUNS FIRST, ON A REBUILD OF ITS OWN.
#
# Both controls used to share one rebuild — the decoy one — and they cannot any more.
# The event half's verify-events authenticates through the API as the seeded
# identity, and under a decoy root key there is no API: user-management seals the
# instance's JWT signing key under the root key, so it refuses to start exactly as
# notification-management does, and with it goes every login and every service that
# validates a token. The event control would die on a login rather than reach its
# question. So it gets a rebuild where the API can serve — the ESCROWED key, the
# relational store restored, the event store deliberately NOT — and the cluster is
# then destroyed again, as the `all` sequence's disaster does, before the decoy
# rebuild starts from the same nothing.
#
# 🔴 THE SECRET HALF'S CONTROL FAILS TWICE, AT TWO DIFFERENT DEPTHS, and both are
# asserted. That is not belt-and-braces: they are separate claims, and until #991
# only the second one existed.
#
#   1. A service that stores secrets checks its instance root key against its own
#      stored ciphertext as it builds the secret store, and refuses to start if the
#      key does not open it. So the decoy rebuild does NOT produce a running instance
#      — user-management and notification-management both refuse, `dcctl bootstrap`
#      never sees every area become ready, and the phase tolerates that (see the
#      fourth argument to rebuild). What it does NOT tolerate is a bring-up that
#      failed without those refusals in the logs: a readiness timeout is the least
#      specific failure this rig can produce, and a control that holds for "the
#      cluster was slow" has stopped being evidence for the key.
#      assert_startup_refusal is what keeps the two apart, once per area.
#   2. The ciphertext itself still does not decrypt, and run_verify still says so
#      with its own exact exit code. It reads the database through its own
#      port-forward rather than through any API, so it stands as a genuinely
#      independent leg — it does not care that the areas refused to serve, and it
#      would report the same code if the refusal had never been implemented.
#
# 🔴 NO `wait_for_api` RUNS AFTER THE DECOY REBUILD, and none can. user-management and
# notification-management cannot become ready there by design, and the other areas
# cannot validate a token without user-management's signing keys — so waiting for any
# of them would be waiting for something this phase has just made impossible, and the
# run would die on a timeout instead of reading its own result. What proves the
# recovered relational store is serving is a DATABASE read instead: see
# checkRestoredWithoutSecretArea in drdrill, which finds this run's identity and its
# membership in the restored user-management tables.
#
# It recovers the SAME instance from the SAME archive under a root key that is not
# the instance's. Everything else is identical. If the secret still decrypts, then
# the drill's pass says nothing — the verifier is not actually testing the key —
# and the rig says so in those words.
#
# The wrong key arrives as a DECOY escrow artifact minted by `drdrill decoy`. That
# is not a shortcut around the CLI: dcctl used to refuse a relational restore
# without --restore-root-key (the guard against silently losing every secret), so
# the old control — "rebuild with --no-escrow" — could not be expressed at all. See
# the long comment on runDecoy for what the substitution does and does not stand
# in for.
#
# 🔴 THAT REFUSAL CAME BACK, IN A DIFFERENT PLACE AND KEYED ON DIFFERENT EVIDENCE.
# It could never return to `install`: an install has no instance and no escrow
# artifact to check a root key against, and `dcctl bootstrap` runs afterwards,
# possibly much later, possibly from another machine. So the bootstrap asks the
# STORE instead — a database already sitting there under this instance's name, with
# none of the credentials dcctl writes beside it, can only have outlived the cluster
# that made it — and refuses to mint over it. rebuild exercises exactly that, just
# above, before every recovery this rig performs.
#
# It does NOT make this phase redundant, and the reason is the whole point of the
# decoy: the refusal fires when there is NO key, and this control is about a WRONG
# one. `--restore-root-key <decoy>` satisfies the guard and still cannot open the
# row, which is a question only the crypto can answer. See runDecoy.
#
# 🔴 THE CONTROL'S PREMISE IS THE RELATIONAL RESTORE. Without it the control instance
# holds no sealed row at all — the secret-storing areas' startup self-tests have
# nothing to refuse on, and run_verify reports NOT-FOUND rather than DECRYPT-FAILED, so
# neither leg holds and the phase teaches nothing. rebuild restores it in every phase
# for exactly that reason; require_relational_restore is what stops this phase before
# it can report on something else.
cmd_control() {
  need_all
  build_tools
  require_relational_restore
  load_exit_codes
  for f in "$escrow_file" "$receipt_file" "$backup_creds_file"; do
    [[ -s "$f" ]] || fail "$f is missing or empty; run 'up' then 'disaster' first"
  done

  # 🔴 No --restore-tsdb-from, and that empty third argument IS the event half's
  # negative control.
  #
  # The secret half's control is "the same archive under the wrong key" — there is
  # no equivalent for event data, which carries no ciphertext and no key. The
  # claim that needs controlling here is a different one: that verify-events can
  # report ABSENCE. It passes on a restored cluster; until it has been shown to
  # FAIL on one where nothing was restored, a verify-events that always passed
  # would be indistinguishable from a restore that always worked.
  #
  # So this cluster gets an event store that is fresh rather than restored —
  # event-management migrates an empty schema onto it at startup, which is the
  # hardest version of the test: every hypertable, the continuous aggregate and
  # every policy are PRESENT and correct, and only the data is missing.
  #
  # Under the ESCROWED key, so the API it authenticates through can serve at all.
  # Which key this rebuild runs does not touch the claim under test — event data is
  # not sealed — and it is the only key under which the login can succeed.
  #
  # 🔑 Because it is not restored, this dc-tsdb is a fresh event store, and a fresh
  # one archives under a path of its own generation — so it archives into an empty
  # path beside the original's rather than colliding with it. Verdict-neutral either
  # way: the control asserts the telemetry is ABSENT, which needs no archive.
  rebuild "$escrow_file" "the ESCROWED root key, with the event store NOT restored (the event control)" ""

  say "waiting for the recovered instance API to route"
  wait_for_api user-management
  wait_for_api event-management

  # This cluster's event store was never restored, so verify-events must say the
  # telemetry is not there — and must say it with the NOT-FOUND code specifically.
  #
  # Any other outcome is a different problem wearing the same clothes: exit 6 would
  # mean it tripped over TimescaleDB's machinery before it ever looked for a row
  # (so the absence was never actually detected), and exit 1 means it could not run.
  # Only exit $DRDRILL_EXIT_NOT_FOUND shows the check reaching the question and
  # answering it correctly.
  say "NEGATIVE CONTROL, EVENT HALF — an event store that was never restored"
  local rc=0
  run_event verify-events --server "$api_server" --scheme "$api_scheme" || rc=$?

  case "$rc" in
    "$DRDRILL_EXIT_OK")
      fail "THE EVENT CONTROL DID NOT HOLD.

verify-events PASSED against an event store that was never restored. Whatever it
is reading, it is not this run's telemetry — so its pass in the restore phase is
worth nothing, and no event-restore result may be recorded from this run."
      ;;
    "$DRDRILL_EXIT_NOT_FOUND")
      say "EVENT CONTROL HELD — the telemetry was absent and was reported absent.
The schema is all there (event-management migrated it onto an empty cluster:
hypertables, the continuous aggregate, every policy) and the data is not. The
check reached the question and answered it, which is what makes its pass in the
restore phase mean something."
      ;;
    *)
      fail "THE EVENT CONTROL DID NOT RUN (drdrill exit $rc).

INCONCLUSIVE, not a result. The control is only evidence when it reports the data
MISSING (exit $DRDRILL_EXIT_NOT_FOUND); exit $DRDRILL_EXIT_TIMESCALE_BROKEN means it stopped at TimescaleDB's machinery
before it looked for a row, and exit $DRDRILL_EXIT_SETUP means it could not run at all."
      ;;
  esac

  # The same loss `disaster` simulates, and for the same reason: the decoy rebuild's
  # premise is a cluster that lost everything. A surviving instance keeps the key it
  # is running — the ESCROWED one, here — and require_no_instance would refuse to
  # rebuild over it. Not cmd_disaster itself: its pre-checks are about the archive
  # `up` wrote, which this phase only reads.
  say "destroying the event-control cluster before the decoy rebuild"
  delete_cluster
  remove_instance_state "$instance"

  say "minting a decoy escrow artifact — a well-formed artifact holding the WRONG key"
  rm -f "$decoy_file"
  "$drdrill" decoy --instance "$instance" --out "$decoy_file" ||
    fail "could not mint the decoy artifact; there is no control to run"

  # The event store is not restored here either; nothing in this half reads it.
  rebuild "$decoy_file" "a DECOY root key (the negative control)" "" \
    "user-management and notification-management both seal what they store under the
root key, so under a decoy both refuse to start and the instance never becomes
ready. The bootstrap reporting that as a readiness timeout is the EXPECTED outcome
of this phase, and each refusal is asserted immediately below."

  # The control's premise, asserted BOTH ways. Either half alone is insufficient:
  #
  #   - verifying against the decoy proves the artifact was honoured rather than
  #     ignored, so a failed decrypt below is the key and not a broken restore;
  #   - failing to verify against the REAL artifact proves the key it is running
  #     is genuinely not the one the ciphertext was sealed under.
  #
  # If only the second were checked, an instance that had minted some third key of
  # its own would pass the check and the control would "hold" without the decoy
  # ever having taken effect.
  say "confirming the control instance runs the DECOY key"
  "$dcctl" secrets escrow verify "$decoy_file" --instance "$instance" \
    --kube-context "$kube_context" ||
    fail "the control instance is NOT running the decoy key, so --restore-root-key was
not honoured and this phase is not a control. Nothing below would be evidence."

  # 🔴 The real artifact is DECODED first, on its own.
  #
  # `escrow verify` exits non-zero identically for "the fingerprints differ", "this
  # file is not a readable artifact" and "the cluster would not answer" — one error
  # path, no distinct codes. So a truncated $escrow_file (still passing the -s
  # guard above) would fail to decode, and the premise below would be declared held
  # without a fingerprint ever having been compared. `escrow show` reads and parses
  # the artifact without touching the cluster, which separates the two.
  say "confirming the escrowed artifact is still readable at all"
  "$dcctl" secrets escrow show "$escrow_file" >/dev/null ||
    fail "$escrow_file does not parse as an escrow artifact. The check below would
'hold' for that reason rather than for a key mismatch, which is not a control."

  # And stderr is NOT suppressed here — if this refuses, the reason is the whole
  # point.
  say "confirming the control instance does NOT run the escrowed key"
  if "$dcctl" secrets escrow verify "$escrow_file" --instance "$instance" \
    --kube-context "$kube_context" >/dev/null; then
    fail "the control instance is running the ESCROWED key, so it is not a control.
It was recovered under a decoy artifact and should be running that key; that it is
not means the instance survived the disaster, or the key came from somewhere this
rig does not know about. Nothing below would be evidence."
  fi

  # LEG ONE, once per area that seals under the root key. Asserted after the two
  # escrow checks above rather than before them, so that "the decoy key is genuinely
  # installed" is already established when this reads the refusal — otherwise a
  # missing refusal would be reported as a stale grep string when the truth was that
  # the wrong key never took effect.
  assert_startup_refusal notification-management
  assert_startup_refusal user-management

  say "NEGATIVE CONTROL, LEG TWO — the same archive, recovered under a different root key"
  rc=0
  # 🔴 --secret-area-refused, and it is NOT "skip the API check".
  #
  # `verify`'s ordinary precheck asks notification-management whether the channel is
  # back. In this phase that area has refused to start — which is the very thing leg
  # one just asserted — and so has user-management, so no question can be asked of
  # the API at all.
  #
  # The flag swaps that premise for a harder pair: this run's identity must be in the
  # restored user-management tables and still hold this run's tenant membership (so
  # the relational restore demonstrably landed, on rows THIS run wrote — read from the
  # database, since no login can succeed here), and neither refusing area may answer.
  # Passing it against a healthy instance fails; passing it against an instance that
  # restored nothing fails. It cannot be used to delete the check, which is what
  # happened to the --skip-api flag that used to exist.
  run_verify --secret-area-refused || rc=$?

  case "$rc" in
    "$DRDRILL_EXIT_OK")
      fail "THE NEGATIVE CONTROL DID NOT HOLD.

An instance running a key it was never sealed under decrypted the old cluster's
secret. That is catastrophic in one of two ways, and both invalidate every drill
result:

  - the root key is not actually what protects the data, or
  - the drill is not reading what it claims to read.

No restore result may be recorded from this run."
      ;;
    "$DRDRILL_EXIT_DECRYPT_FAILED")
      say "NEGATIVE CONTROL HELD — the secret was present and did NOT decrypt.
The row recovered from the archive, the database served it, and the key this
cluster was given could not open it. That is the failure mode the escrow artifact
exists to prevent, and it has now been observed rather than assumed."
      ;;
    *)
      fail "THE NEGATIVE CONTROL DID NOT RUN (drdrill exit $rc).

That is INCONCLUSIVE — neither a pass nor a failure. The control is only evidence
when it fails at the DECRYPT (exit $DRDRILL_EXIT_DECRYPT_FAILED); exit $DRDRILL_EXIT_NOT_FOUND means the row never
recovered and exit $DRDRILL_EXIT_SETUP means the drill could not get far enough to have an opinion.
Fix what the output above reports and re-run rather than reading this either way."
      ;;
  esac

  # Independent restores, each omitting one repair.
  area_plant_control
  area_login_plant_control
}

# destroy_rig_instance runs `dcctl destroy` for the drill's instance, on a cluster
# that is still there to be torn down from.
#
# WHY DESTROY BEFORE delete_cluster, when deleting the cluster takes the instance with
# it anyway: destroying first exercises the real teardown an operator runs, and leaves
# no local instance state for remove_instance_state to sweep up behind it.
#
# 🔴 IT ONLY ATTEMPTS WHAT CAN WORK, AND NEVER ABORTS `down`. The rig runs `set -euo
# pipefail`, so a failing destroy left unguarded would exit before the cluster, the
# object store and the working directory are removed. Hence `|| warn`. And it skips,
# SAYING WHY, when there is no dcctl, no instance state, or no cluster. No instance
# state is the NORMAL case after `disaster`, which removes it without dcctl on purpose
# — a disaster that dcctl helped with is not one — so `disaster` is not changed to suit
# this.
#
# --kube-context is passed rather than left to the instance record: the rig knows which
# cluster it bootstrapped into, and without a readable record destroy would guess
# kind-<instance>, which is not this rig's cluster.
destroy_rig_instance() {
  if [[ ! -x "$dcctl" ]]; then
    note "not destroying instance $instance: dcctl is not built at $dcctl"
    return 0
  fi
  if [[ ! -d "${HOME:?}/.devicechain/instances/$instance" ]]; then
    note "not destroying instance $instance: there is no ~/.devicechain/instances/$instance (expected after 'disaster')"
    return 0
  fi
  if ! grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; then
    note "not destroying instance $instance: kind cluster $cluster is not running"
    return 0
  fi
  say "destroying instance $instance in kind cluster $cluster"
  "$dcctl" destroy local "$instance" --yes --kube-context "$kube_context" ||
    warn "dcctl destroy of instance $instance exited $?; deleting the cluster anyway"
}

cmd_down() {
  need kind; need docker
  destroy_rig_instance
  delete_cluster
  minio_down
  if [[ -d "$work" ]]; then
    say "removing the rig's working directory $work"
    rm -rf "${work:?}"
  fi
  remove_instance_state "$instance"
}

# The completed-only list keeps the journal visible after the tenant row is gone.
fence_deletion_record() {
  local data
  data="$(adm '{tenantDeletions(criteria:{pageNumber:1,pageSize:10,completed:true}){results{token epoch completedAt}}}')" || return 1
  jq -ce --arg t "$DR_FENCE_TENANT" \
    '.tenantDeletions.results[] | select(.token == $t and (.completedAt // "") != "")' <<<"$data"
}

cmd_fences() {
  [[ -z "$area" ]] || fail "fences runs on the default instance profile. Unset DC_DRRIG_AREAS."
  local target_file="$work/fence-before-delete" deletion_receipt="$work/fence-deletion.json"
  local namespace um admin_token="" admin_token_issued_at="" admin_pw tier request refused
  local pg_ns pg_primary target event_source clean_dcctl="$dcctl"
  namespace="$(instance_namespace)"
  # shellcheck disable=SC2034 # read by hack/lib/area-rig.sh (adm, admin_login)
  um="$api_scheme://$api_server/api/user-management"

  mkdir -p "$work"
  # 150s clears the 120s retained-message cache plus the 20s broker purge budget.
  cat >"$work/fence-values.yaml" <<'YAML'
functionalAreas:
  user-management:
    config:
      tenantPurge:
        settleSeconds: 150
        tokenHoldSeconds: 5
YAML
  prepare_archive --values "$(winpath "$work/fence-values.yaml")"
  wait_for_api user-management

  say "seeding tenant $DR_FENCE_TENANT and recording its pre-deletion recovery point"
  admin_pw="$(superuser_seed)" || fail "could not read the original superuser password"
  [[ -n "$admin_pw" ]] || fail "the original superuser password is empty"
  admin_login
  tier="$(adm '{tenantTiers{token}}' | jq -er '.tenantTiers[0].token')" || fail "the instance has no tenant tier"
  request="$(jq -n --arg t "$DR_FENCE_TENANT" --arg tier "$tier" '{r:{token:$t,name:$t,tierToken:$tier}}')"
  local create='mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}'
  adm "$create" "$request" | jq -e --arg t "$DR_FENCE_TENANT" '.createTenant.token == $t' >/dev/null ||
    fail "could not create tenant $DR_FENCE_TENANT"

  pg_ns="$(store_namespace rdb)"
  pg_primary="$(pg_pod rdb)"
  # The temporary table's catalog transaction writes a commit after the database timestamp.
  # Time-target replay can therefore reach the target using WAL archived before the delete.
  target="$(psql_in "$instance" "SELECT to_char(clock_timestamp() AT TIME ZONE 'UTC', 'YYYY-MM-DD\"T\"HH24:MI:SS.US\"Z\"');
    CREATE TEMP TABLE dr_fence_replay_marker (marker integer)")" || fail "could not record a relational recovery point"
  [[ "$target" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}\.[0-9]{6}Z$ ]] ||
    fail "the relational primary did not return an RFC3339 recovery point"
  printf '%s\n' "$target" >"$target_file"
  cmd_archive "$target_file"

  say "deleting tenant $DR_FENCE_TENANT and waiting for its journal to complete"
  adm 'mutation($t:String!){deleteTenant(token:$t)}' "$(jq -n --arg t "$DR_FENCE_TENANT" '{t:$t}')" |
    jq -e '.deleteTenant == true' >/dev/null || fail "the API did not accept the tenant deletion"
  wait_for 720 "the completed deletion of $DR_FENCE_TENANT" fence_deletion_record
  fence_deletion_record >"$deletion_receipt" || fail "could not record the completed tenant deletion"
  cmd_archive "$deletion_receipt"

  # Each rebuild reads the original source and archives to its own stamped path.
  event_source="$(tsdb_source)"
  cmd_disaster "$deletion_receipt"
  rebuild "$escrow_file" "the pre-deletion registry and latest events" "$event_source" '' '' "$target"
  cmd_disaster "$deletion_receipt"
  build_planted_dcctl "$DR_FENCE_PLANT_SITE"
  dcctl="$planted_dcctl"
  rebuild "$escrow_file" "the same restore points with the fence check omitted" "$event_source" '' fence "$target"
  dcctl="$clean_dcctl"
  cmd_disaster "$deletion_receipt"
  rebuild "$escrow_file" "the latest registry and latest events" "$event_source"

  wait_for_api user-management
  # The recovered identity keeps its original password. Use a fresh login on this cluster.
  admin_token="$(login superuser@devicechain.local "$admin_pw")" || fail "could not sign in to the recovered registry"
  [[ -n "$admin_token" && "$admin_token" != null ]] || fail "recovered registry did not issue an identity token"
  # shellcheck disable=SC2034 # read by hack/lib/area-rig.sh (admin_login)
  admin_token_issued_at="$SECONDS"
  [[ "$(fence_deletion_record)" == "$(cat "$deletion_receipt")" ]] || fail "the completed deletion record did not survive restore"
  if refused="$(adm "$create" "$request" 2>&1 >/dev/null)"; then
    fail "bootstrap admitted reuse of the deleted tenant token $DR_FENCE_TENANT"
  fi
  [[ "$refused" == *'error code(s) [TENANT_DELETED]:'* ]] ||
    fail "the API did not refuse $DR_FENCE_TENANT as deleted: $refused"
  say "RESTORE FENCE DRILL COMPLETE: skew held before Helm, the plant turned the judge red, and the latest pair still refuses the deleted tenant token"
}

case "${1:-all}" in
  up) cmd_up ;;
  archive) cmd_archive ;;
  disaster) cmd_disaster ;;
  restore) cmd_restore ;;
  control) cmd_control ;;
  fences) cmd_fences ;;
  down) cmd_down ;;
  all)
    # Asked HERE, before `up`, rather than by cmd_restore an hour later.
    need_all
    build_tools
    require_relational_restore
    cmd_up
    cmd_disaster
    cmd_restore
    # A second disaster, so the control starts from exactly the state the drill
    # started from. Rebuilding the control on top of the restored cluster would
    # leave it holding a root key that had already been seeded from the escrow.
    cmd_disaster
    cmd_control
    say "A5 RESTORE DRILL COMPLETE: an instance recovered from an off-cluster archive
under the escrowed root key read the old cluster's secret, and the same archive
recovered under a different key demonstrably could not.
This is the evidence the ADR-028 recovery procedure rests on.
$(dr_buildings_line "$buildings")
$(dr_variant_line "$area")"
    ;;
  *) fail "unknown command ${1}; try up | archive | disaster | restore | control | fences | all | down | selftest" ;;
esac
