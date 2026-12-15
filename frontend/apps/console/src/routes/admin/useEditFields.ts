// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { GraphQLRequestError } from '@devicechain/client';

export function isEditConflict(err: unknown) {
  return err instanceof GraphQLRequestError && err.errors?.some((e) => e.extensions?.code === 'CONFLICT');
}

// A refresh may change the visible fields while a save is pending. Only user
// input advances a generation, so a refresh can never become a subsequent edit.
export function useEditFields<R extends { id: string; revision: string }, F extends Record<string, string | boolean>>(
  record: R | undefined,
  read: (record?: R) => F,
  normalize: (fields: F) => Record<keyof F, unknown>,
) {
  const initial = () => ({
    source: record, saved: record, fields: read(record), generations: {} as Record<string, number>,
  });
  const [draft, setDraft] = useState(initial);

  function reconcile(current: typeof draft, next: R | undefined, submitted?: typeof draft) {
    const fields = read(next);
    const values = normalize(current.fields);
    const previous = normalize(submitted?.fields ?? read(current.saved));
    for (const key in current.fields) {
      if (submitted && current.generations[key] === submitted.generations[key]) continue;
      if (values[key] !== previous[key]) fields[key] = current.fields[key];
    }
    return { ...current, saved: next, fields };
  }

  if (draft.source !== record) {
    setDraft(draft.saved?.id !== record?.id ? initial() : { ...reconcile(draft, record), source: record });
  }

  function edit(patch: Partial<F>) {
    setDraft((current) => {
      const generations = { ...current.generations };
      for (const key in patch) generations[key] = (generations[key] ?? 0) + 1;
      return { ...current, fields: { ...current.fields, ...patch }, generations };
    });
  }

  function accept(result: R) {
    setDraft((current) => current.saved?.id === result.id ? reconcile(current, result, draft) : current);
  }

  return { fields: draft.fields, baseline: read(draft.saved), saved: draft.saved, edit, accept };
}
