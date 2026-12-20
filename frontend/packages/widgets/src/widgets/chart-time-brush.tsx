// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from '../controls/base';
import { Slider } from '../controls/slider';
import { MIN_ABSOLUTE_SPAN_SECONDS, rangeEnd, type TimeRangeState } from '@devicechain/dashboards';
import { fontVar, formatDateTime, spaceVar, useWidgetTimeZone } from '@devicechain/widget-sdk';
import { EChart, useChartTheme, type EChartOption } from '@devicechain/widget-sdk/echarts';
import { useRef, useState } from 'react';

import type { TimeRangeControls } from '../time-range-bar';
import { incidentStrings } from './incident-strings';

interface Selection {
  min: number;
  max: number;
  from: number;
  to: number;
}

export interface ChartTimeBrushProps {
  option: EChartOption;
  range: TimeRangeState;
  apply: TimeRangeControls['setAbsolute'];
}

export function ChartTimeBrush({ option, range, apply }: ChartTimeBrushProps) {
  const [selection, setSelection] = useState<Selection>();
  const [invalid, setInvalid] = useState(false);
  const openButton = useRef<HTMLButtonElement>(null);
  const theme = useChartTheme();
  const zone = useWidgetTimeZone();
  const words = incidentStrings();
  const fromText = selection && formatDateTime(new Date(selection.from * 1000).toISOString(), zone);
  const toText = selection && formatDateTime(new Date(selection.to * 1000).toISOString(), zone);
  const { series = [], xAxis } = option as {
    series?: Array<{ markArea?: { data?: unknown[] } }>;
    xAxis?: object;
  };
  const first = series[0];
  const selectedOption: EChartOption = selection && first ? {
    ...option,
    xAxis: { ...xAxis, min: selection.min * 1000, max: selection.max * 1000 },
    series: [{
      ...first,
      markArea: {
        ...first.markArea,
        silent: true,
        data: [
          ...(first.markArea?.data ?? []),
          [{ xAxis: selection.from * 1000, itemStyle: { color: theme.series[0], opacity: 0.16 } }, { xAxis: selection.to * 1000 }],
        ],
      },
    }, ...series.slice(1)],
  } : range.absolute ? { ...option, xAxis: { ...xAxis, min: range.absolute.fromMs, max: range.absolute.toMs } } : option;

  function open() {
    const max = Math.floor(rangeEnd(range, Date.now()) / 1000);
    const min = max - range.spanSeconds;
    setSelection({ min, max, from: min, to: max });
    setInvalid(false);
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', height: '100%' }}>
      {/* The chart gives way to the controls: a canvas taller than a short cell is clipped, not laid over the button. */}
      <div style={{ flex: 1, minHeight: 0, overflow: 'hidden' }}><EChart option={selectedOption} /></div>
      <div style={{ flex: 'none', position: 'relative', padding: spaceVar(1), fontSize: fontVar('sm') }}>
        <Button type="button" ref={openButton} onClick={open} aria-expanded={Boolean(selection)}>{words.brush}</Button>
        {selection && (
          <div role="group" aria-label={words.brush}>
            <label style={{ display: 'flex', flexWrap: 'wrap', gap: spaceVar(1) }}>
              {words.from}
              <Slider aria-label={words.from} min={selection.min} max={selection.to - MIN_ABSOLUTE_SPAN_SECONDS}
                value={selection.from} aria-valuetext={fromText}
                onValueChange={(from) => setSelection({ ...selection, from })} />
              <span aria-hidden="true">{fromText}</span>
            </label>
            <label style={{ display: 'flex', flexWrap: 'wrap', gap: spaceVar(1) }}>
              {words.to}
              <Slider aria-label={words.to} min={selection.from + MIN_ABSOLUTE_SPAN_SECONDS} max={selection.max}
                value={selection.to} aria-valuetext={toText}
                onValueChange={(to) => setSelection({ ...selection, to })} />
              <span aria-hidden="true">{toText}</span>
            </label>
            <Button type="button" onClick={() => {
              if (apply(selection.from * 1000, selection.to * 1000) !== undefined) {
                setInvalid(true);
                return;
              }
              setSelection(undefined);
            }}>{words.apply}</Button>{' '}
            <Button type="button" onClick={() => { setSelection(undefined); openButton.current?.focus(); }}>{words.cancel}</Button>
            {invalid && <div role="alert">{words.invalid}</div>}
          </div>
        )}
      </div>
    </div>
  );
}
