// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { getApprovableKinds } from '@/lib/api/agent-policy';
import type { IntentAgentProposal } from '@/lib/api/intent-proposals';
import { getBulkChangeProposal, type BulkChangeProposal } from '@/lib/api/change-proposals';
import type { AgentProposal } from '@/lib/api/agent-proposals';
import { useQuery } from '@/lib/hooks/use-query';
import { Badge } from '@/components/ui/badge';
import { CopyToken } from '@/components/ui/copy-token';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { Revealed } from './UntrustedText';

interface ChangeReview {
  /** The platform's plan is on screen and this person may approve its kind. */
  decidable: boolean;
  /** The devices hold other values than the plan was made over: it can only be rejected. */
  valuesChanged?: boolean;
  /** The digest of the present values on screen, which the approval sends back. */
  valuesSeen?: string;
  resultRef?: string | null;
  body: ReactNode;
}

/** The preview of a proposed bulk change or intent, or null for a proposal of another kind. A decision is offered only beside the plan it binds to. A new version reads the plan again. */
export function useChangeReview(proposal: AgentProposal | null, version: number): ChangeReview | null {
  const { t } = useTranslation('approvals');
  const bulk = proposal?.kind === 'BULK_CHANGE';
  const intent = proposal && 'intent' in proposal ? proposal : null;
  const token = proposal?.token;
  const { data, current, error } = useQuery(() => bulk ? getBulkChangeProposal(token!) : Promise.resolve(null), [bulk, token, proposal?.state, version], [bulk, token]);
  const { current: kinds } = useQuery(() => bulk || intent ? getApprovableKinds() : Promise.resolve([]), [bulk || !!intent]);
  if (intent) return { decidable: !!kinds?.includes(intent.kind), resultRef: intent.resultRef, body: <IntentReview proposal={intent} /> };
  if (!proposal || !bulk) return null;
  const change = data?.bulkChange;
  return {
    decidable: !!current?.bulkChange && !!kinds?.includes(proposal.kind),
    valuesChanged: current?.bulkChange?.currentValues?.changed,
    valuesSeen: current?.bulkChange?.currentValues?.digest,
    resultRef: data?.resultRef,
    body: change ? <BulkChangeReview proposal={proposal} change={change} />
      : error || data ? <ErrorState description={error ?? t('planUnavailable')} /> : <LoadingState description={t('loading')} />,
  };
}

/** A string between quotes, so a space at either end shows. */
const quoted = (value: string) => `"${value}"`;

/** The change's own fields, in the platform's words: a string as it is, anything else as JSON. */
function changeFields(change: string): [string, string][] {
  return Object.entries(JSON.parse(change) as Record<string, unknown>)
    .map(([key, value]) => [key, typeof value === 'string' ? quoted(value) : JSON.stringify(value)]);
}

function BulkChangeReview({ proposal, change }: { proposal: AgentProposal; change: BulkChangeProposal }) {
  const { t } = useTranslation(['approvals', 'bulkChanges']);
  const held = change.currentValues;
  const limit = (value: number | null | undefined) => value ?? t('noLimit');
  return <>
    <SectionPanel title={t('action')}><dl className="space-y-3">
      <dt>{t('kind')}</dt><dd>{t(`bulkChanges:kind_${change.kind}`)}</dd>
      <dt>{t('changeName')}</dt><dd><Revealed value={change.name} /></dd>
      <dt>{t('change')}</dt><dd><ul>{changeFields(change.change).map(([key, value]) =>
        <li key={key} className="break-all"><span className="text-muted-foreground">{key}:</span> <Revealed className="font-mono" value={value} /></li>)}</ul></dd>
      {held && <><dt>{t('currentValues')}</dt><dd>{held.changed && proposal.state === 'PROPOSED' && <p role="alert">{t('currentValuesChanged')}</p>}<ul>{held.values.map(({ value, valueType, deviceCount }) =>
        <li key={JSON.stringify([valueType, value])} className="break-all">
          {value == null ? t('valueNotSet') : <Revealed className="font-mono" value={quoted(value)} />} · {t('deviceCount', { number: deviceCount })}</li>)}</ul></dd></>}
      <dt>{t('impact')}</dt><dd><Badge variant={proposal.impact === 'NORMAL' ? 'outline' : 'warning'}>{proposal.impact}</Badge></dd>
      <dt>{t('changeDevices')}</dt><dd>{proposal.targetCount}
        <ul className="max-h-64 overflow-y-auto">{proposal.targets.map(target => <li className="font-mono break-all" key={target}>{target}</li>)}</ul></dd>
    </dl></SectionPanel>
    <SectionPanel title={t('changeLimits')}><dl className="space-y-3">
      <dt>{t('devicesPerSecond')}</dt><dd>{limit(change.maxPostsPerSecond)}</dd>
      <dt>{t('failedDevicesPause')}</dt><dd>{limit(change.failureThreshold)}</dd>
      <dt>{t('unclearDevicesPause')}</dt><dd>{limit(change.ambiguityThreshold)}</dd>
      <dt>{t('settleDeadline')}</dt><dd>{t('secondsValue', { number: change.settleDeadlineSeconds })}</dd>
    </dl></SectionPanel>
    <Binding proposal={proposal} label={t('planDigest')} value={change.contractDigest} />
  </>;
}

/** What the approval is bound to: the proposal's own digest, and the digest of what it carries. */
function Binding({ proposal, label, value }: { proposal: AgentProposal; label: string; value: string }) {
  const { t } = useTranslation('approvals');
  return <SectionPanel title={t('approvalBinds')}><dl className="space-y-3">
    <dt>{t('digest')}</dt><dd><p className="font-mono break-all">{proposal.digest}</p><CopyToken value={proposal.digest} /></dd>
    <dt>{label}</dt><dd className="font-mono break-all">{value}</dd>
    <dt>{t('policyVersion')}</dt><dd>{proposal.policyVersion}</dd>
    <dt>{t('reasons')}</dt><dd><ul>{proposal.reasons.map(reason => <li key={reason}>{reason}</li>)}</ul></dd>
  </dl></SectionPanel>;
}

function IntentReview({ proposal }: { proposal: IntentAgentProposal }) {
  const { t } = useTranslation('approvals');
  const { token, name, description, spec, specDigest } = proposal.intent;
  return <>
    <SectionPanel title={t('action')}><dl className="space-y-3">
      <dt>{t('kind')}</dt><dd>{t(proposal.kind)}<p>{t('intentNotice')}</p></dd>
      <dt>{t('intentToken')}</dt><dd className="font-mono break-all">{token}</dd>
      <dt>{t('changeName')}</dt><dd><Revealed value={name} /></dd>
      {description && <><dt>{t('intentDescription')}</dt><dd><Revealed value={description} /></dd></>}
      <dt>{t('intentGroup')}</dt><dd className="font-mono break-all">{proposal.targets.join(', ')}</dd>
      <dt>{t('changeDevices')}</dt><dd>{proposal.targetCount}</dd>
      <dt>{t('intentSpec')}</dt><dd><pre className="whitespace-pre-wrap break-all"><Revealed value={JSON.stringify(JSON.parse(spec), null, 2)} /></pre></dd>
    </dl></SectionPanel>
    <Binding proposal={proposal} label={t('intentSpecDigest')} value={specDigest} />
  </>;
}
