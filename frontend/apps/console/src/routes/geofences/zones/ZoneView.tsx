// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A stored prism or corridor, to look at only: in the metres of its frame, as it is enforced.

import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/zones';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { formatExactNumber } from '@/lib/format';
import { HeightProfile } from './HeightProfile';
import { ZonePlan } from './ZonePlan';
import { PRISM_3D, type SavedZone } from './zone';

export default function ZoneView({ zone: { draft, placement } }: { zone: SavedZone }) {
  const { t } = useTranslation('zones');
  const prism = draft.kind === PRISM_3D;
  const metres = (text: string) => t('metres', { value: formatExactNumber(Number(text)) });
  return (
    <div className="max-w-xl space-y-3">
      <DetailList>
        <Detail label={t('shape')}>{t(prism ? 'prism' : 'corridor')}</Detail>
        <Detail label={t('frame')} className="wrap-anywhere">{t('frameValue', { frame: draft.frame, revision: placement.revision })}</Detail>
        {prism ? <Detail label={t('heights')}>{t('heightsValue', { from: metres(draft.minZ), to: metres(draft.maxZ) })}</Detail>
          : <Detail label={t('radiusLabel')}>{metres(draft.radius)}</Detail>}
      </DetailList>
      <ZonePlan draft={draft} />
      <p className="text-xs text-muted-foreground">{t('axes')}</p>
      <HeightProfile draft={draft} />
    </div>
  );
}
