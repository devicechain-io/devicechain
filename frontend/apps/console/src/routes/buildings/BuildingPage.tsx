// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One building: the floor someone picks as a drawing, and the rooms and devices of all floors as text
// beside it.
import { useMemo, useRef, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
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
import { FloorPicker } from './FloorPicker';
import { byElevation, settled, toDevice, toFloor, toRoom, type FloorSelection } from './floor-selection';
import { useLiveEquipment, type PublishedEquipment } from './live-equipment';
import { MAX_READ, deviceState, useActiveAlarms, useDeviceNames, useReadings, useRefresh, type DeviceState } from './live';
import { PlanView } from './PlanView';
import { RoomDeviceList } from './RoomDeviceList';
import type { PlanDevice } from './plan-device';
import { FLAT, PlanViews, type Shown } from './stack/PlanViews';
import { useFloorPicture } from './useFloorPicture';

export default function BuildingPage() {
  const { t } = useTranslation('buildings');
  const { token = '' } = useParams();
  const { claims } = useAuth();
  const session = useTenantSession();
  if (!mayReadBuildings(claims)) return <PageShell title={token}><EmptyState description={t('notAllowed')} /></PageShell>;
  return <Building key={`${session} ${token}`} token={token} />;
}

function Building({ token }: { token: string }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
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
          : 'building' in data ? <Plan plan={data} stale={query.refreshError !== null} session={session} />
            : <EmptyState description={t('noVersion')} />}
    </PageShell>
  );
}

/** The server does not send the equipment of a live plan yet. Until it does there is none, here and in every view. */
const NONE: readonly PublishedEquipment[] = [];
const equipmentOf = (plan: BuildingPlan & { equipment?: readonly PublishedEquipment[] }) => plan.equipment ?? NONE;

function Plan({ plan, stale, session }: { plan: BuildingPlan; stale: boolean; session: Session }) {
  const { t } = useTranslation('buildings');
  const { claims } = useAuth();
  const { placements, positionWithheld } = plan;
  const floors = useMemo(() => byElevation(plan.floors), [plan]);
  const several = floors.length > 1;
  const [wanted, choose] = useState<FloorSelection | null>(null);
  const spots = useMemo(() => placements.map(({ deviceToken, floorKey, roomKey }) => ({ token: deviceToken, floor: floorKey, room: roomKey })), [placements]);
  const equipment = equipmentOf(plan);
  const chosen = settled(wanted, floors, spots, equipment);
  const floor = floors.find(({ key }) => key === chosen.floor)!;
  const [pictureOn, setPictureOn] = useState(true);
  const [view, show] = useState<Shown>(FLAT);
  // Only the floor shown asks for its picture.
  const picture = useFloorPicture(plan.building.token, floor.picture?.token, session);
  const drawing = useRef<HTMLDivElement>(null);

  const mayReadState = hasAuthority(claims, 'state:read');
  const mayReadAlarms = hasAuthority(claims, 'alarm:read');
  // A device is read once, also when it is on the plan and linked to equipment.
  const sources = useMemo(() => [...placements, ...equipment.flatMap(({ binding, floorKey, roomKey }) => (binding.device ? [{ deviceToken: binding.device.token, floorKey, roomKey }] : []))], [placements, equipment]);
  const many = (of: readonly { deviceToken: string }[]) => new Set(of.map((p) => p.deviceToken)).size > MAX_READ;
  const crowded = many(sources);
  const here = sources.filter((p) => p.floorKey === chosen.floor);
  const crowdedFloor = crowded && (!several || many(here));
  const asked = !crowded ? sources : crowdedFloor ? here.filter((p) => p.roomKey === chosen.room) : here;
  const askedTokens = [...new Set(asked.map((p) => p.deviceToken))].sort();
  const readings = useReadings(askedTokens, mayReadState, session);
  const alarms = useActiveAlarms(mayReadAlarms, session);

  const names = useDeviceNames({ floors: plan.floors, placements: sources });
  const live = useLiveEquipment(equipment, readings, mayReadState, alarms.data?.of);

  const askedKey = askedTokens.join('\n');
  const devices = useMemo<PlanDevice[]>(() => {
    const reads = new Set(askedKey.split('\n'));
    return placements.map(({ deviceToken: token, floorKey, roomKey, point }) => ({
      token, name: names.get(token) ?? null, floor: floorKey, room: roomKey, point,
      readings: readings.get(token), unread: !reads.has(token), alarms: alarms.data?.of.get(token) ?? [],
      state: deviceState(alarms.data?.of.get(token), readings.get(token)),
    }));
  }, [placements, askedKey, names, readings, alarms.data]);
  const alarmsOn = useMemo(() => {
    const on = new Map<string, { count: number; state: DeviceState }>();
    for (const { floor: key, alarms: active, state } of devices) {
      if (key === null || active.length === 0) continue;
      const known = on.get(key);
      on.set(key, { count: (known?.count ?? 0) + 1, state: known?.state === 'alarm' ? 'alarm' : state });
    }
    return on;
  }, [devices]);

  function chooseInList(next: FloorSelection) {
    choose(next);
    // On a phone the list is below the drawing, and what was asked for is now up there.
    if (next.floor !== chosen.floor) drawing.current?.scrollIntoView?.({ block: 'nearest' });
  }

  return (
    <div className="space-y-4">
      {stale && <Notice role="status">{t('stale')}</Notice>}
      {positionWithheld && <Notice>{t('withheld')}</Notice>}
      {!mayReadState && <Notice>{t('noReadingRight')}</Notice>}
      {!mayReadAlarms ? <Notice>{t('noAlarmRight')}</Notice>
        : alarms.error ? <Notice role="status">{t('alarmsFailed')}</Notice>
          : alarms.data?.complete === false && <Notice role="status">{t('alarmsPartial')}</Notice>}
      {crowded && mayReadState && <Notice>{t(crowdedFloor ? 'crowded' : 'crowdedBuilding', { count: MAX_READ })}</Notice>}
      {several && <p role="status" className="sr-only">{t('floorShown', { name: floor.name })}</p>}
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_23rem]">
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
            <PlanViews shown={view} onShow={show} floors={plan.floors} devices={devices} equipment={live} chosen={chosen} onSelect={choose}>
              {floor.picture && picture === 'failed' && <Notice role="status" className="mb-3">{t('pictureFailed')}</Notice>}
              {floor.rooms.length === 0 ? <EmptyState description={t('floorNoRooms')} /> : (
                <PlanView
                  rooms={floor.rooms}
                  devices={devices.filter((device) => device.floor === floor.key)}
                  picture={floor.picture && typeof picture === 'object' && pictureOn ? { ...floor.picture, url: picture.url } : null}
                  backdrop={floor.picture}
                  chosen={chosen}
                  onRoom={(room) => choose(toRoom(chosen, floor.key, room))}
                  onDevice={(device) => choose(toDevice(chosen, device))}
                />
              )}
            </PlanViews>
          </SectionPanel>
        </div>
        <RoomDeviceList floors={floors} devices={devices} equipment={live} names={names} chosen={chosen} onChoose={chooseInList} />
      </div>
    </div>
  );
}
