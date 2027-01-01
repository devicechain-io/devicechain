// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { Combobox } from '@/components/ui/combobox';
import { FormField } from '@/components/ui/form-field';
import { listLocalFrames, type LocalFrame } from '@/lib/api/local-frames';
import { useQuery } from '@/lib/hooks/use-query';
import '@/i18n/lazy/entities';

export const useLocalFrames = () => useQuery(() => listLocalFrames({ pageNumber: 1, pageSize: 1000 }), []);

/** The choice of a local frame. `kept` is one a stored shape still uses though the frame may be gone. */
export function FrameField({ id, value, frames, kept, help, onChange, disabled }: {
  id: string;
  value: string;
  frames: LocalFrame[] | undefined;
  kept?: string;
  help: string;
  onChange: (token: string) => void;
  disabled?: boolean;
}) {
  const { t } = useTranslation('entities');
  const options = (frames ?? []).map((f) => ({ value: f.token, label: f.name || f.token, description: f.name ? f.token : undefined }));
  if (kept && !options.some((o) => o.value === kept)) options.unshift({ value: kept, label: kept, description: undefined });
  return (
    <FormField label={t('geofenceBoxFrame')} htmlFor={id} description={frames && options.length === 0 ? t('geofenceBoxNoFrames') : help}>
      <Combobox id={id} value={value} onChange={onChange} options={options} disabled={disabled} allowClear={false} />
    </FormField>
  );
}
