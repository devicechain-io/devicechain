// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Button } from '../controls/base';
import { useContext, useRef, useState, type CSSProperties } from 'react';
import { isValidToken } from '@devicechain/client';
import { DEFAULT_TIME_RANGE_SECONDS, type MeasurementSample, type WidgetDataSource } from '@devicechain/dashboards';
import {
  bandAt,
  css,
  fontVar,
  formatAge,
  formatValue,
  levelColor,
  newestSampleTime,
  optNumber,
  optString,
  parseThresholds,
  spaceVar,
  useFreshness,
  useMeasurementStream,
  useSeverityColors,
  useWidgetTimeRange,
  type Threshold,
} from '@devicechain/widget-sdk';

import { IMAGE_HOTSPOT_LIMIT } from '../builtin-descriptors';
import {
  DEFAULT_HOTSPOT_HANDLER, DefaultImageHotspotActions, ImageHotspotActions, type ImageHotspotAction,
} from '../image-hotspot-actions';
import { hotspotBandName, levelStrings } from '../level-strings';
import { newestActual, useExactSeed } from '../reading-feeds';
import { WidgetDataSourceContext } from '../widget-data-source';

export { ImageHotspotActionsProvider, type ImageHotspotAction } from '../image-hotspot-actions';

export interface ImageHotspot {
  x: number;
  y: number;
  label?: string;
  labelMode?: 'name' | 'value' | 'both';
  unit?: string;
  deviceToken?: string;
  measurement?: string;
  warningAt?: number;
  warningState?: string;
  action?: ImageHotspotAction;
  thresholds: Threshold[];
}

export function readHotspots(value: unknown, thresholds: unknown): ImageHotspot[] {
  if (!Array.isArray(value)) return [];
  const hotspots: ImageHotspot[] = [];
  for (const entry of value.slice(0, IMAGE_HOTSPOT_LIMIT)) {
    if (typeof entry !== 'object' || entry === null || Array.isArray(entry)) continue;
    const row: Record<string, unknown> = entry;
    const x = optNumber(row, 'x');
    const y = optNumber(row, 'y');
    if (x === undefined || y === undefined || x < 0 || x > 1 || y < 0 || y > 1) continue;
    const deviceToken = optString(row, 'deviceToken')?.trim() || undefined;
    const boardToken = optString(row, 'boardToken')?.trim();
    const actionKind = optString(row, 'action');
    const labelMode = optString(row, 'labelMode');
    const measurement = optString(row, 'measurement')?.trim() || undefined;
    let action: ImageHotspotAction | undefined;
    if (actionKind === 'device' && deviceToken) action = { kind: 'device', deviceToken };
    if (actionKind === 'board' && boardToken) action = { kind: 'board', boardToken, deviceToken };
    if (actionKind === 'anchor') {
      const relationship = optString(row, 'relationship')?.trim();
      const targetToken = optString(row, 'targetToken')?.trim();
      const targetType = optString(row, 'targetType');
      if (relationship && targetToken && isValidToken(targetToken) &&
        (targetType === 'area' || targetType === 'asset' || targetType === 'customer')) {
        action = { kind: 'anchor', anchor: { relationship, targetType, targetToken } };
      }
    }

    hotspots.push({
      x, y, action, deviceToken, measurement,
      label: typeof row.label === 'string' ? row.label.trim() : undefined,
      labelMode: labelMode === 'name' || labelMode === 'value' || labelMode === 'both' ? labelMode : undefined,
      unit: optString(row, 'unit')?.trim(),
      warningAt: optNumber(row, 'warningAt'),
      warningState: optString(row, 'warningState'),
      thresholds: measurement && Array.isArray(thresholds)
        ? parseThresholds(thresholds.filter((entry: unknown) =>
          typeof entry === 'object' && entry !== null && 'measurement' in entry && entry.measurement === measurement))
        : [],
    });
  }
  return hotspots;
}

export function useHotspotActivation(selectionTarget: string | undefined, openBoardSlot: string | undefined) {
  const handler = useContext(ImageHotspotActions);
  const { select, navigate, slots } = useContext(DefaultImageHotspotActions);

  return (action: ImageHotspotAction | undefined): (() => void) | undefined => {
    if (!action) return undefined;
    if (handler !== DEFAULT_HOTSPOT_HANDLER) return handler && (() => handler(action));
    if (action.kind === 'board') {
      if (!navigate || !isValidToken(action.boardToken)) return undefined;
      const boardToken = action.boardToken;
      if (openBoardSlot && action.deviceToken && isValidToken(action.deviceToken)) {
        const deviceToken = action.deviceToken;
        return () => navigate({ boardToken, slot: openBoardSlot, deviceToken });
      }
      return () => navigate({ boardToken, slot: '', deviceToken: '' });
    }
    if (!select || !selectionTarget || !slots || !Object.prototype.hasOwnProperty.call(slots, selectionTarget)) return undefined;
    const slot = slots[selectionTarget];
    if (slot.type !== action.kind || slot.scope?.strategy === 'first') return undefined;
    if (action.kind === 'device' && !isValidToken(action.deviceToken)) return undefined;
    return () => select({ slot: selectionTarget, binding: action });
  };
}

export interface HotspotLabelRect {
  left: number;
  top: number;
  width: number;
  height: number;
}

interface MarkerProps {
  hotspot: ImageHotspot;
  left: number;
  top: number;
  visible: boolean;
  activate?: () => void;
  caption?: HotspotLabelRect;
}

export function HotspotMarker(props: MarkerProps) {
  const hub = useContext(WidgetDataSourceContext);
  const { deviceToken, measurement } = props.hotspot;
  return hub && deviceToken && measurement
    ? <LiveMarker {...props} hub={hub} deviceToken={deviceToken} measurement={measurement} />
    : <Marker {...props} />;
}

function LiveMarker({ hub, deviceToken, measurement, ...props }: MarkerProps & {
  hub: WidgetDataSource;
  deviceToken: string;
  measurement: string;
}) {
  return <Marker {...props} sample={useMarkerReading(hub, deviceToken, measurement)} />;
}

// The newest reading of one device's measurement: the stored one until a newer one arrives, then the
// live one. Compared by observation time, so a delayed reading never replaces a newer one. A stored
// read that fails, or a source without one, leaves the marker to the live feed alone.
function useMarkerReading(hub: WidgetDataSource, deviceToken: string, measurement: string): MeasurementSample | undefined {
  const range = useWidgetTimeRange();
  const pausedAt = range?.paused ? range.pausedAt : undefined;
  const live = !range?.absolute;
  const names = [measurement];
  const [reconnects, setReconnects] = useState(0);
  const stream = useMeasurementStream(hub, live ? { kind: 'device', deviceToken, measurements: names } : undefined, {
    window: 1, pausedAt, onReconnect: () => setReconnects((n) => n + 1),
  });
  const seed = useExactSeed(hub, live ? deviceToken : undefined, names, range?.spanSeconds ?? DEFAULT_TIME_RANGE_SECONDS, pausedAt, reconnects);
  // The newest reading seen so far. A pause starts another stored read, and without this a marker that
  // shows a stored reading would lose it while that read runs.
  const scope = JSON.stringify([deviceToken, measurement, live]);
  const seen = useRef<{ hub: WidgetDataSource; scope: string; sample?: MeasurementSample }>({ hub, scope });
  if (seen.current.hub !== hub || seen.current.scope !== scope) seen.current = { hub, scope };
  const readings = [
    seen.current.sample,
    ...(seed?.status === 'ready' ? seed.samples : []),
    stream.latest[measurement],
  ].filter((reading) => reading !== undefined);
  seen.current.sample = newestActual(undefined, readings)[measurement];
  if (stream.error) return undefined;
  const arrived = stream.latest[measurement];
  // A live reading without a time cannot be compared: it is what the device sent last.
  if (arrived && !Number.isFinite(Date.parse(arrived.occurredTime ?? ''))) return arrived;
  return newestActual(pausedAt, readings)[measurement];
}

function Marker({ hotspot, left, top, visible, activate, caption, sample }: MarkerProps & { sample?: MeasurementSample }) {
  const severity = useSeverityColors();
  const freshness = useFreshness(visible && sample ? newestSampleTime({ [sample.name]: sample }) : undefined, undefined);
  if (!visible) return null;
  const numeric = typeof sample?.value === 'number' && Number.isFinite(sample.value) ? sample.value : undefined;
  const state = sample?.textValue ?? undefined;
  const band = bandAt(hotspot.thresholds, numeric);
  const bandColor = levelColor(severity, band?.level);
  const warning = numeric !== undefined
    ? hotspot.thresholds.length === 0 && hotspot.warningAt !== undefined && numeric >= hotspot.warningAt
    : state !== undefined && state === hotspot.warningState;
  const reading = numeric !== undefined ? [formatValue(numeric), hotspot.unit].filter(Boolean).join(' ') : state;
  const name = hotspot.label || hotspot.deviceToken || hotspot.measurement ||
    (hotspot.action?.kind === 'anchor' ? hotspot.action.anchor.targetToken : undefined);
  const value = reading ?? levelStrings().noData;
  const label = [name, value, band && (band.label?.trim() || hotspotBandName(band.level)),
    reading !== undefined && freshness && formatAge(freshness.age)].filter(Boolean).join(' · ');
  const style: CSSProperties = {
    position: 'absolute',
    left,
    top,
    transform: 'translate(-50%, -50%)',
    boxSizing: 'border-box',
    width: `max(24px, ${spaceVar(4)})`,
    height: `max(24px, ${spaceVar(4)})`,
    border: `3px solid ${css('background')}`,
    borderRadius: '50%',
    boxShadow: `0 0 0 1px ${css('foreground')}`,
    outlineOffset: 2,
    padding: 0,
    background: bandColor ?? (warning ? severity.warning : reading === undefined ? css('muted-foreground') : css('chart-1')),
  };
  const marker = { 'data-image-hotspot': '', 'aria-label': label, title: label };
  const showName = hotspot.labelMode !== 'value' && name;
  const showValue = hotspot.labelMode !== 'name';
  return (
    <>
      {activate
        ? <Button {...marker} type="button" style={{ ...style, cursor: 'pointer' }} onClick={activate} />
        : <span {...marker} role="img" tabIndex={0} style={style} />}
      {caption && (showName || showValue) && (
        <span aria-hidden="true" data-image-hotspot-label="" style={{
          ...caption, position: 'absolute', boxSizing: 'border-box', pointerEvents: 'none',
          display: 'flex', alignItems: 'center', paddingInline: spaceVar(2),
          background: css('background'), color: css('foreground'),
          border: `1px solid ${css('foreground')}`, borderInlineStart: bandColor ? `4px solid ${bandColor}` : undefined,
          borderRadius: 5, fontSize: fontVar('sm'), lineHeight: 1.45, fontWeight: 600, whiteSpace: 'nowrap',
          overflow: 'hidden', fontVariantNumeric: 'tabular-nums',
        }}>
          {showName && <span style={ellipsis}>{name}</span>}
          {showName && showValue && <span style={{ flexShrink: 0, whiteSpace: 'pre' }}>{' · '}</span>}
          {showValue && <span style={{ ...ellipsis, flexShrink: 0, maxWidth: showName ? '65%' : '100%' }}>{value}</span>}
        </span>
      )}
    </>
  );
}

const ellipsis: CSSProperties = { minWidth: 0, overflow: 'hidden', textOverflow: 'ellipsis' };
