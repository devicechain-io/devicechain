// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One SAML connection: what to enter at the provider, what is trusted of it, how people have to
// authenticate, its email domains, the accounts linked to it, and enable / disable / delete.
//
// 🔴 A PERSON DECIDES WHAT IS TRUSTED. Whatever came with the metadata is shown as waiting until
// somebody ticks that they checked it, and every approval sends the revision ON SCREEN: the
// server refuses when anything changed since. A refusal re-reads the page, or it would offer the
// same outdated revision again.
//
// While the Preview is switched off everything that adds trust is off and says why, and
// everything that takes access away works.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useParams } from 'react-router-dom';
import { Power, PowerOff, Trash2 } from 'lucide-react';
import {
  addSamlDomain,
  deleteSamlConnection,
  disableSamlConnection,
  enableSamlConnection,
  getSamlConnection,
  getSsoPreviews,
  removeSamlDomain,
  type SamlConnection,
} from '@/lib/api/saml-connections';
import { useQuery, type QueryState } from '@/lib/hooks/use-query';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { CopyToken } from '@/components/ui/copy-token';
import { ErrorBanner } from '@/components/ui/error-banner';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { PendingPage } from '@/components/ui/pending-page';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useToast } from '@/components/ui/toast';
import { recordName } from '@/lib/record-name';
import { StatusBadge, useReload } from '@/routes/common';
import { idpErrorMessage } from './idpError';
import { IDENTITY_PROVIDERS_BASE } from './paths';
import { AccountsPanel, AuthnContextsPanel, ProviderSetupPanel } from './SamlPanels';
import { SAML_SWITCH } from './SamlConnections';
import { samlMissing } from './samlForm';
import { SamlTrustPanel } from './SamlTrustPanel';
import { DomainsPanel } from './ServedPanels';
import '@/i18n/lazy/identityProviders';

export default function SamlConnectionPage() {
  const token = useParams<{ token: string }>().token ?? '';
  const [version, reload] = useReload();
  const query = useQuery(
    () => Promise.all([getSamlConnection(token), getSsoPreviews()]).then(([c, previews]) => c && { c, on: previews.saml }),
    [token, version],
    [token],
  );
  if (!query.data) return <PendingPage id={token} query={query} banner="dashboard" />;
  return <Editor key={token} connection={query.data.c} on={query.data.on} query={query} onChanged={reload} />;
}

/** What every panel is given: `run` acts, says so and re-reads; `off` is why trust cannot be added. */
export interface SamlPanelProps {
  connection: SamlConnection;
  locked: boolean;
  off: string | null;
  run: (act: () => Promise<unknown>, done: string) => Promise<boolean>;
}

function Editor({ connection: c, on, query, onChanged }: {
  connection: SamlConnection;
  on: boolean;
  query: QueryState<unknown>;
  onChanged: () => void;
}) {
  const { t } = useTranslation('identityProviders');
  const { toast } = useToast();
  const confirm = useConfirm();
  const navigate = useNavigate();
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const locked = busy || query.loading;
  const off = on ? null : t('samlOff', { setting: SAML_SWITCH });
  const missing = samlMissing(c);
  const cannotEnable = off ?? (missing.length > 0 ? t('samlNotReady') : null);

  const run: SamlPanelProps['run'] = async (act, done) => {
    setError(null);
    setBusy(true);
    try {
      await act();
      toast(done);
      return true;
    } catch (err) {
      setError(idpErrorMessage(err, t));
      return false;
    } finally {
      setBusy(false);
      onChanged();
    }
  };

  const disable = async () => {
    const question = { title: t('disableTitle'), description: t('disableDescription', { name: recordName(c) }), confirmLabel: t('disableButton') };
    if (await confirm(question)) await run(() => disableSamlConnection(c.token), t('disabledToast'));
  };
  const remove = async () => {
    const question = { title: t('deleteTitle'), description: t('samlDeleteDescription', { name: recordName(c) }) };
    if (!(await confirm(question))) return;
    if (await run(() => deleteSamlConnection(c.token), t('deletedToast', { token: recordName(c) }))) navigate(IDENTITY_PROVIDERS_BASE);
  };

  // Drafts start from what the server holds, so they start again whenever that changes.
  const contentKey = JSON.stringify(c);
  const panel = { connection: c, locked, off, run };
  return (
    <PageShell
      query={query}
      title={recordName(c)}
      titleAdornment={c.name ? <CopyToken value={c.token} /> : undefined}
      description={
        <div className="flex flex-wrap items-center gap-2">
          <StatusBadge enabled={c.enabled} />
          <Badge variant="secondary">{t('samlBadge')}</Badge>
          <Badge variant="outline">{c.tenant ?? t('samlTenantGone')}</Badge>
        </div>
      }
      action={
        <>
          {c.enabled ? (
            <Button variant="outline" size="sm" disabled={locked} onClick={() => void disable()}>
              <PowerOff size={14} /> {t('disableButton')}
            </Button>
          ) : (
            <Button
              variant="outline"
              size="sm"
              disabled={locked || cannotEnable != null}
              disabledReason={cannotEnable}
              onClick={() => void run(() => enableSamlConnection(c.token, c.trustRevision), t('enabledToast'))}
            >
              <Power size={14} /> {t('enableButton')}
            </Button>
          )}
          <Button variant="destructive" size="sm" disabled={locked} onClick={() => void remove()}>
            <Trash2 size={14} /> {t('common:delete')}
          </Button>
        </>
      }
    >
      <div className="space-y-4">
        {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
        {off && <Notice title={t('samlOffTitle')}>{off}</Notice>}
        {c.tenant == null ? (
          <Notice tone="error">{t('samlTenantGoneDescription')}</Notice>
        ) : (
          missing.length > 0 && (
            <Notice title={t('samlMissingTitle')}>
              <ul className="list-disc space-y-1 ps-4">
                {missing.map((key) => (
                  <li key={key}>{t(key)}</li>
                ))}
              </ul>
            </Notice>
          )
        )}
        <Tabs defaultValue="setup">
          <TabsList>
            <TabsTrigger value="setup">{t('samlSetupTab')}</TabsTrigger>
            <TabsTrigger value="trust">{t('samlTrustTab')}</TabsTrigger>
            <TabsTrigger value="contexts">{t('samlContextsTab')}</TabsTrigger>
            <TabsTrigger value="domains">{t('domainsTab')}</TabsTrigger>
            <TabsTrigger value="accounts">{t('samlAccountsTab')}</TabsTrigger>
          </TabsList>
          <TabsContent value="setup" className="pt-4">
            <ProviderSetupPanel token={c.token} />
          </TabsContent>
          <TabsContent value="trust" className="pt-4">
            <SamlTrustPanel key={contentKey} {...panel} />
          </TabsContent>
          <TabsContent value="contexts" className="pt-4">
            <AuthnContextsPanel key={contentKey} {...panel} />
          </TabsContent>
          <TabsContent value="domains" className="pt-4">
            <DomainsPanel
              key={contentKey}
              connection={c}
              reading={locked}
              onChanged={onChanged}
              api={{ add: addSamlDomain, remove: removeSamlDomain }}
              addDisabledReason={off}
            />
          </TabsContent>
          <TabsContent value="accounts" className="pt-4">
            <AccountsPanel {...panel} />
          </TabsContent>
        </Tabs>
      </div>
    </PageShell>
  );
}
