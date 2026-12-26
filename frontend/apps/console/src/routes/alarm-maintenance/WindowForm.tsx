// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0
import '@/i18n/lazy/alarmMaintenance';
import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { Button } from '@/components/ui/button';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { IdField } from '@/components/ui/id-field';
import { Input } from '@/components/ui/input';
import { DateTimePicker } from '@/components/ui/date-time-field';
import { Textarea } from '@/components/ui/textarea';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { formatTime } from '@/lib/utils';
import { Notice } from '@/components/ui/notice';
import { Combobox } from '@/components/ui/combobox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { createWindow, updateWindow, type MaintenanceWindow, type AlarmSuppressionWindowUpdateRequest } from '@/lib/api/alarm-maintenance';
import type { AlarmSuppressionKind } from '@/gql/alarm-maintenance/graphql';
import { isCreateAddress } from '@/lib/create-address';
import { errMessage } from '@/routes/common';
import { SlotEditor } from '@/routes/maintenance-windows/SlotEditor';
import { newSlot, parseSlots, serializeSlots, slotProblems, slotsEqual, timeZoneChoices } from '@/routes/maintenance-windows/slots';
import { editable, partialUpdate, isBroad, validKeys, localTime, isoTime, TARGET_TYPES, HOUR, type Target } from './rules';
import { SeverityField } from './SeverityField';
import { AlarmKeysEditor } from './AlarmKeysEditor';
import { EntityPicker, type EntityKind } from '@/routes/dashboards/editor/EntityPicker';

const PICKER_KIND: Record<string, EntityKind> = {
  DEVICE: 'device', DEVICE_TYPE: 'deviceType', ENTITY_GROUP: 'group', AREA: 'area', ASSET: 'asset', CUSTOMER: 'customer',
};
const DATE_FIELDS = { validFrom: 'am-valid-from', validUntil: 'am-valid-until', start: 'am-start', end: 'am-end' };

export function WindowForm({ entity, onDone }: { entity?: MaintenanceWindow; onDone: (token: string) => void }) {
  // A number box holding text that is not a number reads as blank, so Save waits until it is fixed.
  const numbers = useNumberValidity();
  const { t } = useTranslation('alarmMaintenance');
  const { claims } = useAuth();
  // Without the registry there is no list to pick from, so the ID is typed.
  const canPick = hasAuthority(claims, 'device:read');
  const [token, setToken] = useState(entity?.token ?? '');
  const [name, setName] = useState(entity?.name ?? '');
  const [reason, setReason] = useState(entity?.reason ?? '');
  const [description, setDescription] = useState(entity?.description ?? '');
  const [targets, setTargets] = useState<Target[]>(entity?.targets.map(({ type, token }) => ({ type, token })) ?? [{ type: 'DEVICE', token: '' }]);
  const [keys, setKeys] = useState<string[]>(entity?.alarmKeys ?? []);
  const [bypass, setBypass] = useState(entity?.bypassSeverity ?? (entity ? '' : 'CRITICAL'));
  const [kind, setKind] = useState<AlarmSuppressionKind>(entity?.kind ?? 'ONE_SHOT');
  const [start, setStart] = useState(localTime(entity?.startTime ?? new Date().toISOString()));
  const [end, setEnd] = useState(localTime(entity?.endTime ?? new Date(Date.now() + HOUR).toISOString()));
  const [timezone, setTimezone] = useState(entity?.timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone ?? 'UTC');
  const [slots, setSlots] = useState(parseSlots(entity?.slots) ?? [newSlot()]);
  const [validFrom, setValidFrom] = useState(localTime(entity?.validFrom));
  const [validUntil, setValidUntil] = useState(localTime(entity?.validUntil));
  const [invalidDates, setInvalidDates] = useState<Record<string, boolean>>({});
  const [error, setError] = useState<string | null>(null);
  const [busy, setBusy] = useState(false);
  const [baseline, setBaseline] = useState(() => entity ? editable(entity) : null);
  const recurring = kind === 'RECURRING';
  const dateError = recurring
    ? invalidDates[DATE_FIELDS.validFrom] || invalidDates[DATE_FIELDS.validUntil]
    : invalidDates[DATE_FIELDS.start] || invalidDates[DATE_FIELDS.end];
  const unreadable = entity?.kind === 'RECURRING' && parseSlots(entity.slots) === null;
  const valid = !unreadable && !dateError && !!reason.trim() && targets.length >= 1 && targets.length <= 20 &&
    targets.every(target => target.type === 'TENANT' || target.token?.trim()) && validKeys(keys) &&
    (recurring ? !!timezone && slotProblems(slots).ok && (!validFrom || !validUntil || Date.parse(validUntil) > Date.parse(validFrom)) :
      Date.parse(end) > Date.parse(start) && Date.parse(end) - Date.parse(start) <= 31 * 24 * HOUR);
  const request: AlarmSuppressionWindowUpdateRequest = {
    name: name.trim() || null, reason: reason.trim(), description: description.trim() || null,
    targets: targets.map(({ type, token }) => type === 'TENANT' ? { type } : { type, token: token?.trim() }),
    alarmKeys: keys, bypassSeverity: bypass || null, kind,
    startTime: recurring ? null : isoTime(start), endTime: recurring ? null : isoTime(end),
    timezone: recurring ? timezone : null, slots: recurring && slotProblems(slots).ok ? serializeSlots(slots) : null,
    validFrom: recurring ? isoTime(validFrom) : null, validUntil: recurring ? isoTime(validUntil) : null,
  };
  // Preserve the original instant (including seconds) until the operator actually edits it.
  if (entity) {
    for (const [key, draft] of [['startTime', start], ['endTime', end], ['validFrom', validFrom], ['validUntil', validUntil]] as const) {
      if (localTime(entity[key]) === draft && request[key] !== null) request[key] = entity[key];
    }
  }
  if (recurring && entity?.slots && slotsEqual(parseSlots(entity.slots) ?? [], slots)) request.slots = entity.slots;
  const broad = isBroad({ ...request, targets, kind });
  const needsBroad = broad || !!entity && isBroad(entity);
  const allowed = hasAuthority(claims, 'alarm:write') && (!needsBroad || hasAuthority(claims, 'notification:write'));
  const changes = baseline ? partialUpdate(baseline, request) : request;
  const submit = async () => {
    if (numbers.unreadable) return;
    if (!allowed || !valid || busy) return;
    setBusy(true); setError(null);
    try {
      if (entity) { await updateWindow(entity.token, changes); setBaseline(request); onDone(entity.token); }
      else {
        const created = await createWindow({ ...request, token: token.trim(), reason: reason.trim(), targets: request.targets!, kind });
        onDone(created.token);
      }
    } catch (err) { setError(errMessage(err)); }
    finally { setBusy(false); }
  };
  const setTarget = (index: number, token: string) => setTargets(targets.map((row, i) => i === index ? { ...row, token } : row));
  const dateField = (id: string, label: string, value: string, onChange: (value: string) => void) => (
    <FormField key={id} label={label} htmlFor={id}>
      <DateTimePicker id={id} value={value} onChange={onChange}
        onInvalidChange={invalid => setInvalidDates(old => !!old[id] === invalid ? old : { ...old, [id]: invalid })} />
    </FormField>
  );
  return <NumberValidityScope validity={numbers}><div className="space-y-4">
    {error && <ErrorBanner message={error} />}
    {unreadable && <ErrorBanner message={t('unreadable')} />}
    {entity ? <div className="space-y-1 text-sm" data-testid="alarm-maintenance-openings"><h3 className="font-semibold">{t('openings')}</h3>
      {entity.openings.map(o => <p key={o.start}>{t('opening', { start: formatTime(o.start), end: formatTime(o.end) })}</p>)}
      {!entity.openings.length && <p>{t('noOpenings')}</p>}
    </div> : <p className="text-sm text-muted-foreground">{t('previewAfterSave')}</p>}
    <TextField id="am-name" label={t('name')} value={name} onChange={setName} />
    <IdField id="am-token" entityType="alarm-maintenance" value={token} onChange={setToken} seed={name} locked={!!entity} besideCreatePage />
    <TextField id="am-reason" label={t('reason')} value={reason} onChange={setReason} />
    <FormField label={t('description')} htmlFor="am-description"><Textarea id="am-description" value={description} onChange={e => setDescription(e.target.value)} /></FormField>
    <fieldset className="space-y-2"><legend className="text-sm font-medium">{t('targets')}</legend>
      {targets.map((target, index) => <div key={index} className="flex flex-wrap gap-2" data-testid="maintenance-target">
        <Combobox ariaLabel={t('targetType')} value={target.type} allowClear={false}
          options={TARGET_TYPES.map(type => ({ value: type, label: t(`target${type}`) }))}
          onChange={type => setTargets(targets.map((row, i) => i === index ? { type, token: type === 'TENANT' ? undefined : '' } : row))} />
        {target.type !== 'TENANT' && <div className="min-w-48 flex-1">{canPick
          ? <EntityPicker kind={PICKER_KIND[target.type]} ariaLabel={t('targetRecord')} value={target.token ?? ''} onChange={token => setTarget(index, token)} typedLabel={t('targetToken')} />
          : <Input aria-label={t('targetToken')} value={target.token ?? ''} onChange={e => setTarget(index, e.target.value)} />}</div>}
        <Button variant="ghost" onClick={() => setTargets(targets.filter((_, i) => i !== index))}>{t('removeTarget')}</Button>
      </div>)}
      <Button variant="outline" disabled={targets.length >= 20} onClick={() => setTargets([...targets, { type: 'DEVICE', token: '' }])}>{t('addTarget')}</Button>
    </fieldset>
    <AlarmKeysEditor keys={keys} onChange={setKeys} />
    <SeverityField value={bypass} onChange={setBypass} />
    <FormField label={t('kind')}><Combobox value={kind} allowClear={false} onChange={value => setKind(value as AlarmSuppressionKind)}
      options={[{ value: 'ONE_SHOT', label: t('oneShot') }, { value: 'RECURRING', label: t('recurring') }]} /></FormField>
    {recurring ? <>
      <FormField label={t('timezone')}><Combobox value={timezone} allowClear={false} onChange={setTimezone} options={timeZoneChoices(timezone).map(value => ({ value }))} /></FormField>
      <SlotEditor translate={t} slots={slots} onChange={setSlots} help={t('slotsHint')} />
      <FormRow>
        {dateField(DATE_FIELDS.validFrom, t('validFrom'), validFrom, setValidFrom)}
        {dateField(DATE_FIELDS.validUntil, t('validUntil'), validUntil, setValidUntil)}
      </FormRow>
    </> : <FormRow>
      {dateField(DATE_FIELDS.start, t('startTime'), start, setStart)}
      {dateField(DATE_FIELDS.end, t('endTime'), end, setEnd)}
    </FormRow>}
    {!allowed && <Notice tone="warning" role="status">{t(needsBroad ? 'missingBroad' : 'missingAuthority')}</Notice>}
    <div className="flex items-center gap-2"><Button loading={busy} disabled={!valid || !allowed || (!entity && (!token.trim() || isCreateAddress(token))) || (!!entity && Object.keys(changes).length === 0) || numbers.unreadable} disabledReason={numbers.unreadable ? t('common:numberFieldsUnreadable') : null} onClick={submit}>{t(entity ? 'save' : 'create')}</Button>
    {!entity && <Button variant="ghost" asChild><Link to="/alarm-maintenance">{t('common:cancel')}</Link></Button>}</div>
  </div></NumberValidityScope>;
}

function TextField({ id, label, value, onChange }: { id: string; label: string; value: string; onChange: (value: string) => void }) {
  return <FormField label={label} htmlFor={id}><Input id={id} value={value} onChange={e => onChange(e.target.value)} /></FormField>;
}
