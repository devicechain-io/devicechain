// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The devices by the position they report, as text: those in a room, with the number they have on the
// plan, and those without one, with the reason the server gives.
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Notice } from '@/components/ui/notice';
import { SectionPanel } from '@/components/ui/section-panel';
import { formatDateTime, formatNumber } from '@/lib/format';
import { recordName } from '@/lib/record-name';
import '@/i18n/lazy/buildings';
import type { Reported } from './reported';
import { ReportedMark } from './ReportedMark';

const REASONS = ['STALE', 'FLOOR_UNKNOWN', 'ROOM_UNKNOWN', 'OUTSIDE', 'UNKNOWN', 'INVALID_FIX'] as const;

export function ReportedList({ reported: { seen, unplaced, failed, kept, asked, total }, floors }: { reported: Reported; floors: readonly { key: string; name: string; rooms: readonly { key: string; name: string }[] }[] }) {
  const { t } = useTranslation('buildings');
  const places = new Map(floors.flatMap((floor) => floor.rooms.map((room) => [room.key, floors.length > 1 ? `${room.name}, ${floor.name}` : room.name])));
  const silent = unplaced.filter(({ status }) => status === 'NO_FIX').length;
  const link = (device: { token: string; name: string | null }) => <Link to={`/devices/${encodeURIComponent(device.token)}`} className="font-medium text-primary underline-offset-4 wrap-anywhere hover:underline">{recordName(device)}</Link>;
  return (
    <SectionPanel title={t('reported')} description={kept ? t('reportedHelp') : undefined} className="lg:max-h-[calc(100vh-13rem)] lg:overflow-y-auto">
      <div className="space-y-3 text-sm">
        {failed && <Notice role="status">{t(kept ? 'reportedStale' : 'reportedFailed')}</Notice>}
        {total > asked && <Notice>{t('reportedLeft', { asked: formatNumber(asked), total: formatNumber(total) })}</Notice>}
        {kept && seen.length === 0 && <p>{t('reportedNone')}</p>}
        {seen.length > 0 && (
          <ul aria-label={t('reportedPins')} className="space-y-2">
            {seen.map((device) => (
              <li key={device.token} className="flex items-start gap-2.5">
                <ReportedMark number={device.number} old={device.old} />
                <div className="min-w-0">
                  <p>{link(device)}</p>
                  <p className="wrap-anywhere">{places.get(device.room)}</p>
                  <p className="text-xs text-muted-foreground">
                    {t(device.old ? 'reportedOld' : 'reportedAt', { age: device.age })} · {formatDateTime(device.fixTime)}
                    {device.accuracy !== null && ` · ${t('reportedWithin', { metres: formatNumber(device.accuracy) })}`}
                  </p>
                </div>
              </li>
            ))}
          </ul>
        )}
        {REASONS.map((reason) => {
          const those = unplaced.filter(({ status }) => status === reason);
          return those.length > 0 && (
            <section key={reason} aria-label={t(`reported_${reason}`)} className="border-t border-border pt-3">
              <h3 className="font-medium">{t(`reported_${reason}`)}</h3>
              <p className="pb-1 text-xs text-muted-foreground">{t(`reportedWhy_${reason}`)}</p>
              <ul className="space-y-1">
                {those.map((device) => <li key={device.token}>{link(device)} {device.fixTime && <span className="text-xs text-muted-foreground">{device.age && `${t('reportedAt', { age: device.age })} · `}{formatDateTime(device.fixTime)}</span>}</li>)}
              </ul>
            </section>
          );
        })}
        {silent > 0 && <p className="border-t border-border pt-3 text-muted-foreground">{t('reportedSilent', { count: silent })}</p>}
      </div>
    </SectionPanel>
  );
}
