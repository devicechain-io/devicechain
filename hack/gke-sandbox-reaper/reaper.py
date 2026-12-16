# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""GKE sandbox reaper: delete every cluster in ONE project that is too old or carries no valid ttl.

Runs as a Cloud Run job under its own keyless service account (the metadata server issues its
token); Cloud Scheduler starts it on a fixed cadence. It needs no gcloud and no third-party package,
so the job runs a pinned stock Python image with this file passed as its program text.

A cluster is DELETED when any of these holds, and kept only when none does:
  - it has no `ttl` label;
  - its `ttl` label is not a whole number of epoch seconds, or that time has passed;
  - it is older than REAPER_MAX_AGE_SECONDS (default 4 hours), whatever its ttl says;
  - its createTime cannot be read.
Every doubt resolves toward deletion: a reaper that keeps what it cannot understand is the one that
gets forgotten. A cluster already STOPPING is left to finish.

The run exits non-zero when it could not see every location or a delete was refused, so a failed
sweep is a failed job execution, not a quiet log line; the next tick retries. The one refusal that is
not a failure is GKE's CLUSTER_ALREADY_HAS_OPERATION: the cluster is busy (most often still being
created), and the delete is logged as `deferred` and sent again next tick. Counting it as a failure
would fail every tick that meets a cluster mid-create, and a reaper that fails routinely is one whose
failures stop being read.

  python3 reaper.py               sweep REAPER_PROJECT (inside the job)
  REAPER_DRY_RUN=1 python3 reaper.py
                                  the same sweep, read-only: logs `would-delete`, deletes nothing
                                  (e.g. `gcloud run jobs execute gke-reaper --update-env-vars REAPER_DRY_RUN=1`)
  python3 reaper.py --self-test   the decision table and the dry run, offline
"""
import datetime
import io
import json
import os
import sys
import urllib.error
import urllib.request

CONTAINER = "https://container.googleapis.com/v1"
METADATA_TOKEN = (
    "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
)
DEFAULT_MAX_AGE_SECONDS = 4 * 3600


def parse_time(text):
    # GKE returns RFC 3339 with a Z suffix and sometimes fractional seconds.
    return datetime.datetime.fromisoformat(text.replace("Z", "+00:00"))


def decide(cluster, now, max_age_seconds):
    """Return (delete, reason) for one clusters.list entry."""
    if cluster.get("status") == "STOPPING":
        return False, "already stopping"
    try:
        created = parse_time(cluster["createTime"])
        age = (now - created).total_seconds()
    except (KeyError, ValueError, TypeError):
        return True, "createTime unreadable"
    ttl = (cluster.get("resourceLabels") or {}).get("ttl")
    if ttl is None:
        return True, "no ttl label"
    if age >= max_age_seconds:
        return True, "older than %ds (age %ds)" % (max_age_seconds, age)
    if not ttl.isdigit():
        return True, "ttl %r is not epoch seconds" % ttl
    if now.timestamp() >= int(ttl):
        return True, "ttl %s expired" % ttl
    return False, "ttl %s, age %ds" % (ttl, age)


def log(**fields):
    # One JSON object per line: Cloud Logging indexes it as a structured entry.
    print(json.dumps(fields), flush=True)


def call(method, url, token=None, metadata=False):
    request = urllib.request.Request(url, method=method)
    if metadata:
        request.add_header("Metadata-Flavor", "Google")
    if token:
        request.add_header("Authorization", "Bearer " + token)
    with urllib.request.urlopen(request, timeout=60) as response:
        return json.loads(response.read() or b"{}")


BUSY = "CLUSTER_ALREADY_HAS_OPERATION"


def sweep(call=call):
    project = os.environ["REAPER_PROJECT"]
    dry_run = os.environ.get("REAPER_DRY_RUN", "") not in ("", "0")
    max_age = int(os.environ.get("REAPER_MAX_AGE_SECONDS", DEFAULT_MAX_AGE_SECONDS))
    token = call("GET", METADATA_TOKEN, metadata=True)["access_token"]
    listing = call("GET", "%s/projects/%s/locations/-/clusters" % (CONTAINER, project), token)
    now = datetime.datetime.now(datetime.timezone.utc)
    failed = False
    if listing.get("missingZones"):
        log(severity="ERROR", event="missing-zones", zones=listing["missingZones"])
        failed = True
    clusters = listing.get("clusters", [])
    deleted = kept = deferred = 0
    for cluster in clusters:
        name, location = cluster.get("name"), cluster.get("location")
        delete, reason = decide(cluster, now, max_age)
        if not delete:
            kept += 1
            log(severity="INFO", event="keep", cluster=name, location=location, reason=reason)
            continue
        url = "%s/projects/%s/locations/%s/clusters/%s" % (CONTAINER, project, location, name)
        if dry_run:
            deleted += 1
            log(severity="NOTICE", event="would-delete", cluster=name, location=location, reason=reason)
            continue
        try:
            operation = call("DELETE", url, token)
            deleted += 1
            log(severity="NOTICE", event="delete", cluster=name, location=location, reason=reason,
                operation=operation.get("name"))
        except urllib.error.HTTPError as error:
            body = error.read().decode("utf-8", "replace")[:500]
            if error.code == 400 and BUSY in body:
                deferred += 1
                log(severity="WARNING", event="deferred", cluster=name, location=location, reason=reason,
                    detail="an operation is in flight; the next tick deletes it")
                continue
            failed = True
            log(severity="ERROR", event="delete-refused", cluster=name, location=location,
                reason=reason, http=error.code, body=body)
    log(severity="ERROR" if failed else "INFO", event="sweep", project=project, dry_run=dry_run,
        clusters=len(clusters), deleted=deleted, kept=kept, deferred=deferred, failed=failed)
    return 1 if failed else 0


def self_test():
    now = datetime.datetime(2026, 12, 16, 12, 0, tzinfo=datetime.timezone.utc)
    epoch = int(now.timestamp())
    hour = 3600

    def at(seconds_ago):
        return (now - datetime.timedelta(seconds=seconds_ago)).isoformat().replace("+00:00", "Z")

    cases = [
        ("young, future ttl", dict(createTime=at(60), resourceLabels={"ttl": str(epoch + hour)}), False),
        ("fractional createTime", dict(createTime="2026-12-16T11:59:00.123456Z",
                                       resourceLabels={"ttl": str(epoch + hour)}), False),
        ("no labels at all", dict(createTime=at(60)), True),
        ("labels without ttl", dict(createTime=at(60), resourceLabels={"owner": "x"}), True),
        ("ttl already passed", dict(createTime=at(60), resourceLabels={"ttl": "1"}), True),
        ("ttl exactly now", dict(createTime=at(60), resourceLabels={"ttl": str(epoch)}), True),
        ("ttl not a number", dict(createTime=at(60), resourceLabels={"ttl": "4h"}), True),
        ("ttl empty", dict(createTime=at(60), resourceLabels={"ttl": ""}), True),
        ("older than 4h, far ttl", dict(createTime=at(4 * hour), resourceLabels={"ttl": str(epoch + 99 * hour)}), True),
        ("just under 4h", dict(createTime=at(4 * hour - 1), resourceLabels={"ttl": str(epoch + hour)}), False),
        ("createTime missing", dict(resourceLabels={"ttl": str(epoch + hour)}), True),
        ("createTime garbage", dict(createTime="yesterday", resourceLabels={"ttl": str(epoch + hour)}), True),
        ("already stopping", dict(status="STOPPING", createTime=at(9 * hour)), False),
    ]
    bad = 0
    for label, cluster, want in cases:
        got, reason = decide(cluster, now, DEFAULT_MAX_AGE_SECONDS)
        status = "ok" if got == want else "WRONG"
        bad += got != want
        print("%-5s %-24s delete=%-5s %s" % (status, label, got, reason))
    # Negative control: the table above must be able to fail. A decide() that keeps everything
    # (the forgotten-reaper defect) and one that deletes everything must each be caught.
    for defect in (lambda c, n, m: (False, "planted keep-all"), lambda c, n, m: (True, "planted delete-all")):
        if all(defect(c, now, DEFAULT_MAX_AGE_SECONDS)[0] == w for _, c, w in cases):
            print("WRONG negative control: a planted defect passed the table")
            bad += 1
    # The dry run lists and decides, and never sends a DELETE; the live sweep does send one.
    listing = {"clusters": [dict(name="old", location="z", createTime=at(5 * hour), resourceLabels={"ttl": "1"})]}
    for dry, want in (("1", []), ("", ["DELETE"])):
        sent = []
        def fake(method, url, token=None, metadata=False):
            sent.append(method)
            return {"access_token": "t"} if metadata else listing if method == "GET" else {"name": "op"}
        os.environ.update(REAPER_PROJECT="p", REAPER_DRY_RUN=dry)
        sweep(call=fake)
        if [m for m in sent if m == "DELETE"] != want:
            print("WRONG dry_run=%r sent %s" % (dry, sent))
            bad += 1
    # A busy cluster defers and the sweep still succeeds; any other refusal fails it.
    for code, body, want in ((400, '{"error":{"status":"FAILED_PRECONDITION","details":[{"reason":"%s"}]}}' % BUSY, 0),
                             (403, '{"error":{"status":"PERMISSION_DENIED"}}', 1),
                             (400, '{"error":{"status":"FAILED_PRECONDITION"}}', 1)):
        def refusing(method, url, token=None, metadata=False):
            if method == "DELETE":
                raise urllib.error.HTTPError(url, code, "refused", None, io.BytesIO(body.encode()))
            return {"access_token": "t"} if metadata else listing
        os.environ.update(REAPER_PROJECT="p", REAPER_DRY_RUN="")
        got = sweep(call=refusing)
        if got != want:
            print("WRONG refusal http=%d body=%s exited %d, want %d" % (code, body, got, want))
            bad += 1
    print("self-test:", "PASS" if bad == 0 else "FAIL (%d)" % bad)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(self_test() if sys.argv[1:] == ["--self-test"] else sweep())
