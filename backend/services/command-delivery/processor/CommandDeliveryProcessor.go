// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-command-delivery/config"
	"github.com/devicechain-io/dc-command-delivery/model"
	"github.com/devicechain-io/dc-command-delivery/presence"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/payloadredact"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/transport"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

// deliveryEnvelope is the JSON payload published to a device on the
// device-commands subject. The command is addressed by its connection token
// (DeviceToken) and carries its own token so the device can correlate a
// response back to the persisted command.
type deliveryEnvelope struct {
	Token       string           `json:"token"`
	DeviceToken string           `json:"deviceToken"`
	Name        string           `json:"name"`
	Payload     *json.RawMessage `json:"payload,omitempty"`

	// DispatchNonce names the claim this publish belongs to. A transport that finds the
	// device unreachable quotes it back when handing the command over, so a request still
	// in redelivery cannot park a row that has since been re-claimed and actuated. It is
	// opaque to a device and nothing needs to read it except the transport that may park.
	//
	// Not `omitempty`: every publish carries the nonce its claim minted (deliverCommand
	// builds the envelope after MarkSent), and the published contract says so, because a
	// device must echo it. The json tags of both envelopes are held to the committed
	// schemas in ../contract by contract_test.go.
	DispatchNonce string `json:"dispatchNonce"`
}

// responsePayloadText is a device's answer data as the *string MarkResponse takes: nil when
// the device sent none (absent or null). The payload is any JSON value, as the delivery
// envelope's is, so the response that mirrors it must accept the same; reading it as a Go
// string refused the whole envelope the moment a device answered with an object, and the
// refusal was an ack with no dead letter, leaving the command SENT until it timed out.
//
// A JSON string yields its text exactly as before (so what is stored for a device that
// answers with a string is unchanged, byte for byte). Any other JSON value is kept as its
// own JSON text, which the response_payload column, a JSON column, stores as that value.
//
// The field is a json.RawMessage so the published schema (which declares no type for it)
// and wirecontract see "any JSON value" rather than a Go string.
func responsePayloadText(p *json.RawMessage) *string {
	if p == nil {
		return nil
	}
	data := bytes.TrimSpace(*p)
	if len(data) > 0 && data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			// Unreachable: the envelope decoded, so a quoted value is a valid JSON string.
			s = string(data)
		}
		return &s
	}
	s := string(data)
	return &s
}

// responseEnvelope is the JSON payload a device publishes on the
// command-responses subject to report the outcome of a command.
type responseEnvelope struct {
	CommandToken string           `json:"commandToken"`
	Success      bool             `json:"success"`
	Payload      *json.RawMessage `json:"payload,omitempty"`
	Error        *string          `json:"error,omitempty"`

	// Reach says how far a command got, as the reporting transport saw it: empty when the
	// device answered (every native device, which never sends it), UNANSWERED when the exchange
	// was run and nothing came back, UNSENT when the transport refused it before the wire. It is
	// also read on success to withhold delivery evidence without a device answer, and must
	// stay byte-identical with the LwM2M adapter's envelope. A device can only mis-class its
	// OWN command with it, never another's.
	Reach model.Reach `json:"reach,omitempty"`

	// DispatchNonce is the value the device echoes from the delivery envelope it acted on,
	// and it is REQUIRED: an answer that carries none is refused and dead-lettered.
	//
	// 🔴 IT IS THE ONLY THING IN THIS ENVELOPE THAT THE DEVICE COULD NOT HAVE INVENTED, and
	// that is what it is for. Every other field is a claim; this one can only have come from
	// an envelope the platform published, so it is evidence that a specific dispatch reached
	// the device. That evidence is what settles the case this envelope could not previously
	// express: a publish that reports an error returns the command to the queue, the device
	// answers anyway because it did receive it, and the platform cannot tell that answer
	// from one to the dispatch it has since issued in its place — both leave the row reading
	// SENT. See model.MarkResponse.
	//
	// It is NOT `omitempty`, deliberately. A device is expected to send it, so the field
	// stays on the wire even when a client leaves it empty — which is what an operator sees
	// when they read a dead letter and ask why the answer was refused.
	DispatchNonce string `json:"dispatchNonce"`
}

// normalizeReach maps a reach this build does not understand onto UNANSWERED, the conservative
// class: it records the command as possibly-acted (UNKNOWN), which only ever asks MORE of an
// operator before a retry, where guessing REJECTED or NOT_DELIVERED would offer it as proven-safe.
func normalizeReach(r model.Reach) model.Reach {
	if r.Valid() {
		return r
	}
	return model.ReachUnanswered
}

// responseReach maps the previous release's LPWAN adapter's successful queued response to
// UNANSWERED for rolling upgrades. The subject identifies the device, so this only ever
// withholds evidence on the responder's own command: a device sending this payload can only
// under-claim, never forge delivery evidence.
//
// Remove in v1.6: the v1.5.0 outbound-connectors adapter sends reach UNANSWERED on a queued
// unconfirmed downlink itself, so once v1.5 is the previous minor (upgrades go one minor at a
// time) no pod still sends the reach-less shape this maps. Delete this and its legacy test
// cases, and call normalizeReach directly.
func responseReach(response responseEnvelope) model.Reach {
	if response.Success && response.Reach == "" && response.Payload != nil {
		payload := []byte(*response.Payload)
		var text string
		if json.Unmarshal(payload, &text) == nil {
			payload = []byte(text)
		}
		var queued map[string]string
		if json.Unmarshal(payload, &queued) == nil && len(queued) == 2 &&
			queued["stage"] == "queued" && queued["queueItemId"] != "" {
			return model.ReachUnanswered
		}
	}
	return normalizeReach(response.Reach)
}

// CommandDeliveryProcessor owns the command delivery lifecycle: it delivers
// queued commands to devices, consumes device responses, and runs a background
// expiry + redelivery sweep (ADR-012 #4).
type CommandDeliveryProcessor struct {
	Microservice *core.Microservice

	// Pass signals for the three maintenance tickers. They cannot adopt core.PeriodicTask —
	// all three share cproc.quit and the WaitGroup ExecuteStop joins with the response
	// consumer, so one close and one Wait serve them all and there is no octet to delete —
	// but the question an operator asks of them is the same one, so the answer has the same
	// shape. RecordPass keeps the classification (above all, that a pass cut short by
	// shutdown is not a fault) in one place rather than three.
	commandSweepMetrics      *core.PeriodicTaskMetrics
	holdReconcileMetrics     *core.PeriodicTaskMetrics
	strandedReconcileMetrics *core.PeriodicTaskMetrics
	CommandResponsesReader   messaging.MessageReader
	DeviceCommandsWriter     messaging.MessageWriter
	Api                      model.CommandDeliveryApi
	BrokerHandoff            *BrokerHandoff

	// Nil uses the API's advisory lock; tests can run the pass on SQLite.
	reconcileLock func(context.Context, func() error) (bool, error)

	// Hold keeps a command RESPONSE unacked, outside its delivery budget, while the relational
	// store cannot take writes (core/storehold). A response is the device's only copy of what it
	// did: at its last delivery it used to be lettered and acked, and the letter's write-back
	// needs the very store that was down. Nil holds nothing. Re-running MarkResponse is safe:
	// it settles by command and dispatch nonce, and an answer to an already-settled command is
	// refused (ErrCommandNotAnswerable), which is what a redelivery already meets.
	Hold *storehold.Holder

	// DeliveryMetrics is every Prometheus instrument this processor exports. It is
	// EMBEDDED BY VALUE, so every reader below still says cproc.ClaimsLost, and a
	// processor assembled by literal still gets the all-nil instruments those readers
	// already tolerate.
	//
	// 🔴 IT IS BUILT ONCE, IN THE INITIALIZE PHASE, AND HANDED IN. This processor is
	// constructed inside the NATS manager's oncreate callback, which runs on EVERY start
	// — it has to, because the processor holds a reader bound to the connection — so a
	// collector constructed here belongs to the wrong lifetime: it is registered again
	// whenever that callback is entered again, and MustRegister panics on the duplicate.
	DeliveryMetrics

	// TenantDeleted reports whether a tenant has been through the ADR-077 delete door.
	// A closure rather than the governance resolver type so this package needs no live
	// user-management to test. MAY BE NIL — read it through tenantDeleted, never
	// directly: this struct's fields are exported and it is built by literal in places
	// the constructor never runs.
	TenantDeleted func(tenant string) bool

	// SweepInterval is the operator-configured cadence of the delivery sweep. ZERO MEANS
	// "use the platform default" — read it through sweepInterval, never directly, for the
	// same reason the fields below carry that warning: this struct is exported and
	// assembled by literal in places the constructor never runs, so a zero here is an
	// unset field and not an operator asking for a zero-second tick.
	SweepInterval time.Duration

	// holdInterval and strandedInterval are the cadences of the two reconcile passes,
	// and ZERO MEANS "use the platform default" exactly as SweepInterval's zero does.
	// Unlike SweepInterval there is no operator knob behind either — the constants in
	// config are the only production values — so both are unexported, and the only thing
	// that sets them is a test.
	//
	// 🔑 THEY EXIST FOR THE REASON runSweepTicker WAS EXTRACTED FROM ExecuteStart: a loop
	// whose cadence nothing can reach is a loop whose SHUTDOWN nothing can drive. What has
	// to hold at shutdown is that ExecuteStop does not return while one of these passes is
	// still running, and a test cannot put a pass in flight at all if it must first wait
	// out a two-minute tick.
	holdInterval     time.Duration
	strandedInterval time.Duration
	// windowInterval is the spacing of the maintenance-window re-stamp pass, with the same
	// zero-means-default reading as its siblings.
	windowInterval    time.Duration
	lastWindowRestamp time.Time
	// windowCursor is where the next re-stamp pass resumes listing (tenant, window) pairs;
	// the zero value is the beginning.
	windowCursor model.WaitingWindow

	// WindowOpenings reads a maintenance window's current schedule from its owner, for the
	// re-stamp pass. MAY BE NIL, which turns the pass off and leaves stamps as written.
	WindowOpenings model.WindowOpeningResolver

	// GatewayCommands sends the command of a device behind a gateway. MAY BE NIL, and such a
	// command then stays queued.
	GatewayCommands GatewayCommandSender
	// Gateways says which gateway carries a device right now. MAY BE NIL with GatewayCommands.
	Gateways presence.GatewayResolver

	// Presence answers, for a batch of one tenant's devices, whether dispatching to
	// each is worth doing right now. MAY BE NIL — read it through presenceStates, never
	// directly.
	//
	// 🔴 NIL MEANS THE GATE IS OFF, AND OFF MEANS DELIVER. That is the same fail-open
	// every other authority on this path takes, and here it is the only safe direction:
	// a gate that withheld when it could not reach the projection would convert an
	// unreachable device-state into a platform-wide command stall. It is nil whenever
	// device-state is not deployed in this instance's profile, which is a supported
	// configuration, not a misconfiguration.
	Presence presence.Reader

	// PresenceGateOff names the configuration whose absence switched the presence gate off
	// at startup ("infrastructure.serviceAuth.secret", "infrastructure.deviceState.port", ...),
	// and is empty when the gate is wired. It is not read from Presence because the HTTP pull
	// channel layers a reader over a nil one, so a non-nil Presence does not mean presence is
	// being asked.
	//
	// 🔴 OFF MUST STAY LOUD FOR AS LONG AS IT COSTS SOMETHING. Off still means deliver -- see
	// Presence -- but a single WARN at startup scrolls away within the hour, and from then on
	// an ungated command looks exactly like a gated one. Every command the sweep or a nudge
	// dispatches while this is set is counted (PresenceGateOffDispatches) and the WARN is
	// repeated, naming the missing keys, at most once per presenceGateOffWarnEvery.
	PresenceGateOff string

	// presenceGateOffWarned is when the repeated gate-off WARN last fired, in unix
	// nanoseconds; the sweep and the nudge workers race for it, hence the atomic.
	presenceGateOffWarned atomic.Int64

	// SparkplugCommands is the deployment's derived capability flag: some Sparkplug source
	// publishes commands. FALSE (the zero value) is the behaviour that predates the feature,
	// byte for byte: a Sparkplug command is failed as undeliverable and no routing header is
	// stamped. Read by the sweep, the nudge and the hold reconciler alike, which must agree.
	SparkplugCommands bool

	// LpwanDownlink is the deployment's derived flag that the outbound-connectors LPWAN downlink
	// adapter is enabled: a command to a device that reports through an inbound integration is then
	// dispatched (stamped with its integration) instead of failed on sight. Chart-derived, never
	// authored.
	LpwanDownlink bool

	// CommandImpacts resolves a command's impact for the impact stamp (see dispatchHeaders).
	// MAY BE NIL, which leaves the stamp off; the adapter fails closed on an absent stamp.
	CommandImpacts model.CommandImpactResolver
	// impacts memoizes resolved impacts. Its zero value is ready to use, so a processor built
	// by literal needs no setup.
	impacts impactCache
	// impactTimeout overrides the batch deadline for impact resolution; zero means the default.
	// Only a test sets it.
	impactTimeout time.Duration

	// DisabledSource is where the disabled-device record is corrected from, at startup and every
	// few minutes (see DisabledGate.go). MAY BE NIL, and nil is a degraded mode, not a clean
	// one: the record then rests on the device-roster facts alone, so a device disabled before
	// this service first ran stays dispatchable until its next roster change. main logs that
	// loudly. With a source wired, dispatch for a tenant waits for that tenant's first read.
	DisabledSource DisabledSource

	// gateMu guards the sync's progress: whether the tenant list has been read, and which tenants
	// have not yet had their first successful read.
	gateMu      sync.Mutex
	gateBooted  bool
	gatePending map[string]bool
	// gateSynced remembers the tenants known to have been synced, so the shared marker is read
	// from the database once per tenant and not once per batch.
	gateSynced map[string]bool
	// gateSyncEvery and gateRetryEvery override the sync cadence; zero means the platform
	// defaults. Only a test sets them.
	gateSyncEvery  time.Duration
	gateRetryEvery time.Duration

	// dead records a device response that could not be recorded against its command
	// (ADR-024). Nil when no dead-letter sink is configured, in which case the response
	// is dropped as it was before. The sink stamps this service as the letter's source
	// and counts a lost letter on the process's dead_letter_lost_total.
	dead *deadletter.Sink
	// nudger is the bounded queue behind the dispatch nudge — the second dispatch path,
	// which puts a freshly enqueued command in front of a dispatcher without waiting for a
	// sweep tick (DeliveryMetrics.NudgeMetrics measures it). Unexported and built by the
	// constructor: the queue's depth, drop policy and worker count are the design, not
	// something a caller assembling this struct by literal should be able to restate. A
	// literal-built processor has none, and NudgeDevice is nil-receiver safe so that the
	// enqueue path is a no-op rather than a panic in that configuration.
	nudger *dispatchNudger

	// reconcileCursor is where the next reconcile pass resumes its walk of the withheld
	// set. Per-pod and reset on restart, which merely restarts the walk — it is a
	// position in a scan, not state anything depends on.
	reconcileCursor uint

	// strandedCursor is the same idea for the stranded-SENT walk, and it is load-bearing
	// in a way reconcileCursor is not: most rows this pass reads are DECLINED and stay
	// just as eligible, so without a cursor the walk would re-read the same undeclinable
	// page forever and never reach the rows it can act on.
	strandedCursor model.StrandedCursor

	lifecycle core.LifecycleManager
	quit      chan struct{}

	// periodic tracks the background passes ExecuteStart launches, so ExecuteStop can
	// WAIT for them rather than merely signalling them. Closing quit only asks a loop to
	// stop; without the join, ExecuteStop returns while a pass is still mid-flight, and
	// the caller (beforeMicroserviceStopped) goes straight on to close the database pool
	// underneath it. See ExecuteStop.
	periodic sync.WaitGroup

	// readPacer spaces out the retries after a non-EOF read error on the response stream
	// and ends the loop once the errors stop clearing. Built on first use by pacer(),
	// because this struct is also assembled by literal in tests that never run the
	// constructor.
	readPacer *core.ReadPacer
}

// pacer returns the response read loop's error pacer, building it on first use. It is
// touched only by the single read goroutine, which is the pacer's own contract.
func (cproc *CommandDeliveryProcessor) pacer() *core.ReadPacer {
	if cproc.readPacer == nil {
		cproc.readPacer = core.NewReadPacer(cproc.Microservice, "command responses")
	}
	return cproc.readPacer
}

// NewCommandDeliveryProcessor creates a new command delivery processor.
//
// tenantDeleted gates delivery on the ADR-077 tenant lifecycle. Nil disables the gate
// (every tenant reads live), matching the resolver's own fail-open, so an unwired gate
// behaves like an unreachable authority rather than stalling every tenant's commands.
//
// presenceReader is the presence gate, and nil disables it the same way — see the field.
//
// metrics is built once in the initialize phase (see NewDeliveryMetrics) and shared by
// every processor this service constructs, because this constructor runs again on every
// start.
func NewCommandDeliveryProcessor(ms *core.Microservice, responses messaging.MessageReader,
	commands messaging.MessageWriter, callbacks core.LifecycleCallbacks,
	api model.CommandDeliveryApi, tenantDeleted func(string) bool,
	presenceReader presence.Reader, dead *deadletter.Sink,
	metrics DeliveryMetrics) *CommandDeliveryProcessor {
	cproc := &CommandDeliveryProcessor{
		Microservice:           ms,
		CommandResponsesReader: responses,
		DeviceCommandsWriter:   commands,
		Api:                    api,
		DeliveryMetrics:        metrics,
		TenantDeleted:          tenantDeleted,
		Presence:               presenceReader,
		dead:                   dead,
	}
	// 🔴 THE NUDGER IS BUILT HERE AND STARTED IN ExecuteStart. Api.Nudger is bound to it
	// while the service is still wiring up, so a command created before the processor
	// starts must land in a buffer rather than on a nil interface — and a processor that
	// is constructed and never started must not leak workers.
	cproc.nudger = newDispatchNudger(cproc, cproc.NudgeMetrics)

	// 🔴 EXPORT BOTH PATHS AT ZERO, BEFORE EITHER HAS LOST A CLAIM. A CounterVec gathers
	// NOTHING until a label combination is first used. The chart's command-delivery
	// dashboard graphs this counter overall and per path, and on any instance that has
	// never lost a claim — which after B2's stand-down is the ordinary state — both
	// panels would read "No data" rather than zero: indistinguishable from a scrape that
	// is not reaching the service at all. (The board once also drove an instance picker
	// off this series; each instance now ships its own board scoped by a constant, but
	// the panels still need the zero.) It also makes "one path losing while the other is
	// silent" readable, since a silent path is then a zero series rather than no series.
	for _, path := range []dispatchPath{pathSweep, pathNudge} {
		if cproc.ClaimsLost != nil {
			cproc.ClaimsLost.WithLabelValues(string(path))
		}
	}

	// Create lifecycle manager.
	ipname := fmt.Sprintf("%s-%s", ms.FunctionalArea, "command-delivery-proc")
	cproc.lifecycle = core.NewLifecycleManager(ipname, cproc, callbacks)
	return cproc
}

// deliverPendingCommands fetches the still-QUEUED commands across tenants and puts each
// through the presence gate, which either dispatches it, withholds it, or fails it.
// Per-command errors are logged and skipped so one bad command does not abort the batch.
//
// Callers MUST hold the sweep lock (see sweepLocked). Publishing a command is a
// physical actuation, so running this concurrently on two pods sends the device the
// command twice.
// 🔴 IT RETURNS THE READ FAILURE RATHER THAN ONLY LOGGING IT. A pass whose very first query
// failed did none of its work, and swallowing that made the sweep report "complete" and stamp
// its last-success gauge every 30 seconds while the database was unreachable. That is the one
// state PassResult's doc calls out as the pair an operator most needs to tell apart, asserted
// on the series they alert from. Per-COMMAND errors are still logged and skipped: one bad
// command must not abort the batch, and it is not a fact about the pass.
func (cproc *CommandDeliveryProcessor) deliverPendingCommands(ctx context.Context) error {
	pending, err := cproc.Api.PendingCommands(core.WithSystemContext(ctx))
	if err != nil {
		log.Error().Err(err).Msg("unable to load pending commands for delivery")
		return fmt.Errorf("loading pending commands: %w", err)
	}
	for _, batch := range groupByTenant(pending, cproc.tenantDeleted) {
		cproc.deliverTenantBatch(ctx, batch, pathSweep)
	}
	return nil
}

// Nudger is the seam CreateCommand is bound to (model.CommandNudger). Wire it once the
// processor exists; nothing else in this package hands the queue out.
//
// 🔴 IT RETURNS AN EXPLICIT nil RATHER THAN THE FIELD WHEN THERE IS NO QUEUE. `return
// cproc.nudger` on a nil pointer produces a NON-NIL interface holding a nil pointer, so a
// caller's `if proc.Nudger() != nil` would read true for a processor that has no queue at
// all. Calling through it is harmless either way — NudgeDevice is nil-receiver safe — but a
// nil check that cannot detect nil is the kind of thing a later reader builds on.
func (cproc *CommandDeliveryProcessor) Nudger() model.CommandNudger {
	if cproc.nudger == nil {
		return nil
	}
	return cproc.nudger
}

// DrainDevice is the dispatch nudge's whole decision: one device, one tenant, dispatched
// now rather than on the sweep's next tick — or declined.
//
// 🔴 WHY A SECOND DISPATCH PATH IS SAFE AT ALL, AND WHERE THE SAFETY ACTUALLY LIVES. It is
// not the sweep lock: that exists to stop N replicas repeating one walk, and delivery is
// documented as single-sweeper, NOT exactly-once (see sweepLocked). It is the CLAIM.
// MarkSent is a compare-and-set that runs BEFORE the publish, so whichever of the two paths
// reaches a row second matches zero rows, declines, and counts a lost claim. That is why
// this must go through deliverTenantBatch/deliverCommand and must never grow a publish of
// its own: a second way to put a message on a device's subject would be a second way to
// actuate hardware, and the claim would no longer be standing in front of it.
//
// 🔴 IT DISPATCHES ONLY WHEN THE DEVICE HAS EXACTLY ONE QUEUED COMMAND, WHICH CLOSES THE
// REORDER BETWEEN ROWS BOTH PATHS CAN SEE. Per-device ordering is a delivery guarantee — a
// firmware update is a sequence whose order IS its meaning — and while both paths order by
// id, two dispatchers walking one backlog can still interleave BETWEEN rows: the sweep
// publishes row 1 while the nudge, holding a newer read, publishes row 2, and the device
// receives them in the wrong order with nothing in either path having done anything wrong.
// So the nudge refuses to reason about the interleaving and declines instead. What it gives
// up is a case it was never for; what it keeps is the case that matters — one command to an
// idle device, which is console dispatch and every REACT send-command.
//
// ⚠️ IT IS NOT A TOTAL ORDER GUARANTEE, AND THE GAP IS WORTH NAMING RATHER THAN IMPLYING
// OTHERWISE. The probe selects QUEUED, so a row the sweep has CLAIMED but not yet published
// is invisible to it, and a newer command's probe then reads "sole" and proceeds. Two
// interleavings follow, and only the second is reachable in practice:
//
//   - claim then a slow publish: the nudge must still do its probe, a presence read and its
//     own claim before publishing, so the sweep would have to stall between MarkSent and the
//     publish for longer than all of that. Scheduler-sized; practically closed.
//   - claim, publish FAILS, ReleaseClaim: the older row sits in SENT for the whole failed
//     publish — seconds, up to the JetStream ack timeout — and a newer command nudged inside
//     that window goes out first. This one is NEW with the nudge: before it, the sweep
//     re-read the backlog in id order and the older row went first.
//
// That residue is the same in-flight window MarkSentByToken already documents for
// double-publish, and closing it would need the claim to be visible to the probe — which is
// its own change. An older HELD or PARKED row is likewise invisible here, but it was equally
// invisible to the sweep (sweepableStatusStrings is QUEUED alone), so that is pre-existing
// rather than widened.
//
// 🔑 THE SOLE-COMMAND TEST IS THE WORKER'S OWN READ, NOT SOMETHING THE ENQUEUE DECIDED. A
// count taken inside CreateCommand would be stale by the time a worker acted on it, and
// stale in the dangerous direction: a second command enqueued in between would be invisible
// to a decision already made. Reading here means the answer describes the instant the
// dispatch happens.
//
// 🔴 IT APPLIES THE SAME GATES THE SWEEP DOES, BY CALLING THE SAME FUNCTIONS. groupByTenant
// carries the tenant lifecycle refusal — publishing is a physical actuation, so a command
// queued before an operator deleted the tenant must not fire a relay on an offboarded
// customer's hardware — and deliverTenantBatch carries the presence gate. Reimplementing
// either here would mean a gate that holds on one dispatch path and not the other, which is
// the same as not having it.
func (cproc *CommandDeliveryProcessor) DrainDevice(ctx context.Context, tenant, deviceToken string) {
	tenantCtx := core.WithTenant(ctx, tenant)
	queued, err := cproc.Api.QueuedCommandsForDevice(tenantCtx, deviceToken, model.NudgeProbeLimit)
	if err != nil {
		// Fails closed: no read, no dispatch. The sweep covers it, and a retry loop here
		// would hold a worker against an outage while the queue behind it filled.
		incrLabel(cproc.NudgeMetrics.Declined, declineReadFailed)
		log.Debug().Err(err).Str("tenant", tenant).Str("device", deviceToken).
			Msg("Could not read a device's queued commands for a dispatch nudge; the delivery sweep will.")
		return
	}
	if len(queued) == 0 {
		incrLabel(cproc.NudgeMetrics.Declined, declineNothingQueued)
		return
	}
	if len(queued) > 1 {
		incrLabel(cproc.NudgeMetrics.Declined, declineNotSole)
		return
	}
	// The tenant comes from the ROW, via groupByTenant, not from the request — the same
	// source the sweep gates on, so one lifecycle check answers for both paths.
	batches := groupByTenant(queued, cproc.tenantDeleted)
	if len(batches) == 0 {
		incrLabel(cproc.NudgeMetrics.Declined, declineTenantDeleted)
		return
	}
	for _, batch := range batches {
		cproc.deliverTenantBatch(ctx, batch, pathNudge)
	}
	incr(cproc.NudgeMetrics.Applied, 1)
}

// sweepInterval is the configured cadence, falling back to the platform default.
func (cproc *CommandDeliveryProcessor) sweepInterval() time.Duration {
	if cproc.SweepInterval > 0 {
		return cproc.SweepInterval
	}
	return config.DefaultSweepIntervalSeconds * time.Second
}

// holdReconcileInterval is the hold-reconcile cadence, falling back to the platform
// default. See the field for why it is settable at all.
func (cproc *CommandDeliveryProcessor) holdReconcileInterval() time.Duration {
	if cproc.holdInterval > 0 {
		return cproc.holdInterval
	}
	return config.HoldReconcileInterval * time.Second
}

// strandedReconcileInterval is the stranded-SENT cadence, same shape.
func (cproc *CommandDeliveryProcessor) strandedReconcileInterval() time.Duration {
	if cproc.strandedInterval > 0 {
		return cproc.strandedInterval
	}
	return config.StrandedReconcileInterval * time.Second
}

// dispatchPath names which of the two dispatch paths a delivery attempt came down.
//
// 🔴 IT IS AN EXPLICIT ARGUMENT AND NOT A CONTEXT VALUE OR A FIELD ON THE PROCESSOR. Both
// paths run concurrently in one process against one processor, so a field would be a data
// race that happened to read correctly most of the time, and a context value would make
// the label invisible at the call site — which is where a reader has to be able to see
// which path a publish belongs to. These are Prometheus label values, so the set is closed.
type dispatchPath string

const (
	// pathSweep is the periodic expiry + redelivery pass, holder of the sweep lock.
	pathSweep dispatchPath = "sweep"
	// pathNudge is the dispatch issued when a command is enqueued (see DrainDevice).
	pathNudge dispatchPath = "nudge"
)

// tenantBatch is one tenant's slice of a sweep tick.
type tenantBatch struct {
	tenant   string
	commands []*model.Command
}

// groupByTenant splits a cross-tenant read into per-tenant batches, dropping tenants that
// have been through the ADR-077 delete door. Both passes over commands share it — the
// delivery sweep and the hold reconciler — which is the point: the lifecycle gate belongs
// to every path that can put a command in front of a dispatcher, not only to the one that
// publishes.
//
// 🔴 THE ADR-077 REFUSAL HAPPENS HERE, BEFORE ANY BATCH IS BUILT, and that placement is
// deliberate: publishing is a PHYSICAL ACTUATION that happens BEFORE MarkSent, so a
// command queued before an operator deleted the tenant would otherwise fire a valve or a
// relay on an offboarded customer's hardware — and once the tenant's rows are swept, the
// actuation has already happened by the time MarkSent fails to find its row. The device
// acts, and the platform's only record is an error log about a command it can no longer
// describe. Dropping the tenant here also means no presence read is issued for it, so the
// gate never asks a deleted tenant's projection anything.
//
// 🔑 THE RECONCILER NEEDS IT JUST AS MUCH, AND THAT IS THE EASY ONE TO MISS. Releasing a
// hold is not an actuation, so it looks harmless — but it returns the row to QUEUED, and
// the sweep dispatches QUEUED. A release is an actuation one tick later.
//
// The refused rows are LEFT WHERE THEY ARE, not failed. They are about to be deleted with
// the rest of the tenant, so transitioning them would be writing into data being erased in
// order to describe the erasure; and if the purge is ever abandoned, an untouched command
// is the state an operator can reason about. It is a refusal, not a failure, so it is not
// logged either — one line per command per pass forever is how a correct refusal gets
// mistaken for an outage.
//
// Batches come back in first-seen order, which preserves PendingCommands' oldest-first
// ordering across tenants rather than handing the sweep whatever order a map iterates in.
func groupByTenant(pending []*model.Command, deleted func(string) bool) []tenantBatch {
	batches := make([]tenantBatch, 0)
	index := make(map[string]int, len(pending))
	for _, cmd := range pending {
		if deleted(cmd.TenantId) {
			continue
		}
		at, seen := index[cmd.TenantId]
		if !seen {
			at = len(batches)
			index[cmd.TenantId] = at
			batches = append(batches, tenantBatch{tenant: cmd.TenantId})
		}
		batches[at].commands = append(batches[at].commands, cmd)
	}
	return batches
}

// deliverTenantBatch reads presence once for the tenant, then applies the gate's verdict
// to each of its commands.
func (cproc *CommandDeliveryProcessor) deliverTenantBatch(ctx context.Context, batch tenantBatch,
	path dispatchPath) {
	tenantCtx := core.WithTenant(ctx, batch.tenant)
	// 🔴 A DISABLED DEVICE'S COMMANDS ARE WITHHELD BEFORE ANY OTHER VERDICT, on every path that
	// reaches here (the sweep, the nudge, an enable's resume). They are held, never cancelled
	// and never published, and a batch the record cannot be read for is left untouched.
	commands, ok := cproc.withholdDisabled(tenantCtx, batch.tenant, batch.commands)
	if !ok || len(commands) == 0 {
		return
	}
	batch.commands = commands
	states := cproc.presenceStates(tenantCtx, distinctDevices(batch.commands))
	// Impacts are resolved for the whole batch before the first claim; see resolveImpacts.
	cproc.resolveImpacts(tenantCtx, batch, states)
	// A refused claim is QUEUED again. Preserve its place at the head of
	// this device's backlog even if the link recovers during this batch.
	refused := make(map[string]bool)
	for _, cmd := range batch.commands {
		state := states[cmd.DeviceToken]
		route := routeFor(state)
		// A gateway that is not listening refuses every device behind it.
		link := cmp.Or(route.gateway, cmd.DeviceToken)
		if refused[link] {
			continue
		}
		// Every path finishes a started claim without cancellation; stop here
		// before the next claim so shutdown does not drain the remaining batch.
		if ctx.Err() != nil {
			return
		}
		// 🔴 A MISSING KEY READS AS State{Known:false}, WHICH Decide ANSWERS Dispatch.
		// That is the fail-open, and it carries three separate cases on one line: a
		// device the projection has never seen, a device whose chunk of the read failed,
		// and an instance with no gate wired at all. All three must deliver.
		switch presence.Decide(state, cproc.capabilities()) {
		case presence.Defer:
			incr(cproc.DispatchDeferred, 1)
		case presence.Hold:
			cproc.holdCommand(tenantCtx, cmd)
		case presence.Undeliverable:
			cproc.failUndeliverable(tenantCtx, cmd)
		default:
			cproc.noteUngatedDispatch(time.Now())
			if err := cproc.deliverCommand(ctx, cmd, path, route); err != nil {
				if errors.Is(err, messaging.ErrDevicePublishUnavailable) {
					refused[link] = true
				}
				log.Error().Err(err).Uint("command", cmd.ID).Str("device", cmd.DeviceToken).
					Msg("unable to deliver command")
			}
		}
	}
}

// presenceGateOffWarnEvery bounds how often the gate-off WARN repeats while commands keep
// being dispatched without a presence check: often enough that it is on the page of log an
// operator reads, rarely enough that a busy fleet does not bury everything else under it.
const presenceGateOffWarnEvery = time.Hour

// noteUngatedDispatch records one command about to be dispatched with no presence check
// because the gate is switched off, and repeats the startup WARN when it is due. A no-op
// while the gate is wired.
func (cproc *CommandDeliveryProcessor) noteUngatedDispatch(now time.Time) {
	if cproc.PresenceGateOff == "" {
		return
	}
	incr(cproc.PresenceGateOffDispatches, 1)
	last := cproc.presenceGateOffWarned.Load()
	if last != 0 && now.Sub(time.Unix(0, last)) < presenceGateOffWarnEvery {
		return
	}
	// One winner per period: a racing worker that loses the swap has been beaten to the
	// same WARN, not denied one of its own.
	if !cproc.presenceGateOffWarned.CompareAndSwap(last, now.UnixNano()) {
		return
	}
	log.Warn().Str("missing", cproc.PresenceGateOff).
		Msg("The presence gate is still OFF because its configuration is missing; commands are being " +
			"dispatched without a presence check, so those to offline devices are published and dropped " +
			"by the broker. Set the missing keys and restart command-delivery. " +
			"Counted in command_delivery_presence_gate_off_dispatches_total.")
}

// distinctDevices reduces a batch to the devices it targets. A tenant with a hundred
// queued commands to three devices asks about three.
func distinctDevices(commands []*model.Command) []string {
	seen := make(map[string]bool, len(commands))
	tokens := make([]string, 0, len(commands))
	for _, cmd := range commands {
		if !seen[cmd.DeviceToken] {
			seen[cmd.DeviceToken] = true
			tokens = append(tokens, cmd.DeviceToken)
		}
	}
	return tokens
}

// presenceStates reads the projection for one tenant's devices, answering an empty Read
// — whose every lookup then reads as "unknown", hence Dispatch — when the gate is
// unwired.
//
// 🔴 A FAILED READ MUST NOT WITHHOLD. The gate exists to stop commands being thrown at
// devices that cannot receive them; it is not an authority on whether the platform is
// allowed to dispatch. Treating an unreachable device-state as "everything is absent"
// would convert one service's outage into a platform-wide command stall, which is a
// strictly worse failure than the silent loss the gate prevents. The counter is what
// stops that fail-open being invisible.
//
// 🔑 SO THIS SIDE DELIBERATELY DOES NOT CALL presence.Resolved. A device nobody could ask
// about and a device the projection has never seen get the same answer here — dispatch —
// and that equivalence is written down as a decision rather than left to be re-derived,
// because the OTHER caller (the hold reconciler) owes them different answers and asks
// Resolved for exactly that reason. What the partial read buys is narrower: the chunks
// that DID succeed still gate their own devices, so an outage midway through a large
// tenant un-gates one page of commands instead of all of them.
//
// The meter counts once per tenant pass, not once per failed chunk: it answers "can the
// gate see presence", and per-chunk counting would make one outage read as ten times
// worse on a large tenant than on a small one.
func (cproc *CommandDeliveryProcessor) presenceStates(ctx context.Context, devices []string) map[string]presence.State {
	if cproc.Presence == nil {
		return nil
	}
	states, err := cproc.Presence.StatesFor(ctx, devices)
	if err != nil {
		incr(cproc.PresenceReadErrors, 1)
		var ungated, deferred int
		for _, device := range devices {
			s := states[device]
			if s.PullUnknown {
				deferred++
			} else if !s.Known && !s.PullChannel {
				ungated++
			}
		}
		log.Warn().Err(err).Int("asked", len(devices)).Int("answered", len(states)).
			Int("presenceUnknown", ungated).Int("channelUndecided", deferred).
			Msg("Devices with no presence answer dispatch ungated; devices whose command channel is undecided stay queued.")
	}
	return states
}

// holdCommand withholds one command whose device is authoritatively absent.
//
// A lost race is DEBUG, not an error: it means another dispatcher claimed the row between
// the sweep's read and this write, which is the conditional update doing its job.
func (cproc *CommandDeliveryProcessor) holdCommand(ctx context.Context, cmd *model.Command) {
	held, err := cproc.Api.HoldCommand(ctx, cmd.ID)
	if err != nil {
		log.Error().Err(err).Uint("command", cmd.ID).Str("device", cmd.DeviceToken).
			Msg("unable to withhold a command for an absent device")
		return
	}
	if !held {
		log.Debug().Str("command", cmd.Token).
			Msg("A command left QUEUED between the sweep's read and its hold; another dispatcher has it.")
		return
	}
	incr(cproc.HoldsPlaced, 1)
}

// failUndeliverable ends one command whose transport cannot carry a command at all.
func (cproc *CommandDeliveryProcessor) failUndeliverable(ctx context.Context, cmd *model.Command) {
	failed, err := cproc.Api.MarkUndeliverable(ctx, cmd.ID, undeliverableReason)
	if err != nil {
		log.Error().Err(err).Uint("command", cmd.ID).Str("device", cmd.DeviceToken).
			Msg("unable to fail an undeliverable command")
		return
	}
	if !failed {
		return
	}
	incr(cproc.UndeliverableFailed, 1)
	log.Warn().Str("command", cmd.Token).Str("device", cmd.DeviceToken).
		Msg("Failed a command to a device whose transport has no command path; it was never dispatched.")
}

// undeliverableReason is what the tenant reads on the failed command.
//
// It names the PLATFORM as the cause, twice over. The device did nothing wrong, and a
// message that reads like a delivery failure sends an operator to check hardware that is
// working perfectly. Nor is it the protocol's fault — Sparkplug does define a command
// message; what is missing is our path for carrying one. "Does not support commands"
// would be a claim about the transport, and it would be false.
//
// It leads with the stable code, so a caller can recognize the outcome without matching prose:
// the transport is recognized and has no command path in this build.
const undeliverableReason = model.CommandTransportUnsupported + ": This platform has no command delivery path for the device's " +
	"transport, so the command was never dispatched."

// incr adds to an optional counter, skipping a nil one so a literal-built processor
// needs no metrics registry.
func incr(c prometheus.Counter, n float64) {
	if c != nil {
		c.Add(n)
	}
}

// incrLabel adds one to a labelled counter, tolerating an unwired vector for the same
// reason incr tolerates a nil counter: this struct is assembled by literal in tests.
func incrLabel(c *prometheus.CounterVec, label string) {
	if c != nil {
		c.WithLabelValues(label).Inc()
	}
}

// tenantDeleted answers the ADR-077 gate, tolerating an unwired closure.
//
// A method rather than a normalization in the constructor because this struct's fields
// are exported and it is assembled by literal — today only by this package's own test
// fixture, but that is enough: a constructor-only guarantee is one a literal can silently
// drop, and what it drops here is a nil call on the delivery sweep. A gate that crashes
// the sweep when unwired is strictly worse than one that is off, and "off" is the same
// fail-open the resolver behind it takes when it cannot reach user-management.
//
// 🔴 The cost of the fixture skipping the constructor is real and was paid: with the
// plumbing untested, deleting `TenantDeleted: tenantDeleted` from the constructor
// disabled the gate in every shipped binary and left the whole suite green.
// TestConstructorWiresBothDeliveryGates is what closes that, and it is the reason this
// accessor is not a licence to keep testing around the constructor.
func (cproc *CommandDeliveryProcessor) tenantDeleted(tenant string) bool {
	return cproc.TenantDeleted != nil && cproc.TenantDeleted(tenant)
}

// deliverCommand claims a single command, then publishes it to its device's subject.
//
// 🔴 CLAIM BEFORE PUBLISH, NOT AFTER, AND THE ORDER IS THE WHOLE POINT. Publishing first
// left a window between the publish and the mark in which another dispatcher — the LwM2M
// wake drain, or the release path — could claim the same row and actuate the device a
// second time. A command is a physical movement of real hardware, so a duplicate is not a
// bookkeeping wrinkle.
//
// Claiming first inverts the risk: the failure mode becomes a row claimed but not
// published, which ReleaseClaim returns to QUEUED for the next tick. A command delivered
// late is recoverable; a command delivered twice is not.
//
// 🔑 "FOR THE NEXT TICK" IS NOT FOREVER. The release counts the failed dispatch, and a
// command whose publish keeps failing reaches the configured bound and stops on FAILED
// rather than being re-queued another twenty thousand times over its TTL. That decision is
// the API's, not this function's — see releaseFailedClaim and model.ReleaseClaim.
func (cproc *CommandDeliveryProcessor) deliverCommand(ctx context.Context, cmd *model.Command,
	path dispatchPath, route routing) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Cancellation is observed only before the claim starts. An autocommit UPDATE
	// can commit even when cancellation makes the driver report an error, so the
	// claim itself and every subsequent publish/release step must finish on every
	// dispatch path, including the sweep. The batch loop stops further claims.
	// Retain tenant values and the writer's own publish bound during shutdown.
	tenantCtx := core.WithTenant(ctx, cmd.TenantId)
	tenantCtx = context.WithoutCancel(tenantCtx)
	if control.Enforced {
		handled, err := cproc.brokerDispatch(model.WithDispatchRoute(tenantCtx, string(path)), cmd, route)
		if handled || err != nil {
			return err
		}
	}
	// Published to the TARGET DEVICE's subject, not the tenant's. Before this, every
	// command went to one tenant-wide subject that every device in the tenant was
	// granted to subscribe to, so isolation between devices rested entirely on each
	// device choosing to filter on the envelope's deviceToken. A device that simply
	// did not filter — or a compromised one — read every command in the tenant,
	// payloads included. The subject now carries the device, and the broker grant is
	// narrowed to match, so the isolation is enforced rather than requested.
	// Claim first. A refusal can mean another dispatcher got there, expiry, or a gate
	// closing since the read. None may publish; the existing counters record refusals.
	claimCtx, leave, err := cproc.Api.EnterShadowSend(tenantCtx)
	if err != nil {
		return err
	}
	defer leave()
	if route.transport == transport.LwM2M {
		claimCtx = model.WithLwM2MBroker(claimCtx)
	}
	var to model.GatewayDispatch
	if route.gateway != "" {
		var same bool
		if to, same, err = cproc.gatewayNow(tenantCtx, cmd, route.gateway); err != nil || !same {
			return err // still queued; the next pass sees the device's new route
		}
		// The assignment can still change in the milliseconds between that answer and this claim.
		claimCtx = model.WithGatewayDispatch(claimCtx, to)
	}
	nonce, claimed, err := cproc.Api.MarkSent(model.WithDispatchRoute(claimCtx, string(path)), cmd.ID)
	if err != nil {
		return err
	}
	if !claimed {
		if cproc.refusedForDisabled(tenantCtx, cmd) {
			incr(cproc.ClaimsRefusedDisabled, 1)
			log.Debug().Str("command", cmd.Token).Str("device", cmd.DeviceToken).
				Msg("Not publishing a command whose device was disabled after this dispatch read the record; it stays undelivered and the next sweep holds it.")
			return nil
		}
		incrLabel(cproc.ClaimsLost, string(path))
		log.Debug().Str("command", cmd.Token).Str("device", cmd.DeviceToken).
			Msg("Command is no longer claimable; not publishing it.")
		return nil
	}

	// 🔴 THE ENVELOPE IS BUILT AFTER THE CLAIM BECAUSE IT CARRIES THE CLAIM'S NONCE. A
	// transport that finds the device unreachable hands the command back by naming the
	// dispatch it was given, so a request still in redelivery cannot park a row that has
	// since been re-claimed and run. Marshalling before the claim would have nothing to
	// name. (See model.Command.DispatchNonce.)
	msg, err := cproc.commandMessage(cmd, nonce, route)
	if err == nil && route.gateway != "" {
		msg.Value, err = gatewayEnvelope(cmd, msg.Value, to.StoreID, to.DeviceID, false)
	}
	if err != nil {
		// The claim is already placed, so a marshal failure must undo it rather than
		// leave a row reading SENT for a command no transport will ever see.
		//
		// 🔑 A MARSHAL FAILURE IS THE POISON CASE THE BOUND EXISTS FOR, not a transient
		// one: the same envelope will not marshal on the next tick either. It goes through
		// the same counted release as a publish failure, so it reaches the bound and stops,
		// rather than being retried forever because it never touched the network.
		if _, settleErr := model.SettleShadowPublish(claimCtx, cmd.ID, nonce, err, true); settleErr != nil {
			return errors.Join(err, settleErr)
		}
		cproc.releaseFailedClaim(tenantCtx, cmd, nonce,
			"Could not release a command whose envelope would not marshal.")
		return err
	}
	// MQTT hands off here. The downlink adapters additionally confirm the
	// envelope nonce immediately before sending to their transport.
	var handoffErr error
	if checker, ok := cproc.Api.(interface {
		CheckDispatchHandoff(context.Context, *model.Command, string) error
	}); ok {
		handoffErr = checker.CheckDispatchHandoff(tenantCtx, cmd, nonce)
	} else if control.Enforced {
		handoffErr = errors.New("dispatch handoff cannot be verified")
	}
	if handoffErr != nil {
		if _, err := model.SettleShadowPublish(claimCtx, cmd.ID, nonce, handoffErr, true); err != nil {
			return errors.Join(handoffErr, err)
		}
		if err := cproc.Api.DeferClaim(tenantCtx, cmd.ID, nonce); err != nil {
			incr(cproc.ClaimsStranded, 1)
			return errors.Join(handoffErr, err)
		}
		return handoffErr
	}
	// Record uncertainty before leave, even if the writer panics. A send on
	// a live socket can still reach the broker without an acknowledgement.
	writer := cproc.DeviceCommandsWriter
	barrier := messaging.DevicePublishBarrier(writer)
	uncertain := true
	defer func() {
		if uncertain {
			model.ShadowPublishFailed(claimCtx, barrier)
		}
	}()
	// The link may connect, or change sockets, after the capture above. Take
	// the socket that carried the request, or none if it was never sent.
	var notSent bool
	if route.gateway != "" {
		// This does not use the writer's socket, so nothing can prove later that a failed send
		// ended: an unconfirmed one stays on record until the process stops.
		barrier = messaging.PublishBarrier{}
		err = cproc.sendThroughGateway(tenantCtx, cmd, route.gateway, "sent", msg.Value)
	} else {
		barrier, notSent, err = messaging.WriteTracked(tenantCtx, writer, cmd.DeviceToken, msg)
	}
	refused := errors.Is(err, messaging.ErrDevicePublishUnavailable)
	uncertain = err != nil && !refused && !notSent
	open, settleErr := model.SettleShadowPublish(claimCtx, cmd.ID, nonce, err, !uncertain)
	if open || settleErr != nil {
		writer.HandleResponse(err)
		return errors.Join(err, settleErr)
	}
	if err != nil {
		writer.HandleResponse(err)
		if refused {
			// No request entered the socket or a reconnect buffer. Even a
			// burst of nudges during a restart must not exhaust the command.
			if deferErr := cproc.Api.DeferClaim(tenantCtx, cmd.ID, nonce); deferErr != nil {
				incr(cproc.ClaimsStranded, 1)
				return errors.Join(err, deferErr)
			}
			return err
		}
		if route.gateway != "" {
			// The gateway may have it. The command stays sent and is repeated under the same nonce;
			// without an answer it ends with its outcome unknown.
			return err
		}
		// The transport may already have confirmed the publish despite a lost
		// acknowledgement. Only release the dispatch we published.
		cproc.releaseFailedClaim(tenantCtx, cmd, nonce,
			"Could not release a command whose publish failed.")
		return err
	}
	writer.HandleResponse(nil)
	return nil
}

func (cproc *CommandDeliveryProcessor) commandMessage(cmd *model.Command, nonce string, route routing) (messaging.Message, error) {
	envelope := deliveryEnvelope{
		Token:         cmd.Token,
		DeviceToken:   cmd.DeviceToken,
		Name:          cmd.Name,
		DispatchNonce: nonce,
	}
	if cmd.Payload != nil {
		raw := json.RawMessage(*cmd.Payload)
		envelope.Payload = &raw
	}
	value, err := json.Marshal(envelope)
	if err != nil {
		return messaging.Message{}, err
	}
	return messaging.Message{
		Key:     []byte(cmd.Token),
		Value:   value,
		Headers: cproc.dispatchHeaders(cmd, route),
	}, nil
}

// refusedForDisabled reports whether a refused claim was refused because the command's device is
// now disabled, rather than expired or lost to another dispatcher. MarkSent folds the disabled record into
// its own predicate and cannot say which predicate refused, so the record is asked afterwards.
//
// It is a classification for the log and the counters only, never a decision: nothing is
// published either way, and a read error or a missing reader answers false, which reports the
// refusal as the lost claim it was always reported as. The read runs only on a refused claim,
// so a healthy sweep pays nothing for it.
func (cproc *CommandDeliveryProcessor) refusedForDisabled(ctx context.Context, cmd *model.Command) bool {
	// An expired command belongs to the expiry sweep even if its device is disabled too.
	if cmd.ExpiresAt.Valid && cmd.ExpiresAt.Time.Before(time.Now()) {
		return false
	}
	reader := cproc.gateReader()
	if reader == nil {
		return false
	}
	disabled, err := reader.DisabledAmong(ctx, []string{cmd.DeviceToken})
	return err == nil && disabled[cmd.DeviceToken]
}

// releaseFailedClaim hands a claimed-but-undispatched command back, counting the failed
// dispatch, and reports what happened to the row.
//
// 🔑 THE RELEASE HAS TWO OUTCOMES NOW AND ONLY THE API KNOWS WHICH ONE HAPPENED. It counts
// the failure and compares it against the bound in the same statement, so QUEUED ("we will
// try again") and FAILED ("we have stopped trying") are decided there and reported back.
// Deriving it here from anything read earlier would be guessing at a race with another
// dispatcher releasing the same row.
//
// strandedMsg is the caller's own account of what it was releasing, used only when the
// release itself fails — the case that leaves the row reading SENT and is why
// ClaimsStranded exists.
func (cproc *CommandDeliveryProcessor) releaseFailedClaim(tenantCtx context.Context,
	cmd *model.Command, nonce, strandedMsg string) {
	landed, _, rerr := cproc.Api.ReleaseClaim(tenantCtx, cmd.ID, nonce)
	if rerr != nil {
		incr(cproc.ClaimsStranded, 1)
		log.Error().Err(rerr).Str("command", cmd.Token).Msg(strandedMsg)
		return
	}
	if landed == model.CommandFailed {
		incr(cproc.DispatchesExhausted, 1)
		log.Warn().Str("command", cmd.Token).Str("device", cmd.DeviceToken).
			Msg("Stopped retrying a command the platform could not publish; it is FAILED rather " +
				"than left to expire as TIMEOUT against a device it never reached.")
	}
}

// readLoop drains the command-responses stream, matching each device response to its
// command, until the context is cancelled, the reader reports EOF, or a run of non-EOF read
// errors outlasts the pacer's budget.
//
// 🔑 THIS LOOP'S SILENT FAILURE PRODUCES WRONG DATA, NOT JUST MISSING DATA, which is why it
// ends the process rather than retrying forever. Commands go on being dispatched while
// nothing settles them, so every one of them rides SENT to its TTL and terminalizes as
// TIMEOUT — which blames the device for a fault on this side of the wire. A restarted pod
// re-reads the unacked responses; a pod spinning quietly on a read error never does.
func (cproc *CommandDeliveryProcessor) readLoop(ctx context.Context) {
	messaging.RunConsumer(ctx, cproc.CommandResponsesReader, cproc.pacer(), func(msg messaging.Message) bool {
		return cproc.handleResponse(ctx, msg)
	})
}

// handleResponse matches a single device response to its command, and reports whether the
// read loop should carry on. Undecodable messages (or messages with no parseable tenant) are
// logged and skipped; nothing a response can contain ends the loop.
func (cproc *CommandDeliveryProcessor) handleResponse(ctx context.Context, msg messaging.Message) bool {
	// RED metrics for this response (E13): start timing now that we hold a
	// message, and record its disposition exactly once on whichever return
	// path it leaves by.
	done := cproc.metrics.Start()

	// Derive the per-message tenant from the subject (fail-closed). A response
	// we cannot route to a tenant is poison: ack it so it does not redeliver.
	tenantCtx, tenant, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
	if !ok {
		log.Warn().Str("correlation", msg.CorrelationID()).Msg(fmt.Sprintf("Skipping command response with no parseable tenant in subject %q", msg.Subject))
		_ = msg.Ack()
		done(core.ResultInvalid)
		return true
	}

	// ...and the responding DEVICE from the same subject, for the same reason and with
	// the same fail-closed disposition.
	//
	// 🔴 THE SUBJECT, NEVER THE PAYLOAD. A device's signed grant permits publishing only
	// to its own response subject, so this token is one the broker has already verified;
	// the identical-looking field in the JSON would be whatever the sender typed. That
	// difference is the entire fix for a device settling another device's command, and it
	// evaporates the moment anyone reads the body instead.
	//
	// A subject we cannot parse a device out of is poison rather than a message to
	// process anonymously: MarkResponse has no anonymous mode, and inventing one here
	// would be a way back to the behaviour this replaced.
	responder, ok := messaging.ParseDeviceFromScopedSubject(msg.Subject, messaging.SubjectCommandResponses)
	if !ok {
		log.Warn().Str("correlation", msg.CorrelationID()).Msg(fmt.Sprintf("Skipping command response with no parseable device in subject %q", msg.Subject))
		_ = msg.Ack()
		done(core.ResultInvalid)
		return true
	}

	// An undecodable payload is poison: ack it so it does not redeliver.
	var response responseEnvelope
	if err := json.Unmarshal(msg.Value, &response); err != nil {
		log.Warn().Err(err).Str("correlation", msg.CorrelationID()).Msg("Skipping undecodable command response")
		// Acked, not retried (the same bytes decode the same way), but RECORDED: the subject
		// gave a tenant and a device, so the letter can be filed truthfully, and it is the
		// only trace that the device answered at all. The command it was answering is
		// unknown, so the letter names the responding device instead.
		cproc.deadLetterResponse(tenantCtx, msg, responder, "", err, deadletter.ReasonUnprocessable,
			"a device published a command response that is not a decodable response envelope, "+
				"so it could not be matched to a command and was not recorded against one")
		_ = msg.Ack()
		done(core.ResultInvalid)
		return true
	}

	// 🔴 AFTER AN AMBIGUOUS COMMIT A RE-RUN LETTERS AN ANSWER THAT WAS APPLIED. If MarkResponse's
	// COMMIT succeeded but its acknowledgement was lost (a connection reset), the hold (or a
	// redelivery) runs it again against a command that is no longer answerable and gets
	// ErrCommandNotAnswerable, which is lettered below as unprocessable. The command is already
	// settled, so the letter is a redundant record, not a loss: benign, and the same thing a
	// redelivery has always done.
	if err := cproc.Hold.RunCtx(ctx, tenantCtx, []messaging.Message{msg}, func(c context.Context) error {
		_, e := cproc.Api.MarkResponse(c, response.CommandToken, responder,
			response.DispatchNonce, response.Success, responseReach(response), responsePayloadText(response.Payload), response.Error)
		return e
	}); err != nil {
		// A device answering for a command it does not own is refused, and the refusal is
		// TERMINAL, not transient: the same message would be refused on every redelivery,
		// so retrying it only burns the delivery budget. Ack it, count it as invalid, and
		// say so — the log line and the counter are the only places this is visible, and a
		// silent drop here would turn a device misbehaving (or a dispatcher misrouting)
		// into a command that merely never finishes.
		if errors.Is(err, model.ErrResponderNotCommandOwner) {
			incr(cproc.ResponsesRefused, 1)
			log.Warn().Err(err).Str("device", responder).Str("command", response.CommandToken).
				Str("correlation", msg.CorrelationID()).
				Msg("Refusing a command response from a device that does not own the command")
			_ = msg.Ack()
			done(core.ResultInvalid)
			return true
		}
		// The device owns the command, but the command is not in a state its answer can
		// settle — the platform holds it QUEUED or HELD. TERMINAL, and RECORDED rather than
		// dropped: this is a real answer from the right device, and the reason there is no
		// live row to put it against is usually that a publish reported an error and the
		// command was returned to the queue, which means it is also about to go out again.
		//
		// 🔴 IT IS DEAD-LETTERED WHERE THE REFUSED-RESPONSE PATH ABOVE IS NOT, and the
		// difference is ownership. That path declines a claim from a device the command does
		// not belong to, and filing it under the command's tenant would record one device's
		// message as another's answer. Here the responder IS the command's device, so the
		// letter says exactly what happened.
		//
		// 🔑 NOT RETRIED, AND THE REASON IS NOT ONLY COST. See ErrCommandNotAnswerable: a
		// redelivery usually meets the same refusal, and when it does not it is because the
		// row has been re-dispatched meanwhile — so it would settle the new dispatch with the
		// old dispatch's answer.
		//
		// ⚠️ "NOT RETRIED" IS A DECISION THIS CODE MAKES, NOT AN INVARIANT IT ENFORCES, and
		// the distinction is worth writing down rather than leaving to be assumed. Nothing
		// here can prevent a redelivery: the ack below can fail, and JetStream will then
		// deliver the message again whatever this branch decided. That redelivery meets
		// whatever state the row is in by then — including a re-dispatched SENT row, which
		// it would settle with this answer. What bounds it is that the window is small and
		// the outcome is the one already described above, not a guard. The same is true of
		// every `_ = msg.Ack()` in this file; it is called out here because the sentence
		// above would otherwise read as a promise.
		// The device owns the command and gave a real answer, but the answer does not name
		// the dispatch it is answering — either it names none at all, or it names one the
		// command has moved off. Both are TERMINAL for the message and both are RECORDED,
		// for the same reasons the branch below is: a redelivery meets the same refusal,
		// and the answer itself is real and worth being able to find.
		//
		// 🔴 A LETTER IS WRITTEN HERE WHERE AN EXHAUSTED DISPATCH GETS NONE, AND THE
		// DIFFERENCE IS WHAT THE ORIGINAL IS. That decision (see DeliveryMetrics.
		// DispatchesExhausted) turns on the give-up's original being a ROW that survives,
		// carrying its own terminal status and failure count, already queryable — so a
		// letter would put a second entry in front of an operator for one event. Here the
		// original is a MESSAGE. The device's answer exists only on a stream with a seven-day
		// age limit and a byte ceiling, the command row records nothing about it because the
		// whole point is that it was not written there, and no reconciler can reconstruct it:
		// only the device knows what it did. Dropping it would destroy the one copy.
		//
		// 🔴 THEY ARE COUNTED APART, AND THE TWO NUMBERS ANSWER DIFFERENT QUESTIONS. A
		// missing nonce is a CLIENT that has not been updated — the population the refusal
		// deliberately breaks — so its rate is an operator's evidence that this rule is
		// safe to have switched on, and it should be zero on an instance whose devices all
		// speak the current contract. A mismatched nonce is the released-then-answered race
		// itself: the answer arrived for a dispatch the platform had already replaced, and
		// a standing rate says commands are being published more than once.
		if errors.Is(err, model.ErrResponseMissingNonce) {
			incr(cproc.ResponsesWithoutNonce, 1)
			log.Warn().Err(err).Str("device", responder).Str("command", response.CommandToken).
				Str("correlation", msg.CorrelationID()).
				Msg("A device answered a command without naming the dispatch it received; " +
					"recording the answer as a dead letter rather than settling the command with it.")
			cproc.deadLetterResponse(tenantCtx, msg, response.CommandToken, "", err,
				deadletter.ReasonUnprocessable,
				"a device answered a command without naming the dispatch it received, so the "+
					"answer could not be shown to belong to the dispatch the platform is holding "+
					"and was not recorded against the command")
			_ = msg.Ack()
			done(core.ResultFailed)
			return true
		}
		if errors.Is(err, model.ErrResponseNonceMismatch) {
			incr(cproc.ResponsesStaleNonce, 1)
			log.Warn().Err(err).Str("device", responder).Str("command", response.CommandToken).
				Str("correlation", msg.CorrelationID()).
				Msg("A device answered a dispatch the command has moved off; recording the answer " +
					"as a dead letter rather than settling a later dispatch with it.")
			cproc.deadLetterResponse(tenantCtx, msg, response.CommandToken, "", err,
				deadletter.ReasonUnprocessable,
				"a device answered a dispatch its command had already moved off — the command was "+
					"released and issued again — so recording the answer would have settled the "+
					"newer dispatch with the older dispatch's outcome")
			_ = msg.Ack()
			done(core.ResultFailed)
			return true
		}
		// The residual. The answer names the dispatch the command is still on, and the
		// command is in a state that dispatch cannot settle — which no state in today's
		// vocabulary is, so a letter here means a status was added without anyone deciding
		// whether an answer may settle it. See ErrCommandNotAnswerable.
		if errors.Is(err, model.ErrCommandNotAnswerable) {
			incr(cproc.ResponsesNotAnswerable, 1)
			log.Warn().Err(err).Str("device", responder).Str("command", response.CommandToken).
				Str("correlation", msg.CorrelationID()).
				Msg("A device answered the dispatch its command is on and the command could still " +
					"not be settled; recording the answer as a dead letter rather than discarding it.")
			cproc.deadLetterResponse(tenantCtx, msg, response.CommandToken, "", err,
				deadletter.ReasonUnprocessable,
				"a device answered the dispatch its command is still on, and the command was in a "+
					"state that dispatch could not settle, so the answer could not be recorded "+
					"against it")
			_ = msg.Ack()
			done(core.ResultFailed)
			return true
		}
		// 🔴 A DELETED TENANT IS TERMINAL, NOT TRANSIENT. Its commands have been erased and
		// this area's fence refuses the write on every delivery, so retrying would spend the
		// whole budget and then letter an answer to a command that no longer exists, for a
		// tenant being erased. Dropped at once — the dead-letter writeback makes the same
		// call for the same reason.
		//
		// 🔴 THE FENCE IS NOT THE ONLY WAY A DELETED TENANT'S ANSWER FAILS HERE, AND NOT THE
		// LIKELY ONE. The purge sweeps this area's commands right after it plants the fence,
		// so a response arriving after that sweep never reaches a write: MarkResponse finds
		// no command and answers not-found, which the arm below would retry to the cap and
		// letter as exhausted. The lifecycle gate the delivery sweeps already consult is what
		// names that case. It can only add drops for a tenant already through the delete
		// door, and its fail-open (an unanswerable lookup reads as live) only keeps the old
		// behaviour, so it is consulted on the failure path alone.
		disposition := messaging.Dispose(msg, err)
		if disposition == messaging.TenantErased || cproc.tenantDeleted(tenant) {
			log.Info().Str("command", response.CommandToken).Str("correlation", msg.CorrelationID()).
				Msg("Dropping a command response for a deleted tenant; its commands have been erased.")
			_ = msg.Ack()
			done(core.ResultErased)
			return true
		}
		// Treat a failed persist as transient. Leave it unacked to retry until
		// the redelivery cap, then ack to give up (the device can resend and the
		// command sweep handles redelivery of the command itself).
		if disposition == messaging.Exhausted {
			log.Error().Err(err).Str("command", response.CommandToken).Str("correlation", msg.CorrelationID()).Int("attempts", msg.NumDelivered).
				Msg("dead-lettering command response after maximum delivery attempts")
			// A lookup can exhaust before MarkResponse checks the nonce. Even
			// v1.18 consumers skip unprocessable letters. Never copy unbounded
			// device input into the envelope (dispatch nonces are UUIDs).
			x := deadletter.Exhausted{
				Reference:     response.CommandToken,
				DispatchNonce: response.DispatchNonce,
				Summary: "a device answered a command and the answer could not be recorded against " +
					"it after every attempt, so the command still looks unanswered",
			}
			if x.DispatchNonce == "" || len(x.DispatchNonce) > payloadredact.DiagnosticMaxBytes {
				x.DispatchNonce, x.Reason = "", deadletter.ReasonUnprocessable
				x.Summary = "the response could not be recorded and has no usable dispatch nonce"
			}
			// A failed letter write leaves the answer unacked for the max-delivery recorder.
			d, lettered := cproc.dead.Settle(tenantCtx, msg, err, x)
			if lettered {
				incr(cproc.ResponsesDeadLettered, 1)
			}
			if lettered || (cproc.dead == nil && d == messaging.Exhausted) {
				done(core.ResultFailed)
			} else {
				done(core.ResultRetry)
			}
		} else {
			// Leave it UNACKED (do not nak) so AckWait paces redelivery — an
			// immediate nak would burn MaxDeliver in ~1.4ms inside an outage.
			// Reference disposition: event-sources' settler (ADR-030).
			log.Error().Err(err).Str("command", response.CommandToken).Str("correlation", msg.CorrelationID()).Msg("unable to record command response")
			done(core.ResultRetry)
		}
		return true
	}

	// Response persisted successfully; ack so it is not redelivered.
	_ = msg.Ack()
	done(core.ResultOK)
	return true
}

// sweepLocked runs one expiry + redelivery sweep under a try-lock, so exactly one
// replica sweeps at a time.
//
// Without this every replica ran its own sweep over the same global QUEUED set and
// published every pending command, so an instance running N replicas delivered each
// command N times. That is not a wasted-work problem — a command is an actuation, and
// a device told twice to dispense, unlock, or reboot does it twice. It was also
// reachable by following our own guidance: the deployment docs recommend replicas:2
// for zero-downtime rollouts.
//
// The lock is a TRY, not a wait. A blocking acquire would merely queue the replicas
// and let each run the sweep in turn — the same duplicate deliveries, spread over
// time. A replica that cannot take the lock has nothing useful to do: its peer is
// already sweeping the same global set, and the ticker brings it back in 30 seconds.
//
// The lock covers expiry too. ExpireStale is a conditional UPDATE and safe to race,
// but holding one lock for the whole sweep keeps the invariant simple — one sweeper —
// rather than requiring a reader to re-derive which halves are safe to run twice.
//
// This makes delivery single-sweeper, NOT exactly-once, and the difference is worth
// stating because it is easy to over-read. A pg advisory lock is bound to the session
// holding it, so if this pod's connection dies mid-sweep — a failover, a network blip —
// Postgres releases the lock immediately and a peer may pick up the same still-QUEUED
// rows and publish them again.
//
// ⚠️ THIS COMMENT USED TO SAY deliverCommand PUBLISHES BEFORE IT MARKS SENT, AND ALSO
// THAT CLOSING THE WINDOW WOULD NEED A CLAIM AND AN INTERMEDIATE STATE. Both were true
// when written and neither is now: the claim exists, SENT is the state, and
// deliverCommand marks before it publishes (see its own comment, which explains why that
// order is not negotiable). Left as a correction rather than deleted because the residual
// below is easy to misread as the window that was closed.
//
// What remains is the OTHER direction: a claim that lands and a publish that then fails
// leaves the row SENT until ReleaseClaim returns it. Command delivery is therefore
// at-least-once, as it was before; what the sweep lock removes is the guaranteed,
// every-single-tick duplication of running N sweepers by design.
func (cproc *CommandDeliveryProcessor) sweepLocked(ctx context.Context) error {
	var expiryErr, restampErr error
	ran, err := cproc.Api.TrySweepLock(ctx, func() error {
		count, byFromStatus, err := cproc.Api.ExpireStale(core.WithSystemContext(ctx), time.Now())
		if err != nil {
			log.Error().Err(err).Msg("command expiry sweep failed")
			// Carried out rather than returned: delivery below still runs, and it is the
			// half an operator notices. The pass did SOME of its work, which is what
			// ErrPassPartial means — and reporting nothing at all here is how a sweep
			// whose expiry half has been broken for a week looks exactly like a healthy one.
			expiryErr = err
		}
		// Report the breakdown, not just the total. A command that lapsed out of HELD was
		// never dispatched — the device was absent for its whole TTL; one that lapsed out
		// of PARKED was dispatched and found nobody there; one that lapsed out of SENT was
		// dispatched toward a device believed live and went unanswered. Those point at
		// different parts of the system (the fleet, the platform's reachability picture,
		// the devices' firmware), and a single "expired N commands" line cannot tell an
		// operator which they have.
		if count > 0 {
			log.Info().Int64("expired", count).Interface("fromStatus", byFromStatus).
				Msg("Command expiry sweep reached a terminal state for stale commands.")
		}
		cproc.failUnacknowledgedPulls(ctx)
		delivered := cproc.deliverPendingCommands(ctx)
		cproc.repeatGatewayCommands(ctx, time.Now())
		// After delivery, so a row whose window just opened is claimed this tick and a row
		// whose window just closed is rolled on, not the other way round.
		if err := cproc.restampWindows(ctx); err != nil {
			log.Error().Err(err).Msg("maintenance window re-stamp pass failed")
			if restampErr == nil {
				restampErr = err
			}
		}
		return delivered
	})
	if err := rdb.SingletonResult(ran, err, "command-delivery-sweep"); err != nil {
		return err
	}
	if expiryErr != nil {
		return fmt.Errorf("expiring stale commands: %v: %w", expiryErr, core.ErrPassPartial)
	}
	if restampErr != nil {
		if errors.Is(restampErr, core.ErrPassPartial) {
			return restampErr
		}
		return fmt.Errorf("re-stamping maintenance windows: %v: %w", restampErr, core.ErrPassPartial)
	}
	return nil
}

// runSweepTicker drives the expiry + delivery sweep on the configured cadence until the
// processor is asked to stop.
//
// Extracted from ExecuteStart so the cadence is OBSERVABLE. Inline, the only thing a test
// could reach was sweepInterval() itself — and an accessor returning the configured value
// while the ticker was built from the package default would have scored exactly the same,
// which is the shape where a helper is certified and its one caller is not.
func (cproc *CommandDeliveryProcessor) runSweepTicker(ctx context.Context) {
	interval := cproc.sweepInterval()
	cproc.DeliveryMetrics.CommandSweep.SetInterval(interval)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-cproc.quit:
			return
		case <-ticker.C:
			started := time.Now()
			cproc.DeliveryMetrics.CommandSweep.RecordPass(ctx, cproc.sweepLocked(ctx), started, "command-sweep")
		}
	}
}

// runHoldReconcileTicker drives the hold-reconcile net on its own slower cadence. It is
// deliberately NOT folded into the sweep: the sweep's cadence is chosen for delivery
// latency, and a walk of the accumulated withheld set has no business running at that
// rate. Its own ticker also means a slow reconcile pass cannot delay a delivery pass.
func (cproc *CommandDeliveryProcessor) runHoldReconcileTicker(ctx context.Context) {
	interval := cproc.holdReconcileInterval()
	// A configured-off task must leave its interval undeclared.
	if cproc.Presence != nil || cproc.gateReader() != nil {
		cproc.DeliveryMetrics.HoldReconcile.SetInterval(interval)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-cproc.quit:
			return
		case <-ticker.C:
			started := time.Now()
			cproc.DeliveryMetrics.HoldReconcile.RecordPass(ctx, cproc.reconcileHolds(ctx), started, "hold-reconcile")
		}
	}
}

// runStrandedReconcileTicker drives the stranded-SENT net, on its own slower cadence
// again. Same reasoning as the hold reconciler's separate ticker, plus one of its own: a
// row is not eligible here until it has been abandoned for StrandedSentGrace, so this
// pass has nothing to gain from running at either of the other two cadences.
func (cproc *CommandDeliveryProcessor) runStrandedReconcileTicker(ctx context.Context) {
	interval := cproc.strandedReconcileInterval()
	// A configured-off task must leave its interval undeclared.
	if cproc.Presence != nil {
		cproc.DeliveryMetrics.StrandedReconcile.SetInterval(interval)
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-cproc.quit:
			return
		case <-ticker.C:
			started := time.Now()
			cproc.DeliveryMetrics.StrandedReconcile.RecordPass(ctx, cproc.reconcileStranded(ctx), started, "stranded-reconcile")
		}
	}
}

// startPeriodic launches one background pass under the WaitGroup ExecuteStop joins.
//
// 🔴 THE Add MUST HAPPEN BEFORE THE `go`, AND THIS IS THE INVARIANT, NOT A STYLE NOTE.
// sync.WaitGroup requires that an Add raising the counter from zero happen-before the Wait
// it is meant to hold; an Add moved INSIDE the goroutine can be scheduled after Wait has
// already seen a zero counter and returned, which is the very "ExecuteStop reports a clean
// stop over work still running" this whole mechanism exists to prevent. Nothing enforces it
// but this function, which is why every pass goes through it and none starts its own
// goroutine. It is also not currently reachable from ExecuteStart — that runs
// synchronously, so every Add completes before Start returns and long before any Stop —
// so the guarantee rests on the ordering here rather than on the caller.
//
// The matching Done is deferred INSIDE the goroutine, and the pass function is a closure
// rather than the loop method itself, so a loop stays callable directly (several tests
// drive `go proc.runSweepTicker(ctx)`) without owning a counter it did not raise.
func (cproc *CommandDeliveryProcessor) startPeriodic(pass func()) {
	cproc.periodic.Add(1)
	go func() {
		defer cproc.periodic.Done()
		pass()
	}()
}

// Initialize the component.
func (cproc *CommandDeliveryProcessor) Initialize(ctx context.Context) error {
	return cproc.lifecycle.Initialize(ctx)
}

// ExecuteInitialize runs initialization logic.
func (cproc *CommandDeliveryProcessor) ExecuteInitialize(ctx context.Context) error {
	cproc.quit = make(chan struct{})
	return nil
}

// Start the component.
func (cproc *CommandDeliveryProcessor) Start(ctx context.Context) error {
	return cproc.lifecycle.Start(ctx)
}

// ExecuteStart runs startup logic: an initial delivery pass, the response
// consumer loop, and the expiry + redelivery ticker.
func (cproc *CommandDeliveryProcessor) ExecuteStart(ctx context.Context) error {
	// Deliver any commands that were queued while the service was down
	// (deliver-on-reconnect semantics). Locked like the ticker's sweep: a rolling
	// restart starts several pods at once, which is precisely when an unguarded
	// startup pass would publish every queued command once per new pod.
	cproc.startPeriodic(func() { cproc.sweepLocked(ctx) })

	// Processing loop for inbound device responses, joined like every other
	// background goroutine here.
	//
	// 🔑 THE JOIN IS BOUNDED BY THE SAME ROOT CANCELLATION, plus one Fetch.
	// messaging's reader returns io.EOF the moment its context is cancelled, so this
	// loop unwinds on the cancel that precedes Stop rather than on anything ExecuteStop
	// does. The one place inside ReadMessage that does not watch the context is the
	// pull-consumer Fetch, which is capped at its own MaxWait — currently a second — so
	// that is the worst this adds to a shutdown, and only when the cancel lands mid-fetch.
	cproc.startPeriodic(func() { cproc.readLoop(ctx) })

	// Background expiry + delivery ticker.
	cproc.startPeriodic(func() { cproc.runSweepTicker(ctx) })

	// The dispatch nudge's workers. Started here rather than in the constructor so a
	// processor that is built and never started leaks none of them, and stopped in
	// ExecuteStop. Nudges enqueued before this point are already in the buffer and are
	// picked up now; nudges enqueued after ExecuteStop are dropped, which costs a sweep
	// tick of latency and nothing else.
	cproc.nudger.Start(ctx)

	// The two reconcile nets, each on its own slower ticker. Extracted from here for the
	// same reason the sweep ticker was: inline, neither the cadence nor the shutdown
	// behaviour was reachable by anything but the ticker's real interval.
	cproc.startPeriodic(func() { cproc.runHoldReconcileTicker(ctx) })
	cproc.startPeriodic(func() { cproc.runStrandedReconcileTicker(ctx) })

	// The disabled-device record's corrective walk. Its first pass is what opens dispatch when
	// a source is wired, so it starts now rather than on a tick.
	cproc.startPeriodic(func() { cproc.runGateSyncTicker(ctx) })
	return nil
}

// Stop the component.
func (cproc *CommandDeliveryProcessor) Stop(ctx context.Context) error {
	return cproc.lifecycle.Stop(ctx)
}

// ExecuteStop runs shutdown logic.
//
// The nudge queue is stopped BEFORE quit is closed, and the ordering is the same one the
// ticker goroutines rely on in reverse: Stop waits for the workers, and a worker mid-drain
// is holding a claim it must finish releasing or publishing. Closing quit first would not
// interrupt it — nothing in the drain reads quit — it would merely make the wait happen
// with less of the processor still standing.
//
// 🔴 IT WAITS FOR THE BACKGROUND PASSES, AND SIGNALLING THEM IS NOT THE SAME THING.
// Closing quit stops the next pass from starting; it says nothing about the one already
// running. The caller is beforeMicroserviceStopped, which goes on to stop the broker and
// then the RdbManager — and the pool is closed in RdbManager.ExecuteTerminate. Without the
// join, a pass that was mid-flight when quit closed is still issuing queries when its pool
// closes, from a service that has already reported a clean stop. For the delivery sweep
// that pass PUBLISHES PHYSICAL ACTUATIONS and holds Api.TrySweepLock, so the lock would be
// held by a goroutine the lifecycle no longer tracks.
//
// 🔑 THE PERIODIC WAIT IS BOUNDED BY THE ROOT CANCELLATION THAT ALREADY HAPPENED, not
// by a timeout here. Microservice shutdown cancels the root context BEFORE calling Stop,
// and that root context is the one ExecuteStart handed to every loop, so a pass in flight
// is already unwinding against a cancelled context by the time this wait begins. That is
// also why no deadline is taken from ExecuteStop's own context: it is context.Background(),
// so a bounded wait on it could never fire — a guard that cannot fire is worse than none.
//
// Both waits are answerable to the root context. Stop also cancels the nudge's child
// context before joining, even when the root has not yet been cancelled. A nudge that
// already claimed a command finishes its publish/release as before; cancellation must
// not turn a claimed actuation into an uncertain resend (see deliverCommand).
func (cproc *CommandDeliveryProcessor) ExecuteStop(context.Context) error {
	cproc.nudger.Stop()
	close(cproc.quit)
	cproc.periodic.Wait()
	return nil
}

// Terminate the component.
func (cproc *CommandDeliveryProcessor) Terminate(ctx context.Context) error {
	return cproc.lifecycle.Terminate(ctx)
}

// ExecuteTerminate runs termination logic.
func (cproc *CommandDeliveryProcessor) ExecuteTerminate(context.Context) error {
	return nil
}

// deadLetterResponse records a device's answer that could not be written against its
// command.
//
// 🔴 NEITHER CALLER IS FOLLOWED BY A REDELIVERY, so leaving the message unacked would
// strand it rather than buy another attempt — both ack. Both run on an outcome that will not
// change if it is tried again; the redelivery cap goes through deadletter.Sink.Settle. The write gets
// bounded in-process retries (core/deadletter), and one that still fails is counted as a
// LOSS.
//
// 🔑 THE REASON AND SUMMARY ARE THE CALLER'S BECAUSE THE TWO CAUSES ARE NOT THE SAME
// EVENT, and a shared "exhausted" would tell a reader of the letter the opposite of what
// happened in one of them. ReasonExhausted means the platform tried and could not finish;
// ReasonUnprocessable means it looked at the work and found something it can never
// complete. A device answering a command that has been returned to the queue is the second:
// no number of attempts would have recorded it.
//
// 🔑 THE REFUSED-RESPONSE PATH IS NOT DEAD-LETTERED AT ALL, and the distinction is the
// point of having it. A response from a device that does not own the command is not work
// the platform accepted and failed to finish — it is a claim it declined, and recording it
// under the command's tenant would file another device's message as that command's answer.
func (cproc *CommandDeliveryProcessor) deadLetterResponse(ctx context.Context, msg messaging.Message,
	command, nonce string, cause error, reason deadletter.Reason, summary string) {
	if cproc.dead == nil {
		return
	}
	detail := ""
	if cause != nil {
		detail = cause.Error()
	}
	// WriteFor fills the kind (command-responses' declared one), subject, sequence, attempts
	// and correlation from msg, and the dedup id the max-delivery recorder shares.
	err := cproc.dead.WriteFor(ctx, msg, deadletter.Envelope{
		Reason:        reason,
		Summary:       summary,
		Detail:        detail,
		Reference:     command,
		DispatchNonce: nonce,
		OccurredAt:    time.Now().UTC(),
		Payload:       msg.Value,
	})
	if err != nil {
		// The loss is already counted, on dead_letter_lost_total, by the sink — see
		// deadletter.Producer.NewSink.
		log.Error().Err(err).Str("command", command).
			Msg("LOST command response: it could be neither recorded nor dead-lettered.")
		return
	}
	incr(cproc.ResponsesDeadLettered, 1)
}

// pullFailer is the one operation of the HTTP pull channel the sweep performs. It is asked of the
// Api through this narrow interface so the many fakes of model.CommandDeliveryApi need not grow
// a method for a channel they do not exercise.
type pullFailer interface {
	FailUnacknowledgedPulls(ctx context.Context, deviceToken string, now time.Time) (int64, error)
}

// failUnacknowledgedPulls ends the commands the pull channel handed out as many times as their
// attempts allow and never saw acknowledged (FAILED, NOT_DELIVERED). A device settles its own on
// each pull; this covers a device that stopped pulling, so its commands do not wait for their
// TTL to be called a TIMEOUT, which says the device may have acted.
func (cproc *CommandDeliveryProcessor) failUnacknowledgedPulls(ctx context.Context) {
	failer, ok := cproc.Api.(pullFailer)
	if !ok {
		return
	}
	// System context on purpose, as the sweep around it: this ends exhausted, unacknowledged pull
	// hand-outs for EVERY tenant in one statement, a device that stopped pulling having no request
	// to carry its tenant. It only moves SENT rows whose attempts are spent to FAILED, and reads and
	// writes nothing of any tenant's beyond that row's own state.
	failed, err := failer.FailUnacknowledgedPulls(core.WithSystemContext(ctx), "", time.Now())
	if err != nil {
		log.Error().Err(err).Msg("unable to fail unacknowledged pull-channel commands")
		return
	}
	if failed > 0 {
		log.Info().Int64("failed", failed).
			Msg("Failed pull-channel commands whose hand-outs were never acknowledged; they are NOT_DELIVERED.")
	}
}

// capabilities is which optional command paths this deployment has, the one value every presence
// verdict is decided with (the sweep and the hold reconciler must agree).
func (cproc *CommandDeliveryProcessor) capabilities() presence.Capabilities {
	return presence.Capabilities{Sparkplug: cproc.SparkplugCommands, Lpwan: cproc.LpwanDownlink}
}
