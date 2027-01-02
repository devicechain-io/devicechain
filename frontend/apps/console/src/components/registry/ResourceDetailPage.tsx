// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useLocation, useNavigate, useParams } from 'react-router-dom';
import { Trash2 } from 'lucide-react';
import { PageShell } from '@/components/ui/page-shell';
import { PendingPage } from '@/components/ui/pending-page';
import { CopyToken } from '@/components/ui/copy-token';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { TypeCapsule } from '@/components/TypeCapsule';
import { Button } from '@/components/ui/button';
import { FreshEditor, QueryBoundary } from '@/components/ui/query-boundary';
import { useToast } from '@/components/ui/toast';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { useQuery } from '@/lib/hooks/use-query';
import { errMessage } from '@/routes/common';
import type { RegistryResource } from '@/components/registry/types';
import { useAuth } from '@/auth/AuthProvider';
import { hasAuthority, isScoped } from '@devicechain/client';
import { recordName, quotedRecord } from '@/lib/record-name';
import '@/i18n/lazy/entities';

const BASIC = 'basic';

// Generic detail page: loads the entity by token, frames it with a header toolbar
// (Back + Delete), renders the resource's form, and appends any extra panels
// (e.g. device state + events). Delete surfaces the backend message (including a
// referential-integrity refusal) and only navigates away on success.
export function ResourceDetailPage<T>({ resource }: { resource: RegistryResource<T> }) {
  // A different entity must remount draft-owning forms and tabs.
  const { token } = useParams<{ token: string }>();
  return <ResourceDetail key={JSON.stringify([resource.basePath, token])} resource={resource} />;
}

function ResourceDetail<T>({ resource }: { resource: RegistryResource<T> }) {
  const { t } = useTranslation(['entities', 'common']);
  const { claims } = useAuth();
  // Resolve one of this family's noun-bearing strings by its fixed suffix.
  const e = (suffix: string, opts: Record<string, unknown> = {}) =>
    t(`entities:${resource.i18nKey}${suffix}`, opts);
  // The router hands the param over already decoded. Decoding it again turned a token
  // holding a '%' into a different token, or threw on one such as "a%zz".
  const token = useParams<{ token: string }>().token ?? '';
  const navigate = useNavigate();
  const { toast } = useToast();
  const confirm = useConfirm();
  // A link may name the tab to open (`?tab=`), also one followed from this page.
  const { search, key: visit } = useLocation();
  const linked = new URLSearchParams(search).get('tab');
  const [open, setOpen] = useState({ visit: '', tab: '' });
  if (linked && open.visit !== visit) setOpen({ visit, tab: linked });

  const query = useQuery(
    () => resource.load(token),
    [resource.basePath, token],
    [resource.basePath, token],
  );
  const { data: item, refetch: reload } = query;
  // A tab that cannot be asked about stays away, as it does on an instance without it.
  const { current: offered } = useQuery(async () => {
    const asked = await Promise.all((resource.detailTabs ?? []).map(async (tab) => (await tab.offered?.(claims).catch(() => false)) && tab.value));
    return asked.filter(Boolean);
  }, [resource.basePath, claims?.tenant, isScoped(claims)]);

  // Only take over the whole page on the FIRST load / hard error. useQuery keeps the
  // prior data and flips loading during a background refetch (e.g. a tab calling
  // reload after publish); blanking the page then would unmount the tab bar and
  // bounce the user back to "Basic". While data is present, refetches update in place.
  if (!item) return <PendingPage id={token} query={query} banner={resource.banner} />;

  const record = { token, name: resource.nameOf?.(item) };

  const remove = async () => {
    if (
      !(await confirm({
        title: e('DeleteTitle'),
        description: e('RemoveConfirm', { token: quotedRecord(record) }),
        confirmLabel: t('common:delete'),
      }))
    )
      return;
    try {
      // A delete the server declined (false, no error) leaves the row in place.
      if ((await resource.remove(token)) === false) {
        toast(t('common:notDeletedToast', { token: recordName(record) }), 'error');
        reload();
        return;
      }
      toast(e('DeletedToast', { token: recordName(record) }));
      navigate(resource.basePath);
    } catch (err) {
      toast(errMessage(err), 'error');
    }
  };

  const form = (
    <FreshEditor query={query}>
      <SectionPanel>
        {resource.renderForm(item, (m) => {
          toast(m);
          reload();
        })}
      </SectionPanel>
    </FreshEditor>
  );
  // Detail tabs beside "Basic": the N-tab list wins (device profiles), else the
  // legacy single labelled extra (a group's Members, a type's Appearance).
  const extraTabs: { value: string; label: string; content: ReactNode }[] = resource.detailTabs
    ? resource.detailTabs.filter((tab) => (!tab.requires || hasAuthority(claims, tab.requires)) && (!tab.offered || offered?.includes(tab.value))).map((tab) => ({
        value: tab.value,
        label: t(tab.label),
        content: tab.render(item, reload),
      }))
    : (() => {
        const extra = resource.renderDetailExtra?.(item, reload);
        return extra
          ? [
              {
                value: 'extra',
                label: resource.detailExtraLabel ? t(resource.detailExtraLabel) : t('common:moreTab'),
                content: extra,
              },
            ]
          : [];
      })();
  const name = resource.nameOf?.(item);
  const heading = name || token;
  const type = resource.typeOf?.(item);

  return (
    <PageShell
      title={heading}
      titleAdornment={name ? <CopyToken value={token} /> : undefined}
      banner={resource.banner}
      // The token is the title-line chip now; the description row carries only the type
      // (when the entity has one), so it is omitted entirely when there is none.
      description={
        type ? (
          <div className="flex flex-wrap items-center gap-2">
            <TypeCapsule appearance={type} />
          </div>
        ) : undefined
      }
      action={<>
        {resource.renderHeaderAction?.(item)}
        {resource.removable?.(item) !== false && <Button variant="destructive" size="sm" onClick={remove}>
          <Trash2 size={14} /> {t('common:delete')}
        </Button>}
      </>}
    >
      {/* The form always lives under a "Basic" tab; any labelled extras (a group's
          Members, a profile's Metrics/Commands/Alarm Rules/Versions) become tabs
          beside it. */}
      {resource.renderDetailNotice?.(item)}
      <QueryBoundary query={query}>
      <Tabs value={extraTabs.some(({ value }) => value === open.tab) ? open.tab : BASIC} onValueChange={(tab) => setOpen({ visit, tab })}>
        <TabsList>
          <TabsTrigger value="basic">{t('common:basicTab')}</TabsTrigger>
          {extraTabs.map((tab) => (
            <TabsTrigger key={tab.value} value={tab.value}>
              {tab.label}
            </TabsTrigger>
          ))}
        </TabsList>
        <TabsContent value="basic">{form}</TabsContent>
        {extraTabs.map((tab) => (
          <TabsContent key={tab.value} value={tab.value}>
            {tab.content}
          </TabsContent>
        ))}
      </Tabs>
      </QueryBoundary>
    </PageShell>
  );
}
