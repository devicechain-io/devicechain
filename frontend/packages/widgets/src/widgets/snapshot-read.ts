// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// One question a widget asks of stored history, read as a whole and again on a timer. A failed refresh
// keeps the last answer and says it is old; another question drops it; a slow read is never joined by
// the next tick's.

import { isForbiddenError } from '@devicechain/client';
import { DEFAULT_TIME_RANGE_SECONDS, MAX_ABSOLUTE_SPAN_SECONDS, type DatasourceSelector, type WidgetDataSource } from '@devicechain/dashboards';
import { useWidgetTimeRange } from '@devicechain/widget-sdk';
import { useEffect, useRef, useState } from 'react';

import { useBoardRead, useReadingRefresh } from '../reading-feeds';

export type SnapshotSource = Pick<WidgetDataSource, 'now' | 'bucketMeasurements' | 'latestMeasurements' | 'readMembers' | 'readLocationHistory' | 'boardRefresh'>;
export type Snapshot<T> = { status: 'loading' | 'forbidden' | 'failed' } | { status: 'ready'; value: T; stale: boolean };

const RETRY_SECONDS = 60;

/** The board's time range as a stored read needs it. `pausedAt` is set for a paused or a fixed range. */
export function useSnapshotRange() {
  const range = useWidgetTimeRange();
  const absolute = range?.absolute;
  const span = absolute ? (absolute.toMs - absolute.fromMs) / 1000 : range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS;
  const pausedAt = absolute?.toMs ?? (range?.paused ? range.pausedAt : undefined);
  return { span, pausedAt, inRange: span > 0 && span <= MAX_ABSOLUTE_SPAN_SECONDS };
}

/** `key` holds every input of the question by value, and `ready` whether it can be asked. */
export function useSnapshot<T>(
  source: SnapshotSource, key: string, ready: boolean, range: { span: number; pausedAt: number | undefined }, read: (at: number) => Promise<T>,
): Snapshot<T> {
  const question = JSON.stringify([key, range.span, range.pausedAt]);
  const every = Math.min(300, Math.max(RETRY_SECONDS, range.span / 36));
  const tick = useReadingRefresh(ready && range.pausedAt === undefined, every * 1000);
  const { refresh, watch } = useBoardRead(source, question, ready);
  const [held, setHeld] = useState<{ source: SnapshotSource; question: string; answer: Snapshot<T> }>();
  const reading = useRef<object | undefined>(undefined);

  // A pass belongs to its question: another one, or leaving, drops it.
  useEffect(() => () => { reading.current = undefined; }, [source, question, ready]);

  useEffect(() => {
    if (!ready || reading.current) return;
    const pass = (reading.current = {});
    void read(range.pausedAt ?? source.now?.() ?? Date.now()).then(
      (value) => {
        if (reading.current !== pass) return;
        reading.current = undefined;
        watch.current?.settle('ready');
        setHeld({ source, question, answer: { status: 'ready', value, stale: false } });
      },
      (error: unknown) => {
        if (reading.current !== pass) return;
        reading.current = undefined;
        const forbidden = isForbiddenError(error);
        watch.current?.settle(forbidden ? 'unavailable' : 'failed');
        setHeld((before) => ({
          source, question,
          answer: !forbidden && before?.source === source && before.question === question && before.answer.status === 'ready'
            ? { ...before.answer, stale: true } : { status: forbidden ? 'forbidden' : 'failed' },
        }));
      },
    );
    // `question` holds every input of the read by value.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source, question, ready, tick, refresh]);

  return held?.source === source && held.question === question ? held.answer : { status: 'loading' };
}

/** Whether a source that names devices has been chosen. */
export function isSourceChosen(ds: DatasourceSelector | undefined): boolean {
  if (ds?.kind === 'device') return ds.deviceToken !== '';
  if (ds?.kind === 'anchor') return ds.anchor.targetToken !== '';
  return ds?.kind === 'fleet' && ds.target.token !== '';
}
