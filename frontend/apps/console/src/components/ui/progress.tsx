// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComponentProps } from 'react';
import { cn } from '@/lib/utils';

export function Progress({ value, max = 1, className, ...props }: Pick<ComponentProps<'div'>,
  'aria-label' | 'aria-labelledby' | 'aria-describedby' | 'aria-valuetext' | 'className'> & {
  value?: number;
  max?: number;
}) {
  const end = Number.isFinite(max) && max > 0 ? max : 1;
  const current = value === undefined || !Number.isFinite(value) ? undefined : Math.min(end, Math.max(0, value));
  return (
    <div {...props} role="progressbar" aria-valuemin={0} aria-valuemax={end} aria-valuenow={current}
      className={cn('h-2 w-full overflow-hidden rounded-full bg-muted', className)}>
      <div aria-hidden="true" className={cn('h-full rounded-full bg-primary-fill motion-safe:transition-[width]',
        current === undefined && 'w-1/3 motion-safe:animate-pulse')}
        style={current === undefined ? undefined : { width: `${100 * (current / end)}%` }} />
    </div>
  );
}
