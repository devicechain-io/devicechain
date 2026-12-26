// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { Link, useNavigate, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Trash2 } from 'lucide-react';
import { PageShell } from '@/components/ui/page-shell';
import { PendingPage } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { IdField } from '@/components/ui/id-field';
import { ErrorBanner } from '@/components/ui/error-banner';
import { useToast } from '@/components/ui/toast';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { AuthorityChecklist } from '@/components/AuthorityChecklist';
import { useAuth } from '@/auth/AuthProvider';
import { isCreateAddress } from '@/lib/create-address';
import { useQuery } from '@/lib/hooks/use-query';
import { mayWrite } from '@/lib/scope';
import {
  createTenantRole,
  deleteTenantRole,
  listTenantAuthorities,
  listTenantRoles,
  updateTenantRole,
  type TenantRole,
} from '@/lib/api/members';
import { memberErrorMessage } from '@/routes/members/memberErrors';
import { recordName, quotedRecord } from '@/lib/record-name';

// RoleDetailPage defines a new tenant role (/roles/new) or shows one (/roles/:token). A
// role this tenant defined is edited here; an operator's role is shown read-only, because
// only the operator can change it.
export default function RoleDetailPage() {
  const { t } = useTranslation('members');
  const { token } = useParams<{ token: string }>();
  const creating = token === undefined;
  const query = useQuery(listTenantRoles, []);
  const { data: roles } = query;
  const { data: vocabulary } = useQuery(listTenantAuthorities, []);
  const role = creating ? null : ((roles ?? []).find((r) => r.token === token) ?? null);

  if (!creating && !role) return <PendingPage id={token} query={query} />;
  return (
    <PageShell title={role ? role.name || role.token : t('newRole')}>
      <RoleForm key={role?.token ?? 'new'} role={role} vocabulary={vocabulary ?? []} />
    </PageShell>
  );
}

function RoleForm({ role, vocabulary }: { role: TenantRole | null; vocabulary: string[] }) {
  const { t } = useTranslation('members');
  const navigate = useNavigate();
  const { toast } = useToast();
  const confirm = useConfirm();
  const { claims } = useAuth();
  const held = claims?.authorities ?? [];
  const instanceRole = role?.owner === 'INSTANCE';
  const editable = mayWrite(claims, 'role:write') && !instanceRole;

  const [token, setToken] = useState(role?.token ?? '');
  const [name, setName] = useState(role?.name ?? '');
  const [description, setDescription] = useState(role?.description ?? '');
  const [authorities, setAuthorities] = useState<string[]>(role ? [...role.authorities] : []);
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  const fail = (err: unknown) => setFormError(memberErrorMessage(err, t, { CONFLICT: 'members:errorRoleTokenTaken' }));

  const submit = async () => {
    setFormError(null);
    setBusy(true);
    try {
      if (role) {
        // The form shows all three fields, so it states the full end state: a cleared box
        // clears the field rather than leaving it alone.
        await updateTenantRole(role.token, {
          name: name.trim() || null,
          description: description.trim() || null,
          authorities,
        });
        toast(t('roleSavedToast', { token: recordName({ token: role.token, name }) }));
      } else {
        const created = token.trim();
        await createTenantRole({
          token: created,
          name: name.trim() || undefined,
          description: description.trim() || undefined,
          authorities,
        });
        toast(t('roleCreatedToast', { token: recordName({ token: created, name }) }));
        navigate(`/roles/${encodeURIComponent(created)}`, { replace: true });
      }
    } catch (err) {
      fail(err);
    } finally {
      setBusy(false);
    }
  };

  const remove = async () => {
    if (!role) return;
    if (
      !(await confirm({
        title: t('deleteRoleTitle'),
        description: t('deleteRoleConfirm', { token: quotedRecord(role) }),
        confirmLabel: t('deleteRole'),
        destructive: true,
      }))
    )
      return;
    try {
      await deleteTenantRole(role.token);
      toast(t('roleDeletedToast', { token: recordName(role) }));
      navigate('/roles');
    } catch (err) {
      fail(err);
    }
  };

  return (
    <div className="space-y-4">
      {formError && <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />}
      {instanceRole && <p className="text-sm text-muted-foreground">{t('instanceRoleReadOnly')}</p>}
      <SectionPanel>
        <div className="space-y-4">
          <FormField label={t('common:colName')} htmlFor="tr-name">
            <Input id="tr-name" value={name} disabled={!editable} onChange={(e) => setName(e.target.value)} />
          </FormField>
          <IdField id="tr-token" entityType="role" value={token} onChange={setToken} seed={name} locked={!!role} besideCreatePage />
          <FormField label={t('common:colDescription')} htmlFor="tr-desc">
            <Input
              id="tr-desc"
              value={description}
              disabled={!editable}
              onChange={(e) => setDescription(e.target.value)}
            />
          </FormField>
        </div>
      </SectionPanel>
      <SectionPanel title={t('colAuthorities')} description={editable ? t('authoritiesHint') : undefined}>
        <AuthorityChecklist
          vocabulary={vocabulary}
          value={authorities}
          onChange={setAuthorities}
          held={held}
          readOnly={!editable}
        />
      </SectionPanel>
      {editable && (
        <div className="flex gap-2">
          <Button onClick={submit} loading={busy} disabled={busy || (!role && (!token.trim() || isCreateAddress(token)))}>
            {role ? t('common:saveChanges') : t('createRole')}
          </Button>
          {!role && (
            <Button asChild variant="ghost">
              <Link to="/roles">{t('common:cancel')}</Link>
            </Button>
          )}
          {role && (
            <Button variant="destructive" onClick={remove}>
              <Trash2 size={14} /> {t('deleteRole')}
            </Button>
          )}
        </div>
      )}
    </div>
  );
}
