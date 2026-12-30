// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { ArrowRight, Check, Copy, ExternalLink } from 'lucide-react';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLoaderData, useNavigate, useParams, useRevalidator, type RouteObject } from 'react-router-dom';
import { allInstances, answers, canHost, createCommand, customerLink, origins, refusal, sameBinding } from './placement';
import { ProviderClient, ProviderError, type ProviderSession, segment } from './provider';
import { Feedback, Fields, Pager, Readiness, Snapshot } from './ui';
import { Button } from './components/ui/button';
import { TextField } from './components/ui/fields';
import { Select } from './components/ui/select';
import type { Instance, Placement, PlacementReservation } from './contract.generated';

const token = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;

export function tenantRoutes(session: ProviderSession): RouteObject[] {
  const project = '/projects/:project';
  const errorElement = <Feedback />;
  const missing = 'tenants.missing';
  const load = <T,>(read: (client: ProviderClient, url: URL, signal: AbortSignal, id: string) => Promise<T>): RouteObject['loader'] =>
    ({ params, request }) => read(new ProviderClient(session, params.project!), new URL(request.url), request.signal, params.id ?? '');
  return [
    { path: project + '/tenants', element: <Tenants />, errorElement, loader: load(loadTenants) },
    { path: project + '/tenants/:id', element: <Tenant />, errorElement: <Feedback notFound={missing} />, loader: load(loadTenant) },
    {
      // Not below tenants, where it could be mistaken for an ID.
      path: project + '/reserve', element: <Reserve />, errorElement,
      loader: load(async (client, url, signal) => ({
        client, asOf: Date.now(), key: `fleet.reservation:${session.subject ?? ''}:${url.pathname}`,
        instances: (await allInstances(client, { ready: 'True' }, signal)).filter(canHost),
      })),
    },
  ];
}

async function loadTenants(client: ProviderClient, url: URL, signal: AbortSignal) {
  const page = await client.listPlacements({ after: url.searchParams.get('after') || undefined, limit: 25 }, signal);
  return { page, asOf: Date.now() };
}

async function loadTenant(client: ProviderClient, _: URL, signal: AbortSignal, id: string) {
  const placement = await client.getPlacement(id, signal);
  if (placement.id !== id) throw new ProviderError('unavailable');
  // Only a confirmation needs the instance's addresses.
  const instance = placement.home?.instance;
  const home = instance && state(placement) === 'pending' ? await client.getInstance(instance.id, signal) : undefined;
  return { client, placement, home, asOf: Date.now() };
}

// The loaders hand over their client, which the router's own type would strip.
const useTenant = () => useLoaderData() as Awaited<ReturnType<typeof loadTenant>>;

const useProject = () => `/projects/${encodeURIComponent(useParams().project!)}/`;

const state = ({ pending, retiredAt }: Placement) =>
  retiredAt ? pending ? 'abandoned' : 'retired' : pending ? 'pending' : 'active';
const colors = { active: 'text-success', pending: 'text-warning', retired: 'text-muted-foreground', abandoned: 'text-muted-foreground' };

function State({ placement }: { placement: Placement }) {
  const { t } = useTranslation();
  const now = state(placement);
  return <span className={`font-medium ${colors[now]}`}>{t('tenants.states.' + now)}</span>;
}

function Tenants() {
  const { t } = useTranslation();
  const { page, asOf } = useLoaderData<typeof loadTenants>();
  const project = useProject();
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1>{t('tenants.title')}</h1>
        <Snapshot asOf={asOf} />
      </div>
      <Link className="link inline-flex items-center gap-2 text-sm" to={project + 'reserve'}>{t('tenants.reserve')}<ArrowRight size={16} /></Link>
      <div className="panel overflow-x-auto">
        <table className="w-full text-sm whitespace-nowrap">
          <thead><tr>
            <th>{t('tenants.name')}</th><th>{t('tenants.status')}</th><th>{t('instance')}</th><th>{t('cluster')}</th>
            <th>{t('tenants.health')}</th><th>{t('tenants.link')}</th><th>{t('tenants.tier')}</th><th>{t('tenants.token')}</th>
          </tr></thead>
          <tbody className="divide-y">
            {page.items.map(placement => (
              <tr key={placement.id} className="hover:bg-muted/40">
                <td><Link className="link" to={segment(placement.id)}>{placement.name || placement.token}</Link></td>
                <td><State placement={placement} /></td>
                <td>{placement.binding.instanceName}</td>
                <td>{placement.binding.clusterId}</td>
                <td><Readiness instance={placement.home?.instance} /></td>
                <td>{t(customerLink(placement) ? 'tenants.linkShown' : 'tenants.linkHidden')}</td>
                <td>{placement.tier || t('health.unknown')}</td>
                <td>{placement.token}</td>
              </tr>
            ))}
          </tbody>
        </table>
        {!page.items.length && <p className="p-8 text-center text-muted-foreground">{t('tenants.empty')}</p>}
      </div>
      <Pager nextAfter={page.nextAfter} label={t('tenants.pagination')} />
    </>
  );
}

function CopyButton({ text, label }: { text: string; label: string }) {
  const { t } = useTranslation();
  const [copied, setCopied] = useState<boolean>();
  return (
    <div className="flex flex-wrap items-center gap-3 text-sm">
      <Button variant="outline" onClick={async () => {
        // Without the clipboard, or its permission, the text is still there to select.
        setCopied(await Promise.resolve(navigator.clipboard?.writeText(text).then(() => true)).catch(() => false) ?? false);
      }}>{copied ? <Check size={16} /> : <Copy size={16} />}{label}</Button>
      {copied !== undefined && <span role="status">{t(copied ? 'tenants.copied' : 'tenants.copyFailed')}</span>}
    </div>
  );
}

function Panel({ title, children }: { title: string; children: ReactNode }) {
  return <section className="panel min-w-0 space-y-4 p-6"><h2>{title}</h2>{children}</section>;
}

function Refused({ code }: { code: string }) {
  const { t } = useTranslation();
  return <p role="alert" className="text-sm text-destructive">{t('tenants.refused.' + code)}</p>;
}

function NoLink({ home }: Placement) {
  const { t, i18n } = useTranslation();
  const at = home?.instance?.observedAt;
  // A verdict this page does not know is explained as unknown.
  return <p className="text-sm text-warning">{t([`tenants.noLink.${home?.link}`, 'tenants.noLink.unknown'], {
    time: at ? new Date(at).toLocaleString(i18n.language) : t('health.unknown'),
  })}</p>;
}

function Tenant() {
  const { t, i18n } = useTranslation();
  const { placement, asOf } = useTenant();
  const project = useProject();
  const { binding, retiredAt } = placement;
  const now = state(placement);
  const instance = placement.home?.instance;
  const link = customerLink(placement);
  const ending = placement.pending ? 'abandon' : 'retire';
  const rows: [string, ReactNode][] = [
    [t('tenants.status'), <State placement={placement} />],
    [t('instance'), instance ? <Link className="link" to={project + 'instances/' + segment(instance.id)}>{binding.instanceName}</Link> : binding.instanceName],
    [t('tenants.health'), <Readiness instance={instance} />],
    [t('cluster'), binding.clusterId], [t('instanceUid'), binding.instanceUid],
    [t('tenants.token'), placement.token], [t('tenants.id'), placement.id],
  ];
  if (placement.tier) rows.push([t('tenants.tier'), placement.tier]);
  if (retiredAt) rows.push([t('tenants.endedAt'), new Date(retiredAt).toLocaleString(i18n.language)]);
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="wrap-anywhere">{placement.name || placement.token}</h1>
        <Snapshot asOf={asOf} />
      </div>
      {now === 'active' && (
        <Panel title={t('tenants.link')}>
          {link ? (
            <>
              <p className="text-sm text-muted-foreground">{t('tenants.linkHelp')}</p>
              <a className="link inline-flex items-center gap-2 wrap-anywhere" href={link} target="_blank" rel="noopener noreferrer">
                {link}<ExternalLink size={16} aria-hidden />
              </a>
              <CopyButton text={link} label={t('tenants.copyLink')} />
            </>
          ) : <NoLink {...placement} />}
        </Panel>
      )}
      {now === 'pending' && <Confirm />}
      <Panel title={t('tenants.details')}><Fields rows={rows} /></Panel>
      {/* A question about one ending must not be answered with another. */}
      {!retiredAt && <End key={ending + placement.id} kind={ending} />}
    </>
  );
}

// One change at a time. Only the page's next read says what the tenant's state is.
function useChange() {
  const { revalidate } = useRevalidator();
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<string>();
  async function change(work: () => Promise<boolean>) {
    setBusy(true);
    setProblem(undefined);
    try {
      if (!await work()) setProblem('lost');
    } catch (error) {
      setProblem(refusal(error) ?? 'lost');
    } finally {
      setBusy(false);
      void revalidate();
    }
  }
  const lookAgain = () => {
    setProblem(undefined);
    void revalidate();
  };
  return { busy, problem, setProblem, change, lookAgain };
}

function Problem({ problem, lookAgain }: { problem?: string; lookAgain: () => void }) {
  const { t } = useTranslation();
  if (problem !== 'lost') return problem ? <Refused code={problem} /> : null;
  return (
    <div className="space-y-3 text-sm">
      <p role="alert" className="text-warning">{t('tenants.lostChange')}</p>
      <Button variant="outline" onClick={lookAgain}>{t('tenants.lookAgain')}</Button>
    </div>
  );
}

function Confirm() {
  const { t } = useTranslation();
  const { client, placement, home } = useTenant();
  const { busy, problem, setProblem, change, lookAgain } = useChange();
  const [tier, setTier] = useState('');
  const { id, token, binding, instanceId = '', name = '', requestId = '' } = placement;
  // Only the provider knows the saved addresses, and so whether these are still the same.
  const pinned = placement.home?.confirmable && home && canHost(home) && sameBinding(home.binding, binding) ? origins(home) : undefined;
  if (!pinned) return <Panel title={t('tenants.create')}><p className="text-sm text-warning">{t('tenants.notEligible')}</p></Panel>;
  const command = createCommand(placement, home!.spec!.host!);
  return (
    <>
      <Panel title={t('tenants.create')}>
        <p className="text-sm text-muted-foreground">{t('tenants.createHelp')}</p>
        <pre className="overflow-x-auto rounded-md bg-muted p-3 text-sm"><code>{command}</code></pre>
        <CopyButton text={command} label={t('tenants.copyCommand')} />
      </Panel>
      <Panel title={t('tenants.confirm')}>
        <p className="text-sm">{t('tenants.confirmHelp')}</p>
        <form className="flex flex-wrap items-end gap-4" onSubmit={event => {
          event.preventDefault();
          if (tier.trim() !== placement.tier) setProblem('WrongTier');
          else void change(async () => {
            const sent = { id, token, binding, instanceId, name, requestId, tier: tier.trim(), ...pinned };
            const saved = await client.confirmPlacement(sent);
            return answers(saved, sent) && !saved.pending;
          });
        }}>
          <label>{t('tenants.tierThere')}<TextField value={tier} onChange={event => setTier(event.currentTarget.value)} /></label>
          <Button type="submit" disabled={busy || !tier.trim()}>{t('tenants.confirmSend')}</Button>
        </form>
        <Problem problem={problem} lookAgain={lookAgain} />
      </Panel>
    </>
  );
}

function End({ kind }: { kind: 'abandon' | 'retire' }) {
  const { t } = useTranslation();
  const { client, placement } = useTenant();
  const { busy, problem, change, lookAgain } = useChange();
  const [asked, setAsked] = useState(false);
  return (
    <Panel title={t(`tenants.${kind}.title`)}>
      <p className="text-sm text-muted-foreground">{t(`tenants.${kind}.help`)}</p>
      {asked ? (
        <div className="flex flex-wrap gap-2">
          <Button disabled={busy} onClick={() => void change(async () => {
            const saved = await client.endPlacement(placement.id, kind);
            return saved.id === placement.id && Boolean(saved.retiredAt);
          })}>{t(`tenants.${kind}.send`)}</Button>
          <Button variant="outline" onClick={() => setAsked(false)}>{t('tenants.keep')}</Button>
        </div>
      ) : <Button variant="outline" onClick={() => setAsked(true)}>{t(`tenants.${kind}.title`)}</Button>}
      <Problem problem={problem} lookAgain={lookAgain} />
    </Panel>
  );
}

// An unresolved request outlives a reload and a new sign-in in this tab, as dcctl keeps its saved attempt.
function useAttempt(key: string) {
  const [attempt, setAttempt] = useState<PlacementReservation | undefined>(() => {
    try {
      return JSON.parse(sessionStorage.getItem(key) ?? 'null') ?? undefined;
    } catch {
      return undefined;
    }
  });
  function keep(next?: PlacementReservation) {
    setAttempt(next);
    try {
      if (next) sessionStorage.setItem(key, JSON.stringify(next));
      else sessionStorage.removeItem(key);
    } catch {
      // With storage disabled the page itself still remembers it.
    }
  }
  return [attempt, keep] as const;
}

function Reserve() {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const project = useProject();
  const { client, key, instances, asOf } = useLoaderData() as { client: ProviderClient; key: string; instances: Instance[]; asOf: number };
  const [attempt, keep] = useAttempt(key);
  const [busy, setBusy] = useState(false);
  const [problem, setProblem] = useState<string>();
  const [form, setForm] = useState(() => ({ name: '', tier: '', token: crypto.randomUUID() as string }));
  const [chosen, setChosen] = useState('');
  const home = instances.find(({ id }) => id === chosen);

  async function run(work: () => Promise<Placement>, failed: (code?: string) => void) {
    setBusy(true);
    setProblem(undefined);
    try {
      const { id } = await work();
      keep(undefined);
      void navigate(project + 'tenants/' + segment(id));
    } catch (error) {
      failed(refusal(error));
      setBusy(false);
    }
  }

  // The same request again is safe: the provider answers with the entry it already has.
  const send = (body: PlacementReservation, first = false) => {
    keep(body);
    return run(async () => {
      const saved = await client.reservePlacement(body);
      if (!answers(saved, body)) throw new ProviderError('unavailable');
      return saved;
    }, code => {
      setProblem(code);
      // A refused repeat settles nothing: the first request may still arrive once the instance recovers or another
      // entry releases the tenant ID. The provider does not say which conflicts are permanent.
      if (code && first) keep(undefined);
    });
  };

  // Not found is no refusal here: the request may still arrive.
  const look = (id: string) => run(() => client.getPlacement(id), code => setProblem(code === 'NotFound' ? 'absent' : code));

  const fields = (['name', 'tier', 'token'] as const).map(field => (
    <label key={field}>{t('tenants.' + field)}
      <TextField value={form[field]} onChange={event => setForm({ ...form, [field]: event.currentTarget.value })} />
    </label>
  ));
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1>{t('tenants.reserve')}</h1>
        <Snapshot asOf={asOf} />
      </div>
      {attempt ? (
        <Panel title={t(busy ? 'tenants.sending' : 'tenants.unknown')}>
          <Fields rows={[
            [t('tenants.name'), attempt.name], [t('tenants.tier'), attempt.tier], [t('tenants.token'), attempt.token],
            [t('instance'), attempt.binding.instanceName], [t('cluster'), attempt.binding.clusterId],
          ]} />
          {!busy && (
            <>
              <p role="alert" className="text-sm text-warning">{t(problem === 'absent' ? 'tenants.absent' : 'tenants.lost')}</p>
              <div className="flex flex-wrap gap-2">
                <Button onClick={() => void look(attempt.id)}>{t('tenants.lookAgain')}</Button>
                <Button variant="outline" onClick={() => void send(attempt)}>{t('tenants.sendAgain')}</Button>
              </div>
            </>
          )}
          {problem && problem !== 'absent' && <Refused code={problem} />}
        </Panel>
      ) : (
        <form className="panel max-w-xl space-y-5 p-6" onSubmit={event => {
          event.preventDefault();
          const [name, tier, local] = [form.name.trim(), form.tier.trim(), form.token.trim()];
          const pinned = home && origins(home);
          if (!name || !token.test(tier) || !token.test(local) || !pinned) setProblem('InvalidRequest');
          else void send({
            id: crypto.randomUUID(), requestId: crypto.randomUUID(), instanceId: home.id, binding: home.binding,
            token: local, name, tier, ...pinned,
          }, true);
        }}>
          <p className="text-sm text-muted-foreground">{t('tenants.reserveHelp')}</p>
          {fields}
          <Select label={t('instance')} value={chosen} onValueChange={setChosen} options={[
            { value: '', label: t('tenants.choose') },
            ...instances.map(({ id, binding }) => ({ value: id, label: `${binding.instanceName} · ${binding.clusterId}` })),
          ]} />
          {!instances.length && <p className="text-sm text-warning">{t('tenants.noInstances')}</p>}
          {problem && <Refused code={problem} />}
          <Button type="submit">{t('tenants.reserveSend')}<ArrowRight size={16} /></Button>
        </form>
      )}
    </>
  );
}
