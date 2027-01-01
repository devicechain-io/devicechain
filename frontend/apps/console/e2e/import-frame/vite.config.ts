// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// The console built for production with one more page, index.html here, that calls the reader. The
// console's own config sends the reader's frame with the headers of its location in nginx.conf.
import path from 'node:path';
import { defineConfig, mergeConfig } from 'vite';
import base from '../../vite.config';

const app = path.resolve(import.meta.dirname, '../..');

export default defineConfig((env) => {
  const config = mergeConfig(base(env), {
    root: app,
    build: {
      outDir: path.join(import.meta.dirname, 'dist'),
      emptyOutDir: true,
      rolldownOptions: { input: [path.join(app, 'index.html'), path.join(import.meta.dirname, 'index.html')] },
    },
  });
  // The console puts all its first modules in one file. With two pages that file would start both of
  // them on each, so the bundler splits this build by itself.
  config.build.rolldownOptions.output = {};
  return config;
});
