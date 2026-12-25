# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Compare the sender's PUBACK ledger to grouped TimescaleDB rows."""

import argparse
from contextlib import redirect_stdout
import io
from pathlib import Path
import re
from tempfile import TemporaryDirectory


WINDOWS = ("before", "during", "after")
ID = re.compile(r"[A-Za-z0-9_-]+")
POSITIVE = re.compile(r"[1-9][0-9]{0,18}")


def read_evidence(path, ledger=False, allow_empty=False):
    records = {}
    with path.open(encoding="ascii") as evidence:
        for line_no, line in enumerate(evidence, 1):
            fields = line.rstrip("\n").split("\t")
            if (len(fields) != (3 if ledger else 2)
                    or not ID.fullmatch(fields[0]) or not POSITIVE.fullmatch(fields[-1])
                    or (ledger and fields[1] not in (*WINDOWS, "boundary"))):
                raise ValueError(f"{path}:{line_no}: invalid evidence row")
            key = fields[0]
            if key in records:
                raise ValueError(f"{path}:{line_no}: repeated ID {key}")
            records[key] = fields[1] if ledger else int(fields[1])
    if not records and not allow_empty:
        raise ValueError(f"{path}: empty")
    return records


def judge(directory, stored_path):
    evidence = {}
    for name, path, ledger in (
        ("acked", directory / "acked.tsv", True),
        ("unacked", directory / "unacked.tsv", True),
        ("stored", stored_path, False),
    ):
        try:
            evidence[name] = read_evidence(path, ledger, allow_empty=(name == "unacked"))
        except (OSError, ValueError) as exc:
            print(f"RED {name}-evidence: {exc}")
    if len(evidence) != 3:
        return 1

    acked, unacked, stored = (evidence[k] for k in ("acked", "unacked", "stored"))
    overlap = acked.keys() & unacked.keys()
    if overlap:
        print("RED acked-evidence: also in unacked ledger: " + " ".join(sorted(overlap)))
        return 1
    print(f"INFO unacknowledged: {len(unacked)}")
    for key, window in sorted(unacked.items()):
        print(f"INFO unacknowledged {key}: window={window} stored={stored.get(key, 0)}")

    missing = acked.keys() - stored.keys()
    extra = stored.keys() - acked.keys() - unacked.keys()
    duplicate = {f"{key}={stored[key]}" for key in stored.keys() - unacked.keys() if stored[key] > 1}
    checks = {
        "ack-windows": [window for window in WINDOWS if window not in acked.values()],
        "missing": sorted(missing),
        "duplicate": sorted(duplicate),
        "extra": sorted(extra),
    }
    for check, defects in checks.items():
        if defects:
            print(f"RED {check}: " + " ".join(defects))
        else:
            print(f"GREEN {check}")
    return int(any(checks.values()))


def selftest():
    good_acks = ("pause-001\tbefore\t1760000000000\n"
                 "pause-002\tduring\t1760000001000\n"
                 "pause-003\tafter\t1760000002000\n")
    good_rows = "pause-001\t1\npause-002\t1\npause-003\t1\npause-004\t2\n"
    cases = (
        ("good", good_acks, good_rows, None),
        ("lost after PUBACK", good_acks, good_rows.replace("pause-002\t1\n", ""), "missing: pause-002"),
        ("duplicate", good_acks, good_rows.replace("pause-002\t1", "pause-002\t2"), "duplicate: pause-002=2"),
        ("extra", good_acks, good_rows + "pause-999\t1\n", "extra: pause-999"),
        ("no traffic during", good_acks.replace("\tduring\t", "\tboundary\t"), good_rows, "ack-windows: during"),
        ("empty ACK file", "", good_rows, "acked-evidence:"),
        ("empty rows file", good_acks, "", "stored-evidence:"),
        ("unreadable rows", good_acks, None, "stored-evidence:"),
        ("invalid count", good_acks, good_rows.replace("pause-002\t1", "pause-002\t-1"), "stored-evidence:"),
    )
    with TemporaryDirectory() as tmp:
        directory = Path(tmp)
        ack_path = directory / "acked.tsv"
        (directory / "unacked.tsv").write_text(
            "pause-004\tduring\t1760000003000\npause-005\tduring\t1760000004000\n", encoding="ascii")
        for name, acks, rows, expected in cases:
            ack_path.write_text(acks, encoding="ascii")
            # One file per case so the unreadable case has no pre-existing rows.
            path = directory / f"{name}.tsv"
            if rows is not None:
                path.write_text(rows, encoding="ascii")
            out = io.StringIO()
            with redirect_stdout(out):
                status = judge(directory, path)
            report = out.getvalue()
            reds = [line.removeprefix("RED ") for line in report.splitlines() if line.startswith("RED ")]
            caught = (status == 1 and len(reds) == 1 and
                      (reds[0].startswith(expected + " ") if expected and expected.endswith(":") else reds[0] == expected))
            passed = (status == 0 and not reds and "INFO unacknowledged pause-004: window=during stored=2" in report
                      and "INFO unacknowledged pause-005: window=during stored=0" in report)
            if not (passed if expected is None else caught):
                raise AssertionError(f"{name}: unexpected verdict\n{report}")
            print(f"{name}: {'GREEN' if passed else 'caught by RED ' + reds[0]}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    commands = parser.add_subparsers(dest="command", required=True)
    commands.add_parser("selftest")
    args = commands.add_parser("judge")
    args.add_argument("evidence", type=Path)
    args.add_argument("stored", type=Path)
    options = parser.parse_args()
    if options.command == "selftest":
        selftest()
        return 0
    return judge(options.evidence, options.stored)


if __name__ == "__main__":
    raise SystemExit(main())
