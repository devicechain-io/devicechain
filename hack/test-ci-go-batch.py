#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Offline executor controls: actual batch/test/race/skip scripts, stub Go and network helpers."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

HACK = Path(__file__).resolve().parent


def test_regenerate(root, records):
    # Run the real CLI against a two-member workspace. Use the executor's
    # records, replacing only the clock and run identity for exact quantiles.
    for name in ("ci-go-batch.py", "ci-select.py", "list-workspace-modules.sh", "claims-fixture-tests.txt"):
        shutil.copyfile(HACK / name, root / "hack" / name)
    first, second = "backend/tools/first", "backend/tools/second"
    (root / "go.work").write_text(f"use ./{first}\nuse ./{second}\n", newline="\n")
    path = root / "timings.jsonl"

    def regenerate(rows, error=None, command="regenerate"):
        path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")
        p = subprocess.run([sys.executable, "-I", str(root / "hack/ci-go-batch.py"), command, str(path)],
                           capture_output=True, text=True)
        if error:
            assert p.returncode == 1 and not p.stdout and error in p.stderr, (p.stdout, p.stderr)
            print("ok: NEGATIVE CONTROL rejected", error)
        else:
            assert p.returncode == 0, p.stderr
            return json.loads(p.stdout)

    regenerate([{"jobs": [dict(wf="ci", event="merge_group", run=1, name="go (batch-01)", concl="success",
                               started="2026-01-01T00:00:00Z", completed="2026-01-01T00:01:00Z")]}],
               "expected a module phase record")
    for fake in ("batch-01", "go (batch-01)"):
        regenerate([dict(r, module=fake) if r["module"] == first else r for r in records], "unknown workspace module")
    warm = [dict(r, event="push", run_id="999", seconds=999) for r in records if r["module"] == first]
    regenerate(warm, "no full-run")
    regenerate([dict(r, event="merge_group") for r in records], "no full-run")
    regenerate([dict(r, event="pull_request") for r in records], "no full-run")
    regenerate(records[:-1], "missing")
    regenerate([r for r in records if r["module"] == second], "missing")
    regenerate(records + records[:1], "duplicate phase")
    for change, error in ((dict(seconds=-1), "invalid seconds"), (dict(seconds=float("nan")), "invalid seconds"),
                          (dict(run_id=""), "invalid timing metadata"), (dict(leg="readers"), "unknown workspace module"),
                          (dict(cache=""), "invalid timing metadata"), (dict(layout=""), "invalid timing metadata"),
                          (dict(event="unknown"), "unknown event"), (dict(attempt="2"), "mixed events or attempts"),
                          (dict(phase="unrecognized"), "unexpected or duplicate phase")):
        regenerate([dict(records[0], **change)] + records[1:], error)

    # Totals 4..13 and 20 per run. A saver-only push outlier must not move
    # either distribution, dates or slot counts. Round only after summing.
    rows = [dict(r, run_id=str(i), started=f"2026-01-{i:02d}T00:00:00Z",
                 seconds=(i + 3) / 4 if r["module"] == first else 5)
            for i in range(1, 11) for r in records]
    setup = dict(rows[0], phase="setup", seconds=999)
    table = regenerate(warm + [setup] + rows[::-1])
    assert table.keys() == json.loads((HACK / "ci-go-durations.json").read_text()).keys()
    assert table["modules"] == {first: dict(samples=10, median_seconds=9, p90_seconds=13),
                                second: dict(samples=10, median_seconds=20, p90_seconds=20)}, table
    assert table["legs"] == {"go (%s)" % m: row for m, row in table["modules"].items()}
    assert table["push_runs"] == 10 and table["observed_push_go_slots"] == [1], table
    assert table["first_started"] == "2026-01-01T00:00:00Z" and table["last_started"] == "2026-01-10T00:00:00Z"
    print("ok: per-module run totals, median/p90, schema and full-run isolation")

    # The tag evidence comes from both members of the batch. A later partial attempt
    # cannot borrow a missing race verdict from the completed first attempt.
    fixture = root / "hack/go-race.sh"
    executor_stub = fixture.read_bytes()
    (root / "hack/list-workspace-modules.sh").chmod(0o755)
    shutil.copyfile(HACK / "go-race.sh", fixture)
    proof = root / "go-timings-123-1-0"
    proof.mkdir()
    (proof / "go-timings.jsonl").write_text("".join(json.dumps(r) + "\n" for r in records))
    cmd = [sys.executable, "-I", str(root / "hack/ci-go-batch.py"), "verify-race", str(root)]
    env = dict(os.environ, GITHUB_RUN_ID="123", GITHUB_EVENT_NAME="schedule")
    subprocess.run(cmd, env=env, check=True)
    retry = root / "go-timings-123-2-0"
    retry.mkdir()
    for verdict in ("SKIPPED", "PARTIAL", "EXEMPT", None):
        rows = [dict(r, attempt="2") for r in records if r["module"] != second or r["phase"] != "race"]
        if verdict:
            rows.append(dict(records[-1], attempt="2", race_verdict=verdict))
        (retry / "go-timings.jsonl").write_text("".join(json.dumps(r) + "\n" for r in rows))
        bad = subprocess.run(cmd, env=env, text=True, capture_output=True)
        assert bad.returncode == 1 and second in bad.stderr, bad.stderr
        print("ok: nightly rejects batch member with race verdict", verdict)

    fixture.write_bytes(executor_stub)

    # The same full-run validation applies when deriving bootstrap weights.
    (root / "go.work").write_text("use ./backend/cli\n", newline="\n")
    cli = [dict(row, module="backend/cli", leg="rest") for row in records if row["module"] == first]
    for count in (3, 6):
        shards = [dict(row, leg=f"bootstrap {i}/{count}", bootstrap_ms={f"Test{i}": i})
                  for i in range(1, count + 1) for row in cli if row["phase"] in ("test", "race")]
        sample = cli + shards
        other = [dict(row, run_id="456", bootstrap_ms={k: v + 10 for k, v in row.get("bootstrap_ms", {}).items()})
                 for row in sample]
        assert regenerate(sample + other, command="bootstrap") == {f"Test{i}": i + 5 for i in range(1, count + 1)}
        regenerate(sample[:-1], "missing", "bootstrap")
        regenerate(sample[:-1] + [dict(sample[-1], bootstrap_ms={"Test1": 1})], "duplicate bootstrap", "bootstrap")
        regenerate(sample[:-1] + [dict(sample[-1], bootstrap_ms={})], "missing", "bootstrap")
    regenerate(sample + [dict(sample[-1], leg="bootstrap 1/3", bootstrap_ms={"TestOther": 1})],
               "mixes bootstrap shard layouts", "bootstrap")


def test_pr_receipts(root, records):
    path = root / "pr-receipts"
    path.mkdir()
    plan = [dict(module=records[0]["module"], leg="readers", race_scope="changed")]
    cmd = [sys.executable, "-I", str(root / "hack/ci-go-batch.py"), "verify-pr-race", str(path)]
    env = dict(os.environ, GITHUB_RUN_ID="456", GITHUB_EVENT_NAME="pull_request", GO_RACE_LEGS=json.dumps(plan))

    plain_setup = {
        **records[0], **plan[0], "phase": "setup", "runner": "go", "event": "pull_request", "run_id": "456",
    }
    plain_test = dict(plain_setup, phase="test")
    race_setup = dict(plain_setup, runner="race")
    race = dict(race_setup, phase="race", effective_race_scope="changed", race_verdict="PARTIAL")

    def write(slot, rows):
        directory = path / f"go-timings-456-{slot}"
        directory.mkdir(exist_ok=True)
        (directory / "go-timings.jsonl").write_text("".join(json.dumps(row) + "\n" for row in rows))

    write("1-0", [plain_setup, plain_test])
    write("1-0-race", [race_setup, race])
    subprocess.run(cmd, env=env, check=True)
    for slot, rows, label, error in [
        ("1-0", [plain_setup], "omitted plain test", "missing PR Go receipts"),
        ("1-0-race", [race_setup], "omitted race test", "missing PR Go receipts"),
        ("1-0-race", [race_setup, race, race], "duplicated race test", "duplicate PR Go receipt"),
        ("1-0-race", [dict(race_setup, seconds=None), race], "missing setup time", "unexpected or duplicate PR Go receipt"),
        ("1-0-race", [dict(race_setup, cache=""), race], "missing cache outcome", "unexpected or duplicate PR Go receipt"),
        ("1-0-race", [race_setup, dict(race, race_verdict="SKIPPED")], "unplanned race skip", "invalid D23 race verdict"),
        ("1-0", [plain_setup, plain_test, dict(race, runner="go")], "race also ran inline", "unexpected or duplicate PR Go receipt"),
        ("2-0-race", [dict(race_setup, attempt="2")], "partial retry borrowed old result", "missing PR Go receipts"),
    ]:
        write(slot, rows)
        bad = subprocess.run(cmd, env=env, text=True, capture_output=True)
        assert bad.returncode == 1 and error in bad.stderr, (label, bad.stderr)
        print("ok: PR verification refuses", label)
        write("1-0", [plain_setup, plain_test])
        write("1-0-race", [race_setup, race])


def main():
    bash = os.environ.get("BASH_EXE") or shutil.which("bash")
    with tempfile.TemporaryDirectory(prefix="go-ci-batch-") as tmp:
        root = Path(tmp)
        (root / "hack").mkdir()
        (root / "bin").mkdir()
        (root / "temp").mkdir()
        for name in ("go-ci-batch.sh", "go-ci-test.sh", "go-ci-race.sh", "go-ci-time.sh", "check-no-silent-skips.sh",
                     "claims-enforced-tests.py"):
            shutil.copyfile(HACK / name, root / "hack" / name)
        (root / "hack/silent-skip-allowlist.txt").write_text("# no fixture skips allowed\n")
        first, second = "backend/tools/first", "backend/tools/second"
        for module in (first, second):
            (root / module).mkdir(parents=True)

        def script(rel, body):
            path = root / rel
            path.write_text("#!/usr/bin/env bash\nset -euo pipefail\n" + body, encoding="utf-8", newline="\n")
            path.chmod(0o755)

        script("bin/go", '''echo "${PWD##*/}: go $*" >> "$CHECK_LOG"
if [[ "$1" = build || "$1" = vet ]] && [ "${PWD##*/}" = first ] && [ "$1" = "${FAIL_CHECK:-}" ]; then exit 7; fi
if [ "$1" = test ]; then
  if [ "${FAIL_CHECK:-}" = skip ] && [ "${PWD##*/}" = first ]; then
    echo '{"Action":"skip","Package":"fixture/first","Test":"TestUnexpectedSkip"}'
  fi
  echo '{"Action":"pass","Package":"fixture/pkg"}'
  if [ "${FAIL_CHECK:-}" = test ] && [ "${PWD##*/}" = first ]; then exit 9; fi
elif [ "$1" = list ]; then
  echo '{"ImportPath":"fixture/selected"}'
fi
''')
        script("bin/gofmt", '''echo "${PWD##*/}: gofmt $*" >> "$CHECK_LOG"
if [ "${FAIL_CHECK:-}" = fmt ] && [ "${PWD##*/}" = first ]; then echo broken.go; fi
''')
        for name in ("go-mod-download.sh", "govulncheck.sh", "check-go-work-sum.sh", "check-go-mod-tidy.sh"):
            script("hack/" + name, '''echo "''' + name + ''' $*" >> "$CHECK_LOG"
if [ "${FAIL_CHECK:-}" = tidy ] && [ "''' + name + '''" = check-go-mod-tidy.sh ] && [[ "$*" = *first* ]]; then exit 2; fi
''')
        script("hack/go-leg.sh", '''echo "go-leg.sh $1 pkgs=$LEG_PKGS shard=$LEG_SHARD exclude=$LEG_EXCLUDE" >> "$CHECK_LOG"
printf '%s\\n' "${LEG_PKGS:-./...}" > "$2"
''')
        script("hack/go-race.sh", '''echo "go-race.sh $1 scope=$DC_RACE_SCOPE $*" >> "$CHECK_LOG"
if [ "${FAIL_CHECK:-}" = verdict ] && [[ "$1" = *first ]]; then exit 0; fi
case "$DC_RACE_SCOPE" in
 all) echo "race: COVERED $1 -- fixture" ;;
 changed) echo "race: PARTIAL $1 -- fixture" ;;
 none) echo "race: SKIPPED $1 -- fixture" ;;
esac
''')
        for path in (root / "hack").glob("*.sh"):
            path.chmod(0o755)
        log, summary = root / "checks.log", root / "summary.md"
        timings = root / "temp/go-timings.jsonl"
        base = dict(os.environ, GITHUB_WORKSPACE=root.as_posix(), RUNNER_TEMP=(root / "temp").as_posix(),
                    CHECK_LOG=log.as_posix(), GITHUB_STEP_SUMMARY=summary.as_posix(),
                    GITHUB_RUN_ID="123", GITHUB_RUN_ATTEMPT="1", GO_TIMING_LAYOUT="batch-01",
                    GO_TIMING_LEG="", GO_TIMING_CACHE="partial",
                    GITHUB_EVENT_NAME="push", PYTHON=Path(sys.executable).as_posix())
        base["PATH"] = os.pathsep.join((str(root / "bin"), str(Path(bash).parent), os.environ["PATH"]))
        legs = [dict(module=m, static=True, pkgs="", exclude="", shard="", race_scope="all", race_pkgs="",
                     claims_fixture=False) for m in (first, second)]

        def run(failure="", entries=None, event="push"):
            log.write_text("")
            summary.write_text("")
            timings.write_text("")
            env = dict(base, FAIL_CHECK=failure, BATCH_ENTRIES=json.dumps(legs if entries is None else entries),
                       GITHUB_EVENT_NAME=event)
            proc = subprocess.run([bash, (root / "hack/go-ci-batch.sh").as_posix()], env=env,
                                  text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            return proc, log.read_text(), summary.read_text()

        proc, calls, report = run(event="schedule")
        assert proc.returncode == 0, proc.stdout
        records = [json.loads(line) for line in timings.read_text().splitlines()]
        assert [(r["module"], r["phase"]) for r in records] == [
            (m, phase) for m in (first, second) for phase in ("setup", "build", "vet", "test", "race")], records
        for r in records:
            assert r["seconds"] > 0 and r["event"] == "schedule" and r["run_id"] == "123", r
            assert r["layout"] == "batch-01" and r["cache"] == "partial" and r["leg"] == "", r
            assert r["runner"] == "go" and r["race_scope"] == "all", r
        test_regenerate(root, [row for row in records if row["phase"] != "setup"])
        test_pr_receipts(root, records)
        for module in (first, second):
            short = module.rsplit("/", 1)[-1]
            for command in ("gofmt -l .", "go build ./...", "go vet ./...", "go vet -tags integration interop claimsfixture ./...",
                            "go test -json -count=1 -timeout 20m ./..."):
                assert short + ": " + command in calls, calls
            for helper in ("go-mod-download.sh " + module, "govulncheck.sh --ci " + module,
                           "check-go-work-sum.sh --module " + module, "check-go-mod-tidy.sh --module " + module,
                           "go-race.sh " + module + " scope=all"):
                assert helper in calls, calls
            assert "**%s**: PASS" % module in report, report
        print("ok: executor runs every small-module check with original test flags and module working directories")
        for failure, label in (("build", "go build"), ("vet", "go vet"), ("fmt", "gofmt"), ("test", "go test / silent-skip gate"),
                               ("skip", "go test / silent-skip gate"), ("tidy", "tidy"), ("verdict", "race detector")):
            proc, calls, report = run(failure)
            assert proc.returncode != 0, proc.stdout
            assert "::error::%s: %s failed" % (first, label) in proc.stdout, proc.stdout
            assert "**%s**: FAIL" % first in report and "**%s**: PASS" % second in report, report
            assert "check-go-mod-tidy.sh --module " + first in calls, calls
            phase = {"build": "build", "vet": "vet", "test": "test", "skip": "test", "verdict": "race"}.get(failure)
            if phase:
                assert all((r["module"], r["phase"]) != (first, phase)
                           for r in map(json.loads, timings.read_text().splitlines()))
            print("ok: planted %s failure is red, names its module in log/summary, runs tidy and later members" % failure)
        queue = [dict(g, race_scope="none") for g in legs]
        proc, calls, _ = run(entries=queue, event="merge_group")
        assert proc.returncode == 0 and calls.count("scope=none") == len(queue), proc.stdout
        assert calls.count("go test -json -count=1") == len(queue), calls
        for event in ("schedule", "workflow_dispatch", "push"):
            proc, _, _ = run(entries=[legs[0], queue[1]], event=event)
            assert proc.returncode != 0 and second in proc.stdout, (event, proc.stdout)
        print("ok: queue batch skips race only; a skipped member turns every full-race event red")
        # A marked leg runs the claims fixture tests even when its race is skipped. The queue does not.
        for event, marked, runs in (("pull_request", True, 1), ("pull_request", False, 0), ("merge_group", True, 0)):
            proc, calls, _ = run(entries=[dict(legs[0], race_scope="none", claims_fixture=marked)], event=event)
            assert proc.returncode == 0 and calls.count("--claims-fixture " + first) == runs, (event, marked, proc.stdout, calls)
        proc, _, _ = run(entries=[dict(legs[0], claims_fixture=None)], event="pull_request")
        assert proc.returncode != 0 and "CLAIMS_FIXTURE is" in proc.stdout, proc.stdout
        print("ok: a marked leg runs the claims fixture tests whatever its race scope")
        reader = dict(legs[0], leg="readers", static=False, pkgs="./reader/", race_scope="changed", race_pkgs="./reader/")
        proc, calls, report = run(entries=[reader], event="pull_request")
        assert proc.returncode == 0 and "go test -json -count=1 -timeout 20m ./reader/" in calls, proc.stdout
        assert "scope=changed" in calls and "go build" not in calls and "tidy.sh" not in calls, calls
        assert second not in calls, calls
        reader_timings = [json.loads(line) for line in timings.read_text().splitlines()]
        assert [r["phase"] for r in reader_timings] == ["setup", "test", "race"], reader_timings
        assert all(r["leg"] == "readers" and r["race_scope"] == "changed" for r in reader_timings), reader_timings
        print("ok: reader-only batch preserves selected packages, static=false and narrowed PR race scope")
        proc, _, _ = run(entries=[reader])
        assert proc.returncode != 0, proc.stdout
        print("ok: narrowed race verdict on push is refused")
        proc, calls, report = run(entries=[])
        assert proc.returncode != 0 and not calls and not report and "empty batch" in proc.stdout, proc.stdout
        print("ok: empty dispatched batch refused")
        # A successful producer that silently drops the last record must still turn the job red.
        script("bin/jq", '''if [[ "$1" == -c ]]; then
  jq_real -c '.[0]'
else
  jq_real "$@"
fi
'''.replace("jq_real", '"' + Path(shutil.which("jq")).as_posix() + '"'))
        proc, calls, report = run()
        assert proc.returncode != 0 and "processed 1 of 2" in proc.stdout, proc.stdout
        assert first in report and second not in report, report
        print("ok: truncated dispatch refused after one of two entries")
        # Exercise the real bootstrap leg, with an isolated pair, a new test,
        # stale historical input and a different listing order on each leg.
        (root / "bin/jq").unlink()
        (root / "backend/cli").mkdir()
        shutil.copyfile(HACK / "go-leg.sh", root / "hack/go-leg.sh")
        script("bin/go", '''[[ "$1 $2" == "test -list" ]]
printf '%s\\n' $LISTING
printf 'ok\\texample/bootstrap\\t0.1s\\n'
''')
        weights = root / "hack/ci-bootstrap-ms.json"
        weights.write_text(json.dumps({**dict(zip(("TestA", "TestB", "TestC", "TestD", "TestE"), (90, 80, 70, 60, 50))),
                                      **{f"TestOld{i}": 1 for i in range(6)}}))
        inventory = ["TestA", "TestB", "TestC", "TestD", "TestE", "TestNew", "TestSolo", "TestOther"]
        args = root / "temp/args"
        env = dict(base, LEG_PKGS="./bootstrap/", LEG_SKIP_TESTS="TestSolo TestOther",
                   GO_TIMING_LEG="bootstrap 6/6", DC_RACE_SCOPE="all", CLAIMS_FIXTURE="false", GITHUB_EVENT_NAME="workflow_dispatch")
        shards = []
        for i in range(6):
            env.update(LEG_SHARD=f"{i+1}/6", LISTING=" ".join(inventory[i:] + inventory[:i]))
            subprocess.run([bash, "hack/go-leg.sh", "backend/cli", args.as_posix()], cwd=root, env=env, check=True)
            shards.append(args.with_suffix(".expected").read_text().splitlines()[1:])
        assert shards == [[name] for name in inventory[:6]], shards

        def complete(parts):
            return sorted(sum(parts, []) + env["LEG_SKIP_TESTS"].split()) == sorted(inventory)

        assert complete(shards)
        for broken in (shards[:-1], shards + [["TestNew"]], shards + [["TestSolo"]]):
            assert not complete(broken)
        print("ok: weighted shards retain every test exactly once")

        # Same pass stream in both phases. Dropping the race events still
        # leaves a passing package and COVERED verdict, but must fail.
        stream = ('{"Action":"run","Package":"example/bootstrap","Test":"TestNew"}\n'
                  '{"Action":"pass","Package":"example/bootstrap","Test":"TestNew","Elapsed":0.125}\n'
                  '{"Action":"pass","Package":"example/bootstrap","Elapsed":0.2}\n')
        (root / "temp/go-test.json").write_text(stream, newline="\n")
        script("hack/go-race.sh", '''[[ "$2" == -json ]]
echo "race: COVERED $1 -- fixture"
if [[ "$LINES_TO_KEEP" == duplicate ]]; then
  head -n 2 "$RUNNER_TEMP/go-test.json"
  LINES_TO_KEEP=3
fi
tail -n "$LINES_TO_KEEP" "$RUNNER_TEMP/go-test.json"
''')
        for event, runner in (("workflow_dispatch", "go"), ("pull_request", "race")):
            for keep in ("3", "1", "duplicate"):
                timings.write_text("")
                proc = subprocess.run([bash, "hack/go-ci-race.sh", "backend/cli", args.as_posix(), base["RUNNER_TEMP"]],
                                      cwd=root, env=dict(env, LINES_TO_KEEP=keep, GITHUB_EVENT_NAME=event,
                                                         GO_TIMING_RUNNER=runner), text=True,
                                      stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
                if keep == "3":
                    assert proc.returncode == 0, proc.stdout
                    row = json.loads(timings.read_text())
                    assert row["runner"] == runner and row["race_verdict"] == "COVERED", row
                    assert row.get("bootstrap_ms") == ({"TestNew": 250} if runner == "go" else None), row
                else:
                    assert proc.returncode != 0 and "TestNew" in proc.stdout and not timings.read_text(), proc.stdout
                    print(f"ok: {event} refuses {'omitted' if keep == '1' else 'duplicated'} race test")
    print("go-ci-batch executor self-test passed")


if __name__ == "__main__":
    main()
