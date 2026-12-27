// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0


// The chart of one aggregate_measurements result: one metric at a time, because metrics have
// their own units and a chart has one axis.
const MAX_POINTS = 1000; // the tool's own limit
const MAX_TABLE = 100;
const MAX_METRICS = 12;
const DAY = 86400000;
const STEPS = [60000, 300000, 900000, 1800000, 3600000, 7200000, 10800000, 21600000, 43200000, DAY, 2 * DAY, 7 * DAY, 14 * DAY, 30 * DAY, 90 * DAY, 365 * DAY];

const metricsOf = (data) => {
  const metrics = new Map();
  for (const b of data.buckets) {
    const name = b.untrusted && b.untrusted.name;
    const key = name ? name.value : '';
    if (!metrics.has(key)) metrics.set(key, { name, unit: null, buckets: [] });
    metrics.get(key).buckets.push({ ...b, start: Date.parse(b.bucketStart) });
  }
  for (const u of data.units || []) {
    const metric = u.untrusted && u.untrusted.name && metrics.get(u.untrusted.name.value);
    if (metric) metric.unit = u.untrusted.unit;
  }
  const list = [...metrics.values()];
  for (const m of list) m.buckets.sort((a, b) => a.start - b.start);
  return list;
};

const niceTicks = (low, high, count) => {
  const raw = (high - low) / count;
  // By index and bounded: adding a step to a large number can leave it where it was.
  const power = 10 ** Math.floor(Math.log10(raw));
  const step = [1, 2, 2.5, 5, 10].map((f) => f * power).find((s) => s >= raw * 0.999);
  if (!Number.isFinite(step)) return [];
  const first = Math.floor(low / step);
  const steps = Math.min(Math.ceil(high / step) - first, 2 * count);
  return Array.from({ length: steps + 1 }, (_, i) => Number(((first + i) * step).toPrecision(15)));
};

const timeTicks = (from, to, count) => {
  const longest = STEPS[STEPS.length - 1];
  const step = STEPS.find((s) => (to - from) / s <= count) || longest * Math.ceil((to - from) / longest / count);
  // Ticks sit on round times of the zone that is shown, not of UTC.
  const parts = Object.fromEntries(new Intl.DateTimeFormat('en-GB', { timeZone: timeZone(), hourCycle: 'h23', year: 'numeric', month: 'numeric', day: 'numeric', hour: 'numeric', minute: 'numeric' })
    .formatToParts(from).map((p) => [p.type, Number(p.value)]));
  const offset = Date.UTC(parts.year, parts.month - 1, parts.day, parts.hour, parts.minute) - Math.floor(from / 60000) * 60000;
  const first = Math.ceil((from + offset) / step);
  return { step, ticks: Array.from({ length: count + 1 }, (_, i) => (first + i) * step - offset).filter((t) => t <= to) };
};

start((data) => {
  const w = data.window;
  if (!Array.isArray(data.buckets) || !w) return say('This view does not know this answer. Read the text instead.', 'error');
  const interval = w.intervalSeconds * 1000;
  const metrics = metricsOf(data);
  const title = () => el('p', { class: 'muted' }, `Device ${clean(w.deviceToken)} · one point per ${duration(w.intervalSeconds).replace(/^1 /, '')}`);
  const range = () => el('p', { class: 'muted' }, `${time(w.startTime)} to ${time(w.endTime)} (${timeZone()})`);
  if (!metrics.length) {
    root.replaceChildren(heading('No numeric readings'), title(), range(), el('p', null, 'No numeric readings match this request in this time range. The device may have sent other data.'));
    return undefined;
  }
  if (data.buckets.length > MAX_POINTS) {
    return say(`This answer has ${data.buckets.length} rows, too many to draw. Ask for a shorter time range, wider intervals or one metric.`, 'error');
  }

  let metric = metrics[0];
  let table = false;
  const from = Math.min(Date.parse(w.startTime), ...data.buckets.map((b) => Date.parse(b.bucketStart)));
  const to = Math.max(Date.parse(w.endTime), from + 1);
  const plot = el('div');
  const readout = el('p', { class: 'readout', role: 'status' });

  const describe = (b, latest) => {
    readout.replaceChildren(...[latest ? 'Latest: ' : '', el('strong', null, number(b.avg)),
      ` average, ${number(b.min)} to ${number(b.max)}, ${b.count} readings · ${time(b.start)}`].filter(Boolean));
  };

  const drawPlot = () => {
    const points = metric.buckets.filter((b) => typeof b.avg === 'number');
    if (!points.length) {
      readout.replaceChildren('This metric has no numeric values in this time range.');
      plot.replaceChildren();
      return;
    }
    const latest = points[points.length - 1];
    describe(latest, true);
    const width = Math.max(plot.clientWidth, 256);
    const height = 230;
    let low = Math.min(...points.map((p) => p.min ?? p.avg));
    let high = Math.max(...points.map((p) => p.max ?? p.avg));
    // Nearer than a number can tell apart is one value.
    if (high - low <= Math.max(Math.abs(low), Math.abs(high)) * 1e-12) { const pad = Math.abs(low) * 0.05 || 1; low -= pad; high += pad; }
    const ticks = niceTicks(low, high, 4);
    if (!ticks.length) {
      plot.replaceChildren(el('p', null, 'These values are too far apart and cannot be drawn. Show values lists them.'));
      return;
    }
    [low, high] = [ticks[0], ticks[ticks.length - 1]];
    const left = Math.max(...ticks.map((t) => number(t).length)) * 7 + 10;
    const [right, top, bottom] = [width - 10, 10, height - 26];
    const x = (t) => left + ((t - from) / (to - from)) * (right - left);
    const y = (v) => bottom - ((v - low) / (high - low)) * (bottom - top);
    // An interval's average belongs to its middle. The last interval may not be over yet.
    const middle = (p) => x(Math.min(p.start + interval / 2, to));

    // Neighbours are joined only when no interval between them is missing.
    const runs = [];
    points.forEach((p, i) => {
      if (i && p.start - points[i - 1].start < interval * 1.5) runs[runs.length - 1].push(p);
      else runs.push([p]);
    });
    const path = (list, value) => list.map((p, i) => `${i ? 'L' : 'M'}${middle(p).toFixed(1)} ${y(value(p)).toFixed(1)}`).join('');
    const { step, ticks: times } = timeTicks(from, to, Math.max(2, Math.floor((right - left) / 80)));
    const chart = svg('svg', { viewBox: `0 0 ${width} ${height}`, height, role: 'img', tabindex: '0',
      'aria-label': `Line chart of ${points.length} intervals, from ${number(low)} to ${number(high)}. Arrow keys read each interval; the values table lists them.` },
    ticks.map((t) => [svg('line', { class: 'grid', x1: left, x2: right, y1: y(t), y2: y(t) }), svg('text', { x: left - 8, y: y(t) + 4, 'text-anchor': 'end' }, number(t))]),
    times.map((t, i) => {
      const clock = time(t, { hour: '2-digit', minute: '2-digit' });
      const day = step >= DAY || clock === '00:00' || clock === '24:00';
      const at = x(t);
      return svg('text', { x: at, y: height - 6, 'text-anchor': i === 0 && at < left + 20 ? 'start' : at > right - 20 ? 'end' : 'middle' },
        day ? time(t, { day: 'numeric', month: 'short', ...(step >= 90 * DAY ? { year: 'numeric' } : {}) }) : clock);
    }),
    runs.map((run) => (run.length === 1
      ? [svg('line', { class: 'line', 'stroke-opacity': 0.3, x1: middle(run[0]), x2: middle(run[0]), y1: y(run[0].min ?? run[0].avg), y2: y(run[0].max ?? run[0].avg) }),
        svg('circle', { class: 'dot', cx: middle(run[0]), cy: y(run[0].avg), r: 4 })]
      : [svg('path', { class: 'band', d: `${path(run, (p) => p.max ?? p.avg)}${path([...run].reverse(), (p) => p.min ?? p.avg).replace('M', 'L')}Z` }),
        svg('path', { class: 'line', d: path(run, (p) => p.avg) })])));
    const cross = svg('line', { class: 'cross', y1: top, y2: bottom });
    const dot = svg('circle', { class: 'dot', r: 5 });
    let at = points.length - 1;
    const point = (i) => {
      at = Math.max(0, Math.min(points.length - 1, i));
      const px = middle(points[at]);
      fill(cross, { x1: px, x2: px }, []);
      fill(dot, { cx: px, cy: y(points[at].avg) }, []);
      if (!cross.parentNode) chart.append(cross, dot);
      describe(points[at]);
    };
    const leave = () => { cross.remove(); dot.remove(); at = points.length - 1; describe(latest, true); };
    chart.addEventListener('pointermove', (event) => {
      const px = event.clientX - chart.getBoundingClientRect().left;
      let best = 0;
      points.forEach((p, i) => { if (Math.abs(middle(p) - px) < Math.abs(middle(points[best]) - px)) best = i; });
      point(best);
    });
    chart.addEventListener('pointerleave', leave);
    chart.addEventListener('blur', leave);
    chart.addEventListener('keydown', (event) => {
      const move = { ArrowLeft: -1, ArrowRight: 1, Home: -Infinity, End: Infinity }[event.key];
      if (move === undefined) return;
      event.preventDefault();
      point(at + move);
    });
    plot.replaceChildren(chart);
  };

  // How many intervals the range holds, counted on the grid the answer's own intervals sit on.
  const gaps = () => {
    const first = metric.buckets[0].start;
    const start = first - Math.floor((first - Date.parse(w.startTime)) / interval + 1e-9) * interval;
    const total = Math.max(Math.ceil((to - start) / interval), metric.buckets.length);
    const missing = total - metric.buckets.filter((b) => b.count > 0).length;
    return missing > 0 ? `${missing} of ${total} intervals have no numeric reading and are left open.` : '';
  };

  const valuesTable = () => {
    const rows = metric.buckets.slice(-MAX_TABLE).reverse();
    return [el('table', null,
      el('thead', null, el('tr', null, ['Interval start', 'Average', 'Min', 'Max', 'Readings'].map((h) => el('th', { scope: 'col' }, h)))),
      el('tbody', null, rows.map((b) => el('tr', null, el('td', null, time(b.start, { day: 'numeric', month: 'short', hour: '2-digit', minute: '2-digit' })),
        [b.avg, b.min, b.max].map((v) => el('td', null, number(v))), el('td', null, String(b.count)))))),
    metric.buckets.length > MAX_TABLE && el('p', { class: 'muted' }, `The newest ${MAX_TABLE} of ${metric.buckets.length} intervals.`)];
  };

  const render = (focus) => {
    const gapText = gaps();
    root.replaceChildren();
    fill(root, null, [
      heading(said(metric.name) || 'Unnamed metric', metric.unit ? [' (unit now: ', said(metric.unit, 24), ')'] : ''), title(), range(),
      metrics.length > 1 && el('div', { class: 'row', role: 'group', 'aria-label': 'Metric' }, metrics.slice(0, MAX_METRICS).map((m) =>
        button(said(m.name, 40) || 'Unnamed metric', () => { metric = m; render('[aria-pressed=true]'); }, { 'aria-pressed': String(m === metric) }))),
      metrics.length > MAX_METRICS && el('p', { class: 'muted' }, `The first ${MAX_METRICS} of ${metrics.length} metrics.`),
      readout, plot,
      el('p', { class: 'muted legend' }, el('span', null, el('span', { class: 'key avg' }), 'Average'), el('span', null, el('span', { class: 'key range' }), 'Lowest to highest')),
      gapText && el('p', { class: 'muted' }, gapText),
      !metric.unit && el('p', { class: 'muted' }, data.unitsUnavailable ? 'The unit could not be read.' : 'No unit is recorded for this metric.'),
      saidNote(),
      el('div', { class: 'row' }, button(table ? 'Hide values' : 'Show values', () => { table = !table; render('[aria-expanded]'); }, { 'aria-expanded': String(table) })),
      table && valuesTable()]);
    drawPlot();
    if (focus) root.querySelector(focus).focus();
  };
  render();
  let drawn = plot.clientWidth;
  new ResizeObserver(() => { if (plot.clientWidth !== drawn) { drawn = plot.clientWidth; drawPlot(); } }).observe(plot);
  return undefined;
});
