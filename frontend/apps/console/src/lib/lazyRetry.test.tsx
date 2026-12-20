// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Suspense } from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { lazyRetry } from './lazyRetry';

describe('lazyRetry', () => {
  it('asks the network again after a failed chunk load when the boundary is reset', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    let calls = 0;
    const Form = lazyRetry(() => {
      calls += 1;
      return calls === 1
        ? Promise.reject(new Error('Failed to fetch dynamically imported module'))
        : Promise.resolve({ default: () => <p>the form</p> });
    });
    render(
      <Suspense fallback={<p>loading</p>}>
        <Form />
      </Suspense>,
    );
    const retry = await screen.findByRole('button', { name: 'Try again' });
    fireEvent.click(retry);
    await waitFor(() => expect(screen.getByText('the form')).toBeTruthy());
    expect(calls).toBe(2);
  });

  it('shows the error again, not a blank page, when the files are really gone', async () => {
    vi.spyOn(console, 'error').mockImplementation(() => {});
    const Form = lazyRetry(() => Promise.reject(new Error('gone')));
    render(
      <Suspense fallback={<p>loading</p>}>
        <Form />
      </Suspense>,
    );
    fireEvent.click(await screen.findByRole('button', { name: 'Try again' }));
    expect(await screen.findByRole('button', { name: 'Try again' })).toBeTruthy();
  });
});
