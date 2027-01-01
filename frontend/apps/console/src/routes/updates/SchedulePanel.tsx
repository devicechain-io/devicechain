// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// When a rollout may work, as it was created. The wait shown beside its state is the service's
// own answer (`waitingUntil`); this panel computes no opening.

import { useTranslation } from 'react-i18next';
import { SectionPanel } from '@/components/ui/section-panel';
import { formatDateTime } from '@/components/ui/date-time-value';
import { formatTime } from '@/lib/utils';
import type { UpdateRollout } from '@/lib/api/update-management';
import { Fact } from '@/routes/command-batches/Fact';
import { splitDuration } from '@/routes/maintenance-windows/slots';
import { holidayText } from './rolloutPlan';
import '@/i18n/lazy/updates';
import '@/i18n/lazy/entities';

export function SchedulePanel({ rollout }: { rollout: UpdateRollout }) {
  const { t, i18n } = useTranslation('updates');
  const { t: te } = useTranslation('entities');
  const { window } = rollout;
  return (
    <SectionPanel title={t('scheduleTitle')}>
      <dl className="grid gap-4 sm:grid-cols-2 lg:grid-cols-4" data-testid="rollout-schedule">
        <Fact label={t('scheduleStart')}>{rollout.startAt ? formatTime(rollout.startAt) : '—'}</Fact>
        {window && (
          <>
            <Fact label={t('scheduleWindow')}>
              <ul>
                {window.slots.map((s, i) => (
                  <li key={i}>
                    {t('scheduleSlot', {
                      day: te(`maintenanceWindowDay.${s.day}`),
                      start: formatDateTime(s.start, 'time', i18n.language),
                      length: te('maintenanceWindowDurationHm', splitDuration(s.durationMinutes)),
                    })}
                  </li>
                ))}
              </ul>
            </Fact>
            <Fact label={t('scheduleTimezone')}>
              {window.useDeviceTimezone ? t('scheduleZonePerDevice', { zone: window.timezone }) : window.timezone}
            </Fact>
            <Fact label={t('scheduleHolidays')}>
              {window.holidays.length === 0
                ? '—'
                : window.holidays.map((d) => holidayText(d, i18n.language)).join(' · ')}
            </Fact>
          </>
        )}
      </dl>
    </SectionPanel>
  );
}
