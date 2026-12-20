// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { NumberField } from '@/components/ui/number-field';
import { useState, type ReactNode } from 'react';
import { Check } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { FormField } from '@/components/ui/form-field';
import { TokenField } from '@/components/ui/token-field';
import { ErrorBanner } from '@/components/ui/error-banner';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsList, TabsTrigger, TabsContent } from '@/components/ui/tabs';
import { SegmentedControl } from '@/components/ui/segmented-control';
import { TierPill, tierSwatch } from '@/components/tiers/TierPill';
import { isEditConflict, useEditFields } from '../useEditFields';
import { cn } from '@/lib/utils';
import { useQuery } from '@/lib/hooks/use-query';
import {
  createTenantTier,
  updateTenantTier,
  listGovernanceDimensions,
  listTierColorPalette,
  type AdminTenantTierDetail,
} from '@/lib/api/admin';
import { errMessage, dimensionLabel, dimensionUnit } from '@/routes/common';
import { Textarea } from '@/components/ui/textarea';
import { tierValues, parseTierConfig, buildTierConfigPatch, invalidTierScalar, tierScalarMin, TIER_FLAGS, TIER_SCALARS } from '@/routes/admin/tiers/tierConfig';

function tierFields(tier?: AdminTenantTierDetail) {
  return { name: tier?.name ?? '', description: tier?.description ?? '', color: tier?.color ?? '' };
}

function identityValues(fields: ReturnType<typeof tierFields>) {
  return { name: fields.name.trim(), description: fields.description.trim(), color: fields.color };
}

function tierSettings(tier?: AdminTenantTierDetail) {
  return parseTierConfig(tier?.config);
}

// TierForm creates a tier (tier absent) or edits one (tier present, token fixed).
//
// The settings fields are rendered from the platform's OWN dimension vocabulary
// rather than a list kept here, so this editor offers exactly the keys the server's
// registry accepts (ADR-065 decision 8) — it cannot misspell one, and a fourth
// governance dimension becomes sellable the day it is declared instead of the day
// someone remembers to add it to this file.
//
// LAYOUT. Create is a single flat form. Edit is TABBED: Basic (identity + color) and
// Settings (ceilings), plus an AI-models tab whose content the caller passes in
// (aiModelsPanel) since it lives on a different admin plane. Basic and Settings are two
// VIEWS OF ONE SAVE, not two independent forms: both tabs share this component's state
// and its single `submit`, and each renders the same Save button. The AI tab saves
// itself, per grant, and carries no such button.
// Compare both tabs to the values that seeded the form. Supplying an unchanged
// field would overwrite a concurrent edit, including the entire settings blob.
export function TierForm({
  tier,
  onDone,
  onConflict,
  aiModelsPanel,
}: {
  tier?: AdminTenantTierDetail;
  onDone: (message: string) => void;
  onConflict?: () => void;
  // When provided (edit only), the form renders tabbed and this is the AI-models tab.
  aiModelsPanel?: ReactNode;
}) {
  // A number box holding text that is not a number reads as blank, which would clear the
  // setting. This editor has no form to refuse the submit, so Save waits until it is fixed.
  const numbers = useNumberValidity();
  const { t } = useTranslation('tiers');
  const editing = tier != null;
  const { data: dimensions, error: dimensionsError } = useQuery(listGovernanceDimensions, []);
  // The palette is fetched, not hardcoded, so the picker offers exactly the tokens the
  // server validates on write — the same reason the ceilings come from the dimension
  // query. Until it lands the picker shows only "no color", which is a safe default.
  const { data: palette } = useQuery(listTierColorPalette, []);

  const [token, setToken] = useState(tier?.token ?? '');
  const identity = useEditFields(tier, tierFields, identityValues);
  const { name, description, color } = identity.fields;
  const saved = identityValues(identity.baseline);
  const limits = useEditFields(tier, tierSettings, tierValues);
  const settings = limits.fields;
  const setSetting = (key: string, value: string) => limits.edit({ [key]: value });
  const [formError, setFormError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);

  // A flag is held as 'true' (on) or blank (off), beside the numbers.
  const setFlag = (key: string, on: boolean) => setSetting(key, on ? 'true' : '');
  // Whether the settings editor actually RENDERED. Load-bearing, not cosmetic: the
  // fields are built from a query, and until it lands there are no fields — so the
  // form cannot claim to know what this tier's settings should be.
  const settingsEditorReady = dimensions != null && dimensions.length > 0;

  const submit = async () => {
    if (numbers.unreadable) return;
    setFormError(null);
    // Compare the serialized values, including flag and blank-vs-zero semantics.
    const config = buildTierConfigPatch(dimensions, settings, limits.saved?.config);
    const sendSettings = settingsEditorReady && (!editing ||
      config !== buildTierConfigPatch(dimensions, limits.baseline, limits.saved?.config));
    const bad = sendSettings ? invalidTierScalar(settings) : null;
    if (bad) {
      setFormError(t('scalarInvalid', { label: t(bad.labelKey), min: tierScalarMin(bad), max: bad.max }));
      return;
    }
    setBusy(true);
    try {
      if (editing) {
        const values = identityValues(identity.fields);
        const updated = await updateTenantTier(tier.token, {
          expectedRevision: identity.saved!.revision,
          ...(values.name !== saved.name && { name: values.name || null }),
          ...(values.description !== saved.description && { description: values.description || null }),
          ...(color !== saved.color && { color }),
          // Omit, never null: a null config CLEARS the tier's settings and re-prices
          // every tenant at it.
          ...(sendSettings && { config }),
        });
        identity.accept(updated);
        limits.accept(updated);
        onDone(t('tierUpdatedToast', { token: tier.token }));
      } else {
        await createTenantTier({
          token: token.trim(),
          name: name.trim() || undefined,
          description: description.trim() || undefined,
          config,
          color,
        });
        onDone(t('tierCreatedToast', { token: token.trim() }));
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

  // The identity fields (Basic tab / top of the create form): token, name, description,
  // color. Held as a fragment so create renders it inline and edit renders it in a tab.
  const identityFields = (
    <>
      <FormField
        label={t('common:colToken')}
        htmlFor="tier-token"
        description={editing ? t('tokenDescription') : undefined}
      >
        {editing ? (
          <Input id="tier-token" value={token} disabled />
        ) : (
          <TokenField
            id="tier-token"
            entityType="tenant-tier"
            value={token}
            onChange={setToken}
            seed={name}
            placeholder={t('tokenPlaceholder')}
          />
        )}
      </FormField>
      <FormField label={t('common:colName')} htmlFor="tier-name">
        <Input
          id="tier-name"
          value={name}
          placeholder={t('namePlaceholder')}
          onChange={(e) => identity.edit({ name: e.target.value })}
        />
      </FormField>
      <FormField
        label={t('common:colDescription')}
        htmlFor="tier-description"
        description={t('descriptionFieldHint')}
      >
        <Textarea
          id="tier-description"
          value={description}
          placeholder={t('descriptionPlaceholder')}
          onChange={(e) => identity.edit({ description: e.target.value })}
        />
      </FormField>

      <FormField label={t('colorLabel')} description={t('colorDescription')}>
        <div className="flex items-center gap-3">
          {/* A palette is "pick exactly one", so it is a radio group — one tab stop,
              arrow keys between swatches. Every swatch looks different by definition,
              which is what `bare` is for: the group contributes the semantics and each
              option carries its own colour. */}
          <SegmentedControl
            ariaLabel={t('colorLabel')}
            tone="bare"
            className="gap-1.5"
            value={color}
            onValueChange={(value) => identity.edit({ color: value })}
            options={[
              // "No color" is a first-class choice, not the absence of one — a neutral
              // swatch, always offered, and the empty string is its value.
              {
                value: '',
                label: <SwatchCheck />,
                ariaLabel: t('noColorLabel'),
                tooltip: t('noColorLabel'),
                className: swatchClass(''),
              },
              ...(palette ?? []).map((c) => ({
                value: c,
                label: <SwatchCheck />,
                ariaLabel: c,
                tooltip: c,
                className: swatchClass(c),
              })),
            ]}
          />
          {/* Live preview: what the pill will actually look like. It carries the token,
              so the preview shows the token, matching how it renders everywhere else. */}
          <TierPill label={token.trim() || t('tierPillFallback')} color={color} />
        </div>
      </FormField>
    </>
  );

  // The ceilings fields (Settings tab / lower half of the create form).
  const ceilingsFields = (
    <NumberValidityScope validity={numbers}>
    <div className="space-y-3">
      <div>
        <h3 className="text-sm font-medium">{t('ceilingsHeading')}</h3>
        <p className="text-sm text-muted-foreground">{t('ceilingsDescription')}</p>
      </div>
      {dimensionsError ? (
        // Say plainly that settings are untouched, not just that something failed.
        // An operator who saves a rename here needs to know the ceilings survived —
        // otherwise the safe behavior looks identical to a silent wipe.
        <p className="text-sm text-destructive">
          {t('settingsUnavailable', { error: dimensionsError })}
        </p>
      ) : !settingsEditorReady ? (
        <p className="text-sm text-muted-foreground">{t('loadingSettings')}</p>
      ) : (
        <div className="grid grid-cols-2 gap-2">
          {(dimensions ?? []).map((d) => (
            <FormFieldPair
              key={d.name}
              label={dimensionLabel(t, d.name, d.label)}
              unit={dimensionUnit(t, d.name, d.rateUnit)}
              rateField={d.rateField}
              burstField={d.burstField}
              rate={settings[d.rateField] ?? ''}
              burst={settings[d.burstField] ?? ''}
              onRate={(v) => setSetting(d.rateField, v)}
              onBurst={(v) => setSetting(d.burstField, v)}
            />
          ))}
          {TIER_SCALARS.map((s) => (
            <FormField
              key={s.key}
              label={t(s.labelKey)}
              htmlFor={`tier-${s.key}`}
              description={t(s.descriptionKey, { min: tierScalarMin(s), max: s.max })}
            >
              <NumberField emptyOnInvalid
                id={`tier-${s.key}`}
                min={tierScalarMin(s)}
                max={s.max}
                step="1"
                value={settings[s.key] ?? ''}
                placeholder={t('platformDefaultPlaceholder')}
                onValueChange={(raw) => setSetting(s.key, raw)}
              />
            </FormField>
          ))}
          {TIER_FLAGS.map((f) => (
            <label key={f.key} className="col-span-2 flex items-start gap-2 text-sm text-foreground">
              <Checkbox
                checked={settings[f.key] === 'true'}
                onCheckedChange={(v) => setFlag(f.key, v === true)}
                aria-label={t(f.labelKey)}
                className="mt-0.5"
              />
              <span className="space-y-0.5">
                <span className="block font-medium">{t(f.labelKey)}</span>
                <span className="block text-muted-foreground">{t(f.descriptionKey)}</span>
              </span>
            </label>
          ))}
        </div>
      )}
    </div>
    </NumberValidityScope>
  );

  // One handler, so the button is the same act wherever it is rendered (both edit tabs).
  const saveButton = (
    <div className="flex gap-2">
      <Button onClick={submit} loading={busy} disabled={busy || (!editing && !token.trim()) || numbers.unreadable}
        disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}>
        {editing ? t('common:saveChanges') : t('createTierButton')}
      </Button>
    </div>
  );

  const errorBanner = formError && (
    <ErrorBanner message={formError} onDismiss={() => setFormError(null)} />
  );

  // Create: one flat form. The caller (NewTierPage) supplies the SectionPanel wrapper.
  if (!editing || aiModelsPanel === undefined) {
    return (
      <div className="space-y-4">
        {errorBanner}
        {identityFields}
        {ceilingsFields}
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
          <TabsTrigger value="ai">{t('tabAiModels')}</TabsTrigger>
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
              {ceilingsFields}
              {saveButton}
            </div>
          </SectionPanel>
        </TabsContent>
        <TabsContent value="ai">{aiModelsPanel}</TabsContent>
      </Tabs>
    </div>
  );
}

// One palette swatch. It reuses tierSwatch so the swatch is the exact color the pill
// will be — a picker that previewed a different shade than it stored would be its own
// small lie.
//
// Selection is expressed through `data-state`, which the segmented control's underlying
// radio item publishes, rather than through a `selected` prop: the option list is plain
// data built once, so the styling has to be a function of the DOM state, not of a value
// captured at build time.
function swatchClass(color: string): string {
  return cn(
    'size-6 rounded-full ring-1 ring-inset transition',
    tierSwatch(color),
    'data-[state=unchecked]:hover:opacity-80',
    'data-[state=checked]:outline data-[state=checked]:outline-2',
    'data-[state=checked]:outline-offset-1 data-[state=checked]:outline-foreground',
  );
}

// The check rides inside every swatch and is revealed by the selected one. `group` is
// set by the segmented control on each option.
function SwatchCheck() {
  return <Check size={12} className="hidden group-data-[state=checked]:block" />;
}

// FormFieldPair renders one dimension's rate + burst inputs. The labels come from
// the dimension itself, so a new one reads correctly without being named here.
function FormFieldPair({
  label,
  unit,
  rateField,
  burstField,
  rate,
  burst,
  onRate,
  onBurst,
}: {
  label: string;
  unit: string;
  rateField: string;
  burstField: string;
  rate: string;
  burst: string;
  onRate: (v: string) => void;
  onBurst: (v: string) => void;
}) {
  const { t } = useTranslation('tiers');
  return (
    <>
      <FormField label={t('common:dimensionRateLabel', { label, unit })} htmlFor={`tier-${rateField}`}>
        <NumberField emptyOnInvalid inputMode="decimal"
          id={`tier-${rateField}`}
          min="0"
          value={rate}
          placeholder={t('platformDefaultPlaceholder')}
          onValueChange={(raw) => onRate(raw)}
        />
      </FormField>
      <FormField label={t('common:dimensionBurstLabel', { label })} htmlFor={`tier-${burstField}`}>
        <NumberField emptyOnInvalid
          id={`tier-${burstField}`}
          min="0"
          step="1"
          value={burst}
          placeholder={t('platformDefaultPlaceholder')}
          onValueChange={(raw) => onBurst(raw)}
        />
      </FormField>
    </>
  );
}
