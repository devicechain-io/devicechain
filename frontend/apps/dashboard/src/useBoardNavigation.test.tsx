// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { act, cleanup, renderHook, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { loadPublishedDashboard } from './load';
import { useBoardNavigation } from './useBoardNavigation';

vi.mock('./load', () => ({ loadPublishedDashboard: vi.fn() }));

afterEach(() => {
  cleanup();
  window.history.replaceState(null, '', '/');
  vi.resetAllMocks();
});

it('opens the published target and goes back to the original selection and range', async () => {
  const load = vi.mocked(loadPublishedDashboard);
  load.mockResolvedValue({ error: { code: 'dashboardNotPublished' } });
  window.history.replaceState(null, '', '/dash/?dashboard=overview&bind.machine=pump-1&theme=dark');
  const { result } = renderHook(() => useBoardNavigation(true));
  act(() => result.current.open({ boardToken: 'detail', slot: 'device', deviceToken: 'pump-2' },
    { spanSeconds: 21600, paused: false }));
  await waitFor(() => expect(result.current.result).toEqual({ error: { code: 'dashboardNotPublished' } }));
  expect(load).toHaveBeenCalledExactlyOnceWith('detail', '');
  expect(Object.fromEntries(new URLSearchParams(window.location.search))).toEqual({
    dashboard: 'detail', 'bind.device': 'pump-2', range: '6h', theme: 'dark',
  });
  act(() => window.history.back());
  await waitFor(() => expect(result.current.id).toBe(0));
  expect(Object.fromEntries(new URLSearchParams(window.location.search))).toEqual({
    dashboard: 'overview', 'bind.machine': 'pump-1', range: '6h', theme: 'dark',
  });
});

it('ignores an earlier target that finishes loading after Back and another drill', async () => {
  const load = vi.mocked(loadPublishedDashboard);
  let finish!: (value: Awaited<ReturnType<typeof loadPublishedDashboard>>) => void;
  load.mockImplementationOnce(() => new Promise((resolve) => { finish = resolve; }));
  load.mockResolvedValueOnce({ error: { code: 'dashboardNotFound' } });
  window.history.replaceState(null, '', '/dash/');
  const { result } = renderHook(() => useBoardNavigation(true));
  act(() => result.current.open({ boardToken: 'detail', slot: 'device', deviceToken: 'pump-2' },
    { spanSeconds: 3600, paused: false }));
  expect(load).toHaveBeenCalled();
  act(() => window.history.back());
  await waitFor(() => expect(result.current.id).toBe(0));
  act(() => result.current.open({ boardToken: 'other', slot: 'device', deviceToken: 'pump-1' },
    { spanSeconds: 3600, paused: false }));
  await waitFor(() => expect(result.current.result).toEqual({ error: { code: 'dashboardNotFound' } }));
  await act(async () => finish({ error: { code: 'dashboardForbidden' } }));
  expect(result.current.result).toEqual({ error: { code: 'dashboardNotFound' } });
});
