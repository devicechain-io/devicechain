// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Fetches the user-guide screenshots into static/img/guide/ (gitignored).
//
// The images live in the public devicechain-io/guide-assets repository, not here.
// docs/guide-assets.lock holds the one commit the living docs are built against, and
// docs/guide-assets.versions.json the commit each released version was cut with, so a
// released page keeps its own pictures when the living guide is photographed again. This
// script downloads exactly those commits, one folder each, checks every page's shots
// against its own version's commit, and refuses to continue on any error, so a build
// never renders against missing, partial or different assets.
import { spawnSync } from 'node:child_process';
import { mkdtemp, mkdir, readdir, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { versionWindow } from './version-window.mjs';

const REPO = 'devicechain-io/guide-assets';
const STAMP = '.commit';

export function parseLock(text) {
  const sha = text.trim();
  if (!/^[0-9a-f]{40}$/.test(sha)) {
    throw new Error(`guide-assets.lock must hold one 40-character commit sha, got ${JSON.stringify(sha)}`);
  }
  return sha;
}

export function validateManifest(manifest) {
  if (!manifest || manifest.schemaVersion !== 1 || typeof manifest.shots !== 'object' ||
      manifest.shots === null || Array.isArray(manifest.shots)) {
    throw new Error('guide-assets manifest.json is not a schemaVersion 1 manifest');
  }
  return manifest;
}

/** The commit of every docs version the site publishes: `current` and the released window. */
export async function versionLocks(docsRoot) {
  const readJson = async name => JSON.parse(await readFile(path.join(docsRoot, name), 'utf8'));
  const released = await readJson('guide-assets.versions.json');
  const locks = { current: parseLock(await readFile(path.join(docsRoot, 'guide-assets.lock'), 'utf8')) };
  for (const version of versionWindow(await readJson('versions.json')).published) {
    if (!Object.hasOwn(released, version)) {
      throw new Error(`guide-assets.versions.json has no commit for ${version}: add the guide-assets.lock that release was cut with`);
    }
    locks[version] = parseLock(released[version]);
  }
  return locks;
}

/** Fails when a page of `version`, in any language, names a shot that is not in `shots`. */
export async function checkVersionShots(docsRoot, version, shots) {
  const dir = version === 'current' ? 'current' : `version-${version}`;
  const roots = [version === 'current' ? 'docs' : `versioned_docs/${dir}`];
  for (const locale of await readdir(path.join(docsRoot, 'i18n'))) {
    roots.push(`i18n/${locale}/docusaurus-plugin-content-docs/${dir}`);
  }
  const missing = [];
  for (const root of roots) {
    for (const file of await readdir(path.join(docsRoot, root), { recursive: true })) {
      if (!/\.mdx?$/.test(file)) continue;
      const text = await readFile(path.join(docsRoot, root, file), 'utf8');
      for (const [, id] of text.matchAll(/<GuideShot\b[^>]*?\bid="([^"]+)"/g)) {
        if (!Object.hasOwn(shots, id)) missing.push(`${path.posix.join(root, file.replaceAll('\\', '/'))}: ${id}`);
      }
    }
  }
  if (missing.length > 0) {
    throw new Error(`guide-assets: docs version ${version} names shots its commit does not have:\n  ${missing.join('\n  ')}`);
  }
}

export async function fetchGuideAssets(docsRoot, options) {
  const guide = path.join(docsRoot, 'static', 'img', 'guide');
  const locks = await versionLocks(docsRoot);
  const folder = sha => sha.slice(0, 12);
  const shots = {};
  for (const sha of new Set(Object.values(locks))) {
    shots[folder(sha)] = (await fetchSet(sha, path.join(guide, folder(sha)), options)).shots;
  }
  const versions = {};
  for (const [version, sha] of Object.entries(locks)) {
    versions[version] = folder(sha);
    await checkVersionShots(docsRoot, version, shots[folder(sha)]);
  }
  // Everything under static/ is published, so drop what no version uses.
  for (const entry of await readdir(guide)) {
    if (!Object.hasOwn(shots, entry)) await rm(path.join(guide, entry), { recursive: true, force: true });
  }
  await writeFile(path.join(guide, 'index.json'), JSON.stringify({ versions, shots }));
}

async function fetchSet(sha, dest, { fetchImpl = fetch } = {}) {
  try {
    if ((await readFile(path.join(dest, STAMP), 'utf8')).trim() === sha) {
      const present = validateManifest(JSON.parse(await readFile(path.join(dest, 'manifest.json'), 'utf8')));
      console.log(`guide-assets: ${sha.slice(0, 12)} already present`);
      return present;
    }
  } catch {
    // no usable copy: fetch below
  }

  const url = `https://codeload.github.com/${REPO}/tar.gz/${sha}`;
  const res = await fetchImpl(url);
  if (!res.ok) throw new Error(`guide-assets: GET ${url} -> HTTP ${res.status}`);
  const archive = Buffer.from(await res.arrayBuffer());

  const work = await mkdtemp(path.join(tmpdir(), 'guide-assets-'));
  try {
    await writeFile(path.join(work, 'a.tgz'), archive);
    await mkdir(path.join(work, 'out'));
    // Relative archive name + cwd: GNU tar reads "C:\..." as a remote host.
    const x = spawnSync('tar', ['-xzf', 'a.tgz', '--strip-components=1', '-C', 'out'], {
      cwd: work, encoding: 'utf8',
    });
    if (x.error || x.status !== 0) {
      throw new Error(`guide-assets: extracting archive failed: ${x.error ?? x.stderr}`);
    }
    const manifest = validateManifest(
      JSON.parse(await readFile(path.join(work, 'out', 'manifest.json'), 'utf8')));
    await rm(dest, { recursive: true, force: true });
    await mkdir(path.dirname(dest), { recursive: true });
    const mv = spawnSync(process.execPath, ['-e',
      'require("node:fs").cpSync(process.argv[1], process.argv[2], {recursive:true})',
      path.join(work, 'out'), dest], { encoding: 'utf8' });
    if (mv.status !== 0) throw new Error(`guide-assets: install failed: ${mv.stderr}`);
    await writeFile(path.join(dest, STAMP), sha + '\n');
    console.log(`guide-assets: fetched ${sha.slice(0, 12)} (${Object.keys(manifest.shots).length} shots)`);
    return manifest;
  } finally {
    await rm(work, { recursive: true, force: true });
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  const docsRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
  fetchGuideAssets(docsRoot).catch(err => {
    console.error(String(err?.message ?? err));
    process.exit(1);
  });
}
