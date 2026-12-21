// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { withBindParams } from './deep-link';
import { withStateStack } from './dashboard-states';
import { isValidSpanSeconds, presetIdOf, rangeWindow, type TimeRangeState } from './time-range';

export interface BoardTarget {
  boardToken: string;
  // Empty strings open the destination without overriding one of its bindings.
  slot: string;
  deviceToken: string;
}

// Preserve an authored live span even when it is not one of the range presets.
export function boardSpanFromSearch(search: string): number | undefined {
  const value = Number(new URLSearchParams(search).get('spanSeconds'));
  return isValidSpanSeconds(value) ? value : undefined;
}

export function withBoardRange(search: string, range: TimeRangeState): URLSearchParams {
  const params = new URLSearchParams(search);
  for (const key of ['range', 'spanSeconds', 'paused', 'from', 'to']) params.delete(key);
  if (range.paused) {
    const { startTime, endTime } = rangeWindow(range, Date.now());
    params.set('from', startTime);
    params.set('to', endTime);
  } else {
    const preset = presetIdOf(range.spanSeconds);
    if (preset) params.set('range', preset);
    else params.set('spanSeconds', String(range.spanSeconds));
  }
  return params;
}

export function boardTargetParams(search: string, target: BoardTarget, range: TimeRangeState): URLSearchParams {
  const binds = target.slot && target.deviceToken ? { [target.slot]: target.deviceToken } : {};
  return withBoardRange(withBindParams(withStateStack(search, []).toString(), binds), range);
}
