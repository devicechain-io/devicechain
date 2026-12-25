// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The recipe a solution is set up from. The event-processing service owns the format and is the
// only judge of it (compileSolution); this is the shape the form edits, the three templates that
// fill it in, and the dashboard drawn from it.
import { parseDashboardDefinition, serializeDefinition, type DashboardDefinition } from '@devicechain/dashboards';
import { defaultWidgetRegistry } from '@/routes/dashboards/editor/widgetRegistry';

export const DATA_TYPES = ['DOUBLE', 'INT', 'BOOLEAN'] as const;
export const COMPARISONS = ['gt', 'ge', 'lt', 'le'] as const;
export const SEVERITIES = ['critical', 'major', 'minor', 'warning'] as const;
export const LAYOUTS = ['overview', 'device', 'alarms'] as const;
export const MAX_READINGS = 8;
export const MAX_ALARMS = 8;

export interface Reading {
  key: string;
  name: string;
  dataType: string;
  unit?: string;
}

export interface Alarm {
  key: string;
  name: string;
  metric: string;
  op: string;
  threshold: number | null;
  forSeconds?: number;
  severity: string;
}

export interface Recipe {
  version: 1;
  token: string;
  name: string;
  description?: string;
  metrics: Reading[];
  alarms: Alarm[];
  dashboard: string;
}

const SPELLED: Record<string, string> = { ä: 'ae', ö: 'oe', ü: 'ue', ß: 'ss' };

/** A name as the ID generator can use it. It drops accented letters: Kühlraum gives kuehlraum, not khlraum. */
export function idSeed(name: string): string {
  return name.toLowerCase().normalize('NFC').replace(/[äöüß]/g, (c) => SPELLED[c]).normalize('NFD').replace(/\p{M}/gu, '');
}

type Translate = (key: string) => string;

export const TEMPLATES = [
  { id: 'coldRoom', image: 'cold-chain' },
  { id: 'device', image: 'device-detail' },
  { id: 'alarms', image: 'alarms-board' },
] as const;

export type TemplateId = (typeof TEMPLATES)[number]['id'];

/** A template as a filled-in recipe. Every value in it is a starting point the user can change. */
export function templateRecipe(id: TemplateId, t: Translate): Recipe {
  const temperature: Reading = { key: 'temperature', name: t('readingTemperature'), dataType: 'DOUBLE', unit: '°C' };
  const base = { version: 1 as const, token: '', name: t(`template_${id}`), description: '' };
  switch (id) {
    case 'coldRoom':
      return {
        ...base,
        metrics: [temperature, { key: 'battery', name: t('readingBattery'), dataType: 'DOUBLE', unit: '%' }],
        alarms: [
          { key: 'too-warm', name: t('alarmTooWarm'), metric: 'temperature', op: 'gt', threshold: 8, forSeconds: 600, severity: 'critical' },
          { key: 'low-battery', name: t('alarmLowBattery'), metric: 'battery', op: 'lt', threshold: 20, forSeconds: 0, severity: 'warning' },
        ],
        dashboard: 'overview',
      };
    case 'device':
      return {
        ...base,
        metrics: [temperature, { key: 'humidity', name: t('readingHumidity'), dataType: 'DOUBLE', unit: '%' }],
        alarms: [
          { key: 'too-warm', name: t('alarmTooWarm'), metric: 'temperature', op: 'gt', threshold: 30, forSeconds: 300, severity: 'major' },
        ],
        dashboard: 'device',
      };
    case 'alarms':
      return {
        ...base,
        metrics: [temperature, { key: 'running', name: t('readingRunning'), dataType: 'BOOLEAN' }],
        alarms: [
          { key: 'overheated', name: t('alarmOverheated'), metric: 'temperature', op: 'gt', threshold: 80, forSeconds: 0, severity: 'critical' },
          { key: 'too-warm', name: t('alarmTooWarm'), metric: 'temperature', op: 'gt', threshold: 60, forSeconds: 300, severity: 'warning' },
          { key: 'stopped', name: t('alarmStopped'), metric: 'running', op: 'eq', threshold: 0, forSeconds: 60, severity: 'major' },
        ],
        dashboard: 'alarms',
      };
  }
}

/** Replaces one reading and keeps the alarms that watch it consistent with the change. */
export function changeReading(recipe: Recipe, index: number, next: Reading): Recipe {
  const before = recipe.metrics[index];
  return {
    ...recipe,
    metrics: recipe.metrics.map((m, i) => (i === index ? next : m)),
    alarms: recipe.alarms.map((a) => {
      if (a.metric !== before.key) return a;
      const renamed = { ...a, metric: next.key };
      return (before.dataType === 'BOOLEAN') === (next.dataType === 'BOOLEAN') ? renamed : watch(renamed, next);
    }),
  };
}

/** Points an alarm at a reading, with the comparison that kind of reading takes. */
export function watch(alarm: Alarm, reading: Reading): Alarm {
  const onOff = reading.dataType === 'BOOLEAN';
  if (onOff === (alarm.op === 'eq')) return { ...alarm, metric: reading.key };
  return { ...alarm, metric: reading.key, op: onOff ? 'eq' : 'gt', threshold: onOff ? 1 : null };
}

/** The first `prefix-N` no entry uses yet. */
function freeKey(prefix: string, used: readonly { key: string }[]): string {
  let n = 1;
  while (used.some((u) => u.key === `${prefix}-${n}`)) n++;
  return `${prefix}-${n}`;
}

export function newReading(recipe: Recipe): Reading {
  return { key: freeKey('reading', recipe.metrics), name: '', dataType: 'DOUBLE', unit: '' };
}

/** A new alarm on the first reading, waiting for its limit. */
export function newAlarm(recipe: Recipe): Alarm {
  const alarm = { key: freeKey('alarm', recipe.alarms), name: '', metric: '', op: 'gt', threshold: null, forSeconds: 0, severity: 'major' };
  return watch(alarm, recipe.metrics[0]);
}

const SLOT = 'device';

/** The bindings a preview draws the board with: a sample device, by the name it is shown under. */
export const previewBindings = (deviceToken: string) => ({ [SLOT]: { kind: 'device' as const, deviceToken } });

/** The dashboard a recipe asks for, as the definition that is previewed and then created. */
export function recipeDashboard(recipe: Recipe, t: Translate): DashboardDefinition {
  const widgets: object[] = [];
  const add = (type: string, box: [number, number, number, number], options: object, measurements?: string[]) => {
    const [col, row, cols, rows] = box;
    widgets.push({
      id: `w${widgets.length + 1}`,
      type,
      layout: { base: { mode: 'grid', col, row, cols, rows } },
      options,
      ...(measurements && { datasource: { kind: 'slot', slot: SLOT, measurements } }),
    });
  };
  const alarmList = { title: t('widgetActiveAlarms'), state: 'ACTIVE', maxRows: 25 };
  if (recipe.dashboard === 'alarms') {
    // The whole tenant's alarms, so nothing on it needs a device chosen.
    add('alarm-count', [0, 0, 4, 2], { title: t('widgetActive'), state: 'ACTIVE' });
    add('alarm-count', [4, 0, 4, 2], { title: t('widgetCritical'), state: 'ACTIVE', severity: 'CRITICAL' });
    add('alarm-count', [8, 0, 4, 2], { title: t('widgetUnacknowledged'), state: 'ACTIVE', acknowledged: 'false' });
    add('alarm-table', [0, 2, 12, 5], alarmList);
    add('alarm-table', [0, 7, 12, 3], { title: t('widgetCleared'), state: 'CLEARED', maxRows: 25 });
  } else {
    const card = (m: Reading) => ({
      title: m.name,
      measurement: m.key,
      ...(m.unit && { unit: m.unit }),
      precision: m.dataType === 'DOUBLE' ? 1 : 0,
    });
    // One card a reading and the alarm count, filling the row; four to a row when there are more.
    const cards: (Reading | null)[] = [...recipe.metrics, null];
    const width = 12 / Math.min(cards.length, 4);
    cards.forEach((m, i) => {
      const box: [number, number, number, number] = [(i % 4) * width, Math.floor(i / 4) * 2, width, 2];
      if (m) add('latest-card', box, card(m), [m.key]);
      else add('alarm-count', box, { title: t('widgetActiveAlarms'), state: 'ACTIVE' }, []);
    });
    let row = Math.ceil(cards.length / 4) * 2;
    const charted = recipe.metrics.filter((m) => m.dataType !== 'BOOLEAN').map((m) => m.key);
    const keys = charted.length ? charted : recipe.metrics.map((m) => m.key);
    const wide = recipe.dashboard === 'overview';
    add('timeseries-chart', [0, row, wide ? 12 : 8, 4], { title: t('widgetOverTime') }, keys);
    if (!wide) add('table', [8, row, 4, 4], { title: t('widgetLatestValues'), precision: 2 }, []);
    row += 4;
    add('alarm-table', [0, row, 12, 4], alarmList, []);
  }
  return parseDashboardDefinition(
    {
      schemaVersion: 3,
      title: recipe.name,
      canvas: { breakpoints: { base: 0 }, grid: { columns: 12, gutter: 8, minCellSize: 56, padding: 0 }, sizing: 'fill' },
      ...(recipe.dashboard !== 'alarms' && { slots: { [SLOT]: { type: 'device', label: t('widgetDevice') } } }),
      widgets,
    },
    { catalog: defaultWidgetRegistry().catalog },
  );
}

export function dashboardText(definition: DashboardDefinition): string {
  return serializeDefinition(definition);
}
