// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Which floor is shown, from the lowest basement up, with a mark on every floor that has an alarm.
import { useEffect, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { SegmentedControl } from '@/components/ui/segmented-control';
import '@/i18n/lazy/buildings';
import { DeviceMark } from './DeviceMark';
import type { DeviceState } from './live';

/** By floor: how many devices have an alarm, and what the most urgent of them amounts to. */
export type FloorAlarms = ReadonlyMap<string, { count: number; state: DeviceState }>;

interface FloorPickerProps {
  /** In the order they are shown. */
  floors: readonly { key: string; name: string; short: string }[];
  value: string;
  onChange: (floor: string) => void;
  alarms?: FloorAlarms;
}

export function FloorPicker({ floors, value, onChange, alarms }: FloorPickerProps) {
  const { t } = useTranslation('buildings');
  const panel = useRef<HTMLDivElement>(null);
  // The floors of a tall building do not all fit: the panel moves by itself, the page around it stays where it is.
  useEffect(() => {
    const picked = panel.current?.querySelector<HTMLElement>('[aria-checked="true"]');
    if (picked) panel.current!.scrollTop = picked.offsetTop - (panel.current!.clientHeight - picked.offsetHeight) / 2;
  }, [value, floors.length]);
  return (
    <div ref={panel} data-testid="floors" className="relative mb-4 max-h-36 overflow-y-auto">
      <SegmentedControl
        ariaLabel={t('floors')}
        size="md"
        className="flex-wrap"
        value={value}
        onValueChange={onChange}
        options={floors.map(({ key, name, short }) => {
          const alarm = alarms?.get(key);
          return {
            value: key,
            tooltip: name,
            ariaLabel: [short === name ? name : `${short} ${name}`, alarm && t('floorAlarms', { count: alarm.count })].filter(Boolean).join(', '),
            label: <>{short}{alarm && <DeviceMark state={alarm.state} className="size-5" />}</>,
          };
        })}
      />
    </div>
  );
}
