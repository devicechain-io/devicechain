# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""GKE sandbox reaper: delete every cluster in ONE project whose ttl label is missing, invalid or past.

Runs as a Cloud Run job under its own keyless service account (the metadata server issues its
token); Cloud Scheduler starts it on a fixed cadence. It needs no gcloud and no third-party package,
so the job runs a pinned stock Python image with this file passed as its program text.

A cluster is DELETED when any of these holds, and kept only when none does:
  - it has no `ttl` label, or the label is not a whole number of epoch seconds;
  - its ttl has passed;
  - its ttl grants more than REAPER_MAX_TTL_SECONDS (default 8 hours) past the cluster's createTime,
    plus a fixed allowance for clock skew between whoever wrote the label and GKE.
A valid ttl is the authority on a cluster's life: no cluster is deleted for its age alone, so a run
that labelled its clusters with the ttl it needs is never cut short by a ceiling it could not see.
The ceiling bounds what a ttl may grant instead, so a far-future label cannot keep a cluster forever.
Unreadable labels resolve toward deletion: a reaper that keeps what it cannot understand is the one
that gets forgotten. A cluster already STOPPING is left to finish.

The LISTING must be whole before anything is deleted. A listing that reports unreachable zones, or
holds any entry without a name, a location or a readable createTime, deletes NOTHING and fails the
execution: a partial view of the project is no basis for deciding what is unowned in it. Every
decision is made before the first DELETE is sent.

Scope. The job reaps exactly one project, REAPER_PROJECT, fixed in the IaC, and its service account's
grants exist only in that project, so it cannot delete a cluster anywhere else even if misconfigured.
Inside the project every cluster is in scope BY DESIGN: the project is a throwaway sandbox that nobody
may use for anything that must survive (the fleet-s0 harness refuses to run in it unless it carries
the label fleet-s0=throwaway). The job does not re-check that label itself, because reading project
labels needs resourcemanager.projects.get, which its role does not hold.

The run exits non-zero when the listing was not whole or a delete was refused, so a failed sweep is a
failed job execution, not a quiet log line; the next tick retries. The one refusal that is not a
failure is GKE's CLUSTER_ALREADY_HAS_OPERATION: the cluster is busy (most often still being created),
and the delete is logged as `deferred` and sent again next tick. Counting it as a failure would fail
every tick that meets a cluster mid-create, and a reaper that fails routinely is one whose failures
stop being read.

  python3 reaper.py               sweep REAPER_PROJECT (inside the job)
  REAPER_DRY_RUN=1 python3 reaper.py
                                  the same sweep, read-only: logs `would-delete`, deletes nothing
                                  (e.g. `gcloud run jobs execute gke-reaper --update-env-vars REAPER_DRY_RUN=1`)
  python3 reaper.py --self-test   the decision table, the listing guard and the dry run, offline
"""
import datetime
import io
import json
import os
import re
import sys
import urllib.error
import urllib.request

CONTAINER = "https://container.googleapis.com/v1"
METADATA_TOKEN = (
    "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
)
DEFAULT_MAX_TTL_SECONDS = 8 * 3600
# The ceiling the job accepts, as main.tf validates it: below an hour every live run would be reaped,
# above eight hours a forgotten cluster bills all day. Out of range is a refusal, never a clamp.
MIN_MAX_TTL_SECONDS, MAX_MAX_TTL_SECONDS = 3600, 8 * 3600
# A GKE cluster name or location: these are interpolated into the DELETE URL.
NAME = re.compile(r"[a-z][a-z0-9-]*\Z")
# Allowance for the label writer's clock running ahead of GKE's when the ceiling is checked.
SKEW_SECONDS = 300
BUSY = "CLUSTER_ALREADY_HAS_OPERATION"


class ListingInvalid(Exception):
    """The listing is not a whole, readable view of the project: delete nothing."""


def parse_time(text):
    # GKE returns RFC 3339 with a Z suffix and sometimes fractional seconds.
    return datetime.datetime.fromisoformat(text.replace("Z", "+00:00"))


def validate(listing):
    """Return the clusters of a whole listing, or raise ListingInvalid."""
    if not isinstance(listing, dict):
        raise ListingInvalid("listing is not an object")
    if listing.get("missingZones", []) != []:
        raise ListingInvalid("zones unreachable: %s" % listing["missingZones"])
    # The clusters list is not paged today; a page token would mean this is only part of it.
    if listing.get("nextPageToken"):
        raise ListingInvalid("listing is paged: only its first page was read")
    clusters = listing.get("clusters", [])
    if not isinstance(clusters, list):
        raise ListingInvalid("clusters is not a list")
    for index, cluster in enumerate(clusters):
        if not isinstance(cluster, dict):
            raise ListingInvalid("entry %d is not an object" % index)
        for field in ("name", "location", "createTime"):
            if not isinstance(cluster.get(field), str) or not cluster[field]:
                raise ListingInvalid("entry %d has no %s" % (index, field))
        for field in ("name", "location"):
            if not NAME.match(cluster[field]):
                raise ListingInvalid("entry %d has a %s that is not a GKE name: %r" % (index, field, cluster[field]))
        try:
            created = parse_time(cluster["createTime"])
        except ValueError:
            raise ListingInvalid("entry %d (%s) has an unreadable createTime" % (index, cluster["name"]))
        if created.tzinfo is None:
            raise ListingInvalid("entry %d (%s) has a createTime with no zone" % (index, cluster["name"]))
        # GKE omits the key when a cluster has no labels; an explicit null is not a view it gives.
        labels = cluster.get("resourceLabels", {})
        if not isinstance(labels, dict) or not all(isinstance(v, str) for v in labels.values()):
            raise ListingInvalid("entry %d (%s) has malformed labels" % (index, cluster["name"]))
    return clusters


def decide(cluster, now, max_ttl_seconds):
    """Return (delete, reason) for one entry of a VALIDATED listing."""
    if cluster.get("status") == "STOPPING":
        return False, "already stopping"
    created = parse_time(cluster["createTime"])
    age = (now - created).total_seconds()
    ttl = (cluster.get("resourceLabels") or {}).get("ttl")
    if ttl is None:
        return True, "no ttl label"
    if not (ttl.isascii() and ttl.isdigit()):
        return True, "ttl %r is not epoch seconds" % ttl
    granted = int(ttl) - created.timestamp()
    if granted > max_ttl_seconds + SKEW_SECONDS:
        return True, "ttl %s grants %ds past createTime, above the %ds ceiling" % (ttl, granted, max_ttl_seconds)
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


def sweep(call=call, now=None):
    project = os.environ.get("REAPER_PROJECT", "")
    dry_run = os.environ.get("REAPER_DRY_RUN", "") not in ("", "0")
    if not NAME.match(project):
        log(severity="ERROR", event="config-invalid", project=project, detail="REAPER_PROJECT is not a project id")
        log(severity="ERROR", event="sweep", project=project, dry_run=dry_run, clusters=None,
            deleted=0, kept=0, deferred=0, failed=True)
        return 1
    ceiling = os.environ.get("REAPER_MAX_TTL_SECONDS", str(DEFAULT_MAX_TTL_SECONDS))
    if not (ceiling.isascii() and ceiling.isdigit() and
            MIN_MAX_TTL_SECONDS <= int(ceiling) <= MAX_MAX_TTL_SECONDS):
        log(severity="ERROR", event="config-invalid", project=project,
            detail="REAPER_MAX_TTL_SECONDS %r is not between %d and %d" % (ceiling, MIN_MAX_TTL_SECONDS, MAX_MAX_TTL_SECONDS))
        log(severity="ERROR", event="sweep", project=project, dry_run=dry_run, clusters=None,
            deleted=0, kept=0, deferred=0, failed=True)
        return 1
    max_ttl = int(ceiling)
    token = call("GET", METADATA_TOKEN, metadata=True)["access_token"]
    listing = call("GET", "%s/projects/%s/locations/-/clusters" % (CONTAINER, project), token)
    now = now or datetime.datetime.now(datetime.timezone.utc)
    try:
        clusters = validate(listing)
    except ListingInvalid as error:
        log(severity="ERROR", event="listing-invalid", project=project, detail=str(error))
        log(severity="ERROR", event="sweep", project=project, dry_run=dry_run, clusters=None,
            deleted=0, kept=0, deferred=0, failed=True)
        return 1
    # Every decision before the first DELETE: nothing is deleted on a view that turns out partial.
    decisions = [(cluster,) + decide(cluster, now, max_ttl) for cluster in clusters]
    failed = False
    deleted = kept = deferred = 0
    for cluster, delete, reason in decisions:
        name, location = cluster["name"], cluster["location"]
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
    ceiling = DEFAULT_MAX_TTL_SECONDS

    def at(seconds_ago):
        return (now - datetime.timedelta(seconds=seconds_ago)).isoformat().replace("+00:00", "Z")

    def c(created_ago, ttl=None, **extra):
        labels = {} if ttl is None else {"ttl": ttl}
        return dict(name="c", location="z", createTime=at(created_ago), resourceLabels=labels, **extra)

    cases = [
        ("young, future ttl", c(60, str(epoch + hour)), False),
        ("fractional createTime", dict(c(60, str(epoch + hour)), createTime="2026-12-16T11:59:00.123456Z"), False),
        ("no labels at all", dict(name="c", location="z", createTime=at(60)), True),
        ("labels without ttl", dict(c(60), resourceLabels={"owner": "x"}), True),
        ("ttl already passed", c(60, "1"), True),
        ("ttl exactly now", c(60, str(epoch)), True),
        ("ttl not a number", c(60, "4h"), True),
        ("ttl empty", c(60, ""), True),
        ("ttl non-ascii digits", c(60, "\u00b2"), True),
        # A live run: older than the old 4-hour cap, ttl still ahead and within the ceiling -> KEPT.
        ("5h old, valid ttl", c(5 * hour, str(epoch + hour)), False),
        ("near ceiling, ttl ahead", c(ceiling - 60, str(epoch + 60)), False),
        ("ttl within skew of ceiling", c(60, str(epoch - 60 + ceiling + SKEW_SECONDS)), False),
        ("ttl past ceiling + skew", c(60, str(epoch - 60 + ceiling + SKEW_SECONDS + 1)), True),
        ("far-future ttl", c(60, str(epoch + 99 * hour)), True),
        ("already stopping", c(9 * hour, None, status="STOPPING"), False),
    ]
    bad = 0
    for label, cluster, want in cases:
        got, reason = decide(cluster, now, ceiling)
        status = "ok" if got == want else "WRONG"
        bad += got != want
        print("%-5s %-28s delete=%-5s %s" % (status, label, got, reason))
    # Negative control: the table above must be able to fail. A decide() that keeps everything
    # (the forgotten-reaper defect) and one that deletes everything must each be caught.
    for defect in (lambda c, n, m: (False, "planted keep-all"), lambda c, n, m: (True, "planted delete-all")):
        if all(defect(c, now, ceiling)[0] == w for _, c, w in cases):
            print("WRONG negative control: a planted defect passed the table")
            bad += 1

    def run(listing, dry="", refuse=None, ceiling=None, project="p"):
        sent = []

        def fake(method, url, token=None, metadata=False):
            sent.append((method, url.rsplit("/", 1)[-1]))
            if metadata:
                return {"access_token": "t"}
            if method == "GET":
                return listing
            if refuse:
                raise urllib.error.HTTPError(url, refuse[0], "refused", None, io.BytesIO(refuse[1].encode()))
            return {"name": "op"}
        os.environ.update(REAPER_PROJECT=project, REAPER_DRY_RUN=dry)
        os.environ.pop("REAPER_MAX_TTL_SECONDS", None)
        if ceiling is not None:
            os.environ["REAPER_MAX_TTL_SECONDS"] = ceiling
        try:
            rc = sweep(call=fake, now=now)
        finally:
            os.environ.pop("REAPER_MAX_TTL_SECONDS", None)
        return rc, [n for m, n in sent if m == "DELETE"]

    def expired(name):
        return dict(name=name, location="z", createTime=at(600), resourceLabels={"ttl": "1"})

    mixed = {"clusters": [expired("old"), dict(expired("live"), resourceLabels={"ttl": str(epoch + hour)}),
                          dict(expired("bare"), resourceLabels={})]}
    # The dry run makes the same selection as the live sweep and sends no DELETE.
    rc_live, live = run(mixed)
    rc_dry, dry = run(mixed, dry="1")
    if (rc_live, sorted(live)) != (0, ["bare", "old"]) or (rc_dry, dry) != (0, []):
        print("WRONG live sweep deleted %s (rc %d); dry run deleted %s (rc %d)" % (live, rc_live, dry, rc_dry))
        bad += 1
    # A listing that is not whole deletes NOTHING, though it names clusters that would be deleted.
    partial = [
        ("unreachable zones", dict(mixed, missingZones=["us-east1-b"])),
        ("entry without a name", {"clusters": [expired("old"), dict(location="z", createTime=at(60))]}),
        ("entry without createTime", {"clusters": [expired("old"), dict(name="x", location="z")]}),
        ("unreadable createTime", {"clusters": [expired("old"), dict(expired("x"), createTime="yesterday")]}),
        ("entry not an object", {"clusters": [expired("old"), "x"]}),
        ("label value not a string", {"clusters": [expired("old"), dict(expired("x"), resourceLabels={"ttl": 5})]}),
        ("missingZones null", dict(mixed, missingZones=None)),
        ("paged listing", dict(mixed, nextPageToken="p2")),
        ("labels null", {"clusters": [expired("old"), dict(expired("x"), resourceLabels=None)]}),
        ("name with a slash", {"clusters": [expired("old"), expired("x/../y")]}),
        ("location with a query", {"clusters": [expired("old"), dict(expired("x"), location="z?a=b")]}),
        ("clusters not a list", {"clusters": {"old": expired("old")}}),
        ("listing not an object", [expired("old")]),
    ]
    for label, listing in partial:
        rc, sent = run(listing)
        if rc != 1 or sent:
            print("WRONG %s: rc %d, deleted %s (want rc 1, nothing deleted)" % (label, rc, sent))
            bad += 1
    # A ceiling outside one to eight hours is a refusal before any call: 0 would reap every live run.
    for ceiling in ("0", "3599", "28801", "", "8h", "-1"):
        rc, sent = run(mixed, ceiling=ceiling)
        if rc != 1 or sent:
            print("WRONG ceiling %r: rc %d, deleted %s (want rc 1, nothing deleted)" % (ceiling, rc, sent))
            bad += 1
    # At the bounds the ceiling is honoured: at one hour the live entry's ttl (an hour from a cluster
    # ten minutes old) grants more than the ceiling, so it goes too.
    for ceiling, want in (("3600", ["bare", "live", "old"]), ("28800", ["bare", "old"])):
        rc, sent = run(mixed, ceiling=ceiling)
        if rc != 0 or sorted(sent) != want:
            print("WRONG ceiling %r at the bound: rc %d, deleted %s" % (ceiling, rc, sent))
            bad += 1
    # A project that is not a project id goes into every URL: refused before any call.
    for project in ("", "p/../q", "P"):
        rc, sent = run(mixed, project=project)
        if rc != 1 or sent:
            print("WRONG project %r: rc %d, deleted %s (want rc 1, nothing deleted)" % (project, rc, sent))
            bad += 1
    # A busy cluster defers and the sweep still succeeds; any other refusal fails it.
    for code, body, want in ((400, '{"error":{"status":"FAILED_PRECONDITION","details":[{"reason":"%s"}]}}' % BUSY, 0),
                             (403, '{"error":{"status":"PERMISSION_DENIED"}}', 1),
                             (400, '{"error":{"status":"FAILED_PRECONDITION"}}', 1)):
        got, _ = run({"clusters": [expired("old")]}, refuse=(code, body))
        if got != want:
            print("WRONG refusal http=%d body=%s exited %d, want %d" % (code, body, got, want))
            bad += 1
    print("self-test:", "PASS" if bad == 0 else "FAIL (%d)" % bad)
    return 1 if bad else 0


if __name__ == "__main__":
    sys.exit(self_test() if sys.argv[1:] == ["--self-test"] else sweep())
