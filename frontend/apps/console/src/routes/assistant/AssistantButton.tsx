// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Suspense, useEffect } from 'react';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { assistantChanges, getAssistantStatus } from '@/lib/api/assistant-status';
import { AREA, useAreaPresent } from '@/lib/capabilities';
import { useQuery } from '@/lib/hooks/use-query';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useReload } from '@/routes/common';
import { mayAsk } from './access';

// Loaded only once offered: the button and the conversation stay out of the first download.
const OfferedAssistant = lazy(() => import('./OfferedAssistant'));

/** The assistant's button in the top bar. There is none unless the person may ask and both switches are on. */
export function AssistantButton() {
  const { claims } = useAuth();
  const session = useTenantSession();
  const ask = mayAsk(claims);
  const present = useAreaPresent(AREA.aiInference) && ask;
  const [version, reload] = useReload();
  useEffect(() => {
    assistantChanges.addEventListener('change', reload);
    return () => assistantChanges.removeEventListener('change', reload);
  }, [reload]);
  // `current`: an answer for another session, or a failed read, offers nothing.
  const { current: status } = useQuery(() => present ? getAssistantStatus() : Promise.resolve(null), [present, session, version]);
  if (!status?.instanceEnabled || !status.tenantEnabled) return null;
  // The key drops the questions and answers of the previous sign-in, also for the same person.
  return <Suspense fallback={null}><OfferedAssistant key={session} /></Suspense>;
}
