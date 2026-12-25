// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { invalidateAuthSession } from '@devicechain/client';

// The console has one tenant token getter. Track its session synchronously so a
// retry can check ownership immediately before gql reads the getter again.
// Refresh and step-up rotate tokens within the same session.
export let tenantSession = Symbol();
let lifetime = new AbortController();

export function tenantSessionSignal(): AbortSignal {
  return lifetime.signal;
}

export function stopTenantWork() {
  const previous = lifetime;
  lifetime = new AbortController();
  previous.abort();
}

export function invalidateTenantSession() {
  tenantSession = Symbol();
  stopTenantWork();
  invalidateAuthSession();
}
