// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';

// Detail pages keep the editor mounted across reloads. On a refresh keep
// unsaved inputs. On a successful mutation keep only edits made since submit.
export function useEditFields<R, F extends Record<string, string | boolean>>(
  record: R | undefined,
  read: (record?: R) => F,
) {
  const [source, setSource] = useState(record);
  const [saved, setSaved] = useState(record);
  const [fields, setFields] = useState(() => read(record));

  function reconcile(next: R | undefined, previous: F) {
    setSaved(next);
    setFields((current) => {
      const merged = read(next);
      for (const key in current) {
        if (current[key] !== previous[key]) merged[key] = current[key];
      }
      return merged;
    });
  }

  const baseline = read(saved);
  if (source !== record) {
    setSource(record);
    reconcile(record, baseline);
  }

  function edit(patch: Partial<F>) {
    setFields((current) => ({ ...current, ...patch }));
  }

  return { fields, baseline, saved, edit, accept: (result: R) => reconcile(result, fields) };
}
