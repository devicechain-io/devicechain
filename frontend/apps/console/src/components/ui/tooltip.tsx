// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import * as React from 'react'
import * as TooltipPrimitive from '@radix-ui/react-tooltip'

import { cn } from '@/lib/utils'

const TooltipContext = React.createContext<Element | null | undefined>(undefined)

function TooltipProvider({ children }: { children: React.ReactNode }) {
  const [fullscreen, setFullscreen] = React.useState<Element | null>(() => document.fullscreenElement ?? null)
  React.useEffect(() => {
    const update = () => setFullscreen(document.fullscreenElement ?? null)
    document.addEventListener('fullscreenchange', update)
    return () => document.removeEventListener('fullscreenchange', update)
  }, [])
  return (
    <TooltipContext.Provider value={fullscreen}>
      <TooltipPrimitive.Provider delayDuration={350} skipDelayDuration={0}>
        {children}
      </TooltipPrimitive.Provider>
    </TooltipContext.Provider>
  )
}

function Tooltip(props: React.ComponentProps<typeof TooltipPrimitive.Root>) {
  const fullscreen = React.useContext(TooltipContext)
  const root = <TooltipPrimitive.Root {...props} />
  // The app shares one provider. Isolated renders of the kit can supply their own.
  return fullscreen === undefined ? <TooltipProvider>{root}</TooltipProvider> : root
}

const TooltipTrigger = TooltipPrimitive.Trigger

const TooltipContent = React.forwardRef<
  React.ElementRef<typeof TooltipPrimitive.Content>,
  React.ComponentPropsWithoutRef<typeof TooltipPrimitive.Content>
>(({ className, sideOffset = 6, ...props }, ref) => {
  const fullscreen = React.useContext(TooltipContext)
  return (
    <TooltipPrimitive.Portal container={fullscreen}>
      <TooltipPrimitive.Content
        ref={ref}
        sideOffset={sideOffset}
        collisionPadding={8}
        className={cn(
          'pointer-events-auto z-[100] max-w-[min(20rem,var(--radix-tooltip-content-available-width))] whitespace-pre-line rounded-md border bg-popover px-3 py-1.5 text-sm wrap-anywhere text-popover-foreground shadow-md motion-safe:animate-in motion-safe:fade-in-0',
          className,
        )}
        {...props}
      />
    </TooltipPrimitive.Portal>
  )
})
TooltipContent.displayName = TooltipPrimitive.Content.displayName

interface TextTooltipProps {
  children: React.ReactElement
  text?: string | null
  side?: React.ComponentProps<typeof TooltipContent>['side']
  canOpen?: () => boolean
  showOnTouch?: boolean
}

function TextTooltip({ children, text, side, canOpen, showOnTouch }: TextTooltipProps) {
  const [openText, setOpenText] = React.useState<string | null>(null)
  return (
    <>
      <Tooltip open={Boolean(text && text === openText)} onOpenChange={(next) => {
        setOpenText(next && text && (canOpen?.() ?? true) ? text : null)
      }}>
        <TooltipTrigger asChild>{children}</TooltipTrigger>
        <TooltipContent side={side}>{text}</TooltipContent>
      </Tooltip>
      {text && showOnTouch && <span className="hidden text-xs text-muted-foreground [@media(hover:none)]:inline">{text}</span>}
    </>
  )
}

function isClipped(element: HTMLElement | null) {
  return element !== null &&
    (element.scrollWidth > element.clientWidth || element.scrollHeight > element.clientHeight)
}

// One observer for every label on the page; each label registers a callback.
const clipWatchers = new Map<Element, () => void>()
let clipObserver: ResizeObserver | undefined
function watchClip(element: Element, onResize: () => void) {
  if (typeof ResizeObserver === 'undefined') return () => undefined
  clipObserver ??= new ResizeObserver((entries) => {
    for (const entry of entries) clipWatchers.get(entry.target)?.()
  })
  clipWatchers.set(element, onResize)
  clipObserver.observe(element)
  return () => {
    clipWatchers.delete(element)
    clipObserver?.unobserve(element)
  }
}

// Let static labels wrap on touch. On desktop the original text remains the accessible text.
// The label is a tab stop only while it is cut off, because that is the only time the
// tooltip has anything to add.
function TruncatedText({ children, className, ...props }: React.ComponentPropsWithoutRef<'span'> & { children: string }) {
  const ref = React.useRef<HTMLSpanElement>(null)
  const [clipped, setClipped] = React.useState(false)
  React.useLayoutEffect(() => {
    const element = ref.current
    if (!element) return undefined
    const measure = () => setClipped(isClipped(element))
    measure()
    return watchClip(element, measure)
  }, [children])
  return (
    <TextTooltip text={children} canOpen={() => isClipped(ref.current)}>
      <span
        {...props}
        ref={ref}
        tabIndex={clipped ? 0 : undefined}
        className={cn('block truncate [@media(hover:none)]:whitespace-normal [@media(hover:none)]:wrap-anywhere', className)}
      >
        {children}
      </span>
    </TextTooltip>
  )
}

// Native disabled controls stay disabled. The surrounding focus target receives
// the mouse, including when the button uses pointer-events: none.
function DisabledTooltip({ children, reason }: {
  children: React.ReactElement<{ id?: string; 'aria-describedby'?: string }>
  reason?: string | null
}) {
  const id = React.useId()
  const buttonId = children.props.id ?? `${id}-control`
  const describedBy = reason ? [children.props['aria-describedby'], id].filter(Boolean).join(' ') : children.props['aria-describedby']
  return (
    <span className={reason ? "inline-flex min-w-0 flex-col items-start" : "contents"}>
      <TextTooltip text={reason}>
        <span
          role={reason ? "group" : undefined}
          tabIndex={reason ? 0 : undefined}
          aria-labelledby={reason ? buttonId : undefined}
          aria-describedby={describedBy}
          className={reason ? "inline-flex min-w-0 [&>button]:pointer-events-none" : "contents"}
        >
          {React.cloneElement(children, { id: reason ? buttonId : children.props.id, 'aria-describedby': describedBy })}
        </span>
      </TextTooltip>
      {reason && <span id={id} className="hidden text-xs text-muted-foreground [@media(hover:none)]:block">{reason}</span>}
    </span>
  )
}

export { Tooltip, TooltipTrigger, TooltipContent, TooltipProvider, TextTooltip, TruncatedText, DisabledTooltip, isClipped }
