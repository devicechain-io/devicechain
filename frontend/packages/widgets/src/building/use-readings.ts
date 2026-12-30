// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The last readings of the devices of a building, for the console's building pages and the building
// widget. Not part of the published package.
import { useEffect, useRef, useState, useSyncExternalStore } from 'react';

export const REFRESH_MS = 60_000;
/** There is no read for many devices at once, so a few are asked at a time. */
const AT_ONCE = 6;

const watchVisible = (changed: () => void) => {
  document.addEventListener('visibilitychange', changed);
  return () => document.removeEventListener('visibilitychange', changed);
};
/** Whether the page is in view. */
export const useVisible = () => useSyncExternalStore(watchVisible, () => !document.hidden, () => true);

/**
 * Read again every minute while the page is in view, and at once when it comes back. A device that is no
 * longer asked for has none: its last one would stay as it was and look current. The same goes for all of
 * them when `read` changes, which it does with whoever reads. `read` is null when they may not be read, and
 * must keep its identity otherwise.
 *
 * `paused` keeps what was read, also of a device not asked for now. Only a device without readings is still
 * read, until it has answered: so a board that opens paused holds a whole round, not the first answer.
 */
export function useDeviceReadings<R>(devices: readonly string[], read: ((device: string) => Promise<R[]>) | null, owned: () => boolean, paused = false): ReadonlyMap<string, R[] | 'failed'> {
  const [readings, setReadings] = useState<ReadonlyMap<string, R[] | 'failed'>>(new Map());
  const visible = useVisible();
  const key = devices.join('\n');
  const [asked, setAsked] = useState({ key, read, paused });
  if (asked.key !== key || asked.read !== read || asked.paused !== paused) {
    setAsked({ key, read, paused });
    const wanted = new Set(devices);
    if (asked.read !== read || !paused) setReadings(new Map(asked.read === read ? [...readings].filter(([device]) => wanted.has(device)) : []));
  }
  const known = useRef(readings);
  useEffect(() => { known.current = readings; }, [readings]);
  useEffect(() => {
    if (!read || !key || !visible) return;
    let stopped = false;
    let timer: number | undefined;
    const live = () => !stopped && !document.hidden && owned();
    const round = async () => {
      const waiting = key.split('\n').filter((device) => !paused || !Array.isArray(known.current.get(device)));
      if (waiting.length === 0) return;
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
  }, [key, read, owned, paused, visible]);
  return readings;
}
