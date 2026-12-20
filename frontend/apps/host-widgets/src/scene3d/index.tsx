// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  defineWidget,
  useAlarmStream,
  useWidgetSelect,
  useWidgetThemeRoot,
  useWidgetTimeZone,
  formatTimestamp,
  viewerLocale,
  type AlarmStreamState,
  type WidgetProps,
} from '@devicechain/widget-sdk';
import { createContext, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';

import { readings, units, type Reading, type Scene } from './model';
import scenes from './scenes.json';
import type { Stage } from './stage';
import { words } from './words';
import './scene.css';

export { scenes, words };
export { sceneTable } from './model';
export const SCENE_ID = 'devicechain/scene3d';

// The SDK passes one channel per widget. An opt-in embedder supplies the same
// board source here for the second (alarm) channel. Never subscribe tenant-wide.
type Source = Parameters<typeof useAlarmStream>[0];
export const SceneSource = createContext<Source | null>(null);

export function upgradeTable<T extends { type: string; scene?: unknown; datasource?: unknown }>(item: T) {
  const ref = item.scene as { name?: string; selectionTarget?: string } | undefined;
  const ds = item.datasource as { kind?: string; slot?: string; measurements?: unknown } | undefined;
  if (item.type !== 'table' || ds?.kind !== 'slot' || (ref?.name !== 'pump' && ref?.name !== 'tower')) return item;
  const scene = scenes[ref.name];
  if (ds.slot !== scene.slot || JSON.stringify(ds.measurements) !== JSON.stringify(scene.parts.map((p) => p.measurement)))
    return item;
  return {
    ...item,
    type: SCENE_ID,
    widget: { version: '0.1.0', optionsVersion: 1, sdkApiVersion: 1 },
    options: { scene: ref.name, selectionTarget: ref.selectionTarget },
  };
}

function Connected(props: WidgetProps) {
  const source = useContext(SceneSource);
  const ds = props.widget.datasource;
  return source && ds?.kind === 'device' && ds.deviceToken ? (
    <WithAlarms key={ds.deviceToken} {...props} source={source} />
  ) : (
    <View {...props} />
  );
}

function WithAlarms({ source, ...props }: WidgetProps & { source: Source }) {
  const alarms = useAlarmStream(source, { datasource: props.widget.datasource, state: 'ACTIVE', pageSize: 100 });
  return <View {...props} alarms={alarms} />;
}

function useDark(ref: React.RefObject<HTMLElement | null>) {
  const root = useWidgetThemeRoot();
  const [dark, setDark] = useState(false);
  useLayoutEffect(() => {
    const el = ref.current!;
    function read() {
      const lightness = getComputedStyle(el).getPropertyValue('--card').trim().split(/\s+/)[2];
      setDark(parseFloat(lightness) < 50);
    }
    read();
    const observer = new MutationObserver(read);
    for (const target of [root, document.documentElement, el.closest('.dark')]) {
      if (target) observer.observe(target, { attributes: true, attributeFilter: ['style', 'class', 'data-theme'] });
    }
    return () => observer.disconnect();
  }, [root, ref]);
  return dark;
}

function useReducedMotion() {
  const [reduce, set] = useState(() => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false);
  useEffect(() => {
    const mq = window.matchMedia?.('(prefers-reduced-motion: reduce)');
    const changed = () => set(mq.matches);
    mq?.addEventListener('change', changed);
    return () => mq?.removeEventListener('change', changed);
  }, []);
  return reduce;
}

function View({ widget, data, alarms }: WidgetProps & { alarms?: AlarmStreamState }) {
  const key = widget.options?.scene === 'tower' ? 'tower' : 'pump';
  const scene: Scene = scenes[key];
  const device = widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined;
  const target = widget.options?.selectionTarget;
  const select = useWidgetSelect();
  const timeZone = useWidgetTimeZone();
  const t = words();
  const root = useRef<HTMLDivElement>(null);
  const dark = useDark(root);
  const reduce = useReducedMotion();
  const [paused, pause] = useState(false);
  const moving = !paused && !reduce;
  const [focus, setFocus] = useState<string | null>(null);
  const [hover, setHover] = useState<string | null>(null);
  const [clock, tick] = useState(0);
  const now = Date.now();
  const rows = readings(scene, data, alarms, device, now);
  // Wake once at the nearest expiry, even if the device goes completely quiet.
  const expiry = Math.min(...rows.map((r) => (r.value === null ? Infinity : r.at + scene.staleAfterSeconds * 1000)));
  useEffect(() => {
    if (!Number.isFinite(expiry)) return;
    const timer = setTimeout(() => tick((n) => n + 1), Math.max(0, expiry - Date.now()));
    return () => clearTimeout(timer);
  }, [expiry, clock]);

  const choose = (id: string) => {
    setFocus(id);
    if (device && typeof target === 'string' && target)
      select?.({ slot: target, binding: { kind: 'device', deviceToken: device } });
  };
  const reading = (row: Reading) =>
    row.value === null
      ? t('unknown')
      : row.value.toLocaleString(viewerLocale(), { maximumSignificantDigits: 17 }) + ' ' + units[row.effect];
  const extra =
    alarms?.alarms.filter(
      (a) => a.state === 'ACTIVE' && !rows.some((r) => r.measurement === a.metricKey && a.originatorToken === device),
    ) ?? [];
  const [lost, setLost] = useState(false);
  const current = rows.find((row) => row.id === focus);
  return (
    <div className="dc-scene" ref={root} data-dark={dark} data-moving={moving}>
      <div className="sc-layout" data-lost={lost}>
        {!lost && (
          <div className="sc-view">
            <div className="sc-head">
              <div>
                <small>{device || scene.slot}</small>
                <h2>{t(key)}</h2>
              </div>
              <div className="sc-actions">
                {!reduce && (
                  <button
                    aria-label={t(paused ? 'play' : 'pause')}
                    data-tip={t(paused ? 'play' : 'pause')}
                    onClick={() => pause(!paused)}
                  >
                    <svg viewBox="0 0 20 20">
                      <path d={paused ? 'M6 4L15 10L6 16Z' : 'M7 4v12m6-12v12'} />
                    </svg>
                  </button>
                )}
                <button
                  onClick={() => {
                    setFocus(null);
                    setHover(null);
                  }}
                >
                  <svg viewBox="0 0 20 20">
                    <path d="M3 8a7 7 0 1 1 1 6M3 3v5h5" />
                  </svg>
                  {t('reset')}
                </button>
              </div>
            </div>
            <Viewport {...{ scene, dark, rows, moving, focus, choose, hover, setHover, setLost, reading }} />
          </div>
        )}
        <section className="sc-panel">
          <div className="sc-bar">
            <h3>{t(key === 'pump' ? 'parts' : 'rooms')}</h3>
            <small>{String(rows.length).padStart(2, '0')}</small>
          </div>
          {lost && (
            <div role="status">
              {t('fallback')} · {t(key)} {focus && <button onClick={() => setFocus(null)}>{t('reset')}</button>}
            </div>
          )}
          <div role="status">
            {(!alarms || alarms.error || alarms.loading) && t('alarmsUnknown')}
            {extra.map((a) => (
              <div className="sc-alarm" key={a.token}>
                {t('alarm')} · {a.alarmName || a.alarmKey}
              </div>
            ))}
            {alarms && alarms.total > alarms.alarms.length && t('more')}
          </div>
          {current && (
            <div className="sc-detail">
              <small>{t(current.effect)}</small>
              <strong>
                {t(current.id)} · {reading(current)}
              </strong>
              {Number.isFinite(current.at) && (
                <span>
                  {t('time')} · {formatTimestamp(new Date(current.at).toISOString(), timeZone)}
                </span>
              )}
            </div>
          )}
          {rows.map((r, i) => (
            <div key={r.id}>
              {r.floor && r.floor !== rows[i - 1]?.floor && (
                <small className="sc-floor">
                  {t('floor')} {r.floor}
                </small>
              )}
              <button
                className="sc-row"
                data-part={r.id}
                aria-pressed={focus === r.id}
                data-hover={hover === r.id}
                onClick={() => choose(r.id)}
                onPointerEnter={() => setHover(r.id)}
                onPointerLeave={() => setHover(null)}
                onFocus={() => setHover(r.id)}
                onBlur={() => setHover(null)}
              >
                <i data-band={r.value === null ? -1 : ['spin', 'pressure', 'fill'].includes(r.effect) ? 0 : r.band} />
                <span>
                  {t(r.id)}
                  {key === 'pump' && <span className="sc-sub">{t(r.effect)}</span>}
                </span>
                <b>{reading(r)}</b>
                {r.alarms.map((a, j) => (
                  <span role="alert" className="sc-alarm" key={j}>
                    {t('alarm')} · {a}
                  </span>
                ))}
              </button>
            </div>
          ))}
        </section>
      </div>
    </div>
  );
}

interface ViewportProps {
  scene: Scene;
  rows: Reading[];
  dark: boolean;
  moving: boolean;
  focus: string | null;
  hover: string | null;
  choose(id: string): void;
  setHover(id: string | null): void;
  setLost(lost: boolean): void;
  reading(row: Reading): string;
}

function Viewport(props: ViewportProps) {
  const { scene, dark, rows, moving, focus, hover, setHover, setLost, reading } = props;
  const canvas = useRef<HTMLCanvasElement>(null);
  const stage = useRef<Stage | undefined>(undefined);
  const latest = useRef(props);
  const t = words();
  useLayoutEffect(() => {
    latest.current = props;
    stage.current?.update(rows, focus, moving);
  });
  useEffect(() => {
    const el = canvas.current!;
    let live = true;
    const lost = () => setLost(true);
    el.addEventListener('webglcontextlost', lost);
    import('./stage.js')
      .then(({ mount }) => {
        if (!live) return;
        const pins = Array.from(el.parentElement!.querySelectorAll<HTMLElement>('.sc-pin'));
        stage.current = mount(el, scene, dark, pins, setHover, (id) => latest.current.choose(id));
        const p = latest.current;
        stage.current.update(p.rows, p.focus, p.moving);
      })
      .catch(() => {
        if (live) lost();
      });
    return () => {
      live = false;
      el.removeEventListener('webglcontextlost', lost);
      stage.current?.dispose();
      stage.current = undefined;
    };
  }, [scene, dark, setHover, setLost]);
  return (
    <div className="sc-stage" key={String(dark)}>
      <canvas ref={canvas} aria-hidden="true" />
      {rows.map((r) => {
        const active = hover === r.id || (!hover && focus === r.id);
        const alarm = r.alarms.length > 0;
        return (
          <div
            key={r.id}
            className="sc-pin"
            aria-hidden="true"
            data-alarm={alarm}
            data-unknown={r.value === null}
            data-active={active}
          >
            {(active || alarm || r.value === null) && (
              <span>
                {alarm && t('alarm') + ' · '}
                {(active || alarm) && t(r.id) + ' · '}
                {reading(r)}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}

const t = words();
export const sceneWidget = defineWidget({
  descriptor: {
    id: SCENE_ID,
    version: '0.1.0',
    sdkApiVersion: 1,
    optionsVersion: 1,
    display: { title: t('scene'), category: t('scene'), description: t('tower') + ' / ' + t('pump') },
    channel: 'measurement',
    datasource: { mode: 'required', selectors: ['device', 'slot'] },
    binding: {},
    interactions: { selection: true },
    options: {
      scene: {
        kind: 'enum',
        values: ['pump', 'tower'],
        label: t('scene'),
        doc: t('scene'),
        valueLabels: { pump: t('pump'), tower: t('tower') },
      },
      selectionTarget: { kind: 'string', label: t('target'), doc: t('target') },
    },
    defaults: { scene: 'pump' },
    layout: { defaultSpan: { cols: 12, rows: 7 }, minSpan: { cols: 4, rows: 4 } },
  },
  implementation: { kind: 'trusted-react', component: Connected },
});
export const widgets = [sceneWidget];
