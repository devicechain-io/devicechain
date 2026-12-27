// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The timeseries chart's event markers in the settings panel: two toggles, worded in the console's
// catalogs (English and Spanish), that write the options the chart reads, and survive the
// definition's serialize/parse round trip.

import '@/i18n/config';
import i18n from '@/i18n/config';
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { addWidget, parseDashboardDefinition, serializeDefinition, type KnownWidgetInstance, type ResolvedWidgetInstance } from '@devicechain/dashboards';

import { WidgetConfigPanel } from './WidgetConfigPanel';
import { defaultWidgetRegistry } from './widgetRegistry';

vi.mock('./EntityPicker', () => ({
  EntityPicker: () => null,
  SharedDeviceTypeCatalogue: ({ children }: { children: unknown }) => children,
}));

afterEach(async () => {
  cleanup();
  await i18n.changeLanguage('en');
});

const last = (fn: ReturnType<typeof vi.fn>) => fn.mock.calls[fn.mock.calls.length - 1][0];

const chart = (options: Record<string, unknown> = {}): KnownWidgetInstance => ({
  id: 'w1',
  type: 'timeseries-chart',
  layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 6, rows: 4 } },
  options,
});

// Holds the widget the way the editor does, so a toggle's patch is applied before the next click.
function Harness({ onChange }: { onChange: (w: ResolvedWidgetInstance) => void }) {
  const [widget, setWidget] = useState<ResolvedWidgetInstance>(chart());
  return (
    <WidgetConfigPanel
      widget={widget}
      datasource={undefined}
      onChange={(next) => {
        setWidget(next);
        onChange(next);
      }}
      onDatasource={vi.fn()}
      onScope={vi.fn()}
      onClose={vi.fn()}
    />
  );
}

describe('the event-marker options of a timeseries chart', () => {
  it('has a third checkbox for the notes, off until asked, worded in the viewer’s language', async () => {
    const onChange = vi.fn();
    render(<Harness onChange={onChange} />);
    const field = () => screen.getByTestId('widget-option-field-markNotes');
    expect(field().textContent).toContain('Mark notes');
    expect(within(field()).getByRole('checkbox').getAttribute('aria-checked')).toBe('false');
    fireEvent.click(within(field()).getByRole('checkbox'));
    expect(last(onChange).options).toMatchObject({ markNotes: true });
    await i18n.changeLanguage('es');
    expect(field().textContent).toContain('Marcar notas');
  });

  it('are two checkboxes, off until asked, that write markAlarms and markCommands', () => {
    const onChange = vi.fn();
    render(<Harness onChange={onChange} />);
    const field = (name: string) => screen.getByTestId(`widget-option-field-${name}`);
    expect(field('markAlarms').textContent).toContain('Mark alarms');
    expect(field('markCommands').textContent).toContain('Mark commands');
    const alarms = within(field('markAlarms')).getByRole('checkbox');
    const commands = within(field('markCommands')).getByRole('checkbox');
    expect(alarms.getAttribute('aria-checked')).toBe('false');
    expect(commands.getAttribute('aria-checked')).toBe('false');

    fireEvent.click(alarms);
    expect(last(onChange).options).toMatchObject({ markAlarms: true });
    fireEvent.click(commands);
    expect(last(onChange).options).toMatchObject({ markAlarms: true, markCommands: true });
    fireEvent.click(alarms);
    const options = last(onChange).options as Record<string, unknown>;
    expect(options.markAlarms).not.toBe(true);
    expect(options.markCommands).toBe(true);
  });

  it('each read their own key: with one set, the other shows unchecked', () => {
    for (const [set, other] of [['markAlarms', 'markCommands'], ['markCommands', 'markNotes'], ['markNotes', 'markAlarms']] as const) {
      const { unmount } = render(
        <WidgetConfigPanel widget={chart({ [set]: true })} datasource={undefined} onChange={vi.fn()} onDatasource={vi.fn()} onScope={vi.fn()} onClose={vi.fn()} />,
      );
      const box = (name: string) => within(screen.getByTestId(`widget-option-field-${name}`)).getByRole('checkbox');
      expect(box(set).getAttribute('aria-checked')).toBe('true');
      expect(box(other).getAttribute('aria-checked')).toBe('false');
      unmount();
    }
  });

  it('are worded in Spanish when the console is', async () => {
    await i18n.changeLanguage('es');
    render(<Harness onChange={vi.fn()} />);
    expect(screen.getByTestId('widget-option-field-markAlarms').textContent).toContain('Marcar alarmas');
    expect(screen.getByTestId('widget-option-field-markCommands').textContent).toContain('Marcar comandos');
  });

  it('round-trip through a saved definition', () => {
    const empty = parseDashboardDefinition({ schemaVersion: 2, widgets: [] });
    const saved = serializeDefinition({ ...empty, widgets: [chart({ markAlarms: true, markCommands: true })] });
    const back = parseDashboardDefinition(JSON.parse(saved));
    expect(back.widgets[0]).toMatchObject({ type: 'timeseries-chart', options: { markAlarms: true, markCommands: true } });
  });
});

describe('the alarm-scope option of a timeseries chart', () => {
  const field = () => screen.getByTestId('widget-option-field-markAlarmsScope');
  const panel = (options: Record<string, unknown>, onChange = vi.fn()) =>
    render(<WidgetConfigPanel widget={chart(options)} datasource={undefined} onChange={onChange} onDatasource={vi.fn()} onScope={vi.fn()} onClose={vi.fn()} />);

  it('explains a daily sum of a cumulative counter in the statistic help', () => {
    panel({ seriesType: 'bar', bucketStatistic: 'sum', bucketResolution: '86400' });
    const help = screen.getByTestId('widget-option-field-bucketStatistic');
    expect(help.textContent).toContain('A daily sum of a cumulative counter adds its recorded counter values.');
  });

  it.each([{ seriesType: 'bar' }, { seriesType: 'area' }, { seriesType: 'line', compareTo: 'dayAgo' }])(
    'disables unsupported chart controls for %j and explains the export limits',
    (options) => {
      panel(options);
      for (const key of ['markAlarms', 'markAlarmsScope', 'markCommands', 'markNotes', 'timeBrush', 'exactSeed']) {
        expect(screen.getByTestId(`widget-option-field-${key}`).querySelector('fieldset')?.disabled).toBe(true);
      }
      const styleHelp = screen.getByTestId('widget-option-field-seriesType');
      expect(styleHelp.textContent).toContain('CSV in the wallboard download');
      expect(styleHelp.textContent).toContain('PNG are unavailable');
    },
  );

  it('reads as the whole device while unset, which is what a chart saved before it does', () => {
    panel({ markAlarms: true });
    expect(field().textContent).toContain('Alarms to mark');
    expect(field().textContent).toContain('Every alarm on the device');
  });

  it('shows a saved series scope by its words', () => {
    panel({ markAlarms: true, markAlarmsScope: 'series' });
    expect(field().textContent).toContain('Only this chart’s measurements');
  });

  it('writes markAlarmsScope when a choice is picked', async () => {
    const onChange = vi.fn();
    panel({ markAlarms: true }, onChange);
    fireEvent.click(field().querySelector('button')!);
    const choice = await waitFor(() => {
      const el = [...document.querySelectorAll<HTMLElement>('[role="dialog"] button, [role="option"]')].find(
        (b) => (b.textContent ?? '').trim() === 'Only this chart’s measurements',
      );
      expect(el).toBeTruthy();
      return el!;
    });
    fireEvent.click(choice);
    expect(last(onChange).options).toMatchObject({ markAlarms: true, markAlarmsScope: 'series' });
  });

  it('is worded in Spanish when the console is', async () => {
    await i18n.changeLanguage('es');
    panel({ markAlarms: true });
    expect(field().textContent).toContain('Alarmas a marcar');
    expect(field().textContent).toContain('Todas las alarmas del dispositivo');
  });

  it('a new chart starts at series; the choice survives the saved definition', () => {
    const empty = parseDashboardDefinition({ schemaVersion: 2, widgets: [] });
    const added = addWidget(empty, defaultWidgetRegistry().descriptor('timeseries-chart')!).definition.widgets[0];
    expect((added.options as Record<string, unknown>).markAlarmsScope).toBe('series');
    for (const scope of ['series', 'device']) {
      const saved = serializeDefinition({ ...empty, widgets: [chart({ markAlarms: true, markAlarmsScope: scope })] });
      const back = parseDashboardDefinition(JSON.parse(saved));
      expect(back.widgets[0]).toMatchObject({ options: { markAlarms: true, markAlarmsScope: scope } });
    }
  });

  it('an old definition without the option round-trips without gaining one', () => {
    const empty = parseDashboardDefinition({ schemaVersion: 2, widgets: [] });
    const saved = serializeDefinition({ ...empty, widgets: [chart({ markAlarms: true })] });
    const back = parseDashboardDefinition(JSON.parse(saved));
    expect(back.widgets[0].options).toEqual({ markAlarms: true });
  });
});

describe('the comparison option of a timeseries chart', () => {
  it('can be removed from the keyboard through a None entry', async () => {
    const onChange = vi.fn();
    render(<Harness onChange={onChange} />);
    const field = screen.getByTestId('widget-option-field-compareTo');
    const choose = async (value: string) => {
      fireEvent.click(field.querySelector('button')!);
      await waitFor(() => expect(document.querySelector(`[data-shot-value="${value}"]`)).toBeTruthy());
      fireEvent.click(document.querySelector(`[data-shot-value="${value}"]`)!);
    };
    await choose('previousPeriod');
    expect(last(onChange).options).toMatchObject({ compareTo: 'previousPeriod' });
    await choose('__none__');
    expect(last(onChange).options).not.toHaveProperty('compareTo');
  });
});

describe('the energy symbol option of a scada symbol', () => {
  it('offers a None entry once a symbol is chosen', async () => {
    const onChange = vi.fn();
    const symbol = { id: 's1', type: 'scada-symbol', layout: chart().layout, options: { energySymbol: 'grid' } } as unknown as KnownWidgetInstance;
    render(<WidgetConfigPanel widget={symbol} datasource={undefined} onChange={onChange}
      onDatasource={vi.fn()} onScope={vi.fn()} onClose={vi.fn()} />);
    fireEvent.click(screen.getByTestId('widget-option-field-energySymbol').querySelector('button')!);
    await waitFor(() => expect(document.querySelector('[data-shot-value="__none__"]')).toBeTruthy());
    fireEvent.click(document.querySelector('[data-shot-value="__none__"]')!);
    expect(last(onChange).options).not.toHaveProperty('energySymbol');
  });
});
