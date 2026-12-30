// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { describe, expect, it } from 'vitest';
import { outcomeAccess } from './access';

describe('access', () => {
  const claims = (authorities: string[], more: object = {}) => ({ tenant: 'acme', username: 'ann', roles: [], authorities, typ: 'access', ...more });
  it('opens the page for a person who may only stop', () => {
    expect(outcomeAccess(claims(['device:write']))).toMatchObject({ page: true, stop: true, read: false, create: false });
  });
  it('refuses a member limited to a customer, and an agent, all of it', () => {
    for (const more of [{ scopeAnchors: ['customer:acme'] }, { agentOrigin: true }]) {
      expect(Object.values(outcomeAccess(claims(['*'], more)))).not.toContain(true);
    }
    expect(outcomeAccess(null).page).toBe(false);
  });
  it('lets a superuser in the tenant read, retire and stop, but not create', () => {
    expect(outcomeAccess(claims(['*'], { actingAsSuperuser: true }))).toMatchObject({ read: true, retire: true, stop: true, create: false, superuser: true });
  });
});
