// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Tooltip } from './controls/tooltip';
import { bandAt, css, fontVar, levelColor, type Threshold, type useSeverityColors } from '@devicechain/widget-sdk';

import type { InfoCell } from './device-info-model';
import type { DeviceInfoStrings } from './device-info-strings';
import { formatLastSeen, OFFLINE_LEVEL } from './widgets/device-status';

export function DeviceInfoValue({ cell, words, colors, bands }: {
  cell: InfoCell;
  words: DeviceInfoStrings;
  colors: ReturnType<typeof useSeverityColors>;
  bands?: Threshold[];
}) {
  const band = bands && cell.numeric !== undefined ? bandAt(bands, cell.numeric) : undefined;
  const level = cell.offline ? OFFLINE_LEVEL : band?.level;
  const color = level && level !== 'normal'
    ? levelColor(colors, level)
    : cell.sort === undefined ? css('muted-foreground') : undefined;
  return (
    <Tooltip text={band?.label}><span data-band={level} style={{ color, overflowWrap: 'anywhere' }}>
      {cell.time === undefined ? cell.text : <time dateTime={new Date(cell.time).toISOString()}>{cell.text}</time>}
      {cell.since !== undefined && (
        <span style={{ display: 'block', color: css('muted-foreground'), fontSize: fontVar('sm') }}>
          {words.since} <time dateTime={new Date(cell.since).toISOString()}>{formatLastSeen(cell.since)}</time>
        </span>
      )}
    </span></Tooltip>
  );
}
