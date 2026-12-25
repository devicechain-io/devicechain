// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Typed GraphQL operations against the command-delivery service (ADR-012):
// persistent, two-way command dispatch with a guarded lifecycle.
import { gql } from '@devicechain/client';
import { graphql } from '@/gql/command-delivery';
import { refusedAsUnserved, unservedField } from './rolling-upgrade';
import type {
  CommandsQuery,
  CommandCreateRequest,
  CreateCommandMutation,
  CommandBatchesQuery,
  CommandBatchesByTokenQuery,
  CommandBatchCreateRequest,
  CreateCommandBatchMutation,
  CancelCommandBatchMutation,
  DeviceCommandHoldQuery,
  CancelDeviceCommandsMutation,
  RetryCommandBatchMutation,
  CommandBatchRetryRequest,
} from '@/gql/command-delivery/graphql';

// Public types are derived from the generated operation results so they always
// reflect the actual selection set and can never drift from the schema.
export type Command = CommandsQuery['commands']['results'][number];
export type CommandSearchResults = CommandsQuery['commands'];
export type { CommandCreateRequest };

// The outcome of an enqueue attempt: exactly one of `command` / `rejection` is
// populated (see createCommand below).
export type CreateCommandResult = CreateCommandMutation['createCommand'];
export type CommandEnqueueRejection = NonNullable<CreateCommandResult['rejection']>;

// A batch as the LIST sees it (no payload, no refusal detail) and as the DETAIL page
// sees it (everything). They are separate selections on purpose: a list of batches
// fired at large groups would otherwise carry a refusal sample per row.
export type CommandBatchSummary = CommandBatchesQuery['commandBatches']['results'][number];
export type CommandBatchSearchResults = CommandBatchesQuery['commandBatches'];
export type CommandBatch = CommandBatchesByTokenQuery['commandBatchesByToken'][number];
export type CommandBatchDeviceRefusal = CommandBatch['refusals'][number];
export type CommandBatchRefusalCount = CommandBatch['refusalCounts'][number];

// The outcome of a batch attempt, and the two shapes it can carry. Both fields are
// NULLABLE and this is NOT a union, so a caller has to reckon with all four shapes —
// see createCommandBatch below.
export type CreateCommandBatchResult = CreateCommandBatchMutation['createCommandBatch'];
export type CreatedCommandBatch = NonNullable<CreateCommandBatchResult['batch']>;
export type CommandBatchRejection = NonNullable<CreateCommandBatchResult['rejection']>;
export type { CommandBatchCreateRequest };

// What the platform is holding for one device because it is disabled.
export type DeviceCommandHold = DeviceCommandHoldQuery['deviceCommandHold'];
export type CancelDeviceCommandsResult = CancelDeviceCommandsMutation['cancelDeviceCommands'];
// A retry answers with the same two nullable arms as a fresh batch.
export type RetryCommandBatchResult = RetryCommandBatchMutation['retryCommandBatch'];
export type RetriedCommandBatch = NonNullable<RetryCommandBatchResult['batch']>;
export type CommandBatchRetryRejection = NonNullable<RetryCommandBatchResult['rejection']>;
export type { CommandBatchRetryRequest };

// What cancelling a fleet write was able to do — four counts that DELIBERATELY NEED NOT
// SUM. See cancelCommandBatch below, and `cancelOutcome.ts` for the rules that read them.
export type CancelCommandBatchResult = CancelCommandBatchMutation['cancelCommandBatch'];

// One selection, read by BOTH command tables: a device's history and a batch's per-device
// rows.
//
// 🔴 `batchToken` IS THE ONLY THING THAT SAYS A COMMAND CAME FROM A FLEET WRITE. It is
// null for a command issued one at a time, and non-null naming the batch otherwise —
// there is nothing else to read. Nothing about the token, the name or the payload of a
// batch-minted command distinguishes it (the batch sends the SAME command key every
// member would have received individually), so any rule inferred from those is a guess
// that will be wrong on real data. Ask this field.
const COMMANDS = graphql(`
  query Commands($criteria: CommandSearchCriteria!) {
    commands(criteria: $criteria) {
      results {
        id
        token
        deviceToken
        batchToken
        name
        payload
        status
        queuedTime
        sentTime
        respondedTime
        expiresAt
        dispatchAfter
        maintenanceWindowToken
        responsePayload
        error
        outcome
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// A link can name a command outside the history page, by token or immutable ID.
const COMMAND_BY_TOKEN = graphql(`
  query CommandByToken($tokens: [String!]!) {
    commandsByToken(tokens: $tokens) {
      ...LinkedCommand
    }
  }
`);

const COMMAND_BY_ID = graphql(`
  query CommandById($ids: [String!]!) {
    commandsById(ids: $ids) {
      ...LinkedCommand
    }
  }
`);

graphql(`
  fragment LinkedCommand on Command {
    id
    token
    deviceToken
    batchToken
    name
    payload
    status
    queuedTime
    sentTime
    respondedTime
    expiresAt
    dispatchAfter
    maintenanceWindowToken
    responsePayload
    error
    outcome
  }
`);

// Read only for the selected command. Keep this separate from the linked command
// query so the history and deep links still work while older pods are serving.
const COMMAND_REISSUE_DETAILS = graphql(`
  query CommandReissueDetails($ids: [String!]!, $checkEligibility: Boolean!) {
    commandsById(ids: $ids) {
      canReissue @include(if: $checkEligibility)
      reissuedFromId
    }
  }
`);

const REISSUE_COMMAND = graphql(`
  mutation ReissueCommand($of: ID!, $token: String!, $includeUnknown: Boolean) {
    reissueCommand(of: $of, token: $token, includeUnknown: $includeUnknown) {
      command { token }
      rejection { code reason }
    }
  }
`);

const CREATE_COMMAND = graphql(`
  mutation CreateCommand($request: CommandCreateRequest!) {
    createCommand(request: $request) {
      command {
        id
        token
        status
      }
      rejection {
        code
        reason
      }
    }
  }
`);

// The batch LIST selection. It carries the stored creation-time facts (`resolved`,
// `accepted`) and the cancellation stamp, which is everything the list column set
// needs — and deliberately not `payload`, `refusals` or `refusalCounts`, which are
// per-batch detail nobody reads from a table of twenty.
const COMMAND_BATCHES = graphql(`
  query CommandBatches($criteria: CommandBatchSearchCriteria!) {
    commandBatches(criteria: $criteria) {
      results {
        id
        token
        createdAt
        name
        targetKind
        groupToken
        groupVersion
        allowPartial
        resolved
        accepted
        waiting
        cancelledAt
        cancelledCount
      }
      pagination {
        pageStart
        pageEnd
        totalRecords
      }
    }
  }
`);

// The batch DETAIL selection. It adds the payload and BOTH refusal shapes, which
// answer different questions and are not interchangeable: `refusalCounts` is the
// complete per-code total, while `refusals` is a bounded sample (capped per code) of
// the individual devices. Rendering the sample as though it were the whole set is
// the misreading this pair exists to prevent — see the Refusals panel.
const COMMAND_BATCHES_BY_TOKEN = graphql(`
  query CommandBatchesByToken($tokens: [String!]!) {
    commandBatchesByToken(tokens: $tokens) {
      id
      token
      createdAt
      name
      payload
      targetKind
      groupToken
      groupVersion
      allowPartial
      resolved
      accepted
      waiting
      refusals {
        deviceToken
        code
        reason
      }
      refusalCounts {
        code
        count
      }
      cancelledAt
      cancelledCount
      retryOf
      retries
    }
  }
`);

// Firing a batch. The result selection takes BOTH arms in full, because both are the
// answer: `batch` is the record the console then navigates to, and `rejection` is a
// decided verdict that has to be read on the spot — it is never stored anywhere, so a
// caller that did not select its refusal detail could not tell the operator WHICH
// devices refused a whole-batch refusal.
//
// The batch arm selects only the identity and the creation-time counts. Everything else
// about a created batch is already read in full by the detail page's own query, and
// duplicating that selection here is how the two would drift.
const CREATE_COMMAND_BATCH = graphql(`
  mutation CreateCommandBatch($request: CommandBatchCreateRequest!) {
    createCommandBatch(request: $request) {
      batch {
        id
        token
        name
        targetKind
        resolved
        accepted
      }
      rejection {
        code
        reason
        resolved
        refusals {
          deviceToken
          code
          reason
        }
        refusalCounts {
          code
          count
        }
      }
    }
  }
`);

const RETRY_COMMAND_BATCH = graphql(`
  mutation RetryCommandBatch($request: CommandBatchRetryRequest!) {
    retryCommandBatch(request: $request) {
      batch {
        id
        token
        retryOf
        resolved
        accepted
      }
      rejection {
        code
        reason
        resolved
        refusals {
          deviceToken
          code
          reason
        }
      }
    }
  }
`);

const CANCEL_COMMAND = graphql(`
  mutation CancelCommand($token: String!) {
    cancelCommand(token: $token) {
      id
      token
      status
    }
  }
`);

// 🔴 ALL FOUR COUNTS, ALWAYS. Selecting a subset is the one way to misread this answer:
// `cancelled` alone reads as "the fleet was stopped" while `alreadySent` says part of it
// was not, and `matched` is the only field that can reveal commands the cancel MISSED.
const CANCEL_COMMAND_BATCH = graphql(`
  mutation CancelCommandBatch($token: String!) {
    cancelCommandBatch(token: $token) {
      cancelled
      alreadySent
      alreadyFinished
      matched
    }
  }
`);

// A disabled device is cut off, and the commands already queued for it are neither sent nor
// cancelled: they are held until it is enabled again (then they go out) or until their own
// expiry lapses them. `heldCount` is every command the device still has that has not been
// sent, and is zero for an enabled device whatever its backlog. Requires command:read.
const DEVICE_COMMAND_HOLD = graphql(`
  query DeviceCommandHold($deviceToken: String!) {
    deviceCommandHold(deviceToken: $deviceToken) {
      disabled
      heldCount
    }
  }
`);

// Cancels every command the platform still holds for the device (QUEUED, HELD or PARKED);
// commands already sent cannot be recalled and are not touched. Requires command:write.
const CANCEL_DEVICE_COMMANDS = graphql(`
  mutation CancelDeviceCommands($deviceToken: String!) {
    cancelDeviceCommands(deviceToken: $deviceToken) {
      cancelled
    }
  }
`);

export async function getDeviceCommandHold(deviceToken: string): Promise<DeviceCommandHold> {
  return (await gql('command-delivery', DEVICE_COMMAND_HOLD, { deviceToken })).deviceCommandHold;
}

export async function cancelDeviceCommands(deviceToken: string): Promise<CancelDeviceCommandsResult> {
  return (await gql('command-delivery', CANCEL_DEVICE_COMMANDS, { deviceToken })).cancelDeviceCommands;
}

// List the commands issued to a device, newest first (server default), paged.
// Requires the command:read authority.
export async function listCommands(opts: {
  deviceToken: string;
  pageNumber: number;
  pageSize: number;
  statuses?: string[];
}): Promise<CommandSearchResults> {
  return (
    await gql('command-delivery', COMMANDS, {
      criteria: {
        pageNumber: opts.pageNumber,
        pageSize: opts.pageSize,
        deviceToken: opts.deviceToken,
        ...(opts.statuses ? { statuses: opts.statuses } : {}),
      },
    })
  ).commands;
}

// Read one command by token; null when nothing has that token (an unknown token is omitted
// from the answer rather than refused). Requires the command:read authority.
export async function getCommandByToken(token: string): Promise<Command | null> {
  const found = (await gql('command-delivery', COMMAND_BY_TOKEN, { tokens: [token] })).commandsByToken;
  return found[0] ?? null;
}

export async function getCommandById(id: string): Promise<Command | null> {
  const { commandsById } = await gql('command-delivery', COMMAND_BY_ID, { ids: [id] });
  return commandsById[0] ?? null;
}

// An older pod does not serve these fields and refuses the whole details document. That is read as
// "no details": the history and deep links use their own queries, and the reissue action (the only
// sender of the ReissueCommand mutation) is shown only when this query says canReissue is true.
const REISSUE_UNSERVED = [unservedField('Command', 'canReissue'), unservedField('Command', 'reissuedFromId')];

export async function getCommandReissueDetails(id: string, checkEligibility: boolean) {
  try {
    const { commandsById } = await gql('command-delivery', COMMAND_REISSUE_DETAILS, { ids: [id], checkEligibility });
    return commandsById[0] ?? null;
  } catch (err) {
    if (refusedAsUnserved(err, REISSUE_UNSERVED)) return null;
    throw err;
  }
}

export async function reissueCommand(of: string, token: string, includeUnknown?: true) {
  const variables = { of, token, ...(includeUnknown && { includeUnknown }) };
  return (await gql('command-delivery', REISSUE_COMMAND, variables)).reissueCommand;
}

// List the per-device commands ONE BATCH created, paged. Requires command:read.
//
// 🔴 THE ORDER IS THE BATCH'S OWN, not "newest first". Every row of a batch shares one
// creation instant, so the newest-first sort ties across the whole batch and the
// tiebreak — a token minted from each device's position — carries the ADMITTED order,
// which is the order the caller named the devices in. Page 1 is therefore the head of
// the batch and must not be re-sorted client-side.
//
// This is also the only way to ask a present-tense question about a fleet write. The
// batch record's `resolved`/`accepted` are stored facts about the moment it fired; "how
// many have actually gone out?" is answerable only from these rows.
export async function listBatchCommands(opts: {
  batchToken: string;
  pageNumber: number;
  pageSize: number;
  status?: string;
}): Promise<CommandSearchResults> {
  return (
    await gql('command-delivery', COMMANDS, {
      criteria: {
        pageNumber: opts.pageNumber,
        pageSize: opts.pageSize,
        batchToken: opts.batchToken,
        status: opts.status,
      },
    })
  ).commands;
}

// How many of ONE batch's commands are in any of the given lifecycle states, right now.
// Requires command:read.
//
// It asks for a single row and reads `totalRecords`, because the answer wanted is the
// COUNT and not the rows — a batch can hold thousands of them.
//
// 🔴 IT IS A READ, NOT A PROMISE. The number is true at the moment the service answered;
// commands move on their own. So a caller may state it as what was found, never as what a
// subsequent write will do — the write reports its own outcome, and that report is the
// authority. See CancelBatchAction.
//
// 🔴 IT CAN ANSWER `null`, AND THAT IS NOT ZERO. `SearchResultsPagination.totalRecords` is
// a NULLABLE Int, so "the service did not report a total" is a shape this has to pass on
// rather than flatten with `?? 0` — a caller told "0 commands are still held" would read
// that as "there is nothing left to stop", which is a claim nobody made.
export async function countBatchCommands(opts: {
  batchToken: string;
  statuses: string[];
}): Promise<number | null> {
  const page = await gql('command-delivery', COMMANDS, {
    criteria: {
      pageNumber: 1,
      pageSize: 1,
      batchToken: opts.batchToken,
      statuses: opts.statuses,
    },
  });
  return page.commands.pagination.totalRecords;
}

// List command batches, newest first (server default), paged. Requires command:read.
export async function listCommandBatches(opts: {
  pageNumber: number;
  pageSize: number;
  name?: string;
  groupToken?: string;
  targetKind?: string;
}): Promise<CommandBatchSearchResults> {
  return (
    await gql('command-delivery', COMMAND_BATCHES, {
      criteria: {
        pageNumber: opts.pageNumber,
        pageSize: opts.pageSize,
        name: opts.name,
        groupToken: opts.groupToken,
        targetKind: opts.targetKind,
      },
    })
  ).commandBatches;
}

// Read one batch by token. The query takes a LIST and answers with the batches it
// found, so an unknown token is an empty array rather than an error — hence the
// `?? null`, which the detail page renders as "no such batch".
export async function getCommandBatch(token: string): Promise<CommandBatch | null> {
  const found = (await gql('command-delivery', COMMAND_BATCHES_BY_TOKEN, { tokens: [token] }))
    .commandBatchesByToken;
  return found[0] ?? null;
}

// Issue a command to a device. The caller supplies a fresh unique token (an
// idempotency key for the dispatch); requires the command:write authority.
//
// 🔴 IT RESOLVES ON A REFUSAL. The result carries EITHER the created `command` OR
// the `rejection` that refused it — the device is unknown, the command is not in the
// device's published vocabulary, the payload violates its parameter schema, the
// timestamp/JSON is malformed, or the tenant is at its held-command ceiling. A
// rejection is a decided verdict about the request, so it is a value here and the
// caller must branch on it; only a failure to DECIDE (the service unreachable, a
// database error) throws. The two are not interchangeable: a rejection carries a
// reason the operator can act on, while a thrown error means the platform could not
// answer and says nothing about the command.
//
// The rejection's `code` is the stable classification (PAYLOAD_NOT_JSON,
// COMMAND_NOT_IN_VOCABULARY, HELD_CEILING_EXCEEDED, …) and its `reason` is
// client-safe prose. The code set is OPEN — the enqueue gate that owns the device
// vocabulary relays its own codes through — so a caller must never treat an
// unrecognized code as anything but a rejection.
export async function createCommand(request: CommandCreateRequest): Promise<CreateCommandResult> {
  return (await gql('command-delivery', CREATE_COMMAND, { request })).createCommand;
}

// Fan one command out to many devices as a single recorded operation. Requires
// `command:write`; targeting a GROUP additionally requires `device:read`, because
// resolving a group to its members is a read of the device registry.
//
// 🔴 THE CALLER MINTS A FRESH TOKEN PER ATTEMPT. It is the idempotency key for the whole
// fan-out, and re-issuing one that already names a batch returns THAT batch UNCHANGED —
// it is never topped up. So a reused token is not a harmless retry: it answers with a
// previous batch's stored counts, which a UI would render as the outcome of the write it
// just made. Fresh token, every submit.
//
// 🔴 IT RESOLVES ON A REFUSAL, and `CreateCommandBatchResult` is a pair of NULLABLE
// fields rather than a union — so the type permits four shapes and only two of them are
// contractual. Branch on `rejection` first, then require `batch`, and treat "neither" as
// a failure: a batch that reports success with no record is a fleet actuation nobody can
// audit. A thrown error means the batch could not be DECIDED, and the service guarantees
// nothing was created — the token is unspent and the request can simply be retried.
export async function createCommandBatch(
  request: CommandBatchCreateRequest,
): Promise<CreateCommandBatchResult> {
  return (await gql('command-delivery', CREATE_COMMAND_BATCH, { request })).createCommandBatch;
}

// Cancel a command by token (QUEUED / HELD / PARKED -> CANCELLED). Requires command:write.
//
// 🔴 NOT "any non-terminal command". SENT is non-terminal and is NOT cancellable: the
// command is already at the device and the service will not call it back, because doing
// so would make it discard the response the device is about to send. The service gates
// this on a positive list — but 🔴 OUTSIDE THAT LIST IT DOES NOT FAIL. SENT, a terminal
// state, or a status this build has never heard of all come back as a 200 carrying the
// command UNCHANGED, with no error. Only an unknown token errors.
//
// Two consequences, and neither is optional:
//   • Gate the control on isCancellableCommandStatus, so the button is never offered
//     where pressing it would do nothing.
//   • Believe the RETURNED status, never the resolved promise. A command can move from
//     QUEUED to SENT between the render that offered the button and the click, and this
//     call still succeeds — reporting success off `await` alone tells the operator a
//     command was cancelled when it is on its way to the device.
//
// CANCELLED, not EXPIRED: the two were one value until recently, and cancellation
// wrote EXPIRED. Historical rows keep it — there is no backfill — so both values
// appear in real data, meaning different things (EXPIRED = the platform ran out of
// time to send it; CANCELLED = somebody called it off).
export async function cancelCommand(token: string) {
  return (await gql('command-delivery', CANCEL_COMMAND, { token })).cancelCommand;
}

// Call off a fleet write: every command the platform STILL HOLDS for the batch is stopped.
// Requires command:write; a batch that targeted a GROUP additionally requires device:read,
// checked BEFORE anything is cancelled. An unknown batch token throws.
//
// It never refuses — a brake that declined to engage because part of the fleet had already
// moved would leave the rest of the fleet commanded — so there is no rejection arm here.
// What there IS instead is a report, and reading it correctly is the whole job:
//
// 🔴 `alreadySent` IS NOT "STOPPED". Those commands are at their devices and THOSE DEVICES
//    WILL STILL ACT. Nothing recalls them. A caller that adds them to `cancelled` and shows
//    one total is telling an operator the fleet was stopped when part of it was not.
//
// 🔴 THE FOUR COUNTS NEED NOT SUM, and the gap is the answer. `cancelled` is MEASURED —
//    what the platform actually moved — while the other three are COUNTED A MOMENT LATER
//    in a table other writers are still using. A command whose dispatcher tried to send it
//    and failed returns to the delivery queue in between, and lands in none of the three
//    buckets: it is neither stopped, nor sent, nor finished. It is left out rather than
//    folded into `alreadyFinished`, which would report a live command as a finished one.
//    So `matched` above the sum means THIS CANCEL DID NOT STOP EVERYTHING — cancel again.
//    Nothing retries on the caller's behalf, and it cannot repeat: once a cancellation is
//    recorded a failed delivery retires its command instead of requeueing it.
//
// 🔴 CANCELLING AN ALREADY-CANCELLED BATCH IS FIRST-WINS AND IS NOT AN ERROR. The batch
//    record keeps the FIRST cancellation's `cancelledAt`/`cancelledCount`; the call still
//    stops whatever the platform is holding now and reports it here. That is precisely how
//    a caller acts on the "cancel again" case above.
export async function cancelCommandBatch(token: string): Promise<CancelCommandBatchResult> {
  return (await gql('command-delivery', CANCEL_COMMAND_BATCH, { token })).cancelCommandBatch;
}

// How many commands the retry panel will read from one batch, one page at a time. A batch is
// capped at 10,000 devices, so this bounds the loop and a result at the cap is flagged.
const UNSUCCESSFUL_PAGE = 1000;
export const MAX_UNSUCCESSFUL_READ = 10000;

// Every FINISHED-and-unsuccessful command of one batch: the classes a retry can act on,
// selected by the STORED outcome rather than by status or error text. Requires command:read.
// `truncated` is true when the batch has more than the read bound.
export async function listUnsuccessfulBatchCommands(
  batchToken: string,
): Promise<{ commands: Command[]; truncated: boolean }> {
  const commands: Command[] = [];
  for (let pageNumber = 1; commands.length < MAX_UNSUCCESSFUL_READ; pageNumber++) {
    const page = (
      await gql('command-delivery', COMMANDS, {
        criteria: {
          pageNumber,
          pageSize: UNSUCCESSFUL_PAGE,
          batchToken,
          outcomes: ['NOT_DELIVERED', 'REJECTED', 'UNKNOWN'],
        },
      })
    ).commands;
    commands.push(...page.results);
    if (page.results.length < UNSUCCESSFUL_PAGE) return { commands, truncated: false };
  }
  return { commands, truncated: true };
}

// Re-issue a batch's command to a chosen subset of its unsuccessful devices, as a new
// batch linked to the original. Requires command:write (and device:read when the original
// targeted a group).
//
// 🔴 THE CALLER MINTS A FRESH TOKEN, DIFFERENT FROM THE ORIGINAL'S. It is the retry's own
// idempotency key: re-sending it returns the retry and sends nothing more. It RESOLVES on
// a refusal exactly like createCommandBatch — branch on `rejection` first, then require
// `batch`. `includeUnknown` acknowledges that UNKNOWN-outcome devices may already have
// acted; the server refuses them without it.
export async function retryCommandBatch(
  request: CommandBatchRetryRequest,
): Promise<RetryCommandBatchResult> {
  return (await gql('command-delivery', RETRY_COMMAND_BATCH, { request })).retryCommandBatch;
}
