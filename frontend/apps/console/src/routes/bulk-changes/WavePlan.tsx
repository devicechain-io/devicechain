// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/bulkChanges';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '@/lib/format';

export function WavePlan({ waveSizes, loading }: { waveSizes: unknown; loading: boolean }) {
  const { t } = useTranslation('bulkChanges');
  const sizes = Array.isArray(waveSizes) && waveSizes.length > 0 &&
    waveSizes.every((size: unknown) => typeof size === 'number' && Number.isSafeInteger(size) && size >= 0)
    ? waveSizes
    : null;

  return (
    <section className="space-y-2 rounded-md border p-4">
      <h2 className="text-base font-semibold">{t('wavePlan')}</h2>
      {sizes ? (
        <div>
          <h3 className="text-sm font-medium">{t('plannedWaveSizes')}</h3>
          <dl className="mt-2 flex flex-wrap gap-x-6 gap-y-2 text-sm">
            {sizes.map((size, index) => (
              <div key={index}>
                <dt className="text-muted-foreground">{t('waveNumber', { number: formatNumber(index + 1) })}</dt>
                <dd className="tabular-nums">{formatNumber(size)}</dd>
              </div>
            ))}
          </dl>
        </div>
      ) : !loading && (
        <p className="text-sm text-muted-foreground">{t('wavePlanUnavailable')}</p>
      )}
      <p className="text-sm text-muted-foreground">{t('liveWaveCountsUnavailable')}</p>
    </section>
  );
}
