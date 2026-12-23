# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

from contextlib import redirect_stderr, redirect_stdout
from io import StringIO
import json
import subprocess
import unittest
from unittest.mock import patch

import pick_upgrade_baseline as picker


FIRST = "repos/fixture/repo/releases?per_page=100"
SECOND = "repositories/123/releases?per_page=100&page=2"


def release(tag, *, draft=False, prerelease=False):
    return dict(tag_name=tag, draft=draft, prerelease=prerelease)


def response(body, *, status=200, headers="", exit_code=0):
    return subprocess.CompletedProcess([], exit_code, f"HTTP/2.0 {status}\n{headers}\n{body}", "")


OLD = json.dumps([release("v1.17.0")])
NEW = json.dumps([release("v1.18.0")])
PAGE_ONE = response(OLD, headers=f'link: <{picker.API_ROOT}{SECOND}>; rel="next"\n')


class TestBaseline(unittest.TestCase):
    def run_pick(self, pages):
        out, err = StringIO(), StringIO()
        with (patch.dict(picker.os.environ, {"GITHUB_REPOSITORY": "fixture/repo"}),
              patch.object(picker.sys, "stdin", StringIO("v1.17.0\nv1.18.0\nv1.19.0-rc.1\n")),
              patch.object(picker.subprocess, "run", side_effect=pages) as api,
              patch.object(picker.time, "time", return_value=1000),
              patch.object(picker.time, "sleep") as sleep,
              redirect_stdout(out), redirect_stderr(err)):
            code = picker.main()
        calls = [call.args[0][-1] for call in api.call_args_list]
        waits = [call.args[0] for call in sleep.call_args_list]
        return code, out.getvalue().strip(), err.getvalue(), calls, waits

    def assert_refuses(self, pages, endpoints, waits):
        code, tag, err, calls, delays = self.run_pick(pages)
        self.assertEqual("", tag, f"indeterminate inventory selected {tag}")
        self.assertEqual(1, code)
        self.assertIn("could not decide upgrade baseline", err)
        self.assertEqual(endpoints, calls)
        self.assertEqual(waits, delays)

    def test_empty_body(self):
        self.assert_refuses([response("")] * 3, [FIRST] * 3, [1, 2])

    def test_empty_list(self):
        self.assert_refuses([response("[]")] * 3, [FIRST] * 3, [1, 2])

    def test_truncated_second_page(self):
        self.assert_refuses([PAGE_ONE] + [response(NEW[:-1])] * 3,
                            [FIRST] + [SECOND] * 3, [1, 2])

    def test_403(self):
        limited = response(OLD, status=403,
                           headers="x-ratelimit-remaining: 0\nx-ratelimit-reset: 1006\n")
        self.assert_refuses([limited] * 3, [FIRST] * 3, [7, 7])

    def test_429(self):
        limited = response(OLD, status=429, headers="retry-after: 9\n")
        self.assert_refuses([limited] * 3, [FIRST] * 3, [9, 9])

    def test_503(self):
        unavailable = response(OLD, status=503, headers="Retry-After: Thu, 01 Jan 1970 00:16:45 GMT\n")
        self.assert_refuses([unavailable] * 3, [FIRST] * 3, [5, 5])

    def test_rate_limit_wait_outside_budget(self):
        self.assert_refuses([response(OLD, status=429, headers="Retry-After: 3600\n")], [FIRST], [])

    def test_missing_release(self):
        code, tag, err, calls, _ = self.run_pick([response(OLD)])
        self.assertEqual((0, "v1.17.0", [FIRST]), (code, tag, calls))
        self.assertIn("skipping baseline v1.18.0: its release is absent", err)
        self.assertIn("GitHub release list API calls: 1", err)

    def test_draft_and_prerelease(self):
        for excluded in [release("v1.18.0", draft=True), release("v1.18.0", prerelease=True)]:
            with self.subTest(excluded=excluded):
                code, tag, _, calls, _ = self.run_pick([response(json.dumps([excluded, release("v1.17.0")]))])
                self.assertEqual((0, "v1.17.0", [FIRST]), (code, tag, calls))

    def test_second_page_has_newest(self):
        code, tag, err, calls, _ = self.run_pick([PAGE_ONE, response(NEW)])
        self.assertEqual((0, "v1.18.0", [FIRST, SECOND]), (code, tag, calls))
        self.assertIn("GitHub release list API calls: 2", err)

    def test_retry_recovers_second_page(self):
        unavailable = response(OLD, status=503, exit_code=1)
        code, tag, _, calls, delays = self.run_pick([PAGE_ONE, unavailable, response(NEW)])
        self.assertEqual((0, "v1.18.0", [FIRST, SECOND, SECOND], [1]), (code, tag, calls, delays))

    def test_gh_reported_failure_on_200(self):
        self.assert_refuses([response(OLD, exit_code=1)] * 3, [FIRST] * 3, [1, 2])


if __name__ == "__main__":
    unittest.main(verbosity=2)
