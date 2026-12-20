// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { parseDashboardDefinition, SyntheticDataSource } from '@devicechain/dashboards';
import { createHostWidgetRegistry, hostWidgetRegistry } from '@devicechain/host-widgets';
import { sceneTable, scenes, SCENE_ID, upgradeTable, widgets, words } from '@devicechain/host-widgets/scene3d';
import { DashboardRenderer } from '@devicechain/widgets';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

const registry = createHostWidgetRegistry(widgets);
const item = sceneTable(scenes.pump, 'pump', 6, 'selected');
const bindings = { skid: { kind: 'device' as const, deviceToken: 'pump-07' } };
const select = vi.fn();

class Meter extends SyntheticDataSource {
  override subscribeWidget(...[, sink]: Parameters<SyntheticDataSource['subscribeWidget']>) {
    sink.next({
      name: 'speed',
      value: 1278,
      deviceToken: 'pump-07',
      occurredTime: new Date().toISOString(),
      eventType: 1,
      classifier: null,
      id: 'one',
    });
    return () => {};
  }
}
const hub = new Meter();

function draw(entry: unknown, host = registry) {
  const definition = parseDashboardDefinition(
    {
      schemaVersion: 3,
      title: 'Station',
      slots: { skid: { type: 'device' }, selected: { type: 'device' } },
      widgets: [entry],
    },
    { catalog: host.catalog },
  );
  return render(
    <DashboardRenderer
      registry={host}
      definition={definition}
      hub={hub}
      bindings={bindings}
      select={select}
      seedHistory={false}
    />,
  );
}

afterEach(() => {
  vi.useRealTimers();
  cleanup();
  vi.restoreAllMocks();
});

it('keeps old boards identical and renders the same working table on an older host', async () => {
  vi.useFakeTimers({ toFake: ['Date'] });
  expect(hostWidgetRegistry().descriptor(SCENE_ID)).toBeUndefined();
  const { scene: _, ...plain } = item;
  expect(upgradeTable(plain)).toBe(plain);
  expect(upgradeTable({ ...item, scene: { name: 'future' } }).type).toBe('table');
  const original = draw(plain, hostWidgetRegistry());
  await screen.findByText('speed');
  const baseline = original.container.innerHTML;
  original.unmount();
  for (const [entry, host] of [
    [upgradeTable(plain), registry],
    [JSON.parse(JSON.stringify(item)), hostWidgetRegistry()],
  ] as const) {
    const table = draw(entry, host);
    await screen.findByText('speed');
    expect(table.container.innerHTML).toBe(baseline);
    table.unmount();
  }
});

it('retains live readings, focus details and slot selection without WebGL', async () => {
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(null);
  expect(upgradeTable(item).type).toBe(SCENE_ID);
  draw(upgradeTable(item));
  await screen.findByText(/3D unavailable/);
  expect(document.querySelector('canvas')).toBeNull();
  const button = screen.getByRole('button', { name: /Drive shaft/ });
  expect(button.textContent).toContain('1,278 rpm');
  fireEvent.click(button);
  expect(button.getAttribute('aria-pressed')).toBe('true');
  expect(screen.getByText(/Last report/)).toBeTruthy();
  expect(select).toHaveBeenCalledWith({ slot: 'selected', binding: bindings.skid });
  expect(screen.getByRole('button', { name: /Buffer tank/ }).textContent).toContain('Unknown');
});

it('translates both scenes and the unknown state', () => {
  for (const key of [
    'unknown',
    'alarm',
    'reset',
    'fallback',
    ...Object.values(scenes).flatMap((s) => s.parts.map((p) => p.id)),
  ]) {
    for (const locale of ['en', 'de', 'es', 'zh-CN']) expect(words(locale)(key)).not.toBe(key);
  }
});
