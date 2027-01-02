// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useCallback, useEffect, useRef, useState } from 'react';
import i18n from 'i18next';
import type { AssistantAnswer } from '@/lib/api/assistant';
import type { AckFlow } from './AckProposals';

/** Questions and answers are forgotten after this long without use. */
export const IDLE_MS = 15 * 60 * 1000;
const CHECK_MS = 15 * 1000;
const MAX_TURNS = 20;

export type Turn = { id: number; question: string } & (
  | { state: 'asking' | 'stopped' }
  | { state: 'answered'; answer: AssistantAnswer; at: Date }
  | { state: 'failed'; error: unknown }
);

/**
 * The assistant's questions and answers, in this component's memory and nowhere else: not in
 * storage, an address or a log. They go with the component, which the shell drops on sign-out and
 * on a change of tenant or person, and after 15 minutes without use.
 */
export function useConversation() {
  const [turns, setTurns] = useState<Turn[]>([]);
  const [draft, setDraftText] = useState('');
  // What became of each alarm the person proposed to acknowledge, by its ID. It goes with the answers.
  const [acks, setAcks] = useState<ReadonlyMap<string, AckFlow>>(new Map());
  const running = useRef<AbortController | null>(null);
  const used = useRef(0);
  const nextId = useRef(0);

  const touch = useCallback(() => { used.current = Date.now(); }, []);

  const clear = useCallback(() => {
    running.current?.abort();
    running.current = null;
    setTurns([]);
    setAcks(new Map());
    setDraftText('');
  }, []);

  /** Forgets everything when it was not used for too long. By the clock, since timers stop while a computer sleeps. */
  const expire = useCallback(() => {
    if (Date.now() - used.current >= IDLE_MS) clear();
  }, [clear]);

  const holding = turns.length > 0 || draft !== '';
  useEffect(() => {
    if (!holding) return;
    const timer = setInterval(expire, CHECK_MS);
    document.addEventListener('visibilitychange', expire);
    return () => {
      clearInterval(timer);
      document.removeEventListener('visibilitychange', expire);
    };
  }, [holding, expire]);

  useEffect(() => () => running.current?.abort(), []);

  const setDraft = useCallback((text: string) => { touch(); setDraftText(text); }, [touch]);

  const settle = (id: number, change: (turn: Turn) => Turn) => setTurns((all) => all.map((turn) => (turn.id === id ? change(turn) : turn)));

  const ask = async (text: string) => {
    const question = text.trim();
    if (!question || running.current) return;
    touch();
    const id = nextId.current++;
    const own = new AbortController();
    running.current = own;
    setDraftText('');
    setTurns((all) => [...all.slice(1 - MAX_TURNS), { id, question, state: 'asking' }]);
    let result: { state: 'answered'; answer: AssistantAnswer; at: Date } | { state: 'failed'; error: unknown };
    try {
      const { askAssistant } = await import('@/lib/api/assistant');
      result = { state: 'answered', answer: await askAssistant(question, i18n.resolvedLanguage ?? 'en', own.signal), at: new Date() };
    } catch (error) {
      result = { state: 'failed', error };
    }
    // Stopped, cleared or left meanwhile: whatever came back belongs to nobody.
    if (own.signal.aborted) return;
    running.current = null;
    touch();
    settle(id, () => ({ id, question, ...result }));
  };

  const stop = () => {
    running.current?.abort();
    running.current = null;
    setTurns((all) => all.map((turn) => (turn.state === 'asking' ? { id: turn.id, question: turn.question, state: 'stopped' } : turn)));
  };

  return { acks, setAcks, turns, draft, setDraft, ask, stop, clear, touch, expire, asking: turns.some((turn) => turn.state === 'asking') };
}

export type Conversation = ReturnType<typeof useConversation>;
