// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  SyntheticDataSource,
  type CanvasDepth,
  type DatasourceSelector,
  type WidgetStreamSink,
} from '@devicechain/dashboards';

const WATER = 'north-loop';
const readings: Record<string, number> = {
  'return-temperature': 28.7,
  'supply-temperature': 16.4,
  'loop-pressure': 3.7,
  'flow-rate': 126,
  'pump-load': 64,
};

function panel(id: string, type: string, wide: number[], narrow: number[], options: object, measurement?: string, frame?: object) {
  // The heading is two rows tall: a 30 px title needs more than one 36 px row to keep its
  // descenders and to wrap on a phone. Every other panel sits one row lower.
  const heading = id === 'heading';
  const [col, row0, cols, rows0] = wide;
  const [x, y0, w, h0] = narrow;
  const row = heading ? row0 : row0 + 1, rows = heading ? 2 : rows0;
  const y = heading ? y0 : y0 + 1, h = heading ? 2 : h0;
  return {
    id, type, options, frame,
    datasource: measurement ? { kind: 'device', deviceToken: WATER, measurements: [measurement] } : undefined,
    layout: {
      base: { mode: 'grid', col: x, row: y, cols: w, rows: h },
      wide: { mode: 'grid', col, row, cols, rows },
    },
  };
}

const hot = [{ value: 26, level: 'critical', label: 'Above limit' }];
const widgets = [
  panel('heading', 'label', [0, 0, 24, 1], [0, 0, 4, 1], { text: 'North Loop Cooling', fontSize: 30, align: 'left' }, undefined, { variant: 'none' }),
  panel('return', 'latest-card', [0, 1, 6, 3], [0, 1, 2, 3], { title: 'Return water', unit: '°C', precision: 1, thresholds: hot, showBandLabel: true }, 'return-temperature'),
  panel('supply', 'latest-card', [6, 1, 6, 3], [2, 1, 2, 3], { title: 'Supply water', unit: '°C', precision: 1 }, 'supply-temperature', { elevation: 'raised' }),
  panel('pressure', 'latest-card', [12, 1, 6, 3], [0, 4, 2, 2], { title: 'Loop pressure', unit: 'bar', precision: 1 }, 'loop-pressure'),
  panel('flow', 'latest-card', [18, 1, 6, 3], [2, 4, 2, 2], { title: 'Flow rate', unit: 'm³/h', precision: 0 }, 'flow-rate'),
  panel('trend', 'timeseries-chart', [0, 4, 15, 5], [0, 6, 4, 4], { title: 'Return water · Last hour', unit: '°C', precision: 1, min: 12, max: 32, thresholds: hot }, 'return-temperature', { elevation: 'floating' }),
  panel('load', 'gauge', [15, 4, 9, 5], [0, 10, 4, 6], { title: 'Circulation pump load', min: 0, max: 100, unit: '%', precision: 0 }, 'pump-load'),
  panel('incidents', 'alarm-table', [0, 9, 15, 4], [0, 16, 4, 3], { title: 'Active alarms', state: 'ACTIVE', timestamp: true }),
  panel('backup', 'latest-card', [15, 9, 9, 4], [0, 19, 4, 2], { title: 'Backup loop pressure', unit: 'bar' }, 'backup-pressure'),
];

export function depthDefinition(depth: CanvasDepth | undefined, wall: boolean, legacy: boolean) {
  const boardWidgets = wall ? Array.from({ length: 40 }, (_, i) => panel(
    `station-${i}`, 'latest-card', [i % 8 * 3, Math.floor(i / 8) * 2, 3, 2], [0, i * 2, 4, 2],
    { title: `Station ${i + 1}`, unit: '°C', precision: 1, thresholds: hot }, `station-${i}`,
  )) : widgets;
  return {
    title: 'North Loop Cooling',
    canvas: {
      depth, density: wall ? 'wall' : 'comfortable', grid: { columns: 4, gutter: 16, padding: 24, minCellSize: 36 },
      breakpoints: { base: 0, wide: { minWidth: 800, columns: 24 } },
    },
    widgets: legacy ? boardWidgets.map(({ frame, ...widget }) => {
      const { elevation, ...oldFrame } = (frame ?? {}) as { elevation?: string; variant?: string };
      return { ...widget, frame: frame ? oldFrame : undefined };
    }) : boardWidgets,
  };
}

export class CoolingSource extends SyntheticDataSource {
  constructor(private at: number) {
    super({ intervalMs: 60_000 });
  }

  override subscribeWidget(datasource: DatasourceSelector, sink: WidgetStreamSink) {
    const [name = ''] = datasource.measurements;
    if (name === 'backup-pressure') return () => {};
    const station = name.startsWith('station-') ? Number(name.slice(8)) : undefined;
    const started = performance.now();
    let seq = 0;
    const emit = (value: number, at: number) => sink.next({
      id: `reading-${seq++}`, deviceToken: WATER, eventType: 0, name, value, classifier: null,
      occurredTime: new Date(at).toISOString(),
    });
    if (station === undefined) {
      if (name === 'return-temperature') {
        for (let i = 0; i < 60; i++) {
          const drift = 18.2 + 1.2 * Math.sin(i / 4) + .34 * Math.sin(i * 2) + Math.max(0, i - 40) * .46;
          emit(drift, this.at - (60 - i) * 60_000);
        }
      }
      emit(readings[name], this.at);
      return () => {};
    }
    const tick = () => {
      const ms = performance.now() - started;
      const group = Math.floor(ms / 750) % 5;
      emit((station % 5 === group ? 28 : 20) + Math.sin(ms / 500 + station), Date.now());
    };
    tick();
    const interval = setInterval(tick, 500);
    return () => clearInterval(interval);
  }
}
