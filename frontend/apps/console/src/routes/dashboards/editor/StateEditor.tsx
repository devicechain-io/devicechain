// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from '@/components/ui/button';
import { Input } from '@/components/ui/input';
import { Select, SelectItem } from '@/components/ui/select';
import {
  canPushState, generateWidgetId, isStateDeviceSlot, pruneSlots, widgetStateTarget,
  type DashboardDefinition, type WidgetInstance,
} from '@devicechain/dashboards';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/dashboards';

function withoutTarget(widget: WidgetInstance, target: string): WidgetInstance {
  if (!('pushState' in widget) || widget.pushState !== target) return widget;
  const { pushState: _removed, ...rest } = widget;
  return rest;
}

export default function StateEditor({ board, stateId, choose, commit, selected, changeWidget, preview }: {
  board: DashboardDefinition;
  stateId: string;
  choose: (id: string) => void;
  commit: (board: DashboardDefinition) => void;
  selected: WidgetInstance | null;
  changeWidget: (widget: WidgetInstance) => void;
  preview: () => void;
}) {
  const { t } = useTranslation('dashboards');
  const states = board.states ?? [];
  const current = states.find(({ id }) => id === stateId);
  const deviceSlot = current?.deviceSlot;
  const slots = Object.entries(board.slots ?? {}).filter(([, slot]) => isStateDeviceSlot(slot));
  const ds = selected?.datasource;
  const canBind = ds?.kind === 'device' || (ds?.kind === 'slot' && slots.some(([slot]) => slot === ds.slot));
  const selectedTarget = selected ? widgetStateTarget(selected) : undefined;

  return (
    <section className="flex flex-wrap items-center gap-2 border-b border-border p-2" aria-label={t('states')}>
      <Select ariaLabel={t('stateLayout')} value={current?.id ?? ''} onChange={choose}>
        <SelectItem value="">{t('stateOverview')}</SelectItem>
        {states.map(({ id, name }) => <SelectItem key={id} value={id}>{name}</SelectItem>)}
      </Select>
      <Button size="sm" variant="outline" onClick={() => {
        const id = generateWidgetId();
        commit({ ...board, states: [...states, { id, name: t('stateUntitled'), widgets: [] }] });
        choose(id);
      }}>{t('stateAdd')}</Button>
      {current && <>
        <Input className="w-40" aria-label={t('stateName')} value={current.name}
          onChange={(event) => {
            const name = event.target.value;
            commit({ ...board, states: states.map((state) => state.id === current.id ? { ...state, name } : state) });
          }}
          onBlur={() => {
            if (current.name.trim()) return;
            commit({ ...board, states: states.map((state) => state.id === current.id
              ? { ...state, name: t('stateUntitled') } : state) });
          }} />
        <Select ariaLabel={t('stateDeviceSlot')} value={current.deviceSlot ?? ''}
          onChange={(deviceSlot) => commit(pruneSlots({ ...board, states: states.map((state) => {
            if (state.id !== current.id) return state;
            const { deviceSlot: _previous, ...rest } = state;
            return deviceSlot ? { ...rest, deviceSlot } : rest;
          }) }))}>
          <SelectItem value="">{t('stateNoDeviceSlot')}</SelectItem>
          {slots.map(([slot, spec]) => <SelectItem key={slot} value={slot}>{spec.label || slot}</SelectItem>)}
        </Select>
        <Button size="sm" variant="outline" onClick={() => {
          const remaining = states.filter(({ id }) => id !== current.id).map((state) => ({
            ...state, widgets: state.widgets.map((widget) => withoutTarget(widget, current.id)),
          }));
          const { states: _previous, ...rest } = board;
          commit(pruneSlots({
            ...rest,
            widgets: board.widgets.map((widget) => withoutTarget(widget, current.id)),
            ...(remaining.length ? { states: remaining } : {}),
          }));
          choose('');
        }}>{t('stateDelete')}</Button>
      </>}
      {selected && canPushState(selected) && states.length > 0 &&
        <div className="flex items-center gap-2 text-sm">
          {t('stateWidgetAction')}
          <Select ariaLabel={t('stateWidgetAction')}
            value={states.some(({ id }) => id === selectedTarget) ? (selectedTarget ?? '') : ''}
            onChange={(id) => changeWidget(id ? { ...selected, pushState: id }
              : withoutTarget(selected, selectedTarget ?? ''))}>
            <SelectItem value="">{t('stateNoAction')}</SelectItem>
            {states.map(({ id, name }) => <SelectItem key={id} value={id}>{name || t('stateUntitled')}</SelectItem>)}
          </Select>
        </div>}
      {deviceSlot && selected && canBind && ds &&
        !(ds.kind === 'slot' && ds.slot === deviceSlot) &&
        <Button size="sm" variant="outline" onClick={() => changeWidget({
          ...selected,
          // eslint-disable-next-line i18next/no-literal-string
          datasource: { kind: 'slot', slot: deviceSlot, measurements: ds.measurements, location: ds.location },
        })}>{t('stateUseDeviceSlot')}</Button>}
      {states.length > 0 && <Button size="sm" variant="outline" onClick={preview}>{t('statePreview')}</Button>}
    </section>
  );
}
