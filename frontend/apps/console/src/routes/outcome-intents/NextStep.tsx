// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { ErrorBanner } from '@/components/ui/error-banner';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import { getOutcomeReviewPolicy, prepareOutcomeExecution, requestOutcomeReview, type OutcomePublication } from '@/lib/api/outcome-intents';
import type { OutcomeRun } from '@/lib/api/outcome-runs';
import { formatDateTime, formatNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { Digest } from '@/routes/approvals/ReviewFrame';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { outcomeAccess } from './access';
import { useOutcomeAction, type PreviewState } from './action';
import { RuleSummary } from './parts';
import { isOpen, rawDigest, stopKey, trialEnds, trialMissing, type Stage } from './state';

interface Props {
  row: OutcomePublication;
  stage: Stage;
  /** The runs of this version. */
  runs: OutcomeRun[];
  /** The runs could not be read at all. Otherwise an unknown stage comes from a history read in part. */
  runsFailed: boolean;
  /** The answer on screen is the latest one. Nothing is asked for or started from an older one. */
  settled: boolean;
  preview: PreviewState;
  onDone: () => void;
}

/** What is said after each action: catalog keys. */
const SAID = { prepared: 'prepared', asked: 'reviewAsked', withdrawn: 'reviewWithdrawn' } as const;
type Said = typeof SAID[keyof typeof SAID];

/** What this version waits for, and the one action that moves it on. */
export function NextStep({ row, stage, runs, runsFailed, settled, preview, onDone }: Props) {
  const { t } = useTranslation('outcomeIntents');
  const { claims } = useAuth();
  const access = outcomeAccess(claims);
  const action = useOutcomeAction();
  const [message, setMessage] = useState<{ key: Said; stage: Stage }>();
  const path = `/outcome-intents/${encodeURIComponent(row.token)}?version=${row.version}`;
  const send = (act: () => Promise<Said>) => action.run(async () => { const key = await act(); setMessage({ key, stage }); onDone(); });
  const blocked = !settled || action.busy || preview === 'upgrade' || preview === 'checking';
  const offer = row.approval && runs.find(run => run.reviewDigest === rawDigest(row.approval!.digest));
  // What is offered or awaited here can be refused as a whole. That is said first.
  const offers = stage === 'inReview' || stage === 'approved' && access.prepare || stage === 'reviewable' && access.write;

  let body: ReactNode;
  // Nothing is said about the version itself while something may be running.
  if (stage === 'unknown') body = <Notice tone="error" title={t('runsUnknownTitle')}><p>{t(runsFailed ? 'runsUnknown' : 'runsLimited')}</p></Notice>;
  else if (stage === 'due') body = <><p>{t('activeText')}</p><p>{t('dueText', { when: formatDateTime(runs.find(isOpen)?.confirmedUntil) })}</p></>;
  else if (stage === 'active') body = <><p>{t('activeText')}</p><p>{t('activeUntil', { when: formatDateTime(runs.find(isOpen)?.confirmedUntil) })}</p></>;
  else if (stage === 'awaiting' || stage === 'lapsed' || stage === 'retired') body = <p>{t(`${stage}Text`)}</p>;
  else if (stage === 'inReview') body = <>
    <p>{t('inReviewText', { done: formatNumber(row.approval!.reviewers.length), required: formatNumber(row.reviewedEvidence?.requiredApprovals ?? 1), when: formatDateTime(row.approval!.reviewBy) })}</p>
    {/* The inbox is empty while outcome intents are switched off. */}
    {preview === 'on' && <p><Link className="text-primary underline" to="/approvals">{t('openApprovals')}</Link></p>}
  </>;
  else if (stage === 'approved') body = <>
    <p>{t('approvedText', { when: formatDateTime(row.approval!.expiresAt) })}</p>
    <p>{t('startLater')}</p>
    {access.prepare ? <Button disabled={blocked} onClick={() => void send(async () => { await prepareOutcomeExecution(row.token, row.version, row.approval!.digest); return SAID.prepared; })}>{t('prepare')}</Button> : <p className="text-muted-foreground">{t('prepareNeeds')}</p>}
  </>;
  else if (stage === 'offered' && offer) body = <>
    <p>{t('offeredText')}</p>
    <p>{t('startLater')}</p>
    <p>{t('termsDigest')} <Digest value={offer.termsDigest} /></p>
    {offer.spec !== row.spec && <RuleSummary spec={offer.spec} />}
  </>;
  else body = <TrialStep row={row} stopped={stage === 'stopped' ? newest(runs) : undefined} blocked={blocked} mayAsk={access.write}
    // The same evidence answers the review already stored for it, also one that was refused or has ended.
    ask={digest => send(async () => ['REVOKED', 'EXPIRED'].includes((await requestOutcomeReview(row.token, row.version, digest)).state) ? SAID.withdrawn : SAID.asked)} />;

  return <SectionPanel title={t('nextStep')}>
    <div className="space-y-3 text-sm">
      {preview === 'upgrade' && !row.retired && <Notice><p>{t('previewUpgrade')}</p></Notice>}
      {preview === 'unknown' && offers && <Notice><p>{t('previewUnknown')}</p></Notice>}
      {body}
      {action.failure && <ErrorBanner message={action.failure} />}
      {action.stepUp && <StepUpPrompt path={path} />}
      {message?.stage === stage && <p role="status">{t(message.key)}</p>}
    </div>
  </SectionPanel>;
}

const newest = (runs: OutcomeRun[]) => runs.filter(run => run.startedAt).sort((a, b) => Date.parse(b.startedAt!) - Date.parse(a.startedAt!))[0];

/** The trial: what is still missing, and the request for a review once nothing is. */
function TrialStep({ row, stopped, blocked, mayAsk, ask }: {
  row: OutcomePublication; stopped?: OutcomeRun; blocked: boolean; mayAsk: boolean; ask: (digest: string) => Promise<void>;
}) {
  const { t } = useTranslation('outcomeIntents');
  const { trial, evidenceDigest: digest } = row;
  const missing = trial ? trialMissing(trial) : [];
  // The tenant's own switch is the one thing the trial does not name.
  const askPolicy = !!trial && !missing.length && !digest;
  const policy = useQuery(() => askPolicy ? getOutcomeReviewPolicy() : Promise.resolve(null), [askPolicy]);
  return <>
    {stopped && <><p>{t('stoppedText')} {t(stopKey(stopped.stopCode))}</p><p>{t('stoppedAgain')}</p></>}
    {missing[0] !== 'refused' && <p>{t('trialOnly')}</p>}
    {!trial ? <p>{t('trialUnread')}</p> : missing.length > 0 ? <>
      <p className="font-medium">{t(missing[0] === 'refused' ? 'trialEnded' : 'stillMissing')}</p>
      <ul className="list-disc space-y-1 ps-5">{missing.map(what => <li key={what}>{t(`missing_${what}`, {
        when: formatDateTime(new Date(trialEnds(trial))), covered: formatNumber(trial.coveredMinutes), gap: formatNumber(trial.longestGapMinutes),
      })}{what === 'refused' && trial.refusal && ` ${t(stopKey(trial.refusal))}`}</li>)}</ul>
    </> : <p>{t(digest ? 'trialComplete' : policy.data?.enabled === false ? 'missing_policy' : 'missing_unknown')}</p>}
    {digest && (mayAsk ? <Button disabled={blocked} onClick={() => void ask(digest)}>{t('askReview')}</Button>
      : <p className="text-muted-foreground">{t('askNeeds')}</p>)}
  </>;
}
