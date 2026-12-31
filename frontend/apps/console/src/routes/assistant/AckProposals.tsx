// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/assistant';
import { createContext, useContext, useState, type ReactNode } from 'react';
import { hasAuthority } from '@devicechain/client';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { Notice } from '@/components/ui/notice';
import { Spinner } from '@/components/ui/spinner';
import type { AssistantAlarms } from '@/lib/api/assistant';
import { ackFault, checkAlarmAck, submitAlarmAck, type AckOutcome } from '@/lib/api/assistant-ack';
import { formatDateTime, formatNumber } from '@/lib/format';
import { hasExpired, useExpired } from '@/lib/hooks/use-expired';
import { newUuid } from '@/lib/uuid';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import { refusalReasonKey } from '@/routes/approvals/shared';
import { Revealed } from '@/routes/approvals/UntrustedText';
import { mayAsk } from './access';
import type { Conversation } from './useConversation';

// Proposing to acknowledge one alarm of an answer. A click checks, a second click proposes, and a
// person approves it elsewhere. Nothing is sent because something is drawn, and nothing of it goes
// into a question.

type AlarmRow = AssistantAlarms['rows'][number];

/** One alarm on its way: the request ID and what was checked stay together until a receipt ends it. */
export interface AckFlow {
  alarm: AlarmRow;
  requestId: string;
  phase: 'checking' | 'checked' | 'refused' | 'failed' | 'changed' | 'closed' | 'sending' | 'notStored' | 'unsure' | 'receipt' | 'stale';
  /** What the person was shown, with the digest that a submission carries. */
  checked?: AckOutcome;
  /** An answer to the submission was lost: it may be stored, whatever a later try says. */
  unsure?: boolean;
  receipt?: AckOutcome;
  reasons?: string[];
}
/** Whether a stored proposal still waits: open and in time. */
const waits = ({ proposalState, expiresAt }: AckOutcome) => proposalState === 'PROPOSED' && !!expiresAt && !hasExpired(expiresAt);
/** A failed refresh leaves the stored receipt intact. Only a definite end frees its request ID. */
const kept = ({ phase, receipt }: AckFlow) => phase === 'sending' || phase === 'unsure' || phase === 'closed' ||
  phase === 'stale' || !!receipt && waits(receipt);

const Offers = createContext<{ flows: Conversation['acks']; offered: boolean; open: (alarm: AlarmRow, prior?: AckFlow) => void } | null>(null);

export function AckProposals({ conversation: { acks, setAcks }, children }: { conversation: Conversation; children: ReactNode }) {
  const { claims } = useAuth();
  const [shown, setShown] = useState<string | null>(null);
  const flow = shown === null ? undefined : acks.get(shown);
  const offered = mayAsk(claims) && hasAuthority(claims, 'alarm:read') && hasAuthority(claims, 'alarm:write') &&
    ![...acks.values()].some(({ phase }) => phase === 'closed');

  // `next` replaces `was` only while it still stands: what was cancelled or cleared meanwhile stays gone.
  const step = (was: AckFlow, next: AckFlow | null) => setAcks((all) => {
    if (all.get(was.alarm.token) !== was) return all;
    const changed = new Map(all);
    if (next) changed.set(was.alarm.token, next); else changed.delete(was.alarm.token);
    return changed;
  });

  const check = async (alarm: AlarmRow) => {
    const own: AckFlow = { alarm, requestId: newUuid(), phase: 'checking' };
    setAcks((all) => new Map(all).set(alarm.token, own));
    setShown(alarm.token);
    try {
      const checked = await checkAlarmAck(alarm.token, own.requestId);
      if (checked.verdict === 'REFUSE') step(own, { ...own, phase: 'refused', reasons: checked.reasons });
      else step(own, { ...own, phase: checked.verdict === 'APPROVE' && checked.preview?.alarmToken === alarm.token ? 'checked' : 'failed', checked });
    } catch (error) {
      step(own, { ...own, phase: ackFault(error) === 'closed' ? 'closed' : 'failed' });
    }
  };

  const submit = async (was: AckFlow) => {
    if (!was.checked) return;
    const own: AckFlow = { ...was, phase: 'sending' };
    step(was, own);
    try {
      const receipt = await submitAlarmAck(own.alarm.token, own.requestId, was.checked.digest);
      // A replay must identify the stored proposal. A refusal of this call cannot undo its receipt.
      if (was.receipt && (receipt.status !== 'EXISTING' || receipt.proposalToken !== was.receipt.proposalToken ||
        receipt.digest !== was.checked.digest || !receipt.proposalState)) step(own, { ...was, phase: 'stale' });
      else if (receipt.proposalState) step(own, { ...own, phase: 'receipt', receipt });
      else step(own, receipt.status === 'REFUSED' ? { ...own, phase: 'refused', reasons: receipt.reasons } : { ...own, phase: 'unsure', unsure: true });
    } catch (error) {
      const fault = ackFault(error);
      if (was.receipt) step(own, { ...was, phase: 'stale' });
      else if (fault === 'changed') step(own, { ...own, phase: 'changed' });
      // A refusal answers this try. It says nothing about an earlier one that may have been stored.
      else if (fault === 'unknown' || own.unsure) step(own, { ...own, phase: 'unsure', unsure: true });
      else step(own, { ...own, phase: fault === 'closed' ? 'closed' : 'notStored' });
    }
  };

  const close = () => {
    setShown(null);
    if (flow && !kept(flow)) step(flow, null);
  };
  const open = (alarm: AlarmRow, prior?: AckFlow) => {
    if (!prior) return void check(alarm);
    setShown(alarm.token);
    if (prior.receipt && prior.phase !== 'sending') void submit(prior);
  };

  return (
    <Offers.Provider value={{ flows: acks, offered, open }}>
      {children}
      {flow && <AckDialog flow={flow} close={close} check={() => void check(flow.alarm)} submit={() => void submit(flow)} />}
    </Offers.Provider>
  );
}

/** The offer on one alarm of an answer: none unless it is active, not acknowledged and the person may propose. */
export function AckOffer({ alarm }: { alarm: AlarmRow }) {
  const { t } = useTranslation('assistant');
  const offers = useContext(Offers);
  const prior = offers?.flows.get(alarm.token);
  // Replay names the original proposal even after the alarm rises again. Only a confirmed
  // receipt can give way to another occurrence. A lost submission still needs its own retry.
  const raised = prior?.checked?.preview?.raisedTime;
  const later = raised && alarm.raisedTime && Date.parse(alarm.raisedTime) > Date.parse(raised);
  const flow = prior?.receipt && later ? undefined : prior;
  const started = flow?.phase === 'sending' || flow?.phase === 'unsure' || !!flow?.receipt;
  if (!offers || !started && (!offers.offered || alarm.state !== 'ACTIVE' || alarm.acknowledged)) return null;
  return (
    <Button type="button" variant="outline" size="sm" className="h-auto min-h-10 whitespace-normal py-1.5 text-start sm:min-h-9" onClick={() => offers.open(alarm, flow)}>
      <span>{t(!started ? 'ackOffer' : flow?.receipt ? 'ackShow' : 'ackResume')}<span className="sr-only"> {alarm.token}</span></span>
    </Button>
  );
}

function AckDialog({ flow, close, check, submit }: { flow: AckFlow; close: () => void; check: () => void; submit: () => void }) {
  const { t } = useTranslation('assistant');
  const { phase, checked } = flow;
  const again = <Button type="button" onClick={check}>{t('ackCheckAgain')}</Button>;
  const retry = <Button type="button" onClick={submit}>{t('ackRetry')}</Button>;
  const views: Record<AckFlow['phase'], [note: ReactNode, action: ReactNode]> = {
    checking: [<div role="status" className="flex items-center gap-2 text-sm text-muted-foreground"><Spinner size="sm" />{t('ackChecking')}</div>, null],
    checked: [null, <Button type="button" onClick={submit}>{t('ackConfirm')}</Button>],
    sending: [null, <Button type="button" loading>{t(flow.receipt ? 'common:loading' : 'ackConfirm')}</Button>],
    refused: [<Refused reasons={flow.reasons ?? []} />, null],
    failed: [<Notice role="alert">{t('ackCheckFailed')}</Notice>, again],
    changed: [<Notice role="alert">{t('ackChanged')}</Notice>, again],
    closed: [<Notice role="alert">{t('ackClosed')}</Notice>, null],
    notStored: [<Notice role="alert">{t('ackNotStored')}</Notice>, retry],
    unsure: [<Notice role="alert" title={t('ackUnsure')}>{t('ackUnsureWhy')}</Notice>, retry],
    stale: [<Notice role="alert">{t('unknownWhy')} {t('ackProposal')} {flow.receipt?.proposalToken}</Notice>, retry],
    receipt: [flow.receipt && <Receipt receipt={flow.receipt} again={again} />, null],
  };
  const [note, action] = views[phase];
  return (
    <Dialog open onOpenChange={(open) => { if (!open) close(); }}>
      <DialogContent>
        <div className="space-y-2 pe-6">
          <DialogTitle className="text-lg font-semibold">{t('ackTitle')}</DialogTitle>
          <DialogDescription className="text-sm text-muted-foreground">{t('ackOnlyProposes')}</DialogDescription>
        </div>
        {checked?.preview && <Facts alarm={flow.alarm} checked={checked} preview={checked.preview} />}
        {note}
        <div className="flex flex-wrap justify-end gap-2">
          {phase !== 'sending' && <Button type="button" variant="outline" onClick={close}>{t(phase === 'checking' || phase === 'checked' ? 'common:cancel' : 'common:close')}</Button>}
          {action}
        </div>
      </DialogContent>
    </Dialog>
  );
}

// Names are what a device or a person wrote: plain text with its hidden characters shown.
function Facts({ alarm, checked, preview }: { alarm: AlarmRow; checked: AckOutcome; preview: NonNullable<AckOutcome['preview']> }) {
  const { t } = useTranslation('assistant');
  const device = preview.deviceToken ?? alarm.device;
  return (
    <>
      <DetailList>
        <Detail label={t('ackAlarm')}>
          {alarm.key && <div><Revealed value={alarm.key.value} className="wrap-anywhere" /></div>}
          <div className="font-mono text-xs wrap-anywhere">{preview.alarmToken}</div>
        </Detail>
        <Detail label={t('ackDevice')}>
          <div>{preview.deviceName ? <Revealed value={preview.deviceName} className="wrap-anywhere" /> : t('ackNoName')}</div>
          {device && <div className="font-mono text-xs wrap-anywhere">{device}</div>}
        </Detail>
        <Detail label={t('ackRaised')}>{formatDateTime(preview.raisedTime)}</Detail>
        <Detail label={t('ackSeverity')}><AlarmSeverityBadge severity={preview.severity} /></Detail>
        <Detail label={t('ackApprovals')}>{formatNumber(checked.requiredApprovals)}</Detail>
      </DetailList>
      <p className="text-sm">{t('ackEffect')}</p>
    </>
  );
}

function Refused({ reasons }: { reasons: string[] }) {
  const { t } = useTranslation('assistant');
  return (
    <Notice role="alert" title={t('ackRefused')}>
      <ul>{reasons.map((reason) => {
        const key = refusalReasonKey(reason);
        return <li key={reason}>{key === 'refusalReason' ? t('ackReason', { reason }) : t(`approvals:${key}`, { reason })}</li>;
      })}</ul>
    </Notice>
  );
}

/** What is stored. It waits only while it is open and in time; anything else is named as it is. */
function Receipt({ receipt, again }: { receipt: AckOutcome; again: ReactNode }) {
  const { t } = useTranslation('assistant');
  const expired = useExpired(receipt.expiresAt);
  const pending = receipt.proposalState === 'PROPOSED';
  const waiting = pending && !!receipt.expiresAt && !expired;
  const state = pending && expired ? 'EXPIRED' : receipt.proposalState;
  return (
    <div role="status" className="space-y-1 rounded-md border border-border bg-muted p-3 text-sm">
      <p className="font-medium">{waiting ? t('ackWaiting') : t('ackState', { state: t(`approvals:${state}`) })}</p>
      {waiting && <p>{t('ackWaitingUntil', { time: formatDateTime(receipt.expiresAt) })}</p>}
      <p className="text-xs text-muted-foreground">{t('ackProposal')} <span className="font-mono wrap-anywhere">{receipt.proposalToken}</span></p>
      {!waiting && again}
    </div>
  );
}
