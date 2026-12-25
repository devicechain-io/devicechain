# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""The logic of hack/unit-swap-rig.sh: the pieces, planted defects, judges, live swap and verdict.

A judge is a function of plain evidence. It returns the reasons it is red; none means green. The
evidence is stored rows plus what the incoming unit's one unbroken subscription received. "Never at
the new unit" counts only while that subscription was open the whole time and a fresh command (or
update) arrived on it last. Without that the judge says UNTIED, which is neither green nor a control.
"""
import base64, copy, hashlib, http.client, json, os, pathlib, secrets, shutil, socket, ssl, subprocess, sys, tempfile, threading, time
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[2]
S = "backend/services/"
DM, CD, OTA = S + "device-management/", S + "command-delivery/", S + "update-management/"

# Each piece of the feature and the text that shows this tree has it. None: not built yet, so its stage
# stays BLOCKED until whoever lands it names the text here and adds its live evidence and planted swap.
PIECES = {
    "resume": (DM + "graphql/schema.graphql", "resumeDeviceReplacement("),
    "command exchange": ("backend/core/unitswap/unitclient/unitclient.go", "func New("),
    "firmware exchange": (OTA + "graphql/schema.graphql", "otaFleetUnitClose("),
    "absence rule": (CD + "model/cause.go", "func unknownUnitMayBind("),
    "one at a time": (DM + "model/api_device_replacement.go", "ErrReplacementBusy"),
    "route check": (DM + "model/replacement_route.go", "func (api *Api) requireUnitMQTT("),
    "two guarantee levels": (DM + "graphql/schema.graphql", "enum DeviceReplacementGuarantee"),
    "a tenant that reaches ENFORCE": None,
    "publish ticket": None,
    "commands from readings": None,
}
OVERLAY = "backend/cli/bootstrap/valuesoverlay.go"
# Assignments the switch-on owes. Until main has them the rig supplies its own, and says so.
WIRING = {
    "drain, broker roster and qualification": (DM + "main.go", "Api.Replacement = "),
    "command unit check": (CD + "main.go", "Api.Replacement = "),
    "firmware unit check": (OTA + "main.go", "PhysicalUnits = true"),
    # An enforcing build creates no tenant until its owners enrol, and they enrol only with the census on.
    "publisher census through dcctl": (OVERLAY, '"claimReadinessCensus.enabled",'),
}
STANDIN = "hack/testdata/unit-swap/standin.go.txt"
SWAP = ["resume", "command exchange", "firmware exchange"]

SWITCH = [("backend/core/control/enforced.go", "const Enforced = false", "const Enforced = true")]
SUPPLY = {
    "drain, broker roster and qualification": (DM + "main.go", "\townerTransport.Start(ctx, NatsManager)\n",
        "\townerTransport.Start(ctx, NatsManager)\n\tinstallSwapRigBoundary()\n"),
    "command unit check": (CD + "main.go", "\tApi.EnqueueValidator = verify.NewEnqueueValidator(client, url)\n",
        "\tApi.EnqueueValidator = verify.NewEnqueueValidator(client, url)\n\tApi.Replacement = verify.NewEnqueueValidator(client, url)\n"),
    "firmware unit check": (OTA + "main.go", "\tapi.Policy = Configuration.Policy()\n",
        "\tapi.Policy = Configuration.Policy()\n\tapi.PhysicalUnits = true\n"),
    "publisher census through dcctl": (OVERLAY, "var tunableValues = []string{\n",
        "var tunableValues = []string{\n\t\"claimReadinessCensus.enabled\",\n"),
}
GATE = "backend/core/unitswap/gate.go"
PLANTS = {
    "close-commands": (CD + "model/unit_closure.go", "\t\treturn closeReplacedCommands(tx, b, \"\")\n", "\t\treturn nil\n"),
    "campaign-unit": (CD + "model/api_campaign.go", "\tif api.Replacement != nil {\n\t\topts.expected = make",
        "\tif false && api.Replacement != nil {\n\t\topts.expected = make"),
    "source-unit": (CD + "model/api.go", "\t\tif automation && (err == nil || isVerdict && unit.DeviceID != 0) {",
        "\t\tif false && automation && (err == nil || isVerdict && unit.DeviceID != 0) {"),
    "close-firmware": (OTA + "model/unit_closure.go", "\t// NULL generations belong to the original unit when its logical row is pinned.\n",
        "\tif tenant != \"\" {\n\t\treturn UnitClosed, nil\n\t}\n"),
    "repeat-close": (GATE, "\t\t\tif !same {\n\t\t\t\treturn ErrBlocked\n\t\t\t}\n\t\t\treturn nil\n\t\t}\n\t\tif g.Operation",
        "\t\t\tif !same {\n\t\t\t\treturn ErrBlocked\n\t\t\t}\n\t\t\treturn write(map[string]any{\"closed_at\": rdb.WallNowExpr(tx, time.Now)})\n\t\t}\n\t\tif g.Operation"),
    "release": (GATE, "\t\t\treturn write(map[string]any{\"released_at\": rdb.WallNowExpr(tx, time.Now)})", "\t\t\treturn nil"),
    "slot": (DM + "model/api_device_replacement.go", "struct{}{}); busy {", "struct{}{}); busy && false {"),
    "route": (DM + "model/replacement_route.go", "\t\tcase CommandChannelHTTPPull:\n", "\t\tcase CommandChannelHTTPPull:\n\t\t\tbreak\n"),
}
# A planted swap: its defects, the images they need, and the reason each named judge must give.
CONTROLS = {
    "P1": (["close-commands", "campaign-unit", "source-unit", "close-firmware", "repeat-close"], ["command-delivery", "update-management"],
           {"queued": "ROW_OPEN", "sent": "ROW_OPEN", "campaign": "NOT_SKIPPED", "firmware": "ROW_OPEN",
            "absence": "LATE_QUEUED", "late answer": "CREDITED", "retry": "GATE_CHANGED"}),
    "P2": (["release", "slot", "route"], ["command-delivery", "device-management"],
           {"fresh": "COMMAND_NOT_AT_B", "resume": "GATE_NOT_RELEASED", "one at a time": "STARTED", "route check": "NOT_REFUSED"}),
    "R": ([], [], {"resume": "NOT_COMMITTED"}),  # the same judge on the state before the resume
}


def text(root, path):
    p = pathlib.Path(root, path)
    return p.read_text(encoding="utf-8") if p.is_file() else ""


def missing(root, table):
    return [name for name, at in table.items() if at is None or at[1] not in text(root, at[0])]


def edit(root, path, old, new):
    body = text(root, path)
    if body.count(old) != 1:
        raise SystemExit(f"FAIL: {path}: a rig edit applies {body.count(old)} times, not once: {old.strip()[:90]!r}")
    pathlib.Path(root, path).write_text(body.replace(old, new), encoding="utf-8", newline="\n")


def patch(root, plants):
    """Turns the feature on in a COPY of the tree, supplies what main does not wire, plants defects."""
    if pathlib.Path(root).resolve() == ROOT:
        raise SystemExit("FAIL: refusing to patch the repository itself")
    supplied = missing(root, WIRING)
    for item in SWITCH + [SUPPLY[name] for name in supplied if name in SUPPLY] + [PLANTS[p] for p in plants]:
        edit(root, *item)
    if "drain, broker roster and qualification" in supplied:
        shutil.copyfile(ROOT / STANDIN, pathlib.Path(root, DM, "unit_swap_standin.go"))
    return supplied


# ---- judges ---------------------------------------------------------------------------------------

ENV = {"NO_EVIDENCE", "UNTIED"}  # never a control's red: the run measured nothing


def closed(ev, row, outcome):
    return (row["status"], row["outcome"], row["closure_reason"], row["closing_operation"]) == \
        ("FAILED", outcome, "DEVICE_REPLACED", ev["op"]["operation"])


def at_b(ev, name):
    return any(name == got[1] for got in ev["b"]["commands"])


def tie(ev, channel):
    b, fresh = ev["b"], {"commands": "swap-fresh", "updates": ev["firmware_fresh"]}[channel]
    got = [at for at, what in b[channel] if what == fresh]
    ok = b["connects"] == 1 and b["subscribed_at"] <= ev["settled_at"] and got and min(got) >= ev["settled_at"]
    return [] if ok else ["UNTIED"]


def only(ev, name):
    rows = ev["commands"][name]
    if len(rows) != 1:
        raise KeyError(name)
    return rows[0]


def j_queued(ev):
    row = only(ev, "swap-queued")
    return ["ROW_OPEN"] * (not closed(ev, row, "NOT_DELIVERED")) + ["AT_B"] * at_b(ev, "swap-queued") + tie(ev, "commands")


def j_sent(ev):
    row = only(ev, "swap-sent")
    if not any(name == "swap-sent" for _, name in ev["a"]["commands"]):
        return ["NO_EVIDENCE"]
    return ["ROW_OPEN"] * (not closed(ev, row, "UNKNOWN")) + ["AT_B"] * at_b(ev, "swap-sent") + tie(ev, "commands")


def j_campaign(ev):
    was, now = ev["element_before"], ev["element"]
    if was["status"] != "PENDING" or was["planned_unit_generation"] is None or was["due"] < ev["b"]["subscribed_at"]:
        return ["NO_EVIDENCE"]
    return ["NOT_SKIPPED"] * ((now["status"], now["reason"]) != ("SKIPPED", "DEVICE_REPLACED")) + \
        ["COMMAND_MADE"] * bool(ev["commands"]["swap-campaign"]) + ["AT_B"] * at_b(ev, "swap-campaign") + tie(ev, "commands")


def j_firmware(ev):
    old = ev["firmware_old"]
    if not any(what == old["token"] for _, what in ev["a"]["updates"]):
        return ["NO_EVIDENCE"]
    ended = old["superseded_at"] and old["failure_platform"] and old["failure_code"] == "DEVICE_REPLACED"
    return ["ROW_OPEN"] * (not ended) + ["AT_B"] * any(what == old["token"] for _, what in ev["b"]["updates"]) + tie(ev, "updates")


def j_absence(ev):
    """swap-early fired before the swap and waits; swap-late fired after it, from the old unit's silence."""
    if not ev["late_alarm"] or ev["late_alarm"] < ev["committed_at"]:
        return ["NO_EVIDENCE"]
    return ["EARLY_OPEN"] * (not closed(ev, only(ev, "swap-early"), "NOT_DELIVERED")) + ["EARLY_AT_B"] * at_b(ev, "swap-early") + \
        ["LATE_QUEUED"] * bool(ev["commands"]["swap-late"]) + ["LATE_AT_B"] * at_b(ev, "swap-late") + tie(ev, "commands")


def j_fresh(ev):
    if not at_b(ev, "swap-fresh"):
        return ["COMMAND_NOT_AT_B"]
    row = only(ev, "swap-fresh")
    return ["NOT_ANSWERED"] * (row["status"] != "SUCCESSFUL") + ["OTHER_UNIT"] * (row["unit_generation"] != ev["op"]["generation"]) + \
        ["UPDATE_NOT_AT_B"] * (not any(what == ev["firmware_fresh"] for _, what in ev["b"]["updates"]))


def j_late(ev):
    """The old answer, replayed over the new unit's connection, changes nothing; the old unit cannot connect."""
    if not ev["late_answer_sent"]:
        return ["NO_EVIDENCE"]
    row = ev["sent_after_answer"]
    credited = row["status"] == "SUCCESSFUL" or row["responded_time"]
    return ["CREDITED"] * bool(credited) + ["OLD_UNIT_CONNECTED"] * (not ev["a"]["refused"]) + tie(ev, "commands")


def j_resume(ev):
    op, was = ev["op"], ev["op_before"]
    if not ev["killed"] or was["generation"] is not None:
        return ["NO_EVIDENCE"]
    if op["generation"] is None:
        return ["NOT_COMMITTED"]
    return ["OTHER_OPERATION"] * (op["operation"] != was["operation"]) + ["JOURNAL_COUNT"] * (ev["journal"] != 1) + \
        ["NOT_RELEASED"] * (not (op["commands_released"] and op["updates_released"])) + \
        ["GATE_NOT_RELEASED"] * any(not g["released_at"] for g in ev["gates_after"].values())


def j_retry(ev):
    """Both owners were asked to close again, because the rig erased the record of their first answers."""
    before, after = ev["gates_before"], ev["gates_after"]
    if not (ev["reclosed"] and ev["work_before"] and before.keys() == after.keys() == {CD, OTA}):
        return ["NO_EVIDENCE"]
    same = all(before[o][f] == after[o][f] for o in before for f in ("operation", "expected", "generation", "closed_at"))
    return ["GATE_CHANGED"] * (not same) + ["WORK_CHANGED"] * (ev["work_before"] != ev["work_after"])


def j_single(ev):
    return ["NOT_REFUSED"] * ("another device replacement is running" not in ev["second_error"]) + ["STARTED"] * bool(ev["second_rows"])


def j_route(ev):
    return ["NOT_REFUSED"] * ("HTTP_PULL" not in ev["route_error"]) + ["CLOSED_WORK"] * bool(ev["route_gates"])


def j_level(ev):
    """Only a tenant with claims enforcement on gets the full guarantee. Any other swap needs an operator's
    confirmation and its record says so. A record from before the levels says nothing, never FULL."""
    full, other = ev["enforced_swap"], ev["confirmed_swap"]
    if full["mode"] != "ENFORCE" or other["mode"] == "ENFORCE" or not full["committed"] or not other["committed"]:
        return ["NO_EVIDENCE"]
    return ["REPORTED_AS_FULL"] * (other["level"] != "OPERATOR_CONFIRMED") + ["FULL_NOT_REPORTED"] * (full["level"] != "FULL") + \
        ["UNCONFIRMED_SWAP"] * (not other["refused_unconfirmed"]) + ["OLD_RECORD_HAS_LEVEL"] * (ev["old_record_level"] is not None)


def j_ticket(ev):
    """A paused update-management pod holds an open publish ticket: no swap may commit meanwhile."""
    if not ev["ticket"]["open"]:
        return ["NO_EVIDENCE"]
    return ["COMMITTED"] * bool(ev["ticket"]["committed"]) + ["NOT_REFUSED"] * ("not settled" not in ev["ticket"]["error"])


def j_readings(ev):
    """An ordinary reading still starts a rule that sends a command, for the old unit and for the new one."""
    return ["NOT_AT_A"] * (ev["reading"]["a"] != 1) + ["NOT_AT_B"] * (ev["reading"]["b"] != 1)


STAGES = {  # stage: its judge and the pieces it needs
    "queued": (j_queued, SWAP), "sent": (j_sent, SWAP), "campaign": (j_campaign, SWAP), "firmware": (j_firmware, SWAP),
    "absence": (j_absence, SWAP + ["absence rule"]), "fresh": (j_fresh, SWAP), "late answer": (j_late, SWAP),
    "resume": (j_resume, SWAP), "retry": (j_retry, SWAP),
    "one at a time": (j_single, SWAP + ["one at a time"]), "route check": (j_route, SWAP + ["route check"]),
    "guarantee level": (j_level, SWAP + ["two guarantee levels", "a tenant that reaches ENFORCE"]),
    "publish ticket": (j_ticket, SWAP + ["publish ticket"]), "readings": (j_readings, SWAP + ["commands from readings"]),
}


def judge(stage, ev):
    try:
        return sorted(STAGES[stage][0](ev))
    except (KeyError, TypeError, IndexError):
        return ["NO_EVIDENCE"]


def control_faults(name, results):
    """A control holds only when every named judge is red for its named reason, no judge is red for want
    of evidence, and nothing else is red. A swap whose fresh command never arrives leaves others UNTIED."""
    expect, faults = CONTROLS[name][2], []
    for stage, reasons in results.items():
        if stage in expect:
            if expect[stage] not in reasons or ENV & set(reasons) - {"UNTIED"}:
                faults.append(f"{stage}: wanted {expect[stage]}, got {reasons or 'green'}")
        elif reasons and not (name == "P2" and reasons == ["UNTIED"]):
            faults.append(f"{stage}: red outside this control: {reasons}")
    return faults + [f"{stage}: not judged" for stage in expect if stage not in results]


def verdict(marks, commit, root):
    """Lines and an exit status: 0 passed, 1 failed, 3 blocked. A stage nobody ran is a failure."""
    lines, failed, gone = [], False, missing(root, PIECES)
    blocked = [f"stand-in: {name}" for name in missing(root, WIRING)]
    here = marks if marks.get("commit") == commit else {}
    blocked += [f"stand-in: {name}" for name in here.get("standins", []) if f"stand-in: {name}" not in blocked]
    controlled = {stage for _, _, expect in CONTROLS.values() for stage in expect}
    for stage, (_, needs) in STAGES.items():
        lack = [p for p in needs if p in gone]
        if lack:
            blocked.append(f"{stage}: not on this commit: {', '.join(lack)}")
        elif stage not in controlled:
            blocked.append(f"{stage}: its piece is here but no planted swap covers it yet")
        elif stage not in here.get("stages", {}):
            failed = True
            lines.append(f"SKIPPED {stage}: no result at this commit")
        else:
            reasons = here["stages"][stage]
            failed |= bool(reasons)
            lines.append(f"{'RED' if reasons else 'GREEN'} {stage} {' '.join(reasons)}".rstrip())
    for name in CONTROLS if not set(SWAP) & set(gone) else []:
        faults = here.get("controls", {}).get(name, ["not run at this commit"])
        failed |= bool(faults)
        lines.append(f"control {name}: {'; '.join(faults) or 'red for its own reasons'}")
    lines += [f"BLOCKED {b}" for b in blocked]
    rc = 1 if failed else 3 if blocked else 0
    return lines + [{0: "VERDICT: PASS", 1: "VERDICT: FAIL", 3: "VERDICT: NOT VERIFIED (blocked, never a pass)"}[rc]], rc


# ---- self-test ------------------------------------------------------------------------------------

def good():
    op = {"operation": "op-1", "generation": 9, "commands_released": "t", "updates_released": "t"}
    row = lambda outcome: {"status": "FAILED", "outcome": outcome, "closure_reason": "DEVICE_REPLACED",
                           "closing_operation": "op-1", "unit_generation": 0, "responded_time": None}
    gate = {"operation": "op-1", "expected": 0, "generation": 9, "closed_at": "t1", "released_at": "t2"}
    return {
        "op": op, "op_before": {**op, "generation": None}, "killed": True, "journal": 1, "committed_at": 100, "settled_at": 200,
        "commands": {"swap-queued": [row("NOT_DELIVERED")], "swap-sent": [row("UNKNOWN")], "swap-early": [row("NOT_DELIVERED")],
                     "swap-late": [], "swap-campaign": [], "swap-fresh": [{**row(None), "status": "SUCCESSFUL", "unit_generation": 9}]},
        "element_before": {"status": "PENDING", "planned_unit_generation": 0, "due": 150},
        "element": {"status": "SKIPPED", "reason": "DEVICE_REPLACED"}, "late_alarm": 160,
        "firmware_old": {"token": "f1", "superseded_at": "t", "failure_code": "DEVICE_REPLACED", "failure_platform": True},
        "firmware_fresh": "f2", "late_answer_sent": True, "sent_after_answer": row("UNKNOWN"),
        "a": {"commands": [[10, "swap-sent"]], "updates": [[11, "f1"]], "refused": True},
        "b": {"connects": 1, "subscribed_at": 101, "commands": [[201, "swap-fresh"]], "updates": [[202, "f2"]]},
        "gates_before": {CD: {**gate, "released_at": None}, OTA: {**gate, "released_at": None}}, "gates_after": {CD: gate, OTA: gate},
        "work_before": "w", "work_after": "w", "reclosed": True,
        "second_error": "another device replacement is running on this instance", "second_rows": 0,
        "route_error": "HTTP_PULL. Change the channel", "route_gates": 0,
        "enforced_swap": {"mode": "ENFORCE", "level": "FULL", "committed": True}, "old_record_level": None,
        "confirmed_swap": {"mode": "SHADOW", "level": "OPERATOR_CONFIRMED", "committed": True, "refused_unconfirmed": True},
        "ticket": {"open": True, "committed": False, "error": "1 publications to the device are not settled"}, "reading": {"a": 1, "b": 1},
    }


def put(ev, path, value):
    ev = copy.deepcopy(ev)
    at = ev
    for key in path[:-1]:
        at = at[key]
    at[path[-1]] = value
    return ev


BAD = [  # one defect in the evidence: the judge that must go red, and its reason
    ("queued", "ROW_OPEN", ("commands", "swap-queued", 0, "status"), "QUEUED"),
    ("queued", "ROW_OPEN", ("commands", "swap-queued", 0, "closing_operation"), "op-0"),
    ("queued", "AT_B", ("b", "commands"), [[150, "swap-queued"], [201, "swap-fresh"]]),
    ("sent", "ROW_OPEN", ("commands", "swap-sent", 0, "outcome"), None),
    ("sent", "AT_B", ("b", "commands"), [[150, "swap-sent"], [201, "swap-fresh"]]),
    ("sent", "NO_EVIDENCE", ("a", "commands"), []),
    ("campaign", "NOT_SKIPPED", ("element", "status"), "DISPATCHED"),
    ("campaign", "COMMAND_MADE", ("commands", "swap-campaign"), [{}]),
    ("campaign", "AT_B", ("b", "commands"), [[150, "swap-campaign"], [201, "swap-fresh"]]),
    ("campaign", "NO_EVIDENCE", ("element_before", "status"), "SKIPPED"),
    ("firmware", "ROW_OPEN", ("firmware_old", "superseded_at"), None),
    ("firmware", "AT_B", ("b", "updates"), [[150, "f1"], [202, "f2"]]),
    ("firmware", "NO_EVIDENCE", ("a", "updates"), []),
    ("absence", "EARLY_OPEN", ("commands", "swap-early", 0, "status"), "HELD"),
    ("absence", "EARLY_AT_B", ("b", "commands"), [[150, "swap-early"], [201, "swap-fresh"]]),
    ("absence", "LATE_QUEUED", ("commands", "swap-late"), [{}]),
    ("absence", "LATE_AT_B", ("b", "commands"), [[150, "swap-late"], [201, "swap-fresh"]]),
    ("absence", "NO_EVIDENCE", ("late_alarm",), 90),
    ("fresh", "NOT_ANSWERED", ("commands", "swap-fresh", 0, "status"), "SENT"),
    ("fresh", "OTHER_UNIT", ("commands", "swap-fresh", 0, "unit_generation"), 0),
    ("late answer", "CREDITED", ("sent_after_answer", "status"), "SUCCESSFUL"),
    ("late answer", "CREDITED", ("sent_after_answer", "responded_time"), "t"),
    ("late answer", "OLD_UNIT_CONNECTED", ("a", "refused"), False),
    ("late answer", "NO_EVIDENCE", ("late_answer_sent",), False),
    ("resume", "NO_EVIDENCE", ("killed",), False),
    ("resume", "NO_EVIDENCE", ("op_before", "generation"), 9),
    ("resume", "OTHER_OPERATION", ("op_before", "operation"), "op-0"),
    ("resume", "JOURNAL_COUNT", ("journal",), 2),
    ("resume", "NOT_RELEASED", ("op", "updates_released"), None),
    ("resume", "GATE_NOT_RELEASED", ("gates_after", CD, "released_at"), None),
    ("retry", "GATE_CHANGED", ("gates_after", CD, "closed_at"), "t9"),
    ("retry", "WORK_CHANGED", ("work_after",), "x"),
    ("retry", "NO_EVIDENCE", ("reclosed",), False),
    ("one at a time", "NOT_REFUSED", ("second_error",), ""),
    ("one at a time", "STARTED", ("second_rows",), 1),
    ("route check", "NOT_REFUSED", ("route_error",), ""),
    ("route check", "CLOSED_WORK", ("route_gates",), 1),
    ("guarantee level", "REPORTED_AS_FULL", ("confirmed_swap", "level"), "FULL"),
    ("guarantee level", "FULL_NOT_REPORTED", ("enforced_swap", "level"), None),
    ("guarantee level", "UNCONFIRMED_SWAP", ("confirmed_swap", "refused_unconfirmed"), False),
    ("guarantee level", "OLD_RECORD_HAS_LEVEL", ("old_record_level",), "FULL"),
    ("guarantee level", "NO_EVIDENCE", ("enforced_swap", "mode"), "SHADOW"),
    ("publish ticket", "COMMITTED", ("ticket", "committed"), True),
    ("publish ticket", "NOT_REFUSED", ("ticket", "error"), ""),
    ("publish ticket", "NO_EVIDENCE", ("ticket", "open"), False),
    ("readings", "NOT_AT_A", ("reading", "a"), 0),
    ("readings", "NOT_AT_B", ("reading", "b"), 0),
]


def selftest():
    def need(ok, what):
        if not ok:
            raise SystemExit(f"FAIL: selftest: {what}")
    all_of = lambda ev: {stage: judge(stage, ev) for stage in STAGES}
    red = lambda ev: {stage: why for stage, why in all_of(ev).items() if why}
    need(not red(good()), f"good evidence is red: {red(good())}")
    need(not [s for s in STAGES if judge(s, {}) != ["NO_EVIDENCE"]], "a judge accepts no evidence at all")
    for stage, reason, path, value in BAD:
        got = red(put(good(), path, value))
        need(got == {stage: [reason]}, f"{path}={value!r} gave {got}, wanted only {stage}: {reason}")
    need({s for s, why, *_ in BAD if why not in ENV} == set(STAGES), "a judge has no recorded defect")
    need(judge("resume", put(good(), ("op", "generation"), None)) == ["NOT_COMMITTED"], "a prepared swap passes as resumed")
    # The new unit was not listening throughout, or nothing fresh ended the window.
    tied = ["queued", "sent", "campaign", "absence", "late answer"]
    for path, value in [(("b", "connects"), 2), (("b", "subscribed_at"), 201), (("b", "commands"), [[199, "swap-fresh"]])]:
        got = red(put(good(), path, value))
        need(all(got.get(s) and set(got[s]) <= ENV for s in tied), f"{path}={value!r} still proves silence: {got}")
    need(red(put(good(), ("b", "updates"), [])) == {"firmware": ["UNTIED"], "fresh": ["UPDATE_NOT_AT_B"]}, "firmware silence is not tied")

    # Controls: right only for their own reasons.
    for name, (plants, _, expect) in CONTROLS.items():
        need(set(plants) <= set(PLANTS) and set(expect) <= set(STAGES), f"{name} names something unknown")
        results = {s: [expect[s]] if s in expect else [] for s in STAGES}
        need(not control_faults(name, results), f"{name} refuses its own reds")
        for stage in expect:
            for wrong in ([], ["NO_EVIDENCE"], ["UNTIED"], [expect[stage], "NO_EVIDENCE"]):
                need(control_faults(name, {**results, stage: wrong}), f"{name} holds with {stage} {wrong}")
        need(control_faults(name, {**results, "readings": ["NOT_AT_A"]}), f"{name} holds with a bystander red")
    need(sorted(p for plants, _, _ in CONTROLS.values() for p in plants) == sorted(PLANTS), "a planted defect is in no control, or in two")

    # The switch and every defect still apply exactly once to a copy of this tree.
    paths = {p for p, _ in list(filter(None, PIECES.values())) + list(filter(None, WIRING.values()))} | {e[0] for e in SWITCH + list(SUPPLY.values()) + list(PLANTS.values())}
    with tempfile.TemporaryDirectory() as tmp:
        for path in paths:
            if (ROOT / path).is_file():
                pathlib.Path(tmp, path).parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(ROOT / path, pathlib.Path(tmp, path))
        patch(tmp, list(PLANTS))
        need(not missing(tmp, {k: v for k, v in WIRING.items() if v and k in SUPPLY and "drain" not in k}), "the switch left an owner off")

        # The verdict, on a tree that has every piece and wire.
        for path, needle in list(filter(None, [*PIECES.values(), *WIRING.values()])):
            p = pathlib.Path(tmp, path)
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text(text(tmp, path) + "\n" + needle, encoding="utf-8")
        covered = {s for _, _, e in CONTROLS.values() for s in e}
        full = {"commit": "c", "standins": [], "stages": {s: [] for s in covered}, "controls": {c: [] for c in CONTROLS}}
        later = {s: STAGES.pop(s) for s in list(STAGES) if s not in covered}
        unwired = {k: WIRING.pop(k) for k, v in list(WIRING.items()) if v is None}
        try:
            need(verdict(full, "c", tmp)[1] == 0, "a complete run does not pass")
            need(verdict(full, "other", tmp)[1] == 1, "another commit's marks pass")
            need(verdict(put(full, ("standins",), ["drain"]), "c", tmp)[1] == 3, "a run with a stand-in is not BLOCKED")
            for s in covered:
                skipped = copy.deepcopy(full)
                del skipped["stages"][s]
                need(verdict(skipped, "c", tmp)[1] == 1 and verdict(put(full, ("stages", s), ["X"]), "c", tmp)[1] == 1, f"{s} skipped or red passes")
            for c in CONTROLS:
                need(verdict(put(full, ("controls", c), ["wrong"]), "c", tmp)[1] == 1, f"failed control {c} passes")
            pathlib.Path(tmp, WIRING["drain, broker roster and qualification"][0]).write_text("", encoding="utf-8")
            need(verdict(full, "c", tmp)[1] == 3, "a missing wire is not BLOCKED")
        finally:
            STAGES.update(later)
            WIRING.update(unwired)
        need(not later or verdict(full, "c", tmp)[1] == 3, "a stage with no planted swap is not BLOCKED")
    print(f"unit-swap-rig selftest: {len(STAGES)} judges, {len(BAD)} recorded defects each red on its own judge, "
          f"{len(PLANTS)} source defects apply once, {len(CONTROLS)} controls; no cluster touched")
    print("What a live run at this tree could not verify:")
    print("\n".join("  " + line for line in verdict({}, "", ROOT)[0] if line.startswith("BLOCKED")))


# ---- the live swap --------------------------------------------------------------------------------

class Rig:
    def __init__(self):
        env = os.environ
        self.state, self.instance, self.host = pathlib.Path(env["RIG_STATE"]), env["RIG_INSTANCE"], env["RIG_HOST"]
        self.port, self.ns, self.context = int(env["RIG_PORT"]), "dci-" + env["RIG_INSTANCE"], env["RIG_CONTEXT"]
        self.run = f"{int(time.time()):x}"
        self.tokens, self.dbs, self.password = {}, {}, {}
        self.tls = ssl.create_default_context(cadata=self.secret(self.gateway_secret(), "ca.crt"))
        pg = [i for i in self.k_json("get", "clusters.postgresql.cnpg.io", "-A")["items"] if i["metadata"]["name"] == "dc-rdb"][0]
        self.pg = (pg["metadata"]["namespace"], pg["status"]["currentPrimary"])
        svc = [s for s in self.k_json("get", "svc")["items"] if s["spec"].get("clusterIP") not in (None, "None")
               and any(p.get("name") == "mqtt" for p in s["spec"]["ports"])][0]
        self.broker = (svc["metadata"]["name"], [p["port"] for p in svc["spec"]["ports"] if p.get("name") == "mqtt"][0])

    # -- cluster access: secrets travel on stdin or in files, never in arguments or output
    def k(self, *args, stdin=None):
        r = subprocess.run(["kubectl", "--context", self.context, "-n", self.ns, *args], input=stdin, capture_output=True, text=True, timeout=700)
        if r.returncode:
            raise SystemExit(f"FAIL: kubectl {args[0]} {args[1] if len(args) > 1 else ''}: {r.stderr.strip()[:300]}")
        return r.stdout

    def k_json(self, *args):
        return json.loads(self.k(*args, "-o", "json"))

    def secret(self, name, key):
        return base64.b64decode(self.k_json("get", "secret", name)["data"][key]).decode()

    def gateway_secret(self):
        for g in self.k_json("get", "gateway")["items"]:
            for listener in g["spec"]["listeners"]:
                if listener.get("hostname") == self.host and listener.get("tls"):
                    return listener["tls"]["certificateRefs"][0]["name"]
        raise SystemExit(f"FAIL: nothing serves TLS for {self.host}")

    def sql(self, area, query):
        """Rows as JSON, read (or written) in the database that holds the area's schema."""
        def psql(db, q):
            out = subprocess.run(["kubectl", "--context", self.context, "-n", self.pg[0], "exec", "-i", self.pg[1], "-c", "postgres", "--",
                                  "psql", "-U", "postgres", "-d", db, "-v", "ON_ERROR_STOP=1", "-Atq"], input=q, capture_output=True, text=True, timeout=60)
            if out.returncode:
                raise SystemExit(f"FAIL: sql on {area}: {out.stderr.strip()[:300]}")
            return out.stdout.strip()
        if area not in self.dbs:
            names = psql("postgres", "SELECT datname FROM pg_database WHERE NOT datistemplate AND datname <> 'postgres'").split()
            self.dbs[area] = [n for n in names if psql(n, f"SELECT 1 FROM pg_namespace WHERE nspname = '{area}'")][0]
        if not query.lstrip().upper().startswith("SELECT"):
            return psql(self.dbs[area], f'SET search_path = "{area}"; {query}')
        return json.loads(psql(self.dbs[area], f'SET search_path = "{area}"; SELECT coalesce(json_agg(x), \'[]\') FROM ({query}) x'))

    def http(self, method, path, body, headers):
        c = http.client.HTTPSConnection(self.host, self.port, context=self.tls, timeout=400)
        c._create_connection = lambda _, timeout, source: socket.create_connection(("127.0.0.1", self.port), timeout)
        c.request(method, path, body, headers)
        r = c.getresponse()
        return r.status, r.read()

    def gql(self, area, query, who="member", errors=False, **variables):
        path = f"/api/{area}/{'admin/' if who == 'admin' else ''}graphql"
        headers = {"Content-Type": "application/json"}
        if who:
            headers["Authorization"] = "Bearer " + self.token(who)
        _, raw = self.http("POST", path, json.dumps({"query": query, "variables": variables}), headers)
        try:
            out = json.loads(raw)
        except ValueError:
            out = {"errors": [{"message": "no GraphQL answer"}]}
        if errors:
            return " ".join(e["message"] for e in out.get("errors", []))
        if out.get("errors"):
            raise SystemExit(f"FAIL: {area}: {query[:60]}: {out['errors'][0]['message'][:300]}")
        return next(iter(out["data"].values()))

    def token(self, who):
        """Access tokens last fifteen minutes; each is renewed after ten."""
        if who in self.tokens and time.time() - self.tokens[who][1] < 600:
            return self.tokens[who][0]
        email, password = ("superuser@devicechain.local", self.secret(self.ns + "-superuser", "password")) if who == "admin" else self.member
        value = self.gql("user-management", "mutation($e:String!,$p:String!){login(email:$e,password:$p){identityToken}}", None, e=email, p=password)["identityToken"]
        if who != "admin":
            value = self.gql("user-management", "mutation($i:String!,$t:String!){selectTenant(identityToken:$i,tenant:$t){accessToken}}", None, i=value, t=self.tenant)["accessToken"]
        self.tokens[who] = (value, time.time())
        return value

    def wait(self, what, seconds, probe):
        end = time.time() + seconds
        while True:
            if got := probe():
                return got
            if time.time() > end:
                raise SystemExit(f"FAIL: timed out after {seconds}s waiting for {what}")
            time.sleep(2)

    # -- one tenant with the profile, rules and artifacts every swap uses
    def provision(self):
        um, dm = "user-management", "device-management"
        self.member = (f"swap@{self.run}.test", secrets.token_urlsafe(24) + "Aa1")
        tier = self.gql(um, "{tenantTiers{token}}", "admin")[0]["token"]
        # An enforcing build issues the tenant's token itself.
        self.tenant = self.gql(um, "mutation($r:AdminTenantCreateRequest!){createTenant(request:$r){token}}", "admin", r={"name": "Unit swap rig", "tierToken": tier})["token"]
        self.gql(um, "mutation($e:String!,$p:String!){createIdentity(request:{email:$e,password:$p,enabled:true,systemRoles:[]}){email}}", "admin", e=self.member[0], p=self.member[1])
        self.gql(um, "mutation($e:String!,$t:String!){addMembership(email:$e,tenant:$t,roleTokens:[\"tenant-admin\"]){email}}", "admin", e=self.member[0], t=self.tenant)
        self.gql(dm, "mutation($r:DeviceProfileCreateRequest){createDeviceProfile(request:$r){token}}", r={"token": "swap", "name": "Swap"})
        for name in ("queued", "sent", "campaign", "early", "late", "fresh"):
            self.gql(dm, "mutation($r:CommandDefinitionCreateRequest){createCommandDefinition(request:$r){token}}",
                     r={"token": "swap-" + name, "deviceProfileToken": "swap", "commandKey": "swap-" + name})
        for name, timeout in (("early", "60s"), ("late", "9m")):
            rule = {"name": name, "type": "absence", "severity": "warning", "timeout": timeout, "actions": [
                {"type": "raiseAlarm", "raiseAlarm": {"alarmKey": "swap-" + name}}, {"type": "sendCommand", "sendCommand": {"command": "swap-" + name}}]}
            self.gql(dm, "mutation($r:DetectionRuleCreateRequest!){createDetectionRule(request:$r){token}}",
                     r={"token": "swap-" + name, "deviceProfileToken": "swap", "definition": json.dumps(rule), "enabled": True})
        self.gql(dm, "mutation($t:String!){publishDeviceProfile(token:$t){version}}", t="swap")
        self.gql(dm, "mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}", r={"token": "swap", "name": "Swap", "profileToken": "swap"})
        self.artifacts()

    def artifacts(self):
        """Two signed images. Neither is installed: an assignment only has to be offered and stay open."""
        key, u = self.state / "signer.pem", "update-management"
        ssl_run = lambda *a, data=None: subprocess.run(["openssl", *a], input=data, capture_output=True, check=True).stdout
        ssl_run("genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-256", "-out", str(key))
        signer = self.gql(u, "mutation($n:String!,$p:String!){registerArtifactSigner(name:$n,publicKeyPem:$p){token}}", n="swap",
                          p=ssl_run("pkey", "-in", str(key), "-pubout").decode())["token"]
        for n in "12":
            body = f"unit swap rig image {n}\n".encode()
            digest = "sha256:" + ssl_run("dgst", "-sha256", "-r", data=body).split()[0].decode()
            self.gql(u, "mutation($r:ArtifactCreateRequest!){createArtifact(request:$r){token}}", r={
                "token": "fw" + n, "kind": "FIRMWARE", "name": "swap", "version": f"1.0.{n}", "component": "firmware", "sizeBytes": str(len(body)),
                "digest": digest, "mediaType": "application/octet-stream", "compatibleProfiles": ["swap"]})
            status, _ = self.http("PUT", f"/api/{u}/updates/artifacts/fw{n}/content", body,
                                  {"Authorization": "Bearer " + self.token("member"), "Content-Type": "application/octet-stream"})
            if status // 100 != 2:
                raise SystemExit(f"FAIL: uploading fw{n} answered {status}")
            self.gql(u, "mutation($a:String!,$s:String!,$g:String!){addArtifactSignature(artifactToken:$a,signerToken:$s,signature:$g){state}}",
                     a="fw" + n, s=signer, g=base64.b64encode(ssl_run("dgst", "-sha256", "-sign", str(key), "-binary", data=body)).decode())

    # -- devices: mosquitto clients in one pod, one persistent client id for both units
    def pod(self, script):
        for _ in range(5):  # kubectl exec can lose its stdin; then nothing ran, not even the last line
            out = self.k("exec", "-i", "swap-device", "--", "sh", stdin=script + "\necho '#ran'\n")
            if "#ran" in out:
                return out
        raise SystemExit("FAIL: the device pod runs no scripts")

    def flags(self, dev, unit, suffix=""):
        return (f"--cafile /tmp/ca.pem --insecure -h {self.broker[0]} -p {self.broker[1]} -V mqttv311 -q 1 -i {self.instance}:{self.tenant}:{dev}{suffix} "
                f"-u {self.tenant}:{dev}-{unit} -P {self.password[dev, unit]}")

    def listen(self, dev, unit):
        sync = {"v": 1, "kind": "sync", "config": {"haveRevision": 0}}
        if not self.publish(dev, unit, "device-reports", sync):
            raise SystemExit(f"FAIL: the broker refuses {dev} {unit}")
        topics = " ".join(f"-t {self.instance}/{self.tenant}/{leaf}/{dev}" for leaf in ("device-commands", "device-desired"))
        self.pod(f"pkill -9 mosquitto_sub\necho '== {dev}-{unit}' >/dev/console\nmosquitto_sub {self.flags(dev, unit)} -c -d {topics} -F '@@ %U %t %p' >/dev/console 2>&1 &\necho $! >/tmp/{dev}-{unit}.pid\n")
        self.wait(f"{dev} {unit}'s subscription", 60, lambda: "Subscribed (mid" in self.log(dev, unit))
        at = time.time()
        self.publish(dev, unit, "device-reports", sync)
        return at

    def publish(self, dev, unit, leaf, body):
        path = f"devices/{dev}/events" if leaf == "events" else f"{leaf}/{dev}"
        return "rc=0" in self.pod(f"cat >/tmp/msg <<'END'\n{json.dumps(body)}\nEND\ntimeout 25 mosquitto_pub {self.flags(dev, unit, ':pub')} "
                       f"-t {self.instance}/{self.tenant}/{path} -f /tmp/msg >/dev/null 2>&1 && echo rc=0\n")

    def log(self, dev, unit):
        """One subscription's part of the pod log. Only one runs at a time."""
        return self.k("logs", "swap-device").replace("\r", "").rpartition(f"== {dev}-{unit}\n")[2].partition("\n== ")[0]

    def heard(self, dev, unit):
        """What one subscription received, and how often it had to connect."""
        log, out = self.log(dev, unit), {"commands": [], "updates": [], "bodies": {}}
        out["connects"] = log.count("received CONNACK (0)")
        for line in log.splitlines():
            if line.startswith("@ "):  # mosquitto prints @@ as @
                _, at, topic, raw = line.split(" ", 3)
                body = json.loads(raw)
                if "/device-commands/" in topic:
                    out["commands"].append([float(at), body["name"]])
                    out["bodies"][body["name"]] = body
                elif body.get("kind") == "update.assignment":
                    out["updates"].append([float(at), body["assignmentId"]])
        return out

    def device(self, dev, dtype="swap"):
        dm = "device-management"
        self.gql(dm, "mutation($r:DeviceCreateRequest){createDevice(request:$r){token}}", r={"token": dev, "name": dev, "deviceTypeToken": dtype})
        self.password[dev, "a"], self.password[dev, "b"] = secrets.token_hex(24), secrets.token_hex(24)
        self.gql(dm, "mutation($r:DeviceCredentialCreateRequest){createDeviceCredential(request:$r){token}}", r={
            "token": dev + "-a", "deviceToken": dev, "credentialType": "MQTT_BASIC", "credentialId": dev + "-a", "credentialValue": self.password[dev, "a"], "enabled": True})

    def command(self, dev, name):
        out = self.gql("command-delivery", "mutation($r:CommandCreateRequest!){createCommand(request:$r){command{token} rejection{code reason}}}",
                       r={"token": f"{dev}-{name}", "deviceToken": dev, "name": "swap-" + name})
        if out["rejection"]:
            print(f"    createCommand {name}: {out['rejection']['code']}")

    def assign(self, dev, artifact):
        return self.gql("update-management", "mutation($d:String!,$a:String!){assignArtifact(deviceToken:$d,artifactToken:$a){token}}", d=dev, a=artifact)["token"]

    # -- stored rows
    def commands(self, dev, name):
        return self.sql("command-delivery", "SELECT c.status, c.outcome, c.responded_time, u.unit_generation, u.closure_reason, u.closing_operation "
                        "FROM commands c LEFT JOIN command_units u ON u.tenant_id = c.tenant_id AND u.command_id = c.id "
                        f"WHERE c.tenant_id = '{self.tenant}' AND c.device_token = '{dev}' AND c.name = 'swap-{name}'")

    def element(self, dev):
        rows = self.sql("command-delivery", "SELECT status, reason, planned_unit_generation, extract(epoch FROM due_at)::float8 AS due "
                        f"FROM campaign_elements WHERE tenant_id = '{self.tenant}' AND device_token = '{dev}' ORDER BY due_at LIMIT 1")
        return rows[0] if rows else None

    def operation(self, dev):
        rows = self.sql("device-management", f"SELECT r.*, (SELECT extract(epoch FROM occurred_time)::float8 FROM device_replacements WHERE id = r.generation) AS committed_at "
                        f"FROM unit_replacements r WHERE r.tenant_id = '{self.tenant}' AND r.device_id = {self.ids[dev]}")
        return rows[0] if rows else None

    def gates(self, dev):
        out = {}
        for owner in (CD, OTA):
            rows = self.sql(owner.split("/")[-2], "SELECT operation, expected, generation, closed_at, released_at FROM unit_admission_gates "
                            f"WHERE tenant_id = '{self.tenant}' AND device_id = {self.ids[dev]}")
            if rows:
                out[owner] = rows[0]
        return out

    def work(self, dev):
        """A digest of every closed command and update row of the old unit, whole rows included."""
        where = f"tenant_id = '{self.tenant}' AND device_token = '{dev}'"
        parts = [self.sql("command-delivery", f"SELECT md5(string_agg(c::text || coalesce(u::text, ''), '|' ORDER BY c.id)) AS d FROM commands c LEFT JOIN command_units u "
                          f"ON u.tenant_id = c.tenant_id AND u.command_id = c.id WHERE c.{where.replace('AND ', 'AND c.')}")]
        parts += [self.sql("update-management", f"SELECT md5(string_agg(t::text, '|' ORDER BY t.id)) AS d FROM {table} t WHERE {where}")
                  for table in ("update_assignments", "update_attempts")]
        return "".join(p[0]["d"] or "" for p in parts)

    def firmware(self, token):
        return self.sql("update-management", "SELECT s.token, s.superseded_at, a.failure_code, a.failure_platform, a.state FROM update_assignments s "
                        f"JOIN update_attempts a ON a.assignment_id = s.id WHERE s.tenant_id = '{self.tenant}' AND s.token = '{token}'")[0]

    def alarm(self, dev, key):
        rows = self.sql("device-management", "SELECT extract(epoch FROM raised_time)::float8 AS at FROM alarms "
                        f"WHERE tenant_id = '{self.tenant}' AND originator_id = {self.ids[dev]} AND alarm_key = '{key}'")
        return rows[0]["at"] if rows else None

    def replace(self, dev, operation=None):
        """The mutation outlives an ingress timeout, so its rows are what the rig reads, not its answer."""
        r = {"deviceToken": dev, "credentialType": "MQTT_BASIC", "credentialId": dev + "-b", "credentialValue": self.password[dev, "b"], "credentialToken": dev + "-b"}
        if "two guarantee levels" not in missing(ROOT, PIECES):
            r["confirmation"] = {"reason": "unit swap rig"}  # this tenant does not enforce claims
        if operation:
            return self.gql("device-management", "mutation($o:String!,$r:DeviceReplaceRequest!){resumeDeviceReplacement(operation:$o,request:$r){__typename}}", errors=True, o=operation, r=r)
        return self.gql("device-management", "mutation($r:DeviceReplaceRequest!){replaceDevice(request:$r){__typename}}", errors=True, r=r)

    def in_background(self, *args):
        box = {}
        def go():
            try:
                box["error"] = self.replace(*args)
            except (OSError, http.client.HTTPException) as e:
                box["error"] = type(e).__name__
        self.token("member")
        threading.Thread(target=go, daemon=True).start()
        return box

    def swap(self, n):  # from the old unit's open work to the new unit's fresh command
        dev, other, dm, ev = f"swap-{n}", f"swap-{n}x", "device-management", {}
        for d in (dev, other):
            self.device(d)
        self.ids = {r["token"]: r["id"] for r in self.sql(dm, f"SELECT token, id FROM devices WHERE tenant_id = '{self.tenant}'")}
        print(f"    old unit of {dev}: a sent command, an open update, then silence")
        self.listen(dev, "a")
        self.command(dev, "sent")
        old = self.assign(dev, "fw1")
        self.wait("the old unit to receive both", 120, lambda: (lambda h: h["commands"] and h["updates"])(self.heard(dev, "a")))
        if not self.publish(dev, "a", "events", {"device": dev, "eventType": "Measurement", "payload": {"entries": [{"measurements": {"t": "1"}}]}}):
            raise SystemExit("FAIL: the old unit could not publish")
        silent = time.time()
        self.pod(f"kill -9 $(cat /tmp/{dev}-a.pid)\n")
        heard = self.heard(dev, "a")
        ev["a"] = {k: heard[k] for k in ("commands", "updates")}
        time.sleep(20)  # the broker reports the disconnect, so the next command waits for the device
        self.command(dev, "queued")
        self.gql(dm, "mutation($r:EntityGroupCreateRequest){createEntityGroup(request:$r){token}}", r={"token": dev, "name": dev, "memberType": "device", "membershipMode": "static"})
        self.gql(dm, "mutation($r:[EntityRelationshipCreateRequest!]!){createEntityRelationships(requests:$r){token}}", r=[
            {"token": dev + "-m", "sourceType": "group", "source": dev, "targetType": "device", "target": dev, "relationshipType": "member"}])
        due = time.gmtime(silent + 600)
        out = self.gql("command-delivery", "mutation($r:CampaignCreateRequest!){createCampaign(request:$r){campaign{token} rejection{code reason}}}", r={
            "token": dev, "groupToken": dev, "steps": [{"type": "COMMAND", "name": "swap-campaign"}],
            "trigger": json.dumps({"kind": "CALENDAR", "zone": "UTC", "dates": [time.strftime("%Y-%m-%d", due)], "times": [time.strftime("%H:%M", due)]})})
        if out["rejection"]:
            raise SystemExit(f"FAIL: createCampaign: {out['rejection']}")
        ev["element_before"] = self.wait("the campaign to plan its element", 120, lambda: self.element(dev))
        self.wait("the early absence command", 180, lambda: self.commands(dev, "early"))

        print("    replaceDevice; device-management is killed while it waits for the brokers")
        self.in_background(dev)
        self.wait("both owners to close", 90, lambda: (lambda o: o and o["commands_closed"] and o["updates_closed"])(self.operation(dev)))
        if "one at a time" not in missing(ROOT, PIECES):
            box, started = self.in_background(other), lambda: len(self.sql(dm, f"SELECT 1 FROM unit_replacements WHERE device_id = {self.ids[other]}"))
            self.wait("an answer to the second swap", 60, lambda: "error" in box or started())
            ev["second_error"], ev["second_rows"] = box.get("error", ""), started()
        pods = lambda: {p["metadata"]["uid"] for p in self.k_json("get", "pods", "-l", "devicechain.io/functional-area=" + dm)["items"]}
        was = pods()
        self.k("delete", "pod", "-l", "devicechain.io/functional-area=" + dm, "--grace-period=0", "--force")
        ev["killed"] = not was & pods()
        self.k("rollout", "status", "deploy/" + dm, "--timeout=300s")
        # Losing the owners' answers is what makes the resumed swap ask both to close again.
        ev["gates_before"], ev["work_before"] = self.gates(dev), self.work(dev)
        self.sql(dm, f"UPDATE unit_replacements SET commands_closed = NULL, updates_closed = NULL WHERE tenant_id = '{self.tenant}' AND device_id = {self.ids[dev]} AND generation IS NULL")
        ev["op_before"] = self.operation(dev)
        print("    resume")
        def resume():
            op = self.operation(dev)
            if op["generation"] is None and not any("error" not in b for b in tries):
                if tries and tries[-1]["error"]:
                    print(f"      not yet: {tries[-1]['error'][:160]}")
                tries.append(self.in_background(dev, op["operation"]))
            return op["generation"]
        tries = []
        self.wait("the resumed swap to commit", 420, resume)
        ev["work_after"] = self.work(dev)
        ev["committed_at"] = self.operation(dev)["committed_at"]
        ev["reclosed"] = bool(ev["op_before"]["commands_closed"] is None and self.operation(dev)["commands_closed"] and self.operation(dev)["updates_closed"])
        subscribed = self.listen(dev, "b")

        print("    the old unit's answer, late: from the old unit, then over the new unit's connection")
        body = heard["bodies"]["swap-sent"]
        answer = {"commandToken": body["token"], "dispatchNonce": body["dispatchNonce"], "success": True}
        ev["a"]["refused"] = not self.publish(dev, "a", "command-responses", answer)
        ev["late_answer_sent"] = self.publish(dev, "b", "command-responses", answer)
        self.wait("the late absence rule to fire", max(60, silent + 14 * 60 - time.time()), lambda: self.alarm(dev, "swap-late"))
        self.wait("the campaign element to settle", 300, lambda: self.element(dev)["status"] not in ("PENDING", "CLAIMED"))
        time.sleep(30)  # anything these just released has time to reach the new unit
        ev["late_alarm"], ev["element"] = self.alarm(dev, "swap-late"), self.element(dev)
        ev["commands"] = {"swap-" + c: self.commands(dev, c) for c in ("queued", "sent", "early", "late", "campaign")}
        ev["sent_after_answer"], ev["firmware_old"] = self.commands(dev, "sent")[0], self.firmware(old)
        ev["settled_at"] = time.time()

        print("    a fresh command and a fresh update for the new unit")
        self.command(dev, "fresh")
        try:
            ev["firmware_fresh"] = self.assign(dev, "fw2")
        except SystemExit as e:
            ev["firmware_fresh"] = str(e)
        end = time.time() + 60
        while time.time() < end and not at_b({"b": self.heard(dev, "b")}, "swap-fresh"):
            time.sleep(2)
        if body := self.heard(dev, "b")["bodies"].get("swap-fresh"):
            self.publish(dev, "b", "command-responses", {"commandToken": body["token"], "dispatchNonce": body["dispatchNonce"], "success": True})
        time.sleep(15)
        ev["commands"]["swap-fresh"] = self.commands(dev, "fresh")
        ev["b"] = {**self.heard(dev, "b"), "subscribed_at": subscribed}
        ev["op"], ev["gates_after"] = self.operation(dev), self.gates(dev)
        ev["journal"] = len(self.sql(dm, f"SELECT 1 FROM device_replacements WHERE device_id = {self.ids[dev]}"))
        self.pod(f"kill -9 $(cat /tmp/{dev}-b.pid)\n")
        ev["b"].pop("bodies")
        return ev

    def route(self, ev):
        dm = "device-management"
        self.gql(dm, "mutation($r:DeviceTypeCreateRequest){createDeviceType(request:$r){token}}", r={"token": "pull", "name": "Pull", "profileToken": "swap", "commandChannel": "HTTP_PULL"})
        self.device("swap-pull", "pull")
        ev["route_error"] = self.replace("swap-pull")
        self.ids = {"swap-pull": self.sql(dm, f"SELECT id FROM devices WHERE tenant_id = '{self.tenant}' AND token = 'swap-pull'")[0]["id"]}
        ev["route_gates"] = len(self.gates("swap-pull"))

    def roster(self):
        """The broker roster the stand-in is told, read from the cluster."""
        ss, ordinals = self.k_json("get", "statefulset", "dc-nats"), []
        for i in range(ss["spec"]["replicas"]):
            p = self.k_json("get", "pod", f"dc-nats-{i}")
            c = [c for c in p["status"]["containerStatuses"] if c["name"] == "nats"][0]
            ordinals.append({"PodUID": p["metadata"]["uid"], "ContainerID": c["containerID"], "ServerID": "", "ContainerStartedAt": c["state"]["running"]["startedAt"]})
        print(json.dumps({"StatefulSetUID": ss["metadata"]["uid"], "Generation": ss["metadata"]["generation"],
                          "Revision": ss["status"]["updateRevision"], "Ordinals": ordinals}))


def live(name, commit):
    """One swap on the running images: `clean`, or a control whose planted images are already rolled."""
    rig = Rig()
    marks_file = rig.state / "marks.json"
    marks = json.loads(marks_file.read_text()) if marks_file.is_file() else {}
    if marks.get("commit") != commit:
        marks = {"commit": commit, "stages": {}, "controls": {}}
    marks["standins"] = missing(ROOT, WIRING)
    # Whatever happens below, an older result of this swap no longer stands.
    marks["stages" if name == "clean" else "controls"] = {} if name == "clean" else {k: v for k, v in marks["controls"].items() if k != name}
    marks_file.write_text(json.dumps(marks))
    gone, ev = missing(ROOT, PIECES), {}
    rig.provision()
    if "route check" not in gone:
        rig.route(ev)
    ev.update(rig.swap(name.lower()))
    (rig.state / f"evidence-{name}.json").write_text(json.dumps(ev, indent=1))
    results = {stage: judge(stage, ev) for stage, (_, needs) in STAGES.items() if not set(needs) & set(gone)}
    for stage, reasons in results.items():
        print(f"    {name} {stage}: {' '.join(reasons) or 'green'}")
    if name == "clean":
        marks["stages"] = results
        marks["controls"]["R"] = control_faults("R", {"resume": judge("resume", {**ev, "op": ev["op_before"]})})
    else:
        marks["controls"][name] = control_faults(name, results)
        print(f"    control {name}: {'; '.join(marks['controls'][name]) or 'red for its own reasons'}")
    marks_file.write_text(json.dumps(marks))


def catalogue(refs, registry, tag, names):
    """Records each pushed image as the release pipeline does: a two-platform index and its digest. The rig
    builds linux/amd64 only, so the arm64 entry is the same image under another digest; nothing pulls it."""
    kinds = ", ".join("application/vnd." + k for k in ("oci.image.index.v1+json", "oci.image.manifest.v1+json", "docker.distribution.manifest.v2+json"))

    def ask(name, ref, body=None, kind=None):
        head = {"Accept": kinds} if body is None else {"Content-Type": kind}
        req = urllib.request.Request(f"http://{registry}/v2/{name}/manifests/{ref}", data=body, headers=head, method="PUT" if body else "GET")
        with urllib.request.urlopen(req, timeout=60) as r:
            return r.read(), r.headers.get_content_type()

    sha = lambda raw: "sha256:" + hashlib.sha256(raw).hexdigest()
    for name in names:
        raw, kind = ask(name, tag)
        if "index" in kind:  # docker wraps the image with its build record
            raw, kind = ask(name, [m["digest"] for m in json.loads(raw)["manifests"] if m["platform"]["architecture"] == "amd64"][0])
        twin = json.dumps({**json.loads(raw), "annotations": {"rig": "not an arm64 image"}}).encode()
        ask(name, sha(twin), twin, kind)
        index = json.dumps({"schemaVersion": 2, "mediaType": "application/vnd.oci.image.index.v1+json", "manifests": [
            {"mediaType": kind, "size": len(m), "digest": sha(m), "platform": {"os": "linux", "architecture": arch}}
            for m, arch in ((raw, "amd64"), (twin, "arm64"))]}).encode()
        ask(name, sha(index), index, "application/vnd.oci.image.index.v1+json")
        at = pathlib.Path(refs, "ref-" + name)
        at.mkdir(parents=True, exist_ok=True)
        (at / "ref.txt").write_text(f"{registry}/{name}@{sha(index)}\n")
        (at / "index.json").write_bytes(index)
    images = [{"artifact": p.name[4:], "path": p.name[4:], "kind": "image"} for p in sorted(pathlib.Path(refs).glob("ref-*")) if p.name != "ref-chart"]
    # The record must name a chart. dcctl installs the one it embeds, so this digest is never pulled.
    chart = pathlib.Path(refs, "ref-chart")
    chart.mkdir(exist_ok=True)
    (chart / "ref.txt").write_text(f"{registry}/charts/devicechain@{sha(tag.encode())}\n")
    print(json.dumps([*images, {"artifact": "chart", "path": "charts/devicechain", "kind": "chart"}]))


def forget(context):  # only the dcctl records that name this rig's own kube context
    home = pathlib.Path.home() / ".devicechain"
    for record in [*home.glob("instances/*/instance.json"), *home.glob("clusters/*/cluster.json")]:
        if json.loads(record.read_text()).get("kubeContext") == context:
            shutil.rmtree(record.parent)


def main(args):
    match args:
        case ["selftest"]:
            selftest()
        case ["ready"]:
            gone = [p for p in missing(ROOT, PIECES) if p in SWAP]
            if gone:
                print("BLOCKED: no swap can run on this commit; missing: " + ", ".join(gone))
                return 3
        case ["patch", root, *plants]:
            print("supplied by the rig: " + (", ".join(patch(root, [p for c in plants for p in CONTROLS[c][0]])) or "nothing"))
        case ["images", control]:
            print(" ".join(CONTROLS[control][1]))
        case ["catalogue", refs, registry, tag, *names]:
            catalogue(refs, registry, tag, names)
        case ["forget"]:
            forget(os.environ["RIG_CONTEXT"])
        case ["roster"]:
            Rig().roster()
        case ["live", name, commit]:
            live(name, commit)
        case ["verdict", marks, commit]:
            p = pathlib.Path(marks)
            lines, rc = verdict(json.loads(p.read_text()) if p.is_file() else {}, commit, ROOT)
            print("\n".join(lines))
            return rc
        case _:
            raise SystemExit("usage: unit_swap.py selftest|ready|patch|images|catalogue|forget|roster|live|verdict")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
