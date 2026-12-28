// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import '@/i18n/lazy/commandBatches';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { buildPayload, defaultValues, isScalar, parseParameterSchema, validateParams } from '@devicechain/widgets';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { HintText } from '@/components/ui/hint-text';
import { Input } from '@/components/ui/input';
import { NumberValidityScope, useNumberValidity } from '@/components/ui/number-validity';
import { Textarea } from '@/components/ui/textarea';
import type { BulkChangeCommandsSendInput } from '@/gql/bulk-changes/graphql';
import { getDeviceCommandVocabulary } from '@/lib/api/device-management';
import { useQuery } from '@/lib/hooks/use-query';
import { CommandParameterForm } from '@/routes/devices/CommandParameterForm';
import { commandChoices } from '@/routes/devices/commandVocabulary';

/**
 * The command and its parameters, typed against one device of the list (its first). The other devices
 * may declare something else: the plan checks every one of them, so this only helps to write it.
 */
export function useCommandFields(device: string) {
  const { t } = useTranslation('commandBatches');
  const numbers = useNumberValidity();
  const [key, setKey] = useState('');
  const [raw, setRaw] = useState('');
  const [values, setValues] = useState<Record<string, string>>({});
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [missing, setMissing] = useState(false);
  const { current: choices, error } = useQuery(
    async () => device ? commandChoices(await getDeviceCommandVocabulary(device), []).selectable : [], [], [device],
  );
  const selected = choices?.find(c => c.commandKey === key);
  const schema = selected?.parameterSchema;
  const params = useMemo(() => parseParameterSchema(schema), [schema]);
  // The typed form cannot express a required structured parameter; the plain box can.
  const typed = !!selected && !params.some(p => !isScalar(p) && p.required);
  useEffect(() => {
    setValues(defaultValues(params));
    setErrors({});
  }, [params, key]);

  function read(): BulkChangeCommandsSendInput | undefined {
    // A key picked for a device no longer first in the list may not be offered any more.
    const command = choices?.length && !selected ? '' : key.trim();
    setMissing(!command);
    if (!command || numbers.unreadable) return undefined;
    if (!typed) return { command, ...(raw.trim() && { payload: raw.trim() }) };
    const found = validateParams(params, values);
    setErrors(found);
    if (Object.keys(found).length) return undefined;
    const payload = buildPayload(params, values);
    return { command, ...(payload && { payload }) };
  }

  return {
    t, numbers, key, setKey, raw, setRaw, values, setValues, errors, missing, params, typed, read,
    choices: choices ?? [], failed: !!error, unreadable: numbers.unreadable,
  };
}

export function CommandFields({ fields: f, disabled }: { fields: ReturnType<typeof useCommandFields>; disabled: boolean }) {
  const { t } = useTranslation('bulkChanges');
  const invalid = Object.keys(f.errors).length > 0;
  return <div className="space-y-3">
    <p className="font-medium">{t('commandsIrreversible')}</p>
    {f.failed && <HintText size="md">{f.t('vocabularyUnavailable')}</HintText>}
    {f.choices.length > 0 ? <FormField label={t('command')} description={f.t('commandHint')}>
      <Combobox value={f.key} onChange={f.setKey} disabled={disabled} placeholder={f.t('selectCommandFirst')}
        options={f.choices.map(c => ({ value: c.commandKey, label: c.name ? `${c.name} (${c.commandKey})` : c.commandKey }))} />
    </FormField> : <FormField label={t('command')} description={f.t('commandKeyHint')}>
      <Input value={f.key} onChange={event => f.setKey(event.target.value)} />
    </FormField>}
    {f.typed ? <NumberValidityScope validity={f.numbers}>
      <CommandParameterForm params={f.params} values={f.values} errors={f.errors} disabled={disabled}
        onChange={(name, value) => f.setValues(prev => ({ ...prev, [name]: value }))} />
    </NumberValidityScope> : <FormField label={t('commandPayload')} description={f.t('payloadFreeformHint')}>
      <Textarea code rows={3} value={f.raw} onChange={event => f.setRaw(event.target.value)} placeholder={f.t('payloadPlaceholder')} />
    </FormField>}
    {(f.missing || invalid) && <p role="alert" className="text-destructive">
      {f.t(f.missing ? 'commandKeyRequired' : 'fixHighlightedParameters')}
    </p>}
  </div>;
}
