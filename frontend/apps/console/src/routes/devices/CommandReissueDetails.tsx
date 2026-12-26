// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/devices';
import { useId, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { isTerminalCommandStatus } from '@devicechain/dashboards';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Dialog, DialogClose, DialogContent, DialogDescription, DialogTitle, DialogTrigger } from '@/components/ui/dialog';
import { ErrorBanner } from '@/components/ui/error-banner';
import { useToast } from '@/components/ui/toast';
import { getCommandReissueDetails, reissueCommand, type Command } from '@/lib/api/command-delivery';
import { useQuery } from '@/lib/hooks/use-query';
import { classOf } from '@/routes/command-batches/retrySelection';

interface Props {
  command: Command;
  deviceName: string;
  canIssue: boolean;
  onOpenNew: () => void;
}

export function CommandReissueDetails({ command, deviceName, canIssue, onOpenNew }: Props) {
  const { t } = useTranslation('devices');
  const finished = isTerminalCommandStatus(command.status);
  const { current: details } = useQuery(
    () => getCommandReissueDetails(command.id, canIssue && finished),
    [command.id, canIssue, finished],
  );
  const path = `/devices/${encodeURIComponent(command.deviceToken)}?tab=commands`;
  return (
    <>
      {details?.reissuedFromId && (
        <Link className="block text-xs text-primary hover:underline"
          to={`${path}#commandId-${encodeURIComponent(details.reissuedFromId)}`}>
          {t('reissuedFromCommand')}
        </Link>
      )}
      {canIssue && finished && details?.canReissue === true && (
        <ReissueDialog command={command} deviceName={deviceName} path={path} onOpenNew={onOpenNew} />
      )}
    </>
  );
}

function ReissueDialog({ command, deviceName, path, onOpenNew }: Omit<Props, 'canIssue'> & { path: string }) {
  const { t } = useTranslation('devices');
  const { toast } = useToast();
  const acknowledgeId = useId();
  const [token, setToken] = useState<string | null>(null);
  const [acknowledged, setAcknowledged] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [createdToken, setCreatedToken] = useState<string | null>(null);
  const inFlight = useRef(false);
  // A finished legacy command with no stored outcome also requires acknowledgement.
  const unknown = command.outcome == null || classOf(command) === 'UNKNOWN';
  const needsAcknowledgement = unknown && !acknowledged;

  const submit = async () => {
    if (!token || inFlight.current || needsAcknowledgement) return;
    inFlight.current = true;
    setBusy(true);
    setError(null);
    try {
      const result = await reissueCommand(command.id, token, unknown && acknowledged ? true : undefined);
      if (result?.rejection) {
        setError(result.rejection.reason);
      } else if (result?.command) {
        setCreatedToken(result.command.token);
        toast(t('reissueCreated'));
      } else {
        setError(t('reissueUnconfirmed'));
      }
    } catch {
      setError(t('reissueUnconfirmed'));
    } finally {
      inFlight.current = false;
      setBusy(false);
    }
  };

  return (
    <Dialog open={token != null} onOpenChange={(open) => {
      if (inFlight.current) return;
      if (open) {
        setAcknowledged(false);
        setError(null);
        setCreatedToken(null);
      }
      setToken(open ? crypto.randomUUID() : null);
    }}>
      <DialogTrigger asChild>
        <Button variant="outline" size="sm">{t('reissueAction')}</Button>
      </DialogTrigger>
      <DialogContent dismissible={!busy} className="text-left">
        <DialogTitle className="font-semibold">{t('reissueAction')}</DialogTitle>
        <DialogDescription className="break-words text-sm text-muted-foreground">
          {t('reissueConfirm', { command: command.name, device: deviceName })}
        </DialogDescription>
        {error && <ErrorBanner message={error} />}
        {unknown && !createdToken && (
          <label htmlFor={acknowledgeId} className="flex items-start gap-2 text-sm">
            <Checkbox id={acknowledgeId} className="mt-0.5" checked={acknowledged}
              disabled={busy} onCheckedChange={(checked) => setAcknowledged(checked === true)} />
            {t('reissueAcknowledge')}
          </label>
        )}
        <div className="flex flex-wrap justify-end gap-2">
          {createdToken ? (
            <Button asChild>
              <Link onClick={onOpenNew} to={`${path}#command-${encodeURIComponent(createdToken)}`}>{t('reissueOpenNew')}</Link>
            </Button>
          ) : (
            <>
              <DialogClose asChild>
                <Button variant="outline" disabled={busy}>{t('common:cancel')}</Button>
              </DialogClose>
              <Button onClick={submit} loading={busy} disabled={needsAcknowledgement}>
                {t('reissueConfirmAction')}
              </Button>
            </>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
