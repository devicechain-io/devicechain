// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useTranslation } from 'react-i18next';
import { Combobox } from '@/components/ui/combobox';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { Input } from '@/components/ui/input';
import { listGeoFences } from '@/lib/api/geofences';
import { useQuery } from '@/lib/hooks/use-query';
import { BOX_3D } from '@/routes/geofences/geometry';
import '@/i18n/lazy/deviceProfiles';

const ANY = 'any';
const GAP_EXAMPLE = '300ms';

/** What a crossing rule asks: which gate, which way, and how far apart two positions may be. */
export function GateFields({ gate, setGate, direction, setDirection, gap, setGap }: {
  gate: string;
  setGate: (token: string) => void;
  direction: string;
  setDirection: (value: string) => void;
  gap: string;
  setGap: (value: string) => void;
}) {
  const { t } = useTranslation('deviceProfiles');
  const fences = useQuery(() => listGeoFences({ pageNumber: 1, pageSize: 1000 }), []);
  const boxes = (fences.data?.results ?? []).filter((f) => f.kind === BOX_3D);
  const options = boxes.map((f) => ({ value: f.token, label: f.name || f.token, description: f.name ? f.token : undefined }));
  // A stored gate that is not in the list (deleted since, or not read yet) still shows its token.
  if (gate && !boxes.some((f) => f.token === gate)) options.unshift({ value: gate, label: gate, description: undefined });

  return (
    <div className="space-y-3">
      {fences.error && <ErrorBanner message={fences.error} />}
      <FormField
        label={t('ruleGateLabel')}
        htmlFor="dr-gate"
        description={fences.data && boxes.length === 0 ? t('ruleGateNone') : t('ruleGateDescription')}
      >
        <Combobox id="dr-gate" value={gate} onChange={setGate} options={options} allowClear={false} />
      </FormField>
      <FormField label={t('ruleGateDirectionLabel')} htmlFor="dr-direction" description={t('ruleGateDirectionDescription')}>
        <Combobox
          id="dr-direction"
          value={direction || ANY}
          onChange={setDirection}
          /* eslint-disable i18next/no-literal-string -- the values are the rule's wire vocabulary. */
          options={[
            { value: 'forward', label: t('ruleGateDirectionForward') },
            { value: 'reverse', label: t('ruleGateDirectionReverse') },
            { value: ANY, label: t('ruleGateDirectionAny') },
          ]}
          /* eslint-enable i18next/no-literal-string */
          allowClear={false}
        />
      </FormField>
      <FormField label={t('ruleGateGapLabel')} htmlFor="dr-gate-gap" description={t('ruleGateGapDescription')}>
        <Input id="dr-gate-gap" value={gap} onChange={(e) => setGap(e.target.value)} placeholder={GAP_EXAMPLE} />
      </FormField>
      <p className="text-sm text-muted-foreground">{t('ruleGateNote')}</p>
    </div>
  );
}
