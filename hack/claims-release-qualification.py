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
import claims_release_install as release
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
    current = session()
    stamp, tag, commit = current.split()
    out = args.out / stamp
    q.check(not out.exists(), "attempt already present")
    observed = {}
    with tempfile.TemporaryDirectory(prefix="claims-release-") as scratch:
        artifacts = release.qualify(tag, commit, args.archive, args.archive_digest, args.bundle, args.refs,
                                    args.apiprobe, Path(scratch) / "private", live.probe(observed))
    observed["seconds"]["cleanup"] = max(1, round(time.monotonic() - observed.pop("finished")))
    doc = dict(observed, session=current, status="passed", cleanup=True, artifacts=artifacts)
    raw = (json.dumps(doc, sort_keys=True, separators=(",", ":")) + "\n").encode()
    receipt = f"{current} {q.PHASE} passed {q.digest(raw)}\n".encode()
    with tempfile.TemporaryDirectory() as staging:
        write_pair(Path(staging), raw, receipt)
        q.verify(Path(staging), current)
    write_pair(out, raw, receipt)
    print("Claims release evidence and receipt written to", out)


def rehearse(args):
    """The live steps on an instance that is already installed. Never a receipt."""
    cluster = release.Cluster(dict(os.environ), args.context, args.instance)
    with tempfile.TemporaryDirectory(prefix="claims-rehearsal-") as scratch:
        state = Path(scratch)
        live.Drill(cluster, state, release.seed_tenants(args.apiprobe, state, cluster)).steps()
    print("REHEARSED: every live step passed. No receipt was written")


def intake():
    current = session()
    root = Path(os.environ["DC_CLAIMS_QUALIFICATION_DIR"])
    q.check(root.is_absolute(), "configure DC_CLAIMS_QUALIFICATION_DIR on the stamped runner")
    source = root / current.split()[0]
    deadline = time.monotonic() + 120 * 60
    while not (source / (q.PHASE + ".receipt")).exists():
        q.check(time.monotonic() < deadline, "missing manual VM receipt")
        time.sleep(10)
    receipt, raw = q.verify(source, current)
    artifacts = json.loads(raw)["artifacts"]
    q.check(artifacts["archive"] == "sha256:" + os.environ["PROVIDER_ARCHIVE_SHA"]
            and artifacts["manifest"] == os.environ["PROVIDER_MANIFEST"], "wrong CLI handoff")
    write_pair(Path(os.environ["RUNNER_TEMP"]) / "rc-receipts", raw, receipt)


def main():
    os.umask(0o077)
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("selftest")
    commands.add_parser("intake")
    commands.add_parser("verify").add_argument("directory", type=Path)
    job = commands.add_parser("run")
    job.add_argument("--archive-digest", required=True)
    for name in ("archive", "bundle", "refs", "apiprobe", "out"):
        job.add_argument("--" + name, required=True, type=lambda s: Path(s).resolve())
    trial = commands.add_parser("rehearse")
    trial.add_argument("--context", required=True)
    trial.add_argument("--instance", required=True)
    trial.add_argument("--apiprobe", required=True, type=lambda s: Path(s).resolve())
    args = parser.parse_args()
    if args.command == "selftest":
        import claims_release_selftest
        claims_release_selftest.run()
    elif args.command == "verify":
        q.verify(args.directory, session())
    elif args.command == "intake":
        intake()
    elif args.command == "rehearse":
        rehearse(args)
    else:
        run(args)


if __name__ == "__main__":
    try:
        main()
    except (ValueError, KeyError, TypeError, OSError, subprocess.SubprocessError) as exc:
        sys.exit(f"claims release qualification failed: {exc}")
