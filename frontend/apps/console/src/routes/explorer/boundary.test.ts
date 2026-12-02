// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The explorer's share of the bundle budget, held at the source.
//
// The build gate (scripts/check-bundle-size.mjs) measures the artifact: the first download
// against its budget, and a marker from the explorer present only in a lazily loaded
// ExplorerPage-*.js chunk. This is the half a unit test can see — the CAUSE that would
// break it: a static import of the explorer, or of graphql-js, from anything the first
// download carries. graphql-js is ~40 kB gzip and nothing on the first paint needs it.

import { describe, expect, it } from 'vitest';

const SOURCES = import.meta.glob('/src/**/*.{ts,tsx}', {
  eager: true,
  query: '?raw',
  import: 'default',
}) as Record<string, string>;

const FILES = Object.entries(SOURCES).filter(([p]) => !/\.test\.tsx?$/.test(p));
const inExplorer = (p: string) => p.startsWith('/src/routes/explorer/');

/** A top-level value import of `module` (type-only imports are erased and allowed). */
const valueImport = (module: string) =>
  new RegExp(`^\\s*(?:import|export)\\s+(?!type\\b)[^;]*?from\\s*['"]${module}['"]|^\\s*import\\s*['"]${module}['"]`, 'm');

describe('the explorer stays out of the first download', () => {
  it('App.tsx reaches it only through lazy()', () => {
    const app = FILES.find(([p]) => p === '/src/App.tsx')?.[1];
    expect(app, 'App.tsx not found by the scan').toBeDefined();
    expect(app).toMatch(/lazy\(\(\) => import\('@\/routes\/explorer\/ExplorerPage'\)\)/);
    expect(app).not.toMatch(valueImport('@/routes/explorer/ExplorerPage'));
  });

  it('nothing outside the explorer imports it', () => {
    const offenders = FILES.filter(([p, src]) => !inExplorer(p) && /from\s*['"](?:@\/routes\/explorer|\.\/explorer)\//.test(src));
    expect(offenders.map(([p]) => p)).toEqual([]);
  });

  it('graphql-js is value-imported by no console module but the explorer’s', () => {
    const graphql = valueImport('graphql');
    const users = FILES.filter(([, src]) => graphql.test(src)).map(([p]) => p);
    // Reach control: the scan does see the explorer's own imports.
    expect(users.some(inExplorer)).toBe(true);
    expect(users.filter((p) => !inExplorer(p))).toEqual([]);
  });

  it('the build gate checks the boundary by name', async () => {
    const gate = await import('../../../scripts/check-bundle-size.mjs?raw');
    expect(gate.default).toMatch(/chunk: 'ExplorerPage', markers: \['explorer-editor'/);
  });
});
