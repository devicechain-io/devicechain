// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/lazy/assistant';
import { useEffect, useId, useRef, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Notice } from '@/components/ui/notice';
import { Sheet, SheetContent, SheetDescription, SheetHeader, SheetTitle } from '@/components/ui/sheet';
import { Spinner } from '@/components/ui/spinner';
import { Textarea } from '@/components/ui/textarea';
import { serverErrorCode } from '@/i18n/signInError';
import { isAvailableAfterUpgrade } from '@/lib/api/rolling-upgrade';
import { AckProposals } from './AckProposals';
import { Answer } from './Answer';
import type { Conversation, Turn } from './useConversation';

/** The server's limit on one question. */
const MAX_QUESTION_BYTES = 4096;
const EXAMPLES = ['exampleAlarms', 'exampleDevices', 'exampleDevice'];

const FAILURES: Record<string, string> = {
  INFERENCE_TIMED_OUT: 'failedTimedOut',
  INFERENCE_RATE_LIMITED: 'failedLimit',
  INFERENCE_NOT_ALLOWED: 'failedNotAllowed',
  INFERENCE_MISCONFIGURED: 'failedMisconfigured',
  INFERENCE_CUT_OFF: 'failedNoAnswer',
  INFERENCE_REFUSED: 'failedNoAnswer',
};
const failureKey = (error: unknown) =>
  isAvailableAfterUpgrade(error) ? 'common:availableAfterUpgrade' : FAILURES[serverErrorCode(error) ?? ''] ?? 'failed';

function Reply({ turn }: { turn: Turn }) {
  const { t } = useTranslation('assistant');
  switch (turn.state) {
    case 'asking': return <div className="flex items-center gap-2 text-sm text-muted-foreground"><Spinner size="sm" />{t('asking')}</div>;
    case 'stopped': return <p className="text-sm text-muted-foreground">{t('stopped')}</p>;
    case 'failed': return <Notice tone="error" role="alert">{t(failureKey(turn.error))}</Notice>;
    case 'answered': return <Answer answer={turn.answer} at={turn.at} />;
  }
}

export default function AssistantPanel({ conversation, close }: { conversation: Conversation; close: () => void }) {
  const { t } = useTranslation('assistant');
  const { turns, draft, setDraft, ask, stop, clear, touch, asking } = conversation;
  const notes = useId();
  const latest = useRef<HTMLLIElement>(null);
  const last = turns[turns.length - 1];
  useEffect(() => { latest.current?.scrollIntoView({ block: 'start' }); }, [last?.id, last?.state]);

  const tooLong = new TextEncoder().encode(draft.trim()).length > MAX_QUESTION_BYTES;
  const ready = !asking && draft.trim() !== '' && !tooLong;
  const send = () => { if (ready) void ask(draft); };
  const onKeyDown = (event: KeyboardEvent) => {
    if (event.key !== 'Enter' || event.shiftKey || event.nativeEvent.isComposing) return;
    event.preventDefault();
    send();
  };

  return (
    <Sheet open modal={false} onOpenChange={(open) => { if (!open) close(); }}>
      {/* The page beside it stays usable, so a click there does not close it. */}
      <SheetContent className="flex w-full flex-col gap-4 p-4 sm:max-w-md xl:max-w-lg" onInteractOutside={(event) => event.preventDefault()}
        onPointerDownCapture={touch} onKeyDownCapture={touch} onWheelCapture={touch}>
        <SheetHeader className="space-y-1 pe-8 text-start">
          <SheetTitle className="flex items-center gap-2">{t('title')}<Badge variant="outline">{t('preview')}</Badge></SheetTitle>
          <SheetDescription>{t('description')}</SheetDescription>
        </SheetHeader>

        <div className="-mx-4 min-h-0 flex-1 overflow-y-auto px-4 max-sm:min-h-40">
          {turns.length === 0 ? (
            <div className="space-y-3">
              <p className="text-sm">{t('canAsk')}</p>
              <ul className="space-y-2">
                {EXAMPLES.map((example) => (
                  <li key={example}>
                    <Button type="button" variant="outline" className="h-auto min-h-10 w-full justify-start whitespace-normal text-start font-normal" onClick={() => setDraft(t(example))}>{t(example)}</Button>
                  </li>
                ))}
              </ul>
            </div>
          ) : (
            <AckProposals conversation={conversation}><ol className="space-y-6">
              {turns.map((turn) => (
                <li key={turn.id} ref={turn === last ? latest : undefined} className="space-y-3">
                  <p className="ms-8 rounded-md bg-muted px-3 py-2 text-sm whitespace-pre-wrap wrap-anywhere"><span className="sr-only">{t('youAsked')} </span>{turn.question}</p>
                  <Reply turn={turn} />
                </li>
              ))}
            </ol></AckProposals>
          )}
        </div>
        <p role="status" className="sr-only">{last?.state === 'asking' ? t('asking') : last?.state === 'answered' ? t('answerReady') : ''}</p>

        <div className="space-y-2">
          <Textarea aria-label={t('question')} aria-describedby={notes} placeholder={t('placeholder')} rows={2} className="min-h-16 resize-none" value={draft}
            onChange={(event) => setDraft(event.target.value)} onKeyDown={onKeyDown} />
          {tooLong && <p role="alert" className="text-sm text-destructive">{t('tooLong')}</p>}
          <div className="flex items-center justify-between gap-2">
            {turns.length > 0 || draft ? <Button type="button" variant="quiet" size="sm" onClick={clear}>{t('clear')}</Button> : <span />}
            {asking ? <Button type="button" variant="outline" size="sm" onClick={stop}>{t('stop')}</Button>
              : <Button type="button" size="sm" disabled={!ready} onClick={send}>{t('ask')}</Button>}
          </div>
          <p id={notes} className="text-xs text-muted-foreground">{t('disclosure')}</p>
        </div>
      </SheetContent>
    </Sheet>
  );
}
