// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import { pageOf, renderListPage } from '@/test/list-page';

const auth = vi.hoisted(() => ({ claims: { authorities: [] as string[], scopeAnchors: [] as string[] } }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => auth }));

import { ResourceListPage } from './ResourceListPage';
import type { RegistryResource } from './types';

const resource = (createRequires?: string[]) => ({
  basePath: '/areas', i18nKey: 'area', createRequires, columns: [], list: async () => pageOf([]), renderForm: () => null,
}) as unknown as RegistryResource<unknown>;

afterEach(cleanup);

it.each([
  ['a reader', ['device:read'], undefined, 0],
  // In the header and in the empty list.
  ['a writer', ['device:write'], undefined, 2],
  ['a writer of something else', ['device:write'], ['notification:write'], 0],
  ['a writer without the second authority', ['device:write'], ['device:write', 'location:read'], 0],
  ['a writer with both', ['device:write', 'location:read'], ['device:write', 'location:read'], 2],
])('an empty list seen by %s', async (_, authorities, requires, buttons) => {
  auth.claims.authorities = authorities;
  renderListPage(<ResourceListPage resource={resource(requires)} />);
  await vi.waitFor(() => expect(document.querySelector('[data-shot="empty"]')).not.toBeNull());
  expect(screen.queryAllByRole('button', { name: 'New area' })).toHaveLength(buttons);
});
