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
import { optNum } from '@/lib/utils';
import { createTenant, updateTenant, listTenantTiers, type AdminTenant } from '@/lib/api/admin';
import { errMessage } from '@/routes/common';
import { Textarea } from '@/components/ui/textarea';

// TenantForm creates a tenant (tenant absent) or edits one (tenant present, with
// its token fixed). Shared by the new + detail pages.
//
// LAYOUT. Create is a single flat form. Edit is TABBED: Basic (token/name/tier/config)
// and Settings (the governance ceilings + AI consent), plus two caller-supplied tabs that
// are NOT part of the tenant save — Effective settings (effectiveSettingsPanel, a read-only
// view of the result) and AI models (aiModelsPanel, the operator's per-function model
// assignment, ADR-065 S5c′, with its own mutations). Basic and Settings are two VIEWS OF ONE SAVE,
// not two independent forms: a tenant update sends name/tier/config and the ceilings
// together, so both tabs share this component's state and its single `submit`, and each
// renders the same Save button.
//
// 🔴 THE REASON FOR THE SHARED SUBMIT HAS CHANGED AND THE STRUCTURE HAS NOT BEEN REVISITED.
// It was a correctness requirement: updateTenant was a full replace, so a per-tab save
// omitting a field the other tab owned SILENTLY RESET it — and the AI-consent flag, sent
// explicitly on every save, was not merely stale but flipped. Under the partial update an
// omitted field is left alone, so a per-tab submit would be safe PROVIDED each tab omitted
// the keys it does not own; what is not safe is the idiom this form actually uses, which
// spells a blank field as an explicit `null` and would therefore still clear it. Splitting
// the tabs is a deliberate piece of work, not a consequence of the conversion, and it is
// not done here.
export function TenantForm({
  tenant,
  onDone,
  effectiveSettingsPanel,
  aiModelsPanel,
  deletionPanel,
}: {
  tenant?: AdminTenant;
  onDone: (message: string) => void;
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
  const [name, setName] = useState(tenant?.name ?? '');
  // The packaging tier (ADR-065). Required — every tenant has one, so a new tenant
  // starts with NO tier selected and the operator must choose. Deliberately not
  // pre-filled with a "sensible default": defaulting it would quietly recreate the
  // un-tiered tenant the required FK exists to rule out, and which tier a customer
  // is on is a commercial decision, not a form convenience.
  const [tierToken, setTierToken] = useState(tenant?.tier.token ?? '');
  const [savedTier, setSavedTier] = useState(tierToken);
  const [config, setConfig] = useState(tenant?.config ?? '');
  const [ingestRate, setIngestRate] = useState(tenant?.ingestReadingsPerSecond?.toString() ?? '');
  const [ingestBurst, setIngestBurst] = useState(tenant?.ingestBurst?.toString() ?? '');
  const [outboundRate, setOutboundRate] = useState(tenant?.outboundCallsPerSecond?.toString() ?? '');
  const [outboundBurst, setOutboundBurst] = useState(tenant?.outboundBurst?.toString() ?? '');
  // Per-tenant consent to route NL→rule authoring to an external AI model (ADR-056 §6).
  // Default off (fail-closed): a null/false flag means the tenant has not opted in.
  const [aiExternalEnabled, setAiExternalEnabled] = useState(tenant?.aiExternalEnabled === true);
  // How fast an opted-in tenant may spend inference budget. A separate dimension from
  // the consent flag above — that gates whether the tenant may route externally at all,
  // this gates how often — and declared per minute, since drafting is human-paced.
  const [aiRate, setAiRate] = useState(tenant?.aiInferenceRequestsPerMinute?.toString() ?? '');
  const [aiBurst, setAiBurst] = useState(tenant?.aiInferenceBurst?.toString() ?? '');
  // How fast this tenant's devices may register themselves. A separate dimension from
  // ingest: a fleet may stream heavily yet register rarely, and a factory may register a
  // whole batch at once. Blank inherits the tier's value, then the platform default.
  const [provisioningRate, setProvisioningRate] = useState(
    tenant?.provisioningRegistrationsPerSecond?.toString() ?? '',
  );
  const [provisioningBurst, setProvisioningBurst] = useState(tenant?.provisioningBurst?.toString() ?? '');
  // How many commands this tenant may hold for absent devices before an enqueue is
  // refused. Blank inherits the tier's ceiling, then the platform default — never
  // unlimited. It is seeded from the tenant and resubmitted on every save for the same
  // reason every override above is: this form is a whole-entity editor, so what it
  // sends is the operator's full stated end state. That used to be MANDATORY rather
  // than a convention — the update was a full REPLACE, so a value this form did not
  // carry was a value the next save cleared — which is how this field, and shedPriority
  // after it, came to be erased on every unrelated edit for a release each.
  const [heldCeiling, setHeldCeiling] = useState(tenant?.heldCommandCeiling?.toString() ?? '');
  // Which tenants degrade LAST when the platform sheds under contention (1–100). A
  // preference, not a ceiling — unlike every override above it, a bigger number buys
  // survival rather than throughput, which is why it reads as a band rather than a
  // rate. Blank inherits the tier's band, then the platform fail-safe.
  const [shedPriority, setShedPriority] = useState(tenant?.shedPriority?.toString() ?? '');
  // The three geofence caps. Each bounds a different cost and each inherits independently, so
  // they are three fields rather than one: how many points one fence may have, how many fences
  // the tenant may keep, and how many points its fences may add up to across the whole set.
  //
  // The third is the one that is not about this tenant alone — the platform holds every
  // tenant's fences in one place to test them against incoming positions, so a tenant's total
  // is a claim on shared room. That is why it has a firm platform maximum an operator cannot
  // raise per tenant, and why the server refuses a larger number rather than quietly reducing
  // it. Blank inherits the tier's cap, then the platform default — never unlimited.
  const [fencePositionCeiling, setFencePositionCeiling] = useState(
    tenant?.geoFencePositionCeiling?.toString() ?? '',
  );
  const [fenceCeiling, setFenceCeiling] = useState(tenant?.geoFenceCeiling?.toString() ?? '');
  const [fencePositionBudget, setFencePositionBudget] = useState(
    tenant?.geoFencePositionBudget?.toString() ?? '',
  );
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const { data: tiers, error: tiersError } = useQuery(() => listTenantTiers(), []);

  // An empty override field submits an explicit NULL (see optNum in lib/utils.ts),
  // clearing any existing override so the tenant inherits its tier's value and then the
  // platform default.
  //
  // 🔴 NULL RATHER THAN AN OMITTED KEY, AND THAT IS NOW A CHOICE RATHER THAN THE ONLY
  // OPTION. updateTenant used to be a full replace, so an omitted key WAS a null and
  // saying it merely made the request honest. It is a partial update now: omitting a key
  // leaves the stored value alone, so the two spellings mean opposite things.
  //
  // This form states all of them because it is a whole-entity editor — every field below
  // is rendered, seeded from the loaded tenant, and editable on this screen, so what it
  // sends is the operator's full stated end state and a blank box genuinely means "no
  // override". A form that sent only what changed would need per-field dirty tracking to
  // say the same thing, and would break the one gesture that has to work: clearing a
  // ceiling by emptying its box.
  //
  // What the partial update buys HERE is the failure mode: a governance column added to
  // the schema and not yet rendered by this form is now left alone by every save, where
  // it used to be erased by all of them.
  const submit = async () => {
    setFormError(null);
    setBusy(true);
    try {
      const cfg = config.trim() === '' ? null : config;
      const gov = {
        ingestReadingsPerSecond: optNum(ingestRate),
        ingestBurst: optNum(ingestBurst),
        outboundCallsPerSecond: optNum(outboundRate),
        outboundBurst: optNum(outboundBurst),
        // Sent explicitly (true/false) — consent is a deliberate operator decision, so
        // an unchecked box records "not opted in" rather than leaving it ambiguous.
        aiExternalEnabled,
        aiInferenceRequestsPerMinute: optNum(aiRate),
        aiInferenceBurst: optNum(aiBurst),
        provisioningRegistrationsPerSecond: optNum(provisioningRate),
        provisioningBurst: optNum(provisioningBurst),
        heldCommandCeiling: optNum(heldCeiling),
        shedPriority: optNum(shedPriority),
        geoFencePositionCeiling: optNum(fencePositionCeiling),
        geoFenceCeiling: optNum(fenceCeiling),
        geoFencePositionBudget: optNum(fencePositionBudget),
      };
      if (editing) {
        await updateTenant(tenant.token, {
          name: name.trim() || null,
          ...(tierToken !== savedTier && { tierToken }),
          config: cfg,
          ...gov,
        });
        setSavedTier(tierToken);
        onDone(t('tenantUpdatedToast', { token: tenant.token }));
      } else {
        await createTenant({ token: token.trim(), name: name.trim() || null, tierToken, config: cfg, ...gov });
        onDone(t('tenantCreatedToast', { token: token.trim() }));
      }
    } catch (err) {
      setFormError(errMessage(err));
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
        <Input id="t-name" value={name} placeholder={t('namePlaceholder')} onChange={(e) => setName(e.target.value)} />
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
          onChange={setTierToken}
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
          onChange={(e) => setConfig(e.target.value)}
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
            value={ingestRate}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setIngestRate(e.target.value)}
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
            onChange={(e) => setIngestBurst(e.target.value)}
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
            value={outboundRate}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setOutboundRate(e.target.value)}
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
            onChange={(e) => setOutboundBurst(e.target.value)}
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
            value={provisioningRate}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setProvisioningRate(e.target.value)}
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
            onChange={(e) => setProvisioningBurst(e.target.value)}
          />
        </FormField>
      </div>
      {/* The per-tenant external-model consent gate (ADR-056 §6). */}
      <FormField label={t('aiRoutingLabel')} htmlFor="t-ai-external" description={t('aiRoutingDescription')}>
        <label className="flex items-center gap-2 text-sm">
          <Checkbox checked={aiExternalEnabled} onCheckedChange={(c) => setAiExternalEnabled((c === true))} />
          <span>{t('aiRoutingCheckboxLabel')}</span>
        </label>
      </FormField>
      <div className="grid grid-cols-2 gap-2">
        <FormField label={t('aiRateLabel')} htmlFor="t-ai-rate" description={t('aiRateDescription')}>
          <Input
            id="t-ai-rate"
            type="number"
            min="0"
            value={aiRate}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setAiRate(e.target.value)}
          />
        </FormField>
        <FormField label={t('aiBurstLabel')} htmlFor="t-ai-burst" description={t('inheritDefaultHint')}>
          <Input
            id="t-ai-burst"
            type="number"
            min="0"
            step="1"
            value={aiBurst}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setAiBurst(e.target.value)}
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
          value={heldCeiling}
          placeholder={t('defaultPlaceholder')}
          onChange={(e) => setHeldCeiling(e.target.value)}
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
          onChange={(e) => setShedPriority(e.target.value)}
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
            value={fencePositionCeiling}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setFencePositionCeiling(e.target.value)}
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
            value={fenceCeiling}
            placeholder={t('defaultPlaceholder')}
            onChange={(e) => setFenceCeiling(e.target.value)}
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
          value={fencePositionBudget}
          placeholder={t('defaultPlaceholder')}
          onChange={(e) => setFencePositionBudget(e.target.value)}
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
  // each tab renders the same Save button and both persist the whole tenant. Each tab owns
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
