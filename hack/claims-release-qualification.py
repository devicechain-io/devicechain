# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Release handoff. Selftest never writes to the handoff directory."""

import argparse
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import claims_qualification as q
import claims_release_live as live


def session():
    return subprocess.check_output([shutil.which("bash") or "bash", "hack/stamped-candidate.sh", "session"],
                                   text=True).strip()


def write_pair(directory, raw, receipt):
    directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    for suffix, content in ((".json", raw), (".receipt", receipt)):
        with (directory / (q.PHASE + suffix)).open("xb") as stream:
            stream.write(content)


def run(args):
    import claims_release_selftest
    claims_release_selftest.run()
    args.session = session()
    stamp, args.candidate, _ = args.session.split()
    args.skip = []
    q.check(live.bridge.BRIDGE.fullmatch(args.approved_bridge), "invalid approved bridge")
    out = args.out / stamp
    q.check(not out.exists(), "attempt already present")
    runs = []
    for args.bridge in dict.fromkeys(("v1.18.0", args.approved_bridge)):
        args.last = time.monotonic()
        args.doc = dict(session=args.session, controls={}, seconds={})
        with tempfile.TemporaryDirectory(prefix="claims-release-") as scratch:
            args.evidence = Path(scratch) / "private"
            live.bridge.qualification(args, live.probe)
            live.tick(args, "cleanup")
            verdict = json.loads((args.evidence / "verdict.json").read_bytes())
            q.check(verdict["status"] == "passed" and verdict["stages"]["cleanup"] == "passed", "incomplete")
            args.doc.update(status="passed", cleanup=True)
            runs.append(args.doc)
    doc = dict(session=args.session, approved=args.approved_bridge, runs=runs)
    raw = (json.dumps(doc, sort_keys=True, separators=(",", ":")) + "\n").encode()
    receipt = f"{args.session} {q.PHASE} passed {q.digest(raw)}\n".encode()
    with tempfile.TemporaryDirectory() as staging:
        write_pair(Path(staging), raw, receipt)
        q.verify(Path(staging), args.session)
    write_pair(out, raw, receipt)
    print("Claims release evidence and receipt written to", out)


def intake():
    current = session()
    root = Path(os.environ["DC_CLAIMS_QUALIFICATION_DIR"])
    q.check(root.is_absolute(), "configure DC_CLAIMS_QUALIFICATION_DIR on the stamped runner")
    source = root / current.split()[0]
    minutes = 120 if os.environ["DC_BASELINE_TAG"] == "v1.18.0" else 240
    deadline = time.monotonic() + minutes * 60
    while not (source / (q.PHASE + ".receipt")).exists():
        q.check(time.monotonic() < deadline, "missing manual VM receipt")
        time.sleep(10)
    receipt, raw = q.verify(source, current)
    doc = json.loads(raw)
    q.check(doc["approved"] == os.environ["DC_BASELINE_TAG"]
            and doc["runs"][-1]["artifacts"]["old"]["commit"] == os.environ["BRIDGE_COMMIT"],
            "wrong approved bridge")
    for row in doc["runs"]:
        q.check(row["artifacts"]["rc"]["archive"] == "sha256:" + os.environ["PROVIDER_ARCHIVE_SHA"]
                and row["artifacts"]["rc"]["manifest"] == os.environ["PROVIDER_MANIFEST"], "wrong CLI handoff")
    write_pair(Path(os.environ["RUNNER_TEMP"]) / "rc-receipts", raw, receipt)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("selftest")
    commands.add_parser("intake")
    commands.add_parser("verify").add_argument("directory", type=Path)
    job = commands.add_parser("run")
    job.add_argument("--approved-bridge", default="v1.18.0")
    job.add_argument("--archive-digest", required=True)
    for name in ("archive", "bundle", "refs", "driver", "apiprobe", "out"):
        job.add_argument("--" + name, required=True, type=lambda s: Path(s).resolve())
    args = parser.parse_args()
    if args.command == "selftest":
        import claims_release_selftest
        claims_release_selftest.run()
    elif args.command == "verify":
        q.verify(args.directory, session())
    elif args.command == "intake":
        intake()
    else:
        run(args)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError) as exc:
        sys.exit(f"claims release qualification failed: {exc}")
