// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readStateStack, withStateStack, type CanvasDepth } from '@devicechain/dashboards';

const PUBLIC_GRAPHQL = '/api/dashboard-management/public/graphql';
const SERIES_PER_READ = 20;

type Box = { col: number; row: number; cols: number; rows: number };
type Breakpoint = { minWidth: number; columns: number };
export type Point = { time: string; value: number };
export type SharePreset = 'HOUR' | 'SIX_HOURS' | 'DAY';

export type ShareWidget = {
  id: string;
  // Only for the unavailable placeholder if a newer publisher sends this type.
  type: 'label' | 'latest-card' | 'gauge' | 'timeseries-chart' | 'devicechain/fleet-history';
  layout: Record<string, Box> & { base: Box };
  series: string[];
  pushState?: string;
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
  fullPage?: boolean;
  /** The window the link opens on. Absent on a link made before links carried one. */
  preset?: string;
  columns: number;
  breakpoints: Record<string, Breakpoint>;
  widgets: ShareWidget[];
  states?: { id: string; name: string; widgets: ShareWidget[] }[];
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
  /** The window the history was read over. */
  preset: SharePreset;
  latest: Map<string, Point | null>;
  history: Map<string, Point[]>;
  stateNames?: string[];
};

export class ShareUnavailable extends Error {}
export class ShareStateRefused extends Error {}

// Public URLs only use opaque route ids from the pinned payload. They never
// carry the signed-in viewer's device parameter.
function publicStateStack(search: string) {
  const stack = readStateStack(search);
  return stack?.every(({ id, deviceToken }) => /^s[1-9][0-9]*$/.test(id) && !deviceToken) ? stack : null;
}

export function resolveShareStack(payload: SharePayload, search: string, available: ReadonlySet<string>) {
  const stack = publicStateStack(search);
  if (!stack) throw new ShareStateRefused();
  let widgets = payload.widgets;
  const names: string[] = [];
  for (const { id } of stack) {
    const state = payload.states?.find((candidate) => candidate.id === id);
    if (!state || !widgets.some((widget) =>
      widget.pushState === id && widget.series.some((series) => available.has(series)),
    )) throw new ShareStateRefused();
    widgets = state.widgets;
    names.push(state.name);
  }
  return { widgets, names };
}

export function shareCredential(hash: string): string | null {
  const credential = hash.slice(1);
  return /^dcsl1_[A-Za-z0-9_-]{43}$/.test(credential) ? credential : null;
}

/**
 * Reads the credential from the fragment, then removes the fragment from the address bar and
 * the current history entry. The only query values kept are public state route ids.
 */
export function takeFragmentCredential(
  location: Pick<Location, 'hash' | 'pathname'> & { search?: string },
  history: Pick<History, 'replaceState'>,
): string | null {
  const credential = shareCredential(location.hash);
  if (location.hash) {
    const stack = publicStateStack(location.search ?? '');
    const query = stack ? withStateStack('', stack).toString() : 'boardState=';
    history.replaceState(null, '', `${location.pathname}${query ? `?${query}` : ''}`);
  }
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
  chosen: SharePreset | undefined,
  signal: AbortSignal,
  search = '',
): Promise<SharedBoard> {
  const { payload, series } = await read(credential, signal, 'sharedDashboard', undefined);
  if (payload.schemaVersion !== 1) throw new Error('Unsupported share payload version');

  const own = payload.preset;
  const preset = chosen ?? (own === 'SIX_HOURS' || own === 'DAY' ? own : 'HOUR');
  const available = new Set(series.filter((entry) => entry.available).map((entry) => entry.id));
  const { widgets, names } = resolveShareStack(payload, search, available);
  const latestIds = new Set<string>();
  const historyIds = new Set<string>();
  for (const widget of widgets) {
    if (widget.type === 'label' || widget.type === 'devicechain/fleet-history') continue;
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
  return { payload: { ...payload, widgets }, preset, latest, history, stateNames: names };
}
