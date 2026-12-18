// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { bucketSecondsFor, type HistoryWindow } from '@devicechain/dashboards';

const MINUTE_MS = 60_000;

// Read whole minutes so the rollup's base buckets fit inside the request. Round the
// start up and end just before the last minute boundary (the store's end is inclusive).
export function seedWindow(spanSeconds: number, at: number): HistoryWindow {
  const end = Math.floor(at / MINUTE_MS) * MINUTE_MS;
  const start = Math.ceil((end - spanSeconds * 1000) / MINUTE_MS) * MINUTE_MS;
  return {
    startTime: new Date(start).toISOString(),
    endTime: new Date(end - 1).toISOString(),
    intervalSeconds: bucketSecondsFor(Math.max(60, (end - start) / 1000)),
  };
}
