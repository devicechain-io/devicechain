// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { cn } from '@/lib/utils';

interface HintTextProps {
  children: ReactNode;
  /** `sm` → 10px (`text-label`), `md` → 12px (`text-xs`). */
  size?: 'sm' | 'md';
  className?: string;
  id?: string;
}

/**
 * Muted helper/hint paragraph — the small explanatory copy under controls in
 * drawers and admin forms. Canonical replacement for the ad-hoc
 * `text-[10px]/[11px]/xs text-muted-foreground(/70|/80)` paragraphs
 * (UI-consistency backlog #5).
 */
export function HintText({ children, size = 'sm', className, id }: HintTextProps) {
  return (
    <p
      id={id}
      className={cn(
        size === 'sm' ? 'text-label' : 'text-xs',
        'text-muted-foreground',
        className,
      )}
    >
      {children}
    </p>
  );
}
