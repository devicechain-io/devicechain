// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The operator palette on a board: the renderer scopes it to the board element and makes that
// element the widgets' theme root, and representative widgets drawn in it keep the ISA-101
// promise -- healthy, empty and "no status yet" in greys, warning, alarm and offline each in its
// own severity colour.

import {
  DashboardHub,
  type AggregateResult,
  type AggregateStreamState,
  type DashboardDefinition,
  type FleetMember,
  type FleetState,
  type MemberPresence,
  type WidgetInstance,
} from '@devicechain/dashboards';
import {
  createWidgetRegistry,
  defineWidget,
  OPERATOR_THEME_CLASS,
  OPERATOR_THEME_TOKENS,
  useSeverityColors,
  useWidgetThemeRoot,
  WidgetThemeRootProvider,
  operatorThemeCss,
} from '@devicechain/widget-sdk';
import { act, cleanup, render } from '@testing-library/react';
import { useState, type ReactNode } from 'react';
import { afterEach, beforeAll, describe, expect, it, vi } from 'vitest';

vi.mock('@devicechain/client', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@devicechain/client')>();
  return { ...actual, subscribe: () => () => {}, gql: async () => ({ alarms: { results: [], pagination: { totalRecords: 0 } } }) };
});

import { builtinWidgetDefinitions } from './builtin-registry';
import { DashboardRenderer } from './dashboard-renderer';
import { DeviceStatus } from './widgets/device-status';
import { StatCard } from './widgets/stat-card';

beforeAll(() => {
  document.documentElement.lang = 'en';
});
afterEach(() => {
  cleanup();
  document.head.replaceChildren();
  document.body.replaceChildren();
  document.documentElement.className = '';
});

type Side = 'light' | 'dark';

function channels(value: string): { h: number; s: number; l: number } {
  const [h, s, l] = value.replace(/,/g, ' ').replace(/hsl\(|\)/g, '').trim().split(/\s+/).map((p) => parseFloat(p));
  return { h, s, l };
}

type Rgb = [number, number, number];

// HSL channels as 0-255 sRGB, rounded the way a browser serializes them.
function rgbOf(value: string): Rgb {
  const { h, s, l } = channels(value);
  const sat = s / 100;
  const lig = l / 100;
  const f = (n: number) => {
    const k = (n + h / 30) % 12;
    return Math.round(255 * (lig - sat * Math.min(lig, 1 - lig) * Math.max(-1, Math.min(k - 3, 9 - k, 1))));
  };
  return [f(0), f(8), f(4)];
}

// The colour an inline `color` resolves to at `scope`: a token reference read off the scope's
// computed style, a concrete hsl(), or the rgb() the DOM serialized it to.
function resolved(color: string | undefined, scope: Element): Rgb {
  expect(color, 'the element has a colour').toBeTruthy();
  const ref = /^hsl\(var\(--([a-z0-9-]+)\)\)$/.exec(color!);
  if (ref) {
    const value = getComputedStyle(scope).getPropertyValue(`--${ref[1]}`).trim();
    expect(value, `--${ref[1]} is defined in scope`).not.toBe('');
    return rgbOf(value);
  }
  const rgb = /^rgba?\((\d+),\s*(\d+),\s*(\d+)/.exec(color!);
  if (rgb) return [Number(rgb[1]), Number(rgb[2]), Number(rgb[3])];
  return rgbOf(color!);
}

const same = (a: Rgb, b: Rgb) => a.every((v, i) => Math.abs(v - b[i]) <= 1);
const grey = (c: Rgb) => c[0] === c[1] && c[1] === c[2];

// ---- the renderer ----------------------------------------------------------------------

// A widget that reports the theme root and the severity colours it is handed.
const probeWidget = defineWidget({
  descriptor: {
    id: 'test/theme-probe',
    version: '1.0.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: 'Theme probe' },
    channel: 'none',
    datasource: { mode: 'none' },
    binding: {},
    options: {},
    defaults: {},
    interactions: {},
  },
  implementation: {
    kind: 'trusted-react',
    component: () => {
      const root = useWidgetThemeRoot();
      const sev = useSeverityColors();
      return <span data-probe="" data-root-palette={root?.getAttribute('data-palette') ?? 'none'} data-critical={sev.critical} />;
    },
  },
});
const registry = createWidgetRegistry([...builtinWidgetDefinitions, probeWidget]);

const probe = { id: 'p', type: 'test/theme-probe', layout: { base: { mode: 'grid', col: 0, row: 0, cols: 2, rows: 2 } }, options: {} } as unknown as WidgetInstance;

const board = (palette?: 'standard' | 'operator'): DashboardDefinition => ({
  schemaVersion: 2,
  title: 'Palette',
  canvas: { grid: { columns: 12, minCellSize: 56, gutter: 8, padding: 0 }, sizing: 'fill', breakpoints: { base: 0 }, ...(palette ? { palette } : {}) },
  widgets: [probe],
});

const resolver = { devicesForAnchor: async () => [], deviceExists: async () => true };
const flush = () => act(async () => { await new Promise((r) => setTimeout(r, 0)); });

async function mount(nodes: (hub: DashboardHub) => ReactNode) {
  const hub = new DashboardHub({ resolver });
  const view = render(<>{nodes(hub)}</>);
  await flush();
  hub.disposeAll();
  return view;
}

const commaHsl = (value: string) => {
  const { h, s, l } = channels(value);
  return `hsl(${h}, ${s}%, ${l}%)`;
};

describe('the renderer palette', () => {
  it('is standard by default: no class, no operator stylesheet, the host theme root', async () => {
    const { container } = await mount((hub) => <DashboardRenderer definition={board()} hub={hub} registry={registry} seedHistory={false} bindings={{}} />);
    const el = container.firstElementChild as HTMLElement;
    expect(el.getAttribute('data-palette')).toBe('standard');
    expect(el.classList.contains(OPERATOR_THEME_CLASS)).toBe(false);
    expect(el.querySelector('style[data-dc-operator-theme]')).toBeNull();
    expect(el.querySelector('[data-probe]')!.getAttribute('data-root-palette')).toBe('none');
  });

  it('scopes the authored operator palette to the board element and makes it the theme root', async () => {
    const { container } = await mount((hub) => <DashboardRenderer definition={board('operator')} hub={hub} registry={registry} seedHistory={false} bindings={{}} />);
    const el = container.firstElementChild as HTMLElement;
    expect(el.getAttribute('data-palette')).toBe('operator');
    expect(el.classList.contains(OPERATOR_THEME_CLASS)).toBe(true);
    expect(el.querySelector('style[data-dc-operator-theme]')!.textContent).toBe(operatorThemeCss({ hostWins: true }));
    expect(el.style.backgroundColor).toBe('hsl(var(--background))');
    const p = el.querySelector('[data-probe]')!;
    expect(p.getAttribute('data-root-palette'), 'the widget reads colours at the board').toBe('operator');
    expect(p.getAttribute('data-critical')).toBe(commaHsl(OPERATOR_THEME_TOKENS['sev-critical'].light));
    expect(document.documentElement.classList.contains(OPERATOR_THEME_CLASS)).toBe(false);
  });

  it('wins over a host theme root and leaves a standard board beside it alone', async () => {
    const host = document.createElement('div');
    document.body.appendChild(host);
    const { container } = await mount((hub) => (
      <>
        <DashboardRenderer definition={board()} hub={hub} registry={registry} seedHistory={false} bindings={{}} palette="operator" themeRoot={host} />
        <DashboardRenderer definition={board()} hub={hub} registry={registry} seedHistory={false} bindings={{}} themeRoot={host} />
      </>
    ));
    const [op, std] = Array.from(container.children).filter((c) => c.hasAttribute('data-palette')) as HTMLElement[];
    expect(op.getAttribute('data-palette')).toBe('operator');
    expect(op.querySelector('[data-probe]')!.getAttribute('data-root-palette')).toBe('operator');
    expect(std.getAttribute('data-palette')).toBe('standard');
    expect(std.classList.contains(OPERATOR_THEME_CLASS)).toBe(false);
    expect(std.querySelector('[data-probe]')!.getAttribute('data-root-palette')).toBe('none');
    expect(std.querySelector('[data-probe]')!.getAttribute('data-critical')).not.toBe(
      op.querySelector('[data-probe]')!.getAttribute('data-critical'),
    );
  });

  it('lets a viewer choose standard over an authored operator board', async () => {
    const { container } = await mount((hub) => (
      <DashboardRenderer definition={board('operator')} hub={hub} registry={registry} seedHistory={false} bindings={{}} palette="standard" />
    ));
    const el = container.firstElementChild as HTMLElement;
    expect(el.getAttribute('data-palette')).toBe('standard');
    expect(el.classList.contains(OPERATOR_THEME_CLASS)).toBe(false);
  });

  it('takes the dark column under an enclosing .dark', async () => {
    const { container } = await mount((hub) => (
      <div className="dark">
        <DashboardRenderer definition={board('operator')} hub={hub} registry={registry} seedHistory={false} bindings={{}} />
      </div>
    ));
    expect(container.querySelector('[data-probe]')!.getAttribute('data-critical')).toBe(commaHsl(OPERATOR_THEME_TOKENS['sev-critical'].dark));
  });
});

// ---- representative widgets ---------------------------------------------------------------

// A scope as the renderer builds it: the class, the stylesheet, the element as theme root.
function OperatorScope({ dark, children }: { dark: boolean; children: ReactNode }) {
  const [el, setEl] = useState<HTMLDivElement | null>(null);
  return (
    <div className={dark ? 'dark' : undefined}>
      <style>{operatorThemeCss({ hostWins: true })}</style>
      <div ref={setEl} data-scope="" className={OPERATOR_THEME_CLASS}>
        {el && <WidgetThemeRootProvider root={el}>{children}</WidgetThemeRootProvider>}
      </div>
    </div>
  );
}

const statWidget = (options: Record<string, unknown>) =>
  ({
    id: 's',
    type: 'stat-card',
    layout: { base: { mode: 'grid', col: 0, row: 0, cols: 3, rows: 3 } },
    datasource: { kind: 'device', deviceToken: 'd', measurements: ['temperature'] },
    options,
  }) as unknown as WidgetInstance;

const aggregates = (avg: number): AggregateStreamState => ({
  aggregates: {
    status: 'ready',
    startTime: '2026-10-14T11:00:00Z',
    endTime: '2026-10-14T12:00:00Z',
    spanSeconds: 3600,
    byName: { temperature: { count: 1, min: avg, max: avg, sum: avg, avg } },
  } as AggregateResult,
  latest: {},
  error: null,
});
const loading: AggregateStreamState = { aggregates: { status: 'loading' } as AggregateResult, latest: {}, error: null };

const BANDS = [
  { value: 0, level: 'normal' },
  { value: 28, level: 'warning' },
  { value: 32, level: 'critical' },
];

const presence = (active: boolean): MemberPresence => ({
  status: 'ready',
  active,
  lastActivityTime: new Date(Date.now() - 60_000).toISOString(),
  inactivityTimeout: 600,
});
const fleetOf = (p: MemberPresence): FleetState => ({
  status: 'ready',
  members: [{ token: 'd-1', name: 'd-1', latest: {}, seed: 'ready', observed: [], presence: p } as unknown as FleetMember],
  total: 1,
  truncated: false,
});
const statusWidget = {
  id: 'ds',
  type: 'device-status',
  layout: { base: { mode: 'grid', col: 0, row: 0, cols: 4, rows: 4 } },
  datasource: { kind: 'device', deviceToken: 'd-1', measurements: [] },
  options: {},
} as unknown as WidgetInstance;

// Each case: the widget, and the element whose colour is its signal.
const CASES: Record<string, { node: () => ReactNode; selector: string }> = {
  healthy: { node: () => <StatCard widget={statWidget({ thresholds: BANDS })} data={aggregates(20)} />, selector: '[data-level-readout]' },
  warning: { node: () => <StatCard widget={statWidget({ thresholds: BANDS })} data={aggregates(30)} />, selector: '[data-level-readout]' },
  alarm: { node: () => <StatCard widget={statWidget({ thresholds: BANDS })} data={aggregates(40)} />, selector: '[data-level-readout]' },
  online: { node: () => <DeviceStatus widget={statusWidget} data={{ latest: {}, samples: [], error: null, members: fleetOf(presence(true)) }} />, selector: '[data-level-readout]' },
  offline: { node: () => <DeviceStatus widget={statusWidget} data={{ latest: {}, samples: [], error: null, members: fleetOf(presence(false)) }} />, selector: '[data-level-readout]' },
  empty: { node: () => <StatCard widget={statWidget({ thresholds: BANDS })} data={loading} />, selector: '[data-level-empty], [data-empty-state]' },
};

function colourOf(name: keyof typeof CASES, dark: boolean) {
  const { container } = render(<OperatorScope dark={dark}>{CASES[name].node()}</OperatorScope>);
  const scope = container.querySelector('[data-scope]')!;
  const el = container.querySelector<HTMLElement>(CASES[name].selector);
  expect(el, `${name}: ${CASES[name].selector} is drawn`).not.toBeNull();
  // The colour the text inherits: the nearest element that sets one.
  let inked: HTMLElement | null = el;
  while (inked && !inked.style.color) inked = inked.parentElement;
  const c = resolved(inked?.style.color, scope);
  cleanup();
  return c;
}

describe.each(['light', 'dark'] as Side[])('representative widgets in the operator palette (%s)', (side) => {
  const dark = side === 'dark';
  const token = (t: keyof typeof OPERATOR_THEME_TOKENS) => rgbOf(OPERATOR_THEME_TOKENS[t][side]);

  it('draws a healthy value, an online device and an empty widget in greys', () => {
    for (const name of ['healthy', 'online', 'empty'] as const) {
      const c = colourOf(name, dark);
      expect(grey(c), `${name} is achromatic: ${c.join(',')}`).toBe(true);
    }
  });

  it('draws warning, alarm and offline each in its own severity colour', () => {
    const warning = colourOf('warning', dark);
    const alarm = colourOf('alarm', dark);
    const offline = colourOf('offline', dark);
    expect(same(warning, token('sev-warning')), `warning ${JSON.stringify(warning)}`).toBe(true);
    expect(same(alarm, token('sev-critical')), `alarm ${JSON.stringify(alarm)}`).toBe(true);
    expect(same(offline, token('sev-major')), `offline ${JSON.stringify(offline)}`).toBe(true);
    for (const c of [warning, alarm, offline]) expect(grey(c)).toBe(false);
    const distinct = new Set([warning, alarm, offline].map((c) => c.join(',')));
    expect(distinct.size, 'three abnormal states, three colours').toBe(3);
  });
});
