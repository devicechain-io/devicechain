// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// The notes people pin to a time on a board's charts, as a chart reads them. The host names the
// board (createChartNotes) and hands the result to DashboardRenderer; a host that does not shows no
// notes. The words, the drawing and the list are the event markers' (event-markers-feed.tsx).

import { gql, type TypedDocument } from '@devicechain/client';

import { matchesSchemaRefusal, SchemaFallback } from './internal/schema-fallback';

export interface ChartNote {
  id: string;
  /** Plain text. Show it as text, never as markup. */
  text: string;
  startsAt: string;
  /** Null for a note about a moment. */
  endsAt: string | null;
  /** The device the note is about, or null for the whole board. */
  deviceToken: string | null;
  /** Null for a viewer whose access is limited to part of the tenant. */
  author: string | null;
}

export interface ChartNotesPage {
  /** The latest first. */
  notes: readonly ChartNote[];
  /** How many notes the range has, those past the page included. */
  total: number;
}

export interface ChartNotesQuery {
  deviceToken: string;
  startTime: string;
  endTime: string;
  pageSize: number;
}

export interface ChartNotesSource {
  /** The notes one device's chart shows for a range, or null when the server keeps no notes. */
  read: (query: ChartNotesQuery) => Promise<ChartNotesPage | null>;
}

interface NotesResult {
  // Null when the viewer can open no such board.
  dashboardNotes: { results: ChartNote[]; pagination: { totalRecords: number } } | null;
}
interface NotesVariables {
  criteria: { dashboardToken: string; deviceToken: string; from: string; to: string; pageNumber: number; pageSize: number };
}

const CHART_NOTES = `
  query DashboardChartNotes($criteria: DashboardNoteSearchCriteria!) {
    dashboardNotes(criteria: $criteria) {
      results { id text startsAt endsAt deviceToken author }
      pagination { totalRecords }
    }
  }
` as unknown as TypedDocument<NotesResult, NotesVariables>;

// What a server from before notes says of the document, which it refuses before running any of it.
const NOTES_UNSERVED = /Cannot query field "dashboardNotes"|Unknown type "DashboardNote/;

/** The notes of one board, read under the viewer's own authorization. */
export function createChartNotes(dashboardToken: string): ChartNotesSource {
  const served = new SchemaFallback();
  return {
    read: ({ deviceToken, startTime, endTime, pageSize }) =>
      served.read<ChartNotesPage | null>(
        async () => {
          const { dashboardNotes: page } = await gql('dashboard-management', CHART_NOTES, {
            criteria: { dashboardToken, deviceToken, from: startTime, to: endTime, pageNumber: 1, pageSize },
          });
          return { notes: page?.results ?? [], total: page?.pagination.totalRecords ?? 0 };
        },
        async () => null,
        (err) => matchesSchemaRefusal(err, NOTES_UNSERVED),
      ),
  };
}
