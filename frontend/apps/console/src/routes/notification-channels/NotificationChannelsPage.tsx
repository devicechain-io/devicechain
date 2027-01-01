// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The notification-channel list: the delivery endpoints (email, webhook, Slack, Microsoft
// Teams, PagerDuty) a notification policy routes alarms through. Create and edit share one
// drawer form; the credential is write-only, so an edit shows only whether one is stored and
// replaces it only when a new one is typed.

import '@/i18n/lazy/deviceProfiles';
import { readSmsPreview } from '@/lib/api/sms';
import { SmsAttempts, SmsFields } from './SmsFields';
import { useState } from 'react';
import { Plus, Trash2 } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useQuery } from '@/lib/hooks/use-query';
import {
  createNotificationChannel,
  deleteNotificationChannel,
  listNotificationChannelRecords,
  listNotificationChannelTypes,
  updateNotificationChannel,
  type NotificationChannelRecord,
} from '@/lib/api/notifications';
import { PageShell } from '@/components/ui/page-shell';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { Input } from '@/components/ui/input';
import { Textarea } from '@/components/ui/textarea';
import { FormField } from '@/components/ui/form-field';
import { IdField } from '@/components/ui/id-field';
import { ErrorBanner } from '@/components/ui/error-banner';
import { HintText } from '@/components/ui/hint-text';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { Pagination } from '@/components/ui/pagination';
import { Select, SelectItem } from '@/components/ui/select';
import { useToast } from '@/components/ui/toast';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { useAuth } from '@/auth/AuthProvider';
import { StatusBadge, errMessage, useReload } from '@/routes/common';
import { FormDrawer } from '@/components/registry';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  dataTableLinkedRow,
  isPlainRowClick,
} from '@/components/ui/data-table';
import {
  REGIONS,
  createRequest,
  draftOf,
  draftProblem,
  editRequest,
  emptyDraft,
  isNative,
  type ChannelDraft,
} from './channelRequest';
import { recordName, quotedRecord, type NamedRecord } from '@/lib/record-name';
import { RecordCell } from '@/components/ui/record-cell';
import '@/i18n/lazy/entities';

const pageSize = 20;
// Technical identifiers, named so the literal-string lint does not read them as UI text.
const NEW = 'new' as const;
const SOURCE_PLACEHOLDER = 'devicechain';
const LINK_PLACEHOLDER = 'https://console.example.com';

export default function NotificationChannelsPage() {
  const { t } = useTranslation(['entities', 'common', 'deviceProfiles']);
  const { toast } = useToast();
  const confirm = useConfirm();
  const { claims } = useAuth();
  const canWrite = hasAuthority(claims, 'notification:write');
  const [pageNumber, setPageNumber] = useState(1);
  const [editing, setEditing] = useState<NotificationChannelRecord | typeof NEW | null>(null);
  const [version, reload] = useReload();
  const { data, loading, error, refetch } = useQuery(
    () => listNotificationChannelRecords({ pageNumber, pageSize }),
    [pageNumber, version],
  );
  const types = useQuery(() => listNotificationChannelTypes(), []);
  const { current: preview } = useQuery(readSmsPreview, [version]);
  const labelOf = (id: string) =>
    id === 'sms' ? t('deviceProfiles:smsType') : types.data?.find((x) => x.id === id)?.label ?? id;

  const results = data?.results ?? [];

  const remove = async (record: NamedRecord) => {
    if (
      !(await confirm({
        title: t('entities:notificationChannelDeleteTitle'),
        description: t('entities:notificationChannelRemoveConfirm', { token: quotedRecord(record) }),
        confirmLabel: t('common:delete'),
      }))
    )
      return;
    try {
      // false, with no error, means the row was not deleted (it changed under the request).
      if (!(await deleteNotificationChannel(record.token))) {
        toast(t('common:notDeletedToast', { token: recordName(record) }), 'error');
        reload();
        return;
      }
      toast(t('entities:notificationChannelDeletedToast', { token: recordName(record) }));
      if (results.length === 1 && pageNumber > 1) setPageNumber(pageNumber - 1);
      else reload();
    } catch (err) {
      toast(errMessage(err), 'error');
    }
  };

  return (
    <PageShell
      title={t('entities:notificationChannelTitlePlural')}
      description={t('entities:notificationChannelListDescription')}
      banner="dashboard"
      action={
        canWrite ? (
          <Button onClick={() => setEditing(NEW)} data-shot="new-button">
            <Plus size={16} /> {t('entities:notificationChannelNew')}
          </Button>
        ) : undefined
      }
    >
      {preview === null && results.some((c) => c.channelType === 'sms') && <HintText size="md">{t('deviceProfiles:smsUnavailable')}</HintText>}
      {preview && (
        <div className="mb-4 space-y-1 text-sm">
          <p>{t('deviceProfiles:smsUsage', { used: preview.usedToday, limit: preview.dailyLimit })}</p>
          {!preview.available && <p className="text-warning">{t('deviceProfiles:smsLimit')}</p>}
        </div>
      )}
      <FormDrawer
        shot="notification-channel"
        open={editing !== null}
        onOpenChange={(open) => !open && setEditing(null)}
        title={
          editing === NEW || editing === null
            ? t('entities:notificationChannelNew')
            : t('entities:notificationChannelEdit', { token: recordName(editing) })
        }
      >
        {editing !== null && (
          <ChannelForm
            key={editing === NEW ? NEW : editing.token}
            entity={editing === NEW ? undefined : editing}
            canWrite={canWrite}
            offered={!!preview}
            types={types.data ?? []}
            onDone={(message) => {
              toast(message);
              setEditing(null);
              reload();
            }}
          />
        )}
      </FormDrawer>
      {loading && !data ? (
        <LoadingState description={t('common:loading')} />
      ) : error && !data ? (
        <ErrorState description={error} onRetry={refetch} />
      ) : results.length === 0 ? (
        <EmptyState description={t('entities:notificationChannelListEmpty')} create={canWrite ? { label: t('entities:notificationChannelNew'), onClick: () => setEditing(NEW) } : undefined} />
      ) : (
        <>
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('common:colName')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colType')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('entities:notificationChannelColEnabled')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('entities:notificationChannelColSecret')}</DataTableHeaderCell>
              <DataTableHeaderCell> </DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {results.map((c) => (
                <DataTableRow
                  key={c.token}
                  className={dataTableLinkedRow.className}
                  onClick={(e) => {
                    if (!isPlainRowClick(e)) return;
                    setEditing(c);
                  }}
                >
                  <DataTableCell>
                    <RecordCell record={c} onOpen={() => setEditing(c)} />
                  </DataTableCell>
                  <DataTableCell className="text-muted-foreground">{labelOf(c.channelType)}</DataTableCell>
                  <DataTableCell><StatusBadge enabled={c.enabled} /></DataTableCell>
                  <DataTableCell className="text-muted-foreground">
                    {c.hasSecret ? t('entities:notificationChannelSecretStored') : '—'}
                  </DataTableCell>
                  <DataTableCell className="text-right">
                    {canWrite && (
                      <Button
                        variant="ghost"
                        size="sm"
                        onClick={(e) => {
                          e.stopPropagation();
                          void remove(c);
                        }}
                        onKeyDown={(e) => e.stopPropagation()}
                      >
                        <Trash2 size={14} /> {t('common:delete')}
                      </Button>
                    )}
                  </DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
          <Pagination
            pageNumber={pageNumber}
            pageSize={pageSize}
            pagination={data!.pagination}
            onPageChange={setPageNumber}
            className="mt-4"
          />
        </>
      )}
    </PageShell>
  );
}

function ChannelForm({
  entity,
  canWrite,
  types,
  offered,
  onDone,
}: {
  entity?: NotificationChannelRecord;
  canWrite: boolean;
  offered: boolean;
  types: { id: string; label: string; available: boolean }[];
  onDone: (message: string) => void;
}) {
  const { t } = useTranslation(['entities', 'common', 'deviceProfiles']);
  const editing = entity !== undefined;
  const [token, setToken] = useState(entity?.token ?? '');
  const [draft, setDraft] = useState<ChannelDraft>(() => (entity ? draftOf(entity) : emptyDraft('slack')));
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const set = (patch: Partial<ChannelDraft>) => setDraft((d) => ({ ...d, ...patch }));

  const confirm = useConfirm();
  const sms = draft.channelType === 'sms';
  const native = isNative(draft.channelType);
  // Switching a channel OFF must always be possible, even one that lost its credential.
  const found = draftProblem(draft, entity?.hasSecret ?? false);
  const problem = found === 'secret' && entity && !draft.enabled ? null : found;
  const request = entity ? editRequest(entity, draft) : null;
  const dirty = request !== null && Object.keys(request).length > 0;

  const submit = async (endConsent = false) => {
    if (endConsent && !(await confirm({
      title: t('deviceProfiles:smsEndTitle'),
      description: t('deviceProfiles:smsEndHelp'),
      confirmLabel: t('deviceProfiles:smsEnd'),
    }))) return;
    setFormError(null);
    setBusy(true);
    try {
      if (entity && request) {
        await updateNotificationChannel(entity.token, endConsent ? { secret: null, enabled: false } : request);
        onDone(t('entities:notificationChannelUpdatedToast', { token: recordName({ token: entity.token, name: draft.name }) }));
      } else {
        const trimmed = token.trim();
        await createNotificationChannel(createRequest(trimmed, draft));
        onDone(t('entities:notificationChannelCreatedToast', { token: recordName({ token: trimmed, name: draft.name }) }));
      }
    } catch (err) {
      // The server names the faulty field, never its value. Show nothing that was typed all the same.
      const message = errMessage(err);
      const typed = Object.values(draft.sms).some((v) => typeof v === 'string' && v !== '' && message.includes(v));
      setFormError(typed ? t('deviceProfiles:smsSaveError') : message);
    } finally {
      setBusy(false);
    }
  };

  const secretLabel =
    draft.channelType === 'pagerduty'
      ? t('entities:notificationChannelSecretRoutingKey')
      : native
        ? t('entities:notificationChannelSecretWebhookUrl')
        : t('entities:notificationChannelSecretGeneric');
  const secretHelp =
    draft.channelType === 'slack'
      ? t('entities:notificationChannelSecretSlackHelp')
      : draft.channelType === 'teams'
        ? t('entities:notificationChannelSecretTeamsHelp')
        : draft.channelType === 'pagerduty'
          ? t('entities:notificationChannelSecretPagerDutyHelp')
          : t('entities:notificationChannelSecretGenericHelp');

  return (
    <div className="space-y-4">
      {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}
      {!canWrite && <HintText size="md">{t('entities:notificationChannelReadOnly')}</HintText>}
      <fieldset disabled={!canWrite} className="min-w-0 space-y-4">
        <FormField label={t('common:colType')} htmlFor="nc-type">
          <Select
            id="nc-type"
            value={draft.channelType}
            disabled={editing}
            onChange={(v) => {
              if (sms || v === 'sms') {
                set({ ...emptyDraft(v), name: draft.name, description: draft.description, enabled: draft.enabled });
              } else set({ channelType: v });
            }}
          >
            {types
              .filter((x) => x.available && x.id !== 'sms')
              .map((x) => (
                <SelectItem key={x.id} value={x.id}>
                  {x.label}
                </SelectItem>
              ))}
            {offered && <SelectItem value="sms">{t('deviceProfiles:smsType')}</SelectItem>}
          </Select>
        </FormField>
        <FormField label={t('common:colName')} htmlFor="nc-name">
          <Input id="nc-name" value={draft.name} onChange={(e) => set({ name: e.target.value })} />
        </FormField>
        <IdField
          id="nc-token"
          entityType="notification-channel"
          value={token}
          onChange={setToken}
          seed={draft.name}
          locked={editing}
        />
        <FormField label={t('common:colDescription')} htmlFor="nc-description">
          <Textarea
            id="nc-description"
            value={draft.description}
            onChange={(e) => set({ description: e.target.value })}
          />
        </FormField>
        <CheckboxField
          label={t('common:enabled')}
          hint={t('entities:notificationChannelEnabledHint')}
          checked={draft.enabled}
          onChange={(c) => set({ enabled: c })}
        />

        {sms ? (
          canWrite && offered && <SmsFields draft={draft} set={set} stored={!!entity?.hasSecret} />
        ) : (
          <FormField
            label={secretLabel}
            htmlFor="nc-secret"
            description={
              entity?.hasSecret ? t('entities:notificationChannelSecretKeepHint') : secretHelp
            }
          >
            <Input
              id="nc-secret"
              type="password"
              autoComplete="off"
              value={draft.secret}
              placeholder={entity?.hasSecret ? t('entities:notificationChannelSecretStoredPlaceholder') : ''}
              onChange={(e) => set({ secret: e.target.value })}
            />
          </FormField>
        )}

        {draft.channelType === 'pagerduty' && (
          <>
            <FormField
              label={t('entities:notificationChannelRegion')}
              htmlFor="nc-region"
              description={t('entities:notificationChannelRegionHelp')}
            >
              <Select id="nc-region" value={draft.region} onChange={(v) => set({ region: v })}>
                {REGIONS.map((r) => (
                  <SelectItem key={r} value={r}>
                    {r.toUpperCase()}
                  </SelectItem>
                ))}
              </Select>
            </FormField>
            <FormField
              label={t('entities:notificationChannelSource')}
              htmlFor="nc-source"
              description={t('entities:notificationChannelSourceHelp')}
            >
              <Input
                id="nc-source"
                value={draft.source}
                placeholder={SOURCE_PLACEHOLDER}
                onChange={(e) => set({ source: e.target.value })}
              />
            </FormField>
          </>
        )}
        {!sms && !native && entity?.hasSecret && (
          <CheckboxField
            label={t('entities:notificationChannelClearSecret')}
            checked={draft.clearSecret}
            onChange={(c) => set({ clearSecret: c })}
          />
        )}
        {(native || draft.channelType === 'webhook') && (
          <FormField
            label={t('entities:notificationChannelLinkBase')}
            htmlFor="nc-link"
            description={
              draft.channelType === 'webhook'
                ? t('entities:notificationChannelWebhookLinkBaseHelp')
                : t('entities:notificationChannelLinkBaseHelp')
            }
          >
            <Input
              id="nc-link"
              value={draft.linkBaseUrl}
              placeholder={LINK_PLACEHOLDER}
              onChange={(e) => set({ linkBaseUrl: e.target.value })}
            />
          </FormField>
        )}
        {!sms && !native && (
          <FormField
            label={t('entities:notificationChannelConfig')}
            htmlFor="nc-config"
            description={t('entities:notificationChannelConfigHelp')}
          >
            <Textarea code
              id="nc-config"
              value={draft.rawConfig}
              onChange={(e) => set({ rawConfig: e.target.value })}
            />
          </FormField>
        )}
        {problem === 'consent' && offered && canWrite && (
          <HintText size="md">{t('deviceProfiles:smsRequired')}</HintText>
        )}
        {problem === 'secret' && (
          <HintText size="md">{t('entities:notificationChannelNeedsSecret')}</HintText>
        )}
        {problem === 'config' && (
          <p className="text-destructive text-xs">{t('entities:notificationChannelConfigInvalid')}</p>
        )}
      </fieldset>
      {sms && entity?.hasSecret && (!canWrite || !offered) && (
        <HintText size="md">{t('deviceProfiles:smsStored')}</HintText>
      )}
      {sms && entity && <SmsAttempts token={entity.token} />}
      {canWrite && (
        <div className="flex gap-2">
          <Button
            onClick={() => void submit()}
            loading={busy}
            disabled={busy || (sms && !offered) || problem !== null || (editing ? !dirty : !token.trim())}
          >
            {editing ? t('common:saveChanges') : t('entities:notificationChannelCreateAction')}
          </Button>
          {sms && entity?.hasSecret && (
            <Button variant="outline" disabled={busy} onClick={() => void submit(true)}>
              {t('deviceProfiles:smsEnd')}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
