// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { strictCspEnabled } from './strict-csp';
import { adoptTokenCss } from './tokens';

// Upper-left light, with a short contact shadow and a longer ambient shadow down-right.
// Dark surfaces separate by their edge and top light as well as by shadow.
const rules = `
:where([data-dc-depth]) {
  --dc-depth-flat: 1px 2px 3px rgb(26 40 59 / calc(.12 * var(--dc-depth-rest-strength))), 3px 7px 16px -8px rgb(26 40 59 / calc(.24 * var(--dc-depth-rest-strength)));
  --dc-depth-raised: 1px 3px 5px rgb(26 40 59 / calc(.15 * var(--dc-depth-rest-strength))), 5px 12px 24px -10px rgb(26 40 59 / calc(.27 * var(--dc-depth-rest-strength)));
  --dc-depth-floating: 2px 4px 8px rgb(26 40 59 / calc(.16 * var(--dc-depth-rest-strength))), 7px 17px 32px -12px rgb(26 40 59 / calc(.31 * var(--dc-depth-rest-strength)));
  --dc-depth-attention: 2px 5px 9px rgb(26 40 59 / .16), 8px 22px 44px -12px rgb(26 40 59 / .33);
  --dc-depth-light: rgb(255 255 255 / .85);
  --dc-depth-sheen: rgb(255 255 255 / .10);
  --dc-depth-ground: radial-gradient(ellipse at 0 0, rgb(255 255 255 / .46), transparent 68%),
    linear-gradient(145deg, rgb(63 87 119 / .08), rgb(63 87 119 / .15));
  --dc-depth-glass: 100%;
  --dc-depth-rest-strength: 1;
  --dc-depth-subtitle-opacity: 1;
  --dc-depth-stale-opacity: 1;
  background-color: hsl(var(--background));
  background-image: var(--dc-depth-ground);
}
:where(.dark [data-dc-depth], [data-dc-depth].dark, [data-theme="dark"] [data-dc-depth]) {
  --dc-depth-flat: 1px 2px 4px rgb(0 0 0 / calc(.44 * var(--dc-depth-rest-strength))), 3px 8px 18px -8px rgb(0 0 0 / calc(.57 * var(--dc-depth-rest-strength)));
  --dc-depth-raised: 1px 3px 6px rgb(0 0 0 / calc(.49 * var(--dc-depth-rest-strength))), 5px 14px 26px -10px rgb(0 0 0 / calc(.62 * var(--dc-depth-rest-strength)));
  --dc-depth-floating: 2px 5px 9px rgb(0 0 0 / calc(.52 * var(--dc-depth-rest-strength))), 7px 19px 35px -12px rgb(0 0 0 / calc(.67 * var(--dc-depth-rest-strength)));
  --dc-depth-attention: 2px 6px 12px rgb(0 0 0 / .56), 8px 24px 46px -12px rgb(0 0 0 / .74);
  --dc-depth-light: rgb(227 235 245 / .24);
  --dc-depth-sheen: rgb(227 235 245 / .046);
  --dc-depth-ground: radial-gradient(ellipse at 0 0, rgb(227 235 245 / .078), transparent 69%),
    linear-gradient(145deg, transparent, rgb(0 0 0 / .25));
}
:where([data-dc-depth="glass"]) { --dc-depth-glass: 97%; }
/* Change the ink strength once at the board, without giving every resting panel an opacity layer. */
:where([data-dc-depth]:has([data-dc-lift])) { --dc-depth-rest-strength: .67; }

:where([data-dc-resting]) {
  --dc-depth-resting: var(--dc-depth-flat);
  transition: transform 200ms cubic-bezier(.2,.72,.28,1);
}
:where([data-dc-resting="raised"]) { --dc-depth-resting: var(--dc-depth-raised); }
:where([data-dc-resting="floating"]) { --dc-depth-resting: var(--dc-depth-floating); }
:where([data-dc-resting])::before,
:where([data-dc-resting])::after {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  border-radius: inherit;
  z-index: 1;
}
:where([data-dc-resting])::before {
  box-shadow: inset 1px 1px 0 var(--dc-depth-light), var(--dc-depth-resting);
}
:where([data-dc-resting])::after {
  box-shadow: var(--dc-depth-attention);
  opacity: 0;
  transition: opacity 200ms ease;
}
:where([data-dc-accent="critical"]) { --dc-depth-accent: hsl(var(--sev-critical)); }
:where([data-dc-accent="major"]) { --dc-depth-accent: hsl(var(--sev-major)); }
:where([data-dc-lift]) { transform: translateY(-3px); }
:where([data-dc-lift])::after { opacity: 1; }
:where([data-dc-accent] > [data-dc-surface])::after {
  content: '';
  position: absolute;
  inset: 0;
  pointer-events: none;
  border-left: 2px solid var(--dc-depth-accent);
  border-radius: inherit;
}

:where([data-dc-resting] > [data-dc-surface]) {
  contain: paint;
  background-image: linear-gradient(145deg, var(--dc-depth-sheen), transparent 58%);
}
@supports (color: color-mix(in srgb, white, transparent)) {
  :where([data-dc-resting] > [data-dc-surface="card"]) {
    --dc-depth-fill: color-mix(in srgb, hsl(var(--card)) var(--dc-depth-glass), transparent);
  }
}
@media (prefers-reduced-motion: reduce) {
  :where([data-dc-resting]), :where([data-dc-resting])::before, :where([data-dc-resting])::after {
    transition: none;
  }
  :where([data-dc-lift]) { transform: none; }
}
`;

export default function DepthStyles() {
  if (strictCspEnabled() && adoptTokenCss(rules)) return null;
  return <style data-dc-depth-styles="">{rules}</style>;
}
