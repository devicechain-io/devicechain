// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { checkVersionShots, parseLock, validateManifest, versionLocks } from './fetch-guide-assets.mjs';

test('parseLock accepts one full sha and rejects anything else', () => {
  const sha = 'a'.repeat(40);
  assert.equal(parseLock(`${sha}\n`), sha);
  for (const bad of ['', 'main', 'abc123', `${sha}\n${sha}`, 'A'.repeat(40)]) {
    assert.throws(() => parseLock(bad), bad);
  }
});

test('validateManifest requires schemaVersion 1 and a shots object', () => {
  validateManifest({ schemaVersion: 1, shots: {} });
  for (const bad of [null, {}, { schemaVersion: 2, shots: {} }, { schemaVersion: 1 }, { schemaVersion: 1, shots: [] }]) {
    assert.throws(() => validateManifest(bad));
  }
});

const OLD = 'a'.repeat(40);
const NEW = 'b'.repeat(40);
// What each guide-assets commit holds: the newer one gained a shot and lost one.
const SETS = { [OLD]: { list: {}, 'old-tab': {} }, [NEW]: { list: {}, 'new-tab': {} } };

async function docsTree(t, released, { spanishOld = 'old-tab' } = {}) {
  const root = await mkdtemp(path.join(tmpdir(), 'guide-locks-'));
  t.after(() => rm(root, { recursive: true, force: true }));
  const put = async (name, text) => {
    await mkdir(path.dirname(path.join(root, name)), { recursive: true });
    await writeFile(path.join(root, name), text);
  };
  const page = id => `# A page\n\n<GuideShot id="list" alt="x" />\n<GuideShot\n  id="${id}"\n  alt="y"\n/>\n`;
  await put('guide-assets.lock', `${NEW}\n`);
  await put('guide-assets.versions.json', JSON.stringify(released));
  await put('versions.json', '["2.0"]');
  await put('docs/user-guide/a.md', page('new-tab'));
  await put('versioned_docs/version-2.0/user-guide/a.md', page('old-tab'));
  await put('i18n/es/docusaurus-plugin-content-docs/current/a.md', page('new-tab'));
  await put('i18n/es/docusaurus-plugin-content-docs/version-2.0/a.md', page(spanishOld));
  return root;
}

async function checkAll(root) {
  for (const [version, sha] of Object.entries(await versionLocks(root))) {
    await checkVersionShots(root, version, SETS[sha]);
  }
}

test('each docs version is checked against its own commit', async t => {
  await checkAll(await docsTree(t, { '2.0': OLD }));
});

test('a released version with the wrong commit fails and names the page and the shot', async t => {
  const root = await docsTree(t, { '2.0': NEW });
  await assert.rejects(checkAll(root), /version 2\.0 [^]*version-2\.0\/user-guide\/a\.md: old-tab/);
});

test('a translated page is checked too', async t => {
  const root = await docsTree(t, { '2.0': OLD }, { spanishOld: 'new-tab' });
  await assert.rejects(checkAll(root), /i18n\/es\/[^]*: new-tab/);
});

test('a published version without a commit fails', async t => {
  await assert.rejects(versionLocks(await docsTree(t, {})), /no commit for 2\.0/);
});

test('every published version of this repository has a commit', async () => {
  await versionLocks(path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..'));
});
