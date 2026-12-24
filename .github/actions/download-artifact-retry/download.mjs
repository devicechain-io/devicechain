// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { spawnSync } from 'node:child_process';
import { resolve } from 'node:path';
const { GITHUB_WORKSPACE: workspace, INPUT_BUNDLE: bundle, INPUT_NAME: name, INPUT_PATH: path } = process.env;
if (!name?.trim() || !path?.trim() || !bundle?.trim()) throw new Error('The artifact name, path and bundle are required');

// A Node action gets the runner's artifact credentials and passes them to the pinned bundle.
const missing = '^::error::Unable to download artifact[(]s[)]: (Artifact not found for name: |No artifacts found for ID: )';
const result = spawnSync('bash', [resolve(workspace, 'hack/ci-retry.sh'), process.execPath, resolve(workspace, bundle)], {
  env: {
    ...process.env,
    CI_RETRY_ATTEMPTS: '3',
    CI_RETRY_TRANSIENT: missing,
    'INPUT_MERGE-MULTIPLE': 'false',
    'INPUT_SKIP-DECOMPRESS': 'false',
    'INPUT_DIGEST-MISMATCH': 'error',
  },
  encoding: 'utf8',
});
if (result.error) throw result.error;
process.stdout.write(result.stdout);
// Keep intermediate misses in the log without annotating a recovered step as an error.
process.stderr.write(result.stderr.replace(new RegExp(missing, 'gm'), 'Unable to download artifact(s): $1'));
if (result.status !== 0) {
  console.error(`::error::Could not download artifact ${name} (up to 3 attempts). See the download log above.`);
  process.exitCode = result.status ?? 1;
}
