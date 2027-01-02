// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One building: the floor someone picks as a drawing, and the rooms and devices of all floors as text
// beside it.
import { useMemo, useRef, useState } from 'react';
import { Link, useParams, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Pencil } from 'lucide-react';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { NotFoundState, PendingRecord } from '@/components/ui/pending-page';
import { SectionPanel } from '@/components/ui/section-panel';
import { ToggleButton } from '@/components/ui/toggle-button';
import { readBuilding, thisSession, type BuildingPlan, type Session } from '@/lib/api/buildings';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import { mayEditBuildings, mayReadBuildings } from './BuildingsPage';
import { CustomerBuilding } from './CustomerBuilding';
import { FloorPicker } from './FloorPicker';
import { byElevation, settled, toDevice, toEquipment, toFloor, toRoom, type FloorSelection } from './floor-selection';
import { useLiveEquipment, useLivePipes } from './live-equipment';
import { useDeviceNames, useRefresh } from './live';
import { LiveNotices, usePlanDevices } from './LiveDevices';
import { PlanView } from './PlanView';
import { useReported } from './reported';
import { ReportedList } from './ReportedList';
import { RoomDeviceList } from './RoomDeviceList';
import { FLAT, PlanViews, type Shown } from './stack/PlanViews';
import { useFloorPicture } from './useFloorPicture';

export default function BuildingPage() {
  const { t } = useTranslation('buildings');
  const { token = '' } = useParams();
  const { claims } = useAuth();
  const session = useTenantSession();
  // Another scope or other rights are another page: nothing that was read under the old ones stays.
  const reader = JSON.stringify([session, token, claims?.scopeAnchors, claims?.authorities]);
  if (isScoped(claims) && hasAuthority(claims, 'device:read')) return <CustomerBuilding key={reader} token={token} />;
  if (!mayReadBuildings(claims)) return <PageShell title={token}><EmptyState description={t('notAllowed')} /></PageShell>;
  return <Building key={reader} token={token} />;
}

function Building({ token }: { token: string }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const [params] = useSearchParams();
  const fence = params.get('fence');
  const [session] = useState(thisSession);
  const query = useQuery(() => readBuilding(token, session), [token, session]);
  useRefresh(query.refetch);
  const { data } = query;
  const building = data && typeof data === 'object' ? ('building' in data ? data.building : data) : null;
  return (
    <PageShell
      title={building?.name ?? token}
      titleAdornment={<>{building && <CopyToken value={token} />}<Badge variant="secondary">{t('preview')}</Badge></>}
      action={building && mayEditBuildings(claims) && <Button variant="outline" asChild><Link to={`/buildings/${encodeURIComponent(token)}/edit`}><Pencil />{t('edit')}</Link></Button>}
      description={building?.publishedVersion ? t('version', { version: building.publishedVersion }) : undefined}
    >
      {typeof data === 'string' ? <EmptyState description={t(data)} />
        : !data ? (query.current === null ? <NotFoundState id={token} /> : <PendingRecord id={token} query={query} />)
          : 'building' in data ? <Plan key={fence} fence={fence} plan={data} stale={query.refreshError !== null} session={session} />
            : <EmptyState description={t('noVersion')} />}
    </PageShell>
  );
}

function Plan({ fence, plan, stale, session }: { fence: string | null; plan: BuildingPlan; stale: boolean; session: Session }) {
  const { t } = useTranslation('buildings');
  const { placements, positionWithheld, equipment, pipes } = plan;
  const floors = useMemo(() => byElevation(plan.floors), [plan]);
  const several = floors.length > 1;
  const [wanted, choose] = useState<FloorSelection | null>(null);
  const spots = useMemo(() => placements.map(({ deviceToken, floorKey, roomKey }) => ({ token: deviceToken, floor: floorKey, room: roomKey })), [placements]);
  const pieces = useMemo(() => [...equipment, ...pipes], [equipment, pipes]);
  // Follow the geofence to its room until the reader makes another choice. Only an answer about the
  // version on screen counts: in another one the same key can be another room.
  const version = plan.building.publishedVersion;
  const { current: owned, error: unread } = useQuery(async () => (fence ? (await import('@/lib/api/room-fences')).roomOfFence(plan.building.token, fence, session) : null), [fence, session, version]);
  const room = owned?.version === version ? owned.roomKey : undefined;
  const target = room && !wanted ? floors.find((of) => of.rooms.some((r) => r.key === room)) : undefined;
  const chosen = settled(target && room ? { floor: target.key, room } : wanted, floors, spots, pieces);
  const floor = floors.find(({ key }) => key === chosen.floor)!;
  const [pictureOn, setPictureOn] = useState(true);
  const [view, show] = useState<Shown>(FLAT);
  // Only the floor shown asks for its picture.
  const picture = useFloorPicture(plan.building.token, floor.picture?.token, session);
  const drawing = useRef<HTMLDivElement>(null);

  // A device is read once, also when it is on the plan and linked to equipment.
  // A pipe counts in the rooms at both its ends, and while no room is chosen: a chosen pipe is in none.
  const sources = useMemo(() => {
    const roomOf = new Map(equipment.map(({ key, roomKey }) => [key, roomKey]));
    const linked = [
      ...equipment.map((body) => ({ ...body, rooms: [body.roomKey] })),
      ...pipes.map(({ binding, floorKey, from, to }) => ({
        binding, floorKey,
        rooms: from && to ? [roomOf.get(from.equipmentKey) ?? null, roomOf.get(to.equipmentKey) ?? null, null] : [null],
      })),
    ];
    return [...placements, ...linked.flatMap(({ binding, floorKey, rooms }) => (binding.device ? rooms.map((roomKey) => ({ deviceToken: binding.device!.token, floorKey, roomKey })) : []))];
  }, [placements, equipment, pipes]);
  const names = useDeviceNames({ floors: plan.floors, placements: sources });
  const live = usePlanDevices({ placements, sources, names, chosen, several, session });
  const { devices, alarmsOn } = live;
  const reported = useReported({ building: plan.building.token, version: String(plan.building.publishedVersion), floors, first: placements, names, session, keep: true });
  const bodies = useLiveEquipment(equipment, live.readings, live.mayReadState, live.alarms.data?.of);
  const runs = useLivePipes(pipes, live.readings, live.mayReadState, live.alarms.data?.of);

  function chooseInList(next: FloorSelection) {
    choose(next);
    // On a phone the list is below the drawing, and what was asked for is now up there.
    if (next.floor !== chosen.floor) drawing.current?.scrollIntoView?.({ block: 'nearest' });
  }

  return (
    <div className="space-y-4">
      {fence && !wanted && !target && (owned?.version === version || unread) && <Notice role="status">{t('roomUnavailable')}</Notice>}
      {stale && <Notice role="status">{t('stale')}</Notice>}
      {positionWithheld && <Notice>{t('withheld')}</Notice>}
      <LiveNotices live={live} />
      {several && <p role="status" className="sr-only">{t('floorShown', { name: floor.name })}</p>}
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_23rem] lg:grid-rows-[auto_1fr]">
        <div ref={drawing} className="min-w-0">
          <SectionPanel
            title={floor.name}
            action={view === FLAT && floor.picture && picture !== 'failed' && (
              <ToggleButton pressed={pictureOn} onClick={() => setPictureOn((on) => !on)} className="rounded-full">
                <Badge variant={pictureOn ? 'default' : 'outline'}>{t('picture')}</Badge>
              </ToggleButton>
            )}
          >
            {several && <FloorPicker floors={floors} value={floor.key} onChange={(key) => choose(toFloor(key))} alarms={alarmsOn} />}
            <PlanViews shown={view} onShow={show} floors={plan.floors} devices={devices} equipment={bodies} pipes={runs} chosen={chosen} onSelect={choose}>
              {floor.picture && picture === 'failed' && <Notice role="status" className="mb-3">{t('pictureFailed')}</Notice>}
              {floor.rooms.length === 0 ? <EmptyState description={t('floorNoRooms')} /> : (
                <PlanView
                  rooms={floor.rooms}
                  devices={devices.filter((device) => device.floor === floor.key)}
                  reported={reported?.seen.filter((device) => device.floor === floor.key)}
                  equipment={bodies.filter(({ floorKey }) => floorKey === floor.key)}
                  pipes={runs.filter(({ floorKey }) => floorKey === floor.key)}
                  picture={floor.picture && typeof picture === 'object' && pictureOn ? { ...floor.picture, url: picture.url } : null}
                  backdrop={floor.picture}
                  chosen={chosen}
                  onRoom={(room) => choose(toRoom(chosen, floor.key, room))}
                  onDevice={(device) => choose(toDevice(chosen, device))}
                  onEquipment={(body) => choose(toEquipment(chosen, body))}
                />
              )}
            </PlanViews>
          </SectionPanel>
        </div>
        <div className="min-w-0 lg:row-span-2">
          <RoomDeviceList floors={floors} devices={devices} equipment={bodies} pipes={runs} names={names} chosen={chosen} onChoose={chooseInList} />
        </div>
        {reported && <ReportedList reported={reported} floors={floors} />}
      </div>
    </div>
  );
}
