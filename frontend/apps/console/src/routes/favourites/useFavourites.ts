// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

import { createContext, useCallback, useContext, useMemo, useRef, useState } from 'react';
import { useAuth } from '@/auth/AuthProvider';
import type { Favourite } from '@/lib/api/favourites';
import { isForbiddenError } from '@/lib/api/errors';
import { useQuery } from '@/lib/hooks/use-query';

export type { Favourite };

// The requests stay out of the first download.
const api = () => import('@/lib/api/favourites');

export interface Favourites {
  /** Newest first; undefined until they are read, and while they cannot be. */
  pins?: Favourite[];
  /** Why they could not be read. */
  error: string | null;
  /** This session has no list of its own, as for an administrator who is not a member here. */
  unavailable: boolean;
  retry: () => void;
  /** Resolves once the list shows the change; rejects when the server refused it. */
  set: (target: Favourite, pinned: boolean) => Promise<void>;
}

/** Provided by the tenant shell. Null outside it, where nothing can be pinned. */
export const FavouritesContext = createContext<Favourites | null>(null);
export const useFavourites = () => useContext(FavouritesContext);

/**
 * The page key of a sidebar destination: its address, as the server's page keys are spelled. Changing
 * the address of a page therefore loses its pins.
 */
export const pageKey = (href: string) => href.slice(1).replace(/\//g, '-') || 'home';

/** Reads the pins once. The shell calls this once per signed-in member. */
export function useFavouritePins(): Favourites {
  const { current, error, refetch: retry } = useQuery(async () => {
    try {
      return await (await api()).getMyFavourites();
    } catch (err) {
      if (isForbiddenError(err)) return null;
      throw err;
    }
  });
  const [changed, setChanged] = useState<Favourite[]>();
  const writing = useRef(false);
  const set = useCallback(async (target: Favourite, pinned: boolean) => {
    // One change at a time, so an earlier answer never replaces a later one.
    if (writing.current) return;
    writing.current = true;
    try {
      setChanged(await (await api()).setFavourite(target, pinned));
    } finally {
      writing.current = false;
    }
  }, []);
  const pins = changed ?? current ?? undefined;
  return useMemo(() => ({ pins, error, unavailable: current === null, retry, set }), [pins, error, current, retry, set]);
}

/**
 * What the pins given at first are called now. For the open list only: the names go when it closes, and
 * at once when the person's session or access changes.
 */
export function useFavouriteRecords(pins: Favourite[]) {
  const { claims, identityToken } = useAuth();
  const session = JSON.stringify([claims?.tenant, claims?.username, identityToken, claims?.authorities, claims?.scopeAnchors]);
  return useQuery(async () => (await api()).getFavouriteRecords(pins), [session], [session]);
}
