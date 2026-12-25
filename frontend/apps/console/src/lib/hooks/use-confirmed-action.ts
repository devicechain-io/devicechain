// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useConfirm, type ConfirmOptions } from '@/components/ui/confirm-dialog';
import { useToast } from '@/components/ui/toast';
import { errMessage } from '@/routes/common';

/**
 * Ask, act, say so: the shape of every delete. A refusal by the server becomes an error toast
 * and `after` does not run.
 */
export function useConfirmedAction() {
  const confirm = useConfirm();
  const { toast } = useToast();
  return async (question: ConfirmOptions, act: () => Promise<unknown>, done: string, after?: () => void) => {
    if (!(await confirm(question))) return;
    try {
      await act();
      toast(done);
      after?.();
    } catch (err) {
      toast(errMessage(err), 'error');
    }
  };
}
