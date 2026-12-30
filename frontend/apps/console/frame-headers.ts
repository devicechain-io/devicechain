// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

/// <reference types="node" />

// The building file reader's page is safe only under its headers. The development and preview
// servers send the ones its nginx location has, read from nginx.conf, so they cannot drift.
import { readFileSync } from 'node:fs';
import path from 'node:path';
import type { Connect, Plugin } from 'vite';

const PAGE = '/building-import/frame.html';

/** The path as nginx matches a location: without the query, decoded, with repeated slashes as one. */
function pathOf(url: string): string {
  try {
    return path.posix.normalize(decodeURIComponent(url.split('?')[0]));
  } catch {
    return url;
  }
}

function withHeaders(): Connect.NextHandleFunction {
  const nginx = readFileSync(path.resolve(import.meta.dirname, '../../deploy/nginx.conf'), 'utf8');
  const location = /location = \/building-import\/frame\.html\s*\{([^}]+)\}/.exec(nginx);
  if (!location) throw new Error('nginx.conf has no location for the building file reader');
  const headers = [...location[1].matchAll(/add_header\s+(\S+)\s+"([^"]*)"(?:\s+always)?;/g)];
  return (request, response, next) => {
    if (pathOf(request.url ?? '') === PAGE) for (const [, name, value] of headers) response.setHeader(name, value);
    next();
  };
}

// nginx.conf is read only when a server starts: a build does not need it.
export const readerFrameHeaders: Plugin = {
  name: 'reader-frame-headers',
  configureServer(server) {
    server.middlewares.use(withHeaders());
  },
  configurePreviewServer(server) {
    server.middlewares.use(withHeaders());
  },
};
