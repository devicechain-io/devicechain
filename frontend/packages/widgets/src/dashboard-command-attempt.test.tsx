// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CommandDispatch, DashboardDefinition, WidgetActions, WidgetDataSource, WidgetInstance } from '@devicechain/dashboards';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { ConnectedWidget } from './connected-widget';
import { DashboardRenderer, type DashboardRendererProps } from './dashboard-renderer';

afterEach(cleanup);

const widget: WidgetInstance = {
  id: 'command',
  type: 'command-button',
  layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 } },
  datasource: { kind: 'slot', slot: 'device', measurements: [] },
  options: { commandName: 'reboot' },
};
const board: DashboardDefinition = {
  schemaVersion: 3,
  title: 'Control board',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  widgets: [widget],
  slots: { device: { type: 'device' } },
};
const hub: WidgetDataSource = {
  subscribeWidget: () => () => {},
  subscribeAlarms: () => () => {},
  subscribeCommands: ({ datasource }, sink) => {
    if (datasource?.kind === 'device') sink.next({ deviceToken: datasource.deviceToken, commands: [], total: 0 });
    return () => {};
  },
  subscribeLocations: () => () => {},
  isDatasourceAvailable: async () => true,
};
const fixed = { spanSeconds: 3600, paused: true, absolute: { fromMs: Date.UTC(2026, 11, 20), toMs: Date.UTC(2026, 11, 20, 1) } };

function setup() {
  const sendCommand = vi.fn<NonNullable<WidgetActions['sendCommand']>>().mockRejectedValue(new Error('reply lost'));
  const actions = { can: () => true, sendCommand, acknowledgeAlarm: async () => {}, clearAlarm: async () => {} };
  const view = (over: Partial<DashboardRendererProps> = {}) => (
    <DashboardRenderer definition={board} hub={hub} actions={actions} seedHistory={false}
      bindings={{ device: { kind: 'device', deviceToken: 'device-1' } }} {...over} />
  );
  const send = async (index = 0) => {
    const button = (await screen.findAllByRole('button', { name: 'Send reboot' }))[index];
    expect(button.matches(':disabled')).toBe(false);
    await act(async () => { fireEvent.click(button); });
  };
  const tokens = () => sendCommand.mock.calls.map((call) => call[3]?.token);
  return { actions, sendCommand, view, send, tokens };
}

it('uses independent tokens for two widgets with the same command on one board', async () => {
  const { view, send, tokens } = setup();
  const other: WidgetInstance = {
    ...widget, id: 'other', layout: { base: { mode: 'grid', col: 4, row: 0, cols: 4, rows: 2 } },
  };
  render(view({ definition: { ...board, widgets: [widget, other] } }));
  await send(0);
  await send(1);
  expect(tokens()).toHaveLength(2);
  expect(new Set(tokens()).size).toBe(2);
});

it('uses a fresh token when the same renderer switches boards', async () => {
  const { view, send, tokens } = setup();
  const rendered = render(view());
  await send();
  rendered.rerender(view({ definition: { ...board, title: 'Another board' } }));
  await send();
  expect(tokens()).toHaveLength(2);
  expect(new Set(tokens()).size).toBe(2);
});

it('forgets tokens when signing out and signing back in to the same board', async () => {
  const { view, send, tokens } = setup();
  const rendered = render(view());
  await send();
  rendered.rerender(<div>Signed out</div>);
  rendered.rerender(view());
  await send();
  expect(tokens()).toHaveLength(2);
  expect(new Set(tokens()).size).toBe(2);
});

it.each(['user', 'tenant'])('uses a fresh token when the %s changes behind stable action callbacks', async (changed) => {
  const { view, send, tokens } = setup();
  const rendered = render(view({ commandScope: 'board/tenant-1/user-1' }));
  await send();
  rendered.rerender(view({ commandScope: changed === 'user' ? 'board/tenant-1/user-2' : 'board/tenant-2/user-1' }));
  await send();
  expect(tokens()).toHaveLength(2);
  expect(new Set(tokens()).size).toBe(2);
});

it('keeps the original token after an unbind and rebind', async () => {
  const { view, send, tokens } = setup();
  const rendered = render(view());
  await send();
  rendered.rerender(view({ bindings: {} }));
  rendered.rerender(view());
  await send();
  expect(tokens()).toHaveLength(2);
  expect(tokens()[1]).toBe(tokens()[0]);
});

it('keeps an unanswered token when a standalone connected widget rebinds', async () => {
  const { actions, send, tokens } = setup();
  const view = (datasource: WidgetInstance['datasource']) => (
    <ConnectedWidget widget={{ ...widget, datasource }} hub={hub} actions={actions} />
  );
  const device = { kind: 'device' as const, deviceToken: 'device-1', measurements: [] };
  const rendered = render(view(device));
  await send();
  rendered.rerender(view({ kind: 'unbound', measurements: [] }));
  rendered.rerender(view(device));
  await send();
  expect(tokens()).toHaveLength(2);
  expect(tokens()[1]).toBe(tokens()[0]);
});

it('keeps the review open when the renderer gets a copy of the same host callbacks', async () => {
  const { actions, view, send, sendCommand } = setup();
  const reviewBoard = { ...board, widgets: [{ ...widget, options: { ...widget.options, confirmBeforeSend: true } }] };
  const rendered = render(view({ definition: reviewBoard }));
  await send();
  rendered.rerender(view({ definition: reviewBoard, actions: { ...actions } }));
  await act(async () => { fireEvent.click(screen.getByRole('button', { name: 'Confirm and send' })); });
  expect(sendCommand).toHaveBeenCalledOnce();
});

it('dismisses a pending confirmation when the authenticated context changes', async () => {
  const { view, send, sendCommand } = setup();
  const reviewBoard = { ...board, widgets: [{ ...widget, options: { ...widget.options, confirmBeforeSend: true } }] };
  const rendered = render(view({ definition: reviewBoard, commandScope: 'board/tenant-1/user-1' }));
  await send();
  const confirm = screen.getByRole('button', { name: 'Confirm and send' });
  rendered.rerender(view({ definition: reviewBoard, commandScope: 'board/tenant-2/user-1' }));
  if (confirm.isConnected) fireEvent.click(confirm);
  expect(sendCommand).not.toHaveBeenCalled();
  expect(screen.queryByRole('dialog', { name: 'Review command' })).toBeNull();
});

it('keeps the token when the old call succeeds but the remounted call loses its reply', async () => {
  const { view, send, sendCommand, tokens } = setup();
  let resolveOld!: (dispatch: CommandDispatch) => void;
  let rejectRemounted!: (reason: Error) => void;
  sendCommand
    .mockImplementationOnce(() => new Promise((resolve) => { resolveOld = resolve; }))
    .mockImplementationOnce(() => new Promise((_, reject) => { rejectRemounted = reject; }))
    .mockResolvedValueOnce({ status: 'sent', token: 'accepted' });
  const rendered = render(view());
  const original = await screen.findByRole('button', { name: 'Send reboot' });
  await send();
  rendered.rerender(view({ timeRange: fixed }));
  expect(original.isConnected).toBe(false);
  await send();

  await act(async () => { resolveOld({ status: 'sent', token: 'accepted' }); });
  await act(async () => { rejectRemounted(new Error('reply lost')); });
  expect(screen.getByRole('alert').textContent).toMatch(/couldn.t issue/i);
  await send();
  expect(tokens()).toHaveLength(3);
  expect(tokens()).toEqual([tokens()[0], tokens()[0], tokens()[0]]);

  await send();
  expect(tokens()).toHaveLength(4);
  expect(tokens()[3]).not.toBe(tokens()[0]);
});

it('without commandScope, a new definition object for the same board starts its retry tokens afresh', async () => {
  const { view, send, tokens } = setup();
  const rendered = render(view());
  await send();
  rendered.rerender(view({ definition: { ...board } }));
  await send();
  expect(new Set(tokens()).size).toBe(2);
});

it('with commandScope, a new definition object for the same board keeps its retry token', async () => {
  const { view, send, tokens } = setup();
  const rendered = render(view({ commandScope: 'board/tenant-1/user-1' }));
  await send();
  rendered.rerender(view({ commandScope: 'board/tenant-1/user-1', definition: { ...board } }));
  await send();
  expect(new Set(tokens()).size).toBe(1);
});

// This is why an embedder that reuses one definition and one set of callbacks across accounts must
// pass commandScope: nothing else tells the renderer that the signed-in context changed.
it('without commandScope, stable callbacks across an account switch share one retry token', async () => {
  const { view, send, tokens } = setup();
  const rendered = render(view());
  await send();
  rendered.rerender(view());
  await send();
  expect(new Set(tokens()).size).toBe(1);
});
