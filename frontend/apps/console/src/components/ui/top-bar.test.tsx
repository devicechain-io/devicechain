// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { useState } from 'react';
import { cleanup, render, screen } from '@testing-library/react';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it } from 'vitest';
import { PageShell } from './page-shell';
import { PageTitleContext, TopBarPath } from './top-bar';

function Layout({ page }: { page: string }) {
  const [title, setTitle] = useState<string>();
  return (
    <MemoryRouter>
      <TopBarPath section="Monitor" list="Alarm maintenance" to="/alarm-maintenance" record={title} />
      <PageTitleContext value={setTitle}>{page && <PageShell title={page}>body</PageShell>}</PageTitleContext>
    </MemoryRouter>
  );
}

afterEach(cleanup);

it('ends in the title of the page that is open, and links to its list', () => {
  const path = () => screen.getByRole('navigation').textContent;
  const { rerender } = render(<Layout page="North harbor" />);
  expect(path()).toBe('Monitor/Alarm maintenance/North harbor');
  expect(screen.getByRole('link', { name: 'Alarm maintenance' }).getAttribute('href')).toBe('/alarm-maintenance');
  rerender(<Layout page="West terminal" />);
  expect(path()).toBe('Monitor/Alarm maintenance/West terminal');
  rerender(<Layout page="" />);
  expect(path()).toBe('Monitor/Alarm maintenance');
});
