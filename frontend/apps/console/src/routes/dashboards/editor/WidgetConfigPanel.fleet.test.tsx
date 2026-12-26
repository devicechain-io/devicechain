// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The fleet total in the settings panel: a widget of its own whose only source is a fleet, so it asks for
// a target (a group, device type or customer) and has no device or anchor to choose, no unit to
// override and no single-device option to show off; and the stat card, which never takes a fleet,
// is exactly what it was.

import '@/i18n/config';
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import type { FleetSelector, KnownWidgetInstance, WidgetType } from '@devicechain/dashboards';

import { WidgetConfigPanel } from './WidgetConfigPanel';
import { builtinWidgetDescriptors } from '@devicechain/widgets';

vi.mock('./EntityPicker', () => ({
  EntityPicker: ({ kind, value }: { kind: string; value: string }) => <div data-testid="entity-picker" data-kind={kind} data-value={value} />,
  SharedDeviceTypeCatalogue: ({ children }: { children: unknown }) => children,
}));

afterEach(cleanup);

const tr = (key: string) => i18n.t(key, { ns: 'dashboards' });
const FLEET: FleetSelector = { kind: 'fleet', target: { kind: 'group', token: 'tanks' }, measurements: [] };

function panel(type: WidgetType | 'devicechain/fleet-heatmap', datasource: KnownWidgetInstance['datasource'], over: Partial<React.ComponentProps<typeof WidgetConfigPanel>> = {}) {
  const onFleet = vi.fn();
  const onDatasource = vi.fn();
  const widget = {
    id: 'w1',
    type,
    layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 3, rows: 3 } },
    datasource,
    options: {},
  } as unknown as KnownWidgetInstance;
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

describe('the fleet total in the settings panel', () => {
  it('asks for a target and no device kind, and picks it with the picker of its kind', () => {
    panel('fleet-total', FLEET);
    expect(screen.queryByText(tr('widgetLabelKind'))).toBeNull();
    expect(screen.getByTestId('entity-picker').getAttribute('data-kind')).toBe('group');
    expect(screen.getByTestId('entity-picker').getAttribute('data-value')).toBe('tanks');
    expect(screen.getByText(tr('widgetLabelFleetTargetKind'))).toBeTruthy();
    // The measurement is the card's own option, so it is not asked for a second time.
    expect(screen.queryByText(tr('widgetLabelMeasurements'))).toBeNull();
    expect(screen.getByTestId('widget-fleet-notice').textContent).toBe(tr('widgetFleetNotice'));
  });

  it('asks for its target from the first moment, before any source is stored', () => {
    const { onFleet } = panel('fleet-total', undefined);
    expect(screen.getByTestId('entity-picker')).toBeTruthy();
    expect(onFleet).not.toHaveBeenCalled();
  });

  it('offers only the options a fleet total has: no unit, no latest reading, none of a single device', () => {
    panel('fleet-total', FLEET);
    for (const key of ['stat', 'precision', 'thresholds', 'showBandLabel', 'fleetMaxAgeSeconds', 'measurement', 'title']) {
      expect(screen.queryByTestId(`widget-option-field-${key}`), key).not.toBeNull();
    }
    for (const key of ['unit', 'sparkline', 'windowSeconds', 'exactSeed', 'previousPeriodDelta', 'bucketResolution', 'openBoard', 'openBoardSlot', 'selectionTarget']) {
      expect(screen.queryByTestId(`widget-option-field-${key}`), key).toBeNull();
    }
    expect(document.querySelector('fieldset[disabled]')).toBeNull();
  });

  it('has no "Latest reading" statistic, and describes its own, not a time span', () => {
    const stat = builtinWidgetDescriptors['fleet-total'].options.stat as { values: readonly string[]; helpId: string };
    expect(stat.values).toEqual(['sum', 'avg', 'min', 'max', 'count']);
    expect(stat.helpId).toBe('widgetHintFleetStat');
    for (const lng of ['en', 'de', 'es', 'zh-CN']) {
      const hint = i18n.t('widgetHintFleetStat', { ns: 'dashboards', lng });
      expect(hint, lng).not.toBe('widgetHintFleetStat');
      expect(hint, lng).not.toBe(i18n.t('widgetHintStat', { ns: 'dashboards', lng }));
    }
  });

  it('leaves the stat card exactly as it was: devices only, every option live, no fleet age', () => {
    panel('stat-card', { kind: 'device', deviceToken: 'd', measurements: ['t'] });
    expect(document.querySelector('fieldset[disabled]')).toBeNull();
    expect(screen.queryByTestId('widget-fleet-notice')).toBeNull();
    expect(screen.queryByTestId('widget-option-field-fleetMaxAgeSeconds')).toBeNull();
    expect(screen.queryByText(tr('widgetLabelFleetMaxAge'))).toBeNull();
    const d = builtinWidgetDescriptors['stat-card'];
    expect((d.datasource as { selectors?: readonly string[] }).selectors).toEqual(['device', 'slot']);
    expect(Object.keys(d.options)).not.toContain('fleetMaxAgeSeconds');
  });
});

async function chooseKind(choice: string) {
  fireEvent.click(screen.getByText(tr('widgetLabelKind')).parentElement!.querySelector('button')!);
  fireEvent.click(within(await screen.findByRole('dialog')).getByText(choice));
}

describe('the fleet heat map in the settings panel', () => {
  it('offers a device group or type beside a device and an anchor', async () => {
    const { onFleet, onDatasource } = panel('devicechain/fleet-heatmap', { kind: 'device', deviceToken: 'd', measurements: ['t'] });
    await chooseKind(tr('widgetKindFleet'));
    expect(onFleet).toHaveBeenCalledExactlyOnceWith({ kind: 'fleet', target: { kind: 'group', token: '' }, measurements: [] });
    expect(onDatasource).not.toHaveBeenCalled();
  });

  it('asks for the target of a chosen group, and lets the author go back to one device', async () => {
    const { onDatasource } = panel('devicechain/fleet-heatmap', FLEET);
    expect(screen.getByTestId('entity-picker').getAttribute('data-value')).toBe('tanks');
    // It shows devices, not one total, so nothing here speaks of a total.
    expect(screen.queryByText(tr('widgetLabelFleetTargetKind'))).toBeNull();
    expect(screen.queryByTestId('widget-fleet-notice')).toBeNull();
    await chooseKind(i18n.t('common:familyDevice'));
    expect(onDatasource).toHaveBeenCalledExactlyOnceWith({ kind: 'device', deviceToken: '', measurements: [] });
  });
});
