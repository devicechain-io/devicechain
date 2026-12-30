// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Equipment as text, for the list beside the drawing: one row each, and what is known about the chosen one.
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import type { ScadaState } from '@devicechain/widgets/scada';
import { ToggleButton } from '@/components/ui/toggle-button';
import { formatDateTime, formatNumber } from '@/lib/format';
import { cn } from '@/lib/utils';
import { AlarmSeverityBadge } from '@/routes/alarms/badges';
import '@/i18n/lazy/buildings';
import { metresText, readingText } from './plan-device';
import { equipmentText, lookOf, type LiveEquipment } from './live-equipment';

/** The state by sign as well as by colour. The square corners tell equipment from a device. */
const LOOK: Record<ScadaState, { sign: string; className: string }> = {
  running: { sign: '▶', className: 'border-background bg-primary-fill text-primary-foreground' },
  stopped: { sign: '■', className: 'border-muted-foreground bg-card text-foreground' },
  fault: { sign: '✕', className: 'border-background bg-destructive-fill text-destructive-foreground' },
  unknown: { sign: '?', className: 'border-dashed border-muted-foreground bg-card text-foreground' },
};

export function EquipmentMark({ of, className }: { of: Pick<LiveEquipment, 'state' | 'gap'>; className?: string }) {
  const look = lookOf(of);
  return <span aria-hidden data-equipment-mark={look} className={cn('inline-flex size-6 shrink-0 items-center justify-center rounded-[3px] border-2 text-[11px] font-bold leading-none', LOOK[look].className, className)}>{LOOK[look].sign}</span>;
}

export function EquipmentRow({ body, chosen, onChoose, className }: { body: LiveEquipment; chosen: boolean; onChoose: () => void; className: string }) {
  const { t } = useTranslation('buildings');
  return (
    <ToggleButton pressed={chosen} onClick={onChoose} data-equipment={body.key} className={cn(className, 'gap-2.5 py-1.5', chosen && 'bg-primary/10')}>
      <EquipmentMark of={body} />
      <span className="min-w-0 flex-1">
        <span className="block wrap-anywhere">{body.label}</span>
        <span className="block text-xs text-muted-foreground">{t(`kind_${body.kind}`)} · {equipmentText(body, t)}</span>
      </span>
      {body.alarms.length > 0 && <AlarmSeverityBadge severity={body.alarms[0].severity} />}
      {body.reading && body.gap !== 'stale' && <span className="max-w-32 shrink-0 truncate font-medium tabular-nums">{readingText(body.reading)}</span>}
    </ToggleButton>
  );
}

export function ChosenEquipment({ body, place, device }: { body: LiveEquipment; place: string | undefined; device: string | undefined }) {
  const { t } = useTranslation('buildings');
  const { binding, reading, base, size } = body;
  const rows: [string, string][] = [
    [t('kind'), t(`kind_${body.kind}`)],
    ...(reading ? [[reading.name, `${readingText(reading)} · ${formatDateTime(reading.occurredTime)}`] as [string, string]] : binding.metricKey ? [[t('metric'), binding.metricKey] as [string, string]] : []),
    ...(body.kind === 'tank' && binding.min !== undefined && binding.max !== undefined ? [[t('tankScale'), `${formatNumber(binding.min)} – ${formatNumber(binding.max)}`] as [string, string]] : []),
    [t('sizeOf'), size.map(metresText).join(' × ')],
    ...(base ? [[t('aboveFloorNow'), metresText(base[2])] as [string, string]] : []),
  ];
  return (
    <div className="mb-4 space-y-2 rounded-md border border-border p-3 text-sm" data-testid="chosen-equipment">
      <p className="flex items-center gap-2 font-medium"><EquipmentMark of={body} /><span className="min-w-0 wrap-anywhere">{body.label}</span></p>
      <p className="text-muted-foreground">{place}</p>
      <p>{equipmentText(body, t)}</p>
      {body.alarms.map((alarm) => (
        <p key={alarm.token} className="flex flex-wrap items-center gap-2"><AlarmSeverityBadge severity={alarm.severity} /><span className="wrap-anywhere">{alarm.alarmKey}</span><span className="text-xs text-muted-foreground">{formatDateTime(alarm.raisedTime)}</span></p>
      ))}
      <dl className="space-y-1">
        {binding.device && (
          <div className="flex flex-wrap justify-between gap-x-3">
            <dt className="text-muted-foreground">{t('device')}</dt>
            <dd><Link to={`/devices/${encodeURIComponent(binding.device.token)}`} className="text-primary underline-offset-4 hover:underline">{device ?? binding.device.token}</Link></dd>
          </div>
        )}
        {rows.map(([term, said]) => (
          <div key={term} className="flex flex-wrap justify-between gap-x-3">
            <dt className="min-w-0 wrap-anywhere text-muted-foreground">{term}</dt><dd className="tabular-nums">{said}</dd>
          </div>
        ))}
      </dl>
    </div>
  );
}
