// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { keySlider, moveSlider, releaseSlider } from '../tools/test-slider';
import type { MeasurementSample, WidgetActions, WidgetDataSource, WidgetInstance } from '@devicechain/dashboards';
import type { CommandStreamState } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { CommandButton } from './widgets/command-button';
import { CommandSlider } from './widgets/command-slider';
import { CommandToggle } from './widgets/command-toggle';

afterEach(cleanup);

// No native-dialog stand-in here on purpose: jsdom lacks showModal(), like some embedded
// browsers, and the review must open, trap focus and dismiss without it.

const cases = [
  { mode: 'button', type: 'command-button', Component: CommandButton },
  { mode: 'slider', type: 'command-slider', Component: CommandSlider },
  { mode: 'stepper', type: 'command-slider', Component: CommandSlider },
  { mode: 'toggle', type: 'command-toggle', Component: CommandToggle },
] as const;

function setup({ mode, type, Component }: typeof cases[number], confirmation?: boolean) {
  const toggle = mode === 'toggle';
  const min = 15;
  const value = toggle ? true : mode === 'stepper' ? 16 : 22;
  const unit = toggle ? undefined : '°C';
  const options = {
    commandName: 'setTarget',
    commandLabel: 'Set target',
    parameter: 'target',
    parameterSchema: JSON.stringify([{
      name: 'target', dataType: toggle ? 'BOOLEAN' : 'INT',
      required: true, unit, minValue: min, maxValue: 35,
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
  const initiate = (target?: number | boolean) => {
    const requested = target ?? value;
    if (mode === 'toggle') fireEvent.click(screen.getByRole('button', { name: requested ? 'On' : 'Off' }));
    else if (mode === 'slider') {
      const slider = screen.getByRole('slider');
      keySlider(slider, Number(requested));
      fireEvent.keyDown(slider, { key: 'Enter' });
    } else if (mode === 'stepper') {
      const increases = target === undefined ? 1 : Number(target) - min;
      for (let i = 0; i < increases; i++) fireEvent.click(screen.getByRole('button', { name: 'Increase' }));
      fireEvent.click(screen.getByRole('button', { name: confirmation ? 'Review' : 'Send' }));
    } else {
      fireEvent.change(screen.getByRole('spinbutton'), { target: { value: String(requested) } });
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
  expect(sendCommand).toHaveBeenCalledExactlyOnceWith('device-1', 'setTarget', JSON.stringify({ target: value }), { token: expect.any(String) });
});

describe.each(cases)('command $mode review', (entry) => {
  it.each([undefined, false])('sends directly with confirmation set to %s', (confirmation) => {
    const { control, initiate, sendCommand, value } = setup(entry, confirmation);
    render(control());
    initiate();
    expect(sendCommand).toHaveBeenCalledExactlyOnceWith('device-1', 'setTarget', JSON.stringify({ target: value }), { token: expect.any(String) });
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
    expect(sendCommand).toHaveBeenCalledExactlyOnceWith('device-1', 'setTarget', JSON.stringify({ target: value }), { token: expect.any(String) });
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it.each(['Cancel', 'Escape'] as const)('sends nothing when dismissed with %s', (dismissal) => {
    const { control, initiate, sendCommand } = setup(entry, true);
    render(control());
    initiate();
    if (dismissal === 'Cancel') fireEvent.click(within(dialog()).getByRole('button', { name: 'Cancel' }));
    else fireEvent.keyDown(within(dialog()).getByRole('button', { name: 'Cancel' }), { key: 'Escape' });
    expect(screen.queryByRole('dialog')).toBeNull();
    expect(sendCommand).not.toHaveBeenCalled();
  });

  it('opens as the library\'s own modal: no native dialog, focus inside and kept there, returned on close', () => {
    const { control, initiate } = setup(entry, true);
    render(control());
    initiate();
    const opened = dialog();
    expect(document.querySelector('dialog')).toBeNull();
    expect(opened.getAttribute('aria-modal')).toBe('true');
    const cancel = within(opened).getByRole('button', { name: 'Cancel' });
    expect(document.activeElement).toBe(cancel);
    fireEvent.keyDown(confirm(), { key: 'Tab' });
    expect(document.activeElement).toBe(cancel);
    fireEvent.keyDown(cancel, { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(confirm());
    const outside = document.createElement('button');
    document.body.appendChild(outside);
    try {
      outside.focus();
      expect(opened.contains(document.activeElement)).toBe(true);
    } finally {
      outside.remove();
    }
    fireEvent.click(within(opened).getByRole('button', { name: 'Cancel' }));
    expect(screen.queryByRole('dialog')).toBeNull();
  });

  it('retries a send whose answer was lost under the SAME token, and a new submission under a new one', async () => {
    const { control, initiate, sendCommand, value } = setup(entry, true);
    // The first answer never arrives intact (the server may still have created the command).
    sendCommand.mockRejectedValueOnce(new Error('network'));
    sendCommand.mockResolvedValue({ status: 'sent', token: 'ignored' });
    render(control());
    let attempts = 0;
    const submit = async () => {
      if (attempts++ > 0 && entry.mode === 'slider') {
        // The thumb still rests on the value: move off it and back to stage the same value again.
        keySlider(screen.getByRole('slider'), Number(value) - 1);
      } else if (attempts > 2 && entry.mode === 'toggle') {
        // The toggle now shows On as sent, as a switch; the operator's next command turns it off.
        fireEvent.click(screen.getByRole('switch'));
        await act(async () => { fireEvent.click(confirm()); });
        return;
      }
      initiate();
      await act(async () => { fireEvent.click(confirm()); });
    };
    await submit();
    expect(await screen.findByText(/couldn.t (send|issue) the command/i)).toBeTruthy();
    await submit();
    expect(sendCommand).toHaveBeenCalledTimes(2);
    const [first, retry] = sendCommand.mock.calls;
    expect(retry.slice(0, 3)).toEqual(first.slice(0, 3));
    expect(first[3]?.token).toBeTruthy();
    expect(retry[3]?.token).toBe(first[3]?.token);
    // That retry was answered: the next submission is a new command with a new token.
    await submit();
    expect(sendCommand).toHaveBeenCalledTimes(3);
    expect(sendCommand.mock.calls[2][3]?.token).toBeTruthy();
    expect(sendCommand.mock.calls[2][3]?.token).not.toBe(first[3]?.token);
  });

  const retryCases = [
    { rebind: false, name: 'uses a fresh token for an edited payload after a lost answer' },
    { rebind: true, name: 'uses a fresh token for the same payload on a rebound device' },
  ];
  for (const { rebind, name } of retryCases) {
    it(name, async () => {
      const { control, initiate, sendCommand, value } = setup(entry, true);
      sendCommand.mockRejectedValueOnce(new Error('first answer lost'));
      sendCommand.mockRejectedValueOnce(new Error('second answer lost'));
      sendCommand.mockResolvedValue({ status: 'sent', token: 'accepted' });
      const view = render(control());

      initiate(value);
      await act(async () => { fireEvent.click(confirm()); });
      expect(screen.getByRole('alert').textContent).toMatch(/couldn.t (send|issue) the command/i);

      const nextDevice = rebind ? 'device-2' : 'device-1';
      const nextValue = rebind ? value : typeof value === 'boolean' ? !value : value + 1;
      if (rebind) view.rerender(control(nextDevice));
      initiate(nextValue);
      await act(async () => { fireEvent.click(confirm()); });
      expect(screen.getByRole('alert').textContent).toMatch(/couldn.t (send|issue) the command/i);
      initiate(nextValue);
      await act(async () => { fireEvent.click(confirm()); });

      expect(sendCommand).toHaveBeenCalledTimes(3);
      expect(sendCommand).toHaveBeenNthCalledWith(1, 'device-1', 'setTarget', JSON.stringify({ target: value }), { token: expect.any(String) });
      expect(sendCommand).toHaveBeenNthCalledWith(2, nextDevice, 'setTarget', JSON.stringify({ target: nextValue }), { token: expect.any(String) });
      const [first, next, retry] = sendCommand.mock.calls;
      expect(next[3]?.token).not.toBe(first[3]?.token);
      expect(retry).toEqual(next);
    });
  }

  if (entry.mode !== 'button') {
    it('keeps the first token after rebinding away and back', async () => {
      const { control, initiate, sendCommand, value } = setup(entry, true);
      sendCommand.mockRejectedValueOnce(new Error('answer lost'));
      sendCommand.mockResolvedValue({ status: 'sent', token: 'accepted' });
      const view = render(control());
      initiate();
      await act(async () => { fireEvent.click(confirm()); });
      expect(screen.getByRole('alert')).toBeTruthy();

      view.rerender(control('device-2'));
      view.rerender(control('device-1'));
      initiate();
      await act(async () => { fireEvent.click(confirm()); });

      const submission = ['device-1', 'setTarget', JSON.stringify({ target: value })];
      expect(sendCommand).toHaveBeenCalledTimes(2);
      const tokens = sendCommand.mock.calls.map((call) => call[3]?.token);
      expect(sendCommand.mock.calls.map((call) => call.slice(0, 3))).toEqual([submission, submission]);
      expect(new Set(tokens).size).toBe(1);
    });
  }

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
    // The review stays open and says why nothing was sent.
    expect(within(dialog()).getByRole('alert').textContent).toMatch(/no longer have permission/i);
  });

  it('keeps a pending confirmation when the host passes an equivalent action context', () => {
    const { actions, control, initiate, sendCommand } = setup(entry, true);
    const view = render(control());
    initiate();
    view.rerender(control('device-1', 'device-1', {}, { ...actions }));
    expect(dialog()).toBeTruthy();
    fireEvent.click(confirm());
    expect(sendCommand).toHaveBeenCalledOnce();
  });

  it('dismisses a pending confirmation when its send seam is replaced', () => {
    const { actions, control, initiate, sendCommand } = setup(entry, true);
    const view = render(control());
    initiate();
    const previousConfirm = confirm();
    const replacement = vi.fn<NonNullable<WidgetActions['sendCommand']>>(
      async () => ({ status: 'sent', token: 'replacement' }),
    );
    view.rerender(control('device-1', 'device-1', {}, { ...actions, sendCommand: replacement }));
    if (previousConfirm.isConnected) fireEvent.click(previousConfirm);
    expect(replacement).not.toHaveBeenCalled();
    expect(sendCommand).not.toHaveBeenCalled();
    expect(screen.queryByRole('dialog')).toBeNull();
  });
});

it('drops a review when a shared send method gets a different host instance', () => {
  const { actions, control, initiate } = setup(cases[0], true);
  const first = vi.fn<NonNullable<WidgetActions['sendCommand']>>().mockResolvedValue({ status: 'sent', token: 'first' });
  const second = vi.fn<NonNullable<WidgetActions['sendCommand']>>().mockResolvedValue({ status: 'sent', token: 'second' });
  class Host implements WidgetActions {
    can = actions.can;
    acknowledgeAlarm = actions.acknowledgeAlarm;
    clearAlarm = actions.clearAlarm;

    constructor(private readonly send: NonNullable<WidgetActions['sendCommand']>) {}

    sendCommand(...args: Parameters<NonNullable<WidgetActions['sendCommand']>>) {
      return this.send(...args);
    }
  }
  const view = render(control('device-1', 'device-1', {}, new Host(first)));
  initiate();
  const previousConfirm = confirm();
  view.rerender(control('device-1', 'device-1', {}, new Host(second)));
  if (previousConfirm.isConnected) fireEvent.click(previousConfirm);
  expect(first).not.toHaveBeenCalled();
  expect(second).not.toHaveBeenCalled();
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('drops a review when the command vocabulary snapshot changes', () => {
  const { control, initiate, sendCommand } = setup(cases[0], true);
  const view = render(control());
  initiate();
  view.rerender(control('device-1', 'device-1', { parameterSchema: '[]' }));
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(sendCommand).not.toHaveBeenCalled();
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
  // A delayed reading observed BEFORE the one shown arrives after it: the widget keeps showing the
  // newer observation rather than moving backward.
  await act(async () => telemetry!.next({ ...observed, id: 'late', textValue: 'stopped', occurredTime: '2026-11-02T10:07:00Z' }));
  expect(screen.getByText(/standby.*Observed/)).toBeTruthy();
  expect(screen.queryByText(/stopped/)).toBeNull();
  await act(async () => telemetry!.error?.(new Error('unavailable')));
  expect(screen.queryByText(/standby/)).toBeNull();
  expect(screen.getByText(/No reading available/)).toBeTruthy();
});
