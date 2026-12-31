// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which role each group of the directory grants in its tenant. The list is saved as a whole, and
// a role with full authority over the tenant needs a tick of its own.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Plus, Trash2 } from 'lucide-react';
import { listRoles, type AdminRole } from '@/lib/api/admin';
import { getRoleMappings, setRoleMappings, type ConnectionProtocol, type RoleMapping } from '@/lib/api/scim-directories';
import { useQuery } from '@/lib/hooks/use-query';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { Combobox } from '@/components/ui/combobox';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { IconButton } from '@/components/ui/icon-button';
import { Input } from '@/components/ui/input';
import { LoadingState } from '@/components/ui/loading-state';
import { SectionPanel } from '@/components/ui/section-panel';
import { useReload } from '@/routes/common';
import type { DirectoryPartProps } from './ScimPanel';
import '@/i18n/lazy/identityProviders';

type PanelProps = DirectoryPartProps & { protocol: ConnectionProtocol; tenant: string };

export function RoleMappingsPanel(props: PanelProps) {
  const { t } = useTranslation('identityProviders');
  const { protocol, token, tenant } = props;
  const [version, reload] = useReload();
  const { data, loading, error, refetch } = useQuery(
    () => Promise.all([getRoleMappings(protocol, token, tenant), listRoles('tenant')]).then(([mappings, roles]) => ({ mappings, roles })),
    [protocol, token, tenant, version],
    [protocol, token, tenant],
  );
  return (
    <SectionPanel title={t('mappingsTitle')} description={protocol === 'saml' ? t('mappingsDescription') : t('mappingsDescriptionOidc')}>
      {data ? (
        <Editor
          key={JSON.stringify(data.mappings)}
          {...props}
          {...data}
          locked={props.locked || loading}
          run={(act, done) => props.run(act, done).finally(reload)}
        />
      ) : loading ? (
        <LoadingState />
      ) : (
        <ErrorState description={error ?? ''} onRetry={refetch} />
      )}
    </SectionPanel>
  );
}

function Editor({ protocol, token, tenant, mappings, roles, locked, run }: PanelProps & { mappings: RoleMapping[]; roles: AdminRole[] }) {
  const { t } = useTranslation('identityProviders');
  const [rows, setRows] = useState(mappings.map(({ group, role }) => ({ group, role })));
  const [acknowledged, setAcknowledged] = useState(false);
  const known = new Set(roles.map((r) => r.token));
  const options = [
    ...roles.map((r) => ({ value: r.token, label: r.name || r.token })),
    ...mappings.filter((m) => !known.has(m.role)).map((m) => ({ value: m.role })),
  ];
  const full = new Set([
    ...roles.filter((r) => r.authorities.includes('*')).map((r) => r.token),
    ...mappings.filter((m) => m.fullAuthority).map((m) => m.role),
  ]);
  const wanted = rows.map((r) => ({ group: r.group.trim(), role: r.role }));
  const complete = wanted.every((r) => r.group !== '' && r.role !== '');
  const changed = JSON.stringify(wanted) !== JSON.stringify(mappings.map(({ group, role }) => ({ group, role })));
  const needsTick = wanted.some((r) => full.has(r.role));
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
              <Combobox id={`mapping-role-${i}`} options={options} value={row.role} onChange={(role) => set(i, { role })} placeholder={t('mappingRolePlaceholder')} />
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
          disabled={locked || !changed || !complete || (needsTick && !acknowledged)}
          onClick={() => void run(() => setRoleMappings(protocol, token, tenant, wanted, acknowledged), t('mappingsSavedToast'))}
        >
          {t('mappingsSaveButton')}
        </Button>
      </div>
    </div>
  );
}
