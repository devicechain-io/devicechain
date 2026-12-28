// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Ported from the ryft UI kit. A titled card for grouping related content
// within a page — the standard container for forms and detail sections. The
// optional `action` slot holds a section-level toolbar; `collapsible` makes the
// title toggle the body. (DeviceChain pages own their vertical rhythm via
// `space-y-*`, so unlike ryft's original this carries no bottom margin.)

import { useState, type ReactNode } from 'react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { cn } from '@/lib/utils';

interface SectionPanelProps {
  title?: string;
  description?: string;
  action?: ReactNode;
  children: ReactNode;
  className?: string;
  collapsible?: boolean;
  defaultCollapsed?: boolean;
  /** Controls a collapsible panel from outside. */
  open?: boolean;
  onOpenChange?: (open: boolean) => void;
  /** Hide the body when closed instead of dropping it, so nothing typed in it is lost. It is still first built on opening. */
  keepMounted?: boolean;
  /** The user-guide capture anchor of a collapsible panel's button, found like a tab's. */
  shot?: string;
}

export function SectionPanel({
  title,
  description,
  action,
  children,
  className,
  collapsible,
  defaultCollapsed,
  open: controlled,
  onOpenChange,
  keepMounted,
  shot,
}: SectionPanelProps) {
  const [own, setOwn] = useState(!defaultCollapsed);
  const open = controlled ?? own;
  const [built, setBuilt] = useState(open);
  if (open && !built) setBuilt(true);

  // The header renders when there's a title or an action to show.
  const header = (title || action) && (
    <div className={cn('flex flex-col', open && 'mb-4')}>
      <div className="flex items-center justify-between gap-3 max-sm:flex-wrap">
        {collapsible && title ? (
          <h2 className="min-w-0 flex-1">
            <button
              type="button"
              onClick={() => {
                setOwn(!open);
                onOpenChange?.(!open);
              }}
              aria-expanded={open}
              data-shot-tab={shot}
              data-state={shot && (open ? 'active' : 'inactive')}
              className="flex w-full items-center gap-1.5 text-start text-lg font-semibold text-foreground transition-colors hover:text-muted-foreground max-sm:min-h-10"
            >
              {open ? <ChevronDown size={16} /> : <ChevronRight size={16} />}
              {title}
            </button>
          </h2>
        ) : title ? (
          <h2 className="text-lg font-semibold text-foreground max-sm:wrap-anywhere">{title}</h2>
        ) : <span />}
        {action && (
          <div data-section-actions="" className="flex items-center gap-2">
            {action}
          </div>
        )}
      </div>
      {description && <p className="mt-1 text-sm text-muted-foreground">{description}</p>}
    </div>
  );

  return (
    <section className={cn('rounded-lg border border-border bg-card p-6 max-sm:min-w-0 max-sm:p-4', className)}>
      {header}
      {collapsible && keepMounted ? built && <div hidden={!open}>{children}</div> : (!collapsible || open) && children}
    </section>
  );
}
