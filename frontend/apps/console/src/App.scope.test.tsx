// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The route guard for a member limited to part of the tenant (a customer user), exercised
// through the REAL route table: lib/scope.ts decides which paths such a member may open, and
// this proves App.tsx asks it. A bookmark to a page the server would refuse them lands on the
// home page; a page the server serves them opens. The layout and the pages are stood in for,
// because the question is which route renders, not what it shows.
import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

const claims = vi.hoisted(() => ({
  value: { tenant: 'oem', username: 'ann', roles: [], authorities: ['*'], typ: 'access', scopeAnchors: [] as string[] },
}));
const gql = vi.hoisted(() => vi.fn(() => new Promise(() => {})));

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({
    isAuthenticated: true,
    isLoading: false,
    isIdentityAuthenticated: true,
    superuser: false,
    claims: claims.value,
    login: vi.fn(),
    selectTenant: vi.fn(),
  }),
  consumeSessionExpired: () => false,
}));
// The layout names the path it was rendered at, so the test reads where the guard sent the
// browser; its real providers, sidebar and header are not what is under test.
vi.mock('@/routes/AppLayout', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/routes/AppLayout')>();
  const { Outlet, useLocation } = await import('react-router-dom');
  const { ConfirmProvider } = await import('@/components/ui/confirm-dialog');
  return {
    ...actual,
    default: () => {
      const { pathname } = useLocation();
      return (
        <ConfirmProvider>
          <span data-testid="where">{pathname}</span>
          <Outlet />
        </ConfirmProvider>
      );
    },
  };
});
vi.mock('@/routes/Home', () => ({ default: () => <div>home page</div> }));
// The approval pages say which of them opened, and for which proposal.
vi.mock('@/routes/approvals/inbox/InboxPage', () => ({ default: () => <div>inbox</div> }));
vi.mock('@/routes/approvals/ApprovalsPage', () => ({ default: () => <div>all proposals</div> }));
vi.mock('@/routes/approvals/ApprovalDetailPage', async () => {
  const { useParams } = await import('react-router-dom');
  return { default: ({ area = 'device-management' }: { area?: string }) => <div>{`proposal ${useParams().token} of ${area}`}</div> };
});
// No page under the layout gets an answer: a route that renders is caught by its loading
// state, and a route the guard refuses never asks.
vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, gql };
});

import App from '@/App';
import { PROPOSAL_AREAS, proposalPath } from '@/lib/api/agent-proposals';

// Load the lazy module graphs before asserting route access. On a cold start the
// chunk can otherwise still be loading when findBy times out.
beforeAll(async () => {
  await Promise.all([
    import('@/routes/RegistryRoute'),
    import('@/routes/bulk-changes/BulkChangesPage'),
    import('@/routes/bulk-changes/BulkChangeDetailPage'),
    import('@/routes/outcome-intents/OutcomeIntentsPage'),
  ]);
}, 60_000);

afterEach(cleanup);

function visit(path: string, scope: string[], authorities = ['*']) {
  gql.mockClear();
  claims.value = { ...claims.value, scopeAnchors: scope, authorities };
  render(
    <MemoryRouter initialEntries={[path]}>
      <App />
    </MemoryRouter>,
  );
}

// A member limited to a group of devices is as scoped as one limited to a customer: the guard
// keys on there being a scope, not on the kind of anchor it names.
const SCOPES = [['customer:acme'], ['group:north'], ['customer:acme', 'group:north']];
const cases = (paths: string[]) => SCOPES.flatMap((scope) => paths.map((path) => [path, scope] as [string, string[]]));

describe('the route guard for a scoped member', () => {
  it.each(cases(['/customers', '/members', '/roles/new', '/device-types', '/device-groups', '/audit', '/bulk-changes/rollout', '/outcome-intents', '/outcome-intents/room-201']))(
    'sends a scoped member home from %s (scope %j)',
    async (path, scope) => {
      visit(path, scope);
      expect(await screen.findByText('home page')).toBeTruthy();
      expect(screen.getByTestId('where').textContent).toBe('/');
    },
  );

  it.each(cases(['/devices', '/alarms', '/dashboards']))('lets a scoped member open %s (scope %j)', async (path, scope) => {
    visit(path, scope);
    expect((await screen.findByTestId('where')).textContent).toBe(path);
    expect(screen.queryByText('home page')).toBeNull();
  });

  // The negative control: the same authorities without a scope open every page, so the
  // redirect above is the scope's doing and not the fixture's.
  it('is the scope, not the authorities: the same token unscoped opens /customers', async () => {
    visit('/customers', []);
    expect((await screen.findByTestId('where')).textContent).toBe('/customers');
    expect(screen.queryByText('home page')).toBeNull();
  });
});

describe('the Bulk changes route grant', () => {
  it.each(['/bulk-changes', '/bulk-changes/rollout'])('sends a member without device:read home from %s', async (path) => {
    visit(path, [], ['device:write', 'fleet:operate']);
    expect(await screen.findByText('home page')).toBeTruthy();
    expect(gql).not.toHaveBeenCalled();
  });

  it.each([
    ['/bulk-changes', 'Loading bulk changes…'],
    ['/bulk-changes/rollout', 'Loading bulk change…'],
  ])('opens %s for a whole-tenant member with only device:read', async (path, loading) => {
    visit(path, [], ['device:read']);
    expect(await screen.findByText(loading)).toBeTruthy();
    expect(screen.getByTestId('where').textContent).toBe(path);
  });
});

// Stopping an outcome intent needs device:write alone, so that is enough to open the page.
describe('the Outcome intents route grant', () => {
  it.each([[['device:write']], [['intent:read', 'device:read']]])('opens for a whole-tenant member with %j', async (authorities) => {
    visit('/outcome-intents', [], authorities);
    expect(await screen.findByRole('heading', { level: 1, name: 'Outcome intents' })).toBeTruthy();
  });
  it('sends a member with only device:read home', async () => {
    visit('/outcome-intents', [], ['device:read']);
    expect(await screen.findByText('home page')).toBeTruthy();
    expect(gql).not.toHaveBeenCalled();
  });
});

// Links to one proposal are kept outside the console: an assistant's answer names one of these
// addresses (mcp server, proposal_handoff.go), and people bookmark them.
describe('links to an approval', () => {
  it.each([
    ['/approvals/agp_1', 'proposal agp_1 of device-management'],
    ['/approvals/command-delivery/agp_1', 'proposal agp_1 of command-delivery'],
    ['/approvals/automation/agp_1', 'proposal agp_1 of automation'],
    ['/approvals/a%2Fb', 'proposal a/b of device-management'],
    ['/approvals', 'inbox'],
    ['/approvals/proposals', 'all proposals'],
  ])('%s opens %s', async (path, page) => {
    visit(path, []);
    expect(await screen.findByText(page)).toBeTruthy();
  });

  it.each(PROPOSAL_AREAS)('the console\'s own link to a proposal of %s opens it', async (area) => {
    visit(proposalPath(area, 'agp_1'), []);
    expect(await screen.findByText(`proposal agp_1 of ${area}`)).toBeTruthy();
  });
});
