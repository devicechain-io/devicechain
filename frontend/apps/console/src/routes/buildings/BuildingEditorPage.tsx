// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Changes the plan of a building: its picture and scale, the rooms over it, then the devices in them.
import { useEffect, useMemo, useRef, useState } from 'react';
import { Trash2 } from 'lucide-react';
import { Link, Navigate, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority, type DecodedClaims } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { useConfirm, type ConfirmOptions } from '@/components/ui/confirm-dialog';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { Input } from '@/components/ui/input';
import { Notice } from '@/components/ui/notice';
import { NumberField } from '@/components/ui/number-field';
import { PageShell } from '@/components/ui/page-shell';
import { NotFoundState, PendingRecord } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { useToast } from '@/components/ui/toast';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { deleteBuilding, publishBuilding, readBuilding, readEditor, rollbackBuilding, saveDraft, thisSession, type Building, type Session, type StoredPicture, type WriteProblem } from '@/lib/api/buildings';
import { useLeaveGuard } from '@/lib/hooks/use-leave-guard';
import { useQuery } from '@/lib/hooks/use-query';
import { quotedRecord, recordName } from '@/lib/record-name';
import '@/i18n/lazy/buildings';
import { mayEditBuildings } from './BuildingsPage';
import { PictureImport } from './PictureImport';
import { PlaceDevices } from './PlaceDevices';
import { PlanVersions } from './PlanVersions';
import { RoomTracer, roomProblem, type RefusedRoom } from './RoomTracer';
import { ScalePicture } from './ScalePicture';
import { NO_PICTURE_YET, isDirty, keepWork, keptWork, lieOf, losePlace, parsePlan, samePlan, trimmed, withFloor, withPicture, type Floor, type PlanDocument, type PlanWork } from './plan-document';
import type { Backdrop } from './transform';
import { useFloorPicture } from './useFloorPicture';

const ANY_STEP = 'any';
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
    if (plan) return <Editor session={session} start={{ building: data.building, plan, saved: plan }} />;
  }
  return (
    <PageShell title={token}>
      {typeof data === 'string' ? <EmptyState description={t(data)} />
        : data ? <EmptyState description={t('newerPlan')} />
          : query.current === null ? <NotFoundState id={token} /> : <PendingRecord id={token} query={query} />}
    </PageShell>
  );
}

interface Conflict {
  building: Building;
  plan: PlanDocument;
}

const ROOM_REASONS: Record<string, RefusedRoom['problem']> = { CORNERS: 'corners', OUTSIDE: 'outside', CROSSES: 'crosses', OVERLAPS: 'overlaps' };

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
  const [tab, setTab] = useState(start.plan.floors[0].backdrop.pictureToken === NO_PICTURE_YET ? 'picture' : 'rooms');
  const [busy, setBusy] = useState(false);
  /** The whole draft is about to be replaced: nothing can be typed that would be lost with it. */
  const [replacing, setReplacing] = useState(false);
  const [deleted, setDeleted] = useState(false);
  const { toast } = useToast();
  const [note, setNote] = useState('');
  const [failed, setFailed] = useState('');
  const [conflict, setConflict] = useState<Conflict | null>(null);
  const [refused, setRefused] = useState<RefusedRoom | null>(null);
  const latest = useRef(work);
  useEffect(() => { latest.current = work; }, [work]);
  const { building, plan } = work;
  const { token } = building;
  const [floor] = plan.floors;
  const dirty = !deleted && isDirty(work);
  const change = (next: Partial<Floor>) => setWork((now) => ({ ...now, plan: withFloor(now.plan, next) }));
  useEffect(() => keepWork(session, token, dirty ? work : null), [session, token, work, dirty]);
  useLeaveGuard(dirty, async () => {
    const leave = await confirm({ title: t('leaveTitle'), description: t('leaveText'), confirmLabel: t('leaveConfirm'), cancelLabel: t('leaveStay') });
    if (leave) keepWork(session, token, null);
    return leave;
  });

  const mayLook = mayReadPlaces(claims);
  const hasPicture = floor.backdrop.pictureToken !== NO_PICTURE_YET;
  const stored = work.picture ?? (hasPicture ? { ...floor.backdrop, token: floor.backdrop.pictureToken } : null);
  const shown = useFloorPicture(token, mayLook ? stored?.token : undefined, session);
  const url = typeof shown === 'object' ? shown.url : null;
  const paper = { picture: { url: work.picture ? null : url, widthPx: floor.backdrop.widthPx, heightPx: floor.backdrop.heightPx }, lie: lieOf(floor) };
  const wrongRoom = useMemo(() => {
    const [{ rooms, backdrop }] = plan.floors;
    return [...rooms].reverse().find((room) => roomProblem(room, rooms, { picture: { url: null, ...backdrop }, lie: lieOf(plan.floors[0]) }));
  }, [plan]);
  const floorOk = floor.name.trim() !== '' && floor.height >= 0.1 && floor.height <= 10_000;
  const notSavable = wrongRoom ? t('blockedRoom', { name: wrongRoom.name || t('roomName') }) : !floorOk ? t('blockedFloor') : null;
  const notPublishable = !mayLook ? t('publishNoRight') : notSavable ?? (!hasPicture ? t('publishNoPicture') : floor.rooms.length === 0 ? t('publishNoRooms') : work.outline?.length ? t('publishOutline') : dirty ? t('publishUnsaved') : null);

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
    const room = problem.is === 'room' ? floor.rooms.find((r) => r.key === problem.room) : undefined;
    if (problem.is !== 'room') return setFailed(t(`write_${problem.is}`));
    if (!room) return setFailed(t('write_refused'));
    setRefused({ room, problem: ROOM_REASONS[problem.reason] ?? 'refused' });
    setFailed(t('blockedRoom', { name: room.name }));
    setTab('rooms');
  }
  /** Reads the building again after a change that was refused or not answered. Null when that fails or the session is over. */
  async function reread(): Promise<Conflict | null> {
    const now = await readEditor(token, session).catch(() => null);
    const theirs = now && typeof now === 'object' ? parsePlan(now.draft) : null;
    if (!session.ownsSession()) return null;
    if (!theirs) setFailed(t('write_unknown'));
    return theirs && typeof now === 'object' && now ? { building: now.building, plan: theirs } : null;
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
    if (now.building.updatedAt === building.updatedAt) return setFailed(t('write_unknown'));
    setConflict(now);
  });

  const publish = async (button: HTMLElement) => {
    // Devices are moved without the draft noticing. Who publishes sees what that does to them, and only that is agreed to.
    const live = await run(async () => {
      const now = await readBuilding(token, session);
      if (!session.ownsSession()) return;
      if (now && typeof now === 'object') return now;
      setFailed(t(now ? `write_${now}` : 'write_unknown'));
    });
    if (!live || stay.current.signal.aborted) return;
    // The page could be drawn on meanwhile. What would be asked is no longer what is seen.
    if (latest.current.plan !== plan || isDirty(latest.current)) return setFailed(t('publishChanged'));
    const [{ placementEpoch }, lost] = 'building' in live ? [live.building, losePlace(floor, live.placements)] : [live, []];
    const names = new Map('building' in live ? live.floors.flatMap(({ rooms }) => rooms).flatMap(({ devices }) => devices.map((device) => [device.token, device] as const)) : []);
    const description = <>{t('publishText')}{lost.length > 0 && (
      <span className="mt-3 block max-h-40 overflow-y-auto text-foreground">
        <span className="block font-medium">{t('publishLoses', { count: lost.length })}</span>
        {lost.map(({ deviceToken }) => <span key={deviceToken} className="block wrap-anywhere">{recordName(names.get(deviceToken) ?? { token: deviceToken })}</span>)}
      </span>
    )}</>;
    if (!await ask({ title: t('publishTitle'), description, confirmLabel: t('publish'), destructive: false, returnFocusTo: button })) return;
    await run(async () => {
      const { done, problem } = { done: undefined, ...await publishBuilding(building, placementEpoch, session) };
      if (!session.ownsSession()) return;
      if (problem && problem.is !== 'conflict' && problem.is !== 'unknown') return explain(problem);
      const now = await reread();
      if (!now) return;
      if (!samePlan(now.plan, work.saved)) return setConflict(now);
      setWork((later) => ({ ...later, building: now.building }));
      if (done) setNote(t('publishedNow', { version: done }));
      else setFailed(t(now.building.publishedVersion !== building.publishedVersion ? 'publishOther' : problem!.is === 'conflict' ? 'publishMoved' : 'write_unknown'));
    });
  };

  const takeVersion = async (version: number) => {
    if (!await ask({ title: t('takeTitle', { version }), description: t(dirty ? 'takeTextUnsaved' : 'takeText'), confirmLabel: t('takeVersion'), destructive: dirty })) return;
    setReplacing(true);
    await run(async () => {
      const { done, problem } = { done: undefined, ...await rollbackBuilding(building, version, session) };
      if (!session.ownsSession()) return;
      if (problem && problem.is !== 'conflict' && problem.is !== 'unknown') return explain(problem);
      const now = await reread();
      if (!now) return;
      if (problem?.is === 'unknown') return setFailed(t('write_unknown'));
      // The copy was refused, or someone saved over it before it was read back.
      if (now.building.updatedAt !== done) return setConflict(now);
      setWork({ building: now.building, plan: now.plan, saved: now.plan });
      setNote(t('taken', { version }));
      setTab('rooms');
    });
    setReplacing(false);
  };

  const remove = async () => {
    if (!await ask({ title: t('deleteTitle'), description: t('deleteText', { name: quotedRecord(building) }) })) return;
    await run(async () => {
      const { problem } = await deleteBuilding(building, session);
      if (!session.ownsSession()) return;
      if (problem?.is === 'conflict') {
        const now = await reread();
        return now ? setConflict(now) : undefined;
      }
      if (problem) return explain(problem);
      toast(t('deleted', { name: recordName(building) }));
      setDeleted(true);
    });
  };

  function applyScale(picture: StoredPicture, lie: Backdrop) {
    setWork((now) => ({ ...now, plan: withPicture(now.plan, picture, lie), picture: undefined }));
    setNote(t('scaleUsed'));
    setTab('rooms');
  }

  const loadTheirs = async () => {
    if (!conflict || !await ask({ title: t('theirsTitle'), description: t('theirsText'), confirmLabel: t('theirs') })) return;
    setWork({ building: conflict.building, plan: conflict.plan, saved: conflict.plan });
    setConflict(null);
  };
  const keepMine = () => {
    if (!conflict) return;
    setWork((now) => ({ ...now, building: conflict.building, saved: conflict.plan }));
    setConflict(null);
    setNote(t('mineKept'));
  };

  if (deleted) return <Navigate to="/buildings" replace />;
  return (
    <PageShell
      title={building.name}
      titleAdornment={<><CopyToken value={token} /><Badge variant="secondary">{t('preview')}</Badge></>}
      description={t(dirty ? 'unsaved' : 'allSaved')}
      action={
        <div className="flex flex-wrap gap-2">
          {building.publishedVersion === null && <Button variant="outline" disabled={busy || !!conflict} onClick={() => void remove()}><Trash2 />{t('common:delete')}</Button>}
          <Button variant="outline" asChild><Link to={`/buildings/${encodeURIComponent(token)}`}>{t('viewPlan')}</Link></Button>
          <Button variant="outline" disabled={busy || !dirty || !!notSavable || !!conflict || samePlan(plan, work.saved)} onClick={() => void save()}>{t('common:save')}</Button>
          <Button disabled={busy || !!notPublishable || !!conflict} onClick={(event) => void publish(event.currentTarget)}>{t('publish')}</Button>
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
        {notPublishable && !failed && !conflict && <p className="text-sm text-muted-foreground">{notPublishable}</p>}
        {!mayLook && <Notice>{t('pictureHidden')}</Notice>}
        {shown === 'failed' && stored && <Notice role="status">{t('pictureFailed')}</Notice>}
      </div>
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="picture" disabled={replacing}>{t('tabPicture')}</TabsTrigger>
          <TabsTrigger value="rooms" disabled={replacing || !hasPicture}>{t('rooms')}</TabsTrigger>
          <TabsTrigger value="devices" disabled={replacing}>{t('tabDevices')}</TabsTrigger>
          <TabsTrigger value="versions">{t('tabVersions')}</TabsTrigger>
        </TabsList>
        <TabsContent value="picture" className="space-y-4">
          <SectionPanel title={t('floor')}>
            <FormRow>
              <FormField label={t('floorName')} htmlFor="floor-name"><Input id="floor-name" value={floor.name} maxLength={128} onChange={(event) => change({ name: event.target.value })} /></FormField>
              <FormField label={t('floorHeight')} htmlFor="floor-height"><NumberField id="floor-height" value={Number.isNaN(floor.height) ? '' : String(floor.height)} min={0.1} max={10_000} step={ANY_STEP} emptyOnInvalid onValueChange={(text) => change({ height: text === '' ? NaN : Number(text) })} /></FormField>
            </FormRow>
          </SectionPanel>
          <SectionPanel title={t('picture')}>
            <PictureImport building={token} session={session} replaces={stored !== null} onStored={(picture) => setWork((now) => ({ ...now, picture }))} />
          </SectionPanel>
          {stored && (
            <SectionPanel title={t('scale')} description={work.picture ? t('scaleNeeded') : undefined}>
              <ScalePicture key={stored.token} picture={{ url, widthPx: stored.widthPx, heightPx: stored.heightPx }} now={work.picture ? null : paper.lie} rooms={floor.rooms} onScale={(lie) => applyScale(stored, lie)} />
            </SectionPanel>
          )}
        </TabsContent>
        <TabsContent value="rooms">
          {work.picture && <Notice className="mb-4">{t('oldPicture')}</Notice>}
          <RoomTracer {...paper} rooms={floor.rooms} refused={refused} outline={work.outline} onOutline={(outline) => setWork((now) => ({ ...now, outline }))} onChange={(rooms) => change({ rooms })} />
        </TabsContent>
        <TabsContent value="devices">
          {!mayLook ? <EmptyState description={t('placeNoRight')} />
            : building.publishedVersion === null ? <EmptyState description={t('publishFirst')} />
              : <PlaceDevices key={building.publishedVersion} building={building} session={session} />}
        </TabsContent>
        <TabsContent value="versions"><PlanVersions building={building} session={session} busy={busy || !!conflict} onTake={(version) => void takeVersion(version)} /></TabsContent>
      </Tabs>
    </PageShell>
  );
}
