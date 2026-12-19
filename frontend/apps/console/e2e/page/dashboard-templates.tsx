// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import '@fontsource-variable/inter';
import '@/index.css';

import {
  createDeviceResolver, DashboardHub, SyntheticDataSource,
  type AlarmRow, type AlarmStreamSink, type AlarmSubscription,
  type DatasourceSelector, type PresenceSink, type SlotBinding, type WidgetStreamSink,
} from '@devicechain/dashboards';
import { DashboardRenderer } from '@devicechain/widgets';
import i18n from 'i18next';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { AuthProvider } from '@/auth/AuthProvider';
import { ConfirmProvider } from '@/components/ui/confirm-dialog';
import { ToastProvider } from '@/components/ui/toast';
import DashboardsPage from '@/routes/dashboards/DashboardsPage';
import { defaultWidgetRegistry } from '@/routes/dashboards/editor/widgetRegistry';
import { prepareImport } from '@/routes/dashboards/import/importDefinition';
import { DASHBOARD_TEMPLATES, templateJson } from '@/routes/dashboards/import/templates';

const params = new URLSearchParams(location.search);
const id = params.get('board');
const theme = params.get('theme');
const sample = !params.has('unbound');
const now = Date.now();
const minutesAgo = (minutes: number) => new Date(now - minutes * 60_000).toISOString();

const devices: Record<string, string> = {
  'fleet-overview': 'atrium-probe',
  'device-detail': 'loading-bay-sensor',
  'smart-building': 'west-wing-thermostat',
  energy: 'main-panel-meter',
  'cold-chain': 'freezer-02',
  'indoor-air-quality': 'meeting-room-monitor',
};

const readings: Record<string, [baseline: number, variation: number]> = {
  temperature: id === 'cold-chain' ? [-18.3, 1.4] : [22.4, 1.2],
  setpoint: [21.5, 0.1],
  humidity: [46.4, 1.6],
  power_kw: [42.8, 8],
  energy_kwh: [1842, 35],
  voltage: [232.4, 2.1],
  battery: [84, 0],
  co2: [695, 145],
  pm25: [8.1, 2.8],
};

const alarmFixtures = [
  { alarmKey: 'temperature-high', originatorToken: 'freezer-02', severity: 'CRITICAL', lastValue: -14.7 },
  { alarmKey: 'link-lost', originatorToken: 'warehouse-gateway', severity: 'MAJOR', lastValue: null },
  { alarmKey: 'humidity-high', originatorToken: 'atrium-probe', severity: 'MINOR', lastValue: 69.8 },
  { alarmKey: 'battery-low', originatorToken: 'loading-bay-sensor', severity: 'WARNING', lastValue: 16 },
  { alarmKey: 'air-quality-restored', originatorToken: 'meeting-room-monitor', severity: 'WARNING', lastValue: 780 },
] as const;

class TemplateSamples extends SyntheticDataSource {
  override subscribeWidget(source: DatasourceSelector, sink: WidgetStreamSink) {
    const names = source.measurements.length ? source.measurements : ['temperature', 'humidity', 'battery'];
    const deviceToken = source.kind === 'device' ? source.deviceToken : 'sample-sensor';
    for (let minute = 59; minute >= 0; minute--) {
      const elapsed = 59 - minute;
      for (const name of names) {
        const [baseline, variation] = readings[name];
        const wave = name === 'energy_kwh'
          ? elapsed / 59
          : Math.sin(elapsed / 7) * 0.8 + Math.sin(elapsed * 1.4) * 0.2;
        sink.next({
          id: name + minute,
          deviceToken,
          eventType: 0,
          occurredTime: minutesAgo(minute),
          name,
          value: baseline + variation * wave,
          classifier: null,
        });
      }
    }
    return () => {};
  }

  override subscribeAlarms(filter: AlarmSubscription, sink: AlarmStreamSink) {
    const relevant: AlarmRow[] = alarmFixtures.map<AlarmRow>((alarm, i) => ({
      ...alarm,
      token: 'sample-alarm-' + i,
      originatorType: 'device',
      metricKey: i === 0 ? 'temperature' : 'status',
      state: i === 4 ? 'CLEARED' : 'ACTIVE',
      acknowledged: i === 2 || i === 4,
      raisedTime: minutesAgo(3 + i * 6),
      clearedTime: i === 4 ? minutesAgo(9) : null,
      acknowledgedTime: i === 2 || i === 4 ? minutesAgo(6) : null,
      acknowledgedBy: null,
    })).filter((alarm) =>
      (!filter.state || filter.state === alarm.state) &&
      (!filter.severity || filter.severity === alarm.severity) &&
      (filter.acknowledged == null || filter.acknowledged === alarm.acknowledged) &&
      (filter.datasource?.kind !== 'device' || filter.datasource.deviceToken === alarm.originatorToken),
    );
    sink.next({ alarms: relevant.slice(0, filter.pageSize), total: relevant.length });
    return () => {};
  }

  override subscribePresence(source: DatasourceSelector, sink: PresenceSink) {
    if (source.kind !== 'device') return super.subscribePresence(source, sink);
    const token = source.deviceToken;
    const active = token !== 'warehouse-gateway';
    sink.roster({ members: [{ token, name: null }], total: 1, unbound: false });
    sink.next([{ deviceToken: token, active, lastActivityTime: minutesAgo(active ? 0.3 : 45), inactivityTimeout: 600 }]);
    return () => {};
  }
}

const dashboardRows = [
  { token: 'warehouse-shift', name: 'Warehouse shift', description: 'Live alarms and sensor health' },
  { token: 'west-wing', name: 'West wing', description: 'Room comfort and building conditions' },
  { token: 'meter-room', name: 'Meter room', description: 'Power demand and electricity use' },
].map((row) => ({ ...row, updatedAt: minutesAgo(18), createdAt: minutesAgo(2520), publishedVersion: 2 }));
const deviceRows = Object.values(devices).map((token) => ({
  token, name: token.replace(/-/g, ' '),
}));
const pageOf = (results: unknown[]) => ({
  results,
  pagination: { pageStart: 1, pageEnd: results.length, totalRecords: results.length },
});

const fetchPage = window.fetch.bind(window);
window.fetch = async (input, init) => {
  const url = typeof input === 'string' ? input : input instanceof URL ? input.href : input.url;
  if (!url.includes('/graphql')) return fetchPage(input, init);
  const body = JSON.parse(String(init?.body ?? '{}')) as { query?: string };
  const op = /(?:query|mutation)\s+(\w+)/.exec(body.query ?? '')?.[1] ?? '?';
  const data: Record<string, unknown> = {
    Dashboards: { dashboards: pageOf(dashboardRows) },
    Dashboard: { dashboard: null },
    Devices: { devices: pageOf(deviceRows) },
    DashboardAlarms: { alarms: pageOf([]) },
  };
  const result = data[op] ? { data: data[op] } : { errors: [{ message: 'Unexpected fixture query ' + op }] };
  return Response.json(result);
};

async function main() {
  document.documentElement.classList.toggle('dark', theme === 'dark');
  await i18n.changeLanguage(params.get('lang') ?? 'en');
  const root = createRoot(document.getElementById('root')!);
  if (!id) {
    const authorities = ['dashboard:read', 'dashboard:write'];
    if (!params.has('limited')) authorities.push('device:read');
    const claims = btoa(JSON.stringify({ sub: 'test-author', tenant: 'facilities', authorities, exp: Math.floor(now / 1000) + 3600 }));
    const token = 'header.' + claims + '.fixture';
    localStorage.setItem('dc-auth', JSON.stringify({ accessToken: token, refreshToken: token }));
    root.render(
      <MemoryRouter>
        <ToastProvider><ConfirmProvider><AuthProvider><DashboardsPage /></AuthProvider></ConfirmProvider></ToastProvider>
      </MemoryRouter>,
    );
    return;
  }

  const template = DASHBOARD_TEMPLATES.find((entry) => entry.id === id);
  if (!template) throw new Error('Unknown starter dashboard');
  const registry = defaultWidgetRegistry();
  const { definition } = prepareImport(templateJson(template, (key) => i18n.t(key, { ns: 'dashboards' })), registry.catalog);
  const bindings: Record<string, SlotBinding> = {};
  if (sample) {
    for (const slot of Object.keys(definition.slots ?? {})) {
      const deviceToken = slot === 'primary' ? 'line-04-controller' : slot === 'backup' ? 'warehouse-gateway' : devices[id];
      bindings[slot] = { kind: 'device', deviceToken };
    }
  }
  const hub = sample ? new TemplateSamples() : new DashboardHub({ resolver: createDeviceResolver(), authorities: [] });
  root.render(
    <main className="p-3 sm:p-5">
      {!params.has('thumbnail') && <h1 className="mb-3 text-xl font-semibold">{definition.title}</h1>}
      <div data-testid="starter-board"><DashboardRenderer definition={definition} hub={hub} registry={registry} bindings={bindings} seedHistory={false} timeZone="UTC" /></div>
    </main>,
  );
}

void main();
