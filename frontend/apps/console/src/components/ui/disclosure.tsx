// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useState, type ReactNode } from 'react';
import { ChevronRight } from 'lucide-react';
import { cn } from '@/lib/utils';

/**
 * A heading that shows or hides its content on click. It replaces the browser's native
 * disclosure element, whose look and behaviour the console cannot control. Collapsed by
 * default; the trigger is a real button, so it takes focus, Enter and Space and announces
 * whether it is expanded.
 */
export function Disclosure({ summary, defaultOpen = false, className, children }: {
  summary: ReactNode;
  defaultOpen?: boolean;
  className?: string;
  children: ReactNode;
}) {
  const [open, setOpen] = useState(defaultOpen);
  const panel = useId();
  return (
    <div className={className}>
      <button
        type="button"
        aria-expanded={open}
        aria-controls={panel}
        onClick={() => setOpen(value => !value)}
        className="inline-flex items-center gap-1 rounded-sm text-sm font-medium focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring"
      >
        <ChevronRight aria-hidden className={cn('size-4 transition-transform', open && 'rotate-90')} />
        {summary}
      </button>
      <div id={panel} hidden={!open}>{open && children}</div>
    </div>
  );
}
