// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { isForbiddenError } from '@/lib/api/errors';
import { getDeviceNames } from '@/lib/api/device-management';
import { getDeviceStates } from '@/lib/api/device-state';
import { listPresenceTransitions } from '@/lib/api/event-management';
import { listAgentProposals, proposalPath, type ProposalArea } from '@/lib/api/agent-proposals';
import { presenceKind } from '@/lib/presence';

export const FIRST_PAGE = { pageNumber: 1, pageSize: 1 };
export const HOME_ROWS = 5;
const PRESENCE_PAGE_SIZE = 40;
export const WORK_PAGE_SIZE = 12;
const DAY_MS = 24 * 60 * 60 * 1000;

/** Permission can be refused by the service even when an access token holds the authority. */
export async function readPanel<T>(read: () => Promise<T>): Promise<T | null> {
  try {
    return await read();
  } catch (error) {
    if (isForbiddenError(error)) return null;
    throw error;
  }
}

export async function recentDisconnects(now: number, canReadDevices: boolean) {
  const cutoff = now - DAY_MS;
  const history = await listPresenceTransitions({
    pageNumber: 1,
    pageSize: PRESENCE_PAGE_SIZE,
    startTime: new Date(cutoff).toISOString(),
    endTime: new Date(now).toISOString(),
  });
  const tokens = [...new Set(history.results.filter((row) => row.state === 'DISCONNECTED').map((row) => row.deviceToken))];
  // A disconnect in history can belong to a device that has since reconnected or changed owners.
  // One batch of current states confirms the devices still disconnected in the window.
  const states = await getDeviceStates(tokens);
  const disconnected = states.filter((state) => presenceKind(state) === 'disconnected');
  const rows = disconnected.flatMap(({ deviceToken, presenceTime }) => {
    const time = presenceTime ? Date.parse(presenceTime) : NaN;
    return presenceTime && time >= cutoff && time <= now ? [{ deviceToken, presenceTime, time }] : [];
  }).sort((a, b) => b.time - a.time);
  const visibleRows = rows.slice(0, HOME_ROWS);
  // Name lookup is optional. Keep the confirmed disconnects visible if the registry read fails.
  const devices = canReadDevices && visibleRows.length > 0
    ? await getDeviceNames(visibleRows.map(({ deviceToken }) => deviceToken)).catch(() => [])
    : [];
  const names = new Map(devices.map(({ token, name }) => [token, name?.trim()]));
  return {
    rows: visibleRows.map((row) => ({ ...row, name: names.get(row.deviceToken) })),
    limited: history.pagination.hasMore !== false || history.results.length >= PRESENCE_PAGE_SIZE || rows.length > HOME_ROWS,
    missingState: states.length < tokens.length ||
      disconnected.some((row) => !row.presenceTime || !Number.isFinite(Date.parse(row.presenceTime))),
  };
}

export async function proposalsForReview(area: ProposalArea, username: string, now: number) {
  const page = await listAgentProposals(area, { pageNumber: 1, pageSize: WORK_PAGE_SIZE, state: 'PROPOSED' });
  const rows = page.results.filter((proposal) =>
    proposal.state === 'PROPOSED' && Date.parse(proposal.expiresAt) > now &&
    (proposal.proposerPrincipal !== username || proposal.impact === 'NORMAL') &&
    !proposal.approvals.some((approval) => approval.principal === username) &&
    (!('commandCutoff' in proposal) || !proposal.commandCutoff || Date.parse(proposal.commandCutoff) > now));
  return {
    limited: page.pagination.totalRecords == null
      ? page.results.length >= WORK_PAGE_SIZE
      : page.pagination.totalRecords > page.results.length,
    rows: rows.map(({ token, kind, proposerClient }) => ({ token, kind, proposerClient, path: proposalPath(area, token) })),
  };
}
