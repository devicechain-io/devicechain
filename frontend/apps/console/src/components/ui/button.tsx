// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as React from "react"
import { Slot } from "@radix-ui/react-slot"
import { cva, type VariantProps } from "class-variance-authority"
import { Loader2 } from "lucide-react"

import { DisabledTooltip, TextTooltip } from '@/components/ui/tooltip'
import { cn } from '@/lib/utils'

const buttonVariants = cva(
  "inline-flex items-center justify-center gap-2 whitespace-nowrap rounded-md text-sm font-medium ring-offset-background transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-2 disabled:pointer-events-none disabled:opacity-50 [&_svg]:pointer-events-none [&_svg]:size-4 [&_svg]:shrink-0 active:scale-[0.97] transition-transform duration-75",
  {
    variants: {
      variant: {
        default: "bg-primary-fill text-primary-foreground hover:bg-primary-fill-hover active:bg-primary-fill-hover",
        destructive:
          // A filled surface carrying white text, so it takes the FILL token rather than
          // the ink one — see the token block in index.css.
          "bg-destructive-fill text-destructive-foreground hover:bg-destructive-fill/90 active:bg-destructive-fill/75",
        outline:
          "border border-input bg-background hover:bg-accent hover:text-accent-foreground active:bg-accent/80",
        secondary:
          "bg-secondary text-secondary-foreground hover:bg-secondary/80 active:bg-secondary/60",
        ghost: "hover:bg-accent hover:text-accent-foreground active:bg-accent/80",
        link: "text-primary underline-offset-4 hover:underline",
        // The destructive counterpart to `link` — "Clear this key" reads as an inline
        // action next to "Replace", not as a filled danger button.
        linkDestructive: "text-destructive underline-offset-4 hover:underline",
        // A text action that should not compete with the content around it: a "clear"
        // beside a value, a back link above a heading. No underline, no fill — it
        // brightens on hover, which is the whole affordance.
        quiet: "text-muted-foreground hover:text-foreground",
      },
      size: {
        default: "h-10 px-4 py-2",
        sm: "h-10 rounded-md px-3 sm:h-9",
        lg: "h-11 rounded-md px-8",
        icon: "h-10 w-10",
        // For a button that sits IN a line of text rather than beside it: no height
        // floor and no padding, so it aligns on the text baseline like a word. The
        // press-scale is cancelled too — nudging a run of text on click reads as a
        // rendering glitch, not as feedback.
        inline: "h-auto p-0 active:scale-100",
      },
    },
    defaultVariants: {
      variant: "default",
      size: "default",
    },
  }
)

export interface ButtonProps
  extends Omit<React.ButtonHTMLAttributes<HTMLButtonElement>, 'title'>,
    VariantProps<typeof buttonVariants> {
  asChild?: boolean
  loading?: boolean
  tooltip?: string
  tooltipOnTouch?: boolean
  /** Pass null when the control has no disabled reason. */
  disabledReason?: string | null
}

const Button = React.forwardRef<HTMLButtonElement, ButtonProps>(
  ({ className, variant, size, asChild = false, loading, children, disabled, tooltip, tooltipOnTouch, disabledReason, ...props }, ref) => {
    const Comp = asChild ? Slot : "button"

    // Slot expects the caller's single element, so only a native button gets a spinner.
    const content = asChild ? children : (
      <>
        {loading && <Loader2 className="animate-spin -ml-0.5 size-4" />}
        {children}
      </>
    )
    const button = (
      <Comp
        className={cn(
          buttonVariants({ variant, size }),
          'max-sm:min-h-10 max-sm:min-w-10',
          className,
        )}
        ref={ref}
        disabled={disabled || loading}
        {...props}
      >
        {content}
      </Comp>
    )
    if (disabledReason !== undefined) return <DisabledTooltip reason={disabledReason}>{button}</DisabledTooltip>
    if (!tooltip) return button
    return <TextTooltip text={tooltip} showOnTouch={tooltipOnTouch}>{button}</TextTooltip>
  }
)
Button.displayName = "Button"

export { Button, buttonVariants }
