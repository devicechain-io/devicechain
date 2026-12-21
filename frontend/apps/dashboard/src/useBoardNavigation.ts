// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { boardTargetParams, withBoardRange, type BoardTarget, type TimeRangeState } from '@devicechain/dashboards';
import { useEffect, useRef, useState } from 'react';

import { loadPublishedDashboard } from './load';
import { parseDashParams } from './params';

export function useBoardNavigation(enabled: boolean) {
  // The original board stays with App, including an unsaved paste and its manifest.
  // Each later entry loads its published board under the current viewer's credentials.
  const serial = useRef(0);
  const currentId = useRef(0);
  const [entry, setEntry] = useState<{ id: number; search: string }>();
  const [result, setResult] = useState<{ id: number; value: Awaited<ReturnType<typeof loadPublishedDashboard>> }>();
  const search = entry?.search;
  const params = search === undefined ? undefined : parseDashParams(search);
  const id = entry?.id ?? 0;
  const token = params?.dashboard;

  useEffect(() => {
    if (!enabled) return;
    const onPop = () => {
      if (serial.current === 0) return;
      const id = window.history.state?.boardDrill ?? 0;
      if (id === currentId.current) return;
      currentId.current = id;
      setResult(undefined);
      setEntry({ id, search: window.location.search });
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, [enabled]);

  useEffect(() => {
    if (!enabled || !id || !token) return;
    let active = true;
    setResult(undefined);
    void loadPublishedDashboard(token, '').then((value) => {
      if (active) setResult({ id, value });
    });
    return () => { active = false; };
  }, [enabled, id, token]);

  function open(target: BoardTarget, range: TimeRangeState) {
    const { pathname, search, hash } = window.location;
    window.history.replaceState(window.history.state, '', `${pathname}?${withBoardRange(search, range)}${hash}`);
    const next = boardTargetParams(search, target, range);
    next.set('dashboard', target.boardToken);
    const id = ++serial.current;
    currentId.current = id;
    window.history.pushState({ boardDrill: id }, '', `${pathname}?${next}${hash}`);
    setResult(undefined);
    setEntry({ id, search: window.location.search });
  }

  function reset() {
    serial.current = 0;
    currentId.current = 0;
    setEntry(undefined);
    setResult(undefined);
  }

  return { id, search, params, open, reset, result: result?.id === id ? result.value : undefined };
}
