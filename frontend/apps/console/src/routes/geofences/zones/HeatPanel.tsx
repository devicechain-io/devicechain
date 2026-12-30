// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { X } from 'lucide-react';
import '@/i18n/lazy/zones';
import { AsyncCombobox } from '@/components/ui/async-combobox';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { DateTimePicker } from '@/components/ui/date-time-field';
import { ErrorState } from '@/components/ui/error-state';
import { ErrorBanner } from '@/components/ui/error-banner';
import { FormField } from '@/components/ui/form-field';
import { FormRow } from '@/components/ui/form-row';
import { IconButton } from '@/components/ui/icon-button';
import { NumberField } from '@/components/ui/number-field';
import { getLocalDwellGrid, type LocalDwellGrid } from '@/lib/api/local-dwell';
import type { GeoFence } from '@/lib/api/geofences';
import { searchDevices } from '@/lib/api/pickers';
import { toLocalInput } from '@/routes/device-profiles/backfillRange';
import { errMessage } from '@/routes/common';
import { samePlacement } from '../box';
import { FrameField, useLocalFrames } from '../FrameField';
import { HeatResult } from './HeatResult';
import { MAX_DEVICES, checkHeat, startingArea, type HeatArea, type HeatInput } from './heat';
import { localShapeOf, zoneOf } from './zone';

const ANY_STEP = 'any';
const AREA: { key: keyof HeatArea; label: string }[] = [
  { key: 'minX', label: 'heatMinX' }, { key: 'maxX', label: 'heatMaxX' },
  { key: 'minY', label: 'heatMinY' }, { key: 'maxY', label: 'heatMaxY' },
  { key: 'minZ', label: 'heatMinZ' }, { key: 'maxZ', label: 'heatMaxZ' },
  { key: 'cell', label: 'heatCell' },
];

/** How long up to eight devices spent in each square of a local frame. */
export default function HeatPanel({ entity }: { entity: GeoFence }) {
  const { t } = useTranslation(['zones', 'common']);
  const frames = useLocalFrames();
  const shape = useMemo(() => localShapeOf(entity.kind, entity.geometry), [entity]);
  const outline = useMemo(() => zoneOf(entity.geometry)?.draft, [entity]);
  const [frame, setFrame] = useState(shape?.frame ?? '');
  const [devices, setDevices] = useState<{ token: string; label: string }[]>([]);
  const labels = useRef(new Map<string, string>());
  const [[from, to], setSpan] = useState(() => [new Date(Date.now() - 3_600_000), new Date()].map(toLocalInput));
  const [badFrom, setBadFrom] = useState(false);
  const [badTo, setBadTo] = useState(false);
  const [area, setArea] = useState(() => startingArea(shape?.extent));
  const [answer, setAnswer] = useState<{ key: string; input: HeatInput; grid?: LocalDwellGrid; error?: string } | null>(null);
  const [busy, setBusy] = useState(false);
  const round = useRef(0);
  useEffect(() => () => { round.current++; }, []);

  // A stored shape was drawn where its frame stood then, and its heat map stays there.
  const live = frames.data?.results.find((f) => f.token === frame);
  const own = shape != null && frame === shape.frame;
  const placement = own ? shape.placement : live;
  const moved = own && live != null && !samePlacement(live, shape.placement);

  const checked = checkHeat({ devices: devices.map((d) => d.token), from, to, area, placement });
  const key = JSON.stringify(checked.input ?? null);
  // An answer belongs to its question. Once a choice changes it is gone, and so is a failed one.
  const shown = checked.input && answer?.key === key ? answer : null;

  const run = async () => {
    if (!checked.input) return;
    const [mine, input] = [++round.current, checked.input];
    setBusy(true);
    setAnswer(null);
    try {
      const grid = await getLocalDwellGrid(input);
      if (round.current === mine) setAnswer({ key, input, grid });
    } catch (err) {
      if (round.current === mine) setAnswer({ key, input, error: errMessage(err) });
    } finally {
      if (round.current === mine) setBusy(false);
    }
  };

  return (
    <div className="space-y-6">
      <div className="space-y-4 rounded-lg border bg-card p-4">
        <p className="text-sm text-muted-foreground">{t('heatHelp')}</p>
        {frames.error && <ErrorBanner message={frames.error} />}
        <FormRow>
          <FrameField id="heat-frame" value={frame} frames={frames.data?.results} kept={shape?.frame} help={t(moved ? 'heatFrameMoved' : 'heatFrameHelp')} onChange={setFrame} />
          <FormField label={t('heatDevices')} htmlFor="heat-device" description={t('heatDevicesHelp', { max: MAX_DEVICES })}>
            <AsyncCombobox
              id="heat-device"
              value=""
              placeholder={t('heatAddDevice')}
              disabled={devices.length >= MAX_DEVICES}
              search={async (text) => {
                const page = await searchDevices(text);
                page.options.forEach((o) => labels.current.set(o.value, o.label ?? o.value));
                return page;
              }}
              onChange={(token) => {
                if (token && !devices.some((d) => d.token === token)) setDevices([...devices, { token, label: labels.current.get(token) ?? token }]);
              }}
            />
          </FormField>
        </FormRow>
        {devices.length > 0 && (
          <ul className="flex flex-wrap gap-2" aria-label={t('heatDevices')}>
            {devices.map((d) => (
              <li key={d.token}>
                <Badge variant="secondary" className="gap-1 pe-1 font-medium">
                  {d.label}
                  <IconButton size="xs" label={t('common:removeItem', { label: d.label })} onClick={() => setDevices(devices.filter((o) => o !== d))}><X size={12} /></IconButton>
                </Badge>
              </li>
            ))}
          </ul>
        )}
        <FormRow>
          <FormField label={t('heatFrom')} htmlFor="heat-from">
            <DateTimePicker id="heat-from" required value={from} onChange={(v) => setSpan([v, to])} onInvalidChange={setBadFrom} />
          </FormField>
          <FormField label={t('heatTo')} htmlFor="heat-to">
            <DateTimePicker id="heat-to" required value={to} onChange={(v) => setSpan([from, v])} onInvalidChange={setBadTo} />
          </FormField>
        </FormRow>
        <div className="grid grid-cols-2 gap-3 sm:grid-cols-4">
          {AREA.map(({ key: field, label }) => (
            <FormField key={field} label={t(label)} htmlFor={`heat-${field}`}>
              <NumberField id={`heat-${field}`} value={area[field]} step={ANY_STEP} emptyOnInvalid onValueChange={(text) => setArea({ ...area, [field]: text })} />
            </FormField>
          ))}
        </div>
        <div className="flex flex-wrap items-center gap-3">
          <Button onClick={run} loading={busy} disabled={busy || !checked.input || badFrom || badTo}>{t('heatShow')}</Button>
          {checked.problem && <p className="text-xs text-muted-foreground" data-testid="heat-problem">{t(`heatProblem_${checked.problem}`)}</p>}
        </div>
      </div>
      {shown?.error && <ErrorState description={shown.error} onRetry={run} />}
      {shown?.grid && <HeatResult input={shown.input} grid={shown.grid} outline={own ? outline : undefined} />}
    </div>
  );
}
