// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as React from "react"

import { cn } from '@/lib/utils'
import { useFormFieldDescriptionId, useFormFieldId } from './form-field-context'

const Input = React.forwardRef<HTMLInputElement, React.ComponentProps<"input">>(
  ({ className, type, ...props }, ref) => {
    const id = useFormFieldId(props.id);
    const describedBy = useFormFieldDescriptionId(id, props['aria-describedby']);
    return (
      <input
        type={type}
        className={cn(
          "flex h-10 w-full rounded-md border border-input bg-background px-3 py-2 text-base ring-offset-background file:border-0 file:bg-transparent file:text-sm file:font-medium file:text-foreground placeholder:text-muted-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 disabled:cursor-not-allowed disabled:opacity-50 md:text-sm",
          "max-sm:min-h-10 max-sm:min-w-0 max-sm:max-w-full",
          className
        )}
        ref={ref}
        {...props}
        id={id}
        aria-describedby={describedBy}
      />
    )
  }
)
Input.displayName = "Input"

export { Input }
