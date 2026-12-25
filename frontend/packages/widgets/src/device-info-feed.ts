// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@devicechain/client';
import type { DeviceInfo, DevicePresence } from '@devicechain/dashboards';
import { useWidgetTimeRange } from '@devicechain/widget-sdk';
import { useContext, useEffect, useState, type ContextType } from 'react';

import { DeviceInfoSource } from './device-info-source';
import { useHeld } from './use-held';

export type InfoSnapshot<T> =
  | { status: 'ready'; rows: ReadonlyMap<string, T> }
  | { status: 'pending' | 'unsupported' | 'forbidden' | 'failed' };

const PENDING = { status: 'pending' } as const;
const UNSUPPORTED = { status: 'unsupported' } as const;

type Source = NonNullable<ContextType<typeof DeviceInfoSource>>;
interface Result<T> {
  source: Source;
  key: string;
  snapshot: InfoSnapshot<T>;
}

export function useDeviceInfo(tokens: readonly string[], includeAnchors: boolean): InfoSnapshot<DeviceInfo> {
  const source = useContext(DeviceInfoSource);
  const key = JSON.stringify(tokens);
  const [result, setResult] = useState<Result<DeviceInfo> & { includeAnchors: boolean }>();
  useEffect(() => {
    if (!source?.readDeviceInfo || key === '[]') return;
    let live = true;
    const settle = (snapshot: InfoSnapshot<DeviceInfo>) => {
      if (live) setResult({ source, key, includeAnchors, snapshot });
    };
    source.readDeviceInfo(JSON.parse(key) as string[], includeAnchors).then(
      (rows) => settle({ status: 'ready', rows: new Map(rows.map((row) => [row.token, row])) }),
      (error: unknown) => settle({ status: isForbiddenError(error) ? 'forbidden' : 'failed' }),
    );
    return () => { live = false; };
  }, [source, key, includeAnchors]);
  if (!source?.readDeviceInfo) return UNSUPPORTED;
  return result?.key === key && result.source === source && result.includeAnchors === includeAnchors
    ? result.snapshot
    : PENDING;
}

export function useFleetPresence(tokens: readonly string[]): InfoSnapshot<DevicePresence> {
  const source = useContext(DeviceInfoSource);
  const paused = useWidgetTimeRange()?.paused === true;
  const key = JSON.stringify(tokens);
  const [result, setResult] = useState<Result<DevicePresence>>();
  useEffect(() => {
    if (!source?.subscribeDevicePresence || key === '[]') return;
    let live = true;
    const settle = (snapshot: InfoSnapshot<DevicePresence>) => {
      if (live) setResult({ source, key, snapshot });
    };
    const dispose = source.subscribeDevicePresence(JSON.parse(key) as string[], {
      next: (rows) => settle({ status: 'ready', rows: new Map(rows.map((row) => [row.deviceToken, row])) }),
      forbidden: () => settle({ status: 'forbidden' }),
      error: () => settle({ status: 'failed' }),
    });
    return () => {
      live = false;
      dispose();
    };
  }, [source, key]);
  const live: InfoSnapshot<DevicePresence> = !source?.subscribeDevicePresence
    ? UNSUPPORTED
    : result?.key === key && result.source === source ? result.snapshot : PENDING;
  const held = useHeld(live, paused, (snapshot) => snapshot.status === 'ready');
  return live.status === 'ready' ? held : live;
}
