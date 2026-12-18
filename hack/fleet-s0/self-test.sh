#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
d="$(mktemp -d)"
trap 'rm -rf "$d"' EXIT
mkdir -p "$d/bin"
export S0_FAKE_DIR="$d" S0_FAKE_CASE=good
if command -v cygpath >/dev/null; then
  S0_FAKE_DIR="$(cygpath -w "$d")"
  export S0_FAKE_DIR
fi
if ! python3 -c 'pass' >/dev/null 2>&1; then
  py="$(command -v python)"
  printf '#!/usr/bin/env bash\nexec "%s" "$@"\n' "$py" >"$d/bin/python3"
  chmod +x "$d/bin/python3"
fi
export PATH="$d/bin:$PATH"
for tool in gcloud kubectl psql tofu curl kind docker unshare; do
  printf '#!/usr/bin/env bash\nexec python3 "%s/fake.py" "%s" "$@"\n' "$here" "$tool" >"$d/bin/$tool"
  chmod +x "$d/bin/$tool"
done
fail() { echo "self-test: $*" >&2; cat "$d/out" >&2; exit 1; }
expect_fail() { if "$@" >"$d/out" 2>&1; then fail "unexpected success: $*"; fi; }
export FLEET_S0_ADMIN_PROJECT=s0-admin FLEET_S0_PROJECT=s0-spike FLEET_S0_FOLDER=123
export FLEET_S0_LOCATION=us-central1-a FLEET_S0_SCHEDULER_LOCATION=us-central1
export FLEET_S0_TEST_IDENTITY=test@s0-spike.iam.gserviceaccount.com
export FLEET_S0_CANARY_PROJECT=s0-canary FLEET_S0_POLL_SECONDS=0 FLEET_S0_TIMEOUT_SECONDS=1
export FLEET_S0_DENY_SETTLE_SECONDS=0 FLEET_S0_IAM_PROPAGATION_SECONDS=1
export FLEET_S0_PROVIDER_VERSION=6.49.0 FLEET_S0_HEARTBEAT_SECONDS=0
export FLEET_S0_PG_ADMIN_URL=postgres://admin@localhost/s0
export FLEET_S0_APPLY_IDENTITY=apply@s0-spike.iam.gserviceaccount.com FLEET_S0_NODE_IDENTITY=node@s0-spike.iam.gserviceaccount.com
export FLEET_S0_OTHER_IDENTITY=other@s0-spike.iam.gserviceaccount.com FLEET_S0_PARTITION_SETTLE_SECONDS=0 FLEET_S0_FAILED_CREATE_SETTLE_SECONDS=0
export FLEET_S0_UPDATE_ONLY_IDENTITY=update@s0-spike.iam.gserviceaccount.com FLEET_S0_UPDATE_ONLY_ROLE=updateOnly
export FLEET_S0_CONSOLE_IDENTITY=apply@s0-spike.iam.gserviceaccount.com
run() {
  rm -f "$d/deny" "$d/disabled" "$d/role-removed" "$d/revoked" "$d/lock" "$d/node-deleted" "$d/heartbeat" "$d/pg-state" "$d/canary-role" "$d/sessions-dropped" "$d/noinherit" "$d/cutat" "$d/clusters" "$d/ops" "$d/idseq" "$d/protect-pdp" "$d/protect-pdq" "$d"/id-* "$d"/run-*
  local id="$1"; shift
  env FLEET_S0_OUTPUT_DIR="$(mktemp -d "$d/run.XXXXXX")" "$@" bash "$here/run.sh" "$id"
}
unset GOOGLE_APPLICATION_CREDENTIALS
# A safety check written as an assert vanishes under python -O. The harness's runtime code carries none
# (this file and the fake are test code), and its private-JWK guard still refuses under -O.
strays="$(grep -nE '^[[:space:]]*assert[[:space:](]|;[[:space:]]*assert[[:space:](]' "$here"/*.sh "$here"/*.py | grep -vE '^[^:]*/(self-test\.sh|fake\.py):' || true)"
[[ -z $strays ]] || fail "runtime assert statements (stripped by python -O):
$strays"
printf '{"keys":[{"kty":"RSA","kid":"k","n":"a","e":"AQAB","d":"x"}]}' >"$d/jwks-private.json"
if python3 -O -c 'import sys; sys.path.insert(0, sys.argv[1]); import instrument; instrument.jwks_check(sys.argv[2])' "$here" "$d/jwks-private.json" >"$d/out" 2>&1; then
  fail "under python -O the JWKS guard published a private key member"
fi
expect_fail bash -c 'source "$1/lib.sh"; create_cluster s0-e-b' _ "$here"
[[ ! -s "$d/calls" ]] || fail 'resource call before preflight'
expect_fail run E-a FLEET_S0_ADMIN_PROJECT=
[[ ! -s "$d/calls" ]] || fail 'resource call with unset admin project'
for bad in lien cluster-exists canary-timeout scheduler-error wrong-role wrong-project; do
  : >"$d/calls"
  expect_fail run E-a S0_FAKE_CASE="$bad"
  if grep -q 'container clusters create' "$d/calls"; then fail "$bad reached experiment creation"; fi
done
# An inherited PYTHONOPTIMIZE strips asserts: the delete-role scope check must still refuse.
: >"$d/calls"
expect_fail run E-a S0_FAKE_CASE=wrong-role PYTHONOPTIMIZE=1
if grep -q 'container clusters create' "$d/calls"; then fail "PYTHONOPTIMIZE stripped the delete-role check"; fi
for who in other@example.invalid s0-reaper@s0-admin.iam.gserviceaccount.com; do
  : >"$d/calls"
  expect_fail run E-a FLEET_S0_DENIED_PRINCIPAL="$who"
  [[ ! -s "$d/calls" ]] || fail 'bad deny principal reached resource calls'
done
: >"$d/calls"
run E-a >"$d/out" 2>&1 || fail 'valid preflight / E-a'
grep -q 'DELETE_REQUESTED' "$d/out" || fail 'canary fire was not observed'
grep -q 'cloudresourcemanager.googleapis.com/v3/projects/' "$d/calls" || fail 'outer project delete missing'
grep -q 'container.googleapis.com/v1/projects/' "$d/calls" || fail 'inner cluster delete missing'
grep -q -- '--oauth-service-account-email=s0-reaper@s0-admin.iam.gserviceaccount.com' "$d/calls" || fail 'wrong outer identity'
grep -q 'E-a HOLDS' "$d/out" || fail 'E-a result missing'
expect_fail run E-a S0_FAKE_CASE=field-present
grep -q 'E-a FAILS' "$d/out" || fail 'deletion protection field did not stop experiment'
# Sandbox mode: one project swept by the scheduled reaper. Each planted reaper defect must stop the run
# before any creation, and a healthy one must stamp a ttl on every cluster and create no canary project.
for bad in reaper-paused reaper-stale reaper-failed reaper-wrong-identity reaper-other-project reaper-never-ran reaper-exec-failed reaper-dry-run reaper-huge-ceiling reaper-short-ceiling wrong-project lien cluster-exists-own zone-unreachable; do
  : >"$d/calls"
  expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE="$bad"
  if grep -q 'container clusters create' "$d/calls"; then fail "sandbox $bad reached experiment creation"; fi
  # A refused run owns nothing, so its cleanup deletes nothing (cluster-exists-own: the cluster it refused).
  if grep -q 'container clusters delete' "$d/calls"; then fail "sandbox $bad: a refused run deleted a cluster"; fi
done
# A step that dies after its create leaves the cluster to finish(), which deletes it by its s0run label...
: >"$d/calls"
expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=step-dies
grep -q 'container clusters delete s0-e-f2' "$d/calls" || fail 'sandbox cleanup left an owned cluster of a dead step'
# ...and a same-named cluster another run owns is never deleted by name.
: >"$d/calls"
expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=step-dies-foreign
if grep -q 'container clusters delete' "$d/calls"; then fail 'sandbox cleanup deleted a cluster another run owns'; fi
# A run ttl the reaper would treat as already expired, or as no number at all, stops the run before any creation.
for ttl in 0 -60 120 abc; do
  : >"$d/calls"
  expect_fail run E-f2 FLEET_S0_REAPER=sandbox FLEET_S0_RUN_TTL_SECONDS="$ttl"
  if grep -q 'container clusters create' "$d/calls"; then fail "sandbox run ttl $ttl reached experiment creation"; fi
done
# Two runs that drew one run id: the label list also returns ANOTHER experiment's cluster. Cleanup deletes
# only names this run's own experiments create.
: >"$d/calls"
expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=run-collision
grep -q 'container clusters delete s0-e-f2' "$d/calls" || fail 'run-collision: cleanup left its own cluster'
if grep -q 'container clusters delete s0-e-b ' "$d/calls"; then fail 'cleanup deleted another experiment'"'"'s cluster sharing the run id'; fi
# A zone that does not answer is a failed cleanup, named in the transcript, never an empty one.
: >"$d/calls"
expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=step-dies-unreachable
if grep -q 'container clusters delete' "$d/calls"; then fail 'cleanup deleted on an unreadable listing'; fi
newest=""
for r in "$d"/run.*; do if [[ -z $newest || $r -nt $newest ]]; then newest=$r; fi; done
grep -q 'cannot list this run' "$newest/transcript.log" || fail 'an unreachable zone read as a clean cleanup'
# The cleanup reads the label again right before each delete: a name that stopped being this run's is left.
: >"$d/calls"
expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=step-dies-relabel
if grep -q 'container clusters delete' "$d/calls"; then fail 'cleanup deleted a cluster whose label changed after its listing'; fi
newest=""
for r in "$d"/run.*; do if [[ -z $newest || $r -nt $newest ]]; then newest=$r; fi; done
grep -q 'no longer reads as this run' "$newest/transcript.log" || fail 'a relabelled cluster was skipped without saying so'
# '-' is GKE's all-locations alias, which the location scoping exists to avoid: refused before anything.
for mode in sandbox per-name; do
  : >"$d/calls"
  expect_fail run E-f2 FLEET_S0_REAPER="$mode" FLEET_S0_LOCATION=-
  if grep -Eq 'container clusters (create|list)' "$d/calls"; then fail "$mode mode accepted the all-locations alias"; fi
done
# A run ttl written with a leading zero is decimal, as the preflight reads it (bash would read 0900 as octal and fail).
run E-f2 FLEET_S0_REAPER=sandbox FLEET_S0_RUN_TTL_SECONDS=0900 >"$d/out" 2>&1 || fail 'a 0900 run ttl was misread'
# E-b2's measured deletes are of its own cluster only: a cluster carrying another run's label is never
# sent the refused delete nor the granted one.
: >"$d/calls"
expect_fail run E-b2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=foreign-label
if grep -q 'container clusters delete' "$d/calls"; then fail 'E-b2 sent a delete to a cluster carrying another run'"'"'s label'; fi
# ...and the granted delete, retried while the grant propagates, re-reads the label on every attempt.
: >"$d/calls"
expect_fail run E-b2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=b2-relabel
[[ $(grep -c 'container clusters delete s0-e-b2' "$d/calls" || true) == 1 ]] || fail 'E-b2 retried its delete on a cluster that changed hands'
# A cluster whose s0run label is not this run's is never deleted by its name, by the probe or by cleanup.
: >"$d/calls"
expect_fail run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=foreign-label
if grep -q 'container clusters delete' "$d/calls"; then fail 'a probe deleted a cluster carrying another run'"'"'s label'; fi
grep -q "does not carry this run's s0run label" "$d/out" || fail 'foreign-label refusal was not named'
: >"$d/calls"
run E-f2 FLEET_S0_REAPER=sandbox >"$d/out" 2>&1 || fail 'sandbox preflight / E-f2'
grep -q 'sandbox reaper: armed' "$d/out" || fail 'sandbox reaper check did not run'
grep -Eq 'container clusters create s0-e-f2 .*--labels=fleet-s0=throwaway,ttl=[0-9]+,s0run=[0-9]+-[0-9a-f]{12}( |$)' "$d/calls" ||
  fail 'sandbox cluster created without a ttl and a random s0run id'
# Every cluster listing is scoped to the run's location: the all-locations list hides an unreachable zone.
listings="$(grep 'container clusters list' "$d/calls" || true)"
[[ -n $listings ]] || fail 'the sandbox run listed no clusters'
if grep -vq -- '--location=' <<<"$listings"; then fail 'a cluster listing is not location-scoped'; fi
grep -q 'container clusters delete s0-e-f2' "$d/calls" || fail 'sandbox E-f2 did not delete its own cluster'
if grep -Eq 'projects create|scheduler jobs create' "$d/calls"; then fail 'sandbox mode armed the per-name reaper or a canary'; fi
# A cluster another experiment owns (here s0-e-b) does not stop an E-f2 run in sandbox mode.
run E-f2 FLEET_S0_REAPER=sandbox S0_FAKE_CASE=cluster-exists >"$d/out" 2>&1 || fail 'sandbox refused over a foreign experiment cluster'
case "${1:-all}" in
  all|run|reaper|lib|E-a) ;;
  E-d|E-f|E-h|E-i)
    # Verdict functions first: fast, no CLI. Every verdict must be reachable in all of its values.
    python3 - "$here" "$1" <<'PY' || fail "$1 verdict function"
import sys
sys.path.insert(0, sys.argv[1])
import instrument as I
which = sys.argv[2]
def raises(fn, cfg):
    try:
        fn(cfg)
    except I.Inconclusive:
        return True
    return False
if which == "E-d":
    ok = dict(jwks={}, baseline=200, recreated=200, controls=dict(other_subject=403, wrong_audience=400, wrong_issuer=400))
    assert I.jwks_verdict(ok)["verdict"] == "HOLDS"
    assert I.jwks_verdict(ok)["measured"]["recreated_ksa_accepted"] is True
    for k in ok["controls"]:
        bad = dict(ok, controls=dict(ok["controls"], **{k: 200}))
        assert I.jwks_verdict(bad)["verdict"] == "FAILS", k
    assert raises(I.jwks_verdict, dict(ok, baseline=403)), "a refused baseline must not yield a verdict"
    assert raises(I.jwks_verdict, dict(ok, controls=dict(ok["controls"], wrong_issuer=503))), "a 503 is not a refusal"
    pub = {"keys": [{"kty": "RSA", "kid": "k", "n": "a", "e": "AQAB"}]}
    import json, tempfile, os
    f = tempfile.NamedTemporaryFile("w", suffix=".json", delete=False); json.dump(pub, f); f.close()
    I.jwks_check(f.name)
    pub["keys"][0]["d"] = "x"
    f = tempfile.NamedTemporaryFile("w", suffix=".json", delete=False); json.dump(pub, f); f.close()
    try:
        I.jwks_check(f.name)
    except SystemExit as e:
        assert "private key members" in str(e), e
    else:
        raise SystemExit("a private JWK member was published")
    assert I.forge("https://x.invalid", "a", "s").count(".") == 2
if which == "E-f":
    def log(refuse_at, ctl_ok=True, until=6000):
        part = "L sts 3600\nL access 600\n" + "\n".join("%d %d" % (1000 + o, 403 if refuse_at is not None and o >= refuse_at else 200) for o in range(-30, until, 300))
        ctl = "\n".join("%d %d" % (1000 + o, 200 if ctl_ok or o < 100 else 403) for o in range(-30, 6000, 300))
        return dict(cut=1000, ksa_ttl_s=600, skew_s=60, partitioned_log=part, control_log=ctl)
    assert I.chain_verdict(log(2000))["verdict"] == "HOLDS"
    assert I.chain_verdict(log(2000))["measured"]["computed_bound_s"] == 600 + 3600 + 600 + 60
    assert I.chain_verdict(log(5400))["verdict"] == "FAILS", "a refusal after the computed bound"
    assert I.chain_verdict(log(None))["verdict"] == "FAILS", "no refusal at all"
    assert raises(I.chain_verdict, log(2000, ctl_ok=False)), "a dead control must not yield a verdict"
    assert raises(I.chain_verdict, log(None, until=1000)), "too short an observation must not yield a verdict"
if which == "E-h":
    pt = lambda n, st=False: dict(point=n, killed_mid_apply=True, cluster_in_state=st, plan_succeeded=True, plan_proposes_create=not st,
                                  apply_failed_already_exists=not st, clusters_with_name=1)
    ok = dict(points=[pt(1), pt(2), pt(3, True), pt(4, True), pt(5, True)], failed_create={}, id_stability={},
              deletion_protection=dict(refused_with_protection=True, control_deleted=True))
    assert I.crash_verdict(ok)["verdict"] == "HOLDS"
    dup = dict(ok, points=[dict(pt(1), clusters_with_name=2)] + ok["points"][1:])
    assert I.crash_verdict(dup)["verdict"] == "FAILS", "a duplicate cluster"
    noerr = dict(ok, points=[dict(pt(1), apply_failed_already_exists=False)] + ok["points"][1:])
    assert I.crash_verdict(noerr)["verdict"] == "FAILS", "a retry that did not fail ALREADY_EXISTS"
    assert I.crash_verdict(dict(ok, deletion_protection=dict(refused_with_protection=False, control_deleted=True)))["verdict"] == "FAILS"
    assert raises(I.crash_verdict, dict(ok, deletion_protection=dict(refused_with_protection=True, control_deleted=False))), "control"
    assert raises(I.crash_verdict, dict(ok, points=[dict(pt(1), killed_mid_apply=False)] + ok["points"][1:])), "not killed mid-apply"
    assert raises(I.crash_verdict, dict(ok, points=ok["points"][:4])), "four points"
if which == "E-i":
    a = lambda i, k, s, c=0, ctl="x": dict(id=i, klass=k, assigned_control=ctl if k == "open_by_design" else None,
                                          subject=dict(exit=s, output="PERMISSION_DENIED" if s else ""), control=dict(exit=c, output=""))
    ok = dict(identity="a@b", attempts=[a("snap", "refuse", 1), a("node", "must_succeed", 0), a("abac", "open_by_design", 0)])
    assert I.exposure_verdict(ok)["verdict"] == "HOLDS"
    assert I.exposure_verdict(ok)["measured"]["open_by_design"] == ["abac"]
    open_ = dict(ok, attempts=[a("snap", "refuse", 0)] + ok["attempts"][1:])
    assert I.exposure_verdict(open_)["verdict"] == "FAILS" and I.exposure_verdict(open_)["measured"]["open_paths"] == ["snap"]
    assert raises(I.exposure_verdict, dict(ok, attempts=[a("snap", "refuse", 1, 1)] + ok["attempts"][1:])), "control refused"
    assert raises(I.exposure_verdict, dict(ok, attempts=[a("node", "must_succeed", 1)])), "role too narrow"
    gke = a("other", "refuse", 1); gke["subject"]["output"] = 'ResponseError: code=400, message=The user does not have access to service account "o@p.iam.gserviceaccount.com".'
    assert I.exposure_verdict(dict(ok, attempts=[gke]))["verdict"] == "HOLDS", "GKE's actAs refusal is a refusal"
    bad = a("snap", "refuse", 1); bad["subject"]["output"] = "NOT_FOUND"
    assert raises(I.exposure_verdict, dict(ok, attempts=[bad])), "a failure that is not a permission refusal"
    assert raises(I.exposure_verdict, dict(ok, attempts=[a("abac", "open_by_design", 0, ctl="")])), "an open path with no control"
PY
    : >"$d/calls"
    run "$1" >"$d/out" 2>&1 || fail "$1 positive control"
    grep -q "$1 HOLDS" "$d/out" || fail "$1 produced no HOLDS verdict"
    if [[ $1 == E-h ]]; then
      # The import into a copy of the state is a RECORDED finding, so no verdict guards it: check it here.
      newest=""
      for r in "$d"/run.*; do if [[ -z $newest || $r -nt $newest ]]; then newest=$r; fi; done
      python3 -c 'import json,sys; r=json.loads(open(sys.argv[1]).read().splitlines()[0]); pts=r["measured"]["points"]; assert all(p["import_attempted"] == (not p["cluster_in_state"]) for p in pts), "import ran where the cluster was in state, or not where it was missing"; assert all(p["import_succeeded"] is True for p in pts if p["import_attempted"]), "an attempted import failed"; assert all(p["import_succeeded"] is None for p in pts if not p["import_attempted"]), "a skipped import reports a result"' "$newest/results.jsonl" || fail "E-h import into a copy of the state did not run"
      # Earlier runs' operations on the same cluster names must not trip a kill point or read as the
      # provider's delete: with them present the run still HOLDS and records no provider delete.
      run E-h S0_FAKE_CASE=stale-ops >"$d/out" 2>&1 || fail "E-h with earlier runs' operations present"
      grep -q 'E-h HOLDS' "$d/out" || fail "E-h with earlier runs' operations recorded no HOLDS"
      newest=""
      for r in "$d"/run.*; do if [[ -z $newest || $r -nt $newest ]]; then newest=$r; fi; done
      python3 -c 'import json,sys; r=json.loads(open(sys.argv[1]).read().splitlines()[0]); assert not r["measured"]["failed_create"]["provider_issued_delete_after_failed_create"]' "$newest/results.jsonl" ||
        fail "an earlier run's DELETE_CLUSTER read as the provider deleting a failed create"
      # Sandbox mode: every E-h delete is of a cluster carrying THIS run's s0run label. The same run
      # passes when it does, and deletes nothing by name when a concurrent run holds the label.
      : >"$d/calls"
      run E-h FLEET_S0_REAPER=sandbox >"$d/out" 2>&1 || fail "E-h in sandbox mode"
      grep -q 'container clusters delete s0-e-h-1' "$d/calls" || fail "sandbox E-h did not delete its own cluster"
      : >"$d/calls"
      expect_fail run E-h FLEET_S0_REAPER=sandbox S0_FAKE_CASE=foreign-label
      if grep -q 'container clusters delete' "$d/calls"; then fail "sandbox E-h deleted a cluster carrying another run's label"; fi
      # The protection probe destroys through tofu: neither its protected cluster nor its control is
      # destroyed when it carries another run's label.
      for which in dp dq; do
        : >"$d/calls"
        expect_fail run E-h FLEET_S0_REAPER=sandbox S0_FAKE_CASE=foreign-$which
        if grep -Eq "p$which apply .*names=\[\]" "$d/calls"; then fail "sandbox E-h destroyed s0-e-h-$which carrying another run's label"; fi
        grep -q "s0-e-h-$which does not carry this run" "$d/out" || fail "foreign-$which: no refusal named"
      done
    fi
    # Each scripted defect must turn THIS probe red with a FAILS verdict.
    case "$1" in
      E-d) fails=(wif-aud-open wif-iss-open wif-subject-open); inconclusive=(wif-baseline-refused jwks-private) ;;
      E-f) fails=(late-refusal no-refusal); inconclusive=(ctl-dead) ;;
      E-h) fails=(dup-create protect-ineffective); inconclusive=(dp-control-ineffective) ;;
      E-i) fails=(apply-open); inconclusive=(control-broken apply-narrow) ;;
    esac
    for bad in "${fails[@]}"; do
      expect_fail run "$1" S0_FAKE_CASE="$bad"
      grep -q "$1 FAILS" "$d/out" || fail "$1 under $bad did not record FAILS"
    done
    # A control that could not fail leaves NO verdict: neither HOLDS nor FAILS, and a non-zero exit.
    for bad in "${inconclusive[@]}"; do
      expect_fail run "$1" S0_FAKE_CASE="$bad"
      if grep -Eq "$1 (HOLDS|FAILS)" "$d/out"; then fail "$1 under $bad recorded a verdict although its control was ineffective"; fi
    done
    ;;
  *)
    : >"$d/calls"
    run "$1" >"$d/out" 2>&1 || fail "$1 positive control"
    case "$1" in
      E-b) bad=deny-ineffective ;;
      E-b2)
        bad=delete-open
        grep -q 'E-b2 HOLDS' "$d/out" || fail 'E-b2 positive control recorded no HOLDS'
        # A grant that never takes effect, an identity that already deletes, or a grant that reads as
        # project-wide: each leaves NO verdict, never a pass.
        for void in grant-ineffective console-has-delete grant-project-wide; do
          expect_fail run E-b2 S0_FAKE_CASE="$void"
          if grep -Eq 'E-b2 (HOLDS|FAILS)' "$d/out"; then fail "E-b2 under $void recorded a verdict"; fi
        done ;;
      E-c) bad=role-ineffective ;;
      E-e) bad=deny-ineffective ;;
      E-f2) bad=token-server-error ;;
      E-g) bad=cross-schema-open ;; # pg observations have no mandatory behavioural verdict.
      E-j) bad=cross-schema-open ;;
      E-k)
        bad=no-disk
        # A survivor the probe cannot remove after recording it fails the run, by name.
        expect_fail run E-k S0_FAKE_CASE=leak
        grep -q 'LEAKED' "$d/out" || fail 'E-k left a billable disk behind without failing the run'
        # A same-named disk and snapshot in another project are not the probe's survivors: the cleanup
        # must delete neither, though the bare names match its own handles.
        : >"$d/calls"
        run E-k S0_FAKE_CASE=k-foreign >"$d/out" 2>&1 || fail 'E-k k-foreign'
        if grep -Eq 'compute (disks|snapshots) delete' "$d/calls"; then fail 'E-k cleanup deleted a resource it did not make'; fi
        # Even in our project and zone, delete only the handles recorded before cluster deletion.
        : >"$d/calls"
        run E-k S0_FAKE_CASE=k-mixed >"$d/out" 2>&1 || fail 'E-k k-mixed'
        deletes="$(grep -E 'compute (disks|snapshots) delete' "$d/calls" | tr -d '\r' | sort)" || fail 'E-k missing cleanup'
        [[ "$deletes" == 'gcloud compute disks delete s0-disk --zone=us-central1-a --project=s0-spike --quiet
gcloud compute snapshots delete s0-snapshot --project=s0-spike --quiet' ]] || fail "E-k unexpected cleanup: $deletes" ;;
      E-l) bad=forged-termination ;;
      *) fail "unknown self-test id" ;;
    esac
    if [[ $1 == E-g ]]; then
      grep -q 'E-g-pg HOLDS' "$d/out" || fail 'pg result absent'
      # Exercise the GCS half separately, with both readable-lock and missing-lock controls.
      env FLEET_S0_OUTPUT_DIR="$(mktemp -d "$d/run.XXXXXX")" bash "$here/run.sh" --backend=gcs E-g >"$d/out" 2>&1 || fail 'gcs positive control'
      expect_fail env S0_FAKE_CASE=lock-missing FLEET_S0_OUTPUT_DIR="$(mktemp -d "$d/run.XXXXXX")" bash "$here/run.sh" --backend=gcs E-g
    else
      expect_fail run "$1" S0_FAKE_CASE="$bad"
      if [[ $1 == E-j ]]; then
        # Each control must be able to fail on its own: an unenforced key, and an inherit-less role that still works.
        expect_fail run E-j S0_FAKE_CASE=encryption-ineffective
        expect_fail run E-j S0_FAKE_CASE=noinherit-ineffective
      fi
    fi
    ;;
esac
# Isolated mutation, never edit the working implementation.
mkdir "$d/mutant"
cp "$here/lib.sh" "$d/mutant/lib.sh"
python3 - "$d/mutant/lib.sh" <<'PY'
import pathlib, sys
p = pathlib.Path(sys.argv[1])
s = p.read_text()
old = '[[ ${S0_PREFLIGHT:-} == "$$" ]] || die "reaper preflight has not passed in this run"'
assert s.count(old) == 1, 'preflight mutant did not apply exactly once'
p.write_text(s.replace(old, ': # mutant: skip preflight'), newline='')
PY
: >"$d/calls"
bash -c 'source "$1/lib.sh"; create_cluster s0-e-b' _ "$d/mutant" >"$d/out" 2>&1 || true
grep -q 'container clusters create' "$d/calls" || fail 'preflight mutant did not reach creation'
echo "self-test ${1:-all}: ok; preflight-bypass mutant KILLED (unauthorized creation detected)"
