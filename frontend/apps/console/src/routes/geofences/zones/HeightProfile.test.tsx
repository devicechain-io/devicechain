// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import '@/i18n/config';
import { cleanup, render, screen } from '@testing-library/react';
import { afterEach, expect, it } from 'vitest';
import { HeightProfile } from './HeightProfile';
import { CORRIDOR_3D, newPoint } from './zone';

afterEach(cleanup);

it('draws the line of a corridor alone, and says how far the zone reaches around it', async () => {
  const points = [newPoint('0', '0', '0'), newPoint('10', '0', '10')];
  render(<HeightProfile draft={{ kind: CORRIDOR_3D, frame: 'dock', points, minZ: '', maxZ: '', radius: '1' }} />);
  const side = await screen.findByRole('img', { name: 'Height profile' });
  // On this slope the edge is 1.4 m above the line, so a line drawn at the radius would be wrong.
  expect(side.querySelectorAll('polyline')).toHaveLength(1);
  expect(screen.getByText(/reaches 1 m around the line in every direction. It reaches from -1 m to 11 m/)).toBeTruthy();
});
