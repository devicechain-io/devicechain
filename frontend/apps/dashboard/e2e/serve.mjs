// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The share viewer's e2e server: the BUILT app (dist/) under /dash/, with /dash/share.html sent
// with the headers of `location = /dash/share.html` in frontend/deploy/nginx.conf, read from that
// file on every start. So the e2e runs the page the image ships, under the policy the image sends:
// a header dropped from nginx.conf fails the e2e, not just a text check. The share API is not
// served here; each test answers it with page.route.
//
// Two extra pages exist only for the framing test: /e2e/framer.html frames the share page and,
// as its negative control, the same page served WITHOUT the nginx headers.
//
//   node e2e/serve.mjs <port>

import { existsSync, readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import path from 'node:path';

const APP = path.resolve(import.meta.dirname, '..');
const DIST = path.join(APP, 'dist');
const NGINX = path.resolve(APP, '../../deploy/nginx.conf');
const port = Number(process.argv[2]);

if (!existsSync(path.join(DIST, 'share.html'))) {
  throw new Error('dist/share.html is missing: run `npm run test:share`, which builds first');
}

const block = readFileSync(NGINX, 'utf-8').match(/location = \/dash\/share\.html\s*\{([^}]+)\}/)?.[1];
if (!block) throw new Error(`no "location = /dash/share.html" block in ${NGINX}`);
const headers = [...block.matchAll(/add_header\s+(\S+)\s+"([^"]*)"\s+always;/g)].map((m) => [m[1], m[2]]);
if (headers.length === 0) throw new Error('the share location sets no headers');

const TYPES = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript',
  '.css': 'text/css',
  '.json': 'application/json',
  '.svg': 'image/svg+xml',
};

const framer = `<!doctype html><html lang="en"><head><meta charset="utf-8"><title>framer</title></head><body>
<iframe id="share" src="/dash/share.html"></iframe>
<iframe id="control" src="/e2e/unprotected-share.html"></iframe>
</body></html>`;

createServer((req, res) => {
  const url = new URL(req.url ?? '/', 'http://x').pathname;
  const send = (file, extra = []) => {
    res.setHeader('Content-Type', TYPES[path.extname(file)] ?? 'application/octet-stream');
    for (const [name, value] of extra) res.setHeader(name, value);
    res.end(readFileSync(file));
  };
  if (url === '/e2e/framer.html') {
    res.setHeader('Content-Type', TYPES['.html']);
    return res.end(framer);
  }
  if (url === '/dash/share.html') return send(path.join(DIST, 'share.html'), headers);
  if (url === '/dash/') return send(path.join(DIST, 'index.html'));
  if (url === '/e2e/unprotected-share.html') return send(path.join(DIST, 'share.html'));
  if (url.startsWith('/dash/assets/')) {
    const file = path.join(DIST, path.normalize(url.slice('/dash/'.length)));
    if (file.startsWith(DIST + path.sep) && existsSync(file)) return send(file);
  }
  res.statusCode = 404;
  res.end();
}).listen(port, '127.0.0.1');
