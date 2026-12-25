#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Exercise release coverage and both scan modes without Go or the advisory DB."""

import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import unittest

HACK = Path(__file__).resolve().parent
BROKER = "backend/broker/fixture"
SERVICE = "backend/services/fixture"
CLI = "backend/cli"


class StandaloneScanTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="govulncheck-")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        for module in (BROKER, SERVICE, CLI):
            self.write(f"{module}/go.mod", f"module fixture/{module}\n")
        self.write("hack/govulncheck-standalone.txt", f"# release modules\n{BROKER}\n")
        self.write(".github/workflows/release.yml", '''
jobs:
  images:
    steps:
      - working-directory: ${{ matrix.module }}
        env:
          GOWORK: ${{ matrix.module == 'backend/broker/fixture' && 'off' || '' }}
        run: hack/ko-build.sh ./
  cli:
    steps:
      - uses: goreleaser/goreleaser-action@fixture
        with:
          args: release
          workdir: backend/cli
''')
        self.write(f"{CLI}/.goreleaser.yaml", "builds:\n  - env: [CGO_ENABLED=0]\n")
        self.env = dict(os.environ, DISCOVERED_MODULES=json.dumps([BROKER, SERVICE, CLI]))
        self.env.pop("ALLOWLIST", None)
        self.env.pop("GOVULNCHECK_JSON_DIR", None)
        self.env.pop("GOVULNCHECK_BIN", None)
        self.env.pop("GOBIN", None)

    def write(self, path, content, executable=False):
        path = self.root / path
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8", newline="\n")
        if executable:
            path.chmod(0o755)

    def run_command(self, *args, **env):
        return subprocess.run(args, cwd=self.root, env=dict(self.env, **env),
                              stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                              text=True, encoding="utf-8")

    def coverage(self):
        guard = self.root / "hack/check-govulncheck-coverage.py"
        shutil.copyfile(HACK / guard.name, guard)
        return self.run_command(sys.executable, str(guard))

    def test_release_build_must_be_scanned(self):
        good = self.coverage()
        self.assertEqual(good.returncode, 0, good.stdout)
        self.write("hack/govulncheck-standalone.txt", f"{SERVICE}\n")
        missing = self.coverage()
        self.assertNotEqual(missing.returncode, 0, missing.stdout)
        self.assertIn(f"missing standalone scan: {BROKER}", missing.stdout)
        self.write("hack/govulncheck-standalone.txt", f"{BROKER} \n")
        whitespace = self.coverage()
        self.assertNotEqual(whitespace.returncode, 0, whitespace.stdout)
        self.assertIn(f"missing standalone scan: {BROKER}", whitespace.stdout)
        self.env["DISCOVERED_MODULES"] = json.dumps([SERVICE])
        self.write("hack/govulncheck-standalone.txt", f"{BROKER}\n")
        absent_leg = self.coverage()
        self.assertNotEqual(absent_leg.returncode, 0, absent_leg.stdout)
        self.assertIn(f"no workspace Go leg: {BROKER}", absent_leg.stdout)

    def test_new_standalone_release_paths_are_detected(self):
        self.write(f"{CLI}/.goreleaser.yaml", "builds:\n  - env: [CGO_ENABLED=0, GOWORK=off]\n")
        self.write(f"{SERVICE}/image/Dockerfile", "ENV GOWORK=off\nRUN go build .\n")
        release = self.root / ".github/workflows/release.yml"
        with release.open("a", encoding="utf-8", newline="\n") as f:
            f.write(f"  docker:\n    steps:\n      - uses: docker/build-push-action@fixture\n"
                    f"        with:\n          push: true\n          file: {SERVICE}/image/Dockerfile\n")
        missing = self.coverage()
        self.assertNotEqual(missing.returncode, 0, missing.stdout)
        self.assertIn(f"missing standalone scan: {CLI}", missing.stdout)
        self.assertIn(f"missing standalone scan: {SERVICE}", missing.stdout)
        self.write("hack/govulncheck-standalone.txt", f"{BROKER}\n{CLI}\n{SERVICE}\n")
        covered = self.coverage()
        self.assertEqual(covered.returncode, 0, covered.stdout)

    def test_ci_scans_both_graphs_and_fails_on_standalone_findings(self):
        for script in ("govulncheck.sh", "go-mod-download.sh"):
            shutil.copyfile(HACK / script, self.root / "hack" / script)
        self.write("bin/go", '''#!/usr/bin/env bash
case "$1 $2" in
  'env GOPATH') printf '%s\\n' "$FIXTURE_ROOT" ;;
  'install golang.org/x/vuln/cmd/govulncheck@v'*)
    echo install >> "$CALLS"
    if [[ -n "${GOBIN:-}" ]]; then
      mkdir "$GOBIN" && cp "$FIXTURE_ROOT/bin/govulncheck" "$GOBIN/"
    fi ;;
  *) exit 2 ;;
esac
''', executable=True)
        self.write("bin/govulncheck", '''#!/usr/bin/env bash
set -eu
[[ "$*" == '-format json ./...' ]]
[[ -f go.mod ]]
printf '%s %s\\n' "${GOWORK:-workspace}" "$*" >> "$CALLS"
printf '%s\\n' '{"config":{"scanner_name":"govulncheck"}}'
if [[ "${GOWORK:-workspace}" == "$FINDING_MODE" ]]; then
  printf '%s\\n' '{"finding":{"osv":"GO-FIXTURE","trace":[{"function":"Reachable"}]}}'
fi
''', executable=True)
        bash = os.environ.get("BASH_EXE") or shutil.which("bash")
        self.env["PATH"] = os.pathsep.join((str(self.root / "bin"), str(Path(bash).parent), os.environ["PATH"]))
        calls = self.root / "calls"

        def scan(module, finding_mode="", *flags):
            calls.write_text("")
            result = self.run_command(bash, "hack/govulncheck.sh", *flags, module,
                                      FIXTURE_ROOT=self.root.as_posix(), CALLS=calls.as_posix(),
                                      FINDING_MODE=finding_mode, GOWORK="")
            return result, calls.read_text().splitlines()

        for mode in ("", "off", "workspace"):
            result, actual = scan(BROKER, mode, "--ci")
            if mode:
                self.assertNotEqual(result.returncode, 0, result.stdout)
                self.assertIn("GO-FIXTURE", result.stdout)
            else:
                self.assertEqual(result.returncode, 0, result.stdout)
            self.assertEqual(actual, ["install", "workspace -format json ./...", "off -format json ./..."])
        for module, flags in ((BROKER, ()), (SERVICE, ("--ci",))):
            result, actual = scan(module, "off", *flags)
            self.assertEqual(result.returncode, 0, result.stdout)
            self.assertEqual(actual, ["install", "workspace -format json ./..."])
        # Mirror the workflow handoff. Both scans must use the installed binary.
        env_file = self.root / "github_env"
        calls.write_text("")
        result = self.run_command(bash, "hack/govulncheck.sh", "--install",
                                  FIXTURE_ROOT=self.root.as_posix(), CALLS=calls.as_posix(),
                                  RUNNER_TEMP=self.root.as_posix(), GITHUB_ENV=env_file.as_posix())
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(calls.read_text().splitlines(), ["install"])
        key, path = env_file.read_text().strip().split("=", 1)
        self.assertEqual(key, "GOVULNCHECK_BIN")
        self.env[key] = path
        result, actual = scan(BROKER, "", "--ci")
        self.assertEqual(result.returncode, 0, result.stdout)
        self.assertEqual(actual, ["workspace -format json ./...", "off -format json ./..."])
        (self.root / "hack/govulncheck-standalone.txt").unlink()
        result, actual = scan(BROKER, "", "--ci")
        self.assertNotEqual(result.returncode, 0, result.stdout)
        self.assertEqual(actual, [])


if __name__ == "__main__":
    unittest.main()
