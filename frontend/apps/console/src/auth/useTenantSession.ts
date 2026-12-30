// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useSyncExternalStore } from 'react';
import { sessionChanges, tenantSessionSignal } from './tenantSession';

let seen = tenantSessionSignal();
let count = 0;

function current(): number {
  if (seen !== tenantSessionSignal()) {
    seen = tenantSessionSignal();
    count += 1;
  }
  return count;
}

function subscribe(changed: () => void): () => void {
  sessionChanges.addEventListener('change', changed);
  return () => sessionChanges.removeEventListener('change', changed);
}

/**
 * A number that is another one after every new sign-in or tenant switch, also for the same person.
 * As a component's key it drops everything the component held for the previous session.
 */
export function useTenantSession(): number {
  return useSyncExternalStore(subscribe, current);
}
