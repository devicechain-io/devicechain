// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/assistant';
import type { ReactNode } from 'react';
import { CircleHelp, Cpu, UserRound } from 'lucide-react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Disclosure } from '@/components/ui/disclosure';
import type {
  AssistantAlarms, AssistantAnswer, AssistantDevice, AssistantPart, AssistantRules, AssistantStatusPart, AssistantText,
} from '@/lib/api/assistant';
import { formatDateTime, formatNumber } from '@/lib/format';
import { presenceKind } from '@/lib/presence';
import { AlarmSeverityBadge, AlarmStatusBadge } from '@/routes/alarms/badges';
import { Revealed } from '@/routes/approvals/UntrustedText';
import { AckOffer } from './AckProposals';

// Three things look different on purpose: UNKNOWN (it could not be read) is a dashed box with a
// question mark, ABSENT (no such record for this person) and EMPTY (read, and there is none) are
// sentences of their own. Everything a device or a person wrote is plain text with a mark of who
// wrote it, and only an identifier that passes the platform's own rule becomes part of an address.

/** The platform's rule for an identifier (core.ValidateToken). Anything else is shown, never linked. */
const TOKEN = /^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$/;

const LISTS = { device: '/devices', profile: '/device-profiles' };

function RecordLink({ list, token }: { list: string; token: string }) {
  if (!TOKEN.test(token)) return <span className="font-mono text-xs wrap-anywhere">{token}</span>;
  return <Link className="font-mono text-xs text-primary underline-offset-4 wrap-anywhere hover:underline" to={`${list}/${token}`}>{token}</Link>;
}

const SOURCES = { DEVICE: { icon: Cpu, label: 'sourceDevice' }, OPERATOR: { icon: UserRound, label: 'sourceOperator' } };

// Stands in a div, never in a paragraph: the mark of invisible characters is a box.
function Foreign({ text, pre }: { text: AssistantText; pre?: boolean }) {
  const { t } = useTranslation('assistant');
  const { icon: Icon, label } = SOURCES[text.source] ?? SOURCES.DEVICE;
  return (
    <>
      <Revealed value={text.value} pre={pre} className="wrap-anywhere" />
      <Icon role="img" aria-label={t(label)} className="ms-1 inline size-3 shrink-0 text-muted-foreground" />
    </>
  );
}

function Unknown() {
  const { t } = useTranslation('assistant');
  return (
    <p data-part="unknown" className="flex items-start gap-2 rounded-md border border-dashed border-warning bg-warning/10 p-2 text-sm">
      <CircleHelp aria-hidden className="mt-0.5 size-4 shrink-0 text-warning" />
      <span><strong className="font-medium">{t('unknown')}</strong> {t('unknownWhy')}</span>
    </p>
  );
}

const Empty = ({ children }: { children: ReactNode }) => <p data-part="empty" className="text-sm text-muted-foreground">{children}</p>;

/** Rows with how many there are, or that there are none, or that nobody knows. */
function List<T>({ of, none, children }: { of: { rows: T[]; total: number } | null; none: string; children: (row: T) => ReactNode }) {
  const { t } = useTranslation('assistant');
  if (!of) return <Unknown />;
  if (of.total === 0) return <Empty>{none}</Empty>;
  return (
    <>
      <ul className="divide-y divide-border rounded-md border border-border">
        {of.rows.map((row, i) => <li key={i} className="space-y-1 px-3 py-2 text-sm">{children(row)}</li>)}
      </ul>
      {of.total > of.rows.length && <p className="text-xs text-muted-foreground">{t('showing', { shown: formatNumber(of.rows.length), total: formatNumber(of.total) })}</p>}
    </>
  );
}

function Device({ device }: { device: AssistantDevice }) {
  const { t } = useTranslation('assistant');
  return (
    <>
      <div className="flex flex-wrap items-baseline gap-x-2">
        {device.name && <span className="font-medium"><Foreign text={device.name} /></span>}
        <RecordLink list={LISTS.device} token={device.token} />
      </div>
      {device.description && <div><Foreign text={device.description} /></div>}
      <div className="text-xs text-muted-foreground">
        {device.deviceType && <span className="me-3">{t('deviceType')} <span className="font-mono">{device.deviceType}</span></span>}
        {device.externalId && <span>{t('externalId')} <Foreign text={device.externalId} /></span>}
      </div>
    </>
  );
}

function Section({ title, children }: { title: string; children: ReactNode }) {
  return <section className="space-y-1"><h4 className="text-xs font-semibold text-muted-foreground">{title}</h4>{children}</section>;
}

const PRESENCE = { online: 'stateOnline', quiet: 'stateQuiet', disconnected: 'stateDisconnected', unknown: 'stateNever' } as const;

function Status({ status }: { status: AssistantStatusPart }) {
  const { t } = useTranslation('assistant');
  const { state } = status;
  return (
    <div className="space-y-3">
      <div className="space-y-1 text-sm"><Device device={status.device} /></div>
      <Section title={t('connection')}>
        {!status.stateKnown ? <Unknown /> : (
          <p className="text-sm">
            {t(PRESENCE[presenceKind(state)])}
            {state?.lastActivityTime && <span className="text-muted-foreground"> {t('lastActivity', { time: formatDateTime(state.lastActivityTime) })}</span>}
          </p>
        )}
      </Section>
      <Section title={t('readings')}>
        <List of={status.readings} none={t('noReadings')}>
          {(reading) => (
            <div className="flex flex-wrap items-baseline justify-between gap-x-3">
              <span>{reading.name && <Foreign text={reading.name} />}</span>
              <span className="font-medium">
                {reading.textValue ? <Foreign text={reading.textValue} /> : reading.value === null ? t('noValue') : formatNumber(reading.value)}
                {reading.unit && <> <Foreign text={reading.unit} /></>}
              </span>
              <span className="basis-full text-xs text-muted-foreground">{formatDateTime(reading.occurredTime)}</span>
            </div>
          )}
        </List>
      </Section>
      <Section title={t('activeAlarms')}><Alarms alarms={status.alarms} /></Section>
    </div>
  );
}

function Alarms({ alarms, devices }: { alarms: AssistantAlarms | null; devices?: boolean }) {
  const { t } = useTranslation('assistant');
  return (
    <>
      <List of={alarms} none={t('noAlarms')}>
        {(alarm) => (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <AlarmSeverityBadge severity={alarm.severity} />
              <AlarmStatusBadge state={alarm.state} acknowledged={alarm.acknowledged} />
              {alarm.key && <span className="font-medium"><Foreign text={alarm.key} /></span>}
            </div>
            {/* What raised an alarm is usually a device but need not be, so it is not a link. */}
            {devices && alarm.device && <p className="font-mono text-xs wrap-anywhere">{alarm.device}</p>}
            {alarm.metric && <div><Foreign text={alarm.metric} />{alarm.lastValue !== null && <>: {formatNumber(alarm.lastValue)}</>}</div>}
            <p className="text-xs text-muted-foreground">{t('raised', { time: formatDateTime(alarm.raisedTime) })}</p>
            {!alarm.holdKnown ? <p className="text-xs">{t('holdUnknown')}</p>
              : alarm.heldUntil && <p className="text-xs">{t('heldUntil', { time: formatDateTime(alarm.heldUntil) })}</p>}
            <AckOffer alarm={alarm} />
          </>
        )}
      </List>
      {!!alarms?.total && <p className="text-xs text-muted-foreground">{t('notNotified')}</p>}
    </>
  );
}

function Rules({ rules }: { rules: AssistantRules | null }) {
  const { t } = useTranslation('assistant');
  return (
    <>
      <List of={rules} none={t('noRules')}>
        {(rule) => (
          <>
            <div className="flex flex-wrap items-center gap-2">
              <Badge variant="outline">{t('draft')}</Badge>
              {rule.name && <span className="font-medium"><Foreign text={rule.name} /></span>}
              <span className="font-mono text-xs wrap-anywhere">{rule.token}</span>
            </div>
            {rule.description && <div><Foreign text={rule.description} /></div>}
            <p className="text-xs">{t('profile')} <RecordLink list={LISTS.profile} token={rule.profile} /></p>
            <p className="text-xs">
              {t(rule.enabledInDraft ? 'ruleOnInDraft' : 'ruleOffInDraft')}{' '}
              {rule.publication === 'NEVER_PUBLISHED' ? t('neverPublished') : t('publishedMayDiffer', { version: rule.activeVersion ?? '?' })}
            </p>
            {rule.group && <p className="text-xs">{t('ruleGroup', { group: rule.group, version: rule.groupVersion ?? '?' })}</p>}
            {rule.updatedAt && <p className="text-xs text-muted-foreground">{t('ruleUpdated', { time: formatDateTime(rule.updatedAt) })}</p>}
            {rule.definition && (
              <Disclosure summary={t('definition')} contentClassName="mt-1 max-h-64 overflow-auto rounded-md bg-muted p-2 text-xs">
                <Foreign text={rule.definition} pre />
              </Disclosure>
            )}
          </>
        )}
      </List>
      {!!rules?.total && <p className="text-xs text-muted-foreground">{t('notRunning')}</p>}
    </>
  );
}

/** What was read, in the platform's words, with the arguments the model chose as plain text. */
function PartTitle({ part }: { part: AssistantPart }) {
  const { t } = useTranslation('assistant');
  const args = [
    ['argDevice', part.device], ['argName', part.nameContains], ['argType', part.deviceType], ['argRule', part.rule], ['argProfile', part.profile],
  ].filter((arg): arg is [string, string] => !!arg[1]);
  return (
    <h3 className="text-sm font-semibold">
      {t(`read_${part.read}`)}
      {args.map(([key, value]) => <span key={key} className="ms-2 font-normal text-muted-foreground wrap-anywhere">{t(key)} <Revealed value={value} /></span>)}
    </h3>
  );
}

function Part({ part }: { part: AssistantPart }) {
  const { t } = useTranslation('assistant');
  let body: ReactNode = <Unknown />;
  if (part.absent) body = <p data-part="absent" className="rounded-md border border-border bg-muted p-2 text-sm">{t('absent')}</p>;
  else if (part.known && part.status) body = <Status status={part.status} />;
  else if (part.known && part.devices) body = <List of={part.devices} none={t('noDevices')}>{(device) => <Device device={device} />}</List>;
  else if (part.known && part.alarms) body = <Alarms alarms={part.alarms} devices />;
  else if (part.known && part.rules) body = <Rules rules={part.rules} />;
  return <article className="space-y-2"><PartTitle part={part} />{body}</article>;
}

export function Answer({ answer, at }: { answer: AssistantAnswer; at: Date }) {
  const { t } = useTranslation('assistant');
  if (answer.outcome === 'CANNOT_ANSWER') return <p className="text-sm">{t('cannotAnswer')}</p>;
  if (answer.outcome !== 'ANSWERED' || answer.parts.length === 0) return <p className="text-sm">{t('notUnderstood')}</p>;
  return (
    <div className="space-y-4">
      {answer.parts.map((part, i) => <Part key={i} part={part} />)}
      <p className="flex flex-wrap gap-x-3 border-t border-border pt-2 text-xs text-muted-foreground">
        <span>{t('readAt', { time: formatDateTime(at) })}</span>
        {Object.values(SOURCES).map(({ icon: Icon, label }) => <span key={label}><Icon aria-hidden className="me-1 inline size-3" />{t(label)}</span>)}
      </p>
    </div>
  );
}
