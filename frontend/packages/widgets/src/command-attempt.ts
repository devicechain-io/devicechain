// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CommandDispatch, WidgetActions, WidgetInstance } from '@devicechain/dashboards';
import { createContext, useContext, useLayoutEffect, useMemo, useRef, useState } from 'react';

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

// One outstanding attempt per widget, as before: a send with a different device, command or
// payload replaces it. The store lives outside the component (see BoardCommandAttempts), so the
// attempt survives a remount of the widget within its board view and sign-in.
export class CommandAttempt {
  private held: { key: string; token: string } | null = null;

  constructor(private readonly mint: () => string = mintCommandToken) {}

  begin(deviceToken: string, commandName: string, payload: string | undefined) {
    const key = JSON.stringify([deviceToken, commandName, payload ?? null]);
    // A retry is a new call carrying the held token, so a reply to an earlier call cannot end it.
    const call = { key, token: this.held?.key === key ? this.held.token : this.mint() };
    this.held = call;
    return {
      token: call.token,
      answered: () => {
        // Only the latest call can end the attempt: a reply for an earlier call (an older mount,
        // or one since replaced) must not clear what the newer one still needs.
        if (this.held === call) this.held = null;
      },
    };
  }
}

type CommandWidget = Pick<WidgetInstance, 'id' | 'type'>;

// The layout owns this above window and placement remounts. Widget IDs are local to
// the layout, and a widget's removal or replacement retires its store.
export class BoardCommandAttempts {
  private readonly widgets = new Map<string, { type: CommandWidget['type']; attempt: CommandAttempt }>();

  forWidget(id: string, type: CommandWidget['type']): CommandAttempt {
    const existing = this.widgets.get(id);
    if (existing?.type === type) return existing.attempt;
    const attempt = new CommandAttempt();
    this.widgets.set(id, { type, attempt });
    return attempt;
  }

  retain(widgets: readonly CommandWidget[]): void {
    const current = new Map(widgets.map(({ id, type }) => [id, type]));
    for (const [id, { type }] of this.widgets) {
      if (current.get(id) !== type) this.widgets.delete(id);
    }
  }
}

export const BoardCommandAttemptsContext = createContext<BoardCommandAttempts | null>(null);
// The connected widget decorates actions to enforce declared capabilities and report
// failures. Use the original actions to identify the owner of the send.
export const CommandHostActionsContext = createContext<WidgetActions | undefined>(undefined);

const actionFields: ReadonlySet<PropertyKey> = new Set<keyof WidgetActions>([
  'sendCommand', 'can', 'acknowledgeAlarm', 'clearAlarm',
]);

export function useCommandActionIdentity(actions: WidgetActions | undefined) {
  const send = actions?.sendCommand;
  const can = actions?.can;
  // A plain set of callbacks can be copied on render. A class or a receiver with
  // extra state may route the same method to a different host, so include its identity.
  const receiver = actions && (
    Object.getPrototypeOf(actions) !== Object.prototype ||
    Reflect.ownKeys(actions).some((key) => !actionFields.has(key))
  ) ? actions : undefined;
  return useMemo(() => ({ send, can, receiver }), [send, can, receiver]);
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
  { id, type }: CommandWidget,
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
  const board = useContext(BoardCommandAttemptsContext);
  const host = useContext(CommandHostActionsContext);
  const seam = useCommandActionIdentity(host ?? actions);
  const scope = useMemo(
    () => ({ board, seam, id, type, hasSeam, local: new CommandAttempt() }),
    [board, seam, id, type, hasSeam],
  );
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [accepted, setAccepted] = useState<{ token: string; value: T } | null>(null);

  useLayoutEffect(() => {
    inFlight.current = false;
    setPending(false);
    setError(null);
    setAccepted(null);
    return () => { generation.current += 1; };
  }, [resetKey, deviceToken, scope]);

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
    const attempt = scope.board?.forWidget(scope.id, scope.type) ?? scope.local;
    const call = attempt.begin(deviceToken, commandName, payload);
    let promise: Promise<CommandDispatch>;
    try {
      promise = actions.sendCommand(deviceToken, commandName, payload, { token: call.token });
    } catch {
      failed();
      settle();
      return true;
    }
    promise.then((dispatch) => {
      // A definite answer ends this submission. An error leaves the token available for retry.
      call.answered();
      if (gen !== generation.current) return;
      if (dispatch.status === 'rejected') setError(dispatch.reason);
      else setAccepted({ token: dispatch.token, value });
    }).catch(failed).finally(settle);
    return true;
  };

  return { canWrite, hasSeam, canSend, pending, error, accepted, send, scope, clearError: () => setError(null) };
}
