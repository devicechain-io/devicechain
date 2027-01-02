// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Meter } from '../../../packages/widgets/src/controls/base';
import { useTranslation } from 'react-i18next';

import type { Point, ShareWidget, SharedBoard } from './share-api';

type Props = Pick<SharedBoard, 'latest' | 'history'> & { widget: ShareWidget };

export function SharedWidget({ widget, latest, history }: Props) {
  const { t, i18n } = useTranslation('view');
  if (widget.type === 'devicechain/fleet-history') return <p role="status">{t('shareHistoryUnavailable')}</p>;
  const { options } = widget;
  const sample = latest.get(widget.series[0]);
  const min = options.min ?? 0;
  const max = options.max ?? 100;
  const locale = i18n.resolvedLanguage;
  const number = new Intl.NumberFormat(locale, {
    maximumFractionDigits: options.precision ?? options.decimals ?? 2,
  });

  return (
    <>
      {options.title && <h2 tabIndex={0} data-widget-frame-tooltip={options.title}>{options.title}</h2>}
      {options.subtitle && <p tabIndex={0} data-widget-frame-tooltip={options.subtitle}>{options.subtitle}</p>}
      {options.label && <p>{options.label}</p>}
      {widget.type === 'label' && (
        <p className="share-label" style={{ textAlign: options.align === 'center' || options.align === 'right'
          ? options.align
          : 'left' }}>{options.text}</p>
      )}
      {widget.type === 'timeseries-chart' && <History widget={widget} history={history} format={number} />}
      {(widget.type === 'latest-card' || widget.type === 'gauge') && (sample ? (
        <>
          <p className="share-value">
            <strong>{number.format(sample.value)}</strong>{' '}
            {options.unit && <span>{options.unit}</span>}
          </p>
          {widget.type === 'gauge' && (
            <Meter label={options.label || options.title || t('shareReading')} value={sample.value}
              min={min} max={max > min ? max : min + 1} />
          )}
        </>
      ) : <p>{t('shareNoReading')}</p>)}
    </>
  );
}

function History({ widget, history, format }: {
  widget: ShareWidget;
  history: Map<string, Point[]>;
  format: Intl.NumberFormat;
}) {
  const { t, i18n } = useTranslation('view');
  const series = widget.series.map((id) => history.get(id) ?? []);
  const points = series.flat();
  if (points.length === 0) return <p>{t('shareNoReading')}</p>;

  const times = points.map((point) => Date.parse(point.time));
  const values = points.map((point) => point.value);
  const start = Math.min(...times);
  const end = Math.max(...times);
  const min = Math.min(...values);
  const max = Math.max(...values);
  const time = new Intl.DateTimeFormat(i18n.resolvedLanguage, { dateStyle: 'short', timeStyle: 'short' });
  const x = (point: Point) => end === start ? 150 : 4 + 292 * (Date.parse(point.time) - start) / (end - start);
  const y = (point: Point) => max === min ? 50 : 96 - 92 * (point.value - min) / (max - min);
  const color = (index: number) => `hsl(${(index * 137 + 205) % 360} 62% 43%)`;

  return (
    <figure>
      <svg viewBox="0 0 300 100" role="img" aria-label={t('shareHistory')}>
        {series.map((buckets, index) => (
          <g key={widget.series[index]} fill={color(index)} stroke={color(index)}>
            <polyline points={buckets.map((point) => `${x(point)},${y(point)}`).join(' ')} fill="none"
              vectorEffect="non-scaling-stroke" strokeWidth={2} />
            {buckets.length === 1 && <circle cx={x(buckets[0])} cy={y(buckets[0])} r={2} />}
          </g>
        ))}
      </svg>
      <figcaption>
        <p>{format.format(min)} – {format.format(max)}{' '}{widget.options.unit}</p>
        <p>{time.format(start)} – {time.format(end)}</p>
        {widget.options.showLegend !== false && series.length > 1 && (
          <ul className="share-legend">
            {series.map((buckets, index) => buckets.length > 0 && (
              <li key={widget.series[index]} style={{ borderColor: color(index) }}>
                {t('shareSeries', { number: index + 1 })}
              </li>
            ))}
          </ul>
        )}
      </figcaption>
    </figure>
  );
}
