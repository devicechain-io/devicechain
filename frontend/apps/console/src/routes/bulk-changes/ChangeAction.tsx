// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useRef, useState } from 'react';
import { useNavigate } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { tenantSession } from '@/auth/tenantSession';
import { StepUpDialog } from '@/components/StepUpDialog';
import { serverErrorCode } from '@/i18n/signInError';

function refusal(code?: string) {
  switch (code) {
    case 'SECOND_FACTOR_REQUIRED': return 'secondFactor';
    case 'STEP_UP_REQUIRED': return 'verifyAgain';
    case 'OPERATION_NEWER_THAN_SERVER':
    case 'BULK_CHANGES_NOT_ACTIVATED':
    case 'ACTIVATION_CHECK_UNAVAILABLE': return 'rollout';
    case 'FORBIDDEN':
    case 'AGENT_NOT_PERMITTED':
    case 'SCOPE_UNSUPPORTED': return 'permissionDenied';
    case 'CONTRACT_WIDENED': return 'widened';
    case 'THRESHOLD_STILL_EXCEEDED': return 'exceeded';
    case 'CONTRACT_DIGEST_MISMATCH':
    case 'ILLEGAL_TRANSITION':
    case 'OPERATION_EXPIRED':
    case 'FENCE_PENDING': return 'refreshState';
    case 'NOTHING_TO_REVERSE':
    case 'EVIDENCE_EXPIRED': return 'noReversal';
    case 'INVALID_REQUEST': return 'invalidRequest';
    default: return 'actionFailed';
  }
}

type Action = () => Promise<void>;

export function useChangeAction() {
  const { t } = useTranslation('bulkChanges');
  const lock = useRef(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState('');
  const [retry, setRetry] = useState<Action>();

  async function run(action: Action, verified = false) {
    if (lock.current) return;
    const owner = tenantSession;
    lock.current = true;
    setBusy(true);
    setError('');
    try {
      await action();
    } catch (err) {
      const code = serverErrorCode(err);
      if (!verified && code === 'STEP_UP_REQUIRED') {
        setRetry(() => async () => {
          if (owner === tenantSession) await run(action, true);
        });
      } else {
        setError(refusal(code));
      }
    } finally {
      lock.current = false;
      setBusy(false);
    }
  }

  const feedback = <>
    {error && <p role="alert" className="text-sm text-destructive">{t(error)}</p>}
    {retry && <StepUpDialog open
      onOpenChange={open => { if (!open) setRetry(undefined); }}
      onUnavailable={() => setError(refusal('STEP_UP_REQUIRED'))}
      onSuccess={() => void retry()} />}
  </>;

  const runControl = (send: () => Promise<unknown>, refresh: () => void) => run(async () => {
    try {
      await send();
    } finally {
      refresh();
    }
  });
  return { run, runControl, busy: busy || !!retry, feedback, clear: () => setError('') };
}

// Both creates end on the same review screen. Read back the sealed contract there,
// including on idempotent replays, which might no longer be READY.
export function useReviewCreatedChange() {
  const navigate = useNavigate();
  type Digests = { planDigest: string; contractDigest?: string };
  return (created: Digests & { token: string }, preview: Digests) =>
    navigate('/bulk-changes/' + encodeURIComponent(created.token), {
      state: {
        planChanged: created.planDigest !== preview.planDigest,
        contractChanged: preview.contractDigest != null && created.contractDigest !== preview.contractDigest,
      },
    });
}
