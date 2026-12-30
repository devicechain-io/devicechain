// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The last readings of the devices of a building, for the console's building pages and the building
// widget. Not part of the published package.
import { useEffect, useState } from 'react';

export const REFRESH_MS = 60_000;
/** There is no read for many devices at once, so a few are asked at a time. */
const AT_ONCE = 6;

/**
 * Read again every minute while the page is in view. A device that is no longer asked for has none: its
 * last one would stay as it was and look current. The same goes for all of them when `read` changes, which
 * it does with whoever reads. `read` is null when they may not be read, and must keep its identity otherwise.
 */
export function useDeviceReadings<R>(devices: readonly string[], read: ((device: string) => Promise<R[]>) | null, owned: () => boolean): ReadonlyMap<string, R[] | 'failed'> {
  const [readings, setReadings] = useState<ReadonlyMap<string, R[] | 'failed'>>(new Map());
  const key = devices.join('\n');
  const [asked, setAsked] = useState({ key, read });
  if (asked.key !== key || asked.read !== read) {
    setAsked({ key, read });
    const wanted = new Set(asked.read === read ? devices : []);
    setReadings(new Map([...readings].filter(([device]) => wanted.has(device))));
  }
  useEffect(() => {
    if (!read || !key) return;
    let stopped = false;
    let timer: number | undefined;
    const live = () => !stopped && owned();
    const round = async () => {
      const waiting = document.hidden ? [] : key.split('\n');
      await Promise.all(Array.from({ length: AT_ONCE }, async () => {
        for (let token = waiting.shift(); token && live(); token = waiting.shift()) {
          const device = token;
          const answer = await read(device).catch(() => 'failed' as const);
          if (live()) setReadings((old) => new Map(old).set(device, answer));
        }
      }));
      if (live()) timer = window.setTimeout(() => void round(), REFRESH_MS);
    };
    void round();
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [key, read, owned]);
  return readings;
}
