// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, ShieldCheck } from 'lucide-react';
import { PageShell } from '@/components/ui/page-shell';
import { Button } from '@/components/ui/button';
import { Badge } from '@/components/ui/badge';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { Pagination } from '@/components/ui/pagination';
import { useToast } from '@/components/ui/toast';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
  dataTableLinkedRow,
} from '@/components/ui/data-table';
import { RecordCell } from '@/components/ui/record-cell';
import { useAuth } from '@/auth/AuthProvider';
import { useQuery } from '@/lib/hooks/use-query';
import { mayWrite } from '@/lib/scope';
import { formatTime } from '@/lib/utils';
import { StatusBadge, useReload } from '@/routes/common';
import { listInvitations, listMembers, memberPath, type Member } from '@/lib/api/members';
import { MemberInviteSheet } from './MemberAccessSheet';
import { MemberMenu, memberEditable } from './MemberActions';
import { ScopeBadges, scopeRefs, useScopeNames } from './ScopeBadges';

const PAGE_SIZE = 50;

export default function MembersPage() {
  const { t } = useTranslation('members');
  const { claims } = useAuth();
  const canWrite = mayWrite(claims, 'member:write');
  const [pageNumber, setPageNumber] = useState(1);
  const [version, reload] = useReload();
  const { data, loading, error, refetch } = useQuery(
    () => listMembers({ pageNumber, pageSize: PAGE_SIZE }),
    [pageNumber, version],
  );
  const members = data?.results ?? [];
  const names = useScopeNames(members.flatMap((m) => scopeRefs(m.scope)));
  const [inviting, setInviting] = useState(false);
  const { toast } = useToast();

  return (
    <PageShell
      title={t('title')}
      description={t('description')}
      action={
        canWrite && (
          <Button onClick={() => setInviting(true)} data-shot="new-button">
            <Plus size={16} /> {t('inviteButton')}
          </Button>
        )
      }
    >
      {inviting && (
        <MemberInviteSheet
          onClose={() => setInviting(false)}
          onDone={(message) => {
            toast(message);
            setInviting(false);
            reload();
          }}
        />
      )}
      <div className="space-y-6">
        {loading && !data ? (
          <LoadingState description={t('loading')} />
        ) : error ? (
          <ErrorState description={error} onRetry={refetch} />
        ) : members.length === 0 ? (
          <EmptyState description={t('empty')} create={canWrite ? { label: t('inviteButton'), onClick: () => setInviting(true) } : undefined} />
        ) : (
          <>
            <MemberTable
              members={members}
              names={names}
              canWrite={canWrite}
              self={claims?.username ?? ''}
              onChanged={reload}
            />
            {data && (
              <Pagination
                pageNumber={pageNumber}
                pageSize={PAGE_SIZE}
                pagination={data.pagination}
                onPageChange={setPageNumber}
              />
            )}
          </>
        )}
        <InvitationsPanel version={version} />
      </div>
    </PageShell>
  );
}

/** A member's status, in the order that decides what can be done with them. */
export function MemberStatus({ member }: { member: Member }) {
  const { t } = useTranslation('members');
  return (
    <div className="flex flex-wrap items-center gap-1">
      {member.invitationPending ? (
        <Badge variant="warning">{t('statusInvited')}</Badge>
      ) : (
        <StatusBadge enabled={member.enabled} />
      )}
      {member.managedByIdentityProvider && (
        <Badge variant="secondary" className="gap-1" tooltip={t('managedByIdpHint')}>
          <ShieldCheck size={12} /> {t('managedByIdp')}
        </Badge>
      )}
    </div>
  );
}

export function MemberTwoFactor({ member }: { member: Member }) {
  const { t } = useTranslation('members');
  return (
    <Badge variant={member.mfaEnabled ? 'success' : 'outline'} data-shot="member-mfa">
      {member.mfaEnabled ? t('twoFactorOn') : t('twoFactorOff')}
    </Badge>
  );
}

export function MemberRoles({ member }: { member: Member }) {
  const { t } = useTranslation('members');
  if (member.roles.length === 0) return <span className="text-sm text-muted-foreground">{t('noRoles')}</span>;
  return (
    <div className="flex flex-wrap gap-1">
      {member.roles.map((r) => <Badge key={r.token} variant="outline">{r.name || r.token}</Badge>)}
    </div>
  );
}

export function memberName(m: Member): string {
  return [m.firstName, m.lastName].filter(Boolean).join(' ');
}

// MemberTable is the members list with its row actions. Shared with a customer's Users tab,
// which shows the same rows filtered to the members limited to that customer.
export function MemberTable({
  members,
  names,
  canWrite,
  self,
  onChanged,
}: {
  members: Member[];
  names: Record<string, string>;
  canWrite: boolean;
  /** The signed-in member's email: their own row offers no actions (the server refuses them). */
  self: string;
  onChanged: () => void;
}) {
  const { t } = useTranslation('members');
  return (
    <DataTable>
      <DataTableHead>
        <DataTableHeaderCell>{t('colMember')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('colRoles')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('colAccess')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
        <DataTableHeaderCell>{t('colTwoFactor')}</DataTableHeaderCell>
        {canWrite && <DataTableHeaderCell> </DataTableHeaderCell>}
      </DataTableHead>
      <DataTableBody>
        {members.map((m) => (
          <DataTableRow key={m.email} {...dataTableLinkedRow}>
            <DataTableCell>
              <RecordCell record={{ token: m.email, name: memberName(m) }} to={memberPath(m.email)} />
            </DataTableCell>
            <DataTableCell>
              <MemberRoles member={m} />
            </DataTableCell>
            <DataTableCell>
              <ScopeBadges refs={scopeRefs(m.scope)} names={names} />
            </DataTableCell>
            <DataTableCell>
              <MemberStatus member={m} />
            </DataTableCell>
            <DataTableCell>
              {/* A pending invitation has no account yet to hold a second factor. */}
              {m.invitationPending ? (
                <span className="text-sm text-muted-foreground">{t('twoFactorNone')}</span>
              ) : (
                <MemberTwoFactor member={m} />
              )}
            </DataTableCell>
            {canWrite && (
              <DataTableCell className="text-right">
                {memberEditable(m, canWrite, self) ? <MemberMenu member={m} onChanged={onChanged} />
                  : m.managedByIdentityProvider && <span className="text-xs text-muted-foreground">{t('managedByIdpNoActions')}</span>}
              </DataTableCell>
            )}
          </DataTableRow>
        ))}
      </DataTableBody>
    </DataTable>
  );
}

// InvitationsPanel lists the tenant's invitations, newest first, so an admin can see which
// were accepted, which lapsed and which are still waiting.
function InvitationsPanel({ version }: { version: number }) {
  const { t } = useTranslation('members');
  const [pageNumber, setPageNumber] = useState(1);
  const { data, loading, error, refetch } = useQuery(
    () => listInvitations({ pageNumber, pageSize: PAGE_SIZE }),
    [pageNumber, version],
  );
  const rows = data?.results ?? [];
  const STATE_KEY: Record<string, string> = {
    PENDING: 'invitationPending',
    ACCEPTED: 'invitationAccepted',
    EXPIRED: 'invitationExpired',
    REVOKED: 'invitationRevoked',
  };
  return (
    <SectionPanel title={t('invitationsTitle')} description={t('invitationsDescription')}>
      {loading && !data ? (
        <LoadingState description={t('invitationsLoading')} />
      ) : error ? (
        <ErrorState description={error} onRetry={refetch} />
      ) : rows.length === 0 ? (
        <EmptyState description={t('invitationsEmpty')} />
      ) : (
        <>
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('colEmail')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colIssued')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('colExpires')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {rows.map((inv) => (
                <DataTableRow key={`${inv.email}-${inv.createdAt}`}>
                  <DataTableCell className="font-medium">{inv.email}</DataTableCell>
                  <DataTableCell>
                    <Badge variant={inv.state === 'PENDING' ? 'warning' : inv.state === 'ACCEPTED' ? 'success' : 'outline'}>
                      {t(STATE_KEY[inv.state] ?? 'invitationPending')}
                    </Badge>
                  </DataTableCell>
                  <DataTableCell className="text-muted-foreground">{formatTime(inv.createdAt)}</DataTableCell>
                  <DataTableCell className="text-muted-foreground">{formatTime(inv.expiresAt)}</DataTableCell>
                </DataTableRow>
              ))}
            </DataTableBody>
          </DataTable>
          {data && (
            <Pagination
              pageNumber={pageNumber}
              pageSize={PAGE_SIZE}
              pagination={data.pagination}
              onPageChange={setPageNumber}
              className="mt-4"
            />
          )}
        </>
      )}
    </SectionPanel>
  );
}
