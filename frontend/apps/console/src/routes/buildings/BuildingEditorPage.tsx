// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Changes the plan of a building: its picture and scale, the rooms over it, then the devices in them.
import { useEffect, useRef, useState, type ReactNode } from 'react';
import { Trash2 } from 'lucide-react';
import { Link, Navigate, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority, isForbiddenError, isStaleWrite, type DecodedClaims } from '@devicechain/client';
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
import { useToast } from '@/components/ui/toast';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { deleteBuilding, publishBuilding, readBuilding, readEditor, refreshFrame, rollbackBuilding, saveDraft, thisSession, writeProblem, type Building, type Session, type StoredPicture, type WriteProblem } from '@/lib/api/buildings';
import { isFrameMoved, isUnexplained, previewRooms, publishRooms, readRuleRooms, type RoomChange, type RuleRooms } from '@/lib/api/room-fences';
import { useLeaveGuard } from '@/lib/hooks/use-leave-guard';
import { useQuery } from '@/lib/hooks/use-query';
import { quotedRecord, recordName } from '@/lib/record-name';
import { errMessage } from '@/routes/common';
import '@/i18n/lazy/buildings';
import { mayEditBuildings } from './BuildingsPage';
import { FloorButtons, FloorFields } from './FloorFields';
import { FloorPicker } from './FloorPicker';
import { byElevation, groundOf } from './floor-selection';
import { withEquipment, withPipes, wrongEquipment, type Equipment, type Pipe } from './equipment';
import { floorOf, type Staged } from './ifc/storeys';
import { ChooseFile, ReviewFile, countOf } from './ImportRooms';
import { PictureImport } from './PictureImport';
import { PlaceDevices } from './PlaceDevices';
import { PlaceEquipment } from './PlaceEquipment';
import { metresText } from './plan-device';
import { PlanVersions } from './PlanVersions';
import { PublishRooms } from './PublishRooms';
import { RoomRules, roomLabel } from './RoomRules';
import { RoomTracer, type RefusedRoom } from './RoomTracer';
import { ScalePicture } from './ScalePicture';
import {
  MAX_FLOORS, floorProblem, hasPaper, hasPicture, isDirty, isDrawing, keepWork, keptWork, lieOf, losePlace, parsePlan, samePlan, trimmed, underOf,
  withBegun, withFloor, withNewFloor, withPicture, withoutFloor, wrongRoom, type Begun, type Floor, type PlanDocument, type PlanWork,
} from './plan-document';
import type { Backdrop } from './transform';
import { useFloorPicture } from './useFloorPicture';

export const mayReadPlaces = (claims: DecodedClaims | null) => hasAuthority(claims, 'location:installed:read') || hasAuthority(claims, 'location:read');

/** What a refusal of the draft or of a change to it means. Only a plan with equipment asks for the right to read positions. */
const forbiddenText = (claims: DecodedClaims | null) => (mayReadPlaces(claims) ? 'write_forbidden' : 'equipmentNoRight');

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
  const { claims } = useAuth();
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
      {typeof data === 'string' ? <EmptyState description={t(data === 'forbidden' ? forbiddenText(claims) : data)} />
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
  /** It was found while publishing, and nothing was published. */
  unpublished?: boolean;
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
  const [tab, setTab] = useState(hasPaper(groundOf(start.plan.floors)) ? 'rooms' : 'picture');
  const [onFloor, setOnFloor] = useState('');
  const [busy, setBusy] = useState(false);
  /** The whole draft is about to be replaced: nothing can be typed that would be lost with it. */
  const [replacing, setReplacing] = useState(false);
  const [deleted, setDeleted] = useState(false);
  /** The draft was replaced by one that cannot be edited here. */
  const [newer, setNewer] = useState(false);
  const { toast } = useToast();
  const [note, setNote] = useState('');
  const [failed, setFailed] = useState('');
  const [conflict, setConflict] = useState<Conflict | null>(null);
  const [refused, setRefused] = useState<RefusedRoom | null>(null);
  /** What the server did not find the device of. */
  const [lost, setLost] = useState<Equipment | Pipe | null>(null);
  /** Nothing was published because the server knew better: what would change can be looked at again. */
  const [outdated, setOutdated] = useState(false);
  /** What is asked before a plan goes live that changes rooms used in rules. */
  const [reviewing, setReviewing] = useState<{ rooms: RuleRooms; changes: RoomChange[]; epoch: string; text: ReactNode } | null>(null);
  /** The server said that rooms are not taken into rules here. */
  const [roomsOff, setRoomsOff] = useState(false);
  const publishButton = useRef<HTMLButtonElement>(null);
  /** What publishing just read of the rooms in rules, for the list to show without asking again. */
  const found = useRef<RuleRooms | null>(null);
  const latest = useRef(work);
  useEffect(() => { latest.current = work; }, [work]);
  const { building, plan } = work;
  const { token } = building;
  const rules = useQuery(async () => {
    const known = found.current;
    found.current = null;
    return known ?? (building.publishedVersion === null ? null : readRuleRooms(token, session));
  }, [token, session, building.publishedVersion]);
  const several = plan.floors.length > 1;
  /** The server takes no plan like this one now. Its devices can still be placed: that does not write the plan. */
  const locked = plan.schemaVersion === 3 && !work.equipmentWrites ? 'equipmentOff' : plan.schemaVersion === 2 && !work.severalFloors ? 'floorsOff' : null;
  // A floor that was removed, here or by the plan that was loaded, gives way to the ground floor.
  const floor = plan.floors.find(({ key }) => key === onFloor) ?? groundOf(plan.floors);
  const { picture: newPicture, outline, scale, file } = work.begun?.[floor.key] ?? {};
  const dirty = !deleted && isDirty(work);
  const change = (next: Partial<Floor>) => setWork((now) => ({ ...now, plan: withFloor(now.plan, floor.key, next) }));
  const begin = (next: Begun) => setWork((now) => withBegun(now, floor.key, next));
  useEffect(() => keepWork(session, token, dirty ? work : null), [session, token, work, dirty]);
  useLeaveGuard(dirty, async () => {
    const leave = await confirm({ title: t('leaveTitle'), description: t('leaveText'), confirmLabel: t('leaveConfirm'), cancelLabel: t('leaveStay') });
    if (leave) keepWork(session, token, null);
    return leave;
  });

  const mayLook = mayReadPlaces(claims);
  const mayChangeRules = hasAuthority(claims, 'location:read');
  const mayEquip = !!work.equipmentWrites && mayLook;
  const stored = newPicture ?? (hasPicture(floor) ? { ...floor.backdrop, token: floor.backdrop.pictureToken } : null);
  /** Goes up when the picture was stored again after it could not be loaded. */
  const [turn, setTurn] = useState(0);
  /** While a building file is looked at, the picture is that of the floor its storey goes into. */
  const seen = file && tab === 'picture' && file.storey !== null ? floorOf(file.answer, file.storey, file.at ?? file.storey, plan) : undefined;
  const pictured = file && tab === 'picture' ? (seen && seen !== 'split' && hasPicture(seen) ? seen.backdrop.pictureToken : undefined) : stored?.token;
  const shown = useFloorPicture(token, mayLook ? pictured : undefined, session, turn);
  const url = typeof shown === 'object' ? shown.url : null;
  const paper = { picture: { url: newPicture ? null : url, widthPx: floor.backdrop.widthPx, heightPx: floor.backdrop.heightPx }, lie: lieOf(floor) };
  const under = underOf(plan.floors, floor);
  const wrong = plan.floors.flatMap((of) => { const room = wrongRoom(of); return room ? [{ of, room }] : []; })[0];
  const wrongFloor = floorProblem(plan.floors);
  const wrongBody = wrongEquipment(plan);
  const bare = plan.floors.find((of) => !hasPicture(of));
  const roomName = (room: string, of: Floor) => (several ? `${room}, ${of.name}` : room);
  const notSavable = locked ? t(locked) : wrong ? t('blockedRoom', { name: roomName(wrong.room.name || t('roomName'), wrong.of) })
    : !wrongFloor ? wrongBody && `${t('blockedRoom', { name: roomName(wrongBody.label.trim() || t(`kind_${wrongBody.kind}`), wrongBody.of) })} ${t(wrongBody.problem, { height: metresText(wrongBody.of.height) })}`
      : wrongFloor.over ? t('floorOverlaps', { name: wrongFloor.floor.name, below: wrongFloor.over.name })
        : several || !wrongFloor.floor.short.trim() ? t('blockedFloorNamed', { name: wrongFloor.floor.name || wrongFloor.floor.short || t('floorName') }) : t('blockedFloor');
  const notPublishable = !mayLook && !locked ? t('publishNoRight') : notSavable ?? (
    bare ? (several ? t('publishFloorNoPicture', { name: bare.name }) : t('publishNoPicture'))
      : plan.floors.every(({ rooms }) => rooms.length === 0) ? t('publishNoRooms')
        : isDrawing(work) ? t('publishOutline') : dirty ? t('publishUnsaved') : null);

  function showFloor(next: Floor) {
    setOnFloor(next.key);
    // Rooms are drawn on a picture or on empty paper, equipment on a picture.
    if ((tab === 'rooms' && !hasPaper(next)) || (tab === 'equipment' && !hasPicture(next))) setTab('picture');
  }
  function addFloor(above: boolean) {
    const { plan: next, added } = withNewFloor(plan, above, (order) => (order > 0 ? t('floorNumber', { number: order }) : t('basementNumber', { number: -order })));
    setWork((now) => ({ ...now, plan: next }));
    setOnFloor(added.key);
    setNote(t('floorAdded', { name: added.name }));
  }
  async function removeFloor() {
    const bodies = plan.equipment?.filter(({ floorKey }) => floorKey === floor.key).length;
    const description = <>{t('removeFloorText', { name: floor.name, count: floor.rooms.length })}{!!bodies && <span className="mt-3 block">{t('removeFloorEquipment', { count: bodies })}</span>}</>;
    if (!await ask({ title: t('removeFloorTitle'), description, confirmLabel: t('removeFloor') })) return;
    setWork((now) => withEquipment({ ...now, plan: withoutFloor(now.plan, floor.key) }, (all) => all.filter(({ floorKey }) => floorKey !== floor.key)));
    setNote(t('floorRemoved', { name: floor.name }));
  }

  /** Runs one change. Its answer is dropped when the session is over. */
  async function run<T>(act: () => Promise<T>): Promise<T | undefined> {
    setBusy(true);
    setNote('');
    setFailed('');
    setOutdated(false);
    setRefused(null);
    setLost(null);
    const got = await act().catch(() => void setFailed(t('write_unknown')));
    setBusy(false);
    return got ?? undefined;
  }
  function explain(problem: WriteProblem) {
    if (problem.is === 'invalid') {
      const without = [...plan.equipment ?? [], ...plan.pipes ?? []].find(({ key }) => key === /unknown device for (\S+)/.exec(problem.reason)?.[1]);
      if (without) {
        setOnFloor(without.floorKey);
        setTab('equipment');
        setLost(without);
        return setFailed(t('deviceGoneOf', { name: without.label }));
      }
      // The server names equipment by its key, which nobody here has seen.
      const names = new Map([...plan.equipment ?? [], ...plan.pipes ?? []].map(({ key, label }) => [key, label]));
      return setFailed(t('write_invalid', { reason: problem.reason.replace(/\b(equipment|pipe|for) ([^\s:]+)/g, (all, of, key) => (names.has(key) ? `${of} “${names.get(key)}”` : all)) }));
    }
    if (problem.is === 'forbidden') return setFailed(t(forbiddenText(claims)));
    if (problem.is !== 'room') return setFailed(t(`write_${problem.is}`));
    const of = plan.floors.find(({ rooms }) => rooms.some((r) => r.key === problem.room));
    const room = of?.rooms.find((r) => r.key === problem.room);
    if (!of || !room) return setFailed(t('write_refused'));
    setOnFloor(of.key);
    setRefused({ room, problem: ROOM_REASONS[problem.reason] ?? 'refused' });
    setFailed(t('blockedRoom', { name: roomName(room.name, of) }));
    setTab('rooms');
  }
  /**
   * Reads the building again after a change. Null when that fails, the session is over, or the draft there
   * cannot be edited here. `replaced` is the edit time of a draft that already took the place of this one.
   */
  async function reread(replaced?: string): Promise<Conflict | null> {
    const now = await readEditor(token, session).catch(() => null);
    if (!session.ownsSession()) return null;
    if (!now || typeof now !== 'object') {
      setFailed(t(now === 'forbidden' ? forbiddenText(claims) : 'write_unknown'));
      return null;
    }
    const { building: there, draft, severalFloors, equipmentWrites } = now;
    const theirs = parsePlan(draft);
    if (theirs) return { building: there, plan: theirs, severalFloors, equipmentWrites };
    if (replaced) {
      setWork(({ begun: _, saved, ...before }) => ({ ...before, plan: saved, saved }));
      setNewer(true);
    } else setFailed(t('newerPlan'));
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

  const publish = async (of = work): Promise<void> => {
    const { building, plan } = of;
    // Devices are moved without the draft noticing. Who publishes sees what that does to them, and only that is agreed to.
    const read = await run(async () => {
      const now = await readBuilding(token, session);
      if (!session.ownsSession()) return;
      if (!now || typeof now !== 'object') return setFailed(t(now ? `write_${now}` : 'write_unknown'));
      const rooms = await changedRooms(of);
      return rooms && (rooms === 'moved' ? { moved: true } : { now, ...rooms });
    });
    if (!read || stay.current.signal.aborted) return;
    if ('moved' in read) {
      const next = await takeFrame(building);
      return next && publish(next);
    }
    // The page could be drawn on meanwhile. What would be asked is no longer what is seen.
    if (latest.current.plan !== plan || isDirty(latest.current)) return setFailed(t('publishChanged'));
    const live = read.now;
    const [{ placementEpoch }, lost] = 'building' in live ? [live.building, losePlace(plan.floors, live.placements)] : [live, []];
    const names = new Map('building' in live ? live.floors.flatMap(({ rooms }) => rooms).flatMap(({ devices }) => devices.map((device) => [device.token, device] as const)) : []);
    const description = <>{t('publishText')}{lost.length > 0 && (
      <span className="mt-3 block max-h-40 overflow-y-auto text-foreground">
        <span className="block font-medium">{t('publishLoses', { count: lost.length })}</span>
        {lost.map(({ deviceToken }) => <span key={deviceToken} className="block wrap-anywhere">{recordName(names.get(deviceToken) ?? { token: deviceToken })}</span>)}
      </span>
    )}</>;
    if (read.rooms && read.changes.length > 0) return setReviewing({ rooms: read.rooms, changes: read.changes, epoch: placementEpoch, text: description });
    if (!await ask({ title: t('publishTitle'), description, confirmLabel: t('publish'), destructive: false, returnFocusTo: publishButton.current })) return;
    await run(async () => {
      const { done, problem } = { done: undefined, ...await publishBuilding(building, placementEpoch, session) };
      if (problem?.is === 'refused' && read.unread && session.ownsSession()) return setFailed(read.unread);
      // Buildings were on a moment ago: what is off is changing a room that rules use.
      if (problem?.is === 'off' && (read.rooms || read.unread)) return refuseRooms();
      await settle(done, problem, placementEpoch);
    });
  };
  /** Moves the draft to where its local frame is now, once someone agreed. The rooms can be looked at again then. */
  async function takeFrame(building: Building): Promise<PlanWork | undefined> {
    if (!await ask({ title: t('frameTitle'), description: t('frameText'), confirmLabel: t('frameTake'), destructive: false, returnFocusTo: publishButton.current })) return;
    return moveDraft(building, 'publishChanged');
  }
  async function moveDraft(building: Building, unsaved: 'publishChanged' | 'frameUnsaved'): Promise<PlanWork | undefined> {
    if (isDirty(latest.current)) return void setFailed(t(unsaved));
    setReplacing(true);
    const taken = await run(async () => {
      const { done, problem } = { done: undefined, ...await refreshFrame(building, session) };
      if (!session.ownsSession()) return;
      if (problem && problem.is !== 'conflict' && problem.is !== 'unknown') return explain(problem);
      const now = await reread(done);
      if (!now) return;
      if (problem && now.building.updatedAt === building.updatedAt) return setFailed(t(problem.is === 'unknown' ? 'write_unknown' : 'write_busy'));
      // Refused, or someone saved over it before it was read back.
      if (now.building.updatedAt !== done) return setConflict({ ...now, unpublished: unsaved === 'publishChanged' });
      const next = { ...now, saved: now.plan };
      // The publishing that goes on compares with it, perhaps before the page was drawn again.
      latest.current = next;
      setWork(next);
      return next;
    });
    setReplacing(false);
    return stay.current.signal.aborted ? undefined : taken || undefined;
  }
  /** The same for a room that is to be used in rules. It can be only once the plan is live in the new place. */
  async function takeFrameForRoom() {
    if (await moveDraft(building, 'frameUnsaved')) setNote(t('framePublish'));
  }
  /** The draft changes a room used in rules, which is switched off here. The list below has the way out. */
  function refuseRooms(): undefined {
    if (!session.ownsSession()) return;
    setRoomsOff(true);
    setTab('rooms');
    setFailed(t('roomsOff'));
  }
  /** Says what came of a publishing, from the building as it is afterwards. */
  async function settle(done: number | undefined, problem: WriteProblem | undefined, epoch: string, rooms = false) {
    if (!session.ownsSession()) return;
    if (problem && problem.is !== 'conflict' && problem.is !== 'unknown' && !(rooms && problem.is === 'refused')) return explain(problem);
    const now = await reread();
    if (!now) return;
    const { building, saved } = latest.current;
    const moved = now.building.publishedVersion !== building.publishedVersion;
    if (!samePlan(now.plan, saved)) {
      if (done) setNote(t('publishedNow', { version: done }));
      return setConflict({ ...now, unpublished: !done && !moved });
    }
    setWork((later) => ({ ...later, building: now.building }));
    if (done) setNote(t('publishedNow', { version: done }));
    else if (moved) setFailed(t('publishOther'));
    else if (rooms && problem!.is !== 'unknown') {
      // Of a conflict that left all of this as it was, only a device that was busy is the cause.
      const same = problem!.is === 'conflict' && now.building.placementEpoch === epoch && now.building.updatedAt === building.updatedAt;
      setFailed(t(same ? 'write_busy' : 'roomsMoved'));
      setOutdated(true);
    }
    else setFailed(t(problem!.is === 'unknown' ? 'write_unknown' : now.building.placementEpoch !== epoch ? 'publishMoved' : 'write_busy'));
  }
  /** The rooms used in rules that the draft changes. Undefined when nothing can be published, and the page says why. */
  async function changedRooms({ building, plan, saved }: PlanWork): Promise<{ rooms: RuleRooms | null; changes: RoomChange[]; unread?: string } | 'moved' | undefined> {
    let rooms: RuleRooms | null;
    try {
      rooms = rules.current === null ? null : await readRuleRooms(token, session);
    } catch (err) {
      // Most plans change no room used in rules, and the server refuses the ones that do.
      if (!session.ownsSession()) throw err;
      return { rooms: null, changes: [], unread: `${t('write_refused')} ${t('rulesUnread')}` };
    }
    if (rooms) { found.current = rooms; rules.refetch(); }
    if (!rooms?.fences.length) return { rooms, changes: [] };
    const drawn = new Set(plan.floors.flatMap((of) => of.rooms.map(({ key }) => key)));
    const gone = rooms.fences.find(({ roomKey }) => !drawn.has(roomKey));
    if (gone) { setTab('rooms'); return void setFailed(t('roomStillUsed', { name: roomLabel(rooms, gone.roomKey) ?? gone.roomName })); }
    try {
      const changes = await previewRooms(building, session);
      return changes.length > 0 && (roomsOff || !rooms.takesRooms) ? refuseRooms() : { rooms, changes };
    } catch (err) {
      const { is } = writeProblem(err);
      if (!session.ownsSession() || is === 'unknown') throw err;
      if (is === 'upgrading') return void setFailed(t('write_upgrading'));
      if (isFrameMoved(err)) return 'moved';
      if (isStaleWrite(err)) {
        // Either someone changed the draft, or its frame was replaced by another one.
        const now = await reread();
        if (now) { if (samePlan(now.plan, saved)) setFailed(t('write_invalid', { reason: errMessage(err) })); else setConflict({ ...now, unpublished: true }); }
        return;
      }
      // Not everyone who may publish may look at this. The plan goes live as long as no such room changes.
      return { rooms, changes: [], unread: isForbiddenError(err) ? t(rooms.takesRooms ? 'roomsNoRight' : 'roomsOff') : errMessage(err) };
    }
  }
  const publishReviewed = async () => {
    const { changes, epoch } = reviewing!;
    let done: number | undefined;
    let problem: WriteProblem | undefined;
    try {
      done = await publishRooms(building, epoch, changes, session);
    } catch (err) {
      problem = writeProblem(err);
      // What the server explains, a missing second factor above all, is answered in the dialog: nothing there is out of date.
      if (problem.is === 'refused' && !isUnexplained(err)) throw err;
    }
    setReviewing(null);
    await run(async () => (problem?.is === 'off' ? refuseRooms() : settle(done, problem, epoch, true)));
  };

  const takeVersion = async (version: number) => {
    if (!await ask({ title: t('takeTitle', { version }), description: t(dirty ? 'takeTextUnsaved' : 'takeText'), confirmLabel: t('takeVersion'), destructive: dirty })) return;
    setReplacing(true);
    await run(async () => {
      const { done, problem } = { done: undefined, ...await rollbackBuilding(building, version, session) };
      if (!session.ownsSession()) return;
      // The room is one of that version, not of the draft that is shown.
      if (problem?.is === 'room' && problem.reason === 'AREA') return setFailed(t('versionArea', { version }));
      if (problem && problem.is !== 'conflict' && problem.is !== 'unknown') return explain(problem);
      const now = await reread(done);
      if (!now) return;
      if (problem?.is === 'unknown') return setFailed(t('write_unknown'));
      if (problem && now.building.updatedAt === building.updatedAt) return setFailed(t('write_busy'));
      // The copy was refused, or someone saved over it before it was read back.
      if (now.building.updatedAt !== done) return setConflict(now);
      setWork({ ...now, saved: now.plan });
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

  function takeStoreys(all: Staged) {
    const { rooms, takes } = countOf(all);
    setWork((now) => withBegun({ ...now, plan: all.plan }, floor.key, { file: undefined }));
    setNote(takes > 0 || rooms === 0 ? t('ifcApplied') : t('ifcAdded', { count: rooms }));
    setTab('rooms');
  }

  const loadTheirs = async () => {
    if (!conflict || !await ask({ title: t('theirsTitle'), description: t('theirsText'), confirmLabel: t('theirs') })) return;
    const { unpublished: _, ...theirs } = conflict;
    // A building file is not a change of the plan: it is compared again, with theirs.
    setWork(({ begun = {} }) => ({ ...theirs, saved: theirs.plan, begun: Object.fromEntries(Object.entries(begun).map(([of, { file }]) => [of, { file }])) }));
    setConflict(null);
  };
  const keepMine = () => {
    if (!conflict) return;
    setWork((now) => ({ ...now, building: conflict.building, saved: conflict.plan, severalFloors: conflict.severalFloors, equipmentWrites: conflict.equipmentWrites }));
    setConflict(null);
    setNote(t('mineKept'));
  };

  const roomRules = (floor: Floor | null) => <RoomRules building={token} session={session} plan={plan} floor={floor} rooms={rules} takesRooms={!!rules.data?.takesRooms && !roomsOff} mayUse={mayChangeRules} onOff={() => setRoomsOff(true)} onTakeFrame={() => void takeFrameForRoom()} onDone={setNote} />;
  const picker = several && <FloorPicker floors={byElevation(plan.floors)} value={floor.key} onChange={(key) => showFloor(plan.floors.find((of) => of.key === key)!)} />;
  if (deleted) return <Navigate to="/buildings" replace />;
  if (newer) return <PageShell title={building.name}><EmptyState description={t('newerPlan')} /></PageShell>;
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
          <Button ref={publishButton} disabled={busy || !!notPublishable || !!conflict} onClick={() => void publish()}>{t('publish')}</Button>
        </div>
      }
    >
      <div className="space-y-3 pb-4">
        <p role="status" className="text-sm empty:hidden">{note}</p>
        {failed && <Notice role="alert" tone="error" action={outdated && <Button size="sm" variant="outline" disabled={busy || !!notPublishable || !!conflict} onClick={() => void publish()}>{t('lookAgain')}</Button>}>{failed}</Notice>}
        {conflict && (
          <Notice role="alert" title={t('conflictTitle')} action={
            <div className="flex flex-wrap gap-2">
              <Button size="sm" variant="outline" onClick={keepMine}>{t('mine')}</Button>
              <Button size="sm" variant="outline" onClick={() => void loadTheirs()}>{t('theirs')}</Button>
            </div>
          }>{t(conflict.unpublished ? 'conflictPublish' : 'conflictText')}</Notice>
        )}
        {locked && <Notice>{t(locked)}</Notice>}
        {notPublishable && !locked && !failed && !conflict && <p className="text-sm text-muted-foreground">{notPublishable}</p>}
        {!mayLook && <Notice>{t('pictureHidden')}</Notice>}
        {shown === 'failed' && stored && <Notice role="status">{t('pictureFailed')}</Notice>}
      </div>
      <Tabs value={locked && tab !== 'versions' ? 'devices' : tab === 'equipment' && !mayEquip ? 'rooms' : tab} onValueChange={setTab}>
        <TabsList className="flex-wrap">
          <TabsTrigger className="px-2 sm:px-4" value="picture" disabled={replacing || !!locked}>{t('tabPicture')}</TabsTrigger>
          <TabsTrigger className="px-2 sm:px-4" value="rooms" disabled={replacing || !!locked || !hasPaper(floor)}>{t('rooms')}</TabsTrigger>
          {mayEquip && <TabsTrigger className="px-2 sm:px-4" value="equipment" disabled={replacing || !hasPicture(floor)}>{t('tabEquipment')}</TabsTrigger>}
          <TabsTrigger className="px-2 sm:px-4" value="devices" disabled={replacing}>{t('tabDevices')}</TabsTrigger>
          <TabsTrigger className="px-2 sm:px-4" value="versions">{t('tabVersions')}</TabsTrigger>
        </TabsList>
        <TabsContent value="picture" className="space-y-4">
          {file ? <ReviewFile plan={plan} url={url} several={!!work.severalFloors} waiting={plan.floors.flatMap(({ key }) => (work.begun?.[key]?.picture ? [key] : []))} file={file} disabled={replacing} onChange={(next) => begin({ file: next })} onStop={() => begin({ file: undefined })} onApply={takeStoreys} /> : <>
          <SectionPanel title={t('floor')}>
            {picker}
            <FloorFields key={floor.key} floor={floor} several={several} onChange={change} />
            {work.severalFloors && <FloorButtons full={plan.floors.length >= MAX_FLOORS} removable={floor.order !== 0} onAdd={addFloor} onRemove={() => void removeFloor()} />}
          </SectionPanel>
          <SectionPanel title={t('picture')}>
            <PictureImport key={floor.key} building={token} session={session} replaces={stored !== null} onStored={takePicture} />
          </SectionPanel>
          {stored && (
            <SectionPanel title={t('scale')} description={newPicture ? t('scaleNeeded') : undefined}>
              <ScalePicture key={`${floor.key} ${stored.token}`} picture={{ url, widthPx: stored.widthPx, heightPx: stored.heightPx }} now={newPicture ? null : paper.lie} rooms={floor.rooms} under={under} begun={scale} onBegin={(next) => begin({ scale: next })} onScale={(lie) => applyScale(stored, lie)} />
            </SectionPanel>
          )}
          {floor.order === 0 && <ChooseFile waits={!!newPicture} onRead={(next) => begin({ file: next })} />}
          </>}
        </TabsContent>
        <TabsContent value="rooms">
          {picker}
          {newPicture && <Notice className="mb-4">{t('oldPicture')}</Notice>}
          <RoomTracer key={floor.key} {...paper} under={under} rooms={floor.rooms} refused={refused} outline={outline} onOutline={(outline) => begin({ outline })} onChange={(rooms) => change({ rooms })} />
          {roomRules(floor)}
        </TabsContent>
        {mayEquip && (
          <TabsContent value="equipment">
            {picker}
            {newPicture && <Notice className="mb-4">{t('oldPicture')}</Notice>}
            <PlaceEquipment key={floor.key} {...paper} plan={plan} floor={floor} refused={lost} ask={ask} onChange={(next) => setWork((now) => withEquipment(now, next))} onPipes={(next) => setWork((now) => withPipes(now, next))} />
          </TabsContent>
        )}
        <TabsContent value="devices">
          {!mayLook ? <EmptyState description={t('placeNoRight')} />
            : building.publishedVersion === null ? <EmptyState description={t('publishFirst')} />
              : <PlaceDevices key={building.publishedVersion} start={floor.key} building={building} session={session} />}
          {/* The plan cannot be changed here, but a room can still be given up. */}
          {locked && roomRules(null)}
        </TabsContent>
        <TabsContent value="versions"><PlanVersions building={building} session={session} busy={busy || !!conflict} onTake={(version) => void takeVersion(version)} /></TabsContent>
      </Tabs>
      {reviewing && <PublishRooms building={token} rooms={reviewing.rooms} changes={reviewing.changes} onPublish={publishReviewed} onClose={() => setReviewing(null)} onClosed={() => publishButton.current?.focus()}>{reviewing.text}</PublishRooms>}
    </PageShell>
  );
}
