// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { listAll } from '@/lib/api/list-all';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { FormDrawer } from '@/components/registry';
import { Button } from '@/components/ui/button';
import { FormField } from '@/components/ui/form-field';
import { MultiSelect } from '@/components/ui/multi-select';
import { ErrorBanner } from '@/components/ui/error-banner';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import type { ComboboxOption } from '@/components/ui/combobox';
import { useQuery } from '@/lib/hooks/use-query';
import { errorCode } from '@devicechain/client';
import { listCustomers } from '@/lib/api/customers';
import { listAccessScopeGroups } from '@/lib/api/device-management';
import { getDashboardSharing, shareDashboard, type DashboardShareTargets } from '@/lib/api/dashboards';
import { errMessage } from '@/routes/common';
import { useAuth } from '@/auth/AuthProvider';
import { mayWrite } from '@/lib/scope';
import { listDashboardShareLinks } from '@/lib/api/dashboard-share-links';
import { PublicDashboardLinks } from './PublicDashboardLinks';
import '@/i18n/lazy/dashboards';


// ShareDashboardDrawer picks the customers and groups of devices a dashboard is shared with.
// The members limited to those customers or groups can then list it and open its PUBLISHED
// version — never the draft — in the console and in the dashboard app. Sharing an
// unpublished dashboard is allowed and shows them nothing until it is published, which the
// drawer says. Only groups that are access scopes are offered: the server refuses any other,
// because no member can be limited to it.
export function ShareDashboardDrawer({
  token,
  name,
  trigger,
  onClose,
  onShared,
}: {
  token: string;
  name: string;
  trigger: HTMLButtonElement | null;
  onClose: () => void;
  onShared: (count: number) => void;
}) {
  const { t } = useTranslation('dashboards');
  return (
    <FormDrawer
      shot="dashboard-share"
      open
      onOpenChange={(open) => !open && onClose()}
      onCloseAutoFocus={(event) => {
        if (trigger?.isConnected) {
          event.preventDefault();
          trigger.focus();
        }
      }}
      title={t('shareTitle', { name })}
      description={t('sharePublishedDescription')}
    >
      <ShareForm token={token} onShared={onShared} />
    </FormDrawer>
  );
}

function ShareForm({ token, onShared }: { token: string; onShared: (count: number) => void }) {
  const { t } = useTranslation('dashboards');
  const { data: current, loading, error, refetch } = useQuery(() => getDashboardSharing(token), [token]);
  if (loading) return <LoadingState description={t('shareLoading')} />;
  if (error) return <ErrorState description={error} onRetry={refetch} />;
  if (current === null) return <ErrorState description={t('detailNotFound', { token })} />;
  return (
    <ShareEditor
      token={token}
      initial={current ?? { customers: [], groups: [], publishedVersion: null }}
      onShared={onShared}
    />
  );
}

function ShareEditor({
  token,
  initial,
  onShared,
}: {
  token: string;
  initial: DashboardShareTargets & { publishedVersion: number | null };
  onShared: (count: number) => void;
}) {
  const { t } = useTranslation('dashboards');
  const { claims } = useAuth();
  const publishedVersion = initial.publishedVersion;
  const canManageLinks = !!claims?.username && !!claims.tenant && claims.typ === 'access' && !claims.agentOrigin &&
    mayWrite(claims, 'dashboard:write') && mayWrite(claims, 'member:write');
  const checkPublicLinks = publishedVersion != null && canManageLinks;
  // Listing also checks the operator's tenant allowlist and the member's current standing.
  // Keep it independent of the signed-in sharing query so a refusal cannot break that form.
  const identity = [token, claims?.tenant, claims?.username];
  const { current: publicLinks } = useQuery(async () => {
    if (!checkPublicLinks) return null;
    try {
      return { available: true, links: await listDashboardShareLinks(token) } as const;
    } catch (err) {
      switch (errorCode(err)) {
        case 'SHARE_LINKS_DISABLED': return { available: false, reason: 'publicLinksDisabled' } as const;
        case 'FORBIDDEN': return { available: false, reason: 'publicLinksPermission' } as const;
        default: return { available: false, reason: 'publicLinksUnavailable' } as const;
      }
    }
  }, [checkPublicLinks], identity);
  const [customers, setCustomers] = useState<string[]>(initial.customers);
  const [groups, setGroups] = useState<string[]>(initial.groups);
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const { current: customerPage, error: customersError } = useQuery(() => listAll(page => listCustomers(page)), []);
  const { current: accessGroups, error: groupsError } = useQuery(listAccessScopeGroups, []);
  const customerOptions = useMemo<ComboboxOption[]>(() => {
    const known = (customerPage?.results ?? []).map((c) => ({ value: c.token, label: c.name || c.token }));
    const extra = customers.filter((s) => !known.some((k) => k.value === s)).map((s) => ({ value: s }));
    return [...known, ...extra];
  }, [customerPage, customers]);
  const groupOptions = useMemo<ComboboxOption[]>(() => {
    const known = (accessGroups ?? []).map((g) => ({ value: g.token, label: g.name || g.token }));
    // A group already shared with stays shown, so it can be removed; saving it while it is
    // no longer an access scope is refused, and the message says why.
    const extra = groups.filter((s) => !known.some((k) => k.value === s)).map((s) => ({ value: s }));
    return [...known, ...extra];
  }, [accessGroups, groups]);

  const save = async () => {
    setFormError(null);
    setBusy(true);
    try {
      const shared = await shareDashboard(token, { customers, groups });
      onShared(shared.customers.length + shared.groups.length);
    } catch (err) {
      setFormError(errorCode(err) === 'NOT_FOUND' ? t('shareTargetMissing') : errMessage(err));
      setBusy(false);
    }
  };

  const signedInForm = (
    <div className="space-y-4">
      <p className="text-sm text-muted-foreground">{t('shareDescription')}</p>
      {customersError && <p role="alert" className="text-sm text-destructive">{customersError}</p>}
      {groupsError && <p role="alert" className="text-sm text-destructive">{groupsError}</p>}
      {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}
      {publishedVersion == null && <p className="text-sm text-muted-foreground">{t('shareNotPublished')}</p>}
      <FormField label={t('shareCustomersLabel')} htmlFor="share-customers" description={t('shareCustomersDescription')}>
        <MultiSelect
          id="share-customers"
          options={customerOptions}
          value={customers}
          onChange={setCustomers}
          placeholder={t('shareCustomersPlaceholder')}
          searchPlaceholder={t('shareCustomersSearchPlaceholder')}
          emptyMessage={t('shareCustomersEmpty')}
        />
      </FormField>
      <FormField label={t('shareGroupsLabel')} htmlFor="share-groups" description={t('shareGroupsDescription')}>
        <MultiSelect
          id="share-groups"
          options={groupOptions}
          value={groups}
          onChange={setGroups}
          placeholder={t('shareGroupsPlaceholder')}
          searchPlaceholder={t('shareGroupsSearchPlaceholder')}
          emptyMessage={t('shareGroupsEmpty')}
        />
      </FormField>
      <Button onClick={save} loading={busy} disabled={busy}>
        {t('shareSave')}
      </Button>
    </div>
  );

  if (publishedVersion != null && canManageLinks && publicLinks?.available) {
    return (
      <Tabs defaultValue="signed-in">
        <TabsList aria-label={t('shareMethods')}>
          <TabsTrigger value="signed-in">{t('shareSignedIn')}</TabsTrigger>
          <TabsTrigger value="public-link">{t('publicLink')}</TabsTrigger>
        </TabsList>
        <TabsContent value="signed-in">{signedInForm}</TabsContent>
        <TabsContent value="public-link" forceMount className="data-[state=inactive]:hidden">
          <PublicDashboardLinks
            token={token}
            version={publishedVersion}
            initialLinks={publicLinks.links}
            customers={initial.customers}
            customerOptions={customerOptions}
          />
        </TabsContent>
      </Tabs>
    );
  }

  const reason = !canManageLinks ? 'publicLinksPermission' : publicLinks?.reason;
  return (
    <div className="space-y-4">
      {signedInForm}
      {publishedVersion != null && reason && <p className="text-sm text-muted-foreground">{t(reason)}</p>}
    </div>
  );
}
