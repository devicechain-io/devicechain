// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useQuery } from '@/lib/hooks/use-query';
import { readAlarmNames, type AlarmNames } from '@/lib/api/alarms';

/**
 * The names of the alarms on a page, as a lookup by alarm token. Names arrive after the rows, so a
 * row reads as its key and token first and then as its names; a service without names, or a read
 * that fails, leaves the key and token in place.
 */
export function useAlarmNames(tokens: string[], revision?: unknown): (token: string) => AlarmNames | undefined {
  const key = JSON.stringify(tokens);
  const query = useQuery(() => readAlarmNames(tokens), [key, revision], [key]);
  const names = query.error ? undefined : query.data;
  return (token) => names?.get(token);
}
