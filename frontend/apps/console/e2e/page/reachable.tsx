// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The page of e2e/reachable-lists.e2e.ts: the shared list controls and the pie chart, each holding
// names long or many enough to have been cut off. `?surface=` picks one. Dev server only.

import '@/i18n/config';
import '@fontsource-variable/inter';
import '@/index.css';

import { parseDashboardDefinition, SyntheticDataSource, type DatasourceSelector, type WidgetStreamSink } from '@devicechain/dashboards';
import { DashboardRenderer } from '@devicechain/widgets';
import { useState } from 'react';
import { createRoot } from 'react-dom/client';

import { AsyncCombobox } from '@/components/ui/async-combobox';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { ConfirmProvider, useConfirm } from '@/components/ui/confirm-dialog';
import { MultiSelect } from '@/components/ui/multi-select';
import { Select, SelectItem } from '@/components/ui/select';

const stem = 'harbor-north-pier-cold-storage-bay-temperature-sensor-unit-';
const options = ['alpha', 'bravo'].map((s) => ({ value: stem + s, label: 'Temperature sensor', description: stem + s }));
const connector = 'outboundwebhookconnector'.repeat(4);

function Pickers() {
  return (
    <div className="flex max-w-sm flex-col gap-4 p-4">
      <div data-testid="multi"><MultiSelect options={options} value={[]} onChange={() => {}} /></div>
      <div data-testid="combo"><Combobox options={options} value="" onChange={() => {}} /></div>
      <div data-testid="async"><AsyncCombobox search={async () => ({ options, total: 2 })} value="" onChange={() => {}} /></div>
      <Select ariaLabel="Connector" value="a" onChange={() => {}}>
        <SelectItem value="a">{connector}</SelectItem>
      </Select>
    </div>
  );
}

// Hyphenated keys wrap onto several lines each, so 32 of them outgrow a desktop screen.
function Confirm() {
  const confirm = useConfirm();
  const keys = Array.from({ length: 32 }, (_, i) => `compressor-discharge-temperature-rolling-average-over-fifteen-minutes-${i}`);
  return <Button onClick={() => void confirm({ title: 'Backfill', description: keys.join(', '), confirmLabel: 'Backfill' })}>open</Button>;
}

// Every channel but the last reports; its legend entry has no slice to hover.
class LastSilent extends SyntheticDataSource {
  override subscribeWidget(datasource: DatasourceSelector, sink: WidgetStreamSink) {
    datasource.measurements.slice(0, -1).forEach((name) => sink.next({
      id: name, deviceToken: 'x', eventType: 0, occurredTime: new Date().toISOString(), name, value: 10, classifier: null,
    }));
    return () => {};
  }
}

function Pie() {
  const [hub] = useState(() => new LastSilent());
  const measurements = Array.from({ length: 8 }, (_, i) => `compressor_discharge_temperature_channel_${i + 1}`);
  const widget = {
    id: 'pie', type: 'pie-chart', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 3 } },
    datasource: { kind: 'device', deviceToken: 'x', measurements }, options: {},
  };
  // 800 px gives the widget a body about 180 px high, so the legend is short of room.
  return (
    <div style={{ width: 800 }}>
      <DashboardRenderer definition={parseDashboardDefinition({ title: 'x', widgets: [widget] })} hub={hub} seedHistory={false} />
    </div>
  );
}

const surface = new URLSearchParams(window.location.search).get('surface');
createRoot(document.getElementById('root')!).render(
  <ConfirmProvider>{surface === 'confirm' ? <Confirm /> : surface === 'pie' ? <Pie /> : <Pickers />}</ConfirmProvider>,
);
