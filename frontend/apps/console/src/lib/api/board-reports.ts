// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Scheduled board reports (notification-management, Preview): a published dashboard sent by email.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/board-reports';
import { refusedAsUnserved, servedAfterUpgrade, unservedField, unservedInputField } from '@/lib/api/rolling-upgrade';
import type { BoardReportRunsQuery, BoardReportSaveRequest, BoardReportsQuery } from '@/gql/board-reports/graphql';

/** attachCsv is absent when an older service, which cannot say, answered. */
export type BoardReport = Omit<BoardReportsQuery['boardReports']['results'][number], 'attachCsv'> & { attachCsv?: boolean };
export type BoardReportRun = BoardReportRunsQuery['boardReportRuns']['results'][number];
export type { BoardReportSaveRequest };

const BOARD_REPORTS = graphql(`
  query BoardReports($criteria: BoardReportSearchCriteria!) {
    boardReports(criteria: $criteria) {
      enabled
      results {
        token
        name
        updatedAt
        dashboardToken
        channelToken
        owner
        permissionExpiresAt
        recipients {
          email
          stopped
        }
        cron
        timeZone
        windowDays
        nextSendAt
        pausedAt
        pauseReason
        canManage
        attachCsv
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// A service from before CSV files refuses the whole document over attachCsv, so the list is then
// asked for without it. Remove once every supported upgrade starts at a release that serves it.
const BOARD_REPORTS_BEFORE_CSV = graphql(`
  query BoardReportsBeforeCsv($criteria: BoardReportSearchCriteria!) {
    boardReports(criteria: $criteria) {
      enabled
      results {
        token
        name
        updatedAt
        dashboardToken
        channelToken
        owner
        permissionExpiresAt
        recipients {
          email
          stopped
        }
        cron
        timeZone
        windowDays
        nextSendAt
        pausedAt
        pauseReason
        canManage
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

/** The list, and whether the service that answered can attach CSV files. */
export type BoardReportList = Omit<BoardReportsQuery['boardReports'], 'results'> & {
  results: BoardReport[];
  csvOffered: boolean;
};

const UNSERVED_LIST = unservedField('Query', 'boardReports');
const UNSERVED_CSV = unservedField('BoardReport', 'attachCsv');

/** Null while the service that answered is an older one that does not serve board reports yet. */
export async function listBoardReports(criteria: {
  pageNumber: number;
  pageSize: number;
}): Promise<BoardReportList | null> {
  try {
    try {
      const { boardReports } = await gql('notification-management', BOARD_REPORTS, { criteria });
      return { ...boardReports, csvOffered: true };
    } catch (err) {
      if (!refusedAsUnserved(err, [UNSERVED_CSV])) throw err;
      const { boardReports } = await gql('notification-management', BOARD_REPORTS_BEFORE_CSV, { criteria });
      return { ...boardReports, csvOffered: false };
    }
  } catch (err) {
    if (!refusedAsUnserved(err, [UNSERVED_LIST])) throw err;
    return null;
  }
}

const BOARD_REPORT_RUNS = graphql(`
  query BoardReportRuns($criteria: BoardReportRunSearchCriteria!) {
    boardReportRuns(criteria: $criteria) {
      results {
        scheduledFor
        status
        reason
        attempts
        nextAttemptAt
        deliveries {
          email
          status
          reason
        }
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

export async function listBoardReportRuns(criteria: {
  reportToken: string;
  pageNumber: number;
  pageSize: number;
}): Promise<BoardReportRunsQuery['boardReportRuns']> {
  return (await gql('notification-management', BOARD_REPORT_RUNS, { criteria })).boardReportRuns;
}

const SAVE_BOARD_REPORT = graphql(`
  mutation SaveBoardReport($request: BoardReportSaveRequest!) {
    saveBoardReport(request: $request) {
      token
    }
  }
`);

// An older service refuses attachCsv even when false, so the form sends it only when ticked.
const CSV_SAVE_REFUSAL = unservedInputField('BoardReportSaveRequest', 'attachCsv');

/** A ticked save that reaches an older service changes nothing and says to try after the upgrade. */
export async function saveBoardReport(request: BoardReportSaveRequest): Promise<void> {
  await servedAfterUpgrade(CSV_SAVE_REFUSAL, () => gql('notification-management', SAVE_BOARD_REPORT, { request }));
}

const PAUSE_BOARD_REPORT = graphql(`
  mutation PauseBoardReport($token: String!) {
    pauseBoardReport(token: $token) {
      token
    }
  }
`);

export async function pauseBoardReport(token: string): Promise<void> {
  await gql('notification-management', PAUSE_BOARD_REPORT, { token });
}

const DELETE_BOARD_REPORT = graphql(`
  mutation DeleteBoardReport($token: String!) {
    deleteBoardReport(token: $token)
  }
`);

/** False when there was no such report the caller may delete. */
export async function deleteBoardReport(token: string): Promise<boolean> {
  return (await gql('notification-management', DELETE_BOARD_REPORT, { token })).deleteBoardReport;
}

const SET_BOARD_REPORT_DELIVERY = graphql(`
  mutation SetBoardReportDelivery($token: String!, $receive: Boolean!) {
    setBoardReportDelivery(token: $token, receive: $receive) {
      token
    }
  }
`);

/** Stops or resumes the report for the signed-in person alone. */
export async function setBoardReportDelivery(token: string, receive: boolean): Promise<void> {
  await gql('notification-management', SET_BOARD_REPORT_DELIVERY, { token, receive });
}

const TEST_BOARD_REPORT = graphql(`
  mutation TestBoardReport($token: String!) {
    testBoardReport(token: $token) {
      sentTo
      withheld
    }
  }
`);

export async function testBoardReport(token: string) {
  return (await gql('notification-management', TEST_BOARD_REPORT, { token })).testBoardReport;
}
