// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// The console built for production with one more page, index.html here, that calls the reader. The
// preview server sends the reader's frame with the headers of its location in nginx.conf, read on
// every start, so a header dropped there fails the gate.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { defineConfig, mergeConfig, type Plugin } from 'vite';
import base from '../../vite.config';

const app = path.resolve(import.meta.dirname, '../..');
const location = /location = (\/building-import\/frame\.html)\s*\{([^}]+)\}/.exec(readFileSync(path.join(app, '../../deploy/nginx.conf'), 'utf8'));
if (!location) throw new Error('nginx.conf has no location for the building file reader');
const headers = [...location[2].matchAll(/add_header\s+(\S+)\s+"([^"]*)"(?:\s+always)?;/g)];

const frameHeaders: Plugin = {
  name: 'reader-frame-headers',
  configurePreviewServer(server) {
    server.middlewares.use((request, response, next) => {
      if (request.url === location[1]) for (const [, name, value] of headers) response.setHeader(name, value);
      next();
    });
  },
};

export default defineConfig((env) => mergeConfig(base(env), {
  root: app,
  build: {
    outDir: path.join(import.meta.dirname, 'dist'),
    emptyOutDir: true,
    rolldownOptions: { input: [path.join(app, 'index.html'), path.join(import.meta.dirname, 'index.html')] },
  },
  plugins: [frameHeaders],
}));
