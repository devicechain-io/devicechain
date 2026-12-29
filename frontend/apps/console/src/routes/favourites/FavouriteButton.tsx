// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { Star } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { errorCode } from '@devicechain/client';
import { IconButton } from '@/components/ui/icon-button';
import { useToast } from '@/components/ui/toast';
import { cn } from '@/lib/utils';
import { errMessage } from '@/routes/common';
import { useFavourites, type Favourite } from './useFavourites';

/** The star beside the title: pressed while this page, device or dashboard is a favourite. Absent until the pins are read. */
export function FavouriteButton({ kind, id }: { kind: Favourite['kind']; id: string }) {
  const { t } = useTranslation('nav');
  const { toast } = useToast();
  const favourites = useFavourites();
  if (!favourites?.pins) return null;
  const pinned = favourites.pins.some((pin) => pin.kind === kind && pin.key === id);
  const toggle = () => favourites.set({ kind, key: id }, !pinned).catch((err: unknown) =>
    toast(errorCode(err) === 'LIMIT_EXCEEDED' ? t('favouritesFull') : errMessage(err), 'error'));
  return (
    <IconButton label={t('favourite')} size="md" aria-pressed={pinned} onClick={() => void toggle()}>
      <Star size={16} aria-hidden className={cn(pinned && 'fill-current text-primary')} />
    </IconButton>
  );
}
