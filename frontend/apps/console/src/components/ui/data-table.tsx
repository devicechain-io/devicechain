// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { forwardRef, useEffect, useRef, useState } from 'react';
import { Link } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { cn } from '@/lib/utils';

export function DataTable({ children, className }: { children: React.ReactNode; className?: string }) {
  const { t } = useTranslation('common');
  const frame = useRef<HTMLDivElement>(null);
  const table = useRef<HTMLTableElement>(null);
  const [scrollable, setScrollable] = useState(false);

  useEffect(() => {
    const container = frame.current;
    const content = table.current;
    if (!container || !content || typeof ResizeObserver === 'undefined') return;
    const update = () => setScrollable(container.scrollWidth > container.clientWidth);
    const observer = new ResizeObserver(update);
    observer.observe(container);
    observer.observe(content);
    update();
    return () => observer.disconnect();
  }, []);

  return (
    <div
      ref={frame}
      className={cn('max-w-full overflow-x-auto rounded-lg border border-border bg-card focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring max-sm:min-w-0 max-sm:overscroll-x-contain', className)}
      tabIndex={scrollable ? 0 : undefined}
      role={scrollable ? 'region' : undefined}
      aria-label={scrollable ? t('scrollableTable') : undefined}
    >
      <table ref={table} className="w-full">
        {children}
      </table>
    </div>
  );
}

export function DataTableHead({ children, className }: { children: React.ReactNode; className?: string }) {
  return (
    <thead className={className}>
      <tr className="border-b border-border">
        {children}
      </tr>
    </thead>
  );
}

export function DataTableHeaderCell({ children, className }: { children: React.ReactNode; className?: string }) {
  return (
    <th scope="col" className={cn('px-3 py-2.5 text-start text-xs font-semibold text-muted-foreground uppercase tracking-wider sm:px-4', className)}>
      {children}
    </th>
  );
}

export function DataTableBody({ children }: { children: React.ReactNode }) {
  return (
    <tbody className="divide-y divide-border">
      {children}
    </tbody>
  );
}

// forwardRef so a sortable row (dnd-kit's setNodeRef) can attach to the <tr> — the
// drag-reorderable Tiers list needs it; a plain caller passes no ref and is unaffected.
export const DataTableRow = forwardRef<HTMLTableRowElement, React.HTMLAttributes<HTMLTableRowElement>>(
  function DataTableRow({ children, className, ...props }, ref) {
    return (
      <tr ref={ref} className={cn('hover:bg-muted/50 transition-colors', className)} {...props}>
        {children}
      </tr>
    );
  },
);

// The row remains a row. Pointer users can click any plain cell, while keyboard users
// get a real link beside any row actions, with the browser's normal link behavior.
// True when a click landed on plain row content, not on a control inside the row.
export function isPlainRowClick(event: React.MouseEvent<HTMLTableRowElement>): boolean {
  const target = event.target as Element;
  // React also passes on a click in a menu or dialog the row opened. That is not a click on the row.
  return !event.defaultPrevented && event.currentTarget.contains(target) && !target.closest('a,button,input,[role="button"]');
}

export const dataTableLinkedRow = {
  className: 'cursor-pointer',
  onClick(event: React.MouseEvent<HTMLTableRowElement>) {
    if (!isPlainRowClick(event)) return;
    event.currentTarget.querySelector<HTMLAnchorElement>('a[data-row-link]')?.click();
  },
};

export function DataTableLink({ className, ...props }: React.ComponentProps<typeof Link>) {
  return <Link {...props} data-row-link className={cn('hover:underline in-[tr.cursor-pointer:hover]:underline focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring', className)} />;
}

export function DataTableCell({
  children,
  className,
  long,
  ...rest
}: { children: React.ReactNode; className?: string } & Pick<React.TdHTMLAttributes<HTMLTableCellElement>, 'colSpan'> & {
    /** A value of any length (an error, a selector): it wraps in full instead of being cut off. */
    long?: boolean;
    /** User-guide capture: paint over this cell's (moving) content. See CONVENTIONS.md. */
    'data-shot-mask'?: boolean;
  }) {
  return (
    <td className={cn('px-3 py-2.5 text-sm sm:px-4', className)} {...rest}>
      {/* On a block inside the cell, because a width cap on the cell itself does not hold in a table. */}
      {long ? <div className="w-max max-w-xs wrap-anywhere">{children}</div> : children}
    </td>
  );
}
