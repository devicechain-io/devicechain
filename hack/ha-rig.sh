#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The ADR-020 A0 high-availability validation rig.
#
# WHAT THIS GATES
#
# Not the merge. Everything the workstream builds is landable and CI-tested
# without a cluster, and it is. What needs a real multi-node broker is the CLAIM
# — and until this passes, WITH its negative control, nothing in the roadmap, the
# ADRs or the operator-facing docs should say a DeviceChain instance is highly
# available.
#
# The distinction matters because the failure A0 fixes was not a broken
# mechanism. It was a green result that meant nothing: an HA toggle that produced
# three NATS servers, three healthy pods and sixteen single-replica streams. So
# the rig is built around one rule — a check is worth nothing until it has been
# shown to fail.
#
#   hack/ha-rig.sh up        create the 4-node kind cluster, install --ha, bootstrap
#   hack/ha-rig.sh verify    assert the HA claim from live broker (A) and
#                            relational-database (B) state
#   hack/ha-rig.sh streamloss  lose the capture stream with every replica, restart its
#                            reader: it must stop naming the stream and NOT recreate it, and
#                            `dcctl broker reconcile` must restore it. Its negative control
#                            is the same check run against the restored state
#   hack/ha-rig.sh control   THE NEGATIVE CONTROLS: the same two checks against a
#                            non-HA instance, both required to FAIL
#   hack/ha-rig.sh all       up + verify + control
#   hack/ha-rig.sh down      dcctl destroy both instances, then delete both clusters
#                            and dcctl's local state for them
#
# TWO CHECKS, TWO SUBSYSTEMS (ADR-020 A0 and A2.3):
#
#   CHECK A  the broker — JetStream streams, KV buckets, consumer groups, pods
#   CHECK B  BOTH databases — CloudNativePG instance count, pod spread, the
#            alias Services, PostgreSQL's own view of synchronous replication,
#            and (for the event store) TimescaleDB background-job health
#
# BOTH instances deploy ONE AREA BEYOND the `default` profile — lwm2m-ingest, with
# credentials — so this is deliberately not a stock default install. It is the only
# way CHECK A2 can assert on anything: nothing in `default` takes an ADR-070 lease,
# so the fence substrate does not exist on a default instance and A2 skips. The
# reasoning, and why deploying the area without credentials would make things worse
# rather than better, is at ensure_lease_identities.
#
# 🔴 A green run means the broker and both databases are replicated. It does NOT
# mean a node loss has been survived: nothing here kills a node. That is A1, and
# it is a different drill.
#
# `all` is the one worth running. `verify` on its own reports on a check whose
# ability to fail has not been demonstrated in this session, which is the exact
# thing A0 is about.
#
# Requires: kind, kubectl, docker, jq, `tofu` OR `terraform` on PATH, and a Go
# toolchain (the script builds dcctl itself).
#
# Beside another kind cluster that already publishes 8080/8443/11883 (the everyday
# `devicechain` one does), move the HA cluster's host ports, e.g.
#   DC_HA_RIG_HTTP_PORT=28080 DC_HA_RIG_HTTPS_PORT=28443 DC_HA_RIG_MQTT_PORT=21884 hack/ha-rig.sh all
# The control cluster publishes no host ports and needs nothing.
# Four kind nodes plus the platform is a real load on a developer box; run
# `down` afterwards.

set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
ha_cluster="devicechain-ha"
control_cluster="devicechain-ha-control"
# Instance names, and they are NOT both "default" for a reason that is easy to
# miss: dcctl keeps OpenTofu state per INSTANCE (~/.devicechain/instances/<instance>/infra),
# not per cluster. Two instances of the same name on two clusters share one state
# directory, so bootstrapping the control would reconcile the rig cluster's
# recorded infrastructure against a different cluster entirely. (The install's own
# state is per cluster, keyed by the cluster's kube-system UID, so the two rig
# clusters never share that half.) Distinct names
# also keep the rig clear of any `default` instance already on this machine.
instance="${DC_INSTANCE:-harig}"
control_instance="${DC_CONTROL_INSTANCE:-hactl}"
# Host ports the HA cluster publishes (ingress HTTP, ingress HTTPS, MQTT NodePort). The
# defaults are the checked-in topology's; set them to run beside a cluster that already
# holds those ports. See ha_cluster_config.
ha_http_port="${DC_HA_RIG_HTTP_PORT:-8080}"
ha_https_port="${DC_HA_RIG_HTTPS_PORT:-8443}"
ha_mqtt_port="${DC_HA_RIG_MQTT_PORT:-11883}"
# GOEXE is ".exe" on Windows and empty elsewhere, matching backend/cli/Makefile.
dcctl="${DC_RIG_STAMPED_CLI:-$repo_root/backend/cli/build/dcctl$(go env GOEXE)}"

# instance_namespace is the one place this rig spells an instance's namespace, mirroring
# instanceNamespace() in backend/cli/bootstrap/instancenamespace.go: the instance id behind
# a `dci-` prefix, so an instance can never be named onto a namespace the cluster itself
# owns (`monitoring`, `cert-manager`, …).
#
# 🔴 THE ID IS NOT THE NAMESPACE. It is still the relational database and login name, the
# `dc-<id>` Helm release, the stem of the `dci-<id>-…` Secret names, the
# `devicechain.io/instance` label VALUE and the directory under ~/.devicechain/instances.
# None of those come through here — only a NAMESPACE does. `--namespace` on
# `dcctl ha verify-db` is one, which is why the CHECK B2 call and both event-store
# controls below go through it.
instance_namespace() { printf '%s' "dci-$1"; }

# Scratch space for the run's generated inputs (see ensure_lease_identities). Not
# under the repo: a rig that drops files into the working tree eventually gets one
# committed. Removed on exit however the run ends, including a failed check —
# `fail` exits non-zero and EXIT still fires.
rig_tmp="$(mktemp -d "${TMPDIR:-/tmp}/dc-ha-rig.XXXXXX")"
trap 'rm -rf "$rig_tmp"' EXIT

# The output helpers are defined HERE, above their first use. The DC_VERSION
# branch below calls say(), and a function defined later in the file does not
# exist yet when top-level code runs: under `set -e` that path died on
# "say: command not found" before the rig printed anything at all.
say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
fail() { printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2; exit 1; }
# warn says something went wrong WITHOUT exiting — for the few steps (see cmd_down)
# where stopping would strand more than carrying on does.
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$*" >&2; }
# note is a progress line inside a case. cmd_streamloss calls it; it was never defined
# here, so the case died at its first line with "note: command not found" (exit 127).
note() { printf '\033[0;37m    %s\033[0m\n' "$*"; }

need() {
  command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"
}

# Image source: HEAD, built from source, BY DEFAULT.
#
# The first draft defaulted to the published release so a run would not also
# depend on a working build chain. That was wrong, and the first live run showed
# why: the checker is built from the working tree and its expectations come from
# HEAD's stream inventory, while v0.8.5 predates the ADR-030 capture stream. The
# check duly reported harig_device-events-capture MISSING — a finding about
# version skew wearing the costume of a replication defect, and it cost real time
# to run down.
#
# A validation rig has to test the code under test. DC_VERSION=<tag> deliberately
# checks a published release instead, which is a different and also useful run —
# just never the default, because the confound is invisible in the output.
if [[ -n "${DC_VERSION:-}" ]]; then
  image_args=(--version "$DC_VERSION")
  say "checking PUBLISHED images $DC_VERSION — note the checker is built from the
working tree, so any stream added since that tag will read as MISSING"
else
  image_args=(--build)
fi

build_dcctl() {
  say "building dcctl"
  [[ -n "${DC_RIG_STAMPED_CLI:-}" ]] || make -C "$repo_root/backend/cli" build >/dev/null
  [[ -x "$dcctl" ]] || fail "dcctl was not built at $dcctl"
}

# THE LEASE-HOLDER ARGUMENT — why this rig deploys an area no default install runs.
#
# CHECK A2 asserts the replication of the ADR-070 fence substrate: the dc_leases KV
# bucket holding the lease that decides which pod may write. On the first run this
# rig ever completed end to end, A2 asserted NOTHING, and said so in as many words:
#
#   A2: the ADR-070 lease bucket (KV_harig_dc_leases) does not exist and no
#       deployed area takes a lease, so the fence substrate's replication was NOT
#       checked. Note this also means the JetStreamLeaseBucketNotReplicated alert
#       has no series to evaluate on this instance
#
# That was not a transient, and reading it as one is the mistake worth naming. Only
# lwm2m-ingest and sparkplug-ingest take leases; both are opt-in areas held out of
# the `default` profile this rig bootstraps. So A2 could not have asserted on ANY
# run this rig would ever do — a permanently dark axis inside a suite whose entire
# premise is that an unexercised check is worth nothing. The skip line was correct
# and honest every single time, which is exactly why it read as unremarkable.
#
# lwm2m-ingest rather than sparkplug-ingest because it is reachable from a
# supported flag: --lwm2m-identities provisions the credentials AND implies
# --enable-area lwm2m-ingest. Sparkplug's equivalent is a `sources` list with a
# per-tenant broker URL, which bootstrap has no flag for.
#
# 🔴 And the area alone is NOT enough. BOTH lease holders create the bucket only
# when CONFIGURED, not merely when deployed — lwm2m-ingest with no identities is a
# documented inert posture (bind, authenticate no one) that takes no lease, and
# sparkplug-ingest with no sources likewise. But the checker's expectation keys off
# DEPLOYED (core/messaging leaseHolderDeployed). So `--enable-area lwm2m-ingest` on
# its own would flip A2 from "not checked" to demanding a bucket nothing was ever
# going to create — trading a silent skip for a false failure, which is worse.
# Credentials are what make the assertion real.
#
# The credential is real but leads nowhere: nothing ever connects to this rig, so
# the identity exists only to put the adapter into its credentialed posture. It is
# generated per run rather than committed, and written into a 0700 dir at 0600 —
# a throwaway key is still a key, and a rig that models bad handling teaches it.
#
# `need openssl` is NOT here — it is on each command's dependency line, beside
# kind/kubectl/docker. This function runs after create_cluster, and a missing
# tool discovered two minutes into a kind bring-up is the posture this script
# rejects everywhere else: fail before anything is provisioned.
lease_identities_file=""
ensure_lease_identities() {
  lease_identities_file="$rig_tmp/lwm2m-identities.json"
  # A subshell so the umask does not leak into the rest of the run.
  (
    umask 077
    cat >"$lease_identities_file" <<EOF
[
  {
    "identity": "ha-rig-lease-probe",
    "psk": "$(openssl rand -base64 32)",
    "tenant": "ha-rig",
    "externalId": "ha-rig-lease-probe",
    "autoRegister": false
  }
]
EOF
  )
  # Checked rather than assumed — but this guard is convenience, not correctness,
  # and saying so is the point. Measured: bootstrap rejects an empty file, parsing
  # the JSON array and reporting EOF. So the guard buys one thing only: failing at
  # the line that wrote the file, rather than inside a bootstrap whose error names
  # a parse problem in a file the operator never wrote and cannot see. A full disk
  # reads as bad JSON.
  #
  # It does NOT protect against the false-A2 state described above, and it would be
  # wrong to think it does. An empty PATH (--lwm2m-identities "") parses to zero
  # identities, and the area implication is gated on the parsed COUNT rather than
  # on the flag being present — so the area is not deployed either, and A2 goes
  # back to its honest skip. The input that actually produces a false A2 is
  # `--enable-area lwm2m-ingest` with no identities: area deployed, no lease taken,
  # bucket demanded and never created. Nothing in this rig passes it.
  [[ -s "$lease_identities_file" ]] ||
    fail "could not write the LwM2M identities file at $lease_identities_file"
}

# ha_cluster_config writes the HA cluster's kind config with the host ports this run
# publishes, and prints its path. The checked-in topology binds 8080/8443/11883, which a
# developer's everyday kind cluster usually holds already, and kind then fails to create
# this one. DC_HA_RIG_HTTP_PORT / DC_HA_RIG_HTTPS_PORT / DC_HA_RIG_MQTT_PORT move them;
# unset, they are today's ports. dcctl reads the published port back from the node
# container, so a moved port changes nothing the rig checks.
#
# Each default must appear exactly once as a hostPort in the source, or this refuses:
# a substitution that matched nothing would publish the old port and fail later as a
# kind port clash that names neither the variable nor this function.
#
# 🔴 ONE sed pass, each line rewritten at most once (`t` ends the script for a line a
# substitution changed). Three passes in a row CASCADE: DC_HA_RIG_HTTP_PORT=8443 makes
# the HTTP line 8443, and the HTTPS pass then rewrites it again.
#
# 🔴 Every file operation carries its own `|| fail`. This runs inside a command
# substitution, where bash does not apply errexit to the commands within, so a failed
# cp or sed would otherwise fall through to the printf and hand back a broken config.
ha_cluster_config() {
  local src="$repo_root/deploy/local/kind-cluster-ha.yaml" out="$rig_tmp/kind-cluster-ha.yaml"
  local pair from to n
  local -a script=()
  for pair in "8080:$ha_http_port" "8443:$ha_https_port" "11883:$ha_mqtt_port"; do
    from="${pair%%:*}" to="${pair#*:}"
    [[ "$to" =~ ^[0-9]+$ ]] && ((to >= 1 && to <= 65535)) ||
      fail "host port '$to' (replacing $from) is not a port number"
    n="$(grep -cE "^[[:space:]]*hostPort: $from([[:space:]]|$)" "$src")" || [[ "$n" == 0 ]] ||
      fail "could not read $src"
    [[ "$n" == 1 ]] ||
      fail "$src publishes hostPort $from $n time(s), not once, so it cannot be moved to $to"
    script+=(-e "s/^([[:space:]]*hostPort: )$from([[:space:]]|\$)/\1$to\2/" -e t)
  done
  sed -E "${script[@]}" "$src" >"$out" || fail "could not write the HA cluster config to $out"
  for to in "$ha_http_port" "$ha_https_port" "$ha_mqtt_port"; do
    grep -qE "^[[:space:]]*hostPort: $to([[:space:]]|$)" "$out" ||
      fail "the HA cluster config at $out does not publish host port $to"
  done
  printf '%s' "$out"
}

# create_cluster is idempotent: an existing cluster of the same name is reused
# rather than recreated, because a full bring-up is long enough that losing one
# to a re-run is its own deterrent to running the rig at all.
#
# 🔴 `kind create --wait` WAITS FOR THE CONTROL PLANE ONLY. The workers can still be NotReady when it
# returns, and a bring-up that schedules onto them then fails for a reason that has nothing to do with HA:
# a false red. So every node the config declares must be Ready, and there must be exactly that many: a
# `--all` wait over a cluster where a worker never registered is satisfied by the nodes that did.
create_cluster() {
  local name="$1" config="$2" want have
  if grep -qx -- "$name" <<<"$(kind get clusters 2>/dev/null)"; then
    say "kind cluster $name already exists; reusing it"
  else
    say "creating kind cluster $name"
    kind create cluster --name "$name" --config "$config" --wait 120s
  fi
  want="$(grep -cE '^[[:space:]]*-[[:space:]]+role:' "$config")" || want=0
  [[ "$want" -ge 1 ]] || fail "$config declares no nodes, so the node readiness check has nothing to count"
  kubectl --context "kind-$name" wait --for=condition=Ready nodes --all --timeout=300s >/dev/null ||
    fail "not every node of kind cluster $name became Ready within 300s: $(kubectl --context "kind-$name" get nodes --no-headers 2>&1 | tr '\n' ';')"
  have="$(kubectl --context "kind-$name" get nodes --no-headers 2>/dev/null | grep -c ' Ready ')" || have=0
  [[ "$have" == "$want" ]] ||
    fail "kind cluster $name has $have Ready node(s), and $config declares $want"
  note "kind cluster $name: all $want node(s) Ready"
}

# require_no_instance refuses to bootstrap over an instance that is already there.
#
# `dcctl bootstrap` BUILDS an instance and refuses to run against one that already
# exists -- it mints every credential, and handing a running instance new ones is
# not an update. This rig's create_cluster deliberately reuses an existing kind
# cluster, so `up` twice without `down` in between reaches that refusal. (`dcctl
# install` is re-runnable and would not stop it; the bootstrap after it would.)
#
# It runs BEFORE the install, so a rig that is going to refuse does not first
# re-apply the cluster's prerequisites for nothing.
#
# It is caught here rather than left to dcctl for the reason dr-rig catches it: the
# rig knows what the operator meant, and can say `down` first. dcctl can only say
# that an instance exists.
#
# 🔴🔴 IT ASKS A QUESTION THAT CAN STILL BE ANSWERED YES. It used to be
# `kubectl get ns "$inst"` — the bare id. Once an instance's namespace gained the `dci-`
# prefix that is a name nothing creates any more, so the lookup would answer "not there"
# for a fully running instance, every time, for ever: the guard would stop existing
# without ever going red, and the rig would walk on into dcctl's own refusal having
# re-applied the cluster's prerequisites for nothing. A rename must not be able to do that
# again, which is why the question is asked by LABEL first and not only by name:
#
#   1. a namespace carrying devicechain.io/instance=<id>, WHATEVER it is called. Both
#      dcctl (ensureNamespaceForRelease) and the chart write that label on the namespace,
#      so this is the name-independent form of the question.
#   2. dci-<id>, the namespace this release builds — for a namespace whose labels were
#      stripped by hand. A name only an instance can hold, so it needs no qualifying.
#   3. <id>, the UNPREFIXED namespace of an instance built by an EARLIER release, which is
#      exactly as present and exactly as fatal to `up`. Qualified by this instance's
#      config Secret, because the bare id is now a name an instance may legitimately SHARE
#      with a namespace the cluster owns — that sharing is the whole point of the prefix,
#      and refusing on the bare name alone would fail the rig on `monitoring`.
instance_namespaces_present() {
  local inst="$1" ctx="$2"
  {
    kubectl --context "$ctx" get ns -l "devicechain.io/instance=$inst" -o name 2>/dev/null || true
    kubectl --context "$ctx" get ns "$(instance_namespace "$inst")" -o name 2>/dev/null || true
    # (3): the bare id, qualified by this instance's config Secret being in it.
    if kubectl --context "$ctx" -n "$inst" get secret "dci-$inst-config" >/dev/null 2>&1; then
      printf 'namespace/%s\n' "$inst"
    fi
  } | sed 's#^namespace/##' | sort -u
}

require_no_instance() {
  local cluster="$1" inst="$2" ctx="$3" found
  found="$(instance_namespaces_present "$inst" "$ctx")"
  if [[ -n "$found" ]]; then
    fail "cluster $cluster is already running instance $inst, in namespace(s):

$(sed 's/^/  /' <<<"$found")

'dcctl bootstrap' creates an instance and will refuse to run against one that is
already there, because it mints every credential an instance has.

Run 'hack/ha-rig.sh down' first to tear this rig down, or use 'dcctl upgrade' if
you meant to move the existing instance onto a new build."
  fi
}

cmd_up() {
  need kind; need kubectl; need docker; need openssl
  build_dcctl
  local ha_config
  ha_config="$(ha_cluster_config)"
  create_cluster "$ha_cluster" "$ha_config"

  # There is deliberately NO schedulable-node pre-check here. dcctl's own
  # checkHaNodeCapacity already counts them — excluding cordoned and
  # NoSchedule/NoExecute-tainted nodes, which is the subtlety — refuses before
  # anything is provisioned, and is unit-tested. A second copy of that rule in
  # shell is a second place for it to be wrong, and the first draft of this script
  # proved the point: it counted 0 schedulable nodes on a cluster with 3.

  # --ha goes to the INSTALL, not the bootstrap. HA is chosen once per cluster — the
  # relational store is provisioned there — and a bootstrap follows the install it
  # lands on rather than choosing again.
  # --kube-context rather than --cluster: the cluster above was created from the
  # rig's own 4-node config, which a dcctl-created cluster would not have.
  #
  # --no-escrow: this rig's instances exist to be torn down, so there is no root
  # key worth a second copy. Bootstrap escrows by default and REFUSES to run
  # non-interactively without a passphrase, which is the correct default for an
  # instance anyone might keep — and the wrong one for this.
  # --lwm2m-identities deploys a credentialed lease holder so CHECK A2 has a fence
  # substrate to assert on at all. See ensure_lease_identities.
  ensure_lease_identities
  require_no_instance "$ha_cluster" "$instance" "kind-$ha_cluster"
  say "installing --ha"
  # 🔴 THE IMAGE ARGS GO TO install TOO, NOT JUST TO bootstrap. `dcctl install`
  # deploys the operator now, so it needs to be told where that image comes from —
  # and a dcctl built from the working tree carries no pinned image version, so an
  # install without them is REFUSED before it touches the cluster.
  "$dcctl" install local --yes --ha --kube-context "kind-$ha_cluster" \
    "${image_args[@]}"
  say "bootstrapping onto the HA install"
  "$dcctl" bootstrap local "$instance" --yes --no-escrow \
    --kube-context "kind-$ha_cluster" --host localhost --no-tls \
    --lwm2m-identities "$lease_identities_file" \
    "${image_args[@]}"
}

cmd_verify() {
  build_dcctl
  say "CHECK A — asserting the HA claim from live broker state"
  # NO --probe-mqtt. The $MQTT_* streams exist without it: event-sources connects
  # to the broker's MQTT listener on its own login as soon as it starts, and that
  # first connect makes nats-server create all four at the replica factor it
  # resolves then (the broker logs "Creating MQTT streams/consumers with replicas
  # 3"). The check REQUIRES them by name (A4), so an instance where nothing ever
  # connected still turns this red rather than passing vacuously. The control
  # below shows A4 red at one replica without a probe as well.
  #
  # 🔴 The rig used to pass --probe-mqtt, and from v1.1.0 until the probe was
  # moved onto an MQTT-capable login that broke CHECK A outright: the probe
  # presented the broker administrator's login, which dcctl renders as
  # NATS-protocol only, and the broker refused it. It also made the negative
  # control hold for the wrong reason (a refused login, before any replication
  # assertion ran). A rig that leans on an optional lever inherits its breakage.
  "$dcctl" ha verify --instance "$instance" \
    --kube-context "kind-$ha_cluster" \
    || fail "the instance does not hold the replication it declares (see the findings above)"
  say "CHECK A PASSED"

  # CHECK B — the DATABASE half of the same claim (ADR-020 A2.3).
  #
  # A separate command rather than more assertions inside `ha verify` because the
  # two collect from different subsystems entirely: check A talks JetStream, this
  # talks the Kubernetes API and PostgreSQL. What they share is the discipline —
  # observed state only, vacuity guards, counts printed whether or not it passed,
  # and a negative control below.
  #
  # --require-synchronous is stated here rather than read from the Cluster spec,
  # and that is the whole point of the check. Helm accepts an unknown field and
  # the API server prunes it silently, so a one-character slip in the chart
  # template produces a Cluster whose spec asks for nothing, three healthy pods,
  # and asynchronous replication. A spec-derived check reads that spec and agrees.
  #
  # --instances 3 is STATED here, not left to default. Without it the expected
  # count is read from the same Cluster spec the check is judging, so B1/B2/B7
  # compare the spec against itself and pass trivially. The flag's own help text
  # warns about this, and it was originally wired only on the negative control —
  # which is the half where it is easier to remember and less valuable.
  say "CHECK B1 — asserting the RELATIONAL database replication claim from live PostgreSQL state"
  "$dcctl" ha verify-db --cluster dc-rdb --alias-service dc-postgresql \
    --instances 3 --require-synchronous --durability required \
    --kube-context "kind-$ha_cluster" \
    || fail "the relational database does not hold the replication it declares (see the findings above)"
  say "CHECK B1 PASSED"

  # The event store (ADR-020 A2.4). Same verifier, three deliberate differences.
  #
  # --durability preferred, because this store makes the opposite trade: a lost
  # standby degrades it to asynchronous replication rather than stalling ingest,
  # since events are held durably upstream in JetStream until they persist.
  # Checking it against "required" would report a correct configuration broken,
  # and a check that is red on a working system is one that gets switched off.
  #
  # --timescale-jobs, which is the assertion that only exists for this store. A
  # database whose background scheduler has stopped passes every other check
  # here — right instance count, right replication, right pod spread — and has
  # silently stopped aggregating.
  say "CHECK B2 — asserting the EVENT store replication claim and background-job health"
  "$dcctl" ha verify-db --cluster dc-tsdb --alias-service dc-timescaledb-single \
    --instances 3 --require-synchronous --durability preferred --timescale-jobs \
    --namespace "$(instance_namespace "$instance")" --kube-context "kind-$ha_cluster" \
    || fail "the event store does not hold the replication it declares, or its background jobs are not healthy (see the findings above)"
  say "CHECK B2 PASSED"
}

# ---------------------------------------------------------------------------
# streamloss — a stream whose replicas are all lost is not silently recreated
# ---------------------------------------------------------------------------
#
# THE CLAIM. The services do not create or change the broker's streams: they VERIFY the ones they
# open and stop, naming what is missing, when one is gone. One login, the broker administrator,
# creates them (the chart's pre-install/pre-upgrade Job, or `dcctl broker reconcile` on demand).
# Before that change a service that found its stream missing quietly created it, so a stream lost
# with every replica came back EMPTY and nothing reported the loss.
#
# So this case loses a stream outright, restarts its only reader, and requires THREE things at once:
# the reader does not become ready, its log names the stream and says to run `dcctl broker
# reconcile`, and the stream is STILL missing (nothing recreated it behind the report). Then it runs
# `dcctl broker reconcile`, and requires the stream back, the reader ready, and the replication
# claim true again.
#
# 🔴 THE NEGATIVE CONTROL IS THE SAME THREE-PART CHECK RUN AGAINST THE RESTORED STATE. A service
# that still recreated its stream would look like this very instance after the reconcile: the stream
# present, the reader ready. The old check ("the reader starts and the stream exists") passes both.
# The new one must FAIL on the restored state, or it cannot tell a recreating service from a
# verifying one and the case proves nothing.
#
# HOW THE STREAM IS LOST. The broker administrator may delete exactly the streams a declared
# retention migration recreates, and the capture stream is one (streams.DeviceEventsCapture). Its
# only reader is event-sources. The rig drives the administrator through the nats-box that the
# broker's chart ships, with the administrator's own login read from its Secret.

# The capture stream: streams.DeviceEventsCapture, named <instance>_<suffix> (messaging.StreamName).
streamloss_stream() { printf '%s_device-events-capture' "$instance"; }

# admin_nats runs the nats CLI in the broker's nats-box as the broker administrator.
# The credentials travel as the CLI's own environment variables, not arguments.
admin_nats() {
  local ns pw
  ns="$(instance_namespace "$instance")"
  pw="$(kubectl --context "kind-$ha_cluster" -n "$ns" get secret "dci-$instance-nats-broker-admin" \
    -o jsonpath='{.data.password}' | base64 -d)" ||
    fail "could not read the broker administrator's login (Secret dci-$instance-nats-broker-admin)"
  [[ -n "$pw" ]] || fail "the broker administrator's Secret holds no password"
  kubectl --context "kind-$ha_cluster" -n "$ns" exec deploy/dc-nats-box -- \
    env NATS_USER=dc-broker-admin-g1 NATS_PASSWORD="$pw" \
    nats --server nats://dc-nats:4222 --inbox-prefix _INBOX_broker-admin "$@"
}

stream_present() { admin_nats stream info "$(streamloss_stream)" --json >/dev/null 2>&1; }

# newest_reader_pod prints the newest event-sources pod: during the rollout the old one is still
# running (the new one never becomes ready), so a log read by deployment would be the old pod's.
newest_reader_pod() {
  kubectl --context "kind-$ha_cluster" -n "$(instance_namespace "$instance")" get pods -o json |
    jq -r '[.items[] | select(.metadata.name | test("^event-sources-[a-z0-9]+-[a-z0-9]+$"))] | sort_by(.metadata.creationTimestamp) | last | .metadata.name // empty'
}

reader_ready() {
  kubectl --context "kind-$ha_cluster" -n "$(instance_namespace "$instance")" get pod "$1" -o json |
    jq -e '.status.containerStatuses | length > 0 and all(.[]; .ready)' >/dev/null 2>&1
}

reader_log() {
  local ns; ns="$(instance_namespace "$instance")"
  { kubectl --context "kind-$ha_cluster" -n "$ns" logs "$1" --tail=300 2>&1 || true
    kubectl --context "kind-$ha_cluster" -n "$ns" logs "$1" --previous --tail=300 2>&1 || true; }
}

# stream_stays_lost succeeds only when ALL of the claim holds for pod $1: it is not ready, its log
# names the stream and the remedy, and the stream is still missing.
stream_stays_lost() {
  local pod="$1" log
  [[ -n "$pod" ]] || return 1
  if reader_ready "$pod"; then return 1; fi
  log="$(reader_log "$pod")"
  grep -q "does not match what this build declares" <<<"$log" || return 1
  grep -q "$(streamloss_stream)" <<<"$log" || return 1
  grep -q "dcctl broker reconcile" <<<"$log" || return 1
  if stream_present; then return 1; fi
  return 0
}

cmd_streamloss() {
  need kubectl; need jq; need base64
  build_dcctl
  local ctx="kind-$ha_cluster" ns stream pod deadline
  ns="$(instance_namespace "$instance")"
  stream="$(streamloss_stream)"
  kubectl --context "$ctx" -n "$ns" get deploy/dc-nats-box >/dev/null 2>&1 ||
    fail "the broker's nats-box (deploy/dc-nats-box in $ns) is not there, and this case drives the broker
administrator through it. The NATS chart ships it unless natsBox.enabled is false."

  say "STREAM LOSS — a stream whose replicas are all lost is not silently recreated by a service"
  stream_present || fail "precondition: $stream does not exist before the loss, so there is nothing to lose
(and the administrator's login may not be able to read it). Run 'up' first."
  note "$stream exists, replicated; losing it"

  admin_nats stream rm "$stream" --force ||
    fail "could not delete $stream as the broker administrator"
  if stream_present; then fail "$stream is still there after the delete, so nothing was lost"; fi
  note "$stream is gone, with every replica"

  say "restarting its reader (event-sources): it must stop, say why, and NOT recreate the stream"
  kubectl --context "$ctx" -n "$ns" rollout restart deploy/event-sources >/dev/null
  deadline=$((SECONDS + 240))
  pod=""
  while ((SECONDS < deadline)); do
    sleep 5
    pod="$(newest_reader_pod)"
    if stream_stays_lost "$pod"; then break; fi
    pod=""
  done
  [[ -n "$pod" ]] || fail "THE LOSS WAS NOT REPORTED THE WAY IT MUST BE. After 240s the newest event-sources pod
($(newest_reader_pod)) did not satisfy all three of: not ready, a log that names $stream and says to run
'dcctl broker reconcile', and the stream still missing. If the stream EXISTS again, a service recreated it
behind the report — the defect this case exists to catch. If the pod is simply ready, the reader never
looked for the stream. Its log:
$(reader_log "$(newest_reader_pod)" | tail -20)"
  note "$pod stopped with a named error, was never ready, and $stream stayed missing ✓"

  say "dcctl broker reconcile → the administrator restores it"
  "$dcctl" broker reconcile "$instance" --kube-context "$ctx" ||
    fail "dcctl broker reconcile failed; the stream was not restored"
  stream_present || fail "dcctl broker reconcile ran and $stream is still missing"
  note "$stream is back ✓"

  # THE NEGATIVE CONTROL: the three-part check, against the restored state — the state a service
  # that recreated its own stream would also have shown. It must fail.
  if stream_stays_lost "$pod"; then
    fail "NEGATIVE CONTROL FAILED: the stream-loss check passed with $stream PRESENT. It cannot tell a
service that recreates its stream from one that verifies it, so the result above proves nothing."
  fi
  note "the same check fails once the stream is present, so it can tell the two apart ✓"

  kubectl --context "$ctx" -n "$ns" rollout status deploy/event-sources --timeout=600s ||
    fail "event-sources did not become ready after the stream was restored"
  note "the reader is ready again ✓"
  "$dcctl" ha verify --instance "$instance" --kube-context "$ctx" ||
    fail "the restored stream does not hold the replication the instance declares"
  say "STREAM LOSS CASE PASSED — reported by name, not recreated, restored by dcctl broker reconcile"
}

# cmd_control is the check on the check, and it is the reason this script exists
# rather than a paragraph in a runbook.
#
# It brings up a SEPARATE single-node instance — genuinely not HA — and runs the
# identical verifier against it demanding R3. If that passes, every green result
# the verifier has ever produced is worthless, and the rig says so in those words.
#
# A separate cluster rather than a second instance on the HA one: the object under
# test is the BROKER, and both instances would share it.
cmd_control() {
  need kind; need kubectl; need openssl
  build_dcctl
  create_cluster "$control_cluster" "$repo_root/deploy/local/kind-cluster-ha-control.yaml"

  # --compact (on the install, where it now lives), and it does NOT weaken the
  # control.
  #
  # It lowers JetStream/KV ceilings and volume sizes and drops the monitoring stack
  # and cert-manager. None of that touches a replica factor, which is the only
  # thing under test here — and it removes the two slowest, most network-dependent
  # components of the bring-up. Three separate runs of this rig were lost to
  # transient failures downloading them (an npm reset, an IPv6 route to
  # charts.jetstack.io), each costing a full bring-up to discover.
  #
  # It does NOT change which services run — that stays on --profile — so the
  # control still exercises the same functional areas creating the same streams
  # and buckets as the HA side.
  #
  # --lwm2m-identities is passed HERE TOO, and matching the HA side is the whole
  # point: a control that omitted it would be a different deployment, and the one
  # axis it dropped would be the one A2 covers. With it, the control carries a
  # dc_leases bucket at 1 replica while claiming 3 — so A2 is not merely exercised
  # on the HA side, it is shown to FAIL on an instance that does not hold the
  # claim. That is the difference between an assertion and a decoration.
  #
  # --no-tls on the install states what --compact already implies (no cert-manager),
  # so the control's install and the bootstrap's --no-tls below say the same thing.
  ensure_lease_identities
  require_no_instance "$control_cluster" "$control_instance" "kind-$control_cluster"
  say "installing the negative control (no --ha, --compact)"
  "$dcctl" install local --yes --compact --no-tls --kube-context "kind-$control_cluster" \
    "${image_args[@]}"
  say "bootstrapping the negative control (no --ha, single node)"
  "$dcctl" bootstrap local "$control_instance" --yes --no-escrow \
    --kube-context "kind-$control_cluster" --host localhost --no-tls \
    --lwm2m-identities "$lease_identities_file" \
    "${image_args[@]}"

  say "NEGATIVE CONTROL — the same check, against an instance that is NOT replicated"
  # --replicas 3 states the claim the instance does not hold. --expect-fail
  # inverts the exit status: this command succeeds only when the verifier FAILS.
  #
  # The settle loop is deliberately LEFT ON here even though a failure is what we
  # want. It re-checks for its full window, which means the control gives this
  # instance every chance to look replicated before the run is recorded as a
  # negative control that held — and removes the one explanation that would
  # otherwise weaken the result, that the check simply ran too early.
  "$dcctl" ha verify --instance "$control_instance" \
    --kube-context "kind-$control_cluster" \
    --replicas 3 --expect-fail \
    || fail "THE NEGATIVE CONTROL DID NOT HOLD, or could not run — READ THE OUTPUT ABOVE,
because those are different results and this exit status cannot tell them apart.

  'NEGATIVE CONTROL FAILED: this instance PASSED a check it was expected to fail'
      is the catastrophic one: the verifier does not detect the state it exists to
      detect, so CHECK A proves nothing and no HA result may be recorded from this run.

  anything else (a connection error, a missing Secret, a probe failure) means the
      control did not RUN. That is inconclusive, not a pass and not a failure — fix it
      and re-run rather than reading it either way."
  say "NEGATIVE CONTROL HELD (broker)"

  # The same control for the database half. The control instance's store is a
  # genuine single-instance CloudNativePG Cluster with no synchronous block —
  # which is the SUPPORTED non-HA topology, not a broken one (decision D4). That
  # is what makes it the right subject: it is a real deployment that must fail a
  # three-instance synchronous claim.
  #
  # --instances 3 is load-bearing and easy to leave off. Without it the expected
  # count is read from the live Cluster spec, so a single-instance store expects
  # one instance, has one, and PASSES — a negative control that can never hold.
  # Measured on a probe cluster before this was wired.
  say "NEGATIVE CONTROL — the same database check, against a store that is NOT replicated"
  "$dcctl" ha verify-db --cluster dc-rdb --instances 3 --require-synchronous \
    --kube-context "kind-$control_cluster" --expect-fail \
    || fail "THE DATABASE NEGATIVE CONTROL DID NOT HOLD, or could not run — READ THE OUTPUT
ABOVE, because those are different results and this exit status cannot tell them apart.
The same reading applies as for the broker control above: a PASS where a failure was
expected means CHECK B proves nothing, while a connection or lookup error means the
control never ran and the result is inconclusive."
  say "NEGATIVE CONTROL HELD (relational database)"

  # The same control for the EVENT store. Not redundant with the one above: the
  # two stores are separate Cluster objects reached through separate alias
  # Services, so a verifier that had stopped detecting an unreplicated event
  # store would leave the relational control holding and say nothing.
  say "NEGATIVE CONTROL — the same check, against an event store that is NOT replicated"
  "$dcctl" ha verify-db --cluster dc-tsdb --alias-service dc-timescaledb-single \
    --instances 3 --require-synchronous --durability preferred \
    --namespace "$(instance_namespace "$control_instance")" --kube-context "kind-$control_cluster" --expect-fail \
    || fail "THE EVENT-STORE NEGATIVE CONTROL DID NOT HOLD, or could not run. Read the output
above: a PASS where a failure was expected means CHECK B2 proves nothing."
  say "NEGATIVE CONTROL HELD (event store)"

  # A SECOND database control, isolating the synchronous axis — and it is not
  # redundant with the one above, which is over-determined.
  #
  # `--instances 3` against a single-instance store fails on B1, B2, B3, B6, B7
  # and B8 all at once. So that control would still "hold" if every
  # RequireSynchronous code path were deleted: B1/B2/B7 carry it on their own.
  # A regression that killed only the synchronous checks would leave the rig
  # green in both directions, which is the failure mode this whole rig exists to
  # make impossible.
  #
  # Stating the store's ACTUAL instance count removes B1/B2/B7 from the picture,
  # so this can only pass if B3/B6/B8 — the synchronous assertions themselves —
  # still fire. Verified to produce exactly those three and nothing else.
  say "NEGATIVE CONTROL — isolating the SYNCHRONOUS axis, so it cannot rot behind the count checks"
  "$dcctl" ha verify-db --cluster dc-rdb --instances 1 --require-synchronous \
    --kube-context "kind-$control_cluster" --expect-fail \
    || fail "THE SYNCHRONOUS-AXIS CONTROL DID NOT HOLD. Read the output above: if the store
PASSED, then the synchronous assertions (B3/B6/B8) are no longer detecting an asynchronous
database, and CHECK B's synchronous half proves nothing even though the topology control
above may still be holding on the instance-count assertions."
  say "NEGATIVE CONTROL HELD (synchronous axis)"

  # And the background-job axis, isolated for exactly the same reason.
  #
  # On the single-node control the event store has no timescaledb-carrying
  # database only if the extension is genuinely absent — which it is not, so this
  # control cannot lean on B9. It states the store's ACTUAL instance count and
  # drops --require-synchronous, so B1/B2/B3/B6/B7/B8 are all out of the picture.
  # What remains is the job axis alone.
  #
  # 🔴 Unlike the controls above, this one is expected to PASS: a healthy
  # single-node event store has healthy jobs. That is the point — it proves the
  # job checks RUN and can see real jobs, which is the half a --expect-fail
  # control cannot establish.
  #
  # What makes that more than a hope is B9, which fires when the extension is
  # nowhere OR when databases carry it and not one job was examined. An earlier
  # version of this comment said "the counts line in the report is the evidence",
  # which was wrong in the way this rig exists to prevent: nothing automated reads
  # that line, this step is `|| fail` on exit status, and a run examining zero
  # jobs exited 0. The evidence is the assertion, not the printout.
  say "JOB-AXIS COVERAGE — the background-job checks must RUN and see real jobs"
  "$dcctl" ha verify-db --cluster dc-tsdb --alias-service dc-timescaledb-single \
    --instances 1 --timescale-jobs \
    --namespace "$(instance_namespace "$control_instance")" --kube-context "kind-$control_cluster" \
    || fail "THE BACKGROUND-JOB CHECKS FAILED on a healthy single-node event store. Either the
event store is genuinely broken, or (B9) no database carries the timescaledb extension, which
would mean the checks examined nothing and CHECK B2's job half proves nothing."
  say "JOB-AXIS COVERAGE CONFIRMED"
}

# destroy_rig_instance runs `dcctl destroy` for one rig instance, on a cluster that
# is still there to be torn down from.
#
# WHY DESTROY BEFORE `kind delete cluster`, when deleting the cluster takes the
# instance with it anyway: the cluster delete leaves ~/.devicechain/instances/<instance>
# behind, and a leftover state directory is what makes the NEXT `up` incremental over
# infrastructure that no longer exists. Destroying first also exercises the real
# teardown an operator runs, rather than one no operator would.
#
# 🔴 IT ONLY ATTEMPTS WHAT CAN WORK, AND NEVER ABORTS `down`. The rig runs `set -euo
# pipefail`, so a failing destroy left unguarded would exit before the clusters are
# deleted — a cleanup command that leaves four kind nodes running because the cleanup
# of something smaller failed. Hence `|| warn`. And it skips, SAYING WHY, when there is
# no dcctl to run, no instance state to destroy, or no cluster to destroy it from.
#
# --kube-context is passed rather than left to the instance record: the rig knows
# exactly which cluster it bootstrapped each instance into, and a missing or unreadable
# record would otherwise fall back to guessing kind-<instance>, which for these
# instances names a cluster that does not exist.
destroy_rig_instance() {
  local kind_cluster="$1" inst="$2"
  if [[ ! -x "$dcctl" ]]; then
    say "not destroying instance $inst: dcctl is not built at $dcctl"
    return 0
  fi
  if [[ ! -d "${HOME:?}/.devicechain/instances/$inst" ]]; then
    say "not destroying instance $inst: there is no ~/.devicechain/instances/$inst"
    return 0
  fi
  if ! grep -qx -- "$kind_cluster" <<<"$(kind get clusters 2>/dev/null)"; then
    say "not destroying instance $inst: kind cluster $kind_cluster is not running (clear the leftover state with: $dcctl destroy local $inst)"
    return 0
  fi
  say "destroying instance $inst in kind cluster $kind_cluster"
  "$dcctl" destroy local "$inst" --yes --kube-context "kind-$kind_cluster" ||
    warn "dcctl destroy of instance $inst exited $?; deleting the cluster anyway, which leaves ~/.devicechain/instances/$inst behind"
}

# remove_cluster_state deletes dcctl's local state for one of this rig's kind clusters:
# ~/.devicechain/clusters/<kube-system UID>, where `dcctl install` keeps the cluster
# root's OpenTofu state and the cluster.json record. `dcctl destroy` never removes it —
# the cluster outlives its instances — so a rig that deletes the cluster has to.
#
# 🔴 IT IS KEYED ON THE CLUSTER'S UID, NOT ITS NAME, so it cannot be found by the name
# the rig knows. A deleted-and-recreated kind cluster wears the same context name and
# a new UID, which is exactly why dcctl keys it that way. So the directory is found two
# ways, both of which are needed:
#
#   - the UID of the cluster about to be deleted, read by delete_cluster while the
#     cluster still exists to be asked;
#   - every record whose cluster.json names this rig's context. That covers a cluster
#     deleted by an earlier run, or by hand, whose UID nobody can read any more.
#
# This rig owns its context names outright (devicechain-ha and devicechain-ha-control
# exist for nothing else), so once a cluster is gone no record naming its context can
# describe a live cluster. (Same shape as hack/dr-rig.sh.)
remove_cluster_state() {
  local uid="${1:-}" context="${2:?}" dir clusters="${HOME:?}/.devicechain/clusters"
  if [[ -n "$uid" ]]; then
    case "$uid" in
      . | .. | */* | *\\*) fail "refusing to remove state for cluster UID '$uid'" ;;
    esac
    rm -rf "${clusters:?}/$uid"
  fi
  [[ -d "$clusters" ]] || return 0
  for dir in "$clusters"/*/; do
    [[ -f "$dir/cluster.json" ]] || continue
    if [[ "$(jq -r '.kubeContext // empty' "$dir/cluster.json" 2>/dev/null || true)" == "$context" ]]; then
      rm -rf "${dir:?}"
    fi
  done
}

# delete_cluster deletes one of this rig's kind clusters and dcctl's local state for it.
# The UID is read BEFORE the delete, because afterwards there is nothing left to ask.
delete_cluster() {
  local name="$1" context="kind-$1" uid=""
  if grep -qx -- "$name" <<<"$(kind get clusters 2>/dev/null)"; then
    uid="$(kubectl --context "$context" get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    say "deleting kind cluster $name"
    kind delete cluster --name "$name"
  fi
  remove_cluster_state "$uid" "$context"
}

cmd_down() {
  need kind; need kubectl; need jq
  destroy_rig_instance "$ha_cluster" "$instance"
  destroy_rig_instance "$control_cluster" "$control_instance"
  delete_cluster "$ha_cluster"
  delete_cluster "$control_cluster"
}

case "${1:-all}" in
  up) cmd_up ;;
  verify) cmd_verify ;;
  streamloss) cmd_streamloss ;;
  control) cmd_control ;;
  down) cmd_down ;;
  all)
    cmd_up
    cmd_verify
    cmd_streamloss
    cmd_control
    say "CHECKS A AND B COMPLETE: the instance holds its declared replication in the
broker, the relational database and the event store, each verifier was shown to
reject an instance that does not, and the event store's background jobs were shown
to be running rather than merely present. This is the evidence the HA claim rests on.

WHAT IS STILL NOT COVERED, so this is not read as more than it is: nothing here
kills a node, so no failover has been survived under load — that is A1. Nothing
here backs anything up or restores it — that is A2.5. A green run means the
declared replication is real, not that a disaster has been rehearsed."
    ;;
  *) fail "unknown command ${1}; try up | verify | streamloss | control | all | down" ;;
esac
