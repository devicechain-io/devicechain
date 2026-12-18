// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CommandParameter, WidgetActions, WidgetInstance } from '@devicechain/dashboards';
import { css, fontVar, spaceVar } from '@devicechain/widget-sdk';
import { useId, useLayoutEffect, useRef, useState } from 'react';

import { commandReviewStrings } from './command-review-strings';

type Payload = { payload: string | undefined };

export function useCommandReview<T extends Payload>({
  enabled, widget, deviceToken, commandName, commandLabel, actions, canSend, parameters, dispatch,
}: {
  enabled: boolean;
  widget: WidgetInstance;
  deviceToken: string | null;
  commandName?: string;
  commandLabel?: string;
  actions?: WidgetActions;
  canSend: boolean;
  parameters: readonly CommandParameter[];
  dispatch: (request: T) => boolean;
}) {
  // The command stream can still hold the previous device's snapshot on the first
  // render after a slot changes. A review must match the current resolved selector.
  const target = widget.datasource;
  const matches = !target || (target.kind === 'device' && target.deviceToken === deviceToken);
  const scope = enabled && matches && canSend && deviceToken && commandName
    ? JSON.stringify([widget.id, widget.options, target, deviceToken, commandName])
    : null;
  const [request, setRequest] = useState<T | null>(null);
  const pending = useRef<T | null>(null);
  const actionContext = scope ? actions : undefined;

  useLayoutEffect(() => {
    setRequest(null);
    return () => { pending.current = null; };
  }, [scope, actionContext]);

  const cancel = () => {
    pending.current = null;
    setRequest(null);
  };
  const confirm = () => {
    const reviewed = pending.current;
    if (!reviewed || reviewed !== request) return;
    cancel(); // Consume first, including when the seam refuses or throws synchronously.
    if (scope && actions?.sendCommand && actions.can('command:write')) dispatch(reviewed);
  };
  const submit = (next: T) => {
    if (!enabled) return dispatch(next);
    if (!scope || pending.current) return false;
    pending.current = next;
    setRequest(next);
    return true;
  };
  return {
    submit,
    dialog: scope && request && deviceToken && commandName ? (
      <CommandReviewDialog
        device={deviceToken}
        command={commandLabel && commandLabel !== commandName ? `${commandLabel} (${commandName})` : commandName}
        payload={request.payload}
        parameters={parameters}
        onCancel={cancel}
        onConfirm={confirm}
      />
    ) : null,
  };
}

function CommandReviewDialog({
  device, command, payload, parameters, onCancel, onConfirm,
}: {
  device: string;
  command: string;
  payload: string | undefined;
  parameters: readonly CommandParameter[];
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const strings = commandReviewStrings();
  const title = useId();
  const details = useId();
  const ref = useRef<HTMLDialogElement>(null);
  useLayoutEffect(() => {
    const dialog = ref.current!;
    // A native modal makes the rest of the document inert, takes keyboard focus
    // into the dialog and returns it to the invoking control on close.
    dialog.showModal();
    return () => dialog.close();
  }, []);

  const values = payload === undefined ? [] : Object.entries(JSON.parse(payload) as Record<string, unknown>);
  return (
    <dialog
      ref={ref}
      aria-labelledby={title}
      aria-describedby={details}
      onCancel={(e) => { e.preventDefault(); onCancel(); }}
      style={{
        maxWidth: 'min(28rem, calc(100% - 2rem))', overflowWrap: 'anywhere',
        padding: spaceVar(4), borderRadius: 8, border: `1px solid ${css('border')}`,
        color: css('foreground'), background: css('card'), fontSize: fontVar('md'),
      }}
    >
      <h2 id={title}>{strings.title}</h2>
      <dl id={details} style={{ marginBlock: spaceVar(3) }}>
        <dt>{strings.device}</dt><dd>{device}</dd>
        <dt>{strings.command}</dt><dd>{command}</dd>
        <dt>{strings.values}</dt>
        <dd style={{ whiteSpace: 'pre-wrap' }}>
          {values.length === 0 ? strings.noValues : values.map(([name, value]) => {
            const unit = parameters.find((p) => p.name === name)?.unit;
            return <div key={name}>{name}: {JSON.stringify(value)}{unit ? ` ${unit}` : ''}</div>;
          })}
        </dd>
      </dl>
      <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'end', gap: spaceVar(2) }}>
        <button type="button" onClick={onCancel} style={{
          padding: spaceVar(2), borderRadius: 4, border: `1px solid ${css('border')}`,
          color: css('foreground'), background: css('background'),
        }}>{strings.cancel}</button>
        <button type="button" onClick={onConfirm} style={{
          padding: spaceVar(2), borderRadius: 4, border: `1px solid ${css('primary')}`,
          color: css('primary-foreground'), background: css('primary'),
        }}>{strings.confirm}</button>
      </div>
    </dialog>
  );
}
