// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Builds the site one locale per node process.
//
// `docusaurus build` with no --locale builds every locale in ONE process, and that process keeps
// the memory of the locales it has finished: with the living docs plus every released snapshot in
// three locales, it outgrows the 8 GiB hosted build container while building the second locale,
// although each locale on its own fits. A process per locale returns that memory between locales.
//
// The default locale is built FIRST because its output directory is the build root, which its
// build clears; every other locale writes to build/<locale>/ and clears only that. The locale list
// is read from docusaurus.config.ts, and a list this script cannot find fails the build rather than
// building fewer locales than the site declares.

import { spawnSync } from 'node:child_process';
import { readFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const siteDir = resolve(dirname(fileURLToPath(import.meta.url)), '..');
const config = readFileSync(resolve(siteDir, 'docusaurus.config.ts'), 'utf8');

const fail = (message) => {
  console.error(`build-locales: ${message}`);
  process.exit(1);
};

const i18n = config.match(/i18n:\s*\{([\s\S]*?)\n\s*\},/);
if (!i18n) fail('no i18n block in docusaurus.config.ts');
const defaultLocale = i18n[1].match(/defaultLocale:\s*'([^']+)'/)?.[1];
const list = i18n[1].match(/locales:\s*\[([^\]]*)\]/)?.[1];
if (!defaultLocale || list === undefined) fail('cannot read defaultLocale and locales from docusaurus.config.ts');
const locales = [...list.matchAll(/'([^']+)'/g)].map((m) => m[1]);
if (!locales.includes(defaultLocale)) fail(`defaultLocale ${defaultLocale} is not in locales [${locales.join(', ')}]`);

const order = [defaultLocale, ...locales.filter((l) => l !== defaultLocale)];
const heap = process.env.DOCS_BUILD_HEAP_MB ?? '6144';
const cli = resolve(siteDir, 'node_modules/@docusaurus/core/bin/docusaurus.mjs');

for (const locale of order) {
  console.log(`build-locales: building ${locale} (${order.indexOf(locale) + 1}/${order.length})`);
  const run = spawnSync(process.execPath, [`--max-old-space-size=${heap}`, cli, 'build', '--locale', locale, ...process.argv.slice(2)], {
    cwd: siteDir,
    stdio: 'inherit',
  });
  if (run.status !== 0) fail(`${locale} failed (${run.signal ?? `exit ${run.status}`})`);
}
