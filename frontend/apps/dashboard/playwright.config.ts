// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The share viewer gate (e2e/share.e2e.ts): the BUILT /dash/share.html, served by e2e/serve.mjs
// with the response headers of its location in frontend/deploy/nginx.conf, driven in Chromium.
// `npm run test:share` builds the packages and the app first.

import { defineConfig, devices } from '@playwright/test';

const PORT = 5179;
const BASE_URL = `http://127.0.0.1:${PORT}`;

export default defineConfig({
  testDir: './e2e',
  testMatch: '*.e2e.ts',
  outputDir: './test-results',
  forbidOnly: !!process.env.CI,
  retries: 0,
  reporter: [['list']],
  use: {
    ...devices['Desktop Chrome'],
    baseURL: BASE_URL,
    timezoneId: 'UTC',
    locale: 'en-US',
  },
  webServer: {
    command: `node e2e/serve.mjs ${PORT}`,
    url: `${BASE_URL}/e2e/framer.html`,
    reuseExistingServer: !process.env.CI,
    timeout: 30_000,
  },
});
