// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { act, cleanup, configure, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { GraphQLRequestError, type DecodedClaims } from '@devicechain/client';
import { ThemeProvider } from '@/components/ThemeProvider';
import { navLeaves, visibleNav } from '@/routes/AppSidebar';
import { SearchButton } from './SearchButton';

// The first open includes two real dynamic imports and their Vite transforms.
configure({ asyncUtilTimeout: 8_000 });

const fixture = vi.hoisted(() => ({
  gql: vi.fn(),
  authorities: ['device:read', 'device:write', 'dashboard:read', 'dashboard:write'],
  scope: [] as string[],
}));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { tenant: 'harbor', username: 'sam', authorities: fixture.authorities, scopeAnchors: fixture.scope } }),
}));
vi.mock('@devicechain/client', async (original) => ({
  ...(await original<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => fixture.gql(...args),
}));

function TestPage() {
  const location = useLocation();
  const claims = { typ: 'access', authorities: fixture.authorities, scopeAnchors: fixture.scope } as DecodedClaims;
  const pages = navLeaves(visibleNav(claims, false));
  return (
    <ThemeProvider defaultTheme="light">
      <SearchButton pages={pages} tenant />
      <input aria-label="Page text" />
      <button type="button">Page action</button>
      <output aria-label="Location">{location.pathname}{location.search}</output>
    </ThemeProvider>
  );
}

const renderPage = () => render(<MemoryRouter><TestPage /></MemoryRouter>);
const trigger = () => screen.getByRole('button', { name: 'Search' });
const box = () => screen.getByRole('combobox', { name: 'Search console' });
const where = () => screen.getByLabelText('Location').textContent;
const key = (target: Element, init: KeyboardEventInit) => fireEvent.keyDown(target, init);
const type = (value: string) => fireEvent.change(box(), { target: { value } });
const page = (results: object[] = [], totalRecords: number | null = results.length) => ({
  results, pagination: { totalRecords },
});
const operation = (doc: unknown) => /(?:query|mutation)\s+(\w+)/.exec(String(doc))?.[1] ?? '';
const calls = () => fixture.gql.mock.calls.map(([, doc, vars]) => [operation(doc), vars.criteria]);
const open = async () => {
  fireEvent.click(trigger());
  await screen.findByRole('combobox', { name: 'Search console' });
};

beforeEach(() => {
  fixture.authorities = ['device:read', 'device:write', 'dashboard:read', 'dashboard:write'];
  fixture.scope = [];
  fixture.gql.mockReset().mockImplementation(async (_area, doc) => {
    const op = operation(doc);
    return { [op.charAt(0).toLowerCase() + op.slice(1)]: page() };
  });
  localStorage.clear();
});
afterEach(cleanup);

describe('console search', () => {
  it.each(['ctrlKey', 'metaKey'])('opens with %s, moves selection, navigates and restores focus on Escape', { timeout: 15_000 }, async (modifier) => {
    renderPage();
    const pageAction = screen.getByRole('button', { name: 'Page action' });
    pageAction.focus();
    expect(key(pageAction, { [modifier]: true, key: 'k' })).toBe(false);
    await screen.findByRole('dialog', { name: 'Search console' });
    expect(document.activeElement).toBe(box());
    key(box(), { key: 'Escape' });
    await waitFor(() => expect(document.activeElement).toBe(pageAction));
    await open();
    expect(fixture.gql).not.toHaveBeenCalled();
    type('device');
    key(box(), { key: 'ArrowDown' });
    const active = document.getElementById(box().getAttribute('aria-activedescendant') ?? '');
    expect(active?.textContent).toBe('Devices');
    expect(active?.getAttribute('aria-selected')).toBe('true');
    key(box(), { key: 'Enter' });
    expect(where()).toBe('/devices');
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('leaves text fields, editor surfaces, other shortcuts and handled events alone', () => {
    renderPage();
    const pageAction = screen.getByRole('button', { name: 'Page action' });
    expect(key(screen.getByRole('textbox', { name: 'Page text' }), { ctrlKey: true, key: 'k' })).toBe(true);
    expect(key(pageAction, { ctrlKey: true, key: 'b' })).toBe(true);
    expect(key(pageAction, { metaKey: true, key: 'z' })).toBe(true);
    expect(key(pageAction, { ctrlKey: true, key: 'k', shiftKey: true })).toBe(true);
    expect(key(pageAction, { ctrlKey: true, key: 'k', isComposing: true })).toBe(true);
    pageAction.addEventListener('keydown', (event) => event.preventDefault(), { once: true });
    key(pageAction, { ctrlKey: true, key: 'k' });
    pageAction.dataset.consoleShortcuts = 'editor';
    expect(key(document.body, { ctrlKey: true, key: 'k' })).toBe(true);
    expect(trigger().getAttribute('aria-expanded')).toBe('false');
  });

  it('offers create shortcuts as navigation and applies theme locally', async () => {
    renderPage();
    for (const [name, path] of [['New dashboard', '/dashboards?new=1'], ['New device', '/devices?new=1']]) {
      await open();
      fireEvent.click(screen.getByRole('option', { name }));
      expect(where()).toBe(path);
    }
    await open();
    fireEvent.click(screen.getByRole('option', { name: 'Switch to dark theme' }));
    expect(document.documentElement.classList.contains('dark')).toBe(true);
    expect(fixture.gql).not.toHaveBeenCalled();
  });

  it('debounces and bounds name and token searches through the existing lists', { timeout: 15_000 }, async () => {
    fixture.gql.mockImplementation(async (_area, doc, { criteria }) => {
      switch (operation(doc)) {
        case 'Devices': return { devices: page(Array.from({ length: 9 }, (_, i) => ({ token: `pump-${i}`, name: `Sea pump ${i}` }))) };
        case 'DeviceTypes': return { deviceTypes: page([{ token: 'pump-v2', name: 'Centrifugal' }]) };
        case 'Dashboards': return { dashboards: page(criteria.name ? [] : [{ token: 'pump-watch', name: 'Overnight shift', publishedVersion: 1 }]) };
        case 'Assets': return { assets: page([
          { token: 'basin-b', name: 'Pump room B' },
          { token: 'basin-a', name: 'West basin' },
          ...Array.from({ length: 6 }, (_, i) => ({ token: `bay-${i}`, name: `Pump bay ${i}` })),
        ], null) };
        default: {
          const op = operation(doc);
          return { [op.charAt(0).toLowerCase() + op.slice(1)]: page() };
        }
      }
    });
    renderPage();
    await open();
    type('pu');
    type('pump');
    expect(fixture.gql).not.toHaveBeenCalled();
    await screen.findByRole('option', { name: /Pump room B/ });
    expect(calls()).toEqual(expect.arrayContaining([
      ['Devices', expect.objectContaining({ nameContains: 'pump', pageNumber: 1, pageSize: 4 })],
      ['DeviceTypes', expect.objectContaining({ nameContains: 'pump', pageNumber: 1, pageSize: 4 })],
      ['Dashboards', { name: 'pump', pageNumber: 1, pageSize: 4 }],
      ['Assets', { pageNumber: 1, pageSize: 50 }],
    ]));
    expect(calls().some(([, criteria]) => criteria?.nameContains === 'pu')).toBe(false);
    expect(within(screen.getByRole('group', { name: 'Devices' })).getAllByRole('option')).toHaveLength(4);
    expect(within(screen.getByRole('group', { name: 'Assets' })).getAllByRole('option')).toHaveLength(4);
    expect(screen.getByRole('option', { name: /Centrifugal.*pump-v2/ })).toBeTruthy();
    expect(screen.getByRole('option', { name: /Overnight shift.*pump-watch/ })).toBeTruthy();
    expect(screen.queryByRole('option', { name: /West basin/ })).toBeNull();
    expect(screen.getByRole('status').textContent).toBe('Some lists may have more matches.');
    fireEvent.click(screen.getByRole('option', { name: /Pump room B/ }));
    expect(where()).toBe('/assets/basin-b');
  });

  it('keeps an unknown search total distinct from a confirmed empty result', async () => {
    fixture.authorities = ['device:read'];
    fixture.scope = ['customer:harbor'];
    fixture.gql.mockImplementation(async (_area, _doc, { criteria }) => ({
      devices: page([], criteria.nameContains === 'unknown' ? null : 0),
    }));
    renderPage();
    await open();
    type('unknown');
    await screen.findByText('Some lists may have more matches.');
    type('known');
    await screen.findByText('No matches found.');
  });

  it('clears previous results as soon as the input changes and ignores a late response', async () => {
    fixture.authorities = ['device:read'];
    fixture.scope = ['customer:harbor'];
    let finishOld: ((data: object) => void) | undefined;
    fixture.gql.mockImplementation(async (_area, _doc, { criteria }) => {
      if (criteria.nameContains === 'old') return new Promise((resolve) => { finishOld = resolve; });
      return { devices: page([{ token: criteria.nameContains }]) };
    });
    renderPage();
    await open();
    type('first');
    await screen.findByRole('option', { name: 'first' });
    type('old');
    expect(screen.queryByRole('option', { name: 'first' })).toBeNull();
    await waitFor(() => expect(finishOld).toBeTypeOf('function'));
    type('newest');
    await screen.findByRole('option', { name: 'newest' });
    await act(async () => finishOld?.({ devices: page([{ token: 'old' }]) }));
    expect(screen.queryByRole('option', { name: 'old' })).toBeNull();
    expect(screen.getByRole('option', { name: 'newest' })).toBeTruthy();
  });

  it('queries only visible kinds and keeps refusals and drafts out of scoped results', async () => {
    fixture.authorities = ['device:read', 'device:write', 'dashboard:read', 'dashboard:write'];
    fixture.scope = ['customer:harbor'];
    fixture.gql.mockImplementation(async (_area, doc) => {
      if (operation(doc) === 'Devices') throw new GraphQLRequestError('forbidden', 403);
      return { dashboards: page([
        { token: 'pump-shared', name: 'Pump station', publishedVersion: 2 },
        { token: 'pump-draft', name: 'Pump draft', publishedVersion: null },
      ]) };
    });
    renderPage();
    await open();
    expect(screen.queryByRole('option', { name: /New (device|dashboard)/i })).toBeNull();
    type('pump');
    await screen.findByRole('option', { name: /Pump station/ });
    expect(screen.queryByRole('option', { name: /Pump draft/ })).toBeNull();
    expect(screen.getByRole('status').textContent).toBe('Results updated.');
    expect(new Set(calls().map(([op]) => op))).toEqual(new Set(['Devices', 'Dashboards']));
    type('asset');
    expect(screen.queryByRole('option', { name: 'Assets' })).toBeNull();
  });

  it('finds a renamed page by its old name', async () => {
    fixture.authorities = [...fixture.authorities, 'command:read'];
    renderPage();
    await open();
    for (const [word, page] of [['bulk changes', 'Change settings'], ['command batches', 'Send commands']]) {
      type(word);
      expect(screen.getByRole('option', { name: page })).toBeTruthy();
    }
  });

  it('finds Device profiles by what people do there, not only by its title', async () => {
    renderPage();
    await open();
    for (const word of ['rules', 'metrics', 'commands']) {
      type(word);
      expect(screen.getByRole('option', { name: 'Device profiles' })).toBeTruthy();
    }
    type('zzzz');
    expect(screen.queryByRole('option', { name: 'Device profiles' })).toBeNull();
  });
});
