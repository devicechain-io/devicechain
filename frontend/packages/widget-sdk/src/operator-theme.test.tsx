// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The operator palette: what its table promises (normal is grey, each severity its own readable
// hue, a visible focus outline) and that it is SCOPED -- it applies under its class and nowhere
// else, follows the enclosing light/dark choice, and reaches a chart and a DOM widget through the
// theme root they are given rather than through <html>.

import { THEME_COLOR_TOKENS, type ThemeColorToken } from '@devicechain/dashboards';
import { act, cleanup, render, screen } from '@testing-library/react';
import { afterEach, describe, expect, it } from 'vitest';

import { useChartTheme } from './chart/chart-theme';
import { WidgetThemeRootProvider } from './context';
import { OPERATOR_FOCUS, OPERATOR_FOCUS_VAR, OPERATOR_THEME_CLASS, OPERATOR_THEME_TOKENS, operatorThemeCss } from './operator-theme';
import { ALARM_LEVELS, useSeverityColors, type AlarmLevel } from './severity';
import { OperatorThemeStyles } from './tokens';

afterEach(() => {
  cleanup();
  document.head.replaceChildren();
  document.body.replaceChildren();
  document.documentElement.className = '';
});

type Side = 'light' | 'dark';
const SIDES: Side[] = ['light', 'dark'];
const SEVERITIES = ALARM_LEVELS.map((l) => `sev-${l}` as ThemeColorToken);
// The tokens allowed a hue: the severities, and `destructive` (which IS the critical hue).
const CHROMATIC = new Set<ThemeColorToken>([...SEVERITIES, 'destructive']);

function channels(value: string): { h: number; s: number; l: number } {
  const [h, s, l] = value.replace(/,/g, ' ').replace(/hsl\(|\)/g, '').trim().split(/\s+/).map((p) => parseFloat(p));
  return { h, s, l };
}

// WCAG relative luminance and contrast, from HSL channels.
function luminance(value: string): number {
  const { h, s, l } = channels(value);
  const sat = s / 100;
  const lig = l / 100;
  const c = (1 - Math.abs(2 * lig - 1)) * sat;
  const x = c * (1 - Math.abs(((h / 60) % 2) - 1));
  const m = lig - c / 2;
  const [r, g, b] =
    h < 60 ? [c, x, 0] : h < 120 ? [x, c, 0] : h < 180 ? [0, c, x] : h < 240 ? [0, x, c] : h < 300 ? [x, 0, c] : [c, 0, x];
  const lin = (v: number) => {
    const u = v + m;
    return u <= 0.03928 ? u / 12.92 : ((u + 0.055) / 1.055) ** 2.4;
  };
  return 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
}
function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((p, q) => q - p);
  return (hi + 0.05) / (lo + 0.05);
}
const hueGap = (a: number, b: number) => {
  const d = Math.abs(a - b) % 360;
  return Math.min(d, 360 - d);
};

describe('the operator palette table', () => {
  it('defines every colour token a widget or a board may name, on both grounds', () => {
    expect(Object.keys(OPERATOR_THEME_TOKENS).sort()).toEqual([...THEME_COLOR_TOKENS].sort());
  });

  it.each(SIDES)('draws everything in its normal state in greys (%s)', (side) => {
    for (const token of THEME_COLOR_TOKENS) {
      if (CHROMATIC.has(token)) continue;
      expect(channels(OPERATOR_THEME_TOKENS[token][side]).s, `${token} is a grey`).toBe(0);
    }
    expect(channels(OPERATOR_FOCUS[side]).s, 'the focus outline is not a severity hue').toBe(0);
  });

  it.each(SIDES)('keeps colour for the severities, each a hue of its own (%s)', (side) => {
    const hues = SEVERITIES.map((t) => channels(OPERATOR_THEME_TOKENS[t][side]));
    for (const c of hues) expect(c.s, 'a severity is coloured').toBeGreaterThanOrEqual(60);
    for (let i = 0; i < hues.length; i++) {
      for (let j = i + 1; j < hues.length; j++) {
        expect(hueGap(hues[i].h, hues[j].h), `${SEVERITIES[i]} vs ${SEVERITIES[j]}`).toBeGreaterThanOrEqual(20);
      }
    }
  });

  it.each(SIDES)('keeps every label and severity readable against the card (%s)', (side) => {
    const card = OPERATOR_THEME_TOKENS.card[side];
    for (const token of ['foreground', 'card-foreground', 'muted-foreground', ...SEVERITIES] as ThemeColorToken[]) {
      expect(contrast(OPERATOR_THEME_TOKENS[token][side], card), `${token} as text`).toBeGreaterThanOrEqual(4.5);
    }
    for (const token of ['chart-1', 'chart-2', 'chart-3', 'chart-4', 'chart-5'] as ThemeColorToken[]) {
      expect(contrast(OPERATOR_THEME_TOKENS[token][side], card), `${token} as a line`).toBeGreaterThanOrEqual(3);
    }
    const series = (['chart-1', 'chart-2', 'chart-3', 'chart-4', 'chart-5'] as ThemeColorToken[]).map((t) => OPERATOR_THEME_TOKENS[t][side]);
    expect(new Set(series).size, 'five distinct series greys').toBe(5);
    expect(contrast(OPERATOR_FOCUS[side], card), 'the focus outline').toBeGreaterThanOrEqual(3);
  });
});

describe('the operator palette stylesheet', () => {
  it('is keyed on its class and never on the document root', () => {
    for (const hostWins of [false, true]) {
      const css = operatorThemeCss({ hostWins });
      expect(css).not.toMatch(/:root|(^|[\s,(])html[\s,{)]/);
      const selectors = css.match(/^[^\s{][^{]*(?=\{)/gm) ?? [];
      expect(selectors.length).toBe(3);
      for (const s of selectors) expect(s).toContain(`.${OPERATOR_THEME_CLASS}`);
    }
  });

  it('takes the dark column under an enclosing .dark, and draws a visible focus outline', () => {
    const css = operatorThemeCss();
    expect(css).toContain(`.dark .${OPERATOR_THEME_CLASS}, .${OPERATOR_THEME_CLASS}.dark {`);
    expect(css).toContain(`.${OPERATOR_THEME_CLASS} :focus-visible {`);
    expect(css).toContain(`outline: 3px solid hsl(var(${OPERATOR_FOCUS_VAR}));`);
  });

  it('is injected at zero specificity, so a host rule for the class wins', () => {
    const { container } = render(<OperatorThemeStyles />);
    const css = container.querySelector('style[data-dc-operator-theme]')!.textContent!;
    expect(css).toBe(operatorThemeCss({ hostWins: true }));
    expect(css).toContain(`:where(.${OPERATOR_THEME_CLASS}) {`);
  });
});

// The colours a widget resolves at its theme root.
function Probe({ id }: { id: string }) {
  const chart = useChartTheme();
  const sev = useSeverityColors();
  return (
    <span data-testid={id} data-fg={chart.foreground} data-series={chart.series[0]} data-sev={JSON.stringify(sev)} />
  );
}

const hsl = (channelsValue: string) => `hsl(${channelsValue})`;
const commaHsl = (channelsValue: string) => {
  const { h, s, l } = channels(channelsValue);
  return `hsl(${h}, ${s}%, ${l}%)`;
};

function mountScoped(dark: boolean) {
  const style = document.createElement('style');
  style.textContent = operatorThemeCss();
  document.head.appendChild(style);
  const page = document.createElement('div');
  if (dark) page.className = 'dark';
  const operator = document.createElement('div');
  operator.className = OPERATOR_THEME_CLASS;
  const standard = document.createElement('div');
  page.append(operator, standard);
  document.body.appendChild(page);
  return { page, operator, standard };
}

describe('the operator palette in scope', () => {
  it.each(SIDES)('reaches charts and severity colours through the theme root, and only there (%s)', (side) => {
    const { operator, standard } = mountScoped(side === 'dark');
    render(
      <>
        <WidgetThemeRootProvider root={operator}><Probe id="op" /></WidgetThemeRootProvider>
        <WidgetThemeRootProvider root={standard}><Probe id="std" /></WidgetThemeRootProvider>
      </>,
    );
    const op = screen.getByTestId('op');
    expect(op.dataset.fg).toBe(hsl(OPERATOR_THEME_TOKENS.foreground[side]));
    expect(op.dataset.series).toBe(hsl(OPERATOR_THEME_TOKENS['chart-1'][side]));
    const sev = JSON.parse(op.dataset.sev!) as Record<AlarmLevel, string>;
    for (const level of ALARM_LEVELS) expect(sev[level], level).toBe(commaHsl(OPERATOR_THEME_TOKENS[`sev-${level}`][side]));
    expect(new Set(Object.values(sev)).size, 'four severities, four colours').toBe(4);

    // The sibling outside the class keeps the standard colours: the palette is not global.
    const std = screen.getByTestId('std');
    expect(std.dataset.fg).not.toBe(op.dataset.fg);
    expect(JSON.parse(std.dataset.sev!).critical).not.toBe(sev.critical);
    expect(getComputedStyle(document.documentElement).getPropertyValue('--foreground').trim()).toBe('');
  });

  it('follows the enclosing light/dark switch live, for a scoped DOM widget as for a chart', async () => {
    const { page, operator } = mountScoped(false);
    render(<WidgetThemeRootProvider root={operator}><Probe id="op" /></WidgetThemeRootProvider>);
    const read = () => JSON.parse(screen.getByTestId('op').dataset.sev!) as Record<AlarmLevel, string>;
    expect(read().critical).toBe(commaHsl(OPERATOR_THEME_TOKENS['sev-critical'].light));
    await act(async () => { page.className = 'dark'; });
    expect(read().critical).toBe(commaHsl(OPERATOR_THEME_TOKENS['sev-critical'].dark));
    expect(screen.getByTestId('op').dataset.fg).toBe(hsl(OPERATOR_THEME_TOKENS.foreground.dark));
  });
});
