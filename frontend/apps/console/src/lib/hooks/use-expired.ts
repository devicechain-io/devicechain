// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useEffect, useState } from 'react';

/** Whether a deadline has passed. What has none never expires. */
export const hasExpired = (deadline: string | null | undefined, now = Date.now()) => !!deadline && Date.parse(deadline) <= now;

/** hasExpired, asked again every second, so a control is disabled the moment its deadline passes. */
export function useExpired(deadline: string | null | undefined): boolean {
  const [now, setNow] = useState(Date.now);
  useEffect(() => { const timer = setInterval(() => setNow(Date.now()), 1000); return () => clearInterval(timer); }, []);
  return hasExpired(deadline, now);
}
