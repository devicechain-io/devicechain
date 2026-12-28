// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { NumberField } from '@/components/ui/number-field';
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { tenantName } from './TenantName';
import { Link } from 'react-router-dom';
import { Button } from '@/components/ui/button';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { CopyToken } from '@/components/ui/copy-token';
import { useAuth } from '@/auth/AuthProvider';
import { Combobox } from '@/components/ui/combobox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { useQuery } from '@/lib/hooks/use-query';
import { isEditConflict, useEditFields } from '../useEditFields';
import { optNum } from '@/lib/utils';
import { createTenant, updateTenant, listTenantTiers, listTenants, type AdminTenantRecord } from '@/lib/api/admin';
import { GraphQLRequestError } from '@devicechain/client';
import { attemptKey, clearAttempt, newAttempt, openAttempt, saveAttempt, type TenantAttempt, type TenantCreateValues } from './tenantAttempt';
import { errMessage } from '@/routes/common';
import { Textarea } from '@/components/ui/textarea';

function hasCode(err: unknown, code: string) {
  return err instanceof GraphQLRequestError && err.errors?.some((e) => e.extensions?.code === code) === true;
}

function tenantFields(tenant?: AdminTenantRecord | TenantCreateValues) {
  return {
    name: tenant?.name ?? '',
    tierToken: tenant ? ('tier' in tenant ? tenant.tier.token : tenant.tierToken) : '',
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
function tenantValues(fields: ReturnType<typeof tenantFields>): TenantCreateValues {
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

function sameValues(actual: TenantCreateValues, expected: TenantCreateValues) {
  return Object.entries(actual).every(([key, value]) => value === expected[key as keyof TenantCreateValues]);
}

// Basic and Settings share one draft and save. The other tabs manage their
// own data. Creation requires a deliberate tier selection and defaults AI off.
export function TenantForm({
  tenant,
  onDone,
  onConflict,
  securityPanel,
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
  /** How the tenant's people must sign in. Saved on its own, not with the form. */
  securityPanel?: ReactNode;
  // The AI-models tab (edit only): the operator's per-function model assignment for this
  // tenant (ADR-065 S5c′). Its own mutations, not part of the tenant save — like the
  // Effective tab, the caller passes it in.
  aiModelsPanel?: ReactNode;
  /** Shown only while a deletion is in flight; see TenantDetailPage. */
  deletionPanel?: ReactNode;
}) {
  // A number box holding text that is not a number reads as blank, which would clear the
  // setting. This editor has no form to refuse the submit, so Save waits until it is fixed.
  const numbers = useNumberValidity();
  const { t } = useTranslation('tenants');
  const editing = tenant != null;
  // Edit shows the stored id. Create shows a generated one, made and saved before anything is sent.
  const { identityToken } = useAuth();
  const key = attemptKey(identityToken);
  const [attempt, setAttempt] = useState<TenantAttempt>(() => (tenant ? { token: tenant.token } : openAttempt(key)));
  const token = attempt.token;
  // True when this id can never be ours (a deleted tenant's, or another tenant's): Create waits
  // for the operator to start a new attempt. A failed or unanswered send leaves it false and is resent.
  const [retired, setRetired] = useState(false);
  const [confirmedName, setConfirmedName] = useState<string | null>(null);
  const { fields, baseline, saved: record, edit, accept } = useEditFields(
    tenant, (row) => tenantFields(row ?? attempt.firstSent), tenantValues,
  );
  const {
    name, tierToken, config, aiExternalEnabled, ingestReadingsPerSecond, ingestBurst, outboundCallsPerSecond, outboundBurst,
    aiInferenceRequestsPerMinute, aiInferenceBurst, provisioningRegistrationsPerSecond, provisioningBurst, heldCommandCeiling, shedPriority,
    geoFencePositionCeiling, geoFenceCeiling, geoFencePositionBudget,
  } = fields;
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const { data: tiers, error: tiersError } = useQuery(() => listTenantTiers(), []);
  // Only for the same-name warning; a registry that cannot be read warns nothing.
  const { data: existing } = useQuery(() => (editing ? Promise.resolve([] as Awaited<ReturnType<typeof listTenants>>) : listTenants()), [editing]);
  const sameName =
    !editing && name.trim() !== '' && (existing ?? []).some((other) => other.purgeState === 'active' && other.name?.trim() === name.trim());
  const latestValues = useRef<TenantCreateValues | null>(null);
  useEffect(() => {
    // The operator can keep editing while the registry lookup is pending.
    latestValues.current = numbers.unreadable ? null : tenantValues(fields);
  }, [fields, numbers.unreadable]);

  const startAgain = () => {
    setAttempt(newAttempt(key));
    setRetired(false);
    setFormError(null);
  };

  const submit = async () => {
    if (numbers.unreadable) return;
    setFormError(null);
    setBusy(true);
    const values = tenantValues(fields);
    const firstSent = attempt.firstSent ?? values;
    try {
      if (editing) {
        const saved = tenantValues(baseline);
        const changes = Object.fromEntries(
          Object.entries(values).filter(([key, value]) => value !== saved[key as keyof typeof saved]),
        );
        accept(await updateTenant(tenant.token, { expectedRevision: record!.revision, ...changes }));
        onDone(t('tenantUpdatedToast', { name: tenantName({ token: tenant.token, name: values.name }) }));
      } else {
        if (!attempt.firstSent) {
          const sent = { token, firstSent };
          saveAttempt(key, sent);
          setAttempt(sent);
        }
        await createTenant({ token, ...values });
        clearAttempt(key);
        onDone(t('tenantCreatedToast', { name: tenantName({ token, name: values.name }) }));
      }
    } catch (err) {
      if (editing && isEditConflict(err)) {
        setFormError(t('editConflict'));
        onConflict?.();
      } else if (!editing && hasCode(err, 'TENANT_DELETED')) {
        setRetired(true);
        setFormError(t('idRetired', { id: token }));
      } else if (!editing && isEditConflict(err)) {
        await resolveConflict(firstSent);
      } else {
        // The server answered and refused the request: nothing was created, so what was sent is
        // not what a later conflict should be judged against. A lost answer keeps it.
        if (!editing && err instanceof GraphQLRequestError && err.errors?.length) {
          const refused = { token };
          saveAttempt(key, refused);
          setAttempt(refused);
        }
        setFormError(errMessage(err));
      }
    } finally {
      setBusy(false);
    }
  };

  const resolveConflict = async (firstSent: TenantCreateValues) => {
    try {
      const found = (await listTenants()).find((other) => other.token === token);
      if (found?.purgeState === 'active' && sameValues(tenantValues(tenantFields(found)), firstSent)) {
        clearAttempt(key);
        if (latestValues.current && sameValues(latestValues.current, firstSent)) {
          onDone(t('tenantCreatedToast', { name: tenantName({ token, name: firstSent.name }) }));
        } else {
          setConfirmedName(found.name ?? token);
        }
      } else if (found) {
        // Someone else's id stays theirs: resending would only be refused again, so the
        // operator is offered a new attempt (never made one automatically).
        setRetired(true);
        setFormError(t('idTakenByOther', { id: token }));
      } else {
        setFormError(t('idConflictUnresolved', { id: token }));
      }
    } catch {
      setFormError(t('idConflictUnresolved', { id: token }));
    }
  };

  // The identity fields (Basic tab / top of the create form): token, name, tier, config.
  // Held as a fragment so create renders it inline and edit renders it in a tab.
  const identityFields = (
    <>
      <FormField
        label={editing ? t('common:colToken') : t('tenantIdLabel')}
        htmlFor="t-token"
        description={editing ? t('tokenDescription') : t('tenantIdDescription')}
      >
        {editing ? <Input id="t-token" value={token} disabled /> : <CopyToken value={token} className="max-w-none" />}
      </FormField>
      <FormField label={t('common:colName')} htmlFor="t-name">
        <Input id="t-name" value={name} placeholder={t('namePlaceholder')} onChange={(e) => edit({ name: e.target.value })} />
        {sameName && <p className="mt-1 text-sm text-warning">{t('sameNameWarning')}</p>}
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
        <Textarea code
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
    <NumberValidityScope validity={numbers}>
      <FormRow>
        <FormField label={t('ingestRateLabel')} htmlFor="t-ingest-rate" description={t('inheritDefaultHint')}>
          <NumberField emptyOnInvalid inputMode="decimal"
            id="t-ingest-rate"
            min="0"
            value={ingestReadingsPerSecond}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ ingestReadingsPerSecond: raw })}
          />
        </FormField>
        <FormField label={t('ingestBurstLabel')} htmlFor="t-ingest-burst" description={t('inheritDefaultHint')}>
          <NumberField emptyOnInvalid
            id="t-ingest-burst"
            min="0"
            step="1"
            value={ingestBurst}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ ingestBurst: raw })}
          />
        </FormField>
        <FormField
          label={t('outboundRateLabel')}
          htmlFor="t-outbound-rate"
          description={t('outboundRateDescription')}
        >
          <NumberField emptyOnInvalid inputMode="decimal"
            id="t-outbound-rate"
            min="0"
            value={outboundCallsPerSecond}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ outboundCallsPerSecond: raw })}
          />
        </FormField>
        <FormField label={t('outboundBurstLabel')} htmlFor="t-outbound-burst" description={t('inheritDefaultHint')}>
          <NumberField emptyOnInvalid
            id="t-outbound-burst"
            min="0"
            step="1"
            value={outboundBurst}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ outboundBurst: raw })}
          />
        </FormField>
      </FormRow>
      <FormRow>
        <FormField
          label={t('provisioningRateLabel')}
          htmlFor="t-provisioning-rate"
          description={t('provisioningRateDescription')}
        >
          <NumberField emptyOnInvalid inputMode="decimal"
            id="t-provisioning-rate"
            min="0"
            value={provisioningRegistrationsPerSecond}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ provisioningRegistrationsPerSecond: raw })}
          />
        </FormField>
        <FormField
          label={t('provisioningBurstLabel')}
          htmlFor="t-provisioning-burst"
          description={t('inheritDefaultHint')}
        >
          <NumberField emptyOnInvalid
            id="t-provisioning-burst"
            min="0"
            step="1"
            value={provisioningBurst}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ provisioningBurst: raw })}
          />
        </FormField>
      </FormRow>
      {/* The per-tenant external-model consent gate (ADR-056 §6). */}
      <FormField label={t('aiRoutingLabel')} htmlFor="t-ai-external" description={t('aiRoutingDescription')}>
        <CheckboxField
          label={t('aiRoutingCheckboxLabel')}
          checked={aiExternalEnabled}
          onChange={(c) => edit({ aiExternalEnabled: c })}
        />
      </FormField>
      <FormRow>
        <FormField label={t('aiRateLabel')} htmlFor="t-ai-rate" description={t('aiRateDescription')}>
          <NumberField emptyOnInvalid inputMode="decimal"
            id="t-ai-rate"
            min="0"
            value={aiInferenceRequestsPerMinute}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ aiInferenceRequestsPerMinute: raw })}
          />
        </FormField>
        <FormField label={t('aiBurstLabel')} htmlFor="t-ai-burst" description={t('inheritDefaultHint')}>
          <NumberField emptyOnInvalid
            id="t-ai-burst"
            min="0"
            step="1"
            value={aiInferenceBurst}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ aiInferenceBurst: raw })}
          />
        </FormField>
      </FormRow>
      <FormField
        label={t('heldCeilingLabel')}
        htmlFor="t-held-ceiling"
        description={t('heldCeilingDescription')}
      >
        <NumberField emptyOnInvalid
          id="t-held-ceiling"
          min="0"
          step="1"
          value={heldCommandCeiling}
          placeholder={t('defaultPlaceholder')}
          onValueChange={(raw) => edit({ heldCommandCeiling: raw })}
        />
      </FormField>
      <FormField
        label={t('shedPriorityLabel')}
        htmlFor="t-shed-priority"
        description={t('shedPriorityDescription')}
      >
        <NumberField emptyOnInvalid
          id="t-shed-priority"
          min="1"
          max="100"
          step="1"
          value={shedPriority}
          placeholder={t('defaultPlaceholder')}
          onValueChange={(raw) => edit({ shedPriority: raw })}
        />
      </FormField>
      {/* Said once, above all three, rather than in each description. It used to be said in the
          budget's description alone, which told an operator that only that one had a firm maximum
          — so a refusal on either of the others contradicted the copy that had just described it. */}
      <p className="text-sm text-muted-foreground">{t('fenceCapMaximumHint')}</p>
      <FormRow>
        <FormField
          label={t('fencePositionCeilingLabel')}
          htmlFor="t-fence-position-ceiling"
          description={t('fencePositionCeilingDescription')}
        >
          <NumberField emptyOnInvalid
            id="t-fence-position-ceiling"
            min="1"
            step="1"
            value={geoFencePositionCeiling}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ geoFencePositionCeiling: raw })}
          />
        </FormField>
        <FormField
          label={t('fenceCeilingLabel')}
          htmlFor="t-fence-ceiling"
          description={t('fenceCeilingDescription')}
        >
          <NumberField emptyOnInvalid
            id="t-fence-ceiling"
            min="1"
            step="1"
            value={geoFenceCeiling}
            placeholder={t('defaultPlaceholder')}
            onValueChange={(raw) => edit({ geoFenceCeiling: raw })}
          />
        </FormField>
      </FormRow>
      <FormField
        label={t('fencePositionBudgetLabel')}
        htmlFor="t-fence-position-budget"
        description={t('fencePositionBudgetDescription')}
      >
        <NumberField emptyOnInvalid
          id="t-fence-position-budget"
          min="1"
          step="1"
          value={geoFencePositionBudget}
          placeholder={t('defaultPlaceholder')}
          onValueChange={(raw) => edit({ geoFencePositionBudget: raw })}
        />
      </FormField>
    </NumberValidityScope>
  );

  // One handler, so the button is the same act wherever it is rendered (both edit tabs).
  // A tenant is never un-tiered, so submit stays disabled until one is picked — the
  // client-side half of the required FK behind it.
  const saveButton = (
    <div className="flex gap-2">
      <Button onClick={submit} loading={busy} disabled={busy || retired || confirmedName !== null || !tierToken || (!editing && !name.trim()) || numbers.unreadable}
        disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}>
        {editing ? t('common:saveChanges') : t('createTenantButton')}
      </Button>
      {!editing && (
        <Button asChild variant="ghost">
          <Link to="/admin/tenants">{t('common:cancel')}</Link>
        </Button>
      )}
      {retired && (
        <Button variant="outline" onClick={startAgain}>
          {t('newAttemptButton')}
        </Button>
      )}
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
        {confirmedName !== null && (
          <div className="flex flex-wrap items-center gap-3">
            <p role="status" className="text-sm">{t('createdAsFirstSent', { name: confirmedName })}</p>
            <Button asChild variant="outline">
              <Link to={`/admin/tenants/${encodeURIComponent(token)}`}>{t('openCreatedTenant')}</Link>
            </Button>
          </div>
        )}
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
          {securityPanel !== undefined && <TabsTrigger value="security">{t('tabSecurity')}</TabsTrigger>}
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
        {securityPanel !== undefined && (
          <TabsContent value="security" className="space-y-6">{securityPanel}</TabsContent>
        )}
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
