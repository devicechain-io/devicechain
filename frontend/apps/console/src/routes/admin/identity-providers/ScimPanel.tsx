// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SCIM directory of one connection, OpenID Connect or SAML: the address to enter at the
// provider, its tokens, who decides the roles, and deleting it.
//
// 🔴 A TOKEN'S VALUE IS HELD ONLY IN THIS PANEL'S STATE, while the dialog that shows it is open.
// The server keeps a digest, so nothing can read it again.
//
// While SCIM is switched off, or nobody can sign in through the connection, whatever lets a provider
// write or gives access is off and says why; revoking and deleting work. After a failed re-read
// every write waits for a Retry: what is on screen may be long gone.

import { Fragment, useState } from 'react';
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
  type IssuedScimToken,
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
import { SAML_SWITCH } from './SamlConnections';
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
  /** Whether people can sign in through it now: a directory is opened only then. */
  usable: boolean;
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

function Directory({ protocol, connection: c, usable }: ScimPanelProps) {
  const { t } = useTranslation('identityProviders');
  const [version, reload] = useReload();
  const { data, current, loading, error: failed, refetch } = useQuery(
    () => Promise.all([getScimDirectory(c.token), getSsoPreviews()]).then(([directory, previews]) => ({ directory, previews })),
    [c.token, version],
    [c.token],
  );
  const { run, busy, error, dismiss } = useAction(reload);
  if (!data) return loading ? <LoadingState /> : <ErrorState description={failed ?? ''} onRetry={refetch} />;

  const { directory: d } = data;
  const off = data.previews.scim ? null : t('scimOff', { setting: SCIM_SWITCH });
  const cannotOpen = off ?? (usable ? null : t('scimNotUsable'));
  const shared = { token: c.token, locked: busy || current === undefined, run };
  return (
    <div className="space-y-4">
      {error && <ErrorBanner message={error} onDismiss={dismiss} />}
      {failed && <ErrorState className="h-auto py-3" description={failed} onRetry={refetch} />}
      {off && <Notice title={t('scimOffTitle')}>{off}</Notice>}
      {!off && cannotOpen && <Notice>{cannotOpen}</Notice>}
      <SectionPanel title={t('scimTitle')} description={t('scimDescription')}>
        {!d ? (
          <EmptyState
            description={t('scimEmpty')}
            action={
              <Button
                disabled={shared.locked || cannotOpen != null}
                disabledReason={cannotOpen}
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
        // Another directory is another decision: nothing begun for this one goes on with that one.
        <Fragment key={d.id}>
          <TokensPanel {...shared} cannotOpen={cannotOpen} directory={d} />
          <RoleMappingsPanel
            {...shared}
            protocol={protocol}
            tenant={d.tenant}
            off={protocol === 'saml' && !data.previews.saml ? t('samlOff', { setting: SAML_SWITCH }) : null}
          />
          <GrantsPanel {...shared} off={off} cannotOpen={cannotOpen} protocol={protocol} directory={d} />
          <DeletePanel {...shared} protocol={protocol} name={c.name} directory={d} />
        </Fragment>
      )}
    </div>
  );
}

export interface DirectoryPartProps {
  token: string;
  locked: boolean;
  run: RunAction;
}

interface OpeningProps extends DirectoryPartProps {
  /** Why nothing can be opened now, or null. */
  cannotOpen: string | null;
  directory: ScimDirectory;
}

const tokenState = (k: ScimToken) =>
  k.revokedAt ? 'revoked' : k.expiresAt && Date.parse(k.expiresAt) <= Date.now() ? 'expired' : 'active';

function TokensPanel({ token, locked, cannotOpen, run, directory: { id, tokens } }: OpeningProps) {
  const { t } = useTranslation('identityProviders');
  const confirm = useConfirm();
  const [days, setDays] = useState('180');
  const [issued, setIssued] = useState<IssuedScimToken | null>(null);
  const states = { active: t('scimTokenActive'), expired: t('scimTokenExpired'), revoked: t('scimTokenRevoked') };
  const lifetime = /^\d{1,3}$/.test(days.trim()) ? Number(days) : 0;
  const valid = lifetime >= 1 && lifetime <= MAX_DAYS;
  const full = tokens.filter((k) => tokenState(k) === 'active').length >= MAX_WORKING;
  const cannot = cannotOpen ?? (full ? t('scimTokensFull') : null);

  const revoke = async (k: ScimToken) => {
    const question = {
      title: t('scimRevokeTitle'),
      description: t('scimRevokeDescription', { id: k.id, time: formatTime(k.createdAt), who: k.createdBy }),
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
              <DataTableHeaderCell>{t('scimColId')}</DataTableHeaderCell>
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
                    <DataTableCell className="font-mono text-xs">{k.id}</DataTableCell>
                    <DataTableCell>{formatTime(k.createdAt)}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">{k.createdBy}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">{formatTime(k.expiresAt)}</DataTableCell>
                    <DataTableCell>
                      <Badge variant={state === 'active' ? 'secondary' : 'outline'}>{states[state]}</Badge>
                    </DataTableCell>
                    <DataTableCell className="text-right">
                      {state !== 'revoked' && (
                        <Button variant="ghost" size="sm" disabled={locked} aria-label={t('scimRevokeAria', { id: k.id, time: formatTime(k.createdAt) })} onClick={() => void revoke(k)}>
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
            onClick={() => void run(async () => setIssued(await issueScimToken(token, id, lifetime)))}
          >
            <Plus size={16} /> {t('scimIssueButton')}
          </Button>
        </div>
      </div>
      {issued && (
        <RevealOnceDialog
          shot="scim-token"
          title={t('scimRevealTitle')}
          description={t('scimRevealDescription', { id: issued.id })}
          warning={t('scimRevealWarning')}
          doneLabel={t('scimRevealDone')}
          onDone={() => setIssued(null)}
        >
          <CopyField id="scim-token-value" label={t('scimTokenValueLabel')} value={issued.value} copyLabel={t('scimCopyToken')} secret />
        </RevealOnceDialog>
      )}
    </SectionPanel>
  );
}

/** What decides the access once the directory does not. */
function useWithoutDirectory(protocol: ConnectionProtocol) {
  const { t } = useTranslation('identityProviders');
  return protocol === 'saml' ? t('scimGrantsOffSaml') : t('scimWithoutDirectoryOidc');
}

// The server switches page by page, and what is done stays done. So the direction of a switch that
// failed is kept here: the state read afterwards alone would offer only the opposite one, which
// takes everybody's access away again.
function GrantsPanel({ token, locked, off, cannotOpen, run, protocol, directory: d }: OpeningProps & { off: string | null; protocol: ConnectionProtocol }) {
  const { t } = useTranslation('identityProviders');
  const confirm = useConfirm();
  const [unfinished, setUnfinished] = useState<boolean | null>(null);
  const next = useWithoutDirectory(protocol);
  // Handing the roles back works on a connection nobody can sign in through, too.
  const cannot = (on: boolean) => (on ? cannotOpen : off);
  const apply = async (on: boolean) => setUnfinished((await run(() => setScimGrants(token, d.id, on), t('scimGrantsSavedToast'))) ? null : on);
  const change = async () => {
    const on = !d.grantsFromScim;
    const question = on
      ? { title: t('scimGrantsOnTitle'), description: t('scimGrantsOnDescription', { users: d.userCount, groups: d.groupCount }), confirmLabel: t('scimGrantsOnButton') }
      : { title: t('scimGrantsOffTitle'), description: t('scimGrantsOffDescription', { users: d.userCount, next }), confirmLabel: t('scimGrantsOffButton') };
    if (await confirm(question)) await apply(on);
  };
  return (
    <SectionPanel title={t('scimGrantsTitle')} description={t('scimGrantsPanelDescription')}>
      <div className="space-y-3">
        <p className="text-sm">{d.grantsFromScim ? t('scimGrantsOnNow') : protocol === 'saml' ? next : t('scimGrantsOffOidc')}</p>
        {unfinished != null && (
          <Notice title={t('scimGrantsUnfinishedTitle')} role="status">
            {unfinished ? t('scimGrantsUnfinishedOn') : t('scimGrantsUnfinishedOff')}
          </Notice>
        )}
        <div className="flex flex-wrap gap-2">
          {(unfinished ?? true) === d.grantsFromScim && (
            <Button
              variant={unfinished != null ? 'default' : 'outline'}
              disabled={locked || cannot(d.grantsFromScim) != null}
              disabledReason={cannot(d.grantsFromScim)}
              onClick={() => void apply(d.grantsFromScim)}
            >
              {d.grantsFromScim ? t('scimGrantsRepeatOn') : t('scimGrantsRepeatOff')}
            </Button>
          )}
          <Button variant="outline" disabled={locked || cannot(!d.grantsFromScim) != null} disabledReason={cannot(!d.grantsFromScim)} onClick={() => void change()}>
            {d.grantsFromScim ? t('scimGrantsOffButton') : t('scimGrantsOnButton')}
          </Button>
        </div>
      </div>
    </SectionPanel>
  );
}

interface DeletePanelProps extends DirectoryPartProps {
  protocol: ConnectionProtocol;
  name?: string | null;
  directory: ScimDirectory;
}

function DeletePanel({ token, locked, run, protocol, name, directory: d }: DeletePanelProps) {
  const { t } = useTranslation('identityProviders');
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState('');
  const next = useWithoutDirectory(protocol);
  const entered = typed.trim();
  const matches = entered !== '' && (entered === token || entered === name);
  const change = (next: boolean) => {
    setOpen(next);
    setTyped('');
  };
  const remove = async () => {
    change(false);
    await run(() => deleteScimDirectory(token, d.id, entered), t('scimDeletedToast'));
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
              {d.grantsFromScim ? t('scimDeleteEndsAccess', { users: d.userCount, next }) : t('scimDeleteKeepsAccess')}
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
