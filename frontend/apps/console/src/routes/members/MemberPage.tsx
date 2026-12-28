// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { useNavigate, useParams } from 'react-router-dom';
import { useAuth } from '@/auth/AuthProvider';
import { CopyToken } from '@/components/ui/copy-token';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { PendingPage } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { useToast } from '@/components/ui/toast';
import { getMember } from '@/lib/api/members';
import { useQuery } from '@/lib/hooks/use-query';
import { mayWrite } from '@/lib/scope';
import { useReload } from '@/routes/common';
import { MemberAccessForm } from './MemberAccessSheet';
import { MemberButtons, memberEditable } from './MemberActions';
import { MemberRoles, MemberStatus, MemberTwoFactor, memberName } from './MembersPage';
import { ScopeBadges, scopeRefs, useScopeNames } from './ScopeBadges';

/** One member: their access, and what can be done with the membership. */
export default function MemberPage() {
  const { t } = useTranslation('members');
  const email = useParams<{ email: string }>().email ?? '';
  const navigate = useNavigate();
  const { toast } = useToast();
  const { claims } = useAuth();
  const [version, reload] = useReload();
  const query = useQuery(() => getMember(email), [version], [email]);
  const member = query.data;
  const names = useScopeNames(scopeRefs(member?.scope ?? []));

  if (!member) return <PendingPage id={email} query={query} />;

  const canWrite = mayWrite(claims, 'member:write');
  const editable = memberEditable(member, canWrite, claims?.username ?? '');
  const name = memberName(member);

  return (
    <PageShell
      query={query}
      title={name || member.email}
      titleAdornment={name ? <CopyToken value={member.email} /> : undefined}
      description={
        <span className="flex flex-wrap items-center gap-2">
          <MemberStatus member={member} />
          {!member.invitationPending && <>{t('colTwoFactor')} <MemberTwoFactor member={member} /></>}
        </span>
      }
      action={editable && <MemberButtons key={member.email} member={member} onChanged={reload} onRemoved={() => navigate('/members')} />}
    >
      <SectionPanel title={t('accessTitle')} description={editable ? t('editAccessDescription') : undefined}>
        {editable ? (
          <MemberAccessForm
            // The pickers are filled once, so a change of the stored access starts them again.
            key={JSON.stringify([member.email, member.roles, member.scope])}
            member={member}
            pending={query.loading}
            onDone={(message) => {
              toast(message);
              reload();
            }}
          />
        ) : (
          <div className="space-y-4">
            {canWrite && <Notice>{t(member.managedByIdentityProvider ? 'errorManagedByIdp' : 'errorSelfModification')}</Notice>}
            <DetailList>
              <Detail label={t('rolesLabel')}><MemberRoles member={member} /></Detail>
              <Detail label={t('scopeLabel')}><ScopeBadges refs={scopeRefs(member.scope)} names={names} /></Detail>
            </DetailList>
          </div>
        )}
      </SectionPanel>
    </PageShell>
  );
}
