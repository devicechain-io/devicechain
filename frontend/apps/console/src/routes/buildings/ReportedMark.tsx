// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { cn } from '@/lib/utils';

/** A dashed diamond with a number: never the round or square mark of a device that was placed by hand. */
export function ReportedMark({ number, old }: { number: number; old: boolean }) {
  return (
    <span aria-hidden data-reported-mark={old ? 'old' : 'fresh'} className="relative inline-flex size-7 shrink-0 items-center justify-center text-[10px] font-bold leading-none text-foreground">
      <span className={cn('absolute size-5 rotate-45 border-2 bg-card', old ? 'border-dotted border-muted-foreground' : 'border-dashed border-primary')} />
      <span className="relative">{number}</span>
    </span>
  );
}
