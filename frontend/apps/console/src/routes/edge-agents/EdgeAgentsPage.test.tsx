// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The edge agents list over a faked transport: what each state of an agent looks like.

import '@/i18n/config';
import { render, screen, within } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';

const h = vi.hoisted(() => ({ gql: vi.fn() }));
vi.mock('@devicechain/client', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@devicechain/client')>()),
  gql: (...args: unknown[]) => h.gql(...args),
}));

import { GraphQLRequestError } from '@devicechain/client';
import EdgeAgentsPage from './EdgeAgentsPage';

const status = {
  version: '2.1.0', os: 'linux', arch: 'arm64', reportedAt: '2026-12-25T10:00:00Z', overdue: false,
  backlogEvents: 0, backlogBytes: 0, droppedEvents: 0, commandsEnabled: true, waitingCommands: 0,
};
const agent = (token: string, over: object | null, enabled = true) => ({
  gateway: { id: token, token, name: null, enabled }, deviceCount: 3, status: over && { ...status, ...over },
});

it('shows each agent with its version, backlog, waiting commands and state', async () => {
  h.gql.mockResolvedValue({
    edgeAgents: {
      results: [
        agent('fine', {}),
        agent('behind', { overdue: true, backlogEvents: 1200, backlogBytes: 2048, droppedEvents: 5, waitingCommands: 4 }),
        agent('no-commands', { commandsEnabled: false }),
        agent('silent', null),
        agent('stopped', {}, false),
      ],
      pagination: { pageStart: 1, pageEnd: 5, totalRecords: 5 },
    },
  });
  render(<MemoryRouter><EdgeAgentsPage /></MemoryRouter>);
  const row = async (name: string) => within((await screen.findByRole('link', { name })).closest('tr')!);

  const fine = await row('fine');
  fine.getByText('2.1.0 (linux/arm64)');
  fine.getByText('Reporting');
  fine.getByText('None');
  expect(screen.getByRole('link', { name: 'fine' }).getAttribute('href')).toBe('/devices/fine');
  const behind = await row('behind');
  behind.getByText('No contact');
  behind.getByText(/^1,200 events, /);
  behind.getByText('5 lost');
  behind.getByText('4');
  (await row('no-commands')).getByText('Off');
  (await row('silent')).getByText('No report');
  (await row('stopped')).getByText('Disabled');
});

it('says that the platform is being upgraded when an older service answers', async () => {
  const refusal = 'Cannot query field "edgeAgents" on type "Query".';
  h.gql.mockRejectedValue(new GraphQLRequestError(refusal, 200, [{ message: refusal }]));
  render(<MemoryRouter><EdgeAgentsPage /></MemoryRouter>);
  await screen.findByText(/still being upgraded/);
});
