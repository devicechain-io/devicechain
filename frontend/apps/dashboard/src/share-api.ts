// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { CanvasDepth } from '@devicechain/dashboards';

const PUBLIC_GRAPHQL = '/api/dashboard-management/public/graphql';
const SERIES_PER_READ = 20;

type Box = { col: number; row: number; cols: number; rows: number };
type Breakpoint = { minWidth: number; columns: number };
export type Point = { time: string; value: number };
export type SharePreset = 'HOUR' | 'SIX_HOURS' | 'DAY';

export type ShareWidget = {
  id: string;
  type: 'label' | 'latest-card' | 'gauge' | 'timeseries-chart';
  layout: Record<string, Box> & { base: Box };
  series: string[];
  options: {
    text?: string;
    title?: string;
    subtitle?: string;
    label?: string;
    unit?: string;
    align?: string;
    min?: number;
    max?: number;
    precision?: number;
    decimals?: number;
    showLegend?: boolean;
  };
};

type SharePayload = {
  schemaVersion: number;
  title: string;
  depth?: CanvasDepth;
  columns: number;
  breakpoints: Record<string, Breakpoint>;
  widgets: ShareWidget[];
};

type Operations = {
  sharedDashboard: { payload: SharePayload; series: { id: string; available: boolean }[] };
  sharedLatest: { seriesId: string; sample: Point | null }[];
  sharedHistory: { seriesId: string; buckets: Point[] }[];
};

type Variables = {
  sharedDashboard: undefined;
  sharedLatest: { seriesIds: string[] };
  sharedHistory: { seriesIds: string[]; preset: SharePreset };
};

export type SharedBoard = {
  payload: SharePayload;
  latest: Map<string, Point | null>;
  history: Map<string, Point[]>;
};

export class ShareUnavailable extends Error {}

export function shareCredential(hash: string): string | null {
  const credential = hash.slice(1);
  return /^dcsl1_[A-Za-z0-9_-]{43}$/.test(credential) ? credential : null;
}

/**
 * Reads the credential from the fragment, then removes the fragment from the address bar and
 * the current history entry. Only the path is kept: the viewer takes nothing from the query.
 */
export function takeFragmentCredential(
  location: Pick<Location, 'hash' | 'pathname'>,
  history: Pick<History, 'replaceState'>,
): string | null {
  const credential = shareCredential(location.hash);
  if (location.hash) history.replaceState(null, '', location.pathname);
  return credential;
}

async function read<Op extends keyof Operations>(
  credential: string,
  signal: AbortSignal,
  id: Op,
  variables: Variables[Op],
): Promise<Operations[Op]> {
  const response = await fetch(PUBLIC_GRAPHQL, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', Authorization: `Bearer ${credential}` },
    body: JSON.stringify({ id, variables }),
    credentials: 'omit',
    cache: 'no-store',
    redirect: 'error',
    signal,
  });
  if (response.status === 404) throw new ShareUnavailable();
  if (!response.ok) throw new Error('Share read failed');
  const result: { data?: Partial<Operations> } = await response.json();
  const data = result.data?.[id];
  if (!data) throw new Error('Invalid share response');
  return data;
}

export async function readSharedBoard(
  credential: string,
  preset: SharePreset,
  signal: AbortSignal,
): Promise<SharedBoard> {
  const { payload, series } = await read(credential, signal, 'sharedDashboard', undefined);
  if (payload.schemaVersion !== 1) throw new Error('Unsupported share payload version');

  const available = new Set(series.filter((entry) => entry.available).map((entry) => entry.id));
  const latestIds = new Set<string>();
  const historyIds = new Set<string>();
  for (const widget of payload.widgets) {
    if (widget.type === 'label') continue;
    const ids = widget.type === 'timeseries-chart' ? historyIds : latestIds;
    for (const id of widget.series) {
      if (available.has(id)) ids.add(id);
    }
  }

  const latest = new Map<string, Point | null>();
  const history = new Map<string, Point[]>();
  const latestSeries = [...latestIds];
  const historySeries = [...historyIds];
  for (let offset = 0; offset < latestSeries.length; offset += SERIES_PER_READ) {
    const seriesIds = latestSeries.slice(offset, offset + SERIES_PER_READ);
    for (const { seriesId, sample } of await read(credential, signal, 'sharedLatest', { seriesIds })) {
      latest.set(seriesId, sample);
    }
  }
  for (let offset = 0; offset < historySeries.length; offset += SERIES_PER_READ) {
    const seriesIds = historySeries.slice(offset, offset + SERIES_PER_READ);
    for (const { seriesId, buckets } of await read(credential, signal, 'sharedHistory', { seriesIds, preset })) {
      history.set(seriesId, buckets);
    }
  }
  return { payload, latest, history };
}
