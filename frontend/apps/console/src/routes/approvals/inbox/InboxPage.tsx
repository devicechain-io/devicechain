// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Everything that waits for this person's approval, in one list. The page only reads; a decision is made by
// the review it opens, through the area's own operation and under that area's own checks.

import '@/i18n/lazy/approvalsInbox';
import { Suspense, useId } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { RefreshCw } from 'lucide-react';
import { hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useQuery } from '@/lib/hooks/use-query';
import { readsWithoutStanding } from '@/lib/proposal-areas';
import { formatTime } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { PageShell } from '@/components/ui/page-shell';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorBoundary } from '@/components/ui/error-boundary';
import { LoadingState } from '@/components/ui/loading-state';
import { EmbeddedReview } from '../ReviewFrame';
import { UntrustedText } from '../UntrustedText';
import { ASSISTANT_CLIENT } from './awaits';
import { itemKey, parseChangeId, parseIntentId, SOURCE_OF, type ApprovalKind, type WaitingItem } from './model';
import { REVIEWS } from './reviews';
import { useWaiting } from './useWaiting';

const isKind = (value: string | null): value is ApprovalKind => !!value && Object.keys(REVIEWS).includes(value);
const openPath = (item: Pick<WaitingItem, 'kind' | 'id'>) =>
  `/approvals?kind=${item.kind}&id=${encodeURIComponent(item.id)}`;

export default function InboxPage() {
  const { t } = useTranslation('approvalsInbox');
  const { claims } = useAuth();
  const [params, setParams] = useSearchParams();
  const { ids, items, failed, limited, loading, settled, grants, sources, round, refresh } = useWaiting();
  const kind = params.get('kind');
  const id = params.get('id');
  const opened = isKind(kind) && id ? { kind, id } : null;
  const listed = opened && items.some(item => itemKey(item) === itemKey(opened));
  // A list that was cut short does not say whether an item still waits, so that one item is asked for.
  const source = opened && SOURCE_OF[opened.kind];
  const cutShort = !!source && limited.includes(source);
  const lookUp = !!opened && !listed && cutShort && !loading;
  const { current: found } = useQuery(
    async () => lookUp ? { item: await sources.find(s => s.id === source)?.find?.(opened.id) } : null, [lookUp, opened && itemKey(opened), grants]);
  const gone = settled && (cutShort ? found?.item === null : !source || !failed.includes(source));
  const readsProposals = !isScoped(claims) && (['agent:admin', 'alarm:write'].some(a => hasAuthority(claims, a)) || readsWithoutStanding(claims));
  const toggle = (item: WaitingItem | null) =>
    setParams(item ? { kind: item.kind, id: item.id } : {}, { replace: true });
  const row = (item: WaitingItem | null, target: Pick<WaitingItem, 'kind' | 'id'>) => {
    const open = !!opened && itemKey(opened) === itemKey(target);
    return <Row key={itemKey(target)} item={item} target={target} open={open} gone={gone} round={round}
      onToggle={() => toggle(open ? null : item)} onChanged={() => refresh()} />;
  };

  return <PageShell title={t('title')} titleAdornment={<Badge variant="secondary">{t('preview')}</Badge>} description={t('description')}
    action={<>
      {readsProposals && <Button asChild variant="outline"><Link to="/approvals/proposals">{t('allProposals')}</Link></Button>}
      {ids.length > 0 && <Button variant="outline" disabled={loading} onClick={() => refresh()}><RefreshCw />{t('refresh')}</Button>}
    </>}>
    <div className="space-y-4">
      {failed.length > 0 && <div role="alert" className="space-y-2 rounded-md border border-destructive p-4 text-sm">
        <p className="font-medium">{t('incomplete')}</p>
        <ul className="space-y-2">{failed.map(source => <li key={source} className="flex flex-wrap items-center gap-2">
          <span>{t('sourceFailed', { source: t(`source_${source}`) })}</span>
          <Button size="sm" variant="outline" onClick={() => refresh(source)}>{t('retry', { source: t(`source_${source}`) })}</Button>
        </li>)}</ul>
      </div>}
      {limited.length > 0 && <p role="note" className="text-sm text-muted-foreground">{t('limited')}</p>}
      {/* A review that was just decided, or that a sign-in returned to, stays open though it no longer waits. */}
      {(items.length > 0 || opened) && <ul key={grants} className="space-y-3">
        {/* One array, so the open review keeps its state when its item leaves the list. */}
        {[...(opened && !listed ? [row(found?.item ?? null, opened)] : []), ...items.map(item => row(item, item))]}
      </ul>}
      {ids.length === 0 ? !opened && <EmptyState description={t('nothingToApprove')} />
        : !settled ? <LoadingState description={t('loading')} />
        : items.length === 0 && failed.length === 0 && limited.length === 0 && <EmptyState description={t('empty')} />}
    </div>
  </PageShell>;
}

function Row({ item, target, open, gone, round, onToggle, onChanged }: {
  item: WaitingItem | null;
  target: Pick<WaitingItem, 'kind' | 'id'>;
  open: boolean;
  /** Its area answered, so an item missing from the list really is not waiting. */
  gone: boolean;
  round: number;
  onToggle: () => void;
  onChanged: () => void;
}) {
  const { t } = useTranslation('approvalsInbox');
  const headingId = useId();
  const { Component, path } = REVIEWS[target.kind];
  return <li aria-labelledby={headingId} className="rounded-md border bg-card p-4">
    <div className="flex flex-wrap items-start justify-between gap-3">
      <div className="min-w-0 flex-[1_1_18rem] space-y-1 text-sm">
        <h2 id={headingId} className="wrap-anywhere text-base font-semibold">
          {t(`kind_${target.kind}`)}: {item?.subject ?? parseIntentId(target.id)?.token ?? parseChangeId(target.id)?.profileToken ?? target.id}
        </h2>
        {item ? <Summary item={item} /> : gone && <p className="text-muted-foreground">{t('notWaiting')}</p>}
      </div>
      <div className="flex flex-wrap items-center gap-2">
        {path && <Button asChild variant="link"><Link to={path(target.id)}>{t('ownPage')}</Link></Button>}
        <Button data-shot="approval-review" variant={open ? 'outline' : 'default'} aria-expanded={open} aria-describedby={headingId} onClick={onToggle}>
          {t(open ? 'close' : 'review')}
        </Button>
      </div>
    </div>
    {item?.reason && !open && <div className="mt-3 text-sm">
      <p className="text-muted-foreground">{t('reason')}</p><UntrustedText value={item.reason} />
    </div>}
    {open && <div className="mt-4 border-t pt-4">
      <EmbeddedReview.Provider value={{ returnTo: openPath(target), round, onChanged }}>
        <ErrorBoundary><Suspense fallback={<LoadingState description={t('loading')} />}><Component id={target.id} /></Suspense></ErrorBoundary>
      </EmbeddedReview.Provider>
    </div>}
  </li>;
}

function Summary({ item }: { item: WaitingItem }) {
  const { t } = useTranslation('approvalsInbox');
  const { proposer, approvals, impact, note } = item;
  return <>
    <div className="flex flex-wrap items-center gap-2">
      {note && <Badge variant="outline">{t(`note_${note}`, { defaultValue: note })}</Badge>}
      {impact && <Badge variant={impact === 'DESTRUCTIVE' ? 'destructive' : impact === 'DISRUPTIVE' ? 'warning' : 'outline'}>{t(`impact_${impact}`, { defaultValue: impact })}</Badge>}
      {item.scope !== undefined && <span>{t('scope', { count: item.scope })}</span>}
      {approvals && <span>{t('approvals', approvals)}</span>}
    </div>
    <p>{proposer.client ? t('proposedByClient', { client: proposer.client === ASSISTANT_CLIENT ? t('assistantClient') : proposer.client, name: proposer.name }) : t('proposedBy', { name: proposer.name })}
      {proposer.client && !proposer.attested && <Badge variant="warning" className="ms-2">{t('unverified')}</Badge>}</p>
    <p className="text-muted-foreground">
      {item.createdAt && <>{t('since', { when: formatTime(item.createdAt) })} · </>}
      {item.deadline ? t(item.kind === 'protection-change' ? 'appliesAt' : 'expiresAt', { when: formatTime(item.deadline) }) : t('noExpiry')}
    </p>
  </>;
}
