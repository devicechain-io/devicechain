// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/deviceEsim';
import { GraphQLRequestError } from '@devicechain/client';
import { Button } from '@/components/ui/button';
import { Dialog, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { SectionPanel } from '@/components/ui/section-panel';
import { useToast } from '@/components/ui/toast';
import { seedDeviceESIM, type DeviceESIMInventory } from '@/lib/api/device-management';
import { formatDateTime } from '@/lib/format';

const seedFields = [
  ['eid', 'eid'], ['iccid', 'iccid'],
  ['connectivityProvider', 'connectivityProvider'], ['activeProfile', 'activeProfile'],
] as const;

type SeedIssue = 'required' | 'skipped' | 'unavailable' | 'invalid' | 'conflict' | 'failed';

function displayIdentifier(value: string | null | undefined, canReadIdentifiers: boolean) {
  if (!value || canReadIdentifiers || value === '****') return value;
  return `****${value.slice(-4)}`;
}

export function DeviceESIMPanel({ token, inventory, canReadIdentifiers, canRecord, onRefresh }: {
  token: string;
  inventory: DeviceESIMInventory;
  canReadIdentifiers: boolean;
  canRecord: boolean;
  onRefresh: () => void;
}) {
  const { t } = useTranslation('deviceEsim');
  const { toast } = useToast();
  const factsRef = useRef<HTMLDListElement>(null);
  const [open, setOpen] = useState(false);
  const [busy, setBusy] = useState(false);
  const [issue, setIssue] = useState<SeedIssue>();
  const reported = inventory?.source === 'DEVICE_REPORT';
  const changeOpen = (next: boolean) => {
    if (!busy) {
      setIssue(undefined);
      setOpen(next);
    }
  };

  const record = async (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    if (busy || !canRecord || reported) return;
    const form = new FormData(event.currentTarget);
    const read = (key: typeof seedFields[number][0]) => String(form.get(key) ?? '').trim() || undefined;
    const eid = read('eid');
    const iccid = read('iccid');
    if (!eid && !iccid) {
      setIssue('required');
      return;
    }
    setIssue(undefined);
    setBusy(true);
    try {
      const outcome = await seedDeviceESIM({
        deviceToken: token, eid, iccid, activeProfile: read('activeProfile'),
        connectivityProvider: read('connectivityProvider'),
      });
      if (outcome === 'recorded') {
        setOpen(false);
        toast(t('recorded'));
      } else {
        setIssue(outcome === 'skipped' ? 'skipped' : 'unavailable');
      }
      if (outcome !== 'unavailable') onRefresh();
    } catch (err) {
      const code = err instanceof GraphQLRequestError ? err.errors?.[0]?.extensions?.code : undefined;
      setIssue(code === 'CONFLICT' ? 'conflict' : code === 'INVALID_VALUE' ? 'invalid' : 'failed');
    } finally {
      setBusy(false);
    }
  };

  const facts = inventory ? [
    { label: t('connectivityProvider'), value: inventory.connectivityProvider },
    { label: t('activeProfile'), value: inventory.activeProfile },
    { label: t('eid'), value: displayIdentifier(inventory.eid, canReadIdentifiers), mono: true },
    { label: t('iccid'), value: displayIdentifier(inventory.iccid, canReadIdentifiers), mono: true },
    { label: t('source'), value: reported ? t('deviceReport') : t('operatorSeed') },
    { label: t('observedAt'), value: <time dateTime={inventory.observedAt}>{formatDateTime(inventory.observedAt)}</time> },
  ] : [];
  const showDialog = canRecord && (!reported || open);
  return (
    <SectionPanel
      className="border-0 p-0 max-sm:p-0"
      action={showDialog && (
        <Dialog open={open} onOpenChange={changeOpen}>
          <DialogTrigger asChild><Button variant="outline">{t('record')}</Button></DialogTrigger>
          <DialogContent dismissible={!busy} onCloseAutoFocus={(event) => {
            if (reported) {
              event.preventDefault();
              factsRef.current?.focus();
            }
          }}>
            <DialogTitle className="pr-6 text-lg font-semibold">{t('record')}</DialogTitle>
            <DialogDescription className="text-sm text-muted-foreground">{t('recordHelp')}</DialogDescription>
            <form className="grid gap-4" onSubmit={record} autoComplete="off">
              {seedFields.map(([field, label]) => (
                <label key={field} className="grid gap-1.5 text-sm font-medium">
                  {t(label)}
                  <Input name={field} spellCheck={false} autoComplete="off"
                    inputMode={field === 'eid' ? 'numeric' : undefined} disabled={busy || reported} />
                </label>
              ))}
              {(reported || issue) && <p role="alert" className="text-sm text-destructive">
                {reported ? t('reportWon') : issue && t(issue)}
              </p>}
              <div className="flex flex-wrap justify-end gap-2">
                <Button type="button" variant="outline" disabled={busy} onClick={() => changeOpen(false)}>
                  {t('common:cancel')}
                </Button>
                <Button type="submit" disabled={busy || reported}>{t('record')}</Button>
              </div>
            </form>
          </DialogContent>
        </Dialog>
      )}
    >
      {inventory ? (
        <dl ref={factsRef} tabIndex={-1} className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-3">
          {facts.map(({ label, value, mono }) => (
            <div key={label} className="min-w-0">
              <dt className="text-sm text-muted-foreground">{label}</dt>
              <dd className={mono ? 'break-all font-mono text-sm' : 'break-words text-sm'}>{value ?? '—'}</dd>
            </div>
          ))}
        </dl>
      ) : <p className="text-sm text-muted-foreground">{t('empty')}</p>}
      {canRecord && reported && <p className="mt-4 text-sm text-muted-foreground">{t('reportTakesPriority')}</p>}
    </SectionPanel>
  );
}
