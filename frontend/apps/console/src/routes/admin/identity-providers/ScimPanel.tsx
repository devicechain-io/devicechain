// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SCIM directory of one connection, OpenID Connect or SAML: the address to enter at the
// provider, its tokens, who decides the roles, and deleting it.
//
// 🔴 A TOKEN'S VALUE IS HELD ONLY IN THIS PANEL'S STATE, while the dialog that shows it is open.
// The server keeps a digest, so nothing can read it again.
//
// While SCIM is switched off, whatever lets a provider write or gives access is off and says why;
// revoking and deleting work.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, Trash2 } from 'lucide-react';
import {
  createScimDirectory,
  deleteScimDirectory,
  getScimDirectory,
  issueScimToken,
  revokeScimToken,
  setScimGrants,
  type ConnectionProtocol,
  type ScimDirectory,
  type ScimToken,
} from '@/lib/api/scim-directories';
import { getSsoPreviews } from '@/lib/api/saml-connections';
import { useQuery } from '@/lib/hooks/use-query';
import { CopyField } from '@/components/CopyField';
import { RevealOnceDialog } from '@/components/RevealOnceDialog';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/components/ui/data-table';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import { recordName } from '@/lib/record-name';
import { formatTime } from '@/lib/utils';
import { useReload } from '@/routes/common';
import { RoleMappingsPanel } from './RoleMappingsPanel';
import { useAction, type RunAction } from './useAction';
import '@/i18n/lazy/identityProviders';

/** The setting the operator switches SCIM on with. */
const SCIM_SWITCH = 'functionalAreas.user-management.scimPreview';
const MAX_WORKING = 2;
const MAX_DAYS = 365;

interface ScimPanelProps {
  protocol: ConnectionProtocol;
  connection: { token: string; name?: string | null };
  /** The tenants the connection serves: a directory needs exactly one. */
  tenants: readonly string[];
}

export function ScimPanel(props: ScimPanelProps) {
  const { t } = useTranslation('identityProviders');
  if (props.tenants.length !== 1) {
    return (
      <SectionPanel title={t('scimTitle')} description={t('scimDescription')}>
        <p className="text-sm text-muted-foreground">{t('scimNeedsOneTenant')}</p>
      </SectionPanel>
    );
  }
  return <Directory {...props} />;
}

function Directory({ protocol, connection: c }: ScimPanelProps) {
  const { t } = useTranslation('identityProviders');
  const [version, reload] = useReload();
  const { data, loading, error: failed, refetch } = useQuery(
    () => Promise.all([getScimDirectory(c.token), getSsoPreviews()]).then(([directory, previews]) => ({ directory, on: previews.scim })),
    [c.token, version],
    [c.token],
  );
  const { run, busy, error, dismiss } = useAction(reload);
  if (!data) return loading ? <LoadingState /> : <ErrorState description={failed ?? ''} onRetry={refetch} />;

  const { directory: d } = data;
  const off = data.on ? null : t('scimOff', { setting: SCIM_SWITCH });
  const shared = { token: c.token, locked: busy || loading, off, run };
  return (
    <div className="space-y-4">
      {error && <ErrorBanner message={error} onDismiss={dismiss} />}
      {failed && <ErrorBanner message={failed} />}
      {off && <Notice title={t('scimOffTitle')}>{off}</Notice>}
      <SectionPanel title={t('scimTitle')} description={t('scimDescription')}>
        {!d ? (
          <EmptyState
            description={t('scimEmpty')}
            action={
              <Button
                disabled={shared.locked || off != null}
                disabledReason={off}
                onClick={() => void run(() => createScimDirectory(c.token), t('scimCreatedToast'))}
              >
                <Plus size={16} /> {t('scimCreateButton')}
              </Button>
            }
          />
        ) : (
          <div className="space-y-4">
            {d.endpoint ? (
              <CopyField id="scim-endpoint" label={t('scimEndpointLabel')} value={d.endpoint} copyLabel={t('samlCopy', { label: t('scimEndpointLabel') })} />
            ) : (
              <Notice tone="error">{t('scimNoAddress')}</Notice>
            )}
            <DetailList>
              <Detail label={t('samlTenantLabel')}>{d.tenant}</Detail>
              <Detail label={t('scimUsersLabel')}>{d.userCount}</Detail>
              <Detail label={t('scimGroupsLabel')}>{d.groupCount}</Detail>
            </DetailList>
          </div>
        )}
      </SectionPanel>
      {d && (
        <>
          <TokensPanel {...shared} tokens={d.tokens} />
          <RoleMappingsPanel {...shared} protocol={protocol} tenant={d.tenant} />
          <GrantsPanel {...shared} protocol={protocol} directory={d} />
          <DeletePanel {...shared} name={c.name} directory={d} />
        </>
      )}
    </div>
  );
}

export interface DirectoryPartProps {
  token: string;
  locked: boolean;
  off: string | null;
  run: RunAction;
}

const tokenState = (k: ScimToken) =>
  k.revokedAt ? 'revoked' : k.expiresAt && Date.parse(k.expiresAt) <= Date.now() ? 'expired' : 'active';

function TokensPanel({ token, locked, off, run, tokens }: DirectoryPartProps & { tokens: ScimToken[] }) {
  const { t } = useTranslation('identityProviders');
  const confirm = useConfirm();
  const [days, setDays] = useState('180');
  const [value, setValue] = useState<string | null>(null);
  const states = { active: t('scimTokenActive'), expired: t('scimTokenExpired'), revoked: t('scimTokenRevoked') };
  const lifetime = /^\d{1,3}$/.test(days.trim()) ? Number(days) : 0;
  const valid = lifetime >= 1 && lifetime <= MAX_DAYS;
  const full = tokens.filter((k) => tokenState(k) === 'active').length >= MAX_WORKING;
  const cannot = off ?? (full ? t('scimTokensFull') : null);

  const revoke = async (k: ScimToken) => {
    const question = {
      title: t('scimRevokeTitle'),
      description: t('scimRevokeDescription', { time: formatTime(k.createdAt), who: k.createdBy }),
      confirmLabel: t('scimRevokeButton'),
    };
    if (await confirm(question)) await run(() => revokeScimToken(token, k.id), t('scimRevokedToast'));
  };
  return (
    <SectionPanel title={t('scimTokensTitle')} description={t('scimTokensDescription')}>
      <div className="space-y-4">
        {tokens.length === 0 ? (
          <EmptyState description={t('scimTokensEmpty')} />
        ) : (
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('scimColIssued')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('scimColIssuedBy')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('scimColExpires')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('scimColState')}</DataTableHeaderCell>
              <DataTableHeaderCell> </DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {tokens.map((k) => {
                const state = tokenState(k);
                return (
                  <DataTableRow key={k.id}>
                    <DataTableCell>{formatTime(k.createdAt)}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">{k.createdBy}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">{formatTime(k.expiresAt)}</DataTableCell>
                    <DataTableCell>
                      <Badge variant={state === 'active' ? 'secondary' : 'outline'}>{states[state]}</Badge>
                    </DataTableCell>
                    <DataTableCell className="text-right">
                      {state !== 'revoked' && (
                        <Button variant="ghost" size="sm" disabled={locked} aria-label={t('scimRevokeAria', { time: formatTime(k.createdAt) })} onClick={() => void revoke(k)}>
                          {t('scimRevokeButton')}
                        </Button>
                      )}
                    </DataTableCell>
                  </DataTableRow>
                );
              })}
            </DataTableBody>
          </DataTable>
        )}
        <div className="flex flex-wrap items-end gap-2">
          <FormField label={t('scimDaysLabel', { max: MAX_DAYS })} htmlFor="scim-days">
            <Input id="scim-days" inputMode="numeric" value={days} onChange={(e) => setDays(e.target.value)} />
          </FormField>
          <Button
            disabled={locked || cannot != null || !valid}
            disabledReason={cannot}
            onClick={() => void run(async () => setValue(await issueScimToken(token, lifetime)))}
          >
            <Plus size={16} /> {t('scimIssueButton')}
          </Button>
        </div>
      </div>
      {value != null && (
        <RevealOnceDialog
          shot="scim-token"
          title={t('scimRevealTitle')}
          description={t('scimRevealDescription')}
          warning={t('scimRevealWarning')}
          doneLabel={t('scimRevealDone')}
          onDone={() => setValue(null)}
        >
          <CopyField id="scim-token-value" label={t('scimTokenValueLabel')} value={value} copyLabel={t('scimCopyToken')} secret />
        </RevealOnceDialog>
      )}
    </SectionPanel>
  );
}

function GrantsPanel({ token, locked, off, run, protocol, directory: d }: DirectoryPartProps & { protocol: ConnectionProtocol; directory: ScimDirectory }) {
  const { t } = useTranslation('identityProviders');
  const confirm = useConfirm();
  const otherSide = protocol === 'saml' ? t('scimGrantsOffSaml') : t('scimGrantsOffOidc');
  const change = async () => {
    const on = !d.grantsFromScim;
    const question = on
      ? { title: t('scimGrantsOnTitle'), description: t('scimGrantsOnDescription', { users: d.userCount, groups: d.groupCount }), confirmLabel: t('scimGrantsOnButton') }
      : { title: t('scimGrantsOffTitle'), description: t('scimGrantsOffDescription', { users: d.userCount, next: otherSide }), confirmLabel: t('scimGrantsOffButton') };
    if (await confirm(question)) await run(() => setScimGrants(token, on), t('scimGrantsSavedToast'));
  };
  return (
    <SectionPanel title={t('scimGrantsTitle')} description={t('scimGrantsPanelDescription')}>
      <div className="space-y-3">
        <p className="text-sm">{d.grantsFromScim ? t('scimGrantsOnNow') : otherSide}</p>
        <Button variant="outline" disabled={locked || off != null} disabledReason={off} onClick={() => void change()}>
          {d.grantsFromScim ? t('scimGrantsOffButton') : t('scimGrantsOnButton')}
        </Button>
      </div>
    </SectionPanel>
  );
}

function DeletePanel({ token, locked, run, name, directory: d }: DirectoryPartProps & { name?: string | null; directory: ScimDirectory }) {
  const { t } = useTranslation('identityProviders');
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState('');
  const entered = typed.trim();
  const matches = entered !== '' && (entered === token || entered === name);
  const change = (next: boolean) => {
    setOpen(next);
    setTyped('');
  };
  const remove = async () => {
    change(false);
    await run(() => deleteScimDirectory(token, entered), t('scimDeletedToast'));
  };
  return (
    <SectionPanel title={t('scimDeleteTitle')} description={t('scimDeletePanelDescription')}>
      <Button variant="destructive" disabled={locked} onClick={() => change(true)}>
        <Trash2 size={14} /> {t('scimDeleteButton')}
      </Button>
      <Dialog open={open} onOpenChange={change}>
        <DialogContent data-shot="scim-delete">
          <div className="flex flex-col gap-2">
            <DialogTitle className="text-lg font-semibold text-foreground">{t('scimDeleteTitle')}</DialogTitle>
            <DialogDescription className="text-sm text-muted-foreground">
              {d.grantsFromScim ? t('scimDeleteEndsAccess', { users: d.userCount }) : t('scimDeleteKeepsAccess')}
            </DialogDescription>
          </div>
          <form
            className="space-y-4"
            onSubmit={(e) => {
              e.preventDefault();
              if (matches) void remove();
            }}
          >
            <FormField label={t('scimDeleteConfirmLabel', { name: recordName({ token, name }) })} htmlFor="scim-delete-confirm">
              <Input id="scim-delete-confirm" autoComplete="off" value={typed} onChange={(e) => setTyped(e.target.value)} />
            </FormField>
            <div className="flex flex-wrap justify-end gap-2">
              <Button type="button" variant="outline" onClick={() => change(false)}>
                {t('common:cancel')}
              </Button>
              <Button type="submit" variant="destructive" disabled={!matches}>
                {t('scimDeleteForGood')}
              </Button>
            </div>
          </form>
        </DialogContent>
      </Dialog>
    </SectionPanel>
  );
}
