// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { RefreshCw } from 'lucide-react';
import { useEffect, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useRevalidator, useRouteError } from 'react-router-dom';
import { ProviderError, readiness } from './provider';
import { Button } from './components/ui/button';
import type { Instance } from './contract.generated';

export function Feedback() {
  const { t } = useTranslation();
  const error = useRouteError();
  const key = error instanceof ProviderError ? error.key : 'unavailable';
  return <p role="alert" className="panel p-6 text-destructive">{t('error.' + key)}</p>;
}

// A snapshot says when it was read and reads again, every 30 seconds unless the page needs it sooner.
export function Snapshot({ asOf, every = 30_000 }: { asOf: number; every?: number }) {
  const { t, i18n } = useTranslation();
  const { revalidate, state } = useRevalidator();
  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === 'visible' && state === 'idle') void revalidate();
    };
    const timer = window.setInterval(refresh, every);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [revalidate, state, every]);
  return (
    <div className="flex items-center gap-3 text-sm text-muted-foreground">
      {t('asOf', { time: new Date(asOf).toLocaleTimeString(i18n.language) })}
      <Button variant="icon" aria-label={t('refresh')}
        disabled={state !== 'idle'} onClick={() => void revalidate()}>
        <RefreshCw size={16} className={state === 'loading' ? 'animate-spin' : ''} />
      </Button>
    </div>
  );
}

export function Fields({ rows }: { rows: [string, ReactNode][] }) {
  return (
    <dl className="divide-y text-sm">
      {rows.map(([label, value]) => (
        <div key={label} className="grid gap-1 py-3 sm:grid-cols-[12rem_1fr]">
          <dt className="text-muted-foreground">{label}</dt>
          <dd className="min-w-0 wrap-anywhere">{value}</dd>
        </div>
      ))}
    </dl>
  );
}

const colors = {
  ready: 'text-success', notReady: 'text-destructive', unknown: 'text-muted-foreground',
  disconnected: 'text-warning', stale: 'text-warning',
};

export function Readiness({ instance }: { instance: Instance }) {
  const { t } = useTranslation();
  const verdict = readiness(instance);
  return (
    <span className={`inline-flex items-center gap-2 font-medium ${colors[verdict]}`}>
      <span className="size-2 rounded-full bg-current" />{t('health.' + verdict)}
    </span>
  );
}

export function Age({ instance }: { instance: Instance }) {
  const { t, i18n } = useTranslation();
  const age = instance.observationAgeSeconds;
  if (age === undefined || !Number.isSafeInteger(age) || age < 0) return t('health.unknown');
  return new Intl.NumberFormat(i18n.language, { style: 'unit', unit: 'second' }).format(age);
}
