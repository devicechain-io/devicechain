// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// What the view says beside the picture. The picture itself is looked at in a real browser.
import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it, vi } from 'vitest';
import type { PlanDevice } from '../plan-device';
import { DESKTOP, type StackFloor } from './geometry';
import { StackView } from './StackView';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

it.each([[0, null], [1, /^1 more device with an alarm has no marker here/], [2, /^2 more devices with an alarm have no marker here/]] as const)('says how many alarms found no marker: %s', async (over, said) => {
  vi.stubGlobal('matchMedia', () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  const floors: StackFloor[] = [{ key: 'g', name: 'Ground floor', short: 'G', order: 0, z: 0, height: 3, rooms: [{ key: 'hall', name: 'Hall', polygon: [{ x: 0, y: 0 }, { x: 9, y: 0 }, { x: 9, y: 9 }] }] }];
  const devices = Array.from({ length: DESKTOP.pins + over }, (_, i): PlanDevice => ({ token: `d${i}`, name: `Sensor ${i}`, floor: 'g', room: 'hall', point: { x: 5, y: 2, z: 1 }, alarms: [], readings: [], unread: false, state: i < DESKTOP.pins ? 'alarm' : 'warning' }));
  const { container } = render(<StackView floors={floors} devices={devices} equipment={[]} kind="full" chosen={{ floor: 'g', room: null, device: null } as never} onSelect={() => {}} onUnavailable={() => {}} />);
  expect(container.querySelectorAll('[data-pin]')).toHaveLength(DESKTOP.pins);
  if (said) expect(await screen.findByText(said)).toBeTruthy();
  else expect(screen.queryByText(/no marker here/)).toBeNull();
});
