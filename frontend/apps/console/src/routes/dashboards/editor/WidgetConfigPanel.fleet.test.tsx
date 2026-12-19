// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The stat card's fleet source in the settings panel: it is offered, it names a target by the kind of
// thing the author picks, and while it is chosen every option that belongs to ONE device is shown off
// with a sentence saying so -- never accepted and then ignored.

import '@/i18n/config';
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { FleetSelector, KnownWidgetInstance, WidgetType } from '@devicechain/dashboards';

import { WidgetConfigPanel } from './WidgetConfigPanel';

vi.mock('./EntityPicker', () => ({
  EntityPicker: ({ kind, value }: { kind: string; value: string }) => <div data-testid="entity-picker" data-kind={kind} data-value={value} />,
  SharedDeviceTypeCatalogue: ({ children }: { children: unknown }) => children,
}));

afterEach(cleanup);

const tr = (key: string) => i18n.t(key, { ns: 'dashboards' });
const FLEET: FleetSelector = { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: [] };

function panel(type: WidgetType, datasource: KnownWidgetInstance['datasource'], over: Partial<React.ComponentProps<typeof WidgetConfigPanel>> = {}) {
  const onFleet = vi.fn();
  const onDatasource = vi.fn();
  const widget = {
    id: 'w1',
    type,
    layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 3, rows: 3 } },
    datasource,
    options: {},
  } as KnownWidgetInstance;
  render(
    <WidgetConfigPanel
      widget={widget}
      datasource={datasource?.kind === 'device' ? datasource : undefined}
      slots={{}}
      onChange={vi.fn()}
      onDatasource={onDatasource}
      onFleet={onFleet}
      onScope={vi.fn()}
      onClose={vi.fn()}
      {...over}
    />,
  );
  return { onFleet, onDatasource };
}
const field = (key: string) => screen.getByTestId(`widget-option-field-${key}`);

describe('the stat card fleet source', () => {
  it('offers the fleet kind to a stat card, and to no widget that shows one device', () => {
    for (const type of ['stat-card', 'latest-card', 'gauge', 'command-button'] as WidgetType[]) {
      cleanup();
      panel(type, { kind: 'device', deviceToken: 'd', measurements: ['t'] });
      const kindField = screen.getByText(tr('widgetLabelKind')).closest('div')!.parentElement!;
      fireEvent.click(within(kindField).getAllByRole('button')[0]);
      const offered = screen.queryByText(tr('widgetKindFleet')) !== null;
      expect(offered, type).toBe(type === 'stat-card');
    }
  });

  it('names the target by kind and token, with the picker of that kind', () => {
    panel('stat-card', FLEET);
    expect(screen.getByTestId('entity-picker').getAttribute('data-kind')).toBe('group');
    expect(screen.getByTestId('entity-picker').getAttribute('data-value')).toBe('tanks');
    expect(screen.getByText(tr('widgetLabelFleetTargetKind'))).toBeTruthy();
    // The measurement is the card's own option, so it is not asked for a second time.
    expect(screen.queryByText(tr('widgetLabelMeasurements'))).toBeNull();
  });

  it('shows every single-device option off, with the reason, and leaves the shared ones on', () => {
    panel('stat-card', FLEET);
    for (const key of ['sparkline', 'windowSeconds', 'exactSeed', 'previousPeriodDelta', 'bucketResolution', 'openBoard', 'openBoardSlot']) {
      const wrapper = field(key);
      expect(wrapper.querySelector('fieldset[disabled]'), key).not.toBeNull();
      expect(within(wrapper).getByText(tr('widgetFleetOptionOff')), key).toBeTruthy();
    }
    for (const key of ['unit', 'precision', 'thresholds', 'fleetMaxAgeSeconds', 'stat']) {
      expect(field(key).querySelector('fieldset[disabled]'), key).toBeNull();
    }
    expect(screen.getByTestId('widget-fleet-notice').textContent).toBe(tr('widgetFleetNotice'));
  });

  it('leaves the single-device card exactly as it was', () => {
    panel('stat-card', { kind: 'device', deviceToken: 'd', measurements: ['t'] });
    expect(document.querySelector('fieldset[disabled]')).toBeNull();
    expect(screen.queryByText(tr('widgetFleetOptionOff'))).toBeNull();
    expect(screen.queryByTestId('widget-fleet-notice')).toBeNull();
  });
});
