// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The building as text: every room of every floor with its devices, then the devices without a place,
// and what is known about the chosen one. It is complete, so the drawing is never needed to read a
// floor. With several floors, what has an alarm comes first, wherever it is.
import { useEffect, useMemo, useRef } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { SectionPanel } from '@/components/ui/section-panel';
import { ToggleButton } from '@/components/ui/toggle-button';
import type { BuildingFloor } from '@/lib/api/buildings';
import { formatDateTime } from '@/lib/format';
import { recordName } from '@/lib/record-name';
import { cn } from '@/lib/utils';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import '@/i18n/lazy/buildings';
import { DeviceMark } from './DeviceMark';
import { ChosenEquipment, EquipmentRow } from './EquipmentRows';
import { toDevice, toEquipment, toFloor, toRoom, type FloorSelection } from './floor-selection';
import { rank } from './live';
import { pipeBetween, type LiveEquipment, type LivePipe } from './live-equipment';
import { readingText, shownReading, stateText, type PlanDevice } from './plan-device';

type ListFloor = Pick<BuildingFloor, 'key' | 'name'> & { rooms: Pick<BuildingFloor['rooms'][number], 'key' | 'name'>[] };

interface ListProps {
  /** In the order they are shown. */
  floors: ListFloor[];
  devices: PlanDevice[];
  equipment?: readonly LiveEquipment[];
  pipes?: readonly LivePipe[];
  /** What the devices linked to equipment are called. */
  names?: ReadonlyMap<string, string | null>;
  chosen: FloorSelection;
  onChoose: (selection: FloorSelection) => void;
}

const ROW = 'flex w-full items-center rounded-md px-2 text-start text-sm hover:bg-accent focus-visible:ring-2 max-sm:justify-start';

export function RoomDeviceList({ floors, devices, equipment = [], pipes = [], names, chosen, onChoose }: ListProps) {
  const { t } = useTranslation('buildings');
  const list = useRef<HTMLDivElement>(null);
  const several = floors.length > 1;
  const device = devices.find((d) => d.token === chosen.device);
  const body = [...equipment, ...pipes].find(({ key }) => key === chosen.equipment);
  const homeless = devices.filter((d) => d.room === null);
  const inRoom = useMemo(() => {
    const rooms = new Map<string | null, PlanDevice[]>();
    for (const d of devices) rooms.set(d.room, [...(rooms.get(d.room) ?? []), d]);
    return rooms;
  }, [devices]);
  const urgent = useMemo(() => (several ? devices.filter((d) => d.alarms.length > 0).sort((a, b) => rank(a.alarms[0].severity) - rank(b.alarms[0].severity)) : []), [several, devices]);
  const places = useMemo(() => new Map(floors.flatMap((floor) => floor.rooms.map((room) => [room.key, several ? `${room.name}, ${floor.name}` : room.name] as const))), [floors, several]);
  const placeOf = (d: PlanDevice) => (d.room === null ? undefined : places.get(d.room)) ?? t('needsPlace');

  // A floor picked elsewhere is brought into view, by moving the list alone. Someone working in the list keeps their place.
  // The floor the page opens with is not picked: the list starts at its top, where the alarms are.
  const shownFloor = useRef(chosen.floor);
  useEffect(() => {
    if (shownFloor.current === chosen.floor) return;
    shownFloor.current = chosen.floor;
    const panel = list.current?.parentElement;
    const floor = list.current?.querySelector<HTMLElement>('[data-floor-shown]');
    if (!panel || !floor || panel.contains(document.activeElement)) return;
    panel.scrollTop += floor.getBoundingClientRect().top - panel.getBoundingClientRect().top - 16;
  }, [chosen.floor]);

  const row = (d: PlanDevice) => <li key={d.token}><DeviceRow device={d} chosen={d === device} onChoose={() => onChoose(toDevice(chosen, d))} /></li>;
  const rooms = (floor: ListFloor) => floor.rooms.map((room) => {
    const inside = inRoom.get(room.key) ?? [];
    const standing = equipment.filter(({ roomKey }) => roomKey === room.key);
    const isChosen = chosen.room === room.key;
    return (
      <section key={room.key} aria-label={room.name}>
        <ToggleButton pressed={isChosen && !device && !body} onClick={() => onChoose(toRoom(chosen, floor.key, room.key))}
          className={cn(ROW, 'justify-between gap-2 py-1.5 font-medium text-foreground max-sm:justify-between', isChosen && 'bg-primary/10')}>
          <span className="min-w-0 wrap-anywhere">{room.name}</span>
          <span className="shrink-0 text-xs font-normal text-muted-foreground">{t('devices', { count: inside.length })}</span>
        </ToggleButton>
        {inside.length > 0 && <ul>{inside.map(row)}</ul>}
        {standing.length > 0 && (
          <ul aria-label={t('equipmentIn', { name: room.name })}>
            {standing.map((e) => <li key={e.key}><EquipmentRow body={e} chosen={e === body} onChoose={() => onChoose(toEquipment(chosen, e))} className={ROW} /></li>)}
          </ul>
        )}
      </section>
    );
  });
  const runs = (floor: ListFloor) => {
    const here = pipes.filter(({ floorKey }) => floorKey === floor.key);
    return here.length > 0 && (
      <section aria-label={t('pipes')}>
        <h3 className="px-2 py-1.5 text-sm font-medium">{t('pipes')}</h3>
        <ul>{here.map((pipe) => <li key={pipe.key}><EquipmentRow body={pipe} between={pipeBetween(pipe, equipment, t)} chosen={pipe === body} onChoose={() => onChoose(toEquipment(chosen, pipe))} className={ROW} /></li>)}</ul>
      </section>
    );
  };
  return (
    <SectionPanel title={t('list')} className="lg:max-h-[calc(100vh-13rem)] lg:overflow-y-auto">
      <div ref={list}>
        {body && <ChosenEquipment body={body} equipment={equipment} place={body.kind === 'pipe' ? (several ? floors.find(({ key }) => key === body.floorKey)?.name : undefined) : places.get(body.roomKey)} device={names?.get(body.binding.device?.token ?? '') ?? undefined} />}
        {device && <Chosen device={device} place={placeOf(device)} />}
        <div className="space-y-3">
          {urgent.length > 0 && (
            <section aria-label={t('activeAlarms')} className="border-b border-border pb-3">
              <h3 className="px-2 text-sm font-medium">{t('activeAlarms')}</h3>
              <ul>{urgent.map((d) => <li key={d.token}><AlarmRow device={d} place={placeOf(d)} chosen={d === device} onChoose={() => onChoose(toDevice(chosen, d))} /></li>)}</ul>
            </section>
          )}
          {!several ? <>{rooms(floors[0])}{runs(floors[0])}</> : floors.map((floor) => (
            <section key={floor.key} aria-label={floor.name} data-floor-shown={floor.key === chosen.floor || undefined} className="space-y-3">
              <ToggleButton pressed={floor.key === chosen.floor} onClick={() => onChoose(toFloor(floor.key))}
                className={cn(ROW, 'border-b border-border py-1.5 text-base font-semibold text-foreground', floor.key === chosen.floor && 'text-primary')}>
                <span className="min-w-0 wrap-anywhere">{floor.name}</span>
              </ToggleButton>
              {floor.rooms.length === 0 ? <p className="px-2 text-sm text-muted-foreground">{t('floorNoRooms')}</p> : rooms(floor)}
              {runs(floor)}
            </section>
          ))}
          {homeless.length > 0 && (
            <section aria-label={t('needsPlace')} className="border-t border-border pt-3">
              <h3 className="px-2 text-sm font-medium">{t('needsPlace')}</h3>
              <p className="px-2 pb-1 text-xs text-muted-foreground">{t('needsPlaceHelp')}</p>
              <ul>{homeless.map(row)}</ul>
            </section>
          )}
        </div>
      </div>
    </SectionPanel>
  );
}

function AlarmRow({ device, place, chosen, onChoose }: { device: PlanDevice; place: string; chosen: boolean; onChoose: () => void }) {
  return (
    <ToggleButton pressed={chosen} onClick={onChoose} className={cn(ROW, 'gap-2.5 py-1.5', chosen && 'bg-primary/10')}>
      <DeviceMark state={device.state} />
      <span className="min-w-0 flex-1">
        <span className="block wrap-anywhere">{recordName(device)}</span>
        <span className="block wrap-anywhere text-xs text-muted-foreground">{place}</span>
      </span>
      <AlarmSeverityBadge severity={device.alarms[0].severity} />
    </ToggleButton>
  );
}

function DeviceRow({ device, chosen, onChoose }: { device: PlanDevice; chosen: boolean; onChoose: () => void }) {
  const { t } = useTranslation('buildings');
  const reading = shownReading(device);
  return (
    <ToggleButton pressed={chosen} onClick={onChoose} className={cn(ROW, 'gap-2.5 py-1.5', chosen && 'bg-primary/10')}>
      <DeviceMark state={device.state} />
      <span className="min-w-0 flex-1">
        <span className="block wrap-anywhere">{recordName(device)}</span>
        <span className="block text-xs text-muted-foreground">
          {stateText(device, t)}{reading && ` · ${formatDateTime(reading.occurredTime)}`}
        </span>
      </span>
      {reading && (
        <span className="max-w-32 shrink-0 text-end">
          <span className="block truncate font-medium tabular-nums">{readingText(reading)}</span>
          <span className="block truncate text-xs text-muted-foreground">{reading.name}</span>
        </span>
      )}
    </ToggleButton>
  );
}

function Chosen({ device, place }: { device: PlanDevice; place: string }) {
  const { t } = useTranslation('buildings');
  return (
    <div className="mb-4 space-y-2 rounded-md border border-border p-3 text-sm" data-testid="chosen-device">
      <Link to={`/devices/${encodeURIComponent(device.token)}`} className="font-medium text-primary underline-offset-4 hover:underline">{recordName(device)}</Link>
      <p className="text-muted-foreground">{place}</p>
      {device.alarms.map((alarm) => (
        <p key={alarm.token} className="flex flex-wrap items-center gap-2"><AlarmSeverityBadge severity={alarm.severity} /><span className="wrap-anywhere">{alarm.alarmKey}</span><span className="text-xs text-muted-foreground">{formatDateTime(alarm.raisedTime)}</span></p>
      ))}
      {device.readings === 'failed' ? <p>{t('readingsFailed')}</p>
        : device.readings?.length === 0 ? <p>{t('noReadings')}</p>
          : device.readings && (
            <dl className="space-y-1">
              {device.readings.map((reading) => (
                <div key={reading.name} className="flex flex-wrap justify-between gap-x-3">
                  <dt className="min-w-0 wrap-anywhere text-muted-foreground">{reading.name}</dt>
                  <dd className="tabular-nums">{readingText(reading)} <span className="text-xs text-muted-foreground">{formatDateTime(reading.occurredTime)}</span></dd>
                </div>
              ))}
            </dl>
          )}
    </div>
  );
}
