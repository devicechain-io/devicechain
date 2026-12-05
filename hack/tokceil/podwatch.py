#!/usr/bin/env python3
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
"""Collect workload lifetimes from a pod LIST resourceVersion through an end marker."""

import json
import subprocess
import sys
from datetime import datetime
from pathlib import Path


AREA = "devicechain.io/functional-area"
MARKER = "devicechain.io/tokceil-watch-end"


def inventory(initial, events, areas, marker):
    pods, current = {}, {}
    complete = False

    def observe(pod, event):
        metadata = pod["metadata"]
        area = metadata.get("labels", {}).get(AREA)
        if area not in areas:
            return
        uid = metadata["uid"]
        status = next((item for item in pod.get("status", {}).get("containerStatuses", [])
                       if item["name"] == area), {})
        state = status.get("state", {})
        running = state.get("running") or {}
        terminated = state.get("terminated") or {}
        started = (running or terminated).get("startedAt")
        started = int(datetime.fromisoformat(started.replace("Z", "+00:00")).timestamp()) if started else None
        restarts = status.get("restartCount", 0)
        key = (uid, started, restarts, status.get("containerID"))
        retired = event == "DELETED" or bool(metadata.get("deletionTimestamp") or terminated)
        previous = current.get(uid)
        born = event == "ADDED" if previous is None else pods[previous]["born"]
        if previous is not None and previous != key:
            if previous[1] is None and previous[2] == restarts and not pods[previous]["retired"]:
                del pods[previous]  # The Pending pod became an observable process.
            else:
                pods[previous]["retired"] = True
        if born and previous is None and restarts > 0:
            pods[uid, None, restarts - 1, None] = {
                "uid": uid, "area": area, "started": None, "restarts": restarts - 1,
                "container_id": None, "retired": True, "born": True,
            }
        retired |= pods.get(key, {}).get("retired", False)
        pods[key] = {"uid": uid, "area": area, "started": started, "restarts": restarts,
                     "container_id": key[-1], "retired": retired, "born": born}
        current[uid] = key

    for pod in initial["items"]:
        observe(pod, "INITIAL")
    for event in events:
        kind, pod = event["type"], event["object"]
        if kind == "BOOKMARK":
            continue
        if kind not in {"ADDED", "MODIFIED", "DELETED"}:
            break
        observe(pod, kind)
        if kind == "MODIFIED" and pod["metadata"].get("annotations", {}).get(MARKER) == marker:
            complete = True
            break
    return {"complete": complete, "pods": list(pods.values())}


def main():
    initial_path, areas, marker, request, *command = sys.argv[1:]
    initial = json.loads(Path(initial_path).read_text(encoding="utf-8"))
    version = initial["metadata"]["resourceVersion"]
    url = f"{request}&watch=true&resourceVersion={version}&timeoutSeconds=3600"
    with subprocess.Popen([*command, "get", "--raw", url], stdout=subprocess.PIPE, text=True, encoding="utf-8") as watch:
        try:
            result = inventory(initial, (json.loads(line) for line in watch.stdout), json.loads(areas), marker)
        finally:
            watch.terminate()
    print(json.dumps(result))


if __name__ == "__main__":
    main()
