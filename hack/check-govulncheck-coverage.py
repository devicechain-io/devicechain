#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Check the scan list against standalone Go builds in release.yml.

Recognize GOWORK on the release ko/go build steps and the GoReleaser action
or its module config. For Docker, follow pushed build-push-action Dockerfiles
that run go build with an explicit GOWORK=off (ENV or a build command).
"""

import json
import os
from pathlib import Path
import re
import sys

import yaml

ROOT = Path(__file__).resolve().parent.parent
SCAN_LIST = "hack/govulncheck-standalone.txt"
MATRIX_OFF = re.compile(r"\$\{\{\s*matrix\.module == '([^']+)' && 'off' \|\| ''\s*\}\}")
GO_BUILD = re.compile(r"\bgo\s+build\b")
DOCKER_OFF = re.compile(r'''\bGOWORK(?:\s*=\s*|\s+)["']?off["']?(?=\s|$)''')
RUN_OFF = re.compile(r'''\bGOWORK=["']?off["']?(?=[\s;]|$)''')


def read_yaml(path):
    # Preserve unquoted `off`, which YAML 1.1 interprets as a boolean.
    return yaml.load(path.read_text(encoding="utf-8"), Loader=yaml.BaseLoader)


def standalone_env(value, workdir):
    if not value:
        return set()
    if value == "off" and workdir and "${{" not in workdir:
        return {Path(workdir).as_posix()}
    match = MATRIX_OFF.fullmatch(str(value))
    if match and workdir == "${{ matrix.module }}":
        return {match[1]}
    raise ValueError(f"unsupported release GOWORK setting {value!r} in {workdir!r}")


def docker_module(file):
    path = ROOT / file
    commands = "\n".join(line for line in path.read_text(encoding="utf-8").splitlines()
                         if not line.lstrip().startswith("#"))
    if GO_BUILD.search(commands) and DOCKER_OFF.search(commands):
        for directory in path.relative_to(ROOT).parents:
            if (ROOT / directory / "go.mod").is_file():
                return {directory.as_posix()}
        raise ValueError(f"standalone release Dockerfile {file} has no owning Go module")
    return set()


def release_modules():
    release = read_yaml(ROOT / ".github/workflows/release.yml")
    modules = set()
    for job in release["jobs"].values():
        job_env = release.get("env", {}) | job.get("env", {})
        for step in job.get("steps", []):
            value = (job_env | step.get("env", {})).get("GOWORK")
            run = step.get("run", "")
            action = step.get("uses", "")
            inputs = step.get("with", {})
            if "hack/ko-build.sh" in run or GO_BUILD.search(run):
                if RUN_OFF.search(run):
                    value = "off"
                modules.update(standalone_env(value, step.get("working-directory")))
            elif action.startswith("goreleaser/goreleaser-action@"):
                workdir = inputs.get("workdir", ".")
                config = read_yaml(ROOT / workdir / ".goreleaser.yaml")
                for build in config["builds"]:
                    env = dict(item.split("=", 1) for item in config.get("env", []) + build.get("env", []))
                    modules.update(standalone_env(env.get("GOWORK", value), workdir))
            elif action.startswith("docker/build-push-action@") and str(inputs.get("push")).lower() == "true":
                modules.update(docker_module(inputs.get("file", "Dockerfile")))
    return modules


def main():
    # Use literal LF-delimited lines, like grep -Fx in the scan wrapper.
    scan_list = [line for line in (ROOT / SCAN_LIST).read_bytes().decode("utf-8").split("\n")
                 if line and not line.lstrip().startswith("#")]
    if len(scan_list) != len(set(scan_list)):
        raise ValueError(f"duplicate module in {SCAN_LIST}")
    scans = set(scan_list)
    builds = release_modules()
    workspace = set(json.loads(os.environ["DISCOVERED_MODULES"]))
    errors = ([f"missing standalone scan: {module}" for module in sorted(builds - scans)]
              + [f"no standalone release build: {module}" for module in sorted(scans - builds)]
              + [f"no workspace Go leg: {module}" for module in sorted(builds - workspace)])
    if errors:
        for error in errors:
            print(f"::error::{SCAN_LIST}: {error}", file=sys.stderr)
        return 1
    print(f"Standalone release scans: {', '.join(sorted(scans)) or '(none)'}")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (KeyError, OSError, ValueError, yaml.YAMLError) as exc:
        sys.exit(f"::error::could not verify standalone govulncheck coverage: {exc}")
