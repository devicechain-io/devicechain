// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from './controls/base';
import { Modal } from './controls/modal';
import { formatUnit, type CommandParameter, type WidgetActions, type WidgetInstance } from '@devicechain/dashboards';
import { css, fontVar, spaceVar } from '@devicechain/widget-sdk';
import { useContext, useId, useLayoutEffect, useRef, useState } from 'react';

import { CommandHostActionsContext } from './command-attempt';
import { commandReviewStrings } from './command-review-strings';

type Payload = { payload: string | undefined };

export function useCommandReview<T extends Payload>({
  enabled, widget, deviceToken, commandName, commandLabel, actions, actionScope, canSend, parameters, dispatch,
}: {
  enabled: boolean;
  widget: WidgetInstance;
  deviceToken: string | null;
  commandName?: string;
  commandLabel?: string;
  actions?: WidgetActions;
  actionScope: object;
  canSend: boolean;
  parameters: readonly CommandParameter[];
  dispatch: (request: T) => boolean;
}) {
  // The command stream can still hold the previous device's snapshot on the first
  // render after a slot changes. A review must match the current resolved selector.
  const target = widget.datasource;
  const matches = !target || (target.kind === 'device' && target.deviceToken === deviceToken);
  const scope = enabled && matches && deviceToken && commandName
    ? JSON.stringify([widget.id, widget.options, target, deviceToken, commandName])
    : null;
  const host = useContext(CommandHostActionsContext) ?? actions;
  const [request, setRequest] = useState<T | null>(null);
  const pending = useRef<{
    request: T;
    send: NonNullable<WidgetActions['sendCommand']>;
  } | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  // A review belongs to the resolved target and the action context that opened it.
  // Re-creating a wrapper around the same send callback leaves that context intact.
  useLayoutEffect(() => {
    setRequest(null);
    setNotice(null);
    return () => { pending.current = null; };
  }, [scope, actionScope]);

  const cancel = () => {
    pending.current = null;
    setRequest(null);
    setNotice(null);
  };
  const confirm = () => {
    const reviewed = pending.current;
    if (!reviewed || reviewed.request !== request) return;
    if (!scope || !actions?.sendCommand || reviewed.send !== host?.sendCommand) {
      cancel();
      return;
    }
    if (!actions.can('command:write')) {
      // Permission was lost while the review was open: say so rather than closing silently.
      setNotice(commandReviewStrings().permissionLost);
      return;
    }
    cancel(); // Consume first, including when the seam refuses or throws synchronously.
    dispatch(reviewed.request);
  };
  const submit = (next: T) => {
    if (!enabled) return dispatch(next);
    const send = host?.sendCommand;
    if (!scope || !canSend || !send || pending.current) return false;
    pending.current = { request: next, send };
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
        notice={notice}
        onCancel={cancel}
        onConfirm={confirm}
      />
    ) : null,
  };
}

function CommandReviewDialog({
  device, command, payload, parameters, notice, onCancel, onConfirm,
}: {
  device: string;
  command: string;
  payload: string | undefined;
  parameters: readonly CommandParameter[];
  notice: string | null;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  const strings = commandReviewStrings();
  const title = useId();
  const details = useId();

  const values = payload === undefined ? [] : Object.entries(JSON.parse(payload) as Record<string, unknown>);
  return (
    <Modal
      aria-labelledby={title}
      aria-describedby={details}
      onDismiss={onCancel}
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
            const unit = formatUnit(parameters.find((p) => p.name === name)?.unit);
            return <div key={name}>{name}: {JSON.stringify(value)}{unit ? ` ${unit}` : ''}</div>;
          })}
        </dd>
      </dl>
      {notice ? <div role="alert" style={{ marginBottom: spaceVar(2) }}>{notice}</div> : null}
      <div style={{ display: 'flex', flexWrap: 'wrap', justifyContent: 'end', gap: spaceVar(2) }}>
        <Button type="button" onClick={onCancel} style={{
          padding: spaceVar(2), borderRadius: 4, border: `1px solid ${css('border')}`,
          color: css('foreground'), background: css('background'),
        }}>{strings.cancel}</Button>
        <Button type="button" onClick={onConfirm} style={{
          padding: spaceVar(2), borderRadius: 4, border: `1px solid ${css('primary')}`,
          color: css('primary-foreground'), background: css('primary'),
        }}>{strings.confirm}</Button>
      </div>
    </Modal>
  );
}
