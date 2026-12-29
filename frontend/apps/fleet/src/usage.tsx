// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Download } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLoaderData, useParams, useSearchParams, type RouteObject } from 'react-router-dom';
import { ProviderClient, type ProviderSession } from './provider';
import { Feedback, Fields, Pager } from './ui';
import { UsageChart, useDay, type Bar } from './usage-chart';
import { Button } from './components/ui/button';
import { Select } from './components/ui/select';
import type { InstanceUsage, TenantUsageDay, UsageDay, UsageTotal } from './contract.generated';

const figures = ['eventsIngested', 'registeredDevices', 'commandsAccepted'] as const;
type Figure = typeof figures[number];
const totalOf = { eventsIngested: 'eventsIngested', registeredDevices: 'registeredDeviceDays', commandsAccepted: 'commandsAccepted' } as const;

export function usageRoutes(session: ProviderSession): RouteObject[] {
  const base = '/projects/:project/usage';
  const load = <T,>(read: (client: ProviderClient, params: URLSearchParams, month: string, signal: AbortSignal) => Promise<T>): RouteObject['loader'] =>
    ({ params, request }) => {
      const query = new URL(request.url).searchParams;
      return read(new ProviderClient(session, params.project!), query, monthOf(query), request.signal);
    };
  const notFound = 'usage.noAccess';
  const errorElement = <Feedback notFound={notFound} />;
  return [
    { path: base, element: <Overview session={session} />, errorElement, loader: load((client, _, month, signal) => client.getUsageMonth({ month }, signal)) },
    {
      path: base + '/instance', element: <InstanceTenants />, errorElement,
      loader: load((client, query, month, signal) => client.listUsageTenants({
        month, ...target(query), after: query.get('after') || undefined, limit: 50,
      }, signal)),
    },
    {
      path: base + '/tenant', element: <TenantDays />, errorElement,
      loader: load((client, query, month, signal) => client.getUsageTenant({
        month, ...target(query), tenant: query.get('tenant') ?? '', epoch: query.get('epoch') || undefined,
      }, signal)),
    },
  ];
}

const target = (query: URLSearchParams) => ({ cluster: query.get('cluster') ?? '', instance: query.get('instance') ?? '' });

// Days are UTC. Yesterday is the last one that can be final, so its month opens first.
function latestMonth() {
  return new Date(Date.now() - 86_400_000).toISOString().slice(0, 7);
}

function monthOf(query: URLSearchParams) {
  const month = query.get('month') ?? '';
  return /^\d{4}-(0[1-9]|1[0-2])$/.test(month) ? month : latestMonth();
}

export function recentMonths(latest: string, selected: string) {
  const [year, month] = latest.split('-').map(Number) as [number, number];
  const months = Array.from({ length: 13 }, (_, back) => new Date(Date.UTC(year, month - 1 - back)).toISOString().slice(0, 7));
  return months.includes(selected) ? months : [...months, selected].sort().reverse();
}

const monthLabel = (month: string, language: string) => new Date(month + '-01T00:00:00Z')
  .toLocaleDateString(language, { timeZone: 'UTC', month: 'long', year: 'numeric' });

/** Builds links between the usage pages that keep the month and the figure. */
function useUsageLink() {
  const { project } = useParams();
  const [params] = useSearchParams();
  const query = { month: monthOf(params), figure: figureOf(params) };
  const base = `/projects/${encodeURIComponent(project!)}/usage/`;
  return {
    toInstance: (cluster: string, instance: string) =>
      base + 'instance?' + new URLSearchParams({ ...query, cluster, instance }),
    toTenant: (cluster: string, instance: string, tenant: string, epoch: string) =>
      base + 'tenant?' + new URLSearchParams({ ...query, cluster, instance, tenant, epoch }),
  };
}

function Filters({ children }: { children?: ReactNode }) {
  const { t, i18n } = useTranslation();
  const [params, setParams] = useSearchParams();
  const month = monthOf(params);
  const figure = figureOf(params);
  const set = (key: 'month' | 'figure') => (value: string) => setParams(previous => {
    const next = new URLSearchParams(previous);
    next.set(key, value);
    if (key === 'month') next.delete('after');
    return next;
  });
  const setMonth = set('month');
  const setFigure = set('figure');
  return (
    <div className="flex flex-wrap items-end gap-4">
      <Select label={t('usage.month')} value={month} onValueChange={setMonth}
        options={recentMonths(latestMonth(), month).map(value => ({ value, label: monthLabel(value, i18n.language) }))} />
      <Select label={t('usage.figure')} value={figure} onValueChange={setFigure}
        options={figures.map(value => ({ value, label: t('usage.' + value) }))} />
      {children}
    </div>
  );
}

const figureOf = (params: URLSearchParams): Figure => figures.find(figure => figure === params.get('figure')) ?? 'eventsIngested';

/** A total, or a dash when no day is sealed, with the number of days it leaves out. */
function Sum({ sum }: { sum: UsageTotal }) {
  const { t, i18n } = useTranslation();
  return (
    <>
      <span className="tabular-nums">{sum.total === null ? t('usage.unknown') : sum.total.toLocaleString(i18n.language)}</span>
      {sum.missingDays > 0 && <span className="block text-xs font-normal text-warning">{t('usage.missingDays', { days: sum.missingDays })}</span>}
    </>
  );
}

export function addUp(instances: InstanceUsage[], figure: Figure): UsageTotal {
  return instances.reduce<UsageTotal>((all, { totals }) => {
    const one = totals[totalOf[figure]];
    return {
      total: one.total === null ? all.total : (all.total ?? 0) + one.total,
      sealedDays: all.sealedDays + one.sealedDays, missingDays: all.missingDays + one.missingDays,
    };
  }, { total: null, sealedDays: 0, missingDays: 0 });
}

function Collected({ usage: { ageSeconds, problem } }: { usage: InstanceUsage }) {
  const { t, i18n } = useTranslation();
  let age = t('usage.never');
  if (ageSeconds !== null) {
    const [size, unit] = ageSeconds < 7200 ? [60, 'minute'] as const : ageSeconds < 172_800 ? [3600, 'hour'] as const : [86_400, 'day'] as const;
    age = new Intl.RelativeTimeFormat(i18n.language).format(-Math.floor(ageSeconds / size), unit);
  }
  return <>{age}{problem && <span className="block text-xs text-warning">{t('usage.problem.' + problem)}</span>}</>;
}

// The service names the figures a day still lacks. No figure and nothing lacking is a day without tenants.
const monthBar = (figure: Figure) => (day: UsageDay): Bar => {
  const missing = day.missing.includes(figure);
  return { day: day.day, value: day[figure], state: day[figure] === null ? (missing ? 'missing' : 'empty') : missing ? 'partial' : 'complete' };
};

const tenantBar = (figure: Figure) => (day: TenantUsageDay): Bar => ({
  day: day.day, value: day[figure], state: day.state === 'absent' ? 'absent' : day[figure] === null ? 'missing' : 'complete',
});

function Overview({ session }: { session: ProviderSession }) {
  const { t } = useTranslation();
  const { project } = useParams();
  const usage = useLoaderData<Awaited<ReturnType<ProviderClient['getUsageMonth']>>>();
  const [params] = useSearchParams();
  const [busy, setBusy] = useState(false);
  const [failed, setFailed] = useState(false);
  const figure = figureOf(params);

  const { toInstance } = useUsageLink();

  const download = (rows: 'month' | 'day') => async () => {
    setBusy(true);
    setFailed(false);
    try {
      const csv = await new ProviderClient(session, project!).exportUsage({ month: usage.month, rows });
      const link = document.createElement('a');
      link.href = URL.createObjectURL(new Blob([csv], { type: 'text/csv' }));
      link.download = `usage-${usage.month}-${rows}.csv`;
      link.click();
      URL.revokeObjectURL(link.href);
    } catch {
      setFailed(true);
    }
    setBusy(false);
  };
  const downloadMonth = download('month');
  const downloadDays = download('day');

  return (
    <>
      <h1>{t('usage.title')}</h1>
      <Filters>
        <Button variant="outline" disabled={busy} onClick={downloadMonth}><Download size={16} />{t('usage.csvMonth')}</Button>
        <Button variant="outline" disabled={busy} onClick={downloadDays}><Download size={16} />{t('usage.csvDay')}</Button>
      </Filters>
      {failed && <p role="alert" className="text-destructive">{t('error.unavailable')}</p>}
      <dl className="grid gap-4 sm:grid-cols-3">
        {figures.map(name => (
          <div key={name} className="panel p-5">
            <dt className="text-sm text-muted-foreground">{t('usage.total.' + name)}</dt>
            <dd className="mt-1 text-2xl font-semibold"><Sum sum={addUp(usage.instances, name)} /></dd>
          </div>
        ))}
      </dl>
      <UsageChart title={t('usage.' + figure)} bars={usage.days.map(monthBar(figure))} />
      <div className="panel overflow-x-auto">
        <table className="w-full text-sm whitespace-nowrap">
          <thead><tr>
            <th>{t('instance')}</th><th>{t('cluster')}</th>
            {figures.map(name => <th key={name}>{t('usage.total.' + name)}</th>)}<th>{t('usage.collected')}</th>
          </tr></thead>
          <tbody className="divide-y">
            {usage.instances.map(one => (
              <tr key={one.clusterId + '/' + one.instanceName} className="hover:bg-muted/40">
                <td><Link className="link" to={toInstance(one.clusterId, one.instanceName)}>{one.instanceName}</Link></td>
                <td>{one.clusterId}</td>
                {figures.map(name => <td key={name}><Sum sum={one.totals[totalOf[name]]} /></td>)}
                <td><Collected usage={one} /></td>
              </tr>
            ))}
          </tbody>
        </table>
        {!usage.instances.length && <p className="p-8 text-center text-muted-foreground">{t('usage.empty')}</p>}
      </div>
      <p className="text-sm text-muted-foreground">
        {t('usage.explain')} {t('usage.notAvailable', { figures: usage.notAvailable.map(name => t('usage.absentFigure.' + name)).join(', ') })}
      </p>
    </>
  );
}

function InstanceTenants() {
  const { t, i18n } = useTranslation();
  const page = useLoaderData<Awaited<ReturnType<ProviderClient['listUsageTenants']>>>();
  const [params] = useSearchParams();
  const { cluster, instance } = target(params);
  const { toTenant } = useUsageLink();
  return (
    <>
      <h1 className="wrap-anywhere">{t('usage.instanceTitle', { instance })}</h1>
      <p className="text-sm text-muted-foreground">{t('cluster')}: {cluster}</p>
      <Filters />
      <div className="panel overflow-x-auto">
        <table className="w-full text-sm whitespace-nowrap">
          <thead><tr>
            <th>{t('usage.tenant')}</th>{figures.map(name => <th key={name}>{t('usage.total.' + name)}</th>)}<th>{t('usage.corrections')}</th>
          </tr></thead>
          <tbody className="divide-y">
            {page.items.map(one => (
              <tr key={one.tenant + '~' + one.epoch} className="hover:bg-muted/40">
                <td>
                  <Link className="link" to={toTenant(cluster, instance, one.tenant, one.epoch)}>{one.tenant}</Link>
                  {one.epoch && <span className="block text-xs text-muted-foreground">
                    {t('usage.reused', { time: new Date(one.epoch).toLocaleString(i18n.language) })}</span>}
                </td>
                {figures.map(name => <td key={name}><Sum sum={one.totals[totalOf[name]]} /></td>)}
                <td className="tabular-nums">{one.corrections.toLocaleString(i18n.language)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {!page.items.length && <p className="p-8 text-center text-muted-foreground">{t('usage.noTenants')}</p>}
      </div>
      <Pager nextAfter={page.nextAfter} label={t('usage.pages')} />
    </>
  );
}

function TenantDays() {
  const { t, i18n } = useTranslation();
  const day = useDay();
  const detail = useLoaderData<Awaited<ReturnType<ProviderClient['getUsageTenant']>>>();
  const [params] = useSearchParams();
  const { cluster, instance } = target(params);
  const figure = figureOf(params);
  const tenant = params.get('tenant');
  const { toInstance } = useUsageLink();
  return (
    <>
      <h1 className="wrap-anywhere">{tenant}</h1>
      <Fields rows={[[t('instance'), instance], [t('cluster'), cluster]]} />
      <Filters>
        <Link className="link py-2.5 text-sm" to={toInstance(cluster, instance)}>{t('usage.back')}</Link>
      </Filters>
      <UsageChart title={t('usage.' + figure)} bars={detail.days.map(tenantBar(figure))} />
      <section className="panel space-y-4 p-6">
        <h2>{t('usage.corrections')}</h2>
        {!detail.corrections.length ? <p className="text-sm text-muted-foreground">{t('usage.noCorrections')}</p> : (
          <div className="overflow-x-auto">
            <table className="w-full text-sm whitespace-nowrap">
              <thead><tr>
                <th>{t('usage.day')}</th><th>{t('usage.figure')}</th><th>{t('usage.before')}</th><th>{t('usage.after')}</th><th>{t('usage.recorded')}</th>
              </tr></thead>
              <tbody className="divide-y">
                {detail.corrections.map((one, index) => (
                  <tr key={index}>
                    <td>{day(one.day)}</td><td>{t('usage.' + one.figure)}</td>
                    <td className="tabular-nums">{one.oldValue.toLocaleString(i18n.language)}</td>
                    <td className="tabular-nums">{one.newValue.toLocaleString(i18n.language)}</td>
                    <td>{new Date(one.recordedAt).toLocaleString(i18n.language)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </>
  );
}
