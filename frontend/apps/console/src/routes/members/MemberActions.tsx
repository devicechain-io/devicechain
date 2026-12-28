// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { Ban, MoreHorizontal, Power, RefreshCw, Trash2, X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu';
import { IconButton } from '@/components/ui/icon-button';
import { useToast } from '@/components/ui/toast';
import { memberPath, reissueInvitation, removeMember, revokeInvitation, setMemberEnabled, type Member } from '@/lib/api/members';
import { InvitationIssued } from './MemberAccessSheet';
import { memberErrorMessage } from './memberErrors';

/**
 * Whether the signed-in member may change this one. The server refuses a change to one's own
 * membership and to one the identity provider manages (its next sign-in would put it back anyway).
 */
export function memberEditable(member: Member, canWrite: boolean, self: string): boolean {
  return canWrite && !member.managedByIdentityProvider && member.email.toLowerCase() !== self.toLowerCase();
}

// What can be done with a member. The list offers it as a menu and the member's page as buttons.
function useMemberActions(member: Member, onChanged: () => void, onRemoved: () => void) {
  const { t } = useTranslation('members');
  const { toast } = useToast();
  const confirm = useConfirm();
  const [busy, setBusy] = useState(false);
  const [reissued, setReissued] = useState<string | null>(null);
  const { email, enabled } = member;

  const run = async (op: () => Promise<unknown>, done: string | null, after = onChanged) => {
    setBusy(true);
    try {
      await op();
      if (done) toast(done);
      after();
    } catch (err) {
      toast(memberErrorMessage(err, t), 'error');
    } finally {
      setBusy(false);
    }
  };

  return {
    busy,
    toggle: () => run(() => setMemberEnabled(email, !enabled), t(enabled ? 'disabledToast' : 'enabledToast', { email })),
    revoke: () => run(() => revokeInvitation(email), t('revokedToast', { email })),
    reissue: () => run(async () => setReissued((await reissueInvitation(email)).invitationCode), null),
    remove: async () => {
      const question = { title: t('removeTitle'), description: t('removeConfirm', { email }), confirmLabel: t('removeButton'), destructive: true };
      if (await confirm(question)) await run(() => removeMember(email), t('removedToast', { email }), onRemoved);
    },
    issued: reissued && <InvitationIssued email={email} code={reissued} onDone={() => setReissued(null)} />,
  };
}

export function MemberMenu({ member, onChanged }: { member: Member; onChanged: () => void }) {
  const { t } = useTranslation('members');
  const navigate = useNavigate();
  const { busy, toggle, revoke, reissue, remove, issued } = useMemberActions(member, onChanged, onChanged);
  return (
    <>
      {issued}
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <IconButton label={t('actionsFor', { email: member.email })} size="sm" disabled={busy}>
            <MoreHorizontal size={16} />
          </IconButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end">
          <DropdownMenuItem onClick={() => navigate(memberPath(member.email))}>{t('editAccess')}</DropdownMenuItem>
          {member.invitationPending ? (
            <>
              <DropdownMenuItem onClick={() => void reissue()}>{t('reissueInvitation')}</DropdownMenuItem>
              <DropdownMenuItem onClick={() => void revoke()}>{t('revokeInvitation')}</DropdownMenuItem>
            </>
          ) : (
            <DropdownMenuItem onClick={() => void toggle()}>{member.enabled ? t('disableMember') : t('enableMember')}</DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem onClick={() => void remove()} className="text-destructive">{t('removeButton')}</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </>
  );
}

export function MemberButtons({ member, onChanged, onRemoved }: { member: Member; onChanged: () => void; onRemoved: () => void }) {
  const { t } = useTranslation('members');
  const { busy, toggle, revoke, reissue, remove, issued } = useMemberActions(member, onChanged, onRemoved);
  return (
    <>
      {issued}
      {member.invitationPending ? (
        <>
          <Button variant="outline" size="sm" onClick={reissue} disabled={busy}><RefreshCw size={14} /> {t('reissueInvitation')}</Button>
          <Button variant="outline" size="sm" onClick={revoke} disabled={busy}><X size={14} /> {t('revokeInvitation')}</Button>
        </>
      ) : (
        <Button variant="outline" size="sm" onClick={toggle} disabled={busy}>
          {member.enabled ? <Ban size={14} /> : <Power size={14} />} {member.enabled ? t('disableMember') : t('enableMember')}
        </Button>
      )}
      <Button variant="destructive" size="sm" onClick={remove} disabled={busy}><Trash2 size={14} /> {t('removeButton')}</Button>
    </>
  );
}
