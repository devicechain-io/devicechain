// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import BroadcastPlayer, { type BroadcastPlayerProps } from '@devicechain/host-widgets/broadcast';
import '@devicechain/host-widgets/broadcast.css';
import { useTranslation } from 'react-i18next';

export default function BroadcastView(props: Omit<BroadcastPlayerProps, 'label' | 'locale'>) {
  const { t, i18n } = useTranslation('view');
  return <BroadcastPlayer {...props} locale={i18n.resolvedLanguage ?? i18n.language}
    label={(key, values) => key === 'more' ? t('broadcast_more', { count: values?.count ?? 0 }) : t(`broadcast_${key}`)} />;
}
