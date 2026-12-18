#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
# The caller supplies root and k, bound to its disposable kind context.
: "${root:?transport-fixtures.sh needs root}"

python_image="python:3.12-slim@sha256:aa943ce411423c7582288f18707ff66eddcbaeb510502d747a72aeb34f30d159"
mosquitto_image="eclipse-mosquitto:2@sha256:860aeb5d63ce509508f6dcfb2bc8a1c1dd2bc60555b562b45ce90e52d8dabb0f"

deploy_sink() {
  k apply -f - <<EOF
apiVersion: v1
kind: Namespace
metadata:
  name: tokceil-sink
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: echo
  namespace: tokceil-sink
spec:
  replicas: 1
  selector:
    matchLabels: {app: tokceil-sink}
  template:
    metadata:
      labels: {app: tokceil-sink}
    spec:
      automountServiceAccountToken: false
      containers:
        - name: echo
          image: $python_image
          ports: [{name: http, containerPort: 8080}]
          readinessProbe:
            httpGet: {path: /readyz, port: http}
          command: [python3, -I, -u, -c]
          args:
            - |
              import json
              import re
              from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

              receipts = set()

              class Sink(BaseHTTPRequestHandler):
                  def log_message(self, *_):
                      pass

                  def do_GET(self):
                      if self.path == "/readyz":
                          self.send_response(200)
                          self.end_headers()
                      elif self.path.startswith("/ai-receipt/"):
                          receipt = self.path.removeprefix("/ai-receipt/")
                          self.send_response(200 if receipt in receipts else 404)
                          self.end_headers()
                      else:
                          self.receive()

                  def receive(self):
                      size = int(self.headers.get("Content-Length", "0"))
                      if not 0 <= size <= 1024 * 1024:
                          self.send_error(413)
                          return
                      body = self.rfile.read(size)
                      if self.path.startswith("/ai/"):
                          if self.command == "POST" and len(body) == size:
                              receipts.update(re.findall(r"\[tokceil-receipt:([0-9a-f]{32})\]", body.decode(errors="replace")))
                          self.send_response(500)
                          self.end_headers()
                          return
                      if self.path.startswith("/refuse/"):
                          # ChirpStack's INVALID_ARGUMENT: refused, nothing queued.
                          self.send_response(400)
                          self.end_headers()
                          self.wfile.write(b'{"code":3,"message":"refused"}')
                          return
                      print(json.dumps({"method": self.command, "path": self.path,
                                        "body": body.decode(errors="replace")}))
                      self.send_response(200)
                      self.end_headers()
                      self.wfile.write(body)

                  do_POST = do_PUT = do_PATCH = receive

              ThreadingHTTPServer(("0.0.0.0", 8080), Sink).serve_forever()
---
apiVersion: v1
kind: Service
metadata:
  name: echo
  namespace: tokceil-sink
spec:
  selector: {app: tokceil-sink}
  ports: [{name: http, port: 8080, targetPort: http}]
EOF
  k -n tokceil-sink rollout status deployment/echo --timeout=180s
}

deploy_transport_fixtures() {
  deploy_sink
  sed "s|@IMAGE@|$mosquitto_image|" "$root/hack/conformance/mosquitto.yaml" | k apply -f -
  k -n conformance-broker rollout status deployment/mosquitto --timeout=180s
}
