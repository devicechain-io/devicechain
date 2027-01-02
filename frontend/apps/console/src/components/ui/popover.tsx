// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as React from 'react';
import * as PopoverPrimitive from '@radix-ui/react-popover';

import { cn } from '@/lib/utils';

const Popover = PopoverPrimitive.Root;

const PopoverTrigger = PopoverPrimitive.Trigger;

const PopoverAnchor = PopoverPrimitive.Anchor;

// Radix hands focus back to the trigger in a timer, after the content is gone. A click the browser
// handles before that timer may already have moved focus, to the next popover for one, which the
// late hand-back would close. Only focus that went nowhere is handed back: to the body, or to the
// dialog around the trigger, whose focus trap picks it up when the content is removed.
function focusHasMovedOn(content: EventTarget | null): boolean {
  const active = document.activeElement;
  if (!active || active === document.body || (content instanceof Node && content.contains(active))) return false;
  const dialog = active.matches('[role="dialog"], [role="alertdialog"]');
  // Another popover is a dialog too, but sits in a popper wrapper.
  return !dialog || active.closest('[data-radix-popper-content-wrapper]') !== null;
}

export function guardCloseAutoFocus(onClose?: (event: Event) => void) {
  return (event: Event) => {
    onClose?.(event);
    if (focusHasMovedOn(event.target)) event.preventDefault();
  };
}

const PopoverContent = React.forwardRef<
  React.ComponentRef<typeof PopoverPrimitive.Content>,
  React.ComponentPropsWithoutRef<typeof PopoverPrimitive.Content>
>(({ className, align = 'start', sideOffset = 4, onCloseAutoFocus, ...props }, ref) => (
  <PopoverPrimitive.Portal>
    <PopoverPrimitive.Content
      ref={ref}
      align={align}
      sideOffset={sideOffset}
      onCloseAutoFocus={guardCloseAutoFocus(onCloseAutoFocus)}
      className={cn(
        'z-50 w-72 rounded-md border border-border bg-popover p-1 text-popover-foreground shadow-lg outline-none',
        'data-[state=open]:animate-in data-[state=closed]:animate-out data-[state=closed]:fade-out-0 data-[state=open]:fade-in-0 data-[state=closed]:zoom-out-95 data-[state=open]:zoom-in-95 data-[side=bottom]:slide-in-from-top-2 data-[side=left]:slide-in-from-right-2 data-[side=right]:slide-in-from-left-2 data-[side=top]:slide-in-from-bottom-2',
        className,
      )}
      {...props}
    />
  </PopoverPrimitive.Portal>
));
PopoverContent.displayName = PopoverPrimitive.Content.displayName;

export { Popover, PopoverTrigger, PopoverAnchor, PopoverContent };
