// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as React from "react"
import { cva, type VariantProps } from "class-variance-authority"

import { TextTooltip } from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

const badgeVariants = cva(
  "inline-flex max-w-full items-center rounded-full border px-2.5 py-0.5 text-xs font-semibold focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring",
  {
    variants: {
      variant: {
        default:
          "border-transparent bg-primary-fill text-primary-foreground",
        secondary:
          "border-transparent bg-secondary text-secondary-foreground",
        destructive:
          "border-transparent bg-destructive-fill text-destructive-foreground",
        success:
          "border-transparent bg-success-fill text-success-foreground",
        // `warning` is for a state that is UNRESOLVED rather than bad: pending,
        // provisioning, degraded — or a device we simply have not heard from, which
        // is neither online nor known to be down. It reads as its own thing beside
        // `success` and `destructive` rather than borrowing either one's meaning.
        // Painted from the --warning-FILL token, not --warning: a badge writes white
        // on this surface, so it needs the dark fill in both themes. --warning is the
        // ink used for text on the page background and is far too light to sit under
        // white. See the token block in index.css.
        warning:
          "border-transparent bg-warning-fill text-warning-foreground",
        outline: "text-foreground",
      },
    },
    defaultVariants: {
      variant: "default",
    },
  }
)

export interface BadgeProps
  extends Omit<React.HTMLAttributes<HTMLDivElement>, 'title'>,
    VariantProps<typeof badgeVariants> {
  tooltip?: string
}

function Badge({ className, variant, tooltip, ...props }: BadgeProps) {
  const badge = <div className={cn(badgeVariants({ variant }), className)} tabIndex={tooltip ? 0 : undefined} {...props} />
  return tooltip ? <TextTooltip text={tooltip} showOnTouch>{badge}</TextTooltip> : badge
}

export { Badge, badgeVariants }
