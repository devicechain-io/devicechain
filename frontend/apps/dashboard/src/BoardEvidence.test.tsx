// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cleanup, render, screen } from '@testing-library/react';
import { createBoardExport } from '@devicechain/widget-sdk';
import { afterEach, expect, it } from 'vitest';
import { BoardEvidence } from './BoardEvidence';
import { HeaderButton } from './HeaderButton';
import './i18n/config';

afterEach(cleanup);

it('gives Refresh and Download the look of the other header buttons', () => {
  const freshness = { lastUpdated: null, stale: false, canRefresh: true };
  const refresh = { subscribe: () => () => {}, snapshot: () => freshness, refresh: () => {} };
  render(
    <>
      <HeaderButton>Sign out</HeaderButton>
      <BoardEvidence title="Board" evidence={createBoardExport()} refresh={refresh as never} />
    </>,
  );
  const [other, ...ours] = screen.getAllByRole('button').map((b) => b.getAttribute('style'));
  expect(ours).toEqual([other, other]);
});
