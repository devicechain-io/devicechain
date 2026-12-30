// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The question before a plan goes live that changes rooms rules use: each room as it is and as it
// will be, where its local frame puts it then and now, and a yes to each.
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { DetailList } from '@/components/ui/detail-list';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import type { RoomChange, RuleRooms } from '@/lib/api/room-fences';
import { reviewZone } from '@/lib/api/zones';
import { formatExactNumber } from '@/lib/format';
import { useQuery } from '@/lib/hooks/use-query';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { samePlacement } from '@/routes/geofences/box';
import { useReviewAction } from '@/routes/automation-reviews/PolicyChangeReview';
import { PlacementDetail, ZonePoints } from '@/routes/geofences/zones/ZoneConfirm';
import { ZonePlan, fitOf } from '@/routes/geofences/zones/ZonePlan';
import { sameZone, zoneOf, type SavedZone } from '@/routes/geofences/zones/zone';
import '@/i18n/lazy/buildings';
import '@/i18n/lazy/zones';
import { prismOf, roomLabel } from './RoomRules';

export function PublishRooms({ building, rooms, changes, children, onPublish, onClose, onClosed }: {
  building: string;
  /** The live plan the changes are held against. */
  rooms: RuleRooms;
  changes: RoomChange[];
  /** What publishing does besides. */
  children: ReactNode;
  /** Rejects when the same yes can still be sent, after a fresh second factor for instance. */
  onPublish: () => Promise<void>;
  onClose: () => void;
  /** Puts the focus where it can stay: what opened this may be gone. */
  onClosed: () => void;
}) {
  const { t } = useTranslation(['buildings', 'zones', 'common']);
  const { run, busy, failure, stepUp } = useReviewAction();
  const [agreed, setAgreed] = useState<ReadonlySet<string>>(new Set());
  const agree = (key: string, yes: boolean) => setAgreed((now) => new Set(yes ? [...now, key] : [...now].filter((k) => k !== key)));
  // Where each geofence stands now is in the geofence itself: the live plan says only where a room is in its building.
  const stored = useQuery(async () => new Map(await Promise.all(changes.map(async ({ roomKey, fenceToken }) =>
    [roomKey, zoneOf((await reviewZone(fenceToken)).geometry)] as const))), []);
  const rows = changes.map(({ roomKey, geometry }) => {
    const next = zoneOf(geometry);
    const was = stored.data?.get(roomKey);
    const onlyPlace = !!was && !!next && !samePlacement(was.placement, next.placement) && sameZone({ ...was.draft, frame: '' }, { ...next.draft, frame: '' });
    return { roomKey, next, was, onlyPlace };
  });
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
      <DialogContent className="max-w-3xl" onCloseAutoFocus={(event) => { event.preventDefault(); onClosed(); }}>
        <DialogTitle className="text-lg font-semibold">{t('publishTitle')}</DialogTitle>
        <DialogDescription asChild><div className="text-sm text-muted-foreground">{children}</div></DialogDescription>
        <p className="text-sm font-medium">{t(rows.every(({ onlyPlace }) => onlyPlace) ? 'roomsMove' : 'roomsChange', { count: changes.length })}</p>
        <ul className="space-y-4">
          {rows.map(({ roomKey, next: zone, was, onlyPlace }) => {
            const floor = rooms.floors.find((of) => of.rooms.some(({ key }) => key === roomKey));
            const room = floor?.rooms.find(({ key }) => key === roomKey);
            const next = zone?.draft;
            const before = floor && room && prismOf('', floor, room);
            const name = roomLabel(rooms, roomKey) ?? roomKey;
            // Both in one view, so that a wall that moved is seen to move.
            const view = next && fitOf({ ...next, points: [...next.points, ...before?.points ?? []] });
            const side = (label: (heights: string) => string, { draft, placement }: Pick<SavedZone, 'draft'> & Partial<SavedZone>) => {
              const said = label(t('zones:heightsValue', { from: t('zones:metres', { value: formatExactNumber(Number(draft.minZ)) }), to: t('zones:metres', { value: formatExactNumber(Number(draft.maxZ)) }) }));
              return <div className="min-w-0 space-y-1">
                <p className="text-xs text-muted-foreground">{said}</p>
                {placement && <DetailList><PlacementDetail placement={placement} /></DetailList>}
                <ZonePlan draft={draft} view={view} />
                <ZonePoints draft={draft} label={said} />
              </div>;
            };
            return (
              <li key={roomKey} aria-label={name} className="space-y-2 rounded-md border p-3">
                <p className="text-sm font-medium wrap-anywhere">{name}</p>
                <div className="grid gap-3 sm:grid-cols-2">{before && side((heights) => t('roomNow', { heights }), { draft: before, placement: was?.placement })}{zone && side((heights) => t('roomNext', { heights }), zone)}</div>
                {/* What could not be shown cannot be agreed to. */}
                <CheckboxField label={t(onlyPlace ? 'roomAgreePlace' : 'roomAgree', { name })} checked={agreed.has(roomKey)} disabled={busy || !next || !was} onChange={(yes) => agree(roomKey, yes)} />
              </li>
            );
          })}
        </ul>
        {stored.error && <ErrorState description={stored.error} onRetry={stored.refetch} />}
        {failure && <ErrorBanner message={failure} />}
        {stepUp && <StepUpPrompt path={`/buildings/${encodeURIComponent(building)}/edit`} />}
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="outline" disabled={busy} onClick={onClose}>{t('common:cancel')}</Button>
          <Button loading={busy} disabled={busy || !changes.every(({ roomKey }) => agreed.has(roomKey))} onClick={() => void run(onPublish)}>{t('publish')}</Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
