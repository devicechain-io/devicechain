// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useContext, useEffect, useRef } from 'react';
import { UNSAFE_NavigationContext } from 'react-router-dom';
import { askBeforeLeaving, mayLeave } from '@/lib/leave-guard';

/**
 * Asks before a link, a menu entry or signing out leaves a page with unsaved work. The app has no data
 * router, so useBlocker is not available: every in-app navigation goes through this navigator instead.
 * The browser's own back button cannot be held; a page that must survive it keeps its work itself.
 * Closing the tab shows the browser's question.
 */
export function useLeaveGuard(unsaved: boolean, question: () => Promise<boolean>) {
  const { navigator } = useContext(UNSAFE_NavigationContext);
  const latest = useRef(question);
  latest.current = question;
  useEffect(() => {
    if (!unsaved) return;
    const release = askBeforeLeaving(() => latest.current());
    const { push, replace } = navigator;
    const asked = (go: typeof push): typeof push => (...to) => void mayLeave().then((leave) => { if (leave) go.apply(navigator, to); });
    navigator.push = asked(push);
    navigator.replace = asked(replace);
    const warn = (event: BeforeUnloadEvent) => event.preventDefault();
    window.addEventListener('beforeunload', warn);
    return () => {
      release();
      navigator.push = push;
      navigator.replace = replace;
      window.removeEventListener('beforeunload', warn);
    };
  }, [unsaved, navigator]);
}
