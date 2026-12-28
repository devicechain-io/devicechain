// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Copy } from 'lucide-react';
import { errorCode, GraphQLRequestError } from '@devicechain/client';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import type { ComboboxOption } from '@/components/ui/combobox';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { Select, SelectItem } from '@/components/ui/select';
import {
  createDashboardShareLink,
  listDashboardShareLinks,
  revokeDashboardShareLink,
  shareLinkPageSize,
  type PublicDashboardLink,
} from '@/lib/api/dashboard-share-links';
import { formatTime } from '@/lib/utils';
import '@/i18n/lazy/dashboards';

const lifetimes = [
  ['300', 'publicLinkFiveMinutes'],
  ['3600', 'publicLinkOneHour'],
  ['86400', 'publicLinkOneDay'],
  ['604800', 'publicLinkSevenDays'],
] as const;

const chartChanges = [
  ['chart type', 'publicLinkUseLine'],
  ['period comparison', 'publicLinkClearComparison'],
  ['device grouping', 'publicLinkUseMeasurement'],
  ['bucket statistic', 'publicLinkUseAverage'],
  ['bucket width', 'publicLinkUseAutomaticWidth'],
] as const;

function issuanceError(err: unknown, t: ReturnType<typeof useTranslation<'dashboards'>>['t']): string {
  const code = errorCode(err);
  if (code === 'SHARE_LINKS_DISABLED') return t('publicLinksDisabled');
  if (code === 'FORBIDDEN') return t('publicLinksPermission');
  // Only display the service's validation refusals. Other errors can carry a partial
  // mutation result or transport details, which must never enter an error surface.
  if (code !== 'INVALID_VALUE' || !(err instanceof GraphQLRequestError)) return t('publicLinkCreateError');
  const { message } = err;
  const change = chartChanges.find(([option]) => message.endsWith(`uses a ${option} that a public link cannot show`));
  if (change) return `${message} ${t(change[1])}`;
  if (message.includes(' is a fleet total, which totals what a signed-in viewer may see')) {
    return `${message} ${t('publicLinkReplaceFleetTotal')}`;
  }
  return message;
}

export function PublicDashboardLinks({
  token,
  version,
  initialLinks,
  customers,
  customerOptions,
}: {
  token: string;
  version: number;
  initialLinks: PublicDashboardLink[];
  customers: string[];
  customerOptions: ComboboxOption[];
}) {
  const { t } = useTranslation('dashboards');
  const confirm = useConfirm();
  const [links, setLinks] = useState(initialLinks);
  const [offset, setOffset] = useState(initialLinks.length);
  const [hasMore, setHasMore] = useState(initialLinks.length === shareLinkPageSize);
  const [customer, setCustomer] = useState(customers.length === 1 ? customers[0] : '');
  const [lifetime, setLifetime] = useState('86400');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [issuedUrl, setIssuedUrl] = useState<string | null>(null);
  const issueRequest = useRef<AbortController | null>(null);
  const createButton = useRef<HTMLButtonElement>(null);
  useEffect(() => () => issueRequest.current?.abort(), []);

  const customerName = (value: string) => customerOptions.find((option) => option.value === value)?.label ?? value;

  const issue = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (!customers.includes(customer) || busy || issuedUrl) return;
    const request = new AbortController();
    issueRequest.current = request;
    setBusy(true);
    setError(null);
    try {
      const { link, credential } = await createDashboardShareLink({
        dashboardToken: token,
        customerToken: customer,
        version,
        expiresInSeconds: Number(lifetime),
      }, request.signal);
      if (request.signal.aborted) return;
      setLinks((rows) => [link, ...rows]);
      setOffset((previous) => previous + 1);
      setIssuedUrl(`${window.location.origin}/dash/share.html#${encodeURIComponent(credential)}`);
    } catch (err) {
      if (!request.signal.aborted) setError(issuanceError(err, t));
    } finally {
      issueRequest.current = null;
      setBusy(false);
    }
  };

  const revoke = async (id: string) => {
    if (!(await confirm({
      title: t('publicLinkRevokeTitle'),
      description: t('publicLinkRevokeConfirm'),
      confirmLabel: t('publicLinkRevoke'),
    }))) return;
    setBusy(true);
    setError(null);
    try {
      const revoked = await revokeDashboardShareLink(id);
      setLinks((rows) => rows.map((link) => link.id === id ? revoked : link));
    } catch {
      setError(t('publicLinkRevokeError'));
    } finally {
      setBusy(false);
    }
  };

  const loadMore = async () => {
    setBusy(true);
    setError(null);
    try {
      const next = await listDashboardShareLinks(token, offset);
      setLinks((rows) => [...rows, ...next.filter((link) => !rows.some((row) => row.id === link.id))]);
      setOffset(offset + next.length);
      setHasMore(next.length === shareLinkPageSize);
    } catch {
      setError(t('publicLinkListError'));
    } finally {
      setBusy(false);
    }
  };

  return (
    <div className="min-w-0 space-y-5">
      <p className="text-sm text-muted-foreground">{t('publicLinkDescription', { version })}</p>
      {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
      {issuedUrl ? (
        <IssuedLink url={issuedUrl} onDone={() => {
          setIssuedUrl(null);
          requestAnimationFrame(() => createButton.current?.focus());
        }} />
      ) : customers.length === 0 ? (
        <p className="text-sm text-muted-foreground">{t('publicLinkNeedsCustomer')}</p>
      ) : (
        <form className="space-y-3 rounded-md border border-border p-4" onSubmit={issue}>
          <FormRow>
            <FormField label={t('publicLinkCustomer')} htmlFor="public-link-customer">
              <Select id="public-link-customer" value={customer} onChange={setCustomer} placeholder={t('publicLinkChooseCustomer')} disabled={busy}>
                {customers.map((value) => <SelectItem key={value} value={value}>{customerName(value)}</SelectItem>)}
              </Select>
            </FormField>
            <FormField label={t('publicLinkExpiresIn')} htmlFor="public-link-expiry">
              <Select id="public-link-expiry" value={lifetime} onChange={setLifetime} disabled={busy}>
                {lifetimes.map(([value, label]) => <SelectItem key={value} value={value}>{t(label)}</SelectItem>)}
              </Select>
            </FormField>
          </FormRow>
          <Button ref={createButton} type="submit" disabled={busy || !customer}>{t('publicLinkCreate')}</Button>
        </form>
      )}
      <section className="space-y-2" aria-labelledby="public-link-list">
        <h3 id="public-link-list" className="text-sm font-semibold">{t('publicLinkExisting')}</h3>
        {links.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t('publicLinkEmpty')}</p>
        ) : (
          <ul className="divide-y divide-border rounded-md border border-border">
            {links.map((link) => {
              const expired = Date.parse(link.expiresAt) <= Date.now();
              const active = !link.revokedAt && !expired;
              const label = customerName(link.customerToken);
              return (
                <li key={link.id} className="space-y-2 p-3">
                  <div className="flex flex-wrap items-start justify-between gap-2">
                    <div className="min-w-0 break-words text-sm font-medium">{label}</div>
                    <Badge variant={active ? 'success' : 'secondary'}>
                      {link.revokedAt ? t('publicLinkState_revoked') : expired ? t('publicLinkState_expired') : t('publicLinkState_active')}
                    </Badge>
                  </div>
                  <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs">
                    <dt className="text-muted-foreground">{t('publicLinkVersion')}</dt>
                    <dd>{link.version}</dd>
                    <dt className="text-muted-foreground">{t('publicLinkCreated')}</dt>
                    <dd><time dateTime={link.createdAt}>{formatTime(link.createdAt)}</time></dd>
                    <dt className="text-muted-foreground">{t('publicLinkExpires')}</dt>
                    <dd><time dateTime={link.expiresAt}>{formatTime(link.expiresAt)}</time></dd>
                  </dl>
                  {active && (
                    <Button variant="outline" size="sm" disabled={busy} onClick={() => void revoke(link.id)}>
                      {t('publicLinkRevoke')}
                    </Button>
                  )}
                </li>
              );
            })}
          </ul>
        )}
        {hasMore && <Button variant="outline" disabled={busy} onClick={loadMore}>{t('publicLinkLoadMore')}</Button>}
      </section>
    </div>
  );
}

function IssuedLink({ url, onDone }: { url: string; onDone: () => void }) {
  const { t } = useTranslation('dashboards');
  const [copyStatus, setCopyStatus] = useState<'copied' | 'failed' | null>(null);
  const copyButton = useRef<HTMLButtonElement>(null);
  useEffect(() => { copyButton.current?.focus(); }, []);
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(url);
      setCopyStatus('copied');
    } catch {
      setCopyStatus('failed');
    }
  };

  return (
    <div className="space-y-3 rounded-md border border-border bg-muted/40 p-4">
      <p className="text-sm font-semibold">{t('publicLinkReady')}</p>
      <p className="text-sm text-muted-foreground">{t('publicLinkOnce')}</p>
      <code dir="ltr" data-testid="issued-public-link" className="block select-all rounded-md border border-border bg-background p-2 text-xs [overflow-wrap:anywhere]">{url}</code>
      <div className="flex flex-wrap gap-2">
        <Button ref={copyButton} onClick={copy}><Copy size={14} /> {t('publicLinkCopy')}</Button>
        <Button variant="outline" onClick={onDone}>{t('publicLinkDone')}</Button>
      </div>
      {copyStatus && <p role="status" className="text-sm">{t(copyStatus === 'copied' ? 'publicLinkCopied' : 'publicLinkCopyError')}</p>}
    </div>
  );
}
