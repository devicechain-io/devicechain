// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { afterEach, expect, it, vi } from 'vitest';
import type { ConfigEnv, ProxyOptions, UserConfig } from 'vite';
import config from '../../../../vite.config';

afterEach(() => vi.unstubAllEnvs());

it('selects the integration proxy before the broad API proxy and preserves the integration namespace', () => {
  vi.stubEnv('VITE_GATEWAY_TARGET', 'http://localhost:18080');
  vi.stubEnv('VITE_INTEGRATIONS_TARGET', '');
  const resolve = config as (env: ConfigEnv) => UserConfig;
  const rules = () => Object.entries(resolve({ command: 'serve', mode: 'test' }).server?.proxy ?? {});
  const match = (path: string) => rules().find(([prefix]) => path.startsWith(prefix))?.[1] as ProxyOptions;
  const integration = '/api/integrations/tenant/demo-integration';
  const graph = '/api/device-management/graphql';
  expect(match(integration).rewrite?.(integration)).toBe('/integrations/tenant/demo-integration');
  expect(match(integration).target).toBe(match(graph).target);
  expect(match(graph).rewrite?.(graph)).toBe('/graphql');
  vi.stubEnv('VITE_INTEGRATIONS_TARGET', 'http://localhost:18081');
  expect(match(integration).target).toBe('http://localhost:18081');
  expect(match(graph).target).toBe('http://localhost:18080');
});
