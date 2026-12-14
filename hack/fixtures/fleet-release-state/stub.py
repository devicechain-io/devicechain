# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

"""Loopback GKE and Compute APIs for the retained fleet fixture."""

import json
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, HTTPServer
from threading import Thread
from urllib.parse import urlsplit

TOKEN = "fleet-release-fixture-token"


@contextmanager
def google_stub(inputs, capture=False):
    project, zone, name = (inputs[key] for key in ("project_id", "location", "cluster_name"))
    parent = f"/v1/projects/{project}/locations/{zone}"
    clusters = f"{parent}/clusters"
    cluster_path = f"{clusters}/{name}"
    pools_path = f"{cluster_path}/nodePools"
    compute_path = f"/compute/v1/projects/{project}/zones/{zone}"
    pools = {}
    operations = {}
    compute_reads = set()
    failures = []
    cluster = None

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def operation(self, name):
            op = {"name": name, "status": "DONE", "zone": zone, "location": zone}
            operations[f"{parent}/operations/{name}"] = op
            return op

        def route(self, path):
            nonlocal cluster
            method = self.command
            if self.headers.get("Authorization") != f"Bearer {TOKEN}":
                raise ValueError("missing dummy token")
            if method == "POST":
                body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
                if path == clusters and cluster is None and body["cluster"]["name"] == name:
                    cluster = body["cluster"]
                    pools["default-pool"] = {"name": "default-pool"}
                    cluster.update(location=zone, zone=zone, locations=[zone], status="RUNNING")
                    cluster.setdefault("networkConfig", {}).setdefault("network", "default")
                    return self.operation("create-cluster")
                if path == pools_path and cluster is not None and "default-pool" not in pools:
                    pool = body["nodePool"]
                    pool_name = pool["name"]
                    if pool_name in {"database", "services"} and pool_name not in pools:
                        group_url = f"https://www.googleapis.com{compute_path}/instanceGroupManagers/{pool_name}"
                        pool.update(status="RUNNING", locations=[zone], instanceGroupUrls=[group_url])
                        pools[pool_name] = pool
                        return self.operation(f"create-{pool_name}")
            if method == "DELETE" and path == f"{pools_path}/default-pool" and "default-pool" in pools:
                del pools["default-pool"]
                return self.operation("delete-default-pool")
            if method == "GET":
                if path in operations:
                    return operations[path]
                if path == cluster_path:
                    if cluster is None:
                        return {"error": {"code": 404, "message": "Cluster not found"}}, 404
                    return dict(cluster, nodePools=list(pools.values()))
                if path == pools_path and cluster is not None:
                    return {"nodePools": list(pools.values())}
                if path in {f"{pools_path}/database", f"{pools_path}/services"} and cluster is not None:
                    pool = pools.get(path.rsplit("/", 1)[1])
                    if pool is None:
                        return {"error": {"code": 404, "message": "Node pool not found"}}, 404
                    return pool
                if path == f"{compute_path}/instanceGroupManagers":
                    compute_reads.update(pools)
                    return {"items": [
                        {"name": pool_name, "targetSize": pool["initialNodeCount"],
                         "selfLink": pool["instanceGroupUrls"][0],
                         "instanceGroup": f"https://www.googleapis.com{compute_path}/instanceGroups/{pool_name}"}
                        for pool_name, pool in pools.items() if pool_name != "default-pool"
                    ]}
            raise ValueError("unexpected request")

        def respond(self):
            path = urlsplit(self.path).path
            try:
                body = self.route(path)
                status = 200
                if isinstance(body, tuple):
                    body, status = body
            except (KeyError, TypeError, ValueError) as error:
                message = f"{self.command} {path}: {error}"
                failures.append(message)
                status = 400
                body = {"error": {"code": status, "message": message}}
            encoded = json.dumps(body).encode()
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(encoded)))
            self.end_headers()
            self.wfile.write(encoded)

        do_GET = do_POST = do_DELETE = do_PATCH = do_PUT = respond

    with HTTPServer(("127.0.0.1", 0), Handler) as server:
        worker = Thread(target=server.serve_forever)
        worker.start()
        try:
            yield f"http://127.0.0.1:{server.server_port}"
        finally:
            server.shutdown()
            worker.join()
            if failures:
                raise ValueError("stub rejected " + "; ".join(failures))
            if capture and compute_reads != {"database", "services"}:
                raise ValueError(f"capture did not read both Compute instance groups: {sorted(compute_reads)}")
