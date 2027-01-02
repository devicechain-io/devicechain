// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/alarmOwners';
import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronsUpDown } from 'lucide-react';
import { Link } from 'react-router-dom';
import { hasAuthority, isScoped } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { tenantSessionSignal } from '@/auth/tenantSession';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog';
import { useToast } from '@/components/ui/toast';
import { ownerCandidates } from '@/lib/api/alarm-directory';
import { readOwners, changeOwner, type Assignment, type AlarmOwnerFilter, type AlarmOwnerTarget } from '@/lib/api/alarm-owners';
import type { Alarm } from '@/lib/api/alarms';
import { useQuery, type QueryState } from '@/lib/hooks/use-query';
import { cn } from '@/lib/utils';

export function useAlarmOwners(rows: Alarm[], list: Pick<QueryState<unknown>, 'data' | 'current' | 'error' | 'refetch'>, reload?: () => void) {
  const { claims } = useAuth();
  const writer = !!reload && hasAuthority(claims, 'alarm:write');
  const members = hasAuthority(claims, 'member:read');
  const tokens = isScoped(claims) ? [] : rows.filter(a => a.state === 'ACTIVE').map(a => a.token);
  const session = tenantSessionSignal();
  const query = useQuery(
    () => readOwners(tokens, writer || (!!reload && members)),
    [list.data], [session, JSON.stringify(tokens), writer, members],
  );
  const { t } = useTranslation('alarmOwners');
  const { toast } = useToast();
  const [busy, setBusy] = useState(false);
  const uncertain = useRef(false);

  useEffect(() => {
    if (!uncertain.current || (!list.error && (!list.current || query.loading))) return;
    uncertain.current = false;
    if (!session.aborted) toast(list.current && (query.current || !tokens.length) ? t('changed') : t('failed'), 'error');
  }, [list.current, list.error, tokens.length, query.loading, query.current, session, t, toast]);

  async function submit(token: string, assignment: Assignment, target: AlarmOwnerTarget) {
    if (busy || !list.current || !reload || session.aborted || !query.current?.access?.canWrite) return;
    setBusy(true);
    // A transport failure can follow a commit. Only repeat the read.
    const accepted = await changeOwner(token, assignment, target).catch(() => false);
    if (session.aborted) return;
    uncertain.current = !accepted;
    reload();
    setBusy(false);
  }

  // A later raise reuses the token. Leave its owner off a row of an earlier one, and
  // read the list again, once until the two agree.
  const moved = (found: ReadonlyMap<string, { raisedTime?: string | null }>) =>
    rows.filter(r => found.has(r.token) && found.get(r.token)?.raisedTime !== r.raisedTime);
  const reread = useRef(false);
  useEffect(() => {
    if (!query.current) return;
    const differs = moved(query.current.assignments).length > 0;
    if (differs && !reread.current) (reload ?? list.refetch)();
    reread.current = differs;
    // Judged once per lookup answer, against the rows it was asked for.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query.current]);

  const data = query.error ? null : query.data;
  const page = data && { ...data, assignments: new Map(data.assignments) };
  for (const row of moved(page?.assignments ?? new Map())) page?.assignments.delete(row.token);
  return {
    label(token: string) {
      const a = page?.assignments.get(token);
      if (!a || a.state === 'PREPARING') return null;
      if (a.mine == null) return t('unknown');
      if (a.state === 'NOBODY') return t('nobody');
      if (a.mine) return t('you');
      if (!members || page?.access?.canReadMembers === false) return t('assigned');
      if (a.availability === 'UNAVAILABLE') return t('unavailable');
      return a.ownerName || t('assigned');
    },
    writable: !!list.current && !!query.current?.access?.canWrite && !busy,
    assignable: members && !!page?.access?.canReadMembers,
    members, session, page, loading: query.loading, writer, submit,
  };
}

type Owners = ReturnType<typeof useAlarmOwners>;

export function DeviceOwner({ owners, token }: { owners: Owners; token: string }) {
  const { t } = useTranslation('alarmOwners');
  const label = owners.label(token);
  return label && <Link className="block max-w-48 wrap-anywhere text-primary underline" to="/alarms">
    {t('column')} · {label}
  </Link>;
}

export function OwnerCell({ owners, token }: { owners: Owners; token: string }) {
  const { t } = useTranslation('alarmOwners');
  const a = owners.page?.assignments.get(token);
  const label = owners.label(token);
  if (!a || !label) return null;
  const assigned = a.state === 'ASSIGNED';
  const down = a.mine == null || (owners.writer && !owners.page?.access);
  const owner = owners.assignable
    ? a.ownerName || (a.owner && t('identifier', { reference: a.owner }))
    : a.mine ? label : null;
  const write = (target: AlarmOwnerTarget) => owners.submit(token, a, target);
  return <div className="w-36 wrap-anywhere">
    <div>{label}</div>
    {down ? <p className="text-xs text-muted-foreground">{t('directory')}</p> :
      owners.writer && owners.page?.access?.canWrite && a.cycleId && (assigned || a.state === 'NOBODY') &&
      <div className="flex flex-wrap gap-x-3" key={JSON.stringify([token, a.cycleId, a.revision])}>
        {!assigned && <Button size="sm" variant="link" className="px-0 sm:h-7" disabled={!owners.writable}
          onClick={() => write({ self: true })}>{t('take')}</Button>}
        {owners.assignable && (!assigned || owner) && <OwnerDialog assignment={a} owner={owner} disabled={!owners.writable} write={write} />}
        {assigned && <OwnerDialog assignment={a} owner={owner} disabled={!owners.writable} write={write} release />}
      </div>}
  </div>;
}

interface ActionProps {
  assignment: Assignment;
  owner: string | null;
  disabled: boolean;
  write: (target: AlarmOwnerTarget) => void;
  release?: boolean;
}

// The dialog belongs to the displayed cycle and revision. A changed row closes it.
function OwnerDialog({ assignment, owner, disabled, write, release }: ActionProps) {
  const { t } = useTranslation('alarmOwners');
  const [open, setOpen] = useState(false);
  const [choice, setChoice] = useState<{ reference: string; name: string }>();
  const action = release ? t('release') : t('assign');
  function toggle(next: boolean) {
    setChoice(undefined);
    setOpen(next);
  }
  function send(target: AlarmOwnerTarget) {
    toggle(false);
    write(target);
  }
  return <Dialog open={open} onOpenChange={toggle}>
    <DialogTrigger asChild><Button variant="link" size="sm" className="px-0 sm:h-7" disabled={disabled}>{action}</Button></DialogTrigger>
    {open && <DialogContent className="wrap-anywhere">
      <DialogTitle className="pe-6 font-semibold">{choice || release ? t('change') : action}</DialogTitle>
      {release || choice ? <>
        <DialogDescription>
          {choice ? t('replace', { owner, name: choice.name }) : owner ? t('remove', { owner }) : t('releaseHidden')}
        </DialogDescription>
        <div className="flex flex-wrap justify-end gap-2">
          <Button variant="outline" onClick={() => toggle(false)}>{t('common:cancel')}</Button>
          <Button disabled={disabled} onClick={() => send(choice ? { member: choice.reference } : { release: true })}>
            {release ? action : t('common:saveChanges')}
          </Button>
        </div>
      </> : <Candidates disabled={disabled} select={(reference, name) => {
        if (assignment.state === 'ASSIGNED') setChoice({ reference, name });
        else send({ member: reference });
      }} current={assignment.owner} />}
    </DialogContent>}
  </Dialog>;
}

export interface OwnerChoice {
  filter: AlarmOwnerFilter;
  name?: string;
}

export function OwnerFilter({ choice, change, members }: {
  choice?: OwnerChoice;
  change: (choice?: OwnerChoice) => void;
  members: boolean;
}) {
  const { t } = useTranslation('alarmOwners');
  const [open, setOpen] = useState(false);
  const [picking, setPicking] = useState(false);
  const label = choice?.filter.mine ? t('mine') : choice?.filter.nobody ? t('nobody') :
    choice ? (members && choice.name) || t('assigned') : t('all');
  function choose(value?: OwnerChoice) {
    change(value);
    setOpen(false);
  }
  return <Dialog open={open} onOpenChange={next => {
    setPicking(false);
    setOpen(next);
  }}>
    <DialogTrigger asChild>
      <Button variant="outline" className="h-9 max-w-full justify-between px-3 font-normal max-sm:min-h-10 sm:max-w-72" aria-label={`${t('column')} · ${label}`}>
        <span className={cn('truncate', !choice && 'text-muted-foreground')}>{t('column')} · {label}</span>
        <ChevronsUpDown className="size-3.5! opacity-50" aria-hidden />
      </Button>
    </DialogTrigger>
    {open && <DialogContent className="wrap-anywhere">
      <DialogTitle className="pe-6 font-semibold">{t('column')} · {t('preview')}</DialogTitle>
      {picking && members ? <Candidates select={(member, name) => choose({ filter: { member }, name })} /> : <>
        <DialogDescription>{t('activeOnly')}</DialogDescription>
        <Button variant="outline" onClick={() => choose()}>{t('all')}</Button>
        <Button variant="outline" onClick={() => choose({ filter: { mine: true } })}>{t('mine')}</Button>
        <Button variant="outline" onClick={() => choose({ filter: { nobody: true } })}>{t('nobody')}</Button>
        {members && <Button variant="outline" onClick={() => setPicking(true)}>{t('member')}</Button>}
      </>}
    </DialogContent>}
  </Dialog>;
}

function Candidates({ disabled, select, current }: {
  disabled?: boolean;
  select: (reference: string, name: string) => void;
  current?: string | null;
}) {
  const { t } = useTranslation('alarmOwners');
  const [number, setNumber] = useState(1);
  const { current: page, loading, error, refetch } = useQuery(() => ownerCandidates(number), [number]);
  const members = page?.members.filter(m => m.available && m.reference !== current) ?? [];
  return <>
    <DialogDescription>{loading ? t('common:loading') : error ? t('directory') :
      members.length ? t(current === undefined ? 'pick' : 'choose') : t('empty')}</DialogDescription>
    {error && <Button variant="outline" onClick={refetch}>{t('common:retry')}</Button>}
    {members.map(m => {
      const name = m.displayName || t('identifier', { reference: m.reference });
      return <Button key={m.reference} variant="outline" disabled={disabled} className="h-auto min-h-10 whitespace-normal wrap-anywhere"
        onClick={() => select(m.reference, name)}>{name}</Button>;
    })}
    <div className="flex flex-wrap justify-end gap-2">
      {number > 1 && <Button variant="outline" disabled={loading} onClick={() => setNumber(number - 1)}>{t('common:paginationPrev')}</Button>}
      {page?.hasMore && <Button variant="outline" onClick={() => setNumber(number + 1)}>{t('common:paginationNext')}</Button>}
    </div>
  </>;
}
