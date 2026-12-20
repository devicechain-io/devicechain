// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Tooltip } from './controls/tooltip';
// The fitted DOM readout and the explained empty state the level-and-indicator widgets share.
// DOM, not canvas text, so the readability gate can measure it.

import {
  css,
  fitValueFont,
  fitValueFontCss,
  FIT_MIN_FONT_PX,
  fontVar,
  spaceVar,
  useStickyChars,
} from '@devicechain/widget-sdk';

import type { LevelStrings } from './level-strings';
import type { ScalePosition } from './value-scale';

// The room the readout may fill (a box inside the frame's content column) and the density scale.
export interface ReadoutRoom {
  size: { width: number; height: number };
  scale: number;
}

// The words the off-scale marker is labelled with; the only strings the readout itself reads.
export type MarkerStrings = Pick<LevelStrings, 'aboveScale' | 'belowScale'>;

// A readout that can be marked off-scale must be handed the marker's label, so an unlabelled
// marker cannot be written; one that is never marked (the gauge) needs no strings at all, which
// keeps the level-strings table out of an eager widget's bundle.
export type LevelReadoutProps = ReadoutRoom & {
  text: string;
  unit?: string;
  color?: string;
} & (
    | {
        // Set when the value lies off the scale: a marker is drawn beside it.
        position?: ScalePosition;
        strings: MarkerStrings;
      }
    | { position?: undefined; strings?: undefined }
  );

const MARKER = { above: '▲', below: '▼' } as const;

export function LevelReadout({ text, unit, color, position, size, scale, strings }: LevelReadoutProps) {
  const hasUnit = unit !== undefined && unit !== '';
  const marked = position === 'above' || position === 'below';
  // The unit and the marker render at half size, so each counts for half its characters.
  const chars = useStickyChars(text.length + (hasUnit ? Math.ceil(unit.length / 2) + 1 : 0) + (marked ? 1 : 0));
  const floor = Math.round(FIT_MIN_FONT_PX * scale);
  const measured = size.width > 0 && size.height > 0;
  const px = measured ? fitValueFont(size, chars, { floor }) : undefined;
  const font = px ?? fitValueFontCss(chars, { floor });
  const half = px !== undefined ? Math.round(px / 2) : `calc(${font} / 2)`;
  return (
    <div
      data-level-readout=""
      style={{
        fontSize: font,
        fontWeight: 600,
        lineHeight: 1.1,
        whiteSpace: 'nowrap',
        fontVariantNumeric: 'tabular-nums',
        color: color ?? css('foreground'),
        textAlign: 'center',
      }}
    >
      {text}
      {hasUnit ? (
        <span style={{ fontSize: half, color: css('muted-foreground'), marginLeft: spaceVar(1) }}>{unit}</span>
      ) : null}
      {marked ? (
        <Tooltip text={position === 'above' ? strings.aboveScale : strings.belowScale}><span
          role="img"
          aria-label={position === 'above' ? strings.aboveScale : strings.belowScale}
          style={{ fontSize: half, color: css('muted-foreground'), marginLeft: spaceVar(1) }}
        >
          {MARKER[position]}
        </span></Tooltip>
      ) : null}
    </div>
  );
}

export const BAND_LABEL_ROOM_PX = 20;

// The height a band label needs when it wraps: its text set at the label's own font (the `sm`
// token, 12 px, 1.2 line height) across `width`. An estimate by glyph class, not a measurement,
// so the card can decide its layout from props alone and the same label always decides the same
// way. At least one line's budget; at most three lines (a longer label is cut by the card).
const LABEL_FONT_PX = 12;
const LABEL_MAX_LINES = 3;
export function bandLabelRoom(label: string, width: number, scale: number): number {
  const ink = Array.from(label).reduce((total, ch) => total + ((ch.codePointAt(0) ?? 0) < 0x250 ? 0.55 : 1), 0) * LABEL_FONT_PX * scale;
  const lines = Math.min(LABEL_MAX_LINES, Math.max(1, Math.ceil(ink / Math.max(1, width))));
  return Math.max(BAND_LABEL_ROOM_PX * scale, Math.ceil(lines * LABEL_FONT_PX * 1.2 * scale));
}

// `inline` is for a card with no height to spare under its figure: the label then sits beside the
// number on one line, cut with an ellipsis rather than wrapped (the number's own title still names the band).
export function BandLabel({ label, inline }: { label: string; inline?: boolean }) {
  return (
    <div
      data-band-label=""
      data-band-label-inline={inline ? '' : undefined}
      style={{
        flex: inline ? '0 1 auto' : '0 0 auto',
        fontSize: fontVar('sm'),
        lineHeight: 1.2,
        color: css('foreground'),
        ...(inline ? { minWidth: 0, whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' } : { overflowWrap: 'anywhere' }),
      }}
    >
      {label}
    </div>
  );
}

// Why there is nothing to draw: a short sentence in the widget's own box, never a fake value.
export function LevelEmpty({ message }: { message: string }) {
  return (
    <div
      data-level-empty=""
      style={{
        display: 'flex',
        alignItems: 'center',
        justifyContent: 'center',
        height: '100%',
        textAlign: 'center',
        color: css('muted-foreground'),
        fontSize: fontVar('sm'),
        overflowWrap: 'anywhere',
      }}
    >
      {message}
    </div>
  );
}
