// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from './components/ui/button';

export type BarState = 'complete' | 'partial' | 'missing' | 'absent' | 'empty';
export interface Bar { day: string; value: number | null; state: BarState }

const fills = { complete: 'bg-primary', partial: 'bg-primary/45', missing: 'usage-gap', absent: '', empty: '' };

export function useDay() {
  const { i18n } = useTranslation();
  return (day: string) => new Date(day + 'T00:00:00Z')
    .toLocaleDateString(i18n.language, { timeZone: 'UTC', day: 'numeric', month: 'short' });
}

// The next 1, 2 or 5 times a power of ten, so that the axis ends on a round number.
export function axisTop(max: number) {
  if (max <= 1) return 1;
  const power = 10 ** Math.floor(Math.log10(max));
  return [1, 2, 5, 10].map(step => step * power).find(top => top >= max)!;
}

/** One figure per day. A day whose figure is missing is a hatched gap, never a bar of height zero. */
export function UsageChart({ title, bars }: { title: string; bars: Bar[] }) {
  const { t, i18n } = useTranslation();
  const day = useDay();
  const [active, setActive] = useState<number | null>(null);
  const [table, setTable] = useState(false);
  const top = axisTop(Math.max(0, ...bars.map(bar => bar.value ?? 0)));
  const full = (value: number | null) => value === null ? t('usage.unknown') : value.toLocaleString(i18n.language);
  const short = (value: number) => value.toLocaleString(i18n.language, { notation: 'compact' });
  const states = (['complete', 'partial', 'missing', 'absent', 'empty'] as const).filter(state => bars.some(bar => bar.state === state));

  function onKeyDown(event: KeyboardEvent) {
    const step = event.key === 'ArrowRight' ? 1 : event.key === 'ArrowLeft' ? -1 : 0;
    if (!step) return;
    event.preventDefault();
    setActive(Math.max(0, Math.min(bars.length - 1, (active ?? -1) + step)));
  }

  return (
    <section className="panel space-y-4 p-6">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2>{title}</h2>
        <Button variant="outline" onClick={() => setTable(!table)}>{t(table ? 'usage.asChart' : 'usage.asTable')}</Button>
      </div>
      {!bars.length ? <p className="py-8 text-center text-muted-foreground">{t('usage.noDays')}</p> : table ? (
        <div className="overflow-x-auto">
          <table className="w-full text-sm whitespace-nowrap">
            <thead><tr><th>{t('usage.day')}</th><th>{title}</th><th>{t('usage.status')}</th></tr></thead>
            <tbody className="divide-y">
              {bars.map(bar => (
                <tr key={bar.day}><td>{day(bar.day)}</td><td className="tabular-nums">{full(bar.value)}</td><td>{t('usage.state.' + bar.state)}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
      ) : (
        <>
          <div className="flex gap-3 text-xs text-muted-foreground tabular-nums">
            <div className="flex h-48 flex-col justify-between text-end" aria-hidden>
              <span>{short(top)}</span>{top > 1 && <span>{short(top / 2)}</span>}<span>0</span>
            </div>
            <div className="min-w-0 flex-1">
              <div className="relative flex h-48 border-b" tabIndex={0} role="group" aria-label={title} aria-describedby="usage-readout"
                onKeyDown={onKeyDown} onBlur={() => setActive(null)} onPointerLeave={() => setActive(null)}>
                <div className="pointer-events-none absolute inset-x-0 top-0 border-t" />
                <div className="pointer-events-none absolute inset-x-0 top-1/2 border-t" />
                {bars.map((bar, index) => (
                  <div key={bar.day} data-state={bar.state} onPointerEnter={() => setActive(index)}
                    className={`relative flex h-full flex-1 items-end justify-center px-px ${active === index ? 'bg-muted/70' : ''}`}>
                    <div className={`w-full max-w-6 rounded-t ${fills[bar.state]}`}
                      style={{ height: bar.state === 'missing' ? '100%' : `${100 * (bar.value ?? 0) / top}%` }} />
                    {active === index && (
                      <div className={`pointer-events-none absolute bottom-full z-10 mb-1 rounded-md border bg-card px-3 py-2 whitespace-nowrap shadow-lg ${
                        index < bars.length / 3 ? 'start-0' : index > bars.length * 2 / 3 ? 'end-0' : ''}`}>
                        <p className="text-sm font-semibold text-foreground">{full(bar.value)}</p>
                        <p>{day(bar.day)} · {t('usage.state.' + bar.state)}</p>
                      </div>
                    )}
                  </div>
                ))}
              </div>
              <div className="flex justify-between pt-2" aria-hidden>
                <span>{day(bars[0]!.day)}</span>{bars.length > 1 && <span>{day(bars.at(-1)!.day)}</span>}
              </div>
            </div>
          </div>
          <p id="usage-readout" className="sr-only" aria-live="polite">
            {active !== null && bars[active] && `${day(bars[active].day)}: ${full(bars[active].value)}, ${t('usage.state.' + bars[active].state)}`}
          </p>
          <ul className="flex flex-wrap gap-x-5 gap-y-2 text-sm text-muted-foreground">
            {states.map(state => (
              <li key={state} className="flex items-center gap-2">
                <span className={`size-3 rounded-sm border ${fills[state]}`} aria-hidden />{t('usage.state.' + state)}
              </li>
            ))}
          </ul>
        </>
      )}
    </section>
  );
}
