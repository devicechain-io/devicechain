// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import type { ReactNode } from 'react';
import { Filter } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useIsMobile } from '@/lib/hooks/use-mobile';
import { Button } from '@/components/ui/button';
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from '@/components/ui/sheet';
import { countActiveFilters, type FilterValue } from './list-filter-count';

/** Keep search and other toolbar actions beside this slot. Filter values live in the list. */
export function ListFilters({ values, children, mobileExtra }: {
  values: readonly FilterValue[];
  children: ReactNode;
  mobileExtra?: ReactNode;
}) {
  const { t } = useTranslation('common');
  const compact = useIsMobile(640);
  if (!compact) return <>{children}</>;

  const count = countActiveFilters(values);
  return (
    <Sheet>
      <SheetTrigger asChild>
        <Button variant="outline" size="sm">
          <Filter size={16} aria-hidden />
          {count > 0 ? t('listFiltersCount', { count }) : t('listFilters')}
        </Button>
      </SheetTrigger>
      <SheetContent side="bottom" aria-describedby={undefined}>
        <SheetTitle className="pe-10">{t('listFilters')}</SheetTitle>
        <div className="mt-4 grid gap-3 [&>*]:max-w-full">
          {children}
          {mobileExtra}
        </div>
      </SheetContent>
    </Sheet>
  );
}
