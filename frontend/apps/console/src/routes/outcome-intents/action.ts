// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useCallback, useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { GraphQLRequestError } from '@devicechain/client';
import { serverErrorCode } from '@/i18n/signInError';
import { checkOutcomeIntent } from '@/lib/api/outcome-intents';
import { listOutcomeRuns, type OutcomeRun } from '@/lib/api/outcome-runs';
import { isAvailableAfterUpgrade } from '@/lib/api/rolling-upgrade';
import { useQuery } from '@/lib/hooks/use-query';
import { errMessage } from '@/routes/common';

/** The automation service refuses these operations without a code while the Preview is switched off. */
const isPreviewOff = (err: unknown) => serverErrorCode(err) === 'PREVIEW_OFF' ||
  err instanceof GraphQLRequestError && !serverErrorCode(err) && !!err.errors?.some(({ message }) => /is not served/.test(message));

/** A refusal in plain words. The code stays visible, so that it can be looked up or reported. */
export function outcomeError(t: TFunction<'outcomeIntents'>, err: unknown): string {
  if (isPreviewOff(err)) return t('previewOff');
  const code = serverErrorCode(err);
  const words = code && t(`error_${code}`, { defaultValue: '' });
  return words ? `${words} (${code})` : errMessage(err);
}

const asksStepUp = (err: unknown) => ['STEP_UP_REQUIRED', 'SECOND_FACTOR_REQUIRED'].includes(serverErrorCode(err) ?? '') ||
  err instanceof GraphQLRequestError && err.errors?.[0]?.extensions?.stepUpRequired === true;

/** One action at a time, with its refusal in words and the second factor asked for when needed. */
export function useOutcomeAction() {
  const { t } = useTranslation('outcomeIntents');
  const [busy, setBusy] = useState(false);
  const inFlight = useRef(false);
  const [failure, setFailure] = useState('');
  const [stepUp, setStepUp] = useState(false);
  const run = async (send: () => Promise<void>) => {
    if (inFlight.current) return;
    inFlight.current = true; setBusy(true); setFailure(''); setStepUp(false);
    try { await send(); } catch (err) {
      if (asksStepUp(err)) setStepUp(true); else setFailure(outcomeError(t, err));
    } finally { inFlight.current = false; setBusy(false); }
  };
  return { run, busy, failure, stepUp };
}

export type PreviewState = 'on' | 'off' | 'upgrade' | 'unknown';
/**
 * Whether new outcome intents are taken at all. No operation answers that, so an empty document is checked:
 * switched off, the service refuses before it reads the document, and switched on, it refuses the document.
 */
export function usePreviewState(mayAsk: boolean): PreviewState {
  const { current } = useQuery(async (): Promise<PreviewState> => {
    if (!mayAsk) return 'unknown';
    try { await checkOutcomeIntent('preview', '{}'); return 'on'; } catch (err) {
      if (isPreviewOff(err)) return 'off';
      if (isAvailableAfterUpgrade(err)) return 'upgrade';
      return serverErrorCode(err) === 'INVALID_SPEC' ? 'on' : 'unknown';
    }
  }, [mayAsk]);
  return current ?? 'unknown';
}

/**
 * The offers and runs of one intent, or of all. `complete` is false after a failed or partial read, and stays so
 * until a read succeeds: only a complete history shows that nothing is started. `lastRead` survives a failure,
 * for what may still be stopped.
 */
export function useRuns(mayRead: boolean, tick: number, token?: string) {
  const lastRead = useRef<OutcomeRun[]>([]);
  const { data, current, refetch } = useQuery(async () => {
    if (!mayRead) return null;
    try {
      const { rows, limited } = await listOutcomeRuns(token);
      lastRead.current = rows;
      return { rows, lastRead: rows, limited, failure: '' };
    } catch (err) { return { rows: [], lastRead: lastRead.current, limited: false, failure: errMessage(err) }; }
  }, [tick], [token, mayRead]);
  return { runs: data, complete: !!data && !data.failure && !data.limited, settled: !!current && !current.failure, refetch };
}

export const POLL_MS = 30 * 1000;
/** A counter for a query's deps that moves by itself, so that what may run is never shown from long ago. */
export function usePolledReload(): [number, () => void] {
  const [version, setVersion] = useState(0);
  const reload = useCallback(() => setVersion(v => v + 1), []);
  useEffect(() => {
    const timer = setInterval(reload, POLL_MS);
    return () => clearInterval(timer);
  }, [reload]);
  return [version, reload];
}
