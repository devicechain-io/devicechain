// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Size tokens: the type ramp and spacing steps a widget draws from instead of writing px
// literals, and the density scale they all multiply by.
//
//   --dc-scale                          the board's density scale (0.9 compact / 1 comfortable / 1.5 wall)
//   --dc-font-<xs|sm|md|lg|xl|display>  calc(<base px> * var(--dc-scale))
//   --dc-space-<1..4>                   calc(<base px> * var(--dc-scale))
//
// The `dc-` prefix is load-bearing: these are set on a board that lives inside someone else's
// page, and the bare names collide -- Tailwind v4 keeps font FAMILIES in `--font-*` (a host's
// `--font-display: "Inter"` is its documented example), so `var(--font-display, 28px)` in such
// a host resolves to a family name and the font size is thrown away.
//
// The renderer sets them on its root (tokenStyle), so every widget under it scales with the
// board's density; `fontVar('md')` is `var(--dc-font-md, 13px)`, which still renders the base
// size anywhere the tokens are not set (a host that mounts a bare WidgetFrame). Canvas widgets
// cannot read a CSS variable and take the numeric equivalent from useWidgetScale().px().
//
// Colour tokens are the ThemeVar set in ./theme; the severity hues are generated from the
// table in ./severity (WidgetTokenStyles below injects them), so no colour is typed twice.

import { DENSITY_SCALE, SPACE_TOKEN_PX, type CanvasDensity } from '@devicechain/dashboards';
import type { CSSProperties } from 'react';

import { operatorThemeCss } from './operator-theme';
import { severityTokenCss } from './severity';
import { strictCspEnabled } from './strict-csp';

export const FONT_TOKENS = {
  xs: 11,
  sm: 12,
  md: 13,
  lg: 16,
  xl: 20,
  display: 28,
} as const;
export type FontToken = keyof typeof FONT_TOKENS;

// The spacing steps a widget draws from, read from the dashboard format's table (which also has
// `space-0`, for a seamless board's gutter and a frameless widget's padding).
export const SPACE_TOKENS = {
  1: SPACE_TOKEN_PX['space-1'],
  2: SPACE_TOKEN_PX['space-2'],
  3: SPACE_TOKEN_PX['space-3'],
  4: SPACE_TOKEN_PX['space-4'],
} as const;
export type SpaceToken = keyof typeof SPACE_TOKENS;

// 'font-md' | 'space-3' -- the names useWidgetScale().px() accepts.
export type SizeToken = `font-${FontToken}` | `space-${SpaceToken}`;

export function densityScale(density: CanvasDensity | undefined): number {
  return DENSITY_SCALE[density ?? 'comfortable'];
}

export function fontVar(token: FontToken): string {
  return `var(--dc-font-${token}, ${FONT_TOKENS[token]}px)`;
}

export function spaceVar(token: SpaceToken): string {
  return `var(--dc-space-${token}, ${SPACE_TOKENS[token]}px)`;
}

// The numeric px of a size token at a scale, for a canvas that cannot read the variable.
export function tokenPx(token: SizeToken, scale = 1): number {
  const [kind, name] = token.split('-') as ['font' | 'space', string];
  const base = kind === 'font' ? FONT_TOKENS[name as FontToken] : SPACE_TOKENS[Number(name) as SpaceToken];
  return Math.round(base * scale * 100) / 100;
}

// The custom properties a board root sets for a density scale.
export function tokenStyle(scale: number): CSSProperties {
  const vars: Record<string, string> = { '--dc-scale': String(scale) };
  for (const [name, px] of Object.entries(FONT_TOKENS)) vars[`--dc-font-${name}`] = `calc(${px}px * var(--dc-scale))`;
  for (const [name, px] of Object.entries(SPACE_TOKENS)) vars[`--dc-space-${name}`] = `calc(${px}px * var(--dc-scale))`;
  return vars as CSSProperties;
}

// The severity hues as a stylesheet at ZERO specificity (`:where`), so a host that defines
// `--sev-<level>` itself (any ordinary `:root` / `.dark` rule) always wins and a host that
// does not still gets the colours. They sit on the document root, where useSeverityColors
// reads them -- nothing is scoped to a board element, so no WidgetThemeRoot registration is
// needed for them to resolve.
//
// 🔴 STRICT-CSP HOST MODE (configureStrictCsp). A page whose content-security policy has no
// `style-src 'unsafe-inline'` refuses a <style> element, so in that mode, where constructed
// stylesheets exist, the CSS is adopted by the document instead (CSSOM, which style-src does not
// govern) -- once per page, however many boards mount. Otherwise, and whenever adoption fails, it
// is the element, exactly as it always was.
const adoptedTokenCss = new Set<string>();

export function adoptTokenCss(css: string): boolean {
  if (adoptedTokenCss.has(css)) return true;
  if (typeof document === 'undefined' || !('adoptedStyleSheets' in document) || typeof CSSStyleSheet !== 'function') return false;
  try {
    const sheet = new CSSStyleSheet();
    sheet.replaceSync(css);
    document.adoptedStyleSheets = [...document.adoptedStyleSheets, sheet];
    adoptedTokenCss.add(css);
    return true;
  } catch {
    return false;
  }
}

export function WidgetTokenStyles() {
  const css = severityTokenCss({ hostWins: true });
  // Adopted DURING render, not in an effect: an effect runs after the first commit, by which time a
  // <style> element would already have been rendered (and refused). The adoption is idempotent
  // (once per distinct CSS per page), so a repeated or discarded render does no harm.
  if (strictCspEnabled() && adoptTokenCss(css)) return <></>;
  return <style data-dc-tokens="">{css}</style>;
}

// The operator palette's stylesheet (./operator-theme), injected the same way and at the same zero
// specificity: every rule is keyed on OPERATOR_THEME_CLASS, so it is inert until an element
// carries that class, and a host rule for the same class wins. The renderer mounts it only for a
// board drawn in the operator palette.
export function OperatorThemeStyles() {
  const css = operatorThemeCss({ hostWins: true });
  if (strictCspEnabled() && adoptTokenCss(css)) return <></>;
  return <style data-dc-operator-theme="">{css}</style>;
}
