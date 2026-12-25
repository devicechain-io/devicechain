// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The console's MapLibre runtime, and the single source of the worker URL for this app.
//
// @devicechain/widgets is published to npm and its main entry writes no bundler dialect —
// that is what lets a webpack or Next consumer build it. This app is built with Vite, so it
// takes the ready-made runtime from the package's one Vite-only entry rather than writing
// the dialect itself.
//
// Standalone console maps use this same runtime so the map worker is emitted once.

import { viteMapRuntime } from '@devicechain/widgets/vite';

/**
 * Installed once by TenantProvider for dashboard maps and used by the standalone loader.
 */
export const MAP_RUNTIME = viteMapRuntime;

let mapLibrePromise: Promise<typeof import('maplibre-gl')> | undefined;

/** Load the renderer and its CSS only when a standalone map mounts. */
export function loadMapLibre() {
  mapLibrePromise ??= Promise.all([
    import('maplibre-gl'),
    MAP_RUNTIME.loadStyles?.(),
  ]).then(([mod]) => {
    mod.setWorkerUrl(MAP_RUNTIME.workerUrl);
    return mod;
  });
  return mapLibrePromise;
}
