// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useToast } from '@/components/ui/toast';
import { idpErrorMessage } from './idpError';
import '@/i18n/lazy/identityProviders';

/** Acts, says so and re-reads. A refusal is shown and re-reads, too: the page may be outdated. */
export type RunAction = (act: () => Promise<unknown>, done?: string) => Promise<boolean>;

export function useAction(onChanged: () => void) {
  const { t } = useTranslation('identityProviders');
  const { toast } = useToast();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const run: RunAction = async (act, done) => {
    setError(null);
    setBusy(true);
    try {
      await act();
      if (done) toast(done);
      return true;
    } catch (err) {
      setError(idpErrorMessage(err, t));
      return false;
    } finally {
      setBusy(false);
      onChanged();
    }
  };
  return { run, busy, error, dismiss: () => setError(null) };
}
