// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The tenant's stored events, searchable: the same history one device's Events tab shows, across
// every device the member may read. A member limited to some customers gets only those
// customers' events; the server applies that, so this page sends the same search for everyone.
import '@/i18n/lazy/devices';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router-dom';
import { hasAuthority } from '@devicechain/client';
import { useAuth } from '@/auth/AuthProvider';
import { useDebouncedValue } from '@/lib/hooks/use-debounced-value';
import { EventHistory } from '@/components/EventHistory';
import { PageShell } from '@/components/ui/page-shell';
import { Input } from '@/components/ui/input';
import { EmptyState } from '@/components/ui/empty-state';
import type { RangeKey } from '@/lib/eventHistory';

// Tenant-wide, the last day is the first view: an unbounded read across every device is the
// one to ask for deliberately. One device's tab starts unbounded, as its list always did.
const DEFAULT_RANGE: RangeKey = '24h';

export default function EventsPage() {
  const { t } = useTranslation('devices');
  const { claims } = useAuth();
  const [params] = useSearchParams();
  const [deviceInput, setDeviceInput] = useState(params.get('device') ?? '');
  const device = useDebouncedValue(deviceInput.trim(), 300);

  if (!hasAuthority(claims, 'event:read')) {
    return (
      <PageShell title={t('eventHistoryTitle')}>
        <EmptyState description={t('eventHistoryNotPermitted')} />
      </PageShell>
    );
  }

  return (
    <PageShell
      title={t('eventHistoryTitle')}
      description={t('eventHistoryDescription')}
      action={
        <Input
          className="h-9 w-56"
          aria-label={t('eventHistoryDeviceFilter')}
          placeholder={t('eventHistoryDeviceFilter')}
          value={deviceInput}
          onChange={(e) => setDeviceInput(e.target.value)}
        />
      }
    >
      <EventHistory deviceToken={device || undefined} showDevice defaultRange={DEFAULT_RANGE} />
    </PageShell>
  );
}
