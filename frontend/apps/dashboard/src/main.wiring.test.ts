// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// main.tsx is the only place the viewer turns schema negotiation on. Every negotiation test calls
// configureSchemaNegotiation directly, so a start-up that stopped calling it would leave a viewer
// built with VITE_SCHEMA_NEGOTIATION=on never negotiating, with every one of them still green. This
// runs the real main.tsx with the renderer and the app stubbed out, and checks the call is made,
// once, with the build's environment.

import { afterEach, describe, expect, it, vi } from 'vitest';

const { configure, render } = vi.hoisted(() => ({ configure: vi.fn(), render: vi.fn() }));

vi.mock('./schema-negotiation', () => ({ configureSchemaNegotiation: configure }));
vi.mock('react-dom/client', () => ({ createRoot: () => ({ render }) }));
vi.mock('./App', () => ({ default: () => null }));
vi.mock('./ErrorBoundary', () => ({ ErrorBoundary: () => null }));
vi.mock('./i18n/config', () => ({}));
vi.mock('./theme.css', () => ({}));
vi.mock('./sso', () => ({ SSO_COMPLETE_PATH: '/sso/complete', captureSsoReturn: vi.fn() }));

afterEach(() => {
  document.body.innerHTML = '';
});

describe('main.tsx', () => {
  it('configures schema negotiation once, from the build environment, before rendering', async () => {
    document.body.innerHTML = '<div id="root"></div>';
    await import('./main');
    expect(configure).toHaveBeenCalledTimes(1);
    expect(configure).toHaveBeenCalledWith(import.meta.env);
    expect(configure.mock.invocationCallOrder[0]).toBeLessThan(render.mock.invocationCallOrder[0]);
  });
});
