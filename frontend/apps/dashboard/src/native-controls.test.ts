// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { resolve } from 'node:path';
import { expect, it } from 'vitest';

import { scanNativeControls } from '../../../packages/widgets/tools/native-controls';

it('routes dashboard controls through the control library', () => {
  expect(scanNativeControls(resolve('src'))).toEqual([]);
});
