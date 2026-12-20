// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import react from '@vitejs/plugin-react';
import path from 'node:path';
import { defineConfig } from 'vite';

// WIDGET_LAB_ENTRY names the module that exports the widgets under test (see src/default-entry.ts
// for the contract). Unset, the lab opens on the bundled example widgets. The entry is a build-time
// import, exactly as an operator's extension list is: a widget is trusted code in the page.
const entry = process.env.WIDGET_LAB_ENTRY
  ? path.resolve(process.cwd(), process.env.WIDGET_LAB_ENTRY)
  : path.resolve(import.meta.dirname, 'src/default-entry.ts');

export default defineConfig(({ mode }) => ({
  build: mode === 'scene3d' ? { rolldownOptions: { input: 'scene.html' } } : {},
  base: './',
  plugins: [react()],
  resolve: { alias: { 'widget-lab:entry': entry } },
  server: { port: 5176 },
}));
