// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CommandDispatch, WidgetActions } from '@devicechain/dashboards';
import { useLayoutEffect, useRef, useState } from 'react';

// The idempotency token of one command submission, held until the platform answers it.
//
// A send whose answer never arrived (a timeout, a dropped connection, a gateway error) is
// AMBIGUOUS: the server may have created the command before the response was lost. If the
// operator then submits the same command again and it carries a fresh token, the server has no
// way to tell it is a retry and enqueues a second command, so a reboot can go out twice. Holding
// the token across that failure, and reusing it while the operator re-submits the SAME command
// (same device, command and payload), lets the server answer the retry with the command it already
// created. A definite answer (sent, or refused) ends the submission, so the next send is a new one
// with a new token; so does a different device, command or payload.

export function mintCommandToken(): string {
  const c = globalThis.crypto;
  if (c && typeof c.randomUUID === 'function') return c.randomUUID();
  return `cmd-${Math.random().toString(16).slice(2)}-${Math.random().toString(16).slice(2)}`;
}

// Unanswered submissions outlive the widget that made them: a dashboard remount (a changed time
// window, a re-resolved layout) or a rebind away and back must not lose the token, or the retry
// would be a second command. The store is bounded in size and age and an answer clears its entry.
const MAX_UNANSWERED = 200;
const MAX_UNANSWERED_AGE_MS = 15 * 60 * 1000;
const unanswered = new Map<string, { token: string; at: number }>();

// Forget every held submission (tests, and a sign-out).
export function clearUnansweredCommands(): void {
  unanswered.clear();
}

export class CommandAttempt {
  constructor(private readonly mint: () => string = mintCommandToken, private readonly now: () => number = Date.now) {}

  // The token for a submission of `payload` to `deviceToken`'s `commandName`: the held one when
  // this is the same submission as an unanswered one, otherwise a new one, which is then held.
  token(deviceToken: string, commandName: string, payload: string | undefined): string {
    const key = JSON.stringify([deviceToken, commandName, payload ?? null]);
    const now = this.now();
    for (const [k, v] of unanswered) {
      if (now - v.at > MAX_UNANSWERED_AGE_MS) unanswered.delete(k);
    }
    const held = unanswered.get(key);
    if (held) return held.token;
    const token = this.mint();
    unanswered.set(key, { token, at: now });
    while (unanswered.size > MAX_UNANSWERED) unanswered.delete(unanswered.keys().next().value as string);
    return token;
  }

  // The platform answered the submission that carried `token`: the next send is a new one.
  answered(token: string): void {
    for (const [k, v] of unanswered) {
      if (v.token === token) unanswered.delete(k);
    }
  }
}

// A click that is the second or later of one multi-click (event.detail > 1) is the same intent as
// the first, so it is ignored rather than risking a second command once the first has answered.
export function firstActivation(activate: () => void) {
  return (event: { detail: number }) => {
    if (event.detail > 1) return;
    activate();
  };
}

// All command widgets acquire the same synchronous guard before invoking the host's send seam.
// A binding change releases the guard for the new subject and invalidates the old result.
export function useCommandDispatch<T>(
  actions: WidgetActions | undefined,
  deviceToken: string | null | undefined,
  commandName: string | undefined,
  resetKey: string,
  sendFailed: string,
) {
  const canWrite = actions?.can('command:write') ?? false;
  const hasSeam = typeof actions?.sendCommand === 'function';
  const canSend = canWrite && hasSeam && !!deviceToken && !!commandName;
  const inFlight = useRef(false);
  const generation = useRef(0);
  const [attempt] = useState(() => new CommandAttempt());
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [accepted, setAccepted] = useState<{ token: string; value: T } | null>(null);

  useLayoutEffect(() => {
    inFlight.current = false;
    setPending(false);
    setError(null);
    setAccepted(null);
    return () => { generation.current += 1; };
  }, [resetKey, deviceToken, attempt]);

  const send = (payload: string | undefined, value: T): boolean => {
    if (!canSend || inFlight.current || !actions?.sendCommand || !deviceToken || !commandName) return false;
    inFlight.current = true;
    const gen = generation.current;
    setPending(true);
    setError(null);

    const settle = () => {
      if (gen !== generation.current) return;
      inFlight.current = false;
      setPending(false);
    };
    const failed = () => {
      if (gen === generation.current) setError(sendFailed);
    };
    const token = attempt.token(deviceToken, commandName, payload);
    let promise: Promise<CommandDispatch>;
    try {
      promise = actions.sendCommand(deviceToken, commandName, payload, { token });
    } catch {
      failed();
      settle();
      return true;
    }
    promise.then((dispatch) => {
      // A definite answer ends this submission. An error leaves the token available for retry.
      attempt.answered(token);
      if (gen !== generation.current) return;
      if (dispatch.status === 'rejected') setError(dispatch.reason);
      else setAccepted({ token: dispatch.token, value });
    }).catch(failed).finally(settle);
    return true;
  };

  return { canWrite, hasSeam, canSend, pending, error, accepted, send, clearError: () => setError(null) };
}
