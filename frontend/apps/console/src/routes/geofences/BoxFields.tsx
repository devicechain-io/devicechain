// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { NumberField } from '@/components/ui/number-field';
import { BOX_NUMBERS, boxComplete, boxOutline, samePlacement, toBoxDocument, type BoxDraft, type BoxNumber, type Placement } from './box';
import { FrameField, useLocalFrames } from './FrameField';
import { FenceMap, type FenceMapProps } from './FenceMap';
import '@/i18n/lazy/entities';

const ANY_STEP = 'any';

const LABELS: Record<BoxNumber, string> = {
  x: 'entities:geofenceBoxX',
  y: 'entities:geofenceBoxY',
  z: 'entities:geofenceBoxZ',
  heading: 'entities:geofenceBoxHeading',
  depth: 'entities:geofenceBoxDepth',
  width: 'entities:geofenceBoxWidth',
  height: 'entities:geofenceBoxHeight',
};

/** The editor of a box fence: its frame, its place and size in it, and where that is on the map. */
export function BoxFields({
  draft,
  saved,
  onChange,
  disabled,
  map,
}: {
  draft: BoxDraft;
  /** The stored box and the placement it was saved in; null for a new one. */
  saved: { draft: BoxDraft; placement: Placement } | null;
  onChange: (next: BoxDraft) => void;
  disabled?: boolean;
  map: Pick<FenceMapProps, 'tileUrl' | 'attribution'>;
}) {
  const { t } = useTranslation(['entities']);
  const frames = useLocalFrames();
  const frame = frames.data?.results.find((f) => f.token === draft.frame);
  // An unchanged box stays where it was saved; saving a change puts it in the frame as it is now.
  const unchanged = saved && toBoxDocument(draft) === toBoxDocument(saved.draft);
  const placement = unchanged ? saved.placement : frame;
  const outline = placement && boxComplete(draft) ? boxOutline(draft, placement) : null;

  return (
    <div className="space-y-3">
      {frames.error && <ErrorBanner message={frames.error} />}
      <FrameField
        id="gf-box-frame"
        value={draft.frame}
        frames={frames.data?.results}
        help={t('entities:geofenceBoxFrameHelp')}
        onChange={(token) => onChange({ ...draft, frame: token })}
        disabled={disabled}
      />
      {saved && frame && draft.frame === saved.draft.frame && !samePlacement(frame, saved.placement) && (
        <p className="text-muted-foreground text-xs" data-testid="fence-box-frame-moved">
          {t('entities:geofenceBoxFrameMoved')}
        </p>
      )}
      <div className="grid gap-3 sm:grid-cols-3">
        {BOX_NUMBERS.map(({ key, min, max }) => (
          <FormField key={key} label={t(LABELS[key])} htmlFor={`gf-box-${key}`}>
            <NumberField
              id={`gf-box-${key}`}
              value={draft[key]}
              min={min}
              max={max}
              step={ANY_STEP}
              disabled={disabled}
              emptyOnInvalid
              onValueChange={(text) => onChange({ ...draft, [key]: text })}
            />
          </FormField>
        ))}
      </div>
      <p className="text-muted-foreground text-xs">{t('entities:geofenceBoxHelp')}</p>
      {/* The map fits its camera once, so a different place is a different map. */}
      {outline && <FenceMap key={unchanged ? 'saved' : draft.frame} vertices={outline} onChange={() => {}} disabled {...map} />}
    </div>
  );
}
