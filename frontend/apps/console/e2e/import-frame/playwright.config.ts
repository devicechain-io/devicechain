// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// `npm run test:import` builds the console and runs this (see vite.config.ts here).
// The file is not named .spec or .e2e: vitest and the layout gate would pick it up.
import { defineConfig, devices } from '@playwright/test';

const PORT = 5181;

export default defineConfig({
  testDir: '.',
  testMatch: '*.frame.ts',
  outputDir: '../../test-results/import-frame',
  forbidOnly: !!process.env.CI,
  retries: 0,
  workers: 2,
  reporter: [['list']],
  use: { ...devices['Desktop Chrome'], baseURL: `http://127.0.0.1:${PORT}` },
  webServer: {
    command: `node ../../../../node_modules/vite/bin/vite.js preview --config vite.config.ts --port ${PORT} --strictPort --host 127.0.0.1`,
    url: `http://127.0.0.1:${PORT}/building-import/frame.html`,
    timeout: 60_000,
  },
});
