#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# THE UPGRADE DRILL — does an existing instance's DATA survive a release?
#
# WHAT THIS GATES
#
# Not the merge. Everything in a release is landable and CI-tested without a
# cluster, and it is. What needs a real upgrade is the CLAIM the release notes
# make: that an operator running the previous version can move to this one and
# still have what they had.
#
# Nothing else measures that. `hack/migration-diff.sh verify` is the closest, and
# it compares `pg_dump --schema-only` — so it captures NO ROWS. A migration that
# creates every table and column perfectly and then rewrites, truncates or drops
# the data inside them passes it with every area green. The load harness drives
# ingest, detection and a command round trip very hard, but it seeds its own world
# on a fresh install and touches almost none of the CRUD API. And a fresh
# `dcctl destroy && bootstrap` is the FRESH-INSTALL path, which structurally cannot
# see an upgrade defect at all.
#
# So the only way to see it is to write rows through the real API on the OLD
# version, upgrade the way the documentation tells an operator to, and read them
# back through the real API on the NEW one.
#
#   hack/upgrade-rig.sh mode      which drill this baseline earns — `data` or
#                                 `recreate`. Reads hack/upgrade-baseline-policy;
#                                 needs no cluster
#   hack/upgrade-rig.sh up        cluster + registry, build the baseline release's
#                                 own dcctl from its tag, install THAT version, and
#                                 seed one of every entity it can express
#   hack/upgrade-rig.sh upgrade   build the working tree's images, carry the
#                                 release's values forward, and run the upgrade
#                                 exactly as docs/deployment/releases-and-upgrades
#                                 says to run it. DC_UPGRADE_RIG_BULKROLL=1 adds an in-flight
#                                 explicit list for v1.17.x to v1.18.0-rc.N (pull images)
#                                 or the v1.18.x to v2.0.0-rc.N candidate drill, where it defaults on.
#                                 On the v2.0 drill the baseline copy writes and is retired
#                                 before `dcctl upgrade`, whose planned pause admits no other writer;
#                                 DC_UPGRADE_RIG_DRAIN_CONTROL=1 plants it there instead (N02:
#                                 the upgrade must refuse; the run ends with exit 3).
#                                 Use selftest bulkroll for the offline overlap checks.
#   hack/upgrade-rig.sh logins    the shared broker login (dc_service) goes through its two
#                                 phases: the first upgrade gives every area a login of its
#                                 own and keeps it, a second upgrade retires it. Run it after
#                                 `upgrade` and before `verify`
#   hack/upgrade-rig.sh recreate  THE OTHER DRILL, for a baseline this release does
#                                 not upgrade onto: the same command must REFUSE,
#                                 say to destroy and bootstrap, and damage nothing
#   hack/upgrade-rig.sh ranwhat   which drill actually ran — refuses when NEITHER did
#   hack/upgrade-rig.sh verify    every seeded row must read back UNCHANGED, and a profile version
#                                 published by a baseline that recorded no save doors reads
#                                 authoredVia UNKNOWN
#   hack/upgrade-rig.sh tablesweep  every tenant-scoped table must hold a seeded row,
#                                   or say why it is legitimately empty
#   hack/upgrade-rig.sh readsweep every door the served schemas expose must still
#                                 ANSWER — the wider, shallower question, and the
#                                 one a round trip of one's own writes cannot ask
#   hack/upgrade-rig.sh control   THE NEGATIVE CONTROLS: break the instance three
#                                 different ways and require the right check to
#                                 notice each, with the exact exit code for it (and,
#                                 first, ask verify for a save door no version carries)
#   hack/upgrade-rig.sh infra     the instance's broker and event store must carry
#                                 the release's settings, by value, and still enforce
#                                 broker auth; nothing they owned may have gone
#   hack/upgrade-rig.sh oldpods   a pod of the BASELINE release must still START on the
#                                 upgraded configuration (the v1.4 drill-5 failure mode),
#                                 and the check is shown to fail against a planted key;
#                                 the event-management one must leave the analytics views
#                                 unchanged (and skip a newer surface, counted, once the
#                                 baseline knows surface generations)
#   hack/upgrade-rig.sh executor  the in-cluster executor is installed as resource
#                                 definitions only and is inert, shown to fail against
#                                 a planted InstanceOperation
#   hack/upgrade-rig.sh attrlock  a BASELINE device-management pod and the upgraded pods write one
#                                 device's attribute at once, the new pods' lock is in force, and no
#                                 orphan row or generation head is left; each shown to fail
#   hack/upgrade-rig.sh attrguard the attribute guard (the database trigger that refuses a write to a
#                                 device's SHARED attribute made outside the writer protocol) reads ENFORCED
#                                 after the upgrade, a BASELINE pod's attribute writes still pass under it,
#                                 and an unmarked write is refused; the refusal is shown to be the trigger's.
#                                 A BASELINE pod's attribute delete, and a tenant purge run by a BASELINE
#                                 user-management alone, pass under it too; each against an unmarked control
#   hack/upgrade-rig.sh stringmetric  a STRING metric is declared, a text reading posted over the HTTP ingress
#                                 reads back through both read doors, and an aggregate over it is refused;
#                                 a probe reading the wrong field is shown to fail with MISMATCH
#   hack/upgrade-rig.sh claims     pin old claim writers and damage readiness evidence under SHADOW
#   hack/upgrade-rig.sh bulkchange a 2,000-device bulk change runs through an upgraded pod while a BASELINE pod
#                                 writes, deletes and restarts; every baseline write is accepted, every prior
#                                 matches the revisions, every line settles on evidence, deleted devices are
#                                 redacted by the repair pass; the repair, baseline and trigger controls each
#                                 fail their check. Skips BY NAME on a build that serves no bulk change and is
#                                 not expected to; FAILS when DC_EXPECT_BULK_CHANGES=1 or the tree serves them
#   hack/upgrade-rig.sh reviewroll-seed
#                                 BETWEEN 'up' and 'upgrade': the baseline records an automation-review
#                                 approval (a second person with an authenticator approves a review of a
#                                 protected profile's draft), for 'reviewroll' to carry across
#   hack/upgrade-rig.sh reviewroll isolate baseline user-management with upgraded device-management.
#                                 Binding-capable sources must approve and publish in that window and
#                                 after convergence. Check binding preservation and rotation. For the
#                                 email-only refusal drill and N1-N8, use DC_BASELINE_TAG=v1.14.0.
#                                 'selftest reviewroll' proves the judges without a cluster.
#   hack/upgrade-rig.sh evidence-qualification
#                                 after 'up' and 'upgrade' with DC_BASELINE_TAG=v1.13.0, export and verify all
#                                 10,000 targets while posting and settlement advance, with a baseline pod
#                                 serving alongside the candidate. Run on the drill VM's throwaway kind
#                                 instance. Keep the private evidence-qualification/run.* directory from
#                                 DC_UPGRADE_WORK, including pod image IDs, timings, pod memory, spool and
#                                 Postgres samples, interruption and retention results. The held transfer
#                                 duration includes the sampling hold. Review the samples before signing
#                                 off resource limits. Each judge is shown to refuse a planted control on
#                                 the real bundle (truncated, re-signed, wrong tenant/issuer, too few
#                                 targets, success after interruption, an OPEN download as a purge); a
#                                 missing sample fails the phase. STANDALONE: 'all' does not run it.
#   hack/upgrade-rig.sh upgrade v20-continuity
#                                 with the verified v1.18/v2 RC CLI pair, carry held MQTT commands,
#                                 a signed export and a published automation intent through the planned pause.
#   hack/upgrade-rig.sh upgrade v20-interrupt
#                                 on a separate fresh fixture, kill the CLI after declaration and
#                                 during pending Helm apply. The unchanged rerun must be REFUSED (from
#                                 v1.18 dcctl refuses a pending Helm revision on purpose, and a killed run
#                                 also leaves the cluster lock); the drill takes only the steps dcctl
#                                 prints (`instances reclaim`, deleting the stuck revision's record), never
#                                 a Helm rollback, then reruns the same command, which must succeed.
#   hack/upgrade-rig.sh v20-report continuity|interrupt
#                                 replay the appropriate verdicts and controls for this session.
#   hack/upgrade-rig.sh selftest v20
#                                 feed all four judges recorded evidence and check interruption wiring.
#   hack/upgrade-rig.sh pause-count <evidence-dir> <stored.tsv>
#                                 compare a paused-upgrade sender's PUBACKs with Timescale row counts.
#   hack/upgrade-rig.sh selftest pause-count
#                                 prove the ACK-to-row judge and its planted defects without a cluster.
#   hack/upgrade-rig.sh automation the automation area is enabled on the upgraded instance while BASELINE pods
#                                 still serve: its migration finishes before its first pod exists, the
#                                 baseline pods carry on, a baseline user-management with no credential for
#                                 the area answers its mint 503 and the area reports DEPENDENCY_UNAVAILABLE,
#                                 it recovers within two minutes of an upgraded one returning, and a tenant
#                                 purge by the baseline erases that tenant's intents and their journal and
#                                 nothing else, and a publish is refused DEPENDENCY_UNAVAILABLE while only a
#                                 baseline device-management serves and answered by the upgraded one once it
#                                 is back, where a draft aimed at the seed's publishable target goes through
#                                 and writes exactly one version; every judge is shown red against a defect
#                                 planted on the instance.
#                                 Skips BY NAME unless DC_EXPECT_AUTOMATION=1, and then `ranwhat` refuses a
#                                 run that did not do it. The stage applies only to v1.10.x baselines: v1.11.0
#                                 already ships automation enabled, so `DC_BASELINE_TAG=v1.11.0` runs WITHOUT
#                                 DC_EXPECT_AUTOMATION. Its publish check (D5) skips by name only on a tree
#                                 without the publish seam
#   hack/upgrade-rig.sh v118 [ownership|oauth|command|keep|fleet]
#                                 run the v1.18 rehearsal checks in hack/README-upgrade.md
#   hack/upgrade-rig.sh all      up, then whichever drill `mode` names
#   hack/upgrade-rig.sh down      dcctl destroy the instance (with the working tree's
#                                 dcctl), then delete the cluster, dcctl's local state
#                                 for it, and the rig's state
#
# `all` is the one worth running. `verify` on its own reports a pass from a check
# whose ability to FAIL has not been demonstrated in this session — which is the
# thing every rig in this directory exists to argue against.
#
# TWO DRILLS, ONE GATE, AND THE SECOND IS NOT A SKIP
#
# 🔴 A RELEASE MAY DELIBERATELY NOT UPGRADE ONTO ITS PREDECESSOR, and when it does
# the data drill above cannot run — there is no upgrade to perform, so there is no
# "did the rows survive it" to ask. The tempting answer is to skip the gate for that
# release, and it is the wrong one twice over: it makes a REQUIRED check report a
# green it did not earn, and it leaves the thing an operator on the old version will
# actually hit measured by nothing.
#
# So there is a second drill rather than a skip. Its claim is the one that release
# makes: THE UNSUPPORTED UPGRADE REFUSES CLEANLY, SAYS TO RECREATE, AND DAMAGES
# NOTHING. It runs the same `dcctl upgrade` against the same seeded baseline, and
# requires the refusal to be the pre-declaration one BY ITS REASON — then requires
# the instance to still serve, still hold every seeded row, and still be on the same
# Helm revision and the same operator image it was on a minute earlier. Its verify
# then gets the same negative controls the data drill's does, because a verify whose
# ability to fail has not been shown certifies nothing in either drill.
#
# Which one runs is DECLARED in hack/upgrade-baseline-policy and never inferred; see
# that file for why, and for how each drill falsifies a wrong declaration. `ranwhat`
# is the check that neither was quietly skipped.
#
# WHY THE BASELINE NEEDS ITS OWN dcctl
#
# 🔴 The working tree's dcctl embeds the working tree's CHART. Pointing it at the
# previous release's IMAGES would deploy a new chart around old binaries: the
# chart renders instance config the old services have never seen, and their typed
# configuration is fail-closed, so they reject it and crash-loop. That is not an
# upgrade — it is a combination no operator has ever run, failing for a reason
# that has nothing to do with the release.
#
# On the stamped v2 drill we run the verified bridge and candidate binaries.
# We still extract the bridge tag for schemas and compatibility probes.
# Otherwise the baseline half is built from the baseline TAG: its chart, its images, its
# CLI. `git archive` rather than a worktree, because the stash and worktree state
# of this repository is shared with other checkouts and a rig should not leave
# entries in it.
#
# 🔑 --version is passed EXPLICITLY and must be. A dcctl built from a tag by the
# makefile stamps its default image version from the repo-root VERSION file, which
# reads `0.0.1` and has for the project's whole history — a plausible-looking tag
# that was never published, so every workload would ImagePullBackOff several
# minutes into a bootstrap that looked healthy. Only a goreleaser build stamps the
# real tag, and this is not one.
#
# WHY THE UPGRADE IS RUN THE DOCUMENTED WAY
#
# The documented upgrade is ONE command, `dcctl upgrade`, and this rig runs that
# — so the documented procedure and the tested one cannot drift apart.
#
# 🔴 THEY DID DRIFT, WHICH IS WHY THIS PARAGRAPH NAMES THE MECHANISM RATHER THAN
# ASSERTING THE PROPERTY. This rig ran `helm get values` + `helm upgrade` for the
# services and `dcctl upgrade` for the operator, for one release after the docs
# stopped describing that — while three comments in this file said running it
# here was what kept the two identical. A gate that asserts it is in sync is
# worse than one that says nothing, because the assertion tells the next reader
# not to check. What makes the claim true is that the ONLY upgrade action below
# is the command the documentation gives; there is no second path to drift from.
#
# The history is worth keeping, because it is why the procedure has moved twice.
# The v0.11.0 drill found that the documented command could not work: Helm reuses
# a release's stored values only when an upgrade passes NONE of its own, so the
# single `--set image.tag=…` that IS the upgrade silently threw away everything
# bootstrap had generated — the root key, the cross-service auth secret, the NATS
# credential. That produced the `helm get values` procedure. Then dcctl became the
# author of the instance configuration document, which took the document out of
# the chart's manifest and left `helm upgrade` unable to move it; `dcctl upgrade`
# grew to cover the whole procedure, and the two-step form was withdrawn.
#
# WHAT A GREEN RUN DOES NOT MEAN, and these matter:
#
#   - Nothing here is upgraded UNDER LOAD. No device is connected, no telemetry
#     flows, nothing is in flight when the rollout happens. Zero-downtime is a
#     separate claim and this is not evidence for it.
#   - Entities the baseline release could not express are SKIPPED, by name, and
#     both the seed and the verify say which. A green run says nothing about them,
#     because there was never an old row to carry forward.
#   - Event history is not covered. This drill is about the control plane; the
#     event store's survival across a restore is the DR drill's subject.
#   - The read sweep asks whether a door ANSWERS, not whether it answers the same.
#     Values are verify's subject, and verify has a receipt from before the upgrade
#     to compare against; the sweep has nothing to compare against and does not
#     pretend otherwise. A door that returns a plausible WRONG answer is outside
#     both, and that residue is real.
#
# Requires: kind, kubectl, docker, helm, ko, git, curl, `tofu` OR `terraform` on
# PATH, and a Go toolchain (the rig builds dcctl, apiprobe and every service image
# itself). Two full image builds and a bring-up — budget an hour, and run `down`
# afterwards.

# shellcheck disable=SC2030,SC2031 # the self-tests set globals inside their own subshell on purpose
set -euo pipefail

if [[ "${1:-}" == --self-test ]]; then set -- selftest "${@:2}"; fi
# The self-tests are offline, and their cases set what they need themselves. A DC_* setting left over
# from a real drill must not reach them: with DC_V118_TARGET_DCCTL exported, `selftest bulkroll`
# replaced its stub with that binary and ran a real `dcctl install`. Cleared here, before anything
# below reads one. selftest_environment proves it.
case "${1:-}" in
selftest | --self-test)
  while IFS= read -r inherited; do unset "$inherited"; done < <(compgen -e DC_)
  ;;
esac

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

# The release this drill upgrades FROM.
#
# 🔴 DERIVED, NOT WRITTEN DOWN, AND THE LITERAL IT REPLACES HAD ALREADY GONE STALE.
# This read `v0.11.0` — three releases back — because a default that has to be bumped
# by hand once per release is a default nobody bumps. The consequence is not loud: the
# seed measures the coverage table against the baseline's OWN served schemas and skips
# what that release could not express, so a local run drilled v0.11.0 → HEAD and
# silently left out every entity introduced since. v0.11.0 serves no `createGeoFence`
# at all, so a developer running this by hand covered no geofence — which is the exact
# subsystem the drill most recently failed to protect.
#
# It only ever misled LOCAL runs: upgrade-gate.yml derives its own baseline and never
# reads this. That is worse rather than better. It means the wrong value was in front
# of the person iterating on the rig and correct in the pipeline nobody watches, so
# nothing about a green CI run could ever contradict it.
#
# The rule is the one the workflow already uses, and stating it in both places is
# deliberate: they answer for different targets (the workflow knows the tag being
# released; this knows only the working tree) and a shared helper would have to be
# handed the difference anyway.
#
# `[-]` rather than `-- '-'`: the second spelling is a portability trap — GNU grep
# reads it as a pattern, at least one drop-in replacement reads it as no pattern and
# exits usage-error, which pipefail then turns into a failure nobody attributes to a
# grep argument. Same note as the workflow's.
newest_stable_tag() {
  git -C "$repo_root" tag -l 'v[0-9]*.[0-9]*.[0-9]*' | grep -v '[-]' | sort -V | tail -1
}

# has_stable_tag answers whether the tag list on stdin (one per line) holds a
# stable tag: a non-empty line with no `-`. Fed by a here-string, never a pipe,
# so grep stopping at its first match cannot break the writer.
#
# 🔴 NOT `grep -qv '[-]'`, which is the obvious spelling and the wrong one: a
# here-string of an EMPTY list is one empty line, and `-v '[-]'` matches it, so
# a shallow clone with no tags at all would read as "has a stable tag". The
# self-test pins the empty case.
has_stable_tag() {
  grep -q '^[^-]\{1,\}$'
}

# ---------------------------------------------------------------------------
# which drill this baseline earns
# ---------------------------------------------------------------------------
#
# The declaration lives in a file rather than in this script so it reads as a
# statement about the RELEASE rather than as a knob in a test harness — the release
# notes say the same thing, and the two should be checkable against each other by
# eye. hack/upgrade-baseline-policy carries the reasoning.

baseline_policy_file="${DC_UPGRADE_POLICY:-$repo_root/hack/upgrade-baseline-policy}"

# recreate_ceiling prints the newest baseline this release refuses to upgrade FROM,
# or `none`.
#
# 🔴 IT REFUSES EVERYTHING IT CANNOT READ, and that is the whole discipline of the
# file. A missing key, a second key, a value that is not a version — each of them
# would otherwise resolve to some default, and every default here picks a drill. A
# rig that picks a drill from a file it could not parse is a rig reporting on itself.
# It reads $baseline_policy_file rather than taking a path, so there is ONE variable
# naming the file and the self-test exercises the real function by pointing that
# variable at a fixture — not a parameter only the self-test ever passes.
recreate_ceiling() {
  local file="$baseline_policy_file" line value count
  [[ -f "$file" ]] || fail "the baseline policy file $file does not exist, so this rig cannot
tell which drill this baseline earns. It refuses rather than assuming every baseline is
upgradeable: that assumption picks the DATA drill, which on a release that does not
upgrade onto its predecessor fails for a reason nobody can act on."

  # Comments and blank lines out, then exactly one declaration or nothing is decided.
  count="$(grep -c '^[[:space:]]*recreate-at-or-below:' "$file" || true)"
  [[ "$count" == "1" ]] || fail "the baseline policy file $file carries $count
'recreate-at-or-below:' lines; exactly one is a decision and any other number is a file
somebody edited without reading. Refusing to pick one."

  line="$(grep '^[[:space:]]*recreate-at-or-below:' "$file")"
  value="${line#*:}"
  # Strip surrounding whitespace without a subshell, and without sed's habit of
  # succeeding on input it did not match.
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"

  case "$value" in
  none) ;;
  v[0-9]*.[0-9]*.[0-9]*)
    [[ "$value" != *[[:space:]]* ]] || fail "the baseline policy names '$value', which is not a
single version. Refusing to guess which half was meant."
    ;;
  *) fail "the baseline policy names '$value', which is neither 'none' nor a vX.Y.Z release.
A value this rig cannot compare against a baseline would silently pick a drill." ;;
  esac
  printf '%s' "$value"
}

# upgrade_mode prints `data` or `recreate` for the resolved baseline.
#
# The comparison is `sort -V`, the same ordering the baseline derivation uses, so a
# ceiling and a baseline are ranked the way a human ranks releases. Equality is
# settled BEFORE the sort: `sort -V | sed -n 1p` over two identical strings prints that
# string, which reads as "the baseline is lower" and would be right by accident here
# and wrong the day somebody rewrote the comparison.
upgrade_mode() {
  local ceiling lowest
  ceiling="$(recreate_ceiling)"
  # 🔴 AN EMPTY CEILING IS A POLICY THAT COULD NOT BE READ, NOT A POLICY THAT SAYS
  # NOTHING. `fail` inside `$(...)` exits the SUBSHELL, so its refusal reaches the log
  # but this function keeps going with an empty string — and every caller that asks this
  # question inside a condition has errexit suppressed, so nothing else would stop it
  # either. Without this line the run continues and picks a drill from a parse that
  # refused.
  [[ -n "$ceiling" ]] || fail "the baseline policy could not be read (the refusal is above),
so no drill can be selected. Refusing rather than choosing one from a value that was
never parsed."
  [[ "$ceiling" != none ]] || { printf 'data'; return; }
  [[ -n "$baseline_tag" ]] || fail "upgrade_mode was asked before the baseline was resolved;
without a baseline there is nothing to compare the policy's ceiling against."
  if [[ "$baseline_tag" == "$ceiling" ]]; then
    printf 'recreate'
    return
  fi
  lowest="$(printf '%s\n%s\n' "$baseline_tag" "$ceiling" | sort -V | sed -n 1p)"
  if [[ "$lowest" == "$baseline_tag" ]]; then
    printf 'recreate'
  else
    printf 'data'
  fi
}

# ⚠️ NOT resolved at assignment. `need_all` has not run yet, and a shallow or
# tag-less clone would otherwise make this empty at load time — turning every
# later use into a confusing blank rather than a refusal that says what is wrong.
baseline_tag="${DC_BASELINE_TAG:-}"

# resolve_baseline_tag fills in the derived default the first time a phase needs it,
# and REFUSES rather than guessing when the repository cannot answer.
resolve_baseline_tag() {
  [[ -z "$baseline_tag" ]] || return 0
  baseline_tag="$(newest_stable_tag)"
  [[ -n "$baseline_tag" ]] || fail "no stable vX.Y.Z tag is visible, so there is no release to
upgrade FROM. A shallow clone is the usual cause; pass DC_BASELINE_TAG explicitly to
drill a specific hop."
}

# NOT configurable: kind takes the cluster name from the top-level `name:` in the
# config file in preference to --name, so a variable here would name the context
# one thing and the cluster another. Change both or neither.
# The application database name, discovered from the server by rdb_database and used
# by psql_rdb. Declared here rather than made local so the control can resolve it
# once; it is empty until a phase that reaches Postgres sets it.
rdb_db=""

# The tenant the coverage sweep writes under. A SECOND tenant, because the drill's own
# seed is baseline-constrained and this measurement must not be — see cmd_tablesweep.
sweep_tenant="${DC_SWEEP_TENANT:-apiprobe-coverage}"

# Port-forward state. pf_pid is checked by stop_forward, which cmd_tablesweep runs on its
# normal path AND from an EXIT trap (this script installs no other EXIT trap). pf_pid and
# pf_port are set by pg_forward in the CURRENT shell: calling it as `$(pg_forward)` would
# run it in a subshell, lose pf_pid, and leave stop_forward with nothing to kill -- the
# kubectl port-forward would outlive the rig.
pf_pid=""
pf_port=""

cluster="devicechain-upgrade"
kube_context="kind-$cluster"

# Where dcctl keeps its release records, and the chart every DeviceChain release is
# installed from.
#
# 🔴 THE CHART, NOT THE RELEASE NAME, AND THE NAME IS WHY. dcctl used to install every
# instance under one constant name, which this rig duplicated as a literal — deliberately,
# because reading the name out of the thing under test would follow it wherever it went
# and still call the answer unchanged. That duplication stopped working when the name
# became instance-derived: the baseline installs under whichever convention the BASELINE
# had, and a literal here can only be right for one of them. It would have failed toward
# the worst possible reading — "the baseline is not installed, run 'up' first" — on a
# cluster where `up` had just succeeded.
#
# The chart name is the independence this rig actually wanted. It is written by the chart
# rather than chosen by dcctl, it is the same under both conventions, and it lets the
# fingerprint below see something a single named lookup structurally could not: a SECOND
# release appearing beside the first, which is exactly what an upgrade that mistook itself
# for an install would leave behind.
helm_namespace="default"
helm_chart_prefix="devicechain-"
kind_config="$repo_root/deploy/local/kind-cluster-upgrade.yaml"

# The instance name is NOT "default", for the reason the HA rig gives: dcctl keeps
# OpenTofu state per INSTANCE (~/.devicechain/instances/<instance>/infra), not per cluster,
# so a shared name would reconcile this rig's recorded infrastructure against a
# developer's own cluster.
instance="${DC_INSTANCE:-upgrig}"

# instance_namespace is the one place this rig spells an instance's namespace, mirroring
# instanceNamespace() in backend/cli/bootstrap/instancenamespace.go: the instance id behind
# a `dci-` prefix, so an instance can never be named onto a namespace the cluster itself
# owns (`monitoring`, `cert-manager`, …).
#
# 🔴 IT IS NOT helm_namespace ABOVE, WHICH IS STILL `default`. The Helm release RECORD
# lives there and always has; the instance's own objects live here. The two were never the
# same namespace and the prefix does not change that.
#
# 🔴 AND THE ID KEEPS ITS OTHER JOBS: the relational database and login name, the
# `dc-<id>` Helm release name, the stem of the `dci-<id>-…` Secret names,
# ~/.devicechain/instances/<id>. Only a NAMESPACE comes through here.
instance_namespace() { printf '%s' "dci-$instance"; }

# superuser_password prints the password the instance's superuser was SEEDED with, for
# apiprobe to sign in as it. It returns non-zero rather than calling `fail`, because it
# runs inside a command substitution, where `fail` would exit only the subshell.
#
# 🔴 IT IS DECIDED BY WHICH RELEASE SEEDED THE IDENTITY TABLE, NEVER BY WHETHER A SECRET
# EXISTS. The table is seeded once, by the BASELINE, and an upgrade never reseeds it. A
# baseline whose user-management defaulted its seed password to the literal every
# release before generated passwords published seeded exactly that; a later baseline's
# dcctl generated one and kept it in the instance's Secret. The baseline's own source
# says which, so this reads the source. Keying on the Secret instead would be wrong the
# moment anything wrote one after the seed — the Secret would exist and name a password
# the superuser was never given.
#
# The literal branch retires itself: once no baseline carries that default, the grep
# never matches and the branch is never taken.
superuser_password() {
  local cfg="$baseline_src/backend/services/user-management/config/configuration.go" pw
  [[ -f "$cfg" ]] || { echo "no baseline source at $cfg to say how the superuser was seeded" >&2; return 1; }
  if grep -qF 'c.Auth.SuperuserPassword = "devicechain"' "$cfg"; then
    printf '%s' devicechain
    return 0
  fi
  pw="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get secret "dci-${instance}-superuser" \
    -o jsonpath='{.data.password}' 2>/dev/null | base64 -d)" || true
  [[ -n "$pw" ]] || {
    echo "the baseline generates the superuser's password, and Secret $(instance_namespace)/dci-${instance}-superuser does not hold one" >&2
    return 1
  }
  printf '%s' "$pw"
}

# The ingress the drill reaches the platform on. `--compact` implies plain HTTP
# (whether the baseline takes it on `install` or, before that command existed, on
# `bootstrap` — see cmd_up),
# and the kind config maps the ingress onto 18081 — high enough that a local
# cluster's own 80/443 and the DR rig's 18080/18443 are both left alone.
api_server="${DC_UPGRADE_HOST:-localhost}:18081"
api_scheme="http"

# 🔴 PINNED BY DIGEST, and the tag is kept beside it only so a reader can see the
# version. `registry:3` is not a version — it is a name Docker Hub can repoint, so
# an unpinned tag is a third-party dependency that moves under a release with no
# commit here to show for it. It is also the one image in the release path pulled
# anonymously from Docker Hub, which is subject to that registry's rate limits and
# to its bad days: a `500 Internal Server Error` on this exact pull failed the
# drill during the v0.15.0 stable tag, and because every publish job depends on the
# drill, the whole release stopped.
#
# The digest does not make Docker Hub reachable — nothing here can — but it makes
# the drill reproducible, makes an upstream repush a diff rather than a silent
# behaviour change, and lets a cache satisfy the pull by content.
#
# shellcheck source=hack/lib/rig-registry.sh
source "$repo_root/hack/lib/rig-registry.sh"

# The registry the release pipeline publishes to. Read as a constant here rather
# than pulled from the chart: this is the registry an OPERATOR pulls from, and the
# rig asserting against the chart's current default would happily follow the chart
# somewhere else and still call the result a published-image drill.
published_registry="ghcr.io/devicechain-io"

# WHICH IMAGES THE UPGRADE HALF MOVES TO. Not a preference — the two modes answer
# different questions and only one of them is the release's claim.
#
#   build (default) — ko/docker-build the working tree into the local registry.
#                     Skew-free: chart, images and this script are one commit.
#                     The right mode for a developer testing an unreleased change.
#   pull            — upgrade to an ALREADY-PUBLISHED tag in ghcr. This is the
#                     release path, and it is the only mode that exercises the
#                     artifact an operator actually installs. A source build of
#                     the same commit is not the same bytes, was not produced by
#                     the release pipeline, and has never been pushed anywhere —
#                     so a green build-path drill says nothing about whether the
#                     images on ghcr can be upgraded onto.
#
# 🔴 THE BUILD PATH'S PER-RUN TAG IS LOAD-BEARING, AND THE PULL PATH IS EXEMPT FOR
# A REASON RATHER THAN BY OVERSIGHT. A reused tag lets the kubelet satisfy the new
# image reference from a layer it already holds: the workloads roll, report Ready,
# and run the PREVIOUS build — an upgrade drill that silently upgrades to the same
# code and passes every check it has. A tag that has never existed cannot be served
# from cache. The pull path needs no such defence: the node pulled $baseline_tag
# and is being asked for a DIFFERENT published tag, which no cached layer answers.
upgrade_images="${DC_UPGRADE_IMAGES:-build}"
upgrade_tag="${DC_UPGRADE_TAG:-}"
bulkroll="${DC_UPGRADE_RIG_BULKROLL:-${DC_UPGRADE_CANDIDATE:-0}}"
case "$bulkroll" in
0 | 1) ;;
*) echo "DC_UPGRADE_RIG_BULKROLL must be 0 or 1" >&2; exit 2 ;;
esac
# N02, the unknown-writer control: on a v1.18 to v2.0 candidate drill, leave the bulk-change roll's baseline copy
# running into `dcctl upgrade`, which must refuse to stop the instance. The run ends there (exit 3), never as a pass.
drain_control="${DC_UPGRADE_RIG_DRAIN_CONTROL:-0}"
case "$drain_control" in
0 | 1) ;;
*) echo "DC_UPGRADE_RIG_DRAIN_CONTROL must be 0 or 1" >&2; exit 2 ;;
esac

work="${DC_UPGRADE_WORK:-$HOME/.devicechain-upgrade-rig}"
baseline_src="$work/src"
release_target_cli=0
# Every phase is a separate process. Select both paths before dispatch,
# including for phases that call the CLI without first building it.
select_drill_clis() {
  release_target_cli=0
  case "${DC_UPGRADE_CANDIDATE:-0}" in
  1)
    [[ "$upgrade_images" == pull && "$upgrade_tag" =~ ^v2\.0\.0-rc\.(0|[1-9][0-9]*)$ &&
       "$baseline_tag" =~ ^v1\.18\.(0|[1-9][0-9]*)$ && "${DC_UPGRADE_ALLOW_SKIPPED_MINOR:-0}" == 0 ]] ||
      fail "the candidate requires a supported v1.18 bridge and a v2 RC in pull mode"
    baseline_dcctl="${DC_BASELINE_CLI:-}"
    target_dcctl="${DC_TARGET_CLI:-}"
    [[ -f "$baseline_dcctl" && -x "$baseline_dcctl" && -f "$target_dcctl" && -x "$target_dcctl" &&
       ! "$baseline_dcctl" -ef "$target_dcctl" ]] || fail "both verified dcctl binaries are required"
    [[ -z "${DC_V118_TARGET_DCCTL:-}" ]] || fail "unexpected v1.18 CLI with the v2 candidate pair"
    release_target_cli=1
    ;;
  0)
    [[ -z "${DC_BASELINE_CLI:-}${DC_TARGET_CLI:-}" ]] || fail "unexpected partial candidate handoff"
    goexe="$(go env GOEXE)"
    baseline_dcctl="$baseline_src/backend/cli/build/dcctl$goexe"
    target_dcctl="$repo_root/backend/cli/build/dcctl$goexe"
    if [[ -n "${DC_V118_TARGET_DCCTL:-}" ]]; then
      resolve_baseline_tag
      [[ "$upgrade_images" == pull && "$baseline_tag" == v1.17.0 &&
         "$upgrade_tag" =~ ^v1\.18\.0-rc\.(0|[1-9][0-9]*)$ &&
         "$DC_V118_TARGET_DCCTL" == /* && -f "$DC_V118_TARGET_DCCTL" && -x "$DC_V118_TARGET_DCCTL" ]] ||
        fail "DC_V118_TARGET_DCCTL requires an absolute executable path for the v1.18 pull rehearsal"
      local stamped
      stamped="$("$DC_V118_TARGET_DCCTL" version --short)" || fail "cannot read the release dcctl version"
      [[ "${stamped#v}" == "${upgrade_tag#v}" ]] || fail "stamped dcctl version disagrees with $upgrade_tag"
      stamped="$("$DC_V118_TARGET_DCCTL" version)" || fail "cannot read the release dcctl manifest"
      grep -Eq '^[[:space:]]*manifest:[[:space:]]+sha256:[[:xdigit:]]{64}[[:space:]]' <<<"$stamped" ||
        fail "the v1.18 dcctl needs a release manifest stamp"
      target_dcctl="$DC_V118_TARGET_DCCTL"
      release_target_cli=1
    fi
    ;;
  *) fail "invalid candidate mode" ;;
  esac
}
# shadow_roll_pair: the published pairs a SHADOW intent is carried across.
shadow_roll_pair() {
  [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 ]] || {
    resolve_baseline_tag
    [[ "$upgrade_images" == pull && "$baseline_tag" =~ ^v2\.0\.(0|[1-9][0-9]*)$ &&
       "$upgrade_tag" =~ ^v2\.1\.0-rc\.(0|[1-9][0-9]*)$ ]]
  }
}
apiprobe="$work/bin/apiprobe"
receipt="$work/receipt.json"
sweep_receipt="$work/receipt-coverage.json"
pf_log="$work/port-forward.log"

# ---------------------------------------------------------------------------
# a stub identity provider, for the single sign-on connection
# ---------------------------------------------------------------------------
# apiprobe seeds a single sign-on connection (`--idp-issuer`), and creating one makes the
# INSTANCE fetch the provider's discovery document: over https, through its egress guard,
# against the system's trusted roots. A drill with no provider cannot create one, and the
# two tables that hang off a connection then stay empty — which is how they came to be
# exempt from the table sweep, with a note that the drill "runs without external network".
#
# It does not need the external network. A stub provider inside the cluster, a CA the
# instance's user-management is made to trust, and an egress allowance for the stub's
# address are enough; hack/lib/sso-stub-idp.sh builds all three and says plainly what
# production offers instead (nothing: a private CA cannot be trusted there, and nothing is
# weakened for this rig). The same file is the SSO rig's.
#
# 🔴 THE EDITS ARE TO THIS RIG'S CLUSTER AND ARE APPLIED WHERE THE CONNECTION IS CREATED.
# Right after an upgrade for the sweep tenant, where the instance is already running the
# code under test; before the baseline seed only when the baseline can create a connection
# at all (idp_baseline_supported). An upgrade reverts them, which is why they are never
# applied early "to be safe".
rig_tmp="$work/idp-stub"
# shellcheck disable=SC2034 # the library reads these three (shellcheck does not follow it)
namespace="$(instance_namespace)"
# shellcheck disable=SC2034
sso_stub_redirect_uri="https://stub.invalid/unused" # no sign-in is ever driven here
# shellcheck disable=SC2034
sso_stub_ca_configmap="upgrade-rig-idp-ca"
# The CA is MOUNTED here rather than carried by the connection: the seed creates the
# connection against the baseline, and a baseline older than per-connection trust (v0.20.0
# and before) has no caBundle field to carry it in.
# shellcheck disable=SC2034
sso_stub_mount_ca=true
# The caller contract of the library, in order: the stub's helpers need k, say, note and
# fail (all defined above or below this block, and only CALLED later).
k() { kubectl --context "$kube_context" "$@"; }
# shellcheck source=lib/sso-stub-idp.sh
. "$repo_root/hack/lib/sso-stub-idp.sh"
# shellcheck source=lib/instance-storage-receipt.sh
. "$repo_root/hack/lib/instance-storage-receipt.sh"

# idp_baseline_supported succeeds when a seed against the baseline's tree will write the
# single sign-on connection, i.e. when the baseline serves the admin operations to create
# one. apiprobe answers it from the SAME schema check the seed makes, so this cannot
# disagree with what the seed then does. An answer that is neither word is a failure of
# the instrument, never "no".
idp_baseline_supported() {
  local answer
  answer="$("$apiprobe" ssobaseline --baseline-schemas "$baseline_src/backend/services")" ||
    fail "apiprobe could not say whether $baseline_tag can create a single sign-on connection"
  case "$answer" in
    supported) return 0 ;;
    unsupported:*)
      note "$baseline_tag cannot create a single sign-on connection (${answer#unsupported: }); the seed skips it by name"
      return 1
      ;;
    *) fail "apiprobe ssobaseline answered '$answer', which is neither 'supported' nor 'unsupported: <reason>'" ;;
  esac
}

# signer_baseline_supported succeeds when a seed against the baseline's tree SIGNS the
# artifact it assigns, i.e. when the baseline serves the signer registry. Then the seed's
# update-assignment runs on the instance exactly as installed, and the rig makes no
# allow_unverified_artifacts edit. apiprobe answers from the SAME plan the seed makes, so this
# cannot disagree with what the seed then does. An answer that is neither word is a failure
# of the instrument, never "no".
signer_baseline_supported() {
  local answer
  answer="$("$apiprobe" signerbaseline --baseline-schemas "$baseline_src/backend/services")" ||
    fail "apiprobe could not say whether a seed against $baseline_tag signs the artifact it assigns"
  case "$answer" in
    supported) return 0 ;;
    unsupported:*)
      note "a seed against $baseline_tag cannot sign the artifact it assigns (${answer#unsupported: })"
      return 1
      ;;
    *) fail "apiprobe signerbaseline answered '$answer', which is neither 'supported' nor 'unsupported: <reason>'" ;;
  esac
}

# idp_stub_up stands the stub provider up and lets the instance's user-management reach
# and trust it. Idempotent: the certificate is minted once per run, the manifests apply
# over themselves, and the patches converge.
idp_stub_up() {
  mkdir -p "$rig_tmp"
  chmod 700 "$rig_tmp"
  sso_stub_install_dex
  sso_stub_trust_and_egress
}

# What the Dex client is told, and what the seed is told about it. The issuer is the
# stub's in-cluster address, which only the INSTANCE resolves (apiprobe never connects to it).
idp_seed_args() {
  # shellcheck disable=SC2154 # defined by the sourced library
  printf '%s\n' --idp-issuer "$dex_issuer" --idp-client-id "$dex_client"
}

# What the upgrade moved TO — registry on line 1, tag on line 2. Written by
# `upgrade` and read by `operator`, so the operator check measures against the
# version this run actually deployed rather than against one it assumes.
target_file="$work/upgrade-target"
# WHICH DRILL ACTUALLY RAN — `<mode> <baseline>`, written by the phase that IS the
# drill and read by `ranwhat`.
#
# 🔴 IT EXISTS BECAUSE THE FAILURE THIS SPLIT INTRODUCES IS A GATE THAT RUNS NEITHER
# DRILL AND REPORTS GREEN. Two conditional paths means two conditions, and two
# conditions that are both false is a job whose every expensive step was skipped and
# whose result is success. Asking afterwards "which one ran" is the only question that
# distinguishes that from a drill.
#
# 🔴 AND A STALE MARKER READS EXACTLY LIKE A FRESH ONE, so `up` removes it before it
# installs anything. $work survives between runs on a developer's box on purpose
# (the extracted baseline tree is expensive), which is precisely how a marker from
# last week would certify today's run.
ran_file="$work/drill-ran"
# What the instance's broker and event store carried BEFORE the upgrade (the NATS memory
# limit, the event store's wal_compression), and the objects its namespace held. Written
# by `upgrade` before it moves anything, read by `infra`.
infra_before_file="$work/infra-before"
infra_inventory_before="$work/infra-inventory-before"

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
note() { printf '\033[0;37m    %s\033[0m\n' "$*"; }
# The exit code that means THE OPERATOR-SKEW FINDING and nothing else.
#
# 🔴 A drill whose every failure is `exit 1` makes a KNOWN, NAMED finding
# indistinguishable from a rig that could not run — and a workflow reading it then
# has to parse prose to tell "the release has a defect" from "the runner was out
# of disk". This drill has already been bitten once by the same shape in the other
# direction: an INCONCLUSIVE result was announced as data loss because every
# non-zero code shared one headline.
#
# 🔴 AND IT MUST NOT COLLIDE WITH apiprobe'"'"'S TAXONOMY, which this rig imports,
# prints and reasons about in the same log. The first spelling of this constant was
# 3 — which is apiprobe'"'"'s MISMATCH — so one run printed "verify exited 3, exactly
# as required" (a negative control HOLDING) five lines above the rig itself exiting
# 3 to mean something entirely different. Both were correct and the pair was
# unreadable. 20 sits clear of apiprobe'"'"'s range and below the shell'"'"'s own reserved
# codes (126+), and `selftest` asserts the separation against apiprobe'"'"'s source
# rather than trusting this comment to stay true.
exit_operator_skew=20

fail_code() {
  local code="$1"
  shift
  printf '\n\033[1;31mFAIL: %s\033[0m\n' "$*" >&2
  exit "$code"
}

fail() { fail_code 1 "$@"; }
# warn says something went wrong WITHOUT exiting — for the few steps (see cmd_down)
# where stopping would strand more than carrying on does.
warn() { printf '\n\033[1;33mWARN: %s\033[0m\n' "$*" >&2; }

# CONTROLS NOT RUN ARE RECORDED, NOT JUST NOTED. Some controls need a baseline older than the one this
# run uses (a release with no save doors, one from before the writer protocol). Skipping them is correct;
# a closing line that still reads "each check was shown to fail" over them is not. Each skip is recorded
# here by name and reason, and the closing line of `all` names every one, so a green run says exactly
# which controls it did NOT demonstrate on this baseline.
controls_not_run_file() { printf '%s/controls-not-run' "$work"; }
# control_not_run <id> <reason>: record (and say) that the control <id> was not run on this baseline.
control_not_run() {
  # `|| fail`, not errexit: callers use this inside conditions (attr_phase_skips is the left of `&&`),
  # where a failed write would otherwise pass silently and the closing line would omit the skip.
  mkdir -p "$work" || fail "cannot record that control $1 did not run: $work"
  printf '%s|%s\n' "$1" "$2" >>"$(controls_not_run_file)" || fail "cannot record that control $1 did not run"
  warn "CONTROL NOT RUN ON THIS BASELINE: $1 ($2)"
}
# controls_not_run_summary <file>: the recorded skips, one '  - id: reason' line each (first record of an
# id wins), or nothing. Pure on its input, so the self-test can feed it.
controls_not_run_summary() {
  [[ -s "${1:-}" ]] || return 0
  awk -F'|' 'NF >= 2 && !seen[$1]++ { printf "  - %s: %s\n", $1, $2 }' "$1"
}
# drill_complete_banner <baseline> <controls-not-run file>: the closing line of `all`, naming every control
# this run did not demonstrate. Pure on its inputs.
drill_complete_banner() {
  local s
  s="$(controls_not_run_summary "${2:-}")"
  printf '%s' "UPGRADE DRILL COMPLETE — data survived, the operator is in step, and the broker and event store carry this release's settings."
  [[ -z "$s" ]] || printf '\n\nCONTROLS NOT RUN ON THIS BASELINE (%s), so NOT demonstrated by this run:\n%s' "${1:-}" "$s"
}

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

need() { command -v "$1" >/dev/null 2>&1 || fail "$1 is required but not on PATH"; }
# ko_required — will this run shell out to a builder?
#
# 🔴 ko IS A BUILD-PATH TOOL, and demanding it unconditionally is not merely strict,
# it is WRONG. The pull path builds no image at all: the baseline installs published
# images and the upgrade moves to another published tag. A gate that skips installing
# ko because it does not need it, and is then refused by the tool list for not having
# it, fails on the one path a release actually runs. Measured, not imagined — that is
# exactly how the first pull-path run died, three seconds in.
#
# A predicate rather than a condition inlined in need_all, so `selftest` can ask the
# question without a cluster, a builder, or a doctored PATH. ⚠️ It is the RULE that
# is covered, not need_all's wiring to it — a mutation that stops need_all calling
# this at all survives the self-test, and only a run on a machine without ko would
# see it.
ko_required() { [[ "$upgrade_images" == build && "${DC_UPGRADE_EXTERNAL_TARGET:-0}" != 1 ]]; }

need_all() {
  # The baseline is resolved here rather than at load time, and `down` is the reason:
  # it is the one command that needs no baseline and the one you most want to work on
  # a repository that cannot answer. Resolving in the dispatch would make a shallow
  # clone unable to clean up after itself.
  resolve_baseline_tag

  # Every tool, checked BEFORE anything is provisioned. A missing binary
  # discovered twenty minutes into a bring-up is the posture this script rejects
  # everywhere else.
  for t in kind kubectl docker helm git curl go jq; do need "$t"; done
  ko_required && need ko
  command -v tofu >/dev/null 2>&1 || command -v terraform >/dev/null 2>&1 ||
    fail "one of tofu or terraform is required but neither is on PATH"
}

# validate_upgrade_mode checks the image-source choice BEFORE anything is
# provisioned, for the same reason need_all does: `all` spends forty minutes in
# `up` before it ever reaches `upgrade`, and discovering there that the run was
# told to pull a tag nobody named is forty minutes spent proving nothing.
validate_upgrade_mode() {
  case "$upgrade_images" in
  build) ;;
  pull)
    [[ -n "$upgrade_tag" ]] || fail "DC_UPGRADE_IMAGES=pull needs DC_UPGRADE_TAG — the published
tag to upgrade TO. Without it there is nothing to pull and no way to guess: the
working tree's VERSION file names a tag that was never published."

    # 🔴 Upgrading a release to ITSELF is not a drill, and it is the shape a
    # release pipeline reaches by accident: derive the baseline wrong by one step
    # and every check passes, having deployed the images that were already
    # running. helm would report a successful no-op upgrade and the probe would
    # read back rows nothing had touched.
    [[ "$upgrade_tag" != "$baseline_tag" ]] || fail "the baseline and the upgrade target are both
$baseline_tag. Upgrading a release to itself deploys the images already running,
so every check here would pass without an upgrade having happened. Set
DC_BASELINE_TAG to the release being upgraded FROM."

    # 🔴 THE CHART AND THE IMAGES HAVE TO BE THE SAME RELEASE. This is the target
    # half of the rule the baseline half already follows — the baseline is installed
    # by its OWN dcctl, carrying its OWN chart, for exactly this reason.
    #
    # The upgrade below runs the WORKING TREE's dcctl, which carries the working
    # tree's chart embedded in it. Point that at some other release's images and the
    # new chart renders instance config those older binaries have never seen; typed
    # configuration is fail-closed, so they reject it and crash-loop. That is not an
    # upgrade — it is a combination no operator has ever run, failing for a reason
    # that has nothing to do with the release.
    #
    # 🔴 THE CHART STILL HAS TO BE COMPARED FROM THE TREE, THOUGH DCCTL NOW CARRIES
    # IT. The chart is no longer read off disk at upgrade time, so it is tempting to
    # think the tree comparison stopped applying. It did not: `build_target_dcctl`
    # builds from this tree, so the embedded chart IS the tree's chart, and the
    # mismatch this guard refuses is reachable by exactly the same route.
    #
    # MEASURED, not theorised: a run pairing HEAD's chart with v0.11.0's images spent
    # the full 20-minute rollout wait before dying on a crash-looping
    # device-management. Twenty minutes to learn what a tree hash answers instantly.
    #
    # 🔴 An unreachable tag is REFUSED, not skipped. Waving the comparison through
    # when the tag is unknown fails OPEN in exactly the case the guard can reason
    # about least, and makes "checked and agreed" indistinguishable from "could not
    # look". The release pipeline always has the tag — it checks the tag out.
    git -C "$repo_root" rev-parse --verify "$upgrade_tag^{commit}" >/dev/null 2>&1 ||
      fail "$upgrade_tag is not a tag in this repository, so this rig cannot check that the
chart it is about to deploy belongs to the same release as the images. Fetch the tag
(the release pipeline checks it out), or drill the build path instead."

    # The release CLI supplies its own embedded chart. The checkout comparison
    # below guards the CLI built from this checkout.
    [[ "$release_target_cli" != 1 ]] || return 0

    # Compared as the CHART's tree, not as the commit. A commit test would refuse a
    # branch that has not touched the chart at all, whose deployment of it is
    # byte-for-byte what the release ships — a legitimate drill, and the only way
    # this path gets exercised outside a tag checkout.
    # 🔴 --verify, and it is not decoration. Bare `git rev-parse <rev>:<path>` on a
    # path the tree does not contain does NOT fail — it ECHOES ITS ARGUMENT BACK, so
    # `there` comes out as the literal string "sometag:deploy/helm/devicechain",
    # non-empty, and the emptiness check below can never fire. A tag carrying no
    # chart at all was then reported as "the chart and the images are different
    # releases", which sends a reader looking for a version mismatch that does not
    # exist. Found by the self-test case written to cover exactly this.
    local here there
    here="$(git -C "$repo_root" rev-parse --verify -q "HEAD:deploy/helm/devicechain" 2>/dev/null || true)"
    there="$(git -C "$repo_root" rev-parse --verify -q "$upgrade_tag:deploy/helm/devicechain" 2>/dev/null || true)"
    [[ -n "$here" && -n "$there" ]] ||
      fail "could not read the chart tree for HEAD and/or $upgrade_tag, so this rig cannot
check that they agree. It refuses rather than guesses: the combination it guards against
fails twenty minutes later, as a rollout timeout that reads like a platform defect."
    [[ "$here" == "$there" ]] || fail "the chart and the images are different releases.
  chart at HEAD:          $here
  chart at $upgrade_tag:  $there
This upgrade would deploy the working tree's chart around $upgrade_tag's binaries. The new
chart renders instance config those binaries have never seen, their typed config is
fail-closed, and they crash-loop — a combination no operator has ever run, failing for a
reason that has nothing to do with the release. Check out $upgrade_tag (which is what the
release pipeline does), or drill the build path instead."
    ;;
  *) fail "DC_UPGRADE_IMAGES must be 'build' or 'pull'; got '$upgrade_images'" ;;
  esac
}

# 🔴 NO CREDENTIAL REACHES THE DISK IN THIS RIG ANY MORE, AND THAT IS A PROPERTY
# TO KEEP RATHER THAN A CLEANUP TO MAINTAIN. The two-step procedure wrote the
# release's values — the instance root key among them — to $work/values.yaml for
# the seconds between `helm get values` and `helm upgrade`, and needed an EXIT
# trap so that a run dying mid-upgrade did not leave a root key in a home
# directory for a year. `dcctl upgrade` reads what it needs from the cluster and
# writes none of it out, so the file, its umask, and the trap are all gone. Do not
# reintroduce a values file here without reintroducing the trap with it.

# ---------------------------------------------------------------------------
# building
# ---------------------------------------------------------------------------

# load_exit_codes imports apiprobe's exit-code taxonomy rather than repeating it.
#
# The codes are the interface between the tool and this script, and an interface
# written out as bare literals in shell is not one: renumbering exitMissing in Go
# would leave every Go test green, every build clean, and this script's negative
# controls reporting INCONCLUSIVE forever — which reads as an environment problem
# rather than as a rig that has stopped checking anything.
load_exit_codes() {
  local defs
  defs="$("$apiprobe" codes)" || fail "apiprobe could not report its exit codes"
  eval "$defs"
  # 🔴 Every code this script NAMES, checked. The first two are compared against
  # in cmd_control, and an unset one expands to the empty string — which no exit
  # code ever equals, so every branch would fall through to INCONCLUSIVE, silently
  # and forever. SETUP and DENIED are branched on in cmd_verify the same way. The
  # rest are only printed, but a diagnosis that reads
  # "exit  means the schema moved" is a rig quietly telling an operator nothing at
  # the exact moment they most need it to be precise.
  local code var
  for code in MISSING MISMATCH SHAPE SETUP UNREADABLE COVERAGE DENIED; do
    var="APIPROBE_EXIT_$code"
    [[ -n "${!var:-}" ]] ||
      fail "apiprobe reported no $code exit code; this rig names it and cannot run without it"
  done
}

build_apiprobe() {
  say "building apiprobe from the working tree"
  mkdir -p "$work/bin"
  (cd "$repo_root/backend/tools/apiprobe" && go build -o "$apiprobe" .)
  [[ -x "$apiprobe" ]] || fail "apiprobe was not built at $apiprobe"
}

# extract_baseline lays the baseline release's source tree out under $work.
#
# `git archive` and not `git worktree add`: a worktree writes into the shared .git
# of a repository this checkout may not be the only user of, and a rig killed
# halfway would leave an entry behind for someone else to find. An archive is a
# plain directory that `down` can delete.
#
# It is not a git repository, so the CLI makefile's `git describe` and
# `git status` calls print a "not a git repository" line and fall back to their
# unknown values. That is cosmetic — the only stamped value this rig depends on is
# the image version, and that is passed explicitly for the reason in the header.
extract_baseline() {
  if [[ -f "$baseline_src/VERSION" ]]; then
    say "reusing the extracted $baseline_tag tree at $baseline_src"
    return
  fi
  git -C "$repo_root" rev-parse --verify "$baseline_tag^{commit}" >/dev/null 2>&1 ||
    fail "$baseline_tag is not a tag in this repository; nothing to upgrade FROM"
  say "extracting $baseline_tag to $baseline_src"
  mkdir -p "$baseline_src"
  git -C "$repo_root" archive --format=tar "$baseline_tag" | tar -x -C "$baseline_src"
  [[ -f "$baseline_src/backend/cli/Makefile" ]] ||
    fail "the extracted $baseline_tag tree has no backend/cli; this rig cannot build its dcctl"
  if [[ "${DC_UPGRADE_CANDIDATE:-0}" == 0 ]]; then repoint_baseline_chart_source; fi
}

# repoint_baseline_chart_source rewrites the CloudNativePG chart source in the
# EXTRACTED BASELINE to the OCI registry, because every release up to and including
# v0.13.0 fetches it over http from a domain that no longer resolves.
#
# 🔴 WHY THIS IS NOT CHEATING, AND WHERE THE LINE IS. The drill exists to ask "does
# an existing instance's DATA survive this release?". It cannot ask that if the
# baseline will not install at all -- and on 2026-09-02 it would not: upstream
# pointed cloudnative-pg.github.io/charts at a 301 to cloudnative-pg.io, then that
# domain began answering SERVFAIL, resolver-dependent and intermittent. The release
# run for v0.14.0-rc.1 died here, in `tofu apply` on the BASELINE, with a DNS
# timeout -- nothing to do with the release under test. Patching the chart SOURCE
# leaves every byte of the baseline's schema, models, API and chart untouched, so
# the question the drill asks is unchanged; refusing to patch it just means the
# drill reports an upstream outage as a failure of this release.
#
# This workaround only applies on the ordinary path, where the baseline is
# BUILT FROM SOURCE by build_baseline_dcctl, not downloaded as the released binary.
# Byte-identity with the shipped artifact was never a property of this drill, so
# this changes the kind of edit, not the kind of thing being tested. (Contrast
# `build: false` on the RELEASE path, which is load-bearing precisely because there
# the images must be the published ones.)
#
# Self-limiting by construction: it rewrites only the dead URL, so a baseline of
# v0.14.0 or later -- which already uses OCI -- matches nothing and is left alone.
# That is why finding no occurrences is reported and NOT a failure.
repoint_baseline_chart_source() {
  local dead="https://cloudnative-pg.github.io/charts"
  local live="oci://ghcr.io/cloudnative-pg/charts"

  # 🔴 SCOPED TO deploy/, WHICH IS THE ONLY PART THAT RUNS. dcctl embeds the
  # OpenTofu root from there; the baseline's hack/ scripts are never executed by
  # this drill, so rewriting them would change nothing and claim something.
  #
  # It also stops the function editing ITSELF. A whole-tree scan matches
  # hack/upgrade-rig.sh, because the retired URL appears in this very function as a
  # string literal -- so on a v0.14.0+ baseline, where there is genuinely nothing to
  # do, it reported "1 file repointed" and rewrote `dead` to equal `live` in the
  # extracted copy. Harmless (that copy never runs) but it is a false report, and a
  # false report is what this rig exists not to produce.
  local scope="$baseline_src/deploy"
  [[ -d "$scope" ]] ||
    fail "the extracted $baseline_tag tree has no deploy/; dcctl embeds its OpenTofu from there"

  local -a hits
  mapfile -t hits < <(grep -rl -- "$dead" "$scope" 2>/dev/null || true)

  if [[ ${#hits[@]} -eq 0 ]]; then
    note "$baseline_tag does not reference the retired chart host; nothing to repoint"
    return
  fi

  say "repointing $baseline_tag's CNPG chart source to $live (${#hits[@]} file(s))"
  local f
  for f in "${hits[@]}"; do
    sed -i "s|$dead|$live|g" "$f"
    note "  ${f#"$baseline_src"/}"
  done

  # 🔴 A sed that matched nothing exits 0. Re-read the tree and prove the string is
  # gone, or the drill proceeds to fail exactly as it did before with a rig that
  # claims it fixed something.
  #
  # 🔴🔴 THE CHECK ITSELF MUST NOT BE THE THING THAT KILLS THE RIG. `grep -rq` exits
  # 1 when it finds NOTHING, which here is the SUCCESS case -- so under
  # `set -euo pipefail` a bare `grep` (or `grep | wc -l`, where pipefail propagates
  # the same 1) aborts the run at the exact moment the repointing worked. That is
  # not hypothetical: it is what this function did on its first CI run, exiting 1 one
  # second after correctly rewriting both files. The status is consumed by the `if`
  # so a "not found" result reaches the code that wants it rather than `set -e`.
  if grep -rq -- "$dead" "$scope" 2>/dev/null; then
    local -a left
    mapfile -t left < <(grep -rl -- "$dead" "$scope" 2>/dev/null || true)
    fail "repointing left ${#left[@]} file(s) still naming $dead (${left[*]}); the drill would fail on an upstream outage rather than on this release"
  fi
}

build_baseline_dcctl() {
  if [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 ]]; then
    [[ -x "$baseline_dcctl" ]] || fail "verified baseline CLI disappeared"
    return
  fi
  say "building $baseline_tag's own dcctl (its chart, not the working tree's)"
  if [[ "${GITHUB_ACTIONS:-}" == true ]]; then
    (cd "$baseline_src/backend/cli" && "$repo_root/hack/go-mod-download.sh" --retry -- go list -deps ./... >/dev/null)
  fi
  make -C "$baseline_src/backend/cli" build >/dev/null
  # A baseline tag cut before the Makefile added the platform suffix builds a bare "dcctl".
  [[ -x "$baseline_dcctl" || -z "$goexe" ]] || baseline_dcctl="${baseline_dcctl%"$goexe"}"
  [[ -x "$baseline_dcctl" ]] || fail "the $baseline_tag dcctl was not built at $baseline_dcctl"
  note "$("$baseline_dcctl" version | sed -n 1p)"
}

# build_target_dcctl builds the dcctl the upgrade is moving TO, which is the one
# that carries `dcctl upgrade`.
#
# 🔴 IT MUST BE THE TARGET'S dcctl AND NOT THE BASELINE'S, for a reason that has
# nothing to do with the verb existing. `dcctl upgrade` renders the operator
# overlay EMBEDDED IN THE BINARY — CRDs, RBAC and the controller — so the binary
# is the source of those manifests, not just the thing that applies them.
# Upgrading with the baseline's dcctl would move the image tag while re-applying
# the OLD overlay, which is a subtler version of the defect this whole check
# exists to catch: an operator that looks upgraded and a CRD set that is not.
#
build_target_dcctl() {
  if [[ "$release_target_cli" == 1 ]]; then
    [[ -x "$target_dcctl" ]] || fail "verified target CLI disappeared"
    return
  fi
  say "building the working tree's dcctl (it carries \`dcctl upgrade\`)"
  make -C "$repo_root/backend/cli" build >/dev/null
  [[ -x "$target_dcctl" ]] || fail "the working tree's dcctl was not built at $target_dcctl"
  note "$("$target_dcctl" version | sed -n 1p)"
}

# pin_baseline_charts gives the BASELINE install the third-party chart versions the
# working tree pins, for any chart the baseline itself leaves unpinned.
#
# 🔴 WITHOUT THIS THE DRILL IS NOT REPRODUCIBLE, AND IT FAILS IN A WAY THAT NAMES
# NOTHING. v0.11.0 declares nats, ingress-nginx and cert-manager as `default = ""`
# — "empty installs latest" — and its module renders that as
# `version = var.chart_version != "" ? var.chart_version : null`. A null version is
# UNKNOWN at plan time and resolved from the chart repository during apply, so a
# repo hiccup surfaces as the helm provider's:
#
#   Provider produced inconsistent final plan ... .version: was known, but now unknown
#
# which mentions neither the chart nor the network. It cost this rig one full run:
# the first attempt installed cleanly and the second died there, same commit, same
# cluster config, twenty minutes apart. hack/check-chart-pins.sh is the gate that
# stops this at HEAD, and the pins it enforces are what this function reads — but a
# gate on the working tree cannot reach backwards into a release that already
# shipped, and the rig installs that release's own OpenTofu on purpose.
#
# Only the UNPINNED charts are overridden. A chart the baseline pins deliberately
# keeps its own value, because changing it would silently alter what the drill
# installs; the ones changed here had no value to alter. The side effect is
# desirable in its own right: the upgrade then moves the platform's images without
# moving any third-party chart underneath them, which is the variable this drill
# exists to isolate.
#
# TF_VAR_* is honoured because dcctl passes no `-var` for these (see infraVars) —
# an explicit -var would outrank the environment.
# root_vars_files <tree> -- every OpenTofu ROOT's variables.tf inside a checkout,
# whichever layout that checkout uses.
#
# 🔴 THIS FUNCTION EXISTS BECAUSE THE RIG READS TWO TREES AT DIFFERENT AGES. The
# working tree is HEAD; $baseline_src is an extracted RELEASE TAG, and a baseline
# old enough predates the split of deploy/opentofu into per-root directories. One
# hardcoded path is therefore wrong for one of them no matter which path is chosen,
# and it stays wrong until every supported baseline is newer than the move.
#
# 🔴 AND A MISSING FILE MUST NOT BE SILENT. tofu_default on a path that does not
# exist prints nothing, and nothing is exactly what "the baseline pins no default
# for this chart" looks like to the caller — which takes the branch that EXPORTS
# HEAD's pin over it. An unreadable baseline would then install a chart version
# that baseline never shipped, and the drill would be measuring an upgrade from
# something that was never released. An absence read as an answer, in the one
# direction that quietly corrupts the experiment.
#
# 🔴 AND IT PRINTS EVERY ROOT'S FILE, NOT THE FIRST ONE THAT EXISTS. The roots split
# again after the per-root move: the cluster prerequisites — ingress-nginx,
# cert-manager, the CloudNativePG operator — took their chart pins into
# deploy/opentofu/cluster, and those are three of the pins this rig reads. A function
# returning only the instance root would answer "no default" for each of them, which
# takes the branch that EXPORTS HEAD's pin over the baseline's — installing a chart
# version the baseline never shipped, and measuring an upgrade from something that
# was never released.
#
# Roots are discovered structurally rather than listed, for the same reason
# hack/tofu-roots.sh exists: any directory under deploy/opentofu holding a .tf file
# with no `modules` segment. It is restated here rather than shelling out to that
# script because this function also reads an EXTRACTED BASELINE, whose own copy of
# hack/ is whatever that release shipped.
root_vars_files() {
  local tree="$1" found=()
  local f
  while IFS= read -r f; do
    [[ -n "$f" ]] && found+=("$f")
  done < <(find "$tree/deploy/opentofu" -type f -name variables.tf 2>/dev/null |
    grep -v -E '(^|/)(modules|\.terraform)(/|$)' | sort)
  [[ ${#found[@]} -gt 0 ]] || fail "no root variables.tf under $tree/deploy/opentofu.
The chart pins cannot be read, and an unreadable file here reads as \"this tree pins
nothing\" — which would silently install a chart version this tree never declared."
  printf '%s\n' "${found[@]}"
}

# tofu_default_any <var> <file...> — the first non-empty default across every root's
# variables file. A pin lives in exactly one root; searching all of them is what makes
# this immune to which root that is today.
tofu_default_any() {
  local var="$1" f out
  shift
  for f in "$@"; do
    out="$(tofu_default "$f" "$var")"
    [[ -n "$out" ]] && { printf '%s\n' "$out"; return 0; }
  done
  return 0
}

# baseline_knows_unscoped_setting says whether the baseline chart (the directory given) renders
# DC_UNSCOPED_CLIENT_CREDENTIALS, that is, knows functionalAreas.user-management.unscopedClientCredentials.
# v1.17 does not. v2.0 refuses a resource-bound client_credentials request without a scope whatever
# the setting says, and dcctl refuses to enter v2.0 while a v1.18 user-management pod is not
# enforcing, so such a baseline is installed with it set to enforce.
baseline_knows_unscoped_setting() {
  local chart="${1:?}"
  grep -qs 'DC_UNSCOPED_CLIENT_CREDENTIALS' "$chart/templates/deployment.yaml"
}

pin_baseline_charts() {
  local var pin baseline_default pinned=() head_vars=() baseline_vars=()
  for var in nats_chart_version ingress_nginx_chart_version cert_manager_chart_version; do
    # The value the WORKING TREE pins, read out of the tree rather than repeated
    # here, so a deliberate bump at HEAD carries into the rig instead of drifting
    # away from it behind a second copy nobody remembers to edit.
    mapfile -t head_vars < <(root_vars_files "$repo_root")
    pin="$(tofu_default_any "$var" "${head_vars[@]}")"
    [[ -n "$pin" ]] || fail "the working tree declares no default for $var, so this rig
cannot pin the baseline's copy of that chart. Either the variable was renamed or the
pin was removed — hack/check-chart-pins.sh is the authority on the second."

    mapfile -t baseline_vars < <(root_vars_files "$baseline_src")
    baseline_default="$(tofu_default_any "$var" "${baseline_vars[@]}")"
    if [[ -n "$baseline_default" ]]; then
      note "$baseline_tag pins $var itself ($baseline_default); left alone"
      continue
    fi
    export "TF_VAR_$var=$pin"
    pinned+=("$var=$pin")
  done

  if [[ ${#pinned[@]} -gt 0 ]]; then
    say "pinning charts $baseline_tag left unpinned: ${pinned[*]}"
  else
    note "$baseline_tag pins every chart itself; nothing to override"
  fi
}

# tofu_default reads a variable's `default` out of an OpenTofu variables file. A
# quoted empty string reads as empty, which is exactly the case this rig treats as
# "unpinned" — so the caller cannot tell an absent variable from an empty one, and
# checks for the absent case itself.
tofu_default() {
  local file="$1" name="$2"
  [[ -f "$file" ]] || return 0
  awk -v name="$name" '
    $0 ~ "^variable \"" name "\" \\{" { inside = 1; next }
    inside && /^}/                    { exit }
    inside && $1 == "default"         { sub(/^[^=]*=[[:space:]]*/, ""); gsub(/"/, ""); print; exit }
  ' "$file"
}

create_cluster() {
  rig_registry_prepare "$cluster"
  say "creating kind cluster $cluster"
  if [[ "$upgrade_images" == build ]]; then
    sed "s/kind-registry:5000/$cluster-registry:5000/" "$kind_config"
  else
    sed '/registry.mirrors."localhost:5000"/,+1d' "$kind_config"
  fi | kind create cluster --name "$cluster" --config - --wait 120s --retain
}

# wait_for_api blocks until the ingress actually routes to a live backend.
#
# Borrowed verbatim in spirit from the DR rig, including the two traps it paid
# for: `|| true` rather than `|| echo 000` (curl already prints 000 on a dead
# connection, and appending a second one yields "000\n000", which matches no case
# and reads as an answer), and treating 404 as a RETRY, because ingress-nginx
# serves its default backend until the route is admitted.
#
# It matters twice as much here as in a bring-up rig: when the upgrade returns the
# old pods are still terminating, and a verify that raced the rollout would read the
# OLD version and report a pass that means nothing.
wait_for_api() {
  local area="$1" url code waited=0
  url="$api_scheme://$api_server/api/$area/graphql"
  while true; do
    code="$(curl -sk -o /dev/null -w '%{http_code}' --max-time 5 \
      -X POST "$url" -H 'Content-Type: application/json' \
      -d '{"query":"{__typename}"}' 2>/dev/null || true)"
    case "${code:-000}" in
      000 | 404 | 502 | 503 | 504) ;;
      *) return 0 ;;
    esac
    waited=$((waited + 1))
    [[ $waited -lt 60 ]] || fail "the $area API never became reachable at $url (last status $code)"
    sleep 5
  done
}

# The functional areas the rig installs and waits on: the ones the coverage table writes
# to, THAT THE BASELINE RELEASE ALSO SHIPS.
#
# 🔴 THE TABLE IS BUILT FROM THE WORKING TREE, THE INSTALL IS THE BASELINE'S. An area added
# after the baseline was cut (update-management, once its artifact catalogue gained an
# entity) is one the baseline's dcctl does not know, so asking it to enable that area is a
# refusal that reads as a broken rig rather than as "this release predates the area". The
# seed already skips the entities the baseline cannot express (--baseline-schemas); this is
# the same rule applied to the install, keyed the same way - on whether the extracted
# baseline tree has the service at all. It stops filtering by itself the day a release that
# ships the area becomes the baseline, which is when the entity starts being exercised.
rig_areas() {
  if [[ "${DC_V118_SNAPSHOT:-0}" == 1 || "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 ]]; then
    printf '%s\n' user-management device-management event-sources
    return
  fi
  local area
  while read -r area; do
    [[ -n "$area" ]] || continue
    if [[ -d "$baseline_src/backend/services/$area" ]]; then
      echo "$area"
    else
      note "skipping $area: $baseline_tag does not ship it, so there is nothing to seed there and nothing to carry over" >&2
    fi
  done < <("$apiprobe" areas)
}

# set_deployed_areas sets deployed_areas to rig_areas as the comma list apiprobe's --deployed-areas takes.
# (A variable, not a command substitution: a fail inside $(...) would only end the subshell and
# hand apiprobe an EMPTY list, which it reads as "every area".)
#
# 🔴 WHY THE PROBE IS TOLD, INSTEAD OF THE RIG ENABLING THE MISSING AREA. The instance was
# installed by the baseline's dcctl, and nothing an operator types can add the area
# afterwards: `dcctl upgrade` has no area flag (cmd/upgrade.go) and the area set is the one
# bootstrap recorded. Editing the release's values by hand would be the rig doing something
# no operator does, and the next `dcctl upgrade` would undo it. So the areas the instance
# really runs are stated, apiprobe skips the rest BY NAME in the seed, the read sweep and
# the table sweep, and the table sweep fails if the database holds a table of an area
# declared undeployed. Coverage of the artifact table begins with the first baseline that
# ships the area -- and the object store that area writes to is dcctl's own default, which the
# rig gets by naming its cluster the way a default install does (see choose_cluster_target).
set_deployed_areas() {
  local csv="" area
  while read -r area; do
    [[ -n "$area" ]] || continue
    csv+="${csv:+,}$area"
  done < <(rig_areas)
  [[ -n "$csv" ]] || fail "no probe area is shipped by $baseline_tag, so there is nothing to probe"
  deployed_areas="$csv"
}

# HOW EVERY dcctl CALL NAMES THIS RIG'S CLUSTER, decided once by `up` and read by every
# later phase from $cluster_target_file. Two answers:
#
#   cluster       --cluster $cluster on install/bootstrap; NOTHING on upgrade/destroy, which
#                 then find the instance where bootstrap recorded it -- the documented
#                 operator procedure, word for word.
#   kube-context  --kube-context $kube_context everywhere (a baseline older than --cluster).
#
# 🔴 WHY IT MATTERS: THE OBJECT STORE. dcctl gives an instance a small filesystem object
# store by default only on the kind cluster it names by convention (`kind-<cluster>`,
# created or REUSED -- bootstrap.ClusterBinding.Managed); on a cluster it was pointed at
# with --kube-context the default is no store at all. And that store is only valid on its
# own cluster: user-management and update-management both mount it, and the chart refuses
# a ReadWriteOnce claim shared by two pods unless dcctl pins them to one node, which it does
# for its own cluster only. So a rig that points dcctl at its cluster by context installs a
# baseline with no object store, every artifact create is refused, and the drill dies in
# the baseline seed; asking for `--object-store filesystem` on top of that is refused by
# the chart instead. Naming the cluster puts the instance exactly where a developer's
# `kind create cluster` + `dcctl install local` + `dcctl bootstrap local` puts it, with
# dcctl's own defaults -- which is what the drill should be upgrading. The binding is
# immutable once recorded, so every later call has to agree with it, hence one decision.
#
# Asked of the baseline BINARY'S help, the way the install/bootstrap split is asked of the
# extracted tree. An answer that cannot be read ENDS the run rather than counting as "no
# flag": that would quietly move the drill onto a cluster binding with no object store.
cluster_target_file="$work/cluster-target"
choose_cluster_target() {
  local help mode
  help="$("$baseline_dcctl" bootstrap --help 2>&1)" ||
    fail "$baseline_tag's 'dcctl bootstrap --help' failed, so how to name the cluster to it is unknown:
$help"
  # The control: a flag every baseline's bootstrap has had. Help text without it is not a
  # flag list, and "no --cluster in it" would then mean nothing.
  grep -Eq -- '^[[:space:]]*--kube-context[[:space:]]' <<<"$help" ||
    fail "$baseline_tag's 'dcctl bootstrap --help' lists no --kube-context flag, so it is not the flag list
this rig reads; how to name the cluster to it is unknown"
  if grep -Eq -- '^[[:space:]]*--cluster[[:space:]]' <<<"$help"; then
    mode=cluster
    note "$baseline_tag's dcctl names kind clusters (--cluster): binding to $cluster as a default install does"
  else
    mode=kube-context
    note "$baseline_tag's dcctl predates --cluster: pointing it at $kube_context"
  fi
  printf '%s\n' "$mode" >"$cluster_target_file"
}

# load_cluster_target sets install_target (install, bootstrap) and instance_target
# (upgrade, destroy) from the decision `up` recorded. Globals, as set_deployed_areas.
install_target=()
instance_target=()
load_cluster_target() {
  local mode
  [[ -s "$cluster_target_file" ]] ||
    fail "no $cluster_target_file: 'up' records how the cluster is named, and nothing after it may guess"
  mode="$(<"$cluster_target_file")"
  case "$mode" in
    cluster)
      install_target=(--cluster "$cluster")
      instance_target=()
      ;;
    kube-context)
      install_target=(--kube-context "$kube_context")
      instance_target=(--kube-context "$kube_context")
      ;;
    *) fail "$cluster_target_file says '$mode', which is neither 'cluster' nor 'kube-context'" ;;
  esac
}

# allow_unverified_artifacts_doc rewrites update-management's typed config document (stdin)
# to allow an unverified artifact to be assigned, keeping every other setting in it.
allow_unverified_artifacts_doc() {
  jq -ce 'if type == "object" then .updates = ((.updates // {}) + {allowUnverifiedArtifacts: true}) else error("not a JSON object") end'
}

# allow_unverified_artifacts is a RIG-ONLY edit: it lets THIS instance's update-management
# assign an unverified artifact, which the seed's update-assignment row needs ONLY against a
# baseline older than the signer registry (signer_baseline_supported). Against any newer
# release the seed signs the artifact it assigns, and the instance runs at the shipped default.
#
# 🔴 WHY IT IS AN EDIT AND NOT A FLAG. Such a baseline cannot sign, and with
# updates.allowUnverifiedArtifacts at its default (false) an unsigned artifact cannot be
# assigned, so the seed's update-assignment is refused by name. dcctl has no flag for it; it is chart
# configuration (functionalAreas.update-management.config.updates), and the area's own
# documentation says a development instance sets it. apiprobe deliberately REFUSES rather
# than skips the row on an instance that does not allow it (publishes.go): a skip would be
# coverage that quietly stops existing, two tables (update_assignments, update_attempts)
# going uncovered with every check green.
#
# Applied the way the stub provider's edits are: where the row is created, never early "to
# be safe". The upgrade re-renders the ConfigMap and reverts it, and the table sweep's seed
# needs no edit, because it runs against the release under test, which signs. The pods read
# the document only at start,
# so the Deployment is rolled with a stamp that always changes (see sso_stub_trust_and_egress
# for why a stamp and not a hash), and the edit is complete only when no old pod is left
# to answer.
#
# An instance that does not run the area has no key for it in the ConfigMap (the chart
# renders one per enabled area); there is then nothing to allow, and the seed skips the
# area's rows by name.
allow_unverified_artifacts() {
  local cm doc new deploy pods i want
  cm="dct-$instance-config"
  doc="$(k -n "$namespace" get configmap "$cm" -o json)" ||
    fail "could not read the per-area configuration ConfigMap $namespace/$cm"
  if ! jq -e '.data | has("update-management")' >/dev/null <<<"$doc"; then
    note "update-management is not enabled on this instance (no key in $cm), so there is no assignment to allow"
    return 0
  fi
  say "letting THIS instance's update-management assign unverified artifacts (rig-only edit)"
  new="$(jq -r '.data["update-management"]' <<<"$doc" | allow_unverified_artifacts_doc)" ||
    fail "update-management's configuration in $cm is not a JSON object, so this rig cannot edit it safely"
  k -n "$namespace" patch configmap "$cm" --type merge \
    -p "$(jq -n --arg v "$new" '{data: {"update-management": $v}}')" >/dev/null

  deploy="$(k -n "$namespace" get deploy -o name)"
  deploy="$(grep 'update-management' <<<"$deploy" || true)"
  [[ "$(wc -l <<<"$deploy" | tr -d ' ')" == 1 && -n "$deploy" ]] ||
    fail "expected exactly one update-management Deployment in $namespace, found: ${deploy:-none}"
  k -n "$namespace" patch "$deploy" -p "$(jq -n --arg stamp "$(date -u +%Y%m%dT%H%M%SZ)-$$-$RANDOM" \
    '{spec: {template: {metadata: {annotations: {"devicechain.io/upgrade-rig-unverified-artifacts": $stamp}}}}}')" >/dev/null
  k -n "$namespace" rollout status "$deploy" --timeout=240s

  want="$(k -n "$namespace" get "$deploy" -o jsonpath='{.spec.replicas}')"
  [[ "$want" =~ ^[1-9][0-9]*$ ]] || fail "could not read the replica count of $deploy (got '$want')"
  for ((i = 0; i < 90; i++)); do
    pods="$(k -n "$namespace" get pods -o name)"
    [[ "$(grep -c update-management <<<"$pods" || true)" == "$want" ]] && break
    sleep 2
  done
  [[ "$(grep -c update-management <<<"$pods" || true)" == "$want" ]] ||
    fail "update-management still has more pods than its $want replica(s) after the rollout, so an assignment could still reach one that refuses it: $pods"
}

wait_for_every_api() {
  local area waited=0
  say "waiting for the instance API to route"
  wait_for_api user-management
  while read -r area; do
    [[ -n "$area" ]] || continue
    wait_for_api "$area"
    waited=$((waited + 1))
  done < <(rig_areas)
  # An empty list would make this wait for user-management alone and return — a
  # wait that looks like it covered the instance and covered one service. The
  # areas come from a subprocess, and a subprocess that dies produces no lines
  # rather than an error the loop can see.
  [[ $waited -gt 0 ]] || fail "apiprobe named no functional areas, so nothing beyond
user-management was waited for; this rig cannot tell a ready instance from an
unreachable one."
}

# ---------------------------------------------------------------------------
# up — the baseline release, and the rows it can hold
# ---------------------------------------------------------------------------

# CI overlaps the target build with the baseline install. Both drills must
# still find every image, including those the recreate refusal never pulls.
prebuild_pid=""
stop_prebuild() {
  [[ -n "$prebuild_pid" ]] || return 0
  kill -TERM -- "-$prebuild_pid" 2>/dev/null || kill -TERM "$prebuild_pid" 2>/dev/null || true
  wait "$prebuild_pid" 2>/dev/null || true
}

verify_prebuild() {
  local tag="$1" d image status
  local images=()
  for d in "$repo_root"/backend/services/*/; do
    [[ -f "${d}main.go" ]] || continue
    images+=("$(basename "$d")")
  done
  (( ${#images[@]} > 0 )) || fail "no service images discovered"
  images+=(operator dc-broker-admin dc-nats-server frontend)
  for image in "${images[@]}"; do
    status="$(curl -sSI --max-time 15 -o /dev/null -w '%{http_code}' \
      -H 'Accept: application/vnd.oci.image.index.v1+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.docker.distribution.manifest.v2+json' \
      "http://$rig_registry_host/v2/$image/manifests/$tag")" && [[ "$status" == 200 ]] ||
      fail "missing target image $rig_registry_host/$image:$tag"
  done
}

# Snapshot running release containers by image reference and runtime digest. Pod
# names and replica counts vary between clusters. Keep a skewed or unready
# replica visible and refuse an empty/partial census of the claims writers. A pod
# can be briefly unready just after a rollout, so a refused census is taken again.
cmd_images() {
  local reg tag census="" try
  case "$1" in
    baseline) reg="$published_registry"; tag="${baseline_tag:?}" ;;
    target) reg="$(sed -n '1p' "$target_file")"; tag="$(sed -n '2p' "$target_file")" ;;
    *) fail "unknown image census: $1" ;;
  esac
  [[ -n "$reg" && -n "$tag" ]] || fail "missing image registry or tag"
  for try in {1..12}; do
    census="$(image_census "$reg" "$tag")" && break
    census=""
    [[ "$try" == 12 ]] || sleep 5
  done
  [[ -n "$census" ]] || fail "could not measure the running $1 release images"
  if [[ "$1" == target && "${DC_UPGRADE_CANDIDATE:-0}" == 1 ]]; then
    check_candidate_census "$census"
  fi
  note "$1 images: $census"
  printf 'images=%s\n' "$census" >>"${GITHUB_OUTPUT:?}"
}

check_candidate_census() {
  local images image running repo name ref digest
  images="$(jq -er '.[] | @tsv' <<<"$1")"
  while IFS=$'\t' read -r image running; do
    repo="${image%:*}"
    name="${repo##*/}"
    ref="$(cat "${DC_UPGRADE_PUSHED_REFS:?}/ref-$name/ref.txt")"
    digest="${ref##*@}"
    [[ "${ref%@*}" == "$repo" && "$digest" =~ ^sha256:[a-f0-9]{64}$ ]] ||
      fail "no verified push record for $image"
    [[ "$running" != "$digest" ]] || continue
    # The release's kind runners are linux/amd64. Containerd can report
    # the selected child's digest for the image pinned to the index.
    docker buildx imagetools inspect --raw "$ref" |
      jq -e --arg runtime "$running" '
        any(.manifests[]; .platform.os == "linux" and .platform.architecture == "amd64" and .digest == $runtime)' >/dev/null ||
      fail "$image is running $running, outside the verified linux/amd64 index $digest"
  done <<<"$images"
}

image_census() {
  k get pods -A -o json | jq -cer -L "$repo_root/hack/lib" --arg reg "$1/" --arg tag "$2" '
    include "upgrade-image";
    [.items[] | select(.metadata.deletionTimestamp == null and .status.phase == "Running") as $pod
     | $pod.spec.containers[] as $c | ($c.image | split("@")[0]) as $ref
     | (($ref | startswith($reg) and endswith(":" + $tag)) and ($c.image | release_image($ref))) as $matches
     | if $pod.metadata.labels["devicechain.io/functional-area"] == $c.name or
          ($ref | test("/(operator|frontend):"))
       then if $matches then . else error("unexpected release image " + $c.image) end
       else select($matches) end
     | ([$pod.status.containerStatuses[]? | select(.name == $c.name)][0]) as $status
     | ($status.imageID | runtime_digest) as $digest
     | if ($status.ready and $digest != null)
       then [$ref, $digest]
       else error("no ready image digest for " + $ref) end] | unique
    | if (group_by(.[0]) | any(length != 1)) then error("mixed image digests") else . end
    | . as $rows | select(all("device-management","command-delivery","user-management","operator";
        . as $name | any($rows[]; .[0] == $reg + $name + ":" + $tag)))'
}

# Like verify_auth_window, compare a candidate as the release it precedes.
building_baseline() {
  local first
  first="$(printf '%s\n' v2.2.0 "${baseline_tag%%-*}" | sort -V | sed -n 1p)" ||
    fail "cannot compare $baseline_tag with the first buildings release"
  [[ "$first" == v2.2.0 ]]
}

# The v2.2 chart refuses buildings without the snapshot bulk-change Preview. Ask the chart.
building_needs_snapshot() {
  grep -Fq 'buildingsPreview.enabled needs fleetSnapshotScalePreview.enabled' \
    "$baseline_src/deploy/helm/devicechain/templates/_helpers.tpl"
}

# What `up` decided for this instance. A baseline with buildings and no decision is a fault.
building_drill() {
  building_baseline || return 1
  case "$(cat "$work/buildings" 2>/dev/null)" in
    on) return 0 ;;
    skipped) return 1 ;;
    *) fail "\`up\` recorded no decision on buildings for $baseline_tag" ;;
  esac
}

# dcctl records the bootstrap overlay on the Instance and replays it on upgrade.
# The probe reads the live switch through the API. Check the retained writer settings too.
check_building_overlay() {
  k get instances.v1.core.devicechain.io "$instance" -o json |
    jq -e '.metadata.annotations["core.devicechain.io/values-overlay"] | fromjson | .buildingsPreview |
      .enabled == true and .v2Writes == true and .v3Writes == true' >/dev/null ||
    fail "upgrade lost the recorded buildingsPreview overlay from $baseline_tag"
}

# Only the positive drill needs this evidence. Keep the probe's own status
# (including its verify exit taxonomy) and stream its lines as they arrive.
building_probe() {
  local phase="$1" log="$work/building-$1.log" verb rc=0
  shift
  if ! building_drill; then
    "$@"
    return
  fi
  case "$phase" in
    seed) verb=seeded ;;
    verify) verb=ok; check_building_overlay ;;
    *) fail "unknown building probe phase $phase" ;;
  esac
  "$@" | tee "$log" || rc=$?
  [[ $rc == 0 ]] || return "$rc"

  # seedOne prints each publication. verify prints one building-version line
  # only after comparing both documents, the draft, picture and placement.
  if grep -Eq '^[[:space:]]*building( v3)? not seeded:' "$log"; then
    fail "$baseline_tag building not seeded during $phase (see $log)"
  fi
  awk -v verb="$verb" '
    $1 == verb && $2 == "building" && NF == 3 { token = $3 }
    $1 == verb && $2 == "building-version" && NF == 3 { versions[$3]++ }
    END { exit !(token == "apiprobe-building" && versions[token] == (verb == "seeded" ? 2 : 1)) }
  ' "$log" || fail "$baseline_tag missing building or building-version evidence from $phase (see $log)"
  note "$baseline_tag building $phase passed with both versions, draft, picture and placement"
}

cmd_up() {
  local mode="${1:-}" host="${DC_UPGRADE_HOST:-localhost}"
  local area area_args=() baseline_cluster_flags=(--compact) building_args=()

  if [[ "$mode" == --tokceil ]]; then
    # tokceil-rig supplies its private kind cluster, caller profile and fixture values.
    local cluster="$2"
    host="$3"
    shift 3
    local install_target=(--cluster "$cluster")
    baseline_cluster_flags=(--no-monitoring)
    area_args=("$@")
    resolve_baseline_tag
    mkdir -p "$work"
    extract_baseline
    build_baseline_dcctl
    pin_baseline_charts
  else
    need_all
    create_cluster
    mkdir -p "$work"
    chmod 700 "$work"
    # The marker from a previous session must not certify this one. See ran_file. The
    # infrastructure readings taken before the upgrade, likewise: see infra_before_file.
    rm -f "$ran_file" "$target_file" "$infra_before_file" "$infra_inventory_before" "$cluster_target_file" "${work:?}/automation-ran" \
      "$work/claims-ran" "$work/claims-session" "$work/claims.jsonl" "$work/prebuilt-tag"
    # Fresh even for two local drills of the same baseline in the same work directory.
    openssl rand -hex 16 >"$work/claims-session"
    rm -rf "${work:?}/reviewroll"
    if [[ "$upgrade_images" == build ]]; then
      rig_registry_start "$cluster" "$repo_root"
      rig_registry_attach "$cluster"
      rig_registry_load "$cluster"
    fi
    build_apiprobe
    extract_baseline
    build_baseline_dcctl
    if ko_required && [[ -n "${DC_UPGRADE_PREBUILD:-}" ]]; then
      # A separate process group lets baseline failure stop the whole build.
      REGISTRY="$rig_registry_host" TAG="$DC_UPGRADE_PREBUILD" \
        setsid nice -n 10 "$repo_root/deploy/local/build-images.sh" >"$work/target-build.log" 2>&1 &
      prebuild_pid=$!
      trap stop_prebuild EXIT
      trap 'exit 130' INT
      trap 'exit 143' TERM
    fi

    # Every area the coverage table writes to, ASKED FOR rather than assumed.
    #
    # 🔴 outbound-connectors is held out of the `default` profile, so a stock
    # install serves no route for it — and the connector row would be refused by an
    # ingress that has nothing behind it, reported as though the API had declined
    # the request. Reading the list from apiprobe means the day the table gains
    # another opt-in area, this keeps working.
    if [[ "${DC_V118_SNAPSHOT:-0}" == 1 || "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 ]]; then
      area_args=(--profile ingest-only)
    else
      while read -r area; do
        [[ -n "$area" ]] || continue
        area_args+=(--enable-area "$area")
      done < <(rig_areas)
    fi
    [[ ${#area_args[@]} -gt 0 ]] || fail "apiprobe named no functional areas; the seed would have nothing to write to"

    pin_baseline_charts
    choose_cluster_target
    load_cluster_target

    say "installing $baseline_tag with its own dcctl"
    note "areas beyond the default profile are requested explicitly: ${area_args[*]}"

    # Only the seeded drill owns these values. A --tokceil fixture supplies its own.
    if ! building_baseline; then
      note "$baseline_tag predates buildings (v2.2.0); building plans skipped"
    elif [[ "$bulkroll" == 1 ]] && building_needs_snapshot; then
      # bulkroll_topology measures explicit lists with the snapshot Preview off.
      echo skipped >"$work/buildings"
      note "building plans skipped: $baseline_tag needs fleetSnapshotScalePreview for them, and BULKROLL needs it off. A run without BULKROLL covers them"
    else
      echo on >"$work/buildings"
      cat >"$work/building-values.yaml" <<'VALUES'
buildingsPreview:
  enabled: true
  v2Writes: true
  v3Writes: true
VALUES
      if building_needs_snapshot; then
        printf 'fleetSnapshotScalePreview:\n  enabled: true\n' >>"$work/building-values.yaml"
      fi
      area_args+=(--values "$work/building-values.yaml")
      building_args+=(--wait-building-writes)
    fi
  fi

  if [[ "${DC_V118_SNAPSHOT:-0}" == 1 ]]; then
    [[ "$baseline_tag" == v1.17.0 && "$bulkroll" == 0 && "$mode" != --tokceil ]] ||
      fail "DC_V118_SNAPSHOT=1 requires a separate v1.17.0 run with the explicit-list phase off"
    printf 'fleetSnapshotScalePreview:\n  enabled: true\nfunctionalAreas:\n  device-management:\n    replicas: 2\n' >"$work/v118-snapshot-values.yaml"
    area_args+=(--values "$work/v118-snapshot-values.yaml")
  fi
  if baseline_knows_unscoped_setting "$baseline_src/deploy/helm/devicechain"; then
    printf 'functionalAreas:\n  user-management:\n    unscopedClientCredentials: enforce\n' >"$work/unscoped-enforce-values.yaml"
    area_args+=(--values "$work/unscoped-enforce-values.yaml")
    note "$baseline_tag knows unscopedClientCredentials: installing it enforcing, so the v2.0 entry check admits the rollout"
  else
    note "$baseline_tag predates unscopedClientCredentials; nothing to enforce"
  fi
  if [[ "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 ]]; then
    [[ "$baseline_tag" =~ ^v1\.18\.(0|[1-9][0-9]*)$ && "$bulkroll" == 0 && "$mode" != --tokceil &&
       "${DC_UPGRADE_CANDIDATE:-0}" == 1 && "${DC_V118_SNAPSHOT:-0}" == 0 ]] ||
      fail "snapshot roll requires the verified v1.18 bridge to v2.0 RC pair"
    printf 'fleetSnapshotScalePreview:\n  enabled: true\nfunctionalAreas:\n  device-management:\n    replicas: 2\n' >"$work/snapshot-roll-values.yaml"
    area_args+=(--values "$work/snapshot-roll-values.yaml")
  fi

  # --no-escrow is for a throwaway instance and keeps bootstrap non-interactive.
  #
  # 🔴 THE BASELINE'S OWN COMMAND SHAPE, DETECTED FROM ITS TREE. A release cut after
  # the install/bootstrap split provisions the cluster with `dcctl install` and
  # REFUSES a bootstrap without one — and no longer accepts --compact on bootstrap
  # at all. A release cut before it has no install command and takes --compact on
  # the bootstrap. Neither dcctl can be driven with the other's arguments, so the
  # rig asks the extracted tree which one it is holding, the way it already does for
  # the baseline's chart pins, rather than keying on a version number.
  if [[ -f "$baseline_src/backend/cli/cmd/install.go" ]]; then
    note "$baseline_tag has 'dcctl install': installing the cluster, then bootstrapping onto it"
    # 🔴 --version, THE SAME ONE THE BOOTSTRAP BELOW GETS, AND FOR A REASON THAT IS NOT
    # SYMMETRY. Every release that has this command also owns the OPERATOR from it, so
    # this install is what puts the baseline's controller on the cluster — and this
    # dcctl (on the ordinary path) was built from the baseline source, which pins
    # no image version (see the Makefile, where that absence is deliberate). Without a
    # version it has no image to install and refuses, so the cluster the whole drill
    # runs on would never be prepared. The baseline's operator is the one under test:
    # the upgrade phase re-installs at the TARGET tag and `cmd_operator` measures that
    # the controller moved, which it cannot do if both ends were the same build.
    "$baseline_dcctl" install local --yes "${baseline_cluster_flags[@]}" \
      "${install_target[@]}" --version "$baseline_tag"
    "$baseline_dcctl" bootstrap local "$instance" --yes \
      "${install_target[@]}" --host "$host" --no-escrow \
      --version "$baseline_tag" "${area_args[@]}"
  else
    note "$baseline_tag predates 'dcctl install': a single bootstrap provisions everything"
    "$baseline_dcctl" bootstrap local "$instance" --yes "${baseline_cluster_flags[@]}" \
      "${install_target[@]}" --host "$host" --no-escrow \
      --version "$baseline_tag" "${area_args[@]}"
  fi
  [[ "$mode" != --tokceil ]] || return 0

  wait_for_every_api
  if [[ "${DC_V118_SNAPSHOT:-0}" == 1 ]]; then
    say "run v118-fleet-seed before upgrading the snapshot fixture"
    return 0
  fi
  [[ "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" != 1 ]] || return 0
  # The seed signs the artifact it assigns wherever the baseline can, so only a baseline
  # older than the signer registry needs the rig-only edit (see allow_unverified_artifacts).
  if ! signer_baseline_supported; then
    allow_unverified_artifacts
    wait_for_every_api
  fi

  say "seeding one of every entity $baseline_tag can express"
  # --baseline-schemas is what makes this possible at all: apiprobe's table is
  # built from the working tree and knows entities this release never had, so it
  # measures the table against the release's OWN served schemas and skips what
  # cannot be written, by name. Without it the seed dies part-way through with a
  # refusal that looks like a platform defect.
  local admin_pw
  admin_pw="$(superuser_password)" || fail "could not settle the superuser password the baseline seeded (see above)"

  # THE SINGLE SIGN-ON CONNECTION IS SEEDED HERE ONLY IF THE BASELINE CAN CREATE ONE. A
  # release that predates single sign-on has no such rows for the upgrade to carry, and
  # standing a provider up for it would be a rollout nothing reads. The day the baseline
  # moves onto a release that has it, this starts seeding the connection with no edit:
  # the answer comes from the baseline's own served schema, and verify then reads it
  # back after the upgrade. Until then the seed names the row as skipped.
  local idp_args=()
  if idp_baseline_supported; then
    say "$baseline_tag can create a single sign-on connection: standing up the stub provider it will be seeded against"
    idp_stub_up
    wait_for_every_api
    mapfile -t idp_args < <(idp_seed_args)
  fi

  DC_ADMIN_PASSWORD="$admin_pw" building_probe seed "$apiprobe" seed --instance "$instance" --receipt "$receipt" \
    --server "$api_server" --scheme "$api_scheme" \
    --baseline-schemas "$baseline_src/backend/services" \
    ${idp_args[@]+"${idp_args[@]}"} ${building_args[@]+"${building_args[@]}"} ||
    fail "seeding $baseline_tag failed (apiprobe exit $?). Nothing was upgraded, so this
says nothing about the release under test — it says the baseline install could not
be written to."

  [[ -s "$receipt" ]] || fail "the seed reported success but wrote no receipt at $receipt"
  if [[ -n "$prebuild_pid" ]]; then
    if ! wait "$prebuild_pid"; then
      tail -100 "$work/target-build.log" >&2
      fail "target image build failed"
    fi
    prebuild_pid=""
    trap - EXIT INT TERM
    verify_prebuild "$DC_UPGRADE_PREBUILD"
    printf '%s\n' "$DC_UPGRADE_PREBUILD" >"$work/prebuilt-tag"
  fi
  say "BASELINE SEEDED — $baseline_tag is installed and holds the rows the upgrade must carry"
}

# ---------------------------------------------------------------------------
# upgrade — the documented procedure, verbatim in shape
# ---------------------------------------------------------------------------

# target_registry/target_tag are settled by resolve_upgrade_target and read by both
# drills. Globals rather than locals because the two callers need the same two values
# and a function can only print one string.
target_registry=""
target_tag=""

# resolve_upgrade_target settles — and on the build path PRODUCES — the images the
# upgrade command will be pointed at.
#
# 🔴 SHARED BY BOTH DRILLS ON PURPOSE, INCLUDING THE IMAGE BUILD THE RECREATE DRILL
# NEVER DEPLOYS. It is tempting to skip the build there: the refusal lands on the
# upgrade's first read, so nothing is ever pulled, and forty minutes of ko would buy
# a tag nobody resolves. It is skipped anyway ONLY in the sense that it costs the
# same as the data drill — because the claim being measured is "the command an
# operator runs refuses and damages nothing", and an operator's command names images
# that exist. Pointing it at a tag that was never built gives the refusal a second
# reason to be right, and a check with two reasons to pass has none.
resolve_upgrade_target() {
  # The two modes and why the per-run tag is load-bearing on one of them and
  # unnecessary on the other are documented at `upgrade_images` above; this is only
  # the plumbing.
  validate_upgrade_mode
  if [[ "$upgrade_images" == pull ]]; then
    target_registry="$published_registry"
    target_tag="$upgrade_tag"
    say "target: the PUBLISHED images $target_registry/*:$target_tag"
    note "nothing is built here — these are the bytes an operator installs"
    # 🔴 The in-cluster pull is ANONYMOUS. Every one of this tag's ghcr packages
    # has to be public or the rollout dies in ImagePullBackOff — which the upgrade's
    # rollout wait reports as a plain timeout, indistinguishable from a workload
    # that crash-looped on the new config. Named here because the release that adds
    # a NEW service module pushes it private by default, and this is where that
    # first shows up.
    note "the pull is anonymous — every package for $target_tag must be public"
  else
    rig_registry_load "$cluster"
    target_registry="$rig_registry_ref"
    if [[ -n "${DC_UPGRADE_PREBUILD:-}" ]]; then
      target_tag="$DC_UPGRADE_PREBUILD"
      [[ -s "$work/prebuilt-tag" && "$(<"$work/prebuilt-tag")" == "$target_tag" ]] ||
        fail "missing or stale target build evidence"
      verify_prebuild "$target_tag"
      return 0
    fi
    target_tag="head-$(date -u +%Y%m%d%H%M%S)"
    say "building the working tree's images → $target_registry (tag $target_tag)"
    REGISTRY="$rig_registry_host" TAG="$target_tag" "$repo_root/deploy/local/build-images.sh"
  fi
}

cmd_upgrade() {
  local v20_mode="${1:-}" v20_dir="$work/v20-${1:-}"
  need_all
  [[ -s "$receipt" ]] || fail "$receipt is missing or empty; run 'up' first"
  load_cluster_target
  build_apiprobe

  # 🔴 THE DATA DRILL REFUSES TO RUN ON A BASELINE THE RELEASE DOES NOT UPGRADE ONTO,
  # rather than running and failing. The failure would be real but it would be
  # attributed to the release under test, and the log would read like a defect in
  # `dcctl upgrade` instead of the decision hack/upgrade-baseline-policy records.
  # Captured rather than asked inline: errexit is suppressed for a command substitution
  # inside `[[ ]]`, so a refusal in upgrade_mode would be reduced to an empty string and
  # compared, which is the one reading that must never pick a path.
  local drill
  drill="$(upgrade_mode)"
  [[ "$drill" == data ]] || fail "this release does not upgrade onto $baseline_tag
(hack/upgrade-baseline-policy declares every baseline at or below $(recreate_ceiling)
recreate-only), so performing the upgrade here would fail for a reason the policy
already states. Run 'recreate' instead — it drills the refusal an operator on
$baseline_tag will actually meet."

  # The upgrade writes its target file only when it has finished, so one that exists is a completed
  # upgrade's receipt. A second run would delete it and the receipts that hang from it, leaving the
  # instance looking as if no upgrade had run. A failed upgrade writes none and may be re-run.
  [[ ! -s "$target_file" ]] || fail "an upgrade already finished on this instance: $target_file exists
(it names the upgrade's target, and a second 'upgrade' would delete it with the receipts after it).
Run 'up' to build a fresh instance, or 'down' first."
  rm -f "$ran_file" "$work/claims-ran" "$work/bulkroll/passed" "$work/v118/"*.passed
  resolve_upgrade_target

  # 🔴 THE TARGET'S EVENT-STORE OPERAND MAY NOT BE PUBLISHED YET. An operand bump is
  # published by operand-image.yml only AFTER its PR merges, but its own PR must pass
  # this drill first -- so without this the upgrade dies in ImagePullBackOff on a tag
  # that does not exist, on every PostgreSQL minor. When the tag is published this is
  # one manifest probe and the cluster pulls it as an operator would; when it is not,
  # the image is built from the tree and loaded into the cluster's nodes. Prints which.
  if [[ "$release_target_cli" == 0 ]]; then
    "$repo_root/hack/ensure-operand-image.sh" "$cluster" ||
      fail "could not make the operand image available to the cluster (see above)"
  fi

  # THE DOCUMENTED PROCEDURE, AND ALL OF IT — WHICH IS NOW TWO COMMANDS.
  #
  # 🔴 THIS FUNCTION USED TO RUN EXACTLY ONE, AND SAID SO IN A COMMENT ARGUING THAT A
  # SECOND ACTION WAS THE THING TO AVOID. That argument was about a rig that invented
  # its own sequence: the old two-step form had the rig applying the operator itself,
  # with a shape nothing in the documentation described, and a rig performing steps a
  # release does not ship is a rig that drifts. The rule it was reaching for is the one
  # that still holds — THE RIG TYPES WHAT AN OPERATOR TYPES, AND NOTHING ELSE — and the
  # number of commands is a consequence of that rule, never the rule itself.
  #
  # The release under test moved the operator out of `dcctl upgrade` and into `dcctl
  # install`, so what an operator types is now:
  #
  #   dcctl install local ...    moves the CLUSTER: the CRDs and the controller, which
  #                              are one per cluster and shared by every instance on it
  #   dcctl upgrade local <id>   moves the INSTANCE: its configuration document, its
  #                              Helm release and its service images
  #
  # Both are here because both are the procedure. Leaving the first out would not make
  # this rig measure a one-command upgrade — it would make it measure an upgrade that
  # REFUSES, because the second command checks the cluster's operator and declines to
  # move an instance onto a release the cluster is not carrying. That refusal is real
  # and is drilled: `cmd_recreate` is the phase that measures a refusal, and it gets its
  # own baseline and its own damage assertions.
  #
  # 🔴 BOTH ARE RUN HERE, NOT IN `cmd_operator`. The operator check must MEASURE, and a
  # check that performed the install it then asserts would pass unconditionally — the
  # same instrument-reporting-on-itself shape this rig has already been bitten by.
  # Keeping the actions in `upgrade` and the assertion in `operator` is what makes the
  # assertion capable of failing.
  build_target_dcctl

  # What the broker and event store carry BEFORE anything moves, so `infra` can say
  # whether this run exercised their convergence or found them already there.
  record_infra_before
  record_logins_before
  if [[ -n "$v20_mode" ]]; then v20_prepare "$v20_mode"; fi
  if [[ "$bulkroll" == 1 ]]; then
    local bc_copy=bulkroll-baseline bc_dir="$work/bulkroll" bc_pids=() bc_api=() bc_nats_tls=()
    local bc_new_url bc_old_url="http://127.0.0.1:$bc_port_old/graphql" bc_hold_app bc_tenant bc_pg bc_prefix rdb_db
    local bc_dm_deploy bc_instance_id bc_nats_user bc_nats_pass
    local br_judge="$work/bin/bulkroll" br_mode br_uid br_image br_token br_devices br_id br_key br_owner
    local br_old_ref="" br_new_ref=""
    bulkroll_begin
  fi

  # --compact because the cluster was installed compact by `cmd_up`, and this is a
  # RE-install of a cluster that already exists.
  #
  # 🔴 OMITTING IT WOULD NOT EXPAND THE CLUSTER — IT WOULD MAKE THIS STEP REFUSE, and
  # the difference matters to whoever reads a red here. An install compares the settings
  # it was given against the ones recorded on the cluster, and a re-install that CHANGES
  # them while instances run on it is declined by name: every instance was built to the
  # settings it found and none is rebuilt when they move. So the flag is not protecting
  # the cluster from this drill; it is what makes the drill's settings match the record
  # and the install proceed at all. The registry and version are deliberately NOT part
  # of that comparison, which is why re-installing at the target tag is allowed.
  say "dcctl install → the cluster's operator and CRDs to $target_tag"
  install_with_instance_storage_overlap "$target_dcctl" install local "${install_target[@]}" --yes --compact \
    --registry "$target_registry" --version "$target_tag" ||
    fail "THE CLUSTER INSTALL FAILED, before the instance was touched at all. This is a
finding: an operator on $baseline_tag following the documented procedure types this
first and would see exactly this. Read the output above — an image that cannot be
pulled leaves the controller in ImagePullBackOff on the new tag, and a rollout timeout
means it never became ready. Nothing was upgraded, so nothing below has run."
  if [[ "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 ]]; then snapshot_roll_receipt install; fi

  # 🔴 A SKIPPED MINOR IS REFUSED BY `dcctl upgrade`, AND THE RIG PASSES THE OVERRIDE ONLY WHEN TOLD TO.
  # The one run that needs it is the bulkchange phase's baseline control: a baseline from BEFORE the
  # attribute writer protocol (the workflow's `baseline` input set to such a release), whose pods the guard
  # must refuse. That is an unsupported roll on purpose, and this flag is the operator's command for it. It
  # is never inferred from the baseline: a gate that quietly allowed a skipped minor would drill a path no
  # operator is told to take. (A build-path target carries a local tag outside the release order, which
  # `dcctl upgrade` does not judge, so only a pull-path run needs it.)
  local skip_minor=()
  case "${DC_UPGRADE_ALLOW_SKIPPED_MINOR:-}" in
  "" | 0) ;;
  1)
    skip_minor=(--allow-skipped-minor)
    warn "DC_UPGRADE_ALLOW_SKIPPED_MINOR=1: dcctl upgrade gets --allow-skipped-minor, so a move from $baseline_tag that skips a minor is allowed (unsupported, on purpose)"
    ;;
  *) fail "DC_UPGRADE_ALLOW_SKIPPED_MINOR is '${DC_UPGRADE_ALLOW_SKIPPED_MINOR}'; it must be empty, 0 or 1" ;;
  esac
  # The v1.18 to v2.0 crossing stops the instance and asks first. The rig accepts it as a script does.
  local accept_pause=()
  if [[ "$baseline_tag" == v1.18.* && "$("$target_dcctl" upgrade --help 2>&1)" == *--accept-major-pause* ]]; then
    accept_pause=(--accept-major-pause)
  fi
  # 🔴 FROM v1.18 TO v2.0 `dcctl upgrade` STOPS THE INSTANCE, and refuses to start when the namespace holds a
  # workload the release does not know. The roll's baseline copy is one, so it is retired here, after the old
  # side has written and been read. Minor-to-minor runs keep the copy across the upgrade.
  local v2_roll=0
  if [[ "$bulkroll" == 1 && "${br_mode:-}" == check-v2 ]]; then v2_roll=1; fi
  [[ "$drain_control" == 0 || "$v2_roll" == 1 ]] ||
    fail "DC_UPGRADE_RIG_DRAIN_CONTROL=1 needs the v1.18 to v2.0 candidate drill with the bulk-change roll on"
  if [[ "$v2_roll" == 1 ]]; then
    if [[ "$drain_control" == 1 ]]; then
      bulkroll_drain_control
    fi
    bulkroll_retire
  fi
  if [[ "$release_target_cli" == 0 && ( "$upgrade_images" == build || "$upgrade_tag" == v2.* ) ]] &&
    shared_login_baseline "$baseline_tag"; then
    stop_shared_login_areas upgrade local "$instance" ${accept_pause[@]+"${accept_pause[@]}"} \
      ${instance_target[@]+"${instance_target[@]}"} ${skip_minor[@]+"${skip_minor[@]}"} \
      --registry "$target_registry" --version "$target_tag"
  fi
  say "dcctl upgrade → instance configuration and services to $target_tag"
  if [[ "$v20_mode" == interrupt ]]; then
    v20_interrupt "$target_dcctl" upgrade local "$instance" ${accept_pause[@]+"${accept_pause[@]}"} \
      ${instance_target[@]+"${instance_target[@]}"} ${skip_minor[@]+"${skip_minor[@]}"} \
      --registry "$target_registry" --version "$target_tag"
  else
    if [[ "$v20_mode" == continuity ]]; then v20_queue_held; fi
    "$target_dcctl" upgrade local "$instance" ${accept_pause[@]+"${accept_pause[@]}"} \
      ${instance_target[@]+"${instance_target[@]}"} ${skip_minor[@]+"${skip_minor[@]}"} \
      --registry "$target_registry" --version "$target_tag" ||
      fail "the upgrade itself FAILED. This is a finding: an operator on $baseline_tag
running the documented procedure would see exactly this. Read the output above — it
names the phase it stopped in. A render error names the value this release's chart
requires and the composition did not supply; a rollout timeout means a workload never
became ready, and its logs will say whether it was the migration or the config; an
image that cannot be pulled leaves a workload in ImagePullBackOff on the new tag.

🔴 A REFUSAL NAMING THE OPERATOR IS A DIFFERENT FINDING, and it is about the install
above rather than this command: the upgrade checks that the cluster carries the
operator this release needs, and the install that just reported success is what puts
it there. Read the two together before reading either as an upgrade defect."
  fi

  if [[ "${DC_UPGRADE_SNAPSHOT_ROLL:-0}" == 1 ]]; then snapshot_roll_receipt upgrade; fi
  # The upgrade's exit status is not evidence that the API is serving again: it
  # returns when the workloads report Ready, and the ingress still has to pick the
  # new pods up as healthy upstreams.
  wait_for_every_api
  assert_rollout_fence_dormant
  if [[ "$bulkroll" == 1 ]]; then
    bulkroll_finish
  fi

  record_drill_ran data
  printf '%s\n%s\n' "$target_registry" "$target_tag" >"$target_file"
  say "UPGRADED — $target_registry/*:$target_tag is serving, from the instance's own credentials"
  if [[ "$v20_mode" == continuity ]]; then v20_finish; fi
}

read_lease_holder() {
  local ns="$1" lease="$2" observation
  shift 2
  # The prefix distinguishes an empty holder from a missing lease with --ignore-not-found.
  observation="$(k -n "$ns" get "$lease" -o 'jsonpath={"holder="}{.spec.holderIdentity}' "$@")" || return 1
  [[ -n "$observation" ]] || return 2
  printf '%s\n' "${observation#holder=}"
}

wait_for_operator_leader() {
  local ns="$1" lease="$2" previous="${3:-}" deadline=$((SECONDS + 60))
  local holder pod phase remaining last="no lease observation"
  while (( (remaining = deadline - SECONDS) > 0 )); do
    if holder="$(read_lease_holder "$ns" "$lease" --ignore-not-found --request-timeout="${remaining}s")"; then
      if [[ -z "$holder" ]]; then
        last="$lease has no holder"
      elif [[ "$holder" == "$previous" ]]; then
        last="$lease still names the previous holder $holder"
      else
        # controller-runtime uses <pod hostname>_<uuid> as its lease identity.
        pod="${holder%%_*}"
        last="could not check holder pod $pod before the deadline"
        (( (remaining = deadline - SECONDS) > 0 )) || break
        if ! phase="$(k -n "$ns" get pod "$pod" --ignore-not-found --request-timeout="${remaining}s" -o 'jsonpath={.status.phase}')"; then
          ((SECONDS >= deadline)) || return 1
          break
        fi
        if [[ "$phase" == Running ]]; then
          printf '%s\n' "$holder"
          return 0
        fi
        last="holder pod $pod phase: ${phase:-missing}"
      fi
    elif [[ "$?" == 2 ]]; then
      last="$lease not found"
    else
      ((SECONDS >= deadline)) || return 1
      last="could not read $lease before the deadline (kubectl error above)"
      break
    fi
    sleep 1
  done
  printf 'Timed out after 60s waiting for %s in %s: %s\nOperator pods:\n' "$lease" "$ns" "$last" >&2
  k -n "$ns" get pods -l control-plane=controller-manager -o wide --request-timeout=5s >&2 || true
  return 1
}

install_with_instance_storage_overlap() (
  local crd=instances.core.devicechain.io beta=instances.v1beta1.core.devicechain.io v1=instances.v1.core.devicechain.io
  local storage ns pod deploy=deployment/dc-k8s-controller-manager lease=lease/27be0819.devicechain.io
  local leader holder original probe="" raw attempt overlap_uid install_pid="" paused=0 pending
  if [[ "$(instance_storage_rendered "$repo_root")" != v1 ]]; then
    "$@"
    exit $?
  fi
  storage="$(k get crd "$crd" -o 'jsonpath={.spec.versions[?(@.storage==true)].name}')" || fail "could not read live Instance storage"
  # A run that flipped storage and died before its overlap proofs leaves this marker naming the
  # CRD it flipped. A retry would see v1 storage and take the plain path, going green with
  # neither proof made, so it is refused instead: recreate the rig cluster to rerun the flip.
  pending="$work/instance-storage-flip.pending"
  if [[ "$storage" != v1beta1 ]]; then
    if [[ -s "$pending" && "$(cat "$pending")" == "$(k get crd "$crd" -o jsonpath='{.metadata.uid}')" ]]; then
      fail "an earlier run flipped this cluster's Instance storage to v1 without finishing the overlap proof
(the old leader's beta status write and the new leader's v1 observation); recreate the rig cluster to run it again"
    fi
    "$@"
    exit $?
  fi

  ns="$(operator_namespace)"
  pod="$(instance_storage_etcd_pod)" ||
    fail "the storage flip drill needs a single kind API server and etcd member"
  # The baseline install waits for rollout, whose /readyz ping can pass before election.
  leader="$(wait_for_operator_leader "$ns" "$lease")" || fail "could not establish the baseline operator leader"
  original="$(k get "$beta" "$instance" -o jsonpath='{.spec.imageVersion}')" || fail "could not read the beta Instance"
  [[ -n "$original" ]] || fail "the seeded Instance must be ready for the flip"
  record_instance_storage_snapshot "$pod" "$ns" "$work" || fail "could not verify the rig's snapshot"
  k get crd "$crd" -o jsonpath='{.metadata.uid}' >"$pending" || fail "could not record the pending storage flip"

  # Pause the rollout so a status write after the flip can only come from the old leader.
  trap 'if [[ -n "$install_pid" ]]; then kill "$install_pid" 2>/dev/null || true; wait "$install_pid" 2>/dev/null || true; fi
        if [[ "$paused" == 1 ]]; then k -n "$ns" rollout resume "$deploy" >/dev/null 2>&1 || true; fi
        # A run that dies after a probe write must not leave the seeded Instance asking
        # for a version that does not exist: put back the one it was seeded with.
        if [[ -n "$probe" ]]; then
          k patch "$beta" "$instance" --type=merge -p "$(jq -nc --arg version "$original" '"'"'{spec:{imageVersion:$version}}'"'"')" >/dev/null 2>&1 ||
            warn "could not restore the seeded Instance'"'"'s imageVersion $original after a failed storage flip drill"
        fi' EXIT
  k -n "$ns" rollout pause "$deploy" || fail "could not keep the baseline operator running across the flip"
  paused=1
  "$@" &
  install_pid=$!
  k wait --timeout=120s --for='jsonpath={.spec.versions[?(@.storage==true)].name}=v1' "crd/$crd" ||
    fail "install did not switch the CRD to v1 storage"

  # The installer and this judge use separate clients. Wait until an actual beta write
  # is encoded as v1 by the kind API server before relying on the changed CRD.
  raw=
  for attempt in {1..30}; do
    probe="v0.0.0-instance-storage-$attempt"
    k patch "$beta" "$instance" --type=merge -p "{\"spec\":{\"imageVersion\":\"$probe\"}}" >/dev/null || fail "beta spec write failed after the flip"
    raw="$(MSYS_NO_PATHCONV=1 instance_storage_etcd "$pod" get "/registry/core.devicechain.io/instances/$instance" --print-value-only | jq -er '.apiVersion')" ||
      fail "could not read the Instance's stored encoding"
    [[ "$raw" == core.devicechain.io/v1 ]] && break
    sleep 1
  done
  [[ "$raw" == core.devicechain.io/v1 ]] || fail "a beta write did not persist as v1 (stored as $raw)"
  k wait "$beta/$instance" --timeout=60s --for="jsonpath={.status.version.requested}=$probe" ||
    fail "the old leader did not write status through beta after the storage flip"
  holder="$(read_lease_holder "$ns" "$lease")" || fail "could not check the operator leader after the old event"
  [[ "$holder" == "$leader" ]] || fail "the old event was observed after the leader changed"
  overlap_uid="$(k get "$beta" "$instance" -o jsonpath='{.metadata.uid}')" || fail "could not read the beta Instance UID"
  [[ -n "$overlap_uid" && "$(k get "$v1" "$instance" -o jsonpath='{.metadata.uid}')" == "$overlap_uid" ]] ||
    fail "the two endpoints did not return the same Instance during the flip"

  k -n "$ns" rollout resume "$deploy" || fail "could not start the new operator rollout"
  paused=0
  wait "$install_pid" || fail "dcctl install failed after resuming the operator rollout"
  install_pid=
  wait_for_operator_leader "$ns" "$lease" "$leader" >/dev/null || fail "could not establish the new operator leader"
  k patch "$beta" "$instance" --type=merge -p "$(jq -nc --arg version "$original" '{spec:{imageVersion:$version}}')" >/dev/null ||
    fail "could not restore the seeded Instance's requested version through beta"
  probe=""
  k wait "$v1/$instance" --timeout=60s --for="jsonpath={.status.version.requested}=$original" ||
    fail "the new leader did not observe the beta edit through v1"
  rm -f -- "$pending"
)

# assert_rollout_fence_dormant — the upgrade creates NOTHING of the rollout fence in the
# instance's database: no private schema, no table, no SECURITY DEFINER routine.
#
# 🔴 THE MIXED STATE IS THE POINT. dcctl provisions before the services roll, so the baseline's
# pods are still running then: a baseline automation pod refuses to start beside a definer
# routine its build has not approved, and a baseline user-management pod refuses every tenant
# purge over a table it cannot classify. Only the first `dcctl rollout-fence raise` creates the
# fence, once no baseline pod is left; this drill never raises, so there must be none of it.
assert_rollout_fence_dormant() {
  local pod schemas definers
  pod="$(pg_pod)"
  rdb_db="$(rdb_database "$pod" devices)"
  schemas="$(psql_rdb "$pod" "" "SELECT count(*) FROM pg_namespace WHERE nspname = 'dc_rollout_fence'" | tr -d '\r')"
  definers="$(psql_rdb "$pod" "" "SELECT count(*) FROM pg_proc WHERE prosecdef" | tr -d '\r')"
  [[ "$schemas" == 0 && "$definers" == 0 ]] ||
    fail "after the upgrade $rdb_db holds the rollout fence schema ($schemas) and $definers SECURITY DEFINER
routine(s). dcctl upgrade must leave the fence to the first raise: the baseline's pods, still running
while dcctl provisions, refuse a definer routine they have not approved (automation) and a table
they cannot classify (the tenant purge)."
  say "rollout fence dormant: $rdb_db holds no fence schema and no SECURITY DEFINER routine"
}

# ---------------------------------------------------------------------------
# recreate — the OTHER drill, for a baseline this release does not upgrade onto
# ---------------------------------------------------------------------------
#
# THE CLAIM: the unsupported upgrade REFUSES, for the right reason, says to destroy
# and bootstrap, and leaves the instance exactly as it found it.
#
# 🔴 THIS IS THE DRILL, NOT A SKIP, AND THE DIFFERENCE IS WHAT AN OPERATOR MEETS. The
# alternative on offer was to stand the gate down for a release that does not upgrade
# onto its predecessor. That would leave the one thing every operator on the old
# version is about to do — type `dcctl upgrade` — measured by nothing, on the release
# where it is guaranteed to fail. The refusal is a product surface: it is the sentence
# that tells them what to do instead, and if it says the wrong thing, or if the command
# gets far enough to move something before it stops, they find out on their own
# cluster.
#
# 🔴 THIS DRILL DELIBERATELY DOES NOT RUN `dcctl install` FIRST, though the documented
# procedure now begins with it and `cmd_upgrade` does exactly that. What is being
# measured here is the sentence an operator on $baseline_tag meets, and an install
# would change that sentence in both directions: it would move the cluster's operator,
# which is the thing the damage half asserts did NOT move, and it would settle the
# operator check the upgrade makes before it ever reaches the refusal this drill is
# about. A baseline this old carries no operator identity at all, so that check passes
# with a note and the refusal below is reached on its own merits — which is the
# reading this drill needs.
#
# 🔴 EVERY ASSERTION HERE IS A PAIR — THE REFUSAL, AND THE INSTANCE AFTERWARDS. A
# refusal on its own is satisfied by a command that fails for any reason at all,
# including one that fails HALF WAY THROUGH having already applied this release's
# operator over the live one. So the drill measures the refusal's REASON, and then
# measures the instance: still serving, still holding every seeded row, still on the
# same Helm revision, still running the same operator image.

# helm_fingerprint prints `<name> <revision> <status>` for every DeviceChain release in
# the cluster, sorted — what is installed here, as one comparable string.
#
# 🔑 A SET, NOT A NUMBER, AND THAT IS A WIDER CLAIM THAN THE ONE IT REPLACED. A revision
# read off a single named release answers "was this release upgraded in place"; it cannot
# see a release APPEARING. Once release names carry the instance, an upgrade that fails to
# find its release takes the install branch and stands up a parallel set of workloads
# beside the running ones — the release it was supposed to move is untouched, its revision
# is unchanged, and the old check would have reported no damage while the cluster held two
# instances. Comparing the whole set catches both.
#
# The answer is evidence about whether anything touched the releases, so an unreadable one
# is INCONCLUSIVE and must not read as "unchanged" — see the emptiness checks at both ends
# of the comparison. `helm list` rather than `helm status`: a release that is not there at
# all yields an empty selection rather than a non-zero exit, which those checks catch and
# name, where `helm status`'s error would have to be parsed. Include all statuses: a release left
# FAILED or PENDING by a half-run upgrade still has objects in the cluster, and a drill
# that only looked at healthy ones would call that damage invisible.
helm_fingerprint() {
  local out version
  # Expanded as ${a[@]+"${a[@]}"} below: an empty array under set -u is an
  # unbound-variable error on bash before 4.4 (macOS ships 3.2).
  local status_args=()
  version="$(helm version --short)" || fail "could not determine the Helm version"
  case "$version" in
    v3.*) status_args=(--all) ;;
    # Helm 4 removed --all and lists every status when no status filter is set
    # ("By default, it lists all releases in any status", helm list --help).
    v4.*) ;;
    *) fail "unsupported Helm version '$version'; cannot select every release status" ;;
  esac
  out="$(helm --kube-context "$kube_context" list -n "$helm_namespace" ${status_args[@]+"${status_args[@]}"} -o json)" ||
    fail "could not list the Helm releases in namespace $helm_namespace; the drill cannot
say whether the refused upgrade moved the release, which is not the same as saying it
did not."
  printf '%s' "$out" |
    jq -r --arg p "$helm_chart_prefix" \
      '[.[] | select(.chart | startswith($p)) | "\(.name) \(.revision) \(.status)"] | sort | .[]'
}

# operator_images prints `<deployment> <image>` per line for the operator's namespace,
# and refuses an empty answer for the reason cmd_operator does: `kubectl get` over a
# namespace that is not there exits 0 and prints nothing, so "no change" and "could
# not look" would be the same string.
operator_images() {
  local ns out
  ns="$(operator_namespace)"
  [[ -n "$ns" ]] || fail "backend/k8s/config/default/kustomization.yaml declares no namespace,
so this drill cannot tell whether the refused upgrade moved the operator."
  # shellcheck disable=SC2016  # $n is a GO TEMPLATE variable; shell must not expand it
  out="$(kubectl --context "$kube_context" -n "$ns" get deployments \
    -o go-template='{{range .items}}{{$n := .metadata.name}}{{range .spec.template.spec.containers}}{{$n}} {{.image}}{{"\n"}}{{end}}{{end}}')" ||
    fail "could not read the deployments in $ns, so this drill cannot say whether the
refused upgrade moved the operator."
  [[ -n "$out" ]] || fail "no deployment at all in namespace $ns, so there is no operator to
measure and 'unchanged' would mean 'could not look'. Either the namespace moved or the
baseline never installed one; neither is evidence about the refusal."
  printf '%s' "$out"
}

v117_fingerprint() {
  local releases operators ns
  releases="$(helm_fingerprint)" || fail "cannot read the v1.17 Helm revisions"
  operators="$(operator_images)" || fail "cannot read the v1.17 operator"
  [[ -n "$releases" && -n "$operators" ]] || fail "incomplete v1.17 fixture"
  printf '%s\n' "$releases" "$operators"
  k get instances.v1.core.devicechain.io "$instance" -o json |
    jq -ce --arg v "$baseline_tag" 'select(.spec.imageVersion == $v) | [.metadata.uid, .spec]' ||
    fail "cannot read the v1.17 Instance declaration"
  for ns in "$(operator_namespace)" "$(instance_namespace)"; do
    k -n "$ns" get pods -o json | jq -cer '
      [.items[] | select(.status.phase != "Succeeded") |
        select(.metadata.deletionTimestamp == null) |
        [.metadata.name, .metadata.uid, [.status.containerStatuses[]? | {ready, imageID}]]]
      | sort | select(length > 0 and all(.[]; (.[2] | length > 0) and all(.[2][]; .ready and (.imageID | length > 0))))' ||
      fail "unhealthy or unreadable v1.17 pods in $ns"
  done
}

cmd_v117_refusal() {
  [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 && -x "${DC_V117_REFUSAL_CLI:-}" ]] ||
    fail "v1.17 refusal requires the verified candidate handoff and v1.17 CLI"
  local baseline_tag=v1.17.0 baseline_dcctl="$DC_V117_REFUSAL_CLI" bulkroll=0
  local before after rc=0 log="$work/v117-install.log"
  cmd_up
  load_cluster_target
  cmd_verify
  # A fresh v1.17 install creates v1 storage and records its proof. The v2
  # installer itself checks that proof before it can report a bridge mismatch.
  k get crd instances.core.devicechain.io -o json |
    jq -e '.status.storedVersions == ["v1"] and [.spec.versions[] | select(.storage) | .name] == ["v1"]' >/dev/null
  k -n "$(operator_namespace)" get configmap dc-instance-storage-checkpoint -o json |
    jq -e '.data.origin == "fresh-v1" and .data.state == "complete"' >/dev/null
  before="$(v117_fingerprint)"
  "$target_dcctl" install local --yes --compact "${install_target[@]}" \
    --registry "$published_registry" --version "$upgrade_tag" >"$log" 2>&1 || rc=$?
  cat "$log"
  (cd "$repo_root/backend/cli" && go run ./internal/candidateverdict bridge-refusal "$instance" "$rc" "$log")
  cmd_verify
  after="$(v117_fingerprint)"
  [[ "$after" == "$before" ]] || fail "v2 install changed the refused v1.17 fixture"
  say "v1.17 bridge refusal passed with healthy pods and unchanged seeded reads"
}

cmd_recreate() {
  need_all
  [[ -s "$receipt" ]] || fail "$receipt is missing or empty; run 'up' first"
  load_cluster_target
  build_apiprobe
  load_exit_codes

  # 🔴 THE MIRROR OF cmd_upgrade'S GUARD, AND IT IS WHAT MAKES THE DECLARED POLICY
  # FALSIFIABLE RATHER THAN MERELY DECLARED. This drill requires a refusal; run it
  # against a baseline that upgrades cleanly and it fails, loudly, naming the policy
  # line that sent it here. That is the check on the file.
  local drill
  drill="$(upgrade_mode)"
  [[ "$drill" == recreate ]] || fail "hack/upgrade-baseline-policy does not declare
$baseline_tag recreate-only (its ceiling is $(recreate_ceiling)), so this baseline is
expected to upgrade and the refusal this drill requires would be a defect. Run 'upgrade'."

  say "THE RECREATE DRILL — $baseline_tag is not upgradeable onto this release; does the
refusal an operator meets say so, and does it damage anything?"

  resolve_upgrade_target
  build_target_dcctl

  # Read BEFORE the command, so "unchanged" is a comparison rather than an assumption.
  local releases_before images_before
  releases_before="$(helm_fingerprint)"
  [[ -n "$releases_before" ]] || fail "there is no release from a chart named
$helm_chart_prefix* in namespace $helm_namespace, so the baseline is not installed and
there is nothing for a refused upgrade to damage. Run 'up' first."
  images_before="$(operator_images)"
  note "before: $(printf '%s' "$releases_before" | tr '\n' ';')"

  say "dcctl upgrade — the command an operator on $baseline_tag types, which must REFUSE"
  local out rc=0
  # 2>&1 into a variable: the refusal is the measurement, and a message that went only
  # to the terminal is a measurement the drill cannot make. It is echoed afterwards so
  # the log still carries it.
  out="$("$target_dcctl" upgrade local "$instance" \
    ${instance_target[@]+"${instance_target[@]}"} \
    --registry "$target_registry" --version "$target_tag" 2>&1)" || rc=$?
  printf '%s\n' "$out" | sed 's/^/    /'

  if [[ $rc -eq 0 ]]; then
    fail "THE UPGRADE SUCCEEDED, and this release is declared not to upgrade onto
$baseline_tag. One of the two is wrong and both readings are findings: either
hack/upgrade-baseline-policy names a ceiling that is no longer true — in which case
delete the line or lower it, and this baseline goes back to the DATA drill — or an
upgrade that cannot work reported success, which is the worse of the two."
  fi

  # 🔴 ASSERT THE REASON, NOT THAT THERE IS ONE. Every failure of this command exits
  # non-zero: an unreachable cluster, a missing kubeconfig, a chart that will not
  # render. A drill satisfied by "it failed" would hold just as well against a release
  # that had lost the refusal entirely and was merely failing to connect.
  # 🔴 `dcctl install` IS IN THE LIST, AND IT IS THE ONE THAT KEEPS THE CONTROL HONEST.
  # The other three strings were all emitted by the PRE-SPLIT refusal too, so a build
  # that regressed to the old two-command advice would have satisfied this loop
  # completely — a control that greps for strings several refusals share is worth less
  # than it looks. The recipe an operator is given now has three commands in it, and the
  # middle one is the cluster's; asserting it is what makes this control specific to the
  # refusal it is named after.
  local want
  for want in \
    "DOES NOT UPGRADE ONTO ITS PREDECESSOR" \
    "dcctl destroy" \
    "dcctl install" \
    "dcctl bootstrap"; do
    [[ "$out" == *"$want"* ]] ||
      fail "the upgrade was refused, but NOT with the refusal this drill is about: its
message does not contain '$want'. A refusal for another reason is not a control — it
would hold just as well against a build where the pre-declaration refusal has stopped
working, and it leaves an operator on $baseline_tag without the one sentence that
tells them what to do instead."
  done

  # 🔴 AND IT MUST NOT HAVE TAKEN THE TYPO BRANCH. The instance is right there; being
  # told to check the name is the defect this drill's Go half was written to fix, and
  # the two messages are otherwise both "a refusal".
  [[ "$out" != *"Check the name"* ]] ||
    fail "the refusal told the operator to check the name, for an instance that is
installed in this cluster. That is the reading this release replaced: the name is
correct, the cluster is correct, and the advice cannot be acted on."
  say "REFUSED, FOR THE RIGHT REASON — and it named destroy + install + bootstrap as the way through"

  # 🔴 AND THE UNSTAMPED NOTE, WHICH IS THE ONLY PLACE ANYTHING MEASURES IT. The operator
  # check has three answers and this drill is the one live run that reaches the middle
  # one: a baseline cluster carries both definitions and no identity, because the stamp
  # postdates it. Every piece of prose in this rig, in the gate and in the published
  # documentation leans on that answer being PROCEED-WITH-A-NOTE rather than a refusal —
  # and until this assertion existed, nothing anywhere would have noticed it becoming a
  # refusal. A build that made it one would fail the string check above instead, with a
  # message about the wrong refusal, which is a confusing way to learn it.
  [[ "$out" == *"carries no identity"* ]] ||
    fail "the refusal did not carry the unstamped-operator NOTE. A cluster built by
$baseline_tag has the operator's definitions and no identity stamp, so the check is
supposed to say so and carry on — that is the documented behaviour for an operator
somebody installed by hand, and this is the only run that exercises it. Either the note
stopped being printed, or the unstamped case stopped being permissive; the second is a
policy change and belongs in the documentation before it belongs in the code."

  # --- and now: did it damage anything? -------------------------------------
  say "THE OTHER HALF — the instance must be exactly as it was a minute ago"

  local releases_after images_after
  releases_after="$(helm_fingerprint)"
  # 🔴 EMPTINESS IS CHECKED AT BOTH ENDS, AND THE SECOND ONE IS NOT REDUNDANT. Two empty
  # strings compare EQUAL, so a fingerprint that could not be read after the command would
  # match a fingerprint that could not be read before it and the comparison below would
  # report "unchanged" — a gate that passes precisely when it has learned nothing. The
  # check above proves the baseline WAS installed; this one proves the answer after is an
  # observation rather than a silence.
  [[ -n "$releases_after" ]] || fail "no release from a chart named $helm_chart_prefix* is
in namespace $helm_namespace any more. The baseline was there a moment ago, so either the
refused upgrade removed it or this drill can no longer see it — and neither is a refusal
that damaged nothing."
  [[ "$releases_after" == "$releases_before" ]] ||
    fail "the refused upgrade MOVED THE HELM RELEASES.
before: $releases_before
after:  $releases_after
A refusal that has already rolled the services, or installed a second release beside the
one that was here, is not a refusal; an operator who typed this would have a damaged
instance and a message telling them nothing happened."
  images_after="$(operator_images)"
  # 🔴 THE BACKTICKS BELOW ARE ESCAPED AND HAVE TO BE. Inside a double-quoted shell
  # string a backtick is COMMAND SUBSTITUTION, so an unescaped `dcctl upgrade` in a
  # failure message is a rig that RUNS the command it is describing at the moment it
  # tries to report on it. shellcheck does not catch this at the threshold this repo
  # gates on (SC2006 is `style`), and it was written unescaped here first.
  [[ "$images_after" == "$images_before" ]] ||
    fail "the refused upgrade MOVED THE OPERATOR:
  before: $images_before
  after:  $images_after
🔴 AND THIS RELEASE SAYS IT CANNOT HAPPEN, WHICH IS WHY THE CHECK IS WORTH MORE NOW
THAN IT WAS. \`dcctl upgrade\` applied the operator overlay itself once, early enough
that a refusal landing after it left this release's controller reconciling the
previous release's instance. It no longer applies the overlay at all — the operator
is \`dcctl install\`'s, and this drill never runs that command. So the claim being
measured here is not 'the refusal stopped in time' but 'this verb cannot move the
operator', and a difference is evidence that it still can."
  note "unchanged: $(printf '%s' "$releases_after" | tr '\n' ';'), operator $images_after"

  # The API is asked LAST of the three, because it is the slowest and the other two
  # localise a failure better. A refusal that rolled nothing cannot have taken the
  # instance down, so this is the claim's floor rather than its point.
  wait_for_every_api

  local rc2=0
  run_verify || rc2=$?
  if [[ $rc2 -eq $APIPROBE_EXIT_SETUP ]]; then
    fail "THE DAMAGE CHECK COULD NOT RUN, and this says NOTHING either way (apiprobe exit
$rc2 = SETUP). The refusal was measured; whether the instance is intact was not."
  fi
  [[ $rc2 -eq 0 ]] ||
    fail "rows written on $baseline_tag did NOT survive a REFUSED upgrade (apiprobe exit
$rc2). Nothing was supposed to happen at all: the command stopped before its first
write. Read apiprobe's output above — $APIPROBE_EXIT_MISSING is a row gone,
$APIPROBE_EXIT_MISMATCH a field rewritten, $APIPROBE_EXIT_SHAPE a query the schema no
longer accepts, $APIPROBE_EXIT_DENIED a token the instance would not accept."

  record_drill_ran recreate
  say "RECREATE DRILL PASSED — the unsupported upgrade refused with the recreate
instruction, moved neither the release nor the operator, and left every seeded row
exactly as it was."
}

# ---------------------------------------------------------------------------
# which drill ran
# ---------------------------------------------------------------------------

record_drill_ran() {
  printf '%s %s\n' "$1" "$baseline_tag" >"$ran_file"
}

claims_binding() {
  local session
  session="$(cat "$work/claims-session")" && [[ "$session" =~ ^[a-f0-9]{32}$ ]] ||
    fail "missing claims session from up"
  printf 'claims %s %s.%s %s' "$baseline_tag" "${GITHUB_RUN_ID:-local}" "${GITHUB_RUN_ATTEMPT:-0}" "$session"
  if [[ -n "${DC_CLAIMS_PART:-}" ]]; then printf ' %s' "$DC_CLAIMS_PART"; fi
}

# The local all command checks the main drill before the later phases run.
cmd_ranwhat() {
  local want expected
  resolve_baseline_tag
  want="$(upgrade_mode)"
  check_drill_ran "$want"
  if [[ "$bulkroll" == 1 ]]; then
    [[ "$want" == data ]] || fail "BULKROLL requires the data drill"
    cmd_bulkroll_verdict
  fi
  if [[ "$want" == data && "${1:-}" != drill ]]; then
    expected="$(claims_binding)" || fail "cannot identify this claims session"
    [[ -s "$work/claims-ran" && "$(<"$work/claims-ran")" == "$expected" ]] ||
      fail "CLAIMS DID NOT PASS for this data drill, baseline and run"
    say "DRILLED: claims passed for this session"
  fi
}

cmd_bulkroll_verdict() {
  local expected
  expected="$(claims_binding)" || fail "cannot identify this bulkroll session"
  [[ "$bulkroll" == 1 && -s "$work/bulkroll/passed" && "$(<"$work/bulkroll/passed")" == "$expected" ]] ||
    fail "BULKROLL DID NOT PASS for this data drill, baseline and run"
}

# check_drill_ran refuses a run in which NEITHER drill happened.
#
# 🔴 THE FAILURE IT EXISTS FOR IS A GREEN THAT DRILLED NOTHING. Two conditional paths
# in the workflow means two conditions, and both being false skips every expensive
# step and reports success — the same shape as `scope` producing no usable answer,
# which the gate job already refuses to pass on. This is that refusal for the drill.
check_drill_ran() {
  local want="$1" ran
  [[ -s "$ran_file" ]] || fail "NEITHER DRILL RAN. This run's baseline is $baseline_tag and
hack/upgrade-baseline-policy selects the '$want' drill for it, but no phase recorded
having performed one. A gate that reports success without drilling is the failure this
whole rig exists to prevent — read the steps above for which were skipped and why."
  ran="$(cat "$ran_file")"
  [[ "$ran" == "$want $baseline_tag" ]] || fail "THE DRILL THAT RAN IS NOT THE ONE THIS RUN
SELECTED. Recorded: '$ran'. Selected: '$want $baseline_tag'. Either a marker from an
earlier session survived into this one — 'up' removes it, so this run did not start
there — or the phase that ran disagreed with hack/upgrade-baseline-policy. Neither is a
result."
  say "DRILLED: the '$want' drill ran against baseline $baseline_tag"
}

# ---------------------------------------------------------------------------
# reaching Postgres — for ONE control, and deliberately for no phase
# ---------------------------------------------------------------------------
#
# Every other thing this rig does goes through the platform's own API, on purpose:
# what an operator gets is what a client can read, and a drill that reads around
# the API measures something nobody uses. The exception is the READ-SWEEP CONTROL,
# and it has to be an exception.
#
# 🔴 THE DAMAGE THAT CONTROL NEEDS CANNOT BE DONE THROUGH THE API. It is the exact
# state a v0.12.x instance was left in by the release that shipped the geometry
# archive without its backfill: fence-set snapshots that name their geometry by a
# content address, holding NO address. No mutation produces that — the platform
# only ever writes the current shape — and no fixture reproduces it, because the
# whole point is that it is what the PREVIOUS release wrote. So the control writes
# it directly, and the sweep is then asked to notice.
#
# `-U postgres` over the pod's own socket: peer authentication inside the
# container, so this needs no credential out of the instance Secret. The DR drill
# reaches its stores the same way for its WAL switch.

# pg_pod resolves the relational Postgres pod through the `dc-postgresql` SERVICE,
# not through a pod label. Ported from dr-rig.sh, where the reasoning is recorded
# at length: the label this would otherwise select on was authored by the OpenTofu
# module for the old single-node StatefulSet, and the CloudNativePG topology
# carries `cnpg.io/*` labels instead — so a label lookup breaks on a topology
# change that is invisible from here, while the service name is what both
# topologies agree on.
#
# `|| fail` inside the command substitution is load-bearing for the same reason it
# is there: bash suppresses errexit for the dynamic extent of `$(...)`, so a jq
# failure yields an EMPTY STRING, which the refusal below would otherwise report as
# "no ready pod" — a parse failure wearing the costume of an absent object.
pg_pod() {
  local slices pod
  slices="$(kubectl --context "$kube_context" -n dc-system get endpointslices \
    -l "kubernetes.io/service-name=dc-postgresql" -o json)" ||
    fail "could not list endpointslices for the dc-postgresql service"
  # `.conditions.ready != false` rather than `== true`: the EndpointSlice API says
  # a nil `ready` must be read as ready.
  pod="$(printf '%s' "$slices" |
    jq -r 'first(.items[].endpoints[]
             | select(.conditions.ready != false)
             | .targetRef.name // empty)')" ||
    fail "could not parse the endpointslices for dc-postgresql (jq failed)"
  if [[ -z "$pod" || "$pod" == "null" ]]; then
    fail "no READY pod backs dc-postgresql in dc-system; the control cannot be armed,
which says nothing about the sweep in either direction."
  fi
  printf '%s' "$pod"
}

# rdb_database finds the database HOLDING A NAMED TABLE, and refuses anything but
# exactly one.
#
# 🔴 THE OBVIOUS VERSION IS WRONG, AND IT WAS WRITTEN FIRST: "the first non-template
# database that is not `postgres`". On the very first real instance this ran against,
# that picked `devicechain` — an empty database that merely sorts before `upgrig`,
# which is where the platform actually lives. The whole control would then have armed
# nothing, in a database with no tables at all, and reported that the sweep had failed
# to notice.
#
# So it asks the question whose answer cannot be a coincidence: which database contains
# this table. Zero and two are both refusals, because both mean the assumption behind
# the query is wrong and neither can be resolved by picking one.
#
# ⚠️ The database is NOT named after the product. It is named after the INSTANCE, so it
# moves with $instance and with whatever a future chart decides — which is the second
# reason not to write a name down here.
rdb_database() {
  local pod="$1" table="$2" all d hits=() n
  local dbs=()
  all="$(kubectl --context "$kube_context" -n dc-system exec -i "$pod" -- \
    psql -U postgres -d postgres -Atqc \
    "SELECT datname FROM pg_database WHERE datistemplate = false AND datname <> 'postgres'")" ||
    fail "could not list databases on $pod"

  # 🔴 mapfile, NOT `while read … <<<"$all"`, AND THE DIFFERENCE IS A LIVE FINDING.
  # `kubectl exec -i` forwards STDIN, and inside a while-read loop the stdin it
  # forwards is the loop's own input — so the first iteration swallowed the rest of
  # the database list and the loop ended after one. On the first cluster run of this
  # control that meant only `devicechain` was ever examined, `upgrig` (where the
  # platform actually lives) was never reached, and the rig reported that NO database
  # held the table. mapfile consumes the here-string itself, so the loop body has no
  # stdin to eat.
  #
  # 🔑 It failed LOUDLY, which is the only reason it took minutes rather than a
  # release: the refusal below asks "which database holds this table" and answers
  # zero, instead of a heuristic quietly picking the one database it managed to see.
  mapfile -t dbs <<<"$all"
  for d in "${dbs[@]}"; do
    [[ -n "$d" ]] || continue
    if [[ "${DC_UPGRADE_MULTIPLE_INSTANCES:-0}" == 1 && "$d" != "$instance" ]]; then continue; fi
    n="$(kubectl --context "$kube_context" -n dc-system exec -i "$pod" -- \
      psql -U postgres -d "$d" -Atqc \
      "SELECT count(*) FROM information_schema.tables WHERE table_name = '$table'")" || continue
    [[ "$n" == "0" ]] || hits+=("$d")
  done

  if [[ ${#hits[@]} -eq 0 ]]; then
    fail "no database on $pod holds a table named $table.
Databases seen: $(printf '%s' "$all" | tr '\n' ' '). The control cannot be armed, which
says nothing about the sweep in either direction."
  fi
  if [[ ${#hits[@]} -gt 1 ]]; then
    fail "${#hits[@]} databases on $pod hold a table named $table (${hits[*]}).
Picking one would be a guess, and a guess that arms a control in the wrong database
reports a finding about the sweep that is really a fact about this script."
  fi
  printf '%s' "${hits[0]}"
}

# psql_rdb runs one statement against the platform database and REFUSES a silent
# no-op.
#
# 🔴 `UPDATE ... WHERE <no row matches>` exits 0 and prints `UPDATE 0`. A control
# armed that way damages nothing, the sweep then passes, and the run reports that
# the control did not hold — a conclusion about the sweep drawn from a fact about
# the WHERE clause. So the caller states how many rows it expects to touch, and a
# different number stops the rig where the mistake is.
psql_rdb() {
  local pod="$1" want="$2" sql="$3" out
  out="$(kubectl --context "$kube_context" -n dc-system exec -i "$pod" -- \
    psql -U postgres -d "$rdb_db" -Atqc "$sql")" ||
    fail "psql failed on $pod: $sql"
  if [[ -n "$want" && "$out" != "$want" ]]; then
    fail "the control's own SQL did not do what it claimed: expected '$want', got '$out'.
Nothing is proved in either direction — this is the rig failing to set up its own
control, not a finding about the platform."
  fi
  printf '%s' "$out"
}

# ---------------------------------------------------------------------------
# verify — the positive result
# ---------------------------------------------------------------------------

# run_verify runs the probe and RETURNS its exit code without deciding what the
# code means. The same code is a pass in one phase and a failure in another, so
# the caller decides — the DR drill learned this the same way. Any arguments are
# passed on to `apiprobe verify`.
run_verify() {
  local rc=0 admin_pw=""
  # A receipt that records admin-plane rows (the single sign-on connection) is read back
  # as the superuser, so verify needs that password. It is fetched ONLY for such a
  # receipt: the baseline seeded it, and a baseline with no such rows has nothing to
  # read, so a password lookup that could fail has no business gating its verify.
  if grep -qs '"admin":' "$receipt"; then
    admin_pw="$(superuser_password)" || fail "the receipt records admin-plane rows, which verify reads as the
superuser, and the superuser's password could not be settled (see above)"
  fi
  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" verify --receipt "$receipt" \
    --server "$api_server" --scheme "$api_scheme" "$@" || rc=$?
  return "$rc"
}

# verify_auth_window is the retry budget verify is given for a token the upgraded
# platform refuses with 401, or a sign-in it refuses (apiprobe verify --auth-window).
#
# 🔑 ONLY AN UPGRADE THAT REPLACES THE SIGNING KEY HAS ANYTHING TO RIDE OUT. The
# release after v0.17.0 deletes every stored signing key and mints a new one, so for
# the seconds the old user-management pod takes to stop, two pods publish DIFFERENT
# keys, and a service that refetches its key set from the old one refuses a token the
# new one has just issued. That pod runs the BASELINE's code, so nothing this release
# ships can close the window; each service picks the new key up within a second of
# the old pod stopping (core/auth's jwksRefreshInterval), and the drill has to wait
# for that rather than report the refusal as a finding.
#
# 45s: the v0.17.0 chart gives that pod terminationGracePeriodSeconds 30, plus the
# validators' 1s refetch interval, a retry delay and a sign-in round trip. 30s would
# sit exactly on the pod's own hard stop.
#
# 🔴 EVERY LATER BASELINE GETS ZERO — no retries, the first 401 is DENIED. Such a
# baseline already holds the key the upgrade keeps, so no rotation is crossed, and a
# retry there is itself the defect: a validator that stopped refetching promptly would
# pass the drill green behind a column of retry lines. The first baseline cut after
# the rotation turns the window off by itself; a baseline sorting above v0.17.0 is
# taken to carry the new key.
#
# A prerelease is compared as the release it precedes: `sort -V` puts v0.17.0-rc.3
# ABOVE v0.17.0, which would give an explicit DC_BASELINE_TAG=v0.17.0-rc.3 no window
# although it predates the rotation just as v0.17.0 does.
signing_key_replaced_after=v0.17.0
verify_auth_window() {
  local release="${baseline_tag%%-*}" lowest
  lowest="$(printf '%s\n%s\n' "$release" "$signing_key_replaced_after" | sort -V | sed -n 1p)"
  if [[ "$lowest" == "$release" ]]; then
    printf '45s'
  else
    printf '0s'
  fi
}

# drill_verify is THE DRILL's call to apiprobe verify: run_verify with the retry window
# this baseline's upgrade is owed, returning apiprobe's exit code undecided.
#
# 🔴 It is a function of its own so that selftest can drive the SAME call cmd_verify
# makes against a stub apiprobe and see the flag ARRIVE. Pinning verify_auth_window's
# value alone left the one line that hands it on unwatched: dropping it kept the
# selftest green and the "retried for 45s" note printing, while verify ran with no
# window — which the kind drill would catch only when the rotation race happened to
# land, i.e. sometimes.
# shellcheck disable=SC2120 # cmd_verify passes its arguments through building_probe.
drill_verify() {
  run_verify --auth-window "$(verify_auth_window)" "$@"
}

# authored_via_expected prints the save door every seeded profile version must read after the upgrade, and
# nothing when there is none to require: UNKNOWN when the deployed tree serves DeviceProfileVersion.authoredVia
# and the baseline's did not, because the baseline published those versions before doors were recorded.
# A baseline that records doors published the seed's versions through one, which this check does not model.
authored_via_expected() {
  local new="$repo_root/backend/services/device-management/graphql/schema.graphql"
  local old="$baseline_src/backend/services/device-management/graphql/schema.graphql"
  authored_via_served "$new" || return 0
  [[ -f "$old" ]] || { echo "no baseline schema at $old to say whether $baseline_tag recorded save doors" >&2; return 1; }
  authored_via_served "$old" && return 0
  printf 'UNKNOWN'
}

# authored_via_served <schema file> says whether its DeviceProfileVersion type declares authoredVia.
authored_via_served() {
  awk '/^type DeviceProfileVersion[ {]/{in_type=1; next} in_type && /^}/{exit} in_type && /^[[:space:]]+authoredVia:/{found=1; exit}
    END { exit found ? 0 : 1 }' "$1"
}

cmd_verify() {
  need_all
  [[ -s "$receipt" ]] || fail "$receipt is missing or empty; run 'up' then 'upgrade' first"
  build_apiprobe
  load_exit_codes

  say "THE DRILL — did every row written on $baseline_tag survive the upgrade?"
  [[ -n "$baseline_tag" ]] || fail "verify was asked before the baseline was resolved, so
there is no telling whether this upgrade replaced the signing key."
  local window
  window="$(verify_auth_window)"
  note "a token refused with 401 is retried for $window (0s: not at all), because the
upgrade from $baseline_tag $([[ "$window" == 0s ]] && printf 'keeps' || printf 'replaces') the signing key"
  local rc=0 doors door_args=()
  doors="$(authored_via_expected)" || fail "cannot tell whether $baseline_tag recorded save doors (above)"
  if [[ -n "$doors" ]]; then
    door_args=(--authored-via "$doors")
    note "$baseline_tag recorded no save doors, so every seeded profile version must read authoredVia [$doors]"
  fi
  building_probe verify drill_verify ${door_args[@]+"${door_args[@]}"} || rc=$?

  # 🔴 INCONCLUSIVE IS NOT A FINDING, and this rig used to say it was: every
  # non-zero code got the same "rows did NOT survive" headline, including the one
  # whose own legend two lines below read "says nothing either way". That was
  # measured — a receipt written by a different build of apiprobe exited SETUP and
  # was announced as data loss, complete with the failure taxonomy.
  #
  # It matters most exactly where this rig is heading. A blocking gate that
  # reports "the upgrade lost data" when it could not run gets a release stopped
  # for a reason nobody can act on, and teaches everyone to read past the headline
  # — which is the same as not having one.
  #
  # The taxonomy is imported (load_exit_codes) rather than repeated so this cannot
  # drift from apiprobe's own codes. Having imported it, BRANCH on it.
  if [[ $rc -eq $APIPROBE_EXIT_SETUP ]]; then
    fail "THE DRILL COULD NOT RUN, and this says NOTHING about the upgrade either way
(apiprobe exit $rc = SETUP). No claim is made here: no row was shown to survive, and
no row was shown to be lost. Read apiprobe's output above for what stopped it — a
receipt from another build, an unreachable API, a tenant that could not be resolved.
Fix that and run 'verify' again; the cluster is still up and still upgraded."
  fi

  # A refused token is a finding, but not about the ROWS: the refused query was never
  # evaluated, so the "did NOT survive" headline below would claim a data loss nobody
  # observed.
  if [[ $rc -eq $APIPROBE_EXIT_DENIED ]]; then
    fail "THE UPGRADED PLATFORM REFUSED A FRESHLY SIGNED-IN TOKEN with 401 (apiprobe exit
$rc = DENIED; retry window $window). The refused read was never evaluated: rows before
it (their 'ok' lines above) read back unchanged, and nothing is claimed about the rest.
Authentication did not settle across the upgrade: a key set that never publishes the
new signing key, or a service that never refetches it. Read apiprobe's output above for
the endpoint and every retry."
  fi

  if [[ $rc -ne 0 ]]; then
    fail "rows written on $baseline_tag did NOT survive the upgrade (apiprobe exit $rc).
Read apiprobe's output above, and note that the code says which KIND of defect:
  $APIPROBE_EXIT_MISSING  a row is GONE — a migration dropped data, and a schema-only diff cannot see it
  $APIPROBE_EXIT_MISMATCH a field CHANGED — a migration rewrote data, which is the failure this drill exists for
  $APIPROBE_EXIT_SHAPE  the QUERY was rejected — the schema moved; the row may be perfectly intact"
  fi
  say "DRILL PASSED — every row written by $baseline_tag reads back unchanged from the working tree"
}

# ---------------------------------------------------------------------------
# readsweep — the half a round trip cannot reach
# ---------------------------------------------------------------------------
#
# verify asks 24 questions, and every one of them is "fetch the row I just wrote,
# by its token". Against the served schemas that is 24 of about 124 query fields.
# So its guarantee is the narrow one — EVERY ROW YOU WROTE READS BACK UNCHANGED —
# and everything the platform DERIVES from a write sits outside it.
#
# 🔴 THAT IS NOT A HYPOTHETICAL GAP; THIS DRILL HAS ALREADY PASSED THROUGH IT. The
# release that shipped content-addressed fence geometry shipped no backfill for the
# snapshots already stored, so an upgraded instance stopped matching geofence rules.
# The drill seeded a fence (it has, since v0.12.1), the seed minted a fence-set
# version, the upgrade left that version pointing at nothing — and the fence ROW was
# untouched, so verify read it back perfectly and the run was green. Adding another
# entity to the table would not have changed that. A round trip of one's own writes
# cannot see a derived artifact go stale.
#
# So this phase asks the OTHER question: does everything the platform serves about
# these rows still answer at all? Not whether values are unchanged — verify owns
# that, and it owns it better, having a receipt from before the upgrade to compare
# against. Just that no door ERRORS. It is a low bar that a snapshot hydrating
# through rows nobody migrated cannot clear.
#
# The doors are derived from the SERVED SDL rather than listed, because the listed
# half is the half that was complete and still missed this.

run_readsweep() {
  local rc=0 deployed_areas
  set_deployed_areas
  "$apiprobe" readsweep --deployed-areas "$deployed_areas" --receipt "$receipt" --schemas "$repo_root/backend/services" \
    --server "$api_server" --scheme "$api_scheme" || rc=$?
  return "$rc"
}

cmd_readsweep() {
  need_all
  [[ -s "$receipt" ]] || fail "$receipt is missing or empty; run 'up' then 'upgrade' first"
  build_apiprobe
  load_exit_codes

  say "THE READ SWEEP — does everything the platform SERVES about those rows still answer?"
  # --schemas points at the WORKING TREE, which after 'upgrade' is what is deployed.
  # Pointing it at the baseline tree would sweep the doors the OLD release served,
  # which is the wrong question and would report every door the release ADDED as a
  # finding.
  local rc=0
  run_readsweep || rc=$?

  if [[ $rc -eq $APIPROBE_EXIT_SETUP ]]; then
    fail "THE READ SWEEP COULD NOT RUN, and this says NOTHING either way (apiprobe exit
$rc = SETUP). No door was shown to answer and none was shown to fail."
  fi
  if [[ $rc -ne 0 ]]; then
    fail "doors the platform SERVES stopped answering after the upgrade (apiprobe exit $rc).
Note what this is NOT: verify has already passed, so the rows are present and
unchanged, and the sweep builds its documents FROM the served schema, so they are
valid. Present rows, a valid query, and an error is the signature of a STORED SHAPE
the new release can no longer make sense of — a snapshot naming rows that were never
migrated, a document decoded into a struct that moved. Start at the migrations the
release adds, and at what they do NOT rewrite."
  fi
  say "READ SWEEP PASSED — every door the deployed schemas serve still answers"
}

# ---------------------------------------------------------------------------
# tablesweep — is "one of every entity" actually TRUE?
# ---------------------------------------------------------------------------
# apiprobe's entities.go is a coverage CLAIM, written as data so a missing entity is an
# absent row somebody can count. Nobody has ever counted it. A tenant-scoped table that
# no entity writes to is invisible from the API side by construction — there is no query
# that returns "the rows you did not create" — so the claim has been asserted for as long
# as the tool has existed and checked exactly never.
#
# 🔴 IT NEEDS ITS OWN TENANT, AND THE REASON IS ALREADY WRITTEN IN THIS FILE'S OWN
# SUMMARY: "entities $baseline_tag could not express were skipped by name and nothing
# here speaks for them". The drill's seed runs against the BASELINE, so a table belonging
# to an entity that release cannot create is legitimately empty — for a reason that
# changes every time the baseline moves. A coverage result that means something different
# each release is not a coverage result.
#
# So this seeds a SECOND tenant against the UPGRADED instance, with no --baseline-schemas
# and therefore no skips, and sweeps that one. The measurement is then about the release
# under test and nothing else. It closes the gap the summary names, and it buys a second
# finding on the way: that the upgraded release can still CREATE one of every entity,
# which no other phase asks.
#
# It runs after readsweep, so a failure here can never be confused for one: verify and
# the sweep have already passed, which means the finding is about this tool's reach and
# not about the instance's data.

# pg_credentials prints "<user> <secret>" for the tenant deletion login on the relational
# store.
#
# 🔴 NEITHER THE STORE'S OWNER NOR THE INSTANCE'S LOGIN. Each instance's database refuses
# CONNECT to every login that is not its own, the store's owner included, and the instance's
# login cannot read device-management's or command-delivery's schema. The tenant deletion
# login reads the rows of every area. The Secret is dcctl's, in the instance's namespace.
pg_credentials() {
  local secret="dci-${instance}-rdb-tenant-purge" user
  user="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get secret "$secret" \
    -o jsonpath='{.data.username}' 2>/dev/null | base64 -d)" || true
  [[ -n "$user" ]] || fail "Secret $(instance_namespace)/$secret carries no username, so nothing can connect
as this instance — which says nothing about coverage in either direction."
  printf '%s %s' "$user" "$secret"
}

# pf_port_from reads the local port out of kubectl's own output.
#
# Its own function purely so the self-test can exercise it: a regex that stops matching
# does not error, it returns nothing — and pg_forward would then spend thirty seconds
# waiting and report "could not open a port-forward" about a port-forward that was open
# the whole time. That is a broken instrument reporting a finding, which is the failure
# this whole drill exists to make impossible.
pf_port_from() {
  sed -n 's/^Forwarding from 127\.0\.0\.1:\([0-9]\{1,\}\).*/\1/p' "$1" | sed -n 1p
}

# pg_forward opens a port-forward to the relational store and sets pf_port to the local
# port. NOT for use in a command substitution (see pf_pid above).
#
# A RANDOM local port (`:5432`), not a fixed one: a fixed port collides with whatever a
# developer already has forwarded, and the collision surfaces as an authentication
# failure against somebody else's database — a wrong answer, not an error.
pg_forward() {
  local port="" i
  : > "$pf_log"
  kubectl --context "$kube_context" -n dc-system \
    port-forward "svc/dc-postgresql" ":5432" > "$pf_log" 2>&1 &
  pf_pid=$!

  for ((i = 0; i < 60; i++)); do
    port="$(pf_port_from "$pf_log")"
    [[ -n "$port" ]] && break
    # If kubectl has already died there is nothing to wait for, and waiting the full
    # thirty seconds would report a timeout for what was an immediate refusal.
    kill -0 "$pf_pid" 2>/dev/null || break
    sleep 0.5
  done

  if [[ -z "$port" ]]; then
    stop_forward
    fail "could not open a port-forward to dc-postgresql in dc-system. kubectl said:
$(sed -n '1,10s/^/    /p' "$pf_log")"
  fi
  pf_port="$port"
}

stop_forward() {
  [[ -n "${pf_pid:-}" ]] || return 0
  kill "$pf_pid" 2>/dev/null || true
  wait "$pf_pid" 2>/dev/null || true
  pf_pid=""
}

cmd_tablesweep() {
  local deployed_areas
  set_deployed_areas
  need_all
  build_apiprobe
  load_exit_codes

  say "THE TABLE SWEEP — is \"one of every entity\" actually true?"

  # No --baseline-schemas: this seed is against the UPGRADED release, so nothing is
  # skipped and the coverage measured is the release's own.
  # The superuser was seeded by the BASELINE — the upgrade did not reseed it — so the
  # password is the one the baseline's release seeded. See superuser_password.
  local admin_pw
  admin_pw="$(superuser_password)" || fail "could not settle the superuser password the baseline seeded (see above)"

  # The single sign-on connection needs a provider the instance can reach, and unlike the
  # baseline seed this one ALWAYS gets it: the instance is running the release under test,
  # which can create a connection, and the two tables that hang off one are covered only if
  # it does. See "a stub identity provider" above for what is stood up and why it is here.
  say "standing up the stub identity provider the sweep tenant's single sign-on connection is seeded against"
  idp_stub_up
  # No unverified-artifact edit here: this seed runs against the release under test, which
  # serves the signer registry, so it signs the artifact it assigns and the instance stays at
  # the shipped default (the upgrade re-rendered away any edit the baseline seed needed).
  wait_for_every_api
  local idp_args=()
  mapfile -t idp_args < <(idp_seed_args)

  # The services have just restarted, and device-management refuses building writes until it
  # has confirmed that every pod runs one release. The wait covers that refusal only.
  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" seed --instance "$instance" --receipt "$sweep_receipt" \
    --tenant "$sweep_tenant" --deployed-areas "$deployed_areas" \
    --server "$api_server" --scheme "$api_scheme" --wait-building-writes \
    "${idp_args[@]}" ||
    fail "the UPGRADED release could not create one of every entity (apiprobe exit $?).
This is a finding about the release, not about the upgrade: verify and the read sweep
have already passed, so the rows carried across and every door still answers. What
failed is a CREATE, on an instance that is running the code under test."

  # A quiet device need not have a state row, but presence alone can give it
  # one. Drive the projection on purpose and read it back for THIS tenant.
  stringmetric_forward
  probe_stringmetric "$sweep_receipt" ||
    fail "the sweep tenant's text reading did not round-trip (apiprobe exit $?)"
  stringmetric_cleanup
  trap - EXIT

  local pod user secret port rc=0
  pod="$(pg_pod)"
  rdb_db="$(rdb_database "$pod" devices)"
  read -r user secret <<<"$(pg_credentials)"

  trap stop_forward EXIT
  pg_forward
  port="$pf_port"
  # 🔴 The password goes in PGPASSWORD, never in the DSN. A password on a command line
  # is readable by any local process through /proc for as long as the command runs, and
  # is one `set -x` away from a CI step log with a ninety-day retention. apiprobe
  # REFUSES a DSN carrying one rather than trusting this comment.
  local pg_pw
  pg_pw="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get secret "$secret" \
    -o jsonpath='{.data.password}' | base64 -d)"

  # apiprobe waits for asynchronous writes before printing its verdict.
  PGPASSWORD="$pg_pw" "$apiprobe" tablesweep \
    --dsn "postgres://${user}@127.0.0.1:${port}/${rdb_db}?sslmode=disable" \
    --tenant "$sweep_tenant" --deployed-areas "$deployed_areas" || rc=$?
  stop_forward
  trap - EXIT

  if [[ $rc -eq $APIPROBE_EXIT_SETUP ]]; then
    fail "THE TABLE SWEEP COULD NOT RUN, and this says NOTHING either way (apiprobe exit
$rc = SETUP). No table was shown to be covered and none was shown to be missed."
  fi
  if [[ $rc -eq $APIPROBE_EXIT_COVERAGE ]]; then
    fail "the seed does not reach every tenant-scoped table the platform has (apiprobe
exit $rc = COVERAGE). Note what this is NOT: it is not a defect in the release. verify
and the read sweep have already passed on this instance. It is this DRILL measuring
less than it claims — a table no seeded entity writes to is a table the upgrade drill
cannot see change. apiprobe's output names each one and both ways to close it."
  fi
  if [[ $rc -ne 0 ]]; then
    fail "the table sweep exited $rc, which this rig has no meaning for. That is a bug
in apiprobe or in this script, not a finding about the instance — treat it as
INCONCLUSIVE and fix the tool before reading anything into it."
  fi
  say "TABLE SWEEP PASSED — every tenant-scoped table holds a seeded row, or says why not"
}

# ---------------------------------------------------------------------------
# control — the check on the check
# ---------------------------------------------------------------------------

# expect_verify_to_fail runs verify and requires ONE EXACT exit code.
#
# 🔴 Requiring merely "non-zero" would be no control at all. A verify that could
# not reach the ingress exits SETUP and is non-zero; so is one whose receipt is
# unreadable. Both would let a control "hold" while proving nothing about whether
# the probe can see the damage that was actually done — and would hold just as
# happily against a probe that was broken in the positive direction too.
expect_verify_to_fail() {
  local want="$1" label="$2" rc=0
  run_verify "${@:3}" || rc=$?
  if [[ $rc -eq 0 ]]; then
    fail "THE $label CONTROL DID NOT HOLD. The instance was damaged on purpose and
verify still reported every row intact — so its PASS above proves nothing, and
neither would any future one."
  fi
  if [[ $rc -ne $want ]]; then
    fail "THE $label CONTROL IS INCONCLUSIVE. verify failed with exit $rc where $want was
required. A failure for the wrong reason is not a control: it would hold just as
well against a probe that cannot see this damage at all. Read the output above."
  fi
  say "$label CONTROL HELD (verify exited $rc, exactly as required)"
}

cmd_control() {
  need_all
  [[ -s "$receipt" ]] || fail "$receipt is missing or empty; run 'up' then 'upgrade' first"
  build_apiprobe
  load_exit_codes

  # 🔴 THE ORDER IS LOAD-BEARING, and it cannot be reversed.
  #
  # Verify walks the receipt in coverage-table order and stops at the FIRST row
  # that fails. The delete's hole sits later in the table than the modify's row,
  # so: delete alone is seen where the hole is, and the modify is then seen BEFORE
  # the run ever reaches it. Run the other way round, the second control would
  # report MISSING where MISMATCH was required and be dismissed as inconclusive.
  # apiprobe pins this with a test rather than leaving it to this comment.
  #
  # Neither control is reversible, which is why they run after the positive pass
  # and why `all` never revisits verify afterwards.

  # 🔴 THE READ-SWEEP CONTROL RUNS FIRST, AND THAT ORDER IS AS LOAD-BEARING AS THE
  # ONE BELOW — for a different reason, so it does not fold into that paragraph.
  #
  # Its claim is a PAIR: the sweep fails AND verify still passes. That pair is the
  # whole point, because it is the difference between "the sweep works" and "the
  # sweep sees something verify cannot". The two controls below damage rows verify
  # reads, permanently, so after either of them verify can never pass again and the
  # second half of this claim becomes unmeasurable.

  # CONTROL 0 damages nothing, so it can run first: verify's save-door read, asked for a door no seeded
  # version can carry, must fail with MISMATCH. Without it the [UNKNOWN] pass is a read that cannot fail.
  local doors
  doors="$(authored_via_expected)" || fail "cannot tell whether $baseline_tag recorded save doors (above)"
  if [[ -n "$doors" ]]; then
    say "CONTROL 0 — verify asked for save door DESCRIBE, which no $baseline_tag version can carry"
    expect_verify_to_fail "$APIPROBE_EXIT_MISMATCH" "SAVE-DOOR" --authored-via DESCRIBE
  else
    control_not_run save-door-UNKNOWN "verify does not read authoredVia for a $baseline_tag baseline (authored_via_expected); a baseline that predates save doors runs it"
  fi

  say "CONTROL 1 — un-addressing a stored fence-set snapshot, so the SWEEP has something to fail on"
  local pod schema damaged tenant
  pod="$(pg_pod)"
  rdb_db="$(rdb_database "$pod" geo_fence_set_versions)"
  note "relational store: pod $pod, database $rdb_db"

  # The schema comes from the catalog, not from this file. Areas own their schemas
  # and a rename would otherwise be invisible here until the UPDATE matched nothing
  # — which exits 0, damages nothing, and would be reported as a control that did
  # not hold.
  # 🔴 QUOTED, and it has to be. An area's schema is named after the AREA — literally
  # `device-management`, with a hyphen — which is not a bare SQL identifier: unquoted,
  # `device-management.geo_fence_set_versions` parses as a subtraction and the control
  # dies on a syntax error that reads like a broken rig rather than a quoting bug.
  # `quote_ident` is the server's own answer to that, so the escaping is Postgres's
  # rather than this script's guess at it.
  schema="$(psql_rdb "$pod" "" \
    "SELECT quote_ident(table_schema) FROM information_schema.tables WHERE table_name = 'geo_fence_set_versions' LIMIT 1")"
  [[ -n "$schema" ]] || fail "no schema holds geo_fence_set_versions; the fence-set history this control
needs was never created, so nothing is proved in either direction."

  tenant="$(jq -r '.tenant' <"$receipt")"
  [[ -n "$tenant" && "$tenant" != "null" ]] || fail "the receipt names no tenant; the control cannot be scoped"

  # 🔑 THIS IS THE ONLY DAMAGE IN THIS RIG DONE BEHIND THE API, and it is what the
  # release that shipped the geometry archive left behind: every fence in the stored
  # snapshot named by a content address, with the address removed. A pre-archive
  # snapshot has no `hash` key at all, and Go's decoder reads an absent key as the
  # EMPTY STRING rather than complaining — so the snapshot resolves every fence to a
  # blob that cannot exist. Removing the key reproduces that exactly; inventing a
  # wrong hash would not, because a wrong hash is a value somebody wrote and an
  # absent one is a release that never wrote it.
  #
  # Scoped to the probe tenant, and counted: a bare UPDATE that matches nothing exits
  # 0 and prints UPDATE 0.
  damaged="$(psql_rdb "$pod" "" "
    WITH stripped AS (
      UPDATE $schema.geo_fence_set_versions v
         SET snapshot = jsonb_set(v.snapshot::jsonb, '{fences}',
               (SELECT COALESCE(jsonb_agg(f - 'hash'), '[]'::jsonb)
                  FROM jsonb_array_elements(v.snapshot::jsonb->'fences') f))
       WHERE v.tenant_id = '$tenant'
         AND v.snapshot::jsonb->'fences' <> '[]'::jsonb
      RETURNING 1)
    SELECT count(*) FROM stripped")"
  [[ "${damaged:-0}" -gt 0 ]] || fail "the read-sweep control could not be ARMED: no fence-set version for
tenant '$tenant' carried any fence to un-address. The seed writes a geofence and a
fence-set version is minted from it, so an empty result means the seed skipped the
fence (the baseline could not express it) — in which case this control measures
nothing and must not be read as though it had."
  note "un-addressed the fences in $damaged fence-set version(s) for tenant $tenant"

  local rc=0
  run_readsweep || rc=$?
  if [[ $rc -eq 0 ]]; then
    fail "THE READ-SWEEP CONTROL DID NOT HOLD. A stored fence-set snapshot was left naming
its geometry by an address it does not carry — the exact state an un-backfilled
upgrade produces — and the sweep reported every door answering. Its PASS above
proves nothing, and neither would any future one."
  fi
  if [[ $rc -ne $APIPROBE_EXIT_UNREADABLE ]]; then
    fail "THE READ-SWEEP CONTROL IS INCONCLUSIVE. The sweep failed with exit $rc where
$APIPROBE_EXIT_UNREADABLE (UNREADABLE) was required. A failure for the wrong reason is not a control:
SETUP would hold just as well against a sweep that never reached the ingress."
  fi
  say "READ-SWEEP CONTROL HELD (sweep exited $rc, exactly as required)"

  # 🔑 AND THE SECOND HALF, WHICH IS THE ONE WORTH THE PHASE. verify must still pass
  # over the very same damage. If it fails here the pair collapses: the two checks
  # would be seeing the same thing, this sweep would be a slower spelling of verify,
  # and the gap it was built to close would still be open.
  rc=0
  run_verify || rc=$?
  [[ $rc -eq 0 ]] ||
    fail "verify FAILED (exit $rc) over damage that only touched a derived artifact. Either
the damage reached a row verify reads — in which case this control is not measuring
what it claims — or verify is broken. Neither conclusion is about the read sweep."
  say "AND VERIFY STILL PASSES over the same damage — which is the claim: the sweep sees
what a round trip of one's own writes structurally cannot."

  cmd_control_verify
}

# cmd_control_verify is the pair of controls that belong to VERIFY, separated from the
# read sweep's so the recreate drill can run them.
#
# 🔴 THE RECREATE DRILL NEEDS THESE AND CANNOT HAVE THE SWEEP'S. Its "damaged nothing"
# claim rests entirely on verify, so a verify whose ability to fail has not been shown
# in this session certifies nothing there either — it would report the same green over
# an instance the refused upgrade had emptied. The read-sweep control cannot come with
# them: it runs readsweep against the WORKING TREE's schemas, and on the recreate path
# the instance is still the BASELINE, so every door this release added would be a
# finding. Splitting is what lets the recreate drill take the half that applies.
#
# The two are still ordered, and the order is still load-bearing — see cmd_control.
cmd_control_verify() {
  # Repeated rather than assumed: cmd_control has already run these, and the recreate
  # path invokes this as its own process where nothing has.
  need_all
  [[ -s "$receipt" ]] || fail "$receipt is missing or empty; run 'up' first"
  build_apiprobe
  load_exit_codes

  say "CONTROL 2 — deleting a seeded row, so verify has something to MISS"
  # `tamper` proves the damage landed before this script draws any conclusion from
  # it: a delete that was silently refused leaves the row where it was, and a
  # verify that then passes would be reported as a control that did not hold when
  # nothing was ever deleted. It re-reads through verify's own query, so "armed"
  # means "verify will now fail".
  "$apiprobe" tamper --receipt "$receipt" --mode delete \
    --server "$api_server" --scheme "$api_scheme" --auth-window "$(verify_auth_window)" ||
    fail "the delete control could not be ARMED (apiprobe exit $?). Nothing was proved
in either direction: this is the rig failing to set up its own control, not a
finding about the platform."
  expect_verify_to_fail "$APIPROBE_EXIT_MISSING" "DELETED-ROW"

  say "CONTROL 3 — rewriting a field, so verify has something to MISMATCH"
  # Not redundant with the first. A verify that reported every row missing would
  # pass control 1 while being completely broken; only a control that demands a
  # DIFFERENT code can tell "the probe reads rows and compares them" apart from
  # "the probe reports absence no matter what". The two together are the claim.
  "$apiprobe" tamper --receipt "$receipt" --mode modify \
    --server "$api_server" --scheme "$api_scheme" --auth-window "$(verify_auth_window)" ||
    fail "the modify control could not be ARMED (apiprobe exit $?). Nothing was proved
in either direction."
  expect_verify_to_fail "$APIPROBE_EXIT_MISMATCH" "CHANGED-FIELD"
}

# ---------------------------------------------------------------------------
# operator — the half of the release that is not in the chart
# ---------------------------------------------------------------------------
#
# docs/docs/deployment/releases-and-upgrades.md tells an operator that one version
# covers "each service image, the operator, the Helm chart, and dcctl", and that
# there is "no per-service version skew to reason about". The operator is NOT IN
# THE CHART — dcctl applies it from its own embedded manifests
# (backend/cli/operator renders backend/k8s's overlay) — so it is the half of that
# promise most able to be quietly left behind, which is what this phase measures.
#
# 🔴 THIS PHASE WAS BUILT KNOWING IT WOULD FAIL, AND THAT IS WHY THE FIX EXISTS.
# When it was written there was no way to move the operator at all, and no other
# subcommand touched it — so an operator following the documentation to the letter
# ended up with new services, the old controller, and a promise that said
# otherwise. The gate said so out loud instead of recording it as a known
# limitation, and `dcctl upgrade` is what that produced.
#
# There is a way now, and it is not that verb. Once dcctl owns the instance
# configuration document the chart stops rendering it, so `helm upgrade` can no
# longer move it either; `dcctl upgrade` moves the document and the release,
# reading every credential the instance is running on rather than minting any.
#
# 🔴 THE OPERATOR IS MOVED BY `dcctl install`, NOT BY `dcctl upgrade`, AND THIS
# PHASE IS WHERE THAT DISTINCTION IS MEASURED. The operator is one per CLUSTER,
# shared by every instance on it, so the verb that moves it is the verb that owns
# the cluster. An upgrade that moved it would move it for every other instance
# too, silently, as a side effect of upgrading one — which is what it no longer
# does. `cmd_upgrade` drives BOTH commands, in that order, and this phase measures
# the result of the first.
#
# 🔑 WHICH MAKES A RED HERE NAME A DIFFERENT CULPRIT THAN IT USED TO. The
# controller still on the old tag no longer means "the upgrade left it behind" —
# it means the install did, or the upgrade ran without one. The failure text below
# says so; it is the sentence that sends whoever reads it to the right command.
#
# It still carries its own exit code, and the reason has outlived the finding: a
# workflow reading `exit 20` knows the release has a version-skew defect, as
# opposed to a runner that ran out of disk. What changed is what a red here MEANS
# — no longer "the gap nobody has closed" but "the fix did not hold". The failure
# text says so, because a stale explanation is worse than none: it would send
# whoever reads it to build something that already exists.
#
# It runs LAST, and that ordering is unchanged. The drill's primary claim — that
# rows survive — must be measured and reported before any later check can stop the
# run, or a real data-loss defect would sit behind a version mismatch.

# operator_namespace reads the namespace out of the operator's own kustomize
# overlay rather than repeating it here, so a rename moves this check with it —
# and, because the self-test calls this against the real tree, a rename that
# removed it fails in ordinary CI rather than an hour into a cluster run.
operator_namespace() {
  awk '$1 == "namespace:" { print $2; exit }' \
    "$repo_root/backend/k8s/config/default/kustomization.yaml"
}

# operator_in_step <image-ref> <wanted-tag> [wanted-digest]
#
#   0  the reference carries exactly the wanted tag
#   1  it carries a DIFFERENT tag — the skew finding
#   2  it carries no usable tag at all, which is a finding in NEITHER direction
#      and must never be reported as one
#
# 🔴 THE TWO TRAPS ARE BOTH IN THE STRING, and the obvious one-liner
# (`${ref##*:}`) walks into both. `localhost:5000/operator` has a colon and no tag,
# and that spelling yields `5000/operator` — a registry PORT read as a version, so
# an untagged reference reports skew against whatever it is compared to. And
# `…/operator@sha256:abc…` yields the digest hex, manufacturing a finding out of a
# pin that is stricter than any tag. Splitting the last path segment first, and
# refusing a BARE digest outright, is what makes both of those say "cannot tell".
#
# A released dcctl pins the operator by its index digest AND keeps the tag
# (…/operator:v2.0.0-rc.1@sha256:…), so the stamped v2 drill sees that shape. The
# tag before the digest is the release the pin was written for, and is read as
# such; only a reference with no tag left once the digest is cut cannot tell.
#
# 🔴 BUT THE TAG IS ONLY WHAT THE PIN WAS WRITTEN FOR, NOT WHAT IT PULLS. A reference
# carrying the right tag beside the previous release's digest runs the previous
# release. So when the wanted index digest is known (the stamped v2 drill knows it
# from the operator's pushed record), the reference must carry exactly that digest:
# a different digest, or none, is SKEW.
operator_in_step() {
  local last="${1%%@*}" want="$2" want_digest="${3:-}" digest=""
  if [[ "$1" == *@* ]]; then digest="${1#*@}"; fi
  last="${last##*/}"
  [[ "$last" == *:* ]] || return 2
  [[ "${last##*:}" == "$want" ]] || return 1
  [[ "$1" != *@* || "$digest" =~ ^sha256:[[:xdigit:]]{64}$ ]] || return 1
  [[ -z "$want_digest" || "$digest" == "$want_digest" ]] || return 1
  return 0
}

cmd_operator() {
  need kubectl
  need jq
  [[ -s "$target_file" ]] || fail "$target_file is missing; run 'upgrade' first. Without it this
check has no version to measure the operator AGAINST, and comparing it to a guess
would report skew or agreement at random."

  local want ns listing want_digest=""
  want="$(sed -n 2p "$target_file")"
  [[ -n "$want" ]] || fail "$target_file names no tag; the upgrade did not finish writing it"
  want_digest="${DC_UPGRADE_OPERATOR_DIGEST:-}"
  if [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 || -n "$want_digest" ]]; then
    [[ "$want_digest" =~ ^sha256:[0-9a-f]{64}$ ]] || fail "DC_UPGRADE_OPERATOR_DIGEST must be the operator's pushed index digest"
  fi
  ns="$(operator_namespace)"
  [[ -n "$ns" ]] || fail "backend/k8s/config/default/kustomization.yaml declares no namespace, so
this check cannot find the operator. It was renamed or removed — read that file."

  say "THE OPERATOR — is it running the version the services were upgraded to?"

  # shellcheck disable=SC2016  # $n is a GO TEMPLATE variable; shell must not expand it
  listing="$(kubectl --context "$kube_context" -n "$ns" get deployments \
    -o go-template='{{range .items}}{{$n := .metadata.name}}{{range .spec.template.spec.containers}}{{$n}} {{.image}}{{"\n"}}{{end}}{{end}}')" ||
    fail "could not read deployments in $ns. Nothing is claimed in either direction —
this is the check failing to run, not the operator failing to be upgraded."

  # 🔴 An EMPTY listing is INCONCLUSIVE, not a pass. `kubectl get` over an empty or
  # missing namespace exits 0 and prints nothing, so a check that only compared
  # what it found would report the operator perfectly in step precisely when it
  # could not see one — the loudest possible silence.
  [[ -n "$listing" ]] || fail "no deployment at all in namespace $ns, so there is no operator to
measure. Either the namespace moved (read backend/k8s/config/default/kustomization.yaml)
or dcctl never installed it. Neither is evidence about the upgrade."

  local name image skewed=() untagged=() matched=0 rc
  while read -r name image; do
    [[ -n "$name" ]] || continue
    rc=0
    operator_in_step "$image" "$want" "$want_digest" || rc=$?
    case "$rc" in
    0) matched=$((matched + 1)); note "$name  $image  ✓ at $want" ;;
    1) skewed+=("$name  $image") ;;
    2) untagged+=("$name  $image") ;;
    esac
  done <<<"$listing"

  # An unreadable reference is INCONCLUSIVE and gets its own exit, for the reason
  # the whole taxonomy exists: a digest-pinned operator may be perfectly current
  # and this check simply cannot say, which is not the same claim as skew.
  if [[ ${#untagged[@]} -gt 0 ]]; then
    fail "the operator's image carries no tag this check can read:
  ${untagged[*]}
A digest pin may name exactly the right build — nothing is claimed here in either
direction. Compare it by digest, or read the reference by hand."
  fi

  if [[ ${#skewed[@]} -gt 0 ]]; then
    fail_code "$exit_operator_skew" "THE OPERATOR WAS NOT UPGRADED. This is a FINDING ABOUT THE RELEASE,
not a broken rig — and it is the one this drill was extended to make visible.

  still running:  ${skewed[*]}
  services now:   $want

docs/docs/deployment/releases-and-upgrades.md promises that one version covers the
service images, the operator, the chart and dcctl together, with no per-service
skew to reason about.

🔴 READ THIS AS A REGRESSION, NOT AS THE KNOWN GAP. It once was the known gap:
\`helm upgrade\` cannot reach the operator (it is not in the chart), and for a while
no subcommand moved it either, so this phase was red by design. That is closed —
and the command that closed it is \`dcctl install\`, which \`cmd_upgrade\` above RAN,
successfully, minutes ago, before it ran the upgrade. So the controller is on the
old tag despite an install that reported success, and one of these is true:

  • the operator image for $want was never published, or is not public, and the
    new pod is stuck pulling while the old ReplicaSet still serves;
  • \`dcctl install\` applied a Deployment other than the one measured here — read
    the namespace and names above against backend/k8s/config;
  • \`dcctl install\` reported success without waiting for the new controller to
    become ready, so the old pod was still the only one serving when this ran;
  • something outside the drill re-applied the baseline's manifests afterwards.

🔴 IT IS THE INSTALL TO READ FIRST, NOT THE UPGRADE. \`dcctl upgrade\` does not move
the operator at all any more — it only refuses an instance whose cluster is not
carrying this release's operator. That the upgrade above did not refuse is NOT a
second opinion agreeing with the install: the check passes an UNSTAMPED operator
with a note rather than refusing, because it cannot tell a hand-installed one from
a half-finished one. So a skew reaching this phase means either the install did
not land, or it landed and something unstamped it — and the note in the upgrade's
output above, if there is one, is which.

Whichever it is, an operator following the documentation lands exactly here, which
is why this blocks the release rather than being noted in it."
  fi

  operator_instance_versions
  say "OPERATOR IN STEP — $matched deployment(s) in $ns are running $want"
}

# operator_instance_versions: the Instance resource definition this release installs serves the seeded
# Instance at v1 and v1beta1, with the tree's storage version active. Kubernetes
# records both stored versions when an existing cluster flips to v1.
#
# Control: a read at v2, a version the definition does not serve, must FAIL, so the v1 read is not a
# kubectl that resolves any version to the same thing.
operator_instance_versions() {
  local crd_file="$repo_root/backend/k8s/config/crd/bases/core.devicechain.io_instances.yaml" storage got live stored rc
  grep -qE '^    name: v1$' "$crd_file" || {
    note "the tree's Instance resource definition serves no v1, so there is no v1 read to make"
    return 0
  }
  storage="$(instance_storage_rendered "$repo_root")"
  [[ "$storage" =~ ^v[0-9a-z]+$ ]] || fail "cannot read the storage version out of $crd_file (got '$storage')"
  got="$(kubectl --context "$kube_context" get instances.v1.core.devicechain.io "$instance" \
    -o jsonpath='{.apiVersion} {.metadata.name}' 2>&1)" ||
    fail "THE SEEDED INSTANCE DOES NOT READ AT v1: $got"
  [[ "$got" == "core.devicechain.io/v1 $instance" ]] ||
    fail "a read of the seeded Instance at v1 answered '$got', not core.devicechain.io/v1 $instance"
  got="$(k get instances.v1beta1.core.devicechain.io "$instance" -o jsonpath='{.apiVersion} {.metadata.name}')" ||
    fail "the seeded Instance does not read at v1beta1"
  [[ "$got" == "core.devicechain.io/v1beta1 $instance" ]] || fail "the beta read returned '$got'"
  live="$(k get crd instances.core.devicechain.io -o json)" ||
    fail "could not read the Instance resource definition's stored versions"
  [[ "$(jq -cr '[.spec.versions[] | select(.storage) | .name]' <<<"$live")" == "[\"$storage\"]" ]] ||
    fail "the live Instance resource definition does not use $storage for storage"
  stored="$(jq -c '.status.storedVersions | sort' <<<"$live")"
  [[ "$stored" == "[\"$storage\"]" || ( "$storage" == v1 && "$stored" == '["v1","v1beta1"]' ) ]] ||
    fail "the Instance CRD reports unexpected stored versions: $stored (active storage: $storage)"
  rc=0
  kubectl --context "$kube_context" get instances.v2.core.devicechain.io "$instance" >/dev/null 2>&1 || rc=$?
  [[ "$rc" -ne 0 ]] ||
    fail "THE CONTROL DID NOT FAIL: a read of the Instance at v2, which the definition does not serve, answered, so the
v1 read above does not show v1 is served"
  note "the seeded Instance reads at v1 and v1beta1, storage is $storage with history $stored, and a read at v2 fails ✓"
}

# ---------------------------------------------------------------------------
# infra — the instance's broker and event store carry THIS release's settings
# ---------------------------------------------------------------------------
#
# THE CLAIM: `dcctl upgrade` applied the instance's own infrastructure — its NATS
# servers and its event store — from the OpenTofu configuration the release ships, so a
# setting the release changed reached the upgraded instance and not only new ones.
#
# 🔴 UNTIL IT DID, NOTHING WATCHED THIS, AND EVERY OTHER PHASE STAYED GREEN. The data
# survived, the doors answered and the operator was in step while the broker ran with
# no resource requests and the event store without the settings the release notes
# described: the services do not care what the broker's memory limit is. So this
# phase measures the settings THEMSELVES, by value, against what the working tree
# declares — read out of the tree, never restated here, so a moved default moves the
# check with it.

# infra_compare <have> <want>
#
#   0  equal, exactly — the module passes the literal, so "2048Mi" is NOT "2Gi"
#   1  different: the finding
#   2  nothing to compare against: the tree's value could not be read, which is the
#      check failing to run and must never read as a pass
infra_compare() {
  local have="$1" want="$2"
  [[ -n "$want" ]] || return 2
  [[ "$have" == "$want" ]] || return 1
  return 0
}

infra_kubectl() { kubectl --context "$kube_context" -n "$(instance_namespace)" "$@"; }

infra_nats_limit() {
  infra_kubectl get statefulset dc-nats \
    -o jsonpath='{.spec.template.spec.containers[?(@.name=="nats")].resources.limits.memory}'
}

infra_wal_compression() {
  infra_kubectl get clusters.postgresql.cnpg.io dc-tsdb \
    -o jsonpath='{.spec.postgresql.parameters.wal_compression}'
}

# infra_inventory prints the namespace's objects of the kinds an infrastructure apply
# owns, as sorted `kind/name` lines. A kind the API does not serve (no backup plugin,
# say) is skipped; a kind it serves and could not be listed is a failure, because an
# empty listing would read as "everything disappeared" or, worse, "nothing to lose".
infra_inventory() {
  local kind out served
  served="$(kubectl --context "$kube_context" api-resources -o name)" ||
    fail "could not list the API's resource types, so the inventory cannot be taken"
  for kind in statefulsets services poddisruptionbudgets clusters.postgresql.cnpg.io \
    scheduledbackups.postgresql.cnpg.io objectstores.barmancloud.cnpg.io; do
    grep -qx "$kind" <<<"$served" || continue
    out="$(infra_kubectl get "$kind" -o name)" ||
      fail "could not list $kind in $(instance_namespace) for the inventory"
    if [[ -n "$out" ]]; then printf '%s\n' "$out"; fi
  done | sort
}

record_infra_before() {
  local limit wal
  limit="$(infra_nats_limit)" || fail "could not read the broker's memory limit before the upgrade"
  wal="$(infra_wal_compression)" || fail "could not read the event store's wal_compression before the upgrade"
  printf 'limit=%s\nwal=%s\n' "$limit" "$wal" >"$infra_before_file"
  infra_inventory >"$infra_inventory_before"
  [[ -s "$infra_inventory_before" ]] || fail "the instance namespace held none of the infrastructure's
objects before the upgrade, so there is nothing to compare afterwards. That is the check
failing to run, not the upgrade succeeding."
  note "before the upgrade: broker memory limit '${limit}', event store wal_compression '${wal}', $(wc -l <"$infra_inventory_before") objects"
}

cmd_infra() {
  need kubectl
  [[ -s "$infra_before_file" && -s "$infra_inventory_before" ]] || fail "the readings taken before the
upgrade are missing; run 'upgrade' first. Without them this check cannot say whether the
upgrade moved anything or the baseline already carried it."

  say "THE INFRASTRUCTURE — do the instance's broker and event store carry this release's settings?"
  local rc want have before_limit before_wal

  # 1. The broker's memory limit, against the instance root's default.
  want="$(tofu_default "$repo_root/deploy/opentofu/instance/variables.tf" nats_memory_limit)"
  have="$(infra_nats_limit)" || fail "could not read the broker's StatefulSet"
  rc=0; infra_compare "$have" "$want" || rc=$?
  case "$rc" in
  0) note "broker memory limit $have ✓" ;;
  2) fail "cannot measure: deploy/opentofu/instance/variables.tf declares no default for
nats_memory_limit, so there is nothing to compare the broker against. The variable moved
or was renamed — read that file. This is the check failing to run, not a pass." ;;
  *) fail "THE BROKER WAS NOT APPLIED: its memory limit is '${have}', and this release sets
'${want}'. \`dcctl upgrade\` moved the services and left the instance's NATS servers on the
configuration they were built with — exactly the drift this phase exists to catch." ;;
  esac

  # 2. The broker finished rolling, every server on the current revision.
  local upd cur ready replicas pods name hash
  upd="$(infra_kubectl get statefulset dc-nats -o jsonpath='{.status.updateRevision}')"
  cur="$(infra_kubectl get statefulset dc-nats -o jsonpath='{.status.currentRevision}')"
  ready="$(infra_kubectl get statefulset dc-nats -o jsonpath='{.status.readyReplicas}')"
  replicas="$(infra_kubectl get statefulset dc-nats -o jsonpath='{.status.replicas}')"
  [[ -n "$upd" && "$upd" == "$cur" && -n "$replicas" && "$ready" == "$replicas" ]] ||
    fail "THE BROKER DID NOT FINISH ROLLING: update revision '$upd', current '$cur', $ready of
$replicas ready. The upgrade returned while a server was still on the old configuration."
  pods="$(infra_kubectl get pods \
    -o jsonpath='{range .items[*]}{.metadata.name} {.metadata.labels.controller-revision-hash}{"\n"}{end}' |
    awk '$1 ~ /^dc-nats-[0-9]+$/')" || fail "could not list the broker's pods"
  [[ "$(grep -c . <<<"$pods")" == "$replicas" ]] ||
    fail "found $(grep -c . <<<"$pods") broker pods for $replicas servers:
$pods"
  while read -r name hash; do
    [[ "$hash" == "$upd" ]] || fail "broker pod $name runs revision '$hash', not '$upd'"
  done <<<"$pods"
  note "every broker server ($replicas) runs revision $upd ✓"

  # 3. The broker still enforces auth. A broker applied without its auth inputs comes up
  # accepting anyone, and every other check here — and every service — stays green.
  # Read whole, then searched: `kubectl … | grep -q` under pipefail fails whenever grep
  # stops reading before kubectl stops writing.
  local conf
  conf="$(infra_kubectl get configmap dc-nats-config -o jsonpath='{.data}')" ||
    fail "could not read the broker's configuration (dc-nats-config)"
  grep -q auth_callout <<<"$conf" ||
    fail "THE BROKER LOST ITS AUTHENTICATION: dc-nats-config renders no auth_callout after the
upgrade. Services still connect to a broker that accepts anyone, which is why nothing
else noticed."
  note "the broker still renders its auth callout ✓"

  # 4. The event store's settings, against the instance root's literal.
  want="$(awk -F'"' '/"wal_compression"[[:space:]]*=/{print $4; exit}' "$repo_root/deploy/opentofu/instance/main.tf")"
  have="$(infra_wal_compression)" || fail "could not read the event store's Cluster"
  rc=0; infra_compare "$have" "$want" || rc=$?
  case "$rc" in
  0) note "event store wal_compression $have ✓" ;;
  2) fail "cannot measure: deploy/opentofu/instance/main.tf sets no wal_compression literal
this check can read. This is the check failing to run, not a pass." ;;
  *) fail "THE EVENT STORE WAS NOT APPLIED: its Cluster's wal_compression is '${have}', and this
release sets '${want}'." ;;
  esac

  # 5. ...and the database took it, rather than the Cluster merely saying so.
  local primary shown
  primary="$(infra_kubectl get clusters.postgresql.cnpg.io dc-tsdb -o jsonpath='{.status.currentPrimary}')"
  [[ -n "$primary" ]] || fail "the event store reports no current primary"
  shown="$(infra_kubectl exec "$primary" -c postgres -- psql -U postgres -tAc 'SHOW wal_compression')" ||
    fail "could not ask the event store's primary $primary for its wal_compression"
  shown="$(tr -d '[:space:]' <<<"$shown")"
  rc=0; infra_compare "$shown" "$want" || rc=$?
  [[ "$rc" -eq 0 ]] || fail "THE EVENT STORE'S DATABASE DID NOT TAKE IT: $primary reports wal_compression
'${shown}' while its Cluster says '${want}'."
  note "the primary $primary runs with wal_compression $shown ✓"

  # 6. Nothing the infrastructure owned disappeared. The plan gate refuses a resource
  # being deleted; this is what sees an object dropped from INSIDE a release.
  local after gone
  after="$(infra_inventory)"
  gone="$(comm -23 "$infra_inventory_before" <(printf '%s\n' "$after"))"
  [[ -z "$gone" ]] || fail "THE UPGRADE REMOVED INFRASTRUCTURE OBJECTS from $(instance_namespace):
$gone"
  note "every one of $(wc -l <"$infra_inventory_before") objects from before the upgrade is still there ✓"

  before_limit="$(sed -n 's/^limit=//p' "$infra_before_file")"
  before_wal="$(sed -n 's/^wal=//p' "$infra_before_file")"
  if [[ "$before_limit" == "$(infra_nats_limit)" && "$before_wal" == "$have" ]]; then
    warn "the baseline already carried these settings (memory limit '$before_limit', wal_compression
'$before_wal'), so this run did not exercise their convergence. That is not a pass claim about it."
  fi
  say "INFRASTRUCTURE AT THIS RELEASE — the broker and the event store carry its settings"
}

# ---------------------------------------------------------------------------
# oldpods — a pod of the BASELINE release must still START on the upgraded configuration
# ---------------------------------------------------------------------------
#
# THE CLAIM: after `dcctl upgrade`, a pod running the baseline's image, restarted on the
# configuration the upgrade wrote, comes up. A rolling upgrade overlaps old and new pods for
# minutes, and a pod that dies and restarts in that window is a baseline pod reading the NEW
# release's configuration. The services load their FIXED configuration strictly, so a key the
# baseline has never heard of is refused and the pod crash-loops: an upgrade that looks healthy
# until the first node drain. (This is the v1.4 drill-5 failure mode.)
#
# A release that adds a FIXED key must keep it ABSENT from what an upgrade renders until an
# operator turns it on in a separate roll. (v1.9 added four: infrastructure.updateManagement.
# rolloutSafety, infrastructure.mcp.commandProposals, capture.mqttStoreEnvelopes and
# nats.shardGroups.seed; backend/cli/bootstrap/v19_fixed_keys_test.go proves that for every way
# dcctl renders.) This phase is the part only a cluster can say: that the baseline's own
# binaries, given the configuration this instance really carries, start. It names no key list,
# so it stays meaningful for whichever release is the baseline: the verdict is the baseline
# binary's own strict loader. The keys the release under test added over the baseline are
# DERIVED from the instance configuration schema each release ships (oldpod_new_keys) and
# reported, so a reader sees what the check is standing guard over.
#
# HOW: a COPY of each area's live Deployment, renamed, one replica, its image swapped for the
# baseline's published image of the same service, applied beside the original and waited on.
# Everything else is the live Deployment's own: the instance Secret, the area ConfigMap, the
# probes. The copy keeps the pod's labels (the network policy selects on them) and adds one of
# its own for its selector, so the original's ReplicaSet never adopts it.
#
# 🔴 THE CHECK IS SHOWN TO FAIL, TWICE, BEFORE IT IS TRUSTED. First, a copy whose area ConfigMap
# carries a key NO release knows (oldpod_control_key, a synthetic name) must NOT start. The
# control used to plant a real key of one release (capture.mqttStoreEnvelopes); once that
# release became the baseline the key was known, the control pod started, and the drill failed
# for a reason that had nothing to do with the upgrade. A control must not depend on which
# release is the baseline. Second, the selftest feeds the manifest builder and the verdict
# planted inputs. A check whose only evidence is a pass has never been seen to do anything.
oldpod_label="devicechain.io/oldpod"
# The control's planted key, at the root of event-sources' own document. No release has ever
# defined it, so any release's strict loader (core.LoadConfiguration, DisallowUnknownFields)
# refuses it. (event-sources' document has no `infrastructure` section; its root is the
# service's own configuration, so the root is where an unknown key is refused.)
oldpod_control_key="zzDrillControlUnknownKey"

# oldpod_new_keys <baseline schema> <new schema> prints, one per line and sorted, the keys the
# new instance configuration schema defines that the baseline's does not, as Definition.key
# (the schema is a graph of $defs, so a key is named by the definition that owns it). Both
# arguments are the schema's JSON TEXT. Empty output means the release added none. It is the
# derivation of "what is new over the baseline" from what each release ships, so no list of one
# release's keys is kept here to go stale.
oldpod_new_keys() {
  # Files, not --argjson: the schema is far larger than one argument may be.
  local o n rc=0
  o="$(mktemp)" n="$(mktemp)"
  printf '%s' "$1" >"$o"
  printf '%s' "$2" >"$n"
  jq -r -n --slurpfile old "$o" --slurpfile new "$n" '
    def keys_of($s): [ $s["$defs"] // {} | to_entries[]
                       | .key as $d | (.value.properties // {}) | keys[] | "\($d).\(.)" ];
    (keys_of($new[0]) - keys_of($old[0])) | unique | .[]' | tr -d '\r' || rc=$?
  rm -f "$o" "$n"
  return "$rc"
}

# The areas that read the keys a release adds: update-management (rolloutSafety),
# command-delivery (commandProposals), event-sources (capture) and user-management, which
# creates the placement table the shard seed describes. device-state and event-processing
# consume the same streams the upgraded pods do, and event-management also RECONCILES the
# SQL/BI analytics surface on start, which is why it carries a check of its own below
# (oldpod_analytics). Others read the same documents.
oldpod_areas="update-management command-delivery event-sources user-management device-state event-processing event-management"

# oldpod_tsdb_sql <sql> runs one query on the event store's primary, in the one database that holds the
# analytics schema, and prints its rows. It returns non-zero, printing nothing, when there is no primary, no
# such database or more than one: a guess here would compare views in the wrong place.
oldpod_tsdb_sql() {
  local primary dbs=() d n hit=""
  primary="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get clusters.postgresql.cnpg.io dc-tsdb \
    -o jsonpath='{.status.currentPrimary}' 2>/dev/null)" || return 1
  [[ -n "$primary" ]] || return 1
  mapfile -t dbs < <(kubectl --context "$kube_context" -n "$(instance_namespace)" exec "$primary" -c postgres -- \
    psql -U postgres -d postgres -Atqc "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'" | tr -d '\r')
  for d in "${dbs[@]}"; do
    [[ -n "$d" ]] || continue
    n="$(kubectl --context "$kube_context" -n "$(instance_namespace)" exec "$primary" -c postgres -- \
      psql -U postgres -d "$d" -Atqc "SELECT count(*) FROM pg_namespace WHERE nspname = 'analytics'" | tr -d '\r')" || continue
    if [[ "$n" == 1 ]]; then
      [[ -z "$hit" ]] || return 1
      hit="$d"
    fi
  done
  [[ -n "$hit" ]] || return 1
  kubectl --context "$kube_context" -n "$(instance_namespace)" exec "$primary" -c postgres -- \
    psql -U postgres -d "$hit" -v ON_ERROR_STOP=1 -Atqc "$1" | tr -d '\r'
}

# The analytics views as "<name> <md5 of the definition> <options>", one per line, sorted: a definition or a
# security_barrier option that moves changes the line.
oldpod_views_sql="SELECT c.relname || ' ' || md5(pg_get_viewdef(c.oid)) || ' ' || coalesce(array_to_string(c.reloptions, ','), '')
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE n.nspname = 'analytics' AND c.relkind = 'v' ORDER BY c.relname"

# oldpod_views_problem <before> <after> prints why the analytics views are NOT unchanged, and nothing when they
# are. An empty "before" is a problem in itself: two empty listings are equal and prove nothing. Pure, so the
# selftest hands it each case.
oldpod_views_problem() {
  if [[ -z "$1" ]]; then
    printf 'the analytics schema holds no view, so there is no definition to compare\n'
    return 0
  fi
  [[ "$1" == "$2" ]] || printf 'the analytics views changed:\nbefore:\n%s\nafter:\n%s\n' "$1" "$2"
}

# oldpod_counter <metrics text> <name> prints the value of an unlabelled counter whose exposed name ends in
# <name> (the service prefixes it with its namespace and subsystem), and fails when there is no such series.
oldpod_counter() {
  awk -v want="$2" '$1 !~ /^#/ && (substr($1, length($1) - length(want) + 1) == want) { print $2; found = 1; exit }
    END { exit found ? 0 : 1 }' <<<"$1"
}

# oldpod_analytics <copy deployment> is the event-management check, run once the copy is Ready (its start-up
# reconcile of the analytics surface runs before it serves) against oldpod_views_before, which cmd_oldpods reads
# before the copy is created:
#
#   - the view definitions are byte-for-byte what they were before it started. A release that widens a view
#     relies on older pods leaving it alone, and a pod from before the surface was versioned does not know to;
#   - when the BASELINE knows the surface generation and the stored one is NEWER than its own, the copy must
#     count analytics_reconcile_newer_surface_skips_total at least once. Control: an upgraded pod, whose build
#     generation is the stored one, counts zero, so the read can tell skipped from not.
#
# A baseline from before the generation protocol cannot count a skip (the counter does not exist in it), and
# a stored generation equal to the baseline's gives it nothing to skip; both are said by name.
oldpod_analytics() {
  local copy="$1" ns after problem gen_file old_gen stored ops pod metrics count live_pod
  ns="$(instance_namespace)"
  after="$(oldpod_tsdb_sql "$oldpod_views_sql")" ||
    fail "could not read the analytics views from the event store after the $baseline_tag event-management pod started"
  problem="$(oldpod_views_problem "$oldpod_views_before" "$after")"
  [[ -z "$problem" ]] || fail "THE $baseline_tag EVENT-MANAGEMENT POD'S START LEFT THE ANALYTICS SURFACE CHANGED, or there was none to check:
$problem"
  note "event-management: $(wc -l <<<"$after") analytics view definition(s) unchanged by the $baseline_tag pod's start ✓"

  gen_file="$baseline_src/backend/services/event-management/model/analytics_generation.go"
  if [[ ! -f "$gen_file" ]]; then
    note "event-management: $baseline_tag predates the analytics surface generation, so its pod does not consult it and cannot count a newer-surface skip; the unchanged views above are the check"
    return 0
  fi
  old_gen="$(sed -n 's/^const AnalyticsSurfaceGeneration = \([0-9][0-9]*\)$/\1/p' "$gen_file")"
  [[ "$old_gen" =~ ^[0-9]+$ ]] || fail "cannot read AnalyticsSurfaceGeneration out of $gen_file"
  stored="$(oldpod_tsdb_sql 'SELECT generation FROM "event-management".analytics_surface_generation WHERE id = 1')" ||
    fail "could not read the stored analytics surface generation"
  [[ "$stored" =~ ^[0-9]+$ ]] || fail "the stored analytics surface generation reads '$stored'"
  if [[ "$stored" -le "$old_gen" ]]; then
    note "event-management: the stored analytics surface generation ($stored) is not newer than $baseline_tag's ($old_gen), so there is nothing for its pod to skip"
    return 0
  fi
  pod="$(kubectl --context "$kube_context" -n "$ns" get pods -l "$oldpod_label=$copy" -o jsonpath='{.items[0].metadata.name}')" ||
    fail "could not find the $baseline_tag event-management pod"
  ops="$(kubectl --context "$kube_context" -n "$ns" get pod "$pod" -o json |
    jq -r '[.spec.containers[0].ports[]? | select(.name == "ops")][0].containerPort // empty')"
  [[ -n "$ops" ]] || fail "the $baseline_tag event-management pod exposes no ops port to read metrics from"
  metrics="$(MSYS_NO_PATHCONV=1 kubectl --context "$kube_context" get --raw "/api/v1/namespaces/$ns/pods/$pod:$ops/proxy/metrics")" ||
    fail "could not read the $baseline_tag event-management pod's metrics"
  count="$(oldpod_counter "$metrics" analytics_reconcile_newer_surface_skips_total)" ||
    fail "the $baseline_tag event-management pod exports no analytics_reconcile_newer_surface_skips_total"
  [[ "${count%%.*}" =~ ^[0-9]+$ && "${count%%.*}" -ge 1 ]] ||
    fail "THE $baseline_tag EVENT-MANAGEMENT POD DID NOT SKIP A NEWER ANALYTICS SURFACE: stored generation $stored, its own $old_gen,
and analytics_reconcile_newer_surface_skips_total reads $count. It reconciled a surface it does not understand."
  live_pod="$(kubectl --context "$kube_context" -n "$ns" get pods -l "devicechain.io/functional-area=event-management,!$oldpod_label" \
    -o jsonpath='{.items[0].metadata.name}')" || live_pod=""
  [[ -n "$live_pod" ]] || fail "no upgraded event-management pod to read the control from"
  metrics="$(MSYS_NO_PATHCONV=1 kubectl --context "$kube_context" get --raw "/api/v1/namespaces/$ns/pods/$live_pod:$ops/proxy/metrics")" ||
    fail "could not read the upgraded event-management pod's metrics"
  count="$(oldpod_counter "$metrics" analytics_reconcile_newer_surface_skips_total)" ||
    fail "the upgraded event-management pod exports no analytics_reconcile_newer_surface_skips_total"
  [[ "${count%%.*}" == 0 ]] ||
    fail "THE SKIP CONTROL DID NOT HOLD: an upgraded event-management pod, whose generation is the stored one, counts $count newer-surface skips, so the count above does not tell a skip from a start"
  note "event-management: the $baseline_tag pod skipped the newer analytics surface (generation $stored over its $old_gen) and counted it; an upgraded pod counts zero ✓"
}

# oldpod_image <live image> <tag> prints the baseline's published image of the same service:
# Keep an existing pin for that exact reference. When changing releases,
# carry over only the service name, never the other release's digest.
oldpod_image() {
  local live="$1" tag="$2" name expected
  name="${live##*/}"
  name="${name%%@*}"
  name="${name%%:*}"
  [[ -n "$name" && -n "$tag" ]] || return 1
  expected="$published_registry/$name:$tag"
  if [[ "${live%%@*}" == "$expected" ]] && operator_in_step "$live" "$tag"; then
    printf '%s' "$live"
  else
    printf '%s' "$expected"
  fi
}

# oldpod_manifest <deployment JSON> <new name> <image> [<ConfigMap name to mount instead>]
# prints the copy. The microservice-config volume is repointed when the fourth argument is
# given, which is how the control plants a key the baseline refuses.
oldpod_manifest() {
  local deployment="$1" name="$2" image="$3" cm="${4:-}"
  jq --arg name "$name" --arg image "$image" --arg cm "$cm" --arg label "$oldpod_label" '
    del(.status, .metadata.uid, .metadata.resourceVersion, .metadata.creationTimestamp,
        .metadata.generation, .metadata.annotations, .metadata.ownerReferences,
        .metadata.managedFields, .metadata.finalizers)
    | .metadata.name = $name
    | .metadata.labels = ((.metadata.labels // {}) + {($label): $name})
    | .spec.replicas = 1
    | .spec.selector = {matchLabels: {($label): $name}}
    | .spec.template.metadata.labels = ((.spec.template.metadata.labels // {}) + {($label): $name})
    | .spec.template.spec.containers[0].image = $image
    | if $cm == "" then . else
        .spec.template.spec.volumes |= map(
          if .name == "microservice-config" then .configMap.name = $cm else . end)
      end' <<<"$deployment"
}

# oldpod_wait <name> <seconds> returns 0 when the copy became Ready, 1 when it did not.
oldpod_wait() {
  local name="$1" secs="$2"
  kubectl --context "$kube_context" -n "$(instance_namespace)" rollout status "deployment/$name" \
    --timeout="${secs}s" >/dev/null 2>&1
}

oldpod_cleanup() {
  local name
  for name in "$@"; do
    kubectl --context "$kube_context" -n "$(instance_namespace)" delete deployment "$name" \
      --ignore-not-found --wait=false >/dev/null 2>&1 || true
  done
}

cmd_oldpods() {
  need kubectl
  need jq
  resolve_baseline_tag
  local ns area deploy json live image cm planted copy ran=0 names=() oldschema newkeys
  ns="$(instance_namespace)"
  say "OLD PODS — does a $baseline_tag pod start on the configuration the upgrade wrote?"
  if oldschema="$(git -C "$repo_root" show "$baseline_tag:backend/core/config/instance-config.schema.json" 2>/dev/null)"; then
    newkeys="$(oldpod_new_keys "$oldschema" "$(cat "$repo_root/backend/core/config/instance-config.schema.json")")" ||
      fail "could not compare $baseline_tag's instance configuration schema with this release's"
    note "keys this release defines that $baseline_tag does not (derived from the shipped schemas): $(tr '\n' ' ' <<<"${newkeys:-none}")"
  else
    note "$baseline_tag ships no instance configuration schema, so the new-key set is not derived"
  fi

  for area in $oldpod_areas; do
    if [[ "$area" == command-delivery ]] && shared_login_baseline "$baseline_tag"; then
      control_not_run "OLD POD OF $area" "a $baseline_tag pod of it cannot run beside v2.0, which moved its schema to a login of its own"
      continue
    fi
    if [[ ! -d "$baseline_src/backend/services/$area" ]]; then
      note "skipping $area: $baseline_tag does not ship it, so no $baseline_tag pod of it exists"
      continue
    fi
    deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments \
      -l "devicechain.io/functional-area=$area" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || deploy=""
    if [[ -z "$deploy" ]]; then
      note "skipping $area: this instance does not run it"
      continue
    fi
    json="$(kubectl --context "$kube_context" -n "$ns" get deployment "$deploy" -o json)" ||
      fail "could not read deployment $deploy"
    live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
    image="$(oldpod_image "$live" "$baseline_tag")" ||
      fail "cannot derive $baseline_tag's image of $area from '$live'"
    copy="oldpod-$area"
    names+=("$copy")
    if [[ "$area" == event-management ]]; then
      oldpod_views_before="$(oldpod_tsdb_sql "$oldpod_views_sql")" || {
        oldpod_cleanup "${names[@]}"
        fail "could not read the analytics views from the event store before the $baseline_tag event-management pod started"
      }
    fi
    oldpod_manifest "$json" "$copy" "$image" | kubectl --context "$kube_context" -n "$ns" apply -f - >/dev/null ||
      fail "could not create the $baseline_tag copy of $area ($image)"
    if ! oldpod_wait "$copy" 300; then
      kubectl --context "$kube_context" -n "$ns" logs "deployment/$copy" --tail=30 >&2 2>/dev/null || true
      oldpod_cleanup "${names[@]}"
      fail "A $baseline_tag POD OF $area DID NOT START ON THE UPGRADED CONFIGURATION ($image).
This is a FINDING ABOUT THE RELEASE: a $baseline_tag pod of $area that restarts during the
rolling upgrade would crash-loop. Its log is above. The usual cause is a configuration key
the baseline's strict loader does not know, which must stay absent until an operator turns
it on in a separate roll."
    fi
    note "$area: a $baseline_tag pod started on the upgraded configuration ✓ ($image)"
    if [[ "$area" == event-management ]]; then
      # A subshell, so its failure comes back here and the copies are removed before the rig stops.
      (oldpod_analytics "$copy") || {
        oldpod_cleanup "${names[@]}"
        fail "the $baseline_tag event-management pod's analytics check failed (above)"
      }
    fi
    ran=$((ran + 1))
  done
  [[ "$ran" -ge 2 ]] || {
    oldpod_cleanup "${names[@]}"
    fail "only $ran area(s) could be exercised, and the check needs at least two (event-sources and one more) to say anything"
  }

  # THE NEGATIVE CONTROL, on event-sources: the same copy with a key the baseline does not know
  # planted in its area ConfigMap. It must NOT start; if it does, the pass above says nothing.
  # The key is synthetic (oldpod_control_key), so this holds whichever release is the baseline.
  if [[ -d "$baseline_src/backend/services/event-sources" ]]; then
    deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments \
      -l "devicechain.io/functional-area=event-sources" -o jsonpath='{.items[0].metadata.name}')" || deploy=""
    if [[ -n "$deploy" ]]; then
      json="$(kubectl --context "$kube_context" -n "$ns" get deployment "$deploy" -o json)"
      live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
      image="$(oldpod_image "$live" "$baseline_tag")"
      cm="$(jq -r '.spec.template.spec.volumes[] | select(.name=="microservice-config") | .configMap.name' <<<"$json")"
      [[ -n "$cm" ]] || fail "the control cannot find the microservice-config volume of $deploy"
      planted="oldpod-control-config"
      kubectl --context "$kube_context" -n "$ns" get configmap "$cm" -o json |
        jq --arg name "$planted" --arg key "$oldpod_control_key" '
          del(.metadata.uid, .metadata.resourceVersion, .metadata.creationTimestamp,
              .metadata.annotations, .metadata.ownerReferences, .metadata.managedFields)
          | .metadata.name = $name
          | .data["event-sources"] |= (fromjson | .[$key] = true | tojson)' |
        kubectl --context "$kube_context" -n "$ns" apply -f - >/dev/null ||
        fail "the control could not plant its ConfigMap"
      names+=("oldpod-control")
      oldpod_manifest "$json" "oldpod-control" "$image" "$planted" |
        kubectl --context "$kube_context" -n "$ns" apply -f - >/dev/null ||
        fail "the control could not create its copy"
      if oldpod_wait "oldpod-control" 120; then
        oldpod_cleanup "${names[@]}"
        kubectl --context "$kube_context" -n "$ns" delete configmap "$planted" --ignore-not-found >/dev/null 2>&1 || true
        fail "THE CONTROL DID NOT FAIL: a $baseline_tag event-sources pod started on a configuration carrying
$oldpod_control_key, a key no release knows. So the 'started' verdicts above would have read
the same had a key the baseline does not know leaked into the rendered configuration: they
prove nothing."
      fi
      note "control: a $baseline_tag pod does NOT start when the unknown key $oldpod_control_key is planted ✓ (the check can fail)"
      kubectl --context "$kube_context" -n "$ns" delete configmap "$planted" --ignore-not-found >/dev/null 2>&1 || true
    fi
  fi
  oldpod_cleanup "${names[@]}"
  say "OLD PODS START — $ran area(s) of $baseline_tag came up on the upgraded configuration, and the check was shown to fail"
}

# ---------------------------------------------------------------------------
# executor — the in-cluster executor is present and INERT after an upgrade
# ---------------------------------------------------------------------------
#
# THE CLAIM: `dcctl install` (which the upgrade runs) installs the two resource definitions the
# executor needs, ExecutorEnrollment and InstanceOperation, and nothing else of it. In this
# release the executor is a Preview that executes nothing, so what "inert" means OBSERVABLY is:
# both definitions exist; there is no executor namespace, so no executor Deployment; no
# enrollment; no InstanceOperation; and `dcctl executor status` says the executor is not
# enrolled and nothing is pending. An upgrade that left any of the last four behind would be
# acting on the instance through a path nobody asked for.
executor_crds="executorenrollments.core.devicechain.io instanceoperations.core.devicechain.io"
executor_namespace="dc-executor-system"

# executor_problems <crds present, one per line> <executor namespace names> <enrollments>
# <operations> <status output> prints one line per way the cluster is NOT in the inert state,
# and nothing when it is. A pure function, so the selftest can hand it the states it must
# tell apart.
executor_problems() {
  local crds="$1" ns="$2" enrollments="$3" operations="$4" status="$5" crd
  for crd in $executor_crds; do
    grep -qxF "$crd" <<<"$crds" || printf 'the resource definition %s is not installed\n' "$crd"
  done
  [[ -z "$ns" ]] || printf 'the executor namespace %s exists, so an executor was deployed\n' "$executor_namespace"
  [[ -z "$enrollments" ]] || printf 'an ExecutorEnrollment exists: %s\n' "$(tr '\n' ' ' <<<"$enrollments")"
  [[ -z "$operations" ]] || printf 'an InstanceOperation exists: %s\n' "$(tr '\n' ' ' <<<"$operations")"
  grep -qF "Executor is not enrolled." <<<"$status" ||
    printf 'executor status does not say the executor is not enrolled\n'
  grep -qF "No non-terminal InstanceOperations." <<<"$status" ||
    printf 'executor status does not say nothing is pending\n'
}

# executor_observe prints the five inputs executor_problems takes, NUL-separated is avoided
# by writing each to a variable set by the caller; it fills the globals executor_obs_*.
executor_observe() {
  executor_obs_crds="$(kubectl --context "$kube_context" get crd -o name 2>/dev/null | sed 's|^customresourcedefinition.apiextensions.k8s.io/||')" ||
    fail "could not list the cluster's resource definitions"
  executor_obs_ns="$(kubectl --context "$kube_context" get namespace "$executor_namespace" -o name 2>/dev/null)" || executor_obs_ns=""
  executor_obs_enrollments="$(kubectl --context "$kube_context" get executorenrollments.core.devicechain.io -o name 2>/dev/null)" || executor_obs_enrollments=""
  executor_obs_operations="$(kubectl --context "$kube_context" get instanceoperations.core.devicechain.io -o name 2>/dev/null)" || executor_obs_operations=""
  executor_obs_status="$("$target_dcctl" executor status --kube-context "$kube_context" 2>&1)" ||
    fail "dcctl executor status failed: $executor_obs_status"
}

cmd_executor() {
  need kubectl
  [[ -x "$target_dcctl" ]] || fail "the working tree's dcctl is not built at $target_dcctl; run 'upgrade' first"
  local problems
  say "THE EXECUTOR — present and inert after the upgrade?"
  executor_observe
  problems="$(executor_problems "$executor_obs_crds" "$executor_obs_ns" "$executor_obs_enrollments" "$executor_obs_operations" "$executor_obs_status")"
  [[ -z "$problems" ]] || fail "THE EXECUTOR IS NOT INERT AFTER THE UPGRADE:
$problems
This release's executor is a Preview that executes nothing: an upgrade installs its two resource
definitions and no executor, no enrollment and no operation."
  note "both resource definitions are installed; no executor namespace, enrollment or operation; status reports not enrolled ✓"

  # THE NEGATIVE CONTROL: an InstanceOperation, as an enrolled requester would create. The check
  # must now object; if it does not, the pass above could never have failed.
  local control="drill-inert-control"
  kubectl --context "$kube_context" apply -f - >/dev/null <<EOF || fail "could not create the control InstanceOperation"
apiVersion: core.devicechain.io/v1beta1
kind: InstanceOperation
metadata:
  name: $control
spec:
  action: Install
  enrollmentUID: drill-control
  protocolVersion: 1
EOF
  executor_observe
  kubectl --context "$kube_context" delete instanceoperations.core.devicechain.io "$control" --ignore-not-found >/dev/null 2>&1 || true
  problems="$(executor_problems "$executor_obs_crds" "$executor_obs_ns" "$executor_obs_enrollments" "$executor_obs_operations" "$executor_obs_status")"
  [[ -n "$problems" ]] || fail "THE CONTROL DID NOT FAIL: with an InstanceOperation present the inert check still passed, so its pass
above says nothing."
  note "control: with an InstanceOperation present the check objects ✓ (it can fail)"
  executor_observe
  problems="$(executor_problems "$executor_obs_crds" "$executor_obs_ns" "$executor_obs_enrollments" "$executor_obs_operations" "$executor_obs_status")"
  [[ -z "$problems" ]] || fail "the control InstanceOperation was not removed cleanly:
$problems"
  say "EXECUTOR INERT — installed as resource definitions only, and the check was shown to fail"
}

# ---------------------------------------------------------------------------
# attrlock — a baseline device-management pod writes attributes beside the upgraded ones
# ---------------------------------------------------------------------------
#
# THE CLAIM (the campaign-ledger foundation's roll window): while an instance rolls from the
# baseline to this release, pods of BOTH versions write device attributes, and the new pods'
# attribute protocol (a per-device lock and a generation head on every write) must not break the old
# pods' writes or leave rows behind. So, on the upgraded instance:
#
#   1. a pod running the BASELINE's device-management image and a pod running this release's write the
#      same device's attribute at the same time, and every write on both succeeds;
#   2. a new pod's write really does WAIT on the device's attribute lock while something holds it, which
#      is the protocol being in force rather than merely present, and an unrelated device's lock does not
#      delay it (the negative control);
#   3. nothing is left over: no attribute row and no generation head names a device that is gone, which
#      is what the readiness probe counts (dcctl bulk-change readiness, when it exists; the SQL it runs
#      otherwise), and the same query is shown to count a planted orphan.
#
# WHAT THIS DOES NOT COVER, said plainly: it drives attribute WRITES through the old pod, not its device
# DELETE. The delete-versus-writer window (the old delete order orphans a row, the sweep removes it) needs
# a controlled interleaving a live cluster cannot give, and is T-del-2 in
# backend/services/device-management/model/attribute_old_delete_integration_test.go.
attrlock_port=18461
attrlock_port_new=18462
attrlock_pids=()

attrlock_cleanup() {
  local pid
  for pid in "${attrlock_pids[@]}"; do
    kill "$pid" >/dev/null 2>&1 || true
  done
  attrlock_pids=()
  oldpod_cleanup oldpod-device-management
}

# attrlock_orphan_sql counts the attribute rows and generation heads whose device is gone: the same
# two predicates CountOrphanedDeviceAttributes (device-management/model/api_attribute_orphans.go) uses.
attrlock_orphan_sql='SELECT (SELECT count(*) FROM "device-management".entity_attributes a WHERE a.entity_type = '"'"'device'"'"' AND NOT EXISTS (SELECT 1 FROM "device-management".devices d WHERE d.id = a.entity_id)) + (SELECT count(*) FROM "device-management".entity_attribute_generations g WHERE NOT EXISTS (SELECT 1 FROM "device-management".devices d WHERE d.id = g.device_id))'

# attrlock_waiting <advisory waiters> <writer still running 0|1> says whether a write is observed WAITING on
# the lock: at least one waiter, and the write has not finished. Pure, so the selftest can hand it the states
# it must tell apart.
attrlock_waiting() {
  local waiters="$1" alive="$2"
  [[ "$waiters" =~ ^[0-9]+$ && "$alive" =~ ^[01]$ ]] || return 2
  [[ "$waiters" -ge 1 && "$alive" -eq 1 ]]
}

# attrlock_last_number prints the last line of its input that is only digits. psql prints command tags
# (BEGIN, INSERT 0 1, ROLLBACK) around a query's result, and the number the caller wants is the result
# between them. Pure, so the selftest can feed it that shape.
attrlock_last_number() {
  grep -E '^[0-9]+$' | tail -n 1
}

# attrlock_psql <pod> <sql> runs a batch against the platform database, and prints the last number it printed.
attrlock_psql() {
  local pod="$1" sql="$2" out
  out="$(kubectl --context "$kube_context" -n dc-system exec -i "$pod" --     psql -U postgres -d "$rdb_db" -Atq <<<"$sql")" || fail "psql failed on $pod: $sql"
  attrlock_last_number <<<"$out"
}

# attrlock_readiness_orphans reads the orphan count out of `dcctl bulk-change readiness -o json` on stdin, and
# fails for anything that is not a number: a null (the server could not count them), a missing field, or no
# JSON at all must never read as zero. Pure, so the selftest can feed it each.
attrlock_readiness_orphans() {
  jq -er '.orphanedAttributeRows | select(type == "number")' 2>/dev/null
}

# attrlock_readiness <tenant> runs the readiness command as the seed's identity and prints the orphan count.
attrlock_readiness() {
  local tenant="$1" email pw tls=() out
  email="$(jq -r '.identity.email' "$receipt")"
  pw="$(jq -r '.identity.password' "$receipt")"
  [[ "$api_scheme" == https ]] && tls=(--tls)
  out="$("$target_dcctl" bulk-change readiness -o json -s "$api_server" ${tls[@]+"${tls[@]}"} -t "$tenant"     --email "$email" --password "$pw" 2>/dev/null)" || true
  attrlock_readiness_orphans <<<"$out"
}

# attrlock_hold <pod> <device id> <seconds> holds the device's attribute lock in an open transaction, in
# the background, through the ONE SQL definition the platform's own writers call.
attrlock_hold() {
  local pod="$1" id="$2" secs="$3"
  kubectl --context "$kube_context" -n dc-system exec -i "$pod" -- psql -U postgres -d "$rdb_db" -Atq \
    -c "BEGIN; SELECT \"device-management\".dc_entity_attr_lock('device', $id); SELECT pg_sleep($secs); COMMIT;" \
    >/dev/null 2>&1 &
  attrlock_pids+=("$!")
}

# attrlock_diagnose prints what the database holds when a write was expected to wait and did not: the advisory
# locks and who holds them, the devices that share the seeded token, and the write's own output.
attrlock_diagnose() {
  local pod="$1" id="$2" tenant="$3"
  {
    echo "device id used: $id (tenant $tenant)"
    kubectl --context "$kube_context" -n dc-system exec -i "$pod" -- psql -U postgres -d "$rdb_db" -At       -c "SELECT 'advisory', pid, granted, mode, objid FROM pg_locks WHERE locktype = 'advisory'"       -c "SELECT 'device', id, tenant_id, token FROM \"device-management\".devices WHERE token = 'apiprobe-device'" 2>&1
    echo "--- the write's output:"
    cat "$work/attrlock-wait.log" 2>&1
  } >&2
}

# attr_phase_gate <protocol|pre-protocol> prints `run` when the attrlock and attrguard phases apply to a baseline
# of that protocol, `skip` when they do not; anything else fails (exit 2). Pure.
#
# Both phases assert that a BASELINE pod's attribute writes keep succeeding beside the upgraded pods. That holds
# only for a baseline that follows the writer protocol (v1.9.0 on): the guard refuses a pre-protocol pod's
# writes BY DESIGN (DCAP1), and `dcctl upgrade` refuses that skipped minor without its override. A run from such
# a baseline is the bulkchange phase's baseline control, which requires those refusals; so these two phases
# skip it BY NAME rather than fail on the refusal the control exists to show.
attr_phase_gate() {
  case "$1" in
  protocol) echo run ;;
  pre-protocol) echo skip ;;
  *) return 2 ;;
  esac
}

# A candidate wrapper supplies a fresh status file for each phase. Ordinary
# upgrade runs keep the skip diagnostics and continue. An argument is recorded with the skip.
mark_upgrade_phase_skipped() {
  if [[ -n "${DC_UPGRADE_PHASE_STATUS:-}" ]]; then
    printf '%s\n' "skipped${1:+ $1}" >"$DC_UPGRADE_PHASE_STATUS" || fail "cannot record the skipped phase"
  fi
}

# shared_login_baseline <tag>: true for a v1 baseline. Its device-management and command-delivery sign in to
# the relational store as the instance, which the v2.0 upgrade takes away from their schemas while both are
# stopped. So no install has such a pod beside v2.0 ones. Keyed on the version alone, never on a failure.
shared_login_baseline() {
  [[ "$1" == v1.* ]]
}

# old_writer_phase_skips <phase> succeeds (after saying so) when <phase> needs a baseline pod of those two
# areas beside the upgraded ones and the baseline is a v1 release. It runs again on a v2 baseline.
old_writer_phase_skips() {
  shared_login_baseline "$baseline_tag" || return 1
  control_not_run "$1" "a $baseline_tag device-management or command-delivery pod cannot run beside v2.0"
  say "$1 — SKIPPED BY NAME: it needs a $baseline_tag device-management or command-delivery pod beside the
upgraded ones. The upgrade to v2.0 stops both areas and moves their schemas to logins of their own, so no
install can be in that state. The PostgreSQL 16 tests of both areas cover the locks and guards."
  mark_upgrade_phase_skipped "$baseline_tag" # The verdict accepts this skip for a v1 baseline only.
  return 0
}

# shared_login_refusal <context> <namespace> reads a refused upgrade's output and prints the arguments of the
# kubectl command it names, when the refusal is exactly the one about both areas' shared login. Pure.
shared_login_refusal() {
  local text command="--context $1 -n $2 scale --replicas=0 deployment/command-delivery deployment/device-management"
  text="$(cat)"
  [[ "$text" == *"command-delivery and device-management still signs in to the relational store as the instance"* &&
     "$text" == *"Stop it with \`kubectl $command\`"* ]] || return 1
  printf '%s\n' "$command"
}

# stop_shared_login_areas: only a stamped v2 release dcctl stops the instance for the crossing (its pause needs
# the published manifests). The dcctl a pull request builds has no stamp and refuses instead, so do what its
# refusal says, with its own command, and let the ordinary upgrade below run.
stop_shared_login_areas() {
  local ns out command area
  ns="$(instance_namespace)"
  say "dcctl upgrade must refuse while device-management and command-delivery run on the instance's login"
  out="$("$target_dcctl" "$@" 2>&1)" && fail "THE UPGRADE DID NOT REFUSE to move the schemas under running $baseline_tag pods:
$out"
  command="$(shared_login_refusal "$kube_context" "$ns" <<<"$out")" ||
    fail "the upgrade failed for another reason than the shared database login:
$out"
  note "refused, naming both areas and the command to run ✓"
  # shellcheck disable=SC2086 # the command as printed, word by word
  kubectl $command || fail "the command the refusal names failed: kubectl $command"
  for area in device-management command-delivery; do
    kubectl --context "$kube_context" -n "$ns" wait --for=delete pod -l "devicechain.io/functional-area=$area" --timeout=300s ||
      fail "the $area pods did not stop"
  done
}

# attr_phase_skips <phase> succeeds (after saying so) when <phase> does not apply to this run's baseline.
attr_phase_skips() {
  local proto gate
  old_writer_phase_skips "$1" && return 0
  proto="$(bc_protocol_of "$baseline_src")" || fail "cannot tell whether $baseline_tag follows the writer protocol"
  gate="$(attr_phase_gate "$proto")" || fail "unknown writer protocol '$proto' for $baseline_tag"
  [[ "$gate" == skip ]] || return 1
  control_not_run "$1" "$baseline_tag predates the attribute writer protocol"
  say "$1 — SKIPPED BY NAME: $baseline_tag predates the attribute writer protocol, so the guard refuses its pod's
attribute writes by design. The bulkchange phase's baseline control requires exactly those refusals."
  mark_upgrade_phase_skipped
  return 0
}

cmd_attrlock() {
  need kubectl
  need jq
  resolve_baseline_tag
  [[ -s "$receipt" ]] || fail "$receipt is missing; run 'up' and 'upgrade' first: the writes are to the device the seed made"
  attr_phase_skips "ATTRIBUTE LOCK" && return 0
  [[ -x "$apiprobe" ]] || build_apiprobe
  local ns deploy json live image pod dev_id tenant waiters p_old p_new p_hold rc i
  ns="$(instance_namespace)"
  say "ATTRIBUTE LOCK — a $baseline_tag device-management pod beside the upgraded ones"
  trap attrlock_cleanup EXIT

  deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments \
    -l "devicechain.io/functional-area=device-management" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || deploy=""
  [[ -n "$deploy" ]] || fail "this instance runs no device-management Deployment"
  json="$(kubectl --context "$kube_context" -n "$ns" get deployment "$deploy" -o json)" ||
    fail "could not read deployment $deploy"
  live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
  image="$(oldpod_image "$live" "$baseline_tag")" || fail "cannot derive $baseline_tag's device-management image from '$live'"
  oldpod_manifest "$json" oldpod-device-management "$image" | kubectl --context "$kube_context" -n "$ns" apply -f - >/dev/null ||
    fail "could not create the $baseline_tag device-management copy ($image)"
  oldpod_wait oldpod-device-management 300 || {
    kubectl --context "$kube_context" -n "$ns" logs deployment/oldpod-device-management --tail=30 >&2 2>/dev/null || true
    fail "the $baseline_tag device-management copy did not become Ready ($image)"
  }
  kubectl --context "$kube_context" -n "$ns" port-forward deployment/oldpod-device-management "${attrlock_port}:8080" \
    >"$work/attrlock-forward.log" 2>&1 &
  attrlock_pids+=("$!")
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$attrlock_port") 2>/dev/null && break
    sleep 1
  done
  (exec 3<>"/dev/tcp/127.0.0.1/$attrlock_port") 2>/dev/null ||
    fail "the port-forward to the $baseline_tag pod never opened on $attrlock_port: $(cat "$work/attrlock-forward.log")"

  # 🔴 THE UPGRADED PODS ARE REACHED THROUGH THEIR OWN PORT-FORWARD, NOT THE INGRESS. The baseline copy keeps the
  # live pods' labels (the network policy selects on them), so the Service routes to it too, and a write
  # through the ingress lands on it about half the time: the lock-wait check below then saw a v1.8 pod, which
  # takes no lock, answer instantly. A forward to the ORIGINAL Deployment can only reach a pod of this release.
  kubectl --context "$kube_context" -n "$ns" port-forward "deployment/$deploy" "${attrlock_port_new}:8080"     >"$work/attrlock-forward-new.log" 2>&1 &
  attrlock_pids+=("$!")
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$attrlock_port_new") 2>/dev/null && break
    sleep 1
  done
  (exec 3<>"/dev/tcp/127.0.0.1/$attrlock_port_new") 2>/dev/null ||
    fail "the port-forward to the upgraded pod never opened on $attrlock_port_new: $(cat "$work/attrlock-forward-new.log")"

  # 1. BOTH versions write the same device at once, and every write succeeds.
  local old_url="http://127.0.0.1:$attrlock_port/graphql" new_url="http://127.0.0.1:$attrlock_port_new/graphql" args
  args=(--server "$api_server" --scheme "$api_scheme" --receipt "$receipt")
  "$apiprobe" attrwrite "${args[@]}" --url "$old_url" --count 40 >"$work/attrlock-old.log" 2>&1 &
  p_old=$!
  "$apiprobe" attrwrite "${args[@]}" --url "$new_url" --count 40 >"$work/attrlock-new.log" 2>&1 &
  p_new=$!
  rc=0; wait "$p_old" || rc=$?
  [[ "$rc" -eq 0 ]] || fail "WRITES THROUGH THE $baseline_tag POD FAILED while the upgraded pods write the same device (exit $rc):
$(cat "$work/attrlock-old.log")
A baseline pod's attribute write must keep succeeding through the roll."
  rc=0; wait "$p_new" || rc=$?
  [[ "$rc" -eq 0 ]] || fail "WRITES THROUGH THE UPGRADED PODS FAILED while a $baseline_tag pod writes the same device (exit $rc):
$(cat "$work/attrlock-new.log")"
  note "40 writes through a $baseline_tag pod and 40 through the upgraded pods, to one device at the same time, all accepted ✓"

  # 2. The protocol is in force: a write waits on the device's lock while it is held.
  pod="$(pg_pod)"
  rdb_db="$(rdb_database "$pod" entity_attribute_generations)"
  # The seed's tenant, not any tenant: the table sweep later seeds a second tenant whose device has the
  # same token, and the lock is per device id, so the wrong one holds a lock the write never asks for.
  tenant="$(jq -r '.tenant' "$receipt")"
  [[ -n "$tenant" && "$tenant" != null && "$tenant" =~ ^[A-Za-z0-9_-]+$ ]] || fail "the receipt names no usable tenant ('$tenant')"
  dev_id="$(attrlock_psql "$pod" "SELECT id FROM \"device-management\".devices WHERE tenant_id = '$tenant' AND token = 'apiprobe-device'")"
  [[ "$dev_id" =~ ^[0-9]+$ ]] || fail "could not find the seeded device's id in tenant $tenant (got '$dev_id')"

  attrlock_hold "$pod" "$dev_id" 14
  p_hold=$!
  sleep 3
  "$apiprobe" attrwrite "${args[@]}" --url "$new_url" --count 1 >"$work/attrlock-wait.log" 2>&1 &
  p_new=$!
  sleep 3
  waiters="$(attrlock_psql "$pod" "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted")"
  rc=1; kill -0 "$p_new" 2>/dev/null && rc=0
  attrlock_waiting "$waiters" "$((1 - rc))" || attrlock_diagnose "$pod" "$dev_id" "$tenant"
  attrlock_waiting "$waiters" "$((1 - rc))" || fail "NO WRITE WAS WAITING ON THE DEVICE LOCK while it was held (advisory waiters: $waiters, write still running: $((1 - rc))).
The upgraded pods' attribute protocol did not take the lock, so it is not in force."
  rc=0; wait "$p_new" || rc=$?
  [[ "$rc" -eq 0 ]] || fail "the write that waited on the lock did not succeed once it was released (exit $rc): $(cat "$work/attrlock-wait.log")"
  wait "$p_hold" 2>/dev/null || true
  note "a write through the upgraded pods WAITED on the held device lock and succeeded when it was released ✓"

  # THE NEGATIVE CONTROL: the lock held is a DIFFERENT device's. The write must not wait.
  attrlock_hold "$pod" "$((dev_id + 1000000))" 14
  p_hold=$!
  sleep 3
  rc=0
  "$apiprobe" attrwrite "${args[@]}" --url "$new_url" --count 1 >"$work/attrlock-ctl.log" 2>&1 &
  p_new=$!
  for i in $(seq 1 8); do kill -0 "$p_new" 2>/dev/null || break; sleep 1; done
  if kill -0 "$p_new" 2>/dev/null; then
    waiters="$(attrlock_psql "$pod" "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted")"
    fail "THE CONTROL WAITED: a lock held on ANOTHER device delayed this device's write (advisory waiters: $waiters). So the
wait seen above does not show the protocol locking per device; it shows something slower."
  fi
  wait "$p_new" || fail "the control write failed: $(cat "$work/attrlock-ctl.log")"
  wait "$p_hold" 2>/dev/null || true
  note "control: a lock held on another device does NOT delay this device's write ✓ (the wait above is the device's own lock)"

  # 3. Nothing left over, and the query is shown to count one.
  local orphans planted
  orphans="$(attrlock_psql "$pod" "$attrlock_orphan_sql")"
  [[ "$orphans" == "0" ]] || fail "ORPHANED ATTRIBUTE ROWS OR GENERATION HEADS AFTER THE ROLL WINDOW: $orphans name a device that is gone.
The sweep removes them, and dcctl bulk-change readiness reports them; a roll that writes attributes from both
versions must leave none."
  planted="$(attrlock_psql "$pod" "BEGIN; INSERT INTO \"device-management\".entity_attribute_generations (id, tenant_id, device_id, scope, attr_key, generation) VALUES ((SELECT COALESCE(max(id), 0) + 1000000 FROM \"device-management\".entity_attribute_generations), 'drill-orphan-control', 999999999, 'SHARED', 'drill-control', 1); $attrlock_orphan_sql; ROLLBACK")"
  [[ "$planted" =~ ^[0-9]+$ && "$planted" -ge 1 ]] ||
    fail "THE ORPHAN CHECK DID NOT SEE A PLANTED ORPHAN (it counted '$planted' with one planted), so its 0 above says nothing."
  orphans="$(attrlock_psql "$pod" "$attrlock_orphan_sql")"
  [[ "$orphans" == "0" ]] || fail "the planted orphan was not rolled back cleanly ($orphans left)"
  note "no orphaned attribute row or generation head, and the same query counts a planted one ✓ (it can fail)"

  # The platform's OWN answer, as an operator gets it: dcctl bulk-change readiness reports the same count through
  # the API, for this tenant. It exits non-zero in this release (enforcement is not installed, by design), so
  # its JSON is read and its exit status is not. The SQL above is kept as the cross-check: it counts every
  # tenant, this counts the seed's, and the two must agree here because only this tenant wrote.
  [[ -x "$target_dcctl" ]] || build_target_dcctl
  # 🔴 THE BASELINE COPY MUST BE GONE FIRST. dcctl reaches device-management through the ingress, the copy keeps
  # the live pods' labels, and a v1.8 pod serves no bulkChangeReadiness: a query routed to it would fail for
  # a reason that is not the release's. Deleted and waited on, not merely asked to go.
  attrlock_cleanup
  kubectl --context "$kube_context" -n "$ns" wait --for=delete pod -l "$oldpod_label=oldpod-device-management" --timeout=120s >/dev/null 2>&1 ||
    fail "the $baseline_tag device-management copy did not terminate, so readiness could be answered by it"
  local ready
  ready="$(attrlock_readiness "$tenant")" ||
    fail "dcctl bulk-change readiness reported no orphan count (it must answer for the seed's tenant, as that tenant's administrator)"
  [[ "$ready" == "0" ]] || fail "dcctl bulk-change readiness reports $ready orphaned attribute row(s) after the roll window; the SQL count says $orphans. A roll that writes attributes from both versions must leave none."
  note "dcctl bulk-change readiness agrees with the SQL: 0 orphans ✓"
  # ...and it is shown to count one: a generation head for a device that does not exist, COMMITTED so the API sees it,
  # then removed.
  attrlock_psql "$pod" "INSERT INTO \"device-management\".entity_attribute_generations (id, tenant_id, device_id, scope, attr_key, generation) VALUES ((SELECT COALESCE(max(id), 0) + 1000000 FROM \"device-management\".entity_attribute_generations), '$tenant', 999999999, 'SHARED', 'drill-readiness-control', 1)" >/dev/null || true
  ready="$(attrlock_readiness "$tenant")" || ready=""
  attrlock_psql "$pod" "DELETE FROM \"device-management\".entity_attribute_generations WHERE tenant_id = '$tenant' AND device_id = 999999999 AND attr_key = 'drill-readiness-control'" >/dev/null || true
  [[ "$ready" =~ ^[0-9]+$ && "$ready" -ge 1 ]] ||
    fail "THE READINESS CHECK DID NOT SEE A PLANTED ORPHAN (it reported '$ready' with one committed), so its 0 above says nothing."
  ready="$(attrlock_readiness "$tenant")" || ready=""
  [[ "$ready" == "0" ]] || fail "the planted orphan was not removed cleanly (readiness reports '$ready')"
  note "readiness counted a planted orphan ✓ (it can fail), and reads 0 again once it is removed"

  attrlock_cleanup
  trap - EXIT
  say "ATTRIBUTE LOCK HOLDS — $baseline_tag and upgraded pods wrote one device at once, the lock was in force, and nothing was left behind"
}

# ---------------------------------------------------------------------------
# attrguard — the database guard behind the attribute writer protocol, across the roll (I-17)
# ---------------------------------------------------------------------------
#
# THE CLAIM: this release installs a trigger on entity_attributes that refuses (SQLSTATE DCAP1) any write to a
# device's SHARED attribute that is not made inside a transaction that set devicechain.attr_protocol to 1.
# That is only safe because every pod of the release before this one already sets it. So, on the upgraded
# instance:
#
#   1. the platform reports the guard ENFORCED (dcctl bulk-change readiness), so the checks below run against a
#      guard that is in force rather than one that is merely present;
#   2. a pod running the BASELINE's device-management image, which is what keeps writing through a roll, still
#      has every one of its attribute writes accepted under the trigger;
#   3. THE NEGATIVE CONTROL: an unmarked writer is refused with DCAP1, the same write marked is accepted, and the
#      same unmarked write is accepted with the trigger switched off inside a rolled-back transaction. The third
#      is what shows the refusal came from the trigger and not from something else about the write.
#   4. the BASELINE pod's attribute DELETE passes under the trigger too (every write above is an INSERT or an
#      UPDATE). The API's delete is a SOFT delete (deleted_at stamped, an UPDATE under the trigger), so the
#      check is that the live row goes and exactly one tombstone appears. Control: while the row is still there,
#      the same soft delete and a hard DELETE, both unmarked in SQL, are refused with DCAP1, so the delete
#      passing is the old pod's marker.
#   5. a TENANT PURGE run by the BASELINE's user-management, as the only user-management running, erases every
#      SHARED attribute row of a throwaway tenant. The purge deletes a whole tenant's rows in one transaction it
#      marks itself, and here it does so under a trigger its own release never installed. Controls: the tenant
#      holds the seeded rows just before deleteTenant, so "none left" cannot pass on a tenant that never had any;
#      and the purge's own DELETE, unmarked, is refused with DCAP1, so the rows going is the marker's doing and
#      not a trigger that lets deletes through.
#
# 🔴 THE PURGE CONTROL IS NOT "the same purge with the marker forced off", BECAUSE THAT CANNOT BE BUILT. The
# purge marks with set_config(..., true) INSIDE its own transaction, and a transaction-local setting overrides
# any session default PGOPTIONS could plant (-c devicechain.attr_protocol=0 is simply overwritten). Nothing
# outside the binary can unmark it. The unmarked DELETE in SQL is that purge with its marker removed, which is
# the only form of the inverse that exists.
#
# WHAT THIS DOES NOT COVER, said plainly: a pod from BEFORE the marker shipped (a skipped minor) is not run, so
# its refusal is shown with plain SQL standing in for it; it is the release notes' warning, not a supported roll.
attrguard_port=18463
attrguard_um_port=18468
attrguard_pids=()
# Set only while the live user-management Deployment is scaled to zero for step 5, so cleanup puts it back.
attrguard_um_deploy=""
attrguard_um_replicas=""

attrguard_cleanup() {
  local pid
  for pid in "${attrguard_pids[@]}"; do
    kill "$pid" 2>/dev/null || true
  done
  attrguard_pids=()
  kubectl --context "$kube_context" -n "${attrguard_ns:-dc-system}" delete deployment oldpod-device-management \
    oldpod-user-management --ignore-not-found >/dev/null 2>&1 || true
  if [[ -n "$attrguard_um_replicas" ]]; then
    kubectl --context "$kube_context" -n "${attrguard_ns:-dc-system}" scale deployment "$attrguard_um_deploy" \
      --replicas "$attrguard_um_replicas" >/dev/null 2>&1 ||
      warn "could not restore deployment $attrguard_um_deploy to $attrguard_um_replicas replica(s); do it by hand"
    attrguard_um_replicas=""
  fi
}

# attrguard_wait_port <port> <log> waits for a port-forward this phase opened.
attrguard_wait_port() {
  local port="$1" log="$2" i
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && return 0
    sleep 1
  done
  fail "the port-forward never opened on $port: $(cat "$log")"
}

# attrguard_count_sql <tenant> [<extra predicate>] counts a tenant's device SHARED attribute rows: the rows the
# trigger guards.
attrguard_count_sql() {
  printf "SELECT count(*) FROM \"device-management\".entity_attributes WHERE tenant_id = '%s' AND entity_type = 'device' AND scope = 'SHARED' %s" "$1" "${2:-}"
}

# attrguard_delete_sql <tenant> [<extra predicate>] is one unmarked DELETE of those rows: with no predicate, the
# tenant purge's own statement for this table.
attrguard_delete_sql() {
  printf "DELETE FROM \"device-management\".entity_attributes WHERE tenant_id = '%s' AND entity_type = 'device' AND scope = 'SHARED' %s" "$1" "${2:-}"
}

# attrguard_refused <psql output> says whether a statement was refused by the guard: SQLSTATE DCAP1, or the
# guard's own message. Pure, so the selftest can feed it a refusal, a success and an unrelated error.
attrguard_refused() {
  grep -qE 'DCAP1|without the writer protocol marker' <<<"$1"
}

# attrguard_enforcement reads the enforcement state out of `dcctl bulk-change readiness -o json` on stdin, and fails for
# anything that is not a string: a missing field or no JSON must never read as enforced. Pure.
attrguard_enforcement() {
  jq -er '.enforcement | select(type == "string")' 2>/dev/null
}

# attrguard_sql <pod> <sql> runs a batch against the platform database and prints everything psql said, errors
# included, then the exit status on the last line. It never fails the rig itself: the caller judges the output.
attrguard_sql() {
  local pod="$1" sql="$2" out rc=0
  out="$(kubectl --context "$kube_context" -n dc-system exec -i "$pod" -- \
    psql -U postgres -d "$rdb_db" -v ON_ERROR_STOP=1 -Atq <<<"${sql/BEGIN;/BEGIN; $(control_writer_sql device-management);}" 2>&1)" || rc=$?
  printf '%s\nrc=%s\n' "$out" "$rc"
}

# control_writer_sql <area> continues the transaction as the area's own login and schema owner. Above the
# writer floor the database admits no superuser. Before the area had its own login, both are the instance's.
control_writer_sql() {
  printf '%s' "DO \$\$ BEGIN PERFORM set_config('session_authorization', regexp_replace(o, 'migrate\$', 'serve'), true), set_config('role', o, true) FROM (SELECT pg_get_userbyid(nspowner)::text o FROM pg_namespace WHERE nspname = '$1') n; END \$\$"
}

# attrguard_insert_sql <tenant> <device id> <key> is one unmarked write to a device's SHARED attribute.
attrguard_insert_sql() {
  printf "INSERT INTO \"device-management\".entity_attributes (created_at, updated_at, tenant_id, entity_type, entity_id, scope, attr_key, value_type, value, last_updated) VALUES (now(), now(), '%s', 'device', %s, 'SHARED', '%s', 'STRING', 'v', now())" "$1" "$2" "$3"
}

cmd_attrguard() {
  need kubectl
  need jq
  resolve_baseline_tag
  [[ -s "$receipt" ]] || fail "$receipt is missing; run 'up' and 'upgrade' first: the writes are to the device the seed made"
  attr_phase_skips "ATTRIBUTE GUARD" && return 0
  [[ -x "$apiprobe" ]] || build_apiprobe
  [[ -x "$target_dcctl" ]] || build_target_dcctl
  local ns deploy json live image pod dev_id tenant out i rc enforcement
  ns="$(instance_namespace)"
  attrguard_ns="$ns"
  say "ATTRIBUTE GUARD — the database refuses unmarked writes, and a $baseline_tag pod's writes still pass"
  trap attrguard_cleanup EXIT

  tenant="$(jq -r '.tenant' "$receipt")"
  [[ -n "$tenant" && "$tenant" != null && "$tenant" =~ ^[A-Za-z0-9_-]+$ ]] || fail "the receipt names no usable tenant ('$tenant')"

  # 1. The guard is in force, as an operator is told it: read BEFORE the baseline copy exists, because the copy
  # keeps the live pods' labels and a v1.9 pod could answer the readiness query.
  local email pw tls=()
  email="$(jq -r '.identity.email' "$receipt")"
  pw="$(jq -r '.identity.password' "$receipt")"
  [[ "$api_scheme" == https ]] && tls=(--tls)
  out="$("$target_dcctl" bulk-change readiness -o json -s "$api_server" ${tls[@]+"${tls[@]}"} -t "$tenant" \
    --email "$email" --password "$pw" 2>/dev/null)" || true
  enforcement="$(attrguard_enforcement <<<"$out")" || enforcement=""
  [[ "$enforcement" == "ENFORCED" ]] ||
    fail "THE GUARD IS NOT ENFORCED after the upgrade (dcctl bulk-change readiness reports '${enforcement:-nothing}'): $out
Every check below would be run against a database that does not refuse anything."
  note "dcctl bulk-change readiness reports the attribute guard ENFORCED ✓"

  pod="$(pg_pod)"
  rdb_db="$(rdb_database "$pod" entity_attributes)"
  dev_id="$(attrlock_psql "$pod" "SELECT id FROM \"device-management\".devices WHERE tenant_id = '$tenant' AND token = 'apiprobe-device'")"
  [[ "$dev_id" =~ ^[0-9]+$ ]] || fail "could not find the seeded device's id in tenant $tenant (got '$dev_id')"

  # 2. A baseline pod's writes still pass under the trigger.
  deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments \
    -l "devicechain.io/functional-area=device-management" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || deploy=""
  [[ -n "$deploy" ]] || fail "this instance runs no device-management Deployment"
  json="$(kubectl --context "$kube_context" -n "$ns" get deployment "$deploy" -o json)" || fail "could not read deployment $deploy"
  live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
  image="$(oldpod_image "$live" "$baseline_tag")" || fail "cannot derive $baseline_tag's device-management image from '$live'"
  oldpod_manifest "$json" oldpod-device-management "$image" | kubectl --context "$kube_context" -n "$ns" apply -f - >/dev/null ||
    fail "could not create the $baseline_tag device-management copy ($image)"
  oldpod_wait oldpod-device-management 300 || {
    kubectl --context "$kube_context" -n "$ns" logs deployment/oldpod-device-management --tail=30 >&2 2>/dev/null || true
    fail "the $baseline_tag device-management copy did not become Ready ($image)"
  }
  kubectl --context "$kube_context" -n "$ns" port-forward deployment/oldpod-device-management "${attrguard_port}:8080" \
    >"$work/attrguard-forward.log" 2>&1 &
  attrguard_pids+=("$!")
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$attrguard_port") 2>/dev/null && break
    sleep 1
  done
  (exec 3<>"/dev/tcp/127.0.0.1/$attrguard_port") 2>/dev/null ||
    fail "the port-forward to the $baseline_tag pod never opened on $attrguard_port: $(cat "$work/attrguard-forward.log")"

  local args
  args=(--server "$api_server" --scheme "$api_scheme" --receipt "$receipt")
  rc=0
  "$apiprobe" attrwrite "${args[@]}" --url "http://127.0.0.1:$attrguard_port/graphql" --count 40 >"$work/attrguard-old.log" 2>&1 || rc=$?
  [[ "$rc" -eq 0 ]] || fail "WRITES THROUGH THE $baseline_tag POD WERE REFUSED once the guard is installed (exit $rc):
$(cat "$work/attrguard-old.log")
A baseline pod marks its attribute writes, so the trigger must pass them; if it does not, the roll breaks every
attribute write that reaches an old pod."
  note "40 attribute writes through a $baseline_tag pod, under the guard, all accepted ✓"

  # 3. The negative control.
  out="$(attrguard_sql "$pod" "BEGIN; $(attrguard_insert_sql "$tenant" "$dev_id" drill-guard-unmarked); ROLLBACK;")"
  attrguard_refused "$out" ||
    fail "AN UNMARKED WRITE WAS NOT REFUSED: the guard is installed and reported ENFORCED but a write that skips the writer protocol was accepted:
$out"
  note "control: an unmarked write to a device's SHARED attribute is refused (DCAP1) ✓"
  out="$(attrguard_sql "$pod" "BEGIN; SELECT set_config('devicechain.attr_protocol', '1', true); $(attrguard_insert_sql "$tenant" "$dev_id" drill-guard-marked); ROLLBACK;")"
  attrguard_refused "$out" && fail "A MARKED WRITE WAS REFUSED, so the refusal above says nothing about the marker:
$out"
  [[ "$out" == *"rc=0" ]] || fail "the marked control write failed for another reason:
$out"
  note "control: the same write, marked, is accepted ✓"
  # The table carries TWO guard triggers, and an unmarked write is refused by BOTH (the second, which also refuses a
  # session whose marker came from a default, answers an unmarked write with the same DCAP1 as the first). So the
  # control has three arms: with both off the write passes (the refusal is the triggers', nothing else's), and with
  # either one switched off alone it is still refused, which shows each one refuses the write on its own. Each arm
  # is its own rolled-back transaction.
  local guard_attr_table='"device-management".entity_attributes' guard_t1=dc_enforce_attr_protocol guard_t2=dc_enforce_attr_protocol_origin
  out="$(attrguard_sql "$pod" "BEGIN; ALTER TABLE $guard_attr_table DISABLE TRIGGER $guard_t1; ALTER TABLE $guard_attr_table DISABLE TRIGGER $guard_t2; $(attrguard_insert_sql "$tenant" "$dev_id" drill-guard-disabled); ROLLBACK;")"
  attrguard_refused "$out" && fail "THE WRITE WAS REFUSED WITH BOTH GUARD TRIGGERS SWITCHED OFF, so the refusal does not come from the triggers:
$out"
  [[ "$out" == *"rc=0" ]] || fail "the both-triggers-off control failed for another reason:
$out"
  out="$(attrguard_sql "$pod" "BEGIN; ALTER TABLE $guard_attr_table DISABLE TRIGGER $guard_t2; $(attrguard_insert_sql "$tenant" "$dev_id" drill-guard-first-only); ROLLBACK;")"
  attrguard_refused "$out" ||
    fail "AN UNMARKED WRITE WAS NOT REFUSED BY $guard_t1 ALONE (the other trigger switched off):
$out"
  out="$(attrguard_sql "$pod" "BEGIN; ALTER TABLE $guard_attr_table DISABLE TRIGGER $guard_t1; $(attrguard_insert_sql "$tenant" "$dev_id" drill-guard-second-only); ROLLBACK;")"
  attrguard_refused "$out" ||
    fail "AN UNMARKED WRITE WAS NOT REFUSED BY $guard_t2 ALONE (the other trigger switched off):
$out"
  note "control: with both triggers off (rolled back) the unmarked write is accepted, and each trigger alone refuses it, so the refusal is theirs ✓"

  # 4. A baseline pod's attribute DELETE. Its controls first, while the row is there to refuse a delete of.
  #
  # 🔴 THE API'S DELETE IS A SOFT DELETE. EntityAttribute embeds gorm.Model, and the writer's unset is
  # tx.Where(...).Delete(&EntityAttribute{}) with no Unscoped, so the row stays with deleted_at stamped; every
  # read filters deleted_at IS NULL, which is what "deleted" means to the API. So the live row must go (live
  # count 1 -> 0) AND exactly one new tombstone must appear: a delete that was swallowed leaves the live row,
  # and one that went some other way leaves no tombstone. Both arms of the trigger are shown refusing: the
  # stamp is an UPDATE, a hard delete is a DELETE.
  local olddel=drill-guard-old-delete olddel_pred live_pred dead_pred rows dead_before
  olddel_pred="AND entity_id = $dev_id AND attr_key = '$olddel'"
  live_pred="$olddel_pred AND deleted_at IS NULL"
  dead_pred="$olddel_pred AND deleted_at IS NOT NULL"
  "$apiprobe" attrwrite "${args[@]}" --url "http://127.0.0.1:$attrguard_port/graphql" --key "$olddel" >"$work/attrguard-olddel.log" 2>&1 ||
    fail "could not write $olddel through the $baseline_tag pod: $(cat "$work/attrguard-olddel.log")"
  rows="$(attrlock_psql "$pod" "$(attrguard_count_sql "$tenant" "$live_pred")")"
  [[ "$rows" == 1 ]] || fail "the $baseline_tag pod's write of $olddel left $rows live row(s), not 1, so its delete below would prove nothing"
  dead_before="$(attrlock_psql "$pod" "$(attrguard_count_sql "$tenant" "$dead_pred")")"
  out="$(attrguard_sql "$pod" "BEGIN; UPDATE \"device-management\".entity_attributes SET deleted_at = now() WHERE tenant_id = '$tenant' AND entity_type = 'device' AND scope = 'SHARED' $live_pred; ROLLBACK;")"
  attrguard_refused "$out" ||
    fail "AN UNMARKED SOFT DELETE WAS NOT REFUSED: the guard passed stamping deleted_at on a device's SHARED attribute outside the writer protocol:
$out"
  out="$(attrguard_sql "$pod" "BEGIN; $(attrguard_delete_sql "$tenant" "$olddel_pred"); ROLLBACK;")"
  attrguard_refused "$out" ||
    fail "AN UNMARKED DELETE WAS NOT REFUSED: the guard passed a delete of a device's SHARED attribute that skips the writer protocol:
$out"
  note "control: an unmarked soft delete (deleted_at stamped) and an unmarked hard DELETE of a device's SHARED attribute are both refused (DCAP1) ✓"
  rc=0
  "$apiprobe" attrwrite "${args[@]}" --url "http://127.0.0.1:$attrguard_port/graphql" --key "$olddel" --delete >>"$work/attrguard-olddel.log" 2>&1 || rc=$?
  [[ "$rc" -eq 0 ]] || fail "AN ATTRIBUTE DELETE THROUGH THE $baseline_tag POD WAS REFUSED under the guard (exit $rc):
$(cat "$work/attrguard-olddel.log")
A baseline pod marks its deletes, so the trigger must pass them; if it does not, every attribute delete that
reaches an old pod during the roll fails."
  rows="$(attrlock_psql "$pod" "$(attrguard_count_sql "$tenant" "$live_pred")")"
  [[ "$rows" == 0 ]] || fail "the $baseline_tag pod answered that it deleted $olddel, and $rows LIVE row(s) of it (deleted_at IS NULL) are still there"
  rows="$(attrlock_psql "$pod" "$(attrguard_count_sql "$tenant" "$dead_pred")")"
  [[ "$rows" == "$((dead_before + 1))" ]] || fail "the $baseline_tag pod's delete of $olddel left $rows tombstone(s) where $((dead_before + 1)) were expected
($dead_before before it): the row went some way other than the API's soft delete"
  note "an attribute delete through a $baseline_tag pod, under the guard, accepted: the live row gone, one tombstone stamped ✓"

  # And nothing was left: the control writes were all rolled back, and the trigger is still enforcing (read below).
  attrguard_cleanup
  kubectl --context "$kube_context" -n "$ns" wait --for=delete pod -l "$oldpod_label=oldpod-device-management" --timeout=120s >/dev/null 2>&1 ||
    fail "the $baseline_tag device-management copy did not terminate"
  out="$("$target_dcctl" bulk-change readiness -o json -s "$api_server" ${tls[@]+"${tls[@]}"} -t "$tenant" \
    --email "$email" --password "$pw" 2>/dev/null)" || true
  enforcement="$(attrguard_enforcement <<<"$out")" || enforcement=""
  [[ "$enforcement" == "ENFORCED" ]] || fail "the guard is no longer ENFORCED after the controls ('${enforcement:-nothing}'); a control left it changed"

  # 5. A tenant purge, run by the baseline's user-management.
  attrguard_purge "$pod"
  trap - EXIT
  say "ATTRIBUTE GUARD HOLDS — enforced, $baseline_tag pods' writes, deletes and tenant purge pass, an unmarked writer is refused, and the refusal is the trigger's"
}

# attrguard_purge <postgres pod> is step 5 of the attrguard phase: a throwaway tenant, seeded through the upgraded
# pods, is deleted and purged with a BASELINE user-management as the only one running.
#
# 🔴 THE LIVE user-management IS SCALED TO ZERO FOR THE PURGE, AND THAT IS THE ONLY WAY TO KNOW WHO RAN IT. Every
# replica runs the purge coordinator and a pass goes to whichever takes its advisory lock first, so with an
# upgraded pod beside the copy the evidence could be either release's. Nothing reconciles the Deployment's replica
# count back (the operator only reads Deployments for status), and attrguard_cleanup restores it on any exit.
attrguard_purge() {
  local pod="$1" ns token state deploy json live image replicas rows admin_pw out deadline left
  local live_sel="devicechain.io/functional-area=user-management,!$oldpod_label"
  ns="$(instance_namespace)"
  token="agpurge-$(date -u +%Y%m%d%H%M%S)"
  state="$work/attrguard-purge.json"
  admin_pw="$(superuser_password)" || fail "could not settle the superuser password the baseline seeded (see above)"

  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" purgetenant seed --server "$api_server" --scheme "$api_scheme" \
    --tenant "$token" --keys 3 --out "$state" ||
    fail "could not seed the throwaway tenant $token through the upgraded pods"
  rows="$(attrlock_psql "$pod" "$(attrguard_count_sql "$token")")"
  [[ "$rows" == 3 ]] || fail "the throwaway tenant $token holds $rows device SHARED attribute row(s), not the 3 seeded, so its purge
would have nothing to erase and 'none left' would prove nothing"
  out="$(attrguard_sql "$pod" "BEGIN; $(attrguard_delete_sql "$token"); ROLLBACK;")"
  attrguard_refused "$out" ||
    fail "THE PURGE'S OWN DELETE, UNMARKED, WAS NOT REFUSED, so a purge erasing these rows would say nothing about its marker:
$out"
  note "control: tenant $token holds 3 device SHARED attribute rows, and the purge's DELETE of them unmarked is refused (DCAP1) ✓"

  deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments -l "$live_sel" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || deploy=""
  [[ -n "$deploy" ]] || fail "this instance runs no user-management Deployment"
  json="$(kubectl --context "$kube_context" -n "$ns" get deployment "$deploy" -o json)" || fail "could not read deployment $deploy"
  live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
  image="$(oldpod_image "$live" "$baseline_tag")" || fail "cannot derive $baseline_tag's user-management image from '$live'"
  replicas="$(jq -r '.spec.replicas // 1' <<<"$json")"
  oldpod_manifest "$json" oldpod-user-management "$image" | kubectl --context "$kube_context" -n "$ns" apply -f - >/dev/null ||
    fail "could not create the $baseline_tag user-management copy ($image)"
  oldpod_wait oldpod-user-management 300 || {
    kubectl --context "$kube_context" -n "$ns" logs deployment/oldpod-user-management --tail=30 >&2 2>/dev/null || true
    fail "the $baseline_tag user-management copy did not become Ready ($image)"
  }
  # Recorded BEFORE the scale, so a failure from here on restores it.
  attrguard_um_deploy="$deploy"
  attrguard_um_replicas="$replicas"
  kubectl --context "$kube_context" -n "$ns" scale deployment "$deploy" --replicas 0 >/dev/null ||
    fail "could not scale $deploy to zero"
  deadline=$((SECONDS + 180))
  while :; do
    left="$(kubectl --context "$kube_context" -n "$ns" get pods -l "$live_sel" -o name 2>/dev/null)" || left="unreadable"
    [[ -z "$left" || $SECONDS -ge $deadline ]] && break
    sleep 3
  done
  [[ -z "$left" ]] || fail "the upgraded user-management pods did not stop ($left), so the purge could run on either release"
  note "user-management is now only the $baseline_tag copy ($image)"

  kubectl --context "$kube_context" -n "$ns" port-forward deployment/oldpod-user-management "${attrguard_um_port}:8080" \
    >"$work/attrguard-um-forward.log" 2>&1 &
  attrguard_pids+=("$!")
  attrguard_wait_port "$attrguard_um_port" "$work/attrguard-um-forward.log"
  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" purgetenant delete --server "$api_server" --scheme "$api_scheme" \
    --state "$state" --user-url "http://127.0.0.1:$attrguard_um_port" ||
    fail "the $baseline_tag user-management did not accept the delete of tenant $token"

  # The coordinator passes once a minute, and the relational store is its first store.
  deadline=$((SECONDS + 300))
  while :; do
    rows="$(attrlock_psql "$pod" "$(attrguard_count_sql "$token")")"
    [[ "$rows" == 0 || $SECONDS -ge $deadline ]] && break
    sleep 10
  done
  left="$(kubectl --context "$kube_context" -n "$ns" get pods -l "$live_sel" -o name 2>/dev/null)" || left="unreadable"
  [[ -z "$left" ]] || fail "an upgraded user-management pod came back during the purge ($left), so who erased the rows cannot be said"
  if [[ "$rows" != 0 ]]; then
    kubectl --context "$kube_context" -n "$ns" logs deployment/oldpod-user-management --tail=40 >&2 2>/dev/null || true
    fail "THE $baseline_tag TENANT PURGE LEFT $rows DEVICE SHARED ATTRIBUTE ROW(S) of tenant $token after 300s (its log is above).
A baseline pod's purge marks its transaction, so the trigger must pass it; if it does not, every tenant deleted
while an old pod runs the coordinator keeps its attribute rows, and the purge never completes."
  fi
  note "the $baseline_tag purge erased every device SHARED attribute row of tenant $token under the guard ✓"

  attrguard_cleanup
  kubectl --context "$kube_context" -n "$ns" rollout status "deployment/$deploy" --timeout=300s >/dev/null ||
    fail "user-management did not come back to $replicas replica(s) after the purge"
}

# ---------------------------------------------------------------------------
# stringmetric — a text reading, end to end, on the upgraded instance
# ---------------------------------------------------------------------------
#
# THE CLAIM: a device can report a state as text under a metric declared STRING on its profile, and the
# upgraded instance serves it: the declaration is accepted, a text reading posted over the HTTP ingress reads
# back through latestMeasurements and measurementEvents as textValue (value null), and an aggregate over it is
# refused with NOT_AGGREGATABLE. Every other phase reads numbers, so until this one nothing drove text through
# an upgraded instance. apiprobe decides from the DEPLOYED schemas whether the producer is served; a tree that
# does not serve it is held to the baseline behaviour instead (the declaration refused), never skipped.
#
# THE NEGATIVE CONTROL: the same phase with --control read-value, a probe that reads `value` where the text
# lives, must fail with MISMATCH. Exactly that code: a SETUP or a REFUSED would hold just as well against a
# phase that never reached the read doors.
stringmetric_port=18467
stringmetric_pid=""

stringmetric_cleanup() {
  [[ -z "$stringmetric_pid" ]] || kill "$stringmetric_pid" 2>/dev/null || true
  stringmetric_pid=""
}

stringmetric_forward() {
  local ns deploy i
  ns="$(instance_namespace)"
  deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments \
    -l "devicechain.io/functional-area=event-sources,!$oldpod_label" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || deploy=""
  [[ -n "$deploy" ]] || fail "this instance runs no event-sources Deployment, so there is no HTTP ingress to post the reading to"
  trap stringmetric_cleanup EXIT
  kubectl --context "$kube_context" -n "$ns" port-forward "deployment/$deploy" "${stringmetric_port}:8081" \
    >"$work/stringmetric-forward.log" 2>&1 &
  stringmetric_pid=$!
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$stringmetric_port") 2>/dev/null && break
    sleep 1
  done
  (exec 3<>"/dev/tcp/127.0.0.1/$stringmetric_port") 2>/dev/null ||
    fail "the port-forward to event-sources' HTTP ingress never opened on $stringmetric_port: $(cat "$work/stringmetric-forward.log")"
}

probe_stringmetric() {
  local tenant_receipt="$1"
  shift
  "$apiprobe" stringmetric --server "$api_server" --scheme "$api_scheme" --receipt "$tenant_receipt" \
    --schemas "$repo_root/backend/services" --events-url "http://127.0.0.1:$stringmetric_port" "$@"
}

cmd_stringmetric() {
  need kubectl
  need jq
  [[ -s "$receipt" ]] || fail "$receipt is missing; run 'up' and 'upgrade' first: the reading is posted as the seed's tenant"
  [[ -x "$apiprobe" ]] || build_apiprobe
  load_exit_codes
  local rc
  say "STRING METRIC — a text reading declared, posted and read back on the upgraded instance"
  stringmetric_forward
  rc=0
  probe_stringmetric "$receipt" || rc=$?
  [[ "$rc" -eq 0 ]] || fail "THE STRING METRIC PHASE FAILED on the upgraded instance (apiprobe exit $rc; output above).
$APIPROBE_EXIT_MISMATCH a read door answered something other than the text, $APIPROBE_EXIT_MISSING the reading never became readable,
$APIPROBE_EXIT_REFUSED a declaration, a create or the ingress refused, $APIPROBE_EXIT_SETUP the phase could not run (no finding)."

  # The control reads the text through a field that does not carry it, so it can only go red on a tree that
  # serves the producer; on one that does not, the phase above asserted the refusal and there is no read.
  if ! grep -q 'textValue' "$repo_root/backend/services/device-state/graphql/schema.graphql"; then
    note "no read-value control: this tree serves no text producer, so the phase above asserted the declaration is refused"
  else
    rc=0
    probe_stringmetric "$receipt" --control read-value || rc=$?
    [[ "$rc" -ne 0 ]] || fail "THE STRING METRIC CONTROL DID NOT FAIL: a probe reading \`value\` where the text lives passed, so the
read-back above would pass a reading that lost its text"
    [[ "$rc" -eq "$APIPROBE_EXIT_MISMATCH" ]] || fail "THE STRING METRIC CONTROL IS INCONCLUSIVE: it failed with exit $rc where
$APIPROBE_EXIT_MISMATCH (MISMATCH) was required; a failure for another reason does not show the read can see a lost text"
    note "control: a probe reading value instead of textValue fails with MISMATCH ✓ (the read-back can fail)"
  fi
  stringmetric_cleanup
  trap - EXIT
  say "STRING METRIC SERVED — a text reading read back exactly through both doors, an aggregate over it was refused, and the read was shown to fail"
}

# Run after the coverage seed. Only the disposable second tenant is written.
cmd_claims() {
  local pod dm_db cd_db um_db admin_pw binding reg tag
  resolve_baseline_tag
  [[ -s "$target_file" ]] || fail "claims needs a completed upgrade"
  reg="$(sed -n '1p' "$target_file")"
  tag="$(sed -n '2p' "$target_file")"
  [[ -n "$reg" && -n "$tag" ]] || fail "claims needs the upgraded release identity"
  rm -f "${work:?}/claims-ran"
  binding="$(claims_binding)" || fail "cannot identify this claims session"
  [[ -s "$sweep_receipt" && -s "$receipt" ]] || fail "claims needs the baseline and tablesweep receipts"
  pod="$(pg_pod)"
  dm_db="$(rdb_database "$pod" entity_attributes)"
  cd_db="$(rdb_database "$pod" command_control_verdicts)"
  um_db="$(rdb_database "$pod" iam_control_activation_events)"
  admin_pw="$(superuser_password)" || fail "could not read the bootstrap password"
  # The old copies are fixed v1 releases (mixed_kinds in claim-activation-rig.sh), so the baseline does not
  # matter: a v1 pod of these areas runs neither beside an upgraded v1 instance nor on one installed as v2.
  control_not_run "CLAIMS OLD WRITERS" "a v1 device-management or command-delivery pod cannot run beside v2.0"
  DC_CLAIMS_MARKER="$work/claims-ran" DC_CLAIMS_BINDING="$binding" \
    DC_CLAIMS_EVIDENCE="${DC_CLAIMS_EVIDENCE:-$work/claims.jsonl}" \
    DC_CLAIMS_TARGET_REGISTRY="$reg" DC_CLAIMS_TARGET_TAG="$tag" DC_CLAIMS_OLD_WRITERS=0 \
    bash "$repo_root/hack/claim-activation-rig.sh" shadow "$kube_context" "$(instance_namespace)" \
    "$pod" "$dm_db" "$cd_db" "$um_db" "$sweep_receipt" "$receipt" "$published_registry" <<<"$admin_pw"
}

# ---------------------------------------------------------------------------
# bulkchange — a bulk change runs through the upgraded pods while baseline pods write and delete (I-17)
# ---------------------------------------------------------------------------
#
# THE CLAIM: bulk changes are safe to run DURING a roll. While an instance rolls from the baseline to this
# release, only the new pods have the engine; the baseline's pods keep writing device attributes (marked,
# so the attribute guard passes them) and keep deleting devices (a baseline from before inline erasure
# without redacting a bulk change's lines, a later one redacting them in the delete's own transaction).
# So, on the upgraded instance, with a device-management pod of the BASELINE's image running beside the
# upgraded ones (the roll held at a mixed state):
#
#   1. a 2,000-device bulk change is planned, created and started through an UPGRADED pod, addressed directly;
#   2. while it posts, ordinary attribute writes go to the target devices through the BASELINE pod, among
#      them first writes of a key the device did not have, and every one is accepted;
#   3. two target devices are deleted through the baseline pod, one whose line had posted and one whose
#      line had not;
#   4. the baseline pod is restarted after the upgrade's hook has run, and must start;
#   5. the devices answer, and the roll finishes (the baseline copy is removed).
#
# and then:
#
#   - every baseline write was accepted;
#   - every recorded `prior` is what the device actually held: the configuration revisions are an
#     independent record (every write of a declared key mints one, serialised on the device's
#     configuration row), so a line's prior must be the key as the revision just before its own post held it;
#   - every line settles, the change reads DISPATCHED and CLOSED, and REPORT_LOG + LATEST_STATE equals the
#     settled total (every line REPORT_LOG when the baseline already captured reports);
#   - both deleted devices' lines are redacted. Which path must do it depends on the baseline, read from
#     its own source (bc_erasure_of: does its DeleteDevice call the line redaction?):
#       keeps    (before inline erasure, e.g. v1.9.x) the baseline pod that deleted them redacts nothing, so
#                they must be redacted within the repair bound ($bc_repair_bound s: the 60 s maintenance
#                interval, its 45 s pass budget, and slack) by the upgraded pods' repair pass;
#       redacts  (v1.10.0 on) the deletes run with the maintenance pass HELD OFF, so the repair pass cannot
#                be what redacts them: they must be redacted by the baseline pod's delete itself. The hold is
#                taken before the change starts and kept until that check ends, since waiting for it at
#                half-way could outlast the posting of every remaining line.
#
# THE NEGATIVE CONTROLS, each of which must make its own check fail:
#
#   repair     (a `keeps` baseline) with the maintenance pass held off (its singleton advisory lock held
#              from a psql session, so every replica's pass is skipped), a third device deleted through the
#              baseline pod is NOT redacted after the bound; released, it is. So the redaction assertion can
#              fail, and it is the repair pass that makes it pass.
#   orphan     (a `redacts` baseline) the delete of such a baseline cannot leave an unredacted line, and
#              neither can this release's, so the state the repair pass exists for is made by hand: with the
#              pass held off, a third device's row is marked deleted in SQL (deleted_at, which the repair's
#              anti-join reads as gone), outside any delete path. Its line must read NOT redacted for the
#              whole bound, which shows the inline assertion's check can fail when no delete redacted; then,
#              released, the repair pass must redact it within the bound. This is the repair pass's coverage
#              against such a baseline: an orphan made in SQL, not one a real pod left, since no pod of the
#              baseline or of this release leaves one.
#   baseline   run with a baseline from BEFORE the writer protocol (the workflow's `baseline` input, e.g.
#              v1.8.x): the baseline pod's attribute writes on target devices are then REFUSED by the guard
#              (DCAP1, seen in its log, and none of its values lands), its delete is refused the same way,
#              and every prior is still correct. This run detects the baseline from its own source.
#   trigger    in that same run, the baseline pod is restarted with the protocol marker forced onto its
#              database sessions, so the guard no longer stops a writer that takes no device lock, and a
#              second bulk change runs on devices that pod is setting and unsetting as fast as it can. The
#              before-image assertion must then FAIL: at least one prior must disagree with the revisions.
#
# 🔴 THE TRIGGER CONTROL DOES NOT DROP THE TRIGGER, AND CANNOT. The engine re-reads the activation gate in
# every posting transaction and refuses to post without the trigger (enabled, unmodified, no role or
# database default marker), so a dropped trigger stops the bulk change rather than exposing it. Forcing the
# marker onto ONE old pod's sessions (PGOPTIONS, read by its PostgreSQL driver) is what a missing trigger
# means for that pod — an unprotected writer — while the gate still reads ENFORCED. That is the H01 case.
#
# 🔴 THE PHASE FAILS, NEVER SKIPS, WHEN BULK CHANGES ARE EXPECTED: when DC_EXPECT_BULK_CHANGES=1, or when the
# working tree's build constant serves them (core/ledger: Served = true), and readiness does not list
# config.set. Before that, a build that does not serve bulk changes skips this phase BY NAME, because
# there is nothing for it to drive.
#
# WHAT THIS DOES NOT COVER, said plainly:
#   - the mixed state is the attrlock phase's: a copy of the device-management Deployment on the baseline's
#     image beside the upgraded pods, rather than a paused rollout. Both pod versions serve, write and
#     consume the shared durable, which is what a paused rollout is; the order of the roll itself is the
#     upgrade's subject, not this phase's;
#   - the devices' answers are published on the device-reports stream through the forwarding area's
#     broker login, not over MQTT by 2,000 sessions. From the stream onward the path is the platform's own;
#     the transport is the transport rigs' subject;
#   - which pod consumes which report is not controlled (a shared durable consumer); the labelling rule is
#     proven deterministically by the settlement tests, as the spec says;
#   - against a `redacts` baseline, the repair pass is driven by a soft-deleted row, not by the hard delete
#     a pre-erasure pod performs: both read as gone to the repair's anti-join, which is what it is judged on,
#     but the hard-deleted shape itself is exercised only by a `keeps` baseline (the workflow's `baseline`
#     input set to v1.9.x) and the repair pass's own tests.
bc_port_old=18464
bc_port_new=18465
bc_port_nats=18466
bc_pids=()
bc_dir="$work/bulkchange"
bc_prefix="bcdrill"
bc_maint_lock="device-management-bulk-change-maintenance"
bc_repair_bound="${DC_BC_REPAIR_BOUND:-150}"
bc_copy="oldpod-device-management"
bc_hold_app="bc-drill-maintenance-hold"
# The scale the spec names. Smaller is allowed only for developing the rig, and never when bulk changes are
# expected: a gate that can be shrunk by an environment variable is a gate with a dial on it.
bc_spec_count=2000

bc_cleanup() {
  local pid
  for pid in "${bc_pids[@]}"; do
    kill "$pid" >/dev/null 2>&1 || true
  done
  bc_pids=()
  [[ -n "${bc_pg:-}" ]] && bc_release_hold "$bc_pg" >/dev/null 2>&1
  oldpod_cleanup "$bc_copy"
  return 0
}

# bc_tree_serves <registry.go> succeeds when the working tree's build constant serves bulk changes. Pure.
bc_tree_serves() {
  grep -Eq '^[[:space:]]*const[[:space:]]+Served[[:space:]]*=[[:space:]]*true\b' "$1"
}

# bc_expected <DC_EXPECT_BULK_CHANGES value> <registry.go> succeeds when this run must drive a bulk change.
# Anything but empty, 0 or 1 is refused (exit 2): a typo must not read as "not expected".
bc_expected() {
  case "$1" in
  1) return 0 ;;
  "" | 0) bc_tree_serves "$2" ;;
  *) return 2 ;;
  esac
}

# bc_gate <expected 0|1> <readiness JSON> prints `run` or `skip`, or prints why and fails: exit 1 when bulk
# changes are expected and config.set is not executable, exit 2 when the readiness answer is unreadable (in
# either case: a readiness this release ships that cannot be read is a finding, not a reason to skip). Pure.
bc_gate() {
  local expected="$1" json="$2" kinds
  kinds="$(jq -er '.executableKinds | if type == "array" then map(tostring) | join(",") else error("not a list") end' <<<"$json" 2>/dev/null | tr -d '\r')" || {
    echo "readiness answered no executableKinds list: ${json:-nothing}"
    return 2
  }
  if [[ ",$kinds," == *",config.set,"* ]]; then
    echo run
    return 0
  fi
  if [[ "$expected" == 1 ]]; then
    echo "readiness lists executable kinds [${kinds}], and config.set is not among them"
    return 1
  fi
  echo skip
}

# bc_protocol_of <source tree> prints `protocol` when that tree's code sets the attribute writer protocol
# marker, `pre-protocol` when it does not. Test files are not code that runs. Pure.
bc_protocol_of() {
  local src="$1" rc=0
  [[ -d "$src/backend" ]] || { echo "no source tree at $src" >&2; return 1; }
  grep -rF --include='*.go' --exclude='*_test.go' 'devicechain.attr_protocol' "$src/backend" >/dev/null || rc=$?
  case "$rc" in
    0) echo protocol ;;
    1) echo pre-protocol ;;
    *) return "$rc" ;;
  esac
}

# bc_erasure_of <source tree> prints `redacts` when that tree's device delete redacts a bulk change's lines in
# its own transaction (DeleteDevice, or the deleteDevice it delegates to under the replay lifecycle lock, in a
# file that is not a test, calls redactFleetDevice...OnTx), `keeps` when it does not. A comment naming the call
# is not the call. Pure.
bc_erasure_of() {
  local src="$1" dir body f code
  dir="$src/backend/services/device-management/model"
  [[ -d "$dir" ]] || { echo "no device-management model at $src" >&2; return 1; }
  body=""
  for f in "$dir"/*.go; do
    [[ -f "$f" && "$f" != *_test.go ]] || continue
    body+="$(awk '/^func \(api \*Api\) [Dd]eleteDevice\(/ { on = 1 } on { print } on && /^}/ { on = 0 }' "$f")"
  done
  [[ -n "$body" ]] || { echo "no DeleteDevice in $dir" >&2; return 1; }
  code="$(grep -vE '^[[:space:]]*//' <<<"$body" || true)"
  if grep -qE 'redactFleetDevice[A-Za-z]*OnTx\(' <<<"$code"; then echo redacts; else echo keeps; fi
}

# bc_captures <source tree> succeeds when that tree's device-management captures every configuration report
# (a report log), so every line it helps settle must read REPORT_LOG. Pure.
bc_captures() {
  [[ -f "$1/backend/services/device-management/model/api_configuration_capture.go" ]]
}

# bc_tokens <count> <mod> <rem> [<max n>] prints the drill device tokens whose number n (1..count, at most
# max) has n % mod == rem, one per line. Pure.
bc_tokens() {
  local count="$1" mod="$2" rem="$3" maxn="${4:-$1}" n
  for ((n = 1; n <= count && n <= maxn; n++)); do
    ((n % mod == rem)) && printf '%s-%05d\n' "$bc_prefix" "$n"
  done
  return 0
}

# bc_delete_choice <lines JSON> prints two ordinals to delete: one whose line has POSTED and one still
# PLANNED, both among devices no baseline writer touches (n % 5 in 2..4: the writers own 0 and 1, and a
# write to a deleted device would be refused for a reason that is not the guard's). Fails when the change
# has not reached a state with both. Pure.
bc_delete_choice() {
  local out got=()
  out="$(jq -r '[.[] | select(.ordinal % 5 >= 2)] as $c
    | ([$c[] | select(.posting == "POSTED")] | first | .ordinal // empty),
      ([$c[] | select(.posting == "PLANNED")] | last | .ordinal // empty)' <<<"$1" 2>/dev/null | tr -d '\r')" || return 1
  mapfile -t got <<<"$out"
  [[ ${#got[@]} -eq 2 && "${got[0]}" =~ ^[0-9]+$ && "${got[1]}" =~ ^[0-9]+$ ]] || return 1
  printf '%s\n%s\n' "${got[0]}" "${got[1]}"
}

# bc_restart_copy deletes the baseline copy's pod and waits for its replacement to be Ready: a pod of the
# baseline starting AFTER the upgrade's hook has run, with a bulk change on the instance.
bc_restart_copy() {
  local ns old end
  ns="$(instance_namespace)"
  old="$(kubectl --context "$kube_context" -n "$ns" get pod -l "$oldpod_label=$bc_copy" -o name)" || fail "could not find the $baseline_tag pod"
  [[ -n "$old" ]] || fail "no $baseline_tag pod is running to restart"
  # shellcheck disable=SC2086 # one name per pod, by design
  kubectl --context "$kube_context" -n "$ns" delete $old --wait=true --timeout=120s >/dev/null || fail "could not restart the $baseline_tag pod"
  end=$((SECONDS + 300))
  while ((SECONDS < end)); do
    kubectl --context "$kube_context" -n "$ns" wait --for=condition=Ready pod -l "$oldpod_label=$bc_copy" --timeout=10s >/dev/null 2>&1 && return 0
    sleep 2
  done
  kubectl --context "$kube_context" -n "$ns" logs "deployment/$bc_copy" --tail=30 >&2 2>/dev/null || true
  fail "A $baseline_tag DEVICE-MANAGEMENT POD DID NOT START after the upgrade's hook had run, with a bulk change on the instance"
}

# bc_forward <target> <local port> <remote port> <log> port-forwards one pod and waits for the port.
bc_forward() {
  local target="$1" port="$2" remote="$3" log="$4" i
  kubectl --context "$kube_context" -n "$(instance_namespace)" port-forward "$target" "${port}:${remote}" >"$log" 2>&1 &
  bc_pids+=("$!")
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$port") 2>/dev/null && return 0
    sleep 1
  done
  fail "the port-forward to $target never opened on $port: $(cat "$log")"
}

# bc_old_copy [<extra env JSON>] creates (or replaces) the baseline device-management copy, waits for it,
# and forwards to it. The env array is added to its container, which is how the trigger control forces the
# marker onto its sessions.
bc_old_copy() {
  local env="${1:-[]}" deploy json live image
  deploy="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get deployments \
    -l "devicechain.io/functional-area=device-management" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || deploy=""
  [[ -n "$deploy" ]] || fail "this instance runs no device-management Deployment"
  bc_dm_deploy="$deploy"
  json="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get deployment "$deploy" -o json)" || fail "could not read deployment $deploy"
  live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
  if [[ "${br_mode:-}" == check-v2 ]]; then
    [[ "$live" == "$published_registry/device-management:$baseline_tag@"* &&
       "${live##*@}" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "the bridge writer is missing its stamped digest"
    br_old_ref="$live"
    image="$br_old_ref"
  else
    image="$(oldpod_image "$live" "$baseline_tag")" || fail "cannot derive $baseline_tag's device-management image from '$live'"
  fi
  oldpod_manifest "$json" "$bc_copy" "$image" |
    jq --argjson env "$env" '.spec.template.spec.containers[0].env = ((.spec.template.spec.containers[0].env // []) + $env)' |
    kubectl --context "$kube_context" -n "$(instance_namespace)" apply -f - >/dev/null ||
    fail "could not create the $baseline_tag device-management copy ($image)"
  oldpod_wait "$bc_copy" 300 || {
    kubectl --context "$kube_context" -n "$(instance_namespace)" logs "deployment/$bc_copy" --tail=30 >&2 2>/dev/null || true
    fail "THE $baseline_tag DEVICE-MANAGEMENT COPY DID NOT START on the upgraded instance ($image)"
  }
}

# bc_snapshot_scale_off: a baseline whose buildings need the snapshot bulk-change Preview leaves that Preview on.
# An opted-in pod posts nothing while any pod of another release runs, by design, and this phase keeps one
# running throughout. So the upgraded pods go back to the default path, which is what it measures. Buildings stay on.
bc_snapshot_scale_off() {
  local ns deploy json left end name=DC_FLEET_SNAPSHOT_SCALE_PREVIEW
  ns="$(instance_namespace)"
  deploy="$(kubectl --context "$kube_context" -n "$ns" get deployments \
    -l "devicechain.io/functional-area=device-management,!$oldpod_label" -o jsonpath='{.items[0].metadata.name}')" || deploy=""
  [[ -n "$deploy" ]] || fail "this instance runs no device-management Deployment"
  json="$(kubectl --context "$kube_context" -n "$ns" get deployment "$deploy" -o json)" || fail "could not read deployment $deploy"
  jq -e --arg n "$name" 'any(.spec.template.spec.containers[].env[]?; .name == $n)' <<<"$json" >/dev/null || return 0
  kubectl --context "$kube_context" -n "$ns" set env "deployment/$deploy" "$name-" >/dev/null ||
    fail "could not turn the snapshot bulk-change Preview off on $deploy"
  kubectl --context "$kube_context" -n "$ns" rollout status "deployment/$deploy" --timeout=300s >/dev/null ||
    fail "$deploy did not become ready without the snapshot bulk-change Preview"
  # rollout status does not wait for the replaced pods to finish, and a port-forward could still pick one.
  end=$((SECONDS + 180))
  while :; do
    left="$(kubectl --context "$kube_context" -n "$ns" get pods \
      -l "devicechain.io/functional-area=device-management" -o json |
      jq --arg n "$name" '[.items[] | select(any(.spec.containers[].env[]?; .name == $n))] | length')" ||
      fail "could not list the device-management pods"
    [[ "$left" != 0 ]] || break
    ((SECONDS < end)) || fail "$left device-management pod(s) still run with the snapshot bulk-change Preview"
    sleep 2
  done
  note "snapshot bulk-change Preview turned off for this phase: it posts nothing beside a $baseline_tag pod ✓"
}

# bc_wait <token> <tenth-posted|half-posted|dispatched|closed> <timeout> waits, through the upgraded pod and in one
# apiprobe process (one sign-in for the whole wait), until the change reaches that point. A change that
# PAUSES fails at once: nothing in this drill should trip a threshold or a dependency.
bc_wait() {
  "$apiprobe" bulkchange wait "${bc_api[@]}" --url "$bc_new_url" --token "$1" --until "$2" --timeout "$3" >/dev/null ||
    fail "BULK CHANGE $1 DID NOT REACH '$2' within $3 (above)"
}

# bc_sql <sql> runs a query on the platform database and prints its rows, unaligned, without command tags.
bc_sql() {
  kubectl --context "$kube_context" -n dc-system exec -i "$bc_pg" -- psql -U postgres -d "$rdb_db" -v ON_ERROR_STOP=1 -Atq <<<"$1" | tr -d '\r'
}

# The drill devices' latest revisions, as report rows. Only live devices: a deleted one cannot answer.
bc_report_rows_sql() {
  printf '%s' "SELECT d.token || E'\t' || r.revision || E'\t' || r.digest FROM \"device-management\".devices d
    JOIN LATERAL (SELECT revision, digest FROM \"device-management\".device_configuration_revisions x
      WHERE x.device_id = d.id ORDER BY x.revision DESC LIMIT 1) r ON true
    WHERE d.tenant_id = '$bc_tenant' AND d.token LIKE '$bc_prefix-%' AND d.deleted_at IS NULL ORDER BY d.token"
}

# How many live drill devices have not yet had their latest revision's report recorded.
bc_unreported_sql() {
  printf '%s' "SELECT count(*) FROM \"device-management\".devices d
    JOIN LATERAL (SELECT revision FROM \"device-management\".device_configuration_revisions x
      WHERE x.device_id = d.id ORDER BY x.revision DESC LIMIT 1) r ON true
    LEFT JOIN \"device-management\".device_configuration_states s ON s.device_id = d.id
    WHERE d.tenant_id = '$bc_tenant' AND d.token LIKE '$bc_prefix-%' AND d.deleted_at IS NULL
      AND s.reported_revision IS DISTINCT FROM r.revision"
}

# bc_priors_sql <token>: every posted, unredacted line beside the document its own post minted and the newest
# one before it, unit-separated (JSON cannot contain 0x1f unescaped).
bc_priors_sql() {
  printf '%s' "SELECT l.ordinal || E'\x1f' || l.prior || E'\x1f' || l.posted_value || E'\x1f' ||
      COALESCE((SELECT r.document FROM \"device-management\".device_configuration_revisions r
        WHERE r.device_id = l.target_id AND r.revision = l.posted_revision), '') || E'\x1f' ||
      COALESCE((SELECT r.document FROM \"device-management\".device_configuration_revisions r
        WHERE r.device_id = l.target_id AND r.revision < l.posted_revision ORDER BY r.revision DESC LIMIT 1), '')
    FROM \"device-management\".fleet_operation_lines l
    JOIN \"device-management\".fleet_operations o ON o.id = l.operation_id AND o.tenant_id = l.tenant_id
    WHERE o.tenant_id = '$bc_tenant' AND o.token = '$1' AND l.posting = 'POSTED' AND l.redacted_at IS NULL
    ORDER BY l.ordinal"
}

# bc_answer <tag> publishes every live drill device's APPLIED report for its latest revision, then waits
# until each is recorded on the device's state.
bc_answer() {
  local tag="$1" rows="$bc_dir/reports-$1.tsv" n left end
  bc_sql "$(bc_report_rows_sql)" >"$rows" || fail "could not read the drill devices' revisions"
  n="$(grep -c . "$rows" || true)"
  [[ "$n" -ge 1 ]] || fail "no drill device has a configuration revision to answer for"
  DC_BC_NATS_PASSWORD="$bc_nats_pass" "$apiprobe" bulkchange report --nats "nats://127.0.0.1:$bc_port_nats" \
    --user "$bc_nats_user" ${bc_nats_tls[@]+"${bc_nats_tls[@]}"} --instance-id "$bc_instance_id" \
    --tenant "$bc_tenant" --rows "$rows" || fail "the drill devices' $tag reports could not be published"
  end=$((SECONDS + 300))
  while ((SECONDS < end)); do
    left="$(bc_sql "$(bc_unreported_sql)")" || fail "could not count unrecorded reports"
    [[ "$left" == 0 ]] && { note "$n drill device(s) answered APPLIED for their latest revision, and every report is recorded ($tag) ✓"; return 0; }
    sleep 3
  done
  fail "$left of $n drill device report(s) were not recorded within 300s ($tag): the device-reports consumer is not keeping up, or refused them"
}

# bc_nats_setup finds the broker, the instance id and the forwarding area's login, and forwards to the broker.
bc_nats_setup() {
  local ns es secret doc nats ca area="${1:-event-sources}"
  ns="$(instance_namespace)"
  es="$(kubectl --context "$kube_context" -n "$ns" get deployments -l "devicechain.io/functional-area=$area" -o json)" ||
    fail "could not read the $area Deployment"
  bc_instance_id="$(jq -r '[.items[0].spec.template.spec.containers[].env[]? | select(.name == "DC_INSTANCE_ID") | .value // empty] | first // empty' <<<"$es" | tr -d '\r')"
  [[ -n "$bc_instance_id" ]] || bc_instance_id="$instance"
  secret="$(jq -r '[.items[0].spec.template.spec.containers[].env[]? | select(.name == "DC_NATS_USER") | .valueFrom.secretKeyRef.name // empty] | first // empty' <<<"$es" | tr -d '\r')"
  doc="$(kubectl --context "$kube_context" -n "$ns" get secret "dci-${instance}-config" -o jsonpath='{.data.instance}' | base64 -d)" ||
    fail "could not read the instance document"
  if [[ -n "$secret" ]] && bc_nats_user="$(kubectl --context "$kube_context" -n "$ns" get secret "$secret" -o jsonpath='{.data.user}' 2>/dev/null | base64 -d)" && [[ -n "$bc_nats_user" ]]; then
    bc_nats_pass="$(kubectl --context "$kube_context" -n "$ns" get secret "$secret" -o jsonpath='{.data.password}' | base64 -d)"
  else
    bc_nats_user="$(jq -r '[.. | objects | select(has("calloutIssuerPublic")) | .user // empty] | first // empty' <<<"$doc")"
    bc_nats_pass="$(jq -r '[.. | objects | select(has("calloutIssuerPublic")) | .password // empty] | first // empty' <<<"$doc")"
  fi
  [[ -n "$bc_nats_user" && -n "$bc_nats_pass" ]] || fail "found no broker login for $area (Secret '${secret:-none}', and no shared login in the document)"
  nats="$(jq -c '[.. | objects | select(has("streamReplicas") and has("hostname"))] | first // {}' <<<"$doc")"
  bc_nats_tls=()
  if [[ "$(jq -r '.tls.enabled // false' <<<"$nats")" == true ]]; then
    ca="$(jq -r '.tls.ca // empty' <<<"$nats")"
    if [[ "$ca" != *"BEGIN CERTIFICATE"* ]]; then
      ca="$(kubectl --context "$kube_context" -n "$ns" get configmap dc-nats-ca -o jsonpath='{.data.ca\.crt}' 2>/dev/null)" || ca=""
    fi
    [[ "$ca" == *"BEGIN CERTIFICATE"* ]] || fail "the broker serves TLS and no CA was found for it (document tls.ca, or ConfigMap dc-nats-ca)"
    printf '%s\n' "$ca" >"$bc_dir/nats-ca.pem"
    bc_nats_tls=(--ca "$bc_dir/nats-ca.pem" --server-name "$(jq -r '.hostname' <<<"$nats")")
  fi
  bc_forward statefulset/dc-nats "$bc_port_nats" 4222 "$bc_dir/forward-nats.log"
  note "reports go to $bc_instance_id.$bc_tenant.device-reports.<device> as $bc_nats_user (TLS: ${bc_nats_tls[*]:-off})"
}

# bc_hold_maintenance holds the bulk-change maintenance pass's singleton lock from a psql session, so every
# replica's pass is skipped, and returns once the session holds it. A pass already running keeps the lock for
# up to its 45 s budget, so this can wait that long: take it before anything that races a clock. The session
# sleeps for an hour, longer than any hold the phase needs (the first spans the whole posting window);
# bc_release_hold or bc_cleanup ends it, and bc_hold_held says whether it is still there.
bc_hold_maintenance() {
  local key i
  key="$("$apiprobe" bulkchange lockkey --name "$bc_maint_lock" | tr -d '\r')"
  [[ "$key" =~ ^-?[0-9]+$ ]] || fail "apiprobe printed no lock key for $bc_maint_lock ('$key')"
  kubectl --context "$kube_context" -n dc-system exec -i "$bc_pg" -- env PGAPPNAME="$bc_hold_app" \
    psql -U postgres -d "$rdb_db" -Atq -c "SELECT pg_advisory_lock($key)" -c "SELECT pg_sleep(3600)" >/dev/null 2>&1 &
  bc_pids+=("$!")
  for i in $(seq 1 60); do
    bc_hold_held && return 0
    sleep 1
  done
  fail "the maintenance lock ($key) was never taken by the control's session, so the control holds nothing"
}

# bc_hold_held succeeds while the control's session holds the maintenance lock: the session reaches its
# sleep only after pg_advisory_lock has returned.
bc_hold_held() {
  local held
  held="$(bc_sql "SELECT count(*) FROM pg_stat_activity WHERE application_name = '$bc_hold_app' AND query LIKE '%pg_sleep%'")" || held=0
  [[ "$held" == 1 ]]
}

bc_release_hold() {
  kubectl --context "$kube_context" -n dc-system exec -i "$1" -- psql -U postgres -d "$rdb_db" -Atq \
    -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = '$bc_hold_app'" >/dev/null 2>&1
}

# bc_redaction <token> <ordinals> <redacted|unredacted> waits on those lines' redaction for the bound (see
# apiprobe bulkchange redaction: `unredacted` passes only when the WHOLE bound goes by with none redacted).
# The last lines read are left in $bc_dir/lines-redaction.json.
bc_redaction() {
  "$apiprobe" bulkchange redaction "${bc_api[@]}" --url "$bc_new_url" --token "$1" --ordinals "$2" --expect "$3" \
    --within "${bc_repair_bound}s" --out "$bc_dir/lines-redaction.json"
}

cmd_bulkchange() {
  need kubectl
  need jq
  resolve_baseline_tag
  [[ -s "$receipt" ]] || fail "$receipt is missing; run 'up' and 'upgrade' first"
  old_writer_phase_skips "BULK CHANGE" && return 0
  [[ -x "$apiprobe" ]] || build_apiprobe
  [[ -x "$target_dcctl" ]] || build_target_dcctl
  local expected=0 rc gate out email pw tls=() count protocol captures token ords del_posted del_planned
  local del_ctl="" n mode_key started erasure
  say "BULK CHANGE — a 2,000-device bulk change through the upgraded pods while $baseline_tag pods write and delete"

  # 0. Is a bulk change expected of this build, and does the instance serve one?
  rc=0
  bc_expected "${DC_EXPECT_BULK_CHANGES:-}" "$repo_root/backend/core/ledger/registry.go" || rc=$?
  case "$rc" in
  0) expected=1 ;;
  1) expected=0 ;;
  *) fail "DC_EXPECT_BULK_CHANGES is '${DC_EXPECT_BULK_CHANGES:-}'; it must be empty, 0 or 1" ;;
  esac
  bc_tenant="$(jq -r '.tenant' "$receipt" | tr -d '\r')"
  [[ -n "$bc_tenant" && "$bc_tenant" != null && "$bc_tenant" =~ ^[A-Za-z0-9_-]+$ ]] || fail "the receipt names no usable tenant ('$bc_tenant')"
  email="$(jq -r '.identity.email' "$receipt")"
  pw="$(jq -r '.identity.password' "$receipt")"
  [[ "$api_scheme" == https ]] && tls=(--tls)
  bc_snapshot_scale_off
  # Read through the ingress BEFORE the baseline copy exists: the copy keeps the live pods' labels, and a
  # baseline pod could answer the readiness query.
  out="$("$target_dcctl" bulk-change readiness -o json -s "$api_server" ${tls[@]+"${tls[@]}"} -t "$bc_tenant" \
    --email "$email" --password "$pw" 2>/dev/null)" || true
  rc=0
  gate="$(bc_gate "$expected" "$out")" || rc=$?
  case "$rc:$gate" in
  0:run) note "readiness lists config.set as executable ✓" ;;
  0:skip)
    say "BULK CHANGE — SKIPPED BY NAME: this build does not serve bulk changes (readiness lists no executable kind),
and nothing expects it to (DC_EXPECT_BULK_CHANGES is unset and the tree's build constant is false). The phase
runs, and fails rather than skips, as soon as either says otherwise."
    return 0
    ;;
  1:*) fail "BULK CHANGES ARE EXPECTED AND NOT SERVED: $gate.
Expected because $([[ "${DC_EXPECT_BULK_CHANGES:-}" == 1 ]] && echo 'DC_EXPECT_BULK_CHANGES=1' || echo 'the working tree serves them (core/ledger Served = true)').
This phase fails rather than skips here, because a served-bulk-change gate that quietly skipped would
report green over the release it exists to stop." ;;
  *) fail "dcctl bulk-change readiness could not be read: $gate" ;;
  esac

  count="${DC_BC_DEVICES:-$bc_spec_count}"
  [[ "$count" =~ ^[0-9]+$ && "$count" -ge 50 ]] || fail "DC_BC_DEVICES must be a whole number of at least 50"
  if [[ "$count" -ne "$bc_spec_count" ]]; then
    [[ "$expected" == 1 ]] && fail "DC_BC_DEVICES=$count, but this run must drive the specified $bc_spec_count devices"
    warn "DC_BC_DEVICES=$count: NOT the drill's $bc_spec_count devices. A green run at this size is rig development, not evidence."
  fi
  protocol="$(bc_protocol_of "$baseline_src")" || fail "cannot tell whether $baseline_tag follows the writer protocol"
  captures=false
  bc_captures "$baseline_src" && captures=true
  erasure="$(bc_erasure_of "$baseline_src")" || fail "cannot tell whether a $baseline_tag device delete redacts a bulk change's lines"
  note "$baseline_tag: $protocol baseline; report capture: $captures; a device delete $([[ "$erasure" == redacts ]] && echo 'redacts its lines inline' || echo 'leaves its lines to the repair pass')"

  # A prefix of this run's own, so the phase can be run again on the same instance (the trigger control may
  # need a second try): the seed creates a profile, a type and devices under it, and tokens are unique.
  bc_prefix="bcdrill$(date -u +%m%d%H%M%S)"
  mkdir -p "$bc_dir"
  rm -f "$bc_dir"/*
  trap bc_cleanup EXIT
  bc_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$bc_pg" fleet_operation_lines)"
  bc_api=(--server "$api_server" --scheme "$api_scheme" --receipt "$receipt")
  bc_new_url="http://127.0.0.1:$bc_port_new/graphql"
  bc_old_url="http://127.0.0.1:$bc_port_old/graphql"
  bc_old_copy '[]'
  # 🔴 The upgraded pods through a forward to the ORIGINAL Deployment, which only ever reaches a pod of this
  # release; the baseline copy keeps the live labels, so the Service and the ingress can reach either.
  bc_forward "deployment/$bc_dm_deploy" "$bc_port_new" 8080 "$bc_dir/forward-new.log"
  bc_forward "deployment/$bc_copy" "$bc_port_old" 8080 "$bc_dir/forward-old.log"
  bc_nats_setup

  # 1. The drill fleet, on a profile of its own, written through an upgraded pod; every device answers for
  # its current revision before the change, as a connected device would, so capture covers each from before
  # the post.
  "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$bc_new_url" --out "$bc_dir/bulk.json" --count "$count" --prefix "$bc_prefix" ||
    fail "could not seed the drill's $count devices"
  mode_key="$(jq -r '.modeKey' "$bc_dir/bulk.json" | tr -d '\r')"
  bc_answer before

  bc_tokens "$count" 5 0 >"$bc_dir/mode-writers"
  bc_tokens "$count" 5 1 >"$bc_dir/warm-writers"
  # A baseline that redacts inline deletes, in step 3, with the repair pass held off, so only its own delete
  # can redact. 🔴 The hold is taken HERE, before the change starts, not at half-way: taking it can wait out a
  # pass already running (up to its 45 s budget), and at 50 posts/s the driver posts the other half of the
  # lines in about 20 s, so a hold taken at half-way could leave no planned line to delete. Holding it through
  # posting stalls nothing the phase waits on: the maintenance pass only repairs orphaned lines' redaction and
  # retires old bulk changes; posting, dispatch, settlement and close belong to the driver and the settlement
  # tasks, under locks of their own.
  local held_early=false
  if [[ "$protocol" == protocol && "$erasure" == redacts ]]; then
    bc_hold_maintenance
    held_early=true
  fi
  token="$bc_prefix-main"
  started="$("$apiprobe" bulkchange start "${bc_api[@]}" --url "$bc_new_url" --bulk "$bc_dir/bulk.json" \
    --token "$token" --value "bulk-$token" --rate 50 --settle-deadline 3600)" ||
    fail "the bulk change could not be planned, created and started through an upgraded pod"
  note "bulk change $token RUNNING on $(jq -r '.targetCount' <<<"$started" | tr -d '\r') devices, started through an upgraded pod ✓"

  # 2. Baseline writes on target devices for as long as it posts.
  local expect_writes=accepted
  [[ "$protocol" == pre-protocol ]] && expect_writes=refused
  "$apiprobe" bulkchange oldwrite "${bc_api[@]}" --url "$bc_old_url" --bulk "$bc_dir/bulk.json" \
    --mode-devices "$bc_dir/mode-writers" --warm-devices "$bc_dir/warm-writers" --expect "$expect_writes" \
    --stop-file "$bc_dir/stop-writers" --out "$bc_dir/oldwrite.json" --workers 8 >"$bc_dir/oldwrite.log" 2>&1 &
  local p_writers=$!
  bc_pids+=("$p_writers")

  # 3. Two deletes through the baseline pod, once about half the lines have posted.
  bc_wait "$token" half-posted 15m
  # Nothing waits between choosing the lines and deleting them: a redacts baseline's hold was taken before
  # the start (above).
  "$apiprobe" bulkchange lines "${bc_api[@]}" --url "$bc_new_url" --token "$token" --out "$bc_dir/lines-mid.json" >/dev/null ||
    fail "could not read the lines mid-run"
  ords="$(bc_delete_choice "$(cat "$bc_dir/lines-mid.json")")" ||
    fail "at half-way the change has no posted and no planned line among the devices no writer touches, so the deletes cannot cover both erasure paths"
  del_posted="$(sed -n 1p <<<"$ords")"
  del_planned="$(sed -n 2p <<<"$ords")"
  if [[ "$protocol" == protocol ]]; then
    for n in "$del_posted" "$del_planned"; do
      "$apiprobe" bulkchange delete "${bc_api[@]}" --url "$bc_old_url" --device "$(printf '%s-%05d' "$bc_prefix" "$n")" ||
        fail "THE $baseline_tag POD COULD NOT DELETE a target device during the bulk change (line $n)"
    done
    note "deleted the devices of line $del_posted (posted) and line $del_planned (planned) through the $baseline_tag pod ✓"
    if [[ "$erasure" == redacts ]]; then
      [[ "$held_early" == true ]] || fail "a redacts baseline reached its deletes without the maintenance hold"
      bc_redaction "$token" "$del_posted,$del_planned" redacted ||
        fail "THE DELETED DEVICES' LINES WERE NOT REDACTED (above). A $baseline_tag pod's delete redacts them in its own
transaction, and with the maintenance pass held off nothing else could have."
      bc_hold_held || fail "the maintenance hold was gone by the end of the inline-redaction check, so the repair pass
could have redacted those lines and the check above proves nothing"
      bc_release_hold "$bc_pg"
      note "with the maintenance pass held off, the $baseline_tag pod's deletes redacted lines $del_posted and $del_planned themselves ✓"
    fi
  else
    # A pod from before the protocol deletes a device's SHARED attributes unmarked, and the guard refuses it.
    local victim
    victim="$(printf '%s-%05d' "$bc_prefix" "$del_posted")"
    rc=0
    "$apiprobe" bulkchange delete "${bc_api[@]}" --url "$bc_old_url" --device "$victim" >/dev/null 2>&1 || rc=$?
    [[ "$rc" -ne 0 ]] ||
      fail "A $baseline_tag POD DELETED A DEVICE with SHARED attributes under the guard; a pod from before the writer protocol must be refused"
    [[ "$(bc_sql "SELECT count(*) FROM \"device-management\".devices WHERE tenant_id = '$bc_tenant' AND token = '$victim' AND deleted_at IS NULL")" == 1 ]] ||
      fail "the refused delete left device $victim gone"
    note "a $baseline_tag pod's delete of a target device is refused, and the device is intact ✓"
    del_posted="" del_planned=""
  fi

  # Every line posted; the writers stop and are judged.
  bc_wait "$token" dispatched 20m
  : >"$bc_dir/stop-writers"
  rc=0
  wait "$p_writers" || rc=$?
  cat "$bc_dir/oldwrite.log"
  [[ "$rc" -eq 0 ]] || fail "THE $baseline_tag POD'S WRITES DID NOT ANSWER AS REQUIRED ($expect_writes) while the bulk change posted (exit $rc)"
  if [[ "$protocol" == protocol ]]; then
    note "every attribute write through the $baseline_tag pod during the change was accepted, first writes of an absent key among them ✓"
  else
    local logs dcap landed
    logs="$(kubectl --context "$kube_context" -n "$(instance_namespace)" logs "deployment/$bc_copy" --tail=-1 2>&1)" || logs=""
    dcap="$(grep -cE 'DCAP1|writer protocol marker' <<<"$logs" || true)"
    [[ "$dcap" -ge 1 ]] || fail "the $baseline_tag pod's writes were refused, but its log shows no DCAP1 refusal: they were refused for some other reason"
    landed="$(bc_sql "SELECT count(*) FROM \"device-management\".entity_attributes WHERE tenant_id = '$bc_tenant' AND entity_type = 'device' AND value LIKE 'old-%'")"
    [[ "$landed" == 0 ]] || fail "$landed value(s) written through the $baseline_tag pod are in the database, though every write was answered as refused"
    note "every attribute write through the $baseline_tag pod was refused by the guard (DCAP1 in its log $dcap time(s), none landed) ✓"
  fi

  # 4. Redaction within the bound, then the repair control.
  local deleted=()
  if [[ -n "$del_posted" && "$erasure" == redacts ]]; then
    deleted=("$del_posted" "$del_planned")
    # THE CONTROL: an orphan nothing redacted inline, made in SQL, with the maintenance pass held off, must
    # read NOT redacted for the whole bound; released, the repair pass must redact it.
    "$apiprobe" bulkchange lines "${bc_api[@]}" --url "$bc_new_url" --token "$token" --out "$bc_dir/lines-redaction.json" >/dev/null ||
      fail "could not read the lines for the orphan control"
    del_ctl="$(jq -r '[.[] | select(.ordinal % 5 >= 2 and .posting == "POSTED" and (.redacted | not)) | .ordinal] | .[(length / 2 | floor)] // empty' \
      "$bc_dir/lines-redaction.json" | tr -d '\r')"
    [[ "$del_ctl" =~ ^[0-9]+$ ]] || fail "no posted line is left for the orphan control"
    bc_hold_maintenance
    [[ "$(bc_sql "UPDATE \"device-management\".devices SET deleted_at = now() WHERE tenant_id = '$bc_tenant' AND token = '$(printf '%s-%05d' "$bc_prefix" "$del_ctl")' AND deleted_at IS NULL RETURNING 1")" == 1 ]] ||
      fail "the orphan control could not mark the device of line $del_ctl deleted"
    bc_redaction "$token" "$del_ctl" unredacted ||
      fail "THE ORPHAN CONTROL DID NOT FAIL (above): with the maintenance pass held off, line $del_ctl of a device no delete
path removed was redacted anyway. Either the hold no longer stops the repair pass, or something redacts lines that
no delete erased; either way the inline-redaction check above proves less than it says."
    note "control: with the maintenance pass held off, the orphaned line $del_ctl was NOT redacted in ${bc_repair_bound}s ✓ (the check can fail)"
    bc_release_hold "$bc_pg"
    bc_redaction "$token" "$del_ctl" redacted ||
      fail "THE REPAIR PASS DID NOT REDACT the orphaned line $del_ctl within ${bc_repair_bound}s of being released (above).
Its anti-join reads a soft-deleted device as gone; if that changed, this control needs a different orphan."
    note "released, the repair pass redacted the orphaned line $del_ctl within ${bc_repair_bound}s ✓"
    deleted+=("$del_ctl")
  elif [[ -n "$del_posted" ]]; then
    deleted=("$del_posted" "$del_planned")
    bc_redaction "$token" "$del_posted,$del_planned" redacted ||
      fail "THE DELETED DEVICES' LINES WERE NOT REDACTED within ${bc_repair_bound}s (above). A $baseline_tag pod deletes
without redacting, and the repair pass on the upgraded pods must catch it."
    note "lines $del_posted and $del_planned of the devices deleted through the $baseline_tag pod were redacted within ${bc_repair_bound}s ✓"

    # THE CONTROL: the same delete with the maintenance pass held off must NOT be redacted by the bound.
    del_ctl="$(jq -r '[.[] | select(.ordinal % 5 >= 2 and .posting == "POSTED" and (.redacted | not)) | .ordinal] | .[(length / 2 | floor)] // empty' \
      "$bc_dir/lines-redaction.json" | tr -d '\r')"
    [[ "$del_ctl" =~ ^[0-9]+$ ]] || fail "no posted line is left for the repair control"
    bc_hold_maintenance
    "$apiprobe" bulkchange delete "${bc_api[@]}" --url "$bc_old_url" --device "$(printf '%s-%05d' "$bc_prefix" "$del_ctl")" >/dev/null ||
      fail "the repair control's delete failed"
    bc_redaction "$token" "$del_ctl" unredacted ||
      fail "THE REPAIR CONTROL DID NOT FAIL (above): with the maintenance pass held off, line $del_ctl of a device deleted
through the $baseline_tag pod was redacted anyway. Either something other than the repair pass redacts it, or
the control holds a lock the pass no longer takes; either way the redaction check proves less than it says."
    note "control: with the maintenance pass held off, line $del_ctl was NOT redacted in ${bc_repair_bound}s ✓ (the check can fail)"
    bc_release_hold "$bc_pg"
    bc_redaction "$token" "$del_ctl" redacted ||
      fail "line $del_ctl was still not redacted ${bc_repair_bound}s after the maintenance pass was released"
    note "released, the repair pass redacted line $del_ctl within ${bc_repair_bound}s ✓"
    deleted+=("$del_ctl")
  fi

  # 5. The baseline pod restarts after the upgrade's hook, and must start.
  bc_restart_copy
  note "the $baseline_tag pod restarted after the hook and became Ready ✓"

  # 6. The devices answer; every line settles; the roll finishes.
  bc_answer after
  bc_wait "$token" closed 10m
  note "bulk change $token reads DISPATCHED and CLOSED ✓"
  "$apiprobe" bulkchange lines "${bc_api[@]}" --url "$bc_new_url" --token "$token" --out "$bc_dir/lines-final.json" >/dev/null ||
    fail "could not read the final lines"
  local deleted_list judge_args=()
  deleted_list="$(IFS=,; printf '%s' "${deleted[*]}")"
  [[ "$captures" == true ]] && judge_args+=(--report-log)
  "$apiprobe" bulkchange judge --lines "$bc_dir/lines-final.json" --count "$count" --deleted "$deleted_list" ${judge_args[@]+"${judge_args[@]}"} ||
    fail "THE BULK CHANGE'S LINES DID NOT FINISH AS REQUIRED (above). Every line of a device that survived must settle from
the device's own answer, and the evidence basis must account for every settled line."
  note "every line settled; REPORT_LOG + LATEST_STATE == settled$([[ "$captures" == true ]] && echo ', every one REPORT_LOG') ✓"
  bc_sql "$(bc_priors_sql "$token")" >"$bc_dir/priors-$token.rows" || fail "could not export the posted lines beside their revisions"
  "$apiprobe" bulkchange priors --rows "$bc_dir/priors-$token.rows" --key "$mode_key" --expect correct --min-rows "$((count / 2))" ||
    fail "A RECORDED PRIOR IS WRONG (above): a bulk change's before-image disagrees with the device's own revisions,
which is the record a reversal would restore from."
  note "every recorded prior matches the revision before its post ✓"

  # 7. The trigger control, on a baseline from before the protocol only.
  if [[ "$protocol" == pre-protocol ]]; then
    bc_trigger_control "$count" "$mode_key"
  else
    control_not_run bulkchange-writer-trigger "the trigger control needs a baseline from before the writer protocol; this run's is $baseline_tag (the workflow's baseline input set to such a release runs it)"
  fi

  # The roll finishes: no baseline pod remains.
  bc_cleanup
  trap - EXIT
  kubectl --context "$kube_context" -n "$(instance_namespace)" wait --for=delete pod -l "$oldpod_label=$bc_copy" --timeout=120s >/dev/null 2>&1 ||
    fail "the $baseline_tag device-management copy did not terminate"
  say "BULK CHANGE HOLDS ACROSS THE ROLL — $count devices changed through the upgraded pods while a $baseline_tag pod wrote,
deleted and restarted; every line settled on evidence, every prior matched the revisions, deleted devices were
redacted ($([[ "$erasure" == redacts ]] && echo "by the $baseline_tag delete itself, an orphan by the repair pass" || echo 'by the repair pass')), and each check was shown to fail$([[ "$protocol" == pre-protocol ]] || echo " EXCEPT the writer-trigger control, which this baseline cannot run (recorded above)")"
}

# V18-8: engineering evidence only. Unlike bulkchange (which deliberately
# starts after upgrade), keep one RUNNING explicit list across both commands.
# All bc_* state is local to cmd_upgrade, including the dedicated hold session.
bulkroll_pods() {
  kubectl --context "$kube_context" -n "$(instance_namespace)" get pods \
    -l devicechain.io/functional-area=device-management -o json |
    jq -ce -L "$repo_root/hack/lib" --arg label "$oldpod_label" '
    include "upgrade-image";
    [.items[] | .spec.containers[0] as $app | {
      name:.metadata.name, uid:.metadata.uid, copy:.metadata.labels[$label],
      image:$app.image, id:([.status.containerStatuses[]? | select(.name==$app.name) | .imageID | runtime_digest][0]),
      scale:[.spec.containers[].env[]? | select(.name=="DC_FLEET_SNAPSHOT_SCALE_PREVIEW") | .value],
      ready:(.metadata.deletionTimestamp == null and any(.status.conditions[]?; .type=="Ready" and .status=="True"))
    }] | sort_by(.name)' | tr -d '\r'
}

# Require the same retained pod before and during the roll. After its deletion
# even a terminating old pod disqualifies the candidate-only checkpoint.
bulkroll_topology() {
  jq -se -L "$repo_root/hack/lib" --arg old "$published_registry/device-management:$baseline_tag" \
    --arg oldPin "${br_old_ref:-}" --arg newPin "${br_new_ref:-}" \
    --arg new "$target_registry/device-management:$target_tag" --arg copy "$bc_copy" \
    --arg phase "$1" --arg uid "$2" --arg id "$3" '
    include "upgrade-image";
    def valid: type=="string" and length>0;
    def retained: .copy==$copy and (.image|release_image($old)) and ($oldPin=="" or .image==$oldPin) and .uid==$uid and .id==$id;
    def candidate: .copy==null and (.image|release_image($new)) and ($newPin=="" or .image==$newPin) and .uid!=$uid and .id!=$id;
    if length != 1 then false else .[0] |
    type=="array" and length>0 and ($uid|valid) and ($id|valid) and
    all(.[]; .ready==true and .scale==[] and (.name|valid) and (.uid|valid) and (.id|valid)) and
    (if $phase=="base" then any(.[]; retained) and all(.[]; (.image|release_image($old)) and ($oldPin=="" or .image==$oldPin) and .id==$id)
     elif $phase=="mixed" then any(.[]; retained) and any(.[]; candidate) and all(.[]; retained or candidate)
     elif $phase=="candidate" then all(.[]; candidate)
     elif $phase=="retired" then all(.[]; .copy==null and (.image|release_image($old)) and ($oldPin=="" or .image==$oldPin) and .id==$id)
     else false end) end' >/dev/null
}

bulkroll_owner_sql() {
  echo "SELECT json_build_object('database',a.datname,'key',($br_key)::bigint,
      'pid',a.pid,'backendStart',a.backend_start) FROM pg_stat_activity a JOIN pg_locks l USING (pid)
    WHERE a.application_name='$bc_hold_app' AND a.datname=current_database()
      AND l.database=a.datid
      AND l.locktype='advisory' AND l.mode='ExclusiveLock' AND l.granted AND l.objsubid=1
      AND l.classid::bigint=((($br_key)::bigint >> 32) & 4294967295)
      AND l.objid::bigint=(($br_key)::bigint & 4294967295)"
}

bulkroll_owner() {
  bc_sql "$(bulkroll_owner_sql)"
}

# select_drill_clis has already checked the bridge, RC and distinct CLIs.
bulkroll_check_mode() {
  [[ "$upgrade_images" == pull ]] || return 1
  if [[ "${DC_UPGRADE_CANDIDATE:-0}" == 1 && "$target_tag" == "$upgrade_tag" ]]; then
    echo check-v2
  elif [[ "$baseline_tag" =~ ^v1\.17\.[0-9]+$ && "$target_tag" =~ ^v1\.18\.0-rc\.[0-9]+$ ]]; then
    echo check
  else
    return 1
  fi
}

# Log the actual main-operation probe verbs. The seed canaries and the
# broker reports are separate from this list's control requests.
bulkroll_request() {
  local verb="$1"
  shift
  if [[ "$br_mode" == check-v2 ]]; then
    printf '%s\n' "$verb" >>"$bc_dir/requests.txt"
  fi
  if [[ "$verb" == wait ]]; then
    bc_wait "$br_token" "$@"
  else
    "$apiprobe" bulkchange "$verb" "${bc_api[@]}" --token "$br_token" "$@"
  fi
}

# One statement per checkpoint. For DEVICE_LIST the line journal, not the
# snapshot planner's counters, is the independent source of truth.
bulkroll_journal() {
  local fields="" events="" row_filter="" posted=""
  if [[ "$br_mode" == check-v2 ]]; then
    fields="'activeWave',o.active_wave,'controls',e.controls,
      'observedUS',(extract(epoch FROM clock_timestamp())*1000000)::bigint,
      'owner',($(bulkroll_owner_sql)),
      'approval',json_build_object('initiator',o.initiator,'grantee',o.grantee,'grantBoundAt',o.grant_bound_at,
        'intent',o.intent,'driverProtocol',o.driver_protocol,'claimsRequired',o.claims_required::text,
        'rate',o.max_posts_per_second,'effectiveRate',o.eff_posts_per_second,'deadline',o.settle_deadline_s,
        'thresholdsUnset',o.failure_threshold IS NULL AND o.eff_failure_threshold IS NULL
          AND o.ambiguity_threshold IS NULL AND o.eff_ambiguity_threshold IS NULL),
      'contracts',(SELECT json_agg(json_build_object('id',c.id,'version',c.version,'digest',c.digest,
        'body',c.body,'approvalKind',c.approval_kind,'policyVersion',c.policy_version,'proposedBy',c.proposed_by,
        'approvedBy',c.approved_by,'authorities',c.authorities,'approvedAt',c.approved_at,
        'activatedAt',c.activated_at,'expiresAt',c.expires_at) ORDER BY c.version)
        FROM fleet_operation_contracts c WHERE c.tenant_id=o.tenant_id AND c.operation_id=o.id),"
    events=",json_agg(json_build_object('kind',kind,'epoch',epoch,'reason',reason) ORDER BY id)
      FILTER (WHERE line_id IS NULL) controls"
    posted="'postedUS',(extract(epoch FROM l.posted_at)*1000000)::bigint,"
    if [[ "$1" == first ]]; then
      row_filter="AND l.id=(SELECT p.id FROM fleet_operation_lines p
        WHERE p.tenant_id=o.tenant_id AND p.operation_id=o.id AND p.posting='POSTED'
          AND (extract(epoch FROM p.posted_at)*1000000)::bigint >= $br_release
        ORDER BY p.posted_at,p.ordinal LIMIT 1)"
    fi
  fi
  bc_sql "SET search_path TO \"device-management\";
    SELECT json_build_object(
      'identity',json_build_object('id',o.id,'tenant',o.tenant_id,'token',o.token,'kind',o.kind,
        'targetKind',o.target_kind,'startedAt',o.started_at,'requestDigest',o.request_digest,
        'planDigest',o.plan_digest,'contractDigest',o.contract_digest,'contractVersion',o.contract_version),
      'dispatch',o.dispatch,'evidence',o.evidence,'epoch',o.execution_epoch,'targets',o.target_count,
      'creates',e.creates,'starts',e.starts,'resumes',e.resumes,
      'lastErrorAt',(SELECT last_error_at FROM fleet_operation_runtime WHERE operation_id=o.id),
      $fields
      'rows',(SELECT json_agg(json_build_object(
        $posted
        'ordinal',l.ordinal,'targetToken',l.target_key,'posting',l.posting,'settlement',l.settlement,
        'code',l.code,'prior',l.prior,'postedValue',l.posted_value,'postedRevision',l.posted_revision,
        'redacted',l.redacted_at IS NOT NULL,'postedEpoch',l.posted_epoch,'evidenceBasis',l.evidence_basis,
        'evidenceRevision',l.evidence_revision,'attempts',l.attempts,'lastErrorCode',l.last_error_code,
        'device',dev.state) ORDER BY l.ordinal)
        FROM fleet_operation_lines l LEFT JOIN ($br_devices) dev ON dev.id=l.target_id
        WHERE l.operation_id=o.id AND l.tenant_id=o.tenant_id $row_filter))
    FROM fleet_operations o CROSS JOIN LATERAL (
      SELECT count(*) FILTER (WHERE kind='CREATE') creates, count(*) FILTER (WHERE kind='START') starts,
        count(*) FILTER (WHERE kind='RESUME') resumes $events FROM fleet_operation_events
      WHERE tenant_id=o.tenant_id AND operation_id=o.id) e
    WHERE o.tenant_id='$bc_tenant' AND o.token='$br_token' AND o.id=$br_id" >"$bc_dir/$1-journal.json"
}

bulkroll_snapshot() {
  local stage="$1" url="$2" file="$bc_dir/$1"
  bulkroll_request status --url "$url" >"$file-status.json"
  bulkroll_request lines --url "$url" --out "$file-lines.json"
  bulkroll_journal "$stage"
  "$br_judge" "$br_mode" "$bc_dir" "$stage" || fail "BULKROLL $stage checkpoint rejected (above)"
}

bulkroll_begin() {
  local i pods pod mode broker br_rate=10 br_point=half-posted
  br_mode="$(bulkroll_check_mode)" ||
    fail "BULKROLL needs the v1.17.x to v1.18.0-rc.N pull rehearsal or the v1.18.x to v2.0 candidate drill"
  # The planned pause comes about two minutes into the upgrade. Leave at least six minutes of posting.
  if [[ "$br_mode" == check-v2 ]]; then br_rate=5 br_point=tenth-posted; fi
  mkdir -p "$bc_dir"
  rm -f "$bc_dir"/*
  (cd "$repo_root/backend/tools/drdrill" && go build -o "$br_judge" ./cmd/bulkroll)
  bc_tenant="$(jq -er '.tenant | select(test("^[A-Za-z0-9_-]+$"))' "$receipt" | tr -d '\r')"
  bc_api=(--server "$api_server" --scheme "$api_scheme" --receipt "$receipt")
  bc_prefix="br$(openssl rand -hex 6)"
  br_token="$bc_prefix-main"
  bc_hold_app="bulkroll-$bc_prefix"
  bc_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$bc_pg" fleet_operation_lines)"
  trap bc_cleanup EXIT
  bc_old_copy
  pods="$(bulkroll_pods)"
  printf '%s\n' "$pods" >"$bc_dir/base-pods.json"
  pod="$(jq -er --arg copy "$bc_copy" '.[]|select(.copy==$copy)|.name' <<<"$pods" | tr -d '\r')"
  br_uid="$(jq -er --arg pod "$pod" '.[]|select(.name==$pod)|.uid' <<<"$pods" | tr -d '\r')"
  br_image="$(jq -er --arg pod "$pod" '.[]|select(.name==$pod)|.id' <<<"$pods" | tr -d '\r')"
  bulkroll_topology base "$br_uid" "$br_image" <<<"$pods" || fail "BULKROLL BASELINE_IDENTITY"
  jq --arg image "$target_registry/device-management:$target_tag" 'map(.image=$image)' <<<"$pods" >"$bc_dir/N01.json"
  local rc=0
  bulkroll_topology base "$br_uid" "$br_image" <"$bc_dir/N01.json" || rc=$?
  [[ "$rc" == 1 ]] || fail "BULKROLL N01 survived or inconclusive (exit $rc)"
  note "BULKROLL CONTROL N01 KILLED reason=BASELINE_IDENTITY"
  bc_forward "pod/$pod" "$bc_port_old" 8080 "$bc_dir/forward-old.log"
  bc_new_url="$bc_old_url" # bc_wait must reach the old pod until the upgrade.
  bc_nats_setup
  "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$bc_old_url" --out "$bc_dir/bulk.json" \
    --count "$bc_spec_count" --prefix "$bc_prefix"
  bc_answer before
  # The broker may roll too. Reconnect for the final answers.
  broker="${bc_pids[-1]}"
  kill "$broker"
  wait "$broker" 2>/dev/null || true
  unset 'bc_pids[-1]'
  mode="$(jq -er '.modeKey' "$bc_dir/bulk.json" | tr -d '\r')"
  [[ "$mode" == "$bc_prefix-mode" ]] || fail "BULKROLL invalid fixture key"
  br_devices="SELECT d.id,d.token,json_build_object('id',d.id,'token',d.token,'revision',r.revision,
    'value',r.document::json ->> '$mode','generation',coalesce(g.generation,0)) state
    FROM devices d JOIN LATERAL (SELECT revision,document FROM device_configuration_revisions
      WHERE device_id=d.id AND tenant_id=d.tenant_id ORDER BY revision DESC LIMIT 1) r ON true
    LEFT JOIN entity_attribute_generations g ON g.tenant_id=d.tenant_id AND g.device_id=d.id
      AND g.scope='SHARED' AND g.attr_key='$mode'
    WHERE d.tenant_id='$bc_tenant' AND d.token LIKE '$bc_prefix-%' AND d.deleted_at IS NULL"
  bc_sql "SET search_path TO \"device-management\"; SELECT json_agg(state ORDER BY token) FROM ($br_devices) seed" >"$bc_dir/seed.json"
  bulkroll_request start --url "$bc_old_url" --bulk "$bc_dir/bulk.json" \
    --value "bulk-$br_token" --rate "$br_rate" --settle-deadline 3600 >"$bc_dir/start.json"
  jq -e --arg t "$br_token" --argjson n "$bc_spec_count" '.token==$t and .targetCount==$n' "$bc_dir/start.json" >/dev/null ||
    fail "BULKROLL wrong start receipt"
  bulkroll_request wait "$br_point" 15m
  br_id="$(bc_sql "SELECT id FROM \"device-management\".fleet_operations WHERE tenant_id='$bc_tenant' AND token='$br_token'")"
  [[ "$br_id" =~ ^[1-9][0-9]*$ ]] || fail "BULKROLL missing operation"
  br_key="$("$br_judge" key "$bc_tenant" "$br_id" | tr -d '\r')"
  [[ "$br_key" =~ ^-?[0-9]+$ ]] || fail "BULKROLL bad fence key"
  kubectl --context "$kube_context" -n dc-system exec -i "$bc_pg" -- env PGAPPNAME="$bc_hold_app" \
    psql -U postgres -d "$rdb_db" -v ON_ERROR_STOP=1 -Atq -c "SET lock_timeout='45s'" \
    -c "SELECT pg_advisory_lock($br_key)" -c 'SELECT pg_sleep(3600)' >"$bc_dir/hold.log" 2>&1 &
  bc_pids+=("$!")
  for i in $(seq 1 60); do
    br_owner="$(bulkroll_owner)"
    [[ -n "$br_owner" ]] && break
    sleep 1
  done
  [[ -n "$br_owner" ]] || fail "BULKROLL fence not acquired"
  bulkroll_snapshot base "$bc_old_url"
  [[ "$(bulkroll_owner)" == "$br_owner" ]] || fail "BULKROLL lost fence before upgrade"
}

# bulkroll_old_write <url>: one write through the baseline copy, then the operation as that pod reads it.
bulkroll_old_write() {
  "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$1" --count 1 --prefix "${bc_prefix}old" \
    --out "$bc_dir/write-old.json" || fail "BULKROLL old overlap write failed"
  bulkroll_snapshot old "$1"
}

# v1.18 to v2.0 only. The old side proves what it holds (a write, the operation as it reads it, and the
# fence still owned by the hold session), then the copy and the fence go: the planned pause admits neither
# an unknown writer nor an unknown database session. v1.18 therefore goes on posting until the pause stops
# it, and v2 has to post the rest. bulkroll_watch_stop records when the last v1.18 pod was gone.
bulkroll_retire() {
  local pods
  pods="$(bulkroll_pods)"
  bulkroll_topology base "$br_uid" "$br_image" <<<"$pods" || fail "BULKROLL baseline changed before the old write"
  bulkroll_old_write "$bc_old_url"
  [[ "$(bulkroll_pods)" == "$pods" ]] || fail "BULKROLL pod changed during the old write"
  [[ "$(bulkroll_owner)" == "$br_owner" ]] || fail "BULKROLL lost the operation fence before retiring the copy"
  printf '%s\n' "$br_owner" >"$bc_dir/retired-owner.json"
  kubectl --context "$kube_context" -n "$(instance_namespace)" delete deployment "$bc_copy" \
    --cascade=foreground --wait=true --timeout=180s >/dev/null ||
    fail "the $baseline_tag device-management copy did not go before the upgrade"
  bulkroll_pods >"$bc_dir/retired-pods.json"
  bulkroll_topology retired "$br_uid" "$br_image" <"$bc_dir/retired-pods.json" ||
    fail "BULKROLL the copy is still there, or the instance's writers moved, before the upgrade"
  [[ "$(bulkroll_owner)" == "$br_owner" ]] || fail "BULKROLL the copy's exit released the operation fence"
  bc_release_hold "$bc_pg" || fail "BULKROLL could not release operation fence"
  [[ -z "$(bulkroll_owner)" ]] || fail "BULKROLL the operation fence is still held"
  note "BULKROLL copy retired and fence released before the v2.0 pause; $baseline_tag posts until it is stopped"
  bulkroll_watch_stop &
  bc_pids+=("$!")
}

# The first moment no device-management pod is left is the stop. It is read from this host's clock, which is
# the kind node's and so the database's: a query of its own could be the session that the pause refuses.
bulkroll_watch_stop() {
  local pods deadline=$((SECONDS + 1800))
  while ((SECONDS < deadline)); do
    if pods="$(kubectl --context "$kube_context" --request-timeout=5s -n "$(instance_namespace)" get pods \
      -l devicechain.io/functional-area=device-management -o name 2>/dev/null)" && [[ -z "$pods" ]]; then
      date +%s%6N >"$bc_dir/stopped.json"
      return 0
    fi
    sleep 0.5
  done
}

# N02, planted: the copy is left running into `dcctl upgrade`. The upgrade must refuse before it stops
# anything, name the copy's Deployment, and leave the instance's writer running on the bridge release. The run
# then ends with exit 3 whatever happened, so a control run can never be read as a drill.
bulkroll_drain_control() {
  local out="$bc_dir/drain-control.log" rc=0 image
  bulkroll_pods | jq -e --arg copy "$bc_copy" 'any(.[]; .copy==$copy)' >/dev/null ||
    fail "N02: the copy is not running, so there is nothing to plant"
  # The copy has to be the only thing left to refuse.
  bc_release_hold "$bc_pg" || fail "N02: could not release the operation fence"
  say "N02 (planted): dcctl upgrade with the $baseline_tag copy $bc_copy still running; it must refuse"
  "$target_dcctl" upgrade local "$instance" ${accept_pause[@]+"${accept_pause[@]}"} \
    ${instance_target[@]+"${instance_target[@]}"} ${skip_minor[@]+"${skip_minor[@]}"} \
    --registry "$target_registry" --version "$target_tag" >"$out" 2>&1 || rc=$?
  cat "$out"
  image="$(kubectl --context "$kube_context" -n "$(instance_namespace)" get deploy "$bc_dm_deploy" \
    -o jsonpath='{.spec.template.spec.containers[0].image} {.status.readyReplicas}')"
  bc_cleanup
  trap - EXIT
  if bulkroll_drain_refused "$rc" "$out" "$bc_copy" "$image" "$br_old_ref"; then
    say "BULKROLL CONTROL N02 KILLED reason=UNKNOWN_WRITER: dcctl upgrade refused to stop the instance while $bc_copy ran"
    echo "THIS WAS THE N02 CONTROL RUN. No upgrade was drilled; exit 3 is its expected end." >&2
    exit 3
  fi
  fail "BULKROLL CONTROL N02 SURVIVED: dcctl upgrade (exit $rc) did not refuse while $bc_copy ran,
or did not name it, or moved or stopped the writer on $br_old_ref (now $image). Output: $out"
}

# bulkroll_drain_refused <rc> <log> <copy> <"writer image ready-pods"> <bridge image>: pure judge for N02.
bulkroll_drain_refused() {
  [[ "$1" != 0 && "$4" == "$5 "[1-9]* ]] &&
    grep -qF "workload replicas/$3 is absent from the v2 target render" "$2"
}

bulkroll_finish() {
  local pods pod br_release deadline
  if [[ "$br_mode" == check-v2 ]]; then
    br_new_ref="$(k -n "$(instance_namespace)" get deploy "$bc_dm_deploy" -o jsonpath='{.spec.template.spec.containers[0].image}')"
    [[ "$br_new_ref" == "$target_registry/device-management:$target_tag@"* &&
       "${br_new_ref##*@}" =~ ^sha256:[a-f0-9]{64}$ ]] || fail "the candidate writer is missing its stamped digest"
  fi
  pods="$(bulkroll_pods)"
  if [[ "$br_mode" == check-v2 ]]; then
    # The copy was retired before the pause (bulkroll_retire), so the old side has written already.
    # dcctl may roll the writer once more at its end, so a candidate pod can still be leaving. Wait for
    # that one only: a pod of another release fails at once.
    deadline=$((SECONDS + 180))
    until bulkroll_topology candidate "$br_uid" "$br_image" <<<"$pods"; do
      jq -e --arg ref "$br_new_ref" 'all(.[]; .image==$ref)' <<<"$pods" >/dev/null || fail "BULKROLL old pod remains: $pods"
      ((SECONDS < deadline)) || fail "BULKROLL the candidate writer did not settle: $pods"
      sleep 2
      pods="$(bulkroll_pods)"
    done
    printf '%s\n' "$pods" >"$bc_dir/candidate-pods.json"
    [[ -s "$bc_dir/stopped.json" ]] || fail "BULKROLL never saw the instance without a device-management pod"
    br_release="$(<"$bc_dir/stopped.json")"
  else
    printf '%s\n' "$pods" >"$bc_dir/mixed-pods.json"
    bulkroll_topology mixed "$br_uid" "$br_image" <<<"$pods" || fail "BULKROLL no Ready mixed-version pair"
  fi
  pod="$(jq -er '[.[]|select(.copy==null)][0].name' <<<"$pods" | tr -d '\r')"
  bc_forward "pod/$pod" "$bc_port_new" 8080 "$bc_dir/forward-new.log"
  bc_new_url="http://127.0.0.1:$bc_port_new/graphql"
  # Exercise real writes through BOTH versions, isolated from the operation's
  # targets. A failed mutation aborts seed; no retry through a load balancer.
  if [[ "$br_mode" != check-v2 ]]; then bulkroll_old_write "$bc_old_url"; fi
  "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$bc_new_url" --count 1 --prefix "${bc_prefix}new" \
    --out "$bc_dir/write-new.json" || fail "BULKROLL new overlap write failed"
  if [[ "$br_mode" != check-v2 ]]; then
    bulkroll_snapshot new "$bc_new_url"
    [[ "$(bulkroll_pods)" == "$pods" ]] || fail "BULKROLL pod changed during overlap writes"
    kubectl --context "$kube_context" -n "$(instance_namespace)" delete deployment "$bc_copy" \
      --cascade=foreground --wait=true --timeout=180s >/dev/null
    bulkroll_pods >"$bc_dir/candidate-pods.json"
    bulkroll_topology candidate "$br_uid" "$br_image" <"$bc_dir/candidate-pods.json" || fail "BULKROLL old pod remains"
    [[ "$(bulkroll_owner)" == "$br_owner" ]] || fail "BULKROLL lost operation fence during upgrade"
    bc_release_hold "$bc_pg" || fail "BULKROLL could not release operation fence"
  else
    deadline=$((SECONDS + 60))
    while :; do
      bulkroll_journal first
      [[ -s "$bc_dir/first-journal.json" ]] || fail "BULKROLL missing continuation journal"
      if jq -e '.rows | length == 1' "$bc_dir/first-journal.json" >/dev/null; then break; fi
      ((SECONDS < deadline)) || fail "BULKROLL $target_tag posted nothing within 60s: the change did not go on, or $baseline_tag had finished it before the stop"
      sleep 1
    done
    "$br_judge" "$br_mode" "$bc_dir" first || fail "BULKROLL first post rejected"
    bulkroll_pods >"$bc_dir/first-pods.json"
    bulkroll_topology candidate "$br_uid" "$br_image" <"$bc_dir/first-pods.json" || fail "BULKROLL lost convergence"
  fi
  bulkroll_request wait dispatched 15m
  bc_nats_setup
  bc_answer after
  bulkroll_request wait closed 10m
  if [[ "$br_mode" == check-v2 ]]; then
    bulkroll_pods >"$bc_dir/final-pods.json"
    bulkroll_topology candidate "$br_uid" "$br_image" <"$bc_dir/final-pods.json" || fail "BULKROLL old pod at closure"
    bulkroll_snapshot final "$api_scheme://$api_server/api/device-management/graphql"
  else
    bulkroll_snapshot final "$bc_new_url"
  fi
  bc_cleanup
  trap - EXIT
  claims_binding >"$bc_dir/passed"
  if [[ "$br_mode" == check-v2 ]]; then
    say "BULKROLL PASS explicit list $baseline_tag -> $target_tag"
  else
    say "BULKROLL PASS explicit list $baseline_tag -> $target_tag (v1.18 engineering evidence only)"
  fi
}

# Recorded Kubernetes evidence, no cluster. The paired operation snapshots
# and N09 are exercised by backend/tools/drdrill/cmd/bulkroll/main_test.go.
selftest_bulkroll() (
  local published_registry=reg target_registry=reg baseline_tag=v1.17.0 target_tag=v1.18.0-rc.1 bc_copy=held
  local upgrade_images=pull DC_UPGRADE_CANDIDATE=0
  [[ "$(bulkroll_check_mode)" == check ]] || fail "bulkroll lost the v1.18 rehearsal"
  (
    baseline_tag=v1.18.3 target_tag=v2.0.0-rc.1 upgrade_tag=v2.0.0-rc.1
    if bulkroll_check_mode; then fail "v2 bulkroll without candidate handoff"; fi
    DC_UPGRADE_CANDIDATE=1
    [[ "$(bulkroll_check_mode)" == check-v2 ]] || fail "v2 bulkroll skipped candidate checks"
    if target_tag=v2.0.0-rc.2 bulkroll_check_mode; then fail "v2 bulkroll accepted a different target"; fi
  )
  local old='{"name":"old","uid":"a","id":"sha1","copy":"held","ready":true,"scale":[],"image":"reg/device-management:v1.17.0"}'
  local new='{"name":"new","uid":"b","id":"sha2","ready":true,"scale":[],"image":"reg/device-management:v1.18.0-rc.1"}'
  local mixed="[$old,$new]" bad pin pinned_old pinned_new
  printf -v pin '@sha256:%064d' 1
  pinned_old="${old/$baseline_tag/$baseline_tag$pin}"
  pinned_new="${new/$target_tag/$target_tag$pin}"
  bulkroll_topology base a sha1 <<<"[$pinned_old]" || fail "bulkroll rejected a pinned baseline"
  bulkroll_topology mixed a sha1 <<<"[$pinned_old,$pinned_new]" || fail "bulkroll rejected pinned overlap"
  bulkroll_topology candidate a sha1 <<<"[$pinned_new]" || fail "bulkroll rejected pinned convergence"
  if bulkroll_topology mixed a sha1 <<<"[$pinned_old,${pinned_new/$target_tag/$baseline_tag}]"; then
    fail "bulkroll accepted the baseline tag with a digest as candidate"
  fi
  if bulkroll_topology candidate a sha1 <<<"[${pinned_new/$pin/@sha256:short}]"; then
    fail "bulkroll accepted an invalid digest"
  fi
  [[ "$(oldpod_image "reg/device-management:$baseline_tag$pin" "$baseline_tag")" == "reg/device-management:$baseline_tag$pin" &&
     "$(oldpod_image "reg/device-management:$target_tag$pin" "$baseline_tag")" == "reg/device-management:$baseline_tag" ]] ||
    fail "old pod copied a different release's pin or discarded its own"
  bulkroll_topology base a sha1 <<<"[$old]" || fail "bulkroll rejected baseline"
  bulkroll_topology mixed a sha1 <<<"$mixed" || fail "bulkroll rejected overlap"
  bulkroll_topology candidate a sha1 <<<"[$new]" || fail "bulkroll rejected convergence"
  for bad in "[]" "[$new]" "[$old]" "${mixed/sha2/sha1}" "${mixed/true/false}" "${mixed/v1.17.0/v1.18.0-rc.1}"; do
    if bulkroll_topology mixed a sha1 <<<"$bad"; then fail "bulkroll accepted false overlap: $bad"; fi
  done
  if bulkroll_topology candidate a sha1 <<<"$mixed"; then fail "bulkroll released with baseline still present"; fi
  if bulkroll_topology candidate a sha1 </dev/null; then fail "bulkroll accepted empty inventory"; fi
  bad="$(jq -c '.[0].scale=["true"]' <<<"[$new]")"
  if bulkroll_topology candidate a sha1 <<<"$bad"; then fail "bulkroll accepted scale opt-in"; fi
  note "bulkroll: old, overlapping and candidate-only pods checked"

  local work ran_file bulkroll=1 out
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  ran_file="$work/drill-ran"
  mkdir "$work/bulkroll"
  record_drill_ran data
  printf '%032d\n' 1 >"$work/claims-session"
  claims_binding >"$work/claims-ran"
  if out="$(cmd_ranwhat 2>&1)" || [[ "$out" != *"BULKROLL DID NOT PASS"* ]]; then
    fail "bulkroll missing result was not rejected: $out"
  fi
  claims_binding >"$work/bulkroll/passed"
  cmd_ranwhat
  if out="$(bulkroll=0 cmd_bulkroll_verdict 2>&1)" || [[ "$out" != *"BULKROLL DID NOT PASS"* ]]; then
    fail "bulkroll disabled result was not rejected: $out"
  fi
  printf '%032d\n' 2 >"$work/claims-session"
  claims_binding >"$work/claims-ran"
  if out="$(cmd_ranwhat 2>&1)" || [[ "$out" != *"BULKROLL DID NOT PASS"* ]]; then
    fail "bulkroll stale result was not rejected: $out"
  fi

  # Replay the actual candidate finish with recorded topology. Check the
  # last held read, the release, the first committed effect and ingress.
  (
    local br_mode=check-v2 br_uid=a br_image=sha1 br_owner=fence br_token=op br_judge=br_verify
    local bc_dir="$work/bulkroll" bc_old_url=old bc_new_url bc_prefix=br bc_pg=pg bc_api=() bc_dm_deploy=device-management
    local apiprobe=br_probe api_scheme=https api_server=ingress sequence="" converged=0
    local br_old_ref br_new_ref=""
    baseline_tag=v1.18.3 target_tag=v2.0.0-rc.1
    br_old_ref="reg/device-management:$baseline_tag@sha256:$(printf '%064d' 1)"
    # Exercise the real copy path. The writer and its retained clone must
    # use exactly the bridge pin even when another valid digest is supplied.
    (
      local live_ref="$br_old_ref" br_old_ref=""
      instance_namespace() { echo test; }
      kubectl() {
        case "$*" in
          *"get deployments "*) echo device-management ;;
          *"get deployment "*) jq -n --arg image "$live_ref" '{spec:{template:{spec:{containers:[{image:$image}]}}}}' ;;
          *"apply -f -"*) jq -e --arg image "$live_ref" '.spec.template.spec.containers[0].image==$image' ;;
          *) return 1 ;;
        esac
      }
      oldpod_manifest() { jq --arg image "$3" '.spec.template.spec.containers[0].image=$image' <<<"$1"; }
      oldpod_wait() { :; }
      bc_old_copy
      [[ "$br_old_ref" == "$live_ref" ]] || fail "bulkroll lost the bridge digest"
      if (live_ref="${live_ref%@*}"; bc_old_copy) >/dev/null 2>&1; then fail "bulkroll cloned an unpinned bridge"; fi
    )
    old="${old/reg\/device-management:v1.17.0/$br_old_ref}"
    bad="${br_old_ref%1}2"
    if bulkroll_topology base a sha1 <<<"[${old/$br_old_ref/$bad}]"; then fail "bulkroll accepted a different bridge pin"; fi
    candidate_ref="reg/device-management:$target_tag@sha256:$(printf '%064d' 2)"
    new="${new/reg\/device-management:v1.18.0-rc.1/$candidate_ref}"
    local writer
    writer="$(jq -c '.name="writer"|.uid="c"|del(.copy)' <<<"$old")"
    # converged: 0 before retirement (writer and copy), 2 retired (writer only), 1 upgraded (candidate only).
    bulkroll_pods() {
      case "$converged" in
        0) echo "[$writer,$old]" ;;
        2) echo "[$writer]" ;;
        *) echo "[$new]" ;;
      esac
    }
    instance_namespace() { echo test; }
    k() { printf '%s\n' "$candidate_ref"; }
    kubectl() { converged=2; sequence+=" delete"; }
    bc_forward() { :; }
    # shellcheck disable=SC2329 # called via apiprobe
    br_probe() {
      if [[ "$2" == status ]]; then sequence+=" $6"; fi
    }
    bulkroll_owner() { [[ "$sequence" == *release* ]] || echo fence; }
    bulkroll_watch_stop() { echo 300 >"$bc_dir/stopped.json"; }
    bulkroll_journal() { echo '{"rows":[{}]}' >"$bc_dir/$1-journal.json"; }
    # shellcheck disable=SC2329 # called via br_judge
    br_verify() { sequence+=" $3"; }
    bc_release_hold() { sequence+=" release"; }
    bc_wait() { sequence+=" $2"; }
    bc_nats_setup() { :; }
    bc_answer() { sequence+=" reports"; }
    bc_cleanup() { :; }
    # The copy is retired before the pause: the old side writes and is read, then the copy and the fence go.
    # shellcheck disable=SC2218 # the real bulkroll_retire, defined above
    bulkroll_retire >/dev/null
    wait
    [[ "$sequence" == " old old delete release" && "$(<"$bc_dir/retired-owner.json")" == fence ]] ||
      fail "bulkroll retirement order: $sequence"
    # PLANTED: a copy that does not go, or a fence that stays held, must stop the run before the upgrade.
    if (kubectl() { sequence+=" delete"; }; sequence="" converged=0; bulkroll_retire) >/dev/null 2>&1; then
      fail "bulkroll retirement accepted a copy that is still running"
    fi
    if (bc_release_hold() { :; }; sequence="" converged=0; bulkroll_retire) >/dev/null 2>&1; then
      fail "bulkroll retirement accepted a fence that is still held"
    fi
    sequence="" converged=1
    # shellcheck disable=SC2218 # the real bulkroll_finish, defined above; the stub at the end of this function is for a later case
    bulkroll_finish >/dev/null
    [[ "$sequence" == " first dispatched reports closed https://ingress/api/device-management/graphql final" ]] ||
      fail "bulkroll candidate order: $sequence"
    # A candidate pod that is still leaving is waited for. PLANTED: a bridge pod is not.
    (
      sleep() { : >"$bc_dir/slept"; }
      bulkroll_pods() {
        if [[ -e "$bc_dir/slept" ]]; then echo "[$new]"; else jq -c '[., (.name="leaving"|.uid="d"|.ready=false)]' <<<"$new"; fi
      }
      sequence="" && bulkroll_finish >/dev/null
      [[ -e "$bc_dir/slept" ]] || fail "bulkroll judged a candidate pod that was still leaving"
      rm "$bc_dir/slept"
      bulkroll_pods() { echo "[$new,$writer]"; }
      if (bulkroll_finish) >/dev/null 2>&1; then fail "bulkroll accepted a bridge pod after the upgrade"; fi
      [[ ! -e "$bc_dir/slept" ]] || fail "bulkroll waited for a bridge pod"
    )
    # PLANTED: the instance was never seen without a writer.
    if (rm "$bc_dir/stopped.json"; bulkroll_finish) >/dev/null 2>&1; then
      fail "bulkroll accepted an upgrade that never stopped the writer"
    fi
  )

  # N02's judge: the refusal must name the copy's Deployment and leave the bridge writer running.
  (
    local log="$work/n02.log" copy=bulkroll-baseline
    printf 'Error: workload replicas/%s is absent from the v2 target render\n' "$copy" >"$log"
    bulkroll_drain_refused 1 "$log" "$copy" "bridge 1" bridge || fail "N02 judge rejected the refusal"
    if bulkroll_drain_refused 0 "$log" "$copy" "bridge 1" bridge; then fail "N02 judge accepted a successful upgrade"; fi
    if bulkroll_drain_refused 1 "$log" "$copy" "candidate 1" bridge; then fail "N02 judge accepted a moved writer"; fi
    if bulkroll_drain_refused 1 "$log" "$copy" "bridge " bridge; then fail "N02 judge accepted a stopped writer"; fi
    if bulkroll_drain_refused 1 "$log" other "bridge 1" bridge; then fail "N02 judge accepted another Deployment"; fi
    printf 'Error: render failed\n' >"$log"
    if bulkroll_drain_refused 1 "$log" "$copy" "bridge 1" bridge; then fail "N02 judge accepted an unrelated failure"; fi
  )

  # Exercise the real ordering and both sides of the opt-in without dcctl.
  local repo_root="$work" receipt="$work/seed" target_file="$work/target" target_dcctl=br_cli
  local install_target=() DC_UPGRADE_ALLOW_SKIPPED_MINOR=0 sequence=""
  printf '{}\n' >"$receipt"
  mkdir "$work/hack"
  printf '#!/usr/bin/env bash\n[[ ${FIXTURE_RELEASE_ONLY:-0} == 0 ]]\n' >"$work/hack/ensure-operand-image.sh"
  chmod +x "$work/hack/ensure-operand-image.sh"
  need_all() { :; }
  load_cluster_target() { :; }
  build_apiprobe() { :; }
  build_target_dcctl() { :; }
  resolve_upgrade_target() { :; }
  upgrade_mode() { echo data; }
  record_infra_before() { :; }
  record_logins_before() { :; }
  bulkroll_begin() { sequence+=" held"; br_mode="${FIXTURE_BR_MODE:-check}"; }
  bulkroll_retire() { sequence+=" retired"; }
  bulkroll_drain_control() { sequence+=" planted"; exit 3; }
  install_with_instance_storage_overlap() { "$@"; }
  # shellcheck disable=SC2329 # invoked via target_dcctl in cmd_upgrade
  br_cli() {
    [[ ! -e "$target_file" && "${FIXTURE_BAD_INSTALL:-0}" == 0 ]] || return 1
    sequence+=" $1"
  }
  wait_for_every_api() { sequence+=" ready"; }
  assert_rollout_fence_dormant() { :; }
  bulkroll_finish() { sequence+=" judged"; }
  record_drill_ran() { sequence+=" recorded"; }
  DC_V118_TARGET_DCCTL=/fixture/unused cmd_upgrade >/dev/null
  [[ "$sequence" == " held install upgrade ready judged recorded" && -s "$target_file" ]] ||
    fail "bulkroll order: $sequence"
  # PLANTED: a second upgrade on an instance that finished must refuse, name the receipt it found,
  # and leave every receipt as it was.
  printf 'ran\n' >"$ran_file"
  local before_refusal refusal
  before_refusal="$(cat "$target_file" "$ran_file")"
  sequence=""
  if refusal="$(cmd_upgrade 2>&1)"; then fail "a second upgrade ran over a finished one"; fi
  [[ "$refusal" == *"$target_file"* ]] || fail "the refusal does not name the receipt it found: $refusal"
  [[ -z "$sequence" && "$(cat "$target_file" "$ran_file")" == "$before_refusal" ]] ||
    fail "a refused second upgrade still ran or deleted a receipt (sequence: $sequence)"
  # From v1.18 to v2.0 the copy goes after the install and before the upgrade's pause.
  rm -f "$ran_file" "$target_file"
  sequence=""
  FIXTURE_BR_MODE=check-v2 DC_V118_TARGET_DCCTL=/fixture/unused cmd_upgrade >/dev/null
  [[ "$sequence" == " held install retired upgrade ready judged recorded" ]] || fail "v2 bulkroll order: $sequence"
  # N02 plants the copy into the upgrade and ends the run with 3, before the upgrade it would refuse.
  rm -f "$ran_file" "$target_file"
  sequence=""
  local n02_rc=0
  (drain_control=1 FIXTURE_BR_MODE=check-v2 DC_V118_TARGET_DCCTL=/fixture/unused cmd_upgrade >/dev/null) || n02_rc=$?
  [[ "$n02_rc" == 3 ]] || fail "N02 run did not end with 3 before the upgrade (exit $n02_rc)"
  if (drain_control=1 DC_V118_TARGET_DCCTL=/fixture/unused cmd_upgrade) >/dev/null 2>&1; then
    fail "N02 was accepted on a run without the v2.0 candidate drill"
  fi
  rm -f "$ran_file" "$target_file"
  sequence=""
  FIXTURE_RELEASE_ONLY=1 release_target_cli=1 bulkroll=0 cmd_upgrade >/dev/null
  [[ "$sequence" == " install upgrade ready recorded" ]] || fail "bulkroll ran without opt-in: $sequence"
  rm -f "$target_file"
  if (FIXTURE_BAD_INSTALL=1 cmd_upgrade) >/dev/null 2>&1 || [[ -e "$target_file" ]]; then
    fail "failed upgrade retained completed target evidence"
  fi
)

# Signed evidence qualification on the throwaway v1.13.0 upgrade rig.
# Keep the run directory on failure for diagnosis.

evidence_wait_file() {
  local file="$1" deadline=$((SECONDS + 40))
  until [[ -s "$file" ]]; do
    ((SECONDS < deadline)) || fail "no evidence transfer observation at $file"
    sleep 0.2
  done
}

# The spool unlinks each file the moment it creates it and writes through the open descriptor, so
# its directory lists nothing while a download is staged: counting directory entries reads 0 during
# every live transfer. What the spool holds is what the pod's processes have open in it. Both halves
# are summed: the named files in the volume (a file the spool failed to unlink, or one left behind)
# and the unlinked ones still open, each inode once however many descriptors share it.
evidence_spool_bytes() {
  local node="$1" uid="$2" named held
  named="$(docker exec "$node" find "/var/lib/kubelet/pods/$uid/volumes/kubernetes.io~empty-dir/evidence-spool" \
    -maxdepth 1 -type f -printf '%s\n' | awk '{sum += $1} END {print sum+0}')" || return 1
  held="$(docker exec "$node" bash -c "$evidence_spool_fds_script" evidence-spool-fds "$uid" | evidence_spool_sum)" || return 1
  echo $((named + held))
}

# Run on the kind node as root (sourced by the two scripts below, with the pod UID as $1): finds the
# pod's processes, whose cgroup names the pod UID (cgroupfs spells it with dashes, systemd with
# underscores), and defines spool_frame, which prints every descriptor they hold into a
# dc-evidence-spool directory, as "<dev>:<inode> TAB <size> TAB <link target>", then "pids <n>".
# The link target is matched by directory name, not by the configured path: the kernel reports the
# mount's real path, which differs from DC_EVIDENCE_SPOOL_DIR wherever /var/run is a symlink to /run.
# One find per process selects the spool's descriptors, so a frame costs a few forks, not one per
# descriptor: the watch below takes one every 50 ms.
# shellcheck disable=SC2016 # expanded by the node's bash, not this one
evidence_spool_node_lib='alt="${1//-/_}"; pids=""
for cg in /proc/[0-9]*/cgroup; do
  grep -qe "pod$1" -e "pod$alt" "$cg" 2>/dev/null || continue
  pid="${cg#/proc/}"; pids="$pids ${pid%/cgroup}"
done
spool_frame() {
  n=0
  for pid in $pids; do
    [ -d "/proc/$pid/fd" ] || continue
    n=$((n + 1))
    for fd in $(find "/proc/$pid/fd" -mindepth 1 -maxdepth 1 -lname "*/dc-evidence-spool/*" 2>/dev/null); do
      target="$(readlink "$fd" 2>/dev/null)" || continue
      st="$(stat -L -c "%d:%i %s" "$fd" 2>/dev/null)" || continue
      printf "%s\t%s\t%s\n" "${st%% *}" "${st#* }" "$target"
    done
  done
  printf "pids %s\n" "$n"
}
'

# One frame, now.
evidence_spool_fds_script="${evidence_spool_node_lib}spool_frame"

# A frame every 50 ms, each stamped "at <epoch ms>", until the stop file ($2) exists on the node or
# $3 seconds pass. The 0.5 s sampler (memory, Postgres, spool) cannot see a download that stages,
# streams and closes its spool file between two of its samples; this can, from staging onwards.
# shellcheck disable=SC2016 # expanded by the node's bash, not this one
evidence_spool_watch_script="${evidence_spool_node_lib}"'end=$((SECONDS + $3))
while [ ! -e "$2" ] && [ "$SECONDS" -lt "$end" ]; do
  printf "at %s\n" "$(date +%s%3N)"
  spool_frame
  sleep 0.05
done'

# evidence_spool_frames [partial] reads frames ("at <ms>", descriptor lines, "pids <n>") and prints
# "<ms> TAB <bytes held by unlinked spool files>" for each, each inode once. Pure, so the selftest can
# feed it. It fails, rather than reading 0, on no complete frame, a frame whose pod had no process, or
# a line not the script's shape. With partial=1 a file still being written is read: an unfinished
# last frame, or a half-written last line, is left for the next read instead of failing.
evidence_spool_frames() {
  awk -F'\t' -v partial="${1:-0}" '
    { if (pend) bad = 1; pend = 0 }
    /^at [0-9]+$/ { if (open) bad = 1; open = 1; at = substr($0, 4); sum = 0; split("", held); next }
    /^pids [0-9]+$/ {
      if (!open || substr($0, 6) + 0 < 1) bad = 1; else { print at "\t" sum + 0; frames++ }
      open = 0; next
    }
    open && NF == 3 && $1 ~ /^[0-9]+:[0-9]+$/ && $2 ~ /^[0-9]+$/ {
      if ($3 ~ /\/dc-evidence-spool\/dc-bulk-evidence-[^\/]* \(deleted\)$/ && !($1 in held)) { held[$1] = 1; sum += $2 }
      next
    }
    { pend = 1 }
    END { if (bad || frames < 1 || (!partial && (pend || open))) exit 1 }'
}

# evidence_spool_sum reads ONE frame of evidence_spool_fds_script's output (no "at" line) and prints
# the bytes held by unlinked spool files. It fails, rather than reading 0, when no process of the pod
# was found or a line is not the script's shape: "nothing found" must never read as "empty".
evidence_spool_sum() {
  local out
  out="$({ echo 'at 0'; cat; } | evidence_spool_frames)" || return 1
  [[ "$out" == $'0\t'* && "$out" != *$'\n'* ]] || return 1
  echo "${out#*$'\t'}"
}

# evidence_spool_seen <spool-watch file> <samples.jsonl> succeeds once a positive spool reading is on
# record: a watch frame, or a sample the sampler took while the relay held the body. It proves STAGING
# happened. It does not prove the spool was held while the body was withheld: for that, ask
# evidence_spool_in_window.
evidence_spool_seen() {
  local frames script
  frames="$(evidence_spool_frames 1 <"$1" 2>/dev/null)" || frames=""
  awk -F'\t' '$2 > 0 {f = 1} END {exit !f}' <<<"$frames" && return 0
  jq -se 'any(.[]; .phase == "held" and .spoolBytes > 0)' "$2" >/dev/null 2>&1
}

# evidence_spool_in_window <spool-watch file> <samples.jsonl> <from ms> <to ms> prints the largest spool
# reading (bytes) taken inside [from, to] by the watch's complete frames or by a sample, 0 when none was
# positive, and fails when no reading at all fell inside the window: "no reading" must not read as an
# empty spool. Pure, so the selftest can feed it the recorded evidence. The rig REPORTS this for the hold
# and does not require it: on the recorded run the server had handed the whole body to socket buffers
# before the hold began (see evidence_overlap_verdict).
evidence_spool_in_window() {
  local frames readings
  [[ "$3" =~ ^[0-9]+$ && "$4" =~ ^[0-9]+$ ]] || return 2
  frames="$(evidence_spool_frames 1 <"$1" 2>/dev/null)" || frames=""
  readings="$(awk -F'\t' 'NF == 2 {print $1 "\t" $2}' <<<"$frames"
    jq -r 'select(.sampledAtMillis != null and .spoolBytes != null) | "\(.sampledAtMillis)\t\(.spoolBytes)"' "$2" 2>/dev/null)"
  awk -F'\t' -v from="$3" -v to="$4" \
    '$1 >= from && $1 <= to {n++; if ($2 + 0 > max) max = $2 + 0} END {if (!n) exit 1; print max + 0}' <<<"$readings"
}

# evidence_overlap_verdict <posted at request> <settled at request> <posted now> <settled now>
#   <staging seen 0|1> <export running 0|1> <seconds since the hold began> <window seconds>
# What "ok" claims, and no more: the download STAGED a spool (a positive reading at some time) and, with
# its body withheld by the relay, posting and settlement advanced past the counts taken when the hold
# began. It does NOT claim the spool still held bytes during the hold. The r2 qualification showed it
# cannot be claimed from here: the server copies the staged file into the socket and closes it, and the
# kernel and port-forward buffers between the server and the relay took all 4.6 MB before the response
# headers reached the relay (spool 0 from +659 ms, hold from +1352 ms), whatever the relay's own receive
# buffer. The spool inside the hold is reported by evidence_spool_in_window, never required.
# Prints "ok" once those hold, "wait" while the export is still held inside the window, and otherwise
# fails NAMING each condition that was not met, and whether the export had ended or the window passed.
# Pure, so the selftest feeds it.
evidence_overlap_verdict() {
  local a missing=() why
  for a in "$@"; do [[ "$a" =~ ^[0-9]+$ ]] || return 2; done
  (($# == 8)) || return 2
  (($3 > $1)) || missing+=("posting did not advance ($1 -> $3 lines posted)")
  (($4 > $2)) || missing+=("settlement did not advance ($2 -> $4 lines confirmed)")
  (($5 == 1)) || missing+=("no staged spool was ever seen")
  if ((${#missing[@]} == 0)); then
    echo ok
    return 0
  fi
  if (($6 == 1 && $7 < $8)); then
    echo wait
    return 0
  fi
  why="$(IFS=';'; printf '%s' "${missing[*]}")"
  why="${why//;/; }"
  if (($6 == 1)); then
    echo "within $8 s of the held transfer: $why"
  else
    echo "the export ended $7 s into the $8 s window: $why"
  fi
  return 1
}

evidence_sample() {
  local node="$1" uid="$2" phase="$3" memory spool db
  memory="$(kubectl --context "$kube_context" get --raw "/api/v1/nodes/$node/proxy/stats/summary" |
    jq -ce --arg uid "$uid" '.pods[] | select(.podRef.uid == $uid) | .memory |
      select(.usageBytes > 0) | {usageBytes, workingSetBytes, rssBytes, time}')" || return 1
  spool="$(evidence_spool_bytes "$node" "$uid")" || return 1
  db="$(bc_sql "SELECT json_build_object(
    'xact_commit', xact_commit, 'xact_rollback', xact_rollback, 'blks_read', blks_read, 'blks_hit', blks_hit,
    'tup_returned', tup_returned, 'tup_fetched', tup_fetched, 'tup_inserted', tup_inserted, 'tup_updated', tup_updated,
    'temp_bytes', temp_bytes, 'wal_lsn', pg_current_wal_lsn(), 'stats_reset', stats_reset,
    'active', (SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND state='active' AND pid<>pg_backend_pid()),
    'lock_waiters', (SELECT count(*) FROM pg_stat_activity WHERE datname=current_database() AND wait_event_type='Lock'))
    FROM pg_stat_database WHERE datname=current_database()")" || return 1
  jq -cn --arg phase "$phase" --argjson at "$(date -u +%s%3N)" --argjson memory "$memory" \
    --argjson spool "$spool" --argjson db "$db" \
    '{phase:$phase, sampledAtMillis:$at, memory:$memory, spoolBytes:$spool, postgres:$db}'
}

evidence_progress() {
  bc_sql "SELECT count(*) FILTER (WHERE o.token='$evidence_load' AND l.posting='POSTED'),
      count(*) FILTER (WHERE o.token='$evidence_main' AND l.settlement='CONFIRMED')
    FROM \"device-management\".fleet_operations o
    JOIN \"device-management\".fleet_operation_lines l ON l.tenant_id=o.tenant_id AND l.operation_id=o.id
    WHERE o.tenant_id='$bc_tenant' AND o.token IN ('$evidence_main','$evidence_load')"
}

evidence_cli() {
  SSL_CERT_FILE="$bc_dir/relay.crt" "$target_dcctl" "$@" --server "$evidence_server" --tls
}

evidence_export() {
  evidence_cli bulk-change evidence export "$1" --out "$2" -t "$bc_tenant" --email "$evidence_email" --password "$evidence_password"
}

evidence_bundle() {
  "$apiprobe" bulkchange evidence-bundle --file "$1" --trust "$bc_dir/trust.json" \
    --issuer "$evidence_issuer" --tenant "$bc_tenant" --change "$2" --targets "$3"
}

evidence_report() {
  DC_BC_NATS_PASSWORD="$bc_nats_pass" "$apiprobe" bulkchange report --nats "nats://127.0.0.1:$bc_port_nats" \
    --user "$bc_nats_user" ${bc_nats_tls[@]+"${bc_nats_tls[@]}"} --instance-id "$bc_instance_id" \
    --tenant "$bc_tenant" --rows "$1"
}

evidence_purged() {
  "$apiprobe" bulkchange evidence-purged "${bc_api[@]}" --url "$bc_new_url" --token "$1"
}

cmd_evidence_qualification() {
  local count=10000 load_count=1000 node uid pod selector ns admin_pw
  local p_export p_report p_sampler p_watch main_prefix rc posted settled posted_after settled_after deadline observation elapsed
  local watch_stop held_at running spool_seen verdict window=20 held_ms released_ms in_hold
  local evidence_main evidence_load evidence_load_prefix evidence_server evidence_email evidence_password evidence_issuer relay
  need kubectl
  need docker
  need jq
  need openssl
  resolve_baseline_tag
  [[ "$baseline_tag" == v1.13.0 ]] || fail "this qualification requires DC_BASELINE_TAG=v1.13.0"
  [[ -s "$receipt" ]] || fail "run 'up' and 'upgrade' first on the throwaway upgrade-rig instance"
  [[ "$api_scheme" == http ]] || fail "this phase expects the upgrade rig's loopback HTTP ingress"
  build_apiprobe
  [[ -x "$target_dcctl" ]] || build_target_dcctl

  umask 077
  mkdir -p "$work/evidence-qualification"
  bc_dir="$(mktemp -d "$work/evidence-qualification/run.XXXXXXXX")"
  say "EVIDENCE QUALIFICATION — artifacts in $bc_dir"
  trap 'rm -f "$bc_dir/relay.key"; bc_cleanup' EXIT
  bc_tenant="$(jq -er '.tenant | select(test("^[A-Za-z0-9_-]+$"))' "$receipt")"
  evidence_email="$(jq -er '.identity.email' "$receipt")"
  evidence_password="$(jq -er '.identity.password' "$receipt")"
  admin_pw="$(superuser_password)"
  bc_prefix="eq$(date -u +%y%m%d%H%M%S)-$$"
  evidence_main="$bc_prefix-main"
  evidence_load="$bc_prefix-load"
  evidence_load_prefix="load-$bc_prefix"
  bc_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$bc_pg" fleet_operation_lines)"
  bc_api=(--server "$api_server" --scheme "$api_scheme" --receipt "$receipt")
  ns="$(instance_namespace)"
  bc_old_copy
  selector="$(kubectl --context "$kube_context" -n "$ns" get "deployment/$bc_dm_deploy" -o json |
    jq -er '.spec.selector.matchLabels | to_entries | map(.key + "=" + .value) | join(",")')"
  kubectl --context "$kube_context" -n "$ns" get pods -l "$selector,!$oldpod_label" -o json |
    jq -e '[.items[] | select(.metadata.deletionTimestamp == null and
      any(.status.conditions[]?; .type == "Ready" and .status == "True"))][0] | select(. != null) |
      {pod:.metadata.name, uid:.metadata.uid, node:.spec.nodeName, images:[.status.containerStatuses[].imageID]}' >"$bc_dir/candidate.json"
  read -r pod uid node < <(jq -r '[.pod,.uid,.node] | @tsv' "$bc_dir/candidate.json") || fail "could not identify the candidate pod"
  kubectl --context "$kube_context" -n "$ns" get pods -l "$oldpod_label=$bc_copy" -o json |
    jq -e --arg tag "$baseline_tag" '{tag:$tag, pods:[.items[] |
      {pod:.metadata.name, images:[.status.containerStatuses[].imageID]}]}' >"$bc_dir/baseline.json"
  git -C "$repo_root" rev-parse HEAD >"$bc_dir/candidate-ref.txt"
  bc_new_url="http://127.0.0.1:$bc_port_new/graphql"
  bc_old_url="http://127.0.0.1:$bc_port_old/graphql"
  bc_forward "pod/$pod" "$bc_port_new" 8080 "$bc_dir/forward-new.log"
  bc_forward "deployment/$bc_copy" "$bc_port_old" 8080 "$bc_dir/forward-old.log"
  bc_nats_setup

  # A loopback-only TLS relay pins requests to each pod and injects a real short
  # transfer. Certificates and controls are unique to this run.
  relay="$bc_dir/relay"
  mkdir "$relay"
  openssl req -x509 -newkey rsa:2048 -nodes -days 1 -subj /CN=127.0.0.1 \
    -addext subjectAltName=IP:127.0.0.1 -keyout "$bc_dir/relay.key" -out "$bc_dir/relay.crt" >"$bc_dir/tls.log" 2>&1
  "$apiprobe" bulkchange evidence-relay --auth "$api_scheme://$api_server" \
    --candidate "${bc_new_url%/graphql}" --baseline "${bc_old_url%/graphql}" \
    --cert "$bc_dir/relay.crt" --key "$bc_dir/relay.key" --control "$relay" \
    >"$relay/address" 2>"$bc_dir/relay.log" &
  bc_pids+=("$!")
  evidence_wait_file "$relay/address"
  read -r evidence_server <"$relay/address"
  evidence_cli bulk-change evidence initialize --email superuser@devicechain.local --password "$admin_pw" >"$bc_dir/initialize.txt"
  evidence_cli bulk-change evidence trust --email superuser@devicechain.local --password "$admin_pw" \
    --out "$bc_dir/trust.json" >"$bc_dir/trust.txt"
  evidence_issuer="$(awk '/^Issuer / {print $2}' "$bc_dir/initialize.txt")"
  [[ -n "$evidence_issuer" && "$evidence_issuer" == "$(jq -er .issuerId "$bc_dir/trust.json")" ]] || fail "operator issuer and trust disagree"

  "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$bc_new_url" --out "$bc_dir/fleet.json" --count "$count" --prefix "$bc_prefix"
  "$apiprobe" bulkchange seed "${bc_api[@]}" --url "$bc_new_url" --out "$bc_dir/load.json" --count "$load_count" --prefix "$evidence_load_prefix"
  bc_answer before
  "$apiprobe" bulkchange start "${bc_api[@]}" --url "$bc_new_url" --bulk "$bc_dir/fleet.json" \
    --token "$evidence_main" --value "bulk-$evidence_main" --rate 50 >"$bc_dir/main-start.json"
  bc_wait "$evidence_main" dispatched 20m
  "$apiprobe" bulkchange status "${bc_api[@]}" --url "$bc_old_url" --token "$evidence_main" >"$bc_dir/baseline-status.json"
  jq -e --argjson count "$count" '.targetCount == $count and .dispatch == "DISPATCHED" and .evidence == "OPEN"' \
    "$bc_dir/baseline-status.json" >/dev/null || fail "the baseline pod did not see the dispatched operation"
  : >"$relay/baseline"
  rc=0
  evidence_export "$evidence_main" "$bc_dir/baseline.dcevidence" >"$bc_dir/baseline-export.log" 2>&1 || rc=$?
  [[ "$rc" -ne 0 && ! -e "$bc_dir/baseline.dcevidence" ]] &&
    grep -Eqi 'does not serve|unsupported' "$bc_dir/baseline-export.log" || fail "the baseline did not return the unsupported evidence result"
  rm -f "$relay/baseline"

  # Only a dispatched operation is exportable. Drive posting with the separate
  # fleet and supply reports for part of the exported fleet during capture.
  bc_sql "SELECT d.token || E'\t' || r.revision || E'\t' || r.digest
    FROM \"device-management\".fleet_operations o
    JOIN \"device-management\".fleet_operation_lines l ON l.operation_id=o.id AND l.tenant_id=o.tenant_id
    JOIN \"device-management\".devices d ON d.id=l.target_id AND d.tenant_id=o.tenant_id
    JOIN \"device-management\".device_configuration_revisions r ON r.device_id=d.id AND r.tenant_id=o.tenant_id AND r.revision=l.posted_revision
    WHERE o.tenant_id='$bc_tenant' AND o.token='$evidence_main' AND l.posting='POSTED'
    ORDER BY l.ordinal LIMIT 1000" >"$bc_dir/overlap-reports.tsv"
  [[ "$(wc -l <"$bc_dir/overlap-reports.tsv")" -eq 1000 ]] || fail "could not stage overlap reports"
  "$apiprobe" bulkchange start "${bc_api[@]}" --url "$bc_new_url" --bulk "$bc_dir/load.json" \
    --token "$evidence_load" --value "bulk-$evidence_load" --rate 10 >"$bc_dir/load-start.json"
  deadline=$((SECONDS + 60))
  while :; do
    observation="$(evidence_progress)" || fail "could not read posting and settlement progress"
    IFS='|' read -r posted settled <<<"$observation"
    ((posted > 0 && posted < load_count && settled == 0)) && break
    ((SECONDS < deadline)) || fail "load did not reach the overlap starting point"
    sleep 1
  done
  evidence_sample "$node" "$uid" before >"$bc_dir/samples.jsonl"
  (
    while [[ ! -e "$relay/stop-sampling" ]]; do
      phase=transfer
      [[ ! -s "$relay/held" ]] || phase=held
      [[ ! -s "$relay/released" ]] || phase=released
      evidence_sample "$node" "$uid" "$phase" || exit 1
      sleep 0.5
    done
  ) >>"$bc_dir/samples.jsonl" &
  p_sampler=$!
  bc_pids+=("$p_sampler")
  # The download stages its whole file before the first response byte, and on a 4.8 MB bundle the
  # forward's buffers take the rest before the relay's hold begins, after which device-management
  # closes the spool file. The watch reads the spool every 50 ms from before the request, so the
  # staging itself is on record. What this phase proves is staging, then a withheld body while posting
  # and settlement continue; the spool inside the hold is reported (overlap-spool-in-hold.txt), not judged.
  watch_stop="/tmp/dc-evidence-watch-stop-$bc_prefix"
  docker exec "$node" rm -f "$watch_stop"
  docker exec "$node" bash -c "$evidence_spool_watch_script" evidence-spool-watch "$uid" "$watch_stop" 180     >"$bc_dir/spool-watch.txt" 2>"$bc_dir/spool-watch.err" &
  p_watch=$!
  bc_pids+=("$p_watch")
  deadline=$((SECONDS + 40))
  until grep -q '^pids ' "$bc_dir/spool-watch.txt"; do
    kill -0 "$p_watch" 2>/dev/null || fail "the spool watch exited before its first frame (see spool-watch.err)"
    ((SECONDS < deadline)) || fail "the spool watch took no frame in 40 s"
    sleep 0.2
  done
  # The relay forwards the headers and a 64 KiB prefix, then holds the BODY until the hold file goes:
  # dcctl is reading the body, inside its download budget, never waiting on headers.
  : >"$relay/hold"
  elapsed="$(date -u +%s%3N)"
  evidence_export "$evidence_main" "$bc_dir/overlap.dcevidence" >"$bc_dir/overlap.log" 2>&1 &
  p_export=$!
  bc_pids+=("$p_export")
  evidence_wait_file "$relay/request"
  observation="$(evidence_progress)" || fail "could not read progress after the download request began"
  IFS='|' read -r posted settled <<<"$observation"
  printf '%s	%s	%s
' "$(date -u +%s%3N)" "$posted" "$settled" >"$bc_dir/overlap-progress.tsv"
  evidence_report "$bc_dir/overlap-reports.tsv" >"$bc_dir/overlap-reports.log" 2>&1 &
  p_report=$!
  bc_pids+=("$p_report")
  evidence_wait_file "$relay/held"
  held_at=$SECONDS
  # The counts the verdict compares with are the ones at the moment the body was withheld, not the
  # ones at the request: advancement before the hold is not advancement during it.
  observation="$(evidence_progress)" || fail "could not read progress when the hold began"
  IFS='|' read -r posted settled <<<"$observation"
  printf '%s	%s	%s
' "$(date -u +%s%3N)" "$posted" "$settled" >>"$bc_dir/overlap-progress.tsv"
  while :; do
    running=0
    kill -0 "$p_export" 2>/dev/null && running=1
    observation="$(evidence_progress)" || fail "could not read progress during export"
    IFS='|' read -r posted_after settled_after <<<"$observation"
    printf '%s	%s	%s
' "$(date -u +%s%3N)" "$posted_after" "$settled_after" >>"$bc_dir/overlap-progress.tsv"
    spool_seen=0
    evidence_spool_seen "$bc_dir/spool-watch.txt" "$bc_dir/samples.jsonl" && spool_seen=1
    verdict="$(evidence_overlap_verdict "$posted" "$settled" "$posted_after" "$settled_after"       "$spool_seen" "$running" "$((SECONDS - held_at))" "$window")" ||
      fail "the held export did not show a staged spool, then posting and settlement advancing with its body withheld — $verdict
(see overlap.log, overlap-progress.tsv, spool-watch.txt, samples.jsonl and relay/released)"
    [[ "$verdict" == ok ]] && break
    sleep 1
  done
  rm -f "$relay/hold"
  wait "$p_export" || fail "overlap download failed (see overlap.log)"
  printf '%s
' "$(( $(date -u +%s%3N) - elapsed ))" >"$bc_dir/overlap-elapsed-ms.txt"
  [[ "$(awk '{print $2}' "$relay/released")" == released ]] ||
    fail "the relay's hold ended as '$(cat "$relay/released")', not by the rig's release"
  docker exec "$node" touch "$watch_stop"
  wait "$p_watch" || fail "the spool watch failed (see spool-watch.err)"
  : >"$relay/stop-sampling"
  wait "$p_sampler" || fail "resource sampling failed"
  observation="$(evidence_spool_frames <"$bc_dir/spool-watch.txt")" ||
    fail "the spool watch's record is not a sequence of complete frames (see spool-watch.txt)"
  jq -Rc 'split("	") | {phase: "watch", sampledAtMillis: (.[0] | tonumber), spoolBytes: (.[1] | tonumber)}'     <<<"$observation" >>"$bc_dir/samples.jsonl"
  cp "$relay/request" "$bc_dir/overlap-request-ms.txt"
  cp "$relay/headers" "$bc_dir/overlap-headers-ms-and-bytes.txt"
  cp "$relay/held" "$bc_dir/overlap-held-ms-and-bytes.txt"
  cp "$relay/released" "$bc_dir/overlap-released-ms-and-reason.txt"
  read -r held_ms _ <"$relay/held"
  read -r released_ms _ <"$relay/released"
  rc=0
  in_hold="$(evidence_spool_in_window "$bc_dir/spool-watch.txt" "$bc_dir/samples.jsonl" "$held_ms" "$released_ms")" || rc=$?
  case "$rc" in
    0) echo "spool bytes inside the held window ($held_ms..$released_ms): up to $in_hold" ;;
    *) echo "no spool reading fell inside the held window ($held_ms..$released_ms)" ;;
  esac >"$bc_dir/overlap-spool-in-hold.txt"
  note "$(cat "$bc_dir/overlap-spool-in-hold.txt") (reported, not judged)"
  wait "$p_report" || fail "overlap reports failed (see overlap-reports.log)"
  evidence_bundle "$bc_dir/overlap.dcevidence" "$evidence_main" "$count" >"$bc_dir/overlap-verified.json"
  jq -e '.EvidenceState == "OPEN"' "$bc_dir/overlap-verified.json" >/dev/null || fail "overlap snapshot was not OPEN"
  # Negative controls on the real 10,000-target bundle: truncated framing, a flipped signature, the wrong
  # tenant, the wrong issuer and one target too many must each be refused for their own reason.
  "$apiprobe" bulkchange evidence-controls --file "$bc_dir/overlap.dcevidence" --trust "$bc_dir/trust.json" \
    --issuer "$evidence_issuer" --tenant "$bc_tenant" --change "$evidence_main" --targets "$count" \
    >"$bc_dir/bundle-controls.txt" || fail "a bundle judge control was not refused (see bundle-controls.txt)"
  [[ "$(grep -c '^control refused: ' "$bc_dir/bundle-controls.txt")" -eq 5 ]] ||
    fail "the bundle judge did not refuse all five controls"
  # The interruption and purge judges must refuse a clean outcome: an export that succeeded and replaced
  # its destination, and an OPEN operation's download. Exit 3 is the probe's mismatch verdict.
  rc=0
  "$apiprobe" bulkchange evidence-interrupted --exit 0 --before "$bc_dir/baseline-status.json" \
    --after "$bc_dir/overlap.dcevidence" >"$bc_dir/interrupted-control.log" 2>&1 || rc=$?
  [[ "$rc" -eq 3 ]] || fail "the interruption judge did not refuse a successful export (exit $rc, want 3)"
  rc=0
  evidence_purged "$evidence_main" >"$bc_dir/purged-control.log" 2>&1 || rc=$?
  [[ "$rc" -eq 3 ]] || fail "the purge judge did not refuse an OPEN operation's download (exit $rc, want 3)"
  evidence_sample "$node" "$uid" after >>"$bc_dir/samples.jsonl"
  jq -se 'any(.[]; (.phase == "held" or .phase == "watch") and .spoolBytes > 0) and .[-1].spoolBytes == 0'     "$bc_dir/samples.jsonl" >/dev/null || fail "spool samples did not observe both staging and cleanup"

  # Deliver a prefix of a real HTTP 200, keeping the advertised length. A login
  # or metadata error must never count as an interrupted download.
  printf 'existing destination for %s\n' "$evidence_main" >"$bc_dir/destination-before"
  cp "$bc_dir/destination-before" "$bc_dir/destination"
  : >"$relay/cut"
  rc=0
  evidence_export "$evidence_main" "$bc_dir/destination" >"$bc_dir/interrupted.log" 2>&1 || rc=$?
  rm -f "$relay/cut"
  [[ -s "$relay/cut-bytes" ]] || fail "the interruption did not forward a prefix of the real download"
  "$apiprobe" bulkchange evidence-interrupted --exit "$rc" --before "$bc_dir/destination-before" --after "$bc_dir/destination"
  grep -q 'incomplete evidence transfer' "$bc_dir/interrupted.log" || fail "dcctl failed for a reason other than the short transfer"
  [[ -z "$(find "$bc_dir" -maxdepth 1 -name '.dc-evidence-*' -print -quit)" ]] || fail "dcctl left a staged file after interruption"
  deadline=$((SECONDS + 15))
  while :; do
    observation="$(evidence_sample "$node" "$uid" after-cut)" || fail "could not sample the canceled export"
    printf '%s\n' "$observation" >>"$bc_dir/samples.jsonl"
    jq -e '.spoolBytes == 0' <<<"$observation" >/dev/null && break
    ((SECONDS < deadline)) || fail "the server retained spool bytes after interruption"
    sleep 1
  done

  bc_restart_copy
  bc_wait "$evidence_load" dispatched 10m
  bc_answer main
  bc_wait "$evidence_main" closed 15m
  "$apiprobe" bulkchange status "${bc_api[@]}" --url "$bc_new_url" --token "$evidence_main" >"$bc_dir/main-closed.json"
  jq -e --argjson count "$count" '.progress.posted == $count and .progress.confirmed == $count' \
    "$bc_dir/main-closed.json" >/dev/null || fail "the exported operation did not post and confirm all $count targets"
  # Reuse the report and settlement path for the second operation.
  main_prefix="$bc_prefix"
  bc_prefix="$evidence_load_prefix"
  bc_answer load
  bc_prefix="$main_prefix"
  bc_wait "$evidence_load" closed 10m
  evidence_export "$evidence_load" "$bc_dir/load-before-purge.dcevidence"
  evidence_bundle "$bc_dir/load-before-purge.dcevidence" "$evidence_load" "$load_count" >"$bc_dir/load-verified.json"

  # Plant a committed missing slot before any count or tombstone marker. The
  # authenticated download reaches the capture check which metadata cannot see.
  bc_hold_maintenance
  [[ "$(bc_sql "DELETE FROM \"device-management\".fleet_operation_lines l USING \"device-management\".fleet_operations o
    WHERE l.operation_id=o.id AND l.tenant_id=o.tenant_id AND o.tenant_id='$bc_tenant' AND o.token='$evidence_load'
      AND o.lines_purged_at IS NULL AND o.purged_line_count=0 AND l.ordinal=$load_count RETURNING 1")" == 1 ]] ||
    fail "could not plant exactly one missing slot before the purge marker"
  evidence_purged "$evidence_load" >"$bc_dir/pre-marker-refusal.txt"
  bc_release_hold "$bc_pg"

  # The admitted capture must survive the expiry boundary. New reads must
  # refuse before maintenance, and again once real maintenance leaves a tombstone.
  bc_hold_maintenance
  rm -f "$relay/headers" "$relay/held" "$relay/released"
  : >"$relay/hold"
  evidence_export "$evidence_main" "$bc_dir/pre-expiry.dcevidence" >"$bc_dir/pre-expiry.log" 2>&1 &
  p_export=$!
  bc_pids+=("$p_export")
  evidence_wait_file "$relay/held"
  [[ "$(bc_sql "UPDATE \"device-management\".fleet_operations SET closed_at=now()-interval '91 days'
    WHERE tenant_id='$bc_tenant' AND token='$evidence_main' AND evidence='CLOSED' AND lines_purged_at IS NULL RETURNING 1")" == 1 ]] ||
    fail "could not move the closed operation across its retention boundary"
  rm -f "$relay/hold"
  wait "$p_export" || fail "the in-flight pre-expiry download failed"
  [[ "$(awk '{print $2}' "$relay/released")" == released ]] ||
    fail "the pre-expiry hold ended as '$(cat "$relay/released")', not by the rig's release"
  evidence_bundle "$bc_dir/pre-expiry.dcevidence" "$evidence_main" "$count" >"$bc_dir/pre-expiry-verified.json"
  evidence_purged "$evidence_main" >"$bc_dir/expired-refusal.txt"
  bc_release_hold "$bc_pg"
  deadline=$((SECONDS + 600))
  until [[ "$(bc_sql "SELECT count(*) FROM \"device-management\".fleet_operations WHERE tenant_id='$bc_tenant'
    AND token='$evidence_main' AND lines_purged_at IS NOT NULL AND purged_line_count=$count")" == 1 ]]; do
    ((SECONDS < deadline)) || fail "retention did not leave a tombstone for all $count lines"
    sleep 5
  done
  evidence_purged "$evidence_main" >"$bc_dir/tombstone-refusal.txt"

  oldpod_cleanup "$bc_copy"
  kubectl --context "$kube_context" -n "$ns" wait --for=delete pod -l "$oldpod_label=$bc_copy" --timeout=120s
  "$target_dcctl" bulk-change evidence verify "$bc_dir/overlap.dcevidence" --trust "$bc_dir/trust.json" \
    --issuer "$evidence_issuer" --tenant "$bc_tenant" --change "$evidence_main" >"$bc_dir/dcctl-verified.txt"
  note "10,000-target evidence phase passed. Retain and review $bc_dir for release qualification."
}

# bc_trigger_control <count> <mode key>: the baseline pod, restarted with the marker forced onto its sessions,
# toggles the mode key on a hot set of devices while a second change posts to exactly those devices. At least
# one prior must then be wrong, or the before-image check above proves nothing about an unprotected writer.
bc_trigger_control() {
  local count="$1" mode_key="$2" token res accepted
  say "TRIGGER CONTROL — an unprotected $baseline_tag writer beside the engine must make a prior wrong"
  oldpod_cleanup "$bc_copy"
  kubectl --context "$kube_context" -n "$(instance_namespace)" wait --for=delete pod -l "$oldpod_label=$bc_copy" --timeout=120s >/dev/null 2>&1 || true
  bc_old_copy '[{"name":"PGOPTIONS","value":"-c devicechain.attr_protocol=1"}]'
  bc_forward "deployment/$bc_copy" "$((bc_port_old + 10))" 8080 "$bc_dir/forward-old-control.log"
  local hot_rate="${DC_BC_HOT_RATE:-5}" hot_workers="${DC_BC_HOT_WORKERS:-32}"
  [[ "$hot_rate" =~ ^[0-9]+$ && "$hot_rate" -ge 1 && "$hot_rate" -le 50 && "$hot_workers" =~ ^[0-9]+$ && "$hot_workers" -ge 1 ]] ||
    fail "DC_BC_HOT_RATE must be 1..50 and DC_BC_HOT_WORKERS at least 1"
  bc_tokens "$count" 5 0 "$((count / 2))" >"$bc_dir/hot-devices"
  token="$bc_prefix-h01"
  rm -f "$bc_dir/stop-hot"
  "$apiprobe" bulkchange oldwrite "${bc_api[@]}" --url "http://127.0.0.1:$((bc_port_old + 10))/graphql" --bulk "$bc_dir/bulk.json" \
    --mode-devices "$bc_dir/hot-devices" --expect any --toggle --workers "$hot_workers" \
    --stop-file "$bc_dir/stop-hot" --out "$bc_dir/oldwrite-hot.json" >"$bc_dir/oldwrite-hot.log" 2>&1 &
  local p_hot=$!
  bc_pids+=("$p_hot")
  sleep 10
  "$apiprobe" bulkchange start "${bc_api[@]}" --url "$bc_new_url" --bulk "$bc_dir/bulk.json" --devices-file "$bc_dir/hot-devices" \
    --token "$token" --value "h01-$token" --rate "$hot_rate" --settle-deadline 3600 >/dev/null ||
    fail "the trigger control's bulk change could not be started"
  bc_wait "$token" dispatched 20m
  : >"$bc_dir/stop-hot"
  wait "$p_hot" || fail "the unprotected writer failed: $(cat "$bc_dir/oldwrite-hot.log")"
  res="$(cat "$bc_dir/oldwrite-hot.json")"
  accepted="$(jq -r '.accepted' <<<"$res" | tr -d '\r')"
  [[ "$accepted" =~ ^[0-9]+$ && "$accepted" -ge 1 ]] ||
    fail "the control's setup failed: with the marker forced, the $baseline_tag pod's writes were still refused ($res), so it is not an unprotected writer"
  note "the $baseline_tag pod, marker forced, made $accepted unprotected write(s) on the change's devices"
  bc_sql "$(bc_priors_sql "$token")" >"$bc_dir/priors-$token.rows" || fail "could not export the control's lines"
  "$apiprobe" bulkchange priors --rows "$bc_dir/priors-$token.rows" --key "$mode_key" --expect wrong ||
    fail "THE TRIGGER CONTROL DID NOT FAIL: with an unprotected writer setting and unsetting the key during every post,
every recorded prior still matched. Either the race was never hit (a slower DC_BC_HOT_RATE or more
DC_BC_HOT_WORKERS makes it likelier; rerun the phase, it seeds afresh), or the before-image check cannot
see the hazard it exists for."
  note "control: with an unprotected writer, at least one recorded prior is WRONG ✓ (the before-image check can fail, and the guard is what holds it)"
}

# ---------------------------------------------------------------------------
# automation — the automation area is enabled on the upgraded instance while pods of
# the previous release still serve
# ---------------------------------------------------------------------------
#
# THE CLAIM: an instance upgraded WITHOUT the automation area can have it enabled while pods of the
# release it came from are still serving, and every party behaves: the area's migration finishes before
# its first serving pod exists, the old pods carry on, an old user-management that holds no credential for
# the area refuses it a token the documented way and the area says so instead of guessing, the area
# recovers by itself once an upgraded user-management is back, and a tenant purge run by the OLD
# user-management erases the tenant's intents and nothing else.
#
# "DURING THE ROLL" IS MODELLED, NOT ISSUED. `dcctl enable-area` refuses while the instance's services
# and the dcctl are on different releases, so the area cannot literally be enabled mid-upgrade. What an
# operator CAN reach is the state this stage builds: the upgrade is done, the area is enabled, and pods
# of the previous release are still there. Copies of the baseline's pods are started BEFORE the enable
# (so their pod spec is the one the upgrade wrote, with no credential for the area mounted), kept through
# it, and then made the only user-management for the isolation checks.
#
# THE D-STAGES, each judged by a plain function of evidence strings (au_j_*), each with a control that
# must turn that same function red on this instance:
#
#   D1   the migration Job completed before the first automation pod was created. Both times are read
#        from watches opened before the enable starts: Helm deletes the succeeded Job, so afterwards
#        there is nothing left to read. Controls: a completion time later than the pod's; no record.
#   D2a  baseline pods started before the enable have no credential mount for the area, and are the
#        same pods, unrestarted and Ready, after it. Controls: the upgraded user-management's own spec
#        (it has the mount); the upgraded user-management's pods (the enable rolls them).
#   D2b  a baseline IMAGE on the pod spec the enable wrote has the mount, starts, stays Ready, and
#        answers a mint with the status its own source predicts (au_baseline_mint_status). Controls: the
#        pre-enable spec (no mount); the pre-enable pod (it answers 503). `oldpods` is then run again
#        with the area on, planted-key control included.
#   D3   with ONLY the pre-enable baseline user-management serving: the Service routes to those pods
#        alone, the mint answers 503 (never 404, never 200), automation is restarted and stays started,
#        and automationInfo is refused DEPENDENCY_UNAVAILABLE. Controls: an upgraded pod (200); a path
#        nothing serves (404); the Service before the isolation; the answer before the isolation.
#   D4   the upgraded user-management is restored: automationInfo answers within 120 s, and a restored
#        pod counted an issued token for the area. Controls: both judged before the restore.
#   D5   a DRAFT whose target group does not exist is published three times from the same automation
#        pods: with the upgraded device-management serving it is answered TARGET_REJECTED with
#        device-management's own reason (the seam answered); with ONLY the pre-enable baseline
#        device-management serving (it does not serve the seam) it is refused DEPENDENCY_UNAVAILABLE;
#        and once the upgraded device-management is restored it is answered again, within 120 s, by
#        the same automation pods, unrestarted. Beside it, two drafts aimed at the target the seed
#        leaves publishable (apiprobe intentspec: the seeded dynamic group's version 1 and the key the
#        seeded profile declares): one at a type no member declares is refused DECLARED_TYPE_MISMATCH
#        before the isolation, which an EMPTY group would have published, so the target has members
#        that declare the key; one at the declared type is refused DEPENDENCY_UNAVAILABLE while
#        isolated and, once restored, PUBLISHED into SHADOW as version 1, writing exactly one
#        intent_versions row (read in SQL before and after). Controls: the Service before the
#        isolation; the answer before the isolation judged as the isolated one; the isolated answer
#        judged as the restored one; the TARGET_REJECTED answer judged as a publish, with its own
#        (zero) version rows; the publish judged with its row read before as after (no row written);
#        the publish judged as the mismatch. Every draft is retired at the end (au_cleanup retires
#        any left by a failure). It skips by name only on a tree without the publish seam
#        (services/automation/seamclient): there every publish is refused DEPENDENCY_UNAVAILABLE whoever
#        answers, so the isolation would pass without measuring anything.
#   D6   the area's role can log in and its mint Secret and both configuration Secrets are dcctl's; a
#        tenant holding intents is purged by the BASELINE user-management alone: its intent rows AND
#        their journal rows (intent_events, which carry the creator's name) are gone, another tenant's
#        intents, journal, versions and attribute rows are byte-identical, and no bulk change carries
#        an intent initiator. Controls: D6a judged before the purge; D6b a changed attribute row; D6c
#        the surviving tenant's intents deleted; D6d the purged tenant's intent headers deleted and its
#        journal left behind, which the intents alone would pass. D6b, D6c and D6d are planted in a
#        transaction that is read inside and rolled back, and the digest is read again afterwards.
#   D7   the automation pod's own broker probe counted a FRESH refusal: its refused count, read from the
#        same pod at the start and the end of a window, rose by at least one. A lifetime count of one
#        or more is not accepted. Controls: the start value read as the end; another pod read as the end.
#   D8   `ranwhat` judges the record this stage writes: every D-stage passed or skipped by name, only
#        D5 skipped, and every control of a passed stage red in the same run.
#
# 🔴 THE SKIPPABLE STAGE RUNS, NEVER SKIPS, ONCE THE TREE WIRES WHAT IT JUDGES. au_stage_gate reads the
# working tree, never a variable: when the seam client is there, D5 runs and is judged like any other
# stage, and `ranwhat` refuses a record that skipped it on such a tree. A check that has become possible
# is never reported as a named skip.
#
# 🔴 THE WHOLE STAGE SKIPS BY NAME UNLESS DC_EXPECT_AUTOMATION=1, and says so in the record. A typo in
# the variable is refused: it must not read as "not expected".
#
# WHAT THIS DOES NOT COVER, said plainly:
#   - the mixed state is copies of the baseline's Deployments beside the upgraded ones, as in the
#     attrlock and bulkchange phases, not a paused rollout;
#   - "automation obtained no token" is read from user-management's answer to the area's own
#     credential and from the area's refusal, not from inside the automation process;
#   - automation staying started, the 120 s bounds and the intent-initiator count have recorded
#     fixtures in the selftest and no defect planted on the instance;
#   - D5's publish goes through in the seed's tenant, whose target has ONE member: a version written
#     over a many-member target, an overlap between two live intents and the observed-devices quota
#     are the automation service's tests, not this stage's; the member is shown by the mismatch
#     refusal, not counted;
#   - whether a pod lost its role or its Secrets is the intent rig's subject, not this one's.
au_area="automation"
au_dir="$work/automation"
au_record="$work/automation-ran"
au_port_um=18469
au_port_mint=18470
au_recover_limit=120
au_pre_areas="$oldpod_areas device-management"
# Every D-stage a run must account for, passed or skipped by name. D8 is the record itself.
au_stage_list="D1 D2a D2b D3 D4 D5 D6 D7"
# The only stage that may skip, and only while the tree has not wired what it judges.
au_skippable="D5"
# The broker probe runs once a minute; the window allows two and a half of them.
au_probe_window=150
au_pids=()
au_names=()
# D5's intents that are not retired yet; au_cleanup retires what a failure leaves here.
au_open_intents=()
au_um_deploy=""
au_um_replicas=""
au_dm_deploy=""
au_dm_replicas=""
au_passed=""
au_reds=""
au_internal_port=""
au_pg=""

# Every judge. The selftest requires each to have a recorded pass and a recorded fail, and every
# function named au_j_* to be listed here.
AU_JUDGES=(
  au_j_migrated_first au_j_no_area_mount au_j_has_mount au_j_pods_kept au_j_routes_only au_j_http
  au_j_mint_refused au_j_info_unavailable au_j_info_healthy au_j_started au_j_within au_j_token_issued
  au_j_publish_unavailable au_j_publish_answered au_j_published au_j_publish_refused
  au_j_secret_stamped au_j_role_login au_j_purged au_j_survivors au_j_sentinel au_j_no_intent_initiator
  au_j_fresh_refusals au_j_ranwhat
)

# au_controls_of <D-stage> prints the controls that must have gone red for that stage's pass to count.
au_controls_of() {
  case "$1" in
  D1) echo "D1-late D1-norecord" ;;
  D2a) echo "D2a-mount D2a-rolled" ;;
  D2b) echo "D2b-nomount D2b-unmounted" ;;
  D3) echo "D3-new D3-404 D3-routes D3-healthy" ;;
  D4) echo "D4-early D4-notoken" ;;
  D5) echo "D5-routes D5-healthy D5-isolated D5-rejected D5-norow D5-mismatch" ;;
  D6) echo "D6a D6b D6c D6d D6-secret D6-role" ;;
  D7) echo "D7-nodelta D7-otherpod" ;;
  *) return 1 ;;
  esac
}

# au_control_judge <control> prints the judge that control must turn red.
au_control_judge() {
  case "$1" in
  D1-late | D1-norecord) echo au_j_migrated_first ;;
  D2a-mount) echo au_j_no_area_mount ;;
  D2a-rolled) echo au_j_pods_kept ;;
  D2b-nomount) echo au_j_has_mount ;;
  D2b-unmounted) echo au_j_http ;;
  D3-new | D3-404) echo au_j_mint_refused ;;
  D3-routes) echo au_j_routes_only ;;
  D3-healthy) echo au_j_info_unavailable ;;
  D4-early) echo au_j_info_healthy ;;
  D4-notoken) echo au_j_token_issued ;;
  D5-routes) echo au_j_routes_only ;;
  D5-healthy) echo au_j_publish_unavailable ;;
  D5-isolated) echo au_j_publish_answered ;;
  D5-rejected | D5-norow) echo au_j_published ;;
  D5-mismatch) echo au_j_publish_refused ;;
  D6a | D6d) echo au_j_purged ;;
  D6b) echo au_j_sentinel ;;
  D6c) echo au_j_survivors ;;
  D6-secret) echo au_j_secret_stamped ;;
  D6-role) echo au_j_role_login ;;
  D7-nodelta | D7-otherpod) echo au_j_fresh_refusals ;;
  *) return 1 ;;
  esac
}

# ---- the gates. Pure. ------------------------------------------------------

# au_expected <DC_EXPECT_AUTOMATION value> succeeds when this run must drive the stage, returns 1 when it
# is not expected, and 2 for anything but empty, 0 or 1: a typo must not read as "not expected".
au_expected() {
  case "${1:-}" in
  1) return 0 ;;
  "" | 0) return 1 ;;
  *) return 2 ;;
  esac
}

# au_stage_gate <D5> <source tree> prints `skip` while that tree has not wired what the stage judges (for
# D5, the publish seam client), and `run` once it has. Exit 2 when the tree cannot be read or the stage
# has no gate. A test file is not the thing.
au_stage_gate() {
  local stage="$1" src="$2" dir gate_hit=""
  dir="$src/backend/services/automation"
  [[ -d "$dir" ]] || { echo "no automation service at $src"; return 2; }
  case "$stage" in
  D5) gate_hit="$(find "$dir/seamclient" -maxdepth 1 -name '*.go' ! -name '*_test.go' 2>/dev/null | sed -n 1p)" || true ;;
  *) echo "no gate for stage '$stage'"; return 2 ;;
  esac
  if [[ -z "$gate_hit" ]]; then
    echo skip
  else
    echo run
  fi
}

# au_baseline_mint_status <baseline source tree> prints the HTTP status that baseline's user-management
# gives the area's own credential WHEN IT HAS THE CREDENTIAL MOUNTED, read from the baseline's own source:
# `none` when it does not serve the area-bound mint at all, 200 when its service ceiling knows automation,
# 403 when it serves the mint and its ceiling does not (the credential matches, and the ceiling then
# refuses a caller it has no entry for). Exit 2 when the tree cannot be read.
au_baseline_mint_status() {
  local auth="$1/backend/core/auth"
  [[ -d "$auth" ]] || { echo "no core/auth at $1" >&2; return 2; }
  grep -rqsF --include='*.go' --exclude='*_test.go' '"/auth/area-service-token"' "$auth" || { echo none; return 0; }
  [[ -f "$auth/service_ceiling.go" ]] || { echo "no service ceiling at $1" >&2; return 2; }
  local callers
  callers="$(awk '/^var serviceCallers = /{ on = 1 } on { print } on && /^}/{ exit }' "$auth/service_ceiling.go")"
  if grep -qE '^[[:space:]]*"automation":' <<<"$callers"; then
    echo 200
  else
    echo 403
  fi
}

# ---- reading the watches and the metrics. Pure: stdin in, one value out. ----

# au_job_completed reads a `kubectl get jobs --watch -o json` stream and prints the earliest completion
# time of a Job that reached Complete, or nothing. A stream cut off mid-object still yields what came
# before the cut.
au_job_completed() {
  { jq -r 'if .kind == "List" then .items[] else (.object // .) end
      | select(.kind == "Job")
      | select(any(.status.conditions[]?; .type == "Complete" and .status == "True"))
      | .status.completionTime // empty' 2>/dev/null || true; } | tr -d '\r' | sort | sed -n 1p
}

# au_first_pod reads a `kubectl get pods --watch -o json` stream and prints the earliest creation time
# of a pod that is not the migration Job's, or nothing.
au_first_pod() {
  { jq -r 'if .kind == "List" then .items[] else (.object // .) end
      | select(.kind == "Pod")
      | select((.metadata.labels["devicechain.io/component"] // "") != "area-migrate")
      | .metadata.creationTimestamp // empty' 2>/dev/null || true; } | tr -d '\r' | sort | sed -n 1p
}

# au_mint_issued <area> reads a /metrics page and prints the issued-token count for that area, summed
# over every series of area_mint_requests_total that carries both labels. No such series prints 0.
au_mint_issued() {
  awk -v a="area=\"$1\"" -v r='result="issued"' '
    /^#/ { next }
    index($1, "area_mint_requests_total{") && index($1, a) && index($1, r) { s += $NF }
    END { printf "%d", s }'
}

# au_probe_refused reads an automation pod's /metrics page and prints how many anonymous broker probes it
# counted as refused. It prints NOTHING when the page has no such series: a counter that is not there is
# not a count of zero.
au_probe_refused() {
  awk '/^#/ { next }
    index($1, "automation_broker_probe_total{") && index($1, "result=\"refused\"") { s += $NF; found = 1 }
    END { if (found) printf "%d", s }'
}

# au_record_field <name> <record tail> prints the comma list recorded under name= as words.
au_record_field() {
  tr ' ' '\n' <<<"$2" | sed -n "s/^$1=//p" | tr ',' ' '
}

# ---- THE JUDGES. Plain functions of plain evidence strings: no cluster, no kubectl. Each prints one line
# and returns 0 (green) or 1 (red). EMPTY evidence is never green: a judge that read nothing has measured
# nothing. None of them echoes a credential or a token. ---------------------------------------------

au_is_num() { [[ "${1:-}" =~ ^[0-9]+$ ]]; }
au_is_time() { [[ "${1:-}" =~ ^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$ ]]; }

# au_j_migrated_first <label> <Job completion time> <first pod creation time>: both were recorded, and
# the migration completed no later than the pod was created. Kubernetes stamps whole seconds and Helm
# creates the Deployment only after its hook returns, so the same second is accepted; a later one is not.
au_j_migrated_first() {
  au_is_time "${2:-}" || { echo "$1: no migration Job completion was recorded ('${2:-}'); the evidence must exist"; return 1; }
  au_is_time "${3:-}" || { echo "$1: no automation pod creation was recorded ('${3:-}')"; return 1; }
  [[ ! "$2" > "$3" ]] || { echo "$1: the migration completed at $2, AFTER the first pod was created at $3"; return 1; }
  echo "$1: migration complete $2, first pod created $3"
}

# au_j_no_area_mount <label> <volume names of the pod spec read, one per line>: the spec was read, and no
# volume is an area's mint credential (mint-<area>).
au_j_no_area_mount() {
  local found
  [[ -n "${2:-}" ]] || { echo "$1: the pod spec listed no volumes at all; it was not read"; return 1; }
  found="$(grep -E '^mint-' <<<"$2" | tr '\n' ' ' || true)"
  [[ -z "$found" ]] || { echo "$1: the spec mounts an area credential (${found% })"; return 1; }
  echo "$1: no area credential is mounted"
}

# au_j_has_mount <label> <volume names> <volume that must be there>
au_j_has_mount() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: the pod spec listed no volumes at all; it was not read"; return 1; }
  grep -qxF -- "$3" <<<"$2" || { echo "$1: the spec has no volume '$3'"; return 1; }
  echo "$1: the spec mounts '$3'"
}

# au_j_pods_kept <label> <before> <after>: the pods (one `<uid> <restarts> <True|False>` line each) are the
# same ones, none restarted, and every one is Ready now.
au_j_pods_kept() {
  local bad
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a pod reading is empty; nothing was measured"; return 1; }
  bad="$(grep -cvE '^[^ ]+ [0-9]+ True$' <<<"$3" || true)"
  [[ "$bad" == 0 ]] || { echo "$1: $bad pod(s) are not Ready"; return 1; }
  [[ "$(awk '{ print $1, $2 }' <<<"$2" | sort)" == "$(awk '{ print $1, $2 }' <<<"$3" | sort)" ]] ||
    { echo "$1: these are not the pods that were running before (replaced or restarted)"; return 1; }
  echo "$1: $(grep -c . <<<"$3") pod(s), the same ones, none restarted, all Ready"
}

# au_j_routes_only <label> <the Service's endpoint addresses> <the addresses it must route to>: the two
# sets are read and equal.
au_j_routes_only() {
  local eps want
  eps="$(tr ' ,' '\n' <<<"${2:-}" | { grep . || true; } | sort -u)"
  want="$(tr ' ,' '\n' <<<"${3:-}" | { grep . || true; } | sort -u)"
  [[ -n "$eps" && -n "$want" ]] || { echo "$1: an address list is empty; nothing was measured"; return 1; }
  [[ "$eps" == "$want" ]] ||
    { echo "$1: the Service routes to [$(tr '\n' ' ' <<<"$eps" | sed 's/ $//')], not only to [$(tr '\n' ' ' <<<"$want" | sed 's/ $//')]"; return 1; }
  echo "$1: the Service routes only to [$(tr '\n' ' ' <<<"$eps" | sed 's/ $//')]"
}

# au_j_http <label> <got> <want>: an HTTP status was exactly the wanted one. 000 is curl's "no answer".
au_j_http() {
  [[ "${2:-}" =~ ^[0-9]{3}$ && "${3:-}" =~ ^[0-9]{3}$ && "${2:-}" != 000 ]] ||
    { echo "$1: HTTP status '${2:-}' (wanted '${3:-}') is not a status; the probe did not answer"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: HTTP $2, wanted $3"; return 1; }
  echo "$1: HTTP $2"
}

# au_j_mint_refused <label> <HTTP status>: a user-management holding no credential for the area answered
# the area's mint 503. Nothing else is accepted, and the two answers that would be easy to wave through
# are named: 404 has no explanation on a baseline that serves the mint, and 200 is a token.
au_j_mint_refused() {
  case "${2:-}" in
  503) echo "$1: HTTP 503, what a user-management holding no credential for the area answers" ;;
  404)
    echo "$1: HTTP 404, which nothing explains: this baseline serves the mint and answers 503 without a credential"
    return 1
    ;;
  200)
    echo "$1: HTTP 200, a token was issued: this user-management holds the area's credential"
    return 1
    ;;
  *)
    if [[ "${2:-}" =~ ^[0-9]{3}$ && "${2:-}" != 000 ]]; then
      echo "$1: HTTP $2, wanted 503"
    else
      echo "$1: '${2:-}' is not an HTTP status; the probe did not answer"
    fi
    return 1
    ;;
  esac
}

# au_j_info_unavailable <label> <GraphQL response>: automationInfo was refused, and every error carries
# the code DEPENDENCY_UNAVAILABLE.
au_j_info_unavailable() {
  local codes
  [[ -n "${2:-}" ]] || { echo "$1: no answer to read"; return 1; }
  codes="$(jq -r 'if type == "object" then [(.errors // [])[] | .extensions.code // "none"] | unique | join(",") else error("not an object") end' <<<"$2" 2>/dev/null | tr -d '\r')" ||
    { echo "$1: the answer is not a GraphQL response"; return 1; }
  [[ -n "$codes" ]] || { echo "$1: automationInfo answered with no error: the tenant's standing was confirmed"; return 1; }
  [[ "$codes" == DEPENDENCY_UNAVAILABLE ]] || { echo "$1: refused with [$codes], wanted DEPENDENCY_UNAVAILABLE"; return 1; }
  echo "$1: refused DEPENDENCY_UNAVAILABLE"
}

# au_j_info_healthy <label> <GraphQL response>: automationInfo answered, with no error and a compiler build.
au_j_info_healthy() {
  local build
  [[ -n "${2:-}" ]] || { echo "$1: no answer to read"; return 1; }
  build="$(jq -er 'select(type == "object" and ((.errors // []) | length) == 0)
    | .data.automationInfo.compilerBuild | select(type == "string" and length > 0)' <<<"$2" 2>/dev/null | tr -d '\r')" ||
    { echo "$1: automationInfo did not answer (an error, or no compiler build)"; return 1; }
  echo "$1: automationInfo answers (compiler build $build)"
}

# au_j_publish_unavailable <label> <GraphQL response>: publishIntent was refused DEPENDENCY_UNAVAILABLE and
# nothing else, and published nothing.
au_j_publish_unavailable() {
  local codes
  [[ -n "${2:-}" ]] || { echo "$1: no answer to read"; return 1; }
  codes="$(jq -r 'if type != "object" then error("not an object")
      elif (.data.publishIntent // null) != null then "PUBLISHED"
      else [(.errors // [])[] | .extensions.code // "none"] | unique | join(",") end' <<<"$2" 2>/dev/null | tr -d '\r')" ||
    { echo "$1: the answer is not a GraphQL response"; return 1; }
  [[ "$codes" != PUBLISHED ]] || { echo "$1: the publish went through: device-management answered it"; return 1; }
  [[ -n "$codes" ]] || { echo "$1: publishIntent answered with no error and no intent"; return 1; }
  [[ "$codes" == DEPENDENCY_UNAVAILABLE ]] || { echo "$1: refused with [$codes], wanted DEPENDENCY_UNAVAILABLE"; return 1; }
  echo "$1: refused DEPENDENCY_UNAVAILABLE"
}

# au_j_publish_answered <label> <GraphQL response>: device-management's seam ANSWERED the publish: it went
# through, or it was refused TARGET_REJECTED carrying device-management's own reason for the target. Any
# other refusal, DEPENDENCY_UNAVAILABLE above all, is not an answer from device-management.
au_j_publish_answered() {
  local got
  [[ -n "${2:-}" ]] || { echo "$1: no answer to read"; return 1; }
  got="$(jq -r 'if type != "object" then error("not an object")
      elif ((.errors // []) | length) == 0 then
        (if (.data.publishIntent.token | type) == "string" then "PUBLISHED" else "EMPTY" end)
      else [.errors[] | "\(.extensions.code // "none"):\(.extensions.targetCode // "")"] | unique | join(",") end' <<<"$2" 2>/dev/null | tr -d '\r')" ||
    { echo "$1: the answer is not a GraphQL response"; return 1; }
  case "$got" in
  PUBLISHED) echo "$1: published: device-management answered every question the publish asked" ;;
  *,*)
    echo "$1: refused with [$got]: more than one answer"
    return 1
    ;;
  TARGET_REJECTED:?*) echo "$1: refused TARGET_REJECTED with device-management's own reason ${got#TARGET_REJECTED:}: the seam answered" ;;
  *)
    echo "$1: [$got] is not an answer from device-management (wanted a publish, or TARGET_REJECTED with its reason)"
    return 1
    ;;
  esac
}

# au_j_published <label> <GraphQL response> <intent token> <its version rows before> <its version rows
# after>: the publish WENT THROUGH: no error, the answer is that intent, in SHADOW at version 1, and the
# store agrees: the intent had no version row before and has exactly one after. An answer alone is not
# accepted, and neither is a row count alone.
au_j_published() {
  local got
  [[ -n "${3:-}" ]] || { echo "$1: no intent token to judge the answer against"; return 1; }
  [[ -n "${2:-}" ]] || { echo "$1: no answer to read"; return 1; }
  got="$(jq -r --arg t "$3" 'if type != "object" then error("not an object")
      elif ((.errors // []) | length) > 0 then "REFUSED:" + ([.errors[] | .extensions.code // "none"] | unique | join(","))
      elif (.data.publishIntent | type) != "object" then "EMPTY"
      elif .data.publishIntent.token != $t then "TOKEN:\(.data.publishIntent.token)"
      else "\(.data.publishIntent.lifecycle) \(.data.publishIntent.publishedVersion)" end' <<<"$2" 2>/dev/null | tr -d '\r')" ||
    { echo "$1: the answer is not a GraphQL response"; return 1; }
  case "$got" in
  "SHADOW 1") ;;
  REFUSED:*)
    echo "$1: refused [${got#REFUSED:}]: nothing was published"
    return 1
    ;;
  EMPTY)
    echo "$1: publishIntent answered with no error and no intent"
    return 1
    ;;
  TOKEN:*)
    echo "$1: the answer is about intent '${got#TOKEN:}', not $3"
    return 1
    ;;
  *)
    echo "$1: the intent answered '$got' (lifecycle, version), wanted SHADOW at version 1"
    return 1
    ;;
  esac
  au_is_num "${4:-}" && au_is_num "${5:-}" ||
    { echo "$1: a version row count is not a number (before '${4:-}', after '${5:-}'); the table was not read"; return 1; }
  ((${4} == 0)) || { echo "$1: the intent already held $4 version row(s) before this publish"; return 1; }
  ((${5} == 1)) || { echo "$1: the publish left $5 version row(s) where exactly 1 was wanted"; return 1; }
  echo "$1: published into SHADOW as version 1, and exactly one intent_versions row was written (0 -> 1)"
}

# au_j_publish_refused <label> <GraphQL response> <code>: publishIntent was refused with that code and
# nothing else, and published nothing.
au_j_publish_refused() {
  local got
  [[ -n "${3:-}" ]] || { echo "$1: no code to want"; return 1; }
  [[ -n "${2:-}" ]] || { echo "$1: no answer to read"; return 1; }
  got="$(jq -r 'if type != "object" then error("not an object")
      elif (.data.publishIntent // null) != null then "PUBLISHED"
      else [(.errors // [])[] | .extensions.code // "none"] | unique | join(",") end' <<<"$2" 2>/dev/null | tr -d '\r')" ||
    { echo "$1: the answer is not a GraphQL response"; return 1; }
  [[ "$got" != PUBLISHED ]] || { echo "$1: the publish went through, where $3 was wanted"; return 1; }
  [[ -n "$got" ]] || { echo "$1: publishIntent answered with no error and no intent"; return 1; }
  [[ "$got" == "$3" ]] || { echo "$1: refused with [$got], wanted $3"; return 1; }
  echo "$1: refused $3, and nothing was published"
}

# au_j_started <label> <pods> <pods with a running container> <restarts at start> <restarts at end>:
# there are pods, every one is running, and none restarted over the window.
au_j_started() {
  au_is_num "${2:-}" && au_is_num "${3:-}" && au_is_num "${4:-}" && au_is_num "${5:-}" ||
    { echo "$1: a pod reading is not a number ('${2:-}' '${3:-}' '${4:-}' '${5:-}')"; return 1; }
  ((${2} >= 1)) || { echo "$1: no pods exist"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: $3 of $2 pods are running"; return 1; }
  [[ "$4" == "$5" ]] || { echo "$1: the pods restarted (restart count $4 -> $5)"; return 1; }
  echo "$1: $3 of $2 pods running, no restart over the window"
}

# au_j_within <label> <seconds taken> <limit>
au_j_within() {
  au_is_num "${2:-}" && au_is_num "${3:-}" || { echo "$1: the time taken '${2:-}' or the limit '${3:-}' is not a number"; return 1; }
  ((${2} <= ${3})) || { echo "$1: took $2 s, more than the $3 s allowed"; return 1; }
  echo "$1: took $2 s (limit $3 s)"
}

# au_j_token_issued <label> <restored pods read> <issued tokens they counted>: at least one restored pod
# was read, and between them they issued the area a token. The pods did not exist before the restore, so
# their count is a fresh one.
au_j_token_issued() {
  au_is_num "${2:-}" && au_is_num "${3:-}" || { echo "$1: the reading is not a number (pods '${2:-}', issued '${3:-}')"; return 1; }
  ((${2} >= 1)) || { echo "$1: no restored user-management pod was read"; return 1; }
  ((${3} >= 1)) || { echo "$1: $2 restored pod(s) issued the area no token"; return 1; }
  echo "$1: $2 restored pod(s) issued the area $3 token(s)"
}

# au_j_secret_stamped <name> <exists 0|1> <component label> <area> <owner references>: present, and
# stamped the way dcctl stamps what it writes.
au_j_secret_stamped() {
  [[ "${2:-}" == 1 ]] || { echo "Secret $1: absent"; return 1; }
  [[ -n "${4:-}" && "${3:-}" == "${4:-}" ]] || { echo "Secret $1: component label '${3:-}' is not '${4:-}'"; return 1; }
  au_is_num "${5:-}" && ((${5} >= 1)) || { echo "Secret $1: no owner reference (not written by dcctl)"; return 1; }
  echo "Secret $1: present, component=$3, owned by the instance"
}

# au_j_role_login <role> <rolcanlogin as psql prints it: t, f, or nothing for no such role>
au_j_role_login() {
  case "${2:-}" in
  t) echo "role $1: exists and can log in" ;;
  f)
    echo "role $1: exists but cannot log in"
    return 1
    ;;
  *)
    echo "role $1: does not exist"
    return 1
    ;;
  esac
}

# au_j_purged <label> <the tenant's rows before the purge> <its rows now>: it held rows, and none is left.
au_j_purged() {
  au_is_num "${2:-}" && au_is_num "${3:-}" || { echo "$1: a row count is not a number (before '${2:-}', now '${3:-}')"; return 1; }
  ((${2} >= 1)) || { echo "$1: the tenant held no rows before the purge, so none left proves nothing"; return 1; }
  ((${3} == 0)) || { echo "$1: $3 of $2 row(s) remain"; return 1; }
  echo "$1: all $2 row(s) are gone"
}

# au_j_survivors <label> <rows before> <rows now> <digest before> <digest now>: the OTHER tenant held
# rows, still holds as many, and they are byte-identical.
au_j_survivors() {
  au_is_num "${2:-}" && au_is_num "${3:-}" || { echo "$1: a row count is not a number (before '${2:-}', now '${3:-}')"; return 1; }
  ((${2} >= 1)) || { echo "$1: the surviving tenant held no rows, so nothing could have been lost"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: $3 row(s) where $2 were"; return 1; }
  [[ "${4:-}" =~ ^[0-9a-f]{32,}$ && "${5:-}" =~ ^[0-9a-f]{32,}$ ]] || { echo "$1: a digest was not read"; return 1; }
  [[ "$4" == "$5" ]] || { echo "$1: the rows changed (digest ${4:0:12} -> ${5:0:12})"; return 1; }
  echo "$1: $3 row(s), byte-identical (digest ${5:0:12})"
}

# au_j_sentinel <label> <rows> <digest before> <digest now>: the rows of another area that the automation
# area's login must never touch exist and are byte-identical.
au_j_sentinel() {
  au_is_num "${2:-}" || { echo "$1: the row count '${2:-}' is not a number"; return 1; }
  ((${2} >= 1)) || { echo "$1: there is no sentinel row to compare"; return 1; }
  [[ "${3:-}" =~ ^[0-9a-f]{32}$ && "${4:-}" =~ ^[0-9a-f]{32}$ ]] || { echo "$1: a digest was not read"; return 1; }
  [[ "$3" == "$4" ]] || { echo "$1: the sentinel changed (digest ${3:0:12} -> ${4:0:12})"; return 1; }
  echo "$1: $2 sentinel row(s), byte-identical (digest ${4:0:12})"
}

# au_j_no_intent_initiator <label> <bulk changes whose initiator is an intent>
au_j_no_intent_initiator() {
  au_is_num "${2:-}" || { echo "$1: the count '${2:-}' is not a number; the table was not read"; return 1; }
  ((${2} == 0)) || { echo "$1: $2 bulk change(s) carry an intent initiator"; return 1; }
  echo "$1: no bulk change carries an intent initiator"
}

# au_j_fresh_refusals <label> <pod read at the start> <pod read at the end> <refused at the start>
# <refused at the end>: both readings are of the SAME pod, and its refused count rose by at least one
# inside the window. A count that was already there proves nothing about now.
au_j_fresh_refusals() {
  [[ -n "${2:-}" && -n "${3:-}" ]] || { echo "$1: a reading names no pod"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: the start was read from $2 and the end from $3: not the same pod"; return 1; }
  au_is_num "${4:-}" && au_is_num "${5:-}" ||
    { echo "$1: a refused count was not read (start '${4:-}', end '${5:-}'): the pod serves no such counter"; return 1; }
  ((${5} - ${4} >= 1)) || { echo "$1: the refused count moved by $((${5} - ${4})) in the window (from $4), wanted at least 1"; return 1; }
  echo "$1: $2 counted $((${5} - ${4})) fresh refusal(s) in the window (from $4 to $5)"
}

# au_j_ranwhat <expected 0|1> <the record> <this run's baseline tag> <the stages this tree lets skip>: D8.
# The record is one line, `skipped <tag> not-expected` or `ran <tag> passed=<D,..> skipped=<D,..>
# reds=<control,..>`. A run that was expected must have RUN; every D-stage must have passed or skipped by
# name; only a skippable stage whose gate says skip on this tree may skip; and every control of a passed
# stage must have gone red in the same run.
au_j_ranwhat() {
  local expected="${1:-}" record="${2:-}" tag="${3:-}" may_skip=" ${4:-} " verb rtag rest passed skipped reds s c bad=""
  [[ "$expected" == 0 || "$expected" == 1 ]] || { echo "automation: the expectation '$expected' is neither 0 nor 1"; return 1; }
  [[ -n "$record" && -n "$tag" ]] || { echo "automation: nothing was recorded: the stage neither ran nor skipped by name"; return 1; }
  read -r verb rtag rest <<<"$record" || true
  [[ "$rtag" == "$tag" ]] || { echo "automation: the record is for baseline '$rtag' and this run's is $tag: a marker from another session"; return 1; }
  case "$verb" in
  skipped)
    [[ "$rest" == not-expected ]] || { echo "automation: skipped for a reason this rig does not know ('$rest')"; return 1; }
    [[ "$expected" == 0 ]] || { echo "automation: SKIPPED, and DC_EXPECT_AUTOMATION=1 says it must run"; return 1; }
    echo "automation: skipped by name (not expected: DC_EXPECT_AUTOMATION is not 1)"
    return 0
    ;;
  ran) ;;
  *)
    echo "automation: the record '$record' is neither a run nor a named skip"
    return 1
    ;;
  esac
  passed=" $(au_record_field passed "$rest") "
  skipped=" $(au_record_field skipped "$rest") "
  reds=" $(au_record_field reds "$rest") "
  for s in $au_stage_list; do
    if [[ "$skipped" == *" $s "* ]]; then
      if [[ " $au_skippable " != *" $s "* ]]; then
        bad+="$s was skipped, and it is not a stage that may be; "
      elif [[ "$may_skip" != *" $s "* ]]; then
        bad+="$s was skipped, and this tree wires what it judges; "
      fi
      [[ "$passed" != *" $s "* ]] || bad+="$s is recorded as both passed and skipped; "
      continue
    fi
    if [[ "$passed" != *" $s "* ]]; then
      bad+="$s neither passed nor skipped by name; "
      continue
    fi
    for c in $(au_controls_of "$s"); do
      [[ "$reds" == *" $c "* ]] || bad+="$s: control $c never went red; "
    done
  done
  if [[ -n "$bad" ]]; then
    echo "automation: ${bad%; }"
    return 1
  fi
  echo "automation: ran against $tag; passed:$(sed 's/ $//' <<<"$passed"); skipped by name:$(sed 's/ $//' <<<"$skipped")"
}

# ---- the SQL the stage reads its verdicts from. Pure. ----------------------

au_intent_rows_sql() { printf "SELECT count(*) FROM %s.intents WHERE tenant_id = '%s'" "$au_area" "$1"; }
# The intents' journal: createIntent writes a CREATED event naming its creator beside every header.
au_intent_event_rows_sql() { printf "SELECT count(*) FROM %s.intent_events WHERE tenant_id = '%s'" "$au_area" "$1"; }
# One tenant's intents, their journal and their published versions, every column, as one digest.
au_intent_digest_sql() {
  printf "SELECT md5(coalesce((SELECT string_agg(i::text, '|' ORDER BY i::text) FROM %s.intents i WHERE i.tenant_id = '%s'), '')) || md5(coalesce((SELECT string_agg(e::text, '|' ORDER BY e::text) FROM %s.intent_events e WHERE e.tenant_id = '%s'), '')) || md5(coalesce((SELECT string_agg(v::text, '|' ORDER BY v::text) FROM %s.intent_versions v WHERE v.tenant_id = '%s'), ''))" \
    "$au_area" "$1" "$au_area" "$1" "$au_area" "$1"
}
# au_intent_version_rows_sql <tenant> <intent token>: how many published versions that one intent holds.
au_intent_version_rows_sql() {
  printf "SELECT count(*) FROM %s.intent_versions v JOIN %s.intents i ON i.id = v.intent_id AND i.tenant_id = v.tenant_id WHERE i.tenant_id = '%s' AND i.token = '%s'"     "$au_area" "$au_area" "$1" "$2"
}
au_sentinel_rows_sql() { printf "SELECT count(*) FROM \"device-management\".entity_attributes WHERE tenant_id = '%s'" "$1"; }
au_sentinel_digest_sql() {
  printf "SELECT md5(coalesce((SELECT string_agg(t::text, '|' ORDER BY t::text) FROM \"device-management\".entity_attributes t WHERE t.tenant_id = '%s'), ''))" "$1"
}
au_initiator_sql() { printf "SELECT count(*) FROM \"device-management\".fleet_operations WHERE initiator LIKE 'intent:%%'"; }
# au_planted_sql <statements> <read>: a defect planted in a transaction that is read inside and rolled back.
# Triggers and foreign keys are off for that transaction only, so the plant is not refused by a guard that
# has nothing to do with what the control is showing.
au_planted_sql() {
  printf "BEGIN; SET LOCAL session_replication_role = replica; %s; %s; ROLLBACK;" "$1" "$2"
}

# ---- everything below reads or changes the cluster. -------------------------

au_k() { kubectl --context "$kube_context" -n "$(instance_namespace)" "$@"; }

au_cleanup() {
  local pid token
  for pid in ${au_pids[@]+"${au_pids[@]}"}; do
    kill "$pid" >/dev/null 2>&1 || true
  done
  au_pids=()
  # D5's drafts, when a failure stopped the stage before it retired them, and FIRST, while whatever
  # serves at the moment of the failure still does: a retire asks nothing of device-management. A
  # published one is in SHADOW in the seed's tenant, where a later run would meet it as a live intent
  # on the same key and class.
  for token in ${au_open_intents[@]+"${au_open_intents[@]}"}; do
    [[ -s "$au_dir/auth.hdr" && "$(au_retire "$token")" == RETIRED ]] ||
      warn "could not retire the D5 intent $token in the seed's tenant; retire it by hand (retireIntent)"
  done
  au_open_intents=()
  rm -f "${au_dir:?}/cred.hdr" "${au_dir:?}/auth.hdr"
  if [[ ${#au_names[@]} -gt 0 ]]; then
    oldpod_cleanup "${au_names[@]}"
  fi
  au_names=()
  if [[ -n "$au_um_replicas" ]]; then
    au_k scale deployment "$au_um_deploy" --replicas "$au_um_replicas" >/dev/null 2>&1 ||
      warn "could not restore deployment $au_um_deploy to $au_um_replicas replica(s); do it by hand"
    au_um_replicas=""
  fi
  if [[ -n "$au_dm_replicas" ]]; then
    au_k scale deployment "$au_dm_deploy" --replicas "$au_dm_replicas" >/dev/null 2>&1 ||
      warn "could not restore deployment $au_dm_deploy to $au_dm_replicas replica(s); do it by hand"
    au_dm_replicas=""
  fi
  return 0
}

# au_green <D-stage> <judge> <args...>: the judge must be green, or the stage fails with what it said.
au_green() {
  local stage="$1" line
  shift
  line="$("$@")" || fail "AUTOMATION $stage FAILED — $line"
  note "$stage: $line ✓"
}

# au_red <control> <judge> <args...>: the SAME judge, over a planted defect, must be red. A green here
# means the judge's pass above measured nothing.
au_red() {
  local control="$1" line
  shift
  if line="$("$@")"; then
    fail "THE CONTROL $control DID NOT FAIL: $line
The judge read a planted defect as a pass, so its green in this run says nothing."
  fi
  [[ -n "$line" ]] || fail "the control $control went red without saying why"
  note "control $control: red, as designed — $line"
  au_reds+="${au_reds:+,}$control"
}

au_pass() { au_passed+="${au_passed:+,}$1"; }

# au_live_deploy <area> prints the area's own Deployment, never one of this rig's copies.
au_live_deploy() {
  au_k get deployments -l "devicechain.io/functional-area=$1,!$oldpod_label" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true
}

au_volumes() {
  au_k get deployment "$1" -o json | jq -r '.spec.template.spec.volumes[]?.name' | tr -d '\r'
}

# au_pods_ev <selector> prints one `<uid> <restarts> <True|False>` line per pod that is not terminating.
au_pods_ev() {
  au_k get pods -l "$1" -o json | jq -r '[.items[] | select(.metadata.deletionTimestamp == null)
    | "\(.metadata.uid) \([.status.containerStatuses[]?.restartCount] | add // 0) \(if any(.status.conditions[]?; .type == "Ready" and .status == "True") then "True" else "False" end)"]
    | sort | .[]' | tr -d '\r'
}

# au_run_ev <selector> prints `<pods> <pods with a running container> <restarts>`.
au_run_ev() {
  au_k get pods -l "$1" -o json | jq -r '[.items[] | select(.metadata.deletionTimestamp == null)] as $p
    | "\($p | length) \([$p[] | select(any(.status.containerStatuses[]?; .state.running != null))] | length) \([$p[].status.containerStatuses[]?.restartCount] | add // 0)"' | tr -d '\r'
}

au_pod_names() {
  au_k get pods -l "$1" -o json | jq -r '.items[] | select(.metadata.deletionTimestamp == null) | .metadata.name' | tr -d '\r'
}

au_pod_ips() {
  au_k get pods -l "$1" -o json | jq -r '[.items[] | select(.metadata.deletionTimestamp == null) | .status.podIP // empty] | sort | .[]' | tr -d '\r'
}

au_endpoint_ips() {
  au_k get endpointslices -l "kubernetes.io/service-name=$1" -o json |
    jq -r '[.items[].endpoints[]? | select(.conditions.ready != false) | .addresses[]] | unique | .[]' | tr -d '\r'
}

# au_secret_ev <name> prints `<exists 0|1>|<component label>|<owner references>`. Never a value.
au_secret_ev() {
  local j
  j="$(au_k get secret "$1" --ignore-not-found -o json)" || fail "could not read Secret $1"
  if [[ -z "$j" ]]; then
    echo "0||0"
    return 0
  fi
  jq -r '"1|\(.metadata.labels["app.kubernetes.io/component"] // "")|\(.metadata.ownerReferences // [] | length)"' <<<"$j" | tr -d '\r'
}

# au_psql <postgres pod> <database> <sql> prints everything psql printed for the batch.
au_psql() {
  kubectl --context "$kube_context" -n dc-system exec -i "$1" -- \
    psql -U postgres -d "$2" -v ON_ERROR_STOP=1 -Atq <<<"$3" | tr -d '\r'
}

# au_sql <sql> runs one batch against the platform database and prints its LAST line, which is where
# every batch here puts its answer.
au_sql() {
  local out
  out="$(au_psql "$au_pg" "$rdb_db" "$1")" || fail "psql failed: $1"
  sed -n '$p' <<<"$out"
}

# au_save_credential writes the area's own mint credential as a curl header file, mode 0600, removed by
# au_cleanup. It is read from the Secret dcctl wrote and is never printed.
au_save_credential() {
  (
    umask 077
    cred="$(au_k get secret "dci-$instance-mint-$au_area" -o jsonpath='{.data.credential}' | base64 -d | tr -d '\r\n')"
    [[ -n "$cred" ]] || exit 1
    printf 'X-DC-Area-Credential: %s\n' "$cred" >"$au_dir/cred.hdr"
  ) || fail "could not read the area's mint credential from Secret dci-$instance-mint-$au_area"
}

# au_mint_probe <user-management pod> [<path>] sends the area's credential to ONE pod's internal listener
# and prints only the HTTP status. The body, which is a bearer token when the answer is 200, is discarded.
au_mint_probe() {
  local pod="$1" path="${2:-/auth/area-service-token}" pid code i
  # kubectl itself, not au_k: a backgrounded function is a subshell, and killing it would orphan kubectl.
  kubectl --context "$kube_context" -n "$(instance_namespace)" port-forward "pod/$pod" "${au_port_mint}:${au_internal_port}" \
    >"$au_dir/mint-forward.log" 2>&1 &
  pid=$!
  for i in $(seq 1 30); do
    (exec 3<>"/dev/tcp/127.0.0.1/$au_port_mint") 2>/dev/null && break
    sleep 1
  done
  code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 20 -X POST -H @"$au_dir/cred.hdr" \
    -H 'Content-Type: application/json' -d '{"authorities":["device:read"]}' \
    "http://127.0.0.1:$au_port_mint$path" 2>/dev/null || true)"
  kill "$pid" >/dev/null 2>&1 || true
  wait "$pid" 2>/dev/null || true
  printf '%s' "$code"
}

# au_login signs in as the seed's tenant administrator (who holds every tenant authority, intent:read
# among them) and writes the access token as a curl header file, mode 0600. Neither the password nor a
# token is ever an argument or a line of output: they travel on stdin and in that file.
au_login() {
  local url resp ident tenant curl_tls=()
  [[ "$api_scheme" != https ]] || curl_tls=(-k)
  url="$api_scheme://$api_server/api/user-management/graphql"
  tenant="$(jq -r '.tenant' "$receipt" | tr -d '\r')"
  resp="$(jq -c '{query: "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}",
      variables: {e: .identity.email, p: .identity.password}}' "$receipt" |
    curl -s ${curl_tls[@]+"${curl_tls[@]}"} --max-time 30 -X POST "$url" -H 'Content-Type: application/json' --data-binary @- 2>/dev/null)" || resp=""
  ident="$(jq -r '.data.login.identityToken // empty' <<<"$resp" 2>/dev/null | tr -d '\r')" || ident=""
  [[ -n "$ident" ]] || return 1
  resp="$(jq -Rc --arg t "$tenant" '{query: "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}",
      variables: {i: ., t: $t}}' <<<"$ident" |
    curl -s ${curl_tls[@]+"${curl_tls[@]}"} --max-time 30 -X POST "$url" -H 'Content-Type: application/json' --data-binary @- 2>/dev/null)" || resp=""
  (
    umask 077
    jq -r '.data.selectTenant.accessToken // empty | "Authorization: Bearer " + .' <<<"$resp" 2>/dev/null | tr -d '\r' >"$au_dir/auth.hdr"
  ) || return 1
  [[ -s "$au_dir/auth.hdr" ]]
}

# au_gql reads one GraphQL request body on stdin, sends it to the automation area through the ingress as the
# signed-in administrator, and prints the response (which holds no credential), or nothing when there was none.
au_gql() {
  local curl_tls=()
  [[ "$api_scheme" != https ]] || curl_tls=(-k)
  curl -s ${curl_tls[@]+"${curl_tls[@]}"} --max-time 60 -X POST "$api_scheme://$api_server/api/$au_area/graphql" \
    -H @"$au_dir/auth.hdr" -H 'Content-Type: application/json' --data-binary @- 2>/dev/null | tr -d '\r' || true
}

# au_info asks the automation area for automationInfo and prints the GraphQL response.
au_info() {
  au_gql <<<'{"query":"{automationInfo{activationServed compilerBuild}}"}'
}

# au_publish_spec <group token> prints a valid intent spec (apiprobe's probe spec) aimed at that group.
au_publish_spec() {
  jq -cn --arg g "$1" '{target: {groupToken: $g, groupVersion: 1}, point: {configKey: "audrill-publish-key"},
    value: {valueType: "LONG", value: "40"}, class: "SCHEDULE", ceiling: {maxDevices: 10},
    reconcile: {minIntervalSeconds: 60, maxLinesPerReconcile: 500, maxActuationsPerDevicePerDay: 4, manualDwellSeconds: 3600}}'
}

# au_create_draft <token> <spec> creates a DRAFT intent and prints its draft digest, or nothing.
au_create_draft() {
  jq -cn --arg t "$1" --arg s "$2" '{query: "mutation($req:IntentCreateRequest!){createIntent(request:$req){token draftDigest}}",
      variables: {req: {token: $t, name: "upgrade drill publish probe", spec: $s}}}' | au_gql |
    jq -r '.data.createIntent.draftDigest // empty' 2>/dev/null | tr -d '\r' || true
}

# au_publish <token> <draft digest> asks the automation area to publish that draft and prints the response.
au_publish() {
  jq -cn --arg t "$1" --arg d "$2" '{query: "mutation($t:String!,$d:String!){publishIntent(token:$t,draftDigest:$d){token lifecycle publishedVersion}}",
      variables: {t: $t, d: $d}}' | au_gql
}

# au_retire <token> retires the intent and prints its lifecycle, or nothing.
au_retire() {
  jq -cn --arg t "$1" '{query: "mutation($t:String!){retireIntent(token:$t){lifecycle}}", variables: {t: $t}}' | au_gql |
    jq -r '.data.retireIntent.lifecycle // empty' 2>/dev/null | tr -d '\r' || true
}

# au_retire_d5 <token> retires one of D5's intents and forgets it, or fails the stage.
au_retire_d5() {
  local t kept=()
  [[ "$(au_retire "$1")" == RETIRED ]] || fail "could not retire the D5 intent $1, which is left in the seed's tenant"
  for t in ${au_open_intents[@]+"${au_open_intents[@]}"}; do
    [[ "$t" == "$1" ]] || kept+=("$t")
  done
  au_open_intents=(${kept[@]+"${kept[@]}"})
}

# au_seed_spec <publishable|mismatched> prints apiprobe's spec aimed at the target the seed left
# publishable. The rig never spells the seeded group or key itself: apiprobe owns them, and its own
# test holds the spec to the seed table.
au_seed_spec() {
  local out
  out="$("$apiprobe" intentspec "$1")" || fail "apiprobe could not print the $1 intent spec"
  jq -e '.target.groupToken | type == "string" and length > 0' <<<"$out" >/dev/null 2>&1 ||
    fail "apiprobe's $1 intent spec names no target group ('$out')"
  printf '%s' "$out"
}

# au_versions <tenant> <intent token> prints how many version rows that intent holds, read in SQL.
au_versions() {
  au_sql "$(au_intent_version_rows_sql "$1" "$2")"
}

# au_pod_metrics <pod> <its Deployment> prints that pod's /metrics page, read through the API server.
au_pod_metrics() {
  local ops
  ops="$(au_k get deployment "$2" -o json | jq -r '[.spec.template.spec.containers[0].ports[]? | select(.name == "ops")][0].containerPort // empty')" || ops=""
  [[ -n "$ops" ]] || fail "deployment $2 exposes no ops port to read metrics from"
  kubectl --context "$kube_context" get --raw "/api/v1/namespaces/$(instance_namespace)/pods/$1:$ops/proxy/metrics" ||
    fail "could not read the metrics of $1"
}

# au_issued_since <instant> prints `<pods read> <issued>` over the area's own user-management pods created
# at or after that instant: how many there are, and how many tokens they issued the automation area.
au_issued_since() {
  local since="$1" ops pod body n=0 total=0 v
  ops="$(au_k get deployment "$au_um_deploy" -o json | jq -r '[.spec.template.spec.containers[0].ports[]? | select(.name == "ops")][0].containerPort // empty')" || ops=""
  [[ -n "$ops" ]] || fail "user-management exposes no ops port to read its metrics from"
  for pod in $(au_k get pods -l "devicechain.io/functional-area=user-management,!$oldpod_label" -o json |
    jq -r --arg s "$since" '.items[] | select(.metadata.deletionTimestamp == null and .metadata.creationTimestamp >= $s and .status.phase == "Running") | .metadata.name' | tr -d '\r'); do
    body="$(kubectl --context "$kube_context" get --raw "/api/v1/namespaces/$(instance_namespace)/pods/$pod:$ops/proxy/metrics")" ||
      fail "could not read the metrics of $pod"
    v="$(au_mint_issued "$au_area" <<<"$body")"
    total=$((total + v))
    n=$((n + 1))
  done
  echo "$n $total"
}

# au_scale_um_to_zero leaves the baseline copies as the only user-management. Recorded BEFORE the scale,
# so a failure from here on restores it (au_cleanup).
au_scale_um_to_zero() {
  local left deadline live_sel="devicechain.io/functional-area=user-management,!$oldpod_label"
  au_um_replicas="$(au_k get deployment "$au_um_deploy" -o json | jq -r '.spec.replicas // 1')" || fail "could not read deployment $au_um_deploy"
  au_k scale deployment "$au_um_deploy" --replicas 0 >/dev/null || fail "could not scale $au_um_deploy to zero"
  deadline=$((SECONDS + 180))
  while :; do
    left="$(au_k get pods -l "$live_sel" -o name 2>/dev/null)" || left="unreadable"
    [[ -z "$left" || $SECONDS -ge $deadline ]] && break
    sleep 3
  done
  [[ -z "$left" ]] || fail "the upgraded user-management pods did not stop ($left), so who answers cannot be said"
}

# au_scale_dm_to_zero leaves the pre-enable baseline copy as the only device-management, as
# au_scale_um_to_zero does for user-management. Recorded BEFORE the scale, so a failure restores it.
au_scale_dm_to_zero() {
  local left deadline live_sel="devicechain.io/functional-area=device-management,!$oldpod_label"
  au_dm_replicas="$(au_k get deployment "$au_dm_deploy" -o json | jq -r '.spec.replicas // 1')" || fail "could not read deployment $au_dm_deploy"
  au_k scale deployment "$au_dm_deploy" --replicas 0 >/dev/null || fail "could not scale $au_dm_deploy to zero"
  deadline=$((SECONDS + 180))
  while :; do
    left="$(au_k get pods -l "$live_sel" -o name 2>/dev/null)" || left="unreadable"
    [[ -z "$left" || $SECONDS -ge $deadline ]] && break
    sleep 3
  done
  [[ -z "$left" ]] || fail "the upgraded device-management pods did not stop ($left), so who answers the seam cannot be said"
}

au_restore_dm() {
  local replicas="$au_dm_replicas"
  [[ -n "$replicas" ]] || return 0
  au_k scale deployment "$au_dm_deploy" --replicas "$replicas" >/dev/null || fail "could not scale $au_dm_deploy back to $replicas"
  au_dm_replicas=""
  au_k rollout status "deployment/$au_dm_deploy" --timeout=300s >/dev/null ||
    fail "device-management did not come back to $replicas replica(s)"
}

au_restore_um() {
  local replicas="$au_um_replicas"
  [[ -n "$replicas" ]] || return 0
  au_k scale deployment "$au_um_deploy" --replicas "$replicas" >/dev/null || fail "could not scale $au_um_deploy back to $replicas"
  au_um_replicas=""
  au_k rollout status "deployment/$au_um_deploy" --timeout=300s >/dev/null ||
    fail "user-management did not come back to $replicas replica(s)"
}

# au_copy <area> <copy name> creates a copy of the area's LIVE Deployment on the baseline's image and
# waits for it. The spec it copies is the one applied at that moment, which is the point of calling it
# once before the enable and once after.
au_copy() {
  local area="$1" name="$2" deploy json live image
  deploy="$(au_live_deploy "$area")"
  [[ -n "$deploy" ]] || fail "this instance runs no $area Deployment"
  json="$(au_k get deployment "$deploy" -o json)" || fail "could not read deployment $deploy"
  live="$(jq -r '.spec.template.spec.containers[0].image' <<<"$json")"
  image="$(oldpod_image "$live" "$baseline_tag")" || fail "cannot derive $baseline_tag's image of $area from '$live'"
  au_names+=("$name")
  oldpod_manifest "$json" "$name" "$image" | au_k apply -f - >/dev/null ||
    fail "could not create the $baseline_tag copy of $area ($image)"
  oldpod_wait "$name" 300 ||
    fail "A $baseline_tag POD OF $area DID NOT BECOME READY ($image, deployment $name).
Read its log with: kubectl --context $kube_context -n $(instance_namespace) logs deployment/$name"
}

# au_record_write <verb> <rest>
au_record_write() {
  printf '%s %s %s\n' "$1" "$baseline_tag" "$2" >"$au_record"
}

cmd_automation() {
  need kubectl
  need jq
  need curl
  resolve_baseline_tag
  local rc gate ns area copy names_pre=() pre_before pre_after um_live_before um_live_after mint_want
  local job_done pod_born now vols status info_before info_isolated info_after um_svc eps pre_ips
  local run_before run_after started elapsed restored issued ev name pg_role login
  local p_total p_run p_restarts s_exists s_comp s_owners
  local tenant_a tenant_b stamp admin_pw b_before b_now a_rows a_rows_now a_digest a_digest_now
  local au_deploy probe_pod probe_start probe_end other_pod
  local s_rows s_digest s_digest_now planted initiators deadline left pid skipped="" run_d5=0
  local dm_svc dm_pre_ips au_pods_before au_pods_after pub_token pub_digest pub_before pub_isolated pub_after
  local b_ev_before b_ev_now pub_elapsed
  local ok_token mis_token seed_tenant ok_spec mis_spec ok_digest mis_digest pub_mismatch ok_isolated pub_ok
  local ok_rows_before ok_rows_after pub_rows
  say "AUTOMATION — the automation area is enabled on the upgraded instance while $baseline_tag pods still serve"

  # 0. Is the stage expected of this run?
  mkdir -p "$work"
  rm -f "${au_record:?}"
  rc=0
  au_expected "${DC_EXPECT_AUTOMATION:-}" || rc=$?
  case "$rc" in
  0) ;;
  1)
    au_record_write skipped not-expected
    say "AUTOMATION — SKIPPED BY NAME: nothing expects this run to enable the automation area
(DC_EXPECT_AUTOMATION is not 1). The stage runs, and fails rather than skips, when it is."
    return 0
    ;;
  *) fail "DC_EXPECT_AUTOMATION is '${DC_EXPECT_AUTOMATION:-}'; it must be empty, 0 or 1" ;;
  esac

  # The stage that may skip, decided from the working tree and never from a variable.
  for name in $au_skippable; do
    rc=0
    gate="$(au_stage_gate "$name" "$repo_root")" || rc=$?
    case "$rc:$gate" in
    0:skip)
      skipped+="${skipped:+,}$name"
      note "$name SKIPS BY NAME: the publish seam is not wired in this tree, so every publish is refused whoever answers,
    and 'refused while only the $baseline_tag device-management serves' would pass without measuring anything"
      ;;
    0:run)
      run_d5=1
      note "$name RUNS: the publish seam client is wired in this tree (services/automation/seamclient)"
      ;;
    *) fail "could not tell whether $name is judgeable: $gate" ;;
    esac
  done

  [[ -s "$receipt" ]] || fail "$receipt is missing; run 'up' and 'upgrade' first"
  [[ -s "$ran_file" && "$(cat "$ran_file")" == "data $baseline_tag" ]] ||
    fail "the data drill has not upgraded this instance from $baseline_tag in this session; run 'upgrade' first"
  load_cluster_target
  [[ -x "$apiprobe" ]] || build_apiprobe
  [[ -x "$target_dcctl" ]] || build_target_dcctl
  mint_want="$(au_baseline_mint_status "$baseline_src")" || fail "cannot read how $baseline_tag's user-management answers the area's mint"
  [[ "$mint_want" != none ]] || fail "$baseline_tag's user-management does not serve the area-bound mint at all, so the 503 this
stage requires of it is not its answer. The stage is written for a baseline from v1.10 on (DC_BASELINE_TAG=v1.10.1)."
  ns="$(instance_namespace)"
  [[ -z "$(au_live_deploy "$au_area")" ]] ||
    fail "the automation area is already enabled on this instance, so the enable cannot be watched (D1) and no
pod can be said to predate it (D2a). Run the stage on an instance upgraded without the area."
  au_um_deploy="$(au_live_deploy user-management)"
  [[ -n "$au_um_deploy" ]] || fail "this instance runs no user-management Deployment"
  au_internal_port="$(au_k get deployment "$au_um_deploy" -o json |
    jq -r '[.spec.template.spec.containers[0].ports[]? | select(.name == "internal-auth")][0].containerPort // empty')" || au_internal_port=""
  [[ "$au_internal_port" =~ ^[0-9]+$ ]] || fail "user-management exposes no internal-auth port, so its mint cannot be asked"
  um_svc="$(au_k get services -l "devicechain.io/functional-area=user-management" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || um_svc=""
  [[ -n "$um_svc" ]] || fail "this instance has no user-management Service"
  au_dm_deploy="$(au_live_deploy device-management)"
  [[ -n "$au_dm_deploy" ]] || fail "this instance runs no device-management Deployment"
  dm_svc="$(au_k get services -l "devicechain.io/functional-area=device-management" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null)" || dm_svc=""
  [[ -n "$dm_svc" ]] || fail "this instance has no device-management Service"
  mkdir -p "$au_dir"
  chmod 700 "$au_dir"
  rm -f "${au_dir:?}"/*
  trap au_cleanup EXIT
  au_pg="$(pg_pod)"

  # 1. D2a, first half: baseline pods of every area, started BEFORE the enable.
  for area in $au_pre_areas; do
    if [[ ! -d "$baseline_src/backend/services/$area" ]]; then
      note "no pre-enable copy of $area: $baseline_tag does not ship it"
      continue
    fi
    if [[ -z "$(au_live_deploy "$area")" ]]; then
      note "no pre-enable copy of $area: this instance does not run it"
      continue
    fi
    copy="aupre-$area"
    au_copy "$area" "$copy"
    names_pre+=("$copy")
    vols="$(au_volumes "$copy")" || fail "could not read the pod spec of $copy"
    au_green D2a au_j_no_area_mount "$copy, started before the enable" "$vols"
  done
  [[ " ${names_pre[*]-} " == *" aupre-user-management "* && " ${names_pre[*]-} " == *" aupre-device-management "* ]] ||
    fail "the pre-enable copies do not include both user-management and device-management, which are the two this stage is about"
  pre_before=""
  for copy in "${names_pre[@]}"; do
    pre_before+="$(au_pods_ev "$oldpod_label=$copy")"$'\n'
  done
  pre_before="$(grep . <<<"$pre_before" || true)"
  um_live_before="$(au_pods_ev "devicechain.io/functional-area=user-management,!$oldpod_label")"

  # 2. D1: enable the area, with watches on its migration Job and its pods open from before the enable.
  # Helm deletes the succeeded Job, so its completion time is only ever in this stream.
  kubectl --context "$kube_context" -n "$ns" get jobs -l "devicechain.io/component=area-migrate,devicechain.io/area=$au_area" \
    --watch -o json >"$au_dir/jobs.watch" 2>/dev/null &
  au_pids+=("$!")
  kubectl --context "$kube_context" -n "$ns" get pods -l "devicechain.io/functional-area=$au_area" \
    --watch -o json >"$au_dir/pods.watch" 2>/dev/null &
  au_pids+=("$!")
  sleep 3
  say "dcctl enable-area → $au_area, beside ${#names_pre[@]} $baseline_tag pod(s)"
  "$target_dcctl" enable-area local "$instance" "$au_area" ${instance_target[@]+"${instance_target[@]}"} ||
    fail "dcctl enable-area $au_area FAILED on the upgraded instance (its output is above). This is a finding
about the release: an operator who upgraded without the area and then asked for it would see exactly this."
  sleep 2
  for pid in "${au_pids[@]}"; do
    kill "$pid" >/dev/null 2>&1 || true
    wait "$pid" 2>/dev/null || true
  done
  au_pids=()
  wait_for_every_api
  job_done="$(au_job_completed <"$au_dir/jobs.watch")"
  pod_born="$(au_first_pod <"$au_dir/pods.watch")"
  au_green D1 au_j_migrated_first "the $au_area migration" "$job_done" "$pod_born"
  now="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  au_red D1-late au_j_migrated_first "the $au_area migration, its completion read as now" "$now" "$pod_born"
  au_red D1-norecord au_j_migrated_first "the $au_area migration, from a watch that saw no Job" "$(au_job_completed </dev/null)" "$pod_born"
  au_pass D1

  # 3. D2a, second half: the pre-enable pods are the same pods, and Ready.
  pre_after=""
  for copy in "${names_pre[@]}"; do
    pre_after+="$(au_pods_ev "$oldpod_label=$copy")"$'\n'
  done
  pre_after="$(grep . <<<"$pre_after" || true)"
  au_green D2a au_j_pods_kept "the $baseline_tag pods started before the enable" "$pre_before" "$pre_after"
  um_live_after="$(au_pods_ev "devicechain.io/functional-area=user-management,!$oldpod_label")"
  au_red D2a-rolled au_j_pods_kept "the upgraded user-management pods, which the enable rolls" "$um_live_before" "$um_live_after"
  vols="$(au_volumes "$au_um_deploy")" || fail "could not read the pod spec of $au_um_deploy"
  au_red D2a-mount au_j_no_area_mount "the upgraded user-management, after the enable" "$vols"
  au_pass D2a

  # 4. D2b: the baseline IMAGE on the spec the enable wrote. This copy has the mount.
  au_save_credential
  au_copy user-management aupost-user-management
  vols="$(au_volumes aupost-user-management)" || fail "could not read the pod spec of aupost-user-management"
  au_green D2b au_j_has_mount "a $baseline_tag image on the spec the enable wrote" "$vols" "mint-$au_area"
  au_red D2b-nomount au_j_has_mount "the spec from before the enable" "$(au_volumes aupre-user-management)" "mint-$au_area"
  name="$(au_pod_names "$oldpod_label=aupost-user-management" | sed -n 1p)"
  [[ -n "$name" ]] || fail "the $baseline_tag user-management copy on the new spec has no pod"
  status="$(au_mint_probe "$name")"
  au_green D2b au_j_http "the mint, asked of a $baseline_tag pod that has the credential (its own source predicts $mint_want)" "$status" "$mint_want"
  name="$(au_pod_names "$oldpod_label=aupre-user-management" | sed -n 1p)"
  [[ -n "$name" ]] || fail "the pre-enable user-management copy has no pod"
  status="$(au_mint_probe "$name")"
  au_red D2b-unmounted au_j_http "the mint, asked of the pre-enable pod, which has no credential" "$status" "$mint_want"
  run_before="$(au_pods_ev "$oldpod_label=aupost-user-management")"
  cmd_oldpods
  run_after="$(au_pods_ev "$oldpod_label=aupost-user-management")"
  au_green D2b au_j_pods_kept "the $baseline_tag pod on the new spec, through the old-pod check" "$run_before" "$run_after"
  oldpod_cleanup aupost-user-management
  au_k wait --for=delete pod -l "$oldpod_label=aupost-user-management" --timeout=120s >/dev/null 2>&1 ||
    fail "the $baseline_tag user-management copy on the new spec did not terminate, so D3 would not face the pre-enable pods alone"
  au_pass D2b

  # 5. D3: only the pre-enable baseline user-management serves.
  au_login || fail "could not sign in as the seed's tenant administrator"
  # The ingress may still be admitting the new area's route.
  deadline=$((SECONDS + 180))
  while :; do
    info_before="$(au_info)"
    au_j_info_healthy probe "$info_before" >/dev/null && break
    [[ $SECONDS -lt $deadline ]] || break
    sleep 5
  done
  au_green D3 au_j_info_healthy "automationInfo before the isolation (the question can be answered)" "$info_before"
  name="$(au_pod_names "devicechain.io/functional-area=user-management,!$oldpod_label" | sed -n 1p)"
  [[ -n "$name" ]] || fail "no upgraded user-management pod is running for the control"
  status="$(au_mint_probe "$name")"
  au_red D3-new au_j_mint_refused "the mint, asked of an UPGRADED user-management pod" "$status"
  pre_ips="$(au_pod_ips "$oldpod_label=aupre-user-management")"
  eps="$(au_endpoint_ips "$um_svc")"
  au_red D3-routes au_j_routes_only "user-management, before the isolation" "$eps" "$pre_ips"
  au_scale_um_to_zero
  deadline=$((SECONDS + 120))
  while :; do
    eps="$(au_endpoint_ips "$um_svc")"
    [[ "$(sort -u <<<"$eps")" == "$(sort -u <<<"$pre_ips")" || $SECONDS -ge $deadline ]] && break
    sleep 3
  done
  au_green D3 au_j_routes_only "user-management, isolated" "$eps" "$pre_ips"
  au_green D3 au_j_no_area_mount "the only user-management left" "$(au_volumes aupre-user-management)"
  # A restart, so the area holds no token from before: the pods are deleted, not rolled, because a roll
  # keeps the old pod (and the token it holds) until a new one is Ready.
  au_k delete pod -l "devicechain.io/functional-area=$au_area,!$oldpod_label" --wait=true --timeout=120s >/dev/null ||
    fail "could not restart the automation pods"
  deadline=$((SECONDS + 180))
  while :; do
    run_before="$(au_run_ev "devicechain.io/functional-area=$au_area,!$oldpod_label")"
    read -r p_total p_run _ <<<"$run_before" || true
    [[ ("${p_total:-0}" -ge 1 && "$p_total" == "$p_run") || $SECONDS -ge $deadline ]] && break
    sleep 3
  done
  name="$(au_pod_names "$oldpod_label=aupre-user-management" | sed -n 1p)"
  status="$(au_mint_probe "$name")"
  au_green D3 au_j_mint_refused "the mint, asked of the $baseline_tag user-management with the area's own credential" "$status"
  status="$(au_mint_probe "$name" /auth/area-service-token-nothing-serves)"
  au_red D3-404 au_j_mint_refused "a path nothing serves" "$status"
  # The area waits for user-management before it refuses, so the first answer can take its whole budget.
  deadline=$((SECONDS + 120))
  while :; do
    info_isolated="$(au_info)"
    au_j_info_unavailable probe "$info_isolated" >/dev/null && break
    [[ $SECONDS -lt $deadline ]] || break
    sleep 5
  done
  au_green D3 au_j_info_unavailable "automationInfo, with only the $baseline_tag user-management serving" "$info_isolated"
  au_red D3-healthy au_j_info_unavailable "automationInfo as it answered before the isolation" "$info_before"
  sleep 30
  run_after="$(au_run_ev "devicechain.io/functional-area=$au_area,!$oldpod_label")"
  read -r p_total p_run p_restarts <<<"$run_after" || true
  au_green D3 au_j_started "automation, restarted with no token to be had" "${p_total:-}" "${p_run:-}" "$(awk '{ print $3 }' <<<"$run_before")" "${p_restarts:-}"
  au_pass D3

  # 6. D4: the upgraded user-management comes back, and the area recovers by itself.
  au_red D4-early au_j_info_healthy "automationInfo, judged before the restore" "$info_isolated"
  restored="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
  issued="$(au_issued_since "$restored")"
  au_red D4-notoken au_j_token_issued "the restored user-management, judged before the restore" "${issued% *}" "${issued#* }"
  au_restore_um
  started=$SECONDS
  info_after=""
  while :; do
    au_login && info_after="$(au_info)"
    au_j_info_healthy probe "$info_after" >/dev/null && break
    [[ $((SECONDS - started)) -lt $((au_recover_limit + 60)) ]] || break
    sleep 5
  done
  elapsed=$((SECONDS - started))
  au_green D4 au_j_info_healthy "automationInfo, with the upgraded user-management back" "$info_after"
  au_green D4 au_j_within "the area's recovery" "$elapsed" "$au_recover_limit"
  issued="$(au_issued_since "$restored")"
  au_green D4 au_j_token_issued "the restored user-management" "${issued% *}" "${issued#* }"
  au_pass D4

  # 7. D7: the automation pod's own broker probe counts a fresh refusal inside a window.
  au_deploy="$(au_live_deploy "$au_area")"
  [[ -n "$au_deploy" ]] || fail "the automation Deployment is gone"
  probe_pod="$(au_pod_names "devicechain.io/functional-area=$au_area,!$oldpod_label" | sed -n 1p)"
  [[ -n "$probe_pod" ]] || fail "no automation pod is running to read the broker probe from"
  probe_start="$(au_pod_metrics "$probe_pod" "$au_deploy" | au_probe_refused)"
  probe_end="$probe_start"
  deadline=$((SECONDS + au_probe_window))
  while :; do
    sleep 10
    probe_end="$(au_pod_metrics "$probe_pod" "$au_deploy" | au_probe_refused)"
    [[ ("$probe_end" =~ ^[0-9]+$ && "$probe_start" =~ ^[0-9]+$ && "$probe_end" -gt "$probe_start") || $SECONDS -ge $deadline ]] && break
  done
  au_green D7 au_j_fresh_refusals "the broker probe of $probe_pod" "$probe_pod" "$probe_pod" "$probe_start" "$probe_end"
  au_red D7-nodelta au_j_fresh_refusals "the broker probe, its start read as its end" "$probe_pod" "$probe_pod" "$probe_start" "$probe_start"
  other_pod="$(au_pod_names "devicechain.io/functional-area=user-management,!$oldpod_label" | sed -n 1p)"
  [[ -n "$other_pod" ]] || fail "no user-management pod is running for the D7 control"
  au_red D7-otherpod au_j_fresh_refusals "the broker probe, its end read from another pod" "$probe_pod" "$other_pod" "$probe_start" \
    "$(au_pod_metrics "$other_pod" "$au_um_deploy" | au_probe_refused)"
  au_pass D7

  # 8. D5: a publish asks device-management through the seam. A draft aimed at a group that does not
  # exist is answered TARGET_REJECTED by a device-management that serves the seam, and refused
  # DEPENDENCY_UNAVAILABLE by one that does not, which is what the pre-enable baseline copy is. Two more
  # drafts aim at the target the seed left publishable (apiprobe intentspec): one at a type its members
  # do not declare, which only a target WITH members refuses, and one that must go through once the
  # upgraded device-management is back, writing exactly one version row.
  if [[ "$run_d5" == 1 ]]; then
    pub_token="audrill-publish-$(date -u +%m%d%H%M%S)"
    ok_token="$pub_token-seeded"
    mis_token="$pub_token-mismatched"
    au_login || fail "could not sign in as the seed's tenant administrator"
    seed_tenant="$(jq -r '.tenant // empty' "$receipt" | tr -d '\r')"
    [[ -n "$seed_tenant" ]] || fail "$receipt names no tenant, so the D5 version rows cannot be read"
    rdb_db="$(rdb_database "$au_pg" fleet_operation_lines)"
    ok_spec="$(au_seed_spec publishable)"
    mis_spec="$(au_seed_spec mismatched)"
    [[ -n "$ok_spec" && -n "$mis_spec" ]] || fail "apiprobe printed no spec for the seed's publishable target"
    pub_digest="$(au_create_draft "$pub_token" "$(au_publish_spec "$pub_token-no-such-group")")"
    [[ -n "$pub_digest" ]] || fail "could not create the DRAFT intent $pub_token that D5 publishes"
    au_open_intents+=("$pub_token")
    ok_digest="$(au_create_draft "$ok_token" "$ok_spec")"
    [[ -n "$ok_digest" ]] || fail "could not create the DRAFT intent $ok_token aimed at the seed's publishable target"
    au_open_intents+=("$ok_token")
    mis_digest="$(au_create_draft "$mis_token" "$mis_spec")"
    [[ -n "$mis_digest" ]] || fail "could not create the DRAFT intent $mis_token aimed at the seed's target at an undeclared type"
    au_open_intents+=("$mis_token")
    pub_before="$(au_publish "$pub_token" "$pub_digest")"
    au_green D5 au_j_publish_answered "the publish, with the upgraded device-management serving" "$pub_before"
    # Published BEFORE the publishable draft, so no live intent on the same key and class exists to be
    # intersected with: the refusal is the declaration policy's alone.
    pub_mismatch="$(au_publish "$mis_token" "$mis_digest")"
    au_green D5 au_j_publish_refused "the seed's target at a type its members do not declare (an EMPTY group would publish it)" \
      "$pub_mismatch" DECLARED_TYPE_MISMATCH
    au_pods_before="$(au_pods_ev "devicechain.io/functional-area=$au_area,!$oldpod_label")"
    dm_pre_ips="$(au_pod_ips "$oldpod_label=aupre-device-management")"
    [[ -n "$dm_pre_ips" ]] || fail "the pre-enable device-management copy has no pod to serve the isolation"
    au_red D5-routes au_j_routes_only "device-management, before the isolation" "$(au_endpoint_ips "$dm_svc")" "$dm_pre_ips"
    au_scale_dm_to_zero
    deadline=$((SECONDS + 120))
    while :; do
      eps="$(au_endpoint_ips "$dm_svc")"
      [[ "$(sort -u <<<"$eps")" == "$(sort -u <<<"$dm_pre_ips")" || $SECONDS -ge $deadline ]] && break
      sleep 3
    done
    au_green D5 au_j_routes_only "device-management, isolated" "$eps" "$dm_pre_ips"
    # The seam's own client may hold a connection to an upgraded pod that is gone; the first answers
    # can take the whole request budget.
    deadline=$((SECONDS + 120))
    while :; do
      pub_isolated="$(au_publish "$pub_token" "$pub_digest")"
      au_j_publish_unavailable probe "$pub_isolated" >/dev/null && break
      [[ $SECONDS -lt $deadline ]] || break
      sleep 5
    done
    au_green D5 au_j_publish_unavailable "the publish, with only the $baseline_tag device-management serving" "$pub_isolated"
    au_red D5-healthy au_j_publish_unavailable "the publish as it was answered before the isolation" "$pub_before"
    au_red D5-isolated au_j_publish_answered "the publish, judged while only the $baseline_tag device-management serves" "$pub_isolated"
    ok_isolated="$(au_publish "$ok_token" "$ok_digest")"
    au_green D5 au_j_publish_unavailable "the publishable draft, with only the $baseline_tag device-management serving" "$ok_isolated"
    au_restore_dm
    started=$SECONDS
    while :; do
      pub_after="$(au_publish "$pub_token" "$pub_digest")"
      au_j_publish_answered probe "$pub_after" >/dev/null && break
      [[ $((SECONDS - started)) -lt $((au_recover_limit + 60)) ]] || break
      sleep 5
    done
    pub_elapsed=$((SECONDS - started))
    au_green D5 au_j_publish_answered "the publish, with the upgraded device-management back" "$pub_after"
    au_green D5 au_j_within "the publish's recovery" "$pub_elapsed" "$au_recover_limit"
    # The publishable draft, now. Its version rows are read before the first attempt (so a row the
    # isolated attempt wrote is caught) and after the last. A retry is only for DEPENDENCY_UNAVAILABLE,
    # which writes nothing, and a repeat of a publish that went through is idempotent and writes nothing.
    ok_rows_before="$(au_versions "$seed_tenant" "$ok_token")"
    au_is_num "$ok_rows_before" || fail "could not read the version rows of $ok_token ('$ok_rows_before')"
    deadline=$((SECONDS + 60))
    while :; do
      pub_ok="$(au_publish "$ok_token" "$ok_digest")"
      au_j_publish_refused probe "$pub_ok" DEPENDENCY_UNAVAILABLE >/dev/null || break
      [[ $SECONDS -lt $deadline ]] || break
      sleep 5
    done
    ok_rows_after="$(au_versions "$seed_tenant" "$ok_token")"
    au_is_num "$ok_rows_after" || fail "could not read the version rows of $ok_token ('$ok_rows_after')"
    au_green D5 au_j_published "the publishable draft, with the upgraded device-management back" \
      "$pub_ok" "$ok_token" "$ok_rows_before" "$ok_rows_after"
    pub_rows="$(au_versions "$seed_tenant" "$pub_token")"
    au_is_num "$pub_rows" || fail "could not read the version rows of $pub_token ('$pub_rows')"
    au_red D5-rejected au_j_published "the TARGET_REJECTED answer, judged as a publish with its own version rows" \
      "$pub_after" "$pub_token" "$pub_rows" "$pub_rows"
    au_red D5-norow au_j_published "the publish, its version rows read after it taken as before (no row written)" \
      "$pub_ok" "$ok_token" "$ok_rows_after" "$ok_rows_after"
    au_red D5-mismatch au_j_publish_refused "the publish, judged as the mismatch" "$pub_ok" DECLARED_TYPE_MISMATCH
    au_pods_after="$(au_pods_ev "devicechain.io/functional-area=$au_area,!$oldpod_label")"
    au_green D5 au_j_pods_kept "the automation pods, through the isolation and the restore (no restart recovered it)" \
      "$au_pods_before" "$au_pods_after"
    au_retire_d5 "$ok_token"
    au_retire_d5 "$mis_token"
    au_retire_d5 "$pub_token"
    au_pass D5
  fi

  # The pre-enable pods are still the same pods, through everything above; then all but user-management
  # go, which the purge needs.
  pre_after=""
  for copy in "${names_pre[@]}"; do
    pre_after+="$(au_pods_ev "$oldpod_label=$copy")"$'\n'
  done
  pre_after="$(grep . <<<"$pre_after" || true)"
  au_green D2a au_j_pods_kept "the $baseline_tag pods started before the enable, after the isolation and the restore" "$pre_before" "$pre_after"
  for copy in "${names_pre[@]}"; do
    [[ "$copy" == aupre-user-management ]] || oldpod_cleanup "$copy"
  done

  # 8. D6: what the enable left, and a purge run by the baseline user-management alone.
  for name in "dci-$instance-mint-$au_area" "dci-$instance-config-$au_area" "dci-$instance-config-$au_area-migrate"; do
    ev="$(au_secret_ev "$name")"
    IFS='|' read -r s_exists s_comp s_owners <<<"$ev" || true
    au_green D6 au_j_secret_stamped "$name" "${s_exists:-}" "${s_comp:-}" "$au_area" "${s_owners:-}"
  done
  name="dci-$instance-mint-zz-no-such-area"
  ev="$(au_secret_ev "$name")"
  IFS='|' read -r s_exists s_comp s_owners <<<"$ev" || true
  au_red D6-secret au_j_secret_stamped "$name" "${s_exists:-}" "${s_comp:-}" "$au_area" "${s_owners:-}"
  pg_role="${instance}_${au_area}"
  login="$(au_psql "$au_pg" postgres "SELECT rolcanlogin::text FROM pg_roles WHERE rolname = '$pg_role'" | sed 's/^true$/t/;s/^false$/f/')" ||
    fail "could not read the roles of the relational store"
  au_green D6 au_j_role_login "$pg_role" "$login"
  login="$(au_psql "$au_pg" postgres "SELECT rolcanlogin::text FROM pg_roles WHERE rolname = '${pg_role}_zz_no_such_role'" | sed 's/^true$/t/;s/^false$/f/')" ||
    fail "could not read the roles of the relational store"
  au_red D6-role au_j_role_login "${pg_role}_zz_no_such_role" "$login"

  rdb_db="$(rdb_database "$au_pg" fleet_operation_lines)"
  stamp="$(date -u +%m%d%H%M%S)"
  tenant_a="aukeep-$stamp"
  tenant_b="aupurge-$stamp"
  admin_pw="$(superuser_password)" || fail "could not settle the superuser password the baseline seeded (see above)"
  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" purgetenant seed --server "$api_server" --scheme "$api_scheme" \
    --tenant "$tenant_a" --keys 3 --intents 2 --out "$au_dir/tenant-a.json" ||
    fail "could not seed tenant $tenant_a (the one that must survive) with intents"
  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" purgetenant seed --server "$api_server" --scheme "$api_scheme" \
    --tenant "$tenant_b" --keys 1 --intents 2 --out "$au_dir/tenant-b.json" ||
    fail "could not seed tenant $tenant_b (the one to purge) with intents"
  b_before="$(au_sql "$(au_intent_rows_sql "$tenant_b")")"
  b_ev_before="$(au_sql "$(au_intent_event_rows_sql "$tenant_b")")"
  a_rows="$(au_sql "$(au_intent_rows_sql "$tenant_a")")"
  a_digest="$(au_sql "$(au_intent_digest_sql "$tenant_a")")"
  s_rows="$(au_sql "$(au_sentinel_rows_sql "$tenant_a")")"
  s_digest="$(au_sql "$(au_sentinel_digest_sql "$tenant_a")")"
  [[ "$b_before" == 2 && "$b_ev_before" =~ ^[0-9]+$ && "$b_ev_before" -ge 1 && "$a_rows" == 2 && "$s_rows" -ge 1 ]] ||
    fail "the seed did not write what the purge is judged on: $tenant_b holds '$b_before' intent(s) and '$b_ev_before' journal row(s), $tenant_a '$a_rows' intent(s), and $tenant_a '$s_rows' attribute row(s)"
  # D6a: the purge skipped. Judged before it happens, so the rows are all still there.
  au_red D6a au_j_purged "$tenant_b's intents, judged with no purge run" "$b_before" "$(au_sql "$(au_intent_rows_sql "$tenant_b")")"
  # D6d: a purge that erased the intent headers and left their journal behind. Planted and read in one
  # transaction, rolled back: the headers are gone (so the intents' own verdict would pass) and the
  # journal is not, so the journal's verdict must be red.
  planted="$(au_sql "$(au_planted_sql \
    "DELETE FROM $au_area.intents WHERE tenant_id = '$tenant_b'" \
    "SELECT ($(sed 's/^SELECT //' <<<"$(au_intent_rows_sql "$tenant_b")"))::text || ' ' || ($(sed 's/^SELECT //' <<<"$(au_intent_event_rows_sql "$tenant_b")"))::text")")"
  [[ "$planted" =~ ^0\ [0-9]+$ ]] || fail "the D6d control could not plant its headers-only delete ('$planted'); nothing is shown either way"
  au_red D6d au_j_purged "$tenant_b's intent journal, its headers deleted and its events left" "$b_ev_before" "${planted#* }"
  [[ "$(au_sql "$(au_intent_rows_sql "$tenant_b")")" == "$b_before" && "$(au_sql "$(au_intent_event_rows_sql "$tenant_b")")" == "$b_ev_before" ]] ||
    fail "THE D6d CONTROL LEFT ITS DEFECT BEHIND: $tenant_b's intents no longer read as they did before the plant"

  au_scale_um_to_zero
  kubectl --context "$kube_context" -n "$ns" port-forward deployment/aupre-user-management "${au_port_um}:8080" \
    >"$au_dir/um-forward.log" 2>&1 &
  au_pids+=("$!")
  attrguard_wait_port "$au_port_um" "$au_dir/um-forward.log"
  DC_ADMIN_PASSWORD="$admin_pw" "$apiprobe" purgetenant delete --server "$api_server" --scheme "$api_scheme" \
    --state "$au_dir/tenant-b.json" --user-url "http://127.0.0.1:$au_port_um" ||
    fail "the $baseline_tag user-management did not accept the delete of tenant $tenant_b"
  # The coordinator passes once a minute.
  deadline=$((SECONDS + 300))
  while :; do
    b_now="$(au_sql "$(au_intent_rows_sql "$tenant_b")")"
    b_ev_now="$(au_sql "$(au_intent_event_rows_sql "$tenant_b")")"
    [[ ("$b_now" == 0 && "$b_ev_now" == 0) || $SECONDS -ge $deadline ]] && break
    sleep 10
  done
  left="$(au_k get pods -l "devicechain.io/functional-area=user-management,!$oldpod_label" -o name 2>/dev/null)" || left="unreadable"
  [[ -z "$left" ]] || fail "an upgraded user-management pod came back during the purge ($left), so who erased the rows cannot be said"
  au_green D6 au_j_purged "$tenant_b's intents, purged by the $baseline_tag user-management alone" "$b_before" "$b_now"
  au_green D6 au_j_purged "$tenant_b's intent journal, purged by the $baseline_tag user-management alone" "$b_ev_before" "$b_ev_now"
  a_rows_now="$(au_sql "$(au_intent_rows_sql "$tenant_a")")"
  a_digest_now="$(au_sql "$(au_intent_digest_sql "$tenant_a")")"
  au_green D6 au_j_survivors "$tenant_a's intents" "$a_rows" "$a_rows_now" "$a_digest" "$a_digest_now"
  s_digest_now="$(au_sql "$(au_sentinel_digest_sql "$tenant_a")")"
  au_green D6 au_j_sentinel "$tenant_a's attribute rows in device-management" "$s_rows" "$s_digest" "$s_digest_now"
  initiators="$(au_sql "$(au_initiator_sql)")"
  au_green D6 au_j_no_intent_initiator "the instance's bulk changes" "$initiators"

  # D6b: the sentinel changed. Planted and read in one transaction, rolled back.
  planted="$(au_sql "$(au_planted_sql \
    "$(control_writer_sql device-management); UPDATE \"device-management\".entity_attributes SET value = value || '-changed' WHERE tenant_id = '$tenant_a'" \
    "$(au_sentinel_digest_sql "$tenant_a")")")"
  [[ "$planted" =~ ^[0-9a-f]{32}$ ]] || fail "the D6b control could not plant its change ('$planted'); nothing is shown either way"
  au_red D6b au_j_sentinel "$tenant_a's attribute rows, one changed" "$s_rows" "$s_digest" "$planted"
  # D6c: the surviving tenant's intents dropped.
  planted="$(au_sql "$(au_planted_sql \
    "DELETE FROM $au_area.intent_events WHERE tenant_id = '$tenant_a'; DELETE FROM $au_area.intents WHERE tenant_id = '$tenant_a'" \
    "SELECT (SELECT count(*) FROM $au_area.intents WHERE tenant_id = '$tenant_a')::text || ' ' || ($(sed 's/^SELECT //' <<<"$(au_intent_digest_sql "$tenant_a")"))")")"
  [[ "$planted" =~ ^[0-9]+\ [0-9a-f]{96}$ ]] || fail "the D6c control could not plant its delete ('$planted'); nothing is shown either way"
  au_red D6c au_j_survivors "$tenant_a's intents, dropped" "$a_rows" "${planted% *}" "$a_digest" "${planted#* }"
  # Both plants were rolled back: the digests read what they read before.
  [[ "$(au_sql "$(au_sentinel_digest_sql "$tenant_a")")" == "$s_digest" && "$(au_sql "$(au_intent_digest_sql "$tenant_a")")" == "$a_digest" ]] ||
    fail "A CONTROL LEFT ITS DEFECT BEHIND: $tenant_a's rows no longer read as they did before the D6b and D6c plants"
  au_pass D6

  au_cleanup
  trap - EXIT
  au_k rollout status "deployment/$au_um_deploy" --timeout=300s >/dev/null ||
    fail "user-management did not come back after the purge"
  au_record_write ran "passed=$au_passed skipped=$skipped reds=$au_reds"
  say "AUTOMATION HOLDS — the area was enabled beside $baseline_tag pods: migrated before it served, the old pods
carried on, an old user-management refused it a token with 503 and it said DEPENDENCY_UNAVAILABLE, it recovered in
${elapsed}s, its broker probe counted a fresh refusal, a publish at the seed's target went through on the upgraded
device-management and wrote one version (when D5 ran), and the old user-management's purge erased one tenant's intents
and their journal and nothing else. Every control went red. SKIPPED BY NAME: ${skipped:-nothing} (see above for why). 'ranwhat' judges
this record."
}

# cmd_automation_ranwhat is D8: the record the stage wrote is judged, and a run that was expected to
# enable the area and did not is refused. With no record and nothing expected it says so by name and
# passes nothing: there is no verdict to give.
cmd_automation_ranwhat() {
  resolve_baseline_tag
  local rc=0 expected=0 record="" line s gate may_skip=""
  au_expected "${DC_EXPECT_AUTOMATION:-}" || rc=$?
  case "$rc" in
  0) expected=1 ;;
  1) expected=0 ;;
  *) fail "DC_EXPECT_AUTOMATION is '${DC_EXPECT_AUTOMATION:-}'; it must be empty, 0 or 1" ;;
  esac
  [[ ! -s "$au_record" ]] || record="$(cat "$au_record")"
  if [[ -z "$record" && "$expected" == 0 ]]; then
    note "automation: the stage was not asked for in this session and nothing expects it (no record, DC_EXPECT_AUTOMATION is not 1)"
    return 0
  fi
  for s in $au_skippable; do
    rc=0
    gate="$(au_stage_gate "$s" "$repo_root")" || rc=$?
    case "$rc:$gate" in
    0:skip) may_skip+="${may_skip:+ }$s" ;;
    0:run) ;;
    *) fail "could not tell whether $s is judgeable: $gate" ;;
    esac
  done
  line="$(au_j_ranwhat "$expected" "$record" "$baseline_tag" "$may_skip")" || fail "THE AUTOMATION STAGE DID NOT DO WHAT THIS RUN EXPECTS — $line"
  say "DRILLED: $line"
}

# ---- the selftest of the stage: no cluster. ---------------------------------

au_st_pass_count=""
au_st_fail_count=""

# au_st_pass <name> <judge> <args...>: the judge must be GREEN on this recorded input.
au_st_pass() {
  local name="$1" fn="$2" out
  shift 2
  out="$("$fn" "$@")" || fail "SELF-TEST FAILED: $fn refused the recorded GOOD input '$name': $out"
  au_st_pass_count+=" $fn"
}

# au_st_fail <name> <judge> <args...>: the judge must be RED on this recorded input, and say why.
au_st_fail() {
  local name="$1" fn="$2" out
  shift 2
  if out="$("$fn" "$@")"; then
    fail "SELF-TEST FAILED: $fn accepted the recorded BAD input '$name': $out"
  fi
  [[ -n "$out" ]] || fail "SELF-TEST FAILED: $fn refused '$name' but said nothing about why"
  au_st_fail_count+=" $fn"
}

# selftest_automation covers every part of the automation stage that needs no cluster: the gates, the
# readers of the watch streams and the metrics page, every judge against a recorded pass and recorded
# fails, the bookkeeping that ties a control to its stage and its judge, and the SQL.
selftest_automation() {
  say "SELF-TEST: the automation stage"
  local d rc out j s c seen fns found
  d="$(mktemp -d)"
  au_st_pass_count=""
  au_st_fail_count=""

  # The expectation.
  au_expected 1 || fail "SELF-TEST FAILED: DC_EXPECT_AUTOMATION=1 was not an expectation"
  for out in "" 0; do
    rc=0; au_expected "$out" || rc=$?
    [[ "$rc" == 1 ]] || fail "SELF-TEST FAILED: DC_EXPECT_AUTOMATION='$out' did not read as not expected (rc=$rc)"
  done
  for out in yes true 2 " 1" 01; do
    rc=0; au_expected "$out" || rc=$?
    [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: DC_EXPECT_AUTOMATION='$out' was not refused (rc=$rc)"
  done
  note "the expectation: only DC_EXPECT_AUTOMATION=1 runs the stage, and a typo is refused ✓"

  # The stage gate, against planted trees and this one.
  mkdir -p "$d/bare/backend/services/automation" "$d/seam/backend/services/automation/seamclient" \
    "$d/seamtest/backend/services/automation/seamclient"
  printf 'package main\n' >"$d/bare/backend/services/automation/main.go"
  printf 'package seamclient\n' >"$d/seam/backend/services/automation/seamclient/client.go"
  printf 'package seamclient\n' >"$d/seamtest/backend/services/automation/seamclient/client_test.go"
  [[ "$(au_stage_gate D5 "$d/bare")" == skip ]] || fail "SELF-TEST FAILED: D5 did not skip on a tree with no seam client"
  rc=0; au_stage_gate D5 "$d/nothing" >/dev/null || rc=$?
  [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: D5 was gated on a tree that is not there (rc=$rc)"
  rc=0; out="$(au_stage_gate D5 "$d/seam")" || rc=$?
  [[ "$rc" == 0 && "$out" == run ]] || fail "SELF-TEST FAILED: D5 went on skipping on a tree with the seam client (rc=$rc: $out)"
  [[ "$(au_stage_gate D5 "$d/seamtest")" == skip ]] || fail "SELF-TEST FAILED: a seam client TEST file read as the seam client"
  for s in D6 D7; do
    rc=0; au_stage_gate "$s" "$d/bare" >/dev/null || rc=$?
    [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: $s, a stage that may not skip, was given a gate (rc=$rc)"
  done
  [[ "$au_skippable" == D5 ]] || fail "SELF-TEST FAILED: a stage other than D5 may skip, and only D5 has a gate"
  rc=0; out="$(au_stage_gate D5 "$repo_root")" || rc=$?
  [[ "$rc:$out" == 0:skip || "$rc:$out" == 0:run ]] || fail "SELF-TEST FAILED: this tree's D5 gate cannot be read (rc=$rc: $out)"
  # D7 does not skip, so the counter it reads must be the one this tree's automation service registers.
  grep -qF 'ms.NewCounterVec(brokerprobe.MetricName' "$repo_root/backend/services/automation/boundary.go" &&
    grep -qE 'MetricName[[:space:]]*=[[:space:]]*"broker_probe_total"' "$repo_root/backend/core/brokerprobe/watcher.go" &&
    grep -qE 'Refused Result = "refused"' "$repo_root/backend/core/brokerprobe/probe.go" ||
    fail "SELF-TEST FAILED: the automation service no longer registers broker_probe_total{result=\"refused\"}, which D7 reads"
  note "D5 skips only while the tree has no seam client, and runs once it has one; D7 reads the counter this tree registers ✓"

  # What a baseline's user-management answers the area's credential, from its own source.
  mkdir -p "$d/nomint/backend/core/auth" "$d/m403/backend/core/auth" "$d/m200/backend/core/auth"
  printf 'package auth\n' >"$d/nomint/backend/core/auth/a.go"
  printf 'package auth\n\nconst AreaServiceTokenPath = "/auth/area-service-token"\n' >"$d/m403/backend/core/auth/area.go"
  printf 'package auth\n\nvar serviceCallers = map[string][]Authority{\n\t"ai-inference": {TenantRead},\n}\n\nvar other = map[string]int{\n\t"automation": 1,\n}\n' >"$d/m403/backend/core/auth/service_ceiling.go"
  cp "$d/m403/backend/core/auth/area.go" "$d/m200/backend/core/auth/area.go"
  printf 'package auth\n\nvar serviceCallers = map[string][]Authority{\n\t"ai-inference": {TenantRead},\n\t"automation":   {DeviceRead, TenantRead},\n}\n' >"$d/m200/backend/core/auth/service_ceiling.go"
  [[ "$(au_baseline_mint_status "$d/nomint")" == none ]] || fail "SELF-TEST FAILED: a baseline with no area-bound mint was given a status"
  [[ "$(au_baseline_mint_status "$d/m403")" == 403 ]] || fail "SELF-TEST FAILED: a baseline whose ceiling does not know automation did not read 403"
  [[ "$(au_baseline_mint_status "$d/m200")" == 200 ]] || fail "SELF-TEST FAILED: a baseline whose ceiling knows automation did not read 200"
  rc=0; au_baseline_mint_status "$d/nothing" >/dev/null 2>&1 || rc=$?
  [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: a missing tree was given a mint status (rc=$rc)"
  [[ "$(au_baseline_mint_status "$repo_root")" == 200 ]] || fail "SELF-TEST FAILED: this tree's user-management does not read as issuing the automation area a token"
  note "what a baseline answers the area's credential is read from its own mint and its own ceiling ✓"

  # The watch readers.
  local jobs pods
  jobs='{"kind":"Job","metadata":{"name":"m"},"status":{"active":1}}
{"kind":"Job","metadata":{"name":"m"},"status":{"completionTime":"2026-11-30T10:00:07Z","conditions":[{"type":"Complete","status":"True"}]}}
{"kind":"Job","metadata":{"name":"m"},"status":{"completionTime":"2026-11-30T10:00:07Z","conditions":[{"type":"Complete","status":"True"}]},"x":"deleted"}'
  [[ "$(au_job_completed <<<"$jobs")" == 2026-11-30T10:00:07Z ]] || fail "SELF-TEST FAILED: the Job's completion time was not read from the watch"
  [[ "$(au_job_completed <<<'{"type":"MODIFIED","object":{"kind":"Job","status":{"completionTime":"2026-11-30T10:00:09Z","conditions":[{"type":"Complete","status":"True"}]}}}')" == 2026-11-30T10:00:09Z ]] ||
    fail "SELF-TEST FAILED: a watch-event envelope was not read"
  [[ -z "$(au_job_completed <<<'{"kind":"Job","status":{"failed":1,"conditions":[{"type":"Failed","status":"True"}]}}')" ]] ||
    fail "SELF-TEST FAILED: a FAILED Job was read as completed"
  [[ -z "$(au_job_completed <<<'{"kind":"Job","status":{"completionTime":"2026-11-30T10:00:07Z","conditions":[{"type":"Complete","status":"False"}]}}')" ]] ||
    fail "SELF-TEST FAILED: a Job whose Complete condition is False was read as completed"
  [[ -z "$(au_job_completed </dev/null)" ]] || fail "SELF-TEST FAILED: an empty watch gave a completion time"
  [[ "$(au_job_completed <<<"$jobs"$'\n''{"kind":"Job","status":{"compl')" == 2026-11-30T10:00:07Z ]] ||
    fail "SELF-TEST FAILED: a watch cut off mid-object lost what came before the cut"
  pods='{"kind":"Pod","metadata":{"name":"automation-migrate-x","creationTimestamp":"2026-11-30T10:00:01Z","labels":{"devicechain.io/component":"area-migrate"}}}
{"kind":"Pod","metadata":{"name":"automation-b","creationTimestamp":"2026-11-30T10:00:12Z","labels":{}}}
{"kind":"Pod","metadata":{"name":"automation-a","creationTimestamp":"2026-11-30T10:00:09Z"}}'
  [[ "$(au_first_pod <<<"$pods")" == 2026-11-30T10:00:09Z ]] || fail "SELF-TEST FAILED: the first serving pod is not the earliest pod that is not the migration's"
  [[ -z "$(au_first_pod </dev/null)" ]] || fail "SELF-TEST FAILED: an empty watch gave a pod"
  note "the Job's completion and the first serving pod are read from the watches, never from the migration's own pod ✓"

  # The metrics reader.
  local metrics
  metrics='# HELP devicechain_user_management_area_mint_requests_total x
devicechain_user_management_area_mint_requests_total{area="automation",result="issued"} 3
devicechain_user_management_area_mint_requests_total{area="automation",result="bad_credential"} 9
devicechain_user_management_area_mint_requests_total{area="other",result="issued"} 5
devicechain_other_requests_total{area="automation",result="issued"} 7'
  [[ "$(au_mint_issued automation <<<"$metrics")" == 3 ]] || fail "SELF-TEST FAILED: the issued count is not the area's own issued series ($(au_mint_issued automation <<<"$metrics"))"
  [[ "$(au_mint_issued automation <<<'# nothing')" == 0 ]] || fail "SELF-TEST FAILED: a page with no series did not read 0"
  metrics='# HELP devicechain_automation_broker_probe_total x
devicechain_automation_broker_probe_total{result="refused"} 4
devicechain_automation_broker_probe_total{result="open"} 1
devicechain_other_broker_probe_total{result="refused"} 9'
  [[ "$(au_probe_refused <<<"$metrics")" == 4 ]] || fail "SELF-TEST FAILED: the refused count is not the automation probe's refused series ($(au_probe_refused <<<"$metrics"))"
  [[ -z "$(au_probe_refused <<<'devicechain_automation_broker_probe_total{result="open"} 1')" ]] ||
    fail "SELF-TEST FAILED: a page with no refused series read as a count"
  [[ -z "$(au_probe_refused <<<'devicechain_user_management_area_mint_requests_total{area="automation",result="issued"} 3')" ]] ||
    fail "SELF-TEST FAILED: another service's page read as a refused count"
  note "the issued count is the area's own series of the mint counter, the refused count the automation probe's, and a missing counter is no count ✓"

  # The judges.
  au_st_pass "migrated first" au_j_migrated_first "migration" 2026-11-30T10:00:07Z 2026-11-30T10:00:09Z
  au_st_pass "the same second" au_j_migrated_first "migration" 2026-11-30T10:00:09Z 2026-11-30T10:00:09Z
  au_st_fail "completed after the pod" au_j_migrated_first "migration" 2026-11-30T10:00:10Z 2026-11-30T10:00:09Z
  au_st_fail "no Job recorded" au_j_migrated_first "migration" "" 2026-11-30T10:00:09Z
  au_st_fail "no pod recorded" au_j_migrated_first "migration" 2026-11-30T10:00:07Z ""
  au_st_fail "a time that is not one" au_j_migrated_first "migration" "soon" 2026-11-30T10:00:09Z

  au_st_pass "no credential mounted" au_j_no_area_mount "spec" $'instance-config\nmicroservice-config'
  au_st_fail "the area's credential mounted" au_j_no_area_mount "spec" $'instance-config\nmint-automation'
  au_st_fail "spec not read" au_j_no_area_mount "spec" ""
  au_st_pass "mount present" au_j_has_mount "spec" $'instance-config\nmint-automation' mint-automation
  au_st_fail "mount absent" au_j_has_mount "spec" $'instance-config\nmicroservice-config' mint-automation
  au_st_fail "a longer name is not the mount" au_j_has_mount "spec" $'mint-automation-old' mint-automation
  au_st_fail "spec not read" au_j_has_mount "spec" "" mint-automation

  au_st_pass "the same pods, Ready" au_j_pods_kept "pods" $'u1 0 True\nu2 1 True' $'u2 1 True\nu1 0 True'
  au_st_fail "a pod was replaced" au_j_pods_kept "pods" $'u1 0 True' $'u9 0 True'
  au_st_fail "a pod restarted" au_j_pods_kept "pods" $'u1 0 True' $'u1 1 True'
  au_st_fail "a pod is not Ready" au_j_pods_kept "pods" $'u1 0 True' $'u1 0 False'
  au_st_fail "a pod went missing" au_j_pods_kept "pods" $'u1 0 True\nu2 0 True' $'u1 0 True'
  au_st_fail "nothing read" au_j_pods_kept "pods" "" ""
  au_st_fail "nothing read afterwards" au_j_pods_kept "pods" $'u1 0 True' ""

  au_st_pass "only the baseline pods" au_j_routes_only "service" $'10.0.0.5\n10.0.0.4' "10.0.0.4 10.0.0.5"
  au_st_fail "an upgraded pod is routed to" au_j_routes_only "service" $'10.0.0.4\n10.0.0.9' "10.0.0.4"
  au_st_fail "a baseline pod is not routed to" au_j_routes_only "service" "10.0.0.4" $'10.0.0.4\n10.0.0.5'
  au_st_fail "no endpoints read" au_j_routes_only "service" "" "10.0.0.4"
  au_st_fail "no pods read" au_j_routes_only "service" "10.0.0.4" ""

  au_st_pass "the predicted status" au_j_http "mint" 403 403
  au_st_fail "another status" au_j_http "mint" 503 403
  au_st_fail "no answer" au_j_http "mint" 000 403
  au_st_fail "no status" au_j_http "mint" "" 403

  au_st_pass "503" au_j_mint_refused "mint" 503
  au_st_fail "404, unexplained" au_j_mint_refused "mint" 404
  au_st_fail "200, a token" au_j_mint_refused "mint" 200
  au_st_fail "401" au_j_mint_refused "mint" 401
  au_st_fail "no answer" au_j_mint_refused "mint" 000
  au_st_fail "no status" au_j_mint_refused "mint" ""

  local unavailable healthy
  unavailable='{"errors":[{"message":"this tenant'"'"'s standing could not be confirmed with user-management in time; try again","path":["automationInfo"],"extensions":{"code":"DEPENDENCY_UNAVAILABLE"}}],"data":null}'
  healthy='{"data":{"automationInfo":{"activationServed":true,"compilerBuild":"il-2026.11"}}}'
  au_st_pass "refused DEPENDENCY_UNAVAILABLE" au_j_info_unavailable "info" "$unavailable"
  au_st_fail "answered" au_j_info_unavailable "info" "$healthy"
  au_st_fail "refused with another code" au_j_info_unavailable "info" '{"errors":[{"message":"no","extensions":{"code":"FORBIDDEN"}}]}'
  au_st_fail "refused with no code" au_j_info_unavailable "info" '{"errors":[{"message":"no"}]}'
  au_st_fail "two different codes" au_j_info_unavailable "info" '{"errors":[{"extensions":{"code":"DEPENDENCY_UNAVAILABLE"}},{"extensions":{"code":"FORBIDDEN"}}]}'
  au_st_fail "an ingress error page" au_j_info_unavailable "info" '<html>503 Service Temporarily Unavailable</html>'
  au_st_fail "a JSON string" au_j_info_unavailable "info" '"DEPENDENCY_UNAVAILABLE"'
  au_st_fail "no answer" au_j_info_unavailable "info" ""
  au_st_pass "answered" au_j_info_healthy "info" "$healthy"
  au_st_fail "refused" au_j_info_healthy "info" "$unavailable"
  au_st_fail "no compiler build" au_j_info_healthy "info" '{"data":{"automationInfo":{"activationServed":true,"compilerBuild":""}}}'
  au_st_fail "data beside an error" au_j_info_healthy "info" '{"errors":[{"message":"no"}],"data":{"automationInfo":{"compilerBuild":"x"}}}'
  au_st_fail "an ingress error page" au_j_info_healthy "info" '<html>503</html>'
  au_st_fail "no answer" au_j_info_healthy "info" ""

  local pub_unavailable pub_rejected pub_done
  pub_unavailable='{"errors":[{"message":"device-management could not be asked","path":["publishIntent"],"extensions":{"code":"DEPENDENCY_UNAVAILABLE"}}],"data":null}'
  pub_rejected='{"errors":[{"message":"the target cannot be observed","path":["publishIntent"],"extensions":{"code":"TARGET_REJECTED","targetCode":"GROUP_NOT_FOUND"}}],"data":null}'
  pub_done='{"data":{"publishIntent":{"token":"t","lifecycle":"SHADOW","publishedVersion":1}}}'
  au_st_pass "refused DEPENDENCY_UNAVAILABLE" au_j_publish_unavailable "publish" "$pub_unavailable"
  au_st_fail "answered TARGET_REJECTED" au_j_publish_unavailable "publish" "$pub_rejected"
  au_st_fail "published" au_j_publish_unavailable "publish" "$pub_done"
  au_st_fail "refused with another code" au_j_publish_unavailable "publish" '{"errors":[{"extensions":{"code":"BOUNDARY_NOT_HELD"}}],"data":null}'
  au_st_fail "two different codes" au_j_publish_unavailable "publish" '{"errors":[{"extensions":{"code":"DEPENDENCY_UNAVAILABLE"}},{"extensions":{"code":"FORBIDDEN"}}]}'
  au_st_fail "no error and no intent" au_j_publish_unavailable "publish" '{"data":{"publishIntent":null}}'
  au_st_fail "an ingress error page" au_j_publish_unavailable "publish" '<html>503</html>'
  au_st_fail "no answer" au_j_publish_unavailable "publish" ""
  au_st_pass "answered TARGET_REJECTED with a reason" au_j_publish_answered "publish" "$pub_rejected"
  au_st_pass "published" au_j_publish_answered "publish" "$pub_done"
  au_st_fail "refused DEPENDENCY_UNAVAILABLE" au_j_publish_answered "publish" "$pub_unavailable"
  au_st_fail "TARGET_REJECTED with no reason" au_j_publish_answered "publish" '{"errors":[{"extensions":{"code":"TARGET_REJECTED"}}],"data":null}'
  au_st_fail "refused with another code" au_j_publish_answered "publish" '{"errors":[{"extensions":{"code":"CONFLICT"}}],"data":null}'
  au_st_fail "refused with no code" au_j_publish_answered "publish" '{"errors":[{"message":"no"}]}'
  au_st_fail "an answer beside DEPENDENCY_UNAVAILABLE" au_j_publish_answered "publish" '{"errors":[{"extensions":{"code":"TARGET_REJECTED","targetCode":"GROUP_NOT_FOUND"}},{"extensions":{"code":"DEPENDENCY_UNAVAILABLE"}}]}'
  au_st_fail "no error and no intent" au_j_publish_answered "publish" '{"data":{"publishIntent":null}}'
  au_st_fail "an ingress error page" au_j_publish_answered "publish" '<html>503</html>'
  au_st_fail "a JSON string" au_j_publish_answered "publish" '"TARGET_REJECTED"'
  au_st_fail "no answer" au_j_publish_answered "publish" ""
  local pub_mismatch
  pub_mismatch='{"errors":[{"message":"no member of group apiprobe-entity-group-dynamic version 1 declares the key as LONG","path":["publishIntent"],"extensions":{"code":"DECLARED_TYPE_MISMATCH"}}],"data":null}'
  au_st_pass "published, 0 -> 1 version rows" au_j_published "publish" "$pub_done" t 0 1
  au_st_fail "answered TARGET_REJECTED (the D5-rejected control)" au_j_published "publish" "$pub_rejected" t 0 0
  au_st_fail "refused DEPENDENCY_UNAVAILABLE" au_j_published "publish" "$pub_unavailable" t 0 0
  au_st_fail "refused DECLARED_TYPE_MISMATCH" au_j_published "publish" "$pub_mismatch" t 0 0
  au_st_fail "published, and no row written (the D5-norow control)" au_j_published "publish" "$pub_done" t 1 1
  au_st_fail "published, and the table says nothing" au_j_published "publish" "$pub_done" t 0 0
  au_st_fail "published, and two rows written" au_j_published "publish" "$pub_done" t 0 2
  au_st_fail "published over a version that was there" au_j_published "publish" "$pub_done" t 1 2
  au_st_fail "rows not read" au_j_published "publish" "$pub_done" t "" ""
  au_st_fail "another intent's answer" au_j_published "publish" "$pub_done" other 0 1
  au_st_fail "no token to judge against" au_j_published "publish" "$pub_done" "" 0 1
  au_st_fail "still a draft" au_j_published "publish" '{"data":{"publishIntent":{"token":"t","lifecycle":"DRAFT","publishedVersion":null}}}' t 0 1
  au_st_fail "a second version" au_j_published "publish" '{"data":{"publishIntent":{"token":"t","lifecycle":"SHADOW","publishedVersion":2}}}' t 0 1
  au_st_fail "data beside an error" au_j_published "publish" '{"errors":[{"extensions":{"code":"CONFLICT"}}],"data":{"publishIntent":{"token":"t","lifecycle":"SHADOW","publishedVersion":1}}}' t 0 1
  au_st_fail "no error and no intent" au_j_published "publish" '{"data":{"publishIntent":null}}' t 0 1
  au_st_fail "an ingress error page" au_j_published "publish" '<html>503</html>' t 0 1
  au_st_fail "no answer" au_j_published "publish" "" t 0 1
  au_st_pass "refused DECLARED_TYPE_MISMATCH" au_j_publish_refused "publish" "$pub_mismatch" DECLARED_TYPE_MISMATCH
  au_st_pass "refused DEPENDENCY_UNAVAILABLE, wanted so" au_j_publish_refused "publish" "$pub_unavailable" DEPENDENCY_UNAVAILABLE
  au_st_fail "published (the D5-mismatch control)" au_j_publish_refused "publish" "$pub_done" DECLARED_TYPE_MISMATCH
  au_st_fail "refused KEY_UNDECLARED" au_j_publish_refused "publish" '{"errors":[{"extensions":{"code":"KEY_UNDECLARED"}}],"data":null}' DECLARED_TYPE_MISMATCH
  au_st_fail "answered TARGET_REJECTED" au_j_publish_refused "publish" "$pub_rejected" DECLARED_TYPE_MISMATCH
  au_st_fail "two different codes" au_j_publish_refused "publish" '{"errors":[{"extensions":{"code":"DECLARED_TYPE_MISMATCH"}},{"extensions":{"code":"FORBIDDEN"}}]}' DECLARED_TYPE_MISMATCH
  au_st_fail "refused with no code" au_j_publish_refused "publish" '{"errors":[{"message":"no"}]}' DECLARED_TYPE_MISMATCH
  au_st_fail "no error and no intent" au_j_publish_refused "publish" '{"data":{"publishIntent":null}}' DECLARED_TYPE_MISMATCH
  au_st_fail "no code wanted" au_j_publish_refused "publish" "$pub_mismatch" ""
  au_st_fail "an ingress error page" au_j_publish_refused "publish" '<html>503</html>' DECLARED_TYPE_MISMATCH
  au_st_fail "no answer" au_j_publish_refused "publish" "" DECLARED_TYPE_MISMATCH

  au_st_pass "running, no restart" au_j_started "automation" 2 2 0 0
  au_st_fail "one not running" au_j_started "automation" 2 1 0 0
  au_st_fail "restarted" au_j_started "automation" 1 1 0 2
  au_st_fail "no pods" au_j_started "automation" 0 0 0 0
  au_st_fail "not read" au_j_started "automation" "" "" "" ""

  au_st_pass "in time" au_j_within "recovery" 45 120
  au_st_pass "at the limit" au_j_within "recovery" 120 120
  au_st_fail "late" au_j_within "recovery" 121 120
  au_st_fail "not measured" au_j_within "recovery" "" 120

  au_st_pass "a token issued" au_j_token_issued "user-management" 2 1
  au_st_fail "none issued" au_j_token_issued "user-management" 2 0
  au_st_fail "no restored pod" au_j_token_issued "user-management" 0 0
  au_st_fail "a count with no pod behind it" au_j_token_issued "user-management" 0 4
  au_st_fail "not read" au_j_token_issued "user-management" "" ""

  au_st_pass "stamped" au_j_secret_stamped dci-x-mint-automation 1 automation automation 1
  au_st_fail "absent" au_j_secret_stamped dci-x-mint-automation 0 "" automation 0
  au_st_fail "no owner" au_j_secret_stamped dci-x-mint-automation 1 automation automation 0
  au_st_fail "another component" au_j_secret_stamped dci-x-mint-automation 1 other automation 1
  au_st_fail "not read" au_j_secret_stamped dci-x-mint-automation "" "" automation ""
  au_st_pass "can log in" au_j_role_login x_automation t
  au_st_fail "cannot log in" au_j_role_login x_automation f
  au_st_fail "no such role" au_j_role_login x_automation ""

  au_st_pass "purged" au_j_purged "tenant B" 2 0
  au_st_fail "the purge was skipped" au_j_purged "tenant B" 2 2
  au_st_fail "one row left" au_j_purged "tenant B" 2 1
  au_st_fail "it held nothing to purge" au_j_purged "tenant B" 0 0
  au_st_fail "not read" au_j_purged "tenant B" 2 ""

  local dg1 dg2
  dg1="0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
  dg2="0123456789abcdef0123456789abcdefd41d8cd98f00b204e9800998ecf8427e"
  au_st_pass "byte-identical" au_j_survivors "tenant A" 2 2 "$dg1" "$dg1"
  au_st_fail "rows dropped" au_j_survivors "tenant A" 2 0 "$dg1" "$dg2"
  au_st_fail "a row changed" au_j_survivors "tenant A" 2 2 "$dg1" "$dg2"
  au_st_fail "it held nothing" au_j_survivors "tenant A" 0 0 "$dg1" "$dg1"
  au_st_fail "digest not read" au_j_survivors "tenant A" 2 2 "$dg1" ""
  au_st_fail "both digests empty" au_j_survivors "tenant A" 2 2 "" ""
  au_st_pass "byte-identical" au_j_sentinel "sentinel" 3 "${dg1:0:32}" "${dg1:0:32}"
  au_st_fail "changed" au_j_sentinel "sentinel" 3 "${dg1:0:32}" "${dg2:32:32}"
  au_st_fail "no sentinel row" au_j_sentinel "sentinel" 0 "${dg1:0:32}" "${dg1:0:32}"
  au_st_fail "digest not read" au_j_sentinel "sentinel" 3 "${dg1:0:32}" ""
  au_st_fail "both digests empty" au_j_sentinel "sentinel" 3 "" ""

  au_st_pass "none" au_j_no_intent_initiator "bulk changes" 0
  au_st_fail "one" au_j_no_intent_initiator "bulk changes" 1
  au_st_fail "not read" au_j_no_intent_initiator "bulk changes" ""

  au_st_pass "a fresh refusal" au_j_fresh_refusals "probe" automation-abc automation-abc 4 5
  au_st_fail "a lifetime count, no delta" au_j_fresh_refusals "probe" automation-abc automation-abc 4 4
  au_st_fail "the end read from another pod" au_j_fresh_refusals "probe" automation-abc user-management-xyz 4 9
  au_st_fail "the other pod serves no such counter" au_j_fresh_refusals "probe" automation-abc user-management-xyz 4 ""
  au_st_fail "the counter fell (a restarted pod)" au_j_fresh_refusals "probe" automation-abc automation-abc 4 0
  au_st_fail "no counter read" au_j_fresh_refusals "probe" automation-abc automation-abc "" ""
  au_st_fail "no pod named" au_j_fresh_refusals "probe" "" "" 4 5

  # D8, the record.
  local reds_all="" good
  for s in $au_stage_list; do
    for c in $(au_controls_of "$s"); do reds_all+="${reds_all:+,}$c"; done
  done
  good="ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D6,D7 skipped=D5 reds=$reds_all"
  au_st_pass "ran, D5 skipped by name" au_j_ranwhat 1 "$good" v1.10.1 D5
  au_st_pass "ran, nothing skipped" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D5,D6,D7 skipped= reds=$reds_all" v1.10.1 D5
  au_st_pass "ran though not expected" au_j_ranwhat 0 "$good" v1.10.1 D5
  au_st_pass "skipped by name, not expected" au_j_ranwhat 0 "skipped v1.10.1 not-expected" v1.10.1 D5
  au_st_fail "skipped when expected" au_j_ranwhat 1 "skipped v1.10.1 not-expected" v1.10.1 D5
  au_st_fail "no record when expected" au_j_ranwhat 1 "" v1.10.1 D5
  au_st_fail "D5 passed and a control of its never went red" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D5,D6,D7 skipped= reds=${reds_all/,D5-isolated/}" v1.10.1 ""
  au_st_fail "D6 passed and the journal control never went red" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D5,D6,D7 skipped= reds=${reds_all/,D6d/}" v1.10.1 ""
  au_st_fail "no record at all" au_j_ranwhat 0 "" v1.10.1 D5
  au_st_fail "another session's baseline" au_j_ranwhat 1 "$good" v1.9.4 D5
  au_st_fail "D7, which may not skip, was skipped" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D6 skipped=D5,D7 reds=$reds_all" v1.10.1 D5
  au_st_fail "D6, which may not skip, was skipped" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D7 skipped=D5,D6 reds=$reds_all" v1.10.1 D5
  au_st_fail "D5 judgeable and not judged: in neither list" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D6,D7 skipped= reds=$reds_all" v1.10.1 D5
  au_st_fail "a stage is in neither list" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D4,D6,D7 skipped=D5 reds=$reds_all" v1.10.1 D5
  au_st_fail "a stage both passed and skipped" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D5,D6,D7 skipped=D5 reds=$reds_all" v1.10.1 D5
  au_st_fail "a control never went red" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D6,D7 skipped=D5 reds=${reds_all/,D6b/}" v1.10.1 D5
  au_st_fail "no control went red" au_j_ranwhat 1 "ran v1.10.1 passed=D1,D2a,D2b,D3,D4,D6,D7 skipped=D5 reds=" v1.10.1 D5
  au_st_fail "D5 skipped on a tree that wires the seam" au_j_ranwhat 1 "$good" v1.10.1 ""
  au_st_fail "a skip with an unknown reason" au_j_ranwhat 0 "skipped v1.10.1 because" v1.10.1 D5
  au_st_fail "a record that is neither" au_j_ranwhat 1 "maybe v1.10.1" v1.10.1 D5
  au_st_fail "an expectation that is neither" au_j_ranwhat yes "$good" v1.10.1 D5
  [[ "${reds_all}" == *D6a* && "${reds_all/,D6b/}" != *D6b* && "${reds_all/,D5-isolated/}" != *D5-isolated* && "${reds_all/,D6d/}" != *D6d* ]] ||
    fail "SELF-TEST FAILED: the D8 fixtures do not hold the controls they claim to remove"

  # The bookkeeping: every stage is accounted for, every control names a registered judge, every
  # registered judge exists and was fed a recorded pass and a recorded fail, and every au_j_* function is
  # registered. A judge nobody listed is a judge nobody tested.
  seen=""
  for s in $au_stage_list; do
    out="$(au_controls_of "$s")" || fail "SELF-TEST FAILED: stage $s has no control list"
    [[ -n "$out" ]] || fail "SELF-TEST FAILED: stage $s has no control, so its pass could never have failed"
    for c in $out; do
      [[ " $seen " != *" $c "* ]] || fail "SELF-TEST FAILED: control $c belongs to more than one stage"
      seen+=" $c"
      j="$(au_control_judge "$c")" || fail "SELF-TEST FAILED: control $c names no judge that must go red"
      [[ " ${AU_JUDGES[*]} " == *" $j "* ]] || fail "SELF-TEST FAILED: control $c names $j, which is not a registered judge"
    done
  done
  for c in D6a D6b D6c D6d D5-healthy D5-isolated D5-rejected D5-norow D5-mismatch; do
    [[ " $seen " == *" $c "* ]] || fail "SELF-TEST FAILED: the control $c is not a control of any stage"
  done
  [[ "$(au_control_judge D6a) $(au_control_judge D6b) $(au_control_judge D6c) $(au_control_judge D6d)" == "au_j_purged au_j_sentinel au_j_survivors au_j_purged" ]] ||
    fail "SELF-TEST FAILED: D6a, D6b, D6c and D6d do not each turn the judge they plant against red"
  [[ "$(au_control_judge D5-healthy) $(au_control_judge D5-isolated)" == "au_j_publish_unavailable au_j_publish_answered" ]] ||
    fail "SELF-TEST FAILED: D5's controls do not cross its two publish judges"
  [[ "$(au_control_judge D5-rejected) $(au_control_judge D5-norow) $(au_control_judge D5-mismatch)" == "au_j_published au_j_published au_j_publish_refused" ]] ||
    fail "SELF-TEST FAILED: D5's seeded-publish controls do not turn the success and the mismatch judges red"
  rc=0; au_controls_of D9 >/dev/null || rc=$?
  [[ "$rc" == 1 ]] || fail "SELF-TEST FAILED: an unknown stage was given controls"
  rc=0; au_control_judge D9-x >/dev/null || rc=$?
  [[ "$rc" == 1 ]] || fail "SELF-TEST FAILED: an unknown control was given a judge"
  for j in "${AU_JUDGES[@]}"; do
    declare -F "$j" >/dev/null || fail "SELF-TEST FAILED: registered judge $j is not defined"
    [[ " $au_st_pass_count " == *" $j "* ]] || fail "SELF-TEST FAILED: judge $j was never fed a recorded PASS"
    [[ " $au_st_fail_count " == *" $j "* ]] || fail "SELF-TEST FAILED: judge $j was never fed a recorded FAIL"
  done
  fns="$(declare -F | awk '$3 ~ /^au_j_/ { print $3 }')"
  for found in $fns; do
    [[ " ${AU_JUDGES[*]} " == *" $found "* ]] || fail "SELF-TEST FAILED: $found is a judge that is not in AU_JUDGES"
  done
  note "${#AU_JUDGES[@]} judges: $(wc -w <<<"$au_st_pass_count" | tr -d ' ') recorded passes accepted, $(wc -w <<<"$au_st_fail_count" | tr -d ' ') recorded fails refused; $(wc -w <<<"$seen" | tr -d ' ') controls each bound to one stage and one registered judge ✓"

  # The SQL the purge verdicts are read from, and the plant.
  out="$(au_intent_digest_sql tenant-x)"
  [[ "$out" == *"FROM automation.intents i WHERE i.tenant_id = 'tenant-x'"* && "$out" == *"FROM automation.intent_events e WHERE e.tenant_id = 'tenant-x'"* &&
     "$out" == *"FROM automation.intent_versions v WHERE v.tenant_id = 'tenant-x'"* ]] ||
    fail "SELF-TEST FAILED: the survivor digest no longer covers one tenant's intents, their journal and their versions"
  [[ "$(au_intent_rows_sql tenant-x)" == "SELECT count(*) FROM automation.intents WHERE tenant_id = 'tenant-x'" ]] ||
    fail "SELF-TEST FAILED: the intent row count reads another table or another tenant"
  [[ "$(au_intent_event_rows_sql tenant-x)" == "SELECT count(*) FROM automation.intent_events WHERE tenant_id = 'tenant-x'" ]] ||
    fail "SELF-TEST FAILED: the journal row count reads another table or another tenant"
  [[ "$(au_sentinel_digest_sql tenant-x)" == *'"device-management".entity_attributes t WHERE t.tenant_id = '"'tenant-x'"* &&
     "$(au_sentinel_rows_sql tenant-x)" == *'"device-management".entity_attributes WHERE tenant_id = '"'tenant-x'"* ]] ||
    fail "SELF-TEST FAILED: the sentinel is not one tenant's rows of device-management's attribute table"
  out="$(au_intent_version_rows_sql tenant-x tok-x)"
  [[ "$out" == "SELECT count(*) FROM automation.intent_versions v JOIN automation.intents i ON i.id = v.intent_id AND i.tenant_id = v.tenant_id WHERE i.tenant_id = 'tenant-x' AND i.token = 'tok-x'" ]] ||
    fail "SELF-TEST FAILED: the D5 version count does not read one intent's rows of intent_versions in one tenant ($out)"
  [[ "$(au_initiator_sql)" == *"fleet_operations WHERE initiator LIKE 'intent:%'" ]] ||
    fail "SELF-TEST FAILED: the initiator count does not read bulk changes whose initiator is an intent"
  out="$(au_planted_sql "DELETE FROM t" "SELECT 1")"
  [[ "$out" == "BEGIN; "* && "$out" == *"DELETE FROM t; SELECT 1; ROLLBACK;" ]] ||
    fail "SELF-TEST FAILED: a planted defect is not read inside its transaction and rolled back"
  for s in intents intent_events intent_versions; do
    grep -qF "return \"$s\"" "$repo_root/backend/services/automation/schema/migration_intents.go" ||
      fail "SELF-TEST FAILED: the automation area no longer declares the table $s the purge is judged on"
  done
  [[ "$au_recover_limit" == 120 ]] || fail "SELF-TEST FAILED: the recovery bound is not the 2 minutes the stage claims"
  out="$(au_publish_spec grp-x)"
  jq -e '.target.groupToken == "grp-x" and .target.groupVersion == 1 and .point.configKey != "" and .class == "SCHEDULE"' <<<"$out" >/dev/null ||
    fail "SELF-TEST FAILED: the D5 draft spec does not aim at the group it is handed ($out)"
  # The seeded target's specs are apiprobe's (its test holds them to the seed table); the rig only asks
  # for them by name, so the subcommand and both kinds must be there.
  grep -qF 'case "intentspec":' "$repo_root/backend/tools/apiprobe/main.go" &&
    grep -qE 'intentSpecPublishable[[:space:]]*=[[:space:]]*"publishable"' "$repo_root/backend/tools/apiprobe/intentspec.go" &&
    grep -qE 'intentSpecMismatched[[:space:]]*=[[:space:]]*"mismatched"' "$repo_root/backend/tools/apiprobe/intentspec.go" ||
    fail "SELF-TEST FAILED: apiprobe no longer prints the publishable and mismatched intent specs D5 publishes"
  grep -qF 'CodeDeclaredTypeMismatch = "DECLARED_TYPE_MISMATCH"' "$repo_root/backend/services/automation/model/errors.go" ||
    fail "SELF-TEST FAILED: the automation service no longer refuses a type its members do not declare DECLARED_TYPE_MISMATCH, which D5 waits for"
  note "the purge is judged on one tenant's intents, their journal and device-management's attribute rows; a plant is rolled back ✓"
  rm -rf "${d:?}"
}

# selftest_bc_snapshot_off runs the real switch-off against a recorded cluster: on, already off, and a cluster
# whose Deployment never loses the switch.
selftest_bc_snapshot_off() (
  local out rc=0 state
  state="$(mktemp -d)"
  trap 'rm -rf "${state:?}"' EXIT
  kube_context=self baseline_tag=v2.2.0
  instance_namespace() { echo ns; }
  sleep() { SECONDS=$((SECONDS + 200)); }
  kubectl() {
    local env='[{"name":"DC_BUILDINGS_PREVIEW","value":"true"}]'
    [[ ! -e "$state/on" ]] || env='[{"name":"DC_FLEET_SNAPSHOT_SCALE_PREVIEW","value":"true"}]'
    case "$*" in
    *"get deployments"*) echo device-management ;;
    *"get deployment device-management"*) printf '{"spec":{"template":{"spec":{"containers":[{"env":%s}]}}}}' "$env" ;;
    *"set env deployment/device-management DC_FLEET_SNAPSHOT_SCALE_PREVIEW-"*)
      echo set >>"$state/calls"
      [[ -e "$state/stuck" ]] || rm -f "$state/on"
      ;;
    *"rollout status"*) ;;
    *"get pods"*) printf '{"items":[{"spec":{"containers":[{"env":%s}]}}]}' "$env" ;;
    *) return 9 ;;
    esac
  }
  out="$(bc_snapshot_scale_off)" || fail "SELF-TEST FAILED: an instance without the snapshot Preview was refused"
  [[ -z "$out" && ! -e "$state/calls" ]] || fail "SELF-TEST FAILED: the snapshot Preview was switched off where it was not on"
  : >"$state/on"
  out="$(bc_snapshot_scale_off)" || fail "SELF-TEST FAILED: the snapshot Preview could not be switched off"
  [[ "$out" == *"turned off for this phase"* && ! -e "$state/on" ]] || fail "SELF-TEST FAILED: the snapshot Preview stayed on for the bulkchange phase"
  : >"$state/on"
  : >"$state/stuck"
  out="$(bc_snapshot_scale_off 2>&1)" || rc=$?
  [[ "$rc" != 0 && "$out" == *"still run with the snapshot"* ]] || fail "SELF-TEST FAILED: a pod still opted in was accepted (rc=$rc: $out)"
  declare -f cmd_bulkchange | awk '/bc_snapshot_scale_off/ { off = NR } /bc_old_copy/ && !old { old = NR } END { exit !(off && off < old) }' ||
    fail "SELF-TEST FAILED: the bulkchange phase does not switch the snapshot Preview off before its $baseline_tag pod starts"
  note "the bulkchange phase runs without the snapshot Preview, and refuses a pod that keeps it ✓"
)

# selftest_bulkchange covers the pure halves of the bulkchange phase: the fail-never-skip gate, the
# expectation (including the build constant it reads from the tree), the baseline's protocol and capture
# detection, the device selections and the delete choice. Each is handed the input it must refuse as well
# as the one it must accept. The verdicts on the lines, the priors and the redaction are apiprobe's, and
# its unit tests hand them their states (backend/tools/apiprobe/bulkchange_test.go).
selftest_bulkchange() {
  say "SELF-TEST: the bulkchange phase"
  local d out rc reg
  d="$(mktemp -d)"
  # The gate.
  [[ "$(bc_gate 0 '{"executableKinds":["config.set"]}')" == run ]] || fail "SELF-TEST FAILED: a served config.set did not run the phase"
  [[ "$(bc_gate 1 '{"executableKinds":["config.set","other"]}')" == run ]] || fail "SELF-TEST FAILED: a served config.set beside another kind did not run"
  [[ "$(bc_gate 0 '{"executableKinds":[]}')" == skip ]] || fail "SELF-TEST FAILED: an unserved build that nothing expects did not skip"
  rc=0; out="$(bc_gate 1 '{"executableKinds":[]}')" || rc=$?
  [[ "$rc" == 1 && "$out" == *"config.set is not among them"* ]] ||
    fail "SELF-TEST FAILED: an EXPECTED bulk change that is not served did not fail (rc=$rc: $out)"
  rc=0; out="$(bc_gate 1 '{"executableKinds":["config.setx"]}')" || rc=$?
  [[ "$rc" == 1 ]] || fail "SELF-TEST FAILED: a kind that merely contains config.set was read as config.set"
  for bad in '' 'not json' '{"enforcement":"ENFORCED"}' '{"executableKinds":null}' '{"executableKinds":"config.set"}'; do
    for e in 0 1; do
      rc=0; bc_gate "$e" "$bad" >/dev/null || rc=$?
      [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: an unreadable readiness ('$bad', expected=$e) was not refused as unreadable (rc=$rc)"
    done
  done
  note "the gate runs a served build, skips an unserved one nothing expects, and FAILS an expected one ✓"

  # The expectation, against planted build constants and the tree's own.
  printf 'package ledger\n\n// Served is false.\nconst Served = false\n' >"$d/off.go"
  printf 'package ledger\n\nconst Served = true\n' >"$d/on.go"
  printf 'package ledger\n\n// const Served = true was the old spelling\nconst Served = false\n' >"$d/comment.go"
  bc_expected "" "$d/off.go" && fail "SELF-TEST FAILED: an unset variable and Served = false read as expected"
  bc_expected 0 "$d/off.go" && fail "SELF-TEST FAILED: 0 and Served = false read as expected"
  bc_expected 1 "$d/off.go" || fail "SELF-TEST FAILED: DC_EXPECT_BULK_CHANGES=1 was not an expectation"
  bc_expected "" "$d/on.go" || fail "SELF-TEST FAILED: a tree that serves bulk changes did not expect them"
  bc_expected 0 "$d/on.go" || fail "SELF-TEST FAILED: DC_EXPECT_BULK_CHANGES=0 switched off the tree's own expectation"
  bc_expected "" "$d/comment.go" && fail "SELF-TEST FAILED: a commented-out 'const Served = true' read as served"
  for bad in yes true 2 " 1"; do
    rc=0; bc_expected "$bad" "$d/off.go" || rc=$?
    [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: DC_EXPECT_BULK_CHANGES='$bad' was not refused (rc=$rc)"
  done
  reg="$repo_root/backend/core/ledger/registry.go"
  grep -Eq '^[[:space:]]*const[[:space:]]+Served[[:space:]]*=[[:space:]]*(true|false)\b' "$reg" ||
    fail "SELF-TEST FAILED: $reg no longer declares 'const Served = true|false', so the tree's expectation reads nothing"
  note "the expectation: DC_EXPECT_BULK_CHANGES=1, or a tree whose build constant serves them; a typo is refused ✓"

  # The baseline's protocol and capture, from planted trees.
  mkdir -p "$d/pre/backend/services/device-management/model" "$d/post/backend/core/rdb" "$d/testonly/backend/x"
  printf 'package model\n' >"$d/pre/backend/services/device-management/model/api.go"
  printf 'package rdb\nconst m = "SELECT set_config(%s, %s, true)"\n' "'devicechain.attr_protocol'" "'1'" >"$d/post/backend/core/rdb/lock.go"
  printf 'package x\nconst m = "devicechain.attr_protocol"\n' >"$d/testonly/backend/x/a_test.go"
  [[ "$(bc_protocol_of "$d/pre")" == pre-protocol ]] || fail "SELF-TEST FAILED: a tree with no marker read as following the protocol"
  [[ "$(bc_protocol_of "$d/post")" == protocol ]] || fail "SELF-TEST FAILED: a tree that sets the marker read as pre-protocol"
  [[ "$(bc_protocol_of "$d/testonly")" == pre-protocol ]] || fail "SELF-TEST FAILED: a marker in a TEST file read as the protocol"
  bc_protocol_of "$d/nothing" >/dev/null 2>&1 && fail "SELF-TEST FAILED: a missing tree was given a protocol"
  [[ "$(bc_protocol_of "$repo_root")" == protocol ]] || fail "SELF-TEST FAILED: this tree does not read as following the writer protocol"
  (
    # Model a partial search that found a hit and then encountered an I/O error.
    grep() { echo "devicechain.attr_protocol"; return 2; }
    local rc=0
    bc_protocol_of "$d/post" >/dev/null || rc=$?
    [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: an unreadable protocol search was treated as evidence"
  )
  bc_captures "$d/pre" && fail "SELF-TEST FAILED: a tree without capture read as capturing"
  bc_captures "$repo_root" || fail "SELF-TEST FAILED: this tree's report capture was not found"
  note "a baseline's protocol and capture are read from its own code, never a test file ✓"

  # Whether the baseline's device delete redacts a bulk change's lines, from planted trees.
  local m e
  m=backend/services/device-management/model
  for e in keeps redacts comment testonly elsewhere; do mkdir -p "$d/er-$e/$m"; done
  printf 'package model\n\nfunc (api *Api) DeleteDevice(ctx context.Context, token string) (bool, error) {\n\treturn deleteIt(tx, id)\n}\n' >"$d/er-keeps/$m/api_delete.go"
  printf 'package model\n\nfunc (api *Api) DeleteDevice(ctx context.Context, token string) (bool, error) {\n\t\tif !skip {\n\t\t\treturn nil, redactFleetDeviceOnTx(tx, id)\n\t\t}\n}\n' >"$d/er-redacts/$m/api_delete.go"
  printf 'package model\n\nfunc (api *Api) DeleteDevice(ctx context.Context, token string) (bool, error) {\n\t// redactFleetDeviceOnTx(tx, id) comes later\n\treturn nil, nil\n}\n' >"$d/er-comment/$m/api_delete.go"
  cp "$d/er-keeps/$m/api_delete.go" "$d/er-testonly/$m/api_delete.go"
  cp "$d/er-redacts/$m/api_delete.go" "$d/er-testonly/$m/api_delete_test.go"
  printf 'package model\n\nfunc (api *Api) DeleteDevice(ctx context.Context, token string) (bool, error) {\n\treturn nil, nil\n}\n\nfunc (api *Api) RepairFleetErasure() error {\n\treturn redactFleetDeviceLinesOnTx(tx, id, true, nil)\n}\n' >"$d/er-elsewhere/$m/api_delete.go"
  [[ "$(bc_erasure_of "$d/er-keeps")" == keeps ]] || fail "SELF-TEST FAILED: a delete that does not redact read as redacting"
  [[ "$(bc_erasure_of "$d/er-redacts")" == redacts ]] || fail "SELF-TEST FAILED: a delete that redacts read as keeping its lines"
  [[ "$(bc_erasure_of "$d/er-comment")" == keeps ]] || fail "SELF-TEST FAILED: a redaction named in a COMMENT read as the call"
  [[ "$(bc_erasure_of "$d/er-testonly")" == keeps ]] || fail "SELF-TEST FAILED: a redaction in a TEST file read as the delete's"
  [[ "$(bc_erasure_of "$d/er-elsewhere")" == keeps ]] || fail "SELF-TEST FAILED: a redaction outside DeleteDevice read as the delete's"
  bc_erasure_of "$d/pre" >/dev/null 2>&1 && fail "SELF-TEST FAILED: a tree with no DeleteDevice was given an erasure"
  bc_erasure_of "$d/nothing" >/dev/null 2>&1 && fail "SELF-TEST FAILED: a missing tree was given an erasure"
  [[ "$(bc_erasure_of "$repo_root")" == redacts ]] || fail "SELF-TEST FAILED: this tree's device delete does not read as redacting a bulk change's lines"
  note "whether a baseline's delete redacts inline is read from its own DeleteDevice, never a comment, a test or another function ✓"

  [[ "$(attr_phase_gate protocol)" == run ]] || fail "SELF-TEST FAILED: attrlock/attrguard skip a baseline that follows the protocol"
  [[ "$(attr_phase_gate pre-protocol)" == skip ]] || fail "SELF-TEST FAILED: attrlock/attrguard run on a pre-protocol baseline, whose writes the guard refuses by design"
  for bad in "" Protocol unknown; do
    rc=0; attr_phase_gate "$bad" >/dev/null || rc=$?
    [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: attr_phase_gate accepted '$bad' (rc=$rc)"
  done
  note "attrlock and attrguard run on a protocol baseline and skip a pre-protocol one by name ✓"
  for bad in v1.18.0 v1.18.7 v1.17.0; do shared_login_baseline "$bad" || fail "SELF-TEST FAILED: $bad pods would run beside v2.0"; done
  for bad in v2.0.0 v2.1.0 v10.0.0 ""; do ! shared_login_baseline "$bad" || fail "SELF-TEST FAILED: the old-pod phases skip a '$bad' baseline"; done
  local refused='command-delivery and device-management still signs in to the relational store as the instance, so its schema cannot move. Stop it with `kubectl --context kind-a -n dci-a scale --replicas=0 deployment/command-delivery deployment/device-management`, wait'
  [[ "$(shared_login_refusal kind-a dci-a <<<"$refused")" == "--context kind-a -n dci-a scale --replicas=0 deployment/command-delivery deployment/device-management" ]] ||
    fail "SELF-TEST FAILED: the shared login refusal was not read"
  for bad in "" "the rollout timed out" "${refused//command-delivery and /}" "${refused/dci-a/dci-b}"; do
    shared_login_refusal kind-a dci-a <<<"$bad" >/dev/null && fail "SELF-TEST FAILED: another failure read as the shared login refusal: $bad"
  done
  note "a v1 baseline skips the old-pod phases by version, and only the exact login refusal stops the two areas ✓"

  # The selections.
  local bc_prefix_saved="$bc_prefix"
  [[ "$(bc_tokens 12 5 0 | tr '\n' ' ')" == "bcdrill-00005 bcdrill-00010 " ]] || fail "SELF-TEST FAILED: the mode writers are not n % 5 == 0"
  [[ "$(bc_tokens 12 5 1 | tr '\n' ' ')" == "bcdrill-00001 bcdrill-00006 bcdrill-00011 " ]] || fail "SELF-TEST FAILED: the warm writers are not n % 5 == 1"
  [[ "$(bc_tokens 20 5 0 10 | tr '\n' ' ')" == "bcdrill-00005 bcdrill-00010 " ]] || fail "SELF-TEST FAILED: the hot set does not stop at its bound"
  [[ "$bc_prefix_saved" == bcdrill ]] || fail "SELF-TEST FAILED: the drill prefix is not the one apiprobe's seed writes"
  local lines='[{"ordinal":1,"posting":"POSTED"},{"ordinal":2,"posting":"POSTED"},{"ordinal":3,"posting":"POSTED"},
    {"ordinal":5,"posting":"POSTED"},{"ordinal":7,"posting":"PLANNED"},{"ordinal":9,"posting":"PLANNED"},{"ordinal":10,"posting":"PLANNED"},{"ordinal":11,"posting":"PLANNED"}]'
  [[ "$(bc_delete_choice "$lines" | tr '\n' ' ')" == "2 9 " ]] ||
    fail "SELF-TEST FAILED: the delete choice is not the first posted and the last planned undriven line ($(bc_delete_choice "$lines" | tr '\n' ' '))"
  bc_delete_choice '[{"ordinal":2,"posting":"POSTED"},{"ordinal":5,"posting":"PLANNED"},{"ordinal":6,"posting":"PLANNED"}]' >/dev/null &&
    fail "SELF-TEST FAILED: a delete choice was made with no planned line among the undriven devices"
  bc_delete_choice '[{"ordinal":7,"posting":"PLANNED"}]' >/dev/null && fail "SELF-TEST FAILED: a delete choice was made with no posted line"
  bc_delete_choice 'not json' >/dev/null && fail "SELF-TEST FAILED: a delete choice was made from no JSON"
  note "writers own n % 5 in {0,1}; deletes take the first posted and last planned of the rest ✓"

  # The SQL the phase reads its verdicts from, and the lock the repair control holds.
  local sql
  bc_tenant="tenant-x"
  sql="$(bc_priors_sql tok)"
  [[ "$sql" == *"l.posting = 'POSTED' AND l.redacted_at IS NULL"* && "$sql" == *"r.revision = l.posted_revision"* &&
     "$sql" == *"r.revision < l.posted_revision ORDER BY r.revision DESC LIMIT 1"* && "$sql" == *"o.token = 'tok'"* ]] ||
    fail "SELF-TEST FAILED: the priors export no longer pairs each posted line with its own and its preceding revision"
  [[ "$(bc_report_rows_sql)" == *"d.deleted_at IS NULL"* && "$(bc_unreported_sql)" == *"IS DISTINCT FROM r.revision"* ]] ||
    fail "SELF-TEST FAILED: the report export answers for deleted devices, or the recorded-report wait counts nothing"
  [[ "$bc_maint_lock" == device-management-bulk-change-maintenance ]] || fail "SELF-TEST FAILED: the repair control holds a different lock name"
  grep -qF "SingletonPass(ctx, \"$bc_maint_lock\"" "$repo_root/backend/services/device-management/model/api_fleet_retention.go" ||
    fail "SELF-TEST FAILED: the bulk-change maintenance pass no longer takes '$bc_maint_lock', so the repair control would hold a lock nothing asks for"
  note "the priors and report exports read what the verdicts need, and the repair control holds the pass's own lock ✓"

  # The spool measurement. The spool unlinks its files, so a staged download is visible only as an
  # open descriptor: one held by two descriptors counts once, a named file is the directory scan's
  # and not this one's, and nothing outside a dc-evidence-spool directory counts. No process found,
  # or output not the node script's shape, must fail rather than read as an empty spool.
  local fds held
  fds="$(printf '%s\t%s\t%s\n' \
    '64:101' 4096 '/run/dc-evidence-spool/dc-bulk-evidence-1 (deleted)' \
    '64:101' 4096 '/run/dc-evidence-spool/dc-bulk-evidence-1 (deleted)' \
    '64:102' 100 '/var/run/dc-evidence-spool/dc-bulk-evidence-2 (deleted)' \
    '64:103' 7 '/run/dc-evidence-spool/dc-bulk-evidence-3' \
    '64:104' 9 '/tmp/dc-bulk-evidence-4 (deleted)' \
    '64:105' 11 '/run/dc-evidence-spool2/dc-bulk-evidence-5 (deleted)'; echo 'pids 2')"
  held="$(evidence_spool_sum <<<"$fds")" || fail "SELF-TEST FAILED: the spool measurement refused the node script's own output"
  [[ "$held" == 4196 ]] || fail "SELF-TEST FAILED: the spool measurement read $held bytes, want 4196 (each unlinked spool file once, nothing else)"
  [[ "$(evidence_spool_sum <<<'pids 1')" == 0 ]] || fail "SELF-TEST FAILED: a pod holding no spool descriptor did not read as an empty spool"
  for bad in '' 'pids 0' "$(printf '64:101\t4096\t/run/dc-evidence-spool/dc-bulk-evidence-1 (deleted)')" \
    "$(printf 'pids 1\nunexpected\n')" "$(printf 'pids 1\npids 1\n')"; do
    evidence_spool_sum <<<"$bad" >/dev/null && fail "SELF-TEST FAILED: the spool measurement read '$bad' as a measurement"
  done
  note "the spool is measured by its open unlinked files, each once, and an unfound pod is no measurement ✓"

  # The watch: frames stamped "at <ms>", each read as the single measurement is. A record still being
  # written is read up to its last complete frame; a finished record must be whole.
  local frames script
  for script in "$evidence_spool_fds_script" "$evidence_spool_watch_script"; do
    bash -n -c "$script" || fail "SELF-TEST FAILED: a node-side spool script does not parse"
  done
  frames="$(printf 'at 100\npids 1\nat 150\n%s\n%s\npids 1\nat 200\npids 1\n' \
    "$(printf '64:101\t4096\t/run/dc-evidence-spool/dc-bulk-evidence-1 (deleted)')" \
    "$(printf '64:101\t4096\t/run/dc-evidence-spool/dc-bulk-evidence-1 (deleted)')")"
  [[ "$(evidence_spool_frames <<<"$frames" | tr '\t\n' ': ')" == "100:0 150:4096 200:0 " ]] ||
    fail "SELF-TEST FAILED: the spool watch read $(evidence_spool_frames <<<"$frames" | tr '\t\n' ': '), want 100:0 150:4096 200:0"
  for bad in "$frames"$'\nat 250' "$frames"$'\n64:1' $'at 1\npids 0' $'pids 1' $'at 1\nat 2\npids 1' 'at 1'; do
    evidence_spool_frames <<<"$bad" >/dev/null && fail "SELF-TEST FAILED: the spool watch read '$bad' as a finished record"
  done
  [[ "$(evidence_spool_frames 1 <<<"$frames"$'\nat 250\n64:1' | tr '\t\n' ': ')" == "100:0 150:4096 200:0 " ]] ||
    fail "SELF-TEST FAILED: a record still being written was not read up to its last complete frame"
  evidence_spool_frames 1 <<<$'at 1\nnonsense\npids 1' >/dev/null &&
    fail "SELF-TEST FAILED: a malformed line inside a record being written was accepted"
  printf '%s\n' "$frames" >"$d/watch-pos"
  printf 'at 1\npids 1\n' >"$d/watch-zero"
  printf '{"phase":"transfer","spoolBytes":5}\n{"phase":"held","spoolBytes":0}\n' >"$d/samples-zero"
  printf '{"phase":"held","spoolBytes":7}\n' >"$d/samples-held"
  evidence_spool_seen "$d/watch-pos" "$d/samples-zero" || fail "SELF-TEST FAILED: a positive watch frame was not seen"
  evidence_spool_seen "$d/watch-zero" "$d/samples-held" || fail "SELF-TEST FAILED: a positive held sample was not seen"
  evidence_spool_seen "$d/watch-zero" "$d/samples-zero" &&
    fail "SELF-TEST FAILED: a spool seen only outside the hold, or never, read as seen"
  note "the spool watch reads its frames whole, a live record up to its last frame, and nothing else ✓"

  # The overlap verdict names what was missing. The first cluster run failed with "export exited before
  # overlap was observed" when the export had in fact run and posting and settlement had advanced: the
  # only missing condition was the spool, and the message must say so.
  [[ "$(evidence_overlap_verdict 20 0 30 1000 1 1 2 20)" == ok ]] || fail "SELF-TEST FAILED: a complete overlap was not ok"
  [[ "$(evidence_overlap_verdict 20 0 30 1000 0 1 2 20)" == wait ]] || fail "SELF-TEST FAILED: a held export inside the window did not wait"
  rc=0; out="$(evidence_overlap_verdict 20 0 290 1000 0 0 30 20)" || rc=$?
  [[ "$rc" == 1 && "$out" == "the export ended 30 s into the 20 s window: no staged spool was ever seen" ]] ||
    fail "SELF-TEST FAILED: an export that ended with only the spool unseen read '$out' (rc=$rc)"
  rc=0; out="$(evidence_overlap_verdict 20 0 20 0 0 1 20 20)" || rc=$?
  [[ "$rc" == 1 && "$out" == "within 20 s of the held transfer: posting did not advance (20 -> 20 lines posted); settlement did not advance (0 -> 0 lines confirmed); no staged spool was ever seen" ]] ||
    fail "SELF-TEST FAILED: a window that passed with nothing seen read '$out' (rc=$rc)"
  rc=0; out="$(evidence_overlap_verdict 20 0 30 0 1 0 3 20)" || rc=$?
  [[ "$rc" == 1 && "$out" == "the export ended 3 s into the 20 s window: settlement did not advance (0 -> 0 lines confirmed)" ]] ||
    fail "SELF-TEST FAILED: an export that ended before settlement read '$out' (rc=$rc)"
  for bad in "20 0 30 1000 1 1 2" "20 0 30 x 1 1 2 20" "20 0 30 1000 1 1 -2 20"; do
    rc=0
    # shellcheck disable=SC2086 # the cases are word lists
    evidence_overlap_verdict $bad >/dev/null || rc=$?
    [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: the overlap verdict accepted '$bad' (rc=$rc)"
  done
  note "the overlap verdict waits inside the window and otherwise names each missing condition ✓"

  # The recorded evidence of the 10,000-target qualification r2, reduced to what the verdict reads: the
  # spool staged from +9 ms to +659 ms (twelve frames, 52,846 .. 4,634,061 bytes), closed after that, and
  # the relay held the body from +1352 ms to +1753 ms, seven watch frames inside it, all 0. It passed the
  # first version of this phase, which called that "a staged spool held during the hold". It must pass the
  # claim made now (staging seen; body withheld while posting and settlement advance) and must FAIL the
  # strict one: a positive spool reading inside the held window.
  local r2=1796760556979 t b
  : >"$d/r2-watch"; : >"$d/r2-samples"
  while read -r t b; do
    printf 'at %s
2049:16269588	%s	/var/run/dc-evidence-spool/dc-bulk-evidence-2316683958 (deleted)
pids 2
' "$((r2 + t))" "$b" >>"$d/r2-watch"
  done <<<"9 52846
70 490757
128 939599
187 1347333
246 1714437
304 2173317
362 2635543
421 3078649
480 3551869
539 3909413
600 4209597
659 4634061"
  for t in 717 774 831 888 945 1002 1059 1116 1172 1230 1286 1343 1400 1457 1514 1571 1627 1684 1741; do
    printf 'at %s
pids 2
' "$((r2 + t))" >>"$d/r2-watch"
  done
  printf '{"phase":"transfer","sampledAtMillis":%s,"spoolBytes":0}
{"phase":"held","sampledAtMillis":%s,"spoolBytes":0}
'     "$((r2 + 1000))" "$((r2 + 1500))" >"$d/r2-samples"
  evidence_spool_seen "$d/r2-watch" "$d/r2-samples" || fail "SELF-TEST FAILED: the r2 staging was not seen"
  [[ "$(evidence_spool_in_window "$d/r2-watch" "$d/r2-samples" "$((r2 + 1352))" "$((r2 + 1753))")" == 0 ]] ||
    fail "SELF-TEST FAILED: the r2 held window did not read an empty spool"
  [[ "$(evidence_spool_in_window "$d/r2-watch" "$d/r2-samples" "$r2" "$((r2 + 700))")" == 4634061 ]] ||
    fail "SELF-TEST FAILED: the r2 staging window did not read its 4,634,061-byte peak"
  # The strict claim, made from the r2 evidence, is false: the old phase would have been wrong to pass.
  [[ "$(evidence_spool_in_window "$d/r2-watch" "$d/r2-samples" "$((r2 + 1352))" "$((r2 + 1753))")" -gt 0 ]] &&
    fail "SELF-TEST FAILED: the strict claim (spool held inside the hold) passed on the r2 evidence"
  [[ "$(evidence_overlap_verdict 60 0 70 731 1 1 2 20)" == ok ]] ||
    fail "SELF-TEST FAILED: the r2 counts, staging seen and body held, were not ok"
  # Negative controls: a download that never staged, a window with no reading at all, and a hold across
  # which posting and settlement stood still must each be refused, and the last two NAMED.
  printf 'at %s
pids 2
at %s
pids 2
' "$r2" "$((r2 + 50))" >"$d/never-staged"
  evidence_spool_seen "$d/never-staged" "$d/samples-zero" && fail "SELF-TEST FAILED: a download that never staged read as staged"
  rc=0; evidence_spool_in_window "$d/r2-watch" "$d/r2-samples" "$((r2 + 5000))" "$((r2 + 6000))" >/dev/null || rc=$?
  [[ "$rc" == 1 ]] || fail "SELF-TEST FAILED: a window with no reading at all read as an empty spool (rc=$rc)"
  rc=0; evidence_spool_in_window "$d/r2-watch" "$d/r2-samples" x 1 >/dev/null || rc=$?
  [[ "$rc" == 2 ]] || fail "SELF-TEST FAILED: the window judge accepted a bad bound (rc=$rc)"
  rc=0; out="$(evidence_overlap_verdict 60 0 60 0 1 0 20 20)" || rc=$?
  [[ "$rc" == 1 && "$out" == "the export ended 20 s into the 20 s window: posting did not advance (60 -> 60 lines posted); settlement did not advance (0 -> 0 lines confirmed)" ]] ||
    fail "SELF-TEST FAILED: a hold across which nothing advanced read '$out' (rc=$rc)"
  note "the recorded r2 evidence passes the claim now made (staged, then withheld while posting and settlement advance) and fails the strict one; a never-staged download, an unread window and a stalled hold are refused ✓"
  rm -rf "$d"
}

# selftest_v19 covers the pure halves of the two phases above: the manifest builder, the image
# derivation and the inert verdict, each against the input it must refuse as well as the one it
# must accept.
selftest_v19() {
  say "SELF-TEST: the v1.9 old-pod and executor checks"
  local img json out rc
  img="$(oldpod_image "localhost:5000/dc-event-sources:dev-123" "v1.8.0")"
  [[ "$img" == "$published_registry/dc-event-sources:v1.8.0" ]] ||
    fail "SELF-TEST FAILED: oldpod_image of a tagged live image gave '$img'"
  img="$(oldpod_image "localhost:5000/dc-event-sources@sha256:abc" "v1.8.0")"
  [[ "$img" == "$published_registry/dc-event-sources:v1.8.0" ]] ||
    fail "SELF-TEST FAILED: oldpod_image of a digest-pinned live image gave '$img'"
  oldpod_image "" "v1.8.0" >/dev/null 2>&1 && fail "SELF-TEST FAILED: oldpod_image accepted an empty image"
  note "the baseline image is the live service name under the published registry ✓"

  json='{"metadata":{"name":"dc-x","uid":"u","labels":{"app":"x"},"annotations":{"a":"b"},"ownerReferences":[{"name":"o"}]},"status":{"x":1},"spec":{"replicas":3,"selector":{"matchLabels":{"app":"x"}},"template":{"metadata":{"labels":{"app":"x"}},"spec":{"containers":[{"name":"c","image":"live"},{"name":"side","image":"side"}],"volumes":[{"name":"microservice-config","configMap":{"name":"cm"}},{"name":"instance-config","secret":{"secretName":"s"}}]}}}}'
  out="$(oldpod_manifest "$json" "oldpod-x" "base:1")"
  [[ "$(jq -r '.metadata.name' <<<"$out")" == "oldpod-x" ]] || fail "SELF-TEST FAILED: the copy kept the live name"
  [[ "$(jq -r '.spec.replicas' <<<"$out")" == "1" ]] || fail "SELF-TEST FAILED: the copy did not drop to one replica"
  [[ "$(jq -r '.spec.template.spec.containers[0].image' <<<"$out")" == "base:1" ]] ||
    fail "SELF-TEST FAILED: the copy's image was not swapped"
  [[ "$(jq -r '.spec.template.spec.containers[1].image' <<<"$out")" == "side" ]] ||
    fail "SELF-TEST FAILED: the copy touched a second container"
  [[ "$(jq -r '.spec.selector.matchLabels | keys | join(",")' <<<"$out")" == "$oldpod_label" ]] ||
    fail "SELF-TEST FAILED: the copy's selector is not its own label alone, so the original's ReplicaSet could adopt it"
  [[ "$(jq -r '.spec.template.metadata.labels.app' <<<"$out")" == "x" ]] ||
    fail "SELF-TEST FAILED: the copy lost the pod labels the network policy selects on"
  [[ "$(jq -r '[.status, .metadata.uid, .metadata.ownerReferences] | map(. == null) | all' <<<"$out")" == "true" ]] ||
    fail "SELF-TEST FAILED: the copy kept live status or identity"
  [[ "$(jq -r '.spec.template.spec.volumes[0].configMap.name' <<<"$out")" == "cm" ]] ||
    fail "SELF-TEST FAILED: the copy repointed a volume it was not asked to"
  out="$(oldpod_manifest "$json" "oldpod-x" "base:1" "planted")"
  [[ "$(jq -r '.spec.template.spec.volumes[0].configMap.name' <<<"$out")" == "planted" &&
     "$(jq -r '.spec.template.spec.volumes[1].secret.secretName' <<<"$out")" == "s" ]] ||
    fail "SELF-TEST FAILED: the control did not repoint exactly the microservice-config volume"
  note "the old-pod copy is renamed, single-replica, re-imaged, uniquely selected and unadopted ✓"

  # The control's planted key must be one NO release defines, and the new-key derivation must tell
  # a key one schema adds from one both share. The pair of schemas is planted, so the derivation is
  # shown to find an addition and to find nothing when there is none.
  local old new
  [[ "$oldpod_control_key" == zz* ]] || fail "SELF-TEST FAILED: the control key is not the synthetic one"
  new="$(cat "$repo_root/backend/core/config/instance-config.schema.json")"
  [[ "$(jq -r --arg k "$oldpod_control_key" '[.["$defs"][].properties // {} | keys[] | select(ascii_downcase == ($k | ascii_downcase))] | length' <<<"$new")" == 0 ]] ||
    fail "SELF-TEST FAILED: the control key $oldpod_control_key is DEFINED by the instance configuration schema, so a release knows it"
  old='{"$defs":{"A":{"properties":{"x":{},"y":{}}},"B":{"properties":{"z":{}}}}}'
  new='{"$defs":{"A":{"properties":{"x":{},"y":{},"n":{}}},"B":{"properties":{"z":{}}},"C":{"properties":{"w":{}}}}}'
  [[ "$(oldpod_new_keys "$old" "$new" | tr '\n' ' ')" == "A.n C.w " ]] ||
    fail "SELF-TEST FAILED: oldpod_new_keys did not name exactly the keys the new schema added"
  [[ -z "$(oldpod_new_keys "$new" "$new")" ]] || fail "SELF-TEST FAILED: oldpod_new_keys named a key two identical schemas share"
  [[ -z "$(oldpod_new_keys "$new" "$old")" ]] || fail "SELF-TEST FAILED: oldpod_new_keys named a key that was REMOVED as new"
  note "the control key is defined by no release; the new-key derivation finds additions only ✓"

  local crds ok
  crds=$'executorenrollments.core.devicechain.io\ninstanceoperations.core.devicechain.io\nother.example.com'
  ok=$'Preview: x\nExecutor is not enrolled.\nNo non-terminal InstanceOperations.'
  [[ -z "$(executor_problems "$crds" "" "" "" "$ok")" ]] ||
    fail "SELF-TEST FAILED: the inert state was reported as a problem"
  [[ -n "$(executor_problems $'other.example.com' "" "" "" "$ok")" ]] ||
    fail "SELF-TEST FAILED: missing resource definitions were not reported"
  [[ -n "$(executor_problems "$crds" "namespace/dc-executor-system" "" "" "$ok")" ]] ||
    fail "SELF-TEST FAILED: a deployed executor was not reported"
  [[ -n "$(executor_problems "$crds" "" "executorenrollment/cluster" "" "$ok")" ]] ||
    fail "SELF-TEST FAILED: an enrollment was not reported"
  [[ -n "$(executor_problems "$crds" "" "" "instanceoperation/x" "$ok")" ]] ||
    fail "SELF-TEST FAILED: an InstanceOperation was not reported"
  [[ -n "$(executor_problems "$crds" "" "" "" $'Preview: x\nSome other text')" ]] ||
    fail "SELF-TEST FAILED: a status that does not say not-enrolled was accepted"
  note "the inert verdict accepts the inert state and names each way it is not ✓"

  attrguard_refused $'ERROR:  DCAP1: device attribute write without the writer protocol marker\nrc=3' ||
    fail "SELF-TEST FAILED: a DCAP1 refusal was not read as the guard's"
  attrguard_refused $'ERROR:  device attribute write without the writer protocol marker\nrc=3' ||
    fail "SELF-TEST FAILED: the guard's own message was not read as its refusal"
  attrguard_refused $'rc=0' && fail "SELF-TEST FAILED: a success was read as a refusal"
  attrguard_refused $'ERROR:  duplicate key value violates unique constraint\nrc=3' && fail "SELF-TEST FAILED: an unrelated error was read as the guard's refusal"
  [[ "$(attrguard_enforcement <<<'{"enforcement":"ENFORCED","orphanedAttributeRows":0}')" == "ENFORCED" ]] ||
    fail "SELF-TEST FAILED: the enforcement state was not read from the readiness JSON"
  attrguard_enforcement <<<'{"orphanedAttributeRows":0}' >/dev/null && fail "SELF-TEST FAILED: a missing enforcement field was read as a state"
  attrguard_enforcement <<<'not json' >/dev/null && fail "SELF-TEST FAILED: no JSON was read as a state"
  note "the guard checks read a refusal and an enforcement state, and nothing else counts as either ✓"
  attrlock_waiting 1 1 || fail "SELF-TEST FAILED: a waiter beside a running write was not read as waiting"
  attrlock_waiting 0 1 && fail "SELF-TEST FAILED: no waiter was read as waiting"
  attrlock_waiting 1 0 && fail "SELF-TEST FAILED: a finished write was read as waiting"
  rc=0; attrlock_waiting x 1 || rc=$?
  [[ "$rc" -eq 2 ]] || fail "SELF-TEST FAILED: an unreadable waiter count was not reported as unreadable (rc=$rc)"
  [[ "$(attrlock_last_number <<<$'BEGIN
INSERT 0 1
3
ROLLBACK')" == "3" ]] ||
    fail "SELF-TEST FAILED: the result number was not read from between psql's command tags"
  [[ -z "$(attrlock_last_number <<<$'BEGIN
ROLLBACK')" ]] ||
    fail "SELF-TEST FAILED: a batch with no result printed a number"
  grep -q "entity_attributes" <<<"$attrlock_orphan_sql" && grep -q "entity_attribute_generations" <<<"$attrlock_orphan_sql" ||
    fail "SELF-TEST FAILED: the orphan query no longer counts both attribute rows and generation heads"
  [[ "$(attrlock_readiness_orphans <<<'{"enforcement":"NOT_INSTALLED","orphanedAttributeRows":0}')" == "0" ]] ||
    fail "SELF-TEST FAILED: a zero orphan count was not read as 0"
  [[ "$(attrlock_readiness_orphans <<<'{"orphanedAttributeRows":3}')" == "3" ]] ||
    fail "SELF-TEST FAILED: an orphan count of 3 was not read as 3"
  for bad in '{"orphanedAttributeRows":null}' '{"enforcement":"X"}' '' 'not json'; do
    attrlock_readiness_orphans <<<"$bad" >/dev/null && fail "SELF-TEST FAILED: '$bad' was read as an orphan count"
  done
  note "the lock-wait verdict, the psql result reader and the orphan query are pinned ✓"
}

# ---------------------------------------------------------------------------
# reviewroll — review approval and protected publish across the user-management roll
# ---------------------------------------------------------------------------
#
# The "legacy" profile is just the carrier. Decide what the source can write from its
# served schemas, before reading the ledger. Save its approval on the baseline for E4.
#
# While only the baseline user-management serves upgraded device-management:
#   E1/E2  a binding-capable source (v1.15+) must approve and publish under that approval.
#          With a v1.14.0 source both requests must fail REVIEW_UNAVAILABLE without writes.
#   E3     after convergence, approve and publish on a fresh draft (retry the refused
#          requests on the legacy path).
#   E4     the carried approval must keep its exact binding (or remain email-only for
#          v1.14.0), then protect a successful publish. Every publish must add exactly
#          one version and consume its review.
#
# Bound controls: remove and replace the carried incarnation, then rotate only the
# approver's epoch on a separate approved draft. The same email must no longer suffice.
# For the legacy drill run with DC_BASELINE_TAG=v1.14.0. Its eight controls are:
#   N1 (E1)  the answer an approval got AFTER the roll (it went through), read as a mixed-window answer;
#   N2 (E1)  an approval PLANTED in the ledger behind a REVIEW_UNAVAILABLE answer (a path that lets an
#            approval through during the window), read in a transaction that is rolled back;
#   N3 (E2)  the answer the publish got after the roll, read as a mixed-window answer;
#   N4 (E2)  the review PLANTED as consumed behind the refusal, in a rolled-back transaction;
#   N5 (E3)  the mixed-window approval refusal, read as an approval that went through;
#   N6 (E3, E4) the mixed-window publish refusal, read as a publish that went through;
#   N7 (E3)  the legacy approval, read as one that recorded an incarnation;
#   N8 (E4)  the bound approval, read as a legacy one.
# The judges are pure, and `selftest reviewroll` feeds each one recorded good and bad evidence
# (hack/testdata/upgrade-rig-reviewroll) with no cluster.
#
# This tests older user-management with upgraded device-management, not the reverse.

rr_dir="$work/reviewroll"
rr_state="$rr_dir/state.json"
rr_before="$rr_dir/before.row"
rr_copy="rr-um-baseline"
rr_fixtures="$repo_root/hack/testdata/upgrade-rig-reviewroll"
rr_reds=""
rr_done=""

# rr_expected <source tree> prints `run` when that tree binds approvals to an incarnation and `skip`
# when it does not. Exit 2 when the tree cannot be read. Read from the served schema, not a test file.
rr_expected() {
  local schema="$1/backend/services/user-management/graphql/schema.graphql"
  [[ -s "$schema" && -r "$schema" ]] || { echo "no readable user-management schema under $1"; return 2; }
  local rc=0
  grep -Eq '^[[:space:]]*principalIncarnationStanding[[:space:]]*\(' "$schema" || rc=$?
  case "$rc" in
  0) echo run ;;
  1) echo skip ;;
  *) return 2 ;;
  esac
}

# A half-present standing API cannot support either drill. Check both the value
# returned at approval and the query used at publish, independently of the seed.
rr_source() {
  local services="$1/backend/services" gate session
  local um="$services/user-management/graphql/schema.graphql"
  grep -Eq '^[[:space:]]*approveAutomationReview[[:space:]]*\(' "$services/device-management/graphql/schema.graphql" || return 2
  grep -Eq '^[[:space:]]*principalSessionStanding[[:space:]]*\(' "$um" || return 2
  gate="$(rr_expected "$1")" || return 2
  session="$(sed -n '/^type PrincipalSessionStanding[[:space:]]*{/,/^}/p' "$um")" || return 2
  [[ "$session" == *'}' ]] || return 2
  if grep -Eq '^[[:space:]]*incarnation:[[:space:]]*String' <<<"$session"; then
    [[ "$gate" == run ]] || return 2
    echo bound
  else
    [[ "$gate" == skip ]] || return 2
    echo legacy
  fi
}

# ---- the judges. Pure: each reads only its arguments, prints one line, and returns 1 when red. ----

rr_is_num() { [[ "${1:-}" =~ ^[0-9]+$ ]]; }

# rr_answer <evidence> <field> classifies one answer apiprobe printed ({"http":N,"body":...}):
# HTTP:<n> for anything but 200, NOTGRAPHQL for a body that is not a GraphQL response,
# REFUSED:<codes> (sorted, unique) for errors with no result, PARTIAL:<codes> for errors beside a
# result, EMPTY for neither, ANSWERED for a result. Nothing when it is not evidence at all.
rr_answer() {
  jq -r --arg f "$2" 'if type != "object" then error("not an object")
    elif (.http | type) != "number" then error("no status")
    elif .http != 200 then "HTTP:\(.http)"
    elif (.body | type) != "object" or ((.body.data // {}) | type) != "object" then "NOTGRAPHQL"
    elif ((.body.errors // []) | length) > 0 then
      (if (.body.data[$f] // null) != null then "PARTIAL:" else "REFUSED:" end)
        + ([.body.errors[] | .extensions.code // "none"] | unique | join(","))
    elif (.body.data[$f] // null) == null then "EMPTY"
    else "ANSWERED" end' <<<"${1:-}" 2>/dev/null | tr -d '\r'
}

# rr_j_unavailable <label> <evidence> <field>: E1 and E2's answer. REVIEW_UNAVAILABLE and nothing else,
# over HTTP 200, with no result.
rr_j_unavailable() {
  local got
  got="$(rr_answer "${2:-}" "${3:-}")" || got=""
  case "$got" in
  REFUSED:REVIEW_UNAVAILABLE) echo "$1: refused REVIEW_UNAVAILABLE (HTTP 200), and $3 returned nothing" ;;
  ANSWERED)
    echo "$1: $3 went through, where REVIEW_UNAVAILABLE was wanted"
    return 1
    ;;
  PARTIAL:*)
    echo "$1: $3 returned a result beside the errors [${got#PARTIAL:}]"
    return 1
    ;;
  REFUSED:*)
    echo "$1: refused [${got#REFUSED:}], wanted exactly REVIEW_UNAVAILABLE"
    return 1
    ;;
  HTTP:*)
    echo "$1: HTTP ${got#HTTP:}, not a GraphQL refusal"
    return 1
    ;;
  EMPTY)
    echo "$1: no error and no result"
    return 1
    ;;
  *)
    echo "$1: the answer is not a GraphQL response"
    return 1
    ;;
  esac
}

# rr_j_approved <label> <evidence>: E3's approval went through and the review reads APPROVED.
rr_j_approved() {
  local got state
  got="$(rr_answer "${2:-}" approveAutomationReview)" || got=""
  [[ "$got" == ANSWERED ]] || { echo "$1: the approval did not go through (${got:-not a GraphQL response})"; return 1; }
  state="$(jq -r '.body.data.approveAutomationReview.state // ""' <<<"$2" 2>/dev/null | tr -d '\r')" || state=""
  [[ "$state" == APPROVED ]] || { echo "$1: the review answered state '$state', wanted APPROVED"; return 1; }
  echo "$1: approved (HTTP 200, state APPROVED)"
}

# rr_row_parts <row> splits a ledger row `<state>|<approvals JSON>` into two lines.
rr_row_parts() {
  [[ "${1:-}" == *"|"* ]] || return 1
  printf '%s\n%s\n' "${1%%|*}" "${1#*|}"
}

# rr_approvals <approvals JSON> <email> prints `<count> <matches> <incarnation or ->` for the list, where
# matches is how many approvals name that person. Nothing when the list is not a JSON array.
rr_approvals() {
  jq -rs --arg e "$2" 'if length != 1 or (.[0] | type) != "array" or $e == "" then error("invalid evidence") else .[0] |
      (.[0] | if has("incarnation") then .incarnation else "" end) as $inc |
      if $inc == "-" or ($inc | test("[^a-zA-Z0-9._-]")) then error("invalid incarnation") else
        "\(length) \([.[] | select((.sub // "" | ascii_downcase) == ($e | ascii_downcase))] | length) \(if $inc == "" then "-" else $inc end)"
      end end' <<<"${1:-}" 2>/dev/null | tr -d '\r'
}

# rr_j_nothing_recorded <label> <row>: E1's ledger. Still RAN, with no approval.
rr_j_nothing_recorded() {
  local parts state n
  parts="$(rr_row_parts "${2:-}")" || { echo "$1: the review was not read from the ledger"; return 1; }
  state="$(sed -n 1p <<<"$parts")"
  n="$(jq -r 'if type == "array" then length else error("x") end' <<<"$(sed -n '2,$p' <<<"$parts")" 2>/dev/null | tr -d '\r')" || n=""
  rr_is_num "$n" || { echo "$1: the review's approvals are not a list"; return 1; }
  [[ "$state" == RAN && "$n" == 0 ]] || { echo "$1: the ledger reads $state with $n approval(s), wanted RAN with none"; return 1; }
  echo "$1: the review is still RAN with no approval recorded"
}

# rr_j_nothing_published <label> <versions before> <versions after> <row>: E2's ledger. No version
# written, and the review still APPROVED (not consumed).
rr_j_nothing_published() {
  local state
  rr_is_num "${2:-}" && rr_is_num "${3:-}" || { echo "$1: a version count is not a number (before '${2:-}', after '${3:-}')"; return 1; }
  ((${2} >= 1)) || { echo "$1: the profile had no version before the publish, so it was never protected"; return 1; }
  [[ "$2" == "$3" ]] || { echo "$1: the profile went from $2 to $3 version(s)"; return 1; }
  state="$(rr_row_parts "${4:-}" | sed -n 1p)"
  [[ "$state" == APPROVED ]] || { echo "$1: the review reads '${state:-unread}', wanted APPROVED (not consumed)"; return 1; }
  echo "$1: still $3 version(s), and the review is still APPROVED"
}

# rr_j_published <label> <evidence> <versions before> <versions after> <row>: E3 and E4's publish went
# through, wrote exactly one version, and consumed the review.
rr_j_published() {
  local got version state
  got="$(rr_answer "${2:-}" publishDeviceProfile)" || got=""
  [[ "$got" == ANSWERED ]] || { echo "$1: the publish did not go through (${got:-not a GraphQL response})"; return 1; }
  version="$(jq -r '.body.data.publishDeviceProfile.version // ""' <<<"$2" 2>/dev/null | tr -d '\r')" || version=""
  rr_is_num "$version" || { echo "$1: the publish returned no version number"; return 1; }
  rr_is_num "${3:-}" && rr_is_num "${4:-}" || { echo "$1: a version count is not a number (before '${3:-}', after '${4:-}')"; return 1; }
  (($3 >= 1)) || { echo "$1: the profile had no protected version"; return 1; }
  ((${4} == ${3} + 1)) || { echo "$1: the profile went from $3 to $4 version(s), wanted exactly one more"; return 1; }
  # Versions are allocated MAX+1 from 1, so the new one is the persisted count: a publish that
  # reports a version the database did not write is not the publish that was measured.
  ((version == ${4})) || { echo "$1: the publish reported version $version but the profile now holds $4 version(s)"; return 1; }
  state="$(rr_row_parts "${5:-}" | sed -n 1p)"
  [[ "$state" == CONSUMED ]] || { echo "$1: the review reads '${state:-unread}', wanted CONSUMED"; return 1; }
  echo "$1: published version $version ($3 -> $4 versions), and the review is CONSUMED"
}

# rr_j_bound <label> <row> <approver>: an incarnation-capable release. APPROVED, one
# approval, by that person, carrying an incarnation in user-management's shape (inc1.<base64url>).
rr_j_bound() {
  local parts state a n m inc
  parts="$(rr_row_parts "${2:-}")" || { echo "$1: the review was not read from the ledger"; return 1; }
  state="$(sed -n 1p <<<"$parts")"
  a="$(rr_approvals "$(sed -n '2,$p' <<<"$parts")" "${3:-}")" || a=""
  [[ -n "$a" ]] || { echo "$1: the review's approvals are not a list"; return 1; }
  read -r n m inc <<<"$a"
  [[ "$state" == APPROVED ]] || { echo "$1: the review reads $state, wanted APPROVED"; return 1; }
  [[ "$n" == 1 && "$m" == 1 ]] || { echo "$1: $n approval(s), $m by ${3:-the approver}; wanted exactly one, by them"; return 1; }
  # Raw URL-safe encoding of a SHA-256 digest, including the final four data bits.
  [[ "$inc" =~ ^inc1\.[A-Za-z0-9_-]{42}[AEIMQUYcgkosw048]$ ]] ||
    { echo "$1: missing or invalid approval incarnation"; return 1; }
  echo "$1: APPROVED by ${3}, bound to incarnation ${inc:0:12}..."
}

# rr_j_legacy <label> <row> <approver>: an approval the previous release recorded. APPROVED, one
# approval, by that person, and NO incarnation: it is the email-checked kind.
rr_j_legacy() {
  local parts state a n m inc
  parts="$(rr_row_parts "${2:-}")" || { echo "$1: the review was not read from the ledger"; return 1; }
  state="$(sed -n 1p <<<"$parts")"
  a="$(rr_approvals "$(sed -n '2,$p' <<<"$parts")" "${3:-}")" || a=""
  [[ -n "$a" ]] || { echo "$1: the review's approvals are not a list"; return 1; }
  read -r n m inc <<<"$a"
  [[ "$state" == APPROVED ]] || { echo "$1: the review reads $state, wanted APPROVED"; return 1; }
  [[ "$n" == 1 && "$m" == 1 ]] || { echo "$1: $n approval(s), $m by ${3:-the approver}; wanted exactly one, by them"; return 1; }
  [[ "$inc" == - ]] || { echo "$1: the approval records incarnation ${inc:0:12}..., so it is not a legacy approval"; return 1; }
  echo "$1: APPROVED by ${3}, with no incarnation (checked by email)"
}

# rr_j_carried <label> <before> <after> <approver>. A valid but different
# incarnation would authorize a different person holding the same email.
rr_j_carried() {
  local reason
  reason="$(rr_j_bound "$1 before" "$2" "$4")" || { echo "$reason"; return 1; }
  reason="$(rr_j_bound "$1 after" "$3" "$4")" || { echo "$reason"; return 1; }
  jq -es 'length == 2 and .[0][0].incarnation == .[1][0].incarnation' \
    <<<"${2#*|} ${3#*|}" >/dev/null || { echo "$1: the carried incarnation changed"; return 1; }
  echo "$1: the same approver and incarnation survived"
}

# rr_j_rotated <label> <answer> <versions before> <versions after> <review>
rr_j_rotated() {
  local got
  got="$(rr_answer "$2" publishDeviceProfile)" || got=""
  [[ "$got" == REFUSED:APPROVER_NO_LONGER_QUALIFIES ]] ||
    { echo "$1: wanted only APPROVER_NO_LONGER_QUALIFIES, got ${got:-no answer}"; return 1; }
  rr_j_nothing_published "$1: refused APPROVER_NO_LONGER_QUALIFIES" "$3" "$4" "$5"
}

rr_j_controls() {
  local want
  case "$1" in
  legacy) want=N7,N8,N2,N4,N1,N5,N3,N6 ;;
  bound) want=removed,replaced,rotated ;;
  *) echo "unknown review capability '$1'"; return 1 ;;
  esac
  [[ "$2" == "$want" ]] || { echo "$1: controls [$2], wanted [$want]"; return 1; }
  echo "$1 controls went red as expected [$want]"
}

# rr_j_rounds <capability> <rounds that completed>: the controls prove the judges can fail, not that
# the positive rounds ran, so the verdict also names every round that did.
rr_j_rounds() {
  case "$1" in
  legacy) echo "legacy: its roll is judged by its own N1-N8 controls"; return 0 ;;
  bound) ;;
  *) echo "unknown review capability '$1'"; return 1 ;;
  esac
  [[ "$2" == mixed,after,rotated ]] || { echo "bound: rounds [$2], wanted [mixed,after,rotated]"; return 1; }
  echo "bound rounds ran [mixed,after,rotated]"
}

# rr_bound_roll <tenant> <approver> <profile>: the mixed-window round, the window's close, and the
# round after convergence. Its own function so the self-test can prove neither is omitted.
rr_bound_roll() {
  rr_open_window
  rr_round mixed "$1" "$2" "$3"
  rr_close_window
  rr_round after "$1" "$2" "$3"
}

# ---- the SQL the phase reads its verdicts from. Pure. ----

rr_row_sql() {
  printf "SELECT state || '|' || approvals::text FROM \"device-management\".automation_reviews WHERE tenant_id = '%s' AND token = '%s'" "$1" "$2"
}
rr_versions_sql() {
  printf "SELECT count(*) FROM \"device-management\".device_profile_versions v JOIN \"device-management\".device_profiles p ON p.id = v.device_profile_id AND p.tenant_id = v.tenant_id WHERE p.tenant_id = '%s' AND p.token = '%s' AND p.deleted_at IS NULL" "$1" "$2"
}
# rr_plant_approval_sql <tenant> <review> <approver>: the N2 defect, an approval written to the ledger.
rr_plant_approval_sql() {
  au_planted_sql "UPDATE \"device-management\".automation_reviews SET state = 'APPROVED', approvals = '[{\"sub\":\"$3\",\"at\":\"2026-01-01T00:00:00Z\"}]'::jsonb WHERE tenant_id = '$1' AND token = '$2'" \
    "$(rr_row_sql "$1" "$2")"
}
# rr_plant_consumed_sql <tenant> <review>: the N4 defect, the review consumed.
rr_plant_consumed_sql() {
  au_planted_sql "UPDATE \"device-management\".automation_reviews SET state = 'CONSUMED' WHERE tenant_id = '$1' AND token = '$2'" \
    "$(rr_row_sql "$1" "$2")"
}

# Change only the throwaway approver's epoch. Require the same enabled, unscoped
# tenant-admin who just qualified. Return a count, never the epoch itself.
rr_rotate_sql() {
  [[ "$2" =~ ^rvroll-[a-f0-9]+@apiprobe\.invalid$ && "$1" =~ ^[A-Za-z0-9_-]+$ ]] || return 1
  cat <<SQL
WITH rotated AS (
  UPDATE "user-management".iam_identities i SET session_epoch = gen_random_uuid()::text
  FROM "user-management".iam_memberships m
  JOIN "user-management".iam_membership_tenant_roles mr ON mr.membership_id = m.id
  JOIN "user-management".iam_roles r ON r.id = mr.role_id
  WHERE i.email = '$2' AND i.enabled AND i.deleted_at IS NULL AND i.session_epoch <> ''
    AND m.identity_id = i.id AND m.tenant_id = '$1' AND m.enabled AND m.deleted_at IS NULL
    AND (m.scope IS NULL OR m.scope = 'null'::jsonb)
    AND r.token = 'tenant-admin' AND r.tenant_id IS NULL AND r.deleted_at IS NULL
  RETURNING i.id
)
SELECT count(*) FROM rotated;
SQL
}

# ---- everything below reads or changes the cluster. ----

rr_green() {
  local stage="$1" line
  shift
  line="$("$@")" || fail "REVIEW ROLL $stage FAILED — $line"
  note "$stage: $line ✓"
}

rr_red() {
  local control="$1" line
  shift
  if line="$("$@")"; then
    fail "THE CONTROL $control DID NOT FAIL: $line
The judge read a planted defect as a pass, so its green in this run says nothing."
  fi
  [[ -n "$line" ]] || fail "the control $control went red without saying why"
  note "control $control: red, as designed — $line"
  rr_reds+="${rr_reds:+,}$control"
}

# rr_probe <step> [args...] runs one apiprobe reviewroll step and prints what it printed.
rr_probe() {
  local step="$1" out rc=0
  shift
  out="$("$apiprobe" reviewroll "$step" --server "$api_server" --scheme "$api_scheme" --receipt "$receipt" \
    --state "$rr_state" "$@")" || rc=$?
  [[ "$rc" == 0 ]] || fail "apiprobe reviewroll $step failed (exit $rc): this is the phase failing to RUN, not a finding"
  printf '%s' "$out"
}

rr_row() { au_sql "$(rr_row_sql "$1" "$2")"; }
rr_versions() { au_sql "$(rr_versions_sql "$1" "$2")"; }

# Verify the Service has actually converged to the expected pods before probing.
rr_routes() {
  local svc ips eps deadline=$((SECONDS + 120))
  svc="$(au_k get services -l "devicechain.io/functional-area=user-management" -o jsonpath='{.items[0].metadata.name}')"
  [[ -n "$svc" ]] || fail "this instance has no user-management Service"
  while :; do
    # The pod set is read again every pass: a pod replaced during convergence must be
    # compared by its replacement's address, not waited for until the deadline.
    ips="$(au_pod_ips "$1")"
    eps="$(au_endpoint_ips "$svc")"
    au_j_routes_only "$svc" "$eps" "$ips" >/dev/null && break
    ((SECONDS < deadline)) || break
    sleep 3
  done
  rr_green window au_j_routes_only "$svc" "$eps" "$ips"
}

rr_open_window() {
  au_copy user-management "$rr_copy"
  au_scale_um_to_zero
  rr_routes "$oldpod_label=$rr_copy"
  note "window open: only the $baseline_tag user-management copy serves upgraded device-management"
}

# rr_close_window removes the baseline copy, waits until none of its pods is left, and brings the
# upgraded user-management back. Called by au_cleanup's restore on a failure as well.
rr_close_window() {
  local deadline left
  au_restore_um
  oldpod_cleanup "$rr_copy"
  deadline=$((SECONDS + 180))
  while :; do
    left="$(au_k get pods -l "$oldpod_label=$rr_copy" -o name 2>/dev/null)" || left="unreadable"
    [[ -z "$left" || $SECONDS -ge $deadline ]] && break
    sleep 3
  done
  [[ -z "$left" ]] || fail "the $baseline_tag user-management copy did not stop ($left), so who answers after the roll cannot be said"
  au_names=()
  rr_routes "devicechain.io/functional-area=user-management,!$oldpod_label"
}

cmd_reviewroll_seed() {
  need jq
  need kubectl
  resolve_baseline_tag
  local gate rc admin_pw source_kind tenant approver review row
  rc=0
  gate="$(rr_expected "$repo_root")" || rc=$?
  [[ "$rc" == 0 ]] || fail "cannot tell whether this tree binds review approvals: $gate"
  if [[ "$gate" == skip ]]; then
    say "REVIEW ROLL SEED — SKIPPED BY NAME: this tree's user-management serves no principalIncarnationStanding, so
approvals are not bound and there is no roll window to judge"
    mark_upgrade_phase_skipped
    return 0
  fi
  [[ -s "$receipt" ]] || fail "$receipt is missing; run 'up' first"
  [[ ! -s "$ran_file" ]] || fail "this instance was already upgraded in this session ($(cat "$ran_file")): the carried approval
must be recorded by $baseline_tag, so run 'reviewroll-seed' between 'up' and 'upgrade'"
  source_kind="$(rr_source "$baseline_src")" || fail "cannot establish $baseline_tag review capabilities"
  load_cluster_target
  [[ -x "$apiprobe" ]] || build_apiprobe
  say "REVIEW ROLL SEED — $baseline_tag records an automation-review approval before the upgrade"
  mkdir -p "$rr_dir"
  chmod 700 "$rr_dir"
  rm -f "${rr_dir:?}"/*
  admin_pw="$(superuser_password)" || fail "could not settle the superuser password the baseline seeded"
  DC_ADMIN_PASSWORD="$admin_pw" rr_probe seed
  printf '\n'
  [[ -s "$rr_state" ]] || fail "the seed reported success but wrote no state at $rr_state"
  tenant="$(jq -er '.tenant' "$receipt" | tr -d '\r')"
  approver="$(jq -er '.approver.email' "$rr_state" | tr -d '\r')"
  review="$(jq -er '.legacy.review' "$rr_state" | tr -d '\r')"
  au_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$au_pg" automation_reviews)"
  row="$(rr_row "$tenant" "$review")"
  rr_green E4 "rr_j_$source_kind" "$baseline_tag seed" "$row" "$approver"
  printf '%s\n' "$row" >"$rr_before" || fail "could not save the pre-upgrade approval"
  say "REVIEW ROLL SEEDED — saved the $source_kind approval recorded by $baseline_tag"
}

# v1.14.0: approval and publish need distinct reviews so both refusals can
# be retried unchanged. The live N1-N8 controls belong only to this branch.
rr_legacy_roll() {
  local tenant="$1" approver="$2" row_a="$3" bound_p="$4" bound_r pending
  local row_b row_c v_before v_mixed v_after planted
  local ev_mixed_approve ev_mixed_publish ev_after_approve ev_after_publish row_b_mixed

  # The bound approval, made with every pod upgraded.
  rr_probe bind
  printf '\n'
  bound_r="$(jq -r '.bound.review' "$rr_state" | tr -d '\r')"
  pending="$(jq -r '.bound.pending' "$rr_state" | tr -d '\r')"
  row_b="$(rr_row "$tenant" "$bound_r")"
  rr_green E3 rr_j_bound "an approval made after the upgrade" "$row_b" "$approver"
  rr_red N7 rr_j_bound "N7: the $baseline_tag approval read as a bound one" "$row_a" "$approver"
  rr_red N8 rr_j_legacy "N8: the bound approval read as a legacy one" "$row_b" "$approver"

  rr_open_window

  ev_mixed_approve="$(rr_probe approve)"
  printf '%s\n' "$ev_mixed_approve" >"$rr_dir/mixed-approve.json"
  row_c="$(rr_row "$tenant" "$pending")"
  rr_green E1 rr_j_unavailable "approve while mixed" "$ev_mixed_approve" approveAutomationReview
  rr_green E1 rr_j_nothing_recorded "the ledger while mixed" "$row_c"
  planted="$(au_sql "$(rr_plant_approval_sql "$tenant" "$pending" "$approver")")"
  rr_red N2 rr_j_nothing_recorded "N2: an approval planted behind the refusal" "$planted"

  v_before="$(rr_versions "$tenant" "$bound_p")"
  ev_mixed_publish="$(rr_probe publish --profile bound)"
  printf '%s\n' "$ev_mixed_publish" >"$rr_dir/mixed-publish.json"
  v_mixed="$(rr_versions "$tenant" "$bound_p")"
  row_b_mixed="$(rr_row "$tenant" "$bound_r")"
  rr_green E2 rr_j_unavailable "protected publish while mixed" "$ev_mixed_publish" publishDeviceProfile
  rr_green E2 rr_j_nothing_published "the profile while mixed" "$v_before" "$v_mixed" "$row_b_mixed"
  planted="$(au_sql "$(rr_plant_consumed_sql "$tenant" "$bound_r")")"
  rr_red N4 rr_j_nothing_published "N4: the review planted as consumed" "$v_before" "$v_mixed" "$planted"

  rr_close_window
  note "window closed: the upgraded user-management serves again, and no $baseline_tag copy is left"

  # E3: the same requests after the roll.
  ev_after_approve="$(rr_probe approve)"
  printf '%s\n' "$ev_after_approve" >"$rr_dir/after-approve.json"
  rr_green E3 rr_j_approved "approve after the roll" "$ev_after_approve"
  rr_green E3 rr_j_bound "the approval made after the roll" "$(rr_row "$tenant" "$pending")" "$approver"
  rr_red N1 rr_j_unavailable "N1: the after-roll approval read as a mixed-window answer" "$ev_after_approve" approveAutomationReview
  rr_red N5 rr_j_approved "N5: the mixed-window refusal read as an approval" "$ev_mixed_approve"

  ev_after_publish="$(rr_probe publish --profile bound)"
  printf '%s\n' "$ev_after_publish" >"$rr_dir/after-publish.json"
  v_after="$(rr_versions "$tenant" "$bound_p")"
  rr_green E3 rr_j_published "protected publish after the roll" "$ev_after_publish" "$v_mixed" "$v_after" "$(rr_row "$tenant" "$bound_r")"
  rr_red N3 rr_j_unavailable "N3: the after-roll publish read as a mixed-window answer" "$ev_after_publish" publishDeviceProfile
  rr_red N6 rr_j_published "N6: the mixed-window publish refusal read as a publish" "$ev_mixed_publish" "$v_before" "$v_mixed" "$row_b_mixed"
}

rr_preservation_controls() {
  local removed replaced
  removed="$(jq -c 'del(.[0].incarnation)' <<<"${2#*|}" | tr -d '\r')"
  replaced="$(jq -c '.[0].incarnation |=
    ((if startswith("inc1.A") then "inc1.B" else "inc1.A" end) + .[6:])' <<<"${2#*|}" | tr -d '\r')"
  # Both defects must be well-formed, so a failed plant cannot count as a red.
  rr_green removed rr_j_legacy "control without binding" "APPROVED|$removed" "$3"
  rr_green replaced rr_j_bound "control with another binding" "APPROVED|$replaced" "$3"
  rr_red removed rr_j_carried "missing binding" "$1" "APPROVED|$removed" "$3"
  rr_red replaced rr_j_carried "different binding" "$1" "APPROVED|$replaced" "$3"
}

# Each round edits the draft, then approves and publishes the SAME fresh review.
rr_round() {
  local phase="$1" tenant="$2" approver="$3" profile="$4"
  local review ev row before after sql approval=E3 publish=E3
  case "$phase" in
  mixed) approval=E1; publish=E2 ;;
  after) ;;
  rotated) approval=rotated; publish=rotated ;;
  *) fail "unknown review round '$phase'" ;;
  esac
  rr_probe fresh
  review="$(jq -er '.bound.review' "$rr_state" | tr -d '\r')"
  rr_green "$approval" rr_j_nothing_recorded "$phase fresh review" "$(rr_row "$tenant" "$review")"
  ev="$(rr_probe approve)"
  printf '%s\n' "$ev" >"$rr_dir/$phase-approve.json"
  rr_green "$approval" rr_j_approved "$phase approval" "$ev"
  row="$(rr_row "$tenant" "$review")"
  rr_green "$approval" rr_j_bound "$phase ledger" "$row" "$approver"
  if [[ "$phase" == rotated ]]; then
    sql="$(rr_rotate_sql "$tenant" "$approver")" || fail "unexpected rotation fixture"
    [[ "$(au_sql "$sql")" == 1 ]] || fail "did not rotate exactly one qualifying approver"
  fi
  before="$(rr_versions "$tenant" "$profile")"
  ev="$(rr_probe publish --profile bound)"
  printf '%s\n' "$ev" >"$rr_dir/$phase-publish.json"
  after="$(rr_versions "$tenant" "$profile")"
  row="$(rr_row "$tenant" "$review")"
  if [[ "$phase" == rotated ]]; then
    rr_green rotated rr_j_rotated "publish after rotation" "$ev" "$before" "$after" "$row"
    rr_red rotated rr_j_published "stale approval" "$ev" "$before" "$after" "$row"
  else
    rr_green "$publish" rr_j_published "$phase protected publish" "$ev" "$before" "$after" "$row"
  fi
  rr_done+="${rr_done:+,}$phase"
}

cmd_reviewroll() {
  need kubectl
  need jq
  resolve_baseline_tag
  local gate rc tenant approver legacy_p legacy_r bound_p source_kind before row_a ev v_before
  rc=0
  gate="$(rr_expected "$repo_root")" || rc=$?
  [[ "$rc" == 0 ]] || fail "cannot tell whether this tree binds review approvals: $gate"
  if [[ "$gate" == skip ]]; then
    say "REVIEW ROLL — SKIPPED BY NAME: this tree does not bind approvals to an incarnation"
    mark_upgrade_phase_skipped
    return 0
  fi
  say "REVIEW ROLL — review approval and protected publish while a $baseline_tag user-management serves an upgraded device-management"
  [[ -s "$rr_state" ]] || fail "no review-roll state at $rr_state: run 'reviewroll-seed' between 'up' and 'upgrade' ('all' does)"
  [[ -s "$ran_file" && "$(cat "$ran_file")" == "data $baseline_tag" ]] ||
    fail "the data drill has not upgraded this instance from $baseline_tag in this session; run 'upgrade' first"
  load_cluster_target
  [[ -x "$apiprobe" ]] || build_apiprobe
  tenant="$(jq -r '.tenant' "$receipt" | tr -d '\r')"
  approver="$(jq -r '.approver.email' "$rr_state" | tr -d '\r')"
  legacy_p="$(jq -r '.legacy.profile' "$rr_state" | tr -d '\r')"
  legacy_r="$(jq -r '.legacy.review' "$rr_state" | tr -d '\r')"
  bound_p="$(jq -r '.bound.profile' "$rr_state" | tr -d '\r')"
  au_um_deploy="$(au_live_deploy user-management)"
  [[ -n "$au_um_deploy" ]] || fail "this instance runs no user-management Deployment"
  au_pg="$(pg_pod)"
  rdb_db="$(rdb_database "$au_pg" automation_reviews)"
  rr_reds=""
  rr_done=""
  trap au_cleanup EXIT

  source_kind="$(rr_source "$baseline_src")" || fail "cannot establish $baseline_tag review capabilities"
  [[ -s "$rr_before" ]] || fail "missing pre-upgrade approval at $rr_before"
  before="$(<"$rr_before")"
  row_a="$(rr_row "$tenant" "$legacy_r")"
  case "$source_kind" in
  legacy)
    rr_green E4 rr_j_legacy "$baseline_tag seed" "$before" "$approver"
    rr_green E4 rr_j_legacy "the $baseline_tag approval after the upgrade" "$row_a" "$approver"
    rr_legacy_roll "$tenant" "$approver" "$row_a" "$bound_p"
    ;;
  bound)
    rr_green E4 rr_j_carried "$baseline_tag approval" "$before" "$row_a" "$approver"
    rr_preservation_controls "$before" "$row_a" "$approver"
    rr_bound_roll "$tenant" "$approver" "$bound_p"
    ;;
  *) fail "unknown review capability '$source_kind'" ;;
  esac

  # Publish on the carried approval before rotating this person's incarnation.
  v_before="$(rr_versions "$tenant" "$legacy_p")"
  ev="$(rr_probe publish --profile legacy)"
  printf '%s\n' "$ev" >"$rr_dir/legacy-publish.json"
  rr_green E4 rr_j_published "publish on the $baseline_tag approval" "$ev" "$v_before" "$(rr_versions "$tenant" "$legacy_p")" "$(rr_row "$tenant" "$legacy_r")"

  if [[ "$source_kind" == bound ]]; then
    rr_round rotated "$tenant" "$approver" "$bound_p"
  fi
  au_cleanup
  trap - EXIT
  rr_green controls rr_j_controls "$source_kind" "$rr_reds"
  rr_green rounds rr_j_rounds "$source_kind" "$rr_done"
  if [[ "$source_kind" == bound ]]; then
    say "REVIEW ROLL — approved and published with $baseline_tag and again after convergence.
The carried binding survived and published. Removal, replacement and rotation controls passed."
  else
    say "REVIEW ROLL — $baseline_tag refused both mixed requests REVIEW_UNAVAILABLE without writes.
Both succeeded after convergence, the email-only approval published and N1-N8 went red."
  fi
}

# selftest_reviewroll feeds every judge recorded good and bad evidence, with no cluster.
selftest_reviewroll() {
  say "SELF-TEST: the reviewroll phase"
  local f="$rr_fixtures" d e good_c row_ran row_bound row_legacy row_two row_other row_consumed
  local schema changed refusal
  [[ -d "$f" ]] || fail "SELF-TEST FAILED: no review-roll fixtures at $f"

  # The gate, from planted trees and this one.
  d="$(mktemp -d)"
  mkdir -p "$d/on/backend/services/user-management/graphql" "$d/off/backend/services/user-management/graphql"
  printf 'type Query {\n    principalIncarnationStanding(\n        x: String\n    ): Boolean\n}\n' \
    >"$d/on/backend/services/user-management/graphql/schema.graphql"
  printf 'type Query {\n    principalStanding(x: String): Boolean\n    # principalIncarnationStanding(\n}\n' \
    >"$d/off/backend/services/user-management/graphql/schema.graphql"
  [[ "$(rr_expected "$d/on")" == run ]] || fail "SELF-TEST FAILED: a tree serving principalIncarnationStanding did not run the phase"
  [[ "$(rr_expected "$d/off")" == skip ]] || fail "SELF-TEST FAILED: a tree that only mentions it in a comment ran the phase"
  e=0; rr_expected "$d/none" >/dev/null || e=$?
  [[ "$e" == 2 ]] || fail "SELF-TEST FAILED: a missing tree was given a gate (rc=$e)"
  [[ "$(rr_expected "$repo_root")" == run ]] || fail "SELF-TEST FAILED: this tree, which binds approvals, does not run the phase"
  for e in on off; do
    mkdir -p "$d/$e/backend/services/device-management/graphql"
    echo '    approveAutomationReview(' >"$d/$e/backend/services/device-management/graphql/schema.graphql"
    schema="$d/$e/backend/services/user-management/graphql/schema.graphql"
    printf '    principalSessionStanding(\ntype PrincipalSessionStanding {\n    qualifies: Boolean!\n' >>"$schema"
    if [[ "$e" == on ]]; then
      rr_source "$d/on" >/dev/null && fail "SELF-TEST FAILED: incomplete session standing selected a branch"
      echo '    incarnation: String' >>"$schema"
    fi
    echo '}' >>"$schema"
  done
  [[ "$(rr_source "$d/on")" == bound && "$(rr_source "$repo_root")" == bound ]] || fail "SELF-TEST FAILED: capable source missed"
  [[ "$(rr_source "$d/off")" == legacy ]] || fail "SELF-TEST FAILED: legacy source missed"
  printf '    principalIncarnationStanding(\n' >>"$schema"
  rr_source "$d/off" >/dev/null && fail "SELF-TEST FAILED: partial standing API selected a branch"
  rr_source "$d/none" >/dev/null 2>&1 && fail "SELF-TEST FAILED: missing source selected a branch"
  rm -rf "$d"
  note "source capability distinguishes bound and legacy, rejecting missing or partial evidence ✓"

  au_j_routes_only um '10.0.0.1' '10.0.0.1' >/dev/null || fail "SELF-TEST FAILED: isolated UM refused"
  for e in '' '10.0.0.2' '10.0.0.1 10.0.0.2'; do
    au_j_routes_only um "$e" '10.0.0.1' >/dev/null && fail "SELF-TEST FAILED: wrong UM endpoints accepted"
  done

  # E1/E2's answer judge.
  rr_j_unavailable t "$(cat "$f/approve-unavailable.json")" approveAutomationReview >/dev/null ||
    fail "SELF-TEST FAILED: a REVIEW_UNAVAILABLE approval answer was not green"
  rr_j_unavailable t "$(cat "$f/publish-unavailable.json")" publishDeviceProfile >/dev/null ||
    fail "SELF-TEST FAILED: a REVIEW_UNAVAILABLE publish answer was not green"
  for e in approve-approved approve-http500 approve-internal approve-not-a-person approve-empty approve-partial approve-unavailable-with-another approve-not-graphql; do
    rr_j_unavailable t "$(cat "$f/$e.json")" approveAutomationReview >/dev/null &&
      fail "SELF-TEST FAILED: rr_j_unavailable read $e.json as REVIEW_UNAVAILABLE"
  done
  for e in publish-published publish-no-longer-qualifies; do
    rr_j_unavailable t "$(cat "$f/$e.json")" publishDeviceProfile >/dev/null &&
      fail "SELF-TEST FAILED: rr_j_unavailable read $e.json as REVIEW_UNAVAILABLE"
  done
  rr_j_unavailable t "$(cat "$f/approve-unavailable.json")" publishDeviceProfile >/dev/null ||
    fail "SELF-TEST FAILED: the refusal judge depends on the field name for a refusal with no result"
  rr_j_unavailable t "" approveAutomationReview >/dev/null && fail "SELF-TEST FAILED: no evidence read as REVIEW_UNAVAILABLE"
  rr_j_unavailable t "not json" approveAutomationReview >/dev/null && fail "SELF-TEST FAILED: non-JSON read as REVIEW_UNAVAILABLE"
  note "E1/E2: only an HTTP 200 REVIEW_UNAVAILABLE with no result is green; a success, a 500, another code, a partial result or none are red ✓"

  # E3's approval judge.
  rr_j_approved t "$(cat "$f/approve-approved.json")" >/dev/null || fail "SELF-TEST FAILED: an approval that went through was not green"
  for e in approve-unavailable approve-http500 approve-not-a-person approve-empty approve-ran approve-partial; do
    rr_j_approved t "$(cat "$f/$e.json")" >/dev/null && fail "SELF-TEST FAILED: rr_j_approved read $e.json as an approval"
  done
  note "E3: only a result in state APPROVED reads as an approval ✓"

  # The ledger rows.
  row_ran="$(cat "$f/row-ran.txt")"
  row_bound="$(cat "$f/row-bound.txt")"
  row_legacy="$(cat "$f/row-legacy.txt")"
  row_two="$(cat "$f/row-two-approvals.txt")"
  row_other="$(cat "$f/row-other-approver.txt")"
  row_consumed="$(cat "$f/row-consumed.txt")"
  good_c="rvroll-1@apiprobe.invalid"
  rr_j_nothing_recorded t "$row_ran" >/dev/null || fail "SELF-TEST FAILED: a pending review with no approval was not green"
  for e in "$row_bound" "$row_legacy" "$(cat "$f/row-ran-with-approval.txt")" "" "RAN|not json" "RAN|{}"; do
    rr_j_nothing_recorded t "$e" >/dev/null && fail "SELF-TEST FAILED: rr_j_nothing_recorded read '$e' as nothing recorded"
  done
  note "E1: the ledger is green only while the review is RAN with an empty approval list ✓"

  rr_j_nothing_published t 1 1 "$row_bound" >/dev/null || fail "SELF-TEST FAILED: an unpublished, unconsumed review was not green"
  rr_j_nothing_published t 1 2 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: a written version read as nothing published"
  rr_j_nothing_published t 1 1 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: a consumed review read as nothing published"
  rr_j_nothing_published t 0 0 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: a profile with no version read as protected and unpublished"
  rr_j_nothing_published t "" 1 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: an unread count read as nothing published"
  rr_j_nothing_published t 1 1 "" >/dev/null && fail "SELF-TEST FAILED: an unread review read as unconsumed"
  note "E2: the ledger is green only with the version count unchanged and the review still APPROVED ✓"

  rr_j_published t "$(cat "$f/publish-published.json")" 1 2 "$row_consumed" >/dev/null ||
    fail "SELF-TEST FAILED: a publish that wrote one version and consumed the review was not green"
  rr_j_published t "$(cat "$f/publish-unavailable.json")" 1 2 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: a refusal read as published"
  rr_j_published t "$(cat "$f/publish-no-longer-qualifies.json")" 1 2 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: APPROVER_NO_LONGER_QUALIFIES read as published"
  rr_j_published t "$(cat "$f/publish-published.json")" 0 1 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: initial publish counted as protected"
  rr_j_published t "$(cat "$f/publish-published.json")" 1 1 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: a publish that wrote no version read as published"
  rr_j_published t "$(cat "$f/publish-published.json")" 1 3 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: a publish that wrote two versions read as one"
  rr_j_published t "$(cat "$f/publish-published.json")" 1 2 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: a publish that left the review APPROVED read as consuming it"
  note "E3/E4: a publish is green only with a version returned, exactly one more version, and the review CONSUMED ✓"

  rr_j_bound t "$row_bound" "$good_c" >/dev/null || fail "SELF-TEST FAILED: an approval with an incarnation was not read as bound"
  rr_j_bound t "$row_bound" "RVROLL-1@APIPROBE.INVALID" >/dev/null || fail "SELF-TEST FAILED: the approver's email was compared case-sensitively"
  for e in "$row_legacy" "$row_two" "$row_other" "$(cat "$f/row-bad-incarnation.txt")" "$(cat "$f/row-empty-incarnation.txt")" "$row_ran" "$row_consumed" ""; do
    rr_j_bound t "$e" "$good_c" >/dev/null && fail "SELF-TEST FAILED: rr_j_bound read '$e' as a bound approval"
  done
  rr_j_legacy t "$row_legacy" "$good_c" >/dev/null || fail "SELF-TEST FAILED: an approval with no incarnation was not read as legacy"
  rr_j_legacy t "$(cat "$f/row-empty-incarnation.txt")" "$good_c" >/dev/null || fail "SELF-TEST FAILED: an empty incarnation was not read as legacy"
  for e in "$row_bound" "$row_two" "$row_other" "$row_ran" "$row_consumed" "" "APPROVED|null" \
    'APPROVED|[{"sub":"rvroll-1@apiprobe.invalid","incarnation":"-"}]' \
    'APPROVED|[{"sub":"rvroll-1@apiprobe.invalid","incarnation":false}]'; do
    rr_j_legacy t "$e" "$good_c" >/dev/null && fail "SELF-TEST FAILED: rr_j_legacy read '$e' as a legacy approval"
  done
  note "E3/E4: bound and legacy are told apart by the incarnation alone, and both need exactly one approval by the approver ✓"

  changed="${row_bound/inc1.m/inc1.A}"
  rr_j_bound t "$changed" "$good_c" >/dev/null || fail "SELF-TEST FAILED: replacement is malformed"
  rr_j_bound t "${row_bound/KjB0/KjB}" "$good_c" >/dev/null && fail "SELF-TEST FAILED: short incarnation accepted"
  rr_j_carried t "$row_bound" "$row_bound" "$good_c" >/dev/null || fail "SELF-TEST FAILED: intact binding rejected"
  for e in "$changed" "$row_legacy" "$row_two" "$row_other" "$row_consumed" ""; do
    rr_j_carried t "$row_bound" "$e" "$good_c" >/dev/null && fail "SELF-TEST FAILED: bad carried row accepted: $e"
    rr_j_carried t "$e" "$row_bound" "$good_c" >/dev/null && fail "SELF-TEST FAILED: bad seed accepted: $e"
  done
  (rr_reds=""; rr_preservation_controls "$row_bound" "$row_bound" "$good_c"
    [[ "$rr_reds" == removed,replaced ]] || fail "SELF-TEST FAILED: missing preservation controls")
  refusal="$(cat "$f/publish-no-longer-qualifies.json")"
  rr_j_rotated t "$refusal" 2 2 "$row_bound" >/dev/null || fail "SELF-TEST FAILED: correct rotation refusal rejected"
  rr_j_rotated t "${refusal/200/500}" 2 2 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: HTTP 500 accepted after rotation"
  rr_j_rotated t "$(jq '.body.data.publishDeviceProfile.version = 3' <<<"$refusal")" 2 2 "$row_bound" >/dev/null &&
    fail "SELF-TEST FAILED: partial success accepted after rotation"
  for e in publish-published publish-unavailable approve-http500 approve-partial approve-empty; do
    rr_j_rotated t "$(cat "$f/$e.json")" 2 2 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: $e accepted after rotation"
  done
  rr_j_rotated t "$refusal" 2 3 "$row_bound" >/dev/null && fail "SELF-TEST FAILED: rotation wrote a version"
  rr_j_rotated t "$refusal" 2 2 "$row_consumed" >/dev/null && fail "SELF-TEST FAILED: rotation consumed the review"
  [[ "$(rr_rotate_sql T "$good_c")" == *'SET session_epoch = gen_random_uuid()'*"i.email = '$good_c'"*"m.tenant_id = 'T'"*"r.token = 'tenant-admin'"* ]] ||
    fail "SELF-TEST FAILED: rotation does not target the seeded tenant admin"
  rr_rotate_sql T someone@example.org >/dev/null && fail "SELF-TEST FAILED: rotation accepted a non-fixture identity"
  rr_j_controls bound removed,replaced,rotated >/dev/null || fail "SELF-TEST FAILED: bound controls rejected"
  rr_j_controls legacy N7,N8,N2,N4,N1,N5,N3,N6 >/dev/null || fail "SELF-TEST FAILED: legacy controls rejected"
  for e in removed,replaced removed,rotated replaced,rotated N7,N8,N2,N4,N1,N5,N3,N6 ''; do
    rr_j_controls bound "$e" >/dev/null && fail "SELF-TEST FAILED: incomplete bound controls accepted"
  done
  rr_j_controls legacy N7,N8,N2,N4,N1,N5,N3 >/dev/null && fail "SELF-TEST FAILED: incomplete legacy controls accepted"
  rr_j_rounds bound mixed,after,rotated >/dev/null || fail "SELF-TEST FAILED: complete bound rounds rejected"
  for e in after,rotated mixed,rotated mixed,after rotated,mixed,after ''; do
    rr_j_rounds bound "$e" >/dev/null && fail "SELF-TEST FAILED: bound rounds [$e] accepted"
  done
  # The orchestration, with the cluster steps stubbed: dropping either round must turn it red.
  (rr_done=""; rr_open_window() { :; }; rr_close_window() { :; }
    rr_round() { rr_done+="${rr_done:+,}$1"; }
    rr_bound_roll t a p
    [[ "$rr_done" == mixed,after ]] || exit 1) || fail "SELF-TEST FAILED: the bound roll does not run both positive rounds"
  rr_j_published t "$(sed 's/"version":2/"version":3/' "$f/publish-published.json")" 1 2 "$row_consumed" >/dev/null &&
    fail "SELF-TEST FAILED: a publish reporting a version the database did not write was accepted"
  note "the carried binding must match and rotation must refuse without publishing or consuming ✓"

  # The planted SQL names the review and tenant it is given, and rolls back.
  [[ "$(rr_plant_approval_sql T acr_c a@b)" == *"token = 'acr_c'"*"ROLLBACK;" ]] || fail "SELF-TEST FAILED: the N2 plant does not name its review or does not roll back"
  [[ "$(rr_plant_consumed_sql T acr_b)" == *"SET state = 'CONSUMED' WHERE tenant_id = 'T' AND token = 'acr_b'"*"ROLLBACK;" ]] ||
    fail "SELF-TEST FAILED: the N4 plant does not name its review or does not roll back"
  [[ "$(rr_versions_sql T p)" == *"p.token = 'p'"* ]] || fail "SELF-TEST FAILED: the version count names no profile"
  note "the N2 and N4 plants are rolled back, and every read names its tenant and token ✓"
}

# ---------------------------------------------------------------------------
# logins — the shared broker login (`dc_service`) is retired by the SECOND upgrade
# ---------------------------------------------------------------------------
#
# THE CLAIM: an upgrade that starts from an instance where the services share one broker login
# gives every area a login of its own and KEEPS the shared one (so pods that had not rolled yet stay
# connected); running the upgrade again drops it from the broker and from the instance document, in
# one broker roll. An upgrade that starts from an instance that is already per-area retires it at
# once. Which of the two this run drills is read off the instance BEFORE it moves, never assumed:
# the baseline is whatever the newest published release is, and it changes under this rig.
#
# 🔴 EACH PHASE'S CHECK IS SHOWN TO FAIL. `login_problems` is a pure function of three captured
# files, so the selftest feeds it the other phase's capture and requires it to object. A check that
# only ever saw the state it expects asserts nothing: "dc_service is gone" is also what an empty
# capture looks like, which is why the broker's per-area logins are counted as well.
logins_before_file="$work/logins-before"

# login_capture <dir> reads the three artifacts the phase checks judge, from the live instance:
# the broker's rendered configuration, the instance document every service mounts, and the
# Deployments with the login Secret each one projects.
login_capture() {
  local dir="$1" conf
  mkdir -p "$dir"
  conf="$(infra_kubectl get configmap dc-nats-config -o jsonpath='{.data}')" ||
    fail "could not read the broker's configuration (dc-nats-config)"
  printf '%s\n' "$conf" >"$dir/broker.conf"
  infra_kubectl get secret "dci-${instance}-config" -o jsonpath='{.data.instance}' | base64 -d >"$dir/document.json" ||
    fail "could not read the instance document (Secret dci-${instance}-config)"
  infra_kubectl get deployments -o json >"$dir/deployments.json" ||
    fail "could not list the instance's Deployments"
  [[ -s "$dir/broker.conf" && -s "$dir/document.json" && -s "$dir/deployments.json" ]] ||
    fail "a capture of the instance's broker logins came back empty, so there is nothing to judge"
}

# login_auth_field <dir> <field> prints one field of the document's broker authentication block
# ("" when absent): the block is found by the key only it carries.
login_auth_field() {
  jq -r --arg f "$2" '[.. | objects | select(has("calloutIssuerPublic")) | (.[$f] // "")] | first // ""' "$1/document.json"
}

# login_state <dir> prints `shared=<true|false> perarea=<true|false>` for a capture: does the
# broker still name dc_service, and does the document tell the areas to use their own logins.
login_state() {
  local dir="$1" shared=false perarea=false
  if grep -q 'dc_service' "$dir/broker.conf"; then shared=true; fi
  if [[ "$(login_auth_field "$dir" areaLogins)" == true ]]; then perarea=true; fi
  printf 'shared=%s perarea=%s\n' "$shared" "$perarea"
}

# login_problems <introduced|retired> <dir> prints one line per way the capture is NOT in that phase,
# and nothing when it is.
#
#   introduced  every area runs its own login and the shared one is still there
#   retired     every area runs its own login and nothing names the shared one
login_problems() {
  local phase="$1" dir="$2" n docuser docpw named bad
  # The per-area logins, in the broker. Counted, so an empty or truncated configuration cannot pass
  # "dc_service is absent" by having nothing in it.
  n="$(grep -o 'dc-[a-z0-9-]*-g[0-9][0-9]*' "$dir/broker.conf" | sort -u | wc -l | tr -d '[:space:]')"
  [[ "$n" -ge 3 ]] || echo "the broker's configuration holds $n per-area logins (want at least 3)"
  grep -q 'dc-broker-admin-g' "$dir/broker.conf" || echo "the broker holds no login for the broker administrator"
  # The document.
  [[ "$(login_auth_field "$dir" areaLogins)" == true ]] ||
    echo "the instance document does not tell the areas to use their own logins (areaLogins)"
  docuser="$(login_auth_field "$dir" user)"
  docpw="$(login_auth_field "$dir" password)"
  named=false
  if grep -q 'dc_service' "$dir/broker.conf"; then named=true; fi
  case "$phase" in
  introduced)
    [[ "$named" == true ]] || echo "the broker no longer has the shared login, which this phase keeps"
    [[ "$docuser" == dc_service && -n "$docpw" ]] || echo "the instance document no longer names the shared login (user '$docuser')"
    ;;
  retired)
    [[ "$named" == false ]] || echo "the broker's configuration still names dc_service"
    [[ -z "$docuser" && -z "$docpw" ]] || echo "the instance document still carries a shared login (user '$docuser')"
    ;;
  *) echo "unknown phase '$phase'" ;;
  esac
  # Every Deployment that opens a broker connection projects ITS OWN login Secret. Counted, for the
  # same reason as above.
  bad="$(jq -r --arg prefix "dci-${instance}-nats-" '
      [.items[] | {name: .metadata.name, secret: ([.spec.template.spec.containers[].env[]? | select(.name == "DC_NATS_USER") | .valueFrom.secretKeyRef.name] | first // "")}]
      | map(select(.secret != ""))
      | (if length < 3 then "only \(length) Deployment(s) project a broker login (want at least 3)" else empty end),
        (.[] | select((.secret | startswith($prefix) | not) or (.secret == ($prefix + "broker-admin"))) | "Deployment \(.name) projects \(.secret), which is not an area login Secret")' "$dir/deployments.json")" ||
    bad="could not read the Deployments' login Secrets"
  if [[ -n "$bad" ]]; then printf '%s\n' "$bad"; fi
}

record_logins_before() {
  local dir="$work/logins-start" st
  rm -rf "$dir"
  login_capture "$dir"
  st="$(login_state "$dir")"
  printf '%s\n' "$st" >"$logins_before_file"
  note "before the upgrade: $st"
}

expect_login_phase() {
  local phase="$1" dir="$2" problems
  problems="$(login_problems "$phase" "$dir")"
  if [[ -n "$problems" ]]; then
    fail "THE SHARED BROKER LOGIN IS NOT IN ITS '$phase' PHASE:
$problems
Read the upgrade's closing summary: it says which phase ran and, when it declined to retire the
login, why."
  fi
}

cmd_logins() {
  need kubectl; need jq
  [[ -s "$logins_before_file" && -s "$target_file" ]] || fail "the readings taken before the upgrade
are missing; run 'upgrade' first. Without them this check cannot say which phase the baseline
started in."
  load_cluster_target
  local before registry_t tag_t after_dir="$work/logins-after-1" second_dir="$work/logins-after-2"
  before="$(cat "$logins_before_file")"
  registry_t="$(sed -n 1p "$target_file")"
  tag_t="$(sed -n 2p "$target_file")"

  say "THE SHARED BROKER LOGIN — started from: $before"
  rm -rf "$after_dir" "$second_dir"
  login_capture "$after_dir"

  if [[ "$before" == *"perarea=true"* ]]; then
    # The baseline already runs every area on its own login, so the first upgrade retires it.
    expect_login_phase retired "$after_dir"
    note "the baseline was already per-area, so the first upgrade retired the shared login ✓"
  else
    expect_login_phase introduced "$after_dir"
    note "first upgrade: every area runs its own login and the shared login stays ✓"
    # 🔴 THE NEGATIVE CONTROL, ON THE LIVE CAPTURE: the retired check must object to this state.
    if [[ -z "$(login_problems retired "$after_dir")" ]]; then
      fail "NEGATIVE CONTROL FAILED: the 'retired' check passed an instance that still has the shared login"
    fi
    note "the 'retired' check objects to this state, so it can fail ✓"

    say "dcctl upgrade, a second time → the upgrade that retires the shared login"
    "$target_dcctl" upgrade local "$instance" \
      ${instance_target[@]+"${instance_target[@]}"} \
      --registry "$registry_t" --version "$tag_t" ||
      fail "THE SECOND UPGRADE FAILED. The first left every area on its own login with the shared one
kept; this one is what drops it. Read the output above: it says which phase it was in."
    wait_for_every_api
    login_capture "$second_dir"
    expect_login_phase retired "$second_dir"
    note "second upgrade: the shared login is gone from the broker and from the document, and every area is serving ✓"
    if [[ -z "$(login_problems introduced "$second_dir")" ]]; then
      fail "NEGATIVE CONTROL FAILED: the 'introduced' check passed an instance whose shared login is gone"
    fi
    note "the 'introduced' check objects to the retired state, so it can fail ✓"
  fi
  say "THE SHARED BROKER LOGIN IS RETIRED — no broker user, no document entry and no Deployment names it"
}

# selftest_logins is the part of the check above that needs no cluster: the phase judgements, over
# captures written here, in BOTH directions.
selftest_logins() {
  local d inst_saved="$instance"
  instance=selftest
  d="$(mktemp -d)"

  # write_capture <name> <shared:true|false> <perarea:true|false> <deployments:int>
  write_capture() {
    local dir="$d/$1" i dep=""
    mkdir -p "$dir"
    {
      printf '{"authorization":{"users":["dc-broker-admin-g1","dc-device-management-g1","dc-user-management-g1","dc-event-sources-g1"'
      if [[ "$2" == true ]]; then printf ',"dc_service"'; fi
      printf ']}}\n'
    } >"$dir/broker.conf"
    printf '{"infrastructure":{"nats":{"auth":{"calloutIssuerPublic":"A1"' >"$dir/document.json"
    if [[ "$2" == true ]]; then printf ',"user":"dc_service","password":"pw"' >>"$dir/document.json"; fi
    if [[ "$3" == true ]]; then printf ',"areaLogins":true' >>"$dir/document.json"; fi
    printf '}}}}\n' >>"$dir/document.json"
    for ((i = 0; i < $4; i++)); do
      dep+="${dep:+,}{\"metadata\":{\"name\":\"selftest-a$i\"},\"spec\":{\"template\":{\"spec\":{\"containers\":[{\"env\":[{\"name\":\"DC_NATS_USER\",\"valueFrom\":{\"secretKeyRef\":{\"name\":\"dci-selftest-nats-a$i\"}}}]}]}}}}"
    done
    printf '{"items":[%s]}\n' "$dep" >"$dir/deployments.json"
  }
  expect_problems() {
    local phase="$1" name="$2" want="$3" got
    got="$(login_problems "$phase" "$d/$name")"
    if [[ "$want" == none && -n "$got" ]]; then
      fail "SELF-TEST FAILED: the '$phase' check objected to '$name', a state it must accept:
$got"
    fi
    if [[ "$want" == some && -z "$got" ]]; then
      fail "SELF-TEST FAILED: the '$phase' check passed '$name', a state it must reject"
    fi
    note "'$phase' on '$name': $want ✓"
  }

  say "the shared broker login's phase checks"
  write_capture introduced true true 4
  write_capture retired false true 4
  write_capture classic true false 4
  write_capture emptied false true 0
  expect_problems introduced introduced none
  expect_problems retired introduced some
  expect_problems retired retired none
  expect_problems introduced retired some
  # An instance still on the shared login (the baseline) is in neither phase.
  expect_problems introduced classic some
  expect_problems retired classic some
  # ...and a capture with no Deployments projecting a login proves nothing in either direction.
  expect_problems retired emptied some
  [[ "$(login_state "$d/introduced")" == "shared=true perarea=true" ]] ||
    fail "SELF-TEST FAILED: login_state misread the introduced capture: $(login_state "$d/introduced")"
  [[ "$(login_state "$d/classic")" == "shared=true perarea=false" ]] ||
    fail "SELF-TEST FAILED: login_state misread the baseline capture: $(login_state "$d/classic")"
  [[ "$(login_state "$d/retired")" == "shared=false perarea=true" ]] ||
    fail "SELF-TEST FAILED: login_state misread the retired capture: $(login_state "$d/retired")"
  instance="$inst_saved"
  rm -rf "$d"
}

# ---------------------------------------------------------------------------
# selftest — the part of this rig that runs without a cluster
# ---------------------------------------------------------------------------
#
# The drill itself needs an hour and a kind cluster, so nothing about it runs on
# an ordinary PR. That makes its string handling exactly the kind of code that
# rots unwatched: correct the day it was written, and first exercised again at the
# moment a release is waiting on it.
#
# 🔴 THE POSITIVE CASE IS THE IMPORTANT ONE. `cmd_operator` is expected to FAIL in
# every real run until the operator gap is closed, which means its red says almost
# nothing on its own — a check hard-wired to fail would look identical. Proving it
# reports AGREEMENT when the tags agree is what makes the red mean something.
selftest_drill_clis() (
  local tmp
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  # The rig's own settings, given to each call rather than assigned here: the subshell
  # keeps them from leaking either way, and a call-scoped value is what shellcheck can see.
  as_candidate() { upgrade_images=pull upgrade_tag=v2.0.0-rc.1 baseline_tag=v1.18.10 "$@"; }
  in_fixture() { repo_root="$tmp/target" baseline_src="$tmp/from" "$@"; }
  mkdir -p "$tmp/target/hack"
  # shellcheck disable=SC2016 # the fixture checks its own arguments
  printf '#!/usr/bin/env bash\n[[ "$*" == "--retry -- go list -deps ./..." ]]\n' > "$tmp/target/hack/go-mod-download.sh"
  chmod +x "$tmp/target/hack/go-mod-download.sh"
  export DC_UPGRADE_CANDIDATE=1 DC_UPGRADE_ALLOW_SKIPPED_MINOR=0
  export DC_BASELINE_CLI="$tmp/bridge" DC_TARGET_CLI="$tmp/rc"
  printf '#!/usr/bin/env bash\necho "${0##*/} $1" >> "%s/log"\n' "$tmp" > "$DC_BASELINE_CLI"
  cp "$DC_BASELINE_CLI" "$DC_TARGET_CLI"
  chmod +x "$DC_BASELINE_CLI" "$DC_TARGET_CLI"
  # shellcheck disable=SC2329  # invoked by the build functions under test
  make() {
    [[ "$DC_UPGRADE_CANDIDATE" == 0 ]] || fail "candidate tried to build"
    echo "$2" >> "$tmp/made"
  }
  as_candidate in_fixture select_drill_clis
  in_fixture build_baseline_dcctl
  "$baseline_dcctl" install
  in_fixture build_target_dcctl
  "$target_dcctl" upgrade
  as_candidate in_fixture select_drill_clis
  "$target_dcctl" upgrade
  [[ "$(< "$tmp/log")" == $'bridge install\nrc upgrade\nrc upgrade' ]] || fail "wrong drill binaries"
  if (DC_TARGET_CLI='' as_candidate select_drill_clis) 2>/dev/null ||
    (DC_BASELINE_CLI='' as_candidate select_drill_clis) 2>/dev/null ||
    (DC_UPGRADE_ALLOW_SKIPPED_MINOR=1 as_candidate select_drill_clis) 2>/dev/null; then
    fail "accepted an incomplete CLI pair or a skipped-minor override"
  fi
  DC_UPGRADE_CANDIDATE=0 DC_BASELINE_CLI='' DC_TARGET_CLI=''
  in_fixture select_drill_clis
  mkdir -p "$(dirname "$baseline_dcctl")" "$(dirname "$target_dcctl")"
  cp "$tmp/bridge" "$baseline_dcctl"
  cp "$tmp/rc" "$target_dcctl"
  in_fixture build_baseline_dcctl
  in_fixture build_target_dcctl
  [[ "$(< "$tmp/made")" == "$tmp/from/backend/cli"$'\n'"$tmp/target/backend/cli" ]] ||
    fail "ordinary drill did not build both CLIs"

  cat >"$tmp/stamped" <<'STUB'
#!/usr/bin/env bash
if [[ $2 == --short ]]; then
  printf '%s\n' "${FIXTURE_VERSION:-1.18.0-rc.1}"
else
  printf '  manifest: sha256:%064d (images + chart)\n' 1
fi
STUB
  chmod +x "$tmp/stamped"
  local upgrade_images=pull upgrade_tag=v1.18.0-rc.1 baseline_tag=v1.17.0
  local DC_V118_TARGET_DCCTL="$tmp/stamped"
  in_fixture select_drill_clis
  in_fixture build_target_dcctl
  [[ "$release_target_cli" == 1 && "$target_dcctl" == "$tmp/stamped" &&
     "$(< "$tmp/made")" == "$tmp/from/backend/cli"$'\n'"$tmp/target/backend/cli" ]] ||
    fail "v1.18 did not retain the stamped executable"
  (
    git() { [[ "$*" == "-C $repo_root rev-parse --verify $upgrade_tag^{commit}" ]]; }
    validate_upgrade_mode
    if (release_target_cli=0; validate_upgrade_mode) 2>/dev/null; then fail "source build skipped chart guard"; fi
  )
  if (FIXTURE_VERSION=1.18.0-rc.2 select_drill_clis) 2>/dev/null ||
     (upgrade_images=build select_drill_clis) 2>/dev/null; then
    fail "accepted a mismatched release CLI or a release CLI in build mode"
  fi
  upgrade_tag=v2.1.0-rc.1 baseline_tag=v2.0.0 shadow_roll_pair || fail "refused the v2.0 to v2.1 SHADOW carryover"
  DC_UPGRADE_CANDIDATE=1 shadow_roll_pair || fail "refused the candidate SHADOW carryover"
  if (upgrade_tag=v2.1.0-rc.1 baseline_tag=v1.18.0 shadow_roll_pair) || (upgrade_tag=v2.1.0 baseline_tag=v2.0.0 shadow_roll_pair) ||
     (upgrade_images=build upgrade_tag=v2.1.0-rc.1 baseline_tag=v2.0.0 shadow_roll_pair); then
    fail "SHADOW carryover accepted another pair"
  fi
  DC_V118_TARGET_DCCTL=/missing DC_UPGRADE_CANDIDATE=invalid DC_UPGRADE_RIG_BULKROLL=invalid \
    bash "$repo_root/hack/upgrade-rig.sh" --self-test unscoped
)

# Exercise the same Kubernetes-status census and Actions output used by both jobs.
selftest_images() (
  local dir pods reg=localhost:5000 tag=head-1 DC_UPGRADE_CANDIDATE=0
  dir="$(mktemp -d)"
  trap 'rm -rf "$dir"' EXIT
  local target_file="$dir/target" GITHUB_OUTPUT="$dir/output"
  printf '%s\n' "$reg" "$tag" >"$target_file"
  pods="$(jq -nc --arg reg "$reg/" --arg tag "$tag" '{items:[
    ("operator","device-management","user-management","command-delivery") as $name
    | {metadata:{labels:{"devicechain.io/functional-area":$name}},
       spec:{containers:[{name:$name,image:($reg+$name+":"+$tag)}]},
       status:{phase:"Running",containerStatuses:[
         {name:$name,ready:true,imageID:("containerd://sha256:" + ("1"*64))} ]}}]}')"
  k() { printf '%s\n' "$pods"; }
  sleep() { :; }
  cmd_images target
  local first change
  first="$(cat "$GITHUB_OUTPUT")"
  : >"$GITHUB_OUTPUT"
  pods="$(jq '.items |= (reverse | map(.spec.containers[0].image += ("@sha256:" + ("a"*64))))' <<<"$pods")"
  cmd_images target
  [[ "$(<"$GITHUB_OUTPUT")" == "$first" ]] || fail "image census depended on pod order"
  for change in '.items=[]' '.items |= .[1:]' '.items[0].status.containerStatuses[0].imageID="missing"' \
    '.items[0].spec.containers[0].image |= sub("head-1";"stale")' \
    '.items[0].spec.containers[0].image |= sub("@sha256:.*";"@sha256:short")'; do
    if (pods="$(jq "$change" <<<"$pods")"; cmd_images target) >/dev/null 2>&1; then
      fail "invalid image census accepted: $change"
    fi
  done

  local DC_UPGRADE_PUSHED_REFS="$dir" index child other
  index="sha256:$(printf '%064d' 1)"
  child="sha256:$(printf '%064d' 2)"
  other="sha256:$(printf '%064d' 3)"
  mkdir "$dir/ref-operator"
  printf '%s/operator@%s\n' "$reg" "$index" >"$dir/ref-operator/ref.txt"
  docker() {
    [[ "$*" == "buildx imagetools inspect --raw $reg/operator@$index" ]] || return 1
    jq -cn --arg child "$child" --arg other "$other" '
      {manifests:[{platform:{os:"linux",architecture:"amd64"},digest:$child},
                  {platform:{os:"linux",architecture:"arm64"},digest:$other}]}'
  }
  check_candidate_census "[[\"$reg/operator:$tag\",\"$index\"]]"
  check_candidate_census "[[\"$reg/operator:$tag\",\"$child\"]]"
  if (check_candidate_census "[[\"$reg/operator:$tag\",\"$other\"]]") >/dev/null 2>&1; then
    fail "image census accepted the other platform's digest"
  fi
)

selftest_unscoped() (
  local work
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  mkdir -p "$work/new/templates" "$work/old/templates"
  printf '            - name: DC_UNSCOPED_CLIENT_CREDENTIALS\n' >"$work/new/templates/deployment.yaml"
  printf '            - name: DC_SERVICE_TOKEN_CEILING_MODE\n' >"$work/old/templates/deployment.yaml"
  baseline_knows_unscoped_setting "$work/new" ||
    fail "SELF-TEST FAILED: a chart that renders the setting was read as not knowing it"
  baseline_knows_unscoped_setting "$work/old" &&
    fail "SELF-TEST FAILED: a chart without the setting was read as knowing it"
  baseline_knows_unscoped_setting "$work/missing" &&
    fail "SELF-TEST FAILED: a missing chart was read as knowing the setting"
  note "the enforce overlay is applied to a baseline that knows the setting and to no other ✓"
)

selftest_claims() (
  local work ran_file out
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  ran_file="$work/drill-ran"
  baseline_tag=v1.16.0
  record_drill_ran data
  printf '%032d\n' 1 >"$work/claims-session"
  if out="$(cmd_ranwhat 2>&1)" || [[ "$out" != *"CLAIMS DID NOT PASS"* ]]; then
    fail "SELF-TEST FAILED: skipped claims did not turn the data drill red: $out"
  fi
  claims_binding >"$work/claims-ran"
  cmd_ranwhat
  DC_CLAIMS_PART=device-management claims_binding >"$work/claims-ran"
  DC_CLAIMS_PART=device-management cmd_ranwhat
  if out="$(DC_CLAIMS_PART=store cmd_ranwhat 2>&1)" || [[ "$out" != *"CLAIMS DID NOT PASS"* ]]; then
    fail "SELF-TEST FAILED: claims marker from another leg accepted: $out"
  fi
  claims_binding >"$work/claims-ran"
  if out="$(GITHUB_RUN_ID=previous-run cmd_ranwhat 2>&1)" || [[ "$out" != *"CLAIMS DID NOT PASS"* ]]; then
    fail "SELF-TEST FAILED: claims marker from another run accepted: $out"
  fi
  printf '%032d\n' 2 >"$work/claims-session"
  if out="$(cmd_ranwhat 2>&1)" || [[ "$out" != *"CLAIMS DID NOT PASS"* ]]; then
    fail "SELF-TEST FAILED: claims from a previous session accepted: $out"
  fi
  note "skipped claims and stale claims both refused"
  baseline_tag=v0.16.0
  record_drill_ran recreate
  cmd_ranwhat
  bash "$repo_root/hack/claim-activation-rig.sh" selftest
)

# Drive the real bootstrap and positive verify paths with the probe's row lines.
# shellcheck disable=SC2030,SC2031,SC2329
selftest_buildings() (
  local work baseline_tag got overlay skipped=0 bulkroll=0
  work="$(mktemp -d)"
  trap 'rm -rf "$work"' EXIT
  local receipt="$work/receipt" baseline_src="$work/from" baseline_dcctl=bootstrap_stub
  local ran_file="$work/ran" target_file="$work/target" infra_before_file="$work/infra"
  local infra_inventory_before="$work/inventory" cluster_target_file="$work/cluster"
  local upgrade_images=pull apiprobe=building_stub
  local helpers="$baseline_src/deploy/helm/devicechain/templates/_helpers.tpl"
  mkdir -p "${helpers%/*}"
  need_all() { :; }
  create_cluster() { :; }
  build_apiprobe() { :; }
  extract_baseline() { :; }
  build_baseline_dcctl() { :; }
  rig_areas() { echo device-management; }
  pin_baseline_charts() { :; }
  choose_cluster_target() { :; }
  load_cluster_target() { :; }
  wait_for_every_api() { :; }
  signer_baseline_supported() { return 0; }
  idp_baseline_supported() { return 1; }
  superuser_password() { echo fixture; }
  load_exit_codes() { APIPROBE_EXIT_SETUP=1 APIPROBE_EXIT_DENIED=8; }
  authored_via_expected() { :; }
  bootstrap_stub() {
    [[ "$1" == bootstrap ]] || return 1
    printf '%s\n' "$@" >"$work/bootstrap"
  }
  k() {
    jq -nc --arg overlay "$overlay" '{"metadata":{"annotations":{"core.devicechain.io/values-overlay":$overlay}}}'
  }
  building_stub() {
    case "$1" in
      seed)
        echo '{}' >"$receipt"
        printf '%s\n' "$@" >"$work/seed-args"
        echo '  seeded  device                     apiprobe-device'
        if [[ "$skipped" == 1 ]]; then
          echo '  building not seeded: switch off'
          return 0
        fi
        echo '  seeded  building                   apiprobe-building'
        echo '  seeded  building-version           apiprobe-building'
        echo '  seeded  building-version           apiprobe-building'
        ;;
      verify)
        if [[ "$skipped" == 1 ]]; then
          echo '  ok      device                     apiprobe-device'
          return 0
        fi
        echo '  ok      building                   apiprobe-building'
        echo '  ok      building-version           apiprobe-building'
        ;;
      *) return 1 ;;
    esac
  }

  baseline_tag=v2.1.9
  (skipped=1 cmd_up) >"$work/up"
  grep -Fq "$baseline_tag predates buildings" "$work/up" ||
    fail "SELF-TEST FAILED: old baseline did not name the building skip"
  if grep -Fxq -- --values "$work/bootstrap" || grep -Fxq -- --wait-building-writes "$work/seed-args"; then
    fail "SELF-TEST FAILED: old baseline got building flags"
  fi
  note "old baseline skips buildings by name and gets no extra values"

  baseline_tag=v2.2.0
  echo '{{- fail "buildingsPreview.enabled needs fleetSnapshotScalePreview.enabled: ..." -}}' >"$helpers"
  (skipped=1 bulkroll=1 cmd_up) >"$work/up"
  grep -Fq "building plans skipped: $baseline_tag needs fleetSnapshotScalePreview" "$work/up" ||
    fail "SELF-TEST FAILED: BULKROLL on v2.2 did not name the building skip"
  if grep -Fxq -- "$work/building-values.yaml" "$work/bootstrap" || grep -Fxq -- --wait-building-writes "$work/seed-args"; then
    fail "SELF-TEST FAILED: BULKROLL on v2.2 switched buildings or the snapshot Preview on"
  fi
  (skipped=1 cmd_verify)
  note "BULKROLL on v2.2 leaves buildings off by name, at seed and at verify"
  (cmd_up) >"$work/up"
  grep -Fxq -- --wait-building-writes "$work/seed-args" ||
    fail "SELF-TEST FAILED: seed did not request the building write poll"
  grep -Fxq "$work/building-values.yaml" <<<"$(grep -FxA1 -- --values "$work/bootstrap")" ||
    fail "SELF-TEST FAILED: bootstrap did not receive the building values"
  [[ "$(<"$work/building-values.yaml")" == $'buildingsPreview:\n  enabled: true\n  v2Writes: true\n  v3Writes: true\nfleetSnapshotScalePreview:\n  enabled: true' ]] ||
    fail "SELF-TEST FAILED: v2.2.0 building values lack the switch, a writer setting or the snapshot Preview its chart asks for"
  overlay='{"buildingsPreview":{"enabled":true,"v2Writes":true,"v3Writes":true}}'
  (cmd_verify)
  note "v2.2.0 seeded and read back the building and both publications"

  baseline_tag=v2.10.0
  echo '{{- define "devicechain.buildingsPreview" -}}' >"$helpers"
  (bulkroll=1 cmd_up) >"$work/up"
  if grep -Fq fleetSnapshotScalePreview "$work/building-values.yaml"; then
    fail "SELF-TEST FAILED: a chart with buildings alone got the snapshot Preview"
  fi
  (bulkroll=1 cmd_verify)
  rm "$work/buildings"
  if got="$(cmd_verify 2>&1)" || [[ "$got" != *"recorded no decision on buildings"* ]]; then
    fail "SELF-TEST FAILED: verify passed without the decision of up"
  fi
  building_baseline || fail "SELF-TEST FAILED: v2.10.0 was treated as older than v2.2.0"
  if got="$(skipped=1 cmd_up 2>&1)" ||
    [[ "$got" != *"FAIL: $baseline_tag building not seeded"* ]]; then
    fail "SELF-TEST FAILED: new baseline accepted building not seeded: switch off"
  fi
  if got="$(skipped=1 cmd_verify 2>&1)" ||
    [[ "$got" != *"missing building or building-version evidence"* ]]; then
    fail "SELF-TEST FAILED: verify accepted a building without history"
  fi
  if got="$(overlay='{}' cmd_verify 2>&1)" ||
    [[ "$got" != *"lost the recorded buildingsPreview"* ]]; then
    fail "SELF-TEST FAILED: verify accepted a lost building overlay"
  fi
  note "new baseline refused a skipped seed, missing history and a lost overlay"
)

# Exercise cmd_up and the shared upgrade/recreate resolver without a cluster.
# shellcheck disable=SC2030,SC2031,SC2329
selftest_prebuild() (
  local tmp build_case baseline_tag=v2.1.0
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  local work="$tmp/run" repo_root="$tmp" baseline_src="$tmp/from" baseline_dcctl=true
  local receipt="$tmp/seeded" ran_file="$tmp/ran" infra_before_file="$tmp/infra"
  local infra_inventory_before="$tmp/inventory" cluster_target_file="$tmp/cluster" target_file="$tmp/target"
  local upgrade_images=build DC_UPGRADE_PREBUILD=head-1 apiprobe=seed_stub
  mkdir -p "$tmp/deploy/local" "$tmp/backend/services/test"
  touch "$tmp/backend/services/test/main.go"
  cat > "$tmp/deploy/local/build-images.sh" <<'BUILD'
#!/usr/bin/env bash
set -eu
[[ "$TAG" == head-1 && "$REGISTRY" == localhost:53123 ]]
trap 'touch "$fixture/stopped"; exit 1' TERM
touch "$fixture/building"
for _ in {1..200}; do
  if [[ -e "$fixture/seeded" ]]; then
    echo "build complete"
    [[ "$build_case" != failed ]] || exit 17
    exit 0
  fi
  sleep 0.05
done
exit 2
BUILD
  chmod +x "$tmp/deploy/local/build-images.sh"
  export fixture="$tmp" build_case
  need_all() { :; }
  build_apiprobe() { :; }
  extract_baseline() { :; }
  build_baseline_dcctl() { :; }
  create_cluster() { :; }
  rig_registry_start() { :; }
  rig_registry_load() { rig_registry_host=localhost:53123; }
  rig_registry_attach() { :; }
  rig_areas() { echo test; }
  pin_baseline_charts() { :; }
  choose_cluster_target() { :; }
  load_cluster_target() { :; }
  wait_for_every_api() { :; }
  signer_baseline_supported() { return 0; }
  idp_baseline_supported() { return 1; }
  superuser_password() { echo fixture; }
  seed_stub() {
    for _ in {1..100}; do
      [[ ! -e "$tmp/building" ]] || break
      sleep 0.05
    done
    [[ -e "$tmp/building" && "$build_case" != seedfailed ]] || return 1
    echo seeded > "$receipt"
  }
  curl() {
    if [[ "$build_case" == missing && "${!#}" == */frontend/manifests/head-1 ]]; then echo 404; else echo 200; fi
  }
  build_case=good
  (cmd_up)
  resolve_upgrade_target
  [[ "$target_tag" == head-1 ]] || fail "wrong target tag"
  if (DC_UPGRADE_PREBUILD=head-2 resolve_upgrade_target) 2>/dev/null; then fail "accepted stale tag"; fi
  build_case=missing
  if (resolve_upgrade_target) 2>/dev/null; then fail "accepted vanished image"; fi
  for build_case in missing failed seedfailed; do
    rm -f "$receipt" "$tmp/building"
    if (cmd_up) >"$tmp/log" 2>&1; then fail "up accepted $build_case"; fi
    if (resolve_upgrade_target) 2>/dev/null; then fail "consumed $build_case build"; fi
  done
  [[ -e "$tmp/stopped" ]] || fail "seed failure left the build running"
)

# Run a self-test as its own process with a real drill's settings exported, every dcctl among them a
# program that records being called. It must pass, and the record must stay empty.
selftest_environment() (
  local tmp program
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' EXIT
  program="$tmp/dcctl"
  cat >"$program" <<'DCCTL'
#!/usr/bin/env bash
echo "$*" >>"${0%/*}/called"
if [[ "$1" == version ]]; then echo 1.18.0-rc.1; fi
DCCTL
  chmod +x "$program"
  "$program" version --short >/dev/null
  [[ -s "$tmp/called" ]] || fail "the recording dcctl does not record, so this control proves nothing"
  rm "$tmp/called"
  local rc=0
  DC_V118_TARGET_DCCTL="$program" DC_BASELINE_CLI="$program" DC_TARGET_CLI="$program" \
    DC_BASELINE_TAG=v1.17.0 DC_UPGRADE_IMAGES=pull DC_UPGRADE_TAG=v1.18.0-rc.1 DC_UPGRADE_RIG_BULKROLL=1 \
    DC_UPGRADE_WORK="$tmp/work" bash "$repo_root/hack/upgrade-rig.sh" selftest bulkroll >"$tmp/log" 2>&1 || rc=$?
  [[ ! -e "$tmp/called" ]] || fail "SELF-TEST FAILED: an offline self-test ran the exported dcctl: $(<"$tmp/called")"
  if [[ "$rc" != 0 ]]; then
    cat "$tmp/log" >&2
    fail "SELF-TEST FAILED: a drill's exported settings changed an offline self-test (above)"
  fi
  note "self-tests ignore a drill's exported settings and never run its dcctl"
)

selftest_operator_leader() (
  local kube_context=kind-fixture lease=lease/27be0819.devicechain.io scenario=delayed poll=0 got
  kubectl() {
    case "$5 $6" in
      "get $lease")
        [[ " $* " == *' --ignore-not-found '* ]] || return 1
        case "$scenario:$poll" in
          missing:*|delayed:0) return 0 ;; # kubectl emits nothing on an ignored NotFound
          delayed:1) printf 'holder=' ;;
          delayed:2|delayed:3) printf 'holder=stalled-pod_stalled-uuid' ;;
          handoff:0) printf 'holder=old-pod_old-uuid' ;;
          forbidden:*) printf 'Error from server (Forbidden): leases are forbidden\n' >&2; return 1 ;;
          *) printf 'holder=new-pod_new-uuid' ;;
        esac
        ;;
      'get pod')
        case "$scenario:$poll" in
          delayed:2) [[ "$7" == stalled-pod ]] ;;
          delayed:3) [[ "$7" == stalled-pod ]] && printf Pending ;;
          handoff:0) [[ "$7" == old-pod ]] && printf Running ;;
          connection:*) printf 'Unable to connect to the server: connection refused\n' >&2; return 1 ;;
          *) [[ "$7" == new-pod ]] && printf Running ;;
        esac
        ;;
      'get pods') printf 'operator-fixture  0/1  CrashLoopBackOff\n' ;;
      *) return 1 ;;
    esac
  }
  sleep() {
    [[ "$1" == 1 ]] || fail "expected one-second leader polls"
    poll=$((poll + 1))
    case "$scenario" in missing|forbidden|connection) SECONDS=$((SECONDS + 60)) ;; esac
  }
  got="$(wait_for_operator_leader fixture "$lease")" && [[ "$got" == new-pod_new-uuid ]] ||
    fail "delayed lease did not yield the running holder"
  scenario=handoff
  got="$(wait_for_operator_leader fixture "$lease" old-pod_old-uuid)" && [[ "$got" == new-pod_new-uuid ]] ||
    fail "leader handoff did not yield the new running holder"
  scenario=missing
  if got="$(wait_for_operator_leader fixture "$lease" 2>&1)"; then fail "accepted a missing lease"; fi
  [[ "$got" == *'after 60s'* && "$got" == *"$lease not found"* && "$got" == *'operator-fixture  0/1  CrashLoopBackOff'* ]] ||
    fail "missing lease control lacked the timeout, last error or pod state: $got"
  for scenario in forbidden connection; do
    if got="$(wait_for_operator_leader fixture "$lease" 2>&1)"; then fail "accepted a $scenario error"; fi
    [[ "$got" == *"$scenario"* && "$got" != *'after 60s'* ]] || fail "lost the $scenario error: $got"
  done
  note "operator leader wait passed delayed election, handoff, and missing lease and kubectl error controls"
)

selftest() {
  local bulkroll=0 # Each recorded scenario chooses its own opt-ins.
  selftest_operator_leader
  selftest_environment
  selftest_images
  selftest_prebuild
  selftest_buildings
  selftest_drill_clis
  # Exercise the Helm on PATH, including Helm 4's refusal of Helm 3's --all.
  (
    helm_fixture="$(mktemp -d)"
    trap 'rm -rf "$helm_fixture"' EXIT
    cat > "$helm_fixture/helm" <<'HELM'
#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
if [[ "$*" == 'version --short' ]]; then
  [[ "${HELM_TEST_ERROR:-}" != version ]] || exit 1
  printf 'v%s.0.0+fixture\n' "$HELM_TEST_MAJOR"
  exit 0
fi
if [[ "$HELM_TEST_MAJOR" == 4 && " $* " == *' --all '* ]]; then
  echo 'Error: unknown flag: --all' >&2
  exit 1
fi
if [[ "${HELM_TEST_ERROR:-}" == list ]]; then
  echo 'Error: Kubernetes cluster unreachable' >&2
  exit 1
fi
if [[ "${HELM_TEST_ERROR:-}" == json ]]; then
  echo 'not JSON'
  exit 0
fi
statuses='deployed failed pending-install pending-upgrade pending-rollback superseded uninstalling uninstalled'
if [[ " $* " == *' --deployed '* || ( "$HELM_TEST_MAJOR" == 3 && " $* " != *' --all '* ) ]]; then
  statuses=deployed
fi
for status in $statuses; do
  printf '%s\n' "$status"
done | jq -Rsc 'split("\n")[:-1] | map({name: ., revision: "2", status: ., chart: "devicechain-1.0.0"}) + [{name: "other", revision: "1", status: "deployed", chart: "other-1.0.0"}]'
HELM
    chmod +x "$helm_fixture/helm"
    export PATH="$helm_fixture:$PATH"
    export HELM_TEST_MAJOR HELM_TEST_ERROR
    helm_chart_prefix=devicechain-
    expected="$(printf '%s\n' 'deployed 2 deployed' 'failed 2 failed' \
      'pending-install 2 pending-install' 'pending-upgrade 2 pending-upgrade' \
      'pending-rollback 2 pending-rollback' 'superseded 2 superseded' \
      'uninstalling 2 uninstalling' 'uninstalled 2 uninstalled' | sort)"
    for HELM_TEST_MAJOR in 4 3; do
      HELM_TEST_ERROR=
      # tr: a Windows jq ends its lines in CRLF; the expectation is built with printf.
      got="$(helm_fingerprint)" || fail "SELF-TEST FAILED: Helm $HELM_TEST_MAJOR fingerprint failed"
      got="$(printf '%s' "$got" | tr -d '\r')"
      [[ "$got" == "$expected" ]] || fail "SELF-TEST FAILED: Helm $HELM_TEST_MAJOR fingerprint omitted releases: $got"
      for HELM_TEST_ERROR in list version json; do
        if (helm_fingerprint) > "$helm_fixture/error" 2>&1; then
          fail "SELF-TEST FAILED: Helm $HELM_TEST_MAJOR $HELM_TEST_ERROR error was swallowed"
        fi
        [[ -s "$helm_fixture/error" ]] || fail "SELF-TEST FAILED: Helm error was silent"
      done
      note "Helm $HELM_TEST_MAJOR fingerprints every status and refuses unreadable evidence"
    done
    HELM_TEST_MAJOR=99 HELM_TEST_ERROR=
    if (helm_fingerprint) > "$helm_fixture/error" 2>&1; then
      fail "SELF-TEST FAILED: unsupported Helm major was accepted"
    fi
    grep -q 'unsupported Helm' "$helm_fixture/error" || fail "SELF-TEST FAILED: unsupported Helm was not explained"
  )
  "$repo_root/hack/ensure-operand-image.sh" --self-test
  selftest_logins
  # Needed before expect_mode's self-upgrade case, which asks validate_upgrade_mode to
  # refuse `upgrade_tag == baseline_tag`. An unresolved baseline makes that case pass an
  # EMPTY tag, which is refused by the previous check instead — and expect_mode asserts
  # the REASON, so it would report the wrong-reason failure rather than silently drifting.
  # That is the guard working; resolving here is what lets the case measure what it names.
  resolve_baseline_tag

  local rc baseline_tag_for_chart_test=""
  # The newest stable tag whose chart is NOT HEAD's — the refusal case, chosen from
  # the repository rather than written down, so it does not name a tag that will one
  # day carry the same chart as HEAD and turn this into a silent pass.
  local t head_chart_tree
  head_chart_tree="$(git -C "$repo_root" rev-parse "HEAD:deploy/helm/devicechain" 2>/dev/null || true)"
  while read -r t; do
    [[ "$(git -C "$repo_root" rev-parse "$t:deploy/helm/devicechain" 2>/dev/null || true)" != "$head_chart_tree" ]] || continue
    baseline_tag_for_chart_test="$t"
  done < <(git -C "$repo_root" tag -l 'v[0-9]*.[0-9]*.[0-9]*' | grep -v '[-]' | sort -V)

  # --- the port-forward's port parse ------------------------------------------
  # Real kubectl output, including the IPv6 line it also prints, so the anchor is
  # exercised rather than assumed.
  local pf_fixture; pf_fixture="$(mktemp)"
  printf 'Forwarding from 127.0.0.1:34567 -> 5432\nForwarding from [::1]:34567 -> 5432\n' > "$pf_fixture"
  [[ "$(pf_port_from "$pf_fixture")" == "34567" ]] ||
    fail "SELF-TEST FAILED: the port-forward port was not read out of kubectl's output"
  note "the local port is read out of kubectl's own output"

  # THE COUNTERWEIGHT. A parse that printed something for any input would satisfy the
  # case above and make the thirty-second wait unreachable — pg_forward would take a
  # kubectl that failed instantly as a successful forward on a garbage port.
  printf 'error: unable to forward port because pod is not running. Current status=Pending\n' > "$pf_fixture"
  [[ -z "$(pf_port_from "$pf_fixture")" ]] ||
    fail "SELF-TEST FAILED: a kubectl ERROR was read as a port number"
  : > "$pf_fixture"
  [[ -z "$(pf_port_from "$pf_fixture")" ]] ||
    fail "SELF-TEST FAILED: an empty log yielded a port"
  rm -f "$pf_fixture"
  note "a kubectl error, and an empty log, yield no port"

  expect_step() {
    local image="$1" want="$2" expected="$3" label="$4" want_digest="${5:-}"
    rc=0
    operator_in_step "$image" "$want" "$want_digest" || rc=$?
    [[ "$rc" -eq "$expected" ]] ||
      fail "SELF-TEST FAILED ($label): operator_in_step '$image' '$want' '$want_digest' returned $rc, wanted $expected"
    note "$label"
  }

  # ---- the derived baseline ------------------------------------------------
  # A derived default replaced a literal that had gone three releases stale, so the
  # derivation is checked rather than trusted. All three cases matter and the third
  # most: a resolver that ignored DC_BASELINE_TAG would pass the first two while
  # silently drilling the wrong hop for anyone who asked for a specific one.
  say "the derived baseline"
  local derived above
  derived="$(newest_stable_tag)"
  [[ -n "$derived" ]] ||
    fail "SELF-TEST FAILED: newest_stable_tag found nothing. A shallow clone is the usual
cause; this rig needs tag history and refuses rather than defaulting, because a guessed
baseline drills a hop no release note ever claimed."

  # 🔴 ASSERTS A PROPERTY — "no stable tag sorts above it" — RATHER THAN RECOMPUTING THE
  # SAME PIPELINE AND COMPARING. The obvious version was written first and is worth
  # naming: it built the expected value with the very expression under test, so the test
  # moved with any edit to that expression instead of objecting to it. A fixture derived
  # from the thing it is checking cannot catch that thing moving.
  above="$(git -C "$repo_root" tag -l 'v[0-9]*.[0-9]*.[0-9]*' | grep -v '[-]' |
    while read -r t; do [[ "$t" == "$derived" ]] || [[ "$(printf '%s\n%s\n' "$t" "$derived" | sort -V | tail -1)" == "$derived" ]] || echo "$t"; done)"
  [[ -z "$above" ]] ||
    fail "SELF-TEST FAILED: newest_stable_tag returned '$derived', but these stable tags sort
above it: $(printf '%s' "$above" | tr '\n' ' ')"
  note "no stable tag sorts above the derived baseline ($derived)"

  # 🔴 A PRERELEASE IS NOT A RELEASE ANYONE IS RUNNING, and this repository currently
  # carries one that sorts ABOVE the derived answer (v0.13.0-rc.1 vs v0.13.0) — so the
  # case has something real to measure rather than passing by absence.
  [[ "$derived" != *-* ]] ||
    fail "SELF-TEST FAILED: the derived baseline '$derived' is a PRERELEASE. The drill must
upgrade from a release an operator is actually on."
  grep -q . <<<"$(git -C "$repo_root" tag -l 'v[0-9]*.[0-9]*.[0-9]*-*')" ||
    fail "SELF-TEST FAILED: this repository carries no prerelease tags, so the case above
passed by ABSENCE. It would hold just as well against a filter that had stopped working."
  note "a prerelease is not chosen, and there was one to reject"

  # has_stable_tag decides between "a shallow clone" and "no tag to measure"
  # below, and the real repository only ever hands it a list WITH stable tags,
  # so the inputs that must say "no" are asked here. The empty list is the one
  # that matters: a here-string of nothing is one empty line.
  local tags_in want_has got_has
  for tags_in in "|no" "v0.13.0-rc.1|no" "v0.13.0-rc.1 v0.12.0|yes" "v0.12.0|yes"; do
    want_has="${tags_in#*|}"
    got_has=no
    if has_stable_tag <<<"$(tr ' ' '\n' <<<"${tags_in%|*}")"; then got_has=yes; fi
    [[ "$got_has" == "$want_has" ]] ||
      fail "SELF-TEST FAILED: has_stable_tag on [${tags_in%|*}] answered $got_has, want $want_has"
  done
  note "has_stable_tag says no to an empty list and to prereleases alone"

  # An explicit request wins. Checked by asking the resolver, not by reading the
  # assignment: those are two encodings of one rule and only one of them runs.
  local saved="$baseline_tag"
  baseline_tag="v0.0.9-explicit"
  resolve_baseline_tag
  [[ "$baseline_tag" == "v0.0.9-explicit" ]] ||
    fail "SELF-TEST FAILED: resolve_baseline_tag overwrote an explicit DC_BASELINE_TAG with '$baseline_tag'"
  baseline_tag="$saved"
  note "an explicit DC_BASELINE_TAG is left alone"

  # The window is granted by VERSION ORDER, and the half that matters most is the zero:
  # a later baseline that inherited the window would hide the defect it exists to ride out.
  say "verify_auth_window"
  local tag want got
  for tag in v0.16.2:45s v0.17.0:45s v0.17.0-rc.3:45s v0.17.1:0s v0.18.0-rc.1:0s v0.18.0:0s v1.0.0:0s; do
    baseline_tag="${tag%%:*}" want="${tag#*:}"
    got="$(verify_auth_window)"
    [[ "$got" == "$want" ]] ||
      fail "SELF-TEST FAILED: verify_auth_window gives baseline $baseline_tag '$got', want '$want'"
  done
  baseline_tag="$saved"
  note "only a baseline at or below $signing_key_replaced_after rides out a key rotation"

  # ...and the window has to REACH apiprobe. drill_verify is the call cmd_verify makes;
  # run it against a stub that records its argv and exits with a chosen code, so both
  # directions are measured: the flag arrives, and apiprobe's verdict comes back.
  say "drill_verify"
  local stub_dir saved_apiprobe="$apiprobe" argv_file drc saved_receipt="$receipt"
  stub_dir="$(mktemp -d)"
  argv_file="$stub_dir/argv"
  # A private receipt for everything below: run_verify looks inside it, and a real one left
  # by an earlier run could send this check to a cluster it has no business reading.
  receipt="$stub_dir/receipt.json"
  printf '{"entities": []}\n' > "$receipt"
  cat > "$stub_dir/apiprobe" <<STUB
#!/usr/bin/env bash
printf '%s\n' "\$*" > "$argv_file"
printf '%s' "\${DC_ADMIN_PASSWORD:-}" > "$argv_file.pw"
exit "\${STUB_EXIT:-0}"
STUB
  chmod +x "$stub_dir/apiprobe"
  apiprobe="$stub_dir/apiprobe"
  for tag in v0.17.0:45s v0.18.0:0s; do
    baseline_tag="${tag%%:*}" want="${tag#*:}"
    : > "$argv_file"
    drc=0; drill_verify || drc=$?
    [[ $drc -eq 0 ]] || fail "SELF-TEST FAILED: drill_verify returned $drc over a stub apiprobe that exited 0"
    [[ " $(cat "$argv_file") " == *" verify "*" --auth-window $want "* ]] ||
      fail "SELF-TEST FAILED: for baseline $baseline_tag apiprobe was called with '$(cat "$argv_file")',
want 'verify ... --auth-window $want'"
  done
  drc=0; STUB_EXIT=8 drill_verify || drc=$?
  [[ $drc -eq 8 ]] || fail "SELF-TEST FAILED: drill_verify returned $drc over a stub apiprobe that exited 8"

  # ...and the superuser's password reaches verify when, and ONLY when, the receipt records
  # admin-plane rows (the single sign-on connection): without it verify cannot read them
  # back, and a password lookup that can fail must not gate a baseline that has none.
  local saved_su
  saved_su="$(declare -f superuser_password)"
  superuser_password() { printf 'selftest-superuser-pw'; }
  printf '{"entities": [], "admin": [{"name": "idp-connection"}]}\n' > "$receipt"
  : > "$argv_file.pw"
  drc=0; run_verify || drc=$?
  [[ "$(cat "$argv_file.pw")" == selftest-superuser-pw ]] ||
    fail "SELF-TEST FAILED: a receipt with admin-plane rows reached apiprobe verify without the superuser's
password ('$(cat "$argv_file.pw")'), so verify could not have read them back"
  printf '{"entities": []}\n' > "$receipt"
  superuser_password() { return 1; }
  drc=0; run_verify || drc=$?
  [[ $drc -eq 0 && -z "$(cat "$argv_file.pw")" ]] ||
    fail "SELF-TEST FAILED: a receipt with no admin-plane rows looked the password up anyway (exit $drc), so a
baseline that has none can now fail its verify on a lookup it does not need"
  eval "$saved_su"
  receipt="$saved_receipt"
  note "the superuser's password reaches verify for admin-plane rows and for nothing else"

  # idp_baseline_supported decides whether the BASELINE seed gets a provider, and it fails
  # in the quiet direction: an answer read as "no" skips the baseline's connection by name
  # on every drill, and every drill stays green. So only the exact word "supported" is a
  # yes, "unsupported: ..." is a no, and anything else -- another word, or apiprobe failing
  # to answer -- must END the run (fail), never fall through to "no". Run in a subshell,
  # because fail exits: "returned N" is printed only when the function RETURNED.
  local idp_stub saved_src="${baseline_src:-}" got
  idp_stub="$stub_dir/ssobaseline"
  cat > "$idp_stub" <<'STUB'
#!/usr/bin/env bash
[[ "$1 $2" == "ssobaseline --baseline-schemas" ]] || { echo "unexpected argv: $*" >&2; exit 64; }
printf '%s\n' "$STUB_ANSWER"
exit "${STUB_EXIT:-0}"
STUB
  chmod +x "$idp_stub"
  apiprobe="$idp_stub"
  baseline_src="$stub_dir"
  local answer want
  for answer in "supported|returned 0" "unsupported: no admin schema|returned 1" \
    "Supported|ENDED" "unsupported|ENDED" "|ENDED" "supported, mostly|ENDED"; do
    want="${answer#*|}"
    got="$(STUB_ANSWER="${answer%%|*}" bash -c "$(declare -f fail_code fail say note idp_baseline_supported)
      $(declare -p apiprobe baseline_src baseline_tag)
      idp_baseline_supported; echo \"returned \$?\"" 2>/dev/null | grep -o 'returned [0-9]*' || true)"
    [[ "${got:-ENDED}" == "$want" ]] ||
      fail "SELF-TEST FAILED: idp_baseline_supported over the answer '${answer%%|*}' gave '${got:-ENDED}', want '$want'"
  done
  got="$(STUB_ANSWER=supported STUB_EXIT=1 bash -c "$(declare -f fail_code fail say note idp_baseline_supported)
    $(declare -p apiprobe baseline_src baseline_tag)
    idp_baseline_supported; echo \"returned \$?\"" 2>/dev/null | grep -o 'returned [0-9]*' || true)"
  [[ -z "$got" ]] ||
    fail "SELF-TEST FAILED: idp_baseline_supported read a FAILED apiprobe (exit 1) as an answer ('$got')"
  # signer_baseline_supported fails both ways: an answer read as "yes" leaves a baseline that
  # cannot sign at the default, and its seed is refused by name; one read as "no" makes the
  # edit the shipped default does not need. So it gets the same exact-word contract.
  local signer_stub="$stub_dir/signerbaseline"
  cat > "$signer_stub" <<'STUB'
#!/usr/bin/env bash
[[ "$1 $2" == "signerbaseline --baseline-schemas" ]] || { echo "unexpected argv: $*" >&2; exit 64; }
printf '%s\n' "$STUB_ANSWER"
exit "${STUB_EXIT:-0}"
STUB
  chmod +x "$signer_stub"
  apiprobe="$signer_stub"
  for answer in "supported|returned 0" "unsupported: no signer registry|returned 1" \
    "Supported|ENDED" "unsupported|ENDED" "|ENDED" "supported, mostly|ENDED"; do
    want="${answer#*|}"
    got="$(STUB_ANSWER="${answer%%|*}" bash -c "$(declare -f fail_code fail say note signer_baseline_supported)
      $(declare -p apiprobe baseline_src baseline_tag)
      signer_baseline_supported; echo \"returned \$?\"" 2>/dev/null | grep -o 'returned [0-9]*' || true)"
    [[ "${got:-ENDED}" == "$want" ]] ||
      fail "SELF-TEST FAILED: signer_baseline_supported over the answer '${answer%%|*}' gave '${got:-ENDED}', want '$want'"
  done
  got="$(STUB_ANSWER=supported STUB_EXIT=1 bash -c "$(declare -f fail_code fail say note signer_baseline_supported)
    $(declare -p apiprobe baseline_src baseline_tag)
    signer_baseline_supported; echo \"returned \$?\"" 2>/dev/null | grep -o 'returned [0-9]*' || true)"
  [[ -z "$got" ]] ||
    fail "SELF-TEST FAILED: signer_baseline_supported read a FAILED apiprobe (exit 1) as an answer ('$got')"
  baseline_src="$saved_src"
  note "only the exact word 'supported' stands the stub provider up for the baseline, and only 'unsupported: ...' makes the assignment edit; an unreadable answer ends the run"

  apiprobe="$saved_apiprobe"
  baseline_tag="$saved"
  rm -rf "$stub_dir"
  note "the window reaches apiprobe verify, and its exit code comes back unchanged"

  # cmd_verify itself needs a cluster (need_all, a built apiprobe), so what selftest can
  # hold it to is its SHAPE: the drill goes through drill_verify, and never around it.
  # A direct run_verify there would drop the window with every check above still green.
  local verify_body
  verify_body="$(declare -f cmd_verify)"
  [[ "$verify_body" == *"drill_verify"* && "$verify_body" != *"run_verify"* ]] ||
    fail "SELF-TEST FAILED: cmd_verify must call drill_verify and never run_verify directly;
a direct call runs THE DRILL with no auth window"
  note "cmd_verify reaches apiprobe only through drill_verify"

  say "operator_in_step"
  expect_step "ghcr.io/devicechain-io/operator:v0.12.0" "v0.12.0" 0 "a matching published tag is IN STEP"
  expect_step "ghcr.io/devicechain-io/operator:v0.11.0" "v0.12.0" 1 "the baseline's tag is SKEW"
  expect_step "localhost:5000/operator:head-20260819" "head-20260819" 0 "a registry PORT is not read as a tag"
  expect_step "localhost:5000/operator" "head-20260819" 2 "an untagged reference cannot tell, and says so"
  expect_step "ghcr.io/devicechain-io/operator@sha256:abc123" "v0.12.0" 2 "a bare digest pin cannot tell, and says so"
  local index_pin other_pin
  printf -v index_pin 'sha256:%064d' 1
  printf -v other_pin 'sha256:%064d' 2
  expect_step "ghcr.io/devicechain-io/operator:v2.0.0-rc.1@$index_pin" "v2.0.0-rc.1" 0 "the released tag and pin are IN STEP"
  expect_step "ghcr.io/devicechain-io/operator:v1.18.3@$index_pin" "v2.0.0-rc.1" 1 "the pinned bridge tag is SKEW"
  expect_step "ghcr.io/devicechain-io/operator:v2.0.0-rc.1@sha256:short" "v2.0.0-rc.1" 1 "a malformed index pin is refused"
  expect_step "localhost:5000/operator@$index_pin" "head-20260819" 2 "a registry PORT before a bare digest still cannot tell"
  expect_step "ghcr.io/devicechain-io/operator:v2.0.0-rc.1@$index_pin" "v2.0.0-rc.1" 0 "the wanted index digest is IN STEP" "$index_pin"
  expect_step "ghcr.io/devicechain-io/operator:v2.0.0-rc.1@$other_pin" "v2.0.0-rc.1" 1 "a different index digest is SKEW" "$index_pin"
  expect_step "ghcr.io/devicechain-io/operator:v2.0.0-rc.1" "v2.0.0-rc.1" 1 "a required digest is missing" "$index_pin"

  # LOCKSTEP, not a restatement. apiprobe owns the exit codes this rig imports and
  # branches on; the operator finding needs one of its own, and the two vocabularies
  # live in different files with nothing but this check between them.
  say "the operator finding's exit code is apiprobe's to collide with"
  local apiprobe_src="$repo_root/backend/tools/apiprobe/main.go" taken
  taken="$(grep -oE '^\s*exit[A-Za-z]+ = [0-9]+' "$apiprobe_src" | grep -oE '[0-9]+$' | sort -u | tr '\n' ' ')"
  [[ -n "$taken" ]] ||
    fail "SELF-TEST FAILED: no exit-code constants found in $apiprobe_src. This check
reads them out of apiprobe's source rather than repeating them, so it has just
stopped checking anything — the constants moved or were renamed."
  local code
  for code in $taken; do
    [[ "$code" != "$exit_operator_skew" ]] ||
      fail "SELF-TEST FAILED: exit $exit_operator_skew means the operator-skew finding here AND
one of apiprobe's verdicts there. The same number in one log for two different
things is how a control HOLDING reads as a release defect. Pick another."
  done
  note "apiprobe uses [$taken]; the operator finding uses $exit_operator_skew"

  say "operator_namespace"
  local ns
  ns="$(operator_namespace)"
  [[ -n "$ns" ]] ||
    fail "SELF-TEST FAILED: backend/k8s/config/default/kustomization.yaml declares no namespace,
so the operator check would have nothing to look in. This is the lockstep half of
the self-test: the rig reads that file rather than repeating the namespace, and
this is where a rename is supposed to be caught."
  note "the operator overlay still declares a namespace ($ns)"

  say "ko is a build-path tool"
  local saved_for_ko="$upgrade_images"
  upgrade_images=build
  ko_required || fail "SELF-TEST FAILED: the build path does not think it needs ko, so need_all
would let a run reach build-images.sh without a builder."
  note "the build path requires ko"
  upgrade_images=pull
  ! ko_required || fail "SELF-TEST FAILED: the pull path thinks it needs ko. It builds no image
at all, and demanding a builder there is what killed the first pull-path run three
seconds in — the gate correctly skips installing one."
  note "the pull path does not"
  upgrade_images="$saved_for_ko"

  say "the image-source modes"
  local saved_images="$upgrade_images" saved_tag="$upgrade_tag" saved_baseline="$baseline_tag"
  # 🔴 ASSERTS THE REASON, NOT JUST THE CODE — and the first version of this did
  # only the code, which cost three false greens at once. Every refusal here exits
  # 1, so "returned 1" holds equally against a check that fired for something else
  # entirely: a mutation that made an unknown tag SKIP the chart comparison still
  # exited 1 (on the next check down), a mutation that made both sides read the
  # SAME tree still exited 1 (the case was being refused as a self-upgrade before
  # it ever reached the comparison), and a broken `-n` guard still exited 1 (the
  # empty string simply compared unequal). All three passed. This rig already
  # writes the rule down for its own controls — "a failure for the wrong reason is
  # not a control" — and the self-test was not following it.
  #
  # `want` is a fragment of the message the intended check emits; the empty string
  # means the call must SUCCEED.
  expect_mode() {
    local want="$1" label="$2" out
    rc=0
    out="$( ( validate_upgrade_mode ) 2>&1 )" || rc=$?
    if [[ -z "$want" ]]; then
      [[ "$rc" -eq 0 ]] ||
        fail "SELF-TEST FAILED ($label): validate_upgrade_mode refused what it should accept.
$out"
      note "$label"
      return
    fi
    [[ "$rc" -ne 0 ]] ||
      fail "SELF-TEST FAILED ($label): validate_upgrade_mode accepted what it should refuse."
    [[ "$out" == *"$want"* ]] ||
      fail "SELF-TEST FAILED ($label): it refused, but for the WRONG REASON — the message
does not mention '$want'. A refusal that fires from a different check holds just as
well against a version where the intended one has stopped working. It said:
$out"
    note "$label"
  }
  upgrade_images="build" upgrade_tag=""
  expect_mode "" "build needs no tag"
  upgrade_images="pull" upgrade_tag=""
  expect_mode "needs DC_UPGRADE_TAG" "pull without a tag is refused"
  upgrade_images="pull" upgrade_tag="$baseline_tag"
  expect_mode "both" "upgrading the baseline to itself is refused"
  upgrade_images="pull" upgrade_tag="v9.9.9"
  expect_mode "is not a tag in this repository" "a tag this repository has never seen is refused, not skipped"
  upgrade_images="rebuild" upgrade_tag=""
  expect_mode "must be 'build' or 'pull'" "an unknown mode is refused"

  # The chart/images lockstep, both directions. A guard that only ever refuses is
  # indistinguishable from one wired shut, so the agreeing case is the one that
  # makes the refusal mean something. Both are asked of the REAL repository: a
  # tag whose chart differs from HEAD's, and a tag whose chart is HEAD's by
  # construction.
  # 🔴 TWO DIFFERENT CAUSES, NAMED SEPARATELY. "no tags at all" is a shallow clone
  # and says nothing about the tree; "tags, but none whose chart differs" is a real
  # (if unlikely) condition in which this case has nothing to measure. Reporting the
  # first as the second is the misdiagnosis this whole slice keeps running into —
  # and it happened here, on the first CI run, where a shallow checkout was reported
  # as "no stable tag carries a chart different from HEAD's".
  if [[ -z "$baseline_tag_for_chart_test" ]]; then
    has_stable_tag <<<"$(git -C "$repo_root" tag -l 'v[0-9]*.[0-9]*.[0-9]*')" ||
      fail "SELF-TEST FAILED: this repository shows no stable release tags, so the chart
lockstep case has no release to measure against. A shallow clone is the usual cause —
this check needs history (fetch-depth: 0), and it refuses rather than skip, because
'checked and agreed' must not read the same as 'could not look'."
    fail "SELF-TEST FAILED: every stable tag carries the same chart as HEAD, so the
refusal case cannot be exercised. That is not a pass — this check has nothing to
measure."
  fi
  # 🔴 The baseline is moved off the target deliberately. The newest stable tag is
  # usually the DEFAULT baseline too, so leaving it alone made this case refuse as a
  # self-upgrade and never reach the chart comparison at all — a green that meant
  # only that some earlier check still worked.
  baseline_tag="$baseline_tag_for_chart_test-not-the-target"
  upgrade_images="pull" upgrade_tag="$baseline_tag_for_chart_test"
  expect_mode "different releases" "a tag whose chart differs from HEAD is refused"

  # 🔴 NOTHING BELOW WRITES TO THE REPOSITORY. The first version created and deleted
  # tags, which is wrong twice over: this checkout's .git is shared with other
  # worktrees, so a self-test killed between create and delete leaves an entry for
  # someone else to find — the same reason the rig uses `git archive` rather than
  # `git worktree add`. And it needed `git commit-tree`, which needs a committer
  # identity; a hosted runner has none, so the check died with a git fatal error
  # rather than a verdict. Every case here uses a commit-ish the repository already
  # has.
  #
  # HEAD is the accepted case by construction: its chart tree is trivially its own.
  upgrade_images="pull" upgrade_tag="HEAD"
  expect_mode "" "a target carrying THIS chart is accepted"

  # 🔴 A target with NO CHART AT ALL must say it could not READ one — not that the
  # two are different releases. Both refuse, so the outcome is the same and the
  # SENTENCE is not: "the chart and the images are different releases" sends a
  # reader after a version mismatch that does not exist. This rig's whole argument
  # is that INCONCLUSIVE and FINDING are different results.
  #
  # The root commit predates the chart, so it is that case without inventing one.
  local root
  root="$(git -C "$repo_root" rev-list --max-parents=0 HEAD | tail -1)"
  [[ -n "$root" ]] || fail "SELF-TEST FAILED: this repository reports no root commit."
  ! git -C "$repo_root" rev-parse --verify -q "$root:deploy/helm/devicechain" >/dev/null 2>&1 ||
    fail "SELF-TEST FAILED: the root commit $root already carries deploy/helm/devicechain, so
the no-chart case has nothing to measure. That is not a pass — find another
commit-ish without the chart, or this check has quietly stopped checking."
  upgrade_images="pull" upgrade_tag="$root"
  expect_mode "could not read the chart tree" "a target carrying no chart says it could not READ one"

  upgrade_images="$saved_images" upgrade_tag="$saved_tag" baseline_tag="$saved_baseline"

  # ---- the infrastructure comparison ----------------------------------------
  # Its NEGATIVE controls first: a broker that carries no limit at all (what a v0.18.0
  # instance runs), and one carrying the same amount spelled differently, must both
  # fail — the module passes the literal, so only the literal is a match. And a tree
  # value that could not be read must be its own answer, never a pass.
  say "the infrastructure comparison"
  expect_infra() {
    local have="$1" want="$2" expected="$3" label="$4"
    rc=0
    infra_compare "$have" "$want" || rc=$?
    [[ "$rc" -eq "$expected" ]] ||
      fail "SELF-TEST FAILED ($label): infra_compare '$have' '$want' returned $rc, wanted $expected"
    note "$label"
  }
  expect_infra "" "2Gi" 1 "a broker with no limit is NOT at the release"
  expect_infra "2048Mi" "2Gi" 1 "the same amount spelled differently is NOT the literal the module passes"
  expect_infra "2Gi" "2Gi" 0 "the release's own value is a match"
  expect_infra "2Gi" "" 2 "an unreadable tree value cannot tell, and says so"
  [[ -n "$(tofu_default "$repo_root/deploy/opentofu/instance/variables.tf" nats_memory_limit)" ]] ||
    fail "SELF-TEST FAILED: the tree's nats_memory_limit default cannot be read, so 'infra' would measure nothing"
  [[ -n "$(awk -F'"' '/"wal_compression"[[:space:]]*=/{print $4; exit}' "$repo_root/deploy/opentofu/instance/main.tf")" ]] ||
    fail "SELF-TEST FAILED: the tree's wal_compression literal cannot be read, so 'infra' would measure nothing"
  note "both values 'infra' measures against can be read out of the tree"

  selftest_policy
  selftest_superuser_password
  selftest_baseline_writable
  selftest_v19
  selftest_bulkchange
  selftest_bc_snapshot_off
  selftest_claims
  selftest_unscoped
  selftest_automation
  selftest_reviewroll
  selftest_bulkroll
  selftest_v118
  selftest_v20
  v20_pause_count selftest
  selftest_drill_reads

  say "SELF-TEST PASSED"
}

# selftest_drill_reads covers the pure halves of the save-door gate, the analytics view verdict and the
# newer-surface counter read, each handed what it must accept and what it must refuse.
selftest_drill_reads() {
  say "SELF-TEST: the save-door gate, the analytics view verdict and the skip counter read"
  local d metrics
  d="$(mktemp -d)"
  printf 'type DeviceProfileVersion {\n    version: Int!\n    authoredVia: [AuthoredVia!]!\n}\n' >"$d/new.graphql"
  printf 'type DeviceProfileVersion {\n    version: Int!\n}\ntype Other {\n    authoredVia: [AuthoredVia!]!\n}\n' >"$d/old.graphql"
  authored_via_served "$d/new.graphql" ||
    fail "SELF-TEST FAILED: authored_via_served missed authoredVia on DeviceProfileVersion"
  ! authored_via_served "$d/old.graphql" ||
    fail "SELF-TEST FAILED: authored_via_served read another type's authoredVia as DeviceProfileVersion's"
  rm -rf "$d"

  [[ -z "$(oldpod_views_problem $'a 1 security_barrier=true\nb 2 security_barrier=true' $'a 1 security_barrier=true\nb 2 security_barrier=true')" ]] ||
    fail "SELF-TEST FAILED: oldpod_views_problem reported identical views as changed"
  [[ -n "$(oldpod_views_problem $'a 1 security_barrier=true' $'a 9 security_barrier=true')" ]] ||
    fail "SELF-TEST FAILED: oldpod_views_problem passed a changed definition"
  [[ -n "$(oldpod_views_problem $'a 1 security_barrier=true' $'a 1 ')" ]] ||
    fail "SELF-TEST FAILED: oldpod_views_problem passed a dropped security_barrier"
  [[ -n "$(oldpod_views_problem $'a 1 x\nb 2 x' $'a 1 x')" ]] ||
    fail "SELF-TEST FAILED: oldpod_views_problem passed a dropped view"
  [[ -n "$(oldpod_views_problem '' '')" ]] ||
    fail "SELF-TEST FAILED: oldpod_views_problem passed two empty listings, which compare nothing"

  metrics=$'# HELP dc_em_analytics_reconcile_newer_surface_skips_total skips\n# TYPE dc_em_analytics_reconcile_newer_surface_skips_total counter\ndc_em_analytics_reconcile_newer_surface_skips_total 2\ndc_em_analytics_reconcile_platform_collisions_total 0'
  [[ "$(oldpod_counter "$metrics" analytics_reconcile_newer_surface_skips_total)" == 2 ]] ||
    fail "SELF-TEST FAILED: oldpod_counter did not read the counter's value"
  ! oldpod_counter $'dc_em_analytics_reconcile_platform_collisions_total 0' analytics_reconcile_newer_surface_skips_total >/dev/null ||
    fail "SELF-TEST FAILED: oldpod_counter read a value for a counter that is not exported"
  note "the save-door gate, the view verdict and the counter read each refuse what they must ✓"

  # The closing line names every control this run did not demonstrate, and names none when all ran.
  local f banner
  f="$(mktemp)"
  banner="$(drill_complete_banner v1.16.0 "$f")"
  [[ "$banner" != *"NOT RUN"* ]] || fail "SELF-TEST FAILED: the closing line names a control not run when none was recorded"
  printf 'save-door-UNKNOWN|no save doors\nbulkchange-writer-trigger|protocol baseline\nsave-door-UNKNOWN|again\n' >"$f"
  banner="$(drill_complete_banner v1.16.0 "$f")"
  [[ "$banner" == *"CONTROLS NOT RUN ON THIS BASELINE (v1.16.0)"* && "$banner" == *"  - save-door-UNKNOWN: no save doors"* &&
    "$banner" == *"  - bulkchange-writer-trigger: protocol baseline"* ]] ||
    fail "SELF-TEST FAILED: the closing line does not name both recorded skips: $banner"
  [[ "$(grep -c 'save-door-UNKNOWN' <<<"$banner")" == 1 ]] || fail "SELF-TEST FAILED: a control recorded twice is named twice"
  rm -f "$f"
  note "the closing line names every control this baseline could not run, and none when all ran ✓"
}

# selftest_baseline_writable covers the two things a baseline that ships update-management
# needs before the seed can write its rows: the object store dcctl gives a cluster it names
# (choose_cluster_target), and the rig-only edit that lets an artifact be assigned. Both
# fail in the LOUD direction on a real run (a refusal by name), but only after a cluster
# and several minutes, which is why the decisions are pinned here.
selftest_baseline_writable() {
  say "the baseline is bound the way a default install is, and can assign an artifact"
  local stub_dir saved_dcctl="$baseline_dcctl" saved_target_file="$cluster_target_file" case want got
  stub_dir="$(mktemp -d)"
  # Help text as cobra prints it: the real lines, cut down. HELP_KIND picks the variant.
  cat > "$stub_dir/dcctl" <<'STUB'
#!/usr/bin/env bash
[[ "$1 $2" == "bootstrap --help" ]] || { echo "unexpected argv: $*" >&2; exit 64; }
case "$HELP_KIND" in
  named)    printf '%s\n' 'Flags:' \
              '      --cluster string                              kind cluster to target (default "devicechain")' \
              '      --kube-context string                         build the instance on the cluster this context reaches' ;;
  unnamed)  printf '%s\n' 'Flags:' \
              '      --kube-context string                         build the instance on the cluster this context reaches' ;;
  prefix)   printf '%s\n' 'Flags:' \
              '      --cluster-name string                         a prefix of the flag is not the flag' \
              '      --kube-context string                         build the instance on the cluster this context reaches' ;;
  notflags) printf '%s\n' 'Error: unknown command "bootstrap" for "dcctl"' ;;
  failed)   printf '%s\n' 'Flags:' '      --cluster string' '      --kube-context string'; exit 1 ;;
esac
STUB
  chmod +x "$stub_dir/dcctl"
  baseline_dcctl="$stub_dir/dcctl"
  cluster_target_file="$stub_dir/cluster-target"
  # Run in a subshell, because fail exits: "mode=..." is printed only when the function
  # RETURNED, so a run it ended reads ENDED, never as the kube-context answer.
  for case in "named|mode=cluster" "unnamed|mode=kube-context" "prefix|mode=kube-context" \
    "notflags|ENDED" "failed|ENDED"; do
    want="${case#*|}"
    rm -f "$cluster_target_file"
    got="$(HELP_KIND="${case%%|*}" bash -c "set -euo pipefail
      $(declare -f fail_code fail say note choose_cluster_target)
      $(declare -p baseline_dcctl baseline_tag cluster kube_context cluster_target_file)
      choose_cluster_target; echo \"mode=\$(cat \"\$cluster_target_file\")\"" 2>/dev/null | grep '^mode=' || true)"
    [[ "${got:-ENDED}" == "$want" ]] ||
      fail "SELF-TEST FAILED: choose_cluster_target over help '${case%%|*}' gave '${got:-ENDED}', want '$want'"
  done
  note "a baseline that takes --cluster is bound by name; one that predates it by context; an unreadable flag list ends the run"

  # ...and what each recorded answer makes every later call pass. The empty instance_target
  # is the point of the 'cluster' answer: upgrade and destroy then read the binding bootstrap
  # recorded, and a --kube-context there would name a binding the instance does not have.
  for case in "cluster|--cluster $cluster||" \
    "kube-context|--kube-context $kube_context|--kube-context $kube_context|" \
    "|ENDED" "context|ENDED"; do
    want="${case#*|}"
    printf '%s' "${case%%|*}" >"$cluster_target_file"
    got="$(bash -c "set -euo pipefail
      $(declare -f fail_code fail say note load_cluster_target)
      $(declare -p cluster kube_context cluster_target_file)
      load_cluster_target; echo \"targets=\${install_target[*]:-}|\${instance_target[*]:-}|\"" 2>/dev/null | grep '^targets=' || true)"
    got="${got#targets=}"
    [[ "${got:-ENDED}" == "$want" ]] ||
      fail "SELF-TEST FAILED: load_cluster_target over '${case%%|*}' gave '${got:-ENDED}', want '$want'"
  done
  rm -f "$cluster_target_file"
  got="$(bash -c "set -euo pipefail
    $(declare -f fail_code fail say note load_cluster_target)
    $(declare -p cluster kube_context cluster_target_file)
    load_cluster_target; echo loaded" 2>/dev/null || true)"
  [[ -z "$got" ]] || fail "SELF-TEST FAILED: load_cluster_target with no recorded answer returned instead of ending the run"
  baseline_dcctl="$saved_dcctl" cluster_target_file="$saved_target_file"
  rm -rf "$stub_dir"
  note "each recorded answer sets both targets; a missing or unknown one ends the run"

  # 🔴 THE CALL SITES, which is where the failure this exists for actually happened: every
  # function above was correct and the install simply named the cluster by context. Every
  # dcctl install/bootstrap goes through install_target, every upgrade through
  # instance_target, and none names the context by hand; and both seeds that can write
  # update-assignment are preceded by the edit that lets them.
  local fn body line n
  for fn in cmd_up cmd_upgrade cmd_recreate; do
    body="$(declare -f "$fn")"
    n=0
    while IFS= read -r line; do
      case "$line" in
        *'_dcctl" install local'* | *'_dcctl" bootstrap local'*)
          [[ "$line" == *install_target* && "$line" != *--kube-context* ]] ||
            fail "SELF-TEST FAILED: $fn runs a dcctl install/bootstrap that does not name the cluster through
install_target: $line"
          n=$((n + 1))
          ;;
        *'_dcctl" upgrade local'*)
          [[ "$line" == *instance_target* && "$line" != *--kube-context* ]] ||
            fail "SELF-TEST FAILED: $fn runs a dcctl upgrade that does not name the cluster through instance_target: $line"
          n=$((n + 1))
          ;;
      esac
    done <<<"$body"
    [[ $n -gt 0 ]] || fail "SELF-TEST FAILED: found no dcctl install/bootstrap/upgrade in $fn, so the check above checked nothing"
    [[ "$fn" == cmd_up || "$body" == *load_cluster_target* ]] ||
      fail "SELF-TEST FAILED: $fn names the cluster without loading what 'up' recorded"
  done
  body="$(declare -f cmd_up)"
  [[ "$body" == *choose_cluster_target*load_cluster_target*'_dcctl" '*' local '* ]] ||
    fail "SELF-TEST FAILED: cmd_up does not choose and load the cluster target before it installs"
  body="$(declare -f cmd_up)"
  [[ "$body" == *'if ! signer_baseline_supported'*allow_unverified_artifacts*'" seed '* ]] ||
    fail "SELF-TEST FAILED: cmd_up does not let update-management assign an unverified artifact before it
seeds a baseline that cannot sign, so the seed's update-assignment is refused on such a baseline"
  body="$(declare -f cmd_tablesweep)"
  [[ "$body" == *'" seed '*'probe_stringmetric "$sweep_receipt"'*'" tablesweep '* ]] ||
    fail "SELF-TEST FAILED: the table sweep must round-trip a reading under its own receipt before counting"
  [[ "$body" != *allow_unverified_artifacts* ]] ||
    fail "SELF-TEST FAILED: cmd_tablesweep allows unverified artifacts, although its seed signs the artifact it
assigns: the sweep would run against a deviation from the shipped default in the area under test"
  note "every dcctl install, bootstrap and upgrade names the cluster as recorded, and only a baseline that cannot sign gets the assignment edit"

  # The document edit keeps what was there and adds the one setting. The empty document
  # is the real case (the chart renders "{}" for an area with no override); the second
  # proves a setting already present survives rather than being replaced.
  local doc
  for case in '{}|{"updates":{"allowUnverifiedArtifacts":true}}' \
    '{"updates":{"maxArtifactBytes":5}}|{"updates":{"maxArtifactBytes":5,"allowUnverifiedArtifacts":true}}' \
    '{"rdbConfiguration":{"x":1}}|{"rdbConfiguration":{"x":1},"updates":{"allowUnverifiedArtifacts":true}}'; do
    doc="${case%%|*}" want="${case#*|}"
    got="$(allow_unverified_artifacts_doc <<<"$doc")"
    [[ "$(jq -cS . <<<"$got")" == "$(jq -cS . <<<"$want")" ]] ||
      fail "SELF-TEST FAILED: allow_unverified_artifacts_doc turned '$doc' into '$got', want '$want'"
  done
  ! got="$(allow_unverified_artifacts_doc <<<'"not an object"' 2>/dev/null)" ||
    fail "SELF-TEST FAILED: allow_unverified_artifacts_doc accepted a non-object document and produced '$got'"
  note "the assignment edit adds the one setting and keeps the rest"
}

# selftest_superuser_password covers how the drill decides which password the baseline
# seeded the superuser with. Offline: the Secret branch is pointed at a kube-context that
# does not exist, so it can only ever fail — which is what it must do rather than fall
# back to the literal.
selftest_superuser_password() {
  say "the superuser password the baseline seeded"
  local fixture saved_src="$baseline_src" saved_ctx="$kube_context" out rc cfg
  fixture="$(mktemp -d)"
  cfg="$fixture/backend/services/user-management/config/configuration.go"
  mkdir -p "$(dirname "$cfg")"
  kube_context="dc-upgrade-rig-selftest-no-such-context"
  baseline_src="$fixture"

  # A release that seeded the literal, from ITS OWN source rather than a line typed
  # here — so a pattern that stopped matching the real line fails this case instead of
  # sending every such baseline to a Secret it never had.
  git -C "$repo_root" show "v0.17.0:backend/services/user-management/config/configuration.go" >"$cfg" 2>/dev/null ||
    fail "SELF-TEST FAILED: v0.17.0's user-management configuration could not be read, so the literal case has nothing to measure."
  out="$(superuser_password)" || fail "SELF-TEST FAILED: a baseline that seeded the literal was not recognised."
  [[ "$out" == "devicechain" ]] || fail "SELF-TEST FAILED: a baseline that seeded the literal did not yield it."
  note "a baseline that defaulted the seed password yields that literal"

  # This tree generates the password, so the literal must NOT be offered for it.
  cp "$repo_root/backend/services/user-management/config/configuration.go" "$cfg"
  rc=0
  out="$(superuser_password 2>/dev/null)" || rc=$?
  [[ $rc -ne 0 && -z "$out" ]] ||
    fail "SELF-TEST FAILED: a baseline that generates the password was answered without its Secret (rc=$rc)."
  note "a baseline that generates the password is read from its Secret, never the literal"

  rm -f "$cfg"
  rc=0
  superuser_password >/dev/null 2>&1 || rc=$?
  [[ $rc -ne 0 ]] || fail "SELF-TEST FAILED: no baseline source was answered as though it said something."
  note "no baseline source is a failure, not a guess"

  baseline_src="$saved_src" kube_context="$saved_ctx"
  rm -rf "$fixture"
}

# selftest_policy covers the file that decides WHICH DRILL RUNS.
#
# 🔴 IT IS THE HIGHEST-CONSEQUENCE STRING IN THIS RIG AND NO CLUSTER STEP READS IT
# TWICE. A parse that silently answered `none` for an unreadable file would send every
# release down the data drill; one that answered `recreate` for everything would stand
# the data drill down permanently and report green. Both are a gate that cannot fail,
# which is why every case below asserts the REASON a refusal fired rather than that one
# did.
selftest_policy() {
  say "the baseline policy"

  local fixture saved_policy="$baseline_policy_file" saved_baseline="$baseline_tag" rc out
  fixture="$(mktemp)"
  baseline_policy_file="$fixture"

  # expect_policy <expected-value-or-empty> <message-fragment-when-refusing> <label>
  # An empty first argument means the read must REFUSE, and the second says with which
  # sentence — the same rule expect_mode follows, for the same reason: every refusal
  # here exits 1, so "it failed" holds against a check that fired somewhere else.
  expect_policy() {
    local want="$1" why="$2" label="$3"
    rc=0
    out="$( ( recreate_ceiling ) 2>&1 )" || rc=$?
    if [[ -n "$want" ]]; then
      [[ "$rc" -eq 0 ]] ||
        fail "SELF-TEST FAILED ($label): the policy was refused where it should be read.
$out"
      [[ "$out" == "$want" ]] ||
        fail "SELF-TEST FAILED ($label): the policy read as '$out', wanted '$want'"
      note "$label"
      return
    fi
    [[ "$rc" -ne 0 ]] ||
      fail "SELF-TEST FAILED ($label): the policy was ACCEPTED and read as '$out'. A value
this rig cannot compare picks a drill silently."
    [[ "$out" == *"$why"* ]] ||
      fail "SELF-TEST FAILED ($label): it refused, but for the WRONG REASON — the message
does not mention '$why'. It said:
$out"
    note "$label"
  }

  printf 'recreate-at-or-below: v0.16.0\n' >"$fixture"
  expect_policy "v0.16.0" "" "a declared ceiling is read"
  printf '# a comment naming recreate-at-or-below: v9.9.9 must not be read as one\nrecreate-at-or-below:   v0.16.0   \n' >"$fixture"
  expect_policy "v0.16.0" "" "surrounding whitespace is trimmed"
  printf 'recreate-at-or-below: none\n' >"$fixture"
  expect_policy "none" "" "'none' is a value, not an absence"
  : >"$fixture"
  expect_policy "" "exactly one is a decision" "a file declaring nothing is refused"
  printf 'recreate-at-or-below: v0.16.0\nrecreate-at-or-below: v0.11.0\n' >"$fixture"
  expect_policy "" "exactly one is a decision" "two declarations are refused rather than one picked"
  printf 'recreate-at-or-below: latest\n' >"$fixture"
  expect_policy "" "neither 'none' nor a vX.Y.Z" "a value that is not a release is refused"
  printf 'recreate-at-or-below:\n' >"$fixture"
  expect_policy "" "neither 'none' nor a vX.Y.Z" "an empty value is refused"
  rm -f "$fixture"
  baseline_policy_file="$repo_root/no-such-policy-file"
  expect_policy "" "does not exist" "a missing policy file is refused, not defaulted"

  # --- the comparison -------------------------------------------------------
  # 🔴 THE BOUNDARY IS INCLUSIVE, AND OFF BY ONE IN EITHER DIRECTION IS A SILENT
  # WRONG DRILL. The ceiling release itself is recreate-only; the one above it is the
  # first that must upgrade. Both neighbours are asked, so a `<` written where `<=`
  # was meant cannot pass.
  fixture="$(mktemp)"
  baseline_policy_file="$fixture"
  printf 'recreate-at-or-below: v0.16.0\n' >"$fixture"
  expect_drill() {
    local tag="$1" want="$2"
    baseline_tag="$tag"
    local got
    got="$(upgrade_mode)"
    [[ "$got" == "$want" ]] ||
      fail "SELF-TEST FAILED: baseline $tag under a v0.16.0 ceiling selects the '$got'
drill, wanted '$want'. The wrong drill does not merely fail — the data drill on an
unupgradeable baseline reports a defect in the release, and the recreate drill on an
upgradeable one reports a missing refusal."
    note "baseline $tag → $want"
  }
  expect_drill v0.15.2 recreate
  expect_drill v0.16.0 recreate
  expect_drill v0.16.1 data
  expect_drill v0.17.0 data
  expect_drill v1.0.0 data
  # And `none` must move every one of them, or the escape hatch is not one.
  printf 'recreate-at-or-below: none\n' >"$fixture"
  expect_drill v0.15.2 data
  expect_drill v0.16.0 data
  rm -f "$fixture"

  baseline_policy_file="$saved_policy"
  baseline_tag="$saved_baseline"

  # --- and the REAL file, which is what CI will read ------------------------
  # 🔴 A POLICY NAMING A TAG THIS REPOSITORY DOES NOT HAVE WOULD COMPARE PERFECTLY AND
  # MEAN NOTHING. `sort -V` ranks any two strings, so a typo'd ceiling silently
  # reclassifies every baseline below it. The ceiling has to be a release that exists.
  local ceiling
  ceiling="$(recreate_ceiling)"
  if [[ "$ceiling" != none ]]; then
    git -C "$repo_root" rev-parse --verify "$ceiling^{commit}" >/dev/null 2>&1 ||
      fail "SELF-TEST FAILED: hack/upgrade-baseline-policy names '$ceiling', which is not a
tag in this repository. Version ordering will happily compare a typo against every real
tag and answer confidently — so a ceiling that does not exist reclassifies baselines
rather than failing. (A shallow clone shows the same symptom; this check needs history.)"
    note "the declared ceiling $ceiling is a real release"
  else
    note "the policy declares no recreate-only baselines"
  fi
  note "this tree's baseline $baseline_tag selects the '$(upgrade_mode)' drill"
}

# ---------------------------------------------------------------------------
# down
# ---------------------------------------------------------------------------

# remove_cluster_state deletes dcctl's local state for the rig's kind cluster:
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
# This rig owns its context name outright (devicechain-upgrade exists for nothing
# else), so once that cluster is gone no record naming it can describe a live cluster.
# (Same shape as hack/dr-rig.sh.)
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

# delete_cluster deletes the rig's kind cluster and dcctl's local state for it.
# The UID is read BEFORE the delete, because afterwards there is nothing left to ask.
delete_cluster() {
  local name="$cluster" context="$kube_context" uid=""
  if grep -qx -- "$name" <<<"$(kind get clusters 2>/dev/null)"; then
    uid="$(kubectl --context "$context" get ns kube-system -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
    say "deleting kind cluster $name"
    kind delete cluster --name "$name"
  fi
  remove_cluster_state "$uid" "$context"
}

# destroy_rig_instance runs `dcctl destroy` for the drill's instance, on a cluster
# that is still there to be torn down from.
#
# WHY DESTROY BEFORE `kind delete cluster`, when deleting the cluster takes the
# instance with it anyway: destroying first exercises the real teardown an operator
# runs, and leaves no local instance state behind it.
#
# 🔴 WITH $target_dcctl, THE WORKING TREE'S BUILD — NOT $baseline_dcctl. The destroy
# being exercised is the one this branch ships; the baseline's is a released binary
# nobody is testing here. That has a cost this rig has to absorb: after an `up` that
# never reached `upgrade`, the instance was built by the BASELINE, and its local state
# can be in a shape the new destroy refuses (or, from a dcctl predating
# ~/.devicechain/instances/, in the legacy ~/.devicechain/<name>, which the directory
# check below does not see and so skips). Neither is a finding for `down` to stop on:
# the cluster delete and remove_instance_state below clear both layouts regardless.
#
# 🔴 SO IT NEVER ABORTS `down`. The rig runs `set -euo pipefail`, so a failing destroy
# left unguarded would exit before the cluster is deleted. Hence `|| warn`. And it
# skips, SAYING WHY, when there is no dcctl, no instance state, or no cluster.
#
# --kube-context is passed rather than left to the instance record, which a baseline
# dcctl may never have written: without one destroy guesses kind-<instance>, which is
# not this rig's cluster. The exception is an instance bound by --cluster (see
# choose_cluster_target): that binding is the record's, and the record is checked for
# below; a --kube-context would name a binding the instance does not have.
destroy_rig_instance() {
  if [[ ! -x "$target_dcctl" ]]; then
    note "not destroying instance $instance: the working tree's dcctl is not built at $target_dcctl"
    return 0
  fi
  if [[ ! -d "${HOME:?}/.devicechain/instances/$instance" ]]; then
    note "not destroying instance $instance: there is no ~/.devicechain/instances/$instance"
    return 0
  fi
  if ! grep -qx -- "$cluster" <<<"$(kind get clusters 2>/dev/null)"; then
    note "not destroying instance $instance: kind cluster $cluster is not running"
    return 0
  fi
  say "destroying instance $instance in kind cluster $cluster with the working tree's dcctl"
  # The binding `up` recorded (choose_cluster_target), so destroy names the cluster the way
  # the instance was bound to it; a run that never got that far keeps --kube-context.
  local target=(--kube-context "$kube_context")
  if [[ "$(cat "$cluster_target_file" 2>/dev/null || true)" == cluster ]]; then
    target=()
  fi
  "$target_dcctl" destroy local "$instance" --yes ${target[@]+"${target[@]}"} ||
    warn "dcctl destroy of instance $instance exited $? (an instance the baseline built may be refused); deleting the cluster anyway"
}

cmd_down() (
  need docker
  local registry
  registry="$(rig_registry_owned "$cluster")"
  trap 'rig_registry_remove "$cluster" "$registry" || exit 1' EXIT
  need kind
  need kubectl
  need jq
  destroy_rig_instance
  delete_cluster
  if [[ -d "$work" ]]; then
    say "removing the rig's working directory $work"
    rm -rf "${work:?}"
  fi
  remove_instance_state "$instance"
)

# shellcheck source=hack/lib/upgrade-v118.sh
source "$repo_root/hack/lib/upgrade-v118.sh"
# shellcheck source=hack/lib/upgrade-v20.sh
source "$repo_root/hack/lib/upgrade-v20.sh"
# shellcheck source=hack/lib/bulk-change-roll.sh
source "$repo_root/hack/lib/bulk-change-roll.sh"

if [[ "${1:-}" == selftest && "${2:-}" == images ]]; then
  selftest_images
  exit
fi

# These modes take only local evidence and can run without the release CLI pair.
if [[ "${1:-}" == pause-count ]]; then
  v20_pause_count judge "${@:2}"
  exit
fi
if [[ "${1:-}" == selftest && "${2:-}" == pause-count ]]; then
  v20_pause_count selftest
  exit
fi

if [[ "${1:-}" != selftest || ( "${2:-}" != buildings && "${2:-}" != bulkroll && "${2:-}" != v118 &&
  "${2:-}" != v20 && "${2:-}" != v20-shell && "${2:-}" != operator-leader ) ]]; then
  select_drill_clis
fi
case "${1:-all}" in
mode)
  # Printed bare, with no banner, because the workflow reads it. Everything this
  # command can say that is not `data` or `recreate` is said on stderr by a `fail`.
  resolve_baseline_tag
  upgrade_mode
  printf '\n'
  ;;
up)
  if [[ "${2:-}" == --tokceil ]]; then
    shift
    cmd_up "$@"
  else
    cmd_up
  fi
  ;;
upgrade)
  case "${2:-}" in
    "") cmd_upgrade ;;
    v20-continuity | v20-interrupt)
      (
        umask 077
        trap v20_stop_watch EXIT
        cmd_upgrade "${2#v20-}"
      )
      ;;
    *) fail "use 'upgrade', 'upgrade v20-continuity' or 'upgrade v20-interrupt'" ;;
  esac
  ;;
v20-report) cmd_v20_report "${2:-}" ;;
bulkroll-verdict) cmd_bulkroll_verdict ;;
v117-refusal) cmd_v117_refusal ;;
shadow-seed|shadow-verify)
  shadow_roll_pair || fail "shadow carryover requires the candidate drill, or a pull drill from v2.0 to a v2.1 RC"
  DC_INTENT_RIG_CLUSTER="$cluster" DC_INTENT_RIG_INSTANCE="$instance" \
    DC_INTENT_RIG_STATE="$work/shadow" DC_INTENT_RIG_KUBECONFIG="${KUBECONFIG:-$HOME/.kube/config}" \
    DC_INTENT_RIG_EXISTING_API="$api_scheme://$api_server" bash "$repo_root/hack/intent-rig.sh" "$1"
  ;;
snapshot-roll) cmd_snapshot_roll ;;
snapshot-roll-config-control) snapshot_roll_config_control ;;
logins) cmd_logins ;;
recreate) cmd_recreate ;;
images) cmd_images "${2:?baseline or target}" ;;
build-target)
  need ko
  rig_registry_start "$cluster" "$repo_root"
  rig_registry_load "$cluster"
  REGISTRY="$rig_registry_host" TAG="${DC_UPGRADE_PREBUILD:?}" "$repo_root/deploy/local/build-images.sh"
  verify_prebuild "$DC_UPGRADE_PREBUILD"
  ;;
export-target) rig_registry_export "$cluster" ;;
import-target)
  rig_registry_load "$cluster"
  rig_registry_import "$cluster" <"${2:?registry archive}"
  verify_prebuild "${DC_UPGRADE_PREBUILD:?}"
  printf '%s\n' "$DC_UPGRADE_PREBUILD" >"$work/prebuilt-tag"
  ;;
ranwhat)
  cmd_ranwhat "${2:-}"
  cmd_automation_ranwhat
  v118_ranwhat
  ;;
verify) cmd_verify ;;
readsweep) cmd_readsweep ;;
tablesweep) cmd_tablesweep ;;
control) cmd_control ;;
controlverify) cmd_control_verify ;;
operator) cmd_operator ;;
infra) cmd_infra ;;
oldpods) cmd_oldpods ;;
executor) cmd_executor ;;
attrlock) cmd_attrlock ;;
attrguard) cmd_attrguard ;;
stringmetric) cmd_stringmetric ;;
bulkchange) cmd_bulkchange ;;
claims) cmd_claims ;;
reviewroll-seed) cmd_reviewroll_seed ;;
reviewroll) cmd_reviewroll ;;
evidence-qualification) cmd_evidence_qualification ;;
automation) cmd_automation ;;
v118) cmd_v118 "${2:-all}" ;;
v118-fleet-seed) v118_fleet_prepare ;;
selftest)
  # `selftest automation` runs the automation stage's part alone; plain `selftest` runs everything.
  case "${2:-}" in
  "") selftest ;;
  operator-leader) selftest_operator_leader ;;
  clis) selftest_drill_clis ;;
  prebuild) selftest_prebuild ;;
  buildings) selftest_buildings ;;
  claims) selftest_claims ;;
  unscoped) selftest_unscoped ;;
  automation)
    selftest_automation
    say "SELF-TEST PASSED (the automation stage only)"
    ;;
  reviewroll)
    selftest_reviewroll
    say "SELF-TEST PASSED (the reviewroll phase only)"
    ;;
  v118)
    selftest_v118
    say "SELF-TEST PASSED (v1.18 evidence)"
    ;;
  v20)
    selftest_v20
    say "SELF-TEST PASSED (v2.0 gap stages)"
    ;;
  v20-shell)
    selftest_v20_shell
    say "SELF-TEST PASSED (v2.0 shell evidence)"
    ;;
  bulkroll)
    selftest_bulkroll
    say "SELF-TEST PASSED (the bulkroll phase only)"
    ;;
  *) fail "unknown selftest part '${2}'; try 'selftest', 'selftest automation', 'selftest reviewroll', 'selftest bulkroll', 'selftest v20' or 'selftest pause-count'" ;;
  esac
  ;;
down) cmd_down ;;
all)
  cmd_up
  rm -f "$(controls_not_run_file)"
  # 🔴 THE BRANCH IS ON THE DECLARED POLICY, AND THE PHASES BELOW REFUSE THE WRONG
  # SIDE OF IT RATHER THAN TRUSTING THIS LINE. `cmd_upgrade` fails if the policy says
  # recreate and `cmd_recreate` fails if it says data, so a dispatch that picked the
  # wrong drill cannot quietly run it.
  resolve_baseline_tag
  dispatch_drill="$(upgrade_mode)"
  if [[ "$dispatch_drill" == recreate ]]; then
    cmd_recreate
    # The recreate drill's "nothing was damaged" claim rests on verify, so verify's
    # ability to fail has to be shown here as well. Its controls are irreversible,
    # which is why they come last.
    cmd_control_verify
    cmd_ranwhat
    # The automation stage needs an upgraded instance, so it cannot run here. A run told to expect it
    # (DC_EXPECT_AUTOMATION=1) is refused rather than left to end green without it.
    cmd_automation_ranwhat
    say "RECREATE-ONLY, AND THAT IS THE CLAIM THIS RELEASE MAKES: an instance built by
$baseline_tag cannot be upgraded onto this release, and the command an operator types
refuses, tells them to destroy and bootstrap, and leaves the instance exactly as it
was — same Helm revision, same operator image, every seeded row unchanged. verify was
then shown to FAIL against a deleted row and a rewritten field, so its pass above is a
measurement rather than an assumption.

WHAT THIS DOES NOT SAY: nothing about data surviving an upgrade, because no upgrade
happened. That claim resumes for the first baseline above
$(recreate_ceiling), and hack/upgrade-baseline-policy is where the boundary is
written down."
    exit 0
  fi
  # BEFORE the upgrade: the approval the reviewroll phase carries across must be recorded by the baseline.
  # A failure here must not stand between the drill and its primary result, so it is carried to the
  # reviewroll phase, which then fails loudly for want of its state, after everything above it ran.
  if ! (cmd_reviewroll_seed); then
    rm -f "$rr_state"
    warn "the review-roll seed failed on $baseline_tag (above); the reviewroll phase will fail after the data drill"
  fi
  cmd_upgrade
  cmd_logins
  cmd_verify
  cmd_readsweep
  cmd_tablesweep
  cmd_control
  check_drill_ran "$dispatch_drill"
  say "DATA SURVIVED: rows written through the API on $baseline_tag were read back
unchanged after the documented upgrade, every door the served schemas expose still
answered, and each check was then shown to FAIL — with the right code — against
damage of its own kind: an un-addressed stored snapshot for the sweep, a deleted
row and a rewritten field for verify. The snapshot control is the one that says
these are two checks and not one, because verify PASSED over that damage. This is
the evidence the release's upgrade claim rests on.

WHAT IS STILL NOT COVERED, so this is not read as more than it is: nothing was
upgraded under load, so no zero-downtime claim is supported; entities
$baseline_tag could not express were skipped by name, and only the table sweep speaks
for them — it re-seeds a second tenant against the UPGRADED release, so it says the
release can still create one of every entity and that the seed reaches every
tenant-scoped table, but it says nothing about those entities SURVIVING an upgrade;
and event history belongs to the DR drill, not this one."

  # LAST, and deliberately after the summary above. This phase is expected to fail
  # until the operator gap is closed, and a known red must never stand between the
  # drill and its primary result — a real data-loss defect found on a run that
  # stopped here would be invisible.
  cmd_operator
  cmd_infra
  cmd_oldpods
  cmd_executor
  cmd_attrlock
  cmd_attrguard
  cmd_stringmetric
  cmd_bulkchange
  cmd_claims
  cmd_ranwhat
  cmd_reviewroll
  # LAST of all: it changes what the instance runs (a new area, a new Helm revision), which every phase
  # above measured without. Its record is then judged, so a run told to expect it cannot end green
  # having skipped it.
  cmd_automation
  cmd_automation_ranwhat
  v118_ranwhat
  say "$(drill_complete_banner "$baseline_tag" "$(controls_not_run_file)")"
  ;;
*) fail "unknown command ${1}; try mode | up | upgrade | logins | recreate | ranwhat | verify | readsweep | tablesweep | control | controlverify | operator | infra | oldpods | executor | attrlock | attrguard | stringmetric | bulkchange | claims | reviewroll-seed | reviewroll | evidence-qualification | pause-count | automation | all | selftest | down" ;;
esac
