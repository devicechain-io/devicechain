// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Suspense, useState } from 'react';
import { MessageCircleQuestion } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui/button';
import { lazyRetry as lazy } from '@/lib/lazyRetry';
import { useConversation } from './useConversation';

const AssistantPanel = lazy(() => import('./AssistantPanel'));
const POPUP_ROLE = 'dialog';

/** The button, and the questions and answers it holds while it is on the page. */
export default function OfferedAssistant() {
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
        <span className="sr-only lg:not-sr-only">{t('assistant')}</span>
      </Button>
      {open && <Suspense fallback={null}><AssistantPanel conversation={conversation} close={() => setOpen(false)} /></Suspense>}
    </>
  );
}
