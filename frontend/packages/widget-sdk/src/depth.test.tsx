// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { act, cleanup, render, screen, waitFor } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';

import { WidgetDepthProvider } from './depth';
import { WidgetEmptyState } from './empty-state';
import { WidgetFrame } from './frame';
import type { SeverityLevel } from './severity';

afterEach(() => {
  cleanup();
  vi.useRealTimers();
});

it('does not change a legacy frame or hide its alarm', () => {
  const plain = render(<WidgetFrame title="Pump">Critical</WidgetFrame>);
  const original = plain.container.innerHTML;
  plain.rerender(<WidgetDepthProvider><WidgetFrame title="Pump" severity="critical">Critical</WidgetFrame></WidgetDepthProvider>);
  expect(plain.container.innerHTML).toBe(original);
  expect(screen.getByText('Critical')).toBeTruthy();
  expect(plain.container.querySelector('[data-dc-resting], [data-dc-depth-styles]')).toBeNull();
});

it('holds a lifted frame, caps the board at three and admits the waiting critical frame first', async () => {
  const board = (levels: Array<SeverityLevel | undefined>) => (
    <WidgetDepthProvider depth="solid">
      {levels.map((level, i) => <WidgetFrame key={i} severity={level}>{`Panel ${i}: ${level ?? 'Unknown'}`}</WidgetFrame>)}
    </WidgetDepthProvider>
  );
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout', 'performance'] });
  const view = render(board(['major', 'major', 'major', 'warning']));
  const lifts = () => Array.from(view.container.querySelectorAll('[data-dc-lift]'), (el) => el.textContent);
  await act(async () => {});
  expect(lifts()).toEqual(['Panel 0: major', 'Panel 1: major', 'Panel 2: major']);

  await act(async () => view.rerender(board([undefined, 'major', 'major', 'critical', 'major'])));
  expect(screen.getByText('Panel 0: Unknown')).toBeTruthy();
  expect(screen.getByText('Panel 3: critical')).toBeTruthy();
  expect(lifts()).toEqual(['Panel 0: Unknown', 'Panel 1: major', 'Panel 2: major']);
  expect(screen.getByText('Panel 0: Unknown').closest('[data-dc-accent]')).toBeNull();
  await act(async () => { vi.advanceTimersByTime(2399); });
  expect(lifts()).toHaveLength(3);
  expect(lifts()[0]).toBe('Panel 0: Unknown');
  await act(async () => { vi.advanceTimersByTime(1); });
  expect(lifts()).toEqual(['Panel 1: major', 'Panel 2: major', 'Panel 3: critical']);
});

it('loads a separate dark recipe and only animates shadow opacity and position', async () => {
  const view = render(<WidgetDepthProvider depth="glass"><WidgetFrame>Reading</WidgetFrame></WidgetDepthProvider>);
  await waitFor(() => expect(view.container.querySelector('[data-dc-depth-styles]')).toBeTruthy());
  const style = view.container.querySelector('[data-dc-depth-styles]')!.textContent!;
  expect(style).toContain('.dark [data-dc-depth]');
  expect(style).toContain('prefers-reduced-motion: reduce');
  expect(style).toContain('@supports (color: color-mix');
  expect(Array.from(style.matchAll(/transition: (\w+)/g), ([, property]) => property)).toEqual(['transform', 'opacity', 'none']);
  expect(style).not.toContain('backdrop-filter');
});

it('keeps the empty state subtitle at its fixed opacity unless the board uses Depth', () => {
  const legacy = render(<WidgetEmptyState kind="no-data" measurement="flow" />);
  expect(legacy.container.querySelector('[data-empty-detail]')!.getAttribute('style')).toContain('opacity: 0.85');
  legacy.unmount();
  const depth = render(<WidgetDepthProvider depth="solid"><WidgetEmptyState kind="no-data" measurement="flow" /></WidgetDepthProvider>);
  expect(depth.container.querySelector('[data-empty-detail]')!.getAttribute('style')).toContain('var(--dc-depth-subtitle-opacity');
});
