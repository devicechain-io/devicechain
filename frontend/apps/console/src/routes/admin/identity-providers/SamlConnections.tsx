// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The SAML part of the Identity providers list, and the form that creates a connection. Creating
// one trusts nothing in the provider's metadata: a person does that on the connection's page.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router-dom';
import { Plus } from 'lucide-react';
import { listTenants } from '@/lib/api/admin';
import { createSamlConnection, getSsoPreviews, listSamlConnections } from '@/lib/api/saml-connections';
import { useQuery } from '@/lib/hooks/use-query';
import { FormDrawer } from '@/components/registry';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  dataTableLinkedRow,
  DataTableRow,
} from '@/components/ui/data-table';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { FormField } from '@/components/ui/form-field';
import { IdField } from '@/components/ui/id-field';
import { Input } from '@/components/ui/input';
import { LoadingState } from '@/components/ui/loading-state';
import { RecordCell } from '@/components/ui/record-cell';
import { SectionPanel } from '@/components/ui/section-panel';
import { useToast } from '@/components/ui/toast';
import { errMessage, StatusBadge } from '@/routes/common';
import { tenantOption } from '../tenants/TenantName';
import { samlConnectionPath } from './paths';
import { checkMetadata, SAML_METADATA_MAX_BYTES, samlCreateRequest, validateSamlCreate } from './samlForm';
import { TextFileInput } from './TextFileInput';
import '@/i18n/lazy/identityProviders';

export const SAML_SWITCH = 'functionalAreas.user-management.samlPreview';

export function SamlConnections() {
  const { t } = useTranslation('identityProviders');
  const { toast } = useToast();
  const navigate = useNavigate();
  const [creating, setCreating] = useState(false);
  const { data, loading, error, refetch } = useQuery(
    () => Promise.all([getSsoPreviews(), listSamlConnections()]).then(([previews, list]) => ({ on: previews.saml, list })),
    [],
  );
  const create = (
    <Button onClick={() => setCreating(true)} data-shot="new-saml-button">
      <Plus size={16} /> {t('samlNewButton')}
    </Button>
  );
  return (
    <SectionPanel title={t('samlTitle')} description={t('samlDescription')} action={data?.on ? create : undefined}>
      <FormDrawer shot="saml-connection-new" open={creating} onOpenChange={setCreating} title={t('samlNewDrawerTitle')}>
        <SamlCreateForm
          onDone={(token) => {
            toast(t('samlCreatedToast', { token }));
            navigate(samlConnectionPath(token));
          }}
        />
      </FormDrawer>
      {loading && !data ? (
        <LoadingState description={t('loadingConnections')} />
      ) : !data ? (
        <ErrorState description={error ?? ''} onRetry={refetch} />
      ) : (
        <div className="space-y-4">
          {!data.on && <p className="text-sm text-muted-foreground">{t('samlOff', { setting: SAML_SWITCH })}</p>}
          {data.list.length > 0 ? (
            <DataTable>
              <DataTableHead>
                <DataTableHeaderCell>{t('common:colName')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('samlTenantLabel')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('samlEntityIdLabel')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('colDomains')}</DataTableHeaderCell>
                <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
              </DataTableHead>
              <DataTableBody>
                {data.list.map((c) => (
                  <DataTableRow key={c.token} {...dataTableLinkedRow}>
                    <DataTableCell>
                      <RecordCell record={c} to={samlConnectionPath(c.token)} />
                    </DataTableCell>
                    <DataTableCell className="text-muted-foreground">{c.tenant ?? t('samlTenantGone')}</DataTableCell>
                    <DataTableCell className="break-all text-muted-foreground">{c.entityId}</DataTableCell>
                    <DataTableCell className="text-muted-foreground">
                      {c.domains.map((d) => d.domain).join(', ')}
                    </DataTableCell>
                    <DataTableCell>
                      <StatusBadge enabled={c.enabled} />
                    </DataTableCell>
                  </DataTableRow>
                ))}
              </DataTableBody>
            </DataTable>
          ) : (
            data.on && <EmptyState description={t('samlEmpty')} />
          )}
        </div>
      )}
    </SectionPanel>
  );
}

/** The provider's metadata, pasted or chosen as a file. */
export function MetadataInput(props: { value: string; onChange: (text: string) => void; disabled?: boolean }) {
  const { t } = useTranslation('identityProviders');
  const problem = checkMetadata(props.value);
  return (
    <TextFileInput
      {...props}
      label={t('samlMetadataLabel')}
      placeholder={t('samlMetadataPlaceholder')}
      accept=".xml,application/xml,text/xml,application/samlmetadata+xml"
      maxBytes={SAML_METADATA_MAX_BYTES}
      tooLarge={t('samlMetadataTooLargeError')}
      problem={problem && t(problem)}
    />
  );
}

function SamlCreateForm({ onDone }: { onDone: (token: string) => void }) {
  const { t } = useTranslation('identityProviders');
  const { data: tenants } = useQuery(listTenants, []);
  const [state, setState] = useState({ name: '', token: '', tenant: '', metadata: '' });
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const set = (patch: Partial<typeof state>) => setState((s) => ({ ...s, ...patch }));

  const submit = async () => {
    const problem = validateSamlCreate(state);
    setError(problem && t(problem));
    if (problem) return;
    setBusy(true);
    try {
      onDone((await createSamlConnection(samlCreateRequest(state))).token);
    } catch (err) {
      setError(errMessage(err));
      setBusy(false);
    }
  };

  return (
    <form
      className="space-y-4"
      onSubmit={(e) => {
        e.preventDefault();
        void submit();
      }}
      noValidate
    >
      {error && <ErrorBanner message={error} onDismiss={() => setError(null)} />}
      <FormField label={t('common:colName')} htmlFor="saml-name">
        <Input id="saml-name" value={state.name} onChange={(e) => set({ name: e.target.value })} />
      </FormField>
      <IdField
        id="saml-token"
        entityType="identity-provider"
        value={state.token}
        onChange={(token) => set({ token })}
        seed={state.name}
        description={t('samlIdDescription')}
      />
      <FormField label={t('samlTenantLabel')} htmlFor="saml-tenant" description={t('samlTenantDescription')}>
        <Combobox
          id="saml-tenant"
          options={(tenants ?? []).map(tenantOption)}
          value={state.tenant}
          onChange={(tenant) => set({ tenant })}
          allowClear={false}
        />
      </FormField>
      <FormField label={t('samlMetadataLabel')} description={t('samlMetadataDescription')}>
        <MetadataInput value={state.metadata} onChange={(metadata) => set({ metadata })} disabled={busy} />
      </FormField>
      <Button type="submit" loading={busy} disabled={busy}>
        {t('createButton')}
      </Button>
    </form>
  );
}
