// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which role each group of the directory grants in its tenant. The list is saved as a whole, in
// place of the one that was read: the server refuses when somebody else saved another one since.
//
// A directory's groups never give a role with full authority. For a SAML connection such a role is
// not offered. On an OpenID Connect connection a sign-in gives it, so it needs a tick of its own.
//
// A group is matched exactly, spaces included, so it is sent as it was entered.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, Trash2 } from 'lucide-react';
import { listRoles, type AdminRole } from '@/lib/api/admin';
import { getRoleMappings, setRoleMappings, type ConnectionProtocol, type RoleMapping } from '@/lib/api/scim-directories';
import { useQuery } from '@/lib/hooks/use-query';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { Input } from '@/components/ui/input';
import { QueryBoundary } from '@/components/ui/query-boundary';
import { SectionPanel } from '@/components/ui/section-panel';
import { useReload } from '@/routes/common';
import type { DirectoryPartProps } from './ScimPanel';
import '@/i18n/lazy/identityProviders';

interface PanelProps extends DirectoryPartProps {
  protocol: ConnectionProtocol;
  tenant: string;
  /** Why the list cannot be saved now, or null. */
  off: string | null;
}

export function RoleMappingsPanel(props: PanelProps) {
  const { t } = useTranslation('identityProviders');
  const { protocol, token, tenant } = props;
  const [version, reload] = useReload();
  const query = useQuery(
    () => Promise.all([getRoleMappings(protocol, token, tenant), listRoles('tenant')]).then(([mappings, roles]) => ({ mappings, roles })),
    [protocol, token, tenant, version],
    [protocol, token, tenant],
  );
  return (
    <SectionPanel title={t('mappingsTitle')} description={protocol === 'saml' ? t('mappingsDescription') : t('mappingsDescriptionOidc')}>
      <QueryBoundary query={query}>
        {query.data && (
          <Editor
            key={JSON.stringify(query.data.mappings)}
            {...props}
            {...query.data}
            locked={props.locked || query.current === undefined}
            run={(act, done) => props.run(act, done).finally(reload)}
          />
        )}
      </QueryBoundary>
    </SectionPanel>
  );
}

function Editor({ protocol, token, tenant, mappings, roles, locked, off, run }: PanelProps & { mappings: RoleMapping[]; roles: AdminRole[] }) {
  const { t } = useTranslation('identityProviders');
  const saved = mappings.map(({ group, role }) => ({ group, role }));
  const [rows, setRows] = useState(saved);
  const [acknowledged, setAcknowledged] = useState(false);
  const full = new Set([
    ...roles.filter((r) => r.authorities.includes('*')).map((r) => r.token),
    ...mappings.filter((m) => m.fullAuthority).map((m) => m.role),
  ]);
  const saml = protocol === 'saml';
  const offered = roles.filter((r) => !saml || !full.has(r.token)).map((r) => ({ value: r.token, label: r.name || r.token }));
  // A line keeps showing the role it has, even one that is not offered.
  const optionsFor = (role: string) =>
    role === '' || offered.some((o) => o.value === role) ? offered : [...offered, { value: role, label: roles.find((r) => r.token === role)?.name || role }];
  const complete = rows.every((r) => r.group.trim() !== '' && r.role !== '');
  const changed = JSON.stringify(rows) !== JSON.stringify(saved);
  const grantsFull = rows.some((r) => full.has(r.role));
  const needsTick = grantsFull && !saml;
  // A tick is for the list it was given on.
  const change = (next: typeof rows) => {
    setRows(next);
    setAcknowledged(false);
  };
  const set = (at: number, part: Partial<(typeof rows)[number]>) => change(rows.map((r, i) => (i === at ? { ...r, ...part } : r)));

  return (
    <div className="space-y-3">
      {rows.length === 0 && <p className="text-sm text-muted-foreground">{t('mappingsEmpty')}</p>}
      {rows.map((row, i) => (
        <div key={i} className="flex flex-wrap items-end gap-2">
          <div className="min-w-48 flex-1">
            <FormField label={t('mappingGroupLabel')} htmlFor={`mapping-group-${i}`}>
              <Input id={`mapping-group-${i}`} autoComplete="off" value={row.group} onChange={(e) => set(i, { group: e.target.value })} />
            </FormField>
          </div>
          <div className="min-w-48 flex-1">
            <FormField label={t('mappingRoleLabel')} htmlFor={`mapping-role-${i}`}>
              <Combobox id={`mapping-role-${i}`} options={optionsFor(row.role)} value={row.role} onChange={(role) => set(i, { role })} placeholder={t('mappingRolePlaceholder')} />
            </FormField>
          </div>
          <IconButton label={t('mappingRemoveAria', { number: i + 1 })} onClick={() => change(rows.filter((_, at) => at !== i))}>
            <Trash2 size={14} />
          </IconButton>
        </div>
      ))}
      {changed && needsTick && (
        <CheckboxField label={t('mappingsAcknowledge')} hint={t('mappingsAcknowledgeHint')} checked={acknowledged} onChange={setAcknowledged} />
      )}
      <div className="flex flex-wrap gap-2">
        <Button variant="outline" onClick={() => change([...rows, { group: '', role: '' }])}>
          <Plus size={16} /> {t('mappingAddButton')}
        </Button>
        <Button
          disabled={locked || off != null || !changed || !complete || (needsTick && !acknowledged)}
          disabledReason={off}
          onClick={() => void run(() => setRoleMappings(protocol, token, tenant, rows, saved, acknowledged || (saml && grantsFull)), t('mappingsSavedToast'))}
        >
          {t('mappingsSaveButton')}
        </Button>
      </div>
    </div>
  );
}
