// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A building for a member limited to some customers: the rooms the server says they may see, and nothing
// to change. Each room is a drawing of its own, because the space between two rooms would tell of rooms
// that are not shown.
import { useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { CopyToken } from '@/components/ui/copy-token';
import { EmptyState } from '@/components/ui/empty-state';
import { ErrorState } from '@/components/ui/error-state';
import { LoadingState } from '@/components/ui/loading-state';
import { Notice } from '@/components/ui/notice';
import { PageShell } from '@/components/ui/page-shell';
import { SectionPanel } from '@/components/ui/section-panel';
import { getAreaNames } from '@/lib/api/areas';
import { readBuildingView, thisSession, type BuildingView, type Session } from '@/lib/api/buildings';
import { isAvailableAfterUpgrade } from '@/lib/api/rolling-upgrade';
import { useQuery } from '@/lib/hooks/use-query';
import { recordName } from '@/lib/record-name';
import '@/i18n/lazy/buildings';
import { floorsOf, placementsOf } from '../../../../../packages/widgets/src/building/room-view';
import { FloorPicker } from './FloorPicker';
import { settled, toDevice, toFloor, toRoom, type FloorSelection } from './floor-selection';
import { inBatches, useDeviceNames, useRefresh } from './live';
import { LiveNotices, usePlanDevices } from './LiveDevices';
import { PlanView } from './PlanView';
import { useReported } from './reported';
import { ReportedList } from './ReportedList';
import { RoomDeviceList } from './RoomDeviceList';

/** A failure is an answer too: useQuery keeps the last data over a failed read, and those rooms may be revoked. */
const read = (token: string, session: Session) => readBuildingView(token, session).then(
  (view) => ({ view }),
  (err: unknown) => ({ failed: isAvailableAfterUpgrade(err) ? (err as Error).message : '' }),
);

export function CustomerBuilding({ token }: { token: string }) {
  const { t } = useTranslation('buildings');
  const [session] = useState(thisSession);
  const { data, loading, refetch } = useQuery(() => read(token, session), [token, session]);
  useRefresh(refetch);
  const view = data && 'view' in data && data.view?.floors.length ? data.view : null;
  return (
    <PageShell title={view?.name ?? token} titleAdornment={<>{view && <CopyToken value={token} />}<Badge variant="secondary">{t('preview')}</Badge></>}>
      {view ? <Rooms token={token} view={view} session={session} />
        : !data || ('failed' in data && loading) ? <LoadingState />
          : 'failed' in data ? <ErrorState description={data.failed || t('viewFailed')} onRetry={refetch} />
            : <EmptyState description={t('notAvailable')} />}
    </PageShell>
  );
}

type AreaNames = ReadonlyMap<string, string>;

/** What the areas of the rooms are called. Null until the first answer. Without one the rooms are numbered. */
function useAreaNames({ floors }: BuildingView, session: Session): AreaNames | null {
  const key = [...new Set(floors.flatMap(({ rooms }) => rooms.flatMap(({ areaToken }) => areaToken ?? [])))].sort().join('\n');
  const { data } = useQuery(() => inBatches(key ? key.split('\n') : [], (batch) => getAreaNames(batch, session)), [key, session]);
  return useMemo(() => data && new Map(data.map((area) => [area.token, recordName(area)])), [data]);
}

function Rooms({ token, view, session }: { token: string; view: BuildingView; session: Session }) {
  const areas = useAreaNames(view, session);
  return areas ? <Floors token={token} view={view} areas={areas} session={session} /> : <LoadingState />;
}

function Floors({ token, view, areas, session }: { token: string; view: BuildingView; areas: AreaNames; session: Session }) {
  const { t } = useTranslation('buildings');
  const floors = useMemo(() => floorsOf(view, areas, { floor: (number) => t('viewFloor', { number }), room: (number) => t('roomNumber', { number }) }), [view, areas, t]);
  const placements = useMemo(() => placementsOf(view), [view]);
  const several = floors.length > 1;
  const [wanted, choose] = useState<FloorSelection | null>(null);
  const spots = useMemo(() => placements.map(({ deviceToken, floorKey, roomKey }) => ({ token: deviceToken, floor: floorKey, room: roomKey })), [placements]);
  const chosen = settled(wanted, floors, spots);
  const floor = floors.find(({ key }) => key === chosen.floor)!;
  const names = useDeviceNames({ floors: [], placements });
  // The units of the readings are only given to someone who may read every device.
  const live = usePlanDevices({ placements, names, chosen, several, session, units: false });
  // What was read stays no longer than the access it was read with is known to last.
  const reported = useReported({ building: token, version: view.version, floors, first: placements, names, session, keep: false });
  const drawings = useRef<HTMLDivElement>(null);

  function chooseInList(next: FloorSelection) {
    choose(next);
    if (next.floor !== chosen.floor) drawings.current?.scrollIntoView?.({ block: 'nearest' });
  }

  return (
    <div className="space-y-4">
      {view.positionWithheld && <Notice>{t('viewWithheld')}</Notice>}
      <LiveNotices live={live} />
      {several && <p role="status" className="sr-only">{t('floorShown', { name: floor.name })}</p>}
      <div className="grid items-start gap-4 lg:grid-cols-[minmax(0,1fr)_23rem] lg:grid-rows-[auto_1fr]">
        <div ref={drawings} className="min-w-0">
          <SectionPanel title={floor.name} description={floor.rooms.length > 1 ? t('roomsApart') : undefined}>
            {several && <FloorPicker floors={floors} value={floor.key} onChange={(key) => choose(toFloor(key))} alarms={live.alarmsOn} />}
            <div className="grid grid-cols-[repeat(auto-fit,minmax(min(100%,18rem),1fr))] items-start gap-6">
              {floor.rooms.map((room) => (
                <section key={room.key} aria-label={room.name} data-room-drawing className="min-w-0 space-y-2">
                  <h3 className="text-sm font-medium wrap-anywhere">{room.name}</h3>
                  <PlanView
                    rooms={[room]}
                    label={room.name}
                    devices={live.devices.filter((device) => device.room === room.key)}
                    reported={reported?.seen.filter((device) => device.room === room.key)}
                    picture={null}
                    backdrop={null}
                    chosen={chosen}
                    onRoom={(key) => choose(toRoom(chosen, floor.key, key))}
                    onDevice={(device) => choose(toDevice(chosen, device))}
                  />
                </section>
              ))}
            </div>
          </SectionPanel>
        </div>
        <div className="min-w-0 lg:row-span-2">
          <RoomDeviceList floors={floors} devices={live.devices} chosen={chosen} onChoose={chooseInList} />
        </div>
        {reported && <ReportedList reported={reported} floors={floors} />}
      </div>
    </div>
  );
}
