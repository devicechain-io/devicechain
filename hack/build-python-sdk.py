#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Build the Python device SDK exactly as it is published, and check it. Publishes nothing.

    python3 hack/build-python-sdk.py --tag vX.Y.Z[-rc.N] --out DIR
    python3 hack/build-python-sdk.py --self-test

ci.yml (every pull request) and release.yml (the pypi job) both run this, after installing
sdks/python/requirements-build.txt, so a packaging defect fails before a tag. The version is
taken from the tag: the committed one is a placeholder.
"""

import argparse
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import zipfile

ROOT = Path(__file__).resolve().parents[1]
SDK = ROOT / "sdks" / "python"
NAME = "devicechain_device"
PLACEHOLDER = 'version = "0.0.0.dev0"'
TAG_RE = re.compile(r"v((?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*))(?:-(alpha|beta|rc)\.(0|[1-9]\d*))?")
PRE = {"alpha": "a", "beta": "b", "rc": "rc"}
IMPORT_CHECK = """
from importlib.metadata import version
from importlib.resources import files
from devicechain import DeviceClient, Outcome
assert version("devicechain-device") == {version!r}, version("devicechain-device")
assert files("devicechain").joinpath("py.typed").is_file()
DeviceClient("broker.invalid", "inst", "acme", "d1", access_token="test",
             on_command=lambda command: Outcome(False)).close()
"""


def pep440(tag):
    """The PyPI version of a release tag. pip installs a prerelease only when asked to."""
    match = TAG_RE.fullmatch(tag)
    if not match:
        raise ValueError(f"tag {tag!r} has no PyPI version: expected vX.Y.Z, optionally "
                         "-alpha.N, -beta.N or -rc.N")
    release, kind, number = match.groups()
    return release + (PRE[kind] + number if kind else "")


def run(*argv, **kw):
    print("+", " ".join(str(a) for a in argv), flush=True)
    subprocess.run(argv, check=True, **kw)


def build(tag, out):
    version = pep440(tag)
    out = Path(out).resolve()
    if out.exists() and any(out.iterdir()):
        raise SystemExit(f"{out} is not empty; everything in it would be published")
    out.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as temp:
        temp = Path(temp)
        source = temp / "source"
        # A copy, so that stamping never dirties the checkout.
        shutil.copytree(SDK, source, ignore=shutil.ignore_patterns("__pycache__", "*.egg-info", "build", "dist"))
        for name in ("LICENSE", "NOTICE"):
            shutil.copyfile(ROOT / name, source / name)
        project = (source / "pyproject.toml").read_text(encoding="utf-8")
        if project.count(PLACEHOLDER) != 1:
            raise SystemExit(f"pyproject.toml must hold {PLACEHOLDER} exactly once")
        (source / "pyproject.toml").write_text(project.replace(PLACEHOLDER, f'version = "{version}"'),
                                               encoding="utf-8")
        # Builds the sdist, then the wheel from the sdist, so the sdist is proven to build.
        run(sys.executable, "-m", "build", "--no-isolation", "--outdir", out, source)
        wheel = out / f"{NAME}-{version}-py3-none-any.whl"
        expected = {wheel.name, f"{NAME}-{version}.tar.gz"}
        built = {path.name for path in out.iterdir()}
        if built != expected:
            raise SystemExit(f"built {sorted(built)}, expected {sorted(expected)}")
        with zipfile.ZipFile(wheel) as archive:
            names = archive.namelist()
        for name in ("LICENSE", "NOTICE"):
            if not any(entry.endswith("/licenses/" + name) for entry in names):
                raise SystemExit(f"the wheel carries no {name}")
        run(sys.executable, "-m", "twine", "check", "--strict", *sorted(out.iterdir()))

        venv = temp / "venv"
        run(sys.executable, "-m", "venv", venv)
        python = venv / ("Scripts/python.exe" if os.name == "nt" else "bin/python")
        run(python, "-m", "pip", "install", "--require-hashes", "-r", SDK / "requirements-ci.txt")
        run(python, "-m", "pip", "install", "--no-deps", wheel)
        run(python, "-m", "pip", "check")
        # -I and another directory: import what was installed, never the source tree.
        run(python, "-I", "-c", IMPORT_CHECK.format(version=version), cwd=temp)
    print(f"built and checked {version}: {', '.join(sorted(expected))}")
    if os.environ.get("GITHUB_OUTPUT"):
        with open(os.environ["GITHUB_OUTPUT"], "a", encoding="utf-8") as output:
            output.write(f"version={version}\n")


def self_test():
    for tag, version in (("v2.3.0", "2.3.0"), ("v2.3.0-rc.1", "2.3.0rc1"), ("v2.3.0-rc.10", "2.3.0rc10"),
                         ("v10.0.4-beta.2", "10.0.4b2"), ("v3.0.0-alpha.0", "3.0.0a0")):
        assert pep440(tag) == version, (tag, pep440(tag))
    for tag in ("2.3.0", "v2.3", "v02.3.0", "v2.3.0-rc", "v2.3.0-rc.01", "v2.3.0-smoke.1",
                "v2.3.0+build.1", "v2.3.0-rc.1.fix"):
        try:
            pep440(tag)
        except ValueError:
            continue
        raise AssertionError(f"{tag} was given a version")
    assert (SDK / "pyproject.toml").read_text(encoding="utf-8").count(PLACEHOLDER) == 1
    print("python SDK version mapping: ok")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--tag")
    parser.add_argument("--out")
    parser.add_argument("--self-test", action="store_true")
    args = parser.parse_args()
    if args.self_test:
        self_test()
    elif args.tag and args.out:
        build(args.tag, args.out)
    else:
        parser.error("give --tag and --out, or --self-test")


if __name__ == "__main__":
    main()
