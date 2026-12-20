// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { ArrowRight, RefreshCw } from 'lucide-react';
import { useEffect } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Form, Link, redirect, useLoaderData, useLocation, useRevalidator, useSearchParams,
  type LoaderFunctionArgs, type RouteObject,
} from 'react-router-dom';
import { ProviderClient, ProviderError, type ProviderSession, segment } from './provider';
import { Age, Feedback, Fields, Readiness } from './ui';
import { Button } from './components/ui/button';
import { TextField } from './components/ui/fields';
import { Select } from './components/ui/select';
import { PlanReview, canReview, loadPlan } from './plan';
import type { Ready } from './contract.generated';

const readinessOptions: Record<Ready, string> = { True: 'ready', False: 'notReady', Unknown: 'unknown' };
type Context = { client: ProviderClient; signal: AbortSignal };

export function inventoryRoutes(session: ProviderSession): RouteObject[] {
  const context = ({ params, request }: LoaderFunctionArgs): Context => ({
    client: new ProviderClient(session, params.project!), signal: request.signal,
  });
  const list = '/projects/:project/instances';
  return [
    {
      path: list, element: <Inventory />, errorElement: <Feedback />,
      loader: args => loadPage(context(args), new URL(args.request.url).searchParams),
    },
    {
      path: list + '/:id', element: <Detail />, errorElement: <Feedback />,
      loader: args => loadDetail(context(args), args.params.id!),
    },
    {
      path: list + '/:id/plan', element: <PlanReview />, errorElement: <Feedback />,
      loader: args => loadPlan(context(args), args.params.id!, args.params.project!),
      action: async args => {
        const { client, signal } = context(args);
        const digest = (await args.request.formData()).get('digest');
        if (typeof digest !== 'string' || !/^[0-9a-f]{64}$/.test(digest)) throw new ProviderError('staleBinding');
        await client.acceptAdoption(digest, signal);
        return redirect('/projects/' + segment(args.params.project!) + '/instances/' + segment(args.params.id!));
      },
    },
  ];
}

async function loadPage({ client, signal }: Context, params: URLSearchParams) {
  const ready = params.get('ready');
  const page = await client.listInstances({
    ready: ready === 'True' || ready === 'False' || ready === 'Unknown' ? ready : undefined,
    cluster: params.get('cluster') || undefined,
    after: params.get('after') || undefined,
    limit: 25,
  }, signal);
  return { page, asOf: Date.now() };
}

async function loadDetail({ client, signal }: Context, id: string) {
  const [instance, capabilities] = await Promise.all([
    client.getInstance(id, signal), client.getCapabilities(id, signal),
  ]);
  if (capabilities.executableActions.length || capabilities.reason !== 'NotExecutableInThisBuild') {
    throw new ProviderError('unavailable');
  }
  if (instance.id !== id || capabilities.mode !== instance.mode) throw new ProviderError('staleBinding');
  return { instance, capabilities, asOf: Date.now() };
}

function Snapshot({ asOf }: { asOf: number }) {
  const { t, i18n } = useTranslation();
  const { revalidate, state } = useRevalidator();
  useEffect(() => {
    const refresh = () => {
      if (document.visibilityState === 'visible' && state === 'idle') void revalidate();
    };
    const timer = window.setInterval(refresh, 30_000);
    document.addEventListener('visibilitychange', refresh);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener('visibilitychange', refresh);
    };
  }, [revalidate, state]);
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

function Inventory() {
  const { t } = useTranslation();
  const { page, asOf } = useLoaderData<typeof loadPage>();
  const [params] = useSearchParams();
  const cluster = params.get('cluster') ?? '';
  const ready = params.get('ready') ?? '';
  const location = useLocation();
  const previous: string[] = location.state?.previous ?? [];
  const hasCursor = params.has('after');
  const next = new URLSearchParams(params);
  if (page.nextAfter) next.set('after', page.nextAfter);

  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1>{t('instances')}</h1>
        <Snapshot asOf={asOf} />
      </div>
      <Form method="get" key={location.search} className="flex flex-wrap items-end gap-4">
        <label>{t('cluster')}<TextField name="cluster" defaultValue={cluster} /></label>
        <Select label={t('readiness')} name="ready" defaultValue={ready} options={[
          { value: '', label: t('all') },
          ...Object.entries(readinessOptions).map(([value, key]) => ({ value, label: t('health.' + key) })),
        ]} />
        <Button type="submit">{t('filter')}</Button>
        <Link className="link py-2.5 text-sm" to=".">{t('reset')}</Link>
      </Form>
      <div className="panel overflow-x-auto">
        <table className="w-full text-sm whitespace-nowrap">
          <thead><tr>
            <th>{t('instance')}</th><th>{t('cluster')}</th><th>{t('enrollmentUid')}</th><th>{t('mode')}</th>
            <th>{t('readiness')}</th><th>{t('age')}</th>
          </tr></thead>
          <tbody className="divide-y">
            {page.items.map(instance => (
              <tr key={instance.id} className="hover:bg-muted/40">
                <td><Link className="link" to={segment(instance.id)}>{instance.binding.instanceName || instance.id}</Link></td>
                <td>{instance.binding.clusterId}</td>
                <td>{instance.binding.enrollmentUid || t('health.unknown')}</td>
                <td>{t('modes.' + instance.mode)}</td>
                <td><Readiness instance={instance} /></td>
                <td><Age instance={instance} /></td>
              </tr>
            ))}
          </tbody>
        </table>
        {!page.items.length && <p className="p-8 text-center text-muted-foreground">{t('empty')}</p>}
      </div>
      <nav className="flex justify-between text-sm" aria-label={t('pagination')}>
        {hasCursor && (
          <Link className="link" to={{ search: previous.at(-1) ?? '' }}
            state={{ previous: previous.slice(0, -1) }}>{previous.length ? t('previous') : t('first')}</Link>
        )}
        {page.nextAfter && (
          <Link className="link ml-auto" to={{ search: next.toString() }}
            state={{ previous: [...previous, location.search] }}>{t('next')}</Link>
        )}
      </nav>
    </>
  );
}

function Detail() {
  const { t, i18n } = useTranslation();
  const { instance, capabilities, asOf } = useLoaderData<typeof loadDetail>();
  const { binding, observedAt, spec } = instance;
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="wrap-anywhere">{binding.instanceName || instance.id}</h1>
        <Snapshot asOf={asOf} />
      </div>
      <div className="grid items-start gap-6 lg:grid-cols-[3fr_2fr]">
        <section className="panel min-w-0 p-6">
          <h2>{t('observation')}</h2>
          <Fields rows={[
            [t('readiness'), <Readiness instance={instance} />],
            [t('age'), <Age instance={instance} />],
            [t('observed'), observedAt ? new Date(observedAt).toLocaleString(i18n.language) : t('health.unknown')],
            [t('cluster'), binding.clusterId],
            [t('instanceUid'), binding.instanceUid],
            [t('enrollmentUid'), binding.enrollmentUid],
            [t('generation'), instance.desiredGeneration],
            [t('release'), typeof spec?.imageVersion === 'string' ? spec.imageVersion : t('health.unknown')],
            [t('profile'), typeof spec?.profile === 'string' ? spec.profile : t('health.unknown')],
          ]} />
        </section>
        <section className="panel min-w-0 space-y-4 p-6">
          <h2>{t('capabilities')}</h2>
          <Fields rows={[[t('mode'), t('modes.' + capabilities.mode)]]} />
          {capabilities.reason === 'NotExecutableInThisBuild' && !capabilities.executableActions.length &&
            <p className="text-sm text-muted-foreground">{t('error.disabled')}</p>}
          {canReview(instance) && (
            <Link className="link inline-flex items-center gap-2 text-sm" to="plan">
              {t('review')}<ArrowRight size={16} />
            </Link>
          )}
        </section>
      </div>
    </>
  );
}
