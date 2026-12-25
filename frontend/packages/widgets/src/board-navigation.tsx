// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from './controls/base';
import { Select } from './controls/select';
import { isValidToken } from '@devicechain/client';
import type { BoardTarget, SlotDefinition, WidgetInstance } from '@devicechain/dashboards';
import { widgetStateTarget } from '@devicechain/dashboards';
import { css, fontVar, optString, spaceVar, useCandidates, useWidgetSelect, viewerLocale } from '@devicechain/widget-sdk';
import { createContext, useContext, useId } from 'react';


export const OpenBoardContext = createContext<((target: BoardTarget) => void) | undefined>(undefined);
export const PushStateContext = createContext<{ label: string; open: (id: string, token: string) => void } | undefined>(undefined);

export function useDeviceNavigation(widget: WidgetInstance): { run: (deviceToken: string) => void; label: string } | undefined {
  const open = useContext(OpenBoardContext);
  const push = useContext(PushStateContext);
  const state = widgetStateTarget(widget);
  if (push && state) return { run: (token) => push.open(state, token), label: push.label };
  const boardToken = optString(widget.options, 'openBoard');
  const slot = optString(widget.options, 'openBoardSlot')?.trim();
  if (!open || !boardToken || !isValidToken(boardToken) || !slot) return undefined;
  return { label: openBoardLabel(), run: (deviceToken) => {
    if (isValidToken(deviceToken)) open({ boardToken, slot, deviceToken });
  } };
}

export function openBoardLabel() {
  switch (viewerLocale()?.toLowerCase().split('-')[0]) {
    case 'es': return 'Abrir panel';
    case 'zh': return '打开仪表板';
    case 'de': return 'Dashboard öffnen';
    default: return 'Open board';
  }
}

// The picker's own words: the entity selector's catalog stays with that lazy widget, so this eager
// component does not pull it into the first download.
function pickerWords() {
  switch (viewerLocale()?.toLowerCase().split('-')[0]) {
    case 'es': return { loading: 'Cargando…', noOptions: 'No hay opciones', select: 'Seleccionar…', optionsFailed: 'No se pudieron cargar las opciones.' };
    case 'zh': return { loading: '正在加载…', noOptions: '暂无选项', select: '请选择…', optionsFailed: '无法加载选项。' };
    case 'de': return { loading: 'Wird geladen…', noOptions: 'Keine Optionen', select: 'Auswählen…', optionsFailed: 'Optionen konnten nicht geladen werden.' };
    default: return { loading: 'Loading…', noOptions: 'No options', select: 'Select…', optionsFailed: 'Couldn’t load options.' };
  }
}

export function OpenBoardButton({ open, label }: { open: () => void; label: string }) {
  return <Button type="button" onClick={open}>{label}</Button>;
}

export function BoardDevicePicker({ name, slot }: { name: string; slot: SlotDefinition }) {
  const id = useId();
  const select = useWidgetSelect();
  const { candidates, loading, error } = useCandidates(name);
  const devices = candidates.flatMap(({ binding, label, selected }) =>
    binding.kind === 'device' ? [{ token: binding.deviceToken, label, selected }] : []);
  const words = pickerWords();
  return (
    <div style={{ display: 'inline-flex', alignItems: 'center', gap: spaceVar(2), fontSize: fontVar('sm') }}>
      <label htmlFor={id}>{slot.label || name}</label>
      <Select id={id}
        style={{ color: css('foreground'), background: css('background') }}
        disabled={loading || devices.length === 0}
        value={devices.find((device) => device.selected)?.token ?? ''}
        onValueChange={(value) => {
          const device = devices.find(({ token }) => token === value);
          if (device) select?.({ slot: name, binding: { kind: 'device', deviceToken: device.token } });
        }}
        placeholder={loading ? words.loading : devices.length === 0 ? words.noOptions : words.select}
        options={devices.map(({ token, label }) => ({ value: token, label }))}
      />
      {error ? <span role="status">{words.optionsFailed}</span> : null}
    </div>
  );
}
