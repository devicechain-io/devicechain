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
    for name in ("ci-go-batch.py", "ci-select.py", "list-workspace-modules.sh"):
        shutil.copyfile(HACK / name, root / "hack" / name)
    first, second = "backend/tools/first", "backend/tools/second"
    (root / "go.work").write_text(f"use ./{first}\nuse ./{second}\n", newline="\n")
    path = root / "timings.jsonl"

    def regenerate(rows, error=None):
        path.write_text("".join(json.dumps(row) + "\n" for row in rows), encoding="utf-8")
        p = subprocess.run([sys.executable, "-I", str(root / "hack/ci-go-batch.py"), "regenerate", str(path)],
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
    regenerate([dict(r, event="pull_request") for r in records], "no full-run")
    regenerate(records[:-1], "missing")
    regenerate([r for r in records if r["module"] == second], "missing")
    regenerate(records + records[:1], "duplicate phase")
    for change, error in ((dict(seconds=-1), "invalid seconds"), (dict(seconds=float("nan")), "invalid seconds"),
                          (dict(run_id=""), "invalid timing metadata"), (dict(leg="readers"), "unknown workspace module"),
                          (dict(cache=""), "invalid timing metadata"), (dict(layout=""), "invalid timing metadata"),
                          (dict(event="unknown"), "unknown event"), (dict(attempt="2"), "mixed events or attempts"),
                          (dict(phase="setup"), "unexpected or duplicate phase")):
        regenerate([dict(records[0], **change)] + records[1:], error)

    # Totals 4..13 and 20 per run. A saver-only push outlier must not move
    # either distribution, dates or slot counts. Round only after summing.
    rows = [dict(r, run_id=str(i), started=f"2026-01-{i:02d}T00:00:00Z",
                 seconds=(i + 3) / 4 if r["module"] == first else 5)
            for i in range(1, 11) for r in records]
    table = regenerate(warm + rows[::-1])
    assert table.keys() == json.loads((HACK / "ci-go-durations.json").read_text()).keys()
    assert table["modules"] == {first: dict(samples=10, median_seconds=9, p90_seconds=13),
                                second: dict(samples=10, median_seconds=20, p90_seconds=20)}, table
    assert table["legs"] == {"go (%s)" % m: row for m, row in table["modules"].items()}
    assert table["push_runs"] == 10 and table["observed_push_go_slots"] == [1], table
    assert table["first_started"] == "2026-01-01T00:00:00Z" and table["last_started"] == "2026-01-10T00:00:00Z"
    print("ok: per-module run totals, median/p90, schema and full-run isolation")


def main():
    bash = os.environ.get("BASH_EXE") or shutil.which("bash")
    with tempfile.TemporaryDirectory(prefix="go-ci-batch-") as tmp:
        root = Path(tmp)
        (root / "hack").mkdir()
        (root / "bin").mkdir()
        (root / "temp").mkdir()
        for name in ("go-ci-batch.sh", "go-ci-test.sh", "go-ci-race.sh", "go-ci-time.sh", "check-no-silent-skips.sh"):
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
        legs = [dict(module=m, static=True, pkgs="", exclude="", shard="", race_scope="all", race_pkgs="")
                for m in (first, second)]

        def run(failure="", entries=None, event="push"):
            log.write_text("")
            summary.write_text("")
            timings.write_text("")
            env = dict(base, FAIL_CHECK=failure, BATCH_ENTRIES=json.dumps(legs if entries is None else entries),
                       GITHUB_EVENT_NAME=event)
            proc = subprocess.run([bash, (root / "hack/go-ci-batch.sh").as_posix()], env=env,
                                  text=True, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            return proc, log.read_text(), summary.read_text()

        proc, calls, report = run(event="merge_group")
        assert proc.returncode == 0, proc.stdout
        records = [json.loads(line) for line in timings.read_text().splitlines()]
        assert [(r["module"], r["phase"]) for r in records] == [
            (m, phase) for m in (first, second) for phase in ("build", "vet", "test", "race")], records
        for r in records:
            assert r["seconds"] > 0 and r["event"] == "merge_group" and r["run_id"] == "123", r
            assert r["layout"] == "batch-01" and r["cache"] == "partial" and r["leg"] == "", r
        test_regenerate(root, records)
        for module in (first, second):
            short = module.rsplit("/", 1)[-1]
            for command in ("gofmt -l .", "go build ./...", "go vet ./...", "go vet -tags integration interop ./...",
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
        reader = dict(legs[0], static=False, pkgs="./reader/", race_scope="changed", race_pkgs="./reader/")
        proc, calls, report = run(entries=[reader], event="pull_request")
        assert proc.returncode == 0 and "go test -json -count=1 -timeout 20m ./reader/" in calls, proc.stdout
        assert "scope=changed" in calls and "go build" not in calls and "tidy.sh" not in calls, calls
        assert second not in calls, calls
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
    print("go-ci-batch executor self-test passed")


if __name__ == "__main__":
    main()
