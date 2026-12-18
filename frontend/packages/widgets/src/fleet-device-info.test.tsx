// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { GraphQLRequestError } from '@devicechain/client';
import { CURRENT_SCHEMA_VERSION, parseDashboardDefinition, UNKNOWN_WIDGET_TYPE, type DeviceInfo, type DevicePresence, type FleetMember, type WidgetDataSource, type WidgetInstance } from '@devicechain/dashboards';
import { createWidgetRegistry, WidgetThemeRootProvider } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { builtinWidgetDefinitions } from './builtin-registry';
import { ConnectedWidget } from './connected-widget';
import { DeviceInfoSource } from './device-info-source';
import { entityInfoWidget } from './widgets/entity-info-registration';
import { FleetTable } from './widgets/fleet-table';

const ACTIVITY = '2026-12-13T09:55:00.000Z';
const CONNECT = '2026-12-13T09:30:00.000Z';
const DISCONNECT = '2026-12-13T10:15:00.000Z';
const base = { id: 'info', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 6, rows: 4 } } } as const;
const member = (token: string, name: string): FleetMember => ({ token, name, latest: {}, seed: 'ready', observed: [] });
const members = [member('a', 'A pump'), member('b', 'B pump'), member('c', 'C pump')];
const widgetData = { latest: {}, samples: [], error: null, members: { status: 'ready' as const, members, total: 3, truncated: false } };
const identity = (token: string, metadata: string | null): DeviceInfo => ({
  token, name: `Identity ${token}`, externalId: `Serial ${token}`, description: 'Feedwater pump',
  deviceType: { token: 'pump', name: 'Pump' }, metadata, installedPosition: { latitude: 0, longitude: 12.5 },
  positionWithheld: false, anchors: { status: 'ready', values: ['area:east', 'customer:acme', 'asset:pipe'] },
});
const presence = (deviceToken: string, active: boolean): DevicePresence => ({
  deviceToken, active, lastActivityTime: ACTIVITY, lastConnectTime: CONNECT, lastDisconnectTime: DISCONNECT, inactivityTimeout: 600,
});
const options = {
  title: 'Fleet',
  deviceColumns: [
    { source: 'presence' }, { source: 'lastSeen' }, { source: 'deviceType' }, { source: 'location' },
    { source: 'area' }, { source: 'metadata', key: 'address' }, { source: 'metadata', key: 'priority' },
  ],
  thresholds: [{ measurement: 'metadata:priority', value: 10, level: 'critical' }],
};
const table = (values: Record<string, unknown> = options): WidgetInstance => ({
  ...base, type: 'fleet-table', datasource: { kind: 'anchor', anchor: { relationship: 'assigned', targetType: 'area', targetToken: 'plant' }, measurements: [] }, options: values,
});
const devices = (container: HTMLElement) => [...container.querySelectorAll('[data-device]')].map((row) => row.getAttribute('data-device'));
const field = (container: HTMLElement, device: string, col: string) => container.querySelector(`[data-device="${device}"] [data-fleet-field="${col}"]`)!;

function tableSource() {
  return {
    readDeviceInfo: vi.fn(async () => [
      identity('a', '{"address":"12 East","priority":10,"privateNote":"do not display"}'),
      { ...identity('b', '{"priority":2}'), positionWithheld: true, anchors: { status: 'forbidden' as const } },
      identity('hidden', '{"address":"Hidden device"}'),
    ]),
    subscribeDevicePresence: vi.fn<NonNullable<WidgetDataSource['subscribeDevicePresence']>>((_, sink) => {
      sink.next([presence('a', false), presence('b', true), presence('hidden', true)]);
      return () => undefined;
    }),
  };
}

beforeEach(() => { document.documentElement.lang = 'en'; });
afterEach(() => { cleanup(); vi.restoreAllMocks(); });

describe('fleet device columns', () => {
  it('only reads opted-in columns and leaves a stored measurement widget on its original path', () => {
    const source = tableSource();
    const { container } = render(
      <DeviceInfoSource.Provider value={source}>
        <FleetTable widget={table({ columns: [{ measurement: 'temperature', label: 'Temperature' }] })} data={widgetData} />
      </DeviceInfoSource.Provider>,
    );
    expect(source.readDeviceInfo).not.toHaveBeenCalled();
    expect(source.subscribeDevicePresence).not.toHaveBeenCalled();
    expect(container.querySelector('[data-fleet-field]')).toBeNull();
    expect(devices(container)).toEqual(['a', 'b', 'c']);
  });

  it('joins by visible device, separates unknown from offline, and uses the served transition and activity times', async () => {
    const source = tableSource();
    const { container } = render(<DeviceInfoSource.Provider value={source}><FleetTable widget={table()} data={widgetData} /></DeviceInfoSource.Provider>);
    expect(await screen.findByText('12 East')).toBeTruthy();
    expect(source.readDeviceInfo).toHaveBeenCalledWith(['a', 'b', 'c'], true);
    expect(source.subscribeDevicePresence.mock.calls[0][0]).toEqual(['a', 'b', 'c']);
    expect(devices(container)).toEqual(['a', 'b', 'c']);
    expect(container.textContent).not.toMatch(/Hidden device|do not display/);
    expect(field(container, 'a', 'presence').textContent).toContain('Offline');
    expect(field(container, 'a', 'presence').querySelector('time')?.dateTime).toBe(DISCONNECT);
    expect(field(container, 'b', 'presence').querySelector('time')?.dateTime).toBe(CONNECT);
    expect(field(container, 'a', 'lastSeen').querySelector('time')?.dateTime).toBe(ACTIVITY);
    expect(field(container, 'c', 'presence').textContent).toBe('No status yet');
    expect(field(container, 'c', 'presence').querySelector('[data-band]')).toBeNull();
    expect(field(container, 'a', 'presence').querySelector('[data-band="major"]')).toBeTruthy();
    expect(field(container, 'b', 'presence').querySelector('[data-band]')).toBeNull();
    expect(field(container, 'a', 'metadata:priority').querySelector('[data-band="critical"]')).toBeTruthy();
    expect(field(container, 'a', 'deviceType').textContent).toBe('Pump');
    expect(field(container, 'a', 'location').textContent).toBe('0.00000, 12.50000');
    expect(field(container, 'a', 'area').textContent).toBe('east');
    expect(field(container, 'b', 'location').textContent).toBe('Access denied');
    expect(field(container, 'b', 'area').textContent).toBe('Access denied');
    expect(field(container, 'b', 'metadata:address').textContent).toBe('Not recorded');
    expect(field(container, 'c', 'metadata:address').textContent).toBe('Device unavailable');
  });

  it.each(['light', 'dark'])('uses the host severity theme in %s mode', async (mode) => {
    const root = document.createElement('div');
    const channels = mode === 'light' ? '34, 80%, 40%' : '34, 80%, 70%';
    root.style.setProperty('--sev-major', channels);
    document.body.appendChild(root);
    try {
      const { container } = render(
        <WidgetThemeRootProvider root={root}>
          <DeviceInfoSource.Provider value={tableSource()}>
            <FleetTable widget={table()} data={widgetData} />
          </DeviceInfoSource.Provider>
        </WidgetThemeRootProvider>,
        { container: root },
      );
      const offline = field(container, 'a', 'presence').querySelector<HTMLElement>('[data-band="major"]')!;
      const reference = document.createElement('span');
      reference.style.color = `hsl(${channels})`;
      expect(offline.style.color).toBe(reference.style.color);
      expect(offline.textContent).toContain('Offline');
    } finally {
      cleanup();
      root.remove();
    }
  });

  it('sorts from focusable headers with missing values last, and exports all rows in the same order', async () => {
    const saved: Blob[] = [];
    vi.spyOn(URL, 'createObjectURL').mockImplementation((blob) => { saved.push(blob as Blob); return 'blob:csv'; });
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => undefined);
    vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => undefined);
    const { container } = render(<DeviceInfoSource.Provider value={tableSource()}><FleetTable widget={table()} data={widgetData} /></DeviceInfoSource.Provider>);
    await screen.findByText('12 East');
    const header = screen.getByRole('columnheader', { name: 'priority' });
    const button = within(header).getByRole('button');
    button.focus();
    expect(document.activeElement).toBe(button);
    fireEvent.click(button);
    expect(header.getAttribute('aria-sort')).toBe('ascending');
    expect(devices(container)).toEqual(['b', 'a', 'c']);
    fireEvent.click(button);
    expect(header.getAttribute('aria-sort')).toBe('descending');
    expect(devices(container)).toEqual(['a', 'b', 'c']);
    fireEvent.click(await screen.findByRole('button', { name: 'Export data' }));
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Download CSV' }));
    await vi.waitFor(() => expect(saved).toHaveLength(1));
    const csv = new TextDecoder().decode(await saved[0].arrayBuffer()).trimEnd().split('\r\n');
    expect(csv[0]).toBe('Device,Device token,Presence,Since,Last seen,Device type,Installed location,Areas,address,priority');
    expect(csv[1]).toBe(`A pump,a,Offline,${DISCONNECT},${ACTIVITY},Pump,"0.00000, 12.50000",east,12 East,10`);
    expect(csv[3]).toContain('C pump,c,No status yet');
  });

  it('recovers when a failed presence poll is followed by a snapshot, and shows a metadata permission refusal', async () => {
    let say!: Parameters<NonNullable<WidgetDataSource['subscribeDevicePresence']>>[1];
    const source = {
      readDeviceInfo: async () => { throw new GraphQLRequestError('forbidden', 200, [{ message: 'denied', extensions: { code: 'FORBIDDEN' } }]); },
      subscribeDevicePresence: (_: readonly string[], sink: typeof say) => { say = sink; return () => undefined; },
    };
    const { container } = render(<DeviceInfoSource.Provider value={source}><FleetTable widget={table()} data={widgetData} /></DeviceInfoSource.Provider>);
    expect(field(container, 'a', 'presence').textContent).toBe('Loading…');
    act(() => say.error?.(new Error('offline API')));
    expect(field(container, 'a', 'presence').textContent).toBe('Could not read');
    act(() => say.next([presence('a', true)]));
    expect(field(container, 'a', 'presence').textContent).toContain('Online');
    await vi.waitFor(() => expect(field(container, 'a', 'deviceType').textContent).toBe('Access denied'));
  });
});

describe('opt-in entity information', () => {
  const registry = createWidgetRegistry([...builtinWidgetDefinitions, entityInfoWidget]);
  const cardType = 'devicechain/entity-info';
  const makeCard = (token: string) => ({
    ...base, type: cardType, widget: { version: '1.0.0', optionsVersion: 1 },
    datasource: { kind: 'device', deviceToken: token, measurements: [] },
    options: { attributes: [{ key: 'address', label: 'Street' }, { key: 'serviceDue' }] },
  });
  const definition = (token: string) => ({ schemaVersion: CURRENT_SCHEMA_VERSION, widgets: [makeCard(token)] });
  const parseCard = (token: string) => parseDashboardDefinition(definition(token), { catalog: registry.catalog }).widgets[0];
  const source: WidgetDataSource = {
    isDatasourceAvailable: async () => true,
    subscribeWidget: () => () => undefined,
    subscribeAlarms: () => () => undefined,
    subscribeCommands: () => () => undefined,
    subscribeLocations: () => () => undefined,
    readDeviceInfo: async (tokens) => tokens.map((token) => identity(token, '{"address":"12 East","ignored":"private"}')),
    subscribePresence: (ds, sink) => {
      if (ds.kind === 'device') {
        sink.roster({ total: 1, unbound: false, members: [{ token: ds.deviceToken, name: null }] });
        sink.next([presence(ds.deviceToken, false)]);
      }
      return () => undefined;
    },
  };

  it('requires catalog registration and shows only the current binding and authored metadata keys', async () => {
    expect(parseDashboardDefinition(definition('a')).widgets[0].type).toBe(UNKNOWN_WIDGET_TYPE);
    const view = render(<ConnectedWidget widget={parseCard('a')} hub={source} registry={registry} />);
    expect(await screen.findByText('Identity a')).toBeTruthy();
    expect(screen.getByText('Serial a')).toBeTruthy();
    expect(screen.getByText('Feedwater pump')).toBeTruthy();
    expect(screen.getByText('Pump')).toBeTruthy();
    expect(screen.getByText('east')).toBeTruthy();
    expect(screen.getByText('acme')).toBeTruthy();
    expect(screen.getByText('12 East')).toBeTruthy();
    expect(screen.getByText('Not recorded')).toBeTruthy();
    expect(view.container.textContent).not.toContain('private');
    expect((await screen.findByText('Offline')).parentElement?.querySelector('time')?.dateTime).toBe(DISCONNECT);
    view.rerender(<ConnectedWidget widget={parseCard('b')} hub={source} registry={registry} />);
    expect(screen.queryByText('Identity a')).toBeNull();
    expect(await screen.findByText('Identity b')).toBeTruthy();
  });

  it('discards a late identity response from the previous binding', async () => {
    let finishOld!: (rows: DeviceInfo[]) => void;
    const hub: WidgetDataSource = {
      ...source,
      readDeviceInfo: (tokens) => tokens.includes('a')
        ? new Promise((resolve) => { finishOld = resolve; })
        : Promise.resolve([identity('b', null)]),
    };
    const view = render(<ConnectedWidget widget={parseCard('a')} hub={hub} registry={registry} />);
    await vi.waitFor(() => expect(finishOld).toBeTypeOf('function'));
    view.rerender(<ConnectedWidget widget={parseCard('b')} hub={hub} registry={registry} />);
    expect(await screen.findByText('Identity b')).toBeTruthy();
    await act(async () => finishOld([identity('a', '{"address":"wrong address"}')]));
    expect(screen.getByText('Identity b')).toBeTruthy();
    expect(screen.queryByText('wrong address')).toBeNull();
  });

  it.each([
    ['en', 'No status yet', 'Device information'],
    ['es', 'Sin estado todavía', 'Información del dispositivo'],
    ['zh-CN', '暂无状态', '设备信息'],
    ['de', 'Noch kein Status', 'Geräteinformationen'],
  ])('localizes the card in %s with no device-state row', async (lang, unknown, title) => {
    document.documentElement.lang = lang;
    const hub: WidgetDataSource = {
      ...source,
      subscribePresence: (_ds, sink) => {
        sink.roster({ total: 1, unbound: false, members: [{ token: 'a', name: null }] });
        sink.next([]);
        return () => undefined;
      },
    };
    render(<ConnectedWidget widget={parseCard('a')} hub={hub} registry={registry} />);
    expect(await screen.findByText(unknown)).toBeTruthy();
    expect(screen.getByRole('region', { name: title }).tabIndex).toBe(0);
  });
});
