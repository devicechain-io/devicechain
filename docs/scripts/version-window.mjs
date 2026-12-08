// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { appendFileSync } from 'node:fs';
import { resolve } from 'node:path';

const KEEP_VERSIONS = 4;

export function versionWindow(releasedVersions) {
  // Start at 1.10 while 1.13 is awaiting publication. Subsequent releases roll the window.
  const archiveStart = releasedVersions.indexOf('1.9');
  const published = releasedVersions.slice(0, archiveStart === -1
    ? KEEP_VERSIONS
    : Math.min(KEEP_VERSIONS, archiveStart));
  return { published, archived: releasedVersions.slice(published.length) };
}

const trimTrailingSlash = (path) => path.replace(/\/$/, '');

export function redirectRules(archived, baseUrl, defaultRoutes) {
  // The site has published zh-CN links, and crawlers and users also use zh-cn.
  const prefixes = [baseUrl, ...({'/zh-CN/': ['/zh-cn/'], '/zh-cn/': ['/zh-CN/']}[baseUrl] ?? [])];
  const paths = [...new Set(defaultRoutes.map(trimTrailingSlash))]
    .filter((path) => path.startsWith(baseUrl)).sort();
  return prefixes.flatMap((prefix) => archived.flatMap((version) => [
    ...paths.map((path) => `${prefix}${version}/${path.slice(baseUrl.length)} ${path} 301`),
    `${prefix}${version} ${baseUrl} 301`,
    `${prefix}${version}/* ${baseUrl} 301`,
  ]));
}

function pagePaths(routes) {
  return routes.flatMap((route) => route.exact ? [route.path] : pagePaths(route.routes ?? []));
}

export function versionRedirects({ archived }) {
  return {
    name: 'devicechain-version-redirects',
    postBuild({ baseUrl, outDir, routes }) {
      if (archived.length === 0) return;

      const isLocaleRoot = (route) => trimTrailingSlash(route.path) === trimTrailingSlash(baseUrl);
      const docs = routes.find(({ plugin }) =>
        plugin?.name === 'docusaurus-plugin-content-docs' && plugin.id === 'default');
      const defaultVersion = docs?.routes.find(isLocaleRoot);
      if (!defaultVersion) throw new Error(`No default docs version found under ${baseUrl}`);

      // Docusaurus builds locales sequentially, default first, with translated outputs
      // below the site root. Netlify reads one _redirects file at the publish root.
      const parentDirs = baseUrl.split('/').filter(Boolean).map(() => '..');
      const rules = redirectRules(archived, baseUrl, pagePaths(defaultVersion.routes));
      appendFileSync(resolve(outDir, ...parentDirs, '_redirects'), `\n${rules.join('\n')}\n`);
    },
  };
}

export function archivedReleaseLinks({ archived }) {
  const archives = new Set(archived);
  function visit(node) {
    if (node.type === 'link' || node.type === 'definition') {
      const target = /^\/([^/]+)(\/deployment\/releases-and-upgrades\/?(?:[#?].*)?)$/.exec(node.url);
      if (target && archives.has(target[1])) node.url = target[2];
    }

    // Old snapshots use bare MDX anchors for retired release-note headings.
    // Keep those links subject to Docusaurus's broken-anchor check.
    if ((node.type === 'mdxJsxTextElement' || node.type === 'mdxJsxFlowElement') &&
        node.name === 'a' && node.children.length === 0 && node.attributes.length === 1) {
      const [id] = node.attributes;
      if (id.name === 'id' && typeof id.value === 'string' && /^v\d+-/.test(id.value)) {
        node.name = 'ReleaseNoteAnchor';
      }
    }

    node.children?.forEach(visit);
  }
  return visit;
}
