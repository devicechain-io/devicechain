// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/zones';
import { Button } from '@/components/ui/button';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { samePlacement } from '../box';
import { FrameField, useLocalFrames } from '../FrameField';
import { HeightProfile } from './HeightProfile';
import { PointsTable } from './PointsTable';
import { fitOf, ZonePlan } from './ZonePlan';
import { ZoneConfirm, type ZoneWrite } from './ZoneConfirm';
import { inView } from './view';
import { MAX_POINTS, MAX_RADIUS, MIN_RADIUS, PRISM_3D, REACH, checkZone, placed, sameZone, type SavedZone, type ZoneDraft } from './zone';

const ANY_STEP = 'any';
// What a shape has besides its points, with the limits of each number.
const MEASURES = {
  PRISM_3D: [{ key: 'minZ', min: -REACH, max: REACH }, { key: 'maxZ', min: -REACH, max: REACH }],
  CORRIDOR_3D: [{ key: 'radius', min: MIN_RADIUS, max: MAX_RADIUS }],
} as const;

/** The editor of a prism or corridor, and the way to its confirmation. */
export function ZoneEditor({ draft, saved, onChange, write, ready, onDone }: {
  draft: ZoneDraft;
  /** The stored zone; null for a new one. */
  saved: SavedZone | null;
  onChange: (draft: ZoneDraft) => void;
  /** The fence's other fields, as they would be written. */
  write: Omit<ZoneWrite, 'draft'>;
  /** Whether those fields are complete, and on an edit whether one of them changed. */
  ready: boolean;
  onDone: () => void;
}) {
  const { t } = useTranslation('zones');
  const frames = useLocalFrames();
  const [view, setView] = useState(() => fitOf(draft));
  const [confirming, setConfirming] = useState(false);
  const prism = draft.kind === PRISM_3D;
  const moved = !saved || !sameZone(draft, saved.draft);
  const frame = frames.data?.results.find((f) => f.token === draft.frame);
  // A changed zone goes into the frame as it is now, so the frame must still be there.
  const problem = checkZone(draft) ?? (moved && frames.data && !frame ? 'frame' : null);
  const edit = (next: ZoneDraft) => {
    onChange(next);
    // A number typed beyond the plan's edge brings the whole shape back into sight.
    if (placed(next).some((p) => !inView(view, p))) setView(fitOf(next));
  };
  return (
    <div className="space-y-4">
      <Notice>{t('alarmsOnly')}</Notice>
      {frames.error && <ErrorBanner message={frames.error} />}
      <FrameField
        id="gf-zone-frame"
        value={draft.frame}
        frames={frames.data?.results}
        kept={saved?.draft.frame}
        help={t('frameHelp')}
        onChange={(token) => edit({ ...draft, frame: token })}
      />
      {saved && frame && draft.frame === saved.draft.frame && !samePlacement(frame, saved.placement) && (
        <p className="text-xs text-muted-foreground" data-testid="zone-frame-moved">{t('frameMoved')}</p>
      )}
      <div className="grid gap-6 xl:grid-cols-2">
        <div className="min-w-0 space-y-4">
          <ZonePlan draft={draft} view={view} onView={setView} onChange={edit} />
          <p className="text-xs text-muted-foreground">{t(prism ? 'drawPrism' : 'drawCorridor')}</p>
        </div>
        <div className="min-w-0 space-y-4">
          <PointsTable draft={draft} onChange={edit} />
          <FormRow>
            {MEASURES[draft.kind].map(({ key, min, max }) => (
              <FormField key={key} label={t(key)} htmlFor={`gf-zone-${key}`}>
                <NumberField id={`gf-zone-${key}`} value={draft[key]} min={min} max={max} step={ANY_STEP} emptyOnInvalid onValueChange={(text) => edit({ ...draft, [key]: text })} />
              </FormField>
            ))}
          </FormRow>
          <HeightProfile draft={draft} />
        </div>
      </div>
      {problem && draft.points.length > 0 && (
        <p className="text-xs text-destructive" data-testid="zone-problem">
          {t(`problem_${problem}`, { min: prism ? 3 : 2, max: MAX_POINTS, minRadius: MIN_RADIUS, maxRadius: MAX_RADIUS })}
        </p>
      )}
      <Button disabled={!!problem || !(ready || (saved && moved)) || !write.token} onClick={() => setConfirming(true)}>{t('review')}</Button>
      {confirming && <ZoneConfirm write={{ ...write, draft }} saved={saved} moved={moved} onClose={() => setConfirming(false)} onDone={() => { setConfirming(false); onDone(); }} />}
    </div>
  );
}
