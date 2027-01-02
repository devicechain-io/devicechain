/* eslint-disable */
import { DocumentTypeDecoration } from '@graphql-typed-document-node/core';
/** Internal type. DO NOT USE DIRECTLY. */
type Exact<T extends { [key: string]: unknown }> = { [K in keyof T]: T[K] };
/** Internal type. DO NOT USE DIRECTLY. */
export type Incremental<T> = T | { [P in keyof T]?: P extends ' $fragmentName' | '__typename' ? T[P] : never };
/** (Preview: may change in a minor release.) One board report, and paging for its runs. */
export type BoardReportRunSearchCriteria = {
  /** Page to return, starting at 1. A value below 1 is treated as 1. */
  pageNumber: number;
  /** Records per page. A value below 1 is treated as 100; a value above 1000 is capped at 1000. */
  pageSize: number;
  /** Token of the report. */
  reportToken: string;
};

/** (Preview: may change in a minor release.) A board report's whole definition. */
export type BoardReportSaveRequest = {
  /**
   * Preview: may change in a minor release. Attach numeric intervals as CSV files for all recipients.
   * Set true on every save to renew consent. Omission, null or false clears it.
   */
  attachCsv?: boolean | null | undefined;
  /** Token of an enabled smtp channel whose connection is encrypted. */
  channelToken: string;
  /**
   * When to send: a five-field cron expression that names one minute and one hour, so a report is
   * sent at most once a day.
   */
  cron: string;
  /** Token of a published dashboard the caller may open. */
  dashboardToken: string;
  /**
   * The updatedAt last read, to replace that report. Leave it out to create a report. The save is
   * refused if the report changed since.
   */
  expectedUpdatedAt?: string | null | undefined;
  /** Human-readable name, at most 256 bytes. */
  name: string;
  /** Sign-in addresses of 1 to 20 members of the tenant. Letter case and repeats are ignored. */
  recipients: Array<string>;
  /** IANA name of the time zone the schedule is read in, such as Europe/Madrid. */
  timeZone: string;
  /** Token of the report to create or replace. */
  token: string;
  /** How many days of readings the report covers: 1, 7 or 31. */
  windowDays: number;
};

/** (Preview: may change in a minor release.) Filters and paging for board reports. */
export type BoardReportSearchCriteria = {
  /** Return only reports of this dashboard. */
  dashboardToken?: string | null | undefined;
  /** Page to return, starting at 1. A value below 1 is treated as 1. */
  pageNumber: number;
  /** Records per page. A value below 1 is treated as 100; a value above 1000 is capped at 1000. */
  pageSize: number;
};

export type BoardReportsQueryVariables = Exact<{
  criteria: BoardReportSearchCriteria;
}>;


export type BoardReportsQuery = { boardReports: { enabled: boolean, results: Array<{ token: string, name: string, updatedAt: string | null, dashboardToken: string, channelToken: string | null, owner: string, permissionExpiresAt: string, cron: string, timeZone: string, windowDays: number, nextSendAt: string | null, pausedAt: string | null, pauseReason: string | null, canManage: boolean, attachCsv: boolean, recipients: Array<{ email: string, stopped: boolean }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type BoardReportsBeforeCsvQueryVariables = Exact<{
  criteria: BoardReportSearchCriteria;
}>;


export type BoardReportsBeforeCsvQuery = { boardReports: { enabled: boolean, results: Array<{ token: string, name: string, updatedAt: string | null, dashboardToken: string, channelToken: string | null, owner: string, permissionExpiresAt: string, cron: string, timeZone: string, windowDays: number, nextSendAt: string | null, pausedAt: string | null, pauseReason: string | null, canManage: boolean, recipients: Array<{ email: string, stopped: boolean }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type BoardReportRunsQueryVariables = Exact<{
  criteria: BoardReportRunSearchCriteria;
}>;


export type BoardReportRunsQuery = { boardReportRuns: { results: Array<{ scheduledFor: string, status: string, reason: string | null, attempts: number, nextAttemptAt: string | null, deliveries: Array<{ email: string, status: string, reason: string | null }> }>, pagination: { pageStart: number | null, pageEnd: number | null, totalRecords: number | null } } };

export type SaveBoardReportMutationVariables = Exact<{
  request: BoardReportSaveRequest;
}>;


export type SaveBoardReportMutation = { saveBoardReport: { token: string } };

export type PauseBoardReportMutationVariables = Exact<{
  token: string;
}>;


export type PauseBoardReportMutation = { pauseBoardReport: { token: string } };

export type DeleteBoardReportMutationVariables = Exact<{
  token: string;
}>;


export type DeleteBoardReportMutation = { deleteBoardReport: boolean };

export type SetBoardReportDeliveryMutationVariables = Exact<{
  token: string;
  receive: boolean;
}>;


export type SetBoardReportDeliveryMutation = { setBoardReportDelivery: { token: string } };

export type TestBoardReportMutationVariables = Exact<{
  token: string;
}>;


export type TestBoardReportMutation = { testBoardReport: { sentTo: string, withheld: Array<string> | null } };

export class TypedDocumentString<TResult, TVariables>
  extends String
  implements DocumentTypeDecoration<TResult, TVariables>
{
  __apiType?: NonNullable<DocumentTypeDecoration<TResult, TVariables>['__apiType']>;
  private value: string;
  public __meta__?: Record<string, any> | undefined;

  constructor(value: string, __meta__?: Record<string, any> | undefined) {
    super(value);
    this.value = value;
    this.__meta__ = __meta__;
  }

  override toString(): string & DocumentTypeDecoration<TResult, TVariables> {
    return this.value;
  }
}

export const BoardReportsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<BoardReportsQuery, BoardReportsQueryVariables>;
export const BoardReportsBeforeCsvDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<BoardReportsBeforeCsvQuery, BoardReportsBeforeCsvQueryVariables>;
export const BoardReportRunsDocument = new TypedDocumentString(`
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
    `) as unknown as TypedDocumentString<BoardReportRunsQuery, BoardReportRunsQueryVariables>;
export const SaveBoardReportDocument = new TypedDocumentString(`
    mutation SaveBoardReport($request: BoardReportSaveRequest!) {
  saveBoardReport(request: $request) {
    token
  }
}
    `) as unknown as TypedDocumentString<SaveBoardReportMutation, SaveBoardReportMutationVariables>;
export const PauseBoardReportDocument = new TypedDocumentString(`
    mutation PauseBoardReport($token: String!) {
  pauseBoardReport(token: $token) {
    token
  }
}
    `) as unknown as TypedDocumentString<PauseBoardReportMutation, PauseBoardReportMutationVariables>;
export const DeleteBoardReportDocument = new TypedDocumentString(`
    mutation DeleteBoardReport($token: String!) {
  deleteBoardReport(token: $token)
}
    `) as unknown as TypedDocumentString<DeleteBoardReportMutation, DeleteBoardReportMutationVariables>;
export const SetBoardReportDeliveryDocument = new TypedDocumentString(`
    mutation SetBoardReportDelivery($token: String!, $receive: Boolean!) {
  setBoardReportDelivery(token: $token, receive: $receive) {
    token
  }
}
    `) as unknown as TypedDocumentString<SetBoardReportDeliveryMutation, SetBoardReportDeliveryMutationVariables>;
export const TestBoardReportDocument = new TypedDocumentString(`
    mutation TestBoardReport($token: String!) {
  testBoardReport(token: $token) {
    sentTo
    withheld
  }
}
    `) as unknown as TypedDocumentString<TestBoardReportMutation, TestBoardReportMutationVariables>;