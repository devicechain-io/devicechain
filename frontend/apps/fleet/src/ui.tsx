// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useRouteError } from 'react-router-dom';
import { ProviderError, readiness } from './provider';
import type { Instance } from './contract.generated';

export function Feedback() {
  const { t } = useTranslation();
  const error = useRouteError();
  const key = error instanceof ProviderError ? error.key : 'unavailable';
  return <p role="alert" className="panel p-6 text-destructive">{t('error.' + key)}</p>;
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
