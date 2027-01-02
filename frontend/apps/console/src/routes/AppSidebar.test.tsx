// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The sidebar's authority gating, and specifically the Settings group.
//
// 🔴 THIS EXISTS BECAUSE THE GATING IS THE ARGUMENT. Settings is a sidebar group
// rather than a tabbed page for one concrete reason: `branding:write` and
// `basemap:write` are deliberately SEPARATE grants — bundling them would make each
// imply the other, which is the entire reason basemap:write exists — and a group gets
// every combination right through machinery that already exists (`visibleNav` filters
// children by `requires` and drops a group left with none).
//
// An argument of the form "this shape handles the permission cases correctly" is worth
// nothing unasserted. Each combination below is one the reasoning claimed.
//
// The sidebar had NO test at all before this, so the CRUD-side control at the bottom
// is not ceremony: without it, "renders nothing for anyone" would satisfy most of the
// cases above it.

import type { ReactNode } from 'react';
import '@/i18n/config';
import { cleanup, fireEvent, render, screen, within, waitFor } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const { authorities, scope, area, access, probe } = vi.hoisted(() => ({
  access: vi.fn(),
  probe: vi.fn(),
  authorities: { value: [] as string[] },
  // The membership's scope anchors (the `scp` claim); empty means the whole tenant.
  scope: { value: [] as string[] },
  // What area discovery answered for update-management; the Updates group reads it.
  area: { status: 'unknown' as 'available' | 'absent' | 'unknown' },
}));

vi.mock('@/lib/api/parquet', () => ({ parquetAvailable: probe }));
vi.mock('@/lib/api/agent-policy', () => ({ getAgentApprovalAccess: access }));

vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { typ: 'access', authorities: authorities.value, scopeAnchors: scope.value } }),
}));
vi.mock('@/auth/TenantProvider', () => ({
  useCurrentTenant: () => ({ token: 'acme', branding: null }),
}));
vi.mock('@/lib/capabilities', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/capabilities')>();
  return { ...actual, useAreaStatus: () => area.status };
});
vi.mock('@/lib/useBrandingLogo', () => ({ useBrandingLogoSrc: () => null }));
// Nothing waits: the count gives its place back to what it was given.
vi.mock('@/routes/approvals/inbox/WaitingCount', () => ({ default: ({ children }: { children?: ReactNode }) => children }));
vi.mock('@/routes/NavUser', () => ({ NavUser: () => null }));

import { SidebarProvider } from '@/components/ui/sidebar';
import { AppSidebar, NAV, navLeaves, isLeaf, useVisibleNav } from './AppSidebar';
import { NAV_STATE_KEY } from '@/lib/navState';

const ALL_IDS = [
  ...NAV.flatMap((n) => (isLeaf(n) ? [] : [n.id])),
  ...['updates', 'assets', 'customers', 'areas'].map((g) => `group:${g}`),
];

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});
beforeEach(() => {
  window.localStorage.clear();
  authorities.value = [];
  scope.value = [];
  area.status = 'unknown';
  probe.mockReset().mockResolvedValue(false);
  access.mockReset();
  access.mockResolvedValue({ instanceEnabled: true, canApprove: false });
});

// The sidebar is an accordion: a group renders its label always, and its CHILDREN
// only while expanded. It auto-expands the group owning the current route, so landing
// on a route inside Settings is both how a deep link behaves and the only way to see
// the children — which makes `at` a real part of the fixture rather than a detail.
function SidebarUnderTest() {
  return <AppSidebar nav={useVisibleNav()} />;
}

function renderWith(auths: string[], at = '/') {
  authorities.value = auths;
  render(
    <MemoryRouter initialEntries={[at]}>
      <SidebarProvider>
        <SidebarUnderTest />
      </SidebarProvider>
    </MemoryRouter>,
  );
}

// Nav entries are rendered as their localized label; matched exactly so "Map" cannot
// be satisfied by "Basemap" or by a map-adjacent entry elsewhere in the tree.
// A label can appear twice (the Devices section and its Devices leaf), so this answers whether it
// appears at all.
const entry = (label: string) => screen.queryAllByText(label, { exact: true })[0] ?? null;

describe('Bulk changes navigation', () => {
  it('requires device:read and a whole-tenant membership', () => {
    renderWith(['device:write', 'fleet:operate'], '/devices');
    expect(screen.queryByRole('link', { name: /^Bulk changes/ })).toBeNull();
    cleanup();

    scope.value = ['customer:acme'];
    renderWith(['device:read'], '/devices');
    expect(screen.queryByRole('link', { name: /^Bulk changes/ })).toBeNull();
    cleanup();

    scope.value = [];
    renderWith(['device:read'], '/devices');
    const link = screen.getByRole('link', { name: /^Bulk changes$/ });
    expect(link.getAttribute('href')).toBe('/bulk-changes');
    expect(link.textContent).toBe('Bulk changes');
  });
});

describe('Outcome intents navigation', () => {
  const link = () => screen.queryByRole('link', { name: /^Outcome intents/ });
  it('is offered to who may read or stop them, and to no member limited to a customer', () => {
    for (const auths of [['device:write'], ['intent:read', 'device:read']]) {
      renderWith(auths, '/devices'); expect(link()?.getAttribute('href')).toBe('/outcome-intents'); cleanup();
    }
    renderWith(['device:read'], '/devices'); expect(link()).toBeNull(); cleanup();
    scope.value = ['customer:acme'];
    renderWith(['*'], '/devices'); expect(link()).toBeNull();
  });
  it('is marked as a preview', () => {
    renderWith(['*'], '/devices');
    expect(link()?.textContent).toBe('Outcome intentsPreview');
  });
  it('is left out where the instance is known to run no automation', () => {
    area.status = 'absent';
    renderWith(['*'], '/devices'); expect(link()).toBeNull();
  });
});

// Every section and sub-group remembered as expanded, so a test can see all of the navigation.
function openEverything() {
  window.localStorage.setItem(
    NAV_STATE_KEY,
    JSON.stringify(Object.fromEntries(ALL_IDS.map((id) => [id, true]))),
  );
}

describe('the Settings group', () => {
  it('offers Parquet only to an exporter after the instance answers yes', async () => {
    probe.mockResolvedValueOnce(false).mockResolvedValue(true);
    renderWith(['event:read'], '/branding');
    expect(probe).not.toHaveBeenCalled();
    cleanup();
    renderWith(['event:export'], '/parquet-export');
    await waitFor(() => expect(probe).toHaveBeenCalledTimes(1));
    expect(entry('Parquet export')).toBeNull();
    cleanup();
    renderWith(['event:export'], '/parquet-export');
    await screen.findByText('Parquet export');
  });

  it('shows every child to someone holding all three authorities', () => {
    renderWith(['branding:write', 'basemap:write', 'locale:write'], '/branding');

    expect(entry('Settings')).toBeTruthy();
    expect(entry('Branding')).toBeTruthy();
    expect(entry('Map')).toBeTruthy();
    expect(entry('Language')).toBeTruthy();
  });

  it('shows only Branding to a holder of branding:write', () => {
    renderWith(['branding:write'], '/branding');

    expect(entry('Settings')).toBeTruthy();
    expect(entry('Branding')).toBeTruthy();
    expect(entry('Map')).toBeNull();
    expect(entry('Language')).toBeNull();
  });

  // 🔴 The one that matters most, and the one the grants exist to keep apart:
  // holding the map key must not advertise the ability to restyle the console.
  it('shows only Map to a holder of basemap:write', () => {
    renderWith(['basemap:write'], '/basemap');

    expect(entry('Settings')).toBeTruthy();
    expect(entry('Map')).toBeTruthy();
    expect(entry('Branding')).toBeNull();
    expect(entry('Language')).toBeNull();
  });

  // The same argument for the third grant: setting the tenant's language must not
  // come with the brand or the map key attached.
  it('shows only Language to a holder of locale:write', () => {
    renderWith(['locale:write'], '/locale');

    expect(entry('Settings')).toBeTruthy();
    expect(entry('Language')).toBeTruthy();
    expect(entry('Branding')).toBeNull();
    expect(entry('Map')).toBeNull();
  });

  // Whether the tenant requires a second factor changes who can get in, so it is gated on
  // the member grant and not on a cosmetic one.
  it('shows Sign-in security to whoever may switch the assistant, unless limited to a customer', () => {
    renderWith(['ai:assistant-policy'], '/tenant-security');
    expect(entry('Sign-in security')).toBeTruthy();
    cleanup();
    scope.value = ['customer:acme'];
    renderWith(['ai:assistant-policy', 'member:read'], '/members');
    expect(entry('Sign-in security')).toBeNull();
  });

  it('shows Sign-in security to a holder of member:write, and not to the cosmetic grants', () => {
    renderWith(['member:write'], '/tenant-security');
    expect(entry('Sign-in security')).toBeTruthy();
    cleanup();
    renderWith(['branding:write', 'basemap:write', 'locale:write'], '/branding');
    expect(entry('Sign-in security')).toBeNull();
  });

  // The page refuses a member limited to part of the tenant, so the entry is not advertised to one.
  it('hides Sign-in security from a scoped member even with member:write', () => {
    scope.value = ['customer:acme'];
    renderWith(['member:write', 'member:read'], '/members');
    expect(entry('Sign-in security')).toBeNull();
  });

  // 🔴 The empty-group case. A group whose children are all filtered away must
  // disappear rather than sit there opening onto nothing — this is the failure a tab
  // strip would have had to re-derive, and it is why the group shape was chosen.
  it('disappears entirely for someone holding none of them', () => {
    renderWith(['device:read']);

    expect(entry('Settings')).toBeNull();
    expect(entry('Branding')).toBeNull();
    expect(entry('Map')).toBeNull();
    expect(entry('Language')).toBeNull();
  });

  it('is not labelled Basemap any more, at any authority', () => {
    renderWith(['branding:write', 'basemap:write'], '/basemap');
    expect(entry('Basemap')).toBeNull();
  });

  // The nav label is wayfinding; the identifier is not. "Language" is what the group
  // shows, while the authority, the GraphQL field and the route all stay "locale".
  it('labels the locale child Language rather than Locale', () => {
    renderWith(['locale:write'], '/locale');
    expect(entry('Locale')).toBeNull();
  });
});

describe('the record-management nav is untouched by the grouping', () => {
  // 🔴 THE CONTROL. Every assertion above is either "an entry is present" under a
  // permissive fixture or "an entry is absent" under a restrictive one, and a sidebar
  // that rendered nothing at all would pass four of the five. This pins that the rest
  // of the nav still works and still gates independently.
  it('still shows the CRUD groups to a device:read holder, and no config group', () => {
    renderWith(['device:read']);

    expect(entry('Devices')).toBeTruthy();
    expect(entry('Connect')).toBeTruthy();
    expect(entry('Organization')).toBeTruthy();
    expect(entry('Settings')).toBeNull();
    expect(entry('Access')).toBeNull();
  });

  it('hides the CRUD groups from someone with only config authorities', () => {
    renderWith(['branding:write', 'basemap:write', 'locale:write'], '/basemap');

    expect(entry('Devices')).toBeNull();
    expect(entry('Organization')).toBeNull();
    expect(entry('Settings')).toBeTruthy();
  });

  it('always shows Home, which requires nothing', () => {
    renderWith([]);
    expect(entry('Home')).toBeTruthy();
  });
});

describe('the Updates group', () => {
  // Opt-in area: the group needs the area KNOWN to be deployed AND artifact:read. Each
  // of the two is withheld in turn, so neither can satisfy the other's test.
  it('shows Artifacts and Signers when the area is deployed and the caller can read', () => {
    area.status = 'available';
    renderWith(['artifact:read'], '/updates/artifacts');

    expect(entry('Updates')).toBeTruthy();
    expect(entry('Artifacts')).toBeTruthy();
    expect(entry('Signers')).toBeTruthy();
  });

  it('is hidden without artifact:read even when the area is deployed', () => {
    area.status = 'available';
    renderWith(['device:read']);
    expect(entry('Updates')).toBeNull();
  });

  it.each(['unknown', 'absent'] as const)('is hidden while the area is %s, even for a reader', (status) => {
    area.status = status;
    renderWith(['artifact:read']);
    expect(entry('Updates')).toBeNull();
  });
});

describe('the Notification policies entry', () => {
  it('shows to a notification:read holder and to nobody else', () => {
    renderWith(['notification:read']);
    expect(entry('Notification policies')).toBeTruthy();
    cleanup();
    renderWith(['alarm:read', 'device:read']);
    expect(entry('Notification policies')).toBeNull();
  });
});

// A member limited to part of the tenant (a customer user) is offered only the pages the
// server serves them: the home page, devices, alarms and dashboards. Everything else is
// refused to them by the server whatever their role names, so a nav that offered it would
// be a list of errors.
describe('a scoped member', () => {
  const EVERYTHING = ['*'];

  // Whatever the scope names — a customer, a group of devices, or both — the cut is the same.
  const SCOPES: string[][][] = [[['customer:acme']], [['group:north']], [['customer:acme', 'group:north']]];

  it.each(SCOPES)('sees Home, Dashboards, Alarms, Devices and Alarm maintenance, even holding every authority (scope %j)', (anchors) => {
    scope.value = anchors;
    renderWith(EVERYTHING, '/devices');

    expect(entry('Home')).toBeTruthy();
    expect(entry('Dashboards')).toBeTruthy();
    expect(entry('Alarms')).toBeTruthy();
    // The Devices group, and inside it only the Devices leaf.
    expect(screen.getAllByText('Devices', { exact: true }).length).toBeGreaterThan(0);
    for (const hidden of [
      'Device types',
      'Device profiles',
      'Device groups',
      'Provisioning profiles',
      'Maintenance windows',
      'Command batches',
      'Assets',
      'Customers',
      'Areas',
      'Facets',
      'Browse',
      'Audit',
      'Connectors',
      'Notification policies',
      'Updates',
      'Connect',
      'Organization',
      'Access',
    ]) {
      expect(entry(hidden), hidden).toBeNull();
    }
  });

  // The negative control: the same authorities WITHOUT a scope see the tenant's whole
  // navigation, so the cut above is the scope's doing and not the fixture's.
  it('is the scope, not the authorities: the same token unscoped sees everything', () => {
    openEverything();
    renderWith(EVERYTHING, '/devices');
    for (const shown of ['Device types', 'Provisioning profiles', 'Customers', 'Audit', 'Settings', 'Connectors']) {
      expect(entry(shown), shown).toBeTruthy();
    }
  });

  it('still needs the authority for a leaf it may see', () => {
    scope.value = ['customer:acme'];
    renderWith(['device:read'], '/');
    expect(entry('Alarms')).toBeNull();
    expect(entry('Dashboards')).toBeNull();
    expect(entry('Devices')).toBeTruthy();
  });
});

describe('Members and Roles', () => {
  it('sit in Settings, each behind its own authority', () => {
    renderWith(['member:read'], '/members');
    expect(entry('Members')).toBeTruthy();
    expect(entry('Roles')).toBeNull();
    cleanup();
    renderWith(['role:read'], '/roles');
    expect(entry('Roles')).toBeTruthy();
    expect(entry('Members')).toBeNull();
  });
});

// Provisioning profiles live in the Connect section, behind the device authority, and are never
// offered to a scoped member (the server refuses them the profile list and every profile field).
describe('the Provisioning profiles entry', () => {
  it('sits in the Connect section for a device:read holder and for nobody without it', () => {
    renderWith(['device:read'], '/provisioning-profiles');
    expect(entry('Provisioning profiles')).toBeTruthy();
    cleanup();
    renderWith(['alarm:read'], '/');
    expect(entry('Provisioning profiles')).toBeNull();
  });
});

// ---------------------------------------------------------------------------------------------
// The collapsible sections.

const header = (name: string) => screen.queryByRole('button', { name });
const sectionHeaders = () =>
  screen
    .queryAllByRole('button')
    .filter((b) => b.getAttribute('aria-controls')?.match(/^nav-(?!group-)/))
    .map((b) => b.textContent?.trim());
const link = (name: string | RegExp) => screen.queryByRole('link', { name });
const expanded = (name: string) => header(name)?.getAttribute('aria-expanded');
const ALL_SECTIONS = ['Monitor', 'Devices', 'Operate', 'Connect', 'Organization', 'Access', 'Settings'];

describe('section visibility', () => {
  // Each row: what the caller holds, and the ONLY sections they are offered. A section with
  // nothing visible inside is not rendered at all.
  it.each<[string[], string[]]>([
    [[], []],
    [['dashboard:read'], ['Monitor']],
    [['alarm:read'], ['Monitor', 'Operate']],
    [['notification:read'], ['Monitor']],
    [['device:read'], ['Devices', 'Operate', 'Connect', 'Organization']],
    [['command:read'], ['Operate']],
    [['connector:read'], ['Connect']],
    [['member:read'], ['Access']],
    [['role:read'], ['Access']],
    [['audit:read'], ['Access']],
    [['member:write'], ['Access']],
    [['branding:write'], ['Settings']],
    [['basemap:write'], ['Settings']],
    [['locale:write'], ['Settings']],
    [['dashboard:read', 'audit:read', 'locale:write'], ['Monitor', 'Access', 'Settings']],
  ])('holding %j offers exactly %j', (auths, expected) => {
    openEverything();
    renderWith(auths, '/');
    expect(sectionHeaders()).toEqual(expected);
  });

  it('offers every section, in order, to a holder of everything', () => {
    renderWith(['*'], '/');
    expect(sectionHeaders()).toEqual(ALL_SECTIONS);
    expect(link('Home')).toBeTruthy();
  });

  it('shows Updates only when the OTA area is deployed, inside Operate', () => {
    area.status = 'available';
    renderWith(['*'], '/devices');
    expect(entry('Updates')).toBeTruthy();
    cleanup();
    area.status = 'absent';
    renderWith(['*'], '/devices');
    expect(entry('Updates')).toBeNull();
    expect(header('Operate')).toBeTruthy();
  });

  // The customer-scoped member: Home, Monitor (Dashboards, Alarms, Event history) and Devices (Devices), and nothing else.
  it.each([[['customer:acme']], [['group:north']]])('a scoped member (%j) sees Home, Monitor, Devices and Alarm maintenance', (anchors) => {
    scope.value = anchors;
    renderWith(['*'], '/');

    expect(sectionHeaders()).toEqual(['Monitor', 'Devices', 'Operate']);
    expect(link('Home')).toBeTruthy();
    const monitor = within(header('Monitor')!.closest('li') as HTMLElement);
    expect(monitor.getAllByRole('link').map((a) => a.textContent)).toEqual(['Dashboards', 'Alarms', 'Event history']);
    const devices = within(header('Devices')!.closest('li') as HTMLElement);
    expect(devices.getAllByRole('link').map((a) => a.textContent)).toEqual(['Devices']);
    const operate = within(header('Operate')!.closest('li') as HTMLElement);
    expect(operate.getAllByRole('link').map((a) => a.textContent)).toEqual(['Alarm maintenance']);
  });
});

describe('expansion defaults and the active section', () => {
  it('opens Monitor, Devices and Operate, and closes the rest, when nothing is stored', () => {
    renderWith(['*'], '/');
    expect(Object.fromEntries(ALL_SECTIONS.map((n) => [n, expanded(n)]))).toEqual({
      Monitor: 'true',
      Devices: 'true',
      Operate: 'true',
      Connect: 'false',
      Organization: 'false',
      Access: 'false',
      Settings: 'false',
    });
    // Collapsed sections do not render their links.
    expect(link('Trust anchors')).toBeNull();
    expect(link('Dashboards')).toBeTruthy();
  });

  it.each([
    ['/audit', 'Access', 'Audit'],
    ['/trust-anchors', 'Connect', 'Trust anchors'],
    ['/facets', 'Organization', 'Facets'],
    ['/branding', 'Settings', 'Branding'],
    ['/tenant-security', 'Access', 'Sign-in security'],
  ])('expands the section holding %s', (route, section, leaf) => {
    renderWith(['*'], route);
    expect(expanded(section)).toBe('true');
    expect(link(leaf)).toBeTruthy();
  });

  // The section holding the page is open whatever the user last chose, so they never land on a
  // page whose own entry is hidden.
  it('keeps the active section open even when it was stored as collapsed', () => {
    window.localStorage.setItem(NAV_STATE_KEY, JSON.stringify({ access: false, devices: false }));
    renderWith(['*'], '/audit');
    expect(expanded('Access')).toBe('true');
    expect(link('Audit')).toBeTruthy();
    // ...while a stored collapse of a section that is NOT active is honoured.
    expect(expanded('Devices')).toBe('false');
  });

  it('expands a nested group holding the route, and not its siblings', () => {
    renderWith(['*'], '/geofences');
    expect(expanded('Organization')).toBe('true');
    expect(expanded('Areas')).toBe('true');
    expect(link('Geofences')).toBeTruthy();
    expect(expanded('Assets')).toBe('false');
    expect(link('Asset types')).toBeNull();
  });
});

describe('remembering the expansion', () => {
  it('persists a toggle and restores it on the next render', () => {
    renderWith(['*'], '/');
    fireEvent.click(header('Connect')!);
    expect(expanded('Connect')).toBe('true');
    expect(link('Trust anchors')).toBeTruthy();
    fireEvent.click(header('Monitor')!);
    expect(expanded('Monitor')).toBe('false');
    expect(JSON.parse(window.localStorage.getItem(NAV_STATE_KEY) as string)).toEqual({
      connect: true,
      monitor: false,
    });

    cleanup();
    renderWith(['*'], '/');
    expect(expanded('Connect')).toBe('true');
    expect(expanded('Monitor')).toBe('false');
    expect(expanded('Devices')).toBe('true');
  });

  it('remembers a nested group too', () => {
    renderWith(['*'], '/');
    fireEvent.click(header('Organization')!);
    fireEvent.click(header('Customers')!);
    cleanup();
    renderWith(['*'], '/');
    expect(expanded('Customers')).toBe('true');
  });

  it.each([['not json'], ['["monitor"]'], ['null'], ['{"monitor":"no","connect":1}']])(
    'ignores unusable stored state (%s) and uses the defaults',
    (raw) => {
      window.localStorage.setItem(NAV_STATE_KEY, raw);
      renderWith(['*'], '/');
      expect(expanded('Monitor')).toBe('true');
      expect(expanded('Connect')).toBe('false');
    },
  );

  // Storage can be missing entirely (blocked site data, some embedded and private contexts).
  it('renders correctly, and still toggles, with no storage at all', () => {
    vi.spyOn(window, 'localStorage', 'get').mockImplementation(() => {
      throw new DOMException('denied', 'SecurityError');
    });
    renderWith(['*'], '/');

    expect(sectionHeaders()).toEqual(ALL_SECTIONS);
    expect(expanded('Monitor')).toBe('true');
    expect(expanded('Connect')).toBe('false');

    fireEvent.click(header('Connect')!);
    expect(expanded('Connect')).toBe('true');
    expect(link('Trust anchors')).toBeTruthy();
  });
});

describe('section headers as accessible disclosure buttons', () => {
  it('are buttons with aria-expanded that control their list', () => {
    renderWith(['*'], '/');
    const open = header('Monitor')!;
    expect(open.tagName).toBe('BUTTON');
    expect(document.getElementById(open.getAttribute('aria-controls') as string)).toBeTruthy();
    expect(open.getAttribute('aria-expanded')).toBe('true');
    expect(expanded('Access')).toBe('false');
  });

  // Same as the groups they replace: toggling does not move focus or remount the control.
  it('keeps focus on the header it toggled', () => {
    renderWith(['*'], '/');
    const btn = header('Connect')!;
    btn.focus();
    fireEvent.click(btn);
    expect(header('Connect')).toBe(btn);
    expect(document.activeElement).toBe(btn);
    fireEvent.click(btn);
    expect(document.activeElement).toBe(btn);
    expect(btn.getAttribute('aria-expanded')).toBe('false');
  });
});

describe('Device profiles', () => {
  it('says what is inside a profile', async () => {
    renderWith(['device:read'], '/');
    const profile = screen.getByRole('link', { name: 'Device profiles', description: 'rules, metrics, commands' });
    expect(profile.textContent).toBe('Device profiles');
    expect(profile.getAttribute('aria-describedby')).toBeTruthy();
    expect(profile.hasAttribute('title')).toBe(false);
    expect(screen.queryByRole('tooltip')).toBeNull();

    fireEvent.pointerMove(profile, { pointerType: 'mouse' });
    expect(screen.queryByRole('tooltip')).toBeNull();
    expect((await screen.findByRole('tooltip')).textContent).toBe('rules, metrics, commands');
    fireEvent.pointerLeave(profile, { pointerType: 'mouse' });
    fireEvent.keyDown(document, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('tooltip')).toBeNull());

    fireEvent.focus(profile);
    expect(screen.getByRole('tooltip').textContent).toBe('rules, metrics, commands');
    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByRole('tooltip')).toBeNull();
  });
});

describe('the navigation tree', () => {
  it('lists every route once', () => {
    const hrefs = navLeaves().map((l) => l.href);
    expect(new Set(hrefs).size).toBe(hrefs.length);
  });
});
describe('the Approvals entry', () => {
  it('shows the preview entry with agent:admin', () => {
    renderWith(['agent:admin'], '/approvals');
    expect(entry('Approvals')).toBeTruthy();
    expect(entry('Preview')).toBeTruthy();
    expect(screen.getByRole('link', { name: /Approvals/ }).getAttribute('href')).toBe('/approvals');
  });
  it('hides the entry without agent:admin', () => {
    renderWith(['alarm:read', 'member:write'], '/alarms');
    expect(entry('Approvals')).toBeNull();
    expect(entry('Alarms')).toBeTruthy();
  });
});

describe('approver navigation visibility', () => {
  it.each([
    ['change reviews', ['device:read', 'device:write'], 'unknown'],
    ['rollout cohorts', ['artifact:read', 'artifact:write'], 'available'],
  ] as const)('shows the entry to a person who decides %s, without asking about agent approvals', (_what, held, status) => {
    area.status = status;
    renderWith([...held], '/');
    expect(entry('Approvals')).toBeTruthy();
    expect(access).not.toHaveBeenCalled();
  });
  it.each([
    ['may only read devices', ['device:read'], []],
    ['decides rollouts that are not installed', ['artifact:read', 'artifact:write'], []],
    ['is limited to part of the tenant', ['device:read', 'device:write'], ['customer:one']],
  ] as const)('hides it from a person who %s', (_who, held, anchors) => {
    area.status = 'absent'; scope.value = [...anchors];
    renderWith([...held], '/');
    expect(entry('Approvals')).toBeNull();
  });
  it('shows command reviews to a command reader without alarm approver standing', async () => {
    access.mockResolvedValue({ instanceEnabled: true, canApprove: false });
    renderWith(['command:read'], '/');
    await waitFor(() => expect(entry('Approvals')).toBeTruthy());
    expect(access).toHaveBeenCalledTimes(1);
  });
  it('shows an approver without agent:admin', async () => {
    access.mockResolvedValue({ instanceEnabled: true, canApprove: true });
    renderWith(['alarm:write'], '/');
    await waitFor(() => expect(entry('Approvals')).toBeTruthy());
    expect(access).toHaveBeenCalledTimes(1);
  });
  it.each(['denied', 'error', 'loading', 'disabled'])('fails closed for %s', async state => {
    if (state === 'error') access.mockRejectedValue(new Error('offline'));
    if (state === 'loading') access.mockReturnValue(new Promise(() => {}));
    if (state === 'disabled') access.mockResolvedValue({ instanceEnabled: false, canApprove: true });
    renderWith(['alarm:write'], '/');
    await waitFor(() => expect(access).toHaveBeenCalledTimes(1));
    expect(entry('Approvals')).toBeNull();
  });
  it.each(['admin', 'scoped', 'no write'])('does not query standing for %s', state => {
    if (state === 'scoped') scope.value = ['customer:one'];
    renderWith(state === 'admin' ? ['agent:admin'] : state === 'scoped' ? ['alarm:write'] : [], '/');
    expect(access).not.toHaveBeenCalled();
  });
});

describe('the entry of the current page', () => {
  it('is brought into view on arrival and on navigation, not when a section is toggled', async () => {
    const seen: (string | null)[] = [];
    vi.spyOn(Element.prototype, 'scrollIntoView').mockImplementation(function (this: Element) {
      seen.push(this.getAttribute('href'));
    });
    openEverything();
    renderWith(['branding:write', 'device:read'], '/branding');
    expect(seen).toEqual(['/branding']);

    fireEvent.click(screen.getByRole('button', { name: 'Devices' }));
    fireEvent.click(screen.getByRole('button', { name: 'Devices' }));
    expect(seen).toEqual(['/branding']);
    fireEvent.click(screen.getByRole('link', { name: 'Device types' }));
    await waitFor(() => expect(seen[seen.length - 1]).toBe('/device-types'));
  });
});
