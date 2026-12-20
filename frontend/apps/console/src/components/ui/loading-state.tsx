// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Spinner } from '@/components/ui/spinner';
import { cn } from '@/lib/utils';
import { useTranslation } from 'react-i18next';

interface LoadingStateProps {
  /** Loading copy (defaults to "Loading..."). */
  description?: string;
  /**
   * Render a spinner above the message in a compact stacked block (the old
   * `InlineSpinner` layout). Default keeps the text-only `h-64` centered
   * block existing call sites rely on.
   */
  spinner?: boolean;
  className?: string;
}

export function LoadingState({ description, spinner = false, className }: LoadingStateProps) {
  const { t } = useTranslation('common');
  const text = description ?? t('loading');
  if (spinner) {
    return (
      <div role="status" className={cn('flex flex-col items-center justify-center px-4 py-12 text-center', className)} data-shot="loading">
        <Spinner size="md" />
        <p className="text-sm text-muted-foreground mt-3">{text}</p>
      </div>
    );
  }
  return (
    <div role="status" className={cn('flex h-64 items-center justify-center px-4 text-center', className)} data-shot="loading">
      <p className="text-muted-foreground text-sm">{text}</p>
    </div>
  );
}
