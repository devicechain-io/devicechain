#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0
#
# The checks of a release candidate that used to need a person, in a real browser against a RUNNING instance:
#   phone      the main pages and the menu at 390 and 360 pixels: no sideways scroll, nothing cut off, no error
#   assistant  MCP Inspector signs in as a member and shows the three views; an approver approves a proposal
#   solution   a solution from a description, from the draft to "ready as a draft", with a stand-in AI provider
#
#   hack/ui-check.sh CONFIG CA OUT            run the three checks
#   hack/ui-check.sh CONFIG CA OUT controls   then break five things, one at a time; each must turn its check red
#   hack/ui-check.sh selftest                 the judges against recorded good and bad evidence; needs node, no instance
#
# CONFIG is a private JSON file (hack/ui-check/config.example.json); it holds sign-ins, so keep it mode 600 and out of
# the tree. CA is the instance's CA certificate, `ca.crt` of the Secret devicechain-tls. OUT gets results.json and the
# screenshots. The AI provider must hold NO key: the run gives it a made-up one and an address of its own, and puts both
# back. A real provider is checked by ai-live-nightly. Run it where the cluster's Docker is; the browser stays in a
# container on the network DC_UICHECK_NETWORK (default: kind).
set -euo pipefail

here=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
if [ "${1:-}" = selftest ] && [ $# = 1 ]; then exec node "$here/ui-check/selftest.cjs"; fi
[ $# -ge 3 ] && [ $# -le 4 ] || { sed -n '5,24p' "$0" >&2; exit 2; }
config=$(realpath "$1"); ca=$(realpath "$2"); mkdir -p "$3"; out=$(realpath "$3"); mode=${4:-}
[ -z "$mode" ] || [ "$mode" = controls ] || { echo "ui-check: unknown mode $mode" >&2; exit 2; }
[ -s "$config" ] && [ -s "$ca" ] || { echo "ui-check: CONFIG and CA must be files with content" >&2; exit 2; }

image=mcr.microsoft.com/playwright:v1.66.1-noble
name=dc-ui-check-$$
# The container writes as root; the pictures belong to whoever started this.
trap 'docker exec "$name" chown -R "$(id -u):$(id -g)" /out >/dev/null 2>&1 || true; docker rm -f "$name" >/dev/null 2>&1 || true' EXIT
docker run -d --name "$name" --network "${DC_UICHECK_NETWORK:-kind}" \
  -v "$here/ui-check:/check:ro" -v "$config:/config.json:ro" -v "$ca:/ca.crt:ro" -v "$out:/out" \
  -e NODE_EXTRA_CA_CERTS=/ca.crt -e NODE_PATH=/tools/node_modules "$image" sleep infinity >/dev/null
docker exec "$name" npm install --prefix /tools --no-audit --no-fund --loglevel=error \
  playwright@1.66.1 @modelcontextprotocol/inspector@2.21.0

# One run is one Inspector, so every run signs in and asks for consent again.
run() { # PLANT
  docker exec -i -e PLANT="$1" "$name" bash -s <<'IN'
set -euo pipefail
export MCP_INSPECTOR_API_TOKEN=$(node -p 'require("crypto").randomBytes(24).toString("hex")')
export STANDIN_HOST=$(hostname -I | tr ' ' '\n' | grep -m1 -F .)
node -e 'const c = require("/config.json"); require("fs").writeFileSync("/tmp/servers.json", JSON.stringify({ mcpServers: {
  devicechain: { type: "streamable-http", url: c.base + "/api/mcp", oauth: { clientId: c.oauthClient, scopes: c.scopes } } } }))'
HOST=127.0.0.1 MCP_AUTO_OPEN_ENABLED=false setsid /tools/node_modules/.bin/mcp-inspector --web --catalog /tmp/servers.json >/tmp/inspector.log 2>&1 &
inspector=$!
trap 'kill -- -$inspector 2>/dev/null || true' EXIT
for _ in $(seq 1 60); do (exec 3<>/dev/tcp/127.0.0.1/6274) 2>/dev/null && break; sleep 1; done
out=/out${PLANT:+/planted-$PLANT}
rm -f "$out/results.json"
node /check/run.cjs /config.json "$out" $PLANT
IN
}

red=0
run '' || red=1
[ "$mode" = controls ] || exit "$red"

# plant | the check that must fail. It counts only when the same check was green in the run without a plant.
while IFS='|' read -r plant wanted; do
  echo "== planted: $plant"
  run "$plant" </dev/null >/dev/null 2>&1 && status=0 || status=$?
  if [ "$status" -ne 0 ] && docker exec "$name" \
    node /check/selftest.cjs turned-red "$wanted" /out/results.json "/out/planted-$plant/results.json"; then
    echo "ok   turned red: $wanted"
  else
    echo "FAIL the planted fault was not noticed (exit $status), expected: $wanted"; red=1
  fi
done <<'PLANTS'
phone-wide|does not scroll sideways
phone-cut|nothing is cut off
assistant-alarm|device status names the device
assistant-unapproved|Check status says Approved
solution-no-limit|the draft fills in the form
PLANTS
exit "$red"
