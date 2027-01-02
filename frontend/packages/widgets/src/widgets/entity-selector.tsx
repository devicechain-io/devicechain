// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// entity-selector — a flat picker that re-points a target slot's binding (ADR-039 selection
// amendment). It is the authored companion to the alarm-originator drill: the viewer chooses
// WHICH entity a slot binds to, and every widget bound to that slot (and its scoped children,
// via the cascade) follows. Two shapes, both from `options.selectionTarget`:
//   • target is a SCOPED child slot → a member picker (which thermostat within the building).
//   • target is a ROOT slot          → a context picker (which building the dashboard shows).
// The candidate set comes from the ambient provider (useCandidates), which the host computes
// from the target slot's scope; the pick fires the ambient select() callback. Inert (a muted
// hint) wherever selection isn't wired — edit mode, preview, a read-only embedder.

import { selectionStrings } from '../selection-strings';
import type { SlotBinding } from '@devicechain/dashboards';
import { useEffect, useState, type CSSProperties } from 'react';

import {
  css,
  fontVar,
  optString,
  useCandidates,
  useWidgetSelect,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';
import { Select } from '../controls/select';


// A binding's stable option value — the device token or the anchor's target token. Used as
// the <option> value (not the array index) so the control's value survives a re-fetch that
// reorders/replaces candidates.
function tokenOf(b: SlotBinding): string {
  return b.kind === 'device' ? b.deviceToken : b.anchor.targetToken;
}

const control: CSSProperties = {
  width: '100%',
  fontSize: fontVar('md'),
  // 8px above and below the name, less in a row too low for that (one row on a phone): the padding
  // gives way, so the control's lower edge is never cut. `cqh` is the frame's content column.
  padding: 'clamp(1px, calc((100cqh - 1lh - 2px) / 2), 8px) 10px',
  borderRadius: 6,
  border: `1px solid ${css('border')}`,
  background: css('background'),
  color: css('foreground'),
};

const hint: CSSProperties = {
  fontSize: fontVar('sm'),
  color: css('muted-foreground'),
};

export function EntitySelector({ widget }: WidgetProps<null>) {
  const select = useWidgetSelect();
  const target = optString(widget.options, 'selectionTarget');
  const { candidates, loading, error, wired } = useCandidates(target);
  const title = optString(widget.options, 'title');

  // Optimistic pick: hold the just-chosen token so the control reflects the choice
  // immediately — through the (on a scoped dashboard, two-hop) async re-resolve — rather
  // than snapping back to the prior selection until the refetch settles. Cleared once the
  // fetched candidates reflect it, or it is no longer offered (the pick was dropped).
  const [pending, setPending] = useState<string | null>(null);
  const selected = candidates.find((c) => c.selected);
  const selectedToken = selected ? tokenOf(selected.binding) : '';
  useEffect(() => {
    if (pending !== null && (selectedToken === pending || !candidates.some((c) => tokenOf(c.binding) === pending))) {
      setPending(null);
    }
  }, [candidates, selectedToken, pending]);

  // Inert wherever selection isn't wired (no select callback OR no candidate provider) or no
  // target slot is authored — the picker would drive nothing, so show a muted explanation.
  const inert = !select || !target || !wired;
  const value = pending ?? selectedToken;

  const onChange = (token: string) => {
    if (!token) return; // the disabled placeholder ('') — nothing to select
    const candidate = candidates.find((c) => tokenOf(c.binding) === token);
    if (select && target && candidate) {
      setPending(token);
      select({ slot: target, binding: candidate.binding });
    }
  };

  return (
    <WidgetFrame title={title}>
      <div
        style={{
          display: 'flex',
          flexDirection: 'column',
          gap: 8,
          height: '100%',
          boxSizing: 'border-box',
          overflow: 'auto',
        }}
      >
        {inert ? (
          <span style={hint}>
            {select && target ? selectionStrings().selectionUnavailable : select ? selectionStrings().noTarget : selectionStrings().liveSelection}
          </span>
        ) : (
          <>
            <Select
              style={{ ...control, opacity: loading ? 0.6 : 1 }}
              value={value}
              disabled={candidates.length === 0}
              onValueChange={onChange}
              aria-label={title || selectionStrings().selectTarget(target)}
              placeholder={loading ? selectionStrings().loading : candidates.length === 0 ? selectionStrings().noOptions : selectionStrings().select}
              options={candidates.map((c) => ({ value: tokenOf(c.binding), label: c.label }))}
            />
            {error ? <span style={hint}>{selectionStrings().optionsFailed}</span> : null}
          </>
        )}
      </div>
    </WidgetFrame>
  );
}
