// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { AlertTriangle, CircleAlert } from 'lucide-react';
import { cn } from '@/lib/utils';

const TONES = {
  warning: { icon: AlertTriangle, box: 'border-warning/40 bg-warning/10', ink: 'text-warning' },
  error: { icon: CircleAlert, box: 'border-destructive/40 bg-destructive/10', ink: 'text-destructive' },
};

interface NoticeProps extends Omit<React.HTMLAttributes<HTMLDivElement>, 'title'> {
  tone?: keyof typeof TONES;
  title?: React.ReactNode;
  /** The one thing to do about it, at the end of the row. */
  action?: React.ReactNode;
}

/**
 * Something the user has to know before going on, standing in the page. A failed read is an
 * `ErrorState`, a failed action an `ErrorBanner`. Pass `role="alert"` or `role="status"` when it
 * can appear while the page is open.
 */
export function Notice({ tone = 'warning', title, action, className, children, ...rest }: NoticeProps) {
  const { icon: Icon, box, ink } = TONES[tone];
  return (
    <div className={cn('flex items-start gap-2 rounded-md border p-3 text-sm text-foreground', box, className)} {...rest}>
      <Icon size={16} className={cn('mt-0.5 shrink-0', ink)} aria-hidden />
      <div className="flex min-w-0 flex-1 flex-wrap items-center justify-between gap-x-4 gap-y-2">
        <div className="min-w-0 grow basis-60 space-y-1 wrap-anywhere">
          {title && <p className="font-medium">{title}</p>}
          {children}
        </div>
        {action}
      </div>
    </div>
  );
}
