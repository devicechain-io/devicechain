// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useCallback, useContext, useMemo, useRef, useState, type ReactNode } from 'react';

/**
 * A number field whose text cannot be read hands nothing to its caller, so the caller keeps the
 * previous number. Inside a validating <form> the browser blocks the submit. An editor that saves
 * some other way (a toolbar button, a live-applied panel) wraps its fields in a scope and refuses
 * to save while any of them holds text that is not a number.
 */
type Report = (id: string, unreadable: boolean) => void;
const NumberValidityContext = createContext<Report | null>(null);

export type NumberValidity = { unreadable: boolean; report: Report };

export function useNumberValidity(): NumberValidity {
  const ids = useRef(new Set<string>());
  const [unreadable, setUnreadable] = useState(false);
  const report = useCallback<Report>((id, bad) => {
    if (bad) ids.current.add(id);
    else ids.current.delete(id);
    setUnreadable(ids.current.size > 0);
  }, []);
  return useMemo(() => ({ unreadable, report }), [unreadable, report]);
}

export function NumberValidityScope({ validity, children }: { validity: NumberValidity; children: ReactNode }) {
  const parent = useNumberValidityReport();
  const { report } = validity;
  const reportBoth = useCallback<Report>((id, unreadable) => {
    report(id, unreadable);
    parent?.(id, unreadable);
  }, [parent, report]);
  // A nested editor can disable its own Apply button while the outer editor still guards Save.
  return <NumberValidityContext.Provider value={parent ? reportBoth : report}>{children}</NumberValidityContext.Provider>;
}

/** For NumberField: the reporter for its enclosing scopes, if any. */
export function useNumberValidityReport(): Report | null {
  return useContext(NumberValidityContext);
}
