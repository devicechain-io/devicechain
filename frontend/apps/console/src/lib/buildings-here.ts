// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Whether this instance offers buildings. It is asked once for a sign-in and tenant, and every entry
// point to buildings shares the answer. Presentation only: the server checks every request itself.

import { useEffect, useSyncExternalStore } from 'react';
import { GraphQLRequestError, hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { useTenantSession } from '@/auth/useTenantSession';
import { serverErrorCode } from '@/i18n/signInError';
import { readBuildingsOn } from '@/lib/api/buildings-on';

/** `unknown`: not answered yet, an older server, someone the server does not tell, or a failed read. */
export type BuildingsHere = 'on' | 'off' | 'unknown';

let asked: { session: AbortSignal; answer: Promise<BuildingsHere>; now: BuildingsHere } | undefined;
const listeners = new Set<() => void>();

/** The shared answer. It never rejects. */
export function buildingsHere(): Promise<BuildingsHere> {
  const session = tenantSessionSignal();
  if (asked?.session === session) return asked.answer;
  const mine: NonNullable<typeof asked> = { session, now: 'unknown', answer: readBuildingsOn(session).then(
    (): BuildingsHere => 'on',
    (err: unknown) => {
      // Without an answer from the server the question stays open, and is asked again later.
      if (asked === mine && !(err instanceof GraphQLRequestError && err.errors?.length)) asked = undefined;
      return serverErrorCode(err) === 'FEATURE_SWITCHED_OFF' ? 'off' : 'unknown';
    },
  ).then((answer) => {
    mine.now = answer;
    listeners.forEach((changed) => changed());
    return answer;
  }) };
  asked = mine;
  return mine.answer;
}

function subscribe(changed: () => void) {
  listeners.add(changed);
  return () => { listeners.delete(changed); };
}

const current = (): BuildingsHere => (asked?.session === tenantSessionSignal() ? asked.now : 'unknown');

/** The shared answer for a component. Show an entry to buildings only when it is `on`. */
export function useBuildingsHere(): BuildingsHere {
  const { claims, isAuthenticated } = useAuth();
  // The server tells only a person who may read every device.
  const tells = isAuthenticated && !isScoped(claims) && hasAuthority(claims, 'device:read');
  const session = useTenantSession();
  const answer = useSyncExternalStore(subscribe, current);
  // The path: after a failed read, the next page asks again.
  const { pathname } = window.location;
  useEffect(() => { if (tells) void buildingsHere(); }, [tells, session, pathname]);
  return tells ? answer : 'unknown';
}
