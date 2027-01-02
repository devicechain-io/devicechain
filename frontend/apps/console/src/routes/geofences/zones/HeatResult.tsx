// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import '@/i18n/lazy/zones';
import { DataTable, DataTableBody, DataTableCell, DataTableHead, DataTableHeaderCell, DataTableRow } from '@/components/ui/data-table';
import { Detail, DetailList } from '@/components/ui/detail-list';
import { Pagination } from '@/components/ui/pagination';
import type { LocalDwellGrid } from '@/lib/api/local-dwell';
import { formatDateTime, formatExactNumber } from '@/lib/format';
import { HEAT_STEPS, cellBounds, cellOf, heatLimit, heatStep, heatTime, stepLimits, type HeatInput } from './heat';
import { PlanFrame } from './PlanFrame';
import { fitView, toMetres } from './view';
import { ZoneShape } from './ZonePlan';
import type { ZoneDraft } from './zone';

// One hue, from near the surface to far from it: light to dark on a light page, dark to light on a dark one.
const FILL = [
  'fill-[#b6d5f8] dark:fill-[#0e3d7e]',
  'fill-[#84b9f3] dark:fill-[#1757ac]',
  'fill-[#519ced] dark:fill-[#257de0]',
  'fill-[#2370cd] dark:fill-[#6aabf1]',
  'fill-[#0e3d7e] dark:fill-[#cce3fd]',
];
const REASONS = ['unsupported', 'longGap', 'invalidFix', 'outsideXY', 'outsideZ'] as const;
const PAGE = 20;

type Cell = LocalDwellGrid['cells'][number];

/** A whole answer: the map, its legend, what was left out, and every square as a table. */
export function HeatResult({ input, grid, outline }: { input: HeatInput; grid: LocalDwellGrid; outline?: ZoneDraft }) {
  const { t, i18n } = useTranslation('zones');
  const [pointed, setPointed] = useState<Cell | null>(null);
  const [page, setPage] = useState(1);
  const cells = [...grid.cells].sort((a, b) => b.deviceSeconds - a.deviceSeconds);
  const longest = cells[0]?.deviceSeconds ?? 0;
  const view = fitView([{ x: input.minX, y: input.minY }, { x: input.maxX, y: input.maxY }]);
  const time = (seconds: number) => (seconds > 0 ? (heatTime(seconds) ?? t('heatUnderSecond')) : t('heatNone'));
  const range = (from: number, to: number) => t('heatRange', { from: formatExactNumber(from), to: formatExactNumber(to) });
  const window = (Date.parse(input.endTime) - Date.parse(input.startTime)) / 1000;
  const percent = new Intl.NumberFormat(i18n.resolvedLanguage ?? 'en', { style: 'percent', maximumFractionDigits: 1 });
  const at = pointed && cellBounds(input, pointed);

  return (
    <div className="space-y-6" data-testid="heat-result">
      <div className="grid gap-6 lg:grid-cols-[minmax(0,36rem)_minmax(0,1fr)]">
        <figure className="space-y-3">
          <figcaption className="text-sm text-muted-foreground">
            {t('heatCaption', { from: formatDateTime(input.startTime), to: formatDateTime(input.endTime), count: input.deviceTokens.length })}
          </figcaption>
          <PlanFrame
            view={view}
            role="img"
            aria-label={t('heatMapLabel', { count: cells.length })}
            onPointerLeave={() => setPointed(null)}
            onPointerMove={(event) => {
              const p = toMetres(view, event.currentTarget.getBoundingClientRect(), event);
              const [x, y] = [cellOf(p.x, input.minX, input.maxX, input.cellSize), cellOf(p.y, input.minY, input.maxY, input.cellSize)];
              setPointed(cells.find((c) => c.x === x && c.y === y) ?? null);
            }}
          >
            {(px) => (
              <>
                {cells.map((c) => {
                  const b = cellBounds(input, c);
                  return <rect key={`${c.x} ${c.y}`} x={b.x0} y={-b.y1} width={b.x1 - b.x0} height={b.y1 - b.y0} strokeWidth={px} className={`stroke-card ${FILL[heatStep(c.deviceSeconds, longest)]}`} />;
                })}
                {at && <rect x={at.x0} y={-at.y1} width={at.x1 - at.x0} height={at.y1 - at.y0} strokeWidth={2} vectorEffect="non-scaling-stroke" className="fill-none stroke-foreground" />}
                <rect x={input.minX} y={-input.maxY} width={input.maxX - input.minX} height={input.maxY - input.minY} vectorEffect="non-scaling-stroke" className="fill-none stroke-muted-foreground" />
                {outline && <g className="pointer-events-none [&_*]:fill-none"><ZoneShape draft={{ ...outline, radius: '0' }} /></g>}
              </>
            )}
          </PlanFrame>
          <p className="min-h-5 text-sm tabular-nums" data-testid="heat-pointed">
            {at && pointed
              ? t('heatPointed', { x: range(at.x0, at.x1), y: range(at.y0, at.y1), time: time(pointed.deviceSeconds) })
              : <span className="text-muted-foreground">{t(cells.length ? 'heatPointHint' : 'heatNoCells')}</span>}
          </p>
          {longest > 0 && (
            <div className="space-y-1">
              <p className="text-xs text-muted-foreground">{t('heatLegend')}</p>
              <ul className="flex flex-wrap gap-x-4 gap-y-1 text-xs" data-testid="heat-legend">
                {stepLimits(longest).map((limit, i) => (
                  <li key={i} className="flex items-center gap-1.5">
                    <svg viewBox="0 0 12 12" className="size-3 shrink-0" aria-hidden><rect width={12} height={12} rx={2} className={FILL[i]} /></svg>
                    {t(i === HEAT_STEPS - 1 ? 'heatLongest' : 'heatUpTo', { time: heatLimit(limit, i18n.resolvedLanguage ?? 'en') })}
                  </li>
                ))}
              </ul>
            </div>
          )}
        </figure>
        <div className="space-y-4">
          <DetailList data-testid="heat-totals">
            <Detail label={t('heatCredited')}>{time(grid.creditedSeconds)}</Detail>
            <Detail label={t('heatCoverage')}>{t('heatCoverageValue', { percent: percent.format(grid.coverage), total: time(window * input.deviceTokens.length) })}</Detail>
          </DetailList>
          <div className="space-y-2">
            <h3 className="text-sm font-medium">{t('heatExcluded')}</h3>
            {/* The reasons are the long half here, so on a phone they wrap and the times do not. */}
            <DetailList data-testid="heat-excluded" className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-6 gap-y-2 text-sm sm:grid-cols-[auto_1fr]">
              {REASONS.map((reason) => <Detail key={reason} label={t(`heatExcluded_${reason}`)}>{time(grid.excluded[reason])}</Detail>)}
            </DetailList>
          </div>
          <p className="text-xs text-muted-foreground">{t('heatEstimate')}</p>
        </div>
      </div>
      {cells.length > 0 && (
        <div className="space-y-2">
          <h3 className="text-sm font-medium">{t('heatTable')}</h3>
          <DataTable>
            <DataTableHead>
              <DataTableHeaderCell>{t('heatColX')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('heatColY')}</DataTableHeaderCell>
              <DataTableHeaderCell>{t('heatColTime')}</DataTableHeaderCell>
            </DataTableHead>
            <DataTableBody>
              {cells.slice((page - 1) * PAGE, page * PAGE).map((c) => {
                const b = cellBounds(input, c);
                return (
                  <DataTableRow key={`${c.x} ${c.y}`}>
                    <DataTableCell className="tabular-nums">{range(b.x0, b.x1)}</DataTableCell>
                    <DataTableCell className="tabular-nums">{range(b.y0, b.y1)}</DataTableCell>
                    <DataTableCell className="tabular-nums">{time(c.deviceSeconds)}</DataTableCell>
                  </DataTableRow>
                );
              })}
            </DataTableBody>
          </DataTable>
          <Pagination
            pageNumber={page}
            pageSize={PAGE}
            pagination={{ pageStart: (page - 1) * PAGE + 1, pageEnd: Math.min(page * PAGE, cells.length), totalRecords: cells.length }}
            onPageChange={setPage}
          />
        </div>
      )}
    </div>
  );
}
