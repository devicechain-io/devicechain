// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The lab's claims, each against the real registration path: the sealed registry, the parser with
// the registry's catalog, the dashboard renderer, the widget containment.

import { acmeTankWidget } from '@devicechain/host-widgets/fixtures/acme-tank';
import { defineWidget, type ErasedWidgetDefinition } from '@devicechain/widget-sdk';
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react';
import { Component, memo } from 'react';
import { existsSync, realpathSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { widgets as entryWidgets } from 'widget-lab:entry';

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, subscribe: () => () => {}, gql: async () => ({}) };
});

import { Lab } from './Lab';
import { LabPane } from './LabPane';
import { buildLabDefinition, resolveSpan } from './lab-board';
import { LAB_FAULT_MESSAGE, buildLabRegistry, createFaultSwitch, withFault } from './lab-registry';
import { LAB_WIDGET_ID } from './lab-board';
import { PROBE_ID, contextProbeWidget } from './probe-widget';

afterEach(cleanup);

const settle = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });

function registryOf(widgets: readonly ErasedWidgetDefinition[]) {
  const built = buildLabRegistry(widgets);
  if (!built.ok) throw new Error(JSON.stringify(built.issues));
  return built.registry;
}

describe('span limits', () => {
  const registry = registryOf([contextProbeWidget, acmeTankWidget]);
  const probe = registry.descriptor(PROBE_ID)!;
  const tank = registry.descriptor('acme/tank-level')!;

  it('resolves the declared minimum, default and maximum', () => {
    expect(resolveSpan(probe, 'min', { cols: 0, rows: 0 }).span).toEqual({ cols: 2, rows: 1 });
    expect(resolveSpan(probe, 'default', { cols: 0, rows: 0 }).span).toEqual({ cols: 4, rows: 2 });
    expect(resolveSpan(probe, 'max', { cols: 0, rows: 0 }).span).toEqual({ cols: 8, rows: 4 });
  });

  it('holds a custom request inside the limits and says so', () => {
    expect(resolveSpan(probe, 'custom', { cols: 40, rows: 40 })).toEqual({ span: { cols: 8, rows: 4 }, clamped: true });
    expect(resolveSpan(probe, 'custom', { cols: 1, rows: 1 })).toEqual({ span: { cols: 2, rows: 1 }, clamped: true });
    expect(resolveSpan(probe, 'custom', { cols: 5, rows: 3 })).toEqual({ span: { cols: 5, rows: 3 }, clamped: false });
    // a widget with a floor and no ceiling: only the board bounds it
    expect(resolveSpan(tank, 'custom', { cols: 1, rows: 1 }).span).toEqual({ cols: 4, rows: 2 });
    expect(resolveSpan(tank, 'custom', { cols: 99, rows: 3 }).span).toEqual({ cols: 12, rows: 3 });
  });

  it('draws the board at the clamped span, through the real renderer', async () => {
    const oversized = resolveSpan(probe, 'custom', { cols: 40, rows: 40 }).span;
    render(<LabPane theme="dark" definition={buildLabDefinition(registry, PROBE_ID, oversized)} registry={registry} state="sample" />);
    await settle();
    const cell = document.querySelector(`[data-widget="${LAB_WIDGET_ID}"]`) as HTMLElement;
    expect(cell.style.gridColumn).toBe('1 / span 8');
    expect(cell.style.gridRow).toBe('1 / span 4');
  });

  it('shows the readout in the page', async () => {
    render(<Lab widgets={entryWidgets} />);
    fireEvent.change(screen.getByLabelText('Widget'), { target: { value: PROBE_ID } });
    fireEvent.change(screen.getByLabelText('Size'), { target: { value: 'max' } });
    await settle();
    expect(screen.getByTestId('span-readout').textContent).toContain('8 x 4 cells');
  });
});

describe('theme roots', () => {
  it('gives each pane its own root, and the widget reads the root of the pane it is in', async () => {
    render(<Lab widgets={entryWidgets} />);
    fireEvent.change(screen.getByLabelText('Widget'), { target: { value: PROBE_ID } });
    await settle();
    const dark = screen.getByTestId('pane-dark');
    const light = screen.getByTestId('pane-light');
    expect(within(dark).getByTestId('probe-root').textContent).toBe('dark');
    expect(within(light).getByTestId('probe-root').textContent).toBe('light');
    const roots = document.querySelectorAll('[data-lab-theme]');
    expect(roots).toHaveLength(2);
    expect(roots[0]).not.toBe(roots[1]);
    // nothing is set on the document: the palettes are scoped to the roots
    expect(document.documentElement.getAttribute('data-lab-theme')).toBeNull();
    expect(document.documentElement.className).not.toMatch(/lab-theme/);
  });
});

describe('failure containment', () => {
  it('shows a throwing widget as a local diagnostic, and a Reset recovers it once fixed', async () => {
    const fault = createFaultSwitch(true);
    const registry = registryOf([withFault(acmeTankWidget, fault)]);
    const definition = buildLabDefinition(registry, 'acme/tank-level', { cols: 8, rows: 4 });
    vi.spyOn(console, 'error').mockImplementation(() => {});
    render(
      <>
        <LabPane theme="dark" definition={definition} registry={registry} state="sample" />
        <LabPane theme="light" definition={definition} registry={registry} state="sample" />
      </>,
    );
    await settle();
    // both panes show the diagnostic; the page itself is still standing
    expect(screen.getAllByRole('alert')).toHaveLength(2);
    expect(screen.getAllByText(LAB_FAULT_MESSAGE).length).toBe(2);

    fault.throwing = false;
    // recovering the DARK pane leaves the light one in its diagnostic
    fireEvent.click(within(screen.getByTestId('pane-dark')).getByRole('button'));
    await settle();
    expect(within(screen.getByTestId('pane-dark')).queryByRole('alert')).toBeNull();
    expect(within(screen.getByTestId('pane-dark')).getByTestId(`acme-tank-${LAB_WIDGET_ID}`)).toBeTruthy();
    expect(within(screen.getByTestId('pane-light')).getByRole('alert')).toBeTruthy();
  });

  it('the page offers the error state, and leaving it recovers the widget', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    render(<Lab widgets={[acmeTankWidget]} />);
    fireEvent.change(screen.getByLabelText('State'), { target: { value: 'error' } });
    await settle();
    expect(screen.getAllByRole('alert').length).toBeGreaterThan(0);
    expect(screen.getByLabelText('State')).toBeTruthy();
    fireEvent.change(screen.getByLabelText('State'), { target: { value: 'sample' } });
    await settle();
    expect(screen.queryByRole('alert')).toBeNull();
    expect(screen.getAllByTestId(`acme-tank-${LAB_WIDGET_ID}`)).toHaveLength(2);
  });
});

// A widget may be a memo, forwardRef or lazy object, or a class: the registry accepts all of them
// and the host renders them as elements. The lab wraps the selected widget for its error state,
// and must render each form exactly as the host would, in every state.
describe('component forms', () => {
  function formWidget(id: string, component: ErasedWidgetDefinition['implementation']['component']): ErasedWidgetDefinition {
    return {
      descriptor: { ...contextProbeWidget.descriptor, id },
      implementation: { ...contextProbeWidget.implementation, component },
    } as ErasedWidgetDefinition;
  }

  const MemoProbe = memo(function MemoProbe() {
    return <span data-testid="form-probe">memo</span>;
  });

  class ClassProbe extends Component {
    render() {
      return <span data-testid="form-probe">class</span>;
    }
  }

  const forms: Array<[string, ErasedWidgetDefinition]> = [
    ['a memo component', formWidget('lab/memo-probe', MemoProbe as never)],
    ['a class component', formWidget('lab/class-probe', ClassProbe as never)],
  ];

  it.each(forms)('renders %s in both panes, and recovers it after the error state', async (_, widget) => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    render(<Lab widgets={[widget]} />);
    await settle();
    const expectRendered = () => {
      for (const pane of ['pane-dark', 'pane-light']) {
        expect(within(screen.getByTestId(pane)).queryByRole('alert')).toBeNull();
        expect(within(screen.getByTestId(pane)).getByTestId('form-probe')).toBeTruthy();
      }
    };
    expectRendered();

    fireEvent.change(screen.getByLabelText('State'), { target: { value: 'error' } });
    await settle();
    expect(screen.getAllByText(LAB_FAULT_MESSAGE)).toHaveLength(2);
    expect(screen.queryByTestId('form-probe')).toBeNull();

    fireEvent.change(screen.getByLabelText('State'), { target: { value: 'sample' } });
    await settle();
    expectRendered();
  });
});

describe('data states', () => {
  async function valueIn(state: string): Promise<string | undefined> {
    render(<Lab widgets={[acmeTankWidget]} />);
    fireEvent.change(screen.getByLabelText('State'), { target: { value: state } });
    await settle();
    return within(screen.getByTestId('pane-dark')).queryByTestId(`acme-tank-value-${LAB_WIDGET_ID}`)?.textContent ?? undefined;
  }

  it('sample data produces a reading, empty and loading produce none', async () => {
    expect(await valueIn('sample')).toMatch(/^[\d.]+%$/);
    cleanup();
    expect(await valueIn('empty')).toBe('no reading');
    cleanup();
    expect(await valueIn('loading')).toBe('no reading');
  });

  it('an unresolvable device is its own state, not an empty reading', async () => {
    expect(await valueIn('unavailable')).toBeUndefined();
  });
});

describe('registration', () => {
  const broken = defineWidget({
    descriptor: { ...contextProbeWidget.descriptor, id: 'NotNamespaced' as never },
    implementation: contextProbeWidget.implementation,
  });

  it('refuses a bad descriptor and a duplicate, reporting every issue', () => {
    const result = buildLabRegistry([{ ...broken } as ErasedWidgetDefinition, acmeTankWidget, acmeTankWidget]);
    expect(result.ok).toBe(false);
    if (result.ok) return;
    const text = JSON.stringify(result.issues);
    expect(text).toContain('NotNamespaced');
    expect(text).toContain('acme/tank-level');
  });

  it('renders nothing from a refused registry', () => {
    render(<Lab widgets={[broken as ErasedWidgetDefinition]} />);
    expect(screen.getByRole('alert').textContent).toContain('NotNamespaced');
    expect(document.querySelector('[data-widget]')).toBeNull();
  });
});

describe('one SDK', () => {
  it('resolves a single copy of the widget SDK for the lab and for the built-in widgets', () => {
    // Node's own lookup (nearest node_modules/@devicechain/widget-sdk walking up), which is what a
    // bundler does: the lab and the built-in widgets must land on the same installed copy.
    const installFrom = (dir: string, name: string): string => {
      for (let d = dir; ; d = path.dirname(d)) {
        const candidate = path.join(d, 'node_modules', name, 'package.json');
        if (existsSync(candidate)) return realpathSync(candidate);
        if (path.dirname(d) === d) throw new Error(`no ${name} found above ${dir}`);
      }
    };
    const labDir = path.dirname(fileURLToPath(import.meta.url));
    const widgetsDir = path.dirname(installFrom(labDir, '@devicechain/widgets'));
    expect(installFrom(labDir, '@devicechain/widget-sdk')).toBe(installFrom(widgetsDir, '@devicechain/widget-sdk'));
    // and no private copy hides under the app itself
    expect(existsSync(path.join(labDir, '..', 'node_modules/@devicechain/widget-sdk'))).toBe(false);
  });

  it('a widget sees the context the renderer provides (it is the same module instance)', async () => {
    const registry = registryOf([contextProbeWidget]);
    render(<LabPane theme="light" definition={buildLabDefinition(registry, PROBE_ID, { cols: 4, rows: 2 })} registry={registry} state="sample" />);
    await settle();
    expect(screen.getByTestId('probe-root').textContent).toBe('light');
  });
});
