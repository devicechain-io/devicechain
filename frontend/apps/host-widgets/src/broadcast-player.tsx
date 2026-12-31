// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import {
  broadcastAlarmPriority, broadcastAlarmScopes, broadcastFrame, createBroadcastDirector,
  formatUnit, type AlarmRow, type BroadcastAlarm, type BroadcastShow,
} from '@devicechain/dashboards';
import { useHubConnectionState } from '@devicechain/widget-sdk';
import { memo, useEffect, useLayoutEffect, useMemo, useReducer, useRef, useState, useSyncExternalStore, type CSSProperties, type ReactNode, type RefObject } from 'react';
import { DashboardRenderer, type DashboardRendererProps } from '@devicechain/widgets';
import { BroadcastButton } from './components/ui/broadcast-button';

export type BroadcastLabel =
  | 'site' | 'live' | 'demo' | 'offline' | 'reconnecting' | 'stale' | 'alarmUnavailable'
  | 'alarm' | 'unknown' | 'reading' | 'device' | 'raised' | 'more' | 'missing'
  | 'previous' | 'next' | 'pause' | 'resume' | 'paused' | 'progress' | 'scene';

export interface BroadcastPlayerProps {
  renderer: DashboardRendererProps & { hub: DashboardRendererProps['hub'] & NonNullable<Parameters<typeof useHubConnectionState>[0]> };
  show: BroadcastShow;
  label: (key: BroadcastLabel, values?: { count: number }) => string;
  locale: string;
  chrome?: boolean;
  demo?: boolean;
  /** Optional alarm feed for a demo using a separate telemetry fixture. */
  demoAlarms?: Pick<DashboardRendererProps['hub'], 'subscribeAlarms'>;
  initiallyPaused?: boolean;
  /** Allows a host to place the show inside its own dialog. */
  keyboard?: 'window' | 'local';
  utility?: ReactNode;
  onCutChange?: (cut: boolean) => void;
}

const systemTime = () => Date.now();
// How long without a pointer, touch, wheel or key before the on-screen controls fade.
const CONTROLS_IDLE_MS = 4000;
const ACTIVITY_EVENTS = ['pointermove', 'pointerdown', 'touchstart', 'wheel', 'keydown'] as const;
const noopSubscribe = () => () => {};
const notStale = () => false;

function useVisible() {
  return useSyncExternalStore(
    (notify) => {
      document.addEventListener('visibilitychange', notify);
      return () => document.removeEventListener('visibilitychange', notify);
    },
    () => !document.hidden,
    () => true,
  );
}

function useEffects(visible: boolean, scene: number) {
  const [slow, setSlow] = useState(false);
  const [reduced, setReduced] = useState(() => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false);
  useEffect(() => {
    const query = window.matchMedia?.('(prefers-reduced-motion: reduce)');
    if (!query) return;
    const change = () => setReduced(query.matches);
    query.addEventListener('change', change);
    return () => query.removeEventListener('change', change);
  }, []);
  useEffect(() => {
    if (!visible || reduced || slow) return;
    let previous = performance.now();
    let frames = 0;
    let misses = 0;
    let request = requestAnimationFrame(function measure(time) {
      if (time - previous > 28) misses++;
      previous = time;
      if (++frames < 36) request = requestAnimationFrame(measure);
      else if (misses >= 10) setSlow(true);
    });
    return () => cancelAnimationFrame(request);
  }, [visible, reduced, slow, scene]);
  return reduced ? 'calm' : slow ? 'lite' : 'full';
}

// True once nobody has touched the page for a few seconds. Activity anywhere in the show (or the
// window, when the show owns the keyboard) and focus arriving in it bring the controls back; a
// control that holds focus keeps them up, and leaving it starts the countdown again. The controls
// only fade: they stay in the tab order, so a keyboard user can always reach them.
function useIdle(scope: 'window' | 'local', root: RefObject<HTMLElement | null>) {
  const [idle, setIdle] = useState(false);
  useEffect(() => {
    const element = root.current;
    const target: EventTarget | null = scope === 'window' ? window : element;
    if (!target || !element) return;
    let timer: number | undefined;
    const arm = () => {
      window.clearTimeout(timer);
      timer = window.setTimeout(() => {
        if (element.querySelector('.broadcast-controls')?.contains(document.activeElement)) arm();
        else setIdle(true);
      }, CONTROLS_IDLE_MS);
    };
    const wake = () => { setIdle(false); arm(); };
    for (const type of ACTIVITY_EVENTS) target.addEventListener(type, wake, { passive: true });
    element.addEventListener('focusin', wake);
    element.addEventListener('focusout', arm);
    arm();
    return () => {
      window.clearTimeout(timer);
      for (const type of ACTIVITY_EVENTS) target.removeEventListener(type, wake);
      element.removeEventListener('focusin', wake);
      element.removeEventListener('focusout', arm);
    };
  }, [scope, root]);
  return idle;
}

function keyAction(event: KeyboardEvent): 'next' | 'previous' | 'pause' | undefined {
  const target = event.target instanceof Element ? event.target : null;
  if (event.defaultPrevented || event.repeat || event.altKey || event.ctrlKey || event.metaKey ||
      target?.closest('input,select,textarea,[contenteditable],[role="slider"]')) {
    return undefined;
  }
  if (event.key === 'ArrowRight') return 'next';
  if (event.key === 'ArrowLeft') return 'previous';
  if (event.key.toLowerCase() === 'p' || (event.code === 'Space' && !target?.closest('button,a'))) return 'pause';
  return undefined;
}

export default function BroadcastPlayer({
  show, label: t, locale, chrome = true, demo = false, demoAlarms, initiallyPaused = false,
  keyboard = 'window', utility, onCutChange, renderer,
}: BroadcastPlayerProps) {
  const { definition, bindings, hub } = renderer;
  const alarmFeed = demo && demoAlarms ? demoAlarms : hub;
  const director = useMemo(() => createBroadcastDirector(show, systemTime), [show]);
  const [state, dispatch] = useReducer(director.reduce, director, (program) => {
    const state = program.start();
    return initiallyPaused ? program.reduce(state, { type: 'pause' }) : state;
  });
  const [now, setNow] = useState(systemTime);
  const [recovery, setRecovery] = useState(0);
  const visible = useVisible();
  const connection = useHubConnectionState(hub);
  const refresh = hub.boardRefresh;
  const stale = useSyncExternalStore(
    refresh?.subscribe ?? noopSubscribe,
    refresh ? () => refresh.snapshot().stale : notStale,
    notStale,
  );
  const [alarmStatus, setAlarmStatus] = useState<'loading' | 'ready' | 'failed'>('loading');
  const scopes = useMemo(() => show.alarm ? broadcastAlarmScopes(definition, show, bindings) : [], [definition, show, bindings]);
  const root = useRef<HTMLElement>(null);
  const idle = useIdle(keyboard, root);

  useEffect(() => {
    dispatch({ type: 'alarms', alarms: [] });
    if (scopes.length === 0 || !visible) return;
    setAlarmStatus('loading');
    let disposed = false;
    const snapshots = new Map<number, readonly AlarmRow[]>();
    const failures = new Set<number>();
    const online = () => hub.connectionState === undefined || hub.connectionState === 'live';
    // Keep the alarm subscription registered while offline so the hub's socket
    // can report the outage and reconcile its rows on reconnect.
    const stopConnection = hub.onConnectionState?.(() => {
      if (online()) return;
      snapshots.clear();
      failures.clear();
      setAlarmStatus('loading');
      dispatch({ type: 'alarms', alarms: [] });
    });
    function publish() {
      const matched = new Map<string, { alarm: BroadcastAlarm; priority: number }>();
      for (const [index, rows] of snapshots) {
        const scope = scopes[index];
        for (const row of rows) {
          if (row.originatorType !== 'device' || !row.originatorToken ||
              (scope.datasource.kind === 'device' && scope.datasource.deviceToken !== row.originatorToken)) continue;
          const key = JSON.stringify([row.token, row.raisedTime]);
          for (const frame of scope.frames) {
            const alarm = { row, scene: frame.scene };
            const priority = broadcastAlarmPriority(alarm, frame.focusSize, scope.datasource.kind === 'device', frame.measurements);
            const existing = matched.get(key);
            if (!existing || (existing.alarm.row.state !== 'CLEARED' &&
                (row.state === 'CLEARED' || priority > existing.priority ||
                 (priority === existing.priority && frame.scene < existing.alarm.scene)))) {
              matched.set(key, { alarm, priority });
            }
          }
        }
      }
      // A partial read cannot vouch that an alarm from an overlapping scope is still active.
      dispatch({ type: 'alarms', alarms: failures.size ? [] : [...matched.values()].map(({ alarm }) => alarm) });
      setAlarmStatus(failures.size ? 'failed' : snapshots.size === scopes.length ? 'ready' : 'loading');
    }
    const stop = scopes.map(({ datasource }, index) => alarmFeed.subscribeAlarms({ datasource, pageSize: 100 }, {
      next: ({ alarms }) => {
        if (disposed || !online()) return;
        failures.delete(index);
        snapshots.set(index, alarms);
        publish();
      },
      error: () => {
        if (disposed || !online()) return;
        snapshots.delete(index);
        failures.add(index);
        publish();
      },
    }));
    return () => {
      disposed = true;
      stopConnection?.();
      stop.forEach((dispose) => dispose());
    };
  }, [alarmFeed, hub, scopes, visible, recovery]);

  const cut = visible && connection === 'live' && alarmStatus !== 'failed' ? state.cut : null;
  const cutting = cut !== null;
  useEffect(() => { onCutChange?.(cutting); }, [cutting, onCutChange]);
  const onAir = cut?.scene ?? state.scene;
  const next = (state.scene + 1) % show.scenes.length;
  const preload = cut && cut.scene !== state.scene ? state.scene : next;
  const active = show.scenes[onAir];
  const effects = useEffects(visible, onAir);

  useEffect(() => {
    if (!visible) return;
    setNow(systemTime());
    dispatch({ type: 'tick' });
    refresh?.refresh();
  }, [visible, refresh]);

  useEffect(() => {
    if (!visible) return;
    const started = systemTime();
    const nextDeadline = state.cut?.until ?? (state.paused ? Infinity : state.deadline);
    const timer = window.setTimeout(() => {
      const time = systemTime();
      if (Math.abs(time - started) > 5000) {
        dispatch({ type: 'alarms', alarms: [] });
        refresh?.refresh();
        setRecovery((count) => count + 1);
      }
      setNow(time);
      dispatch({ type: 'tick' });
    }, Math.max(1, Math.min(nextDeadline - started, 1000 - (started % 1000))));
    return () => window.clearTimeout(timer);
  }, [visible, state.deadline, state.paused, state.cut?.until, now, refresh]);

  useEffect(() => {
    const target = keyboard === 'window' ? window : root.current;
    const key = (event: Event) => {
      const type = keyAction(event as KeyboardEvent);
      if (!type) return;
      event.preventDefault();
      dispatch({ type });
    };
    target?.addEventListener('keydown', key);
    return () => target?.removeEventListener('keydown', key);
  }, [keyboard]);

  const frames = useMemo(() => show.scenes.map((scene) => broadcastFrame(definition, scene)), [definition, show]);
  const clock = useMemo(() => new Intl.DateTimeFormat(locale, { timeStyle: 'medium' }), [locale]);
  const raisedClock = useMemo(() => new Intl.DateTimeFormat(locale, { dateStyle: 'medium', timeStyle: 'medium' }), [locale]);
  const number = useMemo(() => new Intl.NumberFormat(locale, { maximumSignificantDigits: 21 }), [locale]);
  const duration = (cut ? show.alarm?.holdSeconds ?? 0 : active.durationSeconds) * 1000;
  const remaining = cut ? cut.until - now : state.paused ? state.remaining : state.deadline - now;
  const progress = Math.max(0, Math.min(1, 1 - remaining / duration));
  const status = connection !== 'live' ? connection : stale ? 'stale' : demo ? 'demo' : 'live';
  const more = state.queue.length + state.overflow.length;
  const row = cut?.row;
  const indexLabel = (index: number) => String(index + 1).padStart(2, '0');
  return (
    <section className="broadcast" aria-label={t('progress')} ref={root} tabIndex={keyboard === 'local' ? 0 : undefined}
      data-effects={visible ? effects : 'calm'} data-cut={cut ? '' : undefined}
      data-whole-board={!cut && !active.widgetIds ? '' : undefined}>
      <header className="broadcast-mast">
        <span className="broadcast-signal" data-feed={status} role={status === 'stale' || connection !== 'live' ? 'alert' : 'status'}>{t(status)}</span>
        {utility && <div className="broadcast-source">{utility}</div>}
      </header>
      {show.alarm && alarmStatus === 'failed' && <div className="broadcast-notice" role="alert">{t('alarmUnavailable')}</div>}
      <div className="broadcast-stage">
        {[...new Set([onAir, preload])].sort((a, b) => a - b).map((index) => (
          <SceneFrame
            key={index}
            renderer={renderer}
            definition={frames[index]}
            active={index === onAir}
            effect={cut ? undefined : active.transition}
            motion={visible && effects === 'full'}
            focus={show.scenes[index].widgetIds?.length}
            missing={show.scenes[index].widgetIds?.length !== undefined &&
              frames[index].widgets.length !== show.scenes[index].widgetIds?.length ? t('missing') : undefined}
          />
        ))}
      </div>
      <footer className="broadcast-footer">
        <div className="broadcast-summary">
          <div className="broadcast-source broadcast-program">
            <span className="broadcast-site">{show.site || definition.title || t('site')}</span>
            <time className="broadcast-clock" dateTime={new Date(now).toISOString()}>{clock.format(now)}</time>
          </div>
          {row && cut ? (
            <div className="broadcast-alarm" role="alert" key={cut.id}>
              <div className="broadcast-kicker">{t('alarm')}{more > 0 && <span>{t('more', { count: more })}</span>}</div>
              <h1>{row.alarmName || row.alarmKey || t('unknown')}</h1>
              <dl>
                <div><dt>{t('device')}</dt><dd>{row.originatorName || hub.loadedDeviceName?.(row.originatorToken ?? '') || row.originatorToken || t('unknown')}</dd></div>
                <div><dt>{t('raised')}</dt><dd>{raisedClock.format(cut.raised)}</dd></div>
                <div><dt>{t('reading')}</dt><dd>{row.lastValue !== null && Number.isFinite(row.lastValue)
                  ? `${number.format(row.lastValue)}${row.unit ? ` ${formatUnit(row.unit)}` : ''}` : t('unknown')}</dd></div>
              </dl>
            </div>
          ) : (
            <>
              <div className="broadcast-kicker">{t('scene')} {indexLabel(onAir)} / {String(show.scenes.length).padStart(2, '0')}</div>
              <h1>{active.title || definition.title || t('scene')}</h1>
              {active.caption && <p>{active.caption}</p>}
            </>
          )}
        </div>
        {(chrome || state.paused) && (
          <div className="broadcast-controls" data-idle={idle ? '' : undefined}>
            {chrome && <BroadcastButton aria-label={t('previous')} aria-keyshortcuts="ArrowLeft" onClick={() => dispatch({ type: 'previous' })}>‹</BroadcastButton>}
            {chrome && <BroadcastButton aria-keyshortcuts="P Space" onClick={() => dispatch({ type: 'pause' })}>{t(state.paused ? 'resume' : 'pause')}</BroadcastButton>}
            {chrome && <BroadcastButton aria-label={t('next')} aria-keyshortcuts="ArrowRight" onClick={() => dispatch({ type: 'next' })}>›</BroadcastButton>}
            {state.paused && <span role="status">{t('paused')}</span>}
          </div>
        )}
        <div className="broadcast-progress" role="progressbar" aria-label={t('progress')} aria-valuenow={Math.round(progress * 100)}>
          <div style={{ '--broadcast-progress': progress } as CSSProperties} />
        </div>
      </footer>
    </section>
  );
}

/** Below this scale a whole-board scene stops shrinking and scrolls instead. */
export const MIN_FIT_SCALE = 0.5;
const FIT_MIN_WIDTH = 1024;

/**
 * Fit a whole-board scene to its stage on a wide screen. Nobody scrolls a wall display, so a board
 * taller than the stage is scaled down, centred, until it ends inside it; below MIN_FIT_SCALE it
 * scrolls again. The board keeps its layout width and is drawn with a transform: a grid's height
 * follows its width, so narrowing the layout would change the breakpoint and the cell size, and
 * only a transform keeps the board exactly as authored. Phones and narrow windows keep the plain
 * scrolling layout, and scenes of chosen widgets are left alone.
 */
function useFitToStage(frame: RefObject<HTMLDivElement | null>, board: HTMLDivElement | null, enabled: boolean) {
  useLayoutEffect(() => {
    const stage = frame.current;
    if (!stage || !board) return undefined;
    const reset = () => {
      board.style.removeProperty('transform');
      board.style.removeProperty('transform-origin');
      stage.removeAttribute('data-fitted');
    };
    if (!enabled) { reset(); return undefined; }
    let frameRequest = 0;
    const fit = () => {
      if (window.innerWidth < FIT_MIN_WIDTH) { reset(); return; }
      const style = getComputedStyle(stage);
      const availH = stage.clientHeight - parseFloat(style.paddingTop) - parseFloat(style.paddingBottom);
      if (!(availH > 0)) return;
      // offsetHeight is the layout height: a transform does not change it.
      const natural = board.offsetHeight;
      if (!(natural > 0)) return;
      const scale = Math.min(1, Math.max(MIN_FIT_SCALE, availH / natural));
      if (scale >= 1) { reset(); return; }
      const offset = Math.max(0, (availH - natural * scale) / 2);
      board.style.transformOrigin = 'top center';
      board.style.transform = `translateY(${offset}px) scale(${scale})`;
      // Fitted: nothing is left to scroll to. At the floor the board still scrolls.
      stage.toggleAttribute('data-fitted', scale > MIN_FIT_SCALE);
    };
    const schedule = () => {
      cancelAnimationFrame(frameRequest);
      frameRequest = requestAnimationFrame(fit);
    };
    fit();
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(schedule);
    observer?.observe(stage);
    observer?.observe(board);
    window.addEventListener('resize', schedule);
    return () => {
      cancelAnimationFrame(frameRequest);
      observer?.disconnect();
      window.removeEventListener('resize', schedule);
      reset();
    };
  }, [frame, board, enabled]);
}

const SceneFrame = memo(function SceneFrame({
  renderer, definition, active, effect, motion, focus, missing,
}: {
  renderer: DashboardRendererProps;
  definition: DashboardRendererProps['definition'];
  active: boolean;
  effect?: string;
  motion: boolean;
  focus?: number;
  missing?: string;
}) {
  const area = useRef<HTMLDivElement>(null);
  const [themeRoot, setThemeRoot] = useState<HTMLDivElement | null>(null);
  useFitToStage(area, themeRoot, focus === undefined);
  useEffect(() => {
    const element = area.current;
    if (!element || !active || !motion || typeof element.animate !== 'function') return;
    const reels = new Map<Element, Animation>();
    function roll(readout: Element) {
      reels.get(readout)?.cancel();
      const animation = readout.animate(
        [{ transform: 'translateY(.18em)' }, { transform: 'translateY(0)' }],
        { duration: 260, easing: 'cubic-bezier(.14,.72,.2,1)' },
      );
      reels.set(readout, animation);
      animation.onfinish = () => { if (reels.get(readout) === animation) reels.delete(readout); };
    }
    const selector = '[data-level-readout], [data-latest-readout]';
    element.querySelectorAll(selector).forEach(roll);
    const observer = new MutationObserver((records) => {
      const changed = new Set<Element>();
      for (const { target } of records) {
        const readout = (target instanceof Element ? target : target.parentElement)?.closest(selector);
        if (readout) changed.add(readout);
      }
      changed.forEach(roll);
    });
    observer.observe(element, { childList: true, characterData: true, subtree: true });
    return () => {
      observer.disconnect();
      reels.forEach((animation) => animation.cancel());
    };
  }, [active, motion]);
  return (
    <div className="broadcast-frame" data-on-air={active ? '' : undefined} data-transition={active ? effect : undefined}
      data-focus={focus} data-pair={definition.widgets.length === 4 &&
        definition.widgets.slice(0, 2).every((widget) => widget.type === 'latest-card') ? '' : undefined}
      inert={!active} aria-hidden={!active} ref={area}>
      {missing && <p className="broadcast-notice" role="status">{missing}</p>}
      <div className="broadcast-board" ref={setThemeRoot}>
        {themeRoot && <DashboardRenderer {...renderer} definition={definition} themeRoot={themeRoot} broadcastMotion={active && motion} />}
      </div>
    </div>
  );
});
