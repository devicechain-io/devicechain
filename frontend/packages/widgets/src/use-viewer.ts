// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { WidgetDataSource } from '@devicechain/dashboards';
import { useMemo, useSyncExternalStore } from 'react';

const none = () => () => {};
const zero = () => 0;
let viewers = 0;

/** A number for this source, this sign-in and this binding. It changes with any of them. */
export function useViewer(hub: WidgetDataSource | undefined, token: string | undefined): number {
  const read = hub?.fleetSession?.getSnapshot ?? zero;
  const generation = useSyncExternalStore(hub?.fleetSession?.subscribe ?? none, read, read);
  // eslint-disable-next-line react-hooks/exhaustive-deps -- the inputs are the identity
  return useMemo(() => ++viewers, [hub, generation, token]);
}
