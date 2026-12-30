// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';

import { decodeToken, isScoped, scopeAnchorRefs, viewerKey } from './jwt';

// A JWT with the given payload; the signature is irrelevant to a client-side decode.
function jwt(payload: Record<string, unknown>): string {
  const b64 = (o: unknown) => btoa(JSON.stringify(o)).replace(/=+$/, '').replace(/\+/g, '-').replace(/\//g, '_');
  return `${b64({ alg: 'none' })}.${b64(payload)}.sig`;
}

describe('scope claim', () => {
  it('reads the membership scope from scp, not from the OAuth scope claim', () => {
    const claims = decodeToken(
      jwt({ tenant: 'oem', authorities: ['device:read'], scp: ['customer:acme', 'customer:globex'], scope: 'mcp:read' }),
    );
    expect(claims?.scopeAnchors).toEqual(['customer:acme', 'customer:globex']);
    expect(isScoped(claims)).toBe(true);
    expect(scopeAnchorRefs(claims)).toEqual([
      { kind: 'customer', token: 'acme' },
      { kind: 'customer', token: 'globex' },
    ]);
  });

  it('is unscoped when scp is absent, even when an OAuth scope is present', () => {
    const claims = decodeToken(jwt({ tenant: 'oem', authorities: ['*'], scope: 'mcp:read' }));
    expect(claims?.scopeAnchors).toEqual([]);
    expect(isScoped(claims)).toBe(false);
    expect(isScoped(null)).toBe(false);
  });

  it('keeps a token whose own text holds a colon whole', () => {
    const claims = decodeToken(jwt({ scp: ['customer:a:b', 'malformed'] }));
    expect(scopeAnchorRefs(claims)).toEqual([{ kind: 'customer', token: 'a:b' }]);
  });
});

// The console's own mark of a delegated token mirrors the server's IsAgentOrigin
// (backend/core/auth/agent_origin.go): client_id, an OAuth scope string, an audience or a
// ":propose" authority. A person's ordinary sign-in token carries none of them, and must never
// be taken for an agent: that would lock the person out of every action the console withholds
// from delegated clients.
describe('agent origin', () => {
  // What the issuer writes for a person signing in (IssueTenantAccess): no aud, scope or client_id.
  const login = {
    iss: 'devicechain', sub: 'ann@example.invalid', jti: 'j1', iat: 1, nbf: 1, exp: 4102444800,
    tenant: 'oem', username: 'ann@example.invalid', email: 'ann@example.invalid',
    roles: ['admin'], authorities: ['*', 'device:read', 'device:write', 'fleet:operate'], typ: 'access',
    sid: 'session-1', amr: ['pwd', 'mfa'], mfa_time: 1,
  };

  it('does not mark an ordinary sign-in token, with or without a membership scope or the super-authority', () => {
    expect(decodeToken(jwt(login))?.agentOrigin).toBeUndefined();
    expect(decodeToken(jwt({ ...login, scp: ['customer:acme'] }))?.agentOrigin).toBeUndefined();
    expect(decodeToken(jwt({ ...login, sudo: true, aud: [] }))?.agentOrigin).toBeUndefined();
  });

  it.each([
    ['an OAuth client', { client_id: 'mcp-client' }],
    ['an OAuth scope', { scope: 'mcp:read' }],
    ['an audience list', { aud: ['https://mcp.example.invalid'] }],
    ['an audience string', { aud: 'https://mcp.example.invalid' }],
    ['a proposal authority', { authorities: ['device:read', 'alarm:propose'] }],
  ])('marks a token minted for %s', (_name, extra) => {
    expect(decodeToken(jwt({ ...login, ...extra }))?.agentOrigin).toBe(true);
  });
});

describe('viewer key', () => {
  const base = { tenant: 'oem', username: 'ann', roles: ['a', 'b'], authorities: ['device:read', 'alarm:read'], scp: ['customer:a', 'customer:b'], exp: 1 };
  const key = (claims: Record<string, unknown>) => viewerKey(decodeToken(jwt({ ...base, ...claims })));

  it('stays the same across a refresh, in whatever order the rights are listed', () => {
    expect(key({ exp: 2, jti: 'next', roles: ['b', 'a'], authorities: ['alarm:read', 'device:read'], scp: ['customer:b', 'customer:a'] })).toBe(key({}));
  });

  it.each([
    { tenant: 'other' }, { username: 'bob' }, { roles: ['a'] }, { authorities: ['device:read'] },
    { scp: ['customer:a'] }, { scp: undefined },
  ])('changes with %o', (change) => {
    expect(key(change)).not.toBe(key({}));
  });

  it('is null when signed out', () => {
    expect(viewerKey(null)).toBeNull();
  });
});

describe('a superuser inside a tenant', () => {
  it('is told apart from a member by the sudo claim alone', () => {
    const claims = { typ: 'access', tenant: 'oem', authorities: ['*'], exp: 4102444800 };
    expect(decodeToken(jwt({ ...claims, sudo: true }))?.actingAsSuperuser).toBe(true);
    expect(decodeToken(jwt(claims))?.actingAsSuperuser).toBeUndefined();
    expect(decodeToken(jwt({ ...claims, sudo: 'true' }))?.actingAsSuperuser).toBeUndefined();
  });
});
