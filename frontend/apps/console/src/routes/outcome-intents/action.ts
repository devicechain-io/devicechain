// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { GraphQLRequestError } from '@devicechain/client';
import { serverErrorCode } from '@/i18n/signInError';
import { errMessage } from '@/routes/common';

const said = (err: unknown, words: RegExp) => err instanceof GraphQLRequestError ? err.errors?.map(({ message }) => words.exec(message)).find(Boolean) : null;

/** A refusal in plain words. The code stays visible, so that it can be looked up or reported. */
export function outcomeError(t: TFunction<'outcomeIntents'>, err: unknown): string {
  // The automation service passes on what the device service answered as text: the code stands at its end.
  const code = serverErrorCode(err) ?? said(err, /^device-management refused .*: ([A-Z][A-Z_]+)$/)?.[1];
  if (said(err, /^device-management does not serve /)) return t('previewUpgrade');
  if (code === 'PREVIEW_OFF') return t('previewOff');
  // The same uncoded words for a switched-off Preview and for a missing connection to the device service.
  if (!code && said(err, /is not served/)) return t('previewRefused');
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
