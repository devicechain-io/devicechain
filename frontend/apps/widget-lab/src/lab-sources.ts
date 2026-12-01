// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { SyntheticDataSource, type DatasourceSelector, type WidgetStreamSink } from '@devicechain/dashboards';

// What the lab feeds the widget:
//   sample       generated readings (a sine) with a backfilled history
//   empty        the device exists and has sent nothing
//   loading      nothing has arrived and the device lookup has not answered
//   unavailable  the bound device does not resolve
//   error        the data is fine; the widget itself throws (see FaultSwitch)
export const LAB_STATES = ['sample', 'empty', 'loading', 'unavailable', 'error'] as const;
export type LabState = (typeof LAB_STATES)[number];

class QuietSource extends SyntheticDataSource {
  constructor(private readonly availability: 'yes' | 'no' | 'pending') {
    super();
  }
  override subscribeWidget(_datasource: DatasourceSelector, _sink: WidgetStreamSink): () => void {
    return () => {};
  }
  override isDatasourceAvailable(): Promise<boolean> {
    if (this.availability === 'pending') return new Promise<boolean>(() => {});
    return Promise.resolve(this.availability === 'yes');
  }
}

// labSource is the data source for a state. Each is a fresh instance: a source owns timers, and
// two panes must not share a walk.
export function labSource(state: LabState): SyntheticDataSource {
  switch (state) {
    case 'empty':
      return new QuietSource('yes');
    case 'loading':
      return new QuietSource('pending');
    case 'unavailable':
      return new QuietSource('no');
    default:
      return new SyntheticDataSource({ generator: 'sine', min: 0, max: 100, intervalMs: 1000, backfill: 60 });
  }
}
