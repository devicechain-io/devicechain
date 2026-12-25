// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { AlarmStreamState, WidgetProps } from '@devicechain/widget-sdk';

export interface Part {
  id: string;
  shape: string;
  floor?: number;
  x: number;
  z: number;
  measurement: string;
  effect: string;
}

export interface Scene {
  slot: string;
  staleAfterSeconds: number;
  bands: number[];
  parts: Part[];
}

export interface Reading extends Part {
  value: number | null;
  at: number;
  band: number;
  alarms: string[];
}

export const units: Record<string, string> = { spin: 'rpm', fill: '%', glow: '°C', band: '°C', pressure: 'bar' };

// A stale measurement cannot clear an active alarm. Keep both channels independent.
export function readings(
  scene: Scene,
  data: WidgetProps['data'],
  alarms: AlarmStreamState | undefined,
  device: string | undefined,
  now: number,
): Reading[] {
  return scene.parts.map((part) => {
    const sample = data.latest[part.measurement];
    const at = Date.parse(sample?.occurredTime ?? '');
    const fresh =
      device &&
      sample?.deviceToken === device &&
      !data.error &&
      !sample.bucketSeconds &&
      Number.isFinite(sample.value) &&
      at <= now &&
      now - at < scene.staleAfterSeconds * 1000;
    const value = fresh ? sample.value : null;
    return {
      ...part,
      at,
      value,
      band: value === null ? -1 : scene.bands.filter((limit) => value >= limit).length,
      alarms:
        alarms?.alarms
          .filter((a) => a.state === 'ACTIVE' && a.originatorToken === device && a.metricKey === part.measurement)
          .map((a) => a.alarmName || a.alarmKey) ?? [],
    };
  });
}

// Stored as a native table. Only the opted-in host changes its local render copy,
// before parsing through its sealed catalog. Do not serialize the render copy.
export function sceneTable(scene: Scene, id: string, rows: number, selectionTarget: string) {
  return {
    id,
    type: 'table',
    scene: { name: id, selectionTarget },
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 12, rows } },
    datasource: { kind: 'slot', slot: scene.slot, measurements: scene.parts.map((p) => p.measurement) },
  };
}
