// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which rooms of the live plan alarm rules can use, and the way to change that. A rule names the
// geofence the building keeps for the room, so what is offered is the room as published, not as drawn.
import { lazy, useId, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { isStaleWrite } from '@devicechain/client';
import { RouteSuspense } from '@/components/RouteSuspense';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CopyToken } from '@/components/ui/copy-token';
import { Dialog, DialogContent, DialogDescription, DialogTitle } from '@/components/ui/dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import type { Session } from '@/lib/api/buildings';
import { bindRoom, isFrameMoved, isFrameUnpublished, isSwitchedOff, isUnexplained, retireRoom, type RoomFence, type RuleFloor, type RuleRoom, type RuleRooms } from '@/lib/api/room-fences';
import { confirmationOf, reviewZone } from '@/lib/api/zones';
import { useQuery, type QueryState } from '@/lib/hooks/use-query';
import { StepUpPrompt } from '@/routes/approvals/shared';
import { useReviewAction } from '@/routes/automation-reviews/PolicyChangeReview';
import { Contents } from '@/routes/geofences/zones/ZoneConfirm';
import { PRISM_3D, newPoint, sameZone, toZoneDocument, zoneOf, type ZoneDraft } from '@/routes/geofences/zones/zone';
import '@/i18n/lazy/buildings';
import '@/i18n/lazy/zones';
import type { Floor, PlanDocument } from './plan-document';
import { mm } from './transform';

const RoomAlarmDraft = lazy(() => import('./RoomAlarmDraft'));

/** The space of a room: its corners, from its floor to its ceiling. */
export const prismOf = (frame: string, { z, height }: RuleFloor, { polygon }: RuleRoom): ZoneDraft => ({
  kind: PRISM_3D, frame, points: polygon.map(({ x, y }) => newPoint(String(x), String(y), '')), minZ: String(z), maxZ: String(mm(z + height)), radius: '',
});

/** The name of a live room, with its floor where there are several: two floors may each have a “Room 1”. Two alike on one floor are told apart by their keys. */
export function roomLabel({ floors }: Pick<RuleRooms, 'floors'>, key: string): string | undefined {
  const all = floors.flatMap((floor) => floor.rooms.map((room) => ({ key: room.key, label: floors.length > 1 ? `${room.name}, ${floor.name}` : room.name })));
  const label = all.find((room) => room.key === key)?.label;
  return label && all.filter((room) => room.label === label).length > 1 ? `${label} (${key})` : label;
}

interface Row {
  name: string;
  room: RuleRoom;
  floor: RuleFloor;
  /** The geofence to give up; none when the room is to get one. */
  fence?: RoomFence;
}

export function RoomRules({ building, session, plan, floor, rooms, takesRooms, mayUse, onOff, onTakeFrame, onDone }: {
  building: string;
  session: Session;
  /** The draft. A room it no longer has still keeps its geofence. */
  plan: PlanDocument;
  /** The floor shown. Null: the rooms of all floors. */
  floor: Floor | null;
  rooms: QueryState<RuleRooms | null>;
  /** False: rooms are only given up here. */
  takesRooms: boolean;
  mayUse: boolean;
  /** The server refused a room because this is switched off. */
  onOff: () => void;
  /** Moves the draft to where the local frame is now. */
  onTakeFrame: () => void;
  onDone: (said: string) => void;
}) {
  const { t } = useTranslation('buildings');
  const opener = useRef<HTMLButtonElement>(null);
  const [draft, start] = useState<RoomFence | null>(null);
  const [asked, ask] = useState<{ room: string; stop: boolean; at: number } | null>(null);
  const list = useRef<HTMLUListElement>(null);
  /** The room given up is not in the draft: its row is about to go. */
  const leaving = useRef(false);
  const why = useId();
  const { data } = rooms;
  if (!data) return rooms.error ? <Notice role="status" className="mt-4" action={<Button size="sm" variant="outline" onClick={rooms.refetch}>{t('common:retry')}</Button>}>{t('rulesUnread')}</Notice> : null;
  const drawn = new Set(plan.floors.flatMap((of) => of.rooms.map(({ key }) => key)));
  const fenceOf = new Map(data.fences.map((fence) => [fence.roomKey, fence]));
  const all = data.floors.flatMap((of) => of.rooms.map((room) => ({ name: roomLabel(data, room.key)!, room, floor: of, fence: fenceOf.get(room.key) })))
    .filter(({ room, floor: of, fence }) => (drawn.has(room.key) ? !floor || of.key === floor.key : fence));
  const rows = takesRooms ? all : all.filter(({ fence }) => fence);
  // Looked up in the newest answer. A room that someone else gave a geofence, or took it from, asks nothing any more.
  const row = asked && all.find(({ room, fence }) => room.key === asked.room && !!fence === asked.stop);
  if (rows.length === 0 && !row) return null;
  /** Back to the button that asked, or, where its row goes, to the next one that stays. */
  const land = (event: Event) => {
    const buttons = [...list.current?.querySelectorAll<HTMLButtonElement>('button[data-room]') ?? []];
    const own = buttons.find(({ dataset }) => dataset.room === asked?.room);
    if (own && !leaving.current) return;
    event.preventDefault();
    const others = buttons.filter((button) => button !== own);
    (others[Math.min(asked!.at, others.length - 1)] ?? document.querySelector<HTMLElement>('[role=tab][aria-selected=true]'))?.focus();
  };
  return (
    <SectionPanel className="mt-4" title={t('rulesTitle')} description={t(takesRooms ? 'rulesHelp' : 'rulesOff')}>
      {!mayUse && <p id={why} className="mb-2 text-sm">{t('rulesNoRight')}</p>}
      {rooms.refreshError && !row && <Notice role="status" action={<Button size="sm" variant="outline" onClick={rooms.refetch}>{t('common:retry')}</Button>}>{t('rulesUnread')}</Notice>}
      <ul ref={list} aria-label={t('rulesTitle')} className="divide-y">
        {rows.map(({ name, room, fence }, at) => (
          <li key={room.key} className="flex flex-wrap items-center justify-between gap-2 py-2 text-sm">
            <span className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="wrap-anywhere">{name}</span>
              {fence && <Badge variant="secondary">{t('ruleOn')}</Badge>}
              {!drawn.has(room.key) && <span className="text-muted-foreground">{t('ruleGone')}</span>}
            </span>
            <span className="flex flex-wrap items-center gap-2">
              {fence && takesRooms && (
                <Button size="sm" variant="outline" disabled={!mayUse || !rooms.current}
                  aria-label={t('ruleNewFor', { name })} onClick={(event) => { opener.current = event.currentTarget; start(fence); }}
                >{t('ruleNew')}</Button>
              )}
              {fence && <CopyToken value={fence.fenceToken} />}
              {fence && <Link className="text-primary underline" aria-label={t('ruleFenceOf', { name })} to={`/geofences/${encodeURIComponent(fence.fenceToken)}`}>{t('ruleFence')}</Link>}
              <Button
                size="sm" variant="outline" disabled={!mayUse} aria-describedby={mayUse ? undefined : why}
                aria-label={t(fence ? 'ruleStopOf' : 'ruleUseOf', { name })} data-room={room.key}
                onClick={() => { leaving.current = false; ask({ room: room.key, stop: !!fence, at }); }}
              >{t(fence ? 'ruleStop' : 'ruleUse')}</Button>
            </span>
          </li>
        ))}
      </ul>
      {draft && mayUse && takesRooms && data.fences.some((of) => of.fenceToken === draft.fenceToken) && (
        <RouteSuspense>
          <RoomAlarmDraft fence={draft} close={() => start(null)}
            onClosed={(event) => { event.preventDefault(); opener.current?.focus(); }}
          />
        </RouteSuspense>
      )}
      {row && (
        <RuleDialog
          {...row} fresh={rooms.current !== undefined} trouble={rooms.error} building={building} version={data.version} session={session} frame={plan.frame}
          onClose={() => ask(null)}
          onClosed={land}
          onRefresh={rooms.refetch}
          onOff={onOff}
          onTakeFrame={() => { ask(null); onTakeFrame(); }}
          onDone={() => { leaving.current = !drawn.has(row.room.key) || !takesRooms; ask(null); rooms.refetch(); onDone(t(row.fence ? 'ruleStopped' : 'ruleUsed', { name: row.name })); }}
        />
      )}
    </SectionPanel>
  );
}

/** What the server would keep or give up, in its own answer, and the person's yes to exactly that. */
function RuleDialog({ fresh, trouble, building, version, session, frame, name, room, floor, fence, onClose, onClosed, onRefresh, onOff, onTakeFrame, onDone }: Row & {
  /** Whether the room is as the server last said. Without that nothing can be confirmed. */
  fresh: boolean;
  trouble: string | null;
  building: string;
  version: number;
  session: Session;
  frame: PlanDocument['frame'];
  onClose: () => void;
  onClosed: (event: Event) => void;
  onRefresh: () => void;
  onOff: () => void;
  onTakeFrame: () => void;
  onDone: () => void;
}) {
  const { t } = useTranslation(['buildings', 'zones', 'common']);
  const { run, busy, failure, stepUp } = useReviewAction();
  const token = fence?.fenceToken ?? '';
  const read = useQuery(async () => {
    const wanted = prismOf(frame.token, floor, room);
    const review = await reviewZone(token, fence ? undefined : toZoneDocument(wanted, frame.revision)).catch((err: unknown) => {
      if (isFrameMoved(err)) return 'moved' as const;
      throw err;
    });
    if (review === 'moved') return review;
    const zone = zoneOf(review.geometry);
    return zone && (fence || sameZone(zone.draft, wanted)) ? { ...review, zone } : null;
  }, [room, floor, fence]);
  const answer = fresh ? read.current : undefined;
  const moved = answer === 'moved';
  const review = moved ? undefined : answer;
  const confirm = () => run(async () => {
    if (!review) return;
    const request = { building, version, roomKey: room.key, zoneConfirmation: confirmationOf(token, review) };
    try {
      await (fence ? retireRoom : bindRoom)(request, session);
    } catch (err) {
      // Giving up is served all the same, but not for a room that was given up meanwhile.
      if (!fence && isSwitchedOff(err)) { onOff(); throw new Error(t('ruleUseOff')); }
      if (isFrameUnpublished(err)) throw new Error(t('framePublish'));
      if (isStaleWrite(err) || isUnexplained(err) || isSwitchedOff(err)) throw new Error(t(fence ? 'ruleStopRefused' : 'ruleUseRefused'));
      throw err;
    }
    onDone();
  });
  const again = () => { onRefresh(); void run(async () => read.refetch()); };
  return (
    <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose(); }}>
      <DialogContent className="max-w-3xl" onCloseAutoFocus={onClosed}>
        <DialogTitle className="pr-6 text-lg font-semibold wrap-anywhere">{t(moved ? 'frameTitle' : fence ? 'ruleStopTitle' : 'ruleUseTitle', { name })}</DialogTitle>
        <DialogDescription className="text-sm text-muted-foreground">{t(moved ? 'frameUseText' : fence ? 'ruleStopText' : 'ruleUseText')}</DialogDescription>
        {review ? <Contents write={{ token, name: fence ? null : name }} review={review} />
          : moved ? null : read.loading || (!fresh && !trouble) ? <LoadingState description={t('zones:reading')} />
            : <ErrorState description={trouble ?? read.error ?? t('ruleUseRefused')} onRetry={again} />}
        {failure && <ErrorBanner message={failure} />}
        {stepUp && <StepUpPrompt path={`/buildings/${encodeURIComponent(building)}/edit`} />}
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="outline" disabled={busy} onClick={onClose}>{t('common:cancel')}</Button>
          {failure && <Button variant="outline" disabled={busy} onClick={again}>{t('lookAgain')}</Button>}
          {moved ? <Button onClick={onTakeFrame}>{t('frameTake')}</Button>
            : <Button variant={fence ? 'destructive' : 'default'} loading={busy} disabled={busy || !review} onClick={() => void confirm()}>{t(fence ? 'ruleStop' : 'ruleUse')}</Button>}
        </div>
      </DialogContent>
    </Dialog>
  );
}
