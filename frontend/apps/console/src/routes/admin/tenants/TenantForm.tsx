// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { TokenField } from '@/components/ui/token-field';
import { Combobox } from '@/components/ui/combobox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { Checkbox } from '@/components/ui/checkbox';
import { useQuery } from '@/lib/hooks/use-query';
import { isEditConflict, useEditFields } from '../useEditFields';
import { optNum } from '@/lib/utils';
import { createTenant, updateTenant, listTenantTiers, type AdminTenantRecord } from '@/lib/api/admin';
import { errMessage } from '@/routes/common';
import { Textarea } from '@/components/ui/textarea';

function tenantFields(tenant?: AdminTenantRecord) {
  return {
    name: tenant?.name ?? '',
    tierToken: tenant?.tier.token ?? '',
    config: tenant?.config ?? '',
    aiExternalEnabled: tenant?.aiExternalEnabled === true,
    ingestReadingsPerSecond: tenant?.ingestReadingsPerSecond?.toString() ?? '',
    ingestBurst: tenant?.ingestBurst?.toString() ?? '',
    outboundCallsPerSecond: tenant?.outboundCallsPerSecond?.toString() ?? '',
    outboundBurst: tenant?.outboundBurst?.toString() ?? '',
    aiInferenceRequestsPerMinute: tenant?.aiInferenceRequestsPerMinute?.toString() ?? '',
    aiInferenceBurst: tenant?.aiInferenceBurst?.toString() ?? '',
    provisioningRegistrationsPerSecond: tenant?.provisioningRegistrationsPerSecond?.toString() ?? '',
    provisioningBurst: tenant?.provisioningBurst?.toString() ?? '',
    heldCommandCeiling: tenant?.heldCommandCeiling?.toString() ?? '',
    shedPriority: tenant?.shedPriority?.toString() ?? '',
    geoFencePositionCeiling: tenant?.geoFencePositionCeiling?.toString() ?? '',
    geoFenceCeiling: tenant?.geoFenceCeiling?.toString() ?? '',
    geoFencePositionBudget: tenant?.geoFencePositionBudget?.toString() ?? '',
  };
}

// Compare the values we send. A newly blank override clears it, an unchanged
// blank inherits without overwriting another operator's edit.
function tenantValues(fields: ReturnType<typeof tenantFields>) {
  return {
    name: fields.name.trim() || null,
    tierToken: fields.tierToken,
    config: fields.config.trim() || null,
    aiExternalEnabled: fields.aiExternalEnabled,
    ingestReadingsPerSecond: optNum(fields.ingestReadingsPerSecond),
    ingestBurst: optNum(fields.ingestBurst),
    outboundCallsPerSecond: optNum(fields.outboundCallsPerSecond),
    outboundBurst: optNum(fields.outboundBurst),
    aiInferenceRequestsPerMinute: optNum(fields.aiInferenceRequestsPerMinute),
    aiInferenceBurst: optNum(fields.aiInferenceBurst),
    provisioningRegistrationsPerSecond: optNum(fields.provisioningRegistrationsPerSecond),
    provisioningBurst: optNum(fields.provisioningBurst),
    heldCommandCeiling: optNum(fields.heldCommandCeiling),
    shedPriority: optNum(fields.shedPriority),
    geoFencePositionCeiling: optNum(fields.geoFencePositionCeiling),
    geoFenceCeiling: optNum(fields.geoFenceCeiling),
    geoFencePositionBudget: optNum(fields.geoFencePositionBudget),
  };
}

// Basic and Settings share one draft and save. The other tabs manage their
// own data. Creation requires a deliberate tier selection and defaults AI off.
export function TenantForm({
  tenant,
  onDone,
  onConflict,
  effectiveSettingsPanel,
  aiModelsPanel,
  deletionPanel,
}: {
  tenant?: AdminTenantRecord;
  onDone: (message: string) => void;
  onConflict?: () => void;
  // When provided (edit only), the form renders tabbed and this is the read-only
  // Effective-settings tab.
  effectiveSettingsPanel?: ReactNode;
  // The AI-models tab (edit only): the operator's per-function model assignment for this
  // tenant (ADR-065 S5c′). Its own mutations, not part of the tenant save — like the
  // Effective tab, the caller passes it in.
  aiModelsPanel?: ReactNode;
  /** Shown only while a deletion is in flight; see TenantDetailPage. */
  deletionPanel?: ReactNode;
}) {
  const { t } = useTranslation('tenants');
  const editing = tenant != null;
  const [token, setToken] = useState(tenant?.token ?? '');
  const { fields, baseline, saved: record, edit, accept } = useEditFields(tenant, tenantFields, tenantValues);
  const {
    name, tierToken, config, aiExternalEnabled, ingestReadingsPerSecond, ingestBurst, outboundCallsPerSecond, outboundBurst,
    aiInferenceRequestsPerMinute, aiInferenceBurst, provisioningRegistrationsPerSecond, provisioningBurst, heldCommandCeiling, shedPriority,
    geoFencePositionCeiling, geoFenceCeiling, geoFencePositionBudget,
  } = fields;
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const { data: tiers, error: tiersError } = useQuery(() => listTenantTiers(), []);

  const submit = async () => {
    setFormError(null);
    setBusy(true);
    try {
      const values = tenantValues(fields);
      if (editing) {
        const saved = tenantValues(baseline);
        const changes = Object.fromEntries(
          Object.entries(values).filter(([key, value]) => value !== saved[key as keyof typeof saved]),
        );
        // A revision read from a v1.16 pod mid-upgrade is unknown (''): send none.
        accept(await updateTenant(tenant.token, { ...(record?.revision && { expectedRevision: record.revision }), ...changes }));
        onDone(t('tenantUpdatedToast', { token: tenant.token }));
      } else {
        await createTenant({ token: token.trim(), ...values });
        onDone(t('tenantCreatedToast', { token: token.trim() }));
      }
    } catch (err) {
      if (editing && isEditConflict(err)) {
        setFormError(t('editConflict'));
        onConflict?.();
      } else {
        setFormError(errMessage(err));
      }
    } finally {
      setBusy(false);
    }
  };

  // The identity fields (Basic tab / top of the create form): token, name, tier, config.
  // Held as a fragment so create renders it inline and edit renders it in a tab.
  const identityFields = (
    <>
      <FormField
        label={t('common:colToken')}
        htmlFor="t-token"
        description={editing ? t('tokenDescription') : undefined}
      >
        {editing ? (
          <Input id="t-token" value={token} disabled />
        ) : (
          <TokenField
            id="t-token"
            entityType="tenant"
            value={token}
            onChange={setToken}
            seed={name}
            placeholder={t('tokenPlaceholder')}
          />
        )}
      </FormField>
      <FormField label={t('common:colName')} htmlFor="t-name">
        <Input id="t-name" value={name} placeholder={t('namePlaceholder')} onChange={(e) => edit({ name: e.target.value })} />
      </FormField>
      {/* The tenant's packaging tier (ADR-065) — one fact that several subsystems
          read: how the tenant is treated under contention, which AI models it may
          choose from, its default ceilings. Changing it takes effect within a
          minute and needs no restart. */}
      <FormField
        label={t('colTier')}
        htmlFor="t-tier"
        description={editing ? t('tierDescriptionEdit') : t('tierDescriptionCreate')}
      >
        {/* Tiers arrive in the operator's display order; the picker preserves it.
            A tier's name is the label, its token the muted second line — the same
            two facts, in the same order, an operator sees everywhere else. */}
        <Combobox
          id="t-tier"
          value={tierToken}
          onChange={(value) => edit({ tierToken: value })}
          placeholder={t('selectTierPlaceholder')}
          searchPlaceholder={t('searchTiersPlaceholder')}
          emptyMessage={t('tiersEmptyOption')}
          allowClear={false}
          options={(tiers ?? []).map((tr) => ({
            value: tr.token,
            label: tr.name || tr.token,
            description: tr.name ? tr.token : undefined,
          }))}
        />
        {tiersError && (
          <p className="mt-1 text-sm text-destructive">{t('tiersUnavailable', { error: tiersError })}</p>
        )}
      </FormField>
      <FormField label={t('configLabel')} htmlFor="t-config" description={t('configDescription')}>
        <Textarea
          id="t-config"
          value={config}
          placeholder={t('configPlaceholder')}
          onChange={(e) => edit({ config: e.target.value })}
        />
      </FormField>
    </>
  );

  // The governance ceilings + AI consent (Settings tab / lower half of the create form).
  const settingsFields = (
    <>
      <div className="grid grid-cols-2 gap-2">
        <FormField label={t('ingestRateLabel')} htmlFor="t-ingest-rate" description={t('inheritDefaultHint')}>
          <Input
            id="t-ingest-rate"
            type="number"
            min="0"
            value={ingestReadingsPerSecond}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ ingestReadingsPerSecond: e.target.value })}
          />
        </FormField>
        <FormField label={t('ingestBurstLabel')} htmlFor="t-ingest-burst" description={t('inheritDefaultHint')}>
          <Input
            id="t-ingest-burst"
            type="number"
            min="0"
            step="1"
            value={ingestBurst}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ ingestBurst: e.target.value })}
          />
        </FormField>
        <FormField
          label={t('outboundRateLabel')}
          htmlFor="t-outbound-rate"
          description={t('outboundRateDescription')}
        >
          <Input
            id="t-outbound-rate"
            type="number"
            min="0"
            value={outboundCallsPerSecond}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ outboundCallsPerSecond: e.target.value })}
          />
        </FormField>
        <FormField label={t('outboundBurstLabel')} htmlFor="t-outbound-burst" description={t('inheritDefaultHint')}>
          <Input
            id="t-outbound-burst"
            type="number"
            min="0"
            step="1"
            value={outboundBurst}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ outboundBurst: e.target.value })}
          />
        </FormField>
      </div>
      <div className="grid grid-cols-2 gap-2">
        <FormField
          label={t('provisioningRateLabel')}
          htmlFor="t-provisioning-rate"
          description={t('provisioningRateDescription')}
        >
          <Input
            id="t-provisioning-rate"
            type="number"
            min="0"
            value={provisioningRegistrationsPerSecond}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ provisioningRegistrationsPerSecond: e.target.value })}
          />
        </FormField>
        <FormField
          label={t('provisioningBurstLabel')}
          htmlFor="t-provisioning-burst"
          description={t('inheritDefaultHint')}
        >
          <Input
            id="t-provisioning-burst"
            type="number"
            min="0"
            step="1"
            value={provisioningBurst}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ provisioningBurst: e.target.value })}
          />
        </FormField>
      </div>
      {/* The per-tenant external-model consent gate (ADR-056 §6). */}
      <FormField label={t('aiRoutingLabel')} htmlFor="t-ai-external" description={t('aiRoutingDescription')}>
        <label className="flex items-center gap-2 text-sm">
          <Checkbox checked={aiExternalEnabled} onCheckedChange={(c) => edit({ aiExternalEnabled: c === true })} />
          <span>{t('aiRoutingCheckboxLabel')}</span>
        </label>
      </FormField>
      <div className="grid grid-cols-2 gap-2">
        <FormField label={t('aiRateLabel')} htmlFor="t-ai-rate" description={t('aiRateDescription')}>
          <Input
            id="t-ai-rate"
            type="number"
            min="0"
            value={aiInferenceRequestsPerMinute}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ aiInferenceRequestsPerMinute: e.target.value })}
          />
        </FormField>
        <FormField label={t('aiBurstLabel')} htmlFor="t-ai-burst" description={t('inheritDefaultHint')}>
          <Input
            id="t-ai-burst"
            type="number"
            min="0"
            step="1"
            value={aiInferenceBurst}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ aiInferenceBurst: e.target.value })}
          />
        </FormField>
      </div>
      <FormField
        label={t('heldCeilingLabel')}
        htmlFor="t-held-ceiling"
        description={t('heldCeilingDescription')}
      >
        <Input
          id="t-held-ceiling"
          type="number"
          min="0"
          step="1"
          value={heldCommandCeiling}
          placeholder={t('defaultPlaceholder')}
          onChange={(e) => edit({ heldCommandCeiling: e.target.value })}
        />
      </FormField>
      <FormField
        label={t('shedPriorityLabel')}
        htmlFor="t-shed-priority"
        description={t('shedPriorityDescription')}
      >
        <Input
          id="t-shed-priority"
          type="number"
          min="1"
          max="100"
          step="1"
          value={shedPriority}
          placeholder={t('defaultPlaceholder')}
          onChange={(e) => edit({ shedPriority: e.target.value })}
        />
      </FormField>
      {/* Said once, above all three, rather than in each description. It used to be said in the
          budget's description alone, which told an operator that only that one had a firm maximum
          — so a refusal on either of the others contradicted the copy that had just described it. */}
      <p className="text-sm text-muted-foreground">{t('fenceCapMaximumHint')}</p>
      <div className="grid gap-4 sm:grid-cols-2">
        <FormField
          label={t('fencePositionCeilingLabel')}
          htmlFor="t-fence-position-ceiling"
          description={t('fencePositionCeilingDescription')}
        >
          <Input
            id="t-fence-position-ceiling"
            type="number"
            min="1"
            step="1"
            value={geoFencePositionCeiling}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ geoFencePositionCeiling: e.target.value })}
          />
        </FormField>
        <FormField
          label={t('fenceCeilingLabel')}
          htmlFor="t-fence-ceiling"
          description={t('fenceCeilingDescription')}
        >
          <Input
            id="t-fence-ceiling"
            type="number"
            min="1"
            step="1"
            value={geoFenceCeiling}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => edit({ geoFenceCeiling: e.target.value })}
          />
        </FormField>
      </div>
      <FormField
        label={t('fencePositionBudgetLabel')}
        htmlFor="t-fence-position-budget"
        description={t('fencePositionBudgetDescription')}
      >
        <Input
          id="t-fence-position-budget"
          type="number"
          min="1"
          step="1"
          value={geoFencePositionBudget}
          placeholder={t('defaultPlaceholder')}
          onChange={(e) => edit({ geoFencePositionBudget: e.target.value })}
        />
      </FormField>
    </>
  );

  // One handler, so the button is the same act wherever it is rendered (both edit tabs).
  // A tenant is never un-tiered, so submit stays disabled until one is picked — the
  // client-side half of the required FK behind it.
  const saveButton = (
    <div className="flex gap-2">
      <Button onClick={submit} loading={busy} disabled={busy || !tierToken || (!editing && !token.trim())}>
        {editing ? t('common:saveChanges') : t('createTenantButton')}
      </Button>
    </div>
  );

  const errorBanner = formError && (
    <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />
  );

  // Create: one flat form. The caller (NewTenantPage) supplies the SectionPanel wrapper.
  if (!editing || effectiveSettingsPanel === undefined) {
    return (
      <div className="space-y-4">
        {errorBanner}
        {identityFields}
        {settingsFields}
        {saveButton}
      </div>
    );
  }

  // Edit: tabbed. Basic and Settings are two views of one save (see the component doc), so
  // each tab renders the same Save button and both persist edits from either tab. Each tab owns
  // its own SectionPanel, so the detail page renders this form WITHOUT wrapping it.
  return (
    <div className="space-y-4">
      {errorBanner}
      <Tabs defaultValue="basic">
        <TabsList>
          <TabsTrigger value="basic">{t('tabBasic')}</TabsTrigger>
          <TabsTrigger value="settings">{t('tabSettings')}</TabsTrigger>
          <TabsTrigger value="effective">{t('tabEffective')}</TabsTrigger>
          {aiModelsPanel !== undefined && <TabsTrigger value="ai-models">{t('tabAiModels')}</TabsTrigger>}
        {deletionPanel !== undefined && <TabsTrigger value="deletion">{t('tabDeletion')}</TabsTrigger>}
        </TabsList>
        <TabsContent value="basic">
          <SectionPanel>
            <div className="space-y-4">
              {identityFields}
              {saveButton}
            </div>
          </SectionPanel>
        </TabsContent>
        <TabsContent value="settings">
          <SectionPanel>
            <div className="space-y-4">
              {settingsFields}
              {saveButton}
            </div>
          </SectionPanel>
        </TabsContent>
        {/* Read-only view of what the Settings tab resolves to, folded onto the tier. */}
        <TabsContent value="effective">
          <SectionPanel title={t('tabEffective')}>{effectiveSettingsPanel}</SectionPanel>
        </TabsContent>
        {/* The operator's per-function AI model assignment (ADR-065 S5c′) — its own
            mutations, not part of the tenant save. */}
        {aiModelsPanel !== undefined && (
          <TabsContent value="ai-models">
            <SectionPanel title={t('tabAiModels')}>{aiModelsPanel}</SectionPanel>
          </TabsContent>
        )}
        {deletionPanel !== undefined && (
          <TabsContent value="deletion">
            <SectionPanel title={t('tabDeletion')}>{deletionPanel}</SectionPanel>
          </TabsContent>
        )}
      </Tabs>
    </div>
  );
}
