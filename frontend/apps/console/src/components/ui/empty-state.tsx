// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from './button';

interface EmptyStateProps {
  /** Supporting copy explaining the empty state. */
  description: string;
  /** Optional CTA — typically a `<Link>` or `<button>` styled with the
   *  shared `EMPTY_STATE_ACTION_CLASS` so the component stays
   *  router-agnostic. */
  action?: ReactNode;
  /** The page's create action, offered here too: a first-time user looks at the empty list, not at
   *  the header. Leave out for a user who may not create. */
  create?: { label: string; onClick: () => void };
  /** Set only while a filter is active: says nothing matches, instead of that nothing exists, and
   *  offers to clear the filters. */
  onClearFilters?: () => void;
}

/** Shared className for action buttons/links inside `<EmptyState>`. */
export const EMPTY_STATE_ACTION_CLASS =
  'mt-2 inline-flex min-h-10 items-center rounded-sm px-2 text-sm font-medium text-primary underline-offset-4 hover:underline focus-visible:outline-2 focus-visible:outline-ring';

export function EmptyState({ description, action, create, onClearFilters }: EmptyStateProps) {
  const { t } = useTranslation('common');
  const button = onClearFilters ? { label: t('clearFilters'), onClick: onClearFilters } : create;
  return (
    <div className="rounded-lg border border-dashed border-border bg-card px-4 py-8 text-center sm:px-6 sm:py-10" data-shot="empty">
      <p className="mx-auto max-w-prose wrap-anywhere text-sm text-muted-foreground">{onClearFilters ? t('noFilterMatches') : description}</p>
      {button && <Button variant="outline" size="sm" className="mt-4" onClick={button.onClick}>{button.label}</Button>}
      {!onClearFilters && action}
    </div>
  );
}
