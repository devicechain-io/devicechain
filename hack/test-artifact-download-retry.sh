#!/usr/bin/env bash
# Copyright The DeviceChain Authors
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail
cd "$(dirname "$0")/.."
tmp=$(mktemp -d)
trap 'rm -f "$tmp"/{sleep,stub.mjs,calls,log}; rmdir "$tmp"' EXIT
printf '#!/usr/bin/env bash\nexit 0\n' >"$tmp/sleep"
chmod +x "$tmp/sleep"
export PATH="$tmp:$PATH" GITHUB_WORKSPACE="$PWD" INPUT_BUNDLE="$tmp/stub.mjs"
export INPUT_NAME=target-fixture INPUT_PATH="$tmp/target" CALLS="$tmp/calls"
cat >"$tmp/stub.mjs" <<'JS'
import { appendFileSync, readFileSync } from 'node:fs';
const { CALLS, CASE } = process.env;
appendFileSync(CALLS, '.');
if (process.env['INPUT_DIGEST-MISMATCH'] !== 'error') throw new Error('Digest check must fail closed');
if (CASE === 'third' && readFileSync(CALLS, 'utf8').length === 3) console.log('downloaded');
else {
  const failure = CASE === 'digest' ? 'Digest validation failed for artifact(s): target-fixture'
    : 'Artifact not found for name: target-fixture';
  console.log(`::error::Unable to download artifact(s): ${failure}`);
  process.exitCode = 1;
}
JS
while read -r scenario status calls message; do
  : >"$CALLS"
  rc=0
  CASE="$scenario" node .github/actions/download-artifact-retry/download.mjs >"$tmp/log" 2>&1 || rc=$?
  if [[ "$rc" != "$status" || $(cat "$CALLS") != "$calls" ]] || ! grep -Fq "$message" "$tmp/log"; then
    echo "--- FAIL: artifact download $scenario (status $rc, calls $(cat "$CALLS"))"
    cat "$tmp/log"
    exit 1
  fi
  echo "--- PASS: artifact download $scenario"
done <<'CASES'
third 0 ... downloaded
missing 1 ... Could not download artifact target-fixture (up to 3 attempts)
digest 1 . Digest validation failed for artifact(s)
CASES
