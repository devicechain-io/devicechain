// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Where the explorer's schemas come from, and the one place a document leaves it.
//
// The schema is the PUBLISHED SDL (public/published-sdl, mirrored from the docs site's
// generator by scripts/published-sdl.mjs), fetched as a static file of this console's own
// build. It is never asked of
// the area itself: no introspection query is ever sent, because introspection is disabled
// by default on an instance and an explorer must not need it turned on. The asset is the
// same build's, so the schema a document is checked against is the one this console
// release was built with.

import { AREAS, gql, type Area, type TypedDocument } from '@devicechain/client';
import { buildSchema, type GraphQLSchema } from 'graphql';
import { PUBLISHED_SDL, type PublishedPlane } from '@/gql/published-sdl';

export interface ExplorerArea {
  area: Area;
  plane: PublishedPlane;
}

/**
 * The areas the explorer offers: every area the console can call that has a published
 * schema, in the client's own order. An area with no published schema (one still
 * documented only in prose) is not offered, because nothing could check a document for it.
 */
export const EXPLORER_AREAS: readonly ExplorerArea[] = AREAS.filter((a) => a in PUBLISHED_SDL).map((area) => ({
  area,
  plane: PUBLISHED_SDL[area].plane,
}));

/** The published schema could not be fetched or read. */
export class SchemaLoadError extends Error {
  constructor(
    readonly area: string,
    readonly status: number,
  ) {
    super(`published schema for ${area} could not be loaded (${status})`);
    this.name = 'SchemaLoadError';
  }
}

const cache = new Map<string, Promise<GraphQLSchema>>();

/** Where this build serves an area's published SDL. */
export function schemaUrl(area: Area): string | undefined {
  const entry = PUBLISHED_SDL[area];
  return entry && `${import.meta.env.BASE_URL}${entry.path}`;
}

/** Forget every loaded schema. Tests only. */
export function resetSchemaCache(): void {
  cache.clear();
}

/** The published schema of `area`, fetched once per session. A failure is not cached. */
export function loadPublishedSchema(area: Area): Promise<GraphQLSchema> {
  const hit = cache.get(area);
  if (hit) return hit;
  const url = schemaUrl(area);
  const loading = (async () => {
    if (!url) throw new SchemaLoadError(area, 404);
    let res: Response;
    try {
      res = await fetch(url, { credentials: 'same-origin' });
    } catch {
      throw new SchemaLoadError(area, 0);
    }
    if (!res.ok) throw new SchemaLoadError(area, res.status);
    const sdl = await res.text();
    try {
      return buildSchema(sdl);
    } catch {
      throw new SchemaLoadError(area, 422);
    }
  })();
  cache.set(area, loading);
  loading.catch(() => cache.delete(area));
  return loading;
}

/**
 * Sends a checked document to `area` through the console's own client, so it carries the
 * same session as every other screen: the tenant access token for a tenant-plane area,
 * the identity token for an admin or settings one, the same one-time refresh on a 401.
 */
export function execute(area: Area, query: string, variables: Record<string, unknown>): Promise<unknown> {
  const document = { toString: () => query } as TypedDocument<unknown, Record<string, unknown>>;
  return gql(area, document, variables);
}
