// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/outcomeIntents';
import { useTranslation } from 'react-i18next';
import { Badge, type BadgeProps } from '@/components/ui/badge';
import type { Stage } from './state';

const VARIANT: Partial<Record<Stage | 'offerExpired', BadgeProps['variant']>> = { active: 'success', due: 'warning', awaiting: 'warning', unknown: 'destructive', lapsed: 'warning', trialRefused: 'destructive', retired: 'outline' };
export function StageBadge({ stage }: { stage: Stage | 'offerExpired' }) {
  const { t } = useTranslation('outcomeIntents');
  return <Badge variant={VARIANT[stage] ?? 'secondary'}>{t(stage === 'unknown' ? 'runsUnknownTitle' : `stage_${stage}`)}</Badge>;
}
