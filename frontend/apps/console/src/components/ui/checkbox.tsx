// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// A checkbox over @radix-ui/react-checkbox, styled to match the kit's other
// controls (brand primary when checked, the same focus ring as Button/Input).
//
// Radix renders a button with role="checkbox" rather than an <input type="checkbox">,
// which is what lets it be styled consistently across browsers — a native checkbox
// cannot be, beyond `accent-color`. Pages use this rather than a raw input so the
// control looks and behaves the same everywhere it appears.

import * as React from 'react';
import * as CheckboxPrimitive from '@radix-ui/react-checkbox';
import { Check } from 'lucide-react';

import { cn } from '@/lib/utils';
import { useFormFieldId } from './form-field-context';

const CHECKBOX_SLOT = 'checkbox';

const Checkbox = React.forwardRef<
  React.ComponentRef<typeof CheckboxPrimitive.Root>,
  React.ComponentPropsWithoutRef<typeof CheckboxPrimitive.Root>
>(({ className, ...props }, ref) => {
  const id = useFormFieldId(props.id);
  return (
    <CheckboxPrimitive.Root
      ref={ref}
      data-slot={CHECKBOX_SLOT}
      className={cn(
        'peer size-4 shrink-0 rounded-sm border border-primary shadow',
        'focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring',
        'disabled:cursor-not-allowed disabled:opacity-50',
        'data-[state=checked]:bg-primary-fill data-[state=checked]:text-primary-foreground',
        className,
      )}
      {...props}
      id={id}
    >
      <CheckboxPrimitive.Indicator className="flex items-center justify-center text-current">
        <Check className="size-3.5" />
      </CheckboxPrimitive.Indicator>
    </CheckboxPrimitive.Root>
  );
});
Checkbox.displayName = CheckboxPrimitive.Root.displayName;

export { Checkbox };
