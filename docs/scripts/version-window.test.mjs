// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import assert from 'node:assert/strict';
import { existsSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { versionWindow, redirectRules, versionRedirects, archivedReleaseLinks } from './version-window.mjs';

const main = Array.from({ length: 13 }, (_, i) => `1.${12 - i}`);

test('start at 1.10 and roll the four-release window forward', () => {
  assert.deepEqual(versionWindow(main), {
    published: ['1.12', '1.11', '1.10'],
    archived: main.slice(3),
  });
  assert.deepEqual(versionWindow(['1.13', ...main]).published, ['1.13', '1.12', '1.11', '1.10']);
  assert.deepEqual(versionWindow(['1.14', '1.13', ...main]).published, ['1.14', '1.13', '1.12', '1.11']);
  assert.deepEqual(versionWindow([]), { published: [], archived: [] });
});

test('redirect matching localized pages before the version root fallback', () => {
  const rules = redirectRules(['1.9'], '/zh-cn/', ['/zh-cn/', '/zh-cn/category/guides/']);
  assert.deepEqual(rules, [
    '/zh-cn/1.9/category/guides /zh-cn/category/guides 301',
    '/zh-cn/1.9 /zh-cn/ 301',
    '/zh-cn/1.9/* /zh-cn/ 301',
    '/zh-CN/1.9/category/guides /zh-cn/category/guides 301',
    '/zh-CN/1.9 /zh-cn/ 301',
    '/zh-CN/1.9/* /zh-cn/ 301',
  ]);
});

test('append localized default routes to the publish root and preserve existing rules', (t) => {
  const outDir = mkdtempSync(join(tmpdir(), 'version-redirects-'));
  t.after(() => rmSync(outDir, { recursive: true }));
  const localizedOutDir = join(outDir, 'es');
  mkdirSync(localizedOutDir);
  const redirectsPath = join(outDir, '_redirects');
  writeFileSync(redirectsPath, '/ingest/* https://example.com/:splat 200!\n');

  versionRedirects({ archived: ['1.9'] }).postBuild({
    baseUrl: '/es/',
    outDir: localizedOutDir,
    routes: [{
      plugin: { name: 'docusaurus-plugin-content-docs', id: 'graphql-reference' },
      path: '/es/reference/graphql',
    }, {
      plugin: { name: 'docusaurus-plugin-content-docs', id: 'default' },
      path: '/es',
      routes: [
        { path: '/es/next', routes: [{ path: '/es/next/new', exact: true }] },
        { path: '/es', routes: [{ path: '/es', routes: [{ path: '/es/guides/intro', exact: true }] }] },
      ],
    }],
  });

  assert.deepEqual(readFileSync(redirectsPath, 'utf8').trim().split('\n').filter(Boolean), [
    '/ingest/* https://example.com/:splat 200!',
    '/es/1.9/guides/intro /es/guides/intro 301',
    '/es/1.9 /es/ 301',
    '/es/1.9/* /es/ 301',
  ]);
});

test('rewrite archived release note links and register legacy anchors for validation', () => {
  const archived = { type: 'link', url: '/1.6/deployment/releases-and-upgrades#v160-before-upgrade' };
  const published = { type: 'link', url: '/1.12/deployment/releases-and-upgrades#v1101-before-upgrade' };
  const anchor = {
    type: 'mdxJsxTextElement', name: 'a', children: [],
    attributes: [{ type: 'mdxJsxAttribute', name: 'id', value: 'v160-before-upgrade' }],
  };
  const tree = { type: 'root', children: [{ type: 'paragraph', children: [archived, published, anchor] }] };
  archivedReleaseLinks({ archived: ['1.6'] })(tree);
  assert.equal(archived.url, '/deployment/releases-and-upgrades#v160-before-upgrade');
  assert.equal(published.url, '/1.12/deployment/releases-and-upgrades#v1101-before-upgrade');
  assert.equal(anchor.name, 'ReleaseNoteAnchor');
});

const docs = new URL('../', import.meta.url);

// A snapshot copies the living docs' label file, so "Next" stays until someone changes it.
test('each translated snapshot is labelled with its own version', () => {
  for (const version of JSON.parse(readFileSync(new URL('versions.json', docs), 'utf8'))) {
    for (const locale of ['es', 'zh-CN']) {
      const file = new URL(`i18n/${locale}/docusaurus-plugin-content-docs/version-${version}.json`, docs);
      if (existsSync(file)) {
        assert.equal(JSON.parse(readFileSync(file, 'utf8'))['version.label'].message, version, `${locale} ${version}`);
      }
    }
  }
});

// Docusaurus reads a page's title only from front matter or a heading that comes first. With a
// comment above the heading, the menu shows the file name instead.
test('no living page starts with a comment', () => {
  const root = new URL('docs/', docs);
  const bad = readdirSync(root, { recursive: true }).filter((name) => /\.mdx?$/.test(name))
    .filter((name) => /^\s*(\{\/\*|<!--)/.test(readFileSync(new URL(name.replaceAll('\\', '/'), root), 'utf8')));
  assert.deepEqual(bad, []);
});
