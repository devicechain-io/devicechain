#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Exercise the download commands with a fake tofu and a loopback release server."""
import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer


BASH = shutil.which("bash")
ROOT = Path(__file__).resolve().parents[1]
DOCKERFILE = ROOT / "backend/fleet/tofurun/image/Dockerfile"


APPLY = "apply"
CHART_RESET = ('Error: Get "https://github.com/nats-io/k8s/releases/download/nats-2.15.1/nats-2.15.1.tgz": '
               'read tcp 10.1.0.241:52210->140.82.114.3:443: read: connection reset by peer')


class Downloads(unittest.TestCase):
    def test_fleet_ci_tofu_cache(self):
        workflow = (ROOT / ".github/workflows/ci.yml").read_text(encoding="utf-8")
        step = workflow.split("      - name: Install verified OpenTofu\n", 1)[1]
        step = step.split("        run: |\n", 1)[1].split("\n\n", 1)[0]
        stubs = '''
curl() { echo fetch >>calls; printf %s "$BODY" >"$RUNNER_TEMP/fleet-tofu.zip"; }
unzip() { echo unzip >>calls; }
'''
        for cached, body, calls, ok in [
            (None, "good", ["fetch", "unzip"], True),
            ("good", "", ["unzip"], True),
            ("bad", "good", [], False),
            (None, "bad", ["fetch"], False),
        ]:
            with self.subTest(cached=cached, body=body), tempfile.TemporaryDirectory() as work:
                cache = Path(work, "fleet-tofu.zip")
                if cached is not None:
                    cache.write_bytes(cached.encode())
                log = Path(work, "calls")
                log.touch()
                path_file = Path(work, "github-path")
                env = dict(os.environ, RUNNER_TEMP=Path(work).as_posix(), GITHUB_PATH=path_file.as_posix(),
                           TOFU_VERSION="fixture", TOFU_SHA256=hashlib.sha256(b"good").hexdigest(), BODY=body)
                result = subprocess.run([BASH, "-ec", stubs + step], cwd=work, env=env,
                                        capture_output=True, timeout=10)
                self.assertEqual(result.returncode == 0, ok, result.stderr)
                self.assertEqual(log.read_text().splitlines(), calls)
                self.assertEqual(path_file.exists(), ok)

    def test_kind_cache(self):
        workflow = (ROOT / ".github/workflows/upgrade-gate.yml").read_text(encoding="utf-8")
        step = workflow.split("      - name: Install kind\n        run: |\n", 1)[1].split("\n\n", 1)[0]
        stubs = '''
curl() { echo fetch >>calls; printf %s "$BODY" >"$RUNNER_TEMP/kind-linux-amd64"; }
sudo() { echo install >>calls; }
kind() { :; }
'''
        for cached, body, calls, ok in [
            (None, "good", ["fetch", "install"], True),
            ("good", "", ["install"], True),
            ("bad", "good", [], False),
            (None, "bad", ["fetch"], False),
        ]:
            with self.subTest(cached=cached, body=body), tempfile.TemporaryDirectory() as work:
                cache = Path(work, "kind-linux-amd64")
                if cached is not None:
                    cache.write_bytes(cached.encode())
                log = Path(work, "calls")
                log.touch()
                env = dict(os.environ, RUNNER_TEMP=Path(work).as_posix(), KIND_VERSION="fixture",
                           KIND_SHA256=hashlib.sha256(b"good").hexdigest(), BODY=body)
                result = subprocess.run([BASH, "-ec", stubs + step], cwd=work, env=env,
                                        capture_output=True, timeout=10)
                self.assertEqual(result.returncode == 0, ok, result.stderr)
                self.assertEqual(log.read_text().splitlines(), calls)

    def test_drill(self):
        with tempfile.TemporaryDirectory() as work:
            directory = Path(work)
            for name, body in {
                "sleep": 'echo "$1" >> delays',
                "tofu": '''echo "$*" >> calls
if [ "$(wc -l < calls)" -eq "$SUCCESS_ON" ]; then echo ready; exit 0; fi
echo "$DIAGNOSTIC" >&2
exit 42''',
            }.items():
                path = directory / name
                path.write_bytes(("#!/usr/bin/env bash\n" + body + "\n").encode())
                path.chmod(0o755)
            for command, diagnostic, success, want_status, want_calls, *rest in [
                ("init", "504 Gateway Timeout", 2, 0, 2),
                ("init", "503 Service Unavailable", 5, 42, 4),
                ("init", "504 Gateway Timeout\nchecksum mismatch", 2, 42, 1),
                ("init", "504 Gateway Timeout\ninvalid signature", 2, 42, 1),
                ("init", "invalid provider configuration", 2, 42, 1),
                ("test", "504 Gateway Timeout", 2, 42, 1),
                ("apply", "504 Gateway Timeout", 2, 42, 1),
                # apply retries ONE failure class: the chart download, and only when it is the sole error.
                (APPLY, CHART_RESET, 2, 0, 2),
                (APPLY, CHART_RESET, 5, 42, 4),
                (APPLY, CHART_RESET + "\nError: Unsupported argument", 2, 42, 1),
                (APPLY, "Error: Unsupported argument\n" + CHART_RESET, 2, 42, 1),
                (APPLY, CHART_RESET + "\nchecksum mismatch", 2, 42, 1),
                (APPLY, 'Error: Get "https://example.test/readme.html": connection reset by peer', 2, 42, 1),
                (APPLY, 'Error: cannot re-use a name that is still in use', 2, 42, 1),
                # A saved plan is never repeated, whatever failed: the repeat reports "Saved plan is stale" and hides the cause.
                (APPLY, CHART_RESET, 2, 42, 1, ["upgrade-1.tfplan"]),
                (APPLY, CHART_RESET, 2, 42, 1, ["-no-color", "-auto-approve", "tfplan"]),
                # Options that carry a value, or end in one, are not plans.
                (APPLY, CHART_RESET, 2, 0, 2, ["-var", "kubeconfig_context=kind-x"]),
                (APPLY, CHART_RESET, 2, 0, 2, ["-auto-approve"]),
            ]:
                args = rest[0] if rest else ["-no-color"]
                with self.subTest(command=command, diagnostic=diagnostic):
                    (directory / "calls").write_text("")
                    (directory / "delays").write_text("")
                    env = dict(os.environ, GITHUB_WORKSPACE=ROOT.as_posix(),
                               DC_CI_TOFU="./tofu", PATH=work + os.pathsep + os.environ["PATH"],
                               CI_RETRY_ATTEMPTS="4", DIAGNOSTIC=diagnostic, SUCCESS_ON=str(success))
                    result = subprocess.run([BASH, ROOT / "hack/ci-tofu.sh", command, *args],
                                            cwd=work, env=env, capture_output=True, text=True, timeout=12)
                    self.assertEqual(result.returncode, want_status, result.stderr)
                    self.assertEqual((directory / "calls").read_text().splitlines(),
                                     [" ".join([command, *args])] * want_calls)
                    self.assertEqual((directory / "delays").read_text().splitlines(),
                                     ["5", "15", "45"][:want_calls - 1])
                    if want_status == 0:
                        self.assertEqual(result.stdout, "ready\n")

    def test_shim_agrees_with_dcctl_on_the_shared_chart_cases(self):
        # hack/testdata/chart-download-errors.json also pins dcctl's own rule (chartdownload_test.go).
        import json
        cases = json.loads((ROOT / "hack/testdata/chart-download-errors.json").read_text(encoding="utf-8"))
        self.assertGreaterEqual(len(cases), 10)
        with tempfile.TemporaryDirectory() as work:
            directory = Path(work)
            for name, body in {"sleep": ":", "tofu": '''echo "$*" >> calls
if [ "$(wc -l < calls)" -eq 2 ]; then echo ready; exit 0; fi
printf '%s\\n' "$DIAGNOSTIC" >&2
exit 42'''}.items():
                path = directory / name
                path.write_bytes(("#!/usr/bin/env bash\n" + body + "\n").encode())
                path.chmod(0o755)
            for case in cases:
                with self.subTest(case["name"]):
                    (directory / "calls").write_text("")
                    env = dict(os.environ, GITHUB_WORKSPACE=ROOT.as_posix(), DC_CI_TOFU="./tofu",
                               PATH=work + os.pathsep + os.environ["PATH"], DIAGNOSTIC=case["text"])
                    result = subprocess.run([BASH, ROOT / "hack/ci-tofu.sh", "apply", "-no-color"], cwd=work, env=env,
                                            capture_output=True, text=True, timeout=12)
                    calls = len((directory / "calls").read_text().splitlines())
                    self.assertEqual((result.returncode, calls), (0, 2) if case["retry"] else (42, 1), result.stderr)

    def setup_tofu(self, *args, **extra):
        env = dict(os.environ, NO_PROXY="127.0.0.1", TOFU_OS_ARCH="Linux-X64", **extra)
        return subprocess.run([BASH, ROOT / "hack/ci-setup-tofu.sh", *args], capture_output=True, text=True,
                              env=env, timeout=40)

    def test_setup_tofu_pin(self):
        version = DOCKERFILE.read_text().split("ARG TOFU_VERSION=", 1)[1].split()[0]
        ok = self.setup_tofu("pin", version)
        self.assertEqual(ok.returncode, 0, ok.stderr)
        self.assertRegex(ok.stdout, r"^version=%s\nsha256=[0-9a-f]{64}\n$" % version.replace(".", r"\."))
        # A version that is not the pin is refused rather than installed without its checksum.
        self.assertNotEqual(self.setup_tofu("pin", "1.0.0").returncode, 0)
        with tempfile.TemporaryDirectory() as work:
            broken = Path(work, "Dockerfile")
            broken.write_text("ARG TOFU_VERSION=1.10.10\nARG TOFU_SHA256_AMD64=nothex\n")
            self.assertNotEqual(self.setup_tofu("pin", "1.10.10", TOFU_DOCKERFILE=str(broken)).returncode, 0)

    def test_setup_tofu_install(self):
        import io
        import zipfile
        buffer = io.BytesIO()
        with zipfile.ZipFile(buffer, "w") as archive:
            archive.writestr("tofu", "#!/bin/sh\n")
        good = buffer.getvalue()
        if not shutil.which("unzip"):
            self.skipTest("unzip is not installed")
        for name, cached, replies, sha, want_ok, want_calls in [
            ("download", None, [(200, good)], hashlib.sha256(good).hexdigest(), True, 1),
            ("cache hit needs no network", good, [(500, b"")], hashlib.sha256(good).hexdigest(), True, 0),
            ("wrong checksum after download", None, [(200, b"tampered")], hashlib.sha256(good).hexdigest(), False, 1),
            ("wrong checksum in cache", b"tampered", [(200, b"tampered")], hashlib.sha256(good).hexdigest(), False, 0),
        ]:
            calls = []

            class Release(BaseHTTPRequestHandler):
                def do_GET(self):
                    status, body = replies[min(len(calls), len(replies) - 1)]
                    calls.append(self.path)
                    self.send_response(status)
                    self.end_headers()
                    self.wfile.write(body)

                def log_message(self, *args):
                    pass

            with self.subTest(name), HTTPServer(("127.0.0.1", 0), Release) as server:
                thread = threading.Thread(target=server.serve_forever, daemon=True)
                thread.start()
                try:
                    with tempfile.TemporaryDirectory() as work:
                        archive = Path(work, "tofu.zip")
                        if cached is not None:
                            archive.write_bytes(cached)
                        path_file = Path(work, "path")
                        result = self.setup_tofu(
                            "install", TOFU_VERSION="9.9.9", TOFU_SHA256=sha, TOFU_ARCHIVE=archive.as_posix(),
                            TOFU_BIN_DIR=Path(work, "bin").as_posix(), GITHUB_PATH=path_file.as_posix(),
                            TOFU_BASE_URL=f"http://127.0.0.1:{server.server_port}")
                        self.assertEqual(result.returncode == 0, want_ok, result.stderr)
                        self.assertEqual(Path(work, "bin/tofu").exists(), want_ok)
                        self.assertEqual(path_file.exists(), want_ok)
                        # A mismatching archive is not left behind to be cached by the next run.
                        self.assertEqual(archive.exists(), want_ok)
                finally:
                    server.shutdown()
                    thread.join()
            self.assertEqual(len(calls), want_calls)

    def test_setup_tofu_unreachable_fails_within_the_bound(self):
        import socket
        # Accepts the connection (the backlog does) and never answers: the read timeout is what ends it.
        with socket.socket() as silent, tempfile.TemporaryDirectory() as work:
            silent.bind(("127.0.0.1", 0))
            silent.listen(1)
            started = time.monotonic()
            result = self.setup_tofu(
                "install", TOFU_VERSION="9.9.9", TOFU_SHA256="0" * 64, TOFU_ARCHIVE=Path(work, "t.zip").as_posix(),
                TOFU_BIN_DIR=Path(work, "bin").as_posix(), TOFU_BASE_URL=f"http://127.0.0.1:{silent.getsockname()[1]}",
                TOFU_CURL_RETRY="1", TOFU_CURL_MAX_TIME="2")
            elapsed = time.monotonic() - started
        self.assertNotEqual(result.returncode, 0)
        self.assertLess(elapsed, 20)
        # The shipped defaults are bounded below the step's own `timeout 290`.
        text = (ROOT / "hack/ci-setup-tofu.sh").read_text()
        self.assertIn('TOFU_CURL_RETRY:-3', text)
        self.assertIn('TOFU_CURL_MAX_TIME:-60', text)
        self.assertIn("run: timeout 290 bash", (ROOT / ".github/actions/setup-tofu/action.yml").read_text())

    def retry_run(self, diagnostic, success_on, attempts="4"):
        with tempfile.TemporaryDirectory() as work:
            directory = Path(work)
            for name, body in {
                "sleep": ":",
                "cmd": '''echo "$*" >> calls
if [ "$(wc -l < calls)" -eq "$SUCCESS_ON" ]; then echo ref-ok; exit 0; fi
echo "stdout-of-a-failed-attempt"
echo "$DIAGNOSTIC" >&2
exit 42''',
            }.items():
                path = directory / name
                path.write_bytes(("#!/usr/bin/env bash\n" + body + "\n").encode())
                path.chmod(0o755)
            (directory / "calls").write_text("")
            env = dict(os.environ, PATH=work + os.pathsep + os.environ["PATH"], CI_RETRY_ATTEMPTS=attempts,
                       DIAGNOSTIC=diagnostic, SUCCESS_ON=str(success_on))
            result = subprocess.run([BASH, ROOT / "hack/ci-retry.sh", "./cmd", "build"], cwd=work, env=env,
                                    capture_output=True, text=True, timeout=12)
            return result, len((directory / "calls").read_text().splitlines())

    def test_retry_verdict(self):
        PIN = "sha256:" + "61f8" * 16
        for diagnostic, want_status, want_calls in [
            # Failures the pipelines really had.
            ("UNAVAILABLE: Rate exceeded", 0, 2),
            ("error getting matching image from index: GET https://cgr.dev/v2/chainguard/static/manifests/latest: UNAVAILABLE: Rate exceeded", 0, 2),
            ("go.uber.org/zap@v1.27.0: reading https://sum.golang.org/lookup/x: stream error: stream ID 5; INTERNAL_ERROR; received from peer", 0, 2),
            # What Docker prints when Docker Hub does not answer for a pinned image.
            (f'Error response from daemon: failed to resolve reference "docker.io/timescale/timescaledb@{PIN}": failed to do '
             f'request: Head "https://registry-1.docker.io/v2/timescale/timescaledb/manifests/{PIN}": dial tcp '
             '34.238.144.20:443: i/o timeout', 0, 2),
            (f"x/y@{PIN}: 504 Gateway Timeout: digest mismatch", 42, 1),
            (f"504 Gateway Timeout: x/y@{PIN}: digest {PIN} does not match {PIN}", 42, 1),
            # A package named for a digest is not a verification failure.
            ("go: downloading github.com/opencontainers/go-digest v1.0.0\n503 Service Unavailable", 0, 2),
            ("go: downloading github.com/opencontainers/go-digest v1.0.0\nsome compile error", 42, 1),
            # Verification failures stay final, even beside a transport error.
            ("504 Gateway Timeout\nchecksum mismatch", 42, 1),
            ("504 Gateway Timeout\ninvalid signature", 42, 1),
            ("504 Gateway Timeout; unexpected commit digest sha256:bad, expected sha256:good", 42, 1),
            ("504 Gateway Timeout\ndigest mismatch for blob", 42, 1),
            ("504 Gateway Timeout\nsignature verification failed", 42, 1),
        ]:
            with self.subTest(diagnostic=diagnostic):
                result, calls = self.retry_run(diagnostic, 2)
                self.assertEqual(result.returncode, want_status, result.stderr)
                self.assertEqual(calls, want_calls)
                # stdout carries only the successful attempt's output, so a caller reading it gets the ref alone.
                self.assertEqual(result.stdout, "ref-ok\n" if want_status == 0 else "")

    def test_retry_streams_diagnostics_while_running(self):
        with tempfile.TemporaryDirectory() as work:
            script = Path(work, "slow")
            script.write_bytes(b"#!/usr/bin/env bash\necho first-line >&2\nsleep 4\necho ref\n")
            script.chmod(0o755)
            proc = subprocess.Popen([BASH, ROOT / "hack/ci-retry.sh", str(script)], stdout=subprocess.PIPE,
                                    stderr=subprocess.PIPE, text=True)
            try:
                start = time.monotonic()
                line = proc.stderr.readline()
                seen = time.monotonic() - start
                out, _ = proc.communicate(timeout=20)
            finally:
                proc.kill()
            self.assertEqual(line, "first-line\n")
            self.assertLess(seen, 3, "the diagnostic only appeared when the command ended")
            self.assertEqual(out, "ref\n")

    def test_fleet_archive(self):
        recipe = DOCKERFILE.read_text().split('# OpenTofu, verified.\nRUN ', 1)[1]
        recipe = recipe.split('    mkdir ', 1)[0].replace('/tmp/tofu.zip', 'tofu.zip') + 'echo accepted'
        url = 'https://github.com/opentofu/opentofu/releases/download/v${TOFU_VERSION}/tofu_${TOFU_VERSION}_linux_${TARGETARCH}.zip'
        self.assertIn(url, recipe)
        good = b"release archive fixture"
        for replies, want_ok, want_calls in [
            ([(504, b""), (200, good)], True, 2),
            ([(504, b"")], False, 4),
            ([(200, b"wrong"), (200, good)], False, 1),
        ]:
            calls = []

            class Release(BaseHTTPRequestHandler):
                def do_GET(self):
                    status, body = replies[min(len(calls), len(replies) - 1)]
                    calls.append(self.path)
                    self.send_response(status)
                    self.end_headers()
                    self.wfile.write(body)

                def log_message(self, *args):
                    pass

            with self.subTest(replies=replies), HTTPServer(("127.0.0.1", 0), Release) as server:
                thread = threading.Thread(target=server.serve_forever, daemon=True)
                thread.start()
                try:
                    with tempfile.TemporaryDirectory() as work:
                        command = recipe.replace(url, f"http://127.0.0.1:{server.server_port}/release.zip")
                        result = subprocess.run([BASH, "-c", command], cwd=work, capture_output=True,
                                                env=dict(os.environ, TARGETARCH="amd64", TOFU_VERSION="fixture",
                                                         TOFU_SHA256_AMD64=hashlib.sha256(good).hexdigest(),
                                                         NO_PROXY="127.0.0.1"), timeout=20)
                finally:
                    server.shutdown()
                    thread.join()
                self.assertEqual(result.returncode == 0, want_ok, result.stderr)
                self.assertEqual(calls, ["/release.zip"] * want_calls)


if __name__ == "__main__":
    unittest.main()
