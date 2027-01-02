// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { SUPPORTED_LOCALES } from '@/i18n/config';
import '@/i18n/lazy/deviceProfiles';
import { useQuery } from '@/lib/hooks/use-query';
import { recentSmsAttempts } from '@/lib/api/sms';
import { formatTime } from '@/lib/utils';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { Select, SelectItem } from '@/components/ui/select';
import { CheckboxField } from '@/components/ui/checkbox-field';
import { HintText } from '@/components/ui/hint-text';
import type { ChannelDraft } from './channelRequest';

export function SmsFields({ draft, set, stored }: {
  draft: ChannelDraft;
  set: (patch: Partial<ChannelDraft>) => void;
  stored: boolean;
}) {
  const { t } = useTranslation('deviceProfiles');
  const fields = [
    ['accountId', t('smsAccount')],
    ['authToken', t('smsToken')],
    ['from', t('smsFrom')],
    ['to', t('smsTo')],
  ] as const;
  return (
    <>
      <FormField label={t('smsLanguage')} htmlFor="sms-locale">
        <Select id="sms-locale" value={draft.locale} onChange={(locale) => set({ locale })}>
          {SUPPORTED_LOCALES.map(({ code, label }) => (
            <SelectItem key={code} value={code}>{label}</SelectItem>
          ))}
        </Select>
      </FormField>
      {stored && <HintText size="md">{t('smsStored')}</HintText>}
      <HintText size="md">{t('smsHelp')}</HintText>
      {fields.map(([key, label]) => (
        <FormField key={key} label={label} htmlFor={`sms-${key}`}>
          <Input
            id={`sms-${key}`}
            type={key === 'authToken' ? 'password' : key === 'accountId' ? 'text' : 'tel'}
            autoComplete={key === 'authToken' ? 'new-password' : 'off'}
            value={draft.sms[key]}
            onChange={(e) => set({ sms: { ...draft.sms, [key]: e.target.value, consent: false } })}
          />
        </FormField>
      ))}
      <CheckboxField
        label={t('smsConsent')}
        checked={draft.sms.consent}
        onChange={(consent) => set({ sms: { ...draft.sms, consent } })}
      />
    </>
  );
}

export function SmsAttempts({ token }: { token: string }) {
  const { t } = useTranslation('deviceProfiles');
  const { current, error } = useQuery(() => recentSmsAttempts(token), [token]);
  if (error) return <HintText size="md">{t('smsHistoryError')}</HintText>;
  if (!current?.length) return null;
  return (
    <section className="space-y-2">
      <h3 className="text-sm font-semibold">{t('smsHistory')}</h3>
      {current.map(({ id, attemptedAt, status, errorCode }) => (
        <div key={id} className="text-sm">
          <HintText>{formatTime(attemptedAt)}</HintText>
          {status === 'UNKNOWN' || errorCode === 'UNCONFIRMED'
            ? t('smsUnknown')
            : errorCode === 'DAILY_LIMIT'
              ? t('smsDailyLimit')
              : status === 'SENT'
                ? t('smsSent')
                : t('smsFailed')}
        </div>
      ))}
    </section>
  );
}
