// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { readFileSync } from 'node:fs';
import { expect, it } from 'vitest';
import { generate } from './generate.mjs';

it('matches the provider OpenAPI contract (run npm run codegen -w @devicechain/fleet)', () => {
  const checkedIn = readFileSync(new URL('../src/contract.generated.ts', import.meta.url), 'utf8');
  expect(checkedIn.replaceAll('\r\n', '\n')).toBe(generate());
});
