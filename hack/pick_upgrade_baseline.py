# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Pick an upgrade baseline from a complete GitHub release inventory."""

from email.parser import Parser
from email.utils import parsedate_to_datetime
import json
import os
import re
import subprocess
import sys
import time


ATTEMPTS = 3
MAX_WAIT = 120
API_ROOT = "https://api.github.com/"
STABLE_TAG = re.compile(r"v[0-9]+\.[0-9]+\.[0-9]+")


def next_page(headers):
    links = {}
    for header in headers.get_all("Link", []):
        for link in header.split(","):
            match = re.fullmatch(r'<([^>]+)>;\s*rel="([^"]+)"', link.strip())
            if not match or match[2] in links:
                raise ValueError("invalid release pagination Link header")
            links[match[2]] = match[1]
    if "next" not in links:
        return None
    url = links["next"]
    if not url.startswith(API_ROOT):
        raise ValueError("unexpected release pagination host")
    return url[len(API_ROOT):]


def retry_delay(headers, fallback):
    after = headers.get("Retry-After")
    delay = fallback
    if after is not None:
        after = after.strip()
        delay = max(delay, int(after) if after.isdecimal()
                    else parsedate_to_datetime(after).timestamp() - time.time())
    if headers.get("X-RateLimit-Remaining") == "0":
        reset = headers.get("X-RateLimit-Reset", "").strip()
        if not reset.isdecimal():
            raise ValueError("GitHub rate limit is exhausted without a valid reset time")
        delay = max(delay, int(reset) + 1 - time.time())
    if delay > MAX_WAIT:
        raise ValueError(f"GitHub requires a {delay:.0f}s wait (limit {MAX_WAIT}s)")
    return delay


def invalid_json_constant(value):
    raise ValueError(f"invalid JSON constant {value}")


def release_page(body):
    rows = json.loads(body, parse_constant=invalid_json_constant)
    if not isinstance(rows, list) or not rows:
        raise ValueError("expected a non-empty release list")
    releases = {}
    for row in rows:
        if (not isinstance(row, dict) or not isinstance(row.get("tag_name"), str)
                or not row["tag_name"] or type(row.get("draft")) is not bool
                or type(row.get("prerelease")) is not bool):
            raise ValueError("invalid release entry")
        tag = row["tag_name"]
        if tag in releases:
            raise ValueError(f"duplicate release tag {tag}")
        releases[tag] = not (row["draft"] or row["prerelease"])
    return releases


def read_releases(repo):
    endpoint = f"repos/{repo}/releases?per_page=100"
    seen = set()
    releases = {}
    calls = 0
    try:
        while endpoint is not None:
            if endpoint in seen:
                raise ValueError("release pagination repeated a page")
            seen.add(endpoint)
            for attempt in range(ATTEMPTS):
                headers = Parser().parsestr("")
                status = ""
                calls += 1
                try:
                    result = subprocess.run(["gh", "api", "--hostname", "github.com",
                                             "--include", "--", endpoint],
                                            capture_output=True, encoding="utf-8", timeout=20)
                    head, separator, body = result.stdout.partition("\n\n")
                    status_line, _, fields = head.partition("\n")
                    headers = Parser().parsestr(fields)
                    match = re.fullmatch(r"HTTP/[0-9.]+ ([0-9]{3})(?: .*)?", status_line)
                    status = match[1] if match else ""
                    if status != "200" or result.returncode != 0 or not separator or headers.defects:
                        raise ValueError(f"HTTP {status or 'status missing'}, gh exit {result.returncode}")
                    page = release_page(body)
                    following = next_page(headers)
                    if releases.keys() & page.keys():
                        raise ValueError("duplicate release across pages")
                    break
                except (ValueError, OSError, subprocess.TimeoutExpired) as exc:
                    if attempt == ATTEMPTS - 1:
                        raise ValueError(f"release page {len(seen)}: {exc}") from exc
                    # GitHub recommends at least one minute for a secondary rate
                    # limit with no timing headers. A longer required wait aborts.
                    backoff = 2 ** attempt
                    if (status in {"403", "429"} and "Retry-After" not in headers
                            and headers.get("X-RateLimit-Remaining") != "0"):
                        backoff *= 60
                    delay = retry_delay(headers, backoff)
                    print(f"::warning::release page {len(seen)}: {exc}; retrying in {delay:.1f}s",
                          file=sys.stderr)
                    time.sleep(delay)
            releases.update(page)
            endpoint = following
            if endpoint is not None and headers.get("X-RateLimit-Remaining") == "0":
                time.sleep(retry_delay(headers, 0))
    finally:
        print(f"GitHub release list API calls: {calls}", file=sys.stderr)
    return releases


def main():
    tags = {tag.strip() for tag in sys.stdin if STABLE_TAG.fullmatch(tag.strip())}
    if not tags:
        print("::error::no eligible baseline: no stable tags were given.", file=sys.stderr)
        return 1
    try:
        repo = os.environ.get("GITHUB_REPOSITORY", "")
        if not repo:
            raise ValueError("GITHUB_REPOSITORY is not set")
        releases = read_releases(repo)
    except (ValueError, TypeError, OverflowError) as exc:
        print(f"::error::could not decide upgrade baseline: {exc}.", file=sys.stderr)
        return 1

    for tag in sorted(tags, key=lambda tag: tuple(map(int, tag[1:].split("."))), reverse=True):
        if releases.get(tag):
            print(tag)
            return 0
        reason = ("its release is absent from the release list" if tag not in releases
                  else "its release is a draft or prerelease")
        print(f"::notice::skipping baseline {tag}: {reason}.", file=sys.stderr)
    print("::error::no eligible baseline: no published stable release remains.", file=sys.stderr)
    return 1


if __name__ == "__main__":
    sys.exit(main())
