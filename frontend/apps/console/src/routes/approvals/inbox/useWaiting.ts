// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useMemo, useSyncExternalStore } from 'react';
import { useAuth } from '@/auth/AuthProvider';
import { AREA, useAreaStatus } from '@/lib/capabilities';
import { hasExpired } from '@/lib/hooks/use-expired';
import { eligibleSources } from './eligibility';
import { byUrgency, itemKey, type WaitingItem, type WaitingSource } from './model';
import { buildSources } from './sources';

interface Answer { loading: boolean; failed: boolean; limited: boolean; items: WaitingItem[] }
type Answers = Partial<Record<WaitingSource['id'], Answer>>;

export const POLL_MS = 2 * 60 * 1000;
const FRESH_MS = 30 * 1000;

// One answer per session, shared by the page and the navigation count, so both show the same number and the
// areas are asked once.
let owner = '';
let answers: Answers = {};
let readAt = 0;
let round = 0;
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => { listeners.add(listener); return () => { listeners.delete(listener); }; };
const publish = (next: Answers) => { answers = next; listeners.forEach(listener => listener()); };

const reads: Partial<Record<WaitingSource['id'], number>> = {};
async function read(session: string, source: WaitingSource) {
  const mine = (reads[source.id] ?? 0) + 1;
  reads[source.id] = mine;
  const settle = (answer: Answer) => {
    // A later read, or another session, has replaced this one.
    if (owner === session && reads[source.id] === mine) publish({ ...answers, [source.id]: answer });
  };
  publish({ ...answers, [source.id]: { failed: false, limited: false, items: [], ...answers[source.id], loading: true } });
  try { settle({ loading: false, failed: false, ...await source.load() }); }
  // Old rows are dropped with the answer that failed: they are not what waits now.
  catch { settle({ loading: false, failed: true, limited: false, items: [] }); }
}

/** Everything that waits for the signed-in person's approval, and which areas did not say. */
export function useWaiting() {
  const { claims, identityToken } = useAuth();
  const absent = {
    [AREA.commandDelivery]: useAreaStatus(AREA.commandDelivery) === 'absent',
    [AREA.updateManagement]: useAreaStatus(AREA.updateManagement) === 'absent',
    [AREA.automation]: useAreaStatus(AREA.automation) === 'absent',
  };
  const ids = eligibleSources(claims, area => absent[area]);
  // The person's grants are part of the key: a source captures them, and what was read under others is not
  // shown once they change.
  const grants = JSON.stringify([...claims?.authorities ?? []].sort());
  const session = JSON.stringify([claims?.tenant, claims?.username, identityToken, ids, grants]);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the session key names everything the sources read
  const sources = useMemo(() => claims ? buildSources(ids, claims) : [], [session]);
  const current = useSyncExternalStore(subscribe, () => answers);

  const refresh = useCallback((only?: WaitingSource['id']) => {
    if (owner !== session) { owner = session; answers = {}; }
    if (!only) readAt = Date.now();
    round++;
    sources.filter(source => !only || source.id === only).forEach(source => void read(session, source));
  }, [session, sources]);
  useEffect(() => {
    if (owner !== session || Date.now() - readAt > FRESH_MS) refresh();
    const timer = setInterval(() => { if (Date.now() - readAt > FRESH_MS) refresh(); }, POLL_MS);
    return () => clearInterval(timer);
  }, [session, refresh]);

  return useMemo(() => {
    const own = owner === session ? current : {};
    const all = ids.map(id => ({ id, answer: own[id] }));
    // Whatever the area, nothing can be decided past its deadline.
    const open = (item: WaitingItem) => !hasExpired(item.deadline);
    const unique = new Map(all.flatMap(({ answer }) => answer?.items ?? []).filter(open).map(item => [itemKey(item), item]));
    return {
      ids, refresh,
      items: [...unique.values()].sort(byUrgency),
      failed: all.filter(({ answer }) => answer?.failed).map(({ id }) => id),
      limited: all.filter(({ answer }) => answer?.limited).map(({ id }) => id),
      grants, sources,
      /** Counts the reads, so an open review can ask again whenever the list does. */
      round,
      loading: all.some(({ answer }) => !answer || answer.loading),
      settled: all.every(({ answer }) => answer && (!answer.loading || answer.items.length > 0 || answer.failed)),
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps -- ids are part of the session key
  }, [current, session, sources, refresh]);
}
