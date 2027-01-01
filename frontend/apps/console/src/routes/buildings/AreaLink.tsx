// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Links a room to an Area. The plan keeps the area's number and its ID, so both have to fit.
import { isForbiddenError } from '@devicechain/client';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { Notice } from '@/components/ui/notice';
import { listAreas } from '@/lib/api/areas';
import { listAll } from '@/lib/api/list-all';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/buildings';
import type { TracedRoom } from './RoomTracer';

/** `refused`: the server did not find the area any more, whatever was read here before. */
export function AreaLink({ area, refused, onChange }: { area: TracedRoom['area']; refused: boolean; onChange: (area: TracedRoom['area']) => void }) {
  const { t } = useTranslation('buildings');
  // Null: this person may not read areas.
  const { current: areas, error, refetch } = useQuery(() => listAll(listAreas).then(({ results }) => results, (err: unknown) => {
    if (isForbiddenError(err)) return null;
    throw err;
  }), []);
  if (areas === null) return area ? <p className="text-sm text-muted-foreground">{t('areaKept', { token: area.token })}</p> : null;
  const gone = !!area && (refused || (!!areas && !areas.some(({ id, token }) => id === area.id && token === area.token)));
  const options = (areas ?? (area ? [{ ...area, name: null }] : [])).map(({ token, name }) => ({ value: token, label: name || token, description: name ? token : undefined }));
  return (
    <>
      <FormField label={t('area')} htmlFor="room-area" description={t('areaHelp')}>
        <Combobox id="room-area" options={options} value={gone ? '' : area?.token ?? ''} disabled={!areas} placeholder={t('areaSelect')} searchPlaceholder={t('areaSearch')} emptyMessage={t('areaNone')}
          onChange={(token) => { const picked = areas?.find((a) => a.token === token); onChange(picked && { id: picked.id, token }); }} />
      </FormField>
      {error && <Notice role="alert" action={<Button size="sm" variant="outline" onClick={refetch}>{t('common:retry')}</Button>}>{t('areaFailed')}</Notice>}
      {gone && <Notice role="status" action={<Button size="sm" variant="outline" onClick={() => onChange(undefined)}>{t('areaUnlink')}</Button>}>{t('problem_area', { token: area.token })}</Notice>}
    </>
  );
}
