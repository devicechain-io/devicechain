// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/devices';
import { TextTooltip } from '@/components/ui/tooltip';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { ArrowRight, Send } from 'lucide-react';
import { isCancellableCommandStatus, isTerminalCommandStatus, type CommandParameter } from '@devicechain/dashboards';
import {
  parseParameterSchema,
  defaultValues,
  validateParams,
  buildPayload,
  isScalar,
} from '@devicechain/widgets';
import { Button } from '@/components/ui/button';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { Badge } from '@/components/ui/badge';
import { Input } from '@/components/ui/input';
import { Combobox } from '@/components/ui/combobox';
import { HintText } from '@/components/ui/hint-text';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { CommandParameterForm } from './CommandParameterForm';
import { HeldWhileDisabledNotice } from './HeldWhileDisabledNotice';
import { CommandReissueDetails } from './CommandReissueDetails';
import { EMPTY_SPARKPLUG_WRITE, SparkplugWriteForm, type SparkplugWriteValues } from './SparkplugWriteForm';
import { SparkplugOutcomeNote } from './SparkplugOutcomeNote';
import { SPARKPLUG_WRITE_KEY, buildSparkplugWritePayload, type SparkplugWriteErrors } from './sparkplugCommands';
import { LoadingState } from '@/components/ui/loading-state';
import { ErrorState } from '@/components/ui/error-state';
import { EmptyState } from '@/components/ui/empty-state';
import {
  DataTable,
  DataTableBody,
  DataTableCell,
  DataTableHead,
  DataTableHeaderCell,
  DataTableRow,
} from '@/components/ui/data-table';
import { useToast } from '@/components/ui/toast';
import { Textarea } from '@/components/ui/textarea';
import { formatTime } from '@/lib/utils';
import { commandStatusVariant } from '@/lib/command-status';
import { commandStatusLabel } from '@/lib/enumLabel';
import { CommandWaitingNote } from '@/components/CommandWaitingNote';
import { useQuery } from '@/lib/hooks/use-query';
import { errMessage, useReload } from '@/routes/common';
import {
  listCommands,
  getCommandByToken,
  getCommandById,
  createCommand,
  cancelCommand,
  type Command,
} from '@/lib/api/command-delivery';
import { getDeviceCommandVocabulary, type PublishedCommand } from '@/lib/api/device-management';

const pageSize = 25;

// How often the history re-reads while at least one command is still in flight. There is no
// command-status subscription on the platform, so this is the console's usual live-data
// shape for a record that changes server-side (see RolloutDetailPage): poll while something
// is outstanding, stop once everything has settled.
export const COMMAND_POLL_MS = 3000;

// How long a linked command's row stays highlighted after the page scrolls to it.
export const COMMAND_HIGHLIGHT_MS = 2500;

// The command a URL fragment names: `#command-<token>`, the token percent-encoded as the approvals
// inbox writes it. Anything else, or a fragment that does not decode, names none.
export function commandAnchor(hash: string, prefix = '#command-'): string | undefined {
  if (!hash.startsWith(prefix) || hash.length === prefix.length) return undefined;
  try {
    return decodeURIComponent(hash.slice(prefix.length));
  } catch {
    return undefined;
  }
}

// Four states are still in flight — QUEUED / HELD / SENT / PARKED — but only THREE of
// them can still be cancelled. SENT is the exception: the command is already at the
// device, so calling it off would only make the platform discard the answer the device is
// about to give, and the service will not do it. The Cancel column is therefore gated on
// isCancellableCommandStatus, never on !isTerminalCommandStatus.
//
// 🔴 Neither set is redeclared here. A local copy is what went stale before: when
// cancellation started writing CANCELLED instead of EXPIRED, this file's copy still
// called a cancelled command in-flight, so the panel kept offering Cancel on it — and
// because the service ANSWERS AN UNCANCELLABLE CANCEL WITH SUCCESS (the row, unchanged),
// the click reported "cancelled" for a command nobody had cancelled. One definition, in
// @devicechain/dashboards — and see cancel() below, which reads the status that came back
// rather than trusting that the call resolved.

// The status→Badge mapping is NOT declared here either, for the same reason. A batch's
// per-device rows show the identical column, and two hand-written switches are how the
// two tables would come to paint FAILED differently. See lib/command-status.ts.

// DeviceCommandsPanel lets an operator issue a command to a device and shows the
// per-device command history with live lifecycle status — this is also the
// device's command-execution audit trail. It loads independently of the rest of
// the page: if the tenant's role lacks command:read the query errors and this
// panel shows an ErrorState rather than breaking the page.
// `canIssue` is command:write (a customer user holding it may send to their devices);
// `canCancel` is the same authority without a scope, because cancelling is refused to a
// member limited to part of the tenant.
//
// `anchorToken` is the command a link named (`#command-<token>` on the device page). The panel
// scrolls to its row and highlights it once the history has loaded; a command that is not on the
// loaded page is read by token and shown above the history, and one that is gone is said so.
export function DeviceCommandsPanel({
  deviceToken,
  deviceName = deviceToken,
  canRead = true,
  canIssue,
  canCancel,
  anchorToken,
  anchorId,
  onSelectCommand,
}: {
  deviceToken: string;
  deviceName?: string;
  canRead?: boolean;
  canIssue: boolean;
  canCancel: boolean;
  anchorToken?: string;
  anchorId?: string;
  onSelectCommand?: (token: string) => void;
}) {
  // A number box holding text that is not a number would be left out of the command, so the
  // button waits until it is fixed.
  const numbers = useNumberValidity();
  const { t } = useTranslation('devices');
  const { toast } = useToast();
  const [name, setName] = useState('');
  const [payload, setPayload] = useState('');
  const [selectedKey, setSelectedKey] = useState('');
  const [paramValues, setParamValues] = useState<Record<string, string>>({});
  const [paramErrors, setParamErrors] = useState<Record<string, string>>({});
  // `sparkplug.write` is the one command whose form is not generated from a parameter
  // schema: the metric and its datatype belong to the node's birth, so the console offers
  // two free-text fields and the adapter checks them. See sparkplugCommands.ts.
  const [sparkplugWrite, setSparkplugWrite] = useState<SparkplugWriteValues>(EMPTY_SPARKPLUG_WRITE);
  const [sparkplugErrors, setSparkplugErrors] = useState<SparkplugWriteErrors>({});
  const [submitting, setSubmitting] = useState(false);
  const inFlight = useRef(false);
  const [version, reload] = useReload();

  // Bumped by the poll below. A separate counter from `version` on purpose: `version` also
  // keys the held-while-disabled notice, which must not re-read every few seconds.
  const [pollTick, setPollTick] = useState(0);

  const { data, loading, error, refetch } = useQuery(
    () => canRead ? listCommands({ deviceToken, pageNumber: 1, pageSize }) : Promise.resolve(null),
    [deviceToken, canRead, version, pollTick],
  );

  // 🔴 `data` is STICKY (see useQuery): it is the previous answer while a re-read is in
  // flight or has failed. That is what lets a poll repaint rows in place instead of
  // flashing a spinner every few seconds, but it may also be ANOTHER device's history while
  // this device's loads. Rows carry their device, so only this device's rows are shown.
  const history = canRead && data && data.results.every((c) => c.deviceToken === deviceToken) ? data : null;
  const commands = history?.results ?? [];

  // Re-read while something can still change, or while the last read FAILED over a history
  // we are showing. The second arm is not decoration: `data` is sticky, so after a command
  // is issued and its refresh fails, the stale history (possibly all-terminal, possibly
  // empty) looks settled and would never poll again, hiding the new command indefinitely.
  // An unrecognised status reads as in flight (isTerminalCommandStatus), so it keeps polling.
  //
  // The next read is scheduled when the previous one has FINISHED, not on a fixed interval:
  // useQuery discards the answer of a read whose deps changed, so a ticker that fires faster
  // than the reads complete would cancel every one of them and the table would never update.
  const refreshing = history != null && (commands.some((c) => !isTerminalCommandStatus(c.status)) || error != null);
  useEffect(() => {
    if (!refreshing || loading) return;
    const id = setTimeout(() => setPollTick((n) => n + 1), COMMAND_POLL_MS);
    return () => clearTimeout(id);
  }, [refreshing, loading, pollTick]);

  // A link to one command (the approvals inbox builds `#command-<token>`). The scroll waits for
  // the history to have LOADED, because the hash is read before the rows exist, and happens once
  // per linked token: a poll that repaints the rows must not pull the page back to it.
  //
  // A command that is not among the loaded rows is read on its own rather than by paging the
  // history, so an old command costs one request however many pages sit in front of it. It is
  // shown above the history and is not polled; a command that is not this device's, or that no
  // longer exists, is reported rather than quietly ignored.
  const [linked, setLinked] = useState<
    { key: string; state: 'loading' | 'gone' | 'failed' } | { key: string; state: 'found'; command: Command } | null
  >(null);
  const [highlighted, setHighlighted] = useState<string | null>(null);
  const handledAnchor = useRef<string | null>(null);
  const anchor = anchorId ?? anchorToken;
  const key = anchor && JSON.stringify([deviceToken, anchorId != null, anchor]);
  const selectedCommand = anchor ? commands.find((c) => anchorId != null ? c.id === anchorId : c.token === anchorToken) : undefined;
  const selectedToken = selectedCommand?.token;
  useEffect(() => {
    if (!key || !anchor || !history) {
      handledAnchor.current = null;
      return;
    }
    if (handledAnchor.current === key && (selectedToken || linked?.key === key)) return;
    handledAnchor.current = key;
    if (selectedToken) {
      setLinked(null);
      setHighlighted(selectedToken);
      return;
    }
    setLinked({ key, state: 'loading' });
    // An answer that arrives after the link moved on is ignored.
    const current = () => handledAnchor.current === key;
    const lookup = anchorId != null ? getCommandById : getCommandByToken;
    lookup(anchor).then(
      (command) => {
        if (!current()) return;
        if (command && command.deviceToken === deviceToken) {
          setLinked({ key, state: 'found', command });
          setHighlighted(command.token);
        } else {
          setLinked({ key, state: 'gone' });
        }
      },
      () => current() && setLinked({ key, state: 'failed' }),
    );
  }, [key, anchor, history != null, selectedToken, deviceToken, anchorId, linked?.key]);
  const shownLinked = !selectedCommand && linked?.key === key ? linked : null;

  // Scroll once the row is in the document, then let the highlight fade.
  useEffect(() => {
    if (!highlighted) return;
    document.getElementById(`command-${highlighted}`)?.scrollIntoView?.({ block: 'center' });
    const id = setTimeout(() => setHighlighted(null), COMMAND_HIGHLIGHT_MS);
    return () => clearTimeout(id);
  }, [highlighted]);

  // The device's PUBLISHED vocabulary — what the enqueue gate will actually accept.
  // Loaded separately from the history so a vocabulary failure degrades the form
  // rather than blanking the panel.
  const {
    current: vocabulary,
    loading: vocabularyLoading,
    error: vocabularyError,
  } = useQuery(() => getDeviceCommandVocabulary(deviceToken), [deviceToken]);

  // Constrained means the profile declares a vocabulary and the gate rejects anything
  // outside it, so the form offers a picker. Unconstrained means the gate accepts any
  // key (ADR-043 decision 4) and free text is correct.
  //
  // The form is not rendered until the read settles. Rendering free text first and
  // swapping in the picker on arrival would discard whatever the operator had already
  // typed, mid-keystroke. A failed read falls back to free text — the gate is
  // authoritative either way — but must not then CLAIM the device is unconstrained,
  // which is a fact we did not learn.
  const vocabularyKnown = !vocabularyLoading && !vocabularyError;
  const constrained = vocabulary?.constrained === true;
  const publishedCommands: PublishedCommand[] = vocabulary?.commands ?? [];
  const selected = publishedCommands.find((c) => c.commandKey === selectedKey);

  const params: CommandParameter[] = useMemo(
    () => parseParameterSchema(selected?.parameterSchema),
    [selected],
  );
  // A REQUIRED structured parameter can't be satisfied by the generated form, so such a
  // command falls back to a raw payload box rather than dead-ending the operator. The
  // threshold is `required` on purpose: it matches what validateParams blocks, so an
  // OPTIONAL structured parameter is simply omitted here exactly as the dashboard
  // command-button omits it. Two send paths that disagreed about which commands are
  // form-fillable would be the same divergence this slice exists to remove.
  const needsRawPayload = params.some((p) => !isScalar(p) && p.required);
  const isSparkplugWrite = constrained && selectedKey === SPARKPLUG_WRITE_KEY;

  // Seed the value map whenever the selected command changes, so declared defaults are
  // pre-filled and a previous command's values never leak into the next one's payload.
  useEffect(() => {
    setParamValues(defaultValues(params));
    setParamErrors({});
    setPayload('');
  }, [params]);

  // The same for the Sparkplug write form: another command's choice never carries a
  // half-typed metric into this one, nor this one's into the next.
  useEffect(() => {
    setSparkplugWrite(EMPTY_SPARKPLUG_WRITE);
    setSparkplugErrors({});
  }, [selectedKey]);

  const issue = async () => {
    if (numbers.unreadable) return;
    // Enter can arrive again before React renders the button's loading state.
    if (inFlight.current) return;
    // Unconstrained devices keep the free-text path; constrained ones send the key the
    // operator picked from the published vocabulary.
    const trimmed = constrained ? selectedKey : name.trim();
    if (!trimmed) {
      toast(constrained ? t('selectCommand') : t('commandNameRequired'), 'error');
      return;
    }

    let body: string | undefined;
    if (isSparkplugWrite) {
      const built = buildSparkplugWritePayload(sparkplugWrite.metric, sparkplugWrite.value, sparkplugWrite.mode);
      setSparkplugErrors(built.errors);
      if (built.payload === undefined) {
        toast(t('fixHighlightedParameters'), 'error');
        return;
      }
      body = built.payload;
    } else if (constrained && !needsRawPayload) {
      const errors = validateParams(params, paramValues);
      if (Object.keys(errors).length > 0) {
        setParamErrors(errors);
        toast(t('fixHighlightedParameters'), 'error');
        return;
      }
      setParamErrors({});
      body = buildPayload(params, paramValues);
    } else {
      body = payload.trim() || undefined;
    }

    inFlight.current = true;
    setSubmitting(true);
    try {
      const result = await createCommand({
        token: crypto.randomUUID(),
        deviceToken,
        name: trimmed,
        payload: body,
      });
      // 🔴 A REJECTION IS NOT A FAILURE, and the operator must be able to tell them
      // apart. The server refused THIS command and said why in terms that name only
      // the device, the command and the offending parameter — so the reason is shown
      // verbatim, and the form keeps what was typed so it can be corrected and
      // resent. A thrown error (the catch below) means the platform could not answer
      // at all: it says nothing about the command, so it gets the generic transport
      // message instead. Collapsing the two is what made "your payload is missing a
      // required parameter" read like an outage.
      if (result.rejection) {
        toast(t('commandRejected', { name: trimmed, reason: result.rejection.reason }), 'error');
        return;
      }
      // Neither arm populated is a server contract violation, not a success: fall into
      // the generic failure path rather than reporting a command that may not exist.
      if (!result.command) throw new Error('createCommand returned neither a command nor a rejection');
      toast(t('commandIssued', { name: trimmed }));
      setName('');
      setPayload('');
      setSelectedKey('');
      setParamValues({});
      setSparkplugWrite(EMPTY_SPARKPLUG_WRITE);
      reload();
    } catch {
      // 🔴 ONE FIXED MESSAGE, not errMessage(err) — and this is the ONE mutation in the
      // console where that is right. Everywhere else (including cancel, below) the
      // server's GraphQL error text IS the answer, because a refusal has nowhere else to
      // travel. createCommand now has a rejection channel, so anything still arriving as
      // a thrown error is a failure to DECIDE — a database error, the enqueue gate
      // unreachable — whose text describes in-cluster machinery and asserts nothing about
      // the command. Showing it here can only mislead: it reads as a verdict on what the
      // operator typed.
      toast(t('commandIssueFailed'), 'error');
    } finally {
      inFlight.current = false;
      setSubmitting(false);
    }
  };

  // 🔴 A RESOLVED CANCEL IS NOT A CANCELLED COMMAND. The service gates cancellation on a
  // positive list of states and, for anything outside it, SUCCEEDS AND RETURNS THE ROW
  // UNCHANGED — there is no refusal to catch. The button is only rendered on a cancellable
  // status, but the status this panel is looking at was read when the table last loaded:
  // between that read and the click the command can have been dispatched, answered, or
  // expired, and the mutation still resolves. Reporting success off `await` alone therefore
  // tells the operator their command was called off while it is on its way to the device —
  // the one lie this panel must not tell. So: report the status that CAME BACK.
  const cancel = async (command: Command) => {
    try {
      const cancelled = await cancelCommand(command.token);
      if (cancelled.status === 'CANCELLED') {
        toast(t('commandCancelled', { name: command.name }));
      } else {
        // Not an outage and not a refusal — the command simply moved on first. The status
        // it moved to is the useful part, so it is named, raw and uppercase exactly as the
        // history badge shows it. 'error' matches commandRejected above: a decided verdict
        // that the operator's action did NOT take effect, styled so it cannot be mistaken
        // for the success toast one line up.
        toast(
          t('commandNotCancelled', { name: command.name, status: commandStatusLabel(t, cancelled.status) }),
          'error',
        );
      }
      // Reloaded either way: whichever branch ran, the row on screen is now stale.
      reload();
    } catch (err) {
      toast(errMessage(err), 'error');
    }
  };

  // One history row. `pinned` is the linked command shown above the history: read once, not polled,
  // so it never offers Cancel on a status that may since have moved.
  const renderCommandRow = (command: Command, pinned = false) => (
    <DataTableRow
      key={pinned ? `linked-${command.id}` : command.id}
      id={`command-${command.token}`}
      className={highlighted === command.token ? 'bg-primary/10 ring-1 ring-primary/40' : undefined}
    >
          <DataTableCell className="whitespace-nowrap text-muted-foreground" data-shot-mask>
            {formatTime(command.queuedTime)}
          </DataTableCell>
          <DataTableCell className="font-medium text-foreground">
            {onSelectCommand ? (
              <Button variant="link" size="inline" className="whitespace-normal text-left text-foreground max-sm:min-h-0 max-sm:min-w-0"
                onClick={() => onSelectCommand(command.token)}>
                {command.name}
              </Button>
            ) : command.name}
            {/* 🔴 THE LINK IS GATED ON `batchToken` BEING NON-NULL, and on nothing
                else. That field is the service's own record of which fleet write
                minted this command; a command issued one at a time has it null.
                Nothing else on the row can stand in for it — a batch sends the same
                command key, to the same device, with the same payload shape a
                one-off would have — so sniffing the name or the token would both
                miss real batches and invent ones that never existed.

                Worth the row it takes because the batch answers what this table
                structurally cannot: this device got the command, and the devices
                that were REFUSED have no row here or on any other device page. Only
                the batch knows they were targeted at all. */}
            {command.batchToken && (
              <TextTooltip text={t('commandFromBatchHint')} showOnTouch>
                <Link
                  to={`/command-batches/${encodeURIComponent(command.batchToken)}`}
                  className="mt-0.5 flex w-fit items-center gap-1 text-xs font-normal text-primary hover:underline"
                >
                  {t('commandFromBatch')} <ArrowRight size={12} />
                </Link>
              </TextTooltip>
            )}
          </DataTableCell>
          <DataTableCell>
            <Badge variant={commandStatusVariant(command.status)}>{commandStatusLabel(t, command.status)}</Badge>
            <CommandWaitingNote command={command} />
            <SparkplugOutcomeNote command={command} />
          </DataTableCell>
          <DataTableCell className="max-w-xs truncate text-muted-foreground">
            {command.error || command.responsePayload || '—'}
          </DataTableCell>
          <DataTableCell className="text-right">
            {!pinned && canCancel && isCancellableCommandStatus(command.status) && (
              <Button variant="outline" size="sm" onClick={() => cancel(command)}>
                {t('cancel')}
              </Button>
            )}
            {(pinned || command === selectedCommand) && (
              <CommandReissueDetails command={command} deviceName={deviceName} canIssue={canIssue} onOpenNew={reload} />
            )}
          </DataTableCell>
    </DataTableRow>
  );

  return (
    <div className="space-y-6">
      {/* Commands queued for a DISABLED device are held, not sent and not cancelled. */}
      <HeldWhileDisabledNotice deviceToken={deviceToken} reloadKey={version} onCancelled={reload} />

      {/* Issue form. A command:write failure surfaces as a toast on submit. */}
      {canIssue && <div className="space-y-3">
        {vocabularyLoading ? (
          <HintText>{t('loadingDeviceCommands')}</HintText>
        ) : constrained ? (
          <>
            <FormField
              label={t('commandLabel')}
              description={t('commandHint')}
            >
              <div data-shot="command-picker">
              <Combobox
                options={publishedCommands.map((c) => ({
                  value: c.commandKey,
                  label: c.name ? `${c.name} (${c.commandKey})` : c.commandKey,
                  description: c.description ?? undefined,
                }))}
                value={selectedKey}
                onChange={setSelectedKey}
                placeholder={t('selectCommand')}
              />
              </div>
            </FormField>
            {isSparkplugWrite ? (
              <SparkplugWriteForm
                values={sparkplugWrite}
                errors={sparkplugErrors}
                disabled={submitting}
                onChange={setSparkplugWrite}
              />
            ) : selected && needsRawPayload ? (
              <FormField
                label={t('payloadLabel')}
                description={t('payloadStructuredHint')}
              >
                <Textarea code
                  className="min-h-[4rem] py-1.5"
                  rows={3}
                  value={payload}
                  placeholder={t('payloadStructuredPlaceholder')}
                  onChange={(e) => setPayload(e.target.value)}
                />
              </FormField>
            ) : (
              <NumberValidityScope validity={numbers}>
                <CommandParameterForm
                  params={params}
                  values={paramValues}
                  errors={paramErrors}
                  disabled={submitting}
                  onChange={(paramName, value) =>
                    setParamValues((prev) => ({ ...prev, [paramName]: value }))
                  }
                />
              </NumberValidityScope>
            )}
          </>
        ) : (
          <>
            <FormRow>
              <FormField
                label={t('commandNameLabel')}
                description={t('commandNameHint')}
              >
                <Input
                  value={name}
                  placeholder={t('commandNamePlaceholder')}
                  onChange={(e) => setName(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter' && !e.repeat) {
                      e.preventDefault();
                      void issue();
                    }
                  }}
                />
              </FormField>
              <FormField
                label={t('payloadLabel')}
                description={t('payloadFreeformHint')}
              >
                <Textarea
                  className="min-h-[2.25rem] py-1.5 font-sans"
                  rows={1}
                  value={payload}
                  placeholder={t('payloadFreeformPlaceholder')}
                  onChange={(e) => setPayload(e.target.value)}
                />
              </FormField>
            </FormRow>
            {vocabularyKnown ? (
              <HintText>{t('noCommandsDeclaredHint')}</HintText>
            ) : (
              <HintText>{t('vocabularyUnavailableHint')}</HintText>
            )}
          </>
        )}
        <Button
          onClick={issue}
          loading={submitting}
          disabled={submitting || vocabularyLoading || (constrained && !selectedKey) || numbers.unreadable}
          disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null}
        >
          <Send size={14} /> {t('issueCommand')}
        </Button>
      </div>}

      {shownLinked && shownLinked.state !== 'found' && (
        <p role="status" className="text-sm text-muted-foreground">
          {t(
            shownLinked.state === 'loading'
              ? 'linkedCommandLoading'
              : shownLinked.state === 'gone'
                ? 'linkedCommandGone'
                : 'linkedCommandFailed',
            { token: anchor },
          )}
        </p>
      )}
      {shownLinked?.state === 'found' && (
        <p role="status" className="text-sm text-muted-foreground">
          {t('linkedCommandOlder', { token: shownLinked.command.token })}
        </p>
      )}

      {/* History / audit trail. */}
      {canRead && (loading && !history ? (
        <LoadingState description={t('loadingCommands')} />
      ) : error && !history ? (
        <ErrorState description={error} onRetry={refetch} />
      ) : commands.length === 0 && shownLinked?.state !== 'found' ? (
        <EmptyState description={t('noCommandsIssued')} />
      ) : (
        <DataTable>
          <DataTableHead>
            <DataTableHeaderCell>{t('queuedColumn')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('common:colName')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('common:colStatus')}</DataTableHeaderCell>
            <DataTableHeaderCell>{t('resultColumn')}</DataTableHeaderCell>
            <DataTableHeaderCell>&nbsp;</DataTableHeaderCell>
          </DataTableHead>
          <DataTableBody>
            {shownLinked?.state === 'found' && renderCommandRow(shownLinked.command, true)}
            {commands.map((command) => renderCommandRow(command))}
          </DataTableBody>
        </DataTable>
      ))}
    </div>
  );
}
