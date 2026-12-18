# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Validate staged release outputs before replacing any baseline."""
import json
import re
import shutil
import subprocess
import sys
from pathlib import Path

CLI = Path("backend/cli/bootstrap")
MSG = Path("backend/core/messaging")
MIG = Path("backend/tools/migrationdiff")
SDL = Path("backend/core/graphql/testdata/previous-release")
FLEET = Path("hack/fixtures/fleet-release-state")


def git(*args):
    return subprocess.check_output(["git", *args], text=True).splitlines()


def require(condition, message):
    if not condition:
        sys.exit(message)


def writer_changes(commit):
    # Use each writer's citation even after the generated baselines have moved.
    tests = sorted(MIG.glob("prev_release_*_test.go"))
    tests += sorted(Path("backend/services").glob("*/processor/prev_release_*_test.go"))
    compared = {}
    changes = []
    for test in tests:
        if test.name in {"prev_release_columns_test.go", "prev_release_coverage_test.go"}:
            continue
        source = test.read_text(encoding="utf-8")
        origin = re.search(r"// Source commit: ([0-9a-f]{40})\b", source)
        # Earlier citations pin historical controls that do not roll forward.
        if origin:
            source = source[origin.end():]
        paths = set(re.findall(r"\bbackend/[\w./-]+\.go\b", source))
        require(origin and paths, f"{test}: missing frozen source citations")
        old = origin[1]
        if old not in compared:
            compared[old] = (set(git("ls-tree", "-r", "--name-only", old, "backend")),
                             set(git("diff", "--no-renames", "--name-only", old, commit, "--", "backend")))
        files, changed = compared[old]
        # Some citations use sibling filenames (api_policies.go, LPWAN producers).
        parents = {p.rsplit("/", 1)[0] for p in paths}
        for name in set(re.findall(r"(?<![/\w])([\w-]+\.go)\b", source)):
            matches = files.intersection(f"{d}/{name}" for d in parents)
            require(len(matches) == 1, f"{test}: cannot resolve {name} at {old}")
            paths.update(matches)
        require(paths <= files, f"{test}: missing cited sources at {old}: {sorted(paths-files)}")
        changes.extend((test, path) for path in sorted(paths & changed))
    require(compared, "no frozen writer citations found")
    return changes


def replace_dir(source, dest):
    if dest.exists():
        shutil.rmtree(dest)
    shutil.copytree(source, dest)


def refresh(tmp, commit, version):
    src = tmp / "source"
    snapshots = [(tmp / "instance.json", CLI, "instance_config_keys"),
                 (tmp / "areas.json", CLI, "area_config_keys"),
                 (tmp / "streams.json", MSG, "streams")]
    for path, _, _ in snapshots:
        require(path.is_file() and path.stat().st_size, f"generator produced no {path.name}")
    instance, area_output, streams = (json.loads(p.read_bytes()) for p, _, _ in snapshots)
    require(instance.get("tree", {}).get("fields"), "instance generator produced no root fields")
    areas = area_output.get("areas", {})
    expected = {p.parent.name for p in (src / "backend/services").glob("*/go.mod")}
    require(expected and set(areas) == expected,
            f"config area inventory differs: {sorted(expected.symmetric_difference(areas))}")
    for area, snapshot in areas.items():
        require(snapshot.get("tree", {}).get("fields"), f"empty config tree for {area}")
    require(isinstance(streams, dict) and streams, "stream generator produced no streams")

    goldens = src / MIG / "golden"
    sql = {p.stem for p in goldens.glob("*.sql")}
    chains = {line.split("\t")[1] for line in (tmp / "chains").read_text().splitlines()
              if line.startswith("chain\t")}
    require(chains and chains == sql, f"migration area inventory differs: {sorted(chains ^ sql)}")
    for name in sql:
        require((goldens / (name + ".sql")).stat().st_size, f"empty golden for {name}")
    sdl = tmp / "sdl"
    require(any(sdl.glob("*/*.graphql")) and (sdl / "RELEASE").read_text().strip() == version,
            "SDL generator did not produce the requested release")

    area_test = CLI / "area_config_v130_compat_test.go"
    old, = re.findall(r'^const areaConfigSnapshotTag = "(v\d+\.\d+\.\d+)"$',
                      area_test.read_text(encoding="utf-8"), re.M)
    changes = writer_changes(commit)
    edits = {}
    for path, anchor in [(area_test, f'const instanceConfigSnapshotTag = "{old}"'),
                         (CLI / "instance_config_v130_compat_test.go", f"instance_config_keys_{old}.json"),
                         (MSG / "stream_shape_v130_compat_test.go", f"streams_{old}.json"),
                         (MIG / "prev_release_columns_test.go", f'const prevRelease = "{old}"'),
                         (MIG / "fleet_test.go", f'const prevReleaseTag = "{old}"')]:
        text = path.read_text(encoding="utf-8")
        require(anchor in text, f"{path} does not reference {anchor}")
        edits[path] = re.sub(re.escape(old) + r"(?!\d)", version, text)

    coverage = MIG / "prev_release_coverage_test.go"
    text = coverage.read_text(encoding="utf-8")

    def retire(match):
        body = "".join(line for line in match[1].splitlines(True)
                       if not any(line.lstrip().startswith(f'"{area}":') for area in sql))
        return "var areasNewSincePrevRelease = map[string]string{" + (body if body.strip() else "") + "}"

    edits[coverage], count = re.subn(r"var areasNewSincePrevRelease = map\[string\]string\{([^}]*)\}",
                                     retire, text, count=1)
    require(count, f"{coverage}: cannot find area allowances")
    fixtures = MIG / "testdata/prev-release"
    require((fixtures / old).is_dir(), f"missing previous schema directory for {old}")
    for _, package, stem in snapshots:
        require((package / "testdata" / f"{stem}_{old}.json").is_file(), f"missing {stem}_{old}.json")

    for path, text in edits.items():
        path.write_bytes(text.encode())
    for generated, package, stem in snapshots:
        dest = package / "testdata"
        shutil.copyfile(generated, dest / f"{stem}_{version}.json")
        if old != version:
            (dest / f"{stem}_{old}.json").unlink()
    replace_dir(goldens, fixtures / version)
    if old != version:
        shutil.rmtree(fixtures / old)
    replace_dir(sdl, SDL)
    if (tmp / "fleet").exists():
        replace_dir(tmp / "fleet", FLEET / version)
        for path in FLEET.glob("v*"):
            if path.name != version and re.fullmatch(r"v\d+\.\d+\.\d+", path.name):
                shutil.rmtree(path)
    for test, path in changes:
        print(f"Review {test.as_posix()}: {path}")
    return 3 if changes else 0


if __name__ == "__main__":
    sys.exit(refresh(Path(sys.argv[1]), *sys.argv[2:]))
