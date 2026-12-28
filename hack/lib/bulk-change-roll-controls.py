# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Snapshot roll fault controls and offline replay."""

import copy
import json
import os
from pathlib import Path
import re
import runpy
import tempfile
from urllib.parse import urlsplit

ROOT = Path(__file__).resolve().parents[2]
PG = runpy.run_path(str(ROOT / "hack/f6s-pg-controls.py"))
PLANNER = runpy.run_path(str(ROOT / "hack/f6m-pg-controls.py"))
POST_FENCE = PLANNER["POST_FENCE"]

# These tests use the production entry points with local clocks and controlled
# dependencies. PostgreSQL locking, rollback and admission use the separate
# migrated PG16/17 fixtures below.
UNIT = {
    "N03-mixed-census": ("TestSnapshotScaleCensusRefusesAnyOtherWriter/previous_release", "fleet_snapshot_scale_preview.go",
                        "if !p.OptedIn || p.Image != own.Image || p.ImageID != own.ImageID {",
                        "if !p.OptedIn {"),
    "N04-lease-expiry": ("TestSnapshotLeaseExpiryClosesBeforeARenewal", "fleet_snapshot_lease.go",
                        "if !cur.open || now.Before(cur.until) {", "if cur != nil {"),
    "N05-lease-generation": ("TestSnapshotLeaseReopeningBeforeTheDeadlineIsANewGeneration",
                             "fleet_snapshot_lease.go", " && cur.gen == l.gen", ""),
    "post-withdrawal-commit": ("TestSnapshotWithdrawalAtClaim/refusal=false", "api_fleet_operation_post.go",
                               "if !holds() {", "if holds == nil {"),
    "N06-copy-withdrawal": ("TestSnapshotCopyWithdrawal", "fleet_snapshot_activation.go",
                            "if !holds() {", "if holds == nil {"),
    "N07-stale-post-epoch": ("TestSnapshotPostFences/epoch",
                             "api_fleet_operation_post.go", POST_FENCE,
                             POST_FENCE.replace(" || op.ExecutionEpoch != lease.Epoch", "")),
    "N11-wave-order": ("TestFleetWaveBarriersAndDispatch", "api_fleet_waves.go",
                       "if current.postingPending() || (!last && current.AwaitingEvidence != 0) {",
                       "if current.postingPending() {"),
    "N12-authority-revoked": ("TestARevokedGranteePausesTheOperationAndPostsNothing", "api_fleet_operation_drive.go",
                             "if !qualifies {", "if !qualifies && !present {"),
    "authority-outage": ("TestAnUnavailableAnswerHoldsAndNeverPassesOrPauses/an_error",
                         "api_fleet_operation_drive.go",
                         "if err != nil || answer == nil {\n\t\treturn nil, FleetHoldAuthorityUnavailable, nil",
                         'if err != nil || answer == nil {\n\t\treturn &FleetLease{Epoch: op.ExecutionEpoch, '
                         'Grantee: op.Grantee, Deadline: sent.Add(FleetLeaseTTL)}, "", nil'),
    "multi-key-image": ("TestSnapshotPostKeyedImagesAndPublication", "api_fleet_snapshot_post.go",
                        "posted[ch.Key] = fleetAttributeImage(ch.After, ch.Generation)",
                        "posted[ch.Key] = fleetAttributeImage(ch.After, ch.Generation+1)"),
    "fail-threshold": ("TestAFailureLimitAtItsCountPausesBeforeAnotherLineIsPosted",
                       "api_fleet_operation_drive.go", "err != nil || n >= int64(op.EffFailureThreshold.Int32) {",
                       "err != nil || n > int64(op.EffFailureThreshold.Int32) {"),
    "ambiguity-threshold": ("TestAnAmbiguityLimitPausesToo", "api_fleet_operation_drive.go",
                            "err != nil || n >= int64(op.EffAmbiguityThreshold.Int32) {",
                            "err != nil || n > int64(op.EffAmbiguityThreshold.Int32) {"),
    "copy-100k": ("TestSnapshotCopy100K", *PLANNER["PLANTS"]["checkpoint"][1:]),
}
ASSERTIONS = {
    "N03-mixed-census": "require.False(t, c.activated())",
    "N04-lease-expiry": "require.False(t, closed.open)",
    "N05-lease-generation": "require.False(t, cell.holds(held, t0.Add(3*time.Second))",
    "post-withdrawal-commit": "require.Equal(t, FleetPostFenceRefused, got.Outcome)",
    "N06-copy-withdrawal": "require.Empty(t, f.lines(f.op()))",
    "N07-stale-post-epoch": "require.Equal(t, want, e.post(t).Outcome)",
    "N11-wave-order": "require.Equal(t, op.ExecutionEpoch, f.op().ExecutionEpoch, state)",
    "N12-authority-revoked": "require.Equal(t, FleetPauseAuthorityRevoked, r.Paused)",
    "authority-outage": "require.Equal(t, FleetHoldAuthorityUnavailable, r.Hold)",
    "multi-key-image": "require.Equal(t, gen, posted[key].Generation)",
    "fail-threshold": "require.Equal(t, FleetPauseFailureThreshold, r.Paused)",
    "ambiguity-threshold": "require.Equal(t, FleetPauseAmbiguity, e.drive(t).Paused)",
    "copy-100k": "require.Equal(t, sql.NullInt32{Int32: want, Valid: true}, op.PlanningCursor)",
}
RESTARTS = {
    "OLD_RESTART": ("Baseline", False),
    "CANDIDATE_POSTING_RESTART": ("Candidate", True),
    "CANDIDATE_CLOSED_RESTART": ("Candidate", True),
}
STAGES = tuple(RESTARTS) + ("MIXED_PROBES", "PAUSE_RESUME_ABORT", "ERASURE", "FINAL_READ", "Race")


def check(condition, message):
    if not condition:
        raise ValueError(message)


def require_all():
    value = os.getenv("DC_BULK_ROLL_REQUIRE_ALL", "1")
    check(value in ("0", "1"), "DC_BULK_ROLL_REQUIRE_ALL must be 0 or 1")
    return value == "1"


def race_inputs(major):
    url = os.environ[f"DC_BULK_ROLL_PG{major}_DSN"]
    parsed = urlsplit(url)
    check(parsed.scheme in ("postgres", "postgresql") and parsed.hostname == "127.0.0.1" and
          parsed.port and parsed.username and parsed.path, f"PG{major} requires a disposable loopback DSN")
    image = os.environ[f"DC_BULK_ROLL_PG{major}_IMAGE_ID"]
    check(re.fullmatch(r"sha256:[a-f0-9]{64}", image), f"PG{major} requires the pinned test image ID")
    return url, image


def unit_source(plant):
    _, file, old, new = plant
    path = PG["MODULE"] / "model" / file
    original = path.read_text(encoding="utf-8")
    check(old != new and original.count(old) == 1, f"{file}: source plant must match exactly once")
    return path, original.replace(old, new, 1)


def assertion_location(name, test):
    function = test.split("/")[0] if name != "copy-100k" else "checkSnapshotCopy100K"
    for path in (PG["MODULE"] / "model").glob("*_test.go"):
        text = path.read_text(encoding="utf-8")
        if match := re.search(r"^func " + function + r"\(.*?(?=^func |\Z)", text, re.M | re.S):
            anchor = ASSERTIONS[name]
            check(match[0].count(anchor) == 1, f"{test} requires one target assertion")
            return path.name + ":" + str(text.count("\n", 0, match.start() + match[0].index(anchor)) + 1)
    raise ValueError(f"missing assertion source for {test}")


def unit_observation(result, test, assertion):
    code, lines = result
    events = [json.loads(line) for line in lines]
    named = [e for e in events if e.get("Test") == test]
    failures = {e["Test"] for e in events if e.get("Test") and e["Action"] == "fail"}
    return {
        "Exit": code, "Terminal": [e["Action"] for e in named if e["Action"] in ("pass", "fail", "skip")],
        "Assertion": any("Error Trace:" in e.get("Output", "") and assertion in e["Output"] for e in named),
        "ForeignFailure": bool(failures - {test, test.split("/")[0]}),
        "SetupFailure": any(re.search(r"panic:|fatal error:|\[build failed\]", e.get("Output", "")) for e in events),
    }


def killed(pair):
    return (pair["Clean"] == {"Exit": 0, "Terminal": ["pass"], "Assertion": False, "ForeignFailure": False,
                              "SetupFailure": False} and
            pair["Planted"] == {"Exit": 1, "Terminal": ["fail"], "Assertion": True, "ForeignFailure": False,
                                "SetupFailure": False})


def race_controls(directory, session, candidate):
    if not require_all():
        if not all(f"DC_BULK_ROLL_PG{m}_DSN" in os.environ for m in (16, 17)):
            return {"Skipped": "PG16 or PG17 inputs omitted"}
    # Verify that the checked-out production sources for the fault tests match
    # the candidate they qualify. The runner and its tests may land separately.
    import subprocess
    subprocess.run(["git", "diff", "--quiet", candidate, "--", "backend/services/device-management",
                    "backend/core", "go.work", "go.work.sum"], cwd=ROOT, check=True)
    os.environ["DC_IT_PGHOST"] = "127.0.0.1"
    reports = []
    for major in (16, 17):
        dsn, image = race_inputs(major)
        os.environ["DC_FLEET_PG_DSN"] = dsn
        for name, harness in (("planner", PLANNER), ("posting", PG)):
            plants = harness["PLANTS"]
            if name == "posting":
                plants = {k: plants[k] for k in ("posting-fence", "orphan-owner-tenant", "settlement-deadline")}
            dest = directory / f"pg{major}-{name}"
            PG["run_controls"](dest, major, image, prefix=harness["PREFIX"], plants=plants, fields=harness["FIELDS"])
            reports.append({"Name": dest.name, "Image": image})
    pairs = {}
    with tempfile.TemporaryDirectory() as temp:
        for name, plant in UNIT.items():
            test = plant[0]
            assertion = assertion_location(name, test)
            source, changed = unit_source(plant)
            patched = Path(temp) / source.name
            patched.write_text(changed, encoding="utf-8")
            overlay = Path(temp) / "overlay.json"
            overlay.write_text(json.dumps({"Replace": {str(source): str(patched)}}), encoding="utf-8")
            pattern = "/".join("^" + re.escape(part) + "$" for part in test.split("/"))
            pair = {
                "Clean": unit_observation(PG["run_tests"](directory, name + "-clean.jsonl", pattern), test, assertion),
                "Planted": unit_observation(PG["run_tests"](directory, name + "-plant.jsonl", pattern, overlay),
                                            test, assertion),
            }
            check(killed(pair), f"{name} survived or was inconclusive")
            pairs[name] = pair
            print(f"KILLED {name}", flush=True)
    return {"Session": session, "Candidate": candidate, "Reports": reports, "Unit": pairs}


def race_ok(race, directory, run):
    if "Skipped" in race:
        return not require_all()
    check(race["Session"] == run["Session"] and race["Candidate"] == run["Candidate"]["Commit"],
          "race evidence belongs to another session or candidate")
    reports = {r["Name"]: r["Image"] for r in race["Reports"]}
    check(len(race["Reports"]) == 4 and set(reports) == {f"pg{m}-{n}" for m in (16, 17)
                                                             for n in ("planner", "posting")},
          "missing or duplicate PostgreSQL race evidence")
    candidate = run["Candidate"]["Commit"]
    for name, image in reports.items():
        report = json.loads((directory / name / "report.json").read_text(encoding="utf-8"))
        major = int(name[2:4])
        harness = PLANNER if name.endswith("planner") else PG
        plants = harness["PLANTS"]
        if harness is PG:
            plants = {k: plants[k] for k in ("posting-fence", "orphan-owner-tenant", "settlement-deadline")}
        PG["validate_report"](report, major, image, candidate, plants,
                              fields=harness["FIELDS"], prefix=harness["PREFIX"])
    return set(race["Unit"]) == set(UNIT) and all(map(killed, race["Unit"].values()))


def writer_image_matches(writer, release):
    ref, separator, pin = writer["Image"].partition("@")
    index = release.get("ImageIndex")
    digests = {release["ImageDigest"], index} if index else {release["ImageDigest"]}
    pin_ok = not separator or (pin in digests if index else re.fullmatch(r"sha256:[0-9a-fA-F]{64}", pin))
    return ref == release["Image"] and pin_ok and writer["ImageDigest"] in digests


def restart_ok(e, run, side, active):
    before, after = e["Before"], e["After"]
    older = {w["UID"]: w for w in before["Writers"]}
    newer = {w["UID"]: w for w in after["Writers"]}
    old, new, survivor = e["Removed"], e["Replacement"], e["Survivor"]
    release = run[side]

    def serves(w):
        return (writer_image_matches(w, release) and
                w["Activated"] is active and w["Ready"] is True and w["Terminating"] is False and
                w["HTTPStatus"] == 200 and w["GraphQLErrors"] == 0)

    phase = {"CANDIDATE_POSTING_RESTART": ("RUNNING", "OPEN"),
             "CANDIDATE_CLOSED_RESTART": ("DISPATCHED", "CLOSED")}.get(e.get("Phase"))
    status = e.get("Status", {})
    candidate = run["Candidate"]
    overlap = side != "Baseline" or any(
        writer_image_matches(older[uid], candidate) and writer_image_matches(newer[uid], candidate) and
        older[uid]["Activated"] is False and newer[uid]["Activated"] is False
        for uid in older.keys() & newer.keys())
    return (before["Session"] == after["Session"] == run["Session"] and
            before["DBUS"] < after["DBUS"] and before["ElapsedMS"] < after["ElapsedMS"] and
            bool(e["Pod"]) and len({old, new, survivor}) == 3 and old not in newer and new not in older and
            old in older and new in newer and survivor in older and survivor in newer and
            all(serves(w) for w in (older[old], older[survivor], newer[new], newer[survivor])) and
            overlap and
            (phase is None or (status["dispatch"], status["evidence"]) == phase))


def judge(evidence, run):
    check(set(STAGES) == set(evidence), "snapshot roll has missing or unexpected stages")
    failed = {k for k, (side, active) in RESTARTS.items()
              if not restart_ok(evidence[k] | {"Phase": k}, run, side, active)}
    probes = evidence["MIXED_PROBES"]
    check(len(probes) == 2 and {p["Side"] for p in probes} == {"Baseline", "Candidate"} and
          len({p["UID"] for p in probes}) == 2, "missing old or candidate probe")
    if any(p["Refusal"] != "BULK_CHANGES_NOT_ACTIVATED" or p["Reservations"] != 0 or
           p["Start"] != "OPERATION_NEWER_THAN_SERVER" or p["Resume"] != "OPERATION_NEWER_THAN_SERVER"
           for p in probes):
        failed.add("MIXED_ADMISSION")
    if any(p["Canary"] is not True for p in probes):
        failed.add("OVERLAP_WRITE")
    race = evidence["PAUSE_RESUME_ABORT"]
    p, r, a = (race[k] for k in ("Paused", "Resumed", "Aborted"))
    if not (p["id"] == r["id"] == a["id"] and p["contractDigest"] == r["contractDigest"] == a["contractDigest"] and
            (p["dispatch"], r["dispatch"], a["dispatch"]) == ("PAUSED", "RUNNING", "ABORTED") and
            0 < p["progress"]["posted"] < a["progress"]["posted"] < 80 and
            a["progress"]["posted"] + a["progress"]["cancelled"] == 80 and a["progress"]["planned"] == 0 and
            race["Transitions"] == [["CREATE", 0], ["START", 1], ["PAUSE", 2], ["RESUME", 3], ["ABORT", 4]]):
        failed.add("CONTROL_RACE")

    e = evidence["ERASURE"]
    old, new = e["Before"], e["After"]
    if not (e["DeleteAccepted"] is True and old["LineID"] == new["LineID"] > 0 and old["Device"] and
            new["Redacted"] is True and new["Device"] == "" and
            all(new[key] is None for key in ("Prior", "Posted", "Claim"))):
        failed.add("ERASURE")

    final = evidence["FINAL_READ"]
    before, after, op = final["Before"], final["After"], final["Operation"]
    if not (before == after and int(after["id"]) == op["ID"] and after["token"] == op["Token"] and
            after["contractDigest"] == op["ContractDigest"] and after["targetCount"] == 100000 and
            after["dispatch"] == "DISPATCHED" and after["evidence"] == "CLOSED" and
            after["progress"] == dict.fromkeys(("planned", "posted", "confirmed", "failed", "skipped", "refused",
                                                "cancelled", "superseded", "ambiguous", "awaitingEvidence"), 0) |
            {"posted": 100000, "confirmed": 100000}):
        failed.add("FINAL_READ")
    return failed


def plants():
    for restart in RESTARTS:
        yield restart, lambda e, r=restart: e[r].update(Replacement=e[r]["Removed"])
    yield "MIXED_ADMISSION", lambda e: e["MIXED_PROBES"][0].update(Reservations=1)
    yield "OVERLAP_WRITE", lambda e: e["MIXED_PROBES"][1].update(Canary=False)
    yield "CONTROL_RACE", lambda e: e["PAUSE_RESUME_ABORT"]["Aborted"]["progress"].update(planned=1)
    yield "ERASURE", lambda e: e["ERASURE"]["After"].update(Device=e["ERASURE"]["Before"]["Device"])
    yield "FINAL_READ", lambda e: e["FINAL_READ"]["After"]["progress"].update(posted=99999, refused=1)


def replay(evidence, run):
    check(not (bad := judge(evidence, run)), f"clean roll controls failed: {sorted(bad)}")
    for reason, plant in plants():
        bad = copy.deepcopy(evidence)
        plant(bad)
        got = judge(bad, run)
        check(got == {reason}, f"{reason} survived or affected another judge: {sorted(got)}")
        print(f"KILLED {reason}", flush=True)


def race_report_controls(run, unit):
    candidate = "a" * 40
    image = "sha256:" + "b" * 64
    run["Candidate"]["Commit"] = candidate
    race = {"Session": run["Session"], "Candidate": candidate, "Reports": [], "Unit": unit}
    with tempfile.TemporaryDirectory() as tmp:
        directory = Path(tmp)
        reports = {}
        for major in (16, 17):
            for name, harness in (("planner", PLANNER), ("posting", PG)):
                dest = directory / f"pg{major}-{name}"
                dest.mkdir()
                race["Reports"].append({"Name": dest.name, "Image": image})
                plants = harness["PLANTS"]
                if name == "posting":
                    plants = {k: plants[k] for k in ("posting-fence", "orphan-owner-tenant", "settlement-deadline")}
                report = {"version": 1, "commit": candidate, "image_id": image, "postgres_major": major, "pairs": []}
                for plant, args in plants.items():
                    fields = harness["FIELDS"].get(plant, ("count",))
                    expected = dict.fromkeys(fields, 1)
                    common = {"server_version_num": major * 10000, "unexpected_failure": False, "log": "recorded"}
                    assertion = {"assertion": plant, "expected": expected}
                    clean = dict(common, result="pass", exit_code=0, assertion_failure=False,
                                 evidence=dict(assertion, observed=expected))
                    planted = dict(common, result="fail", exit_code=1, assertion_failure=True,
                                   evidence=dict(assertion, observed=dict.fromkeys(fields, 0)))
                    report["pairs"].append({"plant": plant, "test": harness["PREFIX"] + args[0],
                                            "clean": clean, "planted": planted})
                reports[dest / "report.json"] = report

        for defect in (None, "stale", "missing"):
            for path, report in reports.items():
                sample = report.copy()
                if defect == "stale":
                    sample["commit"] = "c" * 40
                elif defect == "missing":
                    del sample["commit"]
                path.write_text(json.dumps(sample), encoding="utf-8")
            try:
                check(race_ok(race, directory, run), "valid race evidence refused")
            except ValueError as exc:
                if defect is None or "incorrect version, commit, pinned image or PostgreSQL major" not in str(exc):
                    raise
            else:
                check(defect is None, f"race evidence with {defect} commits qualified")


def selftest():
    run = {"Session": "recorded",
           "Baseline": {"Image": "reg/device-management:v1.18.0", "ImageDigest": "sha256:" + "a" * 64},
           "Candidate": {"Image": "reg/device-management:v2.0.0-rc.1", "ImageDigest": "sha256:" + "b" * 64}}
    pin = "@sha256:" + "c" * 64
    rec = {}
    for phase, (side, active) in RESTARTS.items():
        def row(uid):
            return {"UID": uid, **run[side], "Image": run[side]["Image"] + pin,
                    "Ready": True, "Terminating": False, "Activated": active,
                    "HTTPStatus": 200, "GraphQLErrors": 0}
        rec[phase] = {"Removed": "a", "Replacement": "c", "Survivor": "b", "Pod": "a-pod",
                      "Status": {"dispatch": "RUNNING" if "POSTING" in phase else "DISPATCHED",
                                 "evidence": "OPEN" if "POSTING" in phase else "CLOSED"},
                      "Before": {"Session": "recorded", "DBUS": 10, "ElapsedMS": 1,
                                 "Writers": [row("a"), row("b")]},
                      "After": {"Session": "recorded", "DBUS": 1000, "ElapsedMS": 2,
                                "Writers": [row("c"), row("b")]}}
        if side == "Baseline":
            for barrier in ("Before", "After"):
                rec[phase][barrier]["Writers"].append(
                    row("candidate") | run["Candidate"] | {"Image": run["Candidate"]["Image"] + pin})
        check(restart_ok(rec[phase], run, side, active), "valid index pin refused")
        bad = copy.deepcopy(rec[phase])
        other = "Candidate" if side == "Baseline" else "Baseline"
        bad["After"]["Writers"][0]["Image"] = run[other]["Image"] + pin
        check(not restart_ok(bad, run, side, active), "restart accepted the other tag with a digest")
    rec["MIXED_PROBES"] = [{"Side": side, "UID": side, "Refusal": "BULK_CHANGES_NOT_ACTIVATED",
                            "Start": "OPERATION_NEWER_THAN_SERVER", "Resume": "OPERATION_NEWER_THAN_SERVER",
                            "Canary": True, "Reservations": 0} for side in ("Baseline", "Candidate")]
    rec["PAUSE_RESUME_ABORT"] = {
        k: {"id": "12", "contractDigest": "contract", "dispatch": state,
            "progress": {"posted": posted, "cancelled": cancelled, "planned": planned}}
        for k, state, posted, cancelled, planned in (("Paused", "PAUSED", 1, 0, 79),
                                                     ("Resumed", "RUNNING", 1, 0, 79),
                                                     ("Aborted", "ABORTED", 2, 78, 0))}
    rec["PAUSE_RESUME_ABORT"]["Transitions"] = [["CREATE", 0], ["START", 1], ["PAUSE", 2], ["RESUME", 3], ["ABORT", 4]]
    rec["ERASURE"] = {"DeleteAccepted": True, "Before": {"LineID": 5, "Device": "disposable"},
                       "After": {"LineID": 5, "Redacted": True, "Device": "", "Prior": None,
                                 "Posted": None, "Claim": None}}
    final = {"id": "42", "token": "roll", "targetCount": 100000, "contractDigest": "digest",
             "dispatch": "DISPATCHED", "evidence": "CLOSED",
             "progress": dict.fromkeys(("planned", "posted", "confirmed", "failed", "skipped", "refused",
                                        "cancelled", "superseded", "ambiguous", "awaitingEvidence"), 0) |
             {"posted": 100000, "confirmed": 100000}}
    rec["FINAL_READ"] = {"Before": final, "After": copy.deepcopy(final),
                         "Operation": {"ID": 42, "Token": "roll", "ContractDigest": "digest"}}
    rec["Race"] = {"Skipped": "recorded skip"}
    replay(rec, run)
    for key in STAGES:
        missing = rec.copy()
        del missing[key]
        try:
            judge(missing, run)
        except ValueError:
            continue
        raise ValueError("skipped stage passed: " + key)
    # The default has no opt-out supplied by CI or the run environment.
    old = os.environ.pop("DC_BULK_ROLL_REQUIRE_ALL", None)
    try:
        check(require_all() and not race_ok(rec["Race"], ROOT, run), "skipped races qualified by default")
    finally:
        if old is not None:
            os.environ["DC_BULK_ROLL_REQUIRE_ALL"] = old
    unit = {}
    for name, plant in UNIT.items():
        unit_source(plant)
        assertion = assertion_location(name, plant[0])
        def sample(action, body):
            return unit_observation((int(action == "fail"), [
                json.dumps({"Test": plant[0], "Action": "output", "Output": body}),
                json.dumps({"Test": plant[0], "Action": action}),
            ]), plant[0], assertion)
        clean = sample("pass", "")
        unit[name] = {"Clean": clean, "Planted": sample("fail", "Error Trace: " + assertion)}
        check(killed(unit[name]), f"could not replay the {name} assertion")
        check(not killed({"Clean": clean, "Planted": sample("fail", "Error Trace: setup.go:8")}),
              f"{name}: unrelated assertion counted as a kill")
    race_report_controls(run, unit)
    PG["self_test"]()
