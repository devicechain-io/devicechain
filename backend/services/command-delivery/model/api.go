// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"

	"github.com/devicechain-io/dc-command-delivery/config"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"github.com/google/uuid"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RejectionCode is the stable, machine-readable classification of an enqueue
// rejection. It is the field a caller BRANCHES on; Reason is prose for a person and
// its wording is free to change without the meaning changing.
//
// 🔴 THE SET IS NOT CLOSED HERE. The codes below are the ones command-delivery
// itself produces; a rejection from device-management's enqueue gate (the owner of
// the device and the command vocabulary) is relayed with ITS code unchanged —
// DEVICE_NOT_FOUND, COMMAND_NOT_IN_VOCABULARY, PAYLOAD_SCHEMA_VIOLATION today. They
// are deliberately NOT re-declared here: two constant sets naming one enum drift the
// day the owner adds a case, and the drift is silent — a relayed code would keep
// working while the copy claiming to enumerate it quietly went stale.
type RejectionCode string

// MaxCommandNameLength is the longest command name accepted. Names are vocabulary keys
// (a handful of characters in practice); the bound keeps a request from storing and
// logging an arbitrarily long one.
const MaxCommandNameLength = 128

// validateCommandInputBounds refuses a command whose name, payload or metadata is over
// its size bound, with a coded rejection. It runs before the JSON validity checks so an
// oversized value is reported as too large, not parsed first.
func validateCommandInputBounds(name string, payload, metadata *string) error {
	if len(name) > MaxCommandNameLength {
		return rejected(RejectNameTooLong, "command name is %d bytes; the most allowed is %d",
			len(name), MaxCommandNameLength)
	}
	if payload != nil && len(*payload) > rdb.MaxJSONInputBytes {
		return rejected(RejectPayloadTooLarge, "command payload is %d bytes; the most allowed is %d",
			len(*payload), rdb.MaxJSONInputBytes)
	}
	if metadata != nil && len(*metadata) > rdb.MaxJSONInputBytes {
		return rejected(RejectMetadataTooLarge, "command metadata is %d bytes; the most allowed is %d",
			len(*metadata), rdb.MaxJSONInputBytes)
	}
	return nil
}

const (
	// RejectPayloadNotJSON: the payload is not well-formed JSON. Caught locally,
	// before the remote gate, because a malformed body would otherwise be persisted
	// as NULL and delivered as a command stripped of its arguments.
	RejectPayloadNotJSON RejectionCode = "PAYLOAD_NOT_JSON"
	// RejectMetadataNotJSON: the metadata blob is not well-formed JSON.
	RejectMetadataNotJSON RejectionCode = "METADATA_NOT_JSON"
	// RejectPayloadTooLarge / RejectMetadataTooLarge: the payload or metadata string is
	// over rdb.MaxJSONInputBytes. Refused rather than truncated.
	RejectPayloadTooLarge  RejectionCode = "PAYLOAD_TOO_LARGE"
	RejectMetadataTooLarge RejectionCode = "METADATA_TOO_LARGE"
	// RejectNameTooLong: the command name is over MaxCommandNameLength.
	RejectNameTooLong RejectionCode = "COMMAND_NAME_TOO_LONG"
	// RejectExpiresAtInvalid: expiresAt is not an RFC3339 timestamp.
	RejectExpiresAtInvalid RejectionCode = "EXPIRES_AT_INVALID"
	// RejectHeldCeilingExceeded: the tenant already holds its ceiling of withheld
	// (HELD) commands, so this enqueue would grow a backlog that is already at its
	// bound.
	//
	// 🔴 IT IS THE ONE REJECTION HERE THAT IS TEMPORARY. Every other code says the
	// request is wrong and will still be wrong on the next attempt; this one says
	// the tenant is full RIGHT NOW, and it clears itself as the fleet comes back
	// online and the holds drain. A caller that retries this is doing the correct
	// thing, which is exactly why it must be distinguishable from the others.
	RejectHeldCeilingExceeded RejectionCode = "HELD_CEILING_EXCEEDED"
	// RejectUnclassified: a rejection arrived from the enqueue gate carrying no
	// code. It is a real rejection (the verdict said no) that this build cannot
	// classify, so it is passed on as such rather than being dressed up as one of
	// the codes above.
	RejectUnclassified RejectionCode = "COMMAND_REJECTED"
)

// EnqueueRejected reports that a command may not be enqueued, and why. It is a
// distinct type from a transport failure so CreateCommand can relay a rejection to
// the API client verbatim (it names only tenant-visible things — the device token,
// the command key, the offending parameter) while a failure to *perform* the check
// stays sanitized.
type EnqueueRejected struct {
	// Code classifies the rejection for a machine (see RejectionCode).
	Code RejectionCode
	// Reason explains it for a person, in client-safe terms.
	Reason string
}

func (e *EnqueueRejected) Error() string { return e.Reason }

// rejected builds a rejection with a client-safe reason. The code is positional so
// that adding a rejection forces a decision about how a caller classifies it.
func rejected(code RejectionCode, format string, args ...any) *EnqueueRejected {
	return &EnqueueRejected{Code: code, Reason: fmt.Sprintf(format, args...)}
}

// payloadBytes renders an optional payload for validation. A nil payload and an
// explicit JSON null are the same thing to the validator (a command carrying no
// arguments), which is why the absent case is nil rather than an empty-but-present
// document — the schema validator treats both as "no arguments supplied" and
// rejects only if a required parameter is declared.
func payloadBytes(payload *string) []byte {
	if payload == nil {
		return nil
	}
	return []byte(*payload)
}

// CommandEnqueueValidator gates CreateCommand on device-management's answer to
// "may this command be enqueued to this device?" — the single ADR-043 decision 3
// enqueue gate. It resolves device → its profile's active PUBLISHED command
// vocabulary → the definition for the command key, and validates the payload
// against that definition's parameter schema, so it answers all three of decision
// 3's rejections at once: a non-existent device, an unknown command key, and a
// payload that violates the schema.
//
// It is dependency-inverted — the model depends only on this narrow interface,
// never on the sync-call machinery (svcclient) — mirroring device-management's
// DetectionRuleValidator seam. Validation lives at the OWNER of the vocabulary
// rather than here so the parameter-schema validator has exactly one
// implementation; shipping the schema across the module boundary to re-validate it
// here would guarantee the two copies drift.
//
// A nil validator (unconfigured service secret) skips the gate, preserving the
// prior enqueue-anything behavior; command-delivery logs the disabled mode loudly
// at startup.
//
// Returns *EnqueueRejected when the command is invalid, a plain error when the
// check could not be performed (which the caller must fail closed on).
//
// It also returns the device's scope anchors (ADR-081), the stamp the command is written
// with: nil when the device does not exist, empty when nothing owns it. They are returned
// alongside the device incarnation (zero when unknown). Anchors are returned beside
// a rejection as well, because CreateCommand decides a scoped member's right to
// the device before it relays anything the gate said about it.
type CommandEnqueueValidator interface {
	ValidateEnqueue(ctx context.Context, deviceToken string, commandKey string, payload []byte) (anchors []string, incarnation uint64, err error)
}

// HeldCommandCeilingResolver reads a tenant's RESOLVED ceiling on withheld (HELD)
// commands — the per-tenant override, else the tenant's tier, else the platform
// default, folded into one number by whoever implements this.
//
// It is a narrow READ seam, mirroring how event-sources consumes
// governance.ShedPriorityResolver: this package depends on the question, never on
// the machinery that answers it (a service-token client, a cache, user-management's
// governance query), so the ceiling can be exercised here with a two-line stub.
//
// Resolve returns the ceiling in force for the tenant, without blocking. It carries no
// "was this actually fetched?" bool — deliberately, and unlike the shed-priority
// resolver it otherwise mirrors: a shed BAND served from a cold cache is a wrong action
// waiting to happen (it sheds a premium tenant), whereas a ceiling served from a cold
// cache is a live bound in its own right. There is nothing here for a caller to hold
// off on, and holding off would mean admitting an UNBOUNDED backlog while the cache
// warms — the one outcome this must never produce.
//
// 🔴 A non-positive answer — or no resolver at all — means the PLATFORM DEFAULT, and
// never unlimited. An absent bound that reads as "no bound" is how a governance ceiling
// silently stops governing, and it stops precisely when the authority carrying it is
// unreachable.
type HeldCommandCeilingResolver interface {
	Resolve(tenant string) int
}

type Api struct {
	OwnerTransport *controljournal.OwnerTransport
	// DispatchGate is the store the owner listener serves the signed gate through; nil until a
	// build with the dispatch authority installs it.
	DispatchGate    *DispatchStore
	PlacementMirror controljournal.PlacementMirror
	shadow          *shadowSender

	Dispatch *DispatchStore
	// dispatchScanRotation orders each tenant's questions in the general evidence scan.
	dispatchScanRotation *scanRotation
	// beforeBatchCancelCommit, when set by a test, runs inside CancelCommandBatch's
	// transaction after its last pass, while every row it locked is still held.
	beforeBatchCancelCommit func()
	AgentDecider            actiongate.Decider
	CommandProposalsEnabled bool
	ProposalTargets         ProposalTargetReader
	KillFeed                *KillFeed
	beforeFenceForTest      func(*gorm.DB) error
	afterFenceForTest       func(*gorm.DB) error
	afterDecisionForTest    func(*gorm.DB) error
	// afterKillProposalsForTest runs inside a kill, after the proposals are locked and before
	// the fence is judged: the window a concurrent re-enable must not slip through.
	afterKillProposalsForTest func()
	// dryRuns bounds command-proposal dry runs per agent client and person (DryRunsPerMinute).
	// A pointer, created on first use (dryRunLimit), so an Api stays copyable.
	dryRuns     *dryRunLimiter
	proposalNow func() time.Time
	RDB         *rdb.RdbManager
	// EnqueueValidator, when set, gates CreateCommand on the target device existing
	// and on the command matching the device profile's published vocabulary.
	EnqueueValidator CommandEnqueueValidator
	// Replacement is deliberately unwired until all writers and owners are
	// qualified. When set, it also performs the ordinary enqueue validation.
	Replacement interface {
		ValidateUnitEnqueue(context.Context, string, string, []byte) (unitswap.ResolvedUnit, error)
	}
	// DeviceAnchors, when set, answers which devices a member limited to part of the tenant
	// owns (ADR-081). Nil refuses every scoped read that needs it — there is no other way to
	// tell — and changes nothing for an unscoped caller.
	DeviceAnchors DeviceAnchorLookup
	// BatchValidator is EnqueueValidator's fleet counterpart, gating CreateCommandBatch.
	// It is a separate interface rather than a method on the same one because the two
	// answer differently shaped questions — one verdict versus a refusal list — and
	// because a batch that fell back to looping the single validator would issue one
	// network round trip per device, which is the cost the batch gate exists to remove.
	BatchValidator BatchEnqueueValidator
	// DispatchScheduler, when set, stamps the maintenance-window hold on a command at enqueue
	// and refuses one whose window opens only after it expires. Nil skips the window gate,
	// as a nil validator skips the vocabulary gate; main.go logs that mode.
	DispatchScheduler DispatchScheduler
	// WindowOpenings, when set, lets the re-stamp pass move waiting commands after their
	// window is edited. Nil leaves stamps where they were written.
	WindowOpenings WindowOpeningResolver
	// CommandImpacts, when set, lets dispatch stamp a command's impact on the message for a
	// transport adapter that gates on it. Nil leaves the stamp off, which an adapter reads as
	// "impact unknown" and fails closed on.
	CommandImpacts CommandImpactResolver
	// GroupTargetResolver, when set, resolves a group-targeted batch to its devices.
	// Nil makes a group target FAIL rather than resolve to nothing: an empty batch would
	// report success for a fleet write that reached nobody.
	GroupTargetResolver GroupTargetResolver
	// SiteResolver, when set, reads devices' installed locations for solar campaign
	// triggers. Nil makes a campaign with a solar trigger fail to plan, loudly: guessing a
	// location would dim lights at an invented dusk.
	SiteResolver SiteResolver
	// campaignNow is the clock the campaign scheduler stamps with (a campaign's creation and
	// enable instants, a claim's time). Nil is time.Now; a test sets it to drive time.
	campaignNow func() time.Time
	// campaignBatchCommittedHook lets tests pause the original firing replica before settlement.
	campaignBatchCommittedHook func(*CommandBatch)
	// campaignLog, when set, receives the campaign scheduler's error log in place of the
	// global logger. Nil is the global logger as it stands at each call; a test sets it to
	// observe that log, because writing the global zerolog logger races goroutines the
	// test does not own.
	campaignLog *zerolog.Logger
	// HeldCeilingResolver, when set, supplies the per-tenant held-command ceiling.
	// Nil (the wiring not yet configured, or a unit test) falls back to
	// DefaultHeldCommandCeiling below — never to "unbounded".
	HeldCeilingResolver HeldCommandCeilingResolver
	// DefaultHeldCommandCeiling is the service-configured fallback ceiling, used when
	// no resolver is wired or the tenant is not yet resolved. Zero (an Api built
	// directly by a test) falls back to config.DefaultHeldCommandCeiling, so the
	// bound holds in every configuration — see heldCommandCeiling.
	DefaultHeldCommandCeiling int
	// DeliveryMachineryReserve is the share of the ceiling in force that only a platform
	// service token may draw on, so a fleet write cannot consume the whole ceiling and
	// leave every automated send-command for that tenant refused. Zero (an Api built
	// directly by a test) means the platform reserve, never "no reserve" — see
	// governance.RestrictedCommandLimit, which owns that rule.
	DeliveryMachineryReserve float64
	// DefaultCommandTTL, when positive, is stamped as expires_at on a command whose
	// creator supplies no explicit ExpiresAt (a caller value always wins). It gives
	// every command a terminal horizon instead of leaving it in flight forever, and
	// it bounds the LwM2M queue-mode hold (ADR-075 L4b). Which terminal it reaches
	// depends on how far the command got: one that was never dispatched (QUEUED or
	// HELD) becomes EXPIRED, one that went out unanswered becomes TIMEOUT — see
	// expiredTerminalFor. Zero disables stamping — the pre-config
	// behavior, used by tests that construct the Api directly; production always sets
	// it from CommandDeliveryConfiguration (positive once ApplyDefaults and Validate pass).
	DefaultCommandTTL time.Duration
	// MaxDispatchFailures is how many failed dispatches one command may accumulate before
	// ReleaseClaim drives it to FAILED instead of returning it to the queue.
	//
	// 🔴 ZERO MEANS THE PLATFORM DEFAULT, NEVER ZERO — read it through maxDispatchFailures,
	// never directly, and the reason is sharper here than for the fields above. This struct
	// is built by literal in tests, so a zero is an unset field; taken literally it would
	// make the bound `failures + 1 >= 0`, which is true of the FIRST failure, and every test
	// and every unconfigured binary would fail every command on its first publish error.
	// The harmless-looking value has to land on the default, exactly as it does in
	// ApplyDefaults.
	MaxDispatchFailures int
	// BatchMetrics, when set, counts fleet-write outcomes. Nil is a fully supported
	// state and is what every test gets: the counters are built from a Microservice, and
	// an Api built by literal has none to build them from. Every recorder tolerates a nil
	// receiver — see NewBatchMetrics.
	BatchMetrics *BatchMetrics
	// Nudger, when set, is told which device a freshly created command was queued for,
	// so the delivery path can dispatch it without waiting for the sweep's next tick.
	//
	// 🔴 NIL IS OFF, AND OFF IS A SUPPORTED CONFIGURATION, NOT A DEGRADED ONE. Every
	// command then reaches SENT on the sweep exactly as it did before the nudge existed;
	// the only thing lost is the latency the nudge buys. It is nil in every test that
	// builds an Api by literal, and it is nil in a binary whose processor has not been
	// constructed yet — which is why nudgeDispatch checks rather than assuming.
	//
	// 🔴 IT IS REACHED FROM CreateCommand AND FINAL PROPOSAL APPROVAL. CreateCommandBatch inserts
	// through CreateInBatches (insertBatchCommands) and never through CreateCommand, so a
	// fleet write of 50,000 devices issues NO nudges — see the comment there, which is the
	// standing record of a property that could otherwise change silently.
	Nudger CommandNudger
	// PullChannels, when set, says which devices take their commands over HTTP_PULL. Nil means
	// none does, which is the behaviour before the channel existed: a command that names a
	// delivery option is then refused, because nothing could honour it.
	PullChannels PullChannelResolver
	// ControlEvidence, when set, is asked what control admission would say about each command
	// this service is about to create, and the answer is recorded on the command row. Nil records
	// no evidence and changes nothing else. Whatever it answers, and however it fails, no
	// enqueue is refused and no dispatch is altered: see control_evidence.go.
	ControlEvidence     ControlEvidenceReader
	ControlFloorTenants func(context.Context) ([]string, error)
	// ControlEvidenceMetrics, when set, counts what the evidence reads came back with. Nil is a
	// fully supported state, as for BatchMetrics.
	ControlEvidenceMetrics *ControlEvidenceMetrics
	ControlJournal         *controljournal.Journal
	interlocks             controljournal.InterlockSource
	dispatchFloor          *dispatchFloor
	afterPullSelection     func() // isolated race fixture
	commandBoundary        func(*controljournal.Row, control.Activation, control.PolicyStamp) control.Action
	// Only the isolated protocol fixtures exercise sites outside MQTT.
	qualifyAdapterSites    bool
	controlBoundaryAdapter func(control.Mode, control.Decision) control.Action
	// ServiceWriter is this service's own writer reference ("service:<subject>"), named as the
	// writer of the effects it initiates itself: a campaign's scheduled commands. Empty names
	// nobody.
	ServiceWriter string
	// controlEvidenceCallTimeout and controlEvidenceBudget override the bounds on the evidence
	// read; zero means the package constants. Tests shorten them.
	controlEvidenceCallTimeout time.Duration
	controlEvidenceBudget      time.Duration
	// ControlEvidenceNeverHeldTTL is the hard age limit for stamping ADMITTED at generation 0
	// from cached proof that the tenant had no claim head. Refresh eligibility is spread across
	// the last quarter of that window. Zero means the package default, which is what production
	// runs; negative turns the short-circuit off, so that every question is asked. It is not a
	// configuration key: the measurement harness and tests set it.
	ControlEvidenceNeverHeldTTL time.Duration
	// neverHeld is what the short-circuit remembers, and controlEvidenceNow its clock (nil is
	// time.Now). NewApi makes it; an Api built by literal has none, remembers nothing and so
	// asks every question.
	neverHeld          *neverHeldTenants
	controlEvidenceNow func() time.Time
	// dispatchNow is the re-verdict worker's clock (nil is time.Now). Tests drive its ticks.
	dispatchNow func() time.Time
	// dispatchBudget replaces dispatchPriorityBudget for the enforcing verdict pass; zero means
	// that constant. A test of the order of the turns sets it, so that no deadline plays a part.
	dispatchBudget time.Duration
	// dispatchCleanup replaces dispatchFloorWriteTime for the stale-verdict cleanup of one tick;
	// zero means the constant. Only tests set it, on a slow machine.
	dispatchCleanup time.Duration
	// floorLockWait replaces dispatchFloorLockWait; zero means the constant. Only tests set it.
	floorLockWait time.Duration
}

// NewApi creates a new API instance.
func NewApi(rdb *rdb.RdbManager) *Api {
	api := &Api{neverHeld: &neverHeldTenants{}, dispatchFloor: &dispatchFloor{}, dispatchScanRotation: &scanRotation{}}
	api.RDB = rdb
	api.shadow = &shadowSender{}
	return api
}

// CommandDeliveryApi is the interface for the command delivery API (used for
// mocking and dependency injection into the processor).
type CommandDeliveryApi interface {
	EnterShadowSend(context.Context) (context.Context, func(), error)
	CreateCommand(ctx context.Context, request *CommandCreateRequest) (*Command, error)

	// MarkSent claims a command for dispatch, reporting whether THIS caller won it and
	// the dispatch nonce it stamped. Claim before dispatching: a command is a physical
	// actuation. The nonce must be carried in the published envelope so a transport can
	// park THIS dispatch and no other.
	MarkSent(ctx context.Context, id uint) (string, bool, error)
	// ReleaseClaim undoes a claim whose dispatch then failed, counting the failure and
	// clearing sent_time. It reports the status the row landed on as well as whether it
	// moved: QUEUED for another try, or FAILED once the failures reach the bound.
	ReleaseClaim(ctx context.Context, id uint, nonce string) (CommandStatus, bool, error)
	DeferClaim(ctx context.Context, id uint, nonce string) error
	// HoldCommand withholds a queued command whose device is authoritatively absent.
	HoldCommand(ctx context.Context, id uint) (bool, error)
	// MarkUndeliverable fails a queued command whose transport carries no command path.
	MarkUndeliverable(ctx context.Context, id uint, reason string) (bool, error)
	// ReleaseHold returns a withheld command to QUEUED for the sweep to reconsider.
	ReleaseHold(ctx context.Context, id uint) (bool, error)
	// ReleaseHeldForDevice returns one device's withheld commands to QUEUED — the wake.
	ReleaseHeldForDevice(ctx context.Context, deviceToken string) (int64, error)
	// HeldCommands walks the withheld set a bounded page at a time.
	HeldCommands(ctx context.Context, afterId uint, limit int) ([]*Command, uint, error)
	// TryReconcileLock serializes the hold-reconcile pass across replicas.
	TryReconcileLock(ctx context.Context, fn func() error) (bool, error)
	// TryStrandedLock serializes the stranded-SENT reconcile pass across replicas.
	TryStrandedLock(ctx context.Context, fn func() error) (bool, error)
	// ParkClaim retires a claimed command whose transport could not reach the device,
	// naming the dispatch it observed so it cannot retire a newer one. It reports the
	// status the row landed on as well as whether it moved.
	ParkClaim(ctx context.Context, token, nonce string) (CommandStatus, bool, error)
	ParkStranded(ctx context.Context, cmd *Command) (CommandStatus, bool, error)
	// StrandedSentCommands walks the commands stuck in SENT past the grace horizon.
	StrandedSentCommands(ctx context.Context, cursor StrandedCursor, olderThan time.Time,
		limit int) ([]*Command, StrandedCursor, error)
	// MarkSentByToken claims a command by token for a dispatcher that delivers it over its
	// own session, returning the dispatch nonce it stamped so that dispatcher can name the
	// dispatch when it reports the outcome.
	MarkSentByToken(ctx context.Context, token string) (string, bool, error)
	// MarkResponse records a device's answer against the dispatch it names. The nonce is
	// the device's evidence that it actually received that dispatch; an answer carrying
	// none is refused.
	MarkResponse(ctx context.Context, commandToken, responder, dispatchNonce string, success bool, reach Reach,
		payload *string, errMsg *string) (*Command, error)
	CancelCommand(ctx context.Context, token string) (*Command, error)
	ExpireStale(ctx context.Context, now time.Time) (int64, map[string]int64, error)

	CommandsById(ctx context.Context, ids []uint) ([]*Command, error)
	CommandsByToken(ctx context.Context, tokens []string) ([]*Command, error)
	Commands(ctx context.Context, criteria CommandSearchCriteria) (*CommandSearchResults, error)
	PendingCommands(ctx context.Context) ([]*Command, error)
	// QueuedCommandsForDevice reads the front of one device's QUEUED backlog, oldest
	// first — the dispatch nudge's read.
	QueuedCommandsForDevice(ctx context.Context, deviceToken string, limit int) ([]*Command, error)
	// TrySweepLock serializes the expiry + redelivery sweep across replicas.
	TrySweepLock(ctx context.Context, fn func() error) (bool, error)
}

// CreateCommand persists a new command in the QUEUED state.
//
// Rejections are returned as *EnqueueRejected (a typed verdict the GraphQL layer
// turns into a rejection payload); a plain error means the enqueue could not be
// DECIDED — a DB failure, or an enqueue gate that could not be reached. The two are
// never collapsed: a rejection is the caller's fault and is relayed verbatim, while
// an availability failure is sanitized, because the alternative tells a tenant
// client "your command is invalid" during an outage and sends them chasing a correct
// payload, and leaks in-cluster topology while doing it.
func (api *Api) CreateCommand(ctx context.Context, request *CommandCreateRequest) (*Command, error) {
	// 🔴 THE REPLAY LOOKUP COMES FIRST — before the ceiling, before the enqueue gate,
	// before every local check. A token that already names a live command in this
	// tenant is a REPLAY: the row exists, this call will create nothing, and the
	// answer is that row.
	//
	// The ordering is not an optimization, it is a correctness requirement. REACT's
	// send-command derives a DETERMINISTIC token per (detection, action) precisely so
	// its at-least-once redelivery collapses here, which makes replays a NORMAL path
	// rather than an edge case. Anything that can say no in front of this lookup says
	// no to a call that would have created no row at all: at the held-command ceiling,
	// every REACT retry for a tenant would be refused for a reason that is not true of
	// it, and the tenant's already-enqueued commands would look like new pressure they
	// are not.
	//
	// It needs no transaction and no lock. The insert below is ON CONFLICT DO NOTHING
	// on the partial unique (tenant_id, token) index, so a row created between this
	// read and that write still collapses to the same replay answer via
	// RowsAffected==0. That same index serves this lookup, so the cost is one indexed
	// read on a path that already does several.
	existing, replay, err := api.commandReplay(ctx, request)
	if err != nil {
		// A real read failure. Fail rather than fall through: falling through would
		// re-attempt the insert blind and turn a transient DB blip into a rejection.
		return nil, err
	}
	if replay {
		return existing, nil
	}
	var predecessor *Command
	var oldUnit CommandUnit
	if request.reissue != nil {
		predecessor, oldUnit, err = api.prepareReissue(ctx, request)
		if err != nil {
			return nil, err
		}
	}

	// An instance-wide service presents the tenant in the authenticated request context.
	// Bind its claims before the unitswap gate checks that tenant under the write lock.
	automation := false
	if api.Replacement != nil {
		claims, _ := auth.ClaimsFromContext(ctx)
		service := claims != nil && claims.TokenType == auth.TokenTypeService
		automation = request.SourceUnit != nil || request.Cause != nil || service && claims.Username == "event-processing"
		if automation && service && claims.Tenant == "" {
			bound := *claims
			bound.Tenant, _ = core.TenantFromContext(ctx)
			ctx = auth.WithClaims(ctx, &bound)
		}
	}

	// Reject a malformed JSON payload here, with a code, rather than letting it reach the
	// column helper — which would deliver a command stripped of its arguments. Same for the
	// metadata blob. This guard predates rdb.JSONInputOf returning an error and is no longer
	// the only thing standing between a bad payload and the column, but it is still the
	// layer that names WHICH rejection it is, and it runs before the remote verification
	// below rather than after it.
	if err := validateCommandInputBounds(request.Name, request.Payload, request.Metadata); err != nil {
		return nil, err
	}
	// The cause is checked with the other local bounds. Who may supply one is the resolver's
	// decision (only a service), made before this call.
	var cause storedCause
	if request.Cause != nil {
		if cause, err = validCause(ctx, request.Cause); err != nil {
			return nil, err
		}
	}
	if err := validateDeliveryOptions(request.DeliveryMode, request.MaxAttempts); err != nil {
		return nil, err
	}
	if request.Payload != nil && !json.Valid([]byte(*request.Payload)) {
		return nil, rejected(RejectPayloadNotJSON, "command payload is not valid JSON")
	}
	if request.Metadata != nil && !json.Valid([]byte(*request.Metadata)) {
		return nil, rejected(RejectMetadataNotJSON, "command metadata is not valid JSON")
	}

	// Parse the optional TTL (RFC3339) — a cheap local check done before the remote
	// verification below, so a malformed request fails without a wasted round trip.
	var expiresAt sql.NullTime
	if request.ExpiresAt != nil {
		parsed, err := time.Parse(time.RFC3339, *request.ExpiresAt)
		if err != nil {
			// The offending value is the caller's own input, so echoing it is
			// client-safe and is the only way they can see what was wrong with it.
			return nil, rejected(RejectExpiresAtInvalid,
				"expiresAt %q is not an RFC3339 timestamp", *request.ExpiresAt)
		}
		expiresAt = sql.NullTime{Time: parsed, Valid: true}
	} else if api.DefaultCommandTTL > 0 {
		// No explicit TTL: stamp the platform default so the command still reaches a
		// terminal state (ExpireStale → TIMEOUT) instead of sitting in SENT forever. A
		// caller-supplied ExpiresAt above always wins; this only fills the absent case.
		expiresAt = sql.NullTime{Time: time.Now().Add(api.DefaultCommandTTL), Valid: true}
	}

	// Gate the enqueue on device-management, the authoritative owner of both the
	// device and the command vocabulary (ADR-043 decision 3): the target device must
	// exist, the command must be one its profile's PUBLISHED version declares, and
	// the payload must satisfy that command's parameter schema. This is a read-time
	// invariant check (is it valid *now*?), the case the async projection can't
	// answer, so it is the sanctioned sync-call use (ADR-044 decision rule). When no
	// validator is wired (service secret unconfigured) the gate is skipped.
	//
	// The two outcomes are deliberately NOT collapsed. A rejection is the client's
	// fault and is relayed verbatim — now WITH the gate's own code, so a machine
	// caller can classify it — so the caller can fix the command. A failure to
	// perform the check (device-management unreachable) fails closed — a ghost or
	// unvalidated command is never persisted — but the detail is logged, not
	// returned, and it stays a plain ERROR rather than becoming a coded rejection,
	// so the tenant API client learns neither the in-cluster topology nor a verdict
	// nobody actually reached. Were these collapsed, an outage would read to the
	// client as "your command is invalid" and send them chasing a correct payload.
	//
	// 🔴 FOR A MEMBER LIMITED TO PART OF THE TENANT (ADR-081) THE DEVICE'S OWNERSHIP IS
	// DECIDED FIRST, BEFORE ANY VERDICT IS RELAYED. A device outside the member's scope is
	// answered exactly as a device that does not exist — same code, same words — whatever
	// the gate said about it: relaying "not in vocabulary" or "disabled" for another
	// customer's device would confirm it exists and describe it. Ownership is CURRENT
	// ownership, read from device-management on this request, not whatever was true when
	// some earlier command was stamped.
	scope, _ := auth.ScopeFromContext(ctx)
	var anchors []string
	var incarnation uint64
	// Whether the gate below answered that the device exists: past it, with a validator wired,
	// it did. Evidence may be stamped without asking only for such a device.
	var unit unitswap.ResolvedUnit
	confirmed := api.EnqueueValidator != nil || api.Replacement != nil
	if confirmed {
		if api.Replacement != nil {
			unit, err = api.Replacement.ValidateUnitEnqueue(ctx, request.DeviceToken, request.Name, payloadBytes(request.Payload))
			anchors, incarnation = unit.Anchors, uint64(unit.DeviceID)
		} else {
			anchors, incarnation, err = api.EnqueueValidator.ValidateEnqueue(ctx, request.DeviceToken, request.Name, payloadBytes(request.Payload))
		}
		var verdict *EnqueueRejected
		isVerdict := errors.As(err, &verdict)
		if (err == nil || isVerdict) && !inScope(scope, anchors) {
			return nil, rejected(RejectDeviceNotFound, "cannot enqueue command: device %q does not exist", request.DeviceToken)
		}
		if automation && (err == nil || isVerdict && unit.DeviceID != 0) {
			source := request.SourceUnit
			bound := source != nil && source.DeviceID == strconv.FormatUint(uint64(unit.DeviceID), 10) &&
				source.Generation == strconv.FormatUint(uint64(unit.Generation), 10)
			if source != nil && source.DeviceID == unknownSourceUnit {
				claims, _ := auth.ClaimsFromContext(ctx)
				bound = claims != nil && claims.TokenType == auth.TokenTypeService &&
					claims.Username == "event-processing" && request.Cause != nil && unknownUnitMayBind(unit, request.Cause)
			}
			if !bound {
				return nil, rejected(RejectDeviceReplaced, "the automation is not bound to the current physical unit")
			}
		}
		switch {
		case isVerdict:
			// Relay the OWNER's code rather than re-deriving one here: this service
			// does not know why the vocabulary said no, and a second classification
			// built from the reason string would be a parse of prose. An uncoded
			// rejection is still a rejection, marked as unclassified rather than
			// guessed at.
			code := verdict.Code
			if code == "" {
				code = RejectUnclassified
			}
			return nil, rejected(code, "cannot enqueue command: %s", verdict.Reason)
		case err != nil:
			log.Error().Err(err).Str("deviceToken", request.DeviceToken).Str("command", request.Name).
				Msg("Command enqueue validation failed; refusing enqueue.")
			return nil, unavailableOr(err, "cannot enqueue command: validation is unavailable")
		}
	} else if scope.IsScoped() {
		// No gate means no anchors: nothing can say whether the member owns the device, and
		// the row could carry no stamp the member could see. Refused rather than written
		// invisible.
		return nil, fmt.Errorf("cannot enqueue command: %w", auth.ErrScopeUnsupported)
	}

	var expected *frozenUnit
	if request.handoff != nil {
		if expected, err = request.handoff.expectedUnit(confirmed, incarnation); err != nil {
			return nil, err
		}
	}

	var reissuedFrom sql.NullInt64
	if predecessor != nil {
		if !isReplacementOf(predecessor, oldUnit, unit.DeviceID, unit.Generation) {
			return nil, rejected(RejectRetryNotEligible, "the command did not target a retired unit of this device")
		}
		reissuedFrom = sql.NullInt64{Int64: int64(predecessor.ID), Valid: true}
	}

	// The maintenance-window gate: a DISRUPTIVE or DESTRUCTIVE command on a device type with
	// a window waits for it. The hold is stamped on the row below and checked by every claim;
	// a command whose window opens only after it expires is refused here instead of being
	// accepted to lapse unsent. Same two-outcome discipline as the gate above: a refusal is
	// relayed, a failure to decide fails closed with a sanitized message.
	hold, err := api.windowHoldFor(ctx, request.DeviceToken, request.Name, expiresAt)
	if err != nil {
		return nil, err
	}
	// Delivery options mean something only on the HTTP pull channel; a device elsewhere is
	// refused rather than given a command that silently ignores them.
	if request.DeliveryMode != nil || request.MaxAttempts != nil {
		if err := api.requirePullChannel(ctx, request.DeviceToken); err != nil {
			return nil, err
		}
	}

	// 🔴 CODED, NOT BARE, EVEN THOUGH THE GUARD ABOVE MAKES THESE UNREACHABLE TODAY. Every
	// client-fault refusal in this service carries a RejectionCode so rejectionCodeOf and
	// recordBatchOutcome can classify it and the documented rejection table stays true. A
	// bare error here would be a trap rather than a bug: the day somebody reads the two
	// checks as duplication and deletes the earlier one, malformed payloads would start
	// producing uncoded errors, PAYLOAD_NOT_JSON would quietly vanish from the metrics, and
	// nothing would fail. Agreeing with the layer above costs one line each.
	metadataJSON, err := rdb.JSONInputOf("metadata", request.Metadata)
	if err != nil {
		return nil, rejected(RejectMetadataNotJSON, "command metadata is not valid JSON")
	}
	payloadJSON, err := rdb.JSONInputOf("payload", request.Payload)
	if err != nil {
		return nil, rejected(RejectPayloadNotJSON, "command payload is not valid JSON")
	}
	// Derived here, after the replay lookup, so a replay returns its first row unchanged.
	// FromClaims raises a cause to SCHEDULE only for a service token, so a person's
	// request that reached the model with a cause still records MANUAL.
	class := control.FromClaims(callerClaims(ctx), request.Cause != nil)
	// Control-admission evidence: asked once every check above has passed and before the
	// transaction below opens, about the same class the row is stamped with. It returns no
	// error and decides nothing; the answer, or its absence, is copied onto the row.
	effect := ControlEffect{Class: class, Kind: control.KindDirect, Writer: callerWriter(ctx)}
	receipt, err := api.beginEnqueue(ctx, effect)
	if err != nil {
		return nil, err
	}
	if receipt != nil {
		ctx, receipt.incarnation = rdb.ObserveTenantIncarnation(ctx)
	}
	evidence := api.controlEvidenceFor(ctx, evidencePathSingle, []string{request.DeviceToken}, request.Name, effect, confirmed, receipt)
	created := &Command{
		TokenReference: rdb.TokenReference{
			Token: request.Token,
		},
		MetadataEntity: rdb.MetadataEntity{
			Metadata: metadataJSON,
		},
		DeviceToken:       request.DeviceToken,
		DeviceIncarnation: nullableIncarnation(incarnation),
		Name:              request.Name,
		Payload:           payloadJSON,
		Status:            CommandQueued.String(),
		QueuedTime:        time.Now(),
		ExpiresAt:         expiresAt,
		// The stamp is the gate's answer as given: nil (no gate, or a device the answer did
		// not name) stays NULL, and an owner-less device is stamped empty — both invisible to
		// every scoped member, and told apart by whoever reads the row.
		ScopeAnchors:  rdb.Anchors(anchors),
		OriginClass:   originClassOf(class),
		ControlWriter: effect.writerValue(),
		ControlKind:   sql.NullString{String: string(effect.Kind), Valid: true},
	}
	if request.DeliveryMode != nil {
		created.DeliveryMode = sql.NullString{String: strings.TrimSpace(*request.DeliveryMode), Valid: true}
	}
	if request.MaxAttempts != nil {
		created.MaxAttempts = sql.NullInt32{Int32: *request.MaxAttempts, Valid: true}
	}
	cause.stamp(created)

	// The held-command ceiling and the insert run in ONE transaction, so the count
	// reads the same state the insert lands in (see heldCommandCeiling for where the
	// number comes from).
	//
	// Idempotent on the client-supplied token (ADR-042 per-tenant unique). ON CONFLICT DO NOTHING
	// (no target ⇒ any unique violation, so it matches the partial (tenant_id, token) index) turns a
	// repeat with an already-live token into a no-op instead of a unique-violation error; the caller
	// then reads back and receives the ORIGINAL command unchanged. This makes createCommand a safe
	// idempotency-key operation: a client — or the REACT dispatcher's at-least-once redelivery
	// (ADR-051 slice 5b), which derives a deterministic token per (detection, action) — can retry
	// with the same token without ever enqueuing a second physical command.
	//
	// 🔴 A SCOPED MEMBER'S INSERT CARRIES NO ON CONFLICT, because core/rdb refuses every
	// scoped upsert: its update arm would reach a row the scope predicate never saw. The
	// replay it would have absorbed is decided instead by a failed insert followed by the
	// same re-probe below — the member's own command is a replay, anyone else's token is
	// TOKEN_IN_USE.
	var conflicted bool
	err = api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := api.checkUndeliveredCeiling(ctx, tx); err != nil {
			return err
		}
		insert := tx
		if !scope.IsScoped() {
			insert = tx.Clauses(clause.OnConflict{DoNothing: true})
		}
		targets := []enqueueTarget{{Command: created, hold: hold, unit: unit, expected: expected, reissuedFrom: reissuedFrom}}
		if _, err := api.admitEnqueue(tx, receipt, targets, nil); err != nil {
			return err
		}
		if err := markCommandEnqueue(tx, receipt, "direct", created.Token); err != nil {
			return err
		}
		stampControlEvidence(created, evidence)
		if err := request.handoff.accept(tx, created.Token); err != nil {
			return err
		}
		result := insert.Create(created)
		if result.Error != nil {
			return result.Error
		}
		conflicted = result.RowsAffected == 0
		if !conflicted {
			return api.bindCommandUnits(tx, targets)
		}
		return nil
	}, api.activationTx(api.RDB.DB(ctx))...)
	// A concurrent winner can commit and the unit can close before we
	// reach the gate. Re-probe that token just as for a scoped conflict.
	staleUnit := api.Replacement != nil && errors.Is(err, unitswap.ErrBlocked)
	if err != nil && (staleUnit || scope.IsScoped() && !isCodedRefusal(err)) {
		taken, probeErr := api.tokenTaken(ctx, request.Token)
		if probeErr != nil || !taken {
			return nil, err
		}
		conflicted = true
	} else if err != nil {
		return nil, retryableEnqueue(err)
	}
	if conflicted {
		// The token was claimed between lookup and insert. Apply the same replay rule:
		// a direct create returns the first write, and a reissue also checks ancestry.
		claimed, found, err := api.commandReplay(ctx, request)
		if err != nil {
			return nil, err
		}
		if found {
			return claimed, nil
		}
		// Nothing a client owns holds the token, yet the insert conflicted — so the row
		// occupying it is one the platform minted for a batch. Refusing is the only honest
		// answer: returning that command would hand this caller a different device's
		// actuation as though it were their own, and silently succeeding would report a
		// command that was never created.
		return nil, rejected(RejectTokenInUse,
			"command token %q is already in use", request.Token)
	}
	// A row was inserted, so this device may have work that can go out now rather than on
	// the sweep's next tick. The nudge decides nothing here: it is handed the DEVICE and
	// the far side re-reads that device's queued backlog under the same gates the sweep
	// applies. It never blocks, never errors, and is dropped under load — see
	// nudgeDispatch and processor.dispatchNudger.
	//
	// 🔴 ITS POSITION IS LOAD-BEARING: THIS IS AFTER THE TRANSACTION COMMITS, NOT INSIDE IT.
	// The worker reads the row back on ANOTHER CONNECTION, so under READ COMMITTED it cannot
	// see an uncommitted insert. Nudging from inside the transaction therefore races the
	// commit: whenever the worker wins, its probe finds nothing, it declines
	// `nothing_queued`, and the command waits for the sweep exactly as if the feature were
	// not there. Nothing errors and nothing logs — the only trace is a decline counter that
	// looks like ordinary contention.
	//
	// ⚠️ NO TEST CATCHES THIS, AND IT IS NOT AN OVERSIGHT. The model suite runs on a single
	// in-memory SQLite connection, which cannot exhibit cross-connection visibility at all,
	// so a move inside the transaction stays green. If this call is ever relocated, the
	// check has to be a live Postgres one.
	api.nudgeDispatch(ctx, created)
	api.journalCommandEnqueue(ctx, receipt, created)
	return created, nil
}

// errEnqueueContended tells a caller that nothing was stored and that the same
// request, with the same token, can be sent again.
var errEnqueueContended = errors.New("the command could not be stored because of a concurrent change, retry it")

// retryableEnqueue names a rolled-back enqueue transaction for what it is: the
// server gave it up for another one, or the guard found control state that moved.
func retryableEnqueue(err error) error {
	if rdb.IsTransactionConflict(err) {
		return fmt.Errorf("%w: %w", errEnqueueContended, err)
	}
	return err
}

// checkUndeliveredCeiling bounds all undelivered rows, including commands still
// queued before a sweep can put them on hold.
//
// It is a count-then-insert, deliberately NOT serialized with a lock, following the
// same reasoning as device-management's geofence-count ceiling: two simultaneous
// enqueues at the limit can both pass, leaving the tenant one over. That is
// tolerated. The ceiling exists to keep an offline fleet's backlog — and the
// unbounded read the delivery sweep performs over it — from growing without end;
// bulk writers serialize their count and insertion under the tenant batch lock.
func (api *Api) checkUndeliveredCeiling(ctx context.Context, tx *gorm.DB) error {
	// The count is tenant-wide even when the writer is a scoped member.
	capacity, err := api.undeliveredHeadroom(ctx, tx.WithContext(tenantWideReadContext(ctx)))
	if err != nil {
		return err
	}
	if capacity.underLimit == 0 {
		return rejected(RejectHeldCeilingExceeded, "%s", undeliveredRefusalReason(capacity.count, capacity.limit, capacity.ceiling))
	}
	return nil
}

// undeliveredRefusalReason explains a ceiling refusal in terms of the limit that ACTUALLY
// applied to this caller.
//
// 🔴 QUOTING THE CEILING WHEN THE RESERVE IS WHAT BOUND YOU IS A LIE THE CALLER CANNOT
// DEBUG: it reports 8,000 outstanding against a limit of 10,000 and refuses anyway. So the
// reserved share is named whenever it is the thing in force — and only then, because for a
// service-token caller no reserve applied and mentioning one would be equally misleading.
func undeliveredRefusalReason(undelivered int64, limit, ceiling int) string {
	const tail = "(commands are released as their devices become reachable, and expire if they do not)"
	if limit < ceiling {
		return fmt.Sprintf("the tenant already has %d commands waiting to be delivered; the limit "+
			"for this caller is %d, because %d of the tenant's ceiling of %d is reserved for command "+
			"delivery %s", undelivered, limit, ceiling-limit, ceiling, tail)
	}
	return fmt.Sprintf("the tenant already has %d commands waiting to be delivered; the limit is %d %s",
		undelivered, limit, tail)
}

// undeliveredStatusStrings is the set the tenant ceiling bounds: commands accepted by
// the platform that have not gone out yet. QUEUED is "not yet gated"; HELD is "gated,
// waiting for the device"; PARKED is "dispatched, found the device unreachable, still
// held". All three are the tenant holding work open, which is the thing being limited.
//
// 🔴 PARKED IS COUNTED FOR THE REASON QUEUED IS COUNTED, AND LEAVING IT OUT WOULD HAVE
// RE-OPENED THE HOLE checkUndeliveredCeiling DESCRIBES ABOVE. That comment's argument is
// that the counted set must be INVARIANT UNDER PROMOTION, or a tenant enqueues freely
// while rows drain out of the count. QUEUED→SENT→PARKED is exactly such a promotion, and
// it completes within a sweep tick for a queue-mode fleet: publish, find the device
// asleep, park. Uncounted, a tenant with a sleeping fleet could fill its ceiling, watch
// the count fall back to zero, and refill — every tick, with nothing but the command TTL
// bounding the backlog.
//
// It was tempting to leave PARKED out on the grounds that SENT is out and PARKED is where
// those rows used to sit. That is the wrong comparator: SENT is excluded because the work
// is no longer the platform's to hold — it is at the device. A parked command is the
// platform's to hold, by definition. Undelivered is undelivered.
//
// 🔴 THIS IS DELIBERATELY A SEPARATE LIST FROM claimableStatusStrings() and
// cancellableStatusStrings(), even where the values overlap. They answer different
// questions — "what does the tenant have outstanding", "what may a dispatcher claim",
// "what may be called off" — and the day a state belongs to one and not the others, a
// shared helper would silently change all of them.
func undeliveredStatusStrings() []string {
	return []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String()}
}

// effectiveUndeliveredLimit is how many undelivered commands THIS CALLER may hold, and
// the ceiling it was derived from. Both paths that bound enqueue — the single-command
// check and the batch headroom — resolve through here, which is the only reason one
// reserve can hold: a reserve enforced on the batch path alone is walked around by a
// client looping createCommand, which is precisely the fleet write it exists to bound.
//
// The split is by TOKEN CLASS, and the distinction already exists in the token rather
// than being invented here: a platform service token (ADR-044's machine tier — REACT's
// send-command sink is the one that matters) may use the whole ceiling. Everything else
// — console, /dash, the SDKs, dcctl, the simulator, and a tenant's own integration — is
// bounded by the ceiling less the reserve.
//
// 🔴 NO CLAIMS MEANS RESTRICTED. An unauthenticated or claims-less context is not a
// machine caller; treating "I could not tell" as machinery would make the reserve
// vanish exactly where identity is least established. On the data plane the handler
// admits only access and service tokens and refuses the rest, and CommandWrite is
// checked before this is ever reached — so the claims-less branch is defence in depth
// rather than a live path, which is exactly why it needs a test of its own.
//
// ⚠️ The single-command path counts without a lock (see checkUndeliveredCeiling), so
// concurrent restricted enqueues at the boundary can each pass and nibble a few rows
// into the reserved share — the same one-over race the ceiling has always tolerated,
// now also present at this boundary. Batches cannot: they take the per-tenant advisory
// lock first.
func (api *Api) effectiveUndeliveredLimit(ctx context.Context) (limit int, ceiling int) {
	ceiling = api.heldCommandCeiling(ctx)
	if claims, ok := auth.ClaimsFromContext(ctx); ok && claims.TokenType == auth.TokenTypeService {
		return ceiling, ceiling
	}
	return governance.RestrictedCommandLimit(ceiling, api.DeliveryMachineryReserve), ceiling
}

// heldCommandCeiling resolves the ceiling in force for the calling tenant: the
// resolver's answer (per-tenant override → tier → platform default, folded upstream)
// when one is wired and the tenant is known, else this service's configured default,
// else the compiled-in platform default.
//
// 🔴 EVERY FALLBACK LANDS ON A NUMBER. A missing resolver, an unresolved tenant, a
// zero from either of them: all mean the PLATFORM DEFAULT, never unlimited. A
// governance ceiling whose absent value reads as "no ceiling" stops governing exactly
// when its authority is unreachable — the moment it is most needed.
func (api *Api) heldCommandCeiling(ctx context.Context) int {
	if api.HeldCeilingResolver != nil {
		if tenant, ok := core.TenantFromContext(ctx); ok {
			// A non-positive answer is not honoured. Zero would mean "this tenant may hold
			// nothing", which is an outage for every tenant on the instance rather than a
			// tighter bound — the inversion of fail-open, and the reverse of the mistake
			// the unlimited reading makes.
			if resolved := api.HeldCeilingResolver.Resolve(tenant); resolved > 0 {
				return resolved
			}
		}
	}
	if api.DefaultHeldCommandCeiling > 0 {
		return api.DefaultHeldCommandCeiling
	}
	return config.DefaultHeldCommandCeiling
}

// liveCommandByToken is the REPLAY PROBE: it reports whether this tenant already holds a live
// command under the token, without treating "no" as a failure.
//
// It is a Find with a limit rather than a First, and the difference is not stylistic. First returns
// gorm.ErrRecordNotFound for a miss, which gorm LOGS at error level — and on this path a miss is
// the common case (every first-time enqueue), so First would emit an error log line per command
// issued, teaching an operator to ignore the one that matters. Find reports the miss as
// RowsAffected==0, which is what it is: an answer, not a fault.
//
// 🔴 IT DELIBERATELY IGNORES BATCH-CREATED COMMANDS, and that is a correctness requirement
// rather than a filter. A command token is a CLIENT-CHOSEN idempotency key, but a batch's
// commands carry tokens the PLATFORM minted — two namespaces in one column. Without this
// predicate, a client issuing a command under a token the batch minter happened to produce
// got back somebody else's command, for a different device and a different command name,
// reported as a successful idempotent replay with nothing created and no error. The minter's
// output is predictable, so that was reachable by accident and not only by an attacker.
//
// Excluding them here means such a token instead falls through to the insert, where the
// (tenant_id, token) unique index refuses it — a refusal the caller can see and act on,
// which is the honest answer to "that name is taken".
func (api *Api) liveCommandByToken(ctx context.Context, token string) (*Command, bool, error) {
	found := &Command{}
	result := api.RDB.DB(ctx).Where("token = ? AND batch_id IS NULL", token).Limit(1).Find(found)
	if result.Error != nil {
		return nil, false, result.Error
	}
	if result.RowsAffected == 0 {
		return nil, false, nil
	}
	return found, true, nil
}

// loadCommand loads a single command by id.
func (api *Api) loadCommand(ctx context.Context, id uint) (*Command, error) {
	return loadCommandOn(api.RDB.DB(ctx), id)
}

func loadCommandOn(db *gorm.DB, id uint) (*Command, error) {
	found := &Command{}
	result := db.First(found, id)
	if result.Error != nil {
		return nil, result.Error
	}
	return found, nil
}

// terminalStatusStrings is the wire form of the terminal states, for a
// "status NOT IN (…)" guard. One definition shared by ExpireStale's writes and by the
// stranded-SENT reconciler, so the set the sweep skips and the set a transition guards
// against can never drift.
//
// 🔑 MarkResponse AND CancelCommand NO LONGER USE IT, and neither should a new
// transition without arguing for it. Both were written as "not terminal" and both were
// wrong for the same reason: a negative guard admits every state nobody thought about,
// so SENT was cancellable and a QUEUED command was answerable purely by default. Each
// now names its own from-set positively (cancellableStatusStrings,
// answerableStatusStrings). This one survives where the question really is "has this row
// finished" rather than "may this particular transition run".
//
// 🔴 It is DERIVED from model.go's terminalStatuses, not typed out again.
// It used to be a second hand-written list beside CommandStatus.Terminal(), and
// two lists of the same set drift on the day a state is added: MarkResponse's
// fast path would treat a row as finished while this guard still let a sweep
// overwrite it, or the reverse. Deriving makes "add a terminal state" a
// one-place edit.
func terminalStatusStrings() []string {
	out := make([]string, 0, len(terminalStatuses))
	for _, s := range terminalStatuses {
		out = append(out, s.String())
	}
	return out
}

// expiredWhere and liveWhere are the TWO HALVES OF ONE PARTITION over a command's
// expiry horizon, and they are declared together so that they can only be changed
// together. For any row at any instant EXACTLY ONE of them matches — that is the
// property TestExpiryPredicatesPartitionEveryRow asserts, and it is the whole reason
// they live side by side rather than being written out at each call site.
//
// 🔴 THEY WERE TWO DEFINITIONS THAT DISAGREED BY ONE INSTANT. The expiry sweep asked
// `expires_at < now` while the LwM2M wake drain dropped a row on `expires_at <= now`,
// so a command sitting exactly on its horizon was in neither set: the drain refused to
// actuate it because it read as expired, and the sweep refused to expire it because it
// read as live. The row was invisible to both until the clock moved past it — which is
// a one-instant window, and therefore the kind of thing that is never reproduced and
// never explained. Making them complements removes the gap by construction.
//
// 🔑 THE BOUNDARY BELONGS TO `live`, NOT TO `expired`: at `expires_at == now` the
// command is still deliverable. That direction is the safe one — a command actuates one
// instant early rather than a horizon being enforced one instant late — and it matches
// the sweep, which is the writer that makes expiry FACT. The drain must not be stricter
// than the thing that does the expiring, or it declines to deliver rows nothing will
// ever expire.
//
// ExpiresAt is nullable (sql.NullTime) and optional: a caller may supply none, in which
// case the configured default TTL is stamped at create — but a zero DefaultCommandTTL
// leaves it NULL, so NULL is a real, reachable state and not just a schema artifact. A
// NULL horizon means "no horizon": never expired, always live. Both predicates spell
// that out rather than leaning on SQL's three-valued logic, since `expires_at < ?`
// against NULL is neither true nor false and would silently drop the row from BOTH
// sides — the exact hole this pair exists to close.
//
// They return (sql, args) rather than taking a *gorm.DB so they compose with the
// conditional-update builders as easily as with the selects, and so a test can assert on
// the predicate itself.
func expiredWhere(now time.Time) (string, []any) {
	return "expires_at IS NOT NULL AND expires_at < ?", []any{now}
}

// liveWhere is expiredWhere's exact complement — see there for the boundary rule and the
// NULL rule, which are the two places this pair is easy to get subtly wrong.
//
// now is a time.Time, or the expression rdb.WallNowExpr returns.
func liveWhere(now any) (string, []any) {
	return "(expires_at IS NULL OR expires_at >= ?)", []any{now}
}

// claimableStatusStrings is the wire form of the states a DISPATCHER may claim a
// command from: QUEUED (never yet considered), HELD (considered, and deliberately
// withheld because the device was absent) and PARKED (dispatched once, and the
// transport found the device unreachable). It is the from-state guard for MarkSent.
//
// 🔴 IT IS NO LONGER THE SWEEP'S SELECTION PREDICATE, AND THE SPLIT IS THE POINT.
// These were one helper while the two sets genuinely coincided, and collapsing them
// then was correct. They have now come apart: the sweep stops scanning HELD (see
// sweepableStatusStrings), while a claim must still accept HELD because the paths that
// release a hold — the LwM2M wake drain, and the wake handler — claim held rows
// directly.
//
// Do NOT re-merge these because they happen to overlap. They answer different questions
// — "what may a dispatcher claim" versus "what does the sweep hand out" — and a shared
// helper would silently move both the day one of them changes. PARKED is the worked
// example: it belongs here, because the wake drain claims a parked row before actuating
// it, and must NEVER reach the sweep, because a sweep that republished parked rows would
// re-publish an offline fleet's whole backlog every tick.
//
// SENT is absent, and that absence is load-bearing in both directions: it makes a claim
// of an already-claimed row lose (RowsAffected 0), which is how two dispatchers racing
// one command settle it, and it means the wake drain can no longer dispatch out of SENT
// without claiming — which was the platform's only unclaimed dispatch.
func claimableStatusStrings() []string {
	return []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String()}
}

// ErrResponderNotCommandOwner is returned when a device publishes a response for a
// command belonging to a DIFFERENT device.
//
// It is a distinct sentinel rather than a generic failure because the two need opposite
// handling and produce opposite conclusions. An ordinary persist failure is transient:
// leave the message unacked and let it retry. This is not retryable at all — the same
// message will be refused forever — so its consumer must ack it and stop.
//
// 🔑 THE SENTINEL IS ALSO WHAT MAKES THE EVENT COUNTABLE. The consumer's shared result
// vocabulary can only call this message "invalid", which is the same label an undecodable
// payload gets — a broken device and a device answering for its neighbours reported as one
// number. Recognising the sentinel is what lets the consumer raise its own
// ResponsesRefused counter alongside, so the two stay tellable apart.
var ErrResponderNotCommandOwner = errors.New("command response came from a device that does not own the command")

// ErrCommandNotAnswerable is returned when a device's OWN answer names the dispatch the
// command is still on, and the command is nevertheless in a state that dispatch cannot
// settle.
//
// 🔴 IT IS NOW THE RESIDUAL, AND IT IS UNREACHABLE ON PURPOSE. Its from-set is every
// non-terminal state and the terminal ones are handled above it, so nothing in today's
// vocabulary lands here. What it exists for is the state SOMEBODY ADDS LATER without
// deciding whether a nonce-matched answer may settle it: that state is absent from
// nonceAnswerableStatusStrings, the write matches nothing, and the answer arrives here
// loudly instead of being written or silently dropped. A residual that can never fire is
// the point of it, not a reason to delete it.
//
// 🔑 IT USED TO NAME THE RELEASED-THEN-ANSWERED CASE, AND THAT CASE HAS MOVED. This
// sentinel was the refusal a device met when its answer reached a command a publish failure
// had returned to the queue — the platform could not tell that answer from one to a
// dispatch it had since issued in its place, so it refused both. The nonce tells them
// apart: the first now SETTLES the command, and only the second is refused, as
// ErrResponseNonceMismatch. Both halves of that are why the nonce is on the return path.
//
// 🔴 IT IS TERMINAL FOR THE MESSAGE, NOT TRANSIENT, and that rule outlives the case it was
// written for. A redelivery meets a row in whatever state has stopped it being settleable,
// and retrying cannot change that state; what retrying CAN do is reach the row after
// something else moved it, and write an answer against a situation nobody checked. Record
// it (a dead letter and a counter) and stop.
var ErrCommandNotAnswerable = errors.New("command response names a command that is not in a state a response can settle")

// ErrResponseMissingNonce is returned when a device's answer carries no dispatch nonce.
//
// 🔴 IT IS A REFUSAL, NOT A DEGRADED ACCEPT, AND THAT IS A DECISION WITH A COST. Accepting
// such an answer on the status predicate alone — the behaviour every response had before the
// nonce reached the return path — leaves the platform unable to tell an answer to the
// dispatch it is holding from an answer to one it released, which is the whole thing the
// nonce exists to establish. A rule that applied only to the clients that happen to echo it
// would be no rule: the case it guards against is precisely a client whose answer arrives
// without the evidence.
//
// The consequence is stated rather than discovered: a device that does not echo the nonce
// cannot settle a command. Every in-tree client echoes it, and command_delivery_responses_
// without_nonce_total counts the ones that do not, so "is anything out there still answering
// blind?" has an answer an operator can read.
//
// Like ErrCommandNotAnswerable it is TERMINAL for the message. The same client will send the
// same envelope on every redelivery, so retrying only burns the delivery budget.
var ErrResponseMissingNonce = errors.New("command response carries no dispatch nonce")

// ErrResponseNonceMismatch is returned when a device's answer names a dispatch the command is
// no longer on.
//
// 🔑 THIS IS THE RELEASED-THEN-ANSWERED CASE SEEN FROM THE OTHER SIDE, and it is the reason
// the nonce is on the return path at all. A publish reports an error, the claim is released,
// the sweep dispatches the command again under a NEW nonce — and the device's answer to the
// FIRST dispatch then arrives. The row is SENT and would satisfy any status predicate, so
// without the nonce that answer settles the second dispatch: the platform records an
// actuation the device has not performed yet, and the real answer to it is dropped as late.
// Naming the dispatch makes the two tellable apart, and this is the refusal.
//
// It is also what a stale answer looks like generally — a redelivery of an old response, a
// device replaying its outbox — and the disposition is the same in every case: record it and
// stop. Retrying cannot make it match, because the row has moved on by construction.
var ErrResponseNonceMismatch = errors.New("command response names a dispatch the command is not on")

// nonceAnswerableStatusStrings is the wire form of the states in which a device's answer may
// settle a command WHEN IT NAMES THE DISPATCH IT IS ANSWERING: every live state.
//
// 🔴 IT IS WIDER THAN answerableStatusStrings, AND THE NONCE IS WHAT PAYS FOR THE WIDTH.
// That set is positive because a status was the only evidence available: a row in QUEUED or
// HELD is one no dispatcher is holding for the device, so an answer to it could not be
// distinguished from a device closing out an actuation that never happened. A nonce is
// evidence of a different kind — it can only have come from an envelope the platform
// published — so a QUEUED row answered under the nonce it was dispatched with was genuinely
// received, and settling it is the correct outcome rather than a widened default. That is
// the case this whole return path exists to close: the command is settled once and not
// dispatched again.
//
// 🔴 IT IS STILL A POSITIVE LIST even though it happens to be every non-terminal state
// today, for the reason its three siblings are: a state added later must be admitted by
// someone deciding to admit it. Written as "not terminal" a new state would be answerable by
// default, which is the exact correction answerableStatusStrings received.
//
// The terminal states are absent because a settled command is settled — a late or duplicate
// answer to one is handled by MarkResponse's fast path, not by a write.
func nonceAnswerableStatusStrings() []string {
	return []string{CommandQueued.String(), CommandHeld.String(),
		CommandSent.String(), CommandParked.String()}
}

// answerableStatusStrings is the wire form of the states in which a DEVICE RESPONSE may
// settle a command: the states a dispatcher has held the row in for that device.
//
// 🔴 IT REPLACED A NEGATIVE GUARD ("status NOT IN (terminal)"), and the difference is
// QUEUED and HELD. Those fell through the old guard by default, so a device could report
// success for a command no transport had ever handed it — closing out an actuation that
// then never happened, with the record saying it did. Naming the set positively means a
// state is answerable because someone decided it is, which is the same correction
// CancelCommand's from-set already received (see cancellableStatusStrings).
//
// 🔑 PARKED IS IN THE SET DELIBERATELY, AND NOT BECAUSE IT IS A DISPATCHED STATE — it is
// not; ParkClaim records that the transport found the device UNREACHABLE, which is why
// expiredTerminalFor maps it to EXPIRED rather than TIMEOUT. It is here because a park
// can land on a row that WAS delivered and actuated: ParkClaim's own note describes a
// park request arriving as a redelivery for a command since claimed and run. Excluding
// PARKED would discard that device's true answer and let a command it really executed
// expire. Admitting it costs nothing now that the responder must own the row.
//
// 🔴 DELIBERATELY ITS OWN LIST, like its three siblings above. It happens to be the
// complement of neither of them, and a shared helper would silently move this set on the
// day a state is added for one of the other questions.
//
// MarkResponseLost stays narrower than MarkResponse even with a matching
// nonce. Losing an answer must never retire live QUEUED or HELD work.
func answerableStatusStrings() []string {
	return []string{CommandSent.String(), CommandParked.String()}
}

// cancellableStatusStrings is the wire form of the states a CANCEL takes to CANCELLED:
// QUEUED, HELD and PARKED — the three that mean "the platform still has it, and nothing
// has reached the device". It is shared by CancelCommand and CancelCommandBatch, which
// now answer the same question.
//
// 🔴 SENT IS ABSENT, AND ITS ABSENCE IS THE DESIGN. A sent command has been published
// toward a device believed live. Driving it to CANCELLED stops no actuation — the
// hardware acts either way — and MarkResponse's terminal fast path then DROPS the
// device's real answer when it arrives. So a "cancel" over sent rows would reboot the
// fleet, discard what each device reported, and leave a record saying the operation was
// called off. The cancel reports those rows as alreadySent, which is true.
//
// 🔑 THIS USED TO BE TWO LISTS, AND THE COMMENT HERE ARGUED AT LENGTH THAT THEY MUST STAY
// APART BECAUSE THEY ANSWERED DIFFERENT QUESTIONS. They did not. The batch cancel took
// QUEUED+HELD while CancelCommand took everything non-terminal, and that divergence was
// not two questions — it was the bug. CancelCommand fell through to SENT because it was
// written as a NEGATIVE guard (status NOT IN terminal), so SENT was included by default
// rather than by decision, and nobody had decided. Merging them is what makes "may this
// be called off?" have one answer.
//
// The earlier version of this comment also claimed the SENT argument covered every sent
// row. It did not: SENT then carried a second meaning — "we published while the device
// was asleep and it went nowhere" — and those rows WERE recallable, so a cancelled fleet
// write still actuated them on the next wake. That second meaning is now PARKED, which is
// why PARKED is in this list. See CommandStatus in model.go.
//
// Do NOT fold undeliveredStatusStrings or claimableStatusStrings in here just because the
// three sets overlap today. Those genuinely do answer different questions — "what counts
// against the backlog ceiling" and "what may a dispatcher claim" — and SENT is the proof:
// it is in none of them for three unrelated reasons.
func cancellableStatusStrings() []string {
	return []string{CommandQueued.String(), CommandHeld.String(), CommandParked.String()}
}

// cancellable is the in-process form of the same question, for a fast path that skips the
// UPDATE when the loaded row is already out of reach.
//
// 🔴 It is DERIVED from cancellableStatusStrings rather than written out again. The fast
// path and the SQL guard answering differently is not a hypothetical: it is the failure the
// terminal-set comment in model.go describes, where one of the pair treats a row as
// finished while the other still lets a write through.
func cancellable(status string) bool {
	for _, s := range cancellableStatusStrings() {
		if status == s {
			return true
		}
	}
	return false
}

// sweepableStatusStrings is the wire form of what the periodic delivery sweep selects:
// QUEUED only.
//
// 🔑 HELD IS DELIBERATELY ABSENT, AND THAT IS THE WHOLE POINT OF THE GATE. Polling for
// "has this device come back yet" asks a question the transports already answer by
// telling us; the sweep only ever scanned held rows because nothing was listening. A
// held backlog is released by the device's return, not by re-reading it every 30
// seconds — which, for a multi-day offline fleet, is the entire backlog loaded and
// iterated by the leader forever.
//
// This is also what keeps the sweep's unbounded read defensible: its selection is once
// again one tick of QUEUED churn, which is what that argument was written for.
func sweepableStatusStrings() []string {
	return []string{CommandQueued.String()}
}

// drainableStatusStrings is the wire form of what a WAKING DEVICE'S BACKLOG lives in:
// HELD (the presence gate withheld it because the device was absent) and PARKED (a
// transport published it and found nobody there). Those are the two ways a command ends
// up waiting on a device to come back, and the wake drain reads exactly their union.
//
// 🔴 QUEUED IS ABSENT, AND ITS ABSENCE IS THE DESIGN. A queued command has not yet been
// through the presence gate, so the sweep still owns it — it will be evaluated on the
// next tick and dispatched over whichever transport the gate picks. Draining it here
// would mean the drain and the sweep both handed the same row to a dispatcher, from two
// different transports, with only the claim to settle it. The drain's job is the rows
// the sweep has deliberately STOPPED looking at.
//
// SENT is absent for the ordinary reason: it is at a device already.
//
// Do NOT fold this into claimableStatusStrings just because a drained row is claimed
// immediately afterwards. That list is QUEUED ∪ HELD ∪ PARKED and answers "what may a
// dispatcher claim"; this one answers "what is waiting for THIS device to return". The
// difference IS the QUEUED row above, and merging them would silently add it.
func drainableStatusStrings() []string {
	return []string{CommandHeld.String(), CommandParked.String()}
}

// MarkSent transitions a command QUEUED/HELD/PARKED -> SENT.
//
// HELD is accepted alongside QUEUED because a hold is released by DISPATCHING it,
// not by first returning it to QUEUED: the release is the same publish the sweep
// performs for a fresh command, and routing it through an extra state would open
// a window in which the row is indistinguishable from one that had never been
// considered. This is also what stops a released hold from being published twice
// — the row leaves the dispatchable set at the moment it is sent.
//
// It is a from-state-predicated conditional UPDATE, not a load-modify-Save: only a
// still-dispatchable row advances, and only the status/sent_time columns are touched. A
// full-row Save would LOSE-UPDATE a response that raced in between the load and the
// write — the sweep publishes BEFORE marking SENT, so a device answering in
// milliseconds can drive the row to SUCCESSFUL (MarkResponse) while this write is
// delayed under load; a Save of the stale QUEUED snapshot would then clobber it back
// to SENT, wiping RespondedTime/ResponsePayload. Nothing recovers it: the sweep selects
// QUEUED rows and nothing returns a SENT row to QUEUED except ReleaseClaim, which the
// dispatcher calls only on its own failed publish — and the response was
// already consumed, so the row sits in SENT until its TTL drags it to TIMEOUT — a week, by
// default, reporting a failure that already succeeded. (It used to be genuinely permanent;
// the platform default TTL now stamps every command that does not carry its own, which
// bounds the lie without making it less of one.) RowsAffected==0 means the row already left
// the dispatchable set (a fast response, a concurrent sweep, a cancel) — a benign
// race, not an error; the current row is returned. (A deleted row surfaces as
// loadCommand's not-found.)
//
// 🔴 IT REFUSES A DISABLED DEVICE'S COMMAND, IN THE UPDATE ITSELF (applyDispatch). A disabled device's queued
// commands are held until it is enabled, and the claim is the one point every dispatch path
// (the sweep, the nudge, the LwM2M wake drain) passes through, so the rule lives here and not in
// each caller. The sweep also checks before it claims, to hold the command rather than leave it
// to fail here every tick; this predicate is what catches a disable that landed in between. A
// refused claim reads as a lost one: false, nothing published. See DeviceGate.
//
// It returns the DISPATCH NONCE it stamped, which the caller must carry in the envelope it
// publishes. That value is what lets a transport park THIS dispatch and no other; see
// Command.DispatchNonce and ParkClaim. On a lost claim there is no dispatch, so there is no
// nonce, and the caller must not publish.
func (api *Api) MarkSent(ctx context.Context, id uint) (string, bool, error) {
	nonce := newDispatchNonce()
	ctx, capture := api.beginDispatchCapture(ctx, time.Now())
	capture.row = []any{"id = ?", id}
	var cmd Command
	cmd.ID = id
	if broker, _ := ctx.Value(lwmBrokerKey{}).(bool); broker {
		capture.provenance = "broker"
	}
	db := api.RDB.DB(ctx)
	if shadow, ok := ctx.Value(shadowDispatchKey{}).(shadowDispatch); ok {
		// The wire may only follow the commit of a claim on the registry's store.
		placement := api.RDB.EvidencePlacementOf(ctx)
		if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested ||
			shadow.api != api || !placement.Known || placement.Group != 0 || db.Dialector.Name() != "postgres" {
			return "", false, errControlDeferred
		}
		capture.shadow = &shadow
	}
	claim := capture.returning(db.Model(&cmd)).
		Where("id = ? AND status IN ?", id, claimableStatusStrings()).Where(gorm.Expr(unrestricted)).
		Where("NOT EXISTS (?)", api.deletedCovers(ctx)).
		Scopes(func(q *gorm.DB) *gorm.DB { return api.withAgentDispatchFence(ctx, q) })
	won, err := api.applyDispatch(claim, map[string]any{
		"status":         CommandSent.String(),
		"dispatch_nonce": sql.NullString{String: nonce, Valid: true},
	}, &capture)
	if err != nil || !won {
		return "", false, err
	}
	route, _ := ctx.Value(dispatchRouteKey{}).(string)
	if route == "" {
		route = "MARK_SENT"
	}
	api.journalDispatch(ctx, &cmd, "", sql.NullString{}, nonce, route, capture)
	return nonce, true, nil
}

// newDispatchNonce mints the identifier for ONE dispatch attempt.
//
// A UUID rather than a counter on purpose: nothing may order two of these. The only
// question a nonce ever answers is "is this the dispatch I was handed?", and a value that
// looked like a sequence would invite a comparison the semantics do not support.
func newDispatchNonce() string {
	return uuid.NewString()
}

// DeferClaim retires only the unpublished winner. An admission deferral
// spends none of the retry budget reserved for marshal and publish failures.
func (api *Api) DeferClaim(ctx context.Context, id uint, nonce string) error {
	if nonce == "" {
		return errControlDeferred
	}
	_, _, err := api.retireClaimCounting(ctx, "id = ? AND dispatch_nonce = ?", []any{id, nonce}, CommandQueued, false)
	return err
}

// ReleaseClaim returns a claimed-but-undispatched command to the queue, clearing the
// sent_time the claim stamped and counting the failed dispatch. It reports the status the
// row landed on and whether this caller's release landed it there.
//
// 🔴 IT IS THE OTHER HALF OF CLAIM-BEFORE-PUBLISH, AND WITHOUT IT THE CLAIM IS A LEAK.
// A dispatcher that claims a row and then fails to publish has produced a row that is
// SENT with a sent_time, invisible to every dispatcher (SENT is not claimable and the
// sweep does not select it), which dies TIMEOUT — "delivered, and the device never
// answered" — for a command that was never sent. That is precisely the lie the whole
// command-state vocabulary exists to stop telling.
//
// 🔑 THE TARGET IS QUEUED, NOT HELD, and the distinction matters. A failed publish says
// nothing about presence: the device was present enough a moment ago for this row to be
// dispatched at all. QUEUED sends it back through the presence gate on the next tick,
// which re-evaluates and either dispatches or holds it. HELD would skip that evaluation
// and park a deliverable command behind a wake that may never come, because the device
// never left.
//
// A lost publish acknowledgement can race a response or a transport confirmation.
// A response leaves SENT, but ConfirmDispatch only rotates the nonce. All three
// writes must still own the original claim, including the cancelled-batch write.
// 🔴 A COMMAND WHOSE BATCH HAS BEEN CANCELLED IS RELEASED TO CANCELLED, NOT TO QUEUED,
// AND WITHOUT THAT THE BATCH CANCEL IS NOT A BRAKE. The sequence is entirely ordinary:
// the sweep claims a batch's command QUEUED->SENT; the cancel arrives, correctly skips
// the row (it is SENT — the platform has handed it over) and reports it as alreadySent;
// the publish then FAILS, and this release returns the row to QUEUED. The next tick
// dispatches it. The device actuates minutes after an operator was told the fleet write
// was stopped — and that row, unlike the ones this design legitimately cannot recall, had
// never gone anywhere.
//
// The exhaustion and requeue writes both check the batch under the same lock
// as ParkClaim. If cancellation won, retireClaim records CANCELLED instead.
//
// 🔴 IT IS ALSO WHERE THE FAILURE IS COUNTED AND WHERE RETRYING STOPS, AND THE RETRY USED TO
// BE UNBOUNDED. A command nothing can publish — an oversized payload, a tenant whose stream
// is gone — was claimed, failed, released and re-queued on every tick, which at the default
// cadence is roughly two futile publishes a minute for the whole seven-day TTL. It did end,
// but it ended on TIMEOUT: "dispatched toward a device believed live, and never answered",
// a statement about hardware that was never sent anything. So this write increments
// dispatch_failures and, once the failures reach the bound, lands the row on FAILED with
// UndispatchableReason instead of QUEUED — the same honest terminal MarkUndeliverable
// reaches, for the same reason it reaches it.
//
// 🔑 THE BOUND IS TESTED IN SQL AS `dispatch_failures + 1 >= bound`, NOT AGAINST A VALUE
// READ EARLIER. The count is only correct at the instant of the write — a concurrent
// dispatcher can have released the same row in between — and a read-then-decide would
// re-introduce the race the from-state predicate exists to remove.
//
// It reports the status the row LANDED on, because the two landings are genuinely different
// events and only this write knows which happened: QUEUED means "we will try again",
// FAILED means "we have stopped trying", and CANCELLED means the batch was called off. The
// caller meters the middle one — it is the whole reason the wedge was invisible.
func (api *Api) ReleaseClaim(ctx context.Context, id uint, nonce string) (CommandStatus, bool, error) {
	if nonce == "" {
		return "", false, nil
	}
	where, args := "id = ? AND dispatch_nonce = ?", []any{id, nonce}

	exhausted := api.releasableClaim(ctx, where, args).
		Where("dispatch_failures + 1 >= ?", api.maxDispatchFailures()).
		Updates(terminalUpdate(CommandFailed, OutcomeNotDelivered, map[string]any{
			"error":             sql.NullString{String: UndispatchableReason, Valid: true},
			"sent_time":         sql.NullTime{},
			"dispatch_failures": gorm.Expr("dispatch_failures + 1"),
		}))
	if exhausted.Error != nil {
		return "", false, exhausted.Error
	}
	if exhausted.RowsAffected == 1 {
		return CommandFailed, true, nil
	}

	return api.retireClaim(ctx, where, args, CommandQueued)
}

// UndispatchableReason is the fixed sentence written into a command's Error column when the
// platform gives up publishing it.
//
// 🔴 IT IS WHAT SEPARATES THE TWO FAILURES AN OPERATOR HAS TO TELL APART, and the status
// alone cannot do it. A command that reaches TIMEOUT was dispatched and went unanswered —
// look at the device. A command that reaches FAILED carrying this sentence never left the
// platform — look at the broker, the payload, or the tenant's stream. The row also carries
// dispatch_failures, so "how many times did we try?" is answerable, and sent_time is NULL,
// because a retired claim sent nothing.
//
// FIXED, NOT INTERPOLATED, for the reason ResponseLostReason is: this column is read by the
// TENANT on its own command, and the underlying publish error's text can name brokers,
// subjects and in-cluster hosts. The count and the cause live where an operator reads them
// — the column beside it, and the service's own logs and counters.
const UndispatchableReason = "The platform could not publish this command to its device, " +
	"and stopped retrying. It was never delivered."

// ParkClaim retires a claimed command whose transport found the device UNREACHABLE, taking
// it SENT -> PARKED so the platform's record says it went nowhere. It reports whether this
// caller's park landed.
//
// 🔴 IT IS PREDICATED ON THE DISPATCH NONCE, AND WITHOUT THAT IT WOULD RE-ARM AN
// ALREADY-ACTUATED COMMAND. The full sequence is in Command.DispatchNonce; the short form is
// that a park request can be a redelivery of a message whose command has since been claimed
// and run, and a park matching on status alone would drag that row back into the
// dispatchable set to be actuated a second time. Matching the nonce means a stale request
// names a dispatch that no longer exists.
//
// 🔑 RowsAffected == 0 IS A BENIGN SUCCESS, NOT A FAILURE, and the caller must treat it as
// settled. It means the row moved on under this park — answered, cancelled, expired, or
// re-claimed by a wake drain. A caller that read it as failure and retried would burn every
// redelivery on a row that is already where it should be.
// It returns the status the row LANDED ON as well as whether it moved. A parked command
// normally lands on PARKED, but a command whose batch has been called off lands on
// CANCELLED instead — and only this write can tell which, because the batch can be
// cancelled between a caller's scan and this update. When nothing moved the status is
// empty; it pairs with moved=false rather than naming a third outcome.
func (api *Api) ParkClaim(ctx context.Context, token, nonce string) (CommandStatus, bool, error) {
	// A two-way pull acknowledgement keeps SENT and the nonce. Check the evidence
	// at the write, since it can arrive after the stranded scan.
	return api.retireClaim(ctx, "token = ? AND dispatch_nonce = ? AND delivered_time IS NULL", []any{token, nonce}, CommandParked)
}

// stopCancelledBatchCommand settles a still-owned SENT command when its batch
// has been called off. The caller's predicate also applies to this terminal write.
func (api *Api) stopCancelledBatchCommand(ctx context.Context, where string, args []any) (bool, error) {
	return api.stopCancelledBatchCommandOn(api.RDB.DB(ctx), where, args, nil)
}

func (api *Api) stopCancelledBatchCommandOn(db *gorm.DB, where string, args []any, unit *unitswap.ResolvedUnit) (bool, error) {
	ctx := db.Statement.Context
	owned := func(db *gorm.DB) *gorm.DB {
		return pullUnitCommands(db.Model(&Command{}), unit).
			Where(where, args...).
			Where("status = ? AND batch_id IN (?)", CommandSent.String(), api.cancelledBatchIds(ctx))
	}
	landing := terminalUpdate(CommandCancelled, OutcomeNotDelivered, map[string]any{"sent_time": sql.NullTime{}})
	if !api.checksControl() {
		stopped := owned(db).Updates(landing)
		return stopped.RowsAffected == 1, stopped.Error
	}
	// NOT_DELIVERED is false while a hand-off is unresolved. A begin locks
	// the command row, so take that lock first: the update's own snapshot could
	// predate a begin it waited for.
	var landed bool
	err := db.Transaction(func(tx *gorm.DB) error {
		// The pull names every command of its device here, not only one.
		var held []uint
		if err := owned(tx).Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Pluck("id", &held).Error; err != nil {
			return err
		}
		var settled int64
		for ids := range slices.Chunk(held, rdb.MaxLookupKeys) {
			stopped := api.withoutOutstanding(ctx, owned(tx).Where("id IN ?", ids)).Updates(landing)
			if stopped.Error != nil {
				return stopped.Error
			}
			settled += stopped.RowsAffected
		}
		landed = settled == 1
		return nil
	})
	return landed && err == nil, err
}

// cancelledBatchIds names the tenant's batches that an operator has called off.
func (api *Api) cancelledBatchIds(ctx context.Context) *gorm.DB {
	return api.RDB.DB(ctx).Model(&CommandBatch{}).
		Select("id").Where("cancelled_at IS NOT NULL")
}

// maxDispatchFailures is the configured bound on failed dispatches, falling back to the
// platform default.
//
// 🔴 A NON-POSITIVE VALUE IS AN UNSET FIELD, NOT AN OPERATOR ASKING FOR ZERO. Taken
// literally a zero bound would make `failures + 1 >= 0` true of the first failure, so every
// Api built by literal — which is every test, and any binary whose wiring is incomplete —
// would fail every command on its first publish error. This is the same direction
// ApplyDefaults takes for the configured value; the fallback exists because the Api can be
// built without it.
func (api *Api) maxDispatchFailures() int {
	if api.MaxDispatchFailures > 0 {
		return api.MaxDispatchFailures
	}
	return config.DefaultMaxDispatchFailures
}

// liveBatch is correlated even on the system sweep. A missing batch or one
// belonging to another tenant cannot authorize a dispatch.
func (api *Api) liveBatch(ctx context.Context) *gorm.DB {
	return api.RDB.DB(ctx).Model(&CommandBatch{}).Select("1").
		Where("id = commands.batch_id AND tenant_id = commands.tenant_id AND cancelled_at IS NULL")
}

// lockedLiveBatch serializes retirement with cancellation.
// On PostgreSQL, FOR SHARE conflicts with CancelCommandBatch's stamp. If the
// stamp wins, the locking read waits and rechecks cancelled_at. If we win,
// cancellation waits for this write and its first pass sees the new state.
func (api *Api) lockedLiveBatch(ctx context.Context) *gorm.DB {
	batch := api.liveBatch(ctx)
	if batch.Dialector.Name() == "postgres" {
		batch = batch.Clauses(clause.Locking{Strength: "SHARE"})
	}
	return batch
}

func (api *Api) releasableClaim(ctx context.Context, where string, args []any) *gorm.DB {
	return api.releasable(api.RDB.DB(ctx), where, args)
}

// releasable is releasableClaim on the caller's transaction.
func (api *Api) releasable(db *gorm.DB, where string, args []any) *gorm.DB {
	return api.withoutOutstanding(db.Statement.Context, api.sentInLiveBatch(db, where, args))
}

func (api *Api) sentInLiveBatch(db *gorm.DB, where string, args []any) *gorm.DB {
	return db.Model(&Command{}).
		Where(where, args...).
		Where("status = ?", CommandSent.String()).
		Where("(batch_id IS NULL OR EXISTS (?))", api.lockedLiveBatch(db.Statement.Context))
}

// confirmable is releasable for a confirmation. Whoever quotes the nonce holds the envelope, so
// the SHADOW publisher's own attempt, still open because its stream write has not returned,
// must not make that confirmation lose. Every other unresolved attempt still does.
func (api *Api) confirmable(tx *gorm.DB, where string, args []any) *gorm.DB {
	q := api.sentInLiveBatch(tx, where, args)
	if !api.checksControl() {
		return q
	}
	held := outstandingCommand(api.RDB.DB(tx.Statement.Context))
	if tx.Dialector.Name() == "postgres" { // SHADOW attempts are recorded only there.
		held = held.Where("NOT (state = ? AND COALESCE(attempt::jsonb #>> '{Holder,Workload}', '') = ?)",
			h.InFlight, shadowBrokerWorkload)
	}
	return q.Where("NOT EXISTS (?)", held)
}

// withoutOutstanding skips a command whose transmission is unresolved. Whether
// it went out is not known yet, so nothing may requeue it or record it as
// not delivered.
func (api *Api) withoutOutstanding(ctx context.Context, q *gorm.DB) *gorm.DB {
	if !api.checksControl() {
		return q
	}
	return q.Where("NOT EXISTS (?)", outstandingCommand(api.RDB.DB(ctx)))
}

// retireClaim reports the actual landing so the reconciler can distinguish a
// park from a cancellation. A stale claim loses both writes on the same nonce.
func (api *Api) retireClaim(ctx context.Context, where string, args []any,
	target CommandStatus) (CommandStatus, bool, error) {
	return api.retireClaimCounting(ctx, where, args, target, target == CommandQueued)
}

// retireClaimCounting is retireClaim with the retry charge explicit: an
// admission deferral requeues without spending the publish-failure budget.
func (api *Api) retireClaimCounting(ctx context.Context, where string, args []any,
	target CommandStatus, countFailure bool) (CommandStatus, bool, error) {
	updates := map[string]any{"status": target.String(), "sent_time": sql.NullTime{}}
	if countFailure {
		// Only a failed publish spends a retry. Parking a sleeper does not.
		updates["dispatch_failures"] = gorm.Expr("dispatch_failures + 1")
	}
	res := api.releasableClaim(ctx, where, args).Updates(updates)
	if res.Error != nil {
		return "", false, res.Error
	}
	if res.RowsAffected == 1 {
		return target, true, nil
	}
	stopped, err := api.stopCancelledBatchCommand(ctx, where, args)
	if stopped {
		return CommandCancelled, true, nil
	}
	return "", false, err
}

// HoldCommand withholds a queued command because its device is authoritatively absent,
// reporting whether THIS caller performed the transition.
//
// 🔴 THE FROM-STATE PREDICATE IS NOT DEFENSIVE POLISH — WITHOUT IT THIS RE-OPENS THE
// DOUBLE-ACTUATION HOLE claim-before-publish was built to close. The sweep SELECTs its
// batch and then walks it, so a row it observed as QUEUED can be claimed by another
// dispatcher — the LwM2M wake drain — while the walk is still in progress. An
// unconditional write would then stamp HELD over a row that was claimed SENT
// microseconds earlier and physically dispatched: the command becomes claimable again,
// the next tick or drain sends it a second time, and a device dispenses, unlocks or
// reboots twice. Pinning QUEUED makes this write LOSE that race instead.
//
// It pins QUEUED specifically rather than "still non-terminal" for the same reason
// expireOne pins its scanned status: HELD is already held (a no-op worth distinguishing
// from a win), and SENT is a command in flight, which must never be dragged back into
// the withheld set.
//
// A false return is a benign race, not an error — the row left QUEUED between the scan
// and this write, and whoever moved it is welcome to it.
func (api *Api) HoldCommand(ctx context.Context, id uint) (bool, error) {
	res := api.RDB.DB(ctx).Model(&Command{Model: gorm.Model{ID: id}}).
		Where("id = ? AND status = ?", id, CommandQueued.String()).
		Update("status", CommandHeld.String())
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// CommandTransportUnsupported is the code a command fails with when its device's transport is
// recognized and has no command path (Sparkplug, an inbound integration). It is the first
// token of the failed command's error text and a wire contract: clients match it.
const CommandTransportUnsupported = "COMMAND_TRANSPORT_UNSUPPORTED"

// MarkUndeliverable drives a queued command to FAILED because its transport cannot carry
// a command at all, recording the reason. It reports whether THIS caller performed the
// transition.
//
// 🔑 THE ALTERNATIVE — HOLDING — WOULD BE A DIFFERENT LIE, NOT A SAFER ONE. HELD means
// "waiting for the device to come back", and for a transport with no command path that is
// false in a way that never resolves: the device does come back, and delivery still cannot
// happen. The row would then sit until its TTL dragged it to EXPIRED ("the platform ran
// out of time"), occupying the tenant's undelivered ceiling the whole time and letting one
// such fleet crowd out commands to devices that CAN receive them. FAILED with a reason is
// the honest terminal, and it is reached in seconds rather than days.
//
// The reason is written to the same Error column a device's own failure response uses.
// That is deliberate: from the caller's side both mean "this command will not happen, and
// here is why", and a second column for platform-side failures would need every reader to
// know which one to look at.
//
// From-state predicated on QUEUED, for exactly the reason HoldCommand is.
func (api *Api) MarkUndeliverable(ctx context.Context, id uint, reason string) (bool, error) {
	res := api.RDB.DB(ctx).Model(&Command{Model: gorm.Model{ID: id}}).
		Where("id = ? AND status = ?", id, CommandQueued.String()).
		Updates(terminalUpdate(CommandFailed, OutcomeNotDelivered, map[string]any{
			"error": sql.NullString{String: reason, Valid: true},
		}))
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// ResponseLostReason is the fixed sentence written into a command's Error column when
// the device's answer to it was dead-lettered — the platform accepted the response, could
// not record it against the command, and gave up.
//
// 🔴 IT IS FIXED, NOT INTERPOLATED, and the dead letter's own Detail is deliberately not
// spliced in. Detail carries the underlying error text, which core/deadletter warns is
// not always safe to show: this column is read by the TENANT on its own command, and a
// persistence failure's text can name hosts, drivers and schema. The dead-letter store is
// where an operator reads the cause; this column says the part the tenant needs, which is
// that the outcome the device reported is not recoverable.
//
// 🔑 IT SAYS NOTHING ABOUT *WHY* THE PLATFORM GAVE UP, so it stays true for any letter that
// reaches it. A sentence claiming the answer was retried "after every attempt" would be a
// statement about a retry that has not necessarily happened.
//
// 🔴 AN EARLIER VERSION OF THIS COMMENT DREW THE OPPOSITE CONCLUSION — THAT SAYING NOTHING
// ABOUT THE CAUSE IS WHAT LETS THE WRITE-BACK FILTER ON KIND ALONE, AND THAT A REASON CHECK
// WAS THE FRAGILE OPTION. It named the exact sequence that followed: "an unprocessable one
// would settle the same command through the same call". A second producer duly appeared —
// the response consumer records an answer it DECLINED to write, for a command that had been
// returned to the queue — and Kind-alone settling stamped FAILED on that command once the
// sweep re-dispatched it, discarding the device's real answer to the new dispatch.
//
// What the wording of this constant can do is stay honest whatever letter arrives. What it
// cannot do is decide whether a letter should settle a command at all: that is a property
// of the letter's Reason, and DeadLetterWriteback now acts only on ReasonExhausted, as a
// positive list rather than a skip — see the gate in its Handle for why the direction
// matters.
const ResponseLostReason = "the device answered this command and the platform could not " +
	"record the answer; the outcome it reported is not recoverable"

// LostResponse identifies the original answer preserved in a dead letter.
type LostResponse struct {
	Token, Responder, DispatchNonce string
}

// MarkResponseLost drives a command to FAILED because the device's answer to it was
// dead-lettered, reporting whether THIS call performed the transition.
//
// 🔑 FAILED, NOT TIMEOUT, AND NOT A NEW STATE. The vocabulary already has the shape this
// needs: MarkUndeliverable drives a command the platform cannot deliver to FAILED and
// writes WHY into the same Error column a device's own failure response uses, on the
// argument that from the caller's side both mean "this command will not happen, and here
// is why". A lost response is that same statement one step later in the lifecycle.
// TIMEOUT is the natural-looking choice and is the wrong one for exactly the reason
// PARKED exists: it means "dispatched, and never answered", which blames hardware that in
// fact answered. EXPIRED claims the platform never sent it, which is false. SUCCESSFUL —
// and FAILED read as the device's own verdict — would claim to know an outcome nobody
// recorded. So the status says what the platform can say (this command did not complete)
// and the Error column carries the part only this path knows (an answer existed, and the
// platform lost it).
//
// 🔴 IT CANNOT CLOBBER A REAL TERMINAL. The from-set is answerableStatusStrings() — the
// same two states in which a response could have settled this command — so a row that has
// since reached SUCCESSFUL, FAILED, TIMEOUT, EXPIRED or CANCELLED some other way matches
// nothing and is left exactly as it is. A late dead letter for a command that a
// redelivery answered, the sweep expired, or a human cancelled is a no-op reporting false,
// never a rewrite. The same predicate declines a row that has gone BACK to QUEUED
// (ReleaseClaim) or HELD: that is a live command the platform still intends to deliver,
// and it must not be failed on the strength of an answer to an earlier dispatch.
//
// Match the original subject and dispatch in the UPDATE. Reading today's nonce
// by token would give a delayed letter authority over a replacement command.
func (api *Api) MarkResponseLost(ctx context.Context, lost LostResponse) (bool, error) {
	if strings.TrimSpace(lost.Token) == "" || strings.TrimSpace(lost.Responder) == "" {
		return false, errors.New("cannot record a lost response without command and device tokens")
	}
	if _, ok := core.TenantFromContext(ctx); !ok {
		return false, core.ErrNoTenant
	}
	// Even a command older than the letter can have been dispatched again.
	if lost.DispatchNonce == "" {
		return false, nil
	}
	res := api.RDB.DB(ctx).Model(&Command{}).
		Where("token = ? AND device_token = ? AND dispatch_nonce = ? AND status IN ?",
			lost.Token, lost.Responder, lost.DispatchNonce, answerableStatusStrings()).
		Updates(terminalUpdate(CommandFailed, OutcomeUnknown, map[string]any{
			"error": sql.NullString{String: ResponseLostReason, Valid: true},
		}))
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// ReleaseHold returns a withheld command to QUEUED so the next delivery sweep
// reconsiders it, reporting whether THIS caller performed the transition.
//
// It is the inverse of HoldCommand and predicated on HELD for the mirror-image reason:
// a row that has since been claimed, answered or cancelled must not be dragged back into
// the dispatchable set.
//
// 🔑 IT RELEASES TO QUEUED RATHER THAN DISPATCHING DIRECTLY, so there stays exactly ONE
// place that decides whether a command goes out. The releaser's question is only "is this
// device still absent?"; everything else — the device turning out to be on a transport
// that cannot carry commands, the tenant having been deleted, the ceiling, the claim — is
// the sweep's, and it re-asks all of it with a fresh presence read on the next tick. A
// release path that published would be a second dispatcher with its own copy of those
// rules, which is how the two answers drift apart.
func (api *Api) ReleaseHold(ctx context.Context, id uint) (bool, error) {
	res := api.RDB.DB(ctx).Model(&Command{Model: gorm.Model{ID: id}}).
		Where("id = ? AND status = ?", id, CommandHeld.String()).
		Update("status", CommandQueued.String())
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected == 1, nil
}

// ReleaseHeldForDevice returns every command withheld for one device to QUEUED, reporting
// how many it released. It is the wake: the transport that owns the device's connection
// telling us the wait is over.
//
// 🔑 ONE STATEMENT, NOT A WALK. The reconciler pages because it scans a whole instance's
// withheld set on a timer; this one already knows the device, so the set is small, bounded
// by that device's share of its tenant's ceiling, and addressable by an indexed predicate.
// A read-then-release loop here would add a round trip and a race for nothing.
//
// Predicated on HELD for the same reason every other gate write is predicated: a row that
// has since been claimed, answered or cancelled must not be dragged back into the
// dispatchable set. Rows the caller does not own are excluded by the tenant scope the
// callbacks add, so a wake for one tenant's device cannot release another's.
//
// It releases to QUEUED rather than dispatching, which keeps ONE place deciding whether a
// command goes out — the sweep, which re-reads presence and re-applies the ADR-077
// lifecycle gate and the transport verdict. So the wake is an optimisation of WHEN the
// question is asked, never of what the answer is.
func (api *Api) ReleaseHeldForDevice(ctx context.Context, deviceToken string) (int64, error) {
	res := api.RDB.DB(ctx).Model(&Command{}).
		Where("device_token = ? AND status = ?", deviceToken, CommandHeld.String()).
		Update("status", CommandQueued.String())
	if res.Error != nil {
		return 0, res.Error
	}
	return res.RowsAffected, nil
}

// HeldCommands returns a bounded page of withheld commands with an id above afterId,
// oldest first, together with the id to resume from. A returned cursor of 0 means the
// walk reached the end and the next pass should start over.
//
// 🔴 THIS ONE MUST BE PAGED WHERE PendingCommands MUST NOT BE, and the difference is the
// size of the set rather than a difference of opinion about caps. QUEUED is transient —
// every row leaves it at the next tick — so an uncapped read is one tick of churn. HELD
// is where an absent fleet's backlog ACCUMULATES, bounded only by each tenant's ceiling
// times the number of tenants, and it can sit for days.
//
// 🔑 A PLAIN `LIMIT n` WOULD WEDGE, which is the trap PendingCommands' own comment
// describes and the reason this takes a cursor instead. With oldest-first ordering, the
// commands of a device that is never coming back hold the smallest ids and would
// therefore fill EVERY page forever — so the devices that DID return, holding higher ids,
// would never be looked at, and the net would silently stop being a net. Walking from a
// cursor visits every row within a few passes regardless of what is stuck at the front.
//
// The cursor is the caller's to hold, deliberately: it is a position in a walk, not a
// fact about the data, and a per-pod one that resets on restart merely restarts the walk.
func (api *Api) HeldCommands(ctx context.Context, afterId uint, limit int) ([]*Command, uint, error) {
	found := make([]*Command, 0)
	result := api.RDB.DB(ctx).
		Where("status = ? AND id > ?", CommandHeld.String(), afterId).
		Order("id ASC").Limit(limit).Find(&found)
	if result.Error != nil {
		return nil, 0, result.Error
	}
	// A short page means the walk is done; answering 0 restarts it. Answering the last
	// id instead would leave the cursor parked past the end, and every subsequent pass
	// would read nothing at all — a reconciler that quietly stops reconciling.
	if len(found) < limit {
		return found, 0, nil
	}
	return found, found[len(found)-1].ID, nil
}

// DefaultDrainLimit is how many backlogged commands one drainableCommands call returns
// when the caller names no limit. It bounds ONE call, not the backlog: a caller with more
// waiting asks again.
//
// The LwM2M drain does not rely on it. It names its own, smaller limit on every call (it
// refuses to send none) and keeps taking turns for as long as the device stays connected,
// so its backlog no longer waits for a registration. 32 was that drain's per-wake figure
// before it bounded its own turns, and it stays as the server's default because a client
// that asked for none used to get 1000 rows and throw away 968.
const DefaultDrainLimit = 32

// DrainableCommands returns the head of a device's still-waiting backlog: HELD ∪ PARKED
// commands that have not passed their expiry horizon, OLDEST FIRST, bounded.
//
// It exists because the drain's read used to be assembled on the client. The LwM2M
// downlink drain asked the generic command search for a 1000-row page, sorted it by id
// in memory and truncated to 32 — three steps of which only the truncation was visible
// in the contract. The generic search cannot serve this: its order is newest-first (a
// PRODUCT requirement of the console list, see Command.DefaultOrder), it has no notion
// of an expiry horizon, and it pages a set the caller wants only the front of.
//
// 🔴 OLDEST-FIRST IS A DELIVERY GUARANTEE, NOT A DISPLAY CHOICE. A firmware update is a
// sequence of commands whose order IS its meaning, and the backlog is where that order
// is preserved across an outage. Newest-first would hand a waking device the chunks of
// an image backwards; a bounded newest-first read would hand it the TAIL and silently
// drop the beginning. id ASC is enqueue order — monotonic, unique, and unlike created_at
// not tied within a batch.
//
// 🔴 THIS DOES NOT GO THROUGH rdb.ListOf, and the reasons are specific to this shape
// rather than a preference. ListOf appends the model's DefaultOrder AFTER any order the
// filter closure set, so the SQL would end `ORDER BY id ASC, created_at DESC, token ASC`
// — three keys, of which Postgres cannot prove the first is already total, so it plans a
// Sort node and the partial index below (idx_commands_drainable) buys nothing. ListOf
// also runs an unconditional COUNT before the data query, which is a second round trip
// per device wake to compute a total this caller never reads. Neither is a defect in
// ListOf; they are the cost of a paged list, and this is not a page — it is a bounded
// head with no next.
//
// It builds on api.RDB.DB(ctx) exactly as HeldCommands and PendingCommands do. That is
// the same binding ListOf uses (Database.WithContext), so the dc:tenant_query scope
// callback still injects the tenant predicate. 🔴 It stays on the gorm builder for that
// reason — raw SQL would leave the tenant fence behind, and deviceToken is a filter
// INSIDE the fence, never a substitute for it: device tokens are unique per tenant, not
// per instance.
//
// limit: absent, zero or negative means DefaultDrainLimit; anything above
// rdb.MaxPageSize is clamped to it. A caller cannot ask for an unbounded drain, which is
// the point — the backlog of a fleet that was offline for a weekend is exactly the set
// that must not arrive in one response.
//
// 🔴 A DISABLED DEVICE'S BACKLOG IS NOT DRAINABLE, AND THE READ SAYS SO FOR THE SAME REASON
// THE WINDOW PREDICATE SITS ON IT. MarkSentByToken refuses a disabled device's row, so a read
// that offered those rows handed the drain a page it could claim none of. The LwM2M drain read
// that as a full page of rows someone else had taken and asked again at once, so a disabled
// queue-mode device with a few withheld commands spun its shard in a tight fetch-and-claim
// loop until its next registration update. Every predicate a claim carries belongs on the read
// that feeds it; this one was the pair left out of step.
func (api *Api) DrainableCommands(ctx context.Context, deviceToken string, limit int) ([]*Command, error) {
	if limit <= 0 {
		limit = DefaultDrainLimit
	}
	if limit > rdb.MaxPageSize {
		limit = rdb.MaxPageSize
	}
	// The horizon is read ONCE, here, rather than per row: a drain that evaluated
	// `now` while walking would be comparing rows against different instants.
	liveSQL, liveArgs := liveWhere(time.Now())
	heldSQL, heldArgs := dispatchableNowWhere(time.Now())
	found := make([]*Command, 0, limit)
	result := api.RDB.DB(ctx).
		Where("device_token = ?", deviceToken).
		Where("status IN ?", drainableStatusStrings()).Scopes(wakeBacklog).
		Where("(batch_id IS NULL OR EXISTS (?))", api.liveBatch(ctx)).
		Where(liveSQL, liveArgs...).
		Where(heldSQL, heldArgs...).
		Where("(tenant_id, device_token) NOT IN (?)", api.disabledDevices(ctx)).
		Where("NOT EXISTS (?)", api.deletedCovers(ctx)).
		Scopes(api.agentDispatchScope(ctx)).
		Order("id ASC").
		Limit(limit).
		Find(&found)
	if result.Error != nil {
		return nil, result.Error
	}
	return found, nil
}

// MarkSentByToken is MarkSent addressed by the command's token rather than its
// primary key, for a dispatcher that holds the token and not the row.
//
// It exists for the LwM2M wake drain, which is a DISPATCHER the sweep does not
// perform: when a sleeping device registers, the drain reads its withheld
// commands and issues them over the live CoAP session directly. Without this the
// drain would leave those rows HELD, and the next sweep tick — by then seeing the
// device as present — would publish them a second time. A command is a physical
// actuation, so that second publish is a second movement of real hardware.
//
// Claim-THEN-dispatch is the ordering: the caller marks the row sent first and
// issues the op only if it won the claim, so a losing racer declines instead of
// re-actuating. The live path is claimed too: the transport confirms a published
// envelope's dispatch (ConfirmDispatch) before actuating it, so neither route to a
// device rests on a per-pod cache.
//
// 🔴 BE PRECISE ABOUT WHAT THE CLAIM DOES AND DOES NOT CLOSE. Two dispatchers can never
// both win the SAME claim: the sweep (deliverCommand) and this drain each run one
// conditional UPDATE predicated on a claimable status, and the sweep builds and publishes
// its envelope only AFTER its own claim returns true. A sweep that SELECTed a row the drain
// then claimed finds its MarkSent matching zero rows, counts a lost claim and publishes
// nothing. There is no window between the sweep's SELECT and its publish for a second copy
// to escape through.
//
// What the claim does NOT close is a row claimed TWICE over time. A claim ends when
// something takes the row back out of SENT — a park (ParkClaim) or the stranded-SENT pass —
// and the row is then claimable again, while the envelope from the first claim may still be
// undelivered or in redelivery. That older envelope names the first claim's nonce. What
// keeps it from actuating the device a second time is the live transport's
// ConfirmDispatch: the row no longer carries that nonce, so the late copy is refused rather
// than actuated. A transport that actuated envelopes without confirming them would reopen
// exactly this.
//
// It reports whether THIS call performed the transition. RowsAffected==0 means
// the row was not dispatchable — already sent by the sweep, already answered, or
// cancelled — which is a benign race and not an error.
//
// 🔴 IT STAMPS A FRESH DISPATCH NONCE, AND THAT IS WHAT INVALIDATES AN IN-FLIGHT PARK.
// A park request still in JetStream redelivery names the PREVIOUS dispatch, and once this
// write lands that name matches nothing, so the row this caller is about to actuate
// cannot be dragged back under it. Omitting the stamp here would leave exactly the
// re-arm window the nonce was introduced to close.
//
// 🔴 IT RETURNS THE NONCE, AND AN EARLIER VERSION DID NOT. This comment used to say the
// caller "never reads the value back", which stopped being true when a device's answer had
// to name the dispatch it was answering. This claim's caller does not publish an envelope —
// it dispatches over its own live session and then publishes the outcome on the device's
// behalf — but that outcome is a command response like any other, so it has to carry the
// dispatch nonce, and here is the only place that value exists. A claim that did not hand
// it back would leave that transport unable to settle anything it delivered.
func (api *Api) MarkSentByToken(ctx context.Context, token string) (string, bool, error) {
	ctx = withLegacyRoute(ctx, RouteMarkCommandSent)
	nonce := newDispatchNonce()
	ctx, capture := api.beginDispatchCapture(ctx, time.Now())
	capture.row = []any{"token = ?", token}
	var cmd Command
	if lwmAdapter(ctx) {
		capture.provenance = "wake"
	}
	claim := capture.returning(api.RDB.DB(ctx).Model(&cmd)).
		Where("token = ? AND status IN ?", token, claimableStatusStrings()).Scopes(wakeBacklog).
		Where("NOT EXISTS (?)", api.deletedCovers(ctx)).
		Scopes(func(q *gorm.DB) *gorm.DB { return api.withAgentDispatchFence(ctx, q) })
	won, err := api.applyDispatch(claim, map[string]any{
		"status":         CommandSent.String(),
		"dispatch_nonce": sql.NullString{String: nonce, Valid: true},
	}, &capture)
	if err != nil || !won {
		return "", false, err
	}
	api.journalDispatch(ctx, &cmd, "", sql.NullString{}, nonce, "MARK_SENT_BY_TOKEN", capture)
	return nonce, true, nil
}

// ConfirmDispatch is the LIVE-PATH claim: a transport that received a published command calls
// it immediately before actuating the device, quoting the dispatch nonce from the envelope it
// was handed. It answers with a FRESH nonce when this call confirmed the dispatch, and ("",
// false) when the dispatch it names is no longer the row's current one.
//
// 🔴 WHY THE LIVE PATH NEEDS A CLAIM AT ALL. The delivery sweep claims a row QUEUED -> SENT and
// then publishes it, and until this existed the transport actuated whatever arrived. But an
// envelope can arrive LATE: an AckWait expiry while it sat queued behind a slow device, a
// redelivery to a new leader, or a message no consumer pulled while every replica was down,
// which has no AckWait timer running at all. Meanwhile the stranded-SENT pass may have re-armed
// the row to PARKED and a wake drain may have claimed and actuated it. Actuating the late
// envelope as well is a second physical actuation. Quoting the envelope's nonce makes the late
// copy name a dispatch that no longer exists, so it loses here and is discarded.
//
// 🔴 IT ROTATES THE NONCE; A READ-ONLY CHECK WOULD NOT BE ENOUGH. Suppose a check read SENT/N,
// then the stranded pass's ParkClaim(N) landed, then the op ran: the row is PARKED and the
// drain actuates it again. Rotating N to a new value in the same conditional UPDATE makes the
// confirm and the park mutually exclusive at the row, because both are predicated on
// (SENT, N) and whichever lands first invalidates the other. The same rotation excludes every
// later redelivered copy of the SAME envelope: the first confirm moves the row off N, so each
// copy after it loses.
//
// 🔴 status = 'SENT' IS NOT REDUNDANT WITH THE NONCE, AND MUST NEVER BE "SIMPLIFIED" AWAY.
// ParkClaim retires a claim WITHOUT clearing dispatch_nonce, so a PARKED row still carries N.
// A confirm predicated on the nonce alone would match that PARKED row and actuate a command the
// wake drain is also about to claim and actuate.
//
// 🔴 IT RESTAMPS sent_time, AND THAT IS LOAD-BEARING. Without it a late envelope's row keeps
// its original sent_time, so the next stranded scan finds it already past the horizon and parks
// it while the op is in flight, before its answer lands — and the drain actuates it again. The
// restamp restarts the grace from the real actuation, and it makes sent_time say when the
// device was actually sent the command. It is the POD clock, time.Now(), not SQL now(): every
// sibling write stamps from the pod clock and the stranded horizon is computed from it, so one
// comparison must not span two clocks.
//
// The rotation's WHERE clause excludes cancelled batches. If the rotation matches nothing,
// stopCancelledBatchCommand settles a called-off batch's command as CANCELLED using the same
// nonce. A successful confirmation needs just the rotation UPDATE.
//
// 🔴 A CONFIRM REFUSED BECAUSE THE WINDOW CLOSED PARKS THE ROW, AND IT USED TO LEAVE IT SENT.
// The sweep can claim a command moments before its maintenance window closes, and a busy
// transport can reach this confirm after the close. The rotation carries the window predicate,
// so it matches nothing, and the transport (correctly) does not actuate. But the row then sat in
// SENT on a dispatch nobody would ever actuate: rescued by the stranded-SENT pass after its
// grace only where presence is wired, and otherwise left to reach TIMEOUT at its TTL — "sent and
// never answered", about a command the device was never sent, which a batch retry then refuses
// without includeUnknown. It is now parked in the same call (settleRefusedConfirm): PARKED is
// exactly "dispatched, and it went nowhere", the re-stamp pass rolls it to the next opening like
// any other waiting row, and the stranded pass has nothing to clean up. Unlike that pass, this
// park needs no presence to be safe: only a transport that confirms before it actuates calls
// here, and a refused confirm is that transport's own word that it did not actuate — the one
// fact the stranded pass has to infer. A command that expired before the confirm is parked the
// same way, so the expiry sweep records EXPIRED, and one whose device was disabled is HELD, where
// enabling the device releases it.
//
// Three outcomes, as MarkSentByToken's: (newNonce, true, nil) — confirmed, actuate, and quote
// newNonce in the response (MarkResponse matches the row's CURRENT nonce, so the old one would
// be refused); ("", false, nil) — lost, do not actuate; (_, _, err) — unknown, do not actuate.
func (api *Api) ConfirmDispatch(ctx context.Context, token, nonce string) (string, bool, error) {
	// NULL never matches `dispatch_nonce = ''` anyway; refusing up front says so rather than
	// leaving the answer to three-valued logic.
	if nonce == "" {
		return "", false, nil
	}
	ctx = withLegacyRoute(ctx, RouteConfirmCommandDispatch)
	where, args := "token = ? AND dispatch_nonce = ?", []any{token, nonce}
	captured := time.Now()
	ctx, capture := api.beginDispatchCapture(ctx, captured)
	var cmd Command
	if lwmAdapter(ctx) {
		capture.provenance, capture.previous = "confirmation", nonce
	}
	next, won, err := api.rotateDispatch(ctx, where, args, &rotationReceipt{capture: &capture, command: &cmd})
	if won {
		api.journalDispatch(ctx, &cmd, CommandSent.String(), sql.NullString{String: nonce, Valid: true}, next, "CONFIRM_DISPATCH", capture)
	}
	if err != nil || won {
		return next, won, err
	}
	// Rotation already checks cancellation, and waits on a cancel still committing.
	// Settle a cancelled batch only when the rotation loses, using the original
	// nonce to identify the dispatch.
	if _, err := api.stopCancelledBatchCommand(ctx, where, args); err != nil {
		return "", false, err
	}
	return "", false, nil
}

// settleRefusedConfirm decides a confirmation once its row is locked, and reports whether the quoted
// dispatch may start. One that may not leaves SENT in the same transaction: a disabled device's
// command goes to HELD, as the sweep would have held it, and enabling the device releases it; one
// that expired or whose window closed goes to PARKED.
//
// 🔴 THE REFUSAL AND ITS SETTLEMENT ARE ONE DECISION. Decided apart, a device disabled for the
// refusal and enabled for the settlement left the command SENT with no transport acting on it, and
// the enable releases only HELD rows. An enable that commits after this decision finds the command
// HELD, or the hold reconciler does.
//
// Every other reason a rotation can match nothing leaves the row alone, because each already has
// an owner: a stale nonce means the row has moved on (answered, re-armed, re-claimed), and a
// called-off batch's command lands on CANCELLED. The batch is therefore locked here before the
// command, in the order a cancellation takes them. A command the device has acknowledged is left
// alone too, as ParkClaim leaves it: it must not become claimable again. sent_time is cleared and
// the nonce kept, as ParkClaim does: a redelivered copy of the envelope quoting it is refused by
// the confirm's status = 'SENT'.
func (api *Api) settleRefusedConfirm(tx *gorm.DB, where string, args []any) (bool, error) {
	ctx := tx.Statement.Context
	var ids []uint
	err := api.confirmable(tx, where, args).
		Clauses(clause.Locking{Strength: "NO KEY UPDATE"}).Pluck("id", &ids).Error
	if err != nil || len(ids) != 1 {
		return false, err
	}
	// A new statement: the locking read decided what it matched before it waited.
	var now struct{ Disabled, Startable bool }
	started, startedArgs := startableNow(tx)
	err = tx.Model(&Command{}).Where("id = ?", ids[0]).
		Select("(tenant_id, device_token) IN (?) AS disabled, "+started+" AS startable",
			append([]any{api.disabledDevices(ctx)}, startedArgs...)...).Take(&now).Error
	if err != nil {
		return false, err
	}
	to := CommandParked
	switch {
	case now.Disabled:
		to = CommandHeld
	case now.Startable:
		return true, nil
	}
	return false, tx.Model(&Command{Model: gorm.Model{ID: ids[0]}}).Where("id = ? AND delivered_time IS NULL", ids[0]).
		Updates(map[string]any{"status": to.String(), "sent_time": sql.NullTime{}}).Error
}

type rotationReceipt struct {
	capture *dispatchCapture
	command *Command
}

// rotateDispatch is ConfirmDispatch's conditional UPDATE. Its cancellation predicate
// decides whether the transport may use the returned nonce.
func (api *Api) rotateDispatch(ctx context.Context, where string, args []any, receipts ...*rotationReceipt) (string, bool, error) {
	next := newDispatchNonce()
	query := api.RDB.DB(ctx).Model(&Command{})
	capture := &dispatchCapture{}
	if len(receipts) != 0 {
		receipt := receipts[0]
		capture = receipt.capture
		query = receipt.capture.returning(query.Model(receipt.command))
	}
	claim := query.
		Where(where, args...).
		Where("status = ?", CommandSent.String()).
		// A dispatch claimed before its device was deleted is still SENT, so the deletion's
		// cancel does not reach it; the confirmation is the last point before the transport
		// acts, and a device re-created at the token must not receive it.
		Where("NOT EXISTS (?)", api.deletedCovers(ctx)).
		// A killed tenant's agent command must not be actuated even from an envelope already out.
		Scopes(func(q *gorm.DB) *gorm.DB { return api.withAgentDispatchFence(ctx, q) })
	capture.row = append([]any{where}, args...)
	capture.settle = func(tx *gorm.DB) (bool, error) { return api.settleRefusedConfirm(tx, where, args) }
	updates := map[string]any{
		"dispatch_nonce": sql.NullString{String: next, Valid: true},
	}
	won, err := api.applyDispatch(claim, updates, capture)
	if err != nil || !won {
		return "", false, err
	}
	return updates["dispatch_nonce"].(sql.NullString).String, true, nil
}

// MarkResponse records a device response against a command, looked up by its token.
// If the command is already terminal the response is ignored (the current command is
// returned). On success the command becomes SUCCESSFUL, otherwise FAILED with the
// error message recorded.
//
// responder is the token of the device that ACTUALLY published the response, taken
// from the delivered subject rather than the payload, and a response from anyone but
// the command's own device is refused with ErrResponderNotCommandOwner.
//
// dispatchNonce is the value the device echoes from the delivery envelope it received, and
// it is REQUIRED: an answer that names no dispatch is refused with ErrResponseMissingNonce
// and one that names a dispatch the command is not on with ErrResponseNonceMismatch.
//
// 🔴 THE NONCE, NOT THE STATUS, IS WHAT SAYS THIS ANSWER BELONGS TO THIS DISPATCH. The
// status only says what the platform believes it did with the row; the nonce is the one
// thing in the exchange that can only have come from an envelope actually delivered. That
// difference is what lets a command released back to the queue after a publish reported an
// error be settled by the device that did receive it — the answer is provably for the
// dispatch that was released — and, in the same move, what stops the answer to a released
// dispatch settling the NEW dispatch that replaced it, which a status predicate cannot see
// at all because both dispatches leave the row reading SENT.
//
// 🔴 THAT CHECK IS THE WHOLE POINT OF THE PARAMETER, AND ITS ABSENCE WAS A FORGERY.
// The device grant used to permit publishing on the TENANT-WIDE response subject while
// the response body carried no identity, so this function marked whatever token it was
// handed: any device could settle any other device's command, and batch tokens
// (dcb{id}-{index}) are enumerable, so an entire fleet write could be reported complete
// with no device acting. The grant is device-scoped now, which is what makes responder
// trustworthy — the broker refuses a publish to another device's subject — and this is
// where that authenticated fact is finally USED. A grant nobody checks against would
// only have moved the hole.
//
// The write is a from-state-predicated conditional UPDATE (the same shape ExpireStale
// uses), touching only the response columns — so a response and a racing MarkSent /
// expire / cancel never clobber each other via a stale full-row Save.
//
// 🔴 RowsAffected==0 IS TWO OUTCOMES, AND AN EARLIER VERSION OF THIS COMMENT NAMED ONLY
// ONE. It said the row had "left the answerable set between the read and the write (a late
// or duplicate response)" and returned it with a nil error — which is right for a row that
// moved FORWARD to a terminal state, and wrong for a row that was never in the answerable
// set at all, or that went BACK to being live. The second case is reachable through an
// ordinary publish failure: ReleaseClaim returns a claimed row to QUEUED, and a device that
// did receive the dispatch answers a moment later. Reporting that as success discarded the
// answer with nothing recording it had arrived.
//
// So the non-match is now INSPECTED, and the two are separated by re-reading the row:
//
//   - terminal now -> benign. The command was settled between the read and the write, by a
//     duplicate response, an expiry or a cancel. Same outcome as the fast path above: the
//     current row is returned with no error.
//   - live, on a DIFFERENT dispatch -> ErrResponseNonceMismatch. The answer is for a
//     dispatch this command has moved off, so writing it would settle the current one with
//     the previous one's outcome.
//   - live, on THIS dispatch, in a state the set does not admit -> ErrCommandNotAnswerable.
//     Unreachable while that set is every live state, and kept as the loud residual: a
//     status added later without being classified fails here instead of falling through.
//
// Nothing is written in either refusal — see the sentinels for why each is terminal for the
// message rather than something to retry.
func (api *Api) MarkResponse(ctx context.Context, commandToken, responder, dispatchNonce string,
	success bool, reach Reach, payload *string, errMsg *string) (*Command, error) {
	matches, err := api.CommandsByToken(ctx, []string{commandToken})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	return api.markResponse(ctx, api.RDB.DB(ctx), matches[0], commandToken, responder, dispatchNonce, success, reach, payload, errMsg)
}

func (api *Api) markResponse(ctx context.Context, db *gorm.DB, found *Command, commandToken, responder, dispatchNonce string,
	success bool, reach Reach, payload, errMsg *string) (*Command, error) {
	// 🔴 IDENTITY BEFORE ANYTHING ELSE, INCLUDING BEFORE THE TERMINAL FAST PATH. A
	// forged response to an already-terminal command changes no row, but it is still a
	// device claiming to be another device, and returning it the command's current state
	// would answer a question it had no right to ask. Refusing first also means the one
	// place that reports this event cannot be skipped by a lucky race.
	if found.DeviceToken != responder {
		return nil, fmt.Errorf("%w: device %q answered for command %q, which belongs to device %q",
			ErrResponderNotCommandOwner, responder, commandToken, found.DeviceToken)
	}

	// 🔴 THE NONCE IS CHECKED BEFORE THE TERMINAL FAST PATH, AND THE ORDER IS THE POINT.
	// An answer that names no dispatch is refused whatever state the row is in, so the
	// counter behind this sentinel counts EVERY client still answering blind. Checked after
	// the fast path it would count only the ones that happened to arrive at a live row, and
	// the one question this refusal has to be able to answer — is anything still sending
	// these? — would be answered with a number that is quietly short.
	if dispatchNonce == "" {
		return nil, fmt.Errorf("%w: device %q answered command %q without naming the dispatch it received",
			ErrResponseMissingNonce, responder, commandToken)
	}

	// Terminal replay leaves the row unchanged. A replacement closure also
	// refuses the answer. The conditional WHERE below handles races.
	if CommandStatus(found.Status).Terminal() {
		return api.responseOnTerminal(ctx, found)
	}

	updates := map[string]any{
		"responded_time": sql.NullTime{Time: time.Now(), Valid: true},
		// JSONTextOf, not MetadataStrOf: this value comes from the DEVICE, and the wire
		// contract for it is a plain string (responseEnvelope.Payload is *string). A device
		// answering "bucket raised" is answering correctly, so its text is encoded as a JSON
		// string rather than dropped — which is what MetadataStrOf would now do, and what
		// previously produced a JSON column write Postgres refused, stranding the command in
		// SENT while the sweep retried the same doomed UPDATE every minute.
		"response_payload": rdb.JSONTextOf(payload),
	}
	// 🔴 AN ANSWER IS EVIDENCE OF DELIVERY ON EVERY TRANSPORT, and it is recorded here once, for all
	// of them: a device that answered had the command. COALESCE keeps the first piece of evidence,
	// so an acknowledgement that came earlier is never replaced by the answer. Success alone
	// is not evidence: a transport reporting ReachUnanswered or ReachUnsent stamps nothing,
	// even when it reports success. A device's own failure answer still proves delivery.
	if reach == ReachAnswered {
		updates["delivered_time"] = gorm.Expr("COALESCE(delivered_time, ?)", time.Now())
		updates["delivery_evidence"] = gorm.Expr("COALESCE(delivery_evidence, ?)", EvidenceDeviceResponse)
	}
	switch {
	case success:
		updates["status"] = CommandSuccessful.String()
		updates["outcome"] = OutcomeSucceeded.String()
	case reach == ReachUnanswered:
		// 🔴 THE SAME PHYSICAL FACT THE EXPIRY SWEEP CALLS TIMEOUT: the command went out and nothing
		// came back. The reporting transport knows it (it ran the exchange), so it says so, and
		// the two writers agree on status and on class. The transport's own wording stays in error.
		updates["status"] = CommandTimeout.String()
		updates["outcome"] = OutcomeUnknown.String()
		updates["error"] = rdb.NullStrOf(errMsg)
	case reach == ReachUnsent:
		updates["status"] = CommandFailed.String()
		updates["outcome"] = OutcomeNotDelivered.String()
		updates["error"] = rdb.NullStrOf(errMsg)
	default:
		updates["status"] = CommandFailed.String()
		updates["outcome"] = OutcomeRejected.String()
		updates["error"] = rdb.NullStrOf(errMsg)
	}
	// ⚠️ `device_token = ?` HERE IS NOT INDEPENDENTLY VERIFIED, AND IT IS RECORDED RATHER
	// THAN QUIETLY LEFT TO READ AS A TESTED GUARD. Deleting it breaks no test, because the
	// Go check above returns before this runs and nothing in the platform ever WRITES
	// device_token — it is set once at creation (CreateCommand / the batch enqueue) and
	// never updated — so `found.DeviceToken` and the row cannot disagree. That makes it a
	// genuinely equivalent mutation, not a gap a test could close.
	//
	// It is kept because this file's convention is that the conditional WHERE is the
	// AUTHORITATIVE guard and the in-process check is the fast path (see the terminal
	// fast-path note above), and because the day a device_token update path does appear,
	// the authority is already where it belongs instead of being remembered.
	//
	// 🔴 THAT SENTENCE USED TO BE AN ASSERTION THIS CODE DID NOT KEEP. A guard is only
	// authoritative if its verdict is READ: this write inspected res.Error and never
	// res.RowsAffected, so a predicate that matched nothing returned the reloaded row and a
	// nil error — success, to every caller. It is the one write in this file that did not
	// check (its eighteen siblings do), and the block below is what makes the claim true.
	//
	// 🔴 dispatch_nonce = ? IS THE AUTHORITATIVE HALF OF THIS PREDICATE, and unlike the
	// device_token clause beside it, it is not equivalent to anything checked above: the
	// value is read from the row at the instant of the write, so a dispatcher re-claiming
	// the command between this read and this write moves it onto a new nonce and the
	// answer correctly matches nothing. A NULL nonce — a row never dispatched — matches
	// nothing either, which is SQL's three-valued logic landing on the right side here.
	res := db.Model(&Command{Model: gorm.Model{ID: found.ID}}).
		Where("id = ? AND device_token = ? AND dispatch_nonce = ? AND status IN ?",
			found.ID, responder, dispatchNonce, nonceAnswerableStatusStrings()).
		Updates(updates)
	if res.Error != nil {
		return nil, res.Error
	}
	if res.RowsAffected == 0 {
		// Re-read rather than trusting `found`: the whole question is where the row is NOW,
		// and `found` is the snapshot the predicate has already been shown to disagree with.
		current, err := loadCommandOn(db, found.ID)
		if err != nil {
			return nil, err
		}
		if CommandStatus(current.Status).Terminal() {
			// Settled between the read and the write. Indistinguishable from the late /
			// duplicate response the fast path above returns, and handled the same way.
			return api.responseOnTerminal(ctx, current)
		}
		// 🔑 THE NONCE IS WHAT SEPARATES THE TWO REMAINING CAUSES, AND THE STATUS CANNOT.
		// A live row here reads SENT in the ordinary case — the command was re-dispatched
		// while this answer was in flight — so a message naming only the status would say a
		// command "could not be settled, and it reads SENT", which contradicts itself for
		// whoever reads it. What actually happened is that the row is on a DIFFERENT
		// dispatch, and that is a fact only the nonce carries.
		//
		// Both statuses are still reported: the one at the write separates the causes an
		// operator acts on, and neither can be re-derived later because by the time the dead
		// letter is read the row has moved again.
		if !current.DispatchNonce.Valid || current.DispatchNonce.String != dispatchNonce {
			return nil, fmt.Errorf("%w: device %q answered command %q naming a dispatch the "+
				"command has moved off: it read %s when the answer was written and reads %s now",
				ErrResponseNonceMismatch, responder, commandToken, found.Status, current.Status)
		}
		// The answer names the dispatch the row is still on, and the row is live, so only
		// the status set can have refused it. That is unreachable while the set is every
		// live state — which is exactly why it is reported loudly rather than folded into
		// the branch above: a status added later without being classified arrives here.
		return nil, fmt.Errorf("%w: device %q answered command %q, which the platform was not "+
			"holding for it: the command read %s when the answer was written and reads %s now",
			ErrCommandNotAnswerable, responder, commandToken, found.Status, current.Status)
	}
	return loadCommandOn(db, found.ID)
}

// CancelCommand cancels a command the platform still holds, by token, moving it to
// CANCELLED (QUEUED/HELD/PARKED -> CANCELLED). A command in any other state is returned
// unchanged. Like the other transitions it is a from-state-predicated conditional UPDATE so
// a cancel racing a device response does not clobber the response.
//
// 🔴 IT USED TO CANCEL FROM SENT, AND NOT BECAUSE ANYONE DECIDED IT SHOULD. This was
// written as a NEGATIVE guard — "status NOT IN (terminal)" — so every non-terminal state
// fell through it by default, SENT included. A sent command is at a device: cancelling it
// stops no actuation, and MarkResponse's terminal guard then DROPS the answer the device
// sends back. The hardware acts, the response vanishes, and the record says an operator
// called it off. The set is now POSITIVE, so a state is cancellable because someone decided
// it is (see cancellableStatusStrings).
//
// 🔑 A CANCEL ON A SENT COMMAND RETURNS IT UNCHANGED RATHER THAN ERRORING, which is the
// same shape as cancelling an already-terminal one. Callers already handle "the status you
// get back is the truth"; making this the one cancel that raises would push a new failure
// mode into every one of them to describe a race they cannot avoid — the command may have
// been claimed a millisecond before the request arrived.
//
// It writes CANCELLED, not EXPIRED. The two were one value, which forced the docs
// to carry the line "cancelling a command also records EXPIRED" — an apology for a
// model that could not distinguish "the platform ran out of time" from "someone
// called it off". They are different ACTORS and an operator auditing a fleet needs
// to tell them apart: a run of EXPIRED means the platform is failing to deliver,
// while a run of CANCELLED means people keep changing their minds.
//
// 🔴 Rows cancelled before this change stay EXPIRED. There is no backfill and one
// would be a guess — nothing recorded which EXPIRED rows came from a cancel, which
// is precisely the information that was being lost.
func (api *Api) CancelCommand(ctx context.Context, token string) (*Command, error) {
	matches, err := api.CommandsByToken(ctx, []string{token})
	if err != nil {
		return nil, err
	}
	if len(matches) == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	found := matches[0]
	// An OPTIMIZATION, not the guard. The conditional UPDATE below is authoritative — swap this
	// for the old Terminal() test and behaviour is identical, because a SENT row then reaches
	// the UPDATE, matches nothing, and is reloaded unchanged. What it buys is skipping a write
	// that was never going to match. Keep the two in agreement anyway: a fast path that admits
	// rows the SQL guard refuses is how a "cancelled" command silently stays live.
	if !cancellable(found.Status) {
		return found, nil
	}
	if res := api.RDB.DB(ctx).Model(&Command{Model: gorm.Model{ID: found.ID}}).
		Where("id = ? AND status IN ?", found.ID, cancellableStatusStrings()).
		Updates(terminalUpdate(CommandCancelled, OutcomeNotDelivered, nil)); res.Error != nil {
		return nil, res.Error
	}
	return api.loadCommand(ctx, found.ID)
}

// expiredTerminalFor maps the state a lapsed command was IN to the terminal it
// deserves. The distinction is the whole reason the platform tracks a hold
// separately from a dispatch:
//
//   - QUEUED / HELD / PARKED -> EXPIRED. The command never went out. Its TTL elapsed
//     while the platform still had it — because the device was absent the entire time,
//     because a transport found it unreachable and handed the command back, or because
//     it was enqueued too close to its own horizon.
//   - SENT -> TIMEOUT. The command DID go out and the device never answered.
//
// Reporting the first case as TIMEOUT — which is what a single "not finished"
// state forces — blames the device for a delivery that was never attempted. For a
// fleet that is switched off overnight or over a weekend that is not an edge case,
// it is the common case, and it sends an operator looking for a fault in hardware
// that was behaving correctly by being off.
//
// 🔴 PARKED IS HERE BECAUSE THIS FUNCTION WAS TELLING THAT EXACT LIE ON THE ORDINARY
// EXPIRY PATH. A queue-mode device's command was published, found unreachable, and left in
// SENT — so it lapsed as TIMEOUT, "the device was reached and never answered", for a
// command that reached nothing. Nothing about that involved a fleet write or a cancel; it
// fired for a single command to a single sleeping device, silently, every time.
//
// Note what SENT -> TIMEOUT still does not promise. SENT means "dispatched toward a device
// believed live", so a device that drops between the presence read and the publish also
// lands in TIMEOUT for a command it never received. That window is narrow and no state
// distinguishes it, unlike the queue-mode case, which was systematic.
//
// 🔴 AN UNRECOGNISED STATUS IS AN ERROR, NOT TIMEOUT. The old default filed it as
// TIMEOUT, which says "the device was reached and never answered" — a claim about
// hardware made for a row this build cannot even name. A terminal status is an error too:
// the sweep never selects one, so seeing it here means the selection is wrong. The only
// non-terminal states are the four above; ExpireStale logs the error and leaves the row
// alone.
func expiredTerminalFor(status string) (string, error) {
	switch CommandStatus(status) {
	case CommandQueued, CommandHeld, CommandParked:
		return CommandExpired.String(), nil
	case CommandSent:
		return CommandTimeout.String(), nil
	default:
		return "", fmt.Errorf("command in status %q has no expiry terminal", status)
	}
}

// expirePageSize bounds how many stale commands one page of the expiry walk loads.
// It is not a limit on how many expire — the walk continues to the end of the set —
// only on how many are held in memory at once.
const expirePageSize = 500

// ExpireStale times out every non-terminal command whose TTL has elapsed. A
// QUEUED, HELD or PARKED command that never reached a device becomes EXPIRED; a
// SENT command that was never answered becomes TIMEOUT (see expiredTerminalFor). The caller
// MUST pass a system context (core.WithSystemContext) so the sweep spans all
// tenants.
//
// It returns the number of commands expired AND a breakdown keyed by the state
// each command lapsed FROM, because those counts mean opposite things
// operationally: rows dying out of HELD say the fleet is absent and the platform
// never got to try; rows dying out of PARKED say it tried and found nobody there;
// rows dying out of SENT say devices are being reached and are not answering. One
// total reports all three as "expiry is happening", which points an operator at
// the wrong part of the system.
//
// 🔑 SENT is the only one of the three that implicates the DEVICE, and even it is not
// proof: SENT means "dispatched toward a device believed live", so a device dropping
// between the presence read and the publish also lands there. PARKED exists because that
// used to be true of a whole systematic class — every queue-mode command to a sleeping
// device — and those rows all lapsed as TIMEOUT, blaming hardware that was never reached.
// 🔑 IT WALKS THE STALE SET IN PAGES, from a cursor. The set is every expired
// non-terminal row across every tenant, so its size is a property of the fleet and
// of how long an outage lasted — an instance coming back after a weekend with a
// held backlog per tenant can have a very large one, and loading it whole puts all
// of it in the pod at once. The cursor is the row id, which is stable and ascending
// (the same walk HeldCommands uses); expiry is a conditional update per row, so a
// row that moves on between pages is simply not expired by us, exactly as before.
func (api *Api) ExpireStale(ctx context.Context, now time.Time) (int64, map[string]int64, error) {
	// Repair legacy releases before expiry or redelivery, including rows
	// without a TTL. These cancellations do not count as expirations.
	if err := api.reconcileBatchCancellations(ctx); err != nil {
		return 0, nil, err
	}
	terminal := terminalStatusStrings()
	// The sweep is the writer that makes expiry fact, so it defines the horizon for
	// every reader — via the shared predicate rather than by being copied. Its
	// complement (liveWhere) is what DrainableCommands asks for, which is what keeps
	// "expirable" and "still deliverable" from overlapping or leaving a gap.
	expiredSQL, expiredArgs := expiredWhere(now)
	byFromStatus := make(map[string]int64)
	var after uint
	for {
		stale := make([]*Command, 0, expirePageSize)
		result := api.RDB.DB(ctx).
			Where("status NOT IN ?", terminal).
			Where(expiredSQL, expiredArgs...).
			Where("id > ?", after).
			Order("id ASC").
			Limit(expirePageSize).
			Find(&stale)
		if result.Error != nil {
			return sumCounts(byFromStatus), byFromStatus, result.Error
		}
		if len(stale) == 0 {
			return sumCounts(byFromStatus), byFromStatus, nil
		}
		for _, cmd := range stale {
			next, err := expiredTerminalFor(cmd.Status)
			if err != nil {
				// Left as it is: expiring it as anything would be a guess. It stays
				// visible here on every sweep until someone looks at the row.
				log.Error().Err(err).Uint("commandId", cmd.ID).Str("status", cmd.Status).
					Msg("Expiry sweep met a command in a status it cannot expire; leaving it untouched.")
				continue
			}
			expired, err := api.expireOne(ctx, cmd.ID, cmd.Status, next)
			if err != nil {
				return sumCounts(byFromStatus), byFromStatus, err
			}
			// Count against the state it lapsed FROM, and only when the conditional update
			// actually landed — a row that moved on between the scan and the write was
			// not expired by us and must not be reported as though it were. The total is
			// DERIVED from this breakdown rather than accumulated beside it: two counters
			// with separately-written rules can disagree, and one that has drifted from
			// the other is indistinguishable from a correct one at a glance.
			if expired {
				byFromStatus[cmd.Status]++
			}
		}
		// 🔴 THE CURSOR ADVANCES PAST THE LAST ROW SEEN, NOT PAST THE LAST ROW EXPIRED.
		// A row whose conditional update lost its race is still behind us; re-reading
		// from its id would hand the next page the same row forever, and the walk would
		// never end. The predicate is not what bounds this loop — the cursor is.
		after = stale[len(stale)-1].ID
	}
}

// sumCounts totals an expiry breakdown. ExpireStale reports both because they answer
// different operational questions, but only the breakdown is measured — the total is
// whatever it adds up to, by construction.
func sumCounts(byFromStatus map[string]int64) int64 {
	var total int64
	for _, n := range byFromStatus {
		total += n
	}
	return total
}

// expireOne applies one expiry, from the exact state the scan observed.
//
// Split out so the from-state predicate is directly testable: the race it guards
// against — the row moving on between ExpireStale's SELECT and its UPDATE — cannot
// be staged through the public API, but it can be staged here by writing a
// different status to the row and then asking this to expire the stale one.
//
// It reports whether THIS call performed the transition — false when it lost the race
// to a row that moved on after the scan, which is benign and not an error.
func (api *Api) expireOne(ctx context.Context, id uint, fromStatus, next string) (bool, error) {
	// Conditional update: only expire a command that is still in the EXACT state
	// the scan saw, and touch only the status column — never a full-row Save of
	// the pre-response snapshot. A device response (MarkResponse) that landed
	// since the scan made the command terminal, so this WHERE misses and the
	// response is preserved instead of being overwritten back to TIMEOUT/EXPIRED.
	//
	// 🔴 It pins the SCANNED status, not merely "still non-terminal", and the
	// difference is load-bearing now that the terminal depends on how far the
	// command got. A row that moved HELD→SENT between the scan and this write — a
	// wake drain claiming it, or the delivery sweep publishing it — would otherwise
	// be stamped EXPIRED ("never dispatched") microseconds after it was physically
	// dispatched, and the device's imminent answer would then be dropped by
	// MarkResponse's terminal guard: a lost response AND a mis-attributed count.
	// Pinning the from-state makes this write lose the race instead, leaving the row
	// live to expire on a later pass with the terminal its new state deserves.
	res := api.RDB.DB(ctx).Model(&Command{Model: gorm.Model{ID: id}}).
		Where("id = ? AND status = ?", id, fromStatus).
		Updates(terminalUpdate(CommandStatus(next), expiredOutcome(next), nil))
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// CommandsById gets commands by id. The empty-id case is a live hazard rather than an
// edge case — rdb.FindByIds carries the guard and the reason it has to exist.
func (api *Api) CommandsById(ctx context.Context, ids []uint) ([]*Command, error) {
	return rdb.FindByIds[Command](api.RDB.DB(ctx), ids)
}

// CommandsByToken gets commands by token.
func (api *Api) CommandsByToken(ctx context.Context, tokens []string) ([]*Command, error) {
	found := make([]*Command, 0)
	if err := rdb.FindByKeys(api.RDB.DB(ctx), &found, "token", tokens); err != nil {
		return nil, err
	}
	return found, nil
}

// Commands searches for commands matching the given criteria.
func (api *Api) Commands(ctx context.Context, criteria CommandSearchCriteria) (*CommandSearchResults, error) {
	// Each list generously allows rdb.MaxLookupKeys (1,000) raw entries, far more
	// than the enum vocabulary needs. Count duplicates too: this bounds SQL IN
	// expansion and request work, not distinct values. Refuse before ListOf's COUNT.
	if criteria.Statuses != nil && len(*criteria.Statuses) > rdb.MaxLookupKeys {
		return nil, limit.Exceeded("statuses", len(*criteria.Statuses), rdb.MaxLookupKeys)
	}
	if criteria.Outcomes != nil && len(*criteria.Outcomes) > rdb.MaxLookupKeys {
		return nil, limit.Exceeded("outcomes", len(*criteria.Outcomes), rdb.MaxLookupKeys)
	}
	start, err := commandRangeBound("startTime", criteria.StartTime)
	if err != nil {
		return nil, err
	}
	end, err := commandRangeBound("endTime", criteria.EndTime)
	if err != nil {
		return nil, err
	}
	results := make([]Command, 0)
	db, pag := api.RDB.ListOf(ctx, &Command{}, func(db *gorm.DB) *gorm.DB {
		if criteria.DeviceToken != nil {
			db = db.Where("device_token = ?", *criteria.DeviceToken)
		}
		if criteria.Status != nil {
			db = db.Where("status = ?", *criteria.Status)
		}
		// ANDed with Status above, per CommandSearchCriteria's contract. An empty
		// slice is "no filter", not "match nothing" — gorm renders an empty IN as a
		// NULL comparison, so honouring it literally would make the result depend on
		// the driver rather than on the query.
		if criteria.Statuses != nil && len(*criteria.Statuses) > 0 {
			db = db.Where("status IN ?", *criteria.Statuses)
		}
		// Same empty-means-unfiltered treatment as Statuses. A live command has a NULL outcome,
		// which matches no IN list, so filtering by outcome never returns an unfinished row.
		if criteria.Outcomes != nil && len(*criteria.Outcomes) > 0 {
			db = db.Where("outcome IN ?", *criteria.Outcomes)
		}
		// Filtered on the denormalized token rather than joining the batch, matching
		// DeviceToken above: an empty string is a filter that matches nothing (no
		// command carries an empty batch token), not a filter that is skipped. Only
		// Statuses gets the empty-means-unfiltered treatment, and that is a deliberate
		// API choice about a LIST argument, not something gorm forces.
		if criteria.BatchToken != nil {
			db = db.Where("batch_token = ?", *criteria.BatchToken)
		}
		// Written exactly as idx_commands_device_time's key expression, so the planner can use it.
		if start != nil {
			db = db.Where("COALESCE(sent_time, queued_time) >= ?", *start)
		}
		if end != nil {
			db = db.Where("COALESCE(sent_time, queued_time) <= ?", *end)
		}
		return db
	}, criteria.Pagination)
	db.Find(&results)
	if db.Error != nil {
		return nil, db.Error
	}
	return &CommandSearchResults{
		Results:    results,
		Pagination: pag,
	}, nil
}

// commandRangeBound parses one bound of a command search's time range: absent is no bound, and
// a value that is not RFC 3339 is an error rather than a silently unbounded search.
func commandRangeBound(name string, value *string) (*time.Time, error) {
	if value == nil {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, *value)
	if err != nil {
		return nil, fmt.Errorf("%s must be an RFC 3339 timestamp: %w", name, err)
	}
	t = t.UTC()
	return &t, nil
}

// sweepLockName namespaces the advisory lock that makes the expiry + redelivery
// sweep single-writer across replicas (distinct from the migration lock, so the two
// never contend).
const sweepLockName = "command-delivery-sweep"

// TrySweepLock runs fn while holding the cross-replica sweep lock, reporting whether
// it ran. It does NOT wait: a replica whose peer is already sweeping skips this pass.
//
// The lock lives here rather than in the processor because the invariant it protects
// is a model-level one — exactly one writer walking the QUEUED set — and because the
// processor talks to this API through an interface, so a lock reached around it could
// not be exercised in a test.
//
// Why a LOCK here when notification-management's escalation scheduler solves the same
// N-replica problem with a per-row CAS claim (ClaimEscalation) and no lock at all:
// escalation can claim because the claim IS the record it protects — one atomic UPDATE
// both wins the right to notify and marks the tier consumed. Command delivery cannot,
// because it must PUBLISH before it can mark. A claim that set SENT up front would lose
// the command outright whenever the publish then failed, and a claim that set it
// afterwards would not have prevented the duplicate. Claiming would therefore need a new
// intermediate state on the command lifecycle; a lock buys the same safety with no model
// change. Revisit if the sweep ever becomes a throughput bottleneck — the claim approach
// parallelizes across replicas where this serializes onto one.
func (api *Api) TrySweepLock(ctx context.Context, fn func() error) (bool, error) {
	return api.RDB.TryAdvisoryLock(ctx, rdb.AdvisoryLockKey(sweepLockName), fn)
}

// reconcileLockName namespaces the hold-reconcile pass's own advisory lock.
//
// 🔑 ITS OWN LOCK, NOT THE SWEEP'S, and the two are safe to run at once. Sharing would
// serialize a slow minutes-cadence walk of the withheld set against the 30-second
// delivery sweep, so a long reconcile pass would starve delivery — the fast path losing
// to the slow one, which is the wrong way round. They can overlap because every write
// on both paths is predicated on the exact state its scan observed: a release that
// races a claim, or a hold that races a release, matches zero rows and does nothing.
// The lock is here only to stop N replicas doing the SAME walk, which would be wasted
// reads rather than duplicate actuations — the reconcile publishes nothing.
const reconcileLockName = "command-delivery-hold-reconcile"

// TryReconcileLock runs fn while holding the cross-replica reconcile lock, reporting
// whether it ran. Like TrySweepLock it does not wait.
func (api *Api) TryReconcileLock(ctx context.Context, fn func() error) (bool, error) {
	return api.RDB.TryAdvisoryLock(ctx, rdb.AdvisoryLockKey(reconcileLockName), fn)
}

// PendingCommands returns every QUEUED command, oldest first. It is the delivery
// sweep's source; the caller passes a system context for the cross-tenant read.
//
// 🔑 HELD ROWS ARE DELIBERATELY EXCLUDED, and it is the presence gate that makes that
// safe. A held command is one the platform has decided not to send yet, so re-reading
// the whole withheld set every 30 seconds would be asking "has this device come back?"
// on a schedule, when the transports already answer that by telling us. For a fleet
// offline over a weekend it means an entire multi-day backlog re-read on every tick.
// Held rows leave HELD by a different door: the reconcile net's slower pass, and — once
// it exists — a wake on the device's return.
//
// (The set selected here is a SUBSET of what MarkSent will claim from — the sweep hands
// out QUEUED, while a claim also accepts HELD for the release paths. Subset, not
// equality: a state the sweep hands out but cannot then mark sent would be republished
// on every tick forever, which is what must never happen.)
//
// The ORDER BY is a strict improvement over the previous unordered read: delivery
// now follows enqueue order instead of whatever the planner returned.
//
// It is deliberately NOT capped. 🔑 THAT ARGUMENT SURVIVES ONLY BECAUSE THIS SELECTS
// QUEUED ALONE — see above. What is left is one tick of enqueue churn, which is the
// thing the reasoning below was written about. (HeldCommands reads the set that DOES
// accumulate, which is why that one is paged.)
//
// A naive `LIMIT n` makes that worse, not
// better, and the failure is not obvious: combined with oldest-first ordering, any
// command that can never be delivered (an oversized payload, a tenant whose stream
// is gone) keeps the smallest id and therefore occupies a slot in EVERY subsequent
// batch. Accumulate n of them and delivery stops platform-wide. A cap also silently
// ceilings throughput at n per sweep interval for the whole instance, and global-id
// ordering lets one tenant's backlog delay every other tenant behind it.
//
// ⚠️ THE TIE-BREAKER CLAUSE THAT USED TO SIT IN THAT PARAGRAPH WAS STALE AND SAID THE
// OPPOSITE OF THE TREE. It read "nothing in the data model breaks the tie — expiry only
// touches rows with an explicit expires_at, and ExpiresAt is optional", which stopped
// being true when the platform default TTL landed: both enqueue paths stamp expires_at
// from DefaultCommandTTL whenever the caller omits one, and ApplyDefaults floors that
// positive, so every command created through them carries a horizon. The wedge above is
// bounded at the TTL rather than unbounded — days, not forever — and a poison command now
// leaves the dispatchable set well before that, at the dispatch-failure bound (see
// ReleaseClaim).
//
// A correct bound on this read still needs more than that, and the attempt count is only
// the first of the three: it also needs ordering that de-prioritizes what was just tried,
// and per-tenant fairness so one backlog cannot monopolize a pass. Neither exists, so this
// read stays uncapped — an unbounded read that always makes progress beats a bounded one
// that can wedge.
func (api *Api) PendingCommands(ctx context.Context) ([]*Command, error) {
	found := make([]*Command, 0)
	heldSQL, heldArgs := dispatchableNowWhere(time.Now())
	// A command a device deletion covers is never offered: its claim would be refused on every
	// pass, and it would sit in this read until its time to live ran out.
	result := api.RDB.DB(ctx).Where("status IN ?", sweepableStatusStrings()).
		Where("(batch_id IS NULL OR EXISTS (?))", api.liveBatch(ctx)).
		Where(heldSQL, heldArgs...).
		Where("NOT EXISTS (?)", api.deletedCovers(ctx)).
		Scopes(api.agentDispatchScope(ctx)).
		Order("id ASC").Find(&found)
	if result.Error != nil {
		return nil, result.Error
	}
	return found, nil
}
