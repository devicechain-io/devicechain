// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Suspense, useEffect, useState } from 'react';
import { MessageCircleQuestion } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useAuth } from '@/auth/AuthProvider';
import { useTenantSession } from '@/auth/useTenantSession';
import { Button } from '@/components/ui/button';
import { assistantChanges, getAssistantStatus } from '@/lib/api/assistant-status';
import { AREA, useAreaPresent } from '@/lib/capabilities';
import { useQuery } from '@/lib/hooks/use-query';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useReload } from '@/routes/common';
import { mayAsk } from './access';
import { useConversation } from './useConversation';

const AssistantPanel = lazy(() => import('./AssistantPanel'));
const POPUP_ROLE = 'dialog';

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
  return <OfferedAssistant key={session} />;
}

function OfferedAssistant() {
  const { t } = useTranslation('nav');
  const [open, setOpen] = useState(false);
  const conversation = useConversation();
  const show = () => {
    conversation.expire();
    conversation.touch();
    setOpen(true);
  };
  return (
    <>
      <Button type="button" variant="outline" size="sm" className="shrink-0 gap-1.5 px-2 sm:px-3"
        aria-haspopup={POPUP_ROLE} aria-expanded={open} onClick={() => (open ? setOpen(false) : show())}>
        <MessageCircleQuestion className="size-4" aria-hidden />
        <span className="sr-only md:not-sr-only">{t('assistant')}</span>
      </Button>
      {open && <Suspense fallback={null}><AssistantPanel conversation={conversation} close={() => setOpen(false)} /></Suspense>}
    </>
  );
}
