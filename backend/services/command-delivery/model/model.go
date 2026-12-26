// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

// CommandStatus is the lifecycle state of a persisted command (ADR-012).
//
// A command moves QUEUED -> SENT -> SUCCESSFUL on the happy path. The four
// non-terminal states each answer a different question about a command that has
// not finished, and keeping them distinct is the point of the vocabulary:
//
//   - QUEUED — accepted; awaiting its FIRST dispatch decision. Genuinely
//     transient: every row leaves it at the next sweep tick.
//   - HELD   — the platform is deliberately WITHHOLDING dispatch because the
//     device is known absent, or because it is DISABLED (see DeviceGate). This
//     is where an offline fleet's backlog accumulates, and it can sit for days.
//     A disabled device's hold ends only when the device is enabled.
//   - SENT   — dispatched toward a device believed reachable; awaiting its
//     response.
//   - PARKED — dispatched, and the transport found the device unreachable, so it
//     went NOWHERE. The platform still holds it and will deliver it on the
//     device's next wake.
//
// The distinction is not cosmetic. A single "not finished yet" value cannot
// answer "is this stuck?", cannot be counted for a backlog ceiling (a healthy
// online fleet must count zero), and cannot tell an operator WHY a command has
// not arrived. It also decides the right terminal when a TTL elapses: a HELD
// command that lapses never went out (EXPIRED), while a SENT one did and was
// never answered (TIMEOUT) — see ExpireStale. Collapsing them reports a machine
// that was switched off all weekend as "sent, never answered", which is a lie
// about the device rather than a fact about the platform.
//
// 🔴 PARKED EXISTS BECAUSE SENT WAS TELLING THAT EXACT LIE, IN THE ONE CASE THIS
// COMMENT DID NOT ANTICIPATE. The platform decides whether to publish from
// PRESENCE — is the device registered — but only a transport knows REACHABILITY,
// and for a queue-mode device (an LwM2M sleeper) those differ: it is registered
// and asleep. The sweep published, the transport found no live connection, and
// the row stayed SENT. So SENT carried two opposite meanings — "the device has
// it" and "it went nowhere" — and everything downstream assumed the first. That
// one ambiguity produced four separate defects: a cancelled fleet write still
// actuated on the next wake; the cancel reported such rows as beyond recall when
// they were fully recallable; a command that reached nothing expired as TIMEOUT,
// blaming the device; and the drain re-dispatched from SENT without claiming,
// which was the platform's only unclaimed dispatch.
//
// So SENT now means exactly what this comment always said it meant, and PARKED
// carries the other meaning. Note what SENT still does NOT promise: it is
// "dispatched toward a device believed live", not "the device was reached" — an
// MQTT device dropping between the presence read and the publish still lands
// here, because that transport is live-only with no acknowledgment.
//
// The terminal states are SUCCESSFUL / FAILED / TIMEOUT / EXPIRED / CANCELLED.
// No transition is permitted out of a terminal state. CANCELLED is its own
// terminal because cancellation is a different ACTOR, not a different outcome:
// EXPIRED means "the platform ran out of time to send it", CANCELLED means "a
// human or a tenant called it off". These were one value for a long time, which
// is why the docs had to carry the apology "cancelling a command also records
// EXPIRED".
//
// There is deliberately no DELIVERED state. Confirming delivery distinctly from
// a response needs a device- or broker-level acknowledgment, and no such
// transport exists: a device reply lands directly as SUCCESSFUL/FAILED via
// MarkResponse. A DELIVERED state was carried here through the schema, the API
// and the console for a long time with nothing able to emit it, which read as a
// guarantee the platform did not make. If an ack transport is ever built, add
// the state back then — with something that writes it.
type CommandStatus string

const (
	CommandQueued     CommandStatus = "QUEUED"
	CommandHeld       CommandStatus = "HELD"
	CommandSent       CommandStatus = "SENT"
	CommandParked     CommandStatus = "PARKED"
	CommandSuccessful CommandStatus = "SUCCESSFUL"
	CommandTimeout    CommandStatus = "TIMEOUT"
	CommandExpired    CommandStatus = "EXPIRED"
	CommandCancelled  CommandStatus = "CANCELLED"
	CommandFailed     CommandStatus = "FAILED"
)

// terminalStatuses is the ONE definition of "no further transition allowed".
//
// 🔴 Everything that needs the terminal set derives it from here: Terminal()
// below, and terminalStatusStrings() in api.go, which builds the "status NOT IN
// (…)" guard used by both of ExpireStale's writes. Those two used to be independent
// lists, and independent lists of the same thing drift: a state added to one and
// missed in the other produces a row that the fast-path guard treats as finished
// while the SQL guard still lets a sweep overwrite it — no error, no test failure,
// just a cancelled command that silently becomes TIMEOUT.
//
// 🔑 CancelCommand and MarkResponse are NOT on that list any more. Each names the
// states it accepts positively instead, because "not terminal" quietly admitted every
// state nobody had considered — which is how a SENT command became cancellable and how
// a QUEUED one became answerable by a device that had never been sent it.
var terminalStatuses = []CommandStatus{
	CommandSuccessful, CommandFailed,
	CommandTimeout, CommandExpired, CommandCancelled,
}

// nonTerminalStatuses is the complement, in lifecycle order. Declared rather
// than derived so that adding a state forces a decision about which side it
// lands on; Valid() is the two lists joined, so a state omitted from BOTH reads
// as unknown rather than silently defaulting to non-terminal.
var nonTerminalStatuses = []CommandStatus{
	CommandQueued, CommandHeld, CommandSent, CommandParked,
}

// Valid reports whether the status is one of the known lifecycle states.
func (s CommandStatus) Valid() bool {
	for _, known := range nonTerminalStatuses {
		if s == known {
			return true
		}
	}
	return s.Terminal()
}

// Terminal reports whether the status is a terminal state (no further
// transition allowed): SUCCESSFUL / FAILED / TIMEOUT / EXPIRED / CANCELLED.
//
// An UNKNOWN status is deliberately reported non-terminal: a row carrying a
// value this build does not recognise must stay reachable by the sweep rather
// than be frozen forever. (TestCommandStatusTerminal pins that direction.)
func (s CommandStatus) Terminal() bool {
	for _, t := range terminalStatuses {
		if s == t {
			return true
		}
	}
	return false
}

// String returns the status as a string.
func (s CommandStatus) String() string {
	return string(s)
}

// Command is a persisted, lifecycle-tracked command to a device (NOT
// fire-and-forget). It targets a device by its connection token (which also
// addresses the delivery subject); identity is decoupled from device-management.
type Command struct {
	gorm.Model
	rdb.TenantScoped
	rdb.TokenReference
	rdb.MetadataEntity

	DeviceToken string
	// DeviceIncarnation is device-management's row id at validation; NULL is unknown.
	DeviceIncarnation sql.NullInt64
	Name              string
	Payload           *datatypes.JSON
	Status            string
	QueuedTime        time.Time
	SentTime          sql.NullTime
	RespondedTime     sql.NullTime
	ExpiresAt         sql.NullTime
	ResponsePayload   *datatypes.JSON
	Error             sql.NullString

	// Outcome is the class of a FINISHED command (see CommandOutcome), stamped by the write that
	// terminated it and NULL while the command is live. It is stored, not derived from Status and
	// Error, because only the terminating write knows which fact it is recording.
	Outcome sql.NullString

	// BatchId links a command to the CommandBatch that created it; null for a command
	// issued one at a time.
	//
	// It is also what keeps the two TOKEN NAMESPACES apart. A command token is a
	// client-chosen idempotency key, but a batch's commands carry tokens the platform
	// minted, in the same column — so the replay probe keys on `batch_id IS NULL` to avoid
	// answering a client's request with somebody else's actuation.
	//
	// BatchToken is the same link denormalized, and it is what lets the command search
	// filter by batch without a join, since the criteria builder is single-table
	// (CommandSearchCriteria.BatchToken).
	//
	// 🔑 THAT SEARCH IS THE ONLY WAY TO ASK WHAT A BATCH IS DOING NOW. The batch record's
	// Resolved and Accepted are stored facts about the moment it fired, deliberately not
	// live counts — so "how many of those 5,000 have actually been delivered?" is a
	// question only the command rows can answer.
	BatchId    sql.NullInt64
	BatchToken sql.NullString

	// DispatchNonce identifies the CURRENT dispatch attempt. Every write that puts a row into
	// SENT, or keeps it there, stamps a fresh value: the sweep's claim (MarkSent), the wake
	// drain's claim (MarkSentByToken), and the live transport's confirmation immediately
	// before it actuates (ConfirmDispatch, which ROTATES the value on a row already SENT). The
	// published delivery envelope carries the value the sweep stamped.
	//
	// 🔴 IT EXISTS TO MAKE PARKING AT-MOST-ONCE PER DISPATCH, AND WITHOUT IT PARKING WOULD
	// RE-ARM A COMMAND THE DEVICE HAD ALREADY RUN. SENT used to be a one-way door: nothing
	// outside this service could move a row backwards, which is why the drain was allowed to
	// dispatch from it without claiming. ParkClaim opens that door on purpose, and JetStream
	// redelivery then walks through it:
	//
	//	1. the transport parks the row, and its ACK IS LOST;
	//	2. the device wakes; the drain claims PARKED -> SENT and ACTUATES;
	//	3. at AckWait the ORIGINAL message redelivers, finds the device offline again, and a
	//	   park predicated only on `status = 'SENT'` MATCHES the freshly-actuated row;
	//	4. the next wake claims and actuates it a SECOND time.
	//
	// No per-pod cache can cover this: the amplifying case is a leadership failover, which is
	// a cold cache and a whole-fleet re-register storm at the same moment. (The LwM2M
	// transport used to carry such a cache; the live-path confirmation replaced it.)
	//
	// 🔴 THE SAME VALUE IS WHAT MAKES A LATE LIVE DELIVERY HARMLESS. An envelope that arrives
	// after the row was re-armed, or after an earlier copy of it was already confirmed, names
	// a nonce the row no longer carries, so ConfirmDispatch refuses it and the transport
	// discards it instead of actuating.
	//
	// Predicating the park on the nonce it
	// was handed closes it by construction: the stale message names a dispatch that no longer
	// exists, matches zero rows, and is acked as settled.
	//
	// It is NOT a delivery counter and must never be read as one. Comparing two values tells
	// you only "same dispatch" or "not the same dispatch"; nothing orders them.
	DispatchNonce sql.NullString

	// DispatchFailures counts how many times dispatching this command has FAILED — the
	// claim was placed, the publish reported an error, and ReleaseClaim took the row back.
	// It is the bound that lets a command nothing can publish reach a terminal state
	// instead of cycling QUEUED -> SENT -> QUEUED on every sweep tick until its TTL.
	//
	// 🔴 IT COUNTS FAILURES, NOT ATTEMPTS, AND THE DIFFERENCE IS NOT A NAMING PREFERENCE.
	// Counting every claim would fold in the dispatches that went out perfectly well: a
	// queue-mode sleeper is claimed and published on each wake and PARKED again each time
	// it turns out to be asleep, which is the transport working exactly as designed. Such a
	// device would accumulate claims for weeks, and the first genuine publish failure after
	// that would find the count already past the bound and kill the command on a single
	// transient error. So the increment lives on the failure path — ReleaseClaim, and only
	// ReleaseClaim — where it counts the one thing the bound is a bound on. ParkClaim
	// retires a claim too and deliberately does NOT touch this.
	//
	// A successfully delivered command therefore reads zero here, which is the honest
	// answer: nothing about dispatching it failed.
	//
	// 🔴 NOT NULL, DEFAULT 0, in the schema — see NewCommandDispatchFailuresSchema. A
	// nullable counter is the trap that would make this silently inert: NULL + 1 is NULL
	// in SQL, so every increment on a pre-existing row would write NULL back and the bound
	// would never be reached, with no error anywhere.
	DispatchFailures int

	// DispatchAfter is the earliest instant a dispatcher may CLAIM this command: a command
	// that must wait for its device type's maintenance window carries the window's next
	// opening here. NULL means no hold.
	//
	// 🔴 IT IS READ BY THE CLAIM, NOT BY THE SWEEP, AND THAT IS WHY NO TRANSPORT CAN BYPASS
	// IT. The delivery sweep, the LwM2M wake drain and the live confirmation all end in a
	// conditional UPDATE (MarkSent, MarkSentByToken, ConfirmDispatch); each refuses a row
	// whose stamp is in the future. The reads that feed them filter on it too, but only so
	// they do not carry rows they cannot claim — the claim is the authority. A fourth
	// transport that forgot to ask "is the window open?" would still be refused here.
	//
	// The row stays QUEUED while it waits: there is no status for it, so every consumer of
	// the lifecycle (SDKs, dashboards, the batch cancel) is unchanged.
	DispatchAfter sql.NullTime

	// DeliveredTime and DeliveryEvidence record that the device was observed to have the command,
	// and how. Both are NULL until then, and NULL is the true reading of every command that
	// predates them and of every command no channel has evidence for.
	//
	// 🔴 THEY ARE EVIDENCE BESIDE THE STATUS, NOT A STATUS. There is deliberately no DELIVERED
	// state (see CommandStatus): SENT still means "dispatched toward a device", and a terminal
	// state still means what it meant. A command can be SUCCESSFUL with a NULL delivered_time
	// (a transport with no acknowledgement and no evidence beyond the answer), and FAILED with
	// outcome NOT_DELIVERED and a NULL one. The two columns are written together, once, by the
	// first piece of evidence; later evidence never replaces it.
	DeliveredTime    sql.NullTime
	DeliveryEvidence sql.NullString

	// DeliveryMode is NULL for an ordinary two-way command and DeliveryModeOneway for one the
	// device acknowledges and does not answer. MaxAttempts bounds how many times the HTTP pull
	// channel hands the command out before giving up on an acknowledgement; NULL is the platform
	// default. DeliveryAttempts counts the hand-outs, and is NULL for a command no pull ever
	// handed out, which is also how the pull channel recognises its own commands.
	DeliveryMode     sql.NullString
	MaxAttempts      sql.NullInt32
	DeliveryAttempts sql.NullInt32

	// DispatchUntil is when the opening DispatchAfter belongs to CLOSES; the claims refuse the
	// row at or after it. Every window-gated command carries both bounds, including one
	// enqueued while its window was open (DispatchAfter is then already past), so a command
	// that is not claimed before the close waits for the re-stamp pass to move it onto the
	// next opening instead of going out between windows. NULL means no hold.
	DispatchUntil sql.NullTime

	// WindowToken names the maintenance window DispatchAfter came from, so an edit of that
	// window can move the rows still waiting on it. NULL for a command that was never held.
	WindowToken sql.NullString

	// ScopeAnchors are the target device's anchors when the command was enqueued — one
	// "type:token" per tracked relationship, as device-management reports them (ADR-081). A
	// member limited to part of the tenant sees the command when one of them is in its
	// scope; see ScopedBy. Written once, at enqueue, and never rewritten: a command records
	// who owned the device when it was SENT, so a later reassignment does not move it to the
	// new owner. NULL (a row that predates the column, or an enqueue with no validator to
	// ask) is invisible to every scoped member.
	ScopeAnchors rdb.Anchors `gorm:"type:text[]"`

	// The CAUSE columns record why the platform sent the command: the detection that fired and,
	// when the same rule targeted one on that detection, the alarm (NewCommandCauseSchema). Only a
	// service may assert a cause (an automation's command); a person's or a batch's command has
	// none. CauseKind is NULL exactly when there is no cause; the rest are written with it, by the
	// same insert, and never rewritten. See CommandCause for what each one means.
	// ProposalToken is the authoritative proposal link. NULL for all existing enqueue paths.
	ProposalToken      sql.NullString `gorm:"size:64"`
	CauseKind          sql.NullString `gorm:"size:16"`
	CauseRuleId        sql.NullString `gorm:"type:text"`
	CauseDetectionKind sql.NullString `gorm:"size:64"`
	// CauseDetectedAt is canonical UTC RFC 3339 text with nanoseconds, NOT a timestamp: the
	// detection's identity is anchored at nanoseconds and Postgres keeps microseconds.
	CauseDetectedAt sql.NullString `gorm:"size:64"`
	CauseValue      sql.NullFloat64
	CauseAlarmKey   sql.NullString `gorm:"type:text"`
	// CausePositionDerived is true when the rule tests geofence containment. NULL is read as
	// true (withheld from a reader without location:read), failing closed.
	CausePositionDerived sql.NullBool

	// OriginClass is how the command arrived at the platform (a control.Class), derived from the
	// verified token by the insert that wrote it and never rewritten (ADR-088 C1). It is RECORDED,
	// NEVER ENFORCED, and no caller can set it. NULL is a row that predates the column or that a
	// previous-release pod inserted during a rolling upgrade: read it with control.Parse, which
	// reports it unrecorded. BeforeCreate refuses an insert that does not carry a valid class.
	OriginClass   sql.NullString `gorm:"size:16"`
	ControlWriter sql.NullString
	ControlKind   sql.NullString

	// ControlWouldRefuse and ControlGeneration are the CONTROL-ADMISSION EVIDENCE of the command:
	// what device-management's control admission said it would do with this effect when the
	// command was enqueued, and the claim generation that answer was judged at. They are RECORDED,
	// NEVER ENFORCED: nothing in this service reads them to refuse, hold, delay or cancel anything.
	//
	// ControlWouldRefuse is ADMITTED, MANUAL_OVER_HOLD, or the refusal code a later release would
	// give (CONTROL_HOLD, CONTROL_CLAIM). NULL means NO EVIDENCE and nothing else: a row that
	// predates the columns, one a previous-release pod inserted, or an enqueue whose evidence
	// could not be read. The empty string is never written. Both are written once, by the insert,
	// through stampControlEvidence, and are NULL or set together.
	ControlWouldRefuse sql.NullString `gorm:"size:32"`
	ControlGeneration  sql.NullInt64
}

// ScopedBy admits members limited to part of the tenant (ADR-081): they read the commands
// whose ScopeAnchors share an anchor with their scope, and they may CREATE a command — the
// enqueue — only stamped with an anchor in that scope, which core/rdb checks row by row.
// They may not update or delete one: cancel, claim, park and every lifecycle write stay
// refused to them.
func (Command) ScopedBy() rdb.ScopeRule {
	return rdb.AnchorColumn("scope_anchors", rdb.AllowScopedCreate)
}

// DefaultOrder implements rdb.Sortable. Newest-first is the PRODUCT requirement here,
// not merely a determinism fix: the command list backs the batch-command console
// surface, whose dominant use is "I just fired a fleet write — show it to me", and the
// console does no client-side re-sorting (its data table has no sorted row model), so
// server order IS display order.
//
// created_at is not unique — every row of one batch shares a single instant — so token
// ASC carries the totality rule. Both columns are NOT NULL (created_at from gorm.Model,
// token from rdb.TokenReference), so no NULLS placement is needed.
//
// 🔑 THAT SHARED INSTANT IS ENFORCED, NOT ASSUMED, AND THE DIFFERENCE WAS A LIVE DEFECT.
// This comment used to assert it as an obvious fact ("a batch inserts thousands of rows
// inside one clock tick"). It was false: CreateInBatches issues one INSERT per chunk and
// gorm stamps once per STATEMENT, so a 2,500-device batch carried three timestamps and
// read back in reverse chunk order. insertBatchCommands now presets created_at for the
// whole batch, which is what makes the sentence above true. Anything that inserts
// commands in bulk must do the same, or this order silently stops meaning what it says.
//
// Within a batch, token ASC is not an arbitrary tiebreak: batchCommandToken is
// zero-padded on the device's position, so it reproduces ADMITTED order — the order the
// caller gave, and the order a partially-admitted batch honours.
func (Command) DefaultOrder() string {
	return "commands.created_at DESC, commands.token ASC"
}

// CommandCreateRequest carries the data required to issue a command.
type CommandCreateRequest struct {
	Token       string
	DeviceToken string
	Name        string
	Payload     *string
	ExpiresAt   *string
	Metadata    *string
	// DeliveryMode is DeliveryModeOneway for a command the device acknowledges and does not
	// answer. MaxAttempts bounds how many times the HTTP pull channel hands the command out
	// before giving up on an acknowledgement. Both are accepted only for a device on that
	// channel; see requirePullChannel.
	DeliveryMode *string
	MaxAttempts  *int32
	// Cause is why the platform sent the command. Only a SERVICE may supply one (the GraphQL
	// resolver refuses it from anyone else before anything else runs); nil for a person's command.
	Cause      *CommandCauseInput
	SourceUnit *CommandSourceUnitInput
	reissue    *commandReissue
	// handoff is set only for a line of a bulk change; see DecideBulkCommand.
	handoff *bulkCommandHandoff
}

// CommandSourceUnitInput carries the decimal row ID and generation frozen by DETECT.
type CommandSourceUnitInput struct {
	DeviceID   string
	Generation string
}

// CommandCauseInput is the cause an automation (REACT) records on the command it sends.
type CommandCauseInput struct {
	Kind            string
	RuleId          string
	DetectionKind   string
	DetectedAt      string
	Value           *float64
	AlarmKey        *string
	PositionDerived bool
	// TriggeredAt is platform time, never device time; see UnknownUnitMayBind.
	TriggeredAt *string
}

// CommandSearchCriteria is the search criteria for locating commands.
//
// Status and Statuses are independent filters, ANDed like every other criterion
// — a caller supplying both gets the intersection, which for a single-value
// Status either matches or returns nothing. Statuses exists because the states a
// caller cares about are usually a SET (the LwM2M wake drain wants HELD ∪ PARKED:
// the commands withheld because the device was known absent, plus those a transport
// published and handed back on finding nobody there), and expressing that as
// repeated single-status queries costs a round trip per state and cannot be paged
// coherently.
//
// 🔴 SENT IS NOT IN THAT SET, AND THIS NOTE USED TO SAY IT WAS. A sent command is
// at the device; re-dispatching it on the next wake actuates hardware a second
// time. That is the defect PARKED was added to fix — see the status doc above.
//
// An EMPTY Statuses slice is treated as "no status filter", not as "match
// nothing". Both readings are defensible; this one is chosen because a caller
// that builds a status list programmatically and ends up with none of them
// almost always means "I have no preference", and the other reading turns that
// into a silently empty page.
//
// ⚠️ An earlier version of this note justified the choice by claiming gorm
// renders an empty IN as a NULL comparison "whose result is neither", i.e. that
// the behaviour was driver-dependent. Measured, it is not: `status IN ?` with an
// empty slice returns zero rows, deterministically and without error. The choice
// is ours to defend on its own terms, which is what the paragraph above now does.
type CommandSearchCriteria struct {
	rdb.Pagination
	DeviceToken *string
	Status      *string
	Statuses    *[]string
	// BatchToken narrows to the commands one batch created. It is the live view of a
	// fleet write — the batch record itself carries only creation-time counts — so it
	// is what answers "of the 5,000 this batch queued, how many have gone out?" when
	// combined with Status or Statuses.
	BatchToken *string
	// Outcomes narrows to commands that finished in any of these classes (see CommandOutcome).
	// An empty list is ignored, like Statuses.
	Outcomes *[]string
	// StartTime and EndTime (RFC 3339, each optional, both inclusive) keep the commands whose
	// time falls in the range: when the command was sent, or when it was queued if it never was
	// (still queued or held, or expired or cancelled before it went out). That is the instant a
	// chart marks it at. A value that is not RFC 3339 is an error. Backed, for one device, by
	// idx_commands_device_time.
	StartTime *string
	EndTime   *string
}

// CommandSearchResults wraps a page of commands.
type CommandSearchResults struct {
	Results    []Command
	Pagination rdb.SearchResultsPagination
}
