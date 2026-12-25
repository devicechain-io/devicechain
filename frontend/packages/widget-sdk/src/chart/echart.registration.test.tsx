// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The option builders emit components (legend, markLine, markArea); ECharts silently ignores
// a key whose component was never registered. These tests render the builders' output through
// a REAL ECharts instance after importing the chart engine (whose module body is what registers
// the components), and read back what the instance actually built -- so removing a component
// from the registration, or a builder dropping the key, fails here.

import type { MeasurementSample } from '@devicechain/dashboards';
import * as echarts from 'echarts/core';
import { SVGRenderer } from 'echarts/renderers';
import { afterEach, describe, expect, it } from 'vitest';

import { buildCompassOption, buildGaugeOption, buildLineOption } from './chart-options';
import type { ChartTheme } from './chart-theme';
// Importing the engine registers its chart types and components (EChart loads this same module
// on demand); the threshold markers are registered by loadThresholdMarkers, exactly as EChart does.
import { loadThresholdMarkers, optionUsesMarkers } from './echart';
import './echart-engine';

echarts.use([SVGRenderer]); // test-only: jsdom has no canvas, SSR+SVG is the real engine without one

const theme: ChartTheme = {
  foreground: '#fff',
  mutedForeground: '#999',
  border: '#333',
  series: ['#c1', '#c2', '#c3', '#c4', '#c5'],
  severity: {
    warning: 'hsl(2, 2%, 2%)',
    minor: 'hsl(3, 3%, 3%)',
    major: 'hsl(4, 4%, 4%)',
    critical: 'hsl(5, 5%, 5%)',
  },
};

const s = (name: string, value: number, time: string): MeasurementSample => ({
  id: `${name}-${time}`,
  deviceToken: 'd',
  eventType: 0,
  occurredTime: time,
  name,
  value,
  classifier: null,
});

const samples = [
  s('temperature', 20, '2026-07-02T10:00:00Z'),
  s('humidity', 50, '2026-07-02T10:00:00Z'),
  s('temperature', 22, '2026-07-02T10:05:00Z'),
  s('humidity', 52, '2026-07-02T10:05:00Z'),
];

let chart: echarts.ECharts | undefined;
afterEach(() => {
  chart?.dispose();
  chart = undefined;
});

function render(option: unknown) {
  chart = echarts.init(null, null, { renderer: 'svg', ssr: true, width: 600, height: 300 });
  chart.setOption(option as echarts.EChartsCoreOption);
  return { chart, svg: chart.renderToSVGString() };
}

describe('ECharts component registration', () => {
  it('draws every registered time-axis bar, including zero, with no bar for a gap', () => {
    const start = Date.parse('2026-11-01T00:00:00.000Z');
    const { svg } = render({
      animation: false,
      xAxis: { type: 'time' },
      yAxis: { type: 'value' },
      series: [{
        type: 'bar',
        itemStyle: { color: '#c04520' },
        barMinHeight: 2,
        data: [[start, 0], [start + 2 * 86_400_000, 4], [start + 3 * 86_400_000, 8]],
      }],
    });
    expect(svg.match(/fill="#c04520"/g)).toHaveLength(3);
  });

  it('draws the compass through the registered gauge: its four points are real text, and the needle is the heading', () => {
    const { chart: c, svg } = render(buildCompassOption(10, theme, { cardinals: ['N', 'E', 'S', 'W'] }));
    // The gauge series is only created when GaugeChart is registered; the labels exist only
    // when the builder asked for them AND the engine drew them.
    expect(c.getOption()).toBeTruthy();
    for (const letter of ['N', 'E', 'S', 'W']) expect(svg).toContain(`>${letter}<`);
    expect(svg).not.toContain('>360<');
  });

  it('draws the legend of a multi-series chart', () => {
    const { chart: c, svg } = render(buildLineOption(samples, theme));
    expect((c as unknown as { getModel(): { getComponent(t: string): unknown } }).getModel().getComponent('legend'), 'the legend component was never created').toBeTruthy();
    // The legend is the only place the series names are drawn as text.
    expect(svg).toContain('temperature');
    expect(svg).toContain('humidity');
  });

  it('the builder sets a legend for several series and none for one', () => {
    expect((buildLineOption(samples, theme) as { legend?: unknown }).legend).toBeTruthy();
    expect((buildLineOption(samples.slice(0, 1), theme) as { legend?: unknown }).legend).toBeUndefined();
  });

  // FIRST in this file, before anything loads the markers: this is the negative control for
  // the two marker tests below, and the proof that the lazy load is what makes them draw.
  it('draws NO markers before loadThresholdMarkers, then draws them on the SAME instance after', async () => {
    const option = buildLineOption(samples, theme, {
      measurements: ['temperature'],
      thresholds: [{ value: 21, level: 'critical' }],
    });
    expect(optionUsesMarkers(option)).toBe(true);
    const { chart: c, svg: before } = render(option);
    expect(before).not.toContain('stroke="hsl(5, 5%, 5%)"');
    await loadThresholdMarkers();
    c.setOption(option as echarts.EChartsCoreOption, { notMerge: true });
    expect(c.renderToSVGString()).toContain('stroke="hsl(5, 5%, 5%)"');
  });

  it('optionUsesMarkers is false for a chart without thresholds and for a gauge', () => {
    expect(optionUsesMarkers(buildLineOption(samples, theme))).toBe(false);
    expect(optionUsesMarkers(buildGaugeOption(1, theme, { thresholds: [{ value: 0, level: 'major' }] }))).toBe(false);
  });

  it('draws a threshold markLine in its severity colour', async () => {
    await loadThresholdMarkers();
    const { svg } = render(
      buildLineOption(samples, theme, {
        measurements: ['temperature'],
        thresholds: [{ value: 21, level: 'critical' }],
      }),
    );
    expect(svg).toContain('stroke="hsl(5, 5%, 5%)"');
    expect(svg).toContain('stroke-dasharray');
  });

  it('draws the threshold band (markArea) and keeps the axis finite', async () => {
    await loadThresholdMarkers();
    const { svg } = render(
      buildLineOption(samples, theme, {
        measurements: ['temperature'],
        thresholds: [{ value: 21, level: 'major' }],
      }),
    );
    expect(svg).toContain('fill="hsla(4, 4%, 4%, 0.14)"');
    expect(svg).not.toMatch(/Infinity|NaN/);
  });

  it('draws the gauge', () => {
    const { svg } = render(buildGaugeOption(42, theme, { thresholds: [{ value: 50, level: 'minor' }] }));
    expect(svg.length).toBeGreaterThan(200);
  });
});

it('keeps wrapped legends above the axis unit and upper tick at 390 to 1920 pixels', () => {
  for (const width of [390, 680, 1366, 1920]) {
    for (const count of [1, 2, 8, 12]) {
      chart?.dispose();
      const height = 300;
      const names = Array.from({ length: count }, (_, i) => `Room ${i + 1}`);
      const unit = count % 2 ? 'kWh' : 'ppm';
      const option = buildLineOption(names.map((name) => s(name, 1600, '2026-07-02T10:05:00Z')), theme,
        { unit, min: 0, max: 1600 }, { width, height });
      chart = echarts.init(null, null, { renderer: 'svg', ssr: true, width, height });
      chart.setOption(option);
      const svg = new DOMParser().parseFromString(chart.renderToSVGString(), 'image/svg+xml');
      const text = [...svg.querySelectorAll('text')];
      const y = (node: SVGTextElement) => Number(node.getAttribute('transform')?.match(/translate\([^ ]+ ([^ )]+)\)/)?.[1]);
      const labels = text.filter((node) => names.includes(node.textContent ?? ''));
      const axisUnit = text.find((node) => node.textContent === unit)!;
      const ticks = text.filter((node) => /^\d[\d,]*$/.test(node.textContent ?? '')).map(y);
      expect(ticks.length).toBeGreaterThan(0);
      expect(y(axisUnit), `${width}px, ${count} series`).toBeLessThan(Math.min(...ticks));
      if (count > 1) {
        expect(labels).toHaveLength(count);
        expect(Math.max(...labels.map(y)) + 12, `${width}px, ${count} series`).toBeLessThan(y(axisUnit));
      }
    }
  }
});
