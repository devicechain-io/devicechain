// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CommandDispatch, CommandRow, WidgetActions, WidgetInstance } from '@devicechain/dashboards';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

afterEach(cleanup);
beforeEach(clearUnansweredCommands);

import { type CommandStreamState } from '@devicechain/widget-sdk';
import { clearUnansweredCommands } from './command-attempt';
import { CommandButton } from './widgets/command-button';

const widget = (options: Record<string, unknown> = {}): WidgetInstance => ({
  id: 'w',
  type: 'command-button',
  layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 2, rows: 2 } },
  datasource: { kind: 'device', deviceToken: 'therm-1', measurements: [] },
  options,
});

const command = (over: Partial<CommandRow> = {}): CommandRow => ({
  token: 'c-1',
  name: 'reboot',
  status: 'SENT',
  payload: null,
  responsePayload: null,
  error: null,
  queuedTime: '2026-07-06T12:00:00Z',
  sentTime: null,
  respondedTime: null,
  ...over,
});

const state = (over: Partial<CommandStreamState> = {}): CommandStreamState => ({
  deviceToken: 'therm-1',
  commands: [],
  total: 0,
  loading: false,
  error: null,
  ...over,
});

// A typed sendCommand spy — explicit arg types so the tuple reads in assertions. Its
// default outcome is a successful dispatch; the rejection/failure arms below override it.
type SendSpy = ReturnType<typeof makeSend>;
function makeSend(
  outcome: () => Promise<CommandDispatch> = async () => ({ status: 'sent', token: 'dispatch-1' }),
) {
  return vi.fn<(deviceToken: string, name: string, payload?: string) => Promise<CommandDispatch>>(
    outcome,
  );
}

// A writable action seam whose sendCommand is the given spy.
function writableActions(sendCommand: SendSpy = makeSend()): WidgetActions {
  return {
    can: () => true,
    acknowledgeAlarm: vi.fn(async () => {}),
    clearAlarm: vi.fn(async () => {}),
    sendCommand,
  };
}

const SCHEMA = JSON.stringify([
  { name: 'delaySeconds', dataType: 'INT', required: true },
  { name: 'force', dataType: 'BOOLEAN' },
]);

describe('CommandButton', () => {
  it('shows a config hint when no command is configured', () => {
    render(<CommandButton widget={widget()} data={state()} actions={writableActions()} />);
    expect(screen.getByText('No command configured.')).toBeTruthy();
  });

  it('renders a typed input per scalar parameter and a Send button', () => {
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot', commandLabel: 'Reboot', parameterSchema: SCHEMA })}
        data={state()}
        actions={writableActions()}
      />,
    );
    // Number input for the INT param (spinbutton), checkbox for BOOLEAN.
    expect(screen.getByRole('spinbutton')).toBeTruthy();
    expect(screen.getByRole('checkbox')).toBeTruthy();
    expect(screen.getByText('Send Reboot')).toBeTruthy();
  });

  it('blocks send and shows an error when a required param is empty', () => {
    const send = makeSend();
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot', parameterSchema: SCHEMA })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.click(screen.getByRole('button'));
    expect(send).not.toHaveBeenCalled();
    expect(screen.getByText('Required')).toBeTruthy();
  });

  it('issues the command with the coerced JSON payload', () => {
    const send = makeSend();
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot', parameterSchema: SCHEMA })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '5' } });
    fireEvent.click(screen.getByRole('checkbox'));
    fireEvent.click(screen.getByRole('button', { name: /send/i }));

    expect(send).toHaveBeenCalledTimes(1);
    const [deviceToken, name, payload] = send.mock.calls[0];
    expect(deviceToken).toBe('therm-1');
    expect(name).toBe('reboot');
    expect(JSON.parse(payload!)).toEqual({ delaySeconds: 5, force: true });
  });

  it('issues a parameterless command with no payload', () => {
    const send = makeSend();
    render(
      <CommandButton
        widget={widget({ commandName: 'ping' })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /send/i }));
    expect(send).toHaveBeenCalledWith('therm-1', 'ping', undefined, { token: expect.any(String) });
  });

  it('dispatches once for two direct clicks before pending renders', () => {
    const send = makeSend(() => new Promise(() => {}));
    render(<CommandButton
      widget={widget({ commandName: 'ping', confirmBeforeSend: false })}
      data={state()}
      actions={writableActions(send)}
    />);
    const button = screen.getByRole('button', { name: 'Send ping' });
    act(() => {
      button.click();
      button.click();
    });
    expect(send).toHaveBeenCalledTimes(1);
  });

  it('ignores the second click of a double click even when the first has already answered', async () => {
    const send = makeSend(async () => ({ status: 'sent' as const, token: 'accepted' }));
    render(<CommandButton
      widget={widget({ commandName: 'ping', confirmBeforeSend: false })}
      data={state()}
      actions={writableActions(send)}
    />);
    const button = screen.getByRole('button', { name: 'Send ping' });
    await act(async () => { fireEvent.click(button, { detail: 1 }); });
    await act(async () => { fireEvent.click(button, { detail: 2 }); });
    expect(send).toHaveBeenCalledTimes(1);
    await act(async () => { fireEvent.click(button, { detail: 1 }); });
    expect(send).toHaveBeenCalledTimes(2);
  });

  it('offers no control and explains when the viewer lacks command:write', () => {
    const readOnly: WidgetActions = {
      can: () => false,
      acknowledgeAlarm: vi.fn(async () => {}),
      clearAlarm: vi.fn(async () => {}),
      sendCommand: vi.fn(async () => ({ status: 'sent' as const, token: 't' })),
    };
    render(
      <CommandButton widget={widget({ commandName: 'reboot' })} data={state()} actions={readOnly} />,
    );
    expect(screen.queryByRole('button', { name: /send/i })).toBeNull();
    expect(screen.getByText(/don’t have permission/i)).toBeTruthy();
  });

  it('keeps the delivery history visible when the viewer lacks command:write', () => {
    const readOnly: WidgetActions = {
      can: () => false,
      acknowledgeAlarm: vi.fn(async () => {}),
      clearAlarm: vi.fn(async () => {}),
      sendCommand: vi.fn(async () => ({ status: 'sent' as const, token: 't' })),
    };
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot', parameterSchema: JSON.stringify([{ name: 'delay', dataType: 'INT' }]) })}
        data={state({ commands: [command()], total: 1 })}
        actions={readOnly}
      />,
    );
    expect(screen.queryByLabelText(/delay/)).toBeNull();
    expect(screen.getByText('reboot')).toBeTruthy();
  });

  it('disables Send and explains when no device is bound', () => {
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot' })}
        data={state({ deviceToken: null })}
        actions={writableActions()}
      />,
    );
    expect((screen.getByRole('button', { name: /send/i }) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.getByText(/No device is selected/i)).toBeTruthy();
  });

  it('lists recent commands with their status', () => {
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot' })}
        data={state({
          commands: [command({ token: 'c-1', name: 'reboot', status: 'SUCCESSFUL' }), command({ token: 'c-2', name: 'calibrate', status: 'FAILED' })],
          total: 2,
        })}
        actions={writableActions()}
      />,
    );
    expect(screen.getByText('Successful')).toBeTruthy();
    expect(screen.getByText('Failed')).toBeTruthy();
    expect(screen.getByText('calibrate')).toBeTruthy();
  });

  it('surfaces a structured (OBJECT) parameter as a non-editable note', () => {
    const schema = JSON.stringify([{ name: 'config', kind: 'OBJECT', parameters: [{ name: 'x' }] }]);
    render(
      <CommandButton
        widget={widget({ commandName: 'configure', parameterSchema: schema })}
        data={state()}
        actions={writableActions()}
      />,
    );
    expect(screen.getByText(/structured parameter/i)).toBeTruthy();
  });

  it('blocks send when a required structured parameter can’t be supplied', () => {
    const send = makeSend();
    const schema = JSON.stringify([{ name: 'config', kind: 'OBJECT', required: true }]);
    render(
      <CommandButton
        widget={widget({ commandName: 'configure', parameterSchema: schema })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /send/i }));
    expect(send).not.toHaveBeenCalled();
    expect(screen.getByText(/required structured parameter/i)).toBeTruthy();
  });

  it('renders a BOOLEAN default of "True" as a checked box and sends true', () => {
    const send = makeSend();
    const schema = JSON.stringify([{ name: 'enabled', dataType: 'BOOLEAN', default: 'True' }]);
    render(
      <CommandButton
        widget={widget({ commandName: 'toggle', parameterSchema: schema })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    expect((screen.getByRole('checkbox') as HTMLInputElement).checked).toBe(true);
    fireEvent.click(screen.getByRole('button', { name: /send/i }));
    expect(JSON.parse(send.mock.calls[0][2]!)).toEqual({ enabled: true });
  });

  // ── The two ways a send can not happen ─────────────────────────────────
  //
  // 🔴 THEY ARE DIFFERENT ANSWERS AND MUST NOT LOOK THE SAME. A rejection is the server
  // deciding this command is wrong and saying how, in terms naming only the device, the
  // command and the offending parameter — an operator can fix that. A thrown error is
  // the platform failing to answer at all: its text describes machinery, and it says
  // nothing about the command. Every refusal used to arrive as the second kind.

  it('shows the server’s reason when the enqueue is refused', async () => {
    const send = makeSend(async () => ({
      status: 'rejected',
      code: 'PAYLOAD_SCHEMA_VIOLATION',
      reason: 'parameter "delaySeconds" must be at most 60',
    }));
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot' })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /send/i }));

    expect(await screen.findByText('parameter "delaySeconds" must be at most 60')).toBeTruthy();
    // A refusal is not a platform failure, so the generic message must not also appear.
    expect(screen.queryByText(/Couldn’t issue the command/i)).toBeNull();
    // And the Send control comes back — the operator's next move is to correct and retry.
    expect((screen.getByRole('button', { name: /send/i }) as HTMLButtonElement).disabled).toBe(false);
  });

  it('shows one generic message — never the raw error — when the platform can’t answer', async () => {
    const send = makeSend(async () => {
      throw new Error('dial tcp 10.42.0.9:8080: connect: connection refused');
    });
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot' })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /send/i }));

    expect(await screen.findByText(/Couldn’t issue the command/i)).toBeTruthy();
    // The internal detail is not on screen anywhere.
    expect(screen.queryByText(/connection refused/i)).toBeNull();
    expect(screen.queryByText(/10\.42\.0\.9/)).toBeNull();
  });

  it('shows no failure text when the command is accepted', async () => {
    const send = makeSend();
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot' })}
        data={state()}
        actions={writableActions(send)}
      />,
    );
    fireEvent.click(screen.getByRole('button', { name: /send/i }));
    await screen.findByText('No commands issued yet.'); // the render settles

    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.queryByText(/Couldn’t issue the command/i)).toBeNull();
  });

  it('shows an inline history error instead of replacing the send form', () => {
    render(
      <CommandButton
        widget={widget({ commandName: 'reboot' })}
        data={state({ error: new Error('nope'), commands: [], total: 0 })}
        actions={writableActions()}
      />,
    );
    // Form stays (Send present) and the error is inline, not a full-widget error frame.
    expect(screen.getByRole('button', { name: /send/i })).toBeTruthy();
    expect(screen.getByText(/Couldn’t load command history/i)).toBeTruthy();
  });
});
