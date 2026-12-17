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
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer


BASH = shutil.which("bash")
ROOT = Path(__file__).resolve().parents[1]
DOCKERFILE = ROOT / "backend/fleet/tofurun/image/Dockerfile"


class Downloads(unittest.TestCase):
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
            for command, diagnostic, success, want_status, want_calls in [
                ("init", "504 Gateway Timeout", 2, 0, 2),
                ("init", "503 Service Unavailable", 5, 42, 4),
                ("init", "504 Gateway Timeout\nchecksum mismatch", 2, 42, 1),
                ("init", "504 Gateway Timeout\ninvalid signature", 2, 42, 1),
                ("init", "invalid provider configuration", 2, 42, 1),
                ("test", "504 Gateway Timeout", 2, 42, 1),
                ("apply", "504 Gateway Timeout", 2, 42, 1),
            ]:
                with self.subTest(command=command, diagnostic=diagnostic):
                    (directory / "calls").write_text("")
                    (directory / "delays").write_text("")
                    env = dict(os.environ, GITHUB_WORKSPACE=ROOT.as_posix(),
                               DC_CI_TOFU="./tofu", PATH=work + os.pathsep + os.environ["PATH"],
                               CI_RETRY_ATTEMPTS="4", DIAGNOSTIC=diagnostic, SUCCESS_ON=str(success))
                    result = subprocess.run([BASH, ROOT / "hack/ci-tofu.sh", command, "-no-color"],
                                            cwd=work, env=env, capture_output=True, text=True, timeout=12)
                    self.assertEqual(result.returncode, want_status, result.stderr)
                    self.assertEqual((directory / "calls").read_text().splitlines(),
                                     [command + " -no-color"] * want_calls)
                    self.assertEqual((directory / "delays").read_text().splitlines(),
                                     ["5", "15", "45"][:want_calls - 1])
                    if want_status == 0:
                        self.assertEqual(result.stdout, "ready\n")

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
