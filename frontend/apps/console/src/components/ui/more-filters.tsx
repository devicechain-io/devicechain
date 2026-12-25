// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { useId, useState, type ReactNode } from 'react';
import { ChevronDown } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useIsMobile } from '@/lib/hooks/use-mobile';
import { cn } from '@/lib/utils';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { countActiveFilters, type FilterValue } from './list-filter-count';

/**
 * The filters few people need, inside `ListFilters`. Closed at first, also when one of them is set:
 * the button then says how many, so a filtered list never looks complete. On a phone every filter is
 * in the one drawer already, so nothing is folded there.
 */
export function MoreFilters({ values, children }: { values: readonly FilterValue[]; children: ReactNode }) {
  const { t } = useTranslation('common');
  const compact = useIsMobile(640);
  const [open, setOpen] = useState(false);
  const id = useId();
  if (compact) return <>{children}</>;

  const count = countActiveFilters(values);
  return (
    <>
      <Button variant="outline" aria-expanded={open} aria-controls={id} onClick={() => setOpen(!open)}>
        {t('moreFilters')}
        {count > 0 && <Badge>{count}</Badge>}
        <ChevronDown size={16} aria-hidden className={cn('transition-transform', open && 'rotate-180')} />
      </Button>
      {/* Hidden, not removed: a value typed but not applied yet stays when the row is closed. */}
      <div id={id} hidden={!open} className="order-last flex basis-full flex-wrap items-end gap-4">
        {children}
      </div>
    </>
  );
}
