// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useLoaderData, useLocation, useRevalidator } from 'react-router-dom';
import { ProviderError, type ProviderClient } from './provider';
import { Fields, Snapshot } from './ui';
import { Button } from './components/ui/button';
import { HiddenField, TextField } from './components/ui/fields';
import { Select } from './components/ui/select';
import type { Action, AreaChange, Operation, Preflight, Problem } from './contract.generated';

const active = ['REQUESTED', 'APPROVED', 'DISPATCHED'];

// Absent where the provider only observes: a v2.0 provider, or a build that cannot run operations.
export const readManagement = (client: ProviderClient, id: string, signal: AbortSignal) =>
  client.getManagement(id, signal).catch((error: unknown) => {
    if (error instanceof ProviderError && (error.key === 'notFound' || error.key === 'disabled')) return undefined;
    throw error;
  });

export async function loadChanges(
  { client, signal }: { client: ProviderClient; signal: AbortSignal }, id: string, subject?: string,
) {
  const [instance, management] = await Promise.all([
    client.getInstance(id, signal), readManagement(client, id, signal),
  ]);
  if (instance.id !== id) throw new ProviderError('staleBinding');
  if (!management) throw new ProviderError('disabled');
  let preflight: Preflight | undefined;
  let operations: Operation[] | undefined; // absent where this provider offers no changes
  try {
    // Without a release this asks only what the instance allows, and what stands in the way of any change.
    [preflight, operations] = await Promise.all([
      client.preflight(id, { action: 'Upgrade' }, signal),
      client.listOperations(id, signal).then(page => page.items),
    ]);
  } catch (error) {
    if (!(error instanceof ProviderError && error.key === 'disabled')) throw error;
  }
  return { client, instance, management, preflight, operations, subject, asOf: Date.now() };
}

// The loader hands over its client, which the router's own type would strip.
const useChanges = () => useLoaderData() as Awaited<ReturnType<typeof loadChanges>>;

type Failure = { code: string; problems: Problem[] };

// useAttempt runs one request at a time, keeps its refusal on the page, and reads the page again.
function useAttempt() {
  const { revalidate } = useRevalidator();
  const [busy, setBusy] = useState(false);
  const [failure, setFailure] = useState<Failure>();
  async function attempt(work: () => Promise<unknown>) {
    setBusy(true);
    setFailure(undefined);
    try {
      await work();
      return true;
    } catch (error) {
      const known = error instanceof ProviderError ? error : new ProviderError('unavailable');
      setFailure({ code: known.code ?? known.key, problems: known.problems });
      return false;
    } finally {
      setBusy(false);
      void revalidate();
    }
  }
  return { busy, failure, attempt };
}

// Refused shows what the provider answered. A code this console does not know is shown as it is.
function Refused({ failure }: { failure?: Failure }) {
  const { t } = useTranslation();
  const { pathname } = useLocation();
  if (!failure) return null;
  const signIn = failure.code === 'StepUpRequired' || failure.code === 'BuiltinSignInRequired';
  return (
    <div role="alert" className="space-y-3 text-sm text-destructive">
      {failure.problems.length ? <Problems problems={failure.problems} /> :
        <p>{t('changes.refused.' + failure.code, { defaultValue: t('error.' + failure.code, { defaultValue: failure.code }) })}</p>}
      {signIn && (
        <form method="post" action="/auth/login/builtin">
          <HiddenField name="returnTo" value={pathname} />
          <Button type="submit">{t('changes.signInAgain')}</Button>
        </form>
      )}
    </div>
  );
}

function Problems({ problems }: { problems: Problem[] }) {
  const { t } = useTranslation();
  return (
    <ul className="space-y-1">
      {problems.map(({ code, detail }) => (
        <li key={code}>{t('changes.problems.' + code, { defaultValue: detail || code })}</li>
      ))}
    </ul>
  );
}

function Panel({ title, children }: { title: string; children: ReactNode }) {
  return <section className="panel min-w-0 space-y-4 p-6"><h2>{title}</h2>{children}</section>;
}

export function Changes() {
  const { t } = useTranslation();
  const { instance, management, preflight, operations, asOf } = useChanges();
  const busy = operations?.some(op => active.includes(op.state));
  return (
    <>
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h1 className="wrap-anywhere">{t('changes.title', { name: instance.binding.instanceName })}</h1>
        <Snapshot asOf={asOf} every={busy ? 5_000 : undefined} />
      </div>
      <Link className="link block w-fit text-sm" to=".." relative="path">{t('changes.back')}</Link>
      <Management />
      {!operations && <p className="text-sm text-muted-foreground">{t('changes.off')}</p>}
      {preflight && management.state === 'managed' && !busy && <RequestForm preflight={preflight} />}
      {operations && (
        <Panel title={t('changes.history')}>
          {operations.map(op => <OperationView key={op.id} op={op} />)}
          {!operations.length && <p className="text-sm text-muted-foreground">{t('changes.none')}</p>}
        </Panel>
      )}
    </>
  );
}

function Management() {
  const { t, i18n } = useTranslation();
  const { client, instance, management } = useChanges();
  const { busy, failure, attempt } = useAttempt();
  const { state, planDigest, approvedAt } = management;
  return (
    <Panel title={t('changes.management')}>
      <p className="text-sm">{t('changes.states.' + state)}</p>
      {(state === 'awaitingInstance' || state === 'approvalSpent') && planDigest && (
        <pre className="overflow-x-auto rounded-md bg-muted p-3 text-sm">
          <code>{`dcctl executor manage ${instance.binding.instanceName} --plan sha256:${planDigest}`}</code>
        </pre>
      )}
      {state === 'awaitingProvider' && planDigest && (
        <>
          <Fields rows={[
            [t('digest'), <code>{planDigest}</code>],
            [t('changes.ownerApproved'), approvedAt ? new Date(approvedAt).toLocaleString(i18n.language) : t('health.unknown')],
          ]} />
          <Button disabled={busy} onClick={() => void attempt(() => client.confirmManagement(instance.id, planDigest))}>
            {t('changes.confirmManagement')}
          </Button>
        </>
      )}
      <Refused failure={failure} />
    </Panel>
  );
}

const kinds = ['upgrade', 'enable', 'disable'] as const;
type Kind = typeof kinds[number];

function RequestForm({ preflight }: { preflight: Preflight }) {
  const { t } = useTranslation();
  const { client, instance } = useChanges();
  const { busy, failure, attempt } = useAttempt();
  const choices: Record<Kind, string[]> = {
    upgrade: preflight.releases, enable: preflight.enableAreas, disable: preflight.disableAreas,
  };
  const [kind, setKind] = useState<Kind>('upgrade');
  const [chosen, setChosen] = useState('');
  const [checked, setChecked] = useState<Preflight>();
  // One identifier per choice, so repeating a request whose answer was lost asks for nothing new.
  const [requestId, setRequestId] = useState(() => crypto.randomUUID());
  const options = choices[kind];
  const value = options.includes(chosen) ? chosen : options[0];
  function choose(next: Kind, choice = '') {
    setKind(next);
    setChosen(choice);
    setChecked(undefined);
    setRequestId(crypto.randomUUID());
  }
  const action: Action = kind === 'upgrade' ? 'Upgrade' : 'AreaChange';
  const areaChange: AreaChange | undefined = kind === 'enable' ? { enable: [value] } : kind === 'disable' ? { disable: value } : undefined;
  const release = kind === 'upgrade' ? value : undefined;
  // What stands in the way of every change is known before one is chosen.
  const problems = checked?.problems ?? preflight.problems.filter(({ code }) => code !== 'InvalidRequest');
  return (
    <Panel title={t('changes.request')}>
      <p className="text-sm text-muted-foreground">{t('changes.requestHelp', { release: preflight.currentRelease })}</p>
      <div className="flex flex-wrap items-end gap-4">
        <Select label={t('changes.kind')} value={kind} onValueChange={next => choose(next as Kind)}
          options={kinds.map(value => ({ value, label: t('changes.kinds.' + value) }))} />
        {value !== undefined && (
          <Select label={t(kind === 'upgrade' ? 'release' : 'changes.area')} value={value}
            onValueChange={next => choose(kind, next)} options={options.map(value => ({ value, label: value }))} />
        )}
        <Button variant="outline" disabled={busy || value === undefined} onClick={() => void attempt(async () => {
          setChecked(await client.preflight(instance.id, { action, release, ...areaChange }));
        })}>{t('changes.check')}</Button>
        <Button disabled={busy || !checked?.ready} onClick={() => void attempt(async () => {
          await client.requestOperation(instance.id, { requestId, action, release, areaChange });
        })}>{t('changes.send')}</Button>
      </div>
      {value === undefined && <p className="text-sm text-muted-foreground">{t('changes.noChoice.' + kind)}</p>}
      {checked?.ready && <p role="status" className="text-sm text-success">{t('changes.ready')}</p>}
      {problems.length > 0 && <div className="text-sm text-warning"><Problems problems={problems} /></div>}
      <Refused failure={failure} />
    </Panel>
  );
}

function OperationView({ op }: { op: Operation }) {
  const { t, i18n } = useTranslation();
  const { client, instance } = useChanges();
  const { busy, failure, attempt } = useAttempt();
  const [closing, setClosing] = useState(false);
  const at = (value: string) => new Date(value).toLocaleString(i18n.language);
  const { areaChange, progress } = op;
  const title = areaChange?.disable ? t('changes.titles.disable', { area: areaChange.disable }) :
    areaChange ? t('changes.titles.enable', { areas: areaChange.enable?.join(', ') }) :
    t('changes.titles.upgrade', { release: op.release });
  // The journal has to end it as failed; what happened on the instance is not known.
  const unknown = op.reason === 'ClosedUnknownOutcome';
  const color = op.state === 'SUCCEEDED' ? 'text-success' : active.includes(op.state) ? 'text-warning' :
    op.state === 'CANCELLED' ? 'text-muted-foreground' : unknown ? 'text-warning' : 'text-destructive';
  const rows: [string, ReactNode][] = [
    [t('changes.requestedBy'), op.requestedBy], [t('changes.requestedAt'), at(op.requestedAt)],
    [t('changes.updatedAt'), at(progress?.reportedAt ?? op.updatedAt)],
  ];
  if (op.expiresAt) rows.push([t('changes.expiresAt'), at(op.expiresAt)]);
  if (progress?.step) rows.push([t('changes.step'), progress.step]);
  if (op.reason && !active.includes(op.state)) {
    rows.push([t('changes.reason'), t('changes.reasons.' + op.reason, { defaultValue: t('changes.problems.' + op.reason, { defaultValue: op.reason }) })]);
  }
  if (progress?.message) rows.push([t('changes.message'), progress.message]);
  return (
    <article className="space-y-3 border-t pt-4" aria-label={title}>
      <h3 className="flex flex-wrap justify-between gap-2 font-medium">
        {title}<span className={color}>{t('changes.operationStates.' + (unknown ? 'UNKNOWN' : op.state))}</span>
      </h3>
      <Fields rows={rows} />
      {op.approval && <Approval op={op} approval={op.approval} />}
      {op.state === 'REQUESTED' && (
        <Button variant="outline" disabled={busy} onClick={() => void attempt(() => client.cancelOperation(instance.id, op.id))}>
          {t('changes.cancel')}
        </Button>
      )}
      {op.state === 'DISPATCHED' && progress?.attention && (
        <div className="space-y-3 text-sm">
          <p role="alert" className="text-warning">{t('changes.attention', { reason: progress.attention })}</p>
          {closing ? (
            <>
              <p>{t('changes.closeHelp')}</p>
              <div className="flex gap-2">
                <Button disabled={busy} onClick={() => void attempt(() => client.closeOperation(instance.id, op.id))}>{t('changes.closeConfirm')}</Button>
                <Button variant="outline" onClick={() => setClosing(false)}>{t('changes.keep')}</Button>
              </div>
            </>
          ) : <Button variant="outline" onClick={() => setClosing(true)}>{t('changes.close')}</Button>}
        </div>
      )}
      <Refused failure={failure} />
    </article>
  );
}

function Approval({ op, approval }: { op: Operation; approval: NonNullable<Operation['approval']> }) {
  const { t, i18n } = useTranslation();
  const { client, instance, subject, asOf } = useChanges();
  const { busy, failure, attempt } = useAttempt();
  const [phrase, setPhrase] = useState('');
  const [held, setHeld] = useState('');
  const own = subject !== undefined && op.requestedBy === subject;
  const waits = own && asOf < Date.parse(approval.selfAfter);
  return (
    <div className="space-y-3 text-sm">
      <p>{t(own ? 'changes.approveOwn' : 'changes.approveHelp', {
        time: new Date(approval.selfAfter).toLocaleTimeString(i18n.language), phrase: approval.selfPhrase,
      })}</p>
      {own && !waits && (
        <label>{t('changes.phrase')}
          <TextField value={phrase} onChange={event => setPhrase(event.currentTarget.value)} />
        </label>
      )}
      <Button disabled={busy || waits || (own && phrase !== approval.selfPhrase)} onClick={() => void attempt(async () => {
        setHeld('');
        const { operation, decision } = await client.approveOperation(instance.id, op.id, {
          digest: approval.digest, ...(own && { phrase }),
        });
        if (operation.state === 'REQUESTED') setHeld(decision.detail || decision.code);
      })}>{t('changes.approve')}</Button>
      {held && <p role="status" className="text-warning">{t('changes.held', { detail: held })}</p>}
      <Refused failure={failure} />
    </div>
  );
}
