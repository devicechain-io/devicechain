// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/zones';
import { Button } from '@/components/ui/button';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { getLocalFrame } from '@/lib/api/local-frames';
import { confirmationOf, createZone, reviewZone, updateZone, type ZoneReview } from '@/lib/api/zones';
import { formatExactNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { recordName } from '@/lib/record-name';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { useReviewAction } from '@/routes/automation-reviews/PolicyChangeReview';
import { ZonePlan } from './ZonePlan';
import { PRISM_3D, sameSaved, sameZone, toZoneDocument, zoneOf, type SavedZone, type ZoneDraft } from './zone';

export interface ZoneWrite {
  token: string;
  /** The fence's name as it will read, changed or not. */
  name: string | null;
  draft: ZoneDraft;
  /** The fields to write besides the shape: all of them for a new fence, the changed ones for an edit. */
  fields: { name?: string | null; description?: string | null };
  editing: boolean;
}

type Reviewed = ZoneReview & { zone: SavedZone };
/** What there is to confirm, or why there is nothing. */
type Answer = { review: Reviewed } | { review?: undefined; problem: 'problem_frame' | 'changedMeanwhile' };

/**
 * What a person confirms, drawn from the server's own answer and not from the form: a value that was
 * rounded, reordered or left out on the way would show here. `moved` is whether the shape is written,
 * and `saved` the stored zone the form opened on.
 */
export function ZoneConfirm({ write, saved, moved, onClose, onDone }: {
  write: ZoneWrite;
  saved: SavedZone | null;
  moved: boolean;
  onClose: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation(['zones', 'common']);
  const { token, draft, fields, editing } = write;
  const { run, busy, failure, stepUp } = useReviewAction();
  const { current: answer, loading, error, refetch } = useQuery(async (): Promise<Answer> => {
    const frame = moved ? await getLocalFrame(draft.frame) : null;
    if (moved && !frame) return { problem: 'problem_frame' };
    const read = await reviewZone(token, frame ? toZoneDocument(draft, frame.revision) : undefined);
    const zone = zoneOf(read.geometry);
    if (!zone || !sameZone(zone.draft, draft)) return { problem: 'changedMeanwhile' };
    // The write replaces the whole shape, so it must not replace one this form never showed. Read after
    // the review: a change that comes later still is refused by the review's own fence set version.
    if (saved && moved) {
      const stored = zoneOf((await reviewZone(token)).geometry);
      if (!stored || !sameSaved(stored, saved)) return { problem: 'changedMeanwhile' };
    }
    return { review: { ...read, zone } };
  }, []);
  const review = answer?.review;
  const confirm = () => run(async () => {
    if (!review) return;
    const confirmation = confirmationOf(token, review);
    const geometry = toZoneDocument(draft, review.frameRevision);
    if (editing) await updateZone(token, moved ? { ...fields, geometry } : fields, confirmation);
    else await createZone({ token, metadata: null, ...fields, geometry }, confirmation);
    onDone();
  });
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
      <DialogContent className="max-w-3xl">
        <DialogTitle className="text-lg font-semibold">{t('confirmTitle')}</DialogTitle>
        <DialogDescription className="text-sm text-muted-foreground">{t(moved ? 'confirmHelp' : 'confirmStoredHelp')}</DialogDescription>
        {review ? <Contents write={write} review={review} />
          : loading ? <LoadingState description={t('reading')} />
          : <ErrorState description={answer && 'problem' in answer ? t(answer.problem) : error!} onRetry={refetch} />}
        {failure && <ErrorBanner message={failure} />}
        {stepUp && <><StepUpPrompt path="/geofences" /><p className="text-xs text-muted-foreground">{t('signInLoses')}</p></>}
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="outline" disabled={busy} onClick={onClose}>{t('common:cancel')}</Button>
          {/* A refused write says that something else moved, and only a new review can name what. */}
          {failure && <Button variant="outline" disabled={busy} onClick={() => void run(async () => refetch())}>{t('readAgain')}</Button>}
          <Button loading={busy} disabled={busy || !review} onClick={() => void confirm()}>{t(editing ? 'confirmSave' : 'confirmCreate')}</Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}

/** Where a local frame stands, as one of a zone's facts. */
export function PlacementDetail({ placement: p }: { placement: SavedZone['placement'] }) {
  const { t } = useTranslation('zones');
  return (
    <Detail label={t('placement')}>
      {t('placementValue', { latitude: p.latitude, longitude: p.longitude, elevation: formatExactNumber(p.elevationMeters), yaw: formatExactNumber(p.yawDegrees) })}
    </Detail>
  );
}

/** The zone under review. A fence that has no ID yet is shown by its name alone. */
export function Contents({ write, review }: { write: Pick<ZoneWrite, 'token' | 'name'>; review: Reviewed }) {
  const { t } = useTranslation(['zones', 'common']);
  const { draft, placement: p } = review.zone;
  const prism = draft.kind === PRISM_3D;
  const metres = (text: string) => t('metres', { value: formatExactNumber(Number(text)) });
  const { name } = write;
  return (
    <div className="grid gap-6 sm:grid-cols-2">
      <div className="min-w-0 space-y-4">
        <DetailList>
          <Detail label={t('fence')} className="wrap-anywhere">{recordName({ token: write.token, name })}</Detail>
          {name && write.token && <Detail label={t('common:colToken')} className="font-mono wrap-anywhere">{write.token}</Detail>}
          <Detail label={t('shape')}>{t(prism ? 'prism' : 'corridor')}</Detail>
          <Detail label={t('frame')} className="wrap-anywhere">{t('frameValue', { frame: review.frameToken, revision: review.frameRevision })}</Detail>
          <PlacementDetail placement={p} />
          {prism ? <Detail label={t('heights')}>{t('heightsValue', { from: metres(draft.minZ), to: metres(draft.maxZ) })}</Detail>
            : <Detail label={t('radiusLabel')}>{metres(draft.radius)}</Detail>}
          <Detail label={t('setVersion')} className="tabular-nums">{review.fenceSetVersion}</Detail>
          <Detail label={t('digest')} className="font-mono text-xs break-all">{review.geometryDigest}</Detail>
        </DetailList>
      </div>
      <div className="min-w-0 space-y-4">
        <ZonePlan draft={draft} />
        <ZonePoints draft={draft} />
      </div>
    </div>
  );
}

/** The corners or points of a zone as numbers: what a person who cannot see the plan agrees to. */
export function ZonePoints({ draft, label }: { draft: ZoneDraft; label?: string }) {
  const { t } = useTranslation('zones');
  const prism = draft.kind === PRISM_3D;
  return (
    <table aria-label={label} className="w-full text-sm tabular-nums" data-testid="zone-confirm-points">
      <thead className="text-xs text-muted-foreground">
        <tr className="border-b text-right">
          <th scope="col" className="py-1 text-left">{t('number')}</th>
          <th scope="col">{t('axis_x')}</th>
          <th scope="col">{t('axis_y')}</th>
          {!prism && <th scope="col">{t('axis_z')}</th>}
        </tr>
      </thead>
      <tbody>
        {draft.points.map((point, index) => (
          <tr key={point.id} className="border-b text-right last:border-0">
            <th scope="row" className="py-1 text-left font-normal text-muted-foreground">{index + 1}</th>
            <td>{formatExactNumber(Number(point.x))}</td>
            <td>{formatExactNumber(Number(point.y))}</td>
            {!prism && <td>{formatExactNumber(Number(point.z))}</td>}
          </tr>
        ))}
      </tbody>
    </table>
  );
}
