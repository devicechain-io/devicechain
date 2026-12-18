// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useContext, type CSSProperties } from 'react';
import type { MeasurementSample, WidgetDataSource } from '@devicechain/dashboards';
import {
  css,
  formatValue,
  optNumber,
  optString,
  spaceVar,
  useMeasurementStream,
  useSeverityColors,
  useWidgetTimeRange,
} from '@devicechain/widget-sdk';

import { IMAGE_HOTSPOT_LIMIT } from '../builtin-descriptors';
import { levelStrings } from '../level-strings';

export type ImageHotspotAction =
  | { kind: 'device'; deviceToken: string }
  | { kind: 'board'; boardToken: string; deviceToken?: string };

const ActionContext = createContext<((action: ImageHotspotAction) => void) | undefined>(undefined);

/** Supply a handler to make configured hotspot actions available. The host owns routing and access checks. */
export const ImageHotspotActionsProvider = ActionContext.Provider;
export const ImageHotspotSource = createContext<WidgetDataSource | undefined>(undefined);

export interface ImageHotspot {
  x: number;
  y: number;
  label?: string;
  deviceToken?: string;
  measurement?: string;
  warningAt?: number;
  warningState?: string;
  action?: ImageHotspotAction;
}

export function readHotspots(value: unknown): ImageHotspot[] {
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
    let action: ImageHotspotAction | undefined;
    if (actionKind === 'device' && deviceToken) action = { kind: 'device', deviceToken };
    if (actionKind === 'board' && boardToken) action = { kind: 'board', boardToken, deviceToken };

    hotspots.push({
      x, y, action, deviceToken,
      label: typeof row.label === 'string' ? row.label.trim() : undefined,
      measurement: optString(row, 'measurement')?.trim() || undefined,
      warningAt: optNumber(row, 'warningAt'),
      warningState: optString(row, 'warningState'),
    });
  }
  return hotspots;
}

interface MarkerProps {
  hotspot: ImageHotspot;
  left: number;
  top: number;
  visible: boolean;
}

export function HotspotMarker(props: MarkerProps) {
  const hub = useContext(ImageHotspotSource);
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
  const range = useWidgetTimeRange();
  const datasource = range?.absolute ? undefined : { kind: 'device' as const, deviceToken, measurements: [measurement] };
  const data = useMeasurementStream(hub, datasource, { window: 1, pausedAt: range?.paused ? range.pausedAt : undefined });
  return <Marker {...props} sample={data.error ? undefined : data.latest[measurement]} />;
}

function Marker({ hotspot, left, top, visible, sample }: MarkerProps & { sample?: MeasurementSample }) {
  const handler = useContext(ActionContext);
  const severity = useSeverityColors();
  if (!visible) return null;
  const numeric = typeof sample?.value === 'number' && Number.isFinite(sample.value) ? sample.value : undefined;
  const state = sample?.textValue ?? undefined;
  const warning = numeric !== undefined
    ? hotspot.warningAt !== undefined && numeric >= hotspot.warningAt
    : state !== undefined && state === hotspot.warningState;
  const reading = numeric !== undefined ? formatValue(numeric) : state;
  const name = hotspot.label || hotspot.deviceToken || hotspot.measurement;
  const label = [name, reading ?? levelStrings().noData].filter(Boolean).join(' · ');
  const action = hotspot.action;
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
    background: warning ? severity.warning : reading === undefined ? css('muted-foreground') : css('chart-1'),
  };
  const marker = { 'data-image-hotspot': '', 'aria-label': label, title: label };
  return handler && action ? (
    <button {...marker} type="button" style={{ ...style, cursor: 'pointer' }} onClick={() => handler(action)} />
  ) : (
    <span {...marker} role="img" tabIndex={0} style={style} />
  );
}
