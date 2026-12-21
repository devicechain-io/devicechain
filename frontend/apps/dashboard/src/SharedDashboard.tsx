// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { MAX_STATE_DEPTH, popDashboardState, readStateStack, withStateStack, type CanvasDepth } from '@devicechain/dashboards';
import { WidgetDepthProvider } from '@devicechain/widget-sdk';
import { Button } from '../../../packages/widgets/src/controls/base';
import { Select } from '../../../packages/widgets/src/controls/select';
import { TooltipScope } from '../../../packages/widgets/src/controls/tooltip';
import { StateBreadcrumbs, stateWords } from '../../../packages/widgets/src/state-breadcrumbs';
import { useEffect, useId, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';

import { readSharedBoard, ShareStateRefused, ShareUnavailable, type SharedBoard, type SharePreset } from './share-api';
import { SharedWidget } from './SharedWidget';

type ShareState = { board: SharedBoard } | { error: 'shareUnavailable' | 'shareReadFailed' | 'stateRefused' } | null;

const PRESETS = { HOUR: 'shareHour', SIX_HOURS: 'shareSixHours', DAY: 'shareDay' } as const;
const darkPreference = '(prefers-color-scheme: dark)';

function subscribeToColorScheme(onChange: () => void) {
  const query = window.matchMedia(darkPreference);
  query.addEventListener('change', onChange);
  return () => query.removeEventListener('change', onChange);
}

function prefersDark() {
  return window.matchMedia(darkPreference).matches;
}

export function SharedDashboard({ credential }: { credential: string | null }) {
  const { t } = useTranslation('view');
  const rangeId = useId();
  const [state, setState] = useState<ShareState>(null);
  const [preset, setPreset] = useState<SharePreset>('HOUR');
  const [revision, setRevision] = useState(0);
  const [copy, setCopy] = useState<'copied' | 'failed'>();
  const [search, setSearch] = useState(() => window.location.search);
  const stack = readStateStack(search);
  const dark = useSyncExternalStore(subscribeToColorScheme, prefersDark);

  useEffect(() => {
    const onPop = () => {
      if (window.location.search === search) return;
      setState(null);
      setCopy(undefined);
      setSearch(window.location.search);
    };
    window.addEventListener('popstate', onPop);
    return () => window.removeEventListener('popstate', onPop);
  }, [search]);

  useEffect(() => {
    if (!credential) return;
    const controller = new AbortController();
    void readSharedBoard(credential, preset, controller.signal, search).then(
      (board) => {
        if (!controller.signal.aborted) setState({ board });
      },
      (error: unknown) => {
        if (!controller.signal.aborted) {
          setState({ error: error instanceof ShareUnavailable ? 'shareUnavailable'
            : error instanceof ShareStateRefused ? 'stateRefused' : 'shareReadFailed' });
        }
      },
    );
    return () => controller.abort();
  }, [credential, preset, revision, search]);

  useEffect(() => { document.title = t('shareTitle'); }, [t]);

  if (!credential || (state && 'error' in state && state.error === 'shareUnavailable')) {
    return <main className="share-page"><p role="alert">{t('shareUnavailable')}</p></main>;
  }

  const board = state && 'board' in state ? state.board : null;
  const look = board?.payload.depth;
  const depth = look === 'solid' || look === 'glass' ? look : undefined;
  const words = stateWords();
  const go = (next: NonNullable<typeof stack>) => {
    const delta = next.length - (stack?.length ?? 0);
    const pushed = window.history.state?.stateDrillDepth ?? 0;
    if (delta < 0 && pushed >= -delta) {
      window.history.go(delta);
      return;
    }
    const query = withStateStack('', next).toString();
    const url = `${window.location.pathname}${query ? `?${query}` : ''}`;
    if (delta > 0) window.history.pushState({ stateDrillDepth: pushed + 1 }, '', url);
    else window.history.replaceState(null, '', url);
    setState(null);
    setCopy(undefined);
    setSearch(window.location.search);
  };
  return (
    <main className={depth && dark ? 'share-page dark' : 'share-page'} data-dc-depth={depth}
      data-full-page={board?.payload.fullPage ? '' : undefined} aria-busy={!state}>
      <header className="share-header">
        <h1>{board?.payload.title || t('shareTitle')}</h1>
        <div className="share-actions">
          {board?.payload.widgets.some((widget) => widget.type === 'timeseries-chart') && (
            <div className="share-range">
              <label htmlFor={rangeId}>{t('timeRange')}</label>
              <Select id={rangeId} value={preset}
                options={Object.entries(PRESETS).map(([value, label]) => ({ value, label: t(label) }))}
                onValueChange={(value) => {
                  setState(null);
                  setPreset(value as SharePreset);
                }} />
            </div>
          )}
          {board && stack && stack.length > 0 && <Button onClick={async () => {
            const link = new URL(window.location.href);
            link.search = withStateStack('', stack).toString();
            link.hash = credential;
            try {
              await navigator.clipboard.writeText(link.href);
              // eslint-disable-next-line i18next/no-literal-string
              setCopy('copied');
            } catch {
              // eslint-disable-next-line i18next/no-literal-string
              setCopy('failed');
            }
          }}>{t('shareCopyStateLink')}</Button>}
          <Button type="button" disabled={!state} onClick={() => {
            setState(null);
            setRevision((current) => current + 1);
          }}>{t('shareRefresh')}</Button>
        </div>
      </header>
      {copy && <p role="status">{t(copy === 'copied' ? 'shareStateLinkCopied' : 'shareStateLinkCopyFailed')}</p>}
      {!state && <p role="status">{t('shareLoading')}</p>}
      {state && 'error' in state && <p role="alert">{state.error === 'stateRefused' ? words.refused : t(state.error)}</p>}
      {((board?.stateNames?.length ?? 0) > 0 || (state && 'error' in state && state.error === 'stateRefused')) &&
        <StateBreadcrumbs root={board?.payload.title ?? ''} names={board?.stateNames ?? []}
          pop={(length) => go(popDashboardState(stack ?? [], length))} />}
      {board && (
        <WidgetDepthProvider depth={depth}>
          <BoardGrid board={board} depth={depth} openState={stack && stack.length < MAX_STATE_DEPTH
            ? (id) => go([...stack, { id }]) : undefined} />
        </WidgetDepthProvider>
      )}
    </main>
  );
}

function subscribeToWidth(onChange: () => void) {
  window.addEventListener('resize', onChange);
  return () => window.removeEventListener('resize', onChange);
}

function currentWidth() {
  return window.innerWidth;
}

// The attribute the widget frames carry their tooltip text in.
const FRAME_TOOLTIP_ATTRIBUTE = 'data-widget-frame-tooltip';

function BoardGrid({ board, depth, openState }: { board: SharedBoard; depth?: CanvasDepth; openState?: (id: string) => void }) {
  const width = useSyncExternalStore(subscribeToWidth, currentWidth);
  const { payload } = board;
  let breakpoint = 'base';
  let minWidth = -1;
  for (const [name, spec] of Object.entries(payload.breakpoints)) {
    if (spec.minWidth <= width && spec.minWidth > minWidth) {
      breakpoint = name;
      minWidth = spec.minWidth;
    }
  }
  const columns = breakpoint === 'base' ? payload.columns : payload.breakpoints[breakpoint].columns;
  return (
    <TooltipScope attribute={FRAME_TOOLTIP_ATTRIBUTE}><div className="share-grid" style={{ gridTemplateColumns: `repeat(${columns}, minmax(0, 1fr))` }}>
      {payload.widgets.map((widget) => {
        const box = Object.prototype.hasOwnProperty.call(widget.layout, breakpoint)
          ? widget.layout[breakpoint]
          : widget.layout.base;
        const target = widget.pushState;
        const content = <>
          <SharedWidget widget={widget} latest={board.latest} history={board.history} />
          {target && openState && widget.series.some((id) => board.latest.has(id)) &&
            <Button onClick={() => openState(target)}>{stateWords().open}</Button>}
        </>;
        return (
          <section className="share-widget" data-dc-resting={depth ? 'flat' : undefined} key={widget.id} style={{
            gridColumn: `${box.col + 1} / span ${box.cols}`,
            gridRow: `${box.row + 1} / span ${box.rows}`,
          }}>
            {depth ? <div data-dc-surface="card">{content}</div> : content}
          </section>
        );
      })}
    </div></TooltipScope>
  );
}
