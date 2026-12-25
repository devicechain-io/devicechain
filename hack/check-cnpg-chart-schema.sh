#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# Validate the rendered CloudNativePG chart against the REAL CustomResourceDefinition
# schemas (ADR-020 A2, ADR-028).
#
# WHY THIS EXISTS — the one failure the chart cannot protect itself from
#
# deploy/opentofu/modules/cnpg-cluster/chart/templates/cluster.yaml carries a long
# header about a hole it cannot close from the inside, measured both ways:
#
#   kubectl apply   REJECTS an unknown field — `strict decoding error: unknown
#                   field "spec.postgresql.synchronus"`. Loud and immediate.
#   helm install    ACCEPTS it. Exit 0, release deployed, and the created object
#                   simply does not have the field.
#
# The module applies through Helm. So a one-character slip in a template yields a
# green `tofu apply` and an object missing whatever that field controlled. The
# existing consequence was three pods replicating ASYNCHRONOUSLY while every
# pod-counting check agreed they were fine. A2.5 adds a second one of the same
# shape and arguably worse: misspell `isWALArchiver` and the Cluster still carries
# the plugin, still names the ObjectStore, still reads as configured for backup —
# and Postgres has no archive_command, so nothing is ever shipped anywhere. The
# instance is not being backed up and nothing says so.
#
# Neither failure is detectable from the values, so no amount of `required` or
# `fail` in the templates can catch them. They are detectable from the RENDERED
# OBJECT against the schema the API server would have used, which is what this does.
#
# 🔑 The schemas come from the CRDs of the PINNED chart versions — read out of the
# OpenTofu variables, not restated here — so this validates against the versions
# the platform actually installs. Pinning them a second time in this file would
# make the check pass against a schema nobody deploys.
#
# WHAT IT DOES NOT DO. It does not know whether a field is CORRECT, only whether
# it EXISTS. `isWALArchiver: false` passes here and archives nothing; that is the
# live rig's job, not a schema's.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
chart="$repo_root/deploy/opentofu/modules/cnpg-cluster/chart"

# EVERY root's variables.tf, not one named root.
#
# 🔴 THIS GATE FAILS GREEN IF IT LOOKS IN THE WRONG PLACE, which is why the file
# list matters more here than the logic. It hardcoded the instance root, and the
# CNPG chart pins are exactly the ones a cluster-prerequisite root owns — the
# operator and its backup plugin are installed once per cluster. The split moved
# them, and a version of this script that kept looking in the instance root would
# have exited on "no variable 'cnpg_chart_version'"... which is the LUCKY outcome.
# The unlucky one is a pin that exists in both roots with different values.
#
# Roots come from hack/tofu-roots.sh, which refuses an empty list.
mapfile -t variable_files < <(cd "$repo_root" && bash hack/tofu-roots.sh |
  while IFS= read -r r; do [ -e "$repo_root/$r/variables.tf" ] && echo "$repo_root/$r/variables.tf"; done)

say() { printf '\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '\033[0;37m    %s\033[0m\n' "$*"; }
fail() { printf '\033[1;31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }

for tool in helm python3; do
  command -v "$tool" >/dev/null 2>&1 || fail "$tool is required but not on PATH"
done
python3 -c 'import yaml' 2>/dev/null || fail "python3 needs PyYAML (pip install pyyaml)"

# The pinned chart versions, read from the file that decides them. A regex rather
# than an HCL parser, bounded to the variable's own block for the same reason
# backend/cli/bootstrap/cnpg_test.go bounds its reader: an unbounded scan happily
# reports the NEXT variable's default and the check then validates against a
# schema nobody installs.
tofu_default() {
  python3 - "$1" "${variable_files[@]}" <<'PY'
import re, sys
name, files = sys.argv[1], sys.argv[2:]
hits = {}
for path in files:
    source = open(path).read()
    start = source.find('\nvariable "%s"' % name)
    if start < 0:
        continue
    block = source[start + 1:]
    nxt = block[1:].find('\nvariable "')
    if nxt >= 0:
        block = block[:nxt + 1]
    m = re.search(r'(?m)^\s*default\s*=\s*"([^"]*)"', block)
    if not m:
        sys.exit('variable %r declares no string default in %s' % (name, path))
    hits[path] = m.group(1)
if not hits:
    sys.exit('no variable %r in any root variables.tf (looked in: %s)' % (name, ', '.join(files)))
# A pin defined in two roots with DIFFERENT values is itself a failure: the two
# roots would install different chart versions under one name, and this check
# would validate against whichever it happened to read first.
if len(set(hits.values())) > 1:
    sys.exit('variable %r is pinned in more than one root and they disagree: %s' %
             (name, ', '.join('%s=%s' % (p, v) for p, v in hits.items())))
print(next(iter(hits.values())))
PY
}

operator_version="$(tofu_default cnpg_chart_version)"
plugin_version="$(tofu_default cnpg_plugin_chart_version)"
[[ -n "$operator_version" && -n "$plugin_version" ]] ||
  fail "could not read the pinned chart versions from variables.tf"

say "validating the CNPG chart against cloudnative-pg $operator_version / plugin-barman-cloud $plugin_version"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# 🔴 A HARD FAILURE, never a skip. A check that quietly passes when it could not
# fetch its schemas is worse than no check: it reports success for every run on a
# machine with no network, including CI the day a repository URL changes.
#
# 🔴 OCI, NOT THE HTTP CHART REPOSITORY, AND THE REASON IS MEASURED. Upstream pointed
# cloudnative-pg.github.io/charts at a 301 to cloudnative-pg.io/charts, and on
# 2026-09-02 that domain began answering SERVFAIL -- a delegation/DNSSEC-shaped
# failure, resolver-dependent and intermittent: 8.8.8.8 and 1.1.1.1 both SERVFAILed,
# and one of them had served the records correctly minutes earlier. That took BOTH
# http forms down at once, the github.io one because helm follows the redirect into
# the hole, while cloudnative-pg.github.io itself kept resolving fine.
#
# 🔑 It read as a flake for three CI runs because a developer machine had a cached
# answer and passed happily -- and because `dig +short` prints NOTHING for SERVFAIL,
# which is easy to read as "the domain has no records" when it actually means "the
# question could not be answered". Ask for the status line, not the short form.
#
# The same charts are published as OCI artifacts on ghcr.io -- the registry this
# project already depends on for its own images -- addressed by digest and needing no
# index.yaml and no chart-repo host. That removes a whole class of outage rather than
# moving to a different host that can have the same one. (Addressed by version TAG,
# not by digest -- helm resolves `--version 0.29.0` to a tag, which is re-pushable.)
CNPG_CHART_REGISTRY="${CNPG_CHART_REGISTRY:-oci://ghcr.io/cloudnative-pg/charts}"

for spec in "cloudnative-pg:$operator_version" "plugin-barman-cloud:$plugin_version"; do
  name="${spec%%:*}"
  version="${spec##*:}"
  # 🔴 KEEP HELM'S OWN ERROR. This used to be `>/dev/null 2>&1`, and the generic
  # message that replaced it cost three CI runs to diagnose: every distinct failure
  # -- a moved URL, a dead domain, a missing version -- printed the same sentence.
  # The run that first carried helm's stderr named the true cause in one line.
  pull_err="$("$repo_root/hack/ci-retry.sh" helm pull "$CNPG_CHART_REGISTRY/$name" --version "$version" --untar --untardir "$work" 2>&1)" ||
    fail "could not pull $name $version from $CNPG_CHART_REGISTRY; this check cannot run without the CRD schemas and will not pretend otherwise. helm said: $pull_err"
done

# Both charts render their CRDs as templates gated on `crds.create`, so the raw
# files carry Helm actions. Stripping the two guard lines is enough to make them
# parseable YAML; nothing else in them is templated.
crds="$work/crds.yaml"
: >"$crds"
for f in "$work"/*/templates/crds/crds.yaml; do
  [[ -f "$f" ]] || fail "no CRD template found in $f"
  sed -e 's/{{- if .Values.crds.create }}//' -e 's/{{- end }}//' "$f" >>"$crds"
  printf '\n---\n' >>"$crds"
done

# The configurations to render. Each is a values overlay; the point is to cover
# the branches whose rendered SHAPE differs, since an unknown field inside an
# `{{- if }}` that never fires is not validated by a single render.
render_case() {
  local name="$1"
  shift
  helm template dc-store "$chart" "$@" >"$work/$name.yaml" 2>"$work/$name.err" ||
    fail "rendering the $name case failed:$(printf '\n%s' "$(cat "$work/$name.err")")"
  printf '%s' "$work/$name.yaml"
}

# Which `fail` guards this run actually tripped, for the coverage control below.
tripped=()

# refuses <case> <expected message fragment> <helm args...> — the render must FAIL,
# and it must fail with the named guard's own message.
#
# 🔴 EVERY CASE ABOVE IS A POSITIVE ONE, and render_case aborts the script if a
# render fails — so until this existed, not one of the chart's `fail` guards had
# ever been executed. They are the chart's whole defence against configurations
# that apply cleanly and are wrong at runtime (a restore archiving over its own
# source, a five-field schedule that computes no next run), and an inverted
# condition or an `if` that no longer fires would leave every gate green.
#
# The message fragment is not decoration. A refusal only says something about the
# case if it came from the guard under test: several of these configurations are
# invalid in more than one way, and a render refused by a NEIGHBOURING guard would
# otherwise read as proof of a guard that has stopped firing entirely.
refuses() {
  local name="$1" want="$2"
  shift 2
  if helm template dc-store "$chart" "$@" >"$work/$name.yaml" 2>"$work/$name.err"; then
    fail "the $name case RENDERED. This configuration is supposed to be refused at render time; it now reaches a cluster."
  fi
  if ! grep -qF -- "$want" "$work/$name.err"; then
    fail "the $name case was refused, but not by the guard under test (wanted a message containing: $want):$(printf '\n%s' "$(cat "$work/$name.err")")"
  fi
  tripped+=("$want")
  say "  refused: $name"
}

base=(
  --set name=dc-store
  --set imageName=ghcr.io/example/postgres:17
  --set aliasServiceName=dc-postgresql
  --set storage.size=8Gi
  --set bootstrap.database=dc
  --set bootstrap.owner=devicechain
  --set bootstrap.secretName=dc-store-app-credentials
)

backup=(
  --set backup.enabled=true
  --set backup.bucket=devicechain-rdb
  --set backup.endpointURL=http://dc-object-store.dc-system:9000
  --set backup.credentialsSecret=dc-object-store-credentials
  --set backup.accessKeyIdKey=MINIO_ROOT_USER
  --set backup.secretAccessKeyKey=MINIO_ROOT_PASSWORD
)

rendered=()
# The `single` case also carries the four OPTIONAL blocks, because each of them
# lives behind a `{{- with }}` that no other case fires, and an unknown field
# inside a template action that never runs is validated against nothing at all.
# postInitTemplateSQL is the one that matters most: it is the hook that installs
# the TimescaleDB extension into template1, so every database the platform
# subsequently creates inherits it. It renders through `toYaml` as a LIST, and a
# shape the CRD does not accept there would have shipped unseen.
# The `branch_coverage` control at the bottom of the python block is what keeps
# these from quietly dropping out of the case again.
rendered+=("$(render_case single "${base[@]}" --set instances=1 \
  --set storage.storageClass=fast-ssd \
  --set resources.requests.cpu=500m --set resources.requests.memory=1Gi \
  --set resources.limits.memory=2Gi \
  --set 'bootstrap.postInitTemplateSQL[0]=CREATE EXTENSION IF NOT EXISTS timescaledb')")
rendered+=("$(render_case ha "${base[@]}" --set instances=3 --set synchronous.enabled=true)")
rendered+=("$(render_case backup-single "${base[@]}" --set instances=1 "${backup[@]}")")
# Every UNIT the OpenTofu roots accept for a recovery window (backup_retention_rdb,
# backup_retention_tsdb: d, w or m), each rendered once. The values default
# supplies `d`; these two supply the others. The CRD walk checks each one against
# the ObjectStore's own retentionPolicy pattern, so the roots' validation and the
# API server's cannot disagree about a unit without this going red -- a window the
# roots accept and the CRD refuses would fail part-way through an apply.
rendered+=("$(render_case backup-weeks "${base[@]}" --set instances=1 "${backup[@]}" \
  --set backup.retentionPolicy=4w)")
rendered+=("$(render_case backup-months "${base[@]}" --set instances=1 "${backup[@]}" \
  --set backup.retentionPolicy=1m)")
rendered+=("$(render_case backup-ha "${base[@]}" --set instances=3 --set synchronous.enabled=true "${backup[@]}" \
  --set backup.serverName=dc-store-restored --set walStorage.enabled=true --set walStorage.size=2Gi \
  --set walStorage.storageClass=fast-ssd \
  --set sharedPreloadLibraries[0]=timescaledb --set parameters.timescaledb\\.telemetry_level=off \
  --set backup.endpointCASecret.name=dc-ca --set backup.endpointCASecret.key=ca.crt)")

# VOLUME-SNAPSHOT base backups. Each case renders the Cluster's spec.backup block,
# which no other case does, and a second ScheduledBackup of a different method, so
# both are validated against the CRDs only here. The HA case carries a WAL volume
# (which the class snapshots too) and a serverName, as a restored or HA store does.
# The class is one variable because check_snapshot_wiring asserts the Cluster names
# THIS class: a template that rendered any other name passes the CRD walk, and then
# every snapshot fails at runtime against a class the cluster does not have.
export SNAPSHOT_CLASS=pd-snapshots
rendered+=("$(render_case backup-snapshot-single "${base[@]}" --set instances=1 "${backup[@]}" \
  --set backup.snapshotClass="$SNAPSHOT_CLASS")")
rendered+=("$(render_case backup-snapshot-ha "${base[@]}" --set instances=3 --set synchronous.enabled=true "${backup[@]}" \
  --set backup.snapshotClass="$SNAPSHOT_CLASS" --set backup.retentionPolicy=7d \
  --set backup.serverName=dc-store-restored --set walStorage.enabled=true --set walStorage.size=2Gi)")

# The RESTORE shape (A2.5c). A separate case rather than a variation, because
# recovery replaces the whole bootstrap block: every field under
# `bootstrap.initdb` disappears and a differently-shaped `bootstrap.recovery`
# plus a top-level `externalClusters` takes its place. None of that is exercised
# by any render above, so without these two the restore path would ship having
# been validated against nothing.
rendered+=("$(render_case restore "${base[@]}" --set instances=1 "${backup[@]}" \
  --set backup.serverName=dc-store-restored \
  --set restore.enabled=true --set restore.sourceServerName=dc-store)")
rendered+=("$(render_case restore-pitr "${base[@]}" --set instances=3 --set synchronous.enabled=true "${backup[@]}" \
  --set backup.serverName=dc-store-restored \
  --set restore.enabled=true --set restore.sourceServerName=dc-store \
  --set restore.recoveryTarget.targetTime='2026-07-28 03:00:00+00' \
  --set restore.recoveryTarget.targetTLI=latest \
  --set restore.recoveryTargetImmediate=true)")

# The read-only SQL/BI roles (the event store's shape). Its own case because
# `spec.managed.roles` grows entries no other render produces — connectionLimit,
# passwordSecret, inRoles, disablePassword — and each of those is a field name this
# chart types by hand. Misspell one and helm renders it happily, the API server
# drops it, and the role arrives with no connection cap or, worse, with a password
# nobody set. Both cases: a group role with no login, and a login role with a
# password Secret; and a third with none, so the disablePassword branch renders too.
rendered+=("$(render_case analytics-roles "${base[@]}" --set instances=1 \
  --set reservedApplicationConnections=40 \
  --set 'extraRoles[0].name=analytics_reader' --set 'extraRoles[0].login=false' \
  --set 'extraRoles[1].name=analytics_acme' --set 'extraRoles[1].login=true' \
  --set 'extraRoles[1].connectionLimit=5' \
  --set 'extraRoles[1].passwordSecretName=analytics-acme-credentials' \
  --set 'extraRoles[1].inRoles[0]=analytics_reader' \
  --set 'extraRoles[2].name=analytics_bravo' --set 'extraRoles[2].login=true' \
  --set 'extraRoles[2].connectionLimit=5' \
  --set 'extraRoles[2].inRoles[0]=analytics_reader')")

# The shutdown fast-phase floor, exactly at its boundary: stopDelay leaves 15s after
# smartShutdownTimeout, which the chart must accept (its refusal at 14s is below).
rendered+=("$(render_case fast-phase-floor "${base[@]}" --set instances=3 --set synchronous.enabled=true \
  --set smartShutdownTimeout=5 --set stopDelay=20)")

# Database placement, on the HA shape and WITH the node-loss fuse, because that is
# the one combination where the database toleration has to share a list with the
# fuse's two. Validated against the CRD like every case, and the cross-store primary
# check further down runs over this Cluster too -- which is the proof placement
# composes with that preference rather than replacing it. The python below asserts
# the three tolerations by value: the tolerations BRANCH is reached by every fuse
# case, so its coverage alone could not see the database entry go missing.
rendered+=("$(render_case placement-ha "${base[@]}" --set instances=3 --set synchronous.enabled=true \
  --set nodeLossTolerationSeconds=30 \
  --set 'nodeSelector.devicechain\.io/pool=database' \
  --set 'tolerations[0].key=dedicated' --set 'tolerations[0].operator=Equal' \
  --set 'tolerations[0].value=database' --set 'tolerations[0].effect=NoSchedule')")

# --- the configurations the chart must REFUSE ---------------------------------
say "checking the render-time guards"

# CloudNativePG owns these role names. Connecting as one of them means the
# platform is running as the superuser rather than as an application.
refuses reserved-owner "which CloudNativePG reserves for its own use" \
  "${base[@]}" --set instances=1 --set bootstrap.owner=postgres

# Two instances under synchronous replication: one standby, so losing it stalls
# every write. Worse availability than a single node, bought with a second node.
refuses sync-too-few-instances "requires at least" \
  "${base[@]}" --set instances=2 --set synchronous.enabled=true

# A restore with no source. There is no safe inference — the cluster's own name
# points at an empty path on a fresh install, and at the WRONG database if it
# happens to collide.
refuses restore-without-source "restore.sourceServerName is unset" \
  "${base[@]}" --set instances=1 "${backup[@]}" --set restore.enabled=true

# A restore with nowhere to read from: no ObjectStore named, and none rendered
# because this release archives nowhere.
refuses restore-without-store "no restore.objectStoreName" \
  "${base[@]}" --set instances=1 \
  --set restore.enabled=true --set restore.sourceServerName=dc-store

# 🔴 THE WEDGE, both halves. A restored cluster that archives must own a path
# that is not the one it recovered from — unset means "my own name", which is the
# same collision written differently. CloudNativePG does not fail this cleanly:
# it sits in `Setting up primary` with its WAL going nowhere, during a recovery.
refuses restore-archiving-under-its-own-name "but backup.serverName is unset" \
  "${base[@]}" --set instances=1 "${backup[@]}" \
  --set restore.enabled=true --set restore.sourceServerName=dc-store
refuses restore-archiving-over-its-source "and restore.sourceServerName are both" \
  "${base[@]}" --set instances=1 "${backup[@]}" --set backup.serverName=dc-store \
  --set restore.enabled=true --set restore.sourceServerName=dc-store

# An ObjectStore missing its destination renders successfully and then fails every
# archive attempt — which stops nothing and crashes nothing. It just means this
# store is not being backed up.
refuses backup-without-destination "fails every archive attempt" \
  "${base[@]}" --set instances=1 --set backup.enabled=true

# A five-field schedule is accepted by the API, creates the object, computes no
# next run, and takes no backup — on a cluster that reads healthy.
refuses five-field-schedule "CloudNativePG schedules take SIX" \
  "${base[@]}" --set instances=1 "${backup[@]}" --set backup.schedule='0 3 * * *'

# VOLUME-SNAPSHOT BASE BACKUPS. Each of these renders a store that looks configured
# for backup and is not: snapshots with no WAL archive restore to nothing but their
# own moment; no snapshot schedule takes none; no object-store schedule leaves the
# WAL archive unpruned and every restore without a base backup; and a five-field
# object-store schedule is accepted by the API and never runs.
refuses snapshot-without-backups "but backup.enabled is false" \
  "${base[@]}" --set instances=1 --set backup.snapshotClass=pd-snapshots
refuses snapshot-without-schedule "so no snapshot is ever taken" \
  "${base[@]}" --set instances=1 "${backup[@]}" --set backup.snapshotClass=pd-snapshots \
  --set backup.schedule=
refuses snapshot-without-object-store-schedule "backup.objectStoreSchedule is empty" \
  "${base[@]}" --set instances=1 "${backup[@]}" --set backup.snapshotClass=pd-snapshots \
  --set backup.objectStoreSchedule=
refuses snapshot-five-field-object-store-schedule 'backup.objectStoreSchedule is "0 4 * * 0", which has 5 fields' \
  "${base[@]}" --set instances=1 "${backup[@]}" --set backup.snapshotClass=pd-snapshots \
  --set backup.objectStoreSchedule='0 4 * * 0'
refuses snapshot-five-field-schedule 'backup.schedule is "0 3 * * *", which has 5 fields' \
  "${base[@]}" --set instances=1 "${backup[@]}" --set backup.snapshotClass=pd-snapshots \
  --set backup.schedule='0 3 * * *'

# The connection budget for the read-only SQL/BI roles. Both halves are refusals of
# a configuration that applies cleanly and starves the platform at runtime, and the
# starvation is silent: pools open lazily, so the Cluster keeps reporting Ready
# while the application stops being able to reach it.
refuses analytics-role-without-a-limit "declares no connection limit" \
  "${base[@]}" --set instances=1 \
  --set 'extraRoles[0].name=analytics_acme' --set 'extraRoles[0].login=true'

refuses analytics-role-name-too-long "PostgreSQL truncates identifiers longer than 63" \
  "${base[@]}" --set instances=1 \
  --set 'extraRoles[0].name=analytics_xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxy' \
  --set 'extraRoles[0].login=true' --set 'extraRoles[0].connectionLimit=5'

refuses analytics-roles-over-budget "the extra roles ask for" \
  "${base[@]}" --set instances=1 --set reservedApplicationConnections=40 \
  --set 'extraRoles[0].name=analytics_acme' --set 'extraRoles[0].login=true' \
  --set 'extraRoles[0].connectionLimit=60'

# SHUTDOWN TIMING. Each floor is a `fail`, so the coverage control below demands a
# case for it. The unset and the 0 cases are both here because they reach
# CloudNativePG differently -- null is turned into 0 by the template's `int`, and 0
# is what its getters read as 1800 / 3600 -- and a guard that caught only one
# spelling would let the other restore the hour-long demotion bound.
refuses smart-shutdown-unset "smartShutdownTimeout must be 0 or more seconds" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true --set smartShutdownTimeout=null
refuses smart-shutdown-negative "smartShutdownTimeout must be 0 or more seconds" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true --set smartShutdownTimeout=-1
refuses stop-delay-unset "stopDelay must be at least 1 second" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true --set stopDelay=null
refuses stop-delay-zero "stopDelay must be at least 1 second" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true --set stopDelay=0
refuses switchover-delay-unset "switchoverDelay must be at least 1 second" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true --set switchoverDelay=null
refuses switchover-delay-zero "switchoverDelay must be at least 1 second" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true --set switchoverDelay=0
# The fast-phase floor AT its boundary: 14s left is refused, and 15s left renders
# (the `fast-phase-floor` positive case above). A case far below the floor would
# let the threshold drift anywhere under it with this still green.
refuses shutdown-fast-phase-too-short "seconds for the fast shutdown" \
  "${base[@]}" --set instances=3 --set synchronous.enabled=true \
  --set smartShutdownTimeout=5 --set stopDelay=19

# Placement tolerations that would cancel the node-loss fuse, or that Kubernetes
# refuses on a pod so no instance is ever created.
refuses toleration-without-key "has no key" \
  "${base[@]}" --set instances=1 --set 'nodeSelector.pool=db' \
  --set 'tolerations[0].operator=Exists'
refuses toleration-of-node-loss-taint "names a taint Kubernetes itself puts on failing nodes" \
  "${base[@]}" --set instances=1 --set 'nodeSelector.pool=db' \
  --set 'tolerations[0].key=node.kubernetes.io/unreachable' --set 'tolerations[0].operator=Exists'
refuses exists-toleration-with-value "has operator Exists and value" \
  "${base[@]}" --set instances=1 --set 'nodeSelector.pool=db' \
  --set 'tolerations[0].key=dedicated' --set 'tolerations[0].operator=Exists' \
  --set 'tolerations[0].value=database'

# COVERAGE: every `fail` in the templates must have been tripped by a case above.
# A guard nothing exercises is indistinguishable from one that has stopped firing,
# and this is the only thing in the repo that renders these templates at all.
python3 - "$chart" "${tripped[@]}" <<'PY'
import glob, os, re, sys

chart, tripped = sys.argv[1], sys.argv[2:]

guards, seen = [], 0
# Every template, at any depth and any extension -- a guard in a .tpl or a
# subdirectory is still a guard, and an extractor that cannot see it EXEMPTS it.
for path in sorted(glob.glob(os.path.join(chart, "templates", "**", "*"), recursive=True)):
    if not os.path.isfile(path):
        continue
    text = open(path).read()
    # Count `fail` as a template ACTION only. These templates carry long prose
    # explaining why each guard is a `fail` and not a warning, and counting that
    # prose would make the control fire on documentation -- which trains people to
    # "fix" it by loosening the count, i.e. by removing the control.
    code = re.sub(r"\{\{-?\s*/\*.*?\*/\s*-?\}\}", "", text, flags=re.S)  # Helm comments
    code = "\n".join(ln for ln in code.split("\n") if not ln.lstrip().startswith("#"))
    # 🔴 And the guards' own MESSAGES, which is not the same exemption as the two
    # above and was found the hard way. A guard message is prose too, and one of
    # them explains that the condition it refuses "does not fail loudly" — so the
    # word inside the string counted as a tenth template action against nine
    # extracted messages, and this control fired on a chart whose guards were all
    # present and all covered. Masking string literals is safe in the direction
    # that matters: in the `fail "literal"` form this control exists to catch, the
    # token is OUTSIDE the quotes and still counted.
    code = re.sub(r'"(?:[^"\\]|\\.)*"', '""', code)
    seen += len(re.findall(r"\bfail\b", code))
    # The message literal, with \" handled: several guards quote a cron example.
    for m in re.finditer(r'fail \(?printf?\s*"((?:[^"\\]|\\.)*)"', text):
        guards.append((os.path.relpath(path, chart), m.group(1)))

# The control's own control, in both directions. An extractor that matches
# nothing reports full coverage over an empty set -- and one that matches only
# SOME guard forms silently exempts the rest, which is the same failure wearing a
# smaller number. So the messages it extracted are counted against every `fail`
# token in the same files.
if not guards:
    sys.exit("found no `fail` guards in the chart templates -- the coverage check "
             "below is reading nothing, so it cannot fail. Fix the extractor.")
if seen != len(guards):
    sys.exit("the templates contain %d `fail` token(s) but only %d could be read as a "
             "guard message. The rest are exempt from the coverage requirement below "
             "with nothing saying so -- a guard written `fail \"literal\"`, built from a "
             "variable, or reached through an include is invisible here. Fix the "
             "extractor rather than the count." % (seen, len(guards)))

missing = [(f, g) for f, g in guards if not any(w in g for w in tripped)]
for f, g in missing:
    sys.stderr.write("UNTRIPPED GUARD in %s: %s...\n" % (f, g[:140]))
if missing:
    sys.exit("%d of %d render-time guard(s) are never exercised. Nothing else in this "
             "repo renders these templates, so an inverted condition or an `if` that no "
             "longer fires would ship green." % (len(missing), len(guards)))
print("  all %d render-time guard(s) exercised" % len(guards))
PY

say "checking $(( ${#rendered[@]} )) rendered configurations"

python3 - "$crds" "${rendered[@]}" <<'PY'
import os, re, sys, yaml

crd_path, rendered_paths = sys.argv[1], sys.argv[2:]

schemas = {}
for doc in yaml.safe_load_all(open(crd_path)):
    if not doc or doc.get("kind") != "CustomResourceDefinition":
        continue
    group = doc["spec"]["group"]
    kind = doc["spec"]["names"]["kind"]
    for version in doc["spec"]["versions"]:
        api = "%s/%s" % (group, version["name"])
        schemas[(api, kind)] = version["schema"]["openAPIV3Schema"]

if not schemas:
    sys.exit("no CRD schemas were parsed -- the check would pass vacuously")


# (path, value) of every string checked against a CRD `pattern`, and the ones
# that failed it. Unlike an unknown field, a value outside its pattern is not
# pruned: the API server REFUSES the object, which through Helm fails the apply
# part-way through. Kept apart from `problems` because the remedy differs.
patterns_checked = []
pattern_failures = []


def walk(obj, schema, path, problems):
    """Report fields the schema does not define. Structural pruning only: this is
    what the API server drops silently and Helm never mentions. Also checks every
    string against its schema `pattern`, which the API server enforces."""
    if schema is None:
        return
    if isinstance(obj, str) and "pattern" in schema:
        # The API server's semantics: an unanchored search, so an anchored
        # pattern (the usual case) is what makes it a full match.
        patterns_checked.append((path, obj))
        if not re.search(schema["pattern"], obj):
            pattern_failures.append("%s = %r does not match %s" % (path, obj, schema["pattern"]))
        return
    # A subtree the CRD explicitly refuses to constrain. Anything goes; recursing
    # would invent violations.
    if schema.get("x-kubernetes-preserve-unknown-fields"):
        return

    if isinstance(obj, dict):
        props = schema.get("properties")
        if props is None:
            # additionalProperties: a map whose VALUES are typed but whose keys
            # are free (spec.postgresql.parameters, labels, ...).
            extra = schema.get("additionalProperties")
            if isinstance(extra, dict):
                for k, v in obj.items():
                    walk(v, extra, "%s.%s" % (path, k), problems)
            return
        for k, v in obj.items():
            if k not in props:
                problems.append("%s.%s" % (path, k))
                continue
            walk(v, props[k], "%s.%s" % (path, k), problems)
    elif isinstance(obj, list):
        items = schema.get("items")
        for i, v in enumerate(obj):
            walk(v, items, "%s[%d]" % (path, i), problems)


BARMAN = "barman-cloud.cloudnative-pg.io"


def check_plugin_wiring(docs, case, failures):
    """The one thing the schema CANNOT check, asserted separately.

    `spec.plugins[].parameters` is `additionalProperties: {type: string}` -- a
    free-form map. So `barmanObjectName` misspelled as `barmanObjectname` is a
    perfectly legal key: the walk above does not flag it, and neither does the API
    server, because there is no schema to prune it against. Measured, by mutation:
    every other field in the plugin entry is caught and this one is not.

    It is also the field that names the DESTINATION. Get it wrong and the plugin
    finds no object store, so the Cluster carries a WAL archiver pointed at
    nothing -- green apply, no archiving, no complaint.

    So the parameter is checked by NAME here, and its value is required to match an
    ObjectStore actually rendered alongside it. That second half is what makes this
    more than a spell-check: it is the only place the two objects are compared.

    🔴 AND THE ARCHIVER MUST BE THERE AT ALL. Everything below is a loop over
    whatever plugins happened to render, so for a long time it could only catch a
    plugin entry that was WRONG -- never one that was MISSING. Both misses were
    measured:

      - deleting `isWALArchiver: true` was UNDETECTED. The entry still matched
        BARMAN, still named its ObjectStore, and still passed every assertion
        here, while Postgres had no `archive_command` and shipped nothing
        anywhere. This is the exact failure this file's header describes, and it
        went straight through. (A MISSPELLING was caught, by the schema walk --
        which is what made the gap so easy to believe closed.)
      - deleting the whole `{{- if .Values.backup.enabled }}` plugin block was
        UNDETECTED. The Cluster rendered with no `spec.plugins` at all, so the
        loop ran zero times and contributed zero failures, while ObjectStore and
        ScheduledBackup still rendered and satisfied the `required` kinds check.
        The result reads as a fully configured backup: a destination, a retention
        policy, a schedule -- and a database wired to none of it.

    Both are closed the way check_restore_wiring already closes its half: count
    what was actually asserted and require the count to be non-zero, plus a
    per-case invariant that an archiver exists wherever a destination does.
    """
    stores = {d["metadata"]["name"] for d in docs if d.get("kind") == "ObjectStore"}
    archivers_checked = 0

    for d in docs:
        if d.get("kind") != "Cluster":
            continue
        plugins = d.get("spec", {}).get("plugins", []) or []
        # EXACTLY ONE WAL ARCHIVER, wherever this chart rendered a destination.
        # Keyed on an ObjectStore having rendered rather than on a values flag,
        # because the rendered objects are what would actually be applied -- and
        # because "there is somewhere to archive to" is precisely the premise that
        # makes a missing archiver a silent data-loss bug rather than a
        # deliberately backup-less install.
        #
        # Two, not one, is also a failure: CloudNativePG takes a single archiver,
        # and a second entry marked isWALArchiver is the shape an edit produces
        # when the recovery source is pasted into spec.plugins instead of
        # externalClusters[].plugin.
        archivers = [
            p for p in plugins
            if p.get("name") == BARMAN and p.get("isWALArchiver")
        ]
        archivers_checked += len(archivers)
        if stores and len(archivers) != 1:
            # Two different bugs, two different consequences -- say which one.
            if not archivers:
                why = (
                    "so there IS a destination and this database is not archiving "
                    "to it. Postgres gets no `archive_command`: the apply is "
                    "green, the ObjectStore and ScheduledBackup exist, and no WAL "
                    "ever leaves the cluster"
                )
            else:
                why = (
                    "and CloudNativePG takes a SINGLE archiver. This is the shape "
                    "an edit produces when a recovery source is pasted into "
                    "spec.plugins instead of externalClusters[].plugin -- the "
                    "restored cluster then archives over the very path it "
                    "recovered from"
                )
            failures.append(
                "%s: Cluster/%s carries %d barman plugin entries marked "
                "`isWALArchiver`, want exactly 1 -- this chart rendered "
                "ObjectStore(s) %s, %s"
                % (case, d["metadata"]["name"], len(archivers),
                   ", ".join(sorted(stores)), why)
            )
        for i, plugin in enumerate(plugins):
            if plugin.get("name") != BARMAN:
                continue
            where = "%s: Cluster/%s .spec.plugins[%d]" % (case, d["metadata"]["name"], i)
            params = plugin.get("parameters") or {}

            if "barmanObjectName" not in params:
                near = [k for k in params if k.lower() == "barmanobjectname"]
                failures.append(
                    "%s has no `barmanObjectName` parameter%s -- the WAL archiver "
                    "would be attached to no object store, and `parameters` is a "
                    "free-form map so nothing else rejects this"
                    % (where, (" (found %r -- wrong case)" % near[0]) if near else "")
                )
                continue

            target = params["barmanObjectName"]
            if target not in stores:
                failures.append(
                    "%s names ObjectStore %r, which this chart does not render "
                    "(rendered: %s) -- the archiver would point at an object that "
                    "does not exist"
                    % (where, target, ", ".join(sorted(stores)) or "none")
                )

    return archivers_checked


def check_restore_wiring(docs, case, failures):
    """The restore path's own free-form map, and the wedge the schema cannot see.

    `externalClusters[].plugin.parameters` is the same `additionalProperties`
    map as the archiver's, so `serverName` misspelled there is a legal key that
    nothing rejects -- and its absence is not even an error: CloudNativePG falls
    back to the externalCluster's own NAME as the folder in the bucket. So a
    typo does not fail, it recovers from a different path.

    Three things are asserted, none of which any schema can express:

      1. recovery and externalClusters exist TOGETHER. `bootstrap.recovery.source`
         naming an entry that is not there is a cluster that never bootstraps.
      2. the entry is wired to barman with barmanObjectName + serverName.
      3. 🔴 the restored cluster does not archive back over what it recovered
         from. The chart guards this from its VALUES; this reads it off the
         rendered objects, which is the thing that would actually be applied.
    """
    stores = {d["metadata"]["name"] for d in docs if d.get("kind") == "ObjectStore"}
    seen = 0

    for d in docs:
        if d.get("kind") != "Cluster":
            continue
        spec = d.get("spec", {})
        recovery = (spec.get("bootstrap") or {}).get("recovery")
        externals = spec.get("externalClusters") or []
        if not recovery and not externals:
            continue

        seen += 1
        name = d["metadata"]["name"]
        where = "%s: Cluster/%s" % (case, name)

        if not recovery:
            failures.append("%s has externalClusters but no bootstrap.recovery -- nothing reads them" % where)
            continue

        source = recovery.get("source")
        if not source:
            failures.append("%s sets bootstrap.recovery with no `source`" % where)
            continue

        entry = next((e for e in externals if e.get("name") == source), None)
        if entry is None:
            failures.append(
                "%s recovers from source %r, which names no externalClusters entry "
                "(present: %s) -- the cluster would never bootstrap"
                % (where, source, ", ".join(sorted(e.get("name", "?") for e in externals)) or "none")
            )
            continue

        plugin = entry.get("plugin") or {}
        if plugin.get("name") != BARMAN:
            failures.append("%s externalCluster %r is not wired to %s" % (where, source, BARMAN))
            continue

        params = plugin.get("parameters") or {}
        for key in ("barmanObjectName", "serverName"):
            if key not in params:
                near = [k for k in params if k.lower() == key.lower()]
                failures.append(
                    "%s externalCluster %r has no `%s` parameter%s. `parameters` is a "
                    "free-form map, so nothing else rejects this -- and a missing "
                    "serverName does not even fail, it silently recovers from the "
                    "entry's own name instead"
                    % (where, source, key, (" (found %r -- wrong case)" % near[0]) if near else "")
                )

        target = params.get("barmanObjectName")
        if target and target not in stores:
            failures.append(
                "%s recovers from ObjectStore %r, which this chart does not render "
                "(rendered: %s)" % (where, target, ", ".join(sorted(stores)) or "none")
            )

        # 🔴 The wedge. Whatever this cluster archives UNDER must differ from what
        # it recovered FROM, or CloudNativePG refuses to archive into a non-empty
        # archive and the restore hangs in `Setting up primary`. An archiver with
        # no serverName parameter falls back to the cluster's own name, so that is
        # what gets compared -- not "unset", which would let the collision through.
        from_path = params.get("serverName") or source
        for plug in spec.get("plugins") or []:
            if plug.get("name") != BARMAN or not plug.get("isWALArchiver"):
                continue
            to_path = (plug.get("parameters") or {}).get("serverName") or name
            if to_path == from_path:
                failures.append(
                    "%s recovers from serverName %r and archives back to the SAME "
                    "path. CloudNativePG refuses to archive into a non-empty archive, "
                    "so this cluster would recover and then hang in `Setting up "
                    "primary` -- during a restore" % (where, from_path)
                )

    return seen


def check_snapshot_wiring(docs, case, failures):
    """Volume-snapshot base backups, by value: the things no schema can say.

    Every field below exists in the CRD whichever value it holds, so the walk above
    passes all of them. What each one is FOR is retention and recovery, and getting
    one wrong renders a green apply:

      - `snapshotOwnerReference: backup` on the Cluster. CloudNativePG does not
        prune snapshots; the DeviceChain operator deletes the Backup, and only an
        owned VolumeSnapshot goes with it. Anything else keeps every snapshot.
      - `backupOwnerReference: self` on the snapshot schedule. Turning snapshots
        off removes the schedule, and only owned Backups go with it.
      - the retention label, which must be the ObjectStore's own window, or
        snapshots are kept to a different one. (Which labels the operator
        SELECTS on is not checked here: a `helm template` render cannot see what
        Helm rewrites at apply time, and an earlier check of the rendered
        managed-by label passed over exactly that defect. backend/k8s
        TestSnapshotRetentionSelectsWhatHelmApplies checks it against an applied
        object.)
      - exactly one object-store base backup beside it, on a schedule that is not
        the snapshot's. Barman prunes WAL only against base backups in the object
        store, and every restore reads it.

    And the other direction: a Cluster that renders no snapshot schedule must not
    carry snapshot configuration, and no case without snapshotClass may render a
    volumeSnapshot backup -- that would be the opt-in leaking into every install.
    """
    clusters = {d["metadata"]["name"]: d for d in docs if d.get("kind") == "Cluster"}
    scheds = [d for d in docs if d.get("kind") == "ScheduledBackup"]
    stores = [d for d in docs if d.get("kind") == "ObjectStore"]
    snaps = [d for d in scheds if (d.get("spec") or {}).get("method") == "volumeSnapshot"]
    snapshot_case = case.startswith("backup-snapshot")

    if not snaps:
        if snapshot_case:
            failures.append("%s: rendered no volumeSnapshot ScheduledBackup -- the snapshot "
                            "cases no longer exercise the snapshot path" % case)
        for name, c in clusters.items():
            if dig(c, ("spec", "backup")) is not None:
                failures.append("%s: Cluster/%s carries spec.backup with no snapshot "
                                "schedule beside it" % (case, name))
        return 0
    if not snapshot_case:
        failures.append("%s: rendered a volumeSnapshot ScheduledBackup without asking for "
                        "one -- volume-snapshot base backups are opt-in" % case)

    for s in snaps:
        sname = s["metadata"]["name"]
        spec = s.get("spec") or {}
        where = "%s: ScheduledBackup/%s" % (case, sname)
        cname = (spec.get("cluster") or {}).get("name")
        cluster = clusters.get(cname)
        if cluster is None:
            failures.append("%s names Cluster %r, which this chart does not render" % (where, cname))
            continue
        vs = dig(cluster, ("spec", "backup", "volumeSnapshot")) or {}
        want_class = os.environ["SNAPSHOT_CLASS"]
        if vs.get("className") != want_class:
            failures.append("%s: Cluster/%s snapshots with VolumeSnapshotClass %r, not the %r the "
                            "case passed -- every backup fails against a class the cluster "
                            "does not have" % (where, cname, vs.get("className"), want_class))
        # ONLINE, by value. An offline snapshot makes CloudNativePG fence and stop
        # the instance it snapshots -- a single-instance store would go down for
        # every daily snapshot, and nothing in the schema says so. waitForArchive
        # is what makes an online snapshot restorable: without it the snapshot can
        # finish before the WAL it needs has reached the archive.
        if vs.get("online") is not True:
            failures.append("%s: Cluster/%s volumeSnapshot.online is %r, not true -- an offline "
                            "snapshot stops the instance it snapshots" % (where, cname, vs.get("online")))
        if (vs.get("onlineConfiguration") or {}).get("waitForArchive") is not True:
            failures.append("%s: Cluster/%s volumeSnapshot.onlineConfiguration.waitForArchive is "
                            "%r, not true -- a snapshot can finish before the WAL it needs is "
                            "archived" % (where, cname,
                                          (vs.get("onlineConfiguration") or {}).get("waitForArchive")))
        if vs.get("snapshotOwnerReference") != "backup":
            failures.append("%s: Cluster/%s snapshotOwnerReference is %r, not 'backup' -- pruning "
                            "deletes the Backup and every VolumeSnapshot stays"
                            % (where, cname, vs.get("snapshotOwnerReference")))
        if spec.get("backupOwnerReference") != "self":
            failures.append("%s backupOwnerReference is %r, not 'self' -- turning snapshots off "
                            "would leave every snapshot behind with nothing to prune it"
                            % (where, spec.get("backupOwnerReference")))
        labels = (s.get("metadata") or {}).get("labels") or {}
        windows = {(o.get("spec") or {}).get("retentionPolicy") for o in stores}
        window = labels.get("devicechain.io/snapshot-retention")
        if window is None or {window} != windows:
            failures.append("%s snapshot-retention label is %r but the ObjectStore keeps %s -- "
                            "the snapshots would be pruned to a different window"
                            % (where, window, sorted(w for w in windows if w is not None)))
        store_backups = [d for d in scheds
                         if (d.get("spec") or {}).get("method") == "plugin"
                         and ((d.get("spec") or {}).get("cluster") or {}).get("name") == cname]
        if len(store_backups) != 1:
            failures.append("%s has %d object-store base backups beside it, want 1 -- barman "
                            "prunes WAL only against those, and every restore reads one"
                            % (where, len(store_backups)))
        elif store_backups[0]["spec"].get("schedule") == spec.get("schedule"):
            failures.append("%s and the object-store base backup share schedule %r -- the "
                            "object-store one should have moved to objectStoreSchedule"
                            % (where, spec.get("schedule")))
    return len(snaps)


# Optional blocks that render only when their value is set, each with what it
# costs to ship one unvalidated. Every one of these sits behind a `{{- with }}`,
# and a template action that never fires validates nothing -- so the check would
# be green on a chart whose storageClass key was misspelled, whose resources
# block was the wrong shape, or whose TimescaleDB hook rendered a string where
# CloudNativePG wants a list. `branch_coverage` below asserts each was actually
# exercised by SOME case, which is what stops a `--set` quietly disappearing
# from the render list and taking its coverage with it.
OPTIONAL_BRANCHES = [
    (("spec", "storage", "storageClass"),
     "the data volume's StorageClass -- unset, every install lands on the "
     "cluster default, which on a cloud provider is rarely the one a database wants"),
    (("spec", "walStorage", "storageClass"),
     "the WAL volume's StorageClass; the walStorage block renders only when "
     "walStorage.enabled, so nothing else reaches this branch"),
    (("spec", "resources"),
     "the requests/limits passthrough -- a toYaml of whatever the caller "
     "supplied, so its SHAPE is only ever checked against the CRD here"),
    (("spec", "bootstrap", "initdb", "postInitTemplateSQL"),
     "the hook that installs the TimescaleDB extension into template1, so "
     "every database the platform creates inherits it. It renders as a LIST "
     "through toYaml, and it runs exactly once per cluster -- at initdb, on a "
     "path a restore never takes"),
    (("spec", "backup", "volumeSnapshot"),
     "how a volume-snapshot base backup is taken -- rendered only when "
     "backup.snapshotClass is set, and the ownership field in it is what lets "
     "pruning delete a snapshot at all"),
    (("spec", "affinity", "nodeSelector"),
     "the nodes a placed store's instances are confined to -- rendered only "
     "when database placement is asked for"),
]


def dig(doc, path):
    """The value at a dotted path, or None if any segment is absent."""
    cur = doc
    for seg in path:
        if not isinstance(cur, dict) or seg not in cur:
            return None
        cur = cur[seg]
    return cur


failures = []
checked = 0
kinds_seen = set()
restores_checked = 0
archivers_checked = 0
snapshots_checked = 0
placements_checked = 0
branch_coverage = {p: 0 for p, _ in OPTIONAL_BRANCHES}

for path in rendered_paths:
    case = path.rsplit("/", 1)[-1]
    docs = [d for d in yaml.safe_load_all(open(path)) if d]

    for doc in docs:
        key = (doc.get("apiVersion"), doc.get("kind"))
        if key not in schemas:
            # Only custom resources are validated here; a built-in type would be
            # caught by kubectl's own strict decoding and has no CRD to check.
            continue
        checked += 1
        kinds_seen.add(key[1])
        problems = []
        walk(doc, schemas[key], doc["kind"], problems)
        for p in problems:
            failures.append("%s: %s (%s)" % (case, p, doc["metadata"]["name"]))

        if doc["kind"] == "Cluster":
            for path, _ in OPTIONAL_BRANCHES:
                if dig(doc, path) is not None:
                    branch_coverage[path] += 1
            if case == "placement-ha.yaml":
                placements_checked += 1
                aff = doc["spec"].get("affinity", {})
                want_tols = [
                    {"key": "node.kubernetes.io/not-ready", "operator": "Exists",
                     "effect": "NoExecute", "tolerationSeconds": 30},
                    {"key": "node.kubernetes.io/unreachable", "operator": "Exists",
                     "effect": "NoExecute", "tolerationSeconds": 30},
                    {"key": "dedicated", "operator": "Equal", "value": "database",
                     "effect": "NoSchedule"},
                ]
                if aff.get("nodeSelector") != {"devicechain.io/pool": "database"}:
                    failures.append("%s: spec.affinity.nodeSelector is %r, not the label asked for"
                                    % (case, aff.get("nodeSelector")))
                if aff.get("tolerations") != want_tols:
                    failures.append("%s: spec.affinity.tolerations is %r; want the node-loss pair "
                                    "AND the database toleration, in one list: %r"
                                    % (case, aff.get("tolerations"), want_tols))

    archivers_checked += check_plugin_wiring(docs, case, failures)
    restores_checked += check_restore_wiring(docs, case, failures)
    snapshots_checked += check_snapshot_wiring(docs, case, failures)

# 🔴 THE POSITIVE CONTROL. Everything above is a loop over whatever happened to
# render, so a chart that emitted nothing -- or a schema map that failed to match
# any apiVersion -- produces zero failures and reads as a pass. Naming the kinds
# that MUST have been validated is what makes a green run mean something.
#
# The restore half needs its own counter rather than a kind: recovery is a SHAPE
# of Cluster, not a kind, so `Cluster` being present says nothing about whether
# any render exercised it. A chart that stopped emitting externalClusters
# entirely would satisfy the kind check and skip every assertion above.
if archivers_checked == 0:
    sys.exit(
        "no rendered Cluster carried a barman WAL archiver, so every backup-wiring\n"
        "  assertion above was skipped. A Cluster with no archiver is a database\n"
        "  shipping no WAL anywhere -- and it renders a green apply, alongside an\n"
        "  ObjectStore and a ScheduledBackup that satisfy the kind check below.\n"
        "  Either the chart stopped emitting the plugin or no case enables backups."
    )

if restores_checked == 0:
    sys.exit(
        "no rendered Cluster carried a recovery bootstrap, so every restore\n"
        "  assertion was skipped. Either the restore cases stopped rendering it or\n"
        "  the chart no longer emits it -- both make this check vacuous."
    )

if placements_checked != 1:
    sys.exit(
        "the placement-ha case's Cluster was checked %d time(s), not once, so the\n"
        "  assertion that its tolerations carry both the node-loss pair and the\n"
        "  database toleration said nothing." % placements_checked
    )

if snapshots_checked == 0:
    sys.exit(
        "no rendered case carried a volume-snapshot ScheduledBackup, so every snapshot\n"
        "  assertion was skipped. Either the snapshot cases stopped rendering it or the\n"
        "  chart no longer emits it -- both make this check vacuous."
    )

uncovered = [(p, why) for p, why in OPTIONAL_BRANCHES if branch_coverage[p] == 0]
if uncovered:
    sys.exit(
        "these optional blocks were never rendered by any case, so the CRD walk\n"
        "  above never saw them and this run says nothing about whether they are\n"
        "  valid:\n\n%s\n\n"
        "  Either a `--set` was dropped from the render list or the chart stopped\n"
        "  emitting the block. Both leave a branch shipping unvalidated."
        % "\n".join("    spec.%s -- %s" % (".".join(p[1:]), why) for p, why in uncovered)
    )

if pattern_failures:
    print("Values the CustomResourceDefinition's pattern refuses:\n")
    for f in pattern_failures:
        print("  " + f)
    sys.exit(
        "\nThe API server REFUSES these objects, so the apply fails part-way through.\n"
        "Whatever validation admitted the value upstream is wider than the CRD."
    )

# The positive control for the pattern check: the recovery window was checked, in
# every unit the OpenTofu roots accept. A walk that stopped reaching
# spec.retentionPolicy -- a renamed field, a schema that dropped its pattern --
# would otherwise pass every value by never looking at one.
window_units = {v[-1:] for p, v in patterns_checked if p == "ObjectStore.spec.retentionPolicy"}
if window_units != {"d", "w", "m"}:
    sys.exit(
        "the ObjectStore's retentionPolicy was checked against the CRD's pattern in\n"
        "  units %s, not d, w and m. The OpenTofu roots accept all three, so each must\n"
        "  be proven to reach the API server in a form it accepts."
        % (sorted(window_units) or "none")
    )

required = {"Cluster", "ObjectStore", "ScheduledBackup"}
missing = required - kinds_seen
if missing:
    sys.exit(
        "these kinds were never validated: %s.\n"
        "  Either the chart stopped rendering them or their apiVersion no longer\n"
        "  matches a CRD in the pinned charts. Both make this check vacuous, which\n"
        "  is why it is a failure rather than a quiet pass."
        % ", ".join(sorted(missing))
    )

if failures:
    print("Fields the CustomResourceDefinition does not define:\n")
    for f in failures:
        print("  " + f)
    sys.exit(
        "\nHelm PRUNES these silently -- the release deploys, exits 0, and the object\n"
        "simply lacks the field. Whatever it controlled is off. Check the spelling\n"
        "against the CRD for the pinned chart version."
    )

print("    %d custom resources validated across %d configurations" % (checked, len(rendered_paths)))
print("    kinds covered: %s" % ", ".join(sorted(kinds_seen)))
print("    %d WAL archiver(s) checked for backup wiring" % archivers_checked)
print("    %d value(s) checked against a CRD pattern; recovery-window units: %s" % (
    len(patterns_checked), ", ".join(sorted(window_units))))
print("    %d recovery bootstrap(s) checked for restore wiring" % restores_checked)
print("    %d volume-snapshot schedule(s) checked for retention and ownership wiring" % snapshots_checked)
print("    %d optional block(s) exercised: %s" % (
    len(OPTIONAL_BRANCHES),
    ", ".join("spec.%s x%d" % (".".join(p[1:]), branch_coverage[p]) for p, _ in OPTIONAL_BRANCHES)))
PY

note "every rendered field exists in the pinned CRD schemas"

# --- the shutdown timing, against the redelivery budget ------------------------
#
# 🔴 THIS IS A CHECK OF VALUES, NOT OF FIELD NAMES, and it reads an ABSENT field at
# the CRD's own default -- because absent is not "no timeout", it is CloudNativePG's
# 180 / 1800 / 3600, and that is exactly the shape that shipped before: a deleted or
# drained primary sat 180s in a smart shutdown waiting for pooled connections that
# never close, a new primary took 3m24s, and the whole outage sat inside a 4-minute
# redelivery budget with seconds to spare. Deleting a line from the template brings
# that back with every other check green; this is what notices. A stopDelay or
# switchoverDelay at or below 0 is read at the default too, because that is how
# CloudNativePG reads it (see `effective` below).
#
# The budget is not restated here. It is read from the constants the consumers use
# (backend/core/streams/streams.go): a transiently failing write is left unacked, so
# a message is abandoned only once all ConsumerMaxDeliver deliveries have fallen
# inside the outage, i.e. an outage longer than (MaxDeliver-1) x AckWait.
#
# The over-budget render passes every chart guard and must FAIL here -- the proof
# that this check can fail on a render the chart itself accepts. It is not added to
# `rendered`, so the schema walk above does not see it; it needs none, its fields
# are the ones the positive renders already validate.
say "checking the shutdown timing against the redelivery budget"
over_budget="$(render_case over-budget "${base[@]}" --set instances=3 --set synchronous.enabled=true \
  --set stopDelay=1800 --set switchoverDelay=1800)"

python3 - "$crds" "$repo_root/backend/core/streams/streams.go" "$over_budget" "${rendered[@]}" <<'PY'
import re, sys, yaml

crd_path, streams_go, over_budget, rendered = sys.argv[1], sys.argv[2], sys.argv[3], sys.argv[4:]

FIELDS = ("smartShutdownTimeout", "stopDelay", "switchoverDelay", "primaryUpdateMethod")

# The CRD's own defaults, from the Cluster CRD's STORAGE version -- matched on group
# as well as kind, because the concatenated file also carries the plugin's CRDs.
defaults = None
for doc in yaml.safe_load_all(open(crd_path)):
    if not doc or doc.get("kind") != "CustomResourceDefinition":
        continue
    if doc["spec"]["group"] != "postgresql.cnpg.io" or doc["spec"]["names"]["kind"] != "Cluster":
        continue
    for version in doc["spec"]["versions"]:
        if version.get("storage"):
            props = version["schema"]["openAPIV3Schema"]["properties"]["spec"]["properties"]
            missing = [f for f in FIELDS if "default" not in props.get(f, {})]
            if missing:
                sys.exit("the pinned Cluster CRD declares no default for %s; an absent field "
                         "could not be read at its real value" % ", ".join(missing))
            defaults = {f: props[f]["default"] for f in FIELDS}
if not defaults:
    sys.exit("no postgresql.cnpg.io Cluster CRD storage version found; the budget check would read nothing")

src = open(streams_go).read()
def const(name):
    m = re.findall(r"(?m)^\s*%s\s*=\s*(\d+)\s*$" % name, src)
    if len(m) != 1:
        sys.exit("expected exactly one `%s = <int>` in %s, found %d" % (name, streams_go, len(m)))
    return int(m[0])

ack_wait, max_deliver = const("ConsumerAckWaitSeconds"), const("ConsumerMaxDeliver")
budget = (max_deliver - 1) * ack_wait  # an outage longer than this abandons events

# From the end of a primary's stop to a new primary taking writes. Measured at
# 23-24s on both stores (fast shutdown -> promotion); 60 leaves room for a slower one.
PROMOTION_ALLOWANCE = 60
# The smart phase never completes while the services are connected, so every second
# of it is added to the failover. This is the most of it the check tolerates.
SMART_WAIT_MAX = 15

# 🔴 ABSENT IS NOT THE ONLY SPELLING OF THE DEFAULT. stopDelay and switchoverDelay
# are plain int32 fields, and CloudNativePG's getters (GetMaxStopDelay,
# GetMaxSwitchoverDelay) return the default for anything at or below 0 -- so a
# rendered `switchoverDelay: 0` is an hour, not no wait. smartShutdownTimeout is a
# pointer and its 0 is honoured.
DEFAULT_AT_OR_BELOW_ZERO = ("stopDelay", "switchoverDelay")

def effective(spec, f):
    v = spec.get(f)
    if v is None or (f in DEFAULT_AT_OR_BELOW_ZERO and int(v) <= 0):
        return defaults[f]
    return v

def violations(cluster):
    spec = cluster.get("spec") or {}
    eff = {f: effective(spec, f) for f in FIELDS}
    out = []
    if eff["smartShutdownTimeout"] > SMART_WAIT_MAX:
        out.append("smartShutdownTimeout %d > %d: a stopping primary waits that long for "
                   "clients that never leave" % (eff["smartShutdownTimeout"], SMART_WAIT_MAX))
    for f in ("stopDelay", "switchoverDelay"):
        if eff[f] + PROMOTION_ALLOWANCE > budget:
            out.append("%s %d + %ds promotion exceeds the %ds redelivery budget"
                       % (f, eff[f], PROMOTION_ALLOWANCE, budget))
    if int(spec.get("instances", 1)) > 1 and eff["primaryUpdateMethod"] != "switchover":
        out.append("primaryUpdateMethod %r at %s instances: a roll deletes the primary and waits "
                   "for it with no standby promoted" % (eff["primaryUpdateMethod"], spec.get("instances")))
    return out

def clusters(path):
    cs = [d for d in yaml.safe_load_all(open(path)) if d and d.get("kind") == "Cluster"]
    if not cs:
        sys.exit("%s rendered no Cluster; the budget check would pass over nothing" % path)
    return cs

# Self-test 1: an absent field is read at the CRD default and fails. No chart render
# can exercise this path while the template `required`s the fields, so it is planted.
if len(violations({"spec": {"instances": 3}})) != 4:
    sys.exit("a 3-instance Cluster with no shutdown fields did not fail on all four counts; "
             "an absent field is not being read at the CRD default")
# Self-test 1b: a stopDelay / switchoverDelay of 0 is read at the CRD default, as
# CloudNativePG reads it, and fails -- the chart refuses 0, so this too is planted.
if len(violations({"spec": {"instances": 3, "smartShutdownTimeout": 5, "stopDelay": 0,
                            "switchoverDelay": 0, "primaryUpdateMethod": "switchover"}})) != 2:
    sys.exit("a Cluster with stopDelay and switchoverDelay at 0 did not fail on both; a 0 is "
             "being read as no wait, but CloudNativePG reads it as 1800 / 3600")
# Self-test 2: a render that passes every chart guard but blows the budget must fail.
if not any(violations(c) for c in clusters(over_budget)):
    sys.exit("the over-budget render passed; this check cannot fail")

bad = [(p, v) for p in rendered for c in clusters(p) for v in violations(c)]
for p, v in bad:
    sys.stderr.write("SHUTDOWN BUDGET: %s: %s\n" % (p.rsplit("/", 1)[-1], v))
if bad:
    sys.exit("%d shutdown-timing violation(s). An outage longer than (ConsumerMaxDeliver-1) x "
             "ConsumerAckWaitSeconds = %ds abandons events after their last delivery." % (len(bad), budget))
print("    shutdown timing inside the %ds redelivery budget in %d render(s)" % (budget, len(rendered)))
PY

# --- the two databases' primaries, against each other --------------------------
#
# THE RELATIONAL AND THE EVENT-STORE PRIMARY PREFER DIFFERENT NODES.
#
# Measured on three 8-vCPU nodes with both primaries (and both WAL archivers) on
# one node: that node ran at 94-98% CPU while the other two sat at 45-51%. Each
# store's own anti-affinity spreads only its OWN instances, and the two stores live
# in different namespaces (the relational one in the cluster's shared namespace,
# each event store in its instance's), so nothing related them.
#
# Asserted by MEANING, not shape: each rendered Cluster's selector is evaluated
# against the labels ANOTHER store's primary actually carries -- taken from a second
# render under a different name, so the key the selector looks for and the key the
# other store stamps on its pods are compared as the chart produced them. A rule
# that matches nothing is a preferred term the scheduler ignores, and every pod
# still schedules, so nothing else in the repo can see it go inert.
#
# The other-store render is not added to `rendered`: the case counts and controls
# above stay what they were.
say "checking that each database store avoids the other store's primary"
other_store="$(render_case other-store "${base[@]}" --set instances=1 \
  --set name=dc-other --set aliasServiceName=dc-other-alias \
  --set bootstrap.secretName=dc-other-app-credentials)"

python3 - "$other_store" "${rendered[@]}" <<'PY'
import copy, sys, yaml

other_path, rendered = sys.argv[1], sys.argv[2:]
ROLE = "cnpg.io/instanceRole"
HOSTNAME = "kubernetes.io/hostname"
NS_LABEL = "kubernetes.io/metadata.name"
# The two kinds of namespace the stores really live in: the cluster's shared one
# and an instance's. A term that reaches only one of them cannot see the other store.
NAMESPACES = ("dc-system", "dci-acme")

def clusters(path):
    cs = [d for d in yaml.safe_load_all(open(path)) if d and d.get("kind") == "Cluster"]
    if not cs:
        sys.exit("%s rendered no Cluster; the placement check would pass over nothing" % path)
    return cs

def matches(sel, labels):
    """Kubernetes LabelSelector semantics. None matches nothing (a podAffinityTerm's
    null labelSelector selects no pods); an operator this does not know is an error,
    never a guess."""
    if sel is None:
        return False
    for k, v in (sel.get("matchLabels") or {}).items():
        if labels.get(k) != v:
            return False
    for e in sel.get("matchExpressions") or []:
        op, k, vals = e.get("operator"), e.get("key"), e.get("values") or []
        if op == "In":
            ok = k in labels and labels[k] in vals
        elif op == "NotIn":
            ok = k not in labels or labels[k] not in vals
        elif op == "Exists":
            ok = k in labels
        elif op == "DoesNotExist":
            ok = k not in labels
        else:
            sys.exit("selector operator %r is not one this check can evaluate" % op)
        if not ok:
            return False
    return True

def store_labels(cluster):
    return dict(((cluster.get("spec") or {}).get("inheritedMetadata") or {}).get("labels") or {})

def problems(cluster, other):
    """What is wrong with one Cluster's rule, given the labels the OTHER store stamps."""
    spec = cluster.get("spec") or {}
    name = (cluster.get("metadata") or {}).get("name")
    out = []
    own = store_labels(cluster)
    if not any(k.startswith("devicechain.io/") and v == name for k, v in own.items()):
        out.append("its pods carry no devicechain.io/ store label naming %r, so the other store cannot find this one's primary" % name)
    aff = spec.get("affinity") or {}
    if aff.get("additionalPodAffinity"):
        out.append("renders an additionalPodAffinity: this rule only ever pushes stores apart")
    anti = aff.get("additionalPodAntiAffinity") or {}
    if anti.get("requiredDuringSchedulingIgnoredDuringExecution"):
        out.append("renders a REQUIRED cross-store term: a cluster with fewer nodes would leave an instance Pending")
    pref = anti.get("preferredDuringSchedulingIgnoredDuringExecution") or []
    if len(pref) != 1:
        out.append("renders %d preferred cross-store terms, want exactly 1" % len(pref))
        return out
    if pref[0].get("weight") != 100:
        out.append("the preferred term's weight is %r, not 100" % pref[0].get("weight"))
    term = pref[0].get("podAffinityTerm") or {}
    # The same unit the store's own spread uses, and that unit is the hostname: a
    # zone key would let both primaries share a node in a zone with several nodes.
    if term.get("topologyKey") != HOSTNAME or term.get("topologyKey") != aff.get("topologyKey"):
        out.append("topologyKey is %r (the store's own spread uses %r), not %s"
                   % (term.get("topologyKey"), aff.get("topologyKey"), HOSTNAME))
    if term.get("namespaces"):
        out.append("the term names namespaces: the event store's is per instance and cannot be listed here")
    ns = term.get("namespaceSelector")
    if not ns:
        out.append("namespaceSelector is absent or empty: absent means this namespace only, and the two stores never share one; empty is one pruning step from absent")
    else:
        for n in NAMESPACES:
            if not matches(ns, {NS_LABEL: n}):
                out.append("namespaceSelector does not reach namespace %s" % n)
    sel = term.get("labelSelector")
    primary = dict(other, **{"cnpg.io/cluster": "dc-other", ROLE: "primary"})
    standby = dict(primary, **{ROLE: "replica"})
    foreign = {"cnpg.io/cluster": "dc-other", ROLE: "primary"}
    if not matches(sel, primary):
        out.append("the selector does not match the other store's PRIMARY (labels %s)" % sorted(primary.items()))
    if matches(sel, standby):
        out.append("the selector matches the other store's STANDBYS too: it must avoid only the primary")
    if matches(sel, foreign):
        out.append("the selector matches a primary that is not a DeviceChain store")
    return out

other = store_labels(clusters(other_path)[0])
everything = [(p, c) for p in rendered for c in clusters(p)]

# Self-tests. Each planted Cluster is a REAL render with one thing changed, so the
# check is shown to fail on the defect and not on an unrelated difference. Each
# names the reason it must produce: a planted case that fails for some OTHER reason
# would leave the arm it was written for free to stop working unseen. One case per
# arm of problems(); an arm with no case here is one nothing shows can fail.
good = everything[0][1]
first = problems(good, other)
if first:
    for v in first:
        sys.stderr.write("PRIMARY PLACEMENT: %s: %s\n" % (everything[0][0].rsplit("/", 1)[-1], v))
    sys.exit("the first rendered Cluster fails the placement check before anything is planted (reasons above)")
def planted(mutate):
    c = copy.deepcopy(good); mutate(c["spec"]); return c
anti = lambda s: s["affinity"]["additionalPodAntiAffinity"]
term = lambda s: anti(s)["preferredDuringSchedulingIgnoredDuringExecution"][0]["podAffinityTerm"]
def to_required(s):
    a = anti(s); a["requiredDuringSchedulingIgnoredDuringExecution"] = [term(s)]
    a.pop("preferredDuringSchedulingIgnoredDuringExecution")
def store_expr_dropped(s):
    sel = term(s)["labelSelector"]
    sel["matchExpressions"] = [e for e in sel.get("matchExpressions") or [] if not e.get("key", "").startswith("devicechain.io/")]
for label, c, want in [
    ("no cross-store term (the shape before this rule)",
     planted(lambda s: s["affinity"].pop("additionalPodAntiAffinity")), "preferred cross-store terms"),
    ("an empty namespaceSelector",
     planted(lambda s: term(s).__setitem__("namespaceSelector", {})), "namespaceSelector is absent or empty"),
    ("a namespaceSelector reaching only dc-system",
     planted(lambda s: term(s).__setitem__("namespaceSelector", {"matchExpressions": [
         {"key": "kubernetes.io/metadata.name", "operator": "In", "values": ["dc-system"]}]})),
     "does not reach namespace dci-acme"),
    ("a term listing namespaces",
     planted(lambda s: term(s).__setitem__("namespaces", ["dc-system"])), "names namespaces"),
    ("no primary-role selector",
     planted(lambda s: term(s)["labelSelector"].pop("matchLabels")), "STANDBYS too"),
    ("the replica role in place of primary",
     planted(lambda s: term(s)["labelSelector"]["matchLabels"].__setitem__("cnpg.io/instanceRole", "replica")),
     "does not match the other store's PRIMARY"),
    ("no store-label expression in the selector",
     planted(store_expr_dropped), "not a DeviceChain store"),
    ("no store label on its pods",
     planted(lambda s: s.pop("inheritedMetadata")), "no devicechain.io/ store label"),
    ("weight 50",
     planted(lambda s: anti(s)["preferredDuringSchedulingIgnoredDuringExecution"][0].__setitem__("weight", 50)),
     "weight is 50"),
    ("a zone topologyKey",
     planted(lambda s: term(s).__setitem__("topologyKey", "topology.kubernetes.io/zone")), "topologyKey is"),
    ("the term moved to required",
     planted(to_required), "REQUIRED cross-store term"),
    ("an additionalPodAffinity",
     planted(lambda s: s["affinity"].__setitem__("additionalPodAffinity", {"preferredDuringSchedulingIgnoredDuringExecution": []})),
     "additionalPodAffinity"),
]:
    got = problems(c, other)
    if not any(want in v for v in got):
        sys.exit("planted Cluster with %s did not report %r (it reported %s); that arm of the placement check cannot fail"
                 % (label, want, got or "nothing"))

# The problems and the set they were computed over come from ONE loop, so the
# coverage control below watches what was actually checked.
checked, bad = [], []
for p in rendered:
    for c in clusters(p):
        checked.append(c)
        bad += [(p, v) for v in problems(c, other)]
for p, v in bad:
    sys.stderr.write("PRIMARY PLACEMENT: %s: %s\n" % (p.rsplit("/", 1)[-1], v))
if bad:
    sys.exit("%d placement problem(s). Without this rule both database primaries can be bootstrapped on one node, "
             "which measured 94-98%% CPU there while the other nodes sat near half." % len(bad))

# Positive control: every rendered Cluster was checked, and both topologies were
# among them -- the rule must hold at one instance as well as at three.
if len(checked) != len(everything):
    sys.exit("the placement check saw %d Clusters of %d rendered" % (len(checked), len(everything)))
shapes = {int((c.get("spec") or {}).get("instances", 1)) > 1 for c in checked}
if shapes != {False, True}:
    sys.exit("the placement check saw multi-instance=%s only; it must cover a single-instance and a multi-instance Cluster" % sorted(shapes))
print("    every rendered Cluster avoids another store's primary (%d Clusters)" % len(checked))
PY
