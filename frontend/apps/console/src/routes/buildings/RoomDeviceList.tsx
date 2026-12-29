// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The floor as text: every room with its devices, then the devices without a place, and what is known
// about the chosen one. It is complete, so the drawing is never needed to read the floor.
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { SectionPanel } from '@/components/ui/section-panel';
import { ToggleButton } from '@/components/ui/toggle-button';
import type { BuildingRoom } from '@/lib/api/buildings';
import { formatDateTime } from '@/lib/format';
import { recordName } from '@/lib/record-name';
import { cn } from '@/lib/utils';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import '@/i18n/lazy/buildings';
import { DeviceMark } from './DeviceMark';
import { readingText, shownReading, type PlanDevice, type Selection } from './plan-device';

interface ListProps {
  rooms: BuildingRoom[];
  devices: PlanDevice[];
  chosen: Selection;
  onChoose: (selection: Selection) => void;
}

const ROW = 'flex w-full items-center rounded-md px-2 text-start text-sm hover:bg-accent focus-visible:ring-2 max-sm:justify-start';

export function RoomDeviceList({ rooms, devices, chosen, onChoose }: ListProps) {
  const { t } = useTranslation('buildings');
  const device = devices.find((d) => d.token === chosen.device);
  const homeless = devices.filter((d) => d.room === null);
  const row = (d: PlanDevice) => <li key={d.token}><DeviceRow device={d} chosen={d === device} onChoose={() => onChoose(d === device ? {} : { room: d.room ?? undefined, device: d.token })} /></li>;
  return (
    <SectionPanel title={t('list')} className="lg:max-h-[calc(100vh-13rem)] lg:overflow-y-auto">
      {device && <Chosen device={device} room={rooms.find((r) => r.key === device.room)?.name} />}
      <div className="space-y-3">
        {rooms.map((room) => {
          const inside = devices.filter((d) => d.room === room.key);
          const isChosen = chosen.room === room.key;
          return (
            <section key={room.key} aria-label={room.name}>
              <ToggleButton pressed={isChosen && !device} onClick={() => onChoose(isChosen && !device ? {} : { room: room.key })}
                className={cn(ROW, 'justify-between gap-2 py-1.5 font-medium text-foreground max-sm:justify-between', isChosen && 'bg-primary/10')}>
                <span className="min-w-0 wrap-anywhere">{room.name}</span>
                <span className="shrink-0 text-xs font-normal text-muted-foreground">{t('devices', { count: inside.length })}</span>
              </ToggleButton>
              {inside.length > 0 && <ul>{inside.map(row)}</ul>}
            </section>
          );
        })}
        {homeless.length > 0 && (
          <section aria-label={t('needsPlace')} className="border-t border-border pt-3">
            <h3 className="px-2 text-sm font-medium">{t('needsPlace')}</h3>
            <p className="px-2 pb-1 text-xs text-muted-foreground">{t('needsPlaceHelp')}</p>
            <ul>{homeless.map(row)}</ul>
          </section>
        )}
      </div>
    </SectionPanel>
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
          {t(`state_${device.state}`)}{reading && ` · ${formatDateTime(reading.occurredTime)}`}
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

function Chosen({ device, room }: { device: PlanDevice; room: string | undefined }) {
  const { t } = useTranslation('buildings');
  return (
    <div className="mb-4 space-y-2 rounded-md border border-border p-3 text-sm" data-testid="chosen-device">
      <Link to={`/devices/${encodeURIComponent(device.token)}`} className="font-medium text-primary underline-offset-4 hover:underline">{recordName(device)}</Link>
      <p className="text-muted-foreground">{room ?? t('needsPlace')}</p>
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
