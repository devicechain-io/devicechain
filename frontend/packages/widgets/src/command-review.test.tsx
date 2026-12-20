// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { keySlider, moveSlider, releaseSlider } from '../tools/test-slider';
import type { MeasurementSample, WidgetActions, WidgetDataSource, WidgetInstance } from '@devicechain/dashboards';
import type { CommandStreamState } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterAll, afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { CommandButton } from './widgets/command-button';
import { CommandSlider } from './widgets/command-slider';
import { CommandToggle } from './widgets/command-toggle';

afterEach(cleanup);

// jsdom has the dialog element but lacks the native modal methods. The browser
// supplies focus handling and emits the cancel event when Escape is pressed.
const dialogMethods = Object.getOwnPropertyDescriptors(HTMLDialogElement.prototype);
beforeAll(() => {
  if (dialogMethods.showModal) return;
  Object.defineProperties(HTMLDialogElement.prototype, {
    showModal: { configurable: true, value(this: HTMLDialogElement) { this.open = true; } },
    close: { configurable: true, value(this: HTMLDialogElement) { this.open = false; } },
  });
});
afterAll(() => {
  if (dialogMethods.showModal) return;
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'showModal');
  Reflect.deleteProperty(HTMLDialogElement.prototype, 'close');
});

const cases = [
  { mode: 'button', type: 'command-button', Component: CommandButton },
  { mode: 'slider', type: 'command-slider', Component: CommandSlider },
  { mode: 'stepper', type: 'command-slider', Component: CommandSlider },
  { mode: 'toggle', type: 'command-toggle', Component: CommandToggle },
] as const;

function setup({ mode, type, Component }: typeof cases[number], confirmation?: boolean) {
  const toggle = mode === 'toggle';
  const value = toggle ? true : mode === 'stepper' ? 16 : 22;
  const unit = toggle ? undefined : '°C';
  const options = {
    commandName: 'setTarget',
    commandLabel: 'Set target',
    parameter: 'target',
    parameterSchema: JSON.stringify([{
      name: 'target', dataType: toggle ? 'BOOLEAN' : 'INT',
      required: true, unit, minValue: 15, maxValue: 35,
    }]),
    ...(mode === 'stepper' && { mode }),
    ...(confirmation !== undefined && { confirmBeforeSend: confirmation }),
  };
  const can = vi.fn(() => true);
  const sendCommand = vi.fn<NonNullable<WidgetActions['sendCommand']>>(() => new Promise(() => {}));
  const actions: WidgetActions = { can, sendCommand, acknowledgeAlarm: async () => {}, clearAlarm: async () => {} };
  const control = (bound = 'device-1', reported = bound, extraOptions = {}, actionContext = actions) => {
    const widget: WidgetInstance = {
      id: 'command',
      type,
      layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } },
      datasource: { kind: 'device', deviceToken: bound, measurements: [] },
      options: { ...options, ...extraOptions },
    };
    const data: CommandStreamState = { deviceToken: reported, commands: [], total: 0, loading: false, error: null };
    return <Component widget={widget} data={data} actions={actionContext} />;
  };
  const initiate = () => {
    if (mode === 'toggle') fireEvent.click(screen.getByRole('button', { name: 'On' }));
    else if (mode === 'slider') {
      const slider = screen.getByRole('slider');
      keySlider(slider, Number(value));
      fireEvent.keyDown(slider, { key: 'Enter' });
    } else if (mode === 'stepper') {
      fireEvent.click(screen.getByRole('button', { name: 'Increase' }));
      fireEvent.click(screen.getByRole('button', { name: confirmation ? 'Review' : 'Send' }));
    } else {
      fireEvent.change(screen.getByRole('spinbutton'), { target: { value: String(value) } });
      fireEvent.click(screen.getByRole('button', { name: 'Send Set target' }));
    }
  };
  return { actions, can, control, initiate, sendCommand, value, unit };
}

const dialog = () => screen.getByRole('dialog', { name: 'Review command' });
const confirm = () => within(dialog()).getByRole('button', { name: 'Confirm and send' });

it('stages a touch drag and still requires a separate confirmation after release', () => {
  const entry = cases.find(({ mode }) => mode === 'slider')!;
  const { control, sendCommand, value } = setup(entry, true);
  render(control());
  const slider = screen.getByRole('slider');
  moveSlider(slider, Number(value) - 1, 'touch');
  moveSlider(slider, Number(value), 'touch');
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(sendCommand).not.toHaveBeenCalled();
  releaseSlider(slider, 'touch');
  expect(dialog()).toBeTruthy();
  expect(sendCommand).not.toHaveBeenCalled();
  fireEvent.click(confirm());
  expect(sendCommand).toHaveBeenCalledExactlyOnceWith('device-1', 'setTarget', JSON.stringify({ target: value }));
});

describe.each(cases)('command $mode review', (entry) => {
  it.each([undefined, false])('sends directly with confirmation set to %s', (confirmation) => {
    const { control, initiate, sendCommand, value } = setup(entry, confirmation);
    render(control());
    initiate();
    expect(sendCommand).toHaveBeenCalledExactlyOnceWith('device-1', 'setTarget', JSON.stringify({ target: value }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('reviews the target and exact values, then sends once even on repeated activation', () => {
    const { control, initiate, sendCommand, value, unit } = setup(entry, true);
    render(control());
    initiate();
    expect(sendCommand).not.toHaveBeenCalled();
    expect(within(dialog()).getByText('device-1')).toBeTruthy();
    expect(within(dialog()).getByText('Set target (setTarget)')).toBeTruthy();
    expect(within(dialog()).getByText(`target: ${value}${unit ? ` ${unit}` : ''}`)).toBeTruthy();
    const button = confirm();
    act(() => {
      button.click();
      button.click();
    });
    expect(sendCommand).toHaveBeenCalledExactlyOnceWith('device-1', 'setTarget', JSON.stringify({ target: value }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it.each(['Cancel', 'Escape'] as const)('sends nothing when dismissed with %s', (dismissal) => {
    const { control, initiate, sendCommand } = setup(entry, true);
    render(control());
    initiate();
    if (dismissal === 'Cancel') fireEvent.click(within(dialog()).getByRole('button', { name: 'Cancel' }));
    else fireEvent(dialog(), new Event('cancel', { cancelable: true }));
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(sendCommand).not.toHaveBeenCalled();
  });

  it('drops the review on a rebind, even while the command feed still reports the old device', () => {
    const { control, initiate, sendCommand } = setup(entry, true);
    const view = render(control());
    initiate();
    view.rerender(control('device-2', 'device-1'));
    expect(screen.queryByRole('dialog')).toBeNull();
    initiate();
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(sendCommand).not.toHaveBeenCalled();
  });

  it('rechecks permission at confirmation even before the host rerenders', () => {
    const { can, control, initiate, sendCommand } = setup(entry, true);
    render(control());
    initiate();
    can.mockReturnValue(false);
    fireEvent.click(confirm());
    expect(sendCommand).not.toHaveBeenCalled();
    expect(screen.queryByRole('dialog')).toBeNull();
  });
});

it('drops a review when the command vocabulary snapshot changes', () => {
  const { control, initiate, sendCommand } = setup(cases[0], true);
  const view = render(control());
  initiate();
  view.rerender(control('device-1', 'device-1', { parameterSchema: '[]' }));
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(sendCommand).not.toHaveBeenCalled();
});

it('drops a review when the host replaces the action context for the same device token', () => {
  const { actions, control, initiate, sendCommand } = setup(cases[0], true);
  const view = render(control());
  initiate();
  const replacement = vi.fn<NonNullable<WidgetActions['sendCommand']>>();
  view.rerender(control('device-1', 'device-1', {}, { ...actions, sendCommand: replacement }));
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(sendCommand).not.toHaveBeenCalled();
  expect(replacement).not.toHaveBeenCalled();
});

it('shows actual state only for an explicit raw telemetry binding, independently of the command', async () => {
  let telemetry: Parameters<WidgetDataSource['subscribeWidget']>[1] | undefined;
  const hub: WidgetDataSource = {
    subscribeWidget: vi.fn((_, sink) => {
      telemetry = sink;
      return () => {};
    }),
    subscribeCommands: (_, sink) => {
      sink.next({ deviceToken: 'device-1', commands: [], total: 0 });
      return () => {};
    },
    subscribeAlarms: () => () => {},
    subscribeLocations: () => () => {},
    isDatasourceAvailable: async () => true,
  };
  const sendCommand = vi.fn<NonNullable<WidgetActions['sendCommand']>>(async () => ({ status: 'sent', token: 'c1' }));
  const actions = { can: () => true, sendCommand, acknowledgeAlarm: async () => {}, clearAlarm: async () => {} };
  const widget: WidgetInstance = {
    id: 'toggle', type: 'command-toggle',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } },
    datasource: { kind: 'device', deviceToken: 'device-1', measurements: ['enabled'] },
    options: {
      commandName: 'setEnabled',
      parameter: 'enabled',
      parameterSchema: '[{"name":"enabled","dataType":"BOOLEAN"}]',
    },
  };
  const view = render(<ConnectedWidget widget={widget} hub={hub} actions={actions} />);
  await screen.findByRole('button', { name: 'On' });
  expect(hub.subscribeWidget).not.toHaveBeenCalled();
  expect(screen.queryByText(/Actual state/)).toBeNull();

  const bound = { ...widget, options: { ...widget.options, actualMeasurement: 'observed_mode' } };
  view.rerender(<ConnectedWidget widget={bound} hub={hub} actions={actions} />);
  expect(hub.subscribeWidget).toHaveBeenCalledExactlyOnceWith(
    { kind: 'device', deviceToken: 'device-1', measurements: ['observed_mode'] }, expect.anything(),
  );
  await act(async () => { fireEvent.click(await screen.findByRole('button', { name: 'On' })); });
  expect(screen.getByRole('status').textContent).toMatch(/Last sent.*On.*Pending/);
  expect(screen.getByText(/No reading available/)).toBeTruthy();
  const observed: MeasurementSample = {
    id: 'reading', deviceToken: 'device-1', eventType: 2, classifier: null,
    name: 'observed_mode', value: null, textValue: 'standby', occurredTime: '2026-11-02T10:08:00Z',
  };
  await act(async () => telemetry!.next({ ...observed, bucketSeconds: 60 }));
  expect(screen.getByText(/No reading available/)).toBeTruthy();
  await act(async () => telemetry!.next({ ...observed, deviceToken: 'device-2' }));
  expect(screen.getByText(/No reading available/)).toBeTruthy();
  await act(async () => telemetry!.next(observed));
  expect(screen.getByText(/standby.*Observed/)).toBeTruthy();
  expect(view.container.querySelector('time')?.dateTime).toBe(observed.occurredTime);
  expect(screen.getByRole('status').textContent).toMatch(/Last sent.*On.*Pending/);
  await act(async () => telemetry!.error?.(new Error('unavailable')));
  expect(screen.queryByText(/standby/)).toBeNull();
  expect(screen.getByText(/No reading available/)).toBeTruthy();
});
