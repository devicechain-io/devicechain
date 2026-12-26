// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { expect, it } from 'vitest';
import { EMPTY_BOX, boxOutline } from './box';

// The expected degrees are the server's own conversion (Frame.ToGeodetic in backend/core/geo).
it('previews a box 10 km out where the server puts it', () => {
  const [corner] = boxOutline(
    { ...EMPTY_BOX, x: '10000', y: '10000', depth: '0.1', width: '0.1' },
    { latitude: 0, longitude: 0, elevationMeters: 0, yawDegrees: 0 },
  );
  expect(corner.lat).toBeCloseTo(0.090437, 5);
  expect(corner.lng).toBeCloseTo(0.089831, 5);
});
