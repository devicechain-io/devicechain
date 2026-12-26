// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useConfirm, type ConfirmOptions } from '@/components/ui/confirm-dialog';
import { useToast } from '@/components/ui/toast';
import { errMessage } from '@/routes/common';

/**
 * Ask, act, say so: the shape of every delete. A refusal by the server becomes an error toast
 * and `after` does not run.
 *
 * `run` is the same without the question. `busy` is true from the start of either until it ends:
 * disable every action on the same record with it, so that two never overlap.
 */
export function useConfirmedAction() {
  const confirm = useConfirm();
  const { toast } = useToast();
  const [busy, setBusy] = useState(false);
  const run = async (act: () => Promise<unknown>, done: string, after?: () => void) => {
    setBusy(true);
    try {
      await act();
      toast(done);
      after?.();
    } catch (err) {
      toast(errMessage(err), 'error');
    } finally {
      setBusy(false);
    }
  };
  const confirmed = async (question: ConfirmOptions, ...action: Parameters<typeof run>) => {
    if (await confirm(question)) await run(...action);
  };
  return Object.assign(confirmed, { run, busy });
}
