// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// When a new rollout may work: a time before which it tells no device to update, and weekly
// openings with the dates on which none starts. The flags are hints; the service decides.

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { X } from 'lucide-react';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Combobox } from '@/components/ui/combobox';
import { DatePicker, DateTimePicker } from '@/components/ui/date-time-field';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { IconButton } from '@/components/ui/icon-button';
import { SlotEditor } from '@/routes/maintenance-windows/SlotEditor';
import { timeZoneChoices } from '@/routes/maintenance-windows/slots';
import { holidayText, MAX_HOLIDAYS, type ScheduleDraft } from './rolloutPlan';
import '@/i18n/lazy/updates';

export function ScheduleEditor({
  schedule,
  onChange,
  onStartInvalid,
}: {
  schedule: ScheduleDraft;
  onChange: (next: ScheduleDraft) => void;
  onStartInvalid: (invalid: boolean) => void;
}) {
  const { t, i18n } = useTranslation(['updates', 'entities']);
  const [holiday, setHoliday] = useState('');
  const patch = (change: Partial<ScheduleDraft>) => onChange({ ...schedule, ...change });
  const addHoliday = () => {
    patch({ holidays: [...new Set([...schedule.holidays, holiday])].sort() });
    setHoliday('');
  };

  return (
    <>
      <FormField label={t('scheduleStart')} htmlFor="rollout-start-at" description={t('scheduleStartHelp')}>
        <DateTimePicker
          id="rollout-start-at"
          value={schedule.startAt}
          onChange={(startAt) => patch({ startAt })}
          onInvalidChange={onStartInvalid}
        />
      </FormField>
      <section aria-labelledby="rollout-window" className="space-y-3 border-t pt-4">
        <h3 id="rollout-window" className="text-sm font-semibold">{t('scheduleWindow')}</h3>
        <label className="flex items-center gap-2 text-sm">
          <Checkbox checked={schedule.windowed} onCheckedChange={(on) => patch({ windowed: on === true })} />
          {t('scheduleWindowToggle')}
        </label>
        <HintText size="md">{t('scheduleWindowHelp')}</HintText>
        {schedule.windowed && (
          <div className="space-y-3 rounded-md border border-border p-3">
            <FormField label={t('scheduleTimezone')} htmlFor="rollout-timezone">
              <Combobox
                id="rollout-timezone"
                options={timeZoneChoices(schedule.timezone).map((value) => ({ value }))}
                value={schedule.timezone}
                onChange={(timezone) => patch({ timezone })}
                allowClear={false}
                ariaLabel={t('scheduleTimezone')}
              />
            </FormField>
            <label className="flex items-center gap-2 text-sm">
              <Checkbox
                checked={schedule.useDeviceTimezone}
                onCheckedChange={(on) => patch({ useDeviceTimezone: on === true })}
              />
              {t('scheduleDeviceTimezone')}
            </label>
            {schedule.useDeviceTimezone && <HintText size="md">{t('scheduleDeviceTimezoneHelp')}</HintText>}
            <FormField label={t('entities:maintenanceWindowSlots')}>
              <SlotEditor slots={schedule.slots} onChange={(slots) => patch({ slots })} help={t('scheduleSlotsHelp')} />
            </FormField>
            <FormField label={t('scheduleHolidays')} htmlFor="rollout-holiday" description={t('scheduleHolidaysHelp')}>
              <div className="flex flex-wrap items-start gap-2">
                <DatePicker id="rollout-holiday" value={holiday} onChange={setHoliday} />
                <Button
                  variant="outline"
                  className="h-10"
                  onClick={addHoliday}
                  disabled={!holiday || schedule.holidays.length >= MAX_HOLIDAYS}
                >
                  {t('scheduleHolidayAdd')}
                </Button>
              </div>
            </FormField>
            {schedule.holidays.length > 0 && (
              <ul className="flex flex-wrap gap-2" aria-label={t('scheduleHolidays')}>
                {schedule.holidays.map((date) => {
                  const shown = holidayText(date, i18n.language);
                  return (
                    <li key={date} className="flex items-center gap-1 rounded-md border border-border pl-2 text-sm">
                      {shown}
                      <IconButton
                        label={t('scheduleHolidayRemove', { date: shown })}
                        className="size-7"
                        onClick={() => patch({ holidays: schedule.holidays.filter((d) => d !== date) })}
                      >
                        <X className="size-3.5" />
                      </IconButton>
                    </li>
                  );
                })}
              </ul>
            )}
          </div>
        )}
      </section>
    </>
  );
}
