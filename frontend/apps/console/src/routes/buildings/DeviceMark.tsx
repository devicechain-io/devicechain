// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cn } from '@/lib/utils';
import type { DeviceState } from './live';

/** The state by shape and sign as well as by colour: square "!" alarm, round "!" warning, full dot reporting, dashed "?" silent. */
const LOOK: Record<DeviceState, { sign: string; className: string }> = {
  alarm: { sign: '!', className: 'rounded-[5px] border-background bg-destructive-fill text-destructive-foreground' },
  warning: { sign: '!', className: 'rounded-full border-background bg-warning-fill text-warning-foreground' },
  reporting: { sign: '', className: 'rounded-full border-background bg-primary-fill text-primary-foreground' },
  silent: { sign: '?', className: 'rounded-full border-dashed border-muted-foreground bg-card text-foreground' },
};

export function DeviceMark({ state, className }: { state: DeviceState; className?: string }) {
  const { sign, className: look } = LOOK[state];
  return (
    <span aria-hidden data-state-mark={state} className={cn('inline-flex size-6 shrink-0 items-center justify-center border-2 text-xs font-bold leading-none', look, className)}>
      {sign || <span className="size-2 rounded-full bg-current" />}
    </span>
  );
}
