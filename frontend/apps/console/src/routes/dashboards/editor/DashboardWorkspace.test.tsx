// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which slot manifest each mode hands its renderer, and WHEN.
//
// Edit mode debounces the manifest the canvas resolves through, so typing into the config
// panel re-subscribes the affected widgets once rather than per keystroke. View mode must
// NOT: a selection (a drill, an entity pick) has to move the board in the same render, not
// a quarter of a second later. Both renderers are replaced by recorders here; what is
// measured is the `bindings` prop they are handed, against a fake clock.

import '@/i18n/config';
import type { DashboardDefinition, DeviceResolver, SelectionTarget, SlotBinding } from '@devicechain/dashboards';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { CanvasEdit } from './DashboardCanvas';

const h = vi.hoisted(() => ({
  view: [] as Array<Record<string, SlotBinding> | undefined>,
  edit: [] as Array<Record<string, SlotBinding>>,
  select: undefined as ((t: SelectionTarget) => void) | undefined,
  change: undefined as ((next: DashboardDefinition, edit: CanvasEdit) => void) | undefined,
  definition: undefined as DashboardDefinition | undefined,
  chooseWidget: undefined as ((id: string) => void) | undefined,
}));

vi.mock('@devicechain/widget-sdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/widget-sdk')>()),
  // No live backend: a hub nothing subscribes to, and no candidate lookups.
  useDashboardHub: () => ({}),
  useSlotCandidates: () => undefined,
}));
vi.mock('@devicechain/widgets', async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  DashboardRenderer: (props: { bindings?: Record<string, SlotBinding>; select?: (t: SelectionTarget) => void }) => {
    h.view.push(props.bindings);
    h.select = props.select;
    // Like WidgetFrame, put a tabbable title before the board controls.
    return <div tabIndex={0}>Fuel level</div>;
  },
}));

vi.mock('./DashboardCanvas', () => ({
  DashboardCanvas: (props: {
    bindings: Record<string, SlotBinding>;
    definition: DashboardDefinition;
    onChange: (next: DashboardDefinition, edit: CanvasEdit) => void;
    onSelect: (id: string) => void;
  }) => {
    h.edit.push(props.bindings);
    h.change = props.onChange;
    h.definition = props.definition;
    h.chooseWidget = props.onSelect;
    return null;
  },
}));
vi.mock('./VersionHistorySheet', () => ({ VersionHistorySheet: () => null }));
vi.mock('@/auth/AuthProvider', () => ({
  useAuth: () => ({ claims: { authorities: ['dashboard:write'] } }),
}));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => vi.fn(async () => false) }));
vi.mock('@/lib/api/dashboards', () => ({
  updateDashboard: vi.fn(),
  deleteDashboard: vi.fn(),
  CONFLICT_MARKER: 'CONFLICT',
}));

import { DashboardWorkspace } from './DashboardWorkspace';
import { updateDashboard } from '@/lib/api/dashboards';

const last = <T,>(xs: T[]): T | undefined => xs[xs.length - 1];

const dev = (deviceToken: string): SlotBinding => ({ kind: 'device', deviceToken });

const loaded: DashboardDefinition = {
  schemaVersion: 2,
  title: 'Workspace',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  slots: { machine: { type: 'device', defaultBinding: dev('hauler-1') } },
  widgets: [
    {
      id: 'card',
      type: 'latest-card',
      layout: { base: { mode: 'grid' as const, col: 0, row: 0, cols: 4, rows: 2 } },
      datasource: { kind: 'slot', slot: 'machine', measurements: ['fuel'] },
    },
  ],
};

function mount(definition = loaded) {
  render(
    <MemoryRouter>
      <DashboardWorkspace
        token="dash-1"
        name="Workspace"
        updatedAt={null}
        loaded={definition}
        resolver={{} as DeviceResolver}
      />
    </MemoryRouter>,
  );
}

beforeEach(() => {
  vi.useFakeTimers();
  h.view.length = 0;
  h.edit.length = 0;
  h.select = undefined;
  h.change = undefined;
});
afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it('authors and saves a separate state, and removes its widget actions when deleted', async () => {
  vi.useRealTimers();
  vi.mocked(updateDashboard).mockImplementation(async (token, { name, definition }) => ({
    token, name: name ?? null, updatedAt: null, definition: definition!,
  }));
  mount();
  fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
  fireEvent.click(screen.getByRole('button', { name: 'States' }));
  fireEvent.click(await screen.findByRole('button', { name: 'New state' }));
  expect(h.definition?.widgets).toEqual([]);
  const stateName = screen.getByRole('textbox', { name: 'State name' });
  fireEvent.change(stateName, { target: { value: 'Pump detail' } });

  const choose = (name: string, option: string) => {
    fireEvent.keyDown(screen.getByRole('combobox', { name }), { key: 'ArrowDown' });
    fireEvent.click(screen.getByRole('option', { name: option }));
  };
  choose('Clicked device slot', 'machine');
  choose('Layout to edit', 'Overview');
  act(() => h.chooseWidget?.('card'));
  choose('On device click, open state', 'Pump detail');
  fireEvent.click(screen.getByRole('button', { name: /^save$/i }));
  const first = vi.mocked(updateDashboard).mock.lastCall?.[1].definition;
  expect(JSON.parse(first!)).toMatchObject({
    widgets: [{ id: 'card', pushState: expect.any(String) }],
    states: [{ name: 'Pump detail', widgets: [], deviceSlot: 'machine' }],
  });
  await screen.findByRole('button', { name: /^save$/i });
  choose('Layout to edit', 'Pump detail');
  fireEvent.click(screen.getByRole('button', { name: 'Delete state' }));
  expect(h.definition?.widgets[0]).not.toHaveProperty('pushState');
  expect(h.definition?.states).toBeUndefined();
});

it('focuses the full-page dialog before the first widget title and exits on Escape', () => {
  mount({ ...loaded, canvas: { ...loaded.canvas, fullPage: true } });
  const dialog = screen.getByRole('dialog', { name: 'Workspace' });
  const title = screen.getByText('Fuel level');
  expect(document.activeElement).toBe(dialog);
  expect(document.activeElement).not.toBe(title);
  fireEvent.keyDown(dialog, { key: 'Escape' });
  expect(screen.queryByRole('dialog')).toBeNull();
});

it('reserves space below the full-page board for the exit button', () => {
  mount({ ...loaded, canvas: { ...loaded.canvas, fullPage: true } });
  const dialog = screen.getByRole('dialog', { name: 'Workspace' });
  // jsdom has no layout. Check the board inset covers the phone button (h-10) plus bottom-2.
  expect(dialog.querySelector(':scope > .pb-14')?.contains(screen.getByText('Fuel level'))).toBe(true);
});

it('shows a full-page board in the console and exits to the workspace', () => {
  mount({ ...loaded, canvas: { ...loaded.canvas, fullPage: true, depth: 'glass' } });
  expect(screen.getByRole('dialog', { name: 'Workspace' }).hasAttribute('data-full-page')).toBe(true);
  fireEvent.click(screen.getByRole('button', { name: 'Exit full page' }));
  expect(screen.queryByRole('dialog')).toBeNull();
  expect(screen.getByRole('button', { name: 'Edit' })).toBeTruthy();
});

describe('the slot manifest each mode renders with', () => {
  it('moves the view at once on a selection, without waiting out the edit debounce', () => {
    mount();
    expect(last(h.view)).toEqual({ machine: dev('hauler-1') });
    expect(h.select).toBeDefined();

    act(() => h.select?.({ slot: 'machine', binding: dev('hauler-2') }));
    // No clock advance: the very next render already carries the selection.
    expect(last(h.view)).toEqual({ machine: dev('hauler-2') });
  });

  it('debounces a binding edit in edit mode', () => {
    mount();
    fireEvent.click(screen.getByRole('button', { name: /edit/i }));
    expect(last(h.edit)).toEqual({ machine: dev('hauler-1') });
    expect(h.change).toBeDefined();

    const base = h.definition as DashboardDefinition;
    act(() =>
      h.change?.(
        { ...base, slots: { machine: { type: 'device', defaultBinding: dev('hauler-2') } } },
        { action: 'move', widgetId: 'card' },
      ),
    );
    act(() => {
      vi.advanceTimersByTime(200);
    });
    expect(last(h.edit)).toEqual({ machine: dev('hauler-1') });

    act(() => {
      vi.advanceTimersByTime(100);
    });
    expect(last(h.edit)).toEqual({ machine: dev('hauler-2') });
  });
});
