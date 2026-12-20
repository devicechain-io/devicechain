// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isRecord } from './is-record';
import type { DashboardDefinition, DatasourceSelector, SlotBinding } from './types';
import { resolveWidgetDatasource } from './bindings';

export const BROADCAST_TRANSITIONS = ['push', 'pan', 'reveal'] as const;
export const BROADCAST_SEVERITIES = ['INDETERMINATE', 'WARNING', 'MINOR', 'MAJOR', 'CRITICAL'] as const;
export const BROADCAST_MAX_SCENES = 24;
export const BROADCAST_MAX_WIDGETS = 4;
export const BROADCAST_SCENE_SECONDS = [3, 300] as const;
export const BROADCAST_HOLD_SECONDS = [3, 60] as const;

export interface BroadcastScene {
  title: string;
  caption?: string;
  /** Omitted means the whole authored board. Otherwise these widgets fill the stage. */
  widgetIds?: string[];
  durationSeconds: number;
  transition: (typeof BROADCAST_TRANSITIONS)[number];
}

export interface BroadcastShow {
  site?: string;
  scenes: BroadcastScene[];
  alarm?: {
    minimumSeverity: (typeof BROADCAST_SEVERITIES)[number];
    holdSeconds: number;
  };
}

function seconds(value: unknown, [min, max]: readonly [number, number]): value is number {
  return typeof value === 'number' && Number.isInteger(value) && value >= min && value <= max;
}

/** Invalid optional presentation data falls back to the normal board. */
export function parseBroadcastShow(raw: unknown): BroadcastShow | undefined {
  if (!isRecord(raw) || !Array.isArray(raw.scenes) || raw.scenes.length < 1 || raw.scenes.length > BROADCAST_MAX_SCENES) {
    return undefined;
  }
  const scenes: BroadcastScene[] = [];
  for (const item of raw.scenes) {
    if (!isRecord(item) || typeof item.title !== 'string' || !seconds(item.durationSeconds, BROADCAST_SCENE_SECONDS)) {
      return undefined;
    }
    const transition = BROADCAST_TRANSITIONS.find((name) => name === item.transition);
    if (!transition) return undefined;
    const scene: BroadcastScene = { title: item.title, durationSeconds: item.durationSeconds, transition };
    if (typeof item.caption === 'string' && item.caption.trim()) scene.caption = item.caption;
    if (item.widgetIds !== undefined) {
      if (!Array.isArray(item.widgetIds) || item.widgetIds.length < 1 || item.widgetIds.length > BROADCAST_MAX_WIDGETS ||
          !item.widgetIds.every((id) => typeof id === 'string' && id.length > 0)) return undefined;
      scene.widgetIds = [...new Set<string>(item.widgetIds)];
    }
    scenes.push(scene);
  }
  const show: BroadcastShow = { scenes };
  if (typeof raw.site === 'string' && raw.site.trim()) show.site = raw.site;
  const alarm = raw.alarm;
  if (isRecord(alarm) && seconds(alarm.holdSeconds, BROADCAST_HOLD_SECONDS)) {
    const minimumSeverity = BROADCAST_SEVERITIES.find((severity) => severity === alarm.minimumSeverity);
    if (minimumSeverity) show.alarm = { minimumSeverity, holdSeconds: alarm.holdSeconds };
  }
  return show;
}

export function broadcastFrame(definition: DashboardDefinition, scene: BroadcastScene): DashboardDefinition {
  if (!scene.widgetIds) return definition;
  const byId = new Map(definition.widgets.map((widget) => [widget.id, widget]));
  const count = scene.widgetIds.length;
  const columns = count === 1 ? 4 : 8;
  return {
    ...definition,
    canvas: {
      ...definition.canvas,
      breakpoints: {},
      sizing: 'fill',
      grid: { columns, minCellSize: 72, gutter: 12, padding: 0 },
    },
    widgets: scene.widgetIds.flatMap((id, index) => {
      const widget = byId.get(id);
      if (!widget) return [];
      const cols = count === 3 && index === 0 ? columns : 4;
      const col = count === 3 ? Math.max(0, index - 1) * 4 : (index % 2) * 4;
      const row = count === 3 ? (index === 0 ? 0 : 3) : Math.floor(index / 2) * 3;
      return [{ ...widget, layout: { base: { mode: 'grid', col, row, cols, rows: 3 } } }];
    }),
  };
}

type AlarmDatasource = Extract<DatasourceSelector, { kind: 'device' | 'anchor' }>;

export interface BroadcastAlarmScope {
  datasource: AlarmDatasource;
  /** One entry per matching widget. The most specific scene wins. */
  frames: { scene: number; focusSize?: number; measurements: readonly string[] }[];
}

export function broadcastAlarmScopes(
  definition: DashboardDefinition,
  show: BroadcastShow,
  bindings: Record<string, SlotBinding> | undefined,
): BroadcastAlarmScope[] {
  const scopes = new Map<string, BroadcastAlarmScope>();
  const fallback = Math.max(0, show.scenes.findIndex((scene) => !scene.widgetIds));
  function add(source: DatasourceSelector | undefined, widgetId?: string) {
    if (source?.kind !== 'device' && source?.kind !== 'anchor') return;
    const datasource: AlarmDatasource = source.kind === 'device'
      ? { kind: 'device', deviceToken: source.deviceToken, measurements: [] }
      : { kind: 'anchor', anchor: source.anchor, measurements: [] };
    const key = JSON.stringify(datasource);
    const scope = scopes.get(key) ?? { datasource, frames: [] };
    if (widgetId !== undefined) {
      show.scenes.forEach((scene, index) => {
        if (!scene.widgetIds || scene.widgetIds.includes(widgetId)) {
          scope.frames.push({ scene: index, focusSize: scene.widgetIds?.length, measurements: source.measurements });
        }
      });
    }
    scopes.set(key, scope);
  }
  for (const widget of definition.widgets) add(resolveWidgetDatasource(widget.datasource, bindings), widget.id);
  for (const binding of Object.values(bindings ?? {})) add({ ...binding, measurements: [] });
  for (const scope of scopes.values()) {
    if (scope.frames.length === 0) scope.frames.push({ scene: fallback, measurements: [] });
  }
  return [...scopes.values()];
}
