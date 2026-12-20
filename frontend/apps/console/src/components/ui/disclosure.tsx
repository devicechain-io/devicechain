// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useState, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { cn } from '@/lib/utils';

/** A button that announces and toggles the visibility of its content. */
export function Disclosure({
  summary, defaultOpen = false, keepMounted = false, children, className, triggerClassName, contentClassName,
}: {
  summary: ReactNode;
  defaultOpen?: boolean;
  keepMounted?: boolean;
  children: ReactNode;
  className?: string;
  triggerClassName?: string;
  contentClassName?: string;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const contentId = useId();
  return (
    <div className={className}>
      <button type="button"
        aria-expanded={open} aria-controls={contentId} onClick={() => setOpen(value => !value)}
        className={cn('inline-flex min-h-6 max-w-full items-center gap-1 rounded-sm text-start text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring max-sm:min-h-10 max-sm:min-w-10',
          triggerClassName)}>
        <ChevronRight aria-hidden className={cn('size-4 shrink-0 motion-safe:transition-transform rtl:rotate-180', open && 'rotate-90 rtl:rotate-90')} />
        {summary}
      </button>
      <div id={contentId} hidden={!open} className={contentClassName}>{(open || keepMounted) && children}</div>
    </div>
  );
}
