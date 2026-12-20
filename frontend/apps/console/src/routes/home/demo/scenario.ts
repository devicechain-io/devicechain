// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { parseDashboardDefinition } from '@devicechain/dashboards';
import { hostWidgetCatalog } from '@devicechain/host-widgets';

export const ALIAS_SCHEME = 'custom.demo-cold-storage';
export const DEMO_DURATION = 20 * 60_000;
export const SEND_INTERVAL = 5_000;

export const devices = Array.from({ length: 12 }, (_, index) => 'sensor-' + (index + 1));
export const metrics = ['temperature', 'door'] as const;
export const removalOrder = [
  'dashboard', 'integration', ...devices, 'rule', ...metrics, 'type', 'profile',
];

export const demoToken = (id: string, item: string) => 'demo-cold-' + id + '-' + item;
export const demoMarker = (id: string) => 'DeviceChain live demo ' + id;

export interface DemoNames {
  dashboard: string;
  profile: string;
  type: string;
  rule: string;
  integration: string;
  sensor: (number: number) => string;
  temperature: string;
  door: string;
  picker: string;
  temperatureTrend: string;
  doorTrend: string;
  alarms: string;
}

export function readings(id: string, startedAt: number, now: number) {
  const seconds = (now - startedAt) / 1_000;
  const ts = new Date(now).toISOString();
  return devices.map((device, i) => {
    const stuck = i === 0 && seconds >= 30 && seconds < 240;
    const warming = i === 0 ? 8 * Math.max(0, Math.min(1, (seconds - 30) / 45, (300 - seconds) / 60)) : 0;
    return {
      id: demoToken(id, device),
      ts,
      door: stuck || (i !== 0 && (seconds + i * 7) % 90 < 10),
      temperature: Number((3.5 + (i % 5) * 0.35 + Math.sin(seconds / 13 + i) * 0.45 + warming).toFixed(2)),
    };
  });
}

export function alarmRule(token: string, name: string) {
  return JSON.stringify({
    id: token,
    name,
    type: 'duration',
    hold: '75s',
    severity: 'major',
    when: { cel: '"door" in m && "temperature" in m && m["door"] == 1.0 && m["temperature"] > 8.0' },
    actions: [{ type: 'raiseAlarm', raiseAlarm: { alarmKey: token } }],
  });
}

export function demoBoard(id: string, names: DemoNames) {
  const slot = (measurements: string[]) => ({ kind: 'slot', slot: 'sensor', measurements });
  const grid = (col: number, row: number, cols: number, rows: number) => ({ mode: 'grid', col, row, cols, rows });
  return parseDashboardDefinition({
    schemaVersion: 3,
    title: names.dashboard,
    canvas: {
      breakpoints: { base: 0, wide: 850 },
      grid: { columns: 12, gutter: 8, minCellSize: 52, padding: 0 },
      sizing: 'fill',
    },
    slots: {
      sensor: {
        label: names.picker, type: 'device', boardPicker: true,
        candidates: { deviceType: demoToken(id, 'type') },
        defaultBinding: { kind: 'device', deviceToken: demoToken(id, devices[0]) },
      },
    },
    widgets: [
      {
        id: 'temperature-trend', type: 'timeseries-chart',
        layout: { base: grid(0, 0, 12, 5), wide: grid(0, 0, 6, 5) },
        datasource: slot(['temperature']),
        options: { title: names.temperatureTrend, unit: '°C', windowSeconds: 300 },
      },
      {
        id: 'door-trend', type: 'timeseries-chart',
        layout: { base: grid(0, 5, 12, 4), wide: grid(6, 0, 6, 5) },
        datasource: slot(['door']),
        options: { title: names.doorTrend, windowSeconds: 300 },
      },
      {
        id: 'alarms', type: 'alarm-table',
        layout: { base: grid(0, 9, 12, 5), wide: grid(0, 5, 12, 5) },
        datasource: slot([]),
        options: { title: names.alarms },
      },
    ],
  }, { catalog: hostWidgetCatalog() });
}
