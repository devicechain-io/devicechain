// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it, vi } from 'vitest';

import NGINX from '../../../deploy/nginx.conf?raw';
import { shareCredential, takeFragmentCredential } from './share-api';

const CREDENTIAL = `dcsl1_${'a'.repeat(42)}Q`;

it('sets the no-framing, no-referrer, same-origin-only policy on the public viewer HTML location', () => {
  const location = NGINX.match(/location = \/dash\/share\.html\s*\{([^}]+)\}/)?.[1];
  expect(location).toBeDefined();
  const csp = location!.match(/add_header Content-Security-Policy "([^"]+)" always;/)?.[1];
  expect(csp?.split(/;\s*/)).toEqual(expect.arrayContaining([
    "frame-ancestors 'none'",
    "script-src 'self'",
    "style-src 'self'",
    "connect-src 'self'",
    "default-src 'none'",
  ]));
  expect(csp).not.toContain('unsafe');
  expect(location).toMatch(/add_header X-Frame-Options "DENY" always;/);
  expect(location).toMatch(/add_header Referrer-Policy "no-referrer" always;/);
  expect(location).toMatch(/try_files \$uri =404;/);
});

it('accepts only a well-formed credential from the fragment', () => {
  expect(shareCredential(`#${CREDENTIAL}`)).toBe(CREDENTIAL);
  expect(shareCredential(`#${CREDENTIAL}x`)).toBeNull();
  expect(shareCredential('#')).toBeNull();
  expect(shareCredential(`#<b>${CREDENTIAL}</b>`)).toBeNull();
});

it('takes the credential and removes the fragment from the address bar', () => {
  const replaceState = vi.fn();
  const taken = takeFragmentCredential({ hash: `#${CREDENTIAL}`, pathname: '/dash/share.html' }, { replaceState });
  expect(taken).toBe(CREDENTIAL);
  expect(replaceState).toHaveBeenCalledExactlyOnceWith(null, '', '/dash/share.html');
});

it('clears a malformed fragment too, and touches nothing when there is none', () => {
  const replaceState = vi.fn();
  expect(takeFragmentCredential({ hash: '#junk', pathname: '/dash/share.html' }, { replaceState })).toBeNull();
  expect(replaceState).toHaveBeenCalledOnce();
  replaceState.mockClear();
  expect(takeFragmentCredential({ hash: '', pathname: '/dash/share.html' }, { replaceState })).toBeNull();
  expect(replaceState).not.toHaveBeenCalled();
});
