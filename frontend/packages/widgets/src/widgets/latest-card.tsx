// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Tooltip } from '../controls/tooltip';
import { DeviceDrill } from '../device-drill';

import { OpenBoardButton, useDeviceNavigation } from '../board-navigation';

// latest-card — the current value of one measurement, big and legible.

import { useContext, useMemo } from 'react';

import {
  bandAt,
  css,
  defineWidget,
  fitValueFont,
  fitValueFontCss,
  FIT_MIN_FONT_PX,
  flashTextStyle,
  fontVar,
  formatTimestamp,
  formatValue,
  levelColor,
  optBoolean,
  optNumber,
  optString,
  optThresholds,
  pickSample,
  primaryMeasurementName,
  spaceVar,
  useSeverityColors,
  useStickyChars,
  useFlashOnChange,
  useWidgetTimeZone,
  WidgetFrame,
  type WidgetProps,
} from '@devicechain/widget-sdk';

import { builtinWidgetDescriptors } from '../builtin-descriptors';
import { BroadcastMotionContext } from '../broadcast-motion';
import { NoReading } from './no-reading-lazy';
import { bandLabelRoom, BandLabel } from '../level-readout';
import { PeriodDelta, type Comparison } from '../period-delta';

// The room a timestamp line needs under the value. The frame's content column (what the
// widget scale reports) is already net of the frame's padding.
const TIMESTAMP_ROOM_PX = 18;
// The unit is half the number's size, but not below this while the line has the width for it.
const UNIT_MIN_FONT_PX = 10;
// The least width a label beside the number may be left with before it stacks under it instead.
const INLINE_LABEL_MIN_PX = 64;

export function LatestCard({ widget, data: base }: WidgetProps) {
  const broadcastMotion = useContext(BroadcastMotionContext);
  // The period comparison rides on the feed's data beside the fields every widget gets; the exported
  // signature stays `WidgetProps`.
  const data = base as WidgetProps['data'] & { comparison?: Comparison };
  const severity = useSeverityColors();
  const timeZone = useWidgetTimeZone();
  const name = primaryMeasurementName(widget);
  const sample = pickSample(data.latest, name);
  const comparison = data.comparison;
  const navigation = useDeviceNavigation(widget);
  const deviceToken = widget.datasource?.kind === 'device' ? widget.datasource.deviceToken : undefined;
  const boardAction = navigation && deviceToken ? <OpenBoardButton label={navigation.label} open={() => navigation.run(deviceToken)} /> : null;

  const title = optString(widget.options, 'title') ?? name;
  const unit = optString(widget.options, 'unit');
  const precision = optNumber(widget.options, 'precision');
  const display = formatValue(sample?.value, precision);
  // The value reads in the colour of the band it falls in; below the lowest threshold (or with
  // none, or in a `normal` band) it keeps the foreground: colour only for the abnormal.
  const thresholds = useMemo(() => optThresholds(widget.options, 'thresholds'), [widget.options]);
  const band = bandAt(thresholds, sample?.value);
  const wantsLabel = optBoolean(widget.options, 'showBandLabel');
  const bandLabel = wantsLabel ? band?.label : undefined;
  // The longest label any band can show: what a comparison card sets aside so crossing a limit
  // never moves its number.
  const widestLabel = useMemo(
    () => thresholds.reduce((widest, t) => (Array.from(t.label ?? '').length > Array.from(widest).length ? (t.label ?? '') : widest), ''),
    [thresholds],
  );
  const valueColor = levelColor(severity, band?.level) ?? css('foreground');

  // Opt-in directional flash: tint the number green/red on a rise/fall, then fade back. The
  // identity (device + measurement) suppresses a false flash when an anchor's single slot
  // interleaves values across member devices, or the shown measurement switches.
  const flashDirection = useFlashOnChange(
    sample?.value,
    optBoolean(widget.options, 'flashOnChange'),
    sample && `${sample.deviceToken}:${sample.name}`,
  );

  // Fit the value to the card from both dimensions and the string length (the unit renders at
  // half size, so it counts for half its characters).
  // Sticky: the longest length seen lately, so a value crossing 9.99 -> 10.01 holds its size.
  const chars = useStickyChars(display.length + (sample?.value != null && unit ? Math.ceil(unit.length / 2) + 1 : 0));
  const frame = (
    <WidgetFrame title={title} severity={band?.level} sampleTime={sample?.occurredTime ?? null}>
      {({ size, scale }) => {
        // No reading: say why, rather than print a bare dash.
        if (sample?.value == null) {
          const empty = <NoReading unbound={widget.datasource?.kind === 'unbound'} measurement={name} />;
          return <>{boardAction}{comparison ? <div>{empty}<PeriodDelta comparison={comparison} /></div> : empty}</>;
        }
        // Measured: the JS curve. Unmeasured (first frame): the SAME curve in cq units, resolved
        // by the browser against the frame's content column, so there is no fallback-size flash.
        const floor = Math.round(FIT_MIN_FONT_PX * scale);
        const measured = size.width > 0 && size.height > 0;
        // The number is the size it would be with no band label: the label never takes room from
        // it (the reading in trouble must not be the smallest on the board). A period comparison
        // reserves its two lines, and, while there is room for it, the label's line too -- decided
        // from the option and the widest label, never from the band the reading is in, so the
        // number is the same size on either side of a limit.
        const comparisonRoom = comparison ? 2 * TIMESTAMP_ROOM_PX * scale : 0;
        const widestRoom = bandLabelRoom(widestLabel, size.width, scale);
        const stackReserve =
          comparison && wantsLabel && size.height - comparisonRoom - widestRoom >= 2 * floor ? widestRoom : 0;
        const reserved = comparisonRoom + stackReserve;
        const figure = reserved ? { ...size, height: Math.max(0, size.height - reserved) } : size;
        const valuePx = measured ? fitValueFont(figure, chars, { floor }) : undefined;
        const valueFont = valuePx ?? fitValueFontCss(chars, { floor });
        const unitFloor = Math.round(UNIT_MIN_FONT_PX * scale);
        const halfPx = valuePx === undefined ? undefined : Math.round(valuePx / 2);
        const lineWidth = valuePx === undefined ? 0 : 0.65 * (display.length * valuePx + ((unit?.length ?? 0) + 1) * unitFloor);
        const unitPx = halfPx !== undefined && halfPx < unitFloor && lineWidth <= size.width ? unitFloor : halfPx;
        // What is left under the number. The label takes it first, then the timestamp. A card with
        // no room for the label's line puts it beside the number if the number leaves it a
        // readable width; otherwise it stacks anyway and the card scrolls, because a label
        // that cannot be seen is worse than one that must be scrolled to. Unmeasured (first frame,
        // jsdom) there is room for everything.
        const labelRoom = bandLabel ? bandLabelRoom(bandLabel, size.width, scale) : 0;
        const spare = valuePx === undefined ? Infinity : size.height - reserved - Math.ceil(valuePx * 1.1);
        const besideWidth = valuePx === undefined ? Infinity : size.width - Math.ceil(chars * 0.65 * valuePx) - 8 * scale;
        const fitsBelow = comparison ? stackReserve > 0 : spare >= labelRoom;
        const labelBelow = !!bandLabel && (fitsBelow || besideWidth < INLINE_LABEL_MIN_PX * scale);
        const labelBeside = !!bandLabel && !labelBelow;
        const showTimestamp = !comparison && spare - (labelBelow ? labelRoom : 0) >= TIMESTAMP_ROOM_PX * scale;
        const valueNode = (
          <Tooltip text={band?.label}><div
            data-latest-readout={broadcastMotion ? '' : undefined}
            data-threshold-level={band?.level}
            style={{
              fontSize: valueFont,
              fontWeight: 600,
              lineHeight: 1.1,
              // One line, and digits of one width: the fit counts characters, so a live value
              // must not wrap or shift sideways as its digits change.
              whiteSpace: 'nowrap',
              fontVariantNumeric: 'tabular-nums',
              color: valueColor,
              ...flashTextStyle(flashDirection),
            }}
          >
            {display}
            {sample?.value != null && unit ? (
              <span
                style={{
                  fontSize: unitPx ?? `calc(${valueFont} / 2)`,
                  color: css('muted-foreground'),
                  marginLeft: spaceVar(1),
                }}
              >
                {unit}
              </span>
            ) : null}
          </div></Tooltip>
        );
        return (
          <div
            style={{
              display: 'flex',
              flexDirection: 'column',
              justifyContent: 'safe center',
              height: '100%',
              boxSizing: 'border-box',
              overflow: comparison || labelBelow ? 'auto' : 'hidden',
            }}
          >
            {labelBeside ? (
              <div style={{ display: 'flex', alignItems: 'baseline', gap: spaceVar(2), minWidth: 0 }}>
                {valueNode}
                <BandLabel label={bandLabel} inline />
              </div>
            ) : valueNode}
            {labelBelow ? <BandLabel label={bandLabel} /> : null}
            {sample?.occurredTime && showTimestamp ? (
              <div style={{ fontSize: fontVar('xs'), color: css('muted-foreground'), marginTop: spaceVar(1) }}>
                {formatTimestamp(sample.occurredTime, timeZone)}
              </div>
            ) : null}
            {comparison && <PeriodDelta comparison={comparison} precision={precision} unit={unit} />}
            {boardAction}
          </div>
        );
      }}
    </WidgetFrame>
  );
  // Keep the card's existing board button independent of the host's selection capability.
  return <DeviceDrill widget={widget} boardLink={false}>{frame}</DeviceDrill>;
}

// The registration: this widget's portable descriptor paired with its component, declared
// through the same public `defineWidget` a third-party package uses.
export const latestCardWidget = defineWidget({
  descriptor: builtinWidgetDescriptors['latest-card'],
  implementation: { kind: 'trusted-react', component: LatestCard },
});
