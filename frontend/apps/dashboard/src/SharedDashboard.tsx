// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CanvasDepth } from '@devicechain/dashboards';
import { WidgetDepthProvider } from '@devicechain/widget-sdk';
import { Button } from '../../../packages/widgets/src/controls/base';
import { Select } from '../../../packages/widgets/src/controls/select';
import { TooltipScope } from '../../../packages/widgets/src/controls/tooltip';
import { useEffect, useId, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';

import { readSharedBoard, ShareUnavailable, type SharedBoard, type SharePreset } from './share-api';
import { SharedWidget } from './SharedWidget';

type ShareState = { board: SharedBoard } | { error: 'shareUnavailable' | 'shareReadFailed' } | null;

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
  const dark = useSyncExternalStore(subscribeToColorScheme, prefersDark);

  useEffect(() => {
    if (!credential) return;
    const controller = new AbortController();
    void readSharedBoard(credential, preset, controller.signal).then(
      (board) => {
        if (!controller.signal.aborted) setState({ board });
      },
      (error: unknown) => {
        if (!controller.signal.aborted) {
          setState({ error: error instanceof ShareUnavailable ? 'shareUnavailable' : 'shareReadFailed' });
        }
      },
    );
    return () => controller.abort();
  }, [credential, preset, revision]);

  useEffect(() => { document.title = t('shareTitle'); }, [t]);

  if (!credential || (state && 'error' in state && state.error === 'shareUnavailable')) {
    return <main className="share-page"><p role="alert">{t('shareUnavailable')}</p></main>;
  }

  const board = state && 'board' in state ? state.board : null;
  const look = board?.payload.depth;
  const depth = look === 'solid' || look === 'glass' ? look : undefined;
  return (
    <main className={depth && dark ? 'share-page dark' : 'share-page'} data-dc-depth={depth} aria-busy={!state}>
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
          <Button type="button" disabled={!state} onClick={() => {
            setState(null);
            setRevision((current) => current + 1);
          }}>{t('shareRefresh')}</Button>
        </div>
      </header>
      {!state && <p role="status">{t('shareLoading')}</p>}
      {state && 'error' in state && <p role="alert">{t(state.error)}</p>}
      {board && (
        <WidgetDepthProvider depth={depth}>
          <BoardGrid board={board} depth={depth} />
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

function BoardGrid({ board, depth }: { board: SharedBoard; depth?: CanvasDepth }) {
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
        const content = <SharedWidget widget={widget} latest={board.latest} history={board.history} />;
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
