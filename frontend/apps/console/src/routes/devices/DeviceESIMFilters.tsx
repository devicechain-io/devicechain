// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/deviceEsim';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { Input } from '@/components/ui/input';
import type { DeviceESIMFilters as Criteria } from '@/lib/api/device-management';

export function DeviceESIMFilters({ canReadIdentifiers, onApply }: {
  canReadIdentifiers: boolean;
  onApply: (criteria: Criteria) => void;
}) {
  const { t } = useTranslation('deviceEsim');
  const [presence, setPresence] = useState('');
  const presenceOptions = [
    { value: 'yes', label: t('present') },
    { value: 'no', label: t('absent') },
  ];
  const apply = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const data = new FormData(event.currentTarget);
    const value = (name: string) => String(data.get(name) ?? '').trim();
    onApply({
      ...(presence ? { hasEsim: presence === 'yes' } : {}),
      ...(value('provider') ? { esimProvider: value('provider') } : {}),
      ...(canReadIdentifiers && value('eid') ? { eid: value('eid') } : {}),
      ...(canReadIdentifiers && value('iccid') ? { iccid: value('iccid') } : {}),
    });
  };
  return (
    <form onSubmit={apply} autoComplete="off" aria-label={t('filters')}
      className="flex min-w-0 flex-wrap items-end gap-4">
      <div className="w-64 max-w-full">
        <label htmlFor="dev-esim-presence" className="mb-1 block text-xs font-medium text-muted-foreground">
          {t('hasESIM')}
        </label>
        <Combobox id="dev-esim-presence" value={presence} onChange={setPresence} placeholder={t('any')}
          options={presenceOptions} />
      </div>
      <label className="grid w-64 max-w-full gap-1 text-xs font-medium text-muted-foreground">
        {t('connectivityProvider')}
        <Input name="provider" />
      </label>
      {canReadIdentifiers && (
        <>
          <label className="grid w-64 max-w-full gap-1 text-xs font-medium text-muted-foreground">
            {t('exactEID')}
            <Input name="eid" inputMode="numeric" spellCheck={false} autoComplete="off" />
          </label>
          <label className="grid w-64 max-w-full gap-1 text-xs font-medium text-muted-foreground">
            {t('exactICCID')}
            <Input name="iccid" spellCheck={false} autoComplete="off" />
          </label>
        </>
      )}
      <Button variant="outline" type="submit">{t('applyFilters')}</Button>
    </form>
  );
}
