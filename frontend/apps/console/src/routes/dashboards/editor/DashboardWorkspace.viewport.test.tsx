// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import i18n from '@/i18n/config';
import {
  CURRENT_SCHEMA_VERSION, deleteWidget, parseDashboardDefinition, serializeDefinition,
  type DashboardDefinition, type DeviceResolver, type SelectionTarget, type SlotBinding,
} from '@devicechain/dashboards';
import { createWidgetRegistry, defineWidget } from '@devicechain/widget-sdk';
import type { DashboardRendererProps } from '@devicechain/widgets';
import { act, cleanup, fireEvent, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { TANK_ID, tankLevelWidget } from './testExtension';
import { layoutFindingsOf } from './layoutFindings';
import { defaultWidgetRegistry } from './widgetRegistry';

const h = vi.hoisted(() => ({
  renderer: undefined as Record<string, unknown> | undefined,
  canvas: undefined as DashboardDefinition | undefined,
  changeCanvas: undefined as ((definition: DashboardDefinition, edit: { action: 'delete'; widgetId: string }) => void) | undefined,
  rollback: undefined as ((result: { definition: string; updatedAt: string }) => void) | undefined,
  hub: {},
  runtime: false,
}));
vi.mock('@devicechain/widget-sdk', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/widget-sdk')>()),
  useDashboardHub: () => h.hub,
  useSlotCandidates: () => undefined,
}));
vi.mock('@devicechain/widgets', async (original) => {
  const widgets = await original<typeof import('@devicechain/widgets')>();
  return {
    ...widgets,
    DashboardRenderer: (props: DashboardRendererProps) => {
      h.renderer = { ...props };
      return h.runtime ? <widgets.DashboardRenderer {...props} /> : <div data-testid="runtime-preview" />;
    },
  };
});
vi.mock('./DashboardCanvas', () => ({
  DashboardCanvas: ({ definition, onChange }: { definition: DashboardDefinition; onChange: typeof h.changeCanvas }) => {
    h.canvas = definition;
    h.changeCanvas = onChange;
    return <div data-testid="authoring-canvas" />;
  },
}));
vi.mock('./VersionHistorySheet', () => ({ VersionHistorySheet: ({ onRolledBack }: { onRolledBack: typeof h.rollback }) => {
  h.rollback = onRolledBack;
  return null;
} }));
vi.mock('@/auth/AuthProvider', () => ({ useAuth: () => ({ claims: { authorities: ['dashboard:write'] } }) }));
vi.mock('@/components/ui/toast', () => ({ useToast: () => ({ toast: vi.fn() }) }));
vi.mock('@/components/ui/confirm-dialog', () => ({ useConfirm: () => vi.fn(async () => false) }));
vi.mock('@/lib/api/dashboards', () => ({ updateDashboard: vi.fn(), deleteDashboard: vi.fn(), CONFLICT_MARKER: 'CONFLICT' }));

import { updateDashboard } from '@/lib/api/dashboards';
import { DashboardWorkspace } from './DashboardWorkspace';

const registry = createWidgetRegistry([defineWidget({
  ...tankLevelWidget,
  descriptor: {
    ...tankLevelWidget.descriptor,
    layout: { defaultSpan: { cols: 8, rows: 2 }, minSpan: { cols: 8, rows: 2 }, resize: 'both' },
  },
})]);
const board: DashboardDefinition = {
  schemaVersion: 2,
  title: 'Viewport fixture',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 } },
  slots: { machine: { type: 'device', defaultBinding: { kind: 'device', deviceToken: 'machine-1' } } },
  widgets: [{ id: 'tank', type: TANK_ID,
    widget: {
      version: tankLevelWidget.descriptor.version,
      optionsVersion: tankLevelWidget.descriptor.optionsVersion,
      sdkApiVersion: tankLevelWidget.descriptor.sdkApiVersion,
    },
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 8, rows: 2 } },
    datasource: { kind: 'slot', slot: 'machine', measurements: ['level'] } }],
};

function mount(loaded = board, widgets = registry, updatedAt: string | null = null) {
  render(<MemoryRouter><DashboardWorkspace token="d" name="Viewport fixture" updatedAt={updatedAt}
    loaded={loaded} resolver={{} as DeviceResolver} registry={widgets} /></MemoryRouter>);
}

function pick(name: string) {
  fireEvent.keyDown(screen.getByRole('combobox', { name: 'Preview width' }), { key: 'ArrowDown' });
  fireEvent.click(screen.getByRole('option', { name }));
}

beforeEach(async () => {
  await i18n.changeLanguage('en');
  vi.clearAllMocks();
  vi.mocked(updateDashboard).mockImplementation(async (token, { name, definition }) => ({
    token, name: name ?? null, updatedAt: '2026-12-19T01:00:00Z', definition: definition!,
  }));
  h.runtime = false;
});
afterEach(() => { cleanup(); vi.restoreAllMocks(); vi.unstubAllGlobals(); });

describe('viewport preview', () => {
  it('lints the runtime footprint: valid wide, below minimum after narrow reflow', () => {
    const original = JSON.stringify(board);
    expect(layoutFindingsOf(board, registry, 1366)).toEqual([]);
    expect(layoutFindingsOf(board, registry, 390)).toEqual([
      expect.objectContaining({ widgetId: 'tank', code: 'span-out-of-limits' }),
    ]);
    expect(JSON.stringify(board)).toBe(original);
    expect(layoutFindingsOf(board, registry)).toEqual([]);
  });

  it('uses the active breakpoint, density, padding and fixed-width cap for findings', () => {
    const responsive: DashboardDefinition = {
      ...board,
      canvas: { ...board.canvas, breakpoints: { base: 0, wide: 1200 } },
      widgets: board.widgets.map((widget) => ({ ...widget, layout: {
        base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 2 },
        wide: { mode: 'grid', col: 0, row: 0, cols: 8, rows: 2 },
      } })),
    };
    expect(layoutFindingsOf(responsive, registry, 1366)).toEqual([]);
    expect(layoutFindingsOf(responsive, registry, 960)).toEqual([
      expect.objectContaining({ code: 'span-out-of-limits' }),
    ]);
    const fixed = { ...responsive, canvas: { ...responsive.canvas, sizing: { width: 390 } } };
    expect(layoutFindingsOf(fixed, registry, 1920)).toEqual([
      expect.objectContaining({ code: 'span-out-of-limits' }),
    ]);
    const padded = { ...board, canvas: { ...board.canvas, grid: { ...board.canvas.grid, padding: 200 } } };
    expect(layoutFindingsOf(padded, registry, 768)).toEqual([
      expect.objectContaining({ code: 'span-out-of-limits' }),
    ]);
    const wall: DashboardDefinition = { ...board, canvas: { ...board.canvas, density: 'wall' } };
    expect(layoutFindingsOf(wall, registry, 600)).toEqual([
      expect.objectContaining({ code: 'span-out-of-limits' }),
    ]);
  });

  it('applies every named width, updates findings, and resets without editing or saving', () => {
    mount();
    fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
    for (const width of [390, 768, 960, 1366, 1920, 3840]) {
      pick(`${width} px`);
      expect(screen.getByTestId('viewport-surface').style.width).toBe(`${width}px`);
      expect(screen.getByTestId('runtime-preview')).toBeTruthy();
      expect(h.renderer?.definition).toBe(board);
      expect(h.renderer?.hub).toBe(h.hub);
      expect(h.renderer?.select).toBeUndefined();
      expect(h.renderer?.candidates).toBeUndefined();
      expect(h.renderer?.actions).toBeUndefined();
      expect(screen.getByRole('button', { name: /^save$/i }).hasAttribute('disabled')).toBe(true);
      expect(screen.getByTestId('undo').hasAttribute('disabled')).toBe(true);
      if (width === 390) expect(screen.getByText(/Size is outside what this widget supports/)).toBeTruthy();
      else expect(screen.getByText('No layout findings at this width')).toBeTruthy();
    }
    pick('Container');
    expect(screen.queryByTestId('viewport-surface')).toBeNull();
    expect(screen.getByTestId('authoring-canvas')).toBeTruthy();
    expect(screen.queryByText(/Layout preview at/)).toBeNull();
    expect(h.canvas).toBe(board);
    expect(updateDashboard).not.toHaveBeenCalled();
  });

  it('keeps synthetic data preview independent from the selected width', () => {
    mount();
    fireEvent.click(screen.getByRole('button', { name: /^preview$/i }));
    const synthetic = h.renderer?.hub;
    expect(synthetic).not.toBe(h.hub);
    expect(h.renderer?.select).toBeUndefined();
    expect(h.renderer?.openBoard).toBeUndefined();
    pick('390 px');
    expect(h.renderer?.hub).toBe(synthetic);
    pick('Container');
    expect(h.renderer?.hub).toBe(synthetic);
    fireEvent.click(screen.getByRole('button', { name: /^preview$/i }));
    expect(h.renderer?.hub).toBe(h.hub);
    expect(updateDashboard).not.toHaveBeenCalled();
  });

  it('renders the shared runtime at the selected width and reflows its actual grid', () => {
    const observers = new Set<() => void>();
    vi.stubGlobal('ResizeObserver', class {
      constructor(private notify: () => void) {}
      observe() { observers.add(this.notify); }
      disconnect() { observers.delete(this.notify); }
    });
    // jsdom has no layout engine. Supply the content width that the browser measures,
    // then explicitly deliver its ResizeObserver notification when the host width changes.
    vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) {
      return Number.parseFloat((this.closest('[data-testid="viewport-surface"]') as HTMLElement | null)?.style.width ?? '1366');
    });
    mount();
    fireEvent.click(screen.getByRole('button', { name: /^preview$/i }));
    h.runtime = true;
    pick('390 px');
    expect(screen.getByTestId('viewport-surface').querySelector('[data-columns]')?.getAttribute('data-columns')).toBe('6');
    pick('1366 px');
    act(() => { for (const notify of observers) notify(); });
    expect(screen.getByTestId('viewport-surface').querySelector('[data-columns]')?.getAttribute('data-columns')).toBe('12');
    expect(screen.getByText('No layout findings at this width')).toBeTruthy();
  });

  it('saves authored changes without persisting preview settings', async () => {
    mount();
    fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Renamed' } });
    pick('390 px');
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^save$/i })); });
    expect(updateDashboard).toHaveBeenCalledExactlyOnceWith('d', {
      name: 'Renamed', definition: serializeDefinition({ ...board, title: 'Renamed' }), expectedUpdatedAt: null,
    });
    expect(screen.getByRole('button', { name: /^save$/i }).hasAttribute('disabled')).toBe(true);
    expect(screen.getByTestId('undo').hasAttribute('disabled')).toBe(false);
  });

  // A number box holding text that is not a number leaves the board on its previous number, and
  // the workspace has no form to refuse the submit, so Save has to refuse it.
  it('turns Save off while a setting holds text that is not a number', async () => {
    mount();
    fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Renamed' } });
    const save = () => screen.getByRole('button', { name: /^save$/i });
    expect(save().hasAttribute('disabled')).toBe(false);

    fireEvent.change(screen.getByLabelText('Columns'), { target: { value: '1e' } });
    expect(save().hasAttribute('disabled')).toBe(true);
    fireEvent.click(save());
    expect(updateDashboard).not.toHaveBeenCalled();

    fireEvent.change(screen.getByLabelText('Columns'), { target: { value: '10' } });
    expect(save().hasAttribute('disabled')).toBe(false);
    await act(async () => { fireEvent.click(save()); });
    expect(updateDashboard).toHaveBeenCalledTimes(1);
  });

  it('supports keyboard selection and preserves the live selection across preview and reset', () => {
    mount();
    const select = h.renderer?.select as (target: SelectionTarget) => void;
    act(() => select({ slot: 'machine', binding: { kind: 'device', deviceToken: 'machine-2' } }));
    const trigger = screen.getByRole('combobox', { name: 'Preview width' });
    trigger.focus();
    fireEvent.keyDown(trigger, { key: 'ArrowDown' });
    const option = screen.getByRole('option', { name: '390 px' });
    option.focus();
    fireEvent.keyDown(option, { key: 'Enter' });
    expect(screen.getByTestId('viewport-surface').style.width).toBe('390px');
    expect(h.renderer?.select).toBeUndefined();
    pick('Container');
    expect((h.renderer?.bindings as Record<string, SlotBinding>).machine).toEqual({ kind: 'device', deviceToken: 'machine-2' });
    expect(h.renderer?.select).toBeDefined();
    expect(updateDashboard).not.toHaveBeenCalled();
  });
});

describe('dashboard settings from a newer editor', () => {
  const builtinRegistry = defaultWidgetRegistry();
  const raw = {
    schemaVersion: CURRENT_SCHEMA_VERSION,
    title: 'Plant',
    futureBoard: null,
    canvas: { futureCanvas: ['canvas'] },
    broadcast: {
      site: 'Old site',
      scenes: [{ title: 'Overview', durationSeconds: 12, transition: 'push' }],
      futureBroadcast: { selection: ['scene'] },
    },
    widgets: [{
      id: 'w1', type: 'latest-card', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 6, rows: 4 } },
      options: { title: 'Reading' }, futureWidget: { deviceToken: 'future-device' },
    }],
  };

  function edit(definition: unknown = raw, updatedAt: string | null = null) {
    mount(parseDashboardDefinition(definition, { catalog: builtinRegistry.catalog }), builtinRegistry, updatedAt);
    fireEvent.click(screen.getByRole('button', { name: /^edit$/i }));
  }

  async function save() {
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^save$/i })); });
    expect(updateDashboard).toHaveBeenCalledTimes(1);
    return vi.mocked(updateDashboard).mock.calls[0][1];
  }

  it('saves the wallboard evidence opt-in alongside fields from a newer editor', async () => {
    edit();
    const setting = screen.getByRole('checkbox', { name: 'Include view context in board downloads' });
    expect(setting.getAttribute('aria-checked')).toBe('false');
    fireEvent.click(setting);
    expect(setting.getAttribute('aria-checked')).toBe('true');
    expect(JSON.parse((await save()).definition!)).toMatchObject({ ...raw, schemaVersion: 5, wallboardEvidence: true });
  });

  it('FutureFieldsSurviveEditSave through draft preview and undo', async () => {
    edit();
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Undone title' } });
    pick('390 px');
    expect(JSON.stringify(h.renderer?.definition)).not.toMatch(/future(Board|Canvas|Broadcast|Widget)/);
    expect((h.renderer?.definition as DashboardDefinition).widgets[0].options).toEqual(raw.widgets[0].options);
    pick('Container');
    fireEvent.click(screen.getByTestId('undo'));
    expect((screen.getByLabelText('Title') as HTMLInputElement).value).toBe(raw.title);

    fireEvent.click(screen.getByRole('button', { name: 'Broadcast show' }));
    fireEvent.change(await screen.findByLabelText('Site name'), { target: { value: '' } });
    fireEvent.click(screen.getByRole('button', { name: 'Apply show' }));
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Edited plant' } });
    const saved = JSON.parse((await save()).definition!);
    const { site: _site, ...show } = raw.broadcast;
    expect(saved).toMatchObject({ ...raw, title: 'Edited plant', broadcast: show });
    expect(saved.broadcast).not.toHaveProperty('site');
  });

  it('keeps the restored version’s unknown fields after rollback and save', async () => {
    edit();
    const restored = { ...raw, futureBoard: { version: 'restored' }, canvas: { futureCanvas: ['restored'] } };
    const updatedAt = '2026-12-19T00:30:00Z';
    act(() => h.rollback?.({ definition: JSON.stringify(restored), updatedAt }));
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Restored plant' } });
    const saved = await save();
    expect(saved.expectedUpdatedAt).toBe(updatedAt);
    expect(JSON.parse(saved.definition!)).toMatchObject({ ...restored, title: 'Restored plant' });
  });

  it.each(['definition', 'name'] as const)('keeps the previous baseline when an old pod returns a different %s', async (field) => {
    const originalVersion = '2026-12-19T00:00:00Z';
    edit({ ...raw, canvas: { ...raw.canvas, depth: 'glass' } }, originalVersion);
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Renamed' } });
    vi.mocked(updateDashboard).mockImplementationOnce(async (token, { definition }) => ({
      token, updatedAt: '2026-12-19T02:00:00Z',
      name: field === 'name' ? 'Renamed by another writer' : 'Renamed',
      definition: field === 'definition'
        ? JSON.stringify({ ...raw, title: 'Renamed', canvas: { ...raw.canvas, depth: 'solid' } })
        : definition!,
    }));
    const clickSave = async () => {
      await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^save$/i })); });
    };
    await clickSave();
    expect(screen.getByText(i18n.t('dashboards:workspaceConflictMessage'))).toBeTruthy();

    fireEvent.click(screen.getByRole('button', { name: 'Board look' }));
    fireEvent.click(screen.getByRole('button', { name: 'Flat' }));
    await clickSave();
    expect(vi.mocked(updateDashboard).mock.calls[1][1]).toMatchObject({
      clearSettings: ['CANVAS_DEPTH'], expectedUpdatedAt: originalVersion,
    });
  });

  it.each(['  Renamed  ', '  '])('advances the baseline when the saved JSON has reordered keys (title %j)', async (title) => {
    const savedVersion = '2026-12-19T01:00:00Z';
    edit({ ...raw, canvas: { ...raw.canvas, depth: 'glass' } }, '2026-12-19T00:00:00Z');
    vi.mocked(updateDashboard).mockImplementationOnce(async (token, { name, definition }) => ({
      token, name: name ?? null, updatedAt: savedVersion,
      definition: JSON.stringify(Object.fromEntries(Object.entries(JSON.parse(definition!)).reverse())),
    }));
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: title } });
    const request = await save();
    expect(request.name).toBe(title.trim() || null);
    expect(screen.getByRole('button', { name: /^save$/i })).toHaveProperty('disabled', true);
    fireEvent.click(screen.getByRole('button', { name: 'Board look' }));
    fireEvent.click(screen.getByRole('button', { name: 'Flat' }));
    await act(async () => { fireEvent.click(screen.getByRole('button', { name: /^save$/i })); });
    expect(vi.mocked(updateDashboard).mock.calls[1][1]).toMatchObject({
      clearSettings: ['CANVAS_DEPTH'], expectedUpdatedAt: savedVersion,
    });
  });

  it('declares an explicit depth clear when Flat is selected', async () => {
    edit({ ...raw, canvas: { ...raw.canvas, depth: 'glass' } });
    fireEvent.click(screen.getByRole('button', { name: 'Board look' }));
    fireEvent.click(screen.getByRole('button', { name: 'Flat' }));
    const request = await save();
    expect(request.clearSettings).toEqual(['CANVAS_DEPTH']);
    expect(JSON.parse(request.definition!).canvas).not.toHaveProperty('depth');
  });

  it('omits the clear when undo restores depth before a title edit', async () => {
    edit({ ...raw, canvas: { ...raw.canvas, depth: 'glass' } });
    fireEvent.click(screen.getByRole('button', { name: 'Board look' }));
    fireEvent.click(screen.getByRole('button', { name: 'Flat' }));
    fireEvent.click(screen.getByTestId('undo'));
    fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Renamed' } });
    const request = await save();
    expect(request.clearSettings).toBeUndefined();
    expect(JSON.parse(request.definition!).canvas.depth).toBe('glass');
  });

  it('keeps explicit widget and broadcast deletions after save', async () => {
    edit();
    act(() => h.changeCanvas?.(deleteWidget(h.canvas!, 'w1'), { action: 'delete', widgetId: 'w1' }));
    fireEvent.click(screen.getByRole('button', { name: 'Broadcast show' }));
    fireEvent.click(await screen.findByRole('checkbox', { name: 'Enable broadcast in kiosk mode' }));
    fireEvent.click(screen.getByRole('button', { name: 'Apply show' }));
    const request = await save();
    expect(request.clearSettings).toEqual(['BROADCAST']);
    const saved = JSON.parse(request.definition!);
    expect(saved.widgets).toEqual([]);
    expect(saved).not.toHaveProperty('broadcast');
    expect(saved).toMatchObject({ futureBoard: raw.futureBoard, canvas: raw.canvas });
  });
});
