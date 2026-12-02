// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The operator palette: a high-performance operator theme following ISA-101 principles, as a set
// of values for the SAME tokens every widget already reads (./theme). Nothing in a widget knows it
// exists; a board drawn in it simply resolves different values for `--card`, `--chart-1`,
// `--sev-critical` and the rest.
//
//   - NORMAL IS GREY. The grounds, the text, the borders, the primary accent and the chart series
//     are all achromatic (saturation 0), so a healthy board is a calm field of greys and nothing
//     on it competes for the eye.
//   - COLOUR MEANS ABNORMAL, AND ONLY THAT. The four alarm severities are the only chromatic
//     tokens (plus `destructive`, which is the critical hue): red, orange, amber and blue, far
//     enough apart in hue that each stays distinguishable from the others, and dark enough on the
//     light ground (light enough on the dark one) to read as text. `normal` still has no colour
//     (./severity).
//   - FOCUS IS VISIBLE. A thick achromatic outline (black on light, white on dark) on whatever
//     has keyboard focus, so focus is never mistaken for an alarm and never lost on the grey.
//
// 🔑 SCOPED, NOT GLOBAL. Every rule is keyed on OPERATOR_THEME_CLASS, never `:root`: the renderer
// puts the class on its board element, so the palette applies to that board and nothing around it
// (another board on the same page, the host's own chrome). Light or dark follows the ENCLOSING
// choice: under a `.dark` ancestor (the host convention every token block here uses) the dark
// column applies, otherwise the light one. The board element is then the widgets' theme root, so a
// chart (which must resolve concrete colours) reads them there rather than off <html>.

import type { ThemeColorToken } from '@devicechain/dashboards';

// The class that switches an element, and everything inside it, to the operator palette.
export const OPERATOR_THEME_CLASS = 'dc-theme-operator';

// The custom property holding the focus-outline colour, as HSL channels like every other token.
export const OPERATOR_FOCUS_VAR = '--dc-focus';

// HSL channels ("h s% l%"), the form every host token uses: light ground, dark ground.
export const OPERATOR_THEME_TOKENS: Readonly<Record<ThemeColorToken, { light: string; dark: string }>> = {
  background: { light: '0 0% 84%', dark: '0 0% 12%' },
  foreground: { light: '0 0% 9%', dark: '0 0% 92%' },
  card: { light: '0 0% 91%', dark: '0 0% 18%' },
  'card-foreground': { light: '0 0% 9%', dark: '0 0% 92%' },
  muted: { light: '0 0% 80%', dark: '0 0% 24%' },
  'muted-foreground': { light: '0 0% 30%', dark: '0 0% 70%' },
  primary: { light: '0 0% 22%', dark: '0 0% 82%' },
  'primary-foreground': { light: '0 0% 98%', dark: '0 0% 8%' },
  border: { light: '0 0% 62%', dark: '0 0% 36%' },
  destructive: { light: '0 85% 38%', dark: '0 90% 70%' },
  // The series ramp: distinct greys, each at least 3:1 against the card so a line stays visible.
  'chart-1': { light: '0 0% 10%', dark: '0 0% 92%' },
  'chart-2': { light: '0 0% 22%', dark: '0 0% 80%' },
  'chart-3': { light: '0 0% 32%', dark: '0 0% 68%' },
  'chart-4': { light: '0 0% 42%', dark: '0 0% 58%' },
  'chart-5': { light: '0 0% 50%', dark: '0 0% 50%' },
  // The only hues on the board: one per severity, at least 20 degrees apart, each at least 4.5:1
  // against the card so a coloured value still reads as text.
  'sev-critical': { light: '0 85% 38%', dark: '0 90% 70%' },
  'sev-major': { light: '24 100% 33%', dark: '24 100% 58%' },
  'sev-minor': { light: '45 100% 25%', dark: '48 100% 52%' },
  'sev-warning': { light: '208 90% 36%', dark: '204 90% 64%' },
};

// The focus outline: the strongest achromatic contrast with each ground.
export const OPERATOR_FOCUS: Readonly<{ light: string; dark: string }> = { light: '0 0% 0%', dark: '0 0% 100%' };

// The command-delivery statuses the command widgets draw, which in the standard palette keep fixed
// colours of their own (a green "Successful", a violet "Cancelled"). In the operator palette a
// status that is normal or in progress is grey, and only a status that needs attention takes a
// severity hue: a failure the critical one, a command waiting on an absent device the minor or
// warning one. Each is a `--dc-command-<status>` custom property a command widget reads with its
// standard colour as the fallback, so outside the palette nothing changes.
export const OPERATOR_COMMAND_INK: Readonly<Record<string, string>> = {
  successful: 'hsl(var(--foreground))',
  queued: 'hsl(var(--muted-foreground))',
  sent: 'hsl(var(--muted-foreground))',
  expired: 'hsl(var(--muted-foreground))',
  cancelled: 'hsl(var(--muted-foreground))',
  unknown: 'hsl(var(--muted-foreground))',
  failed: 'hsl(var(--sev-critical))',
  timeout: 'hsl(var(--sev-critical))',
  held: 'hsl(var(--sev-minor))',
  parked: 'hsl(var(--sev-warning))',
};

// operatorThemeCss is the palette as a stylesheet: the light block on the class, the dark block on
// the class under (or on) a `.dark` element, and the focus outline. `hostWins` wraps the selectors
// in `:where()` (zero specificity), so a host that tunes one operator token with an ordinary rule
// of its own (`.dc-theme-operator { --border: ... }`) wins over this one.
export function operatorThemeCss(options: { hostWins?: boolean } = {}): string {
  const wrap = (selector: string) => (options.hostWins ? `:where(${selector})` : selector);
  const cls = `.${OPERATOR_THEME_CLASS}`;
  const block = (selector: string, side: 'light' | 'dark') =>
    [
      `${wrap(selector)} {`,
      ...(Object.keys(OPERATOR_THEME_TOKENS) as ThemeColorToken[]).map((t) => `  --${t}: ${OPERATOR_THEME_TOKENS[t][side]};`),
      `  ${OPERATOR_FOCUS_VAR}: ${OPERATOR_FOCUS[side]};`,
      // Token references, resolved against whichever column applies: declared once is enough.
      ...(side === 'light' ? Object.entries(OPERATOR_COMMAND_INK).map(([s, v]) => `  --dc-command-${s}: ${v};`) : []),
      `  color-scheme: ${side};`,
      '}',
    ].join('\n');
  const focus = [
    `${wrap(`${cls} :focus-visible`)} {`,
    `  outline: 3px solid hsl(var(${OPERATOR_FOCUS_VAR}));`,
    '  outline-offset: 2px;',
    '}',
  ].join('\n');
  return `${block(cls, 'light')}\n${block(`.dark ${cls}, ${cls}.dark`, 'dark')}\n${focus}\n`;
}
