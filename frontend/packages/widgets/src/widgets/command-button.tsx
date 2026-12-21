// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// command-button — issue a device command from the dashboard and watch its delivery
// lifecycle (command-delivery). The console bakes a command definition into the widget's
// options at author time (its name + parameterSchema); this renders a typed form from
// that schema, issues via the action seam (gated on command:write), and shows the recent
// commands for the target device with live status (QUEUED → SENT →
// SUCCESSFUL / FAILED …), so an operator can see whether a command was acted on rather
// than only that it was sent. Bound through the hub's control channel, so it renders identically from live
// data or the synthetic preview source.
//
// The baked schema is a SNAPSHOT taken when the author picked the command: a later edit
// to the profile's command definition (a changed schema, or a deleted command) leaves
// this widget's form stale until the author re-picks it. That's acceptable — dashboards
// are opaque snapshots — and a since-removed command fails visibly at the delivery
// boundary (the server validates device existence and JSON); it isn't silently wrong.

import type { CommandDispatch, CommandParameter } from '@devicechain/dashboards';
import { useEffect, useMemo, useRef, useState, type CSSProperties } from 'react';

import {
  type CommandStreamState,
  css,
  fontVar,
  formatDateTime,
  optBoolean,
  optString,
  useWidgetTimeZone,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { commandStatusInk, commandStatusLabel } from './command-status';
import { commandStrings } from '../command-strings';
import { useCommandReview } from '../command-review';
import { CommandActualState } from '../command-actual-state';
import { CommandAttempt } from '../command-attempt';
import {
  buildPayload,
  defaultValues,
  isScalar,
  parseBool,
  parseParameterSchema,
  validateParams,
} from './command-params';
import { Button } from '../controls/base';
import { CheckField, TextField } from '../controls/base';
import { isNumericText, NumberField } from '../controls/number-field';
import { Select } from '../controls/select';

export function CommandButton({ widget, data, actions }: WidgetProps<CommandStreamState>) {
  const strings = commandStrings();
  const commandName = optString(widget.options, 'commandName');
  const commandLabel = optString(widget.options, 'commandLabel') ?? commandName;
  const parameterSchema = optString(widget.options, 'parameterSchema') ?? null;

  const params = useMemo(() => parseParameterSchema(parameterSchema), [parameterSchema]);
  // A stable key over the configured command: reset the form when the author repoints
  // the widget at a different command (or edits its schema).
  const schemaKey = `${commandName ?? ''}::${parameterSchema ?? ''}`;

  const [values, setValues] = useState<Record<string, string>>(() => defaultValues(params));
  const [errors, setErrors] = useState<Record<string, string>>({});
  const [pending, setPending] = useState(false);
  const [sendError, setSendError] = useState<string | null>(null);
  const [sentToken, setSentToken] = useState<string | null>(null);
  // Bumped whenever the configured command changes; an in-flight send captures the
  // current value and drops its result if it settles after a repoint (so command A's
  // dispatch token/error can't land under a freshly-configured command B).
  const sendGen = useRef(0);

  // Reset the form to the schema's defaults whenever the configured command changes.
  // The unanswered submission's token, reused when the operator retries it (see CommandAttempt).
  const [attempt] = useState(() => new CommandAttempt());

  useEffect(() => {
    sendGen.current += 1;
    attempt.reset();
    setValues(defaultValues(params));
    setErrors({});
    setSendError(null);
    setSentToken(null);
    // params is derived from schemaKey; keying on schemaKey avoids re-running on an
    // equal-but-new params array reference.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [schemaKey]);

  const canWrite = actions?.can('command:write') ?? false;
  const hasSeam = typeof actions?.sendCommand === 'function';
  // A viewer the host KNOWS lacks command:write (a host supplied the seam and said no) is not
  // offered the control. A mount with no seam at all (a preview, the widget gallery) still shows
  // the form, disabled, so the author can see what the widget looks like.
  const denied = !!actions && !canWrite;
  const deviceToken = data.deviceToken;
  // The form is operable only when the viewer may write AND the runtime supplies the send
  // seam; a read-only mount shows the form disabled. Sending additionally needs a bound
  // target device and a configured command.
  const formDisabled = !canWrite || !hasSeam || pending;
  const canSend = !formDisabled && !!deviceToken && !!commandName;

  const setField = (name: string, value: string) => {
    setValues((prev) => ({ ...prev, [name]: value }));
    // Clear a field's error as the operator edits it.
    setErrors((prev) => (prev[name] ? { ...prev, [name]: '' } : prev));
    setSendError(null);
  };

  const dispatchCommand = ({ payload }: { payload: string | undefined }) => {
    if (!deviceToken || !commandName || !actions?.sendCommand) return false;
    const gen = sendGen.current; // capture: drop the result if the command is repointed mid-flight
    setPending(true);
    setSendError(null);
    // Call synchronously so a dispatch is observable, but guard a synchronous throw so a
    // misbehaving seam can't leave the button stuck-disabled.
    const token = attempt.token(deviceToken, commandName, payload);
    let promise: Promise<CommandDispatch>;
    try {
      promise = actions.sendCommand(deviceToken, commandName, payload, { token });
    } catch {
      setSendError(strings.sendFailed);
      setPending(false);
      return true;
    }
    promise
      .then((dispatch) => {
        // A definite answer ends this submission; a thrown error (below) does not, because the
        // command may exist and a retry must carry the same token for the server to dedupe it.
        attempt.answered(token);
        if (gen !== sendGen.current) return;
        // 🔴 A REFUSAL IS SHOWN, A FAILURE IS NOT. The server decided this command was
        // wrong and said why in client-safe terms (an unknown command for this device, a
        // parameter that violates the schema, the tenant's held-command ceiling) — that
        // reason is the whole point of the answer, and an operator can act on it. A
        // thrown error, below, is an availability failure: it says nothing about the
        // command, and its text is internal, so it gets one fixed message instead.
        if (dispatch.status === 'rejected') {
          setSendError(dispatch.reason);
          return;
        }
        setSentToken(dispatch.token);
      })
      .catch(() => {
        if (gen === sendGen.current) setSendError(strings.sendFailed);
      })
      .finally(() => {
        if (gen === sendGen.current) setPending(false);
      });
    return true;
  };
  const review = useCommandReview({
    enabled: optBoolean(widget.options, 'confirmBeforeSend'),
    widget, deviceToken, commandName, commandLabel, actions, canSend, parameters: params, dispatch: dispatchCommand,
  });
  const send = () => {
    if (!canSend) return;
    const found = validateParams(params, values);
    for (const param of params) {
      const value = values[param.name];
      if (!param.enum?.length && (param.dataType === 'INT' || param.dataType === 'DOUBLE') && value && !isNumericText(value)) {
        found[param.name] = strings.number;
      }
    }
    const active = Object.fromEntries(Object.entries(found).filter(([, v]) => v));
    if (Object.keys(active).length > 0) {
      setErrors(active);
      return;
    }
    review.submit({ payload: buildPayload(params, values) });
  };

  return (
    <WidgetFrame title={optString(widget.options, 'title')}>
      {/* A short widget (its minimum is two rows, and a cell on a phone is ~56 px) scrolls the
          form down rather than cutting off the send button or the line explaining why it is off. */}
      <div style={{ display: 'flex', flexDirection: 'column', height: '100%', gap: 10, overflowY: 'auto' }}>
        <CommandActualState />
        {review.dialog}
        {!commandName ? (
          <div style={{ ...hint, margin: 'auto' }}>{strings.noCommand}</div>
        ) : denied ? (
          // A viewer without command:write is not offered the control at all: a form and a
          // Send button that can never work read as a broken board. The reason stands in its
          // place, and the delivery history (read-only) stays.
          <>
            <div role="note" style={{ ...hint, flexShrink: 0 }}>
              {strings.noPermission}
            </div>
            <CommandHistory commands={data.commands} sentToken={sentToken} loading={data.loading} error={data.error} />
          </>
        ) : (
          <>
            {/* Typed parameter form. */}
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8, flexShrink: 0 }}>
              {params.map((param) =>
                isScalar(param) ? (
                  <ParamField
                    key={param.name}
                    widgetId={widget.id}
                    param={param}
                    value={values[param.name] ?? ''}
                    error={errors[param.name]}
                    disabled={formDisabled}
                    onChange={(v) => setField(param.name, v)}
                  />
                ) : (
                  // A structured (OBJECT) parameter isn't form-editable. A REQUIRED one
                  // blocks sending (validateParams flags it); flag that in the note.
                  <div key={param.name} style={{ ...hint, color: param.required ? commandStatusInk('FAILED') : css('muted-foreground') }}>
                    {param.name}: {strings.structuredHint(!!param.required)}
                  </div>
                ),
              )}

              <Button
                type="button"
                style={{ ...sendButton, opacity: canSend ? 1 : 0.55, cursor: canSend ? 'pointer' : 'not-allowed' }}
                disabled={!canSend}
                aria-busy={pending}
                onClick={send}
              >
                {pending ? strings.sending : strings.send(commandLabel ?? '')}
              </Button>

              {!canWrite ? (
                <div style={hint}>{strings.noPermission}</div>
              ) : !hasSeam ? (
                <div style={hint}>{strings.noSeam}</div>
              ) : !deviceToken ? (
                <div style={hint}>{strings.noDevice}</div>
              ) : null}
              {sendError ? (
                <div role="alert" style={{ ...hint, color: commandStatusInk('FAILED') }}>
                  {sendError}
                </div>
              ) : null}
            </div>

            {/* Recent-command history with live delivery status. */}
            <CommandHistory commands={data.commands} sentToken={sentToken} loading={data.loading} error={data.error} />
          </>
        )}
      </div>
    </WidgetFrame>
  );
}

// ── Parameter field ──────────────────────────────────────────────────────

function ParamField({
  widgetId,
  param,
  value,
  error,
  disabled,
  onChange,
}: {
  widgetId: string;
  param: CommandParameter;
  value: string;
  error?: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  // Scope the input id to the widget so two command-buttons sharing a parameter name
  // don't produce duplicate DOM ids (which would misdirect a label click to the first).
  const labelId = `cmd-${widgetId}-${param.name}`;
  const unit = param.unit ? ` (${param.unit})` : '';
  return (
    <label htmlFor={labelId} style={{ display: 'flex', flexDirection: 'column', gap: 3 }}>
      <span style={{ fontSize: fontVar('sm'), color: css('muted-foreground') }}>
        {param.name}
        {unit}
        {param.required ? <span style={{ color: commandStatusInk('FAILED') }}> *</span> : null}
      </span>
      <ParamInput id={labelId} param={param} value={value} disabled={disabled} onChange={onChange} />
      {error ? (
        <span style={{ fontSize: fontVar('xs'), color: commandStatusInk('FAILED') }}>{error}</span>
      ) : null}
    </label>
  );
}

function ParamInput({
  id,
  param,
  value,
  disabled,
  onChange,
}: {
  id: string;
  param: CommandParameter;
  value: string;
  disabled: boolean;
  onChange: (value: string) => void;
}) {
  // An enum (of any data type) → a select; a boolean → a checkbox; a number → a numeric
  // input with the declared bounds; everything else → text.
  if (param.enum && param.enum.length > 0) {
    return (
      <Select id={id} style={inputStyle} value={value} disabled={disabled} onValueChange={onChange}
        options={[...(!param.required ? [{ value: '', label: '—' }] : []),
          ...param.enum.map((option) => ({ value: option, label: option }))]} />
    );
  }
  if (param.dataType === 'BOOLEAN') {
    return (
      <CheckField
        id={id}
        style={{ width: 16, height: 16 }}
        checked={parseBool(value)}
        disabled={disabled}
        onChange={(e) => onChange(e.target.checked ? 'true' : 'false')}
      />
    );
  }
  const numeric = param.dataType === 'INT' || param.dataType === 'DOUBLE';
  if (numeric) return <NumberField id={id} style={inputStyle} value={value} disabled={disabled}
    min={param.minValue ?? undefined} max={param.maxValue ?? undefined}
    step={param.dataType === 'INT' ? 1 : undefined} placeholder={param.default ?? undefined}
    onValueChange={onChange} />;
  return (
    <TextField
      id={id}
      style={inputStyle}
      value={value}
      disabled={disabled}
      placeholder={param.default ?? undefined}
      onChange={(e) => onChange(e.target.value)}
    />
  );
}

// ── History ────────────────────────────────────────────────────────────────

function CommandHistory({
  commands,
  sentToken,
  loading,
  error,
}: {
  commands: CommandStreamState['commands'];
  sentToken: string | null;
  loading: boolean;
  error: unknown;
}) {
  // An error is shown inline here (not by replacing the whole widget) so a transient poll
  // blip never tears down the still-usable send form. Last-good rows stay on screen when
  // present; only an empty-and-errored history shows the notice.
  const empty = commands.length === 0;
  const strings = commandStrings();
  const timeZone = useWidgetTimeZone();
  return (
    <div
      style={{
        flex: 1,
        minHeight: 0,
        overflow: 'auto',
        borderTop: `1px solid ${css('border')}`,
        paddingTop: 6,
      }}
    >
      {empty ? (
        <div style={{ ...hint, textAlign: 'center', color: error ? commandStatusInk('FAILED') : css('muted-foreground') }}>
          {error ? strings.historyFailed : loading ? strings.loading : strings.empty}
        </div>
      ) : (
        <ul style={{ listStyle: 'none', margin: 0, padding: 0, display: 'flex', flexDirection: 'column', gap: 4 }}>
          {commands.map((command) => (
            <li
              key={command.token}
              style={{
                display: 'flex',
                alignItems: 'center',
                gap: 8,
                fontSize: fontVar('sm'),
                // Highlight the command just issued from this widget.
                fontWeight: command.token === sentToken ? 600 : 400,
              }}
            >
              <StatusBadge status={command.status} />
              <span style={{ color: css('foreground'), whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>
                {command.name}
              </span>
              <span style={{ marginLeft: 'auto', color: css('muted-foreground'), whiteSpace: 'nowrap' }}>
                {formatDateTime(command.queuedTime, timeZone)}
              </span>
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}

function StatusBadge({ status }: { status: string }) {
  const color = commandStatusInk(status);
  return (
    <span
      style={{
        display: 'inline-flex',
        alignItems: 'center',
        gap: 4,
        flexShrink: 0,
        fontSize: fontVar('xs'),
        fontWeight: 600,
        color,
      }}
    >
      <span aria-hidden="true" style={{ width: 7, height: 7, borderRadius: '50%', background: color }} />
      {commandStatusLabel(status)}
    </span>
  );
}

// ── styles / helpers ─────────────────────────────────────────────────────

const hint: CSSProperties = { fontSize: fontVar('xs'), color: css('muted-foreground') };

const inputStyle: CSSProperties = {
  width: '100%',
  boxSizing: 'border-box',
  padding: '4px 8px',
  fontSize: fontVar('md'),
  borderRadius: 4,
  border: `1px solid ${css('border')}`,
  background: css('background'),
  color: css('foreground'),
};

const sendButton: CSSProperties = {
  padding: '6px 12px',
  fontSize: fontVar('md'),
  fontWeight: 600,
  borderRadius: 4,
  border: 'none',
  background: css('primary'),
  color: css('background'),
  marginTop: 2,
};
