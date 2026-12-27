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
  /** Whether the viewer can change it: it is their own. */
  canEdit: boolean;
  canDelete: boolean;
}

export interface ChartNotesPage {
  /** The latest first. */
  notes: readonly ChartNote[];
  /** How many notes the range has, those past the page included. */
  total: number;
  /** Whether the viewer can write notes on this board. */
  canCreate: boolean;
}

export interface ChartNotesQuery {
  deviceToken: string;
  startTime: string;
  endTime: string;
  pageSize: number;
}

export interface NewChartNote {
  text: string;
  startsAt: string;
  endsAt?: string;
  /** Omit for a note about the whole board. */
  deviceToken?: string;
}

/** What to change on a note. An omitted field is kept; a null end makes it a note about a moment. */
export type ChartNoteChange = Partial<Pick<ChartNote, 'text' | 'startsAt' | 'endsAt'>>;

export interface ChartNotesSource {
  /** The notes one device's chart shows for a range, or null when the server keeps no notes. */
  read: (query: ChartNotesQuery) => Promise<ChartNotesPage | null>;
  // Offered only where a page said canCreate, or a note canEdit or canDelete. The server decides.
  create: (note: NewChartNote) => Promise<void>;
  update: (id: string, change: ChartNoteChange) => Promise<void>;
  remove: (id: string) => Promise<void>;
  /** Hears of every write made through this source, so each chart of the board reads again. */
  subscribe: (changed: () => void) => () => void;
}

interface NotesResult {
  // Null when the viewer can open no such board.
  dashboardNotes: { results: ChartNote[]; canCreate: boolean; pagination: { totalRecords: number } } | null;
}
interface NotesVariables {
  criteria: { dashboardToken: string; deviceToken: string; from: string; to: string; pageNumber: number; pageSize: number };
}

const CHART_NOTES = `
  query DashboardChartNotes($criteria: DashboardNoteSearchCriteria!) {
    dashboardNotes(criteria: $criteria) {
      results { id text startsAt endsAt deviceToken author canEdit canDelete }
      canCreate
      pagination { totalRecords }
    }
  }
` as unknown as TypedDocument<NotesResult, NotesVariables>;

const CREATE_NOTE = `
  mutation CreateDashboardChartNote($request: DashboardNoteCreateRequest!) {
    createDashboardNote(request: $request) { id }
  }
` as unknown as TypedDocument<unknown, { request: NewChartNote & { dashboardToken: string } }>;

const UPDATE_NOTE = `
  mutation UpdateDashboardChartNote($id: ID!, $request: DashboardNoteUpdateRequest!) {
    updateDashboardNote(id: $id, request: $request) { id }
  }
` as unknown as TypedDocument<unknown, { id: string; request: ChartNoteChange }>;

const DELETE_NOTE = `
  mutation DeleteDashboardChartNote($id: ID!) {
    deleteDashboardNote(id: $id)
  }
` as unknown as TypedDocument<unknown, { id: string }>;

// What a server from before notes says of the document, which it refuses before running any of it.
const NOTES_UNSERVED = /Cannot query field "dashboardNotes"|Unknown type "DashboardNote/;

/** The notes of one board, read and written under the viewer's own authorization. */
export function createChartNotes(dashboardToken: string): ChartNotesSource {
  const served = new SchemaFallback();
  const listeners = new Set<() => void>();
  // Also after a failure: a write whose answer was lost may have been made.
  const write = async (request: Promise<unknown>): Promise<void> => {
    try {
      await request;
    } finally {
      for (const changed of listeners) changed();
    }
  };
  return {
    read: ({ deviceToken, startTime, endTime, pageSize }) =>
      served.read<ChartNotesPage | null>(
        async () => {
          const { dashboardNotes: page } = await gql('dashboard-management', CHART_NOTES, {
            criteria: { dashboardToken, deviceToken, from: startTime, to: endTime, pageNumber: 1, pageSize },
          });
          return { notes: page?.results ?? [], total: page?.pagination.totalRecords ?? 0, canCreate: page?.canCreate ?? false };
        },
        async () => null,
        (err) => matchesSchemaRefusal(err, NOTES_UNSERVED),
      ),
    create: (note) => write(gql('dashboard-management', CREATE_NOTE, { request: { ...note, dashboardToken } })),
    update: (id, request) => write(gql('dashboard-management', UPDATE_NOTE, { id, request })),
    remove: (id) => write(gql('dashboard-management', DELETE_NOTE, { id })),
    subscribe: (changed) => {
      listeners.add(changed);
      return () => void listeners.delete(changed);
    },
  };
}
