// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useRef, useSyncExternalStore } from 'react';
import { Activity, ArrowRight } from 'lucide-react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { Button } from '@/components/ui/button';
import { useConfirm } from '@/components/ui/confirm-dialog';
import { Spinner } from '@/components/ui/spinner';
import '@/i18n/lazy/home';
import { cn } from '@/lib/utils';
import { dashboardPath } from '../Panels';
import { readDemo, type DemoRecord } from './resources';
import { demoRevision, demoView, operateDemo, subscribeDemo } from './run';
import { DEMO_DURATION, demoToken } from './scenario';

export default function DemoPanel({ tenant, inline, onResourcesChanged }: {
  tenant: string;
  inline?: boolean;
  onResourcesChanged: () => void;
}) {
  const { t } = useTranslation('home');
  const confirm = useConfirm();
  const statusText = useRef<HTMLDivElement>(null);
  useSyncExternalStore(subscribeDemo, demoRevision);

  let record: DemoRecord | null = null;
  let { status } = demoView(tenant);
  try {
    record = readDemo(tenant);
  } catch {
    status = 'storageUnavailable';
  }
  useEffect(() => {
    if (inline && status === 'live') onResourcesChanged();
  }, [inline, status, onResourcesChanged]);
  if (!inline && !record && status === 'idle') return null;

  const busy = ['checking', 'profile', 'devices', 'integration', 'dashboard', 'waiting', 'removing'].includes(status);
  const startedAt = record?.startedAt;
  const ended = startedAt != null && Date.now() >= startedAt + DEMO_DURATION;
  const message = status !== 'idle' ? status : record
    ? record.removing ? 'removeFailed' : ended ? 'ended' : startedAt != null ? 'paused' : 'incomplete'
    : 'intro';
  const names = {
    dashboard: t('demoNames_dashboard'), profile: t('demoNames_profile'), type: t('demoNames_type'),
    rule: t('demoNames_rule'), integration: t('demoNames_integration'),
    sensor: (number: number) => t('demoNames_sensor', { number }),
    temperature: t('demoNames_temperature'), door: t('demoNames_door'), picker: t('demoNames_picker'),
    temperatureTrend: t('demoNames_temperatureTrend'), doorTrend: t('demoNames_doorTrend'), alarms: t('demoNames_alarms'),
  };

  async function act(action: 'start' | 'resume' | 'remove') {
    const session = tenantSessionSignal();
    if (action === 'remove' && !(await confirm({
      title: t('demoRemove'), description: t('demoRemoveDescription'),
      confirmLabel: t('demoRemoveConfirm'),
    }))) return;
    if (session.aborted) return;
    statusText.current?.focus();
    await operateDemo(tenant, action, names);
    if (['removed', 'removedWithKept', 'notEmpty'].includes(demoView(tenant).status)) onResourcesChanged();
  }

  return (
    <section aria-label={t('demoTitle')} className={cn(
      'rounded-lg border border-border bg-card p-4 sm:p-5',
      inline ? 'mb-4' : 'max-w-3xl',
    )}>
      <div className="flex items-start gap-3">
        <span className="flex size-9 shrink-0 items-center justify-center rounded-md bg-primary/10 text-primary">
          <Activity aria-hidden className="size-5" />
        </span>
        <div className="min-w-0 space-y-1">
          {inline
            ? <h3 className="text-sm font-semibold">{t('demoTitle')}</h3>
            : <h2 className="text-base font-semibold">{t('demoTitle')}</h2>}
          <div ref={statusText} tabIndex={-1} role="status" aria-atomic
            className="flex items-center gap-2 rounded-sm text-sm text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring">
            {busy && <div aria-hidden><Spinner /></div>}
            {t(`demoStatus_${message}`)}
          </div>
          <p className="text-sm text-muted-foreground">{t('demoTabNote')}</p>
          {message === 'removeFailed' && !!record?.attempted.length && (
            <div className="pt-1 text-sm">
              <p>{t('demoRemaining')}</p>
              <ul className="list-disc space-y-0.5 pl-5 text-muted-foreground">
                {record.attempted.map((item) => (
                  <li className="break-all" key={item}>{demoToken(record.id, item)}</li>
                ))}
              </ul>
            </div>
          )}
        </div>
      </div>
      <div className="mt-4 flex flex-wrap items-center gap-2 sm:pl-12">
        {!record && inline && !busy && status !== 'storageUnavailable' && (
          <Button variant="default" onClick={() => void act('start')}>{t('demoStart')}</Button>
        )}
        {record?.seen && !record.removing && (
          <Button asChild variant="default">
            <Link to={dashboardPath(demoToken(record.id, 'dashboard')) + '?published=1'}>
              {t('demoOpen')}<ArrowRight aria-hidden />
            </Link>
          </Button>
        )}
        {!busy && status !== 'live' && startedAt != null && !ended && !record?.removing && (
          <Button variant={record?.seen ? 'outline' : 'default'} onClick={() => void act('resume')}>
            {t('demoResume')}
          </Button>
        )}
        {record && (!busy || status === 'waiting') && (
          <Button variant="outline" onClick={() => void act('remove')}>{t('demoRemove')}</Button>
        )}
      </div>
    </section>
  );
}
