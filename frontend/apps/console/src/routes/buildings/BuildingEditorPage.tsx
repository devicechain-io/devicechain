// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Changes the plan of a building: its picture and scale, the rooms over it, then the devices in them.
import { useEffect, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority, type DecodedClaims } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm, type ConfirmOptions } from '@/components/ui/confirm-dialog';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { NotFoundState, PendingRecord } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { readEditor, saveDraft, thisSession, type Building, type Session, type StoredPicture, type WriteProblem } from '@/lib/api/buildings';
import { useLeaveGuard } from '@/lib/hooks/use-leave-guard';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { mayEditBuildings } from './BuildingsPage';
import { FloorFields } from './FloorFields';
import { groundOf } from './floor-selection';
import { PictureImport } from './PictureImport';
import { isBlank } from './rings';
import { RoomTracer, type RefusedRoom } from './RoomTracer';
import { ScalePicture } from './ScalePicture';
import {
  floorBeside, floorProblem, hasPicture, isDirty, keepWork, keptWork, lieOf, parsePlan, samePlan, trimmed,
  withBegun, withFloor, withPicture, wrongRoom, type Begun, type Floor, type PlanDocument, type PlanWork,
} from './plan-document';
import type { Backdrop } from './transform';
import { useFloorPicture } from './useFloorPicture';

export const mayReadPlaces = (claims: DecodedClaims | null) => hasAuthority(claims, 'location:installed:read') || hasAuthority(claims, 'location:read');

export default function BuildingEditorPage() {
  const { t } = useTranslation('buildings');
  const { token = '' } = useParams();
  const { claims } = useAuth();
  const session = useTenantSession();
  if (!mayEditBuildings(claims)) return <PageShell title={token}><EmptyState description={t('notEditable')} /></PageShell>;
  return <Loader key={`${session} ${token}`} token={token} />;
}

function Loader({ token }: { token: string }) {
  const { t } = useTranslation('buildings');
  const [session] = useState(thisSession);
  const [before] = useState(() => keptWork(token));
  const query = useQuery(async () => (before ? null : readEditor(token, session)), [token, session]);
  const { data } = query;
  if (before) return <Editor session={session} start={before} />;
  if (data && typeof data === 'object') {
    const plan = parsePlan(data.draft);
    if (plan) return <Editor session={session} start={{ building: data.building, plan, saved: plan, severalFloors: data.severalFloors, equipmentWrites: data.equipmentWrites }} />;
  }
  return (
    <PageShell title={token}>
      {typeof data === 'string' ? <EmptyState description={t(data === 'forbidden' ? 'write_forbidden' : data)} />
        : data ? <EmptyState description={t('newerPlan')} />
          : query.current === null ? <NotFoundState id={token} /> : <PendingRecord id={token} query={query} />}
    </PageShell>
  );
}

/** The building and its draft as they are on the server now. */
interface Conflict {
  building: Building;
  plan: PlanDocument;
  severalFloors: boolean;
  equipmentWrites: boolean;
}

const ROOM_REASONS: Record<string, RefusedRoom['problem']> = { CORNERS: 'corners', OUTSIDE: 'outside', CROSSES: 'crosses', OVERLAPS: 'overlaps', AREA: 'area' };

function Editor({ session, start }: { session: Session; start: PlanWork }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const confirm = useConfirm();
  /** Ends with the page. A question it asked is then answered with no, and nothing is asked over the next page. */
  const stay = useRef(new AbortController());
  const ask = (options: ConfirmOptions) => confirm({ ...options, signal: stay.current.signal });
  useEffect(() => {
    if (stay.current.signal.aborted) stay.current = new AbortController();
    return () => stay.current.abort();
  }, []);
  const [work, setWork] = useState(start);
  const [tab, setTab] = useState(hasPicture(groundOf(start.plan.floors)) ? 'rooms' : 'picture');
  const [busy, setBusy] = useState(false);
  const [note, setNote] = useState('');
  const [failed, setFailed] = useState('');
  const [conflict, setConflict] = useState<Conflict | null>(null);
  const [refused, setRefused] = useState<RefusedRoom | null>(null);
  const { building, plan } = work;
  const { token } = building;
  const several = plan.floors.length > 1;
  const floor = groundOf(plan.floors);
  const { picture: newPicture, outline, scale } = work.begun?.[floor.key] ?? {};
  const dirty = isDirty(work);
  const change = (next: Partial<Floor>) => setWork((now) => ({ ...now, plan: withFloor(now.plan, floor.key, next) }));
  const begin = (next: Begun) => setWork((now) => withBegun(now, floor.key, next));
  useEffect(() => keepWork(session, token, dirty ? work : null), [session, token, work, dirty]);
  useLeaveGuard(dirty, async () => {
    const leave = await confirm({ title: t('leaveTitle'), description: t('leaveText'), confirmLabel: t('leaveConfirm'), cancelLabel: t('leaveStay') });
    if (leave) keepWork(session, token, null);
    return leave;
  });

  const mayLook = mayReadPlaces(claims);
  const stored = newPicture ?? (hasPicture(floor) ? { ...floor.backdrop, token: floor.backdrop.pictureToken } : null);
  /** Goes up when the picture was stored again after it could not be loaded. */
  const [turn, setTurn] = useState(0);
  const shown = useFloorPicture(token, mayLook ? stored?.token : undefined, session, turn);
  const url = typeof shown === 'object' ? shown.url : null;
  const paper = { picture: { url: newPicture ? null : url, widthPx: floor.backdrop.widthPx, heightPx: floor.backdrop.heightPx }, lie: lieOf(floor) };
  const beside = floorBeside(plan.floors, floor);
  const under = beside && { name: beside.name, rings: beside.rooms.map((room) => room.polygon).filter((ring) => !ring.some(isBlank)) };
  const wrong = plan.floors.flatMap((of) => { const room = wrongRoom(of); return room ? [{ of, room }] : []; })[0];
  const wrongFloor = floorProblem(plan.floors);
  const roomName = (room: string, of: Floor) => (several ? `${room}, ${of.name}` : room);
  const notSavable = wrong ? t('blockedRoom', { name: roomName(wrong.room.name || t('roomName'), wrong.of) })
    : !wrongFloor ? null
      : wrongFloor.over ? t('floorOverlaps', { name: wrongFloor.floor.name, below: wrongFloor.over.name })
        : several || !wrongFloor.floor.short.trim() ? t('blockedFloorNamed', { name: wrongFloor.floor.name || wrongFloor.floor.short || t('floorName') }) : t('blockedFloor');

  /** Runs one change. Its answer is dropped when the session is over. */
  async function run<T>(act: () => Promise<T>): Promise<T | undefined> {
    setBusy(true);
    setNote('');
    setFailed('');
    setRefused(null);
    const got = await act().catch(() => void setFailed(t('write_unknown')));
    setBusy(false);
    return got ?? undefined;
  }
  function explain(problem: WriteProblem) {
    if (problem.is === 'invalid') return setFailed(t('write_invalid', { reason: problem.reason }));
    if (problem.is !== 'room') return setFailed(t(`write_${problem.is}`));
    const of = plan.floors.find(({ rooms }) => rooms.some((r) => r.key === problem.room));
    const room = of?.rooms.find((r) => r.key === problem.room);
    if (!of || !room) return setFailed(t('write_refused'));
    setRefused({ room, problem: ROOM_REASONS[problem.reason] ?? 'refused' });
    setFailed(t('blockedRoom', { name: roomName(room.name, of) }));
    setTab('rooms');
  }
  /**
   * Reads the building again after a change. Null when that fails, the session is over, or the draft there
   * cannot be edited here.
   */
  async function reread(): Promise<Conflict | null> {
    const now = await readEditor(token, session).catch(() => null);
    if (!session.ownsSession()) return null;
    if (!now || typeof now !== 'object') {
      setFailed(t(now === 'forbidden' ? 'write_forbidden' : 'write_unknown'));
      return null;
    }
    const { building: there, draft, severalFloors, equipmentWrites } = now;
    const theirs = parsePlan(draft);
    if (theirs) return { building: there, plan: theirs, severalFloors, equipmentWrites };
    setFailed(t('newerPlan'));
    return null;
  }

  const save = () => run(async () => {
    const sending = trimmed(plan);
    const adopt = (now: Building) => {
      setWork((later) => ({ ...later, building: now, saved: sending, plan: later.plan === plan ? sending : later.plan }));
      setConflict(null);
      setNote(t('saved'));
    };
    const { done, problem } = { done: undefined, ...await saveDraft(building, JSON.stringify(sending), session) };
    if (!session.ownsSession()) return;
    if (done) return adopt(done);
    if (problem!.is !== 'conflict' && problem!.is !== 'unknown') return explain(problem!);
    // Someone else's change, or our own whose answer was lost: the plan there tells which.
    const now = await reread();
    if (!now) return;
    if (samePlan(now.plan, sending)) return adopt(now.building);
    // A refusal although nothing moved: something the plan needs was held for a moment.
    if (now.building.updatedAt === building.updatedAt) return setFailed(t(problem!.is === 'conflict' ? 'write_busy' : 'write_unknown'));
    setConflict(now);
  });

  function takePicture(picture: StoredPicture) {
    // The one that is shown, stored again: it is only loaded again. Its scale and the draft stay as they are.
    if (picture.token === stored?.token) return setTurn((now) => now + 1);
    begin({ picture: hasPicture(floor) && picture.token === floor.backdrop.pictureToken ? undefined : picture, scale: undefined });
  }
  function applyScale(picture: StoredPicture, lie: Backdrop) {
    setWork((now) => withBegun({ ...now, plan: withPicture(now.plan, floor.key, picture, lie) }, floor.key, { picture: undefined, scale: undefined }));
    setNote(t('scaleUsed'));
    setTab('rooms');
  }

  const loadTheirs = async () => {
    if (!conflict || !await ask({ title: t('theirsTitle'), description: t('theirsText'), confirmLabel: t('theirs') })) return;
    setWork({ ...conflict, saved: conflict.plan });
    setConflict(null);
  };
  const keepMine = () => {
    if (!conflict) return;
    setWork((now) => ({ ...now, building: conflict.building, saved: conflict.plan, severalFloors: conflict.severalFloors, equipmentWrites: conflict.equipmentWrites }));
    setConflict(null);
    setNote(t('mineKept'));
  };

  return (
    <PageShell
      title={building.name}
      titleAdornment={<><CopyToken value={token} /><Badge variant="secondary">{t('preview')}</Badge></>}
      description={t(dirty ? 'unsaved' : 'allSaved')}
      action={
        <div className="flex flex-wrap gap-2">
          <Button variant="outline" asChild><Link to={`/buildings/${encodeURIComponent(token)}`}>{t('viewPlan')}</Link></Button>
          <Button variant="outline" disabled={busy || !dirty || !!notSavable || !!conflict || samePlan(plan, work.saved)} onClick={() => void save()}>{t('common:save')}</Button>
        </div>
      }
    >
      <div className="space-y-3 pb-4">
        <p role="status" className="text-sm empty:hidden">{note}</p>
        {failed && <Notice role="alert" tone="error">{failed}</Notice>}
        {conflict && (
          <Notice role="alert" title={t('conflictTitle')} action={
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="outline" onClick={keepMine}>{t('mine')}</Button>
              <Button size="sm" variant="outline" onClick={() => void loadTheirs()}>{t('theirs')}</Button>
            </div>
          }>{t('conflictText')}</Notice>
        )}
        {notSavable && !failed && !conflict && <p className="text-sm text-muted-foreground">{notSavable}</p>}
        {!mayLook && <Notice>{t('pictureHidden')}</Notice>}
        {shown === 'failed' && stored && <Notice role="status">{t('pictureFailed')}</Notice>}
      </div>
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList className="flex-wrap">
          <TabsTrigger className="px-2 sm:px-4" value="picture">{t('tabPicture')}</TabsTrigger>
          <TabsTrigger className="px-2 sm:px-4" value="rooms" disabled={!hasPicture(floor)}>{t('rooms')}</TabsTrigger>
        </TabsList>
        <TabsContent value="picture" className="space-y-4">
          <SectionPanel title={t('floor')}>
            <FloorFields key={floor.key} floor={floor} several={several} onChange={change} />
          </SectionPanel>
          <SectionPanel title={t('picture')}>
            <PictureImport key={floor.key} building={token} session={session} replaces={stored !== null} onStored={takePicture} />
          </SectionPanel>
          {stored && (
            <SectionPanel title={t('scale')} description={newPicture ? t('scaleNeeded') : undefined}>
              <ScalePicture key={`${floor.key} ${stored.token}`} picture={{ url, widthPx: stored.widthPx, heightPx: stored.heightPx }} now={newPicture ? null : paper.lie} rooms={floor.rooms} under={under} begun={scale} onBegin={(next) => begin({ scale: next })} onScale={(lie) => applyScale(stored, lie)} />
            </SectionPanel>
          )}
        </TabsContent>
        <TabsContent value="rooms">
          {newPicture && <Notice className="mb-4">{t('oldPicture')}</Notice>}
          <RoomTracer key={floor.key} {...paper} under={under} rooms={floor.rooms} refused={refused} outline={outline} onOutline={(outline) => begin({ outline })} onChange={(rooms) => change({ rooms })} />
        </TabsContent>
      </Tabs>
    </PageShell>
  );
}
