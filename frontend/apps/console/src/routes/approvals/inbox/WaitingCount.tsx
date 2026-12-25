// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/approvalsInbox';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { useWaiting } from './useWaiting';

/** How much waits for this person, beside the navigation entry. Loaded on demand, and silent at zero. */
export default function WaitingCount() {
  const { t } = useTranslation('approvalsInbox');
  const { items, failed, limited } = useWaiting();
  if (items.length === 0) return null;
  // An area that did not answer, or answered in part, may hold more.
  const more = failed.length > 0 || limited;
  return <Badge className="ms-auto text-[0.625rem]">
    <span aria-hidden>{items.length}{more && '+'}</span>
    <span className="sr-only">{t(more ? 'waitingAtLeast' : 'waiting', { count: items.length })}</span>
  </Badge>;
}
