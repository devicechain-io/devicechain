// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { Checkbox } from '@/components/ui/checkbox';
import { FormField } from '@/components/ui/form-field';
import { NumberField } from '@/components/ui/number-field';
import { MAX_HEIGHT_METERS, type HeightRange } from './geometry';
import '@/i18n/lazy/entities';

const ANY_STEP = 'any';

/** What the operator has typed: null while the fence has no height limits. */
export type HeightDraft = { min: string; max: string } | null;

export function draftOf(range: HeightRange | null | undefined): HeightDraft {
  return range ? { min: String(range.minMeters), max: String(range.maxMeters) } : null;
}

/** The range a draft means: null for no limits, undefined while it cannot be saved. */
export function rangeOf(draft: HeightDraft): HeightRange | null | undefined {
  if (!draft) return null;
  if (draft.min.trim() === '' || draft.max.trim() === '') return undefined;
  const range = { minMeters: Number(draft.min), maxMeters: Number(draft.max) };
  const usable = (v: number) => Number.isFinite(v) && Math.abs(v) <= MAX_HEIGHT_METERS;
  return usable(range.minMeters) && usable(range.maxMeters) && range.minMeters < range.maxMeters
    ? range
    : undefined;
}

export function HeightRangeText({ range }: { range: HeightRange | null | undefined }) {
  const { t, i18n } = useTranslation('entities');
  if (!range) return <span className="text-muted-foreground">—</span>;
  const format = new Intl.NumberFormat(i18n.language, { maximumFractionDigits: 2 });
  return (
    <span className="tabular-nums">
      {t('geofenceHeightValue', { min: format.format(range.minMeters), max: format.format(range.maxMeters) })}
    </span>
  );
}

export function HeightRangeField({
  draft,
  onChange,
  disabled,
}: {
  draft: HeightDraft;
  onChange: (next: HeightDraft) => void;
  disabled?: boolean;
}) {
  const { t } = useTranslation('entities');
  const started = draft != null && draft.min.trim() !== '' && draft.max.trim() !== '';
  return (
    <div className="space-y-3">
      <FormField label={t('geofenceHeightToggle')} htmlFor="gf-height" description={t('geofenceHeightHelp')}>
        <Checkbox
          id="gf-height"
          checked={draft != null}
          disabled={disabled}
          onCheckedChange={(on) => onChange(on === true ? { min: '', max: '' } : null)}
        />
      </FormField>
      {draft && (
        <div className="grid gap-3 sm:grid-cols-2">
          <FormField label={t('geofenceHeightMin')} htmlFor="gf-height-min">
            <NumberField
              id="gf-height-min"
              value={draft.min}
              step={ANY_STEP}
              disabled={disabled}
              emptyOnInvalid
              onValueChange={(min) => onChange({ ...draft, min })}
            />
          </FormField>
          <FormField label={t('geofenceHeightMax')} htmlFor="gf-height-max">
            <NumberField
              id="gf-height-max"
              value={draft.max}
              step={ANY_STEP}
              disabled={disabled}
              emptyOnInvalid
              onValueChange={(max) => onChange({ ...draft, max })}
            />
          </FormField>
        </div>
      )}
      {started && rangeOf(draft) === undefined && (
        <p className="text-destructive text-xs" data-testid="fence-height-problem">
          {t('geofenceErrHeight', { max: MAX_HEIGHT_METERS })}
        </p>
      )}
    </div>
  );
}
