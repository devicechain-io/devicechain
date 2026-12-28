// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ComponentProps } from 'react';
import { cn } from '@/lib/utils';

/** The facts of one record, a label beside each value. */
export function DetailList(props: ComponentProps<'dl'>) {
  return <dl className="grid grid-cols-[auto_1fr] gap-x-6 gap-y-2 text-sm" {...props} />;
}

export function Detail({ label, className, children, ...rest }: ComponentProps<'dd'> & { label: string }) {
  return (
    <>
      <dt className="text-muted-foreground">{label}</dt>
      <dd className={cn('min-w-0 text-foreground', className)} {...rest}>{children ?? '—'}</dd>
    </>
  );
}
