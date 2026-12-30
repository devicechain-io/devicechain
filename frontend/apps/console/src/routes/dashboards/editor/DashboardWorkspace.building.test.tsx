// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building widget through the authoring flow: picked from the real list, seen with the author's own
// rooms, saved and published. The saved board is what every viewer gets, so it holds the building's ID and
// the title, and nothing the author saw.
import '@/i18n/config';
import { parseDashboardDefinition, type DeviceResolver } from '@devicechain/dashboards';
import { createHostWidgetRegistry } from '@devicechain/host-widgets';
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

const net = vi.hoisted(() => ({ ops: [] as { op: string; variables: any }[], buildings: (() => ({})) as () => unknown, on: (() => ({})) as () => unknown }));

vi.mock('@devicechain/client', async (importOriginal) => ({
  ...await importOriginal<typeof import('@devicechain/client')>(),
  subscribe: () => () => {},
  gql: async (_area: string, doc: unknown, variables: any) => {
    const op = /(?:query|mutation|subscription)\s+(\w+)/.exec(String(doc))![1];
    net.ops.push({ op, variables });
    const updatedAt = '2026-12-29T10:00:00Z';
    switch (op) {
      case 'Buildings': return net.buildings();
      case 'BuildingsOn': return net.on();
      case 'DashboardBuildingView': return { buildingView: { name: 'Juniper House', positionWithheld: false, floors: [{ number: 1, rooms: [{ key: 'room-key', areaToken: 'lab', outline: [{ x: 0, y: 0 }, { x: 4, y: 0 }, { x: 4, y: 3 }], devices: [{ token: 'pump-1', position: { x: 1, y: 1, z: 1 } }] }] }] } };
      case 'DashboardAreaNames': return { areasByToken: [{ token: 'lab', name: 'Laboratory' }] };
      case 'DashboardDeviceNames': return { devicesByToken: [{ token: 'pump-1', name: 'Pump 1' }] };
      case 'UpdateDashboard': return { updateDashboard: { token: 'plant', name: 'Plant', definition: variables.request.definition, updatedAt } };
      case 'PublishDashboard': return { publishDashboard: { version: { version: 1 }, dashboard: { updatedAt } } };
      case 'DashboardVersions': return { dashboardVersions: [] };
      case 'DashboardPublishedVersion': return { dashboard: { publishedVersion: null } };
      default: return {};
    }
  },
}));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ isAuthenticated: true, claims: { authorities: ['device:read', 'dashboard:read', 'dashboard:write'] } }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));

import { GraphQLRequestError } from '@devicechain/client';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { invalidateTenantSession } from '@/auth/tenantSession';
import { DashboardWorkspace } from './DashboardWorkspace';

const resolver: DeviceResolver = { devicesForAnchor: async () => [], deviceExists: async () => true };
const registry = createHostWidgetRegistry([]);
const ops = (name: string) => net.ops.filter(({ op }) => op === name);
const flush = () => act(async () => { await new Promise((done) => setTimeout(done, 0)); });
const menu = (trigger: HTMLElement) => fireEvent.pointerDown(trigger, { button: 0, ctrlKey: false, pointerType: 'mouse' });

beforeEach(() => {
  vi.stubGlobal('ResizeObserver', class { observe() {} unobserve() {} disconnect() {} });
  Element.prototype.scrollIntoView ??= () => {};
  net.ops.length = 0;
  net.on = () => ({ buildingsByToken: [] });
  invalidateTenantSession();
  net.buildings = () => ({ buildings: { results: [{ token: 'b-7f3a', name: 'Juniper House', publishedVersion: 1 }], pagination: { pageStart: 1, pageEnd: 1, totalRecords: 1 } } });
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

function open(widgets: unknown[] = []) {
  render(
    <MemoryRouter>
      <ConfirmProvider>
        <DashboardWorkspace token="plant" name="Plant" updatedAt="2026-12-29T09:00:00Z" resolver={resolver} registry={registry}
          loaded={parseDashboardDefinition({ title: 'Plant', widgets }, { catalog: registry.catalog })} />
      </ConfirmProvider>
    </MemoryRouter>,
  );
  fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
}

async function addBuilding() {
  open();
  await flush();
  menu(screen.getByRole('button', { name: /add widget/i }));
  fireEvent.click(await screen.findByTestId('add-widget-building'));
  return within(await screen.findByTestId('widget-option-field-buildingToken'));
}

describe('the building widget in the dashboard editor', () => {
  it('is picked by name, shows the author their rooms, and saves an ID and a title', { timeout: 30_000 }, async () => {
    const field = await addBuilding();
    await waitFor(() => expect(field.getByRole<HTMLButtonElement>('button', { name: /^Building/ }).disabled).toBe(false));
    fireEvent.click(field.getByRole('button', { name: /^Building/ }));
    fireEvent.click(within(await screen.findByRole('dialog')).getByText('Juniper House'));
    // The canvas shows it live: these are the author's own rooms, and they must not be stored.
    expect(await screen.findByRole('button', { name: /^Pump 1, Laboratory/ })).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: /^save$/i }));
    await waitFor(() => expect(ops('UpdateDashboard')).toHaveLength(1));
    const text = ops('UpdateDashboard')[0].variables.request.definition as string;
    expect(JSON.parse(text).widgets[0]).toEqual({ id: expect.any(String), type: 'building', widget: { version: expect.any(String), optionsVersion: 1, sdkApiVersion: 1 }, layout: expect.any(Object), options: { title: 'Building', buildingToken: 'b-7f3a' } });
    expect(text).not.toMatch(/Juniper|Laboratory|Pump|pump-1|room-key|outline/);

    fireEvent.click(screen.getByRole('button', { name: /history/i }));
    const publish = await screen.findByRole<HTMLButtonElement>('button', { name: /publish version/i });
    await waitFor(() => expect(publish.disabled).toBe(false));
    fireEvent.click(publish);
    await waitFor(() => expect(ops('PublishDashboard')).toHaveLength(1));
    expect(ops('PublishDashboard')[0].variables).toEqual({ token: 'plant', expectedUpdatedAt: '2026-12-29T10:00:00Z', label: null, description: null });
  });

  it('the preview on made-up data asks the server for nothing', { timeout: 30_000 }, async () => {
    const field = await addBuilding();
    await waitFor(() => expect(field.getByRole<HTMLButtonElement>('button', { name: /^Building/ }).disabled).toBe(false));
    fireEvent.click(field.getByRole('button', { name: /^Building/ }));
    fireEvent.click(within(await screen.findByRole('dialog')).getByText('Juniper House'));
    await flush();
    const before = net.ops.length;
    fireEvent.click(screen.getByRole('button', { name: /^preview$/i }));
    expect(await screen.findByText(/live dashboard only/)).toBeTruthy();
    await flush();
    expect(net.ops.slice(before)).toEqual([]);
  });

  it('the settings of a building in the preview load no list, and show the stored ID', { timeout: 30_000 }, async () => {
    const field = await addBuilding();
    await waitFor(() => expect(field.getByRole<HTMLButtonElement>('button', { name: /^Building/ }).disabled).toBe(false));
    fireEvent.click(field.getByRole('button', { name: /^Building/ }));
    fireEvent.click(within(await screen.findByRole('dialog')).getByText('Juniper House'));
    await flush();
    const before = net.ops.length;
    fireEvent.click(screen.getByRole('button', { name: /^preview$/i }));
    await flush();
    const shown = within(screen.getByTestId('widget-option-field-buildingToken'));
    expect(shown.getByText('b-7f3a')).toBeTruthy();
    expect(shown.queryByRole('button', { name: /^Building/ })).toBeNull();
    expect(document.body.textContent).not.toContain('Juniper House');
    // Chosen again in the preview, it still asks for nothing.
    fireEvent.click(screen.getByRole('button', { name: /close/i }));
    fireEvent.pointerDown(screen.getByRole('group', { name: /^Building, / }));
    expect(await screen.findByTestId('widget-option-field-buildingToken')).toBeTruthy();
    await flush();
    expect(net.ops.slice(before)).toEqual([]);
  });

  it('one already on a board stays when buildings are switched off: it opens, says why, and is saved as it was', { timeout: 30_000 }, async () => {
    const off = () => { throw new GraphQLRequestError('off', 200, [{ message: 'off', extensions: { code: 'FEATURE_SWITCHED_OFF' } }] as never); };
    net.buildings = off;
    net.on = off;
    const stored = { id: 'house', type: 'building', widget: { version: '1.0.0', optionsVersion: 1, sdkApiVersion: 1 }, layout: { base: { col: 1, row: 1, colSpan: 8, rowSpan: 5 } }, options: { title: 'Our house', buildingToken: 'b-7f3a' } };
    open([stored]);
    await flush();
    menu(screen.getByRole('button', { name: /add widget/i }));
    await screen.findByTestId('add-widget-label');
    expect(screen.queryByTestId('add-widget-building')).toBeNull();
    fireEvent.click(screen.getByTestId('add-widget-label'));

    fireEvent.pointerDown(screen.getByRole('group', { name: /^Our house, / }));
    const field = within(await screen.findByTestId('widget-option-field-buildingToken'));
    expect((await field.findByRole('alert')).textContent).toBe('Buildings are not switched on for this installation.');
    expect(field.getByRole<HTMLInputElement>('textbox', { name: 'Building' }).value).toBe('b-7f3a');

    fireEvent.click(screen.getByRole('button', { name: /^save$/i }));
    await waitFor(() => expect(ops('UpdateDashboard')).toHaveLength(1));
    const { widgets } = JSON.parse(ops('UpdateDashboard')[0].variables.request.definition);
    expect(widgets.map(({ type }: { type: string }) => type)).toEqual(['building', 'label']);
    expect(widgets[0]).toMatchObject({ id: 'house', options: stored.options });
  });

  it('says why there is no list when buildings are switched off, and still takes a typed ID', async () => {
    net.buildings = () => { throw new GraphQLRequestError('off', 200, [{ message: 'off', extensions: { code: 'FEATURE_SWITCHED_OFF' } }] as never); };
    const field = await addBuilding();
    expect((await field.findByRole('alert')).textContent).toBe('Buildings are not switched on for this installation.');
    fireEvent.change(field.getByRole('textbox', { name: 'Building' }), { target: { value: 'b-9' } });
    expect(field.getByRole<HTMLInputElement>('textbox', { name: 'Building' }).value).toBe('b-9');
  });
});
