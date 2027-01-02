// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/jackc/pgx/v5/pgconn"
	"os"
	"sync"
	"time"

	"github.com/devicechain-io/dc-device-management/alarmowners"
	"github.com/devicechain-io/dc-device-management/automationreview"
	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/internal/outcomeobserve"
	"github.com/devicechain-io/dc-device-management/internal/usageinventory"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-device-management/processor"
	"github.com/devicechain-io/dc-device-management/ruleverify"
	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/outcome"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/shardgroups"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	nats "github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

var (
	ownerTransport           *controljournal.OwnerTransport
	ownerProcess             *controljournal.OwnerProcess
	usageInventory           *core.PeriodicTask
	membershipEnrollmentOnce sync.Once
	stopStreamSharding       context.CancelFunc
	replayBroker             *messaging.NatsManager
	replayFenceUnavailable   *prometheus.GaugeVec
	Microservice             *core.Microservice
	// servicePeers is built once on initialization; each wiring site creates its own client.
	servicePeers  *svcclient.Peers
	Configuration *config.DeviceManagementConfiguration

	// Svc owns the three managers below and the order of all four of their lifecycle
	// phases. They stay named here because the rest of this service refers to them
	// directly; Svc is what decides when each one runs.
	Svc *service.Service

	RdbManager     *rdb.RdbManager
	GraphQLManager *gqlcore.GraphQLManager
	NatsManager    *messaging.NatsManager

	Api         *model.Api
	CachedApi   *model.CachedApi
	alarmOwners *alarmowners.Client

	// DeviceSecretKey digests and verifies device credential secrets (MQTT passwords). It is
	// derived from the instance root key in AfterRdb, before anything can store or compare
	// a secret.
	DeviceSecretKey *credential.DeviceSecretKey
	// SessionIndexKey keys the auth callout's per-device MQTT session index, so the bucket holds
	// only digests. Derived from the instance root key with the device secret key.
	SessionIndexKey *processor.SessionIndexKey

	// EnrollmentKeys digest and verify provisioning profile secrets and device claim secrets,
	// each under a key of its own. They are different keys from DeviceSecretKey, derived from
	// the same root key at the same point.
	EnrollmentKeys *credential.EnrollmentSecretKeys

	// SecretTransit opens the sealed credential secrets inbound events carry; derived from
	// the same root key, in the same step, as DeviceSecretKey.
	SecretTransit *credential.SecretTransit

	InboundEventsReaders []messaging.MessageReader
	// IntegrationUplinkReaders are the pull readers on the integration-uplinks durable, built
	// beside the inbound readers and read by the same processor (createInboundReaders).
	IntegrationUplinkReaders []messaging.MessageReader
	InboundEventsProcessor   *processor.InboundEventsProcessor
	ResolvedEventsWriter     messaging.OrderedWriter
	FailedEventsWriter       messaging.OrderedWriter
	// InboundSplitWriter republishes an event-envelope member that cannot be resolved yet to
	// inbound-events on its own, in the legacy shape (processor.WithSplitWriter).
	InboundSplitWriter messaging.MessageWriter

	// ResolvedRoundPublisher publishes and reads back the later settlement rounds of a resolved
	// envelope (processor.WithResolvedEnvelopes). Nil unless
	// infrastructure.messaging.envelopes.resolved is on.
	ResolvedRoundPublisher messaging.RoundPublisher

	// AlarmEventsWriter publishes alarm state-change events (ADR-041). It backs the
	// publisher injected into the shared Api so every alarm transition — the DETECT edge
	// integrator or an operator — emits onto the alarm-events stream.
	AlarmEventsWriter messaging.MessageWriter

	// RaiseAlarmConsumer consumes REACT raise-alarm requests (ADR-051 slice 5c / ADR-057) from
	// event-processing's dispatcher and folds each edge into the (device, alarmKey) alarm's
	// contributor set — the sole alarm-raise path since the 6d cutover retired the measurement
	// evaluator; a rule-driven alarm shares the Alarm object, ack/clear, and notification flow.
	RaiseAlarmReader   messaging.MessageReader
	RaiseAlarmConsumer *processor.RaiseAlarmConsumer

	// DeviceReportsConsumer consumes what devices report on their device-reports channel
	// (configuration sync and status) and records it; the revisions it answers with go out
	// on device-desired through the publisher injected into the shared Api.
	DeviceReportsReader   messaging.MessageReader
	DeviceReportsConsumer *processor.DeviceReportsConsumer
	DeviceDesiredWriter   messaging.MessageWriter

	// CalloutResponder answers NATS auth-callout requests for device connections
	// (ADR-025). Non-nil only when the broker is configured for auth callout (the
	// issuer seed is present in the instance config).
	CalloutResponder *processor.CalloutResponder
	// IssuerPin is the callout's pin to the broker's live server ids; nil when it is off or the
	// callout is.
	IssuerPin *issuerPinRuntime
	// MqttStoreBackoff samples the broker's MQTT message store and has the callout refuse
	// device connects while it is above its high-water mark. Non-nil only when the callout
	// runs and infrastructure.nats.mqttFailClosed is on.
	MqttStoreBackoff *messaging.MqttStoreBackoff
	// MqttStoreBackoffMetrics and CalloutRefusedStoreFull are the back-off's series, built
	// once on the initialize path (buildMetrics) and only with the setting on.
	MqttStoreBackoffMetrics *messaging.MqttStoreBackoffMetrics
	CalloutRefusedStoreFull prometheus.Counter
	// CalloutMetrics are the callout's load series (in flight, refused busy, plaintext requests).
	CalloutMetrics *processor.CalloutMetrics
	// SessionIndexFill samples how full the MQTT session-discriminator bucket is, while the
	// callout's session bounds are on; nil otherwise.
	SessionIndexFill *processor.SessionIndexFillSampler
	// IssuerPinMetrics are the issuer pin's series, built once on the initialize path with the
	// rest (registering on the start path would panic on a second start).
	IssuerPinMetrics *processor.IssuerPinMetrics
	// OcspMetrics are the OCSP check's series, built once on the initialize path: the start path
	// may run again after a failed start, and a second registration would panic.
	OcspMetrics *processor.OcspMetrics
	// MQTT5DoorDropped counts the MQTT 5 Preview's authorization requests answered without a
	// credential decision, by reason. Built once on the initialize path like the rest; with the
	// Preview off it is never handed to the responder and holds no series.
	MQTT5DoorDropped *prometheus.CounterVec

	// AlarmEventDrain relays committed alarm transitions from their outbox until the broker
	// acknowledges them, one replica at a time (model/alarm_event_outbox.go); the gauges
	// report its backlog.
	AlarmEventDrain        *core.PeriodicTask
	AlarmEventDrainMetrics *core.PeriodicTaskMetrics
	AlarmEventsPending     prometheus.Gauge
	AlarmEventOldestAge    prometheus.Gauge
	AlarmEventsQuarantined prometheus.Gauge
	// EntityDeletionDrain retries committed deletion facts until the broker acknowledges
	// them, one replica at a time (model/deletion_outbox.go).
	EntityDeletionDrain        *core.PeriodicTask
	EntityDeletionDrainMetrics *core.PeriodicTaskMetrics
	AgentEffectsDrain          *core.PeriodicTask
	AgentEffectsDrainMetrics   *core.PeriodicTaskMetrics
	AgentEffectsExhausted      prometheus.Counter
	AgentKillConsumer          *processor.AgentKillConsumer
	OwnershipDrain             *core.PeriodicTask
	OwnershipDrainMetrics      *core.PeriodicTaskMetrics

	// SessionKickDrain retries the broker session kicks a provisioning revoke or reset left
	// unconfirmed (model.PendingSessionKick), so a kick does not wait for an operator to
	// repeat the operation. SessionKicksPending and SessionKickOldestAge are what an alert reads.
	SessionKickDrain        *core.PeriodicTask
	SessionKickDrainMetrics *core.PeriodicTaskMetrics

	tokenQuarantineEarlyReleases prometheus.Counter

	// AgentProposalReaper moves agent proposals nobody approved in time to EXPIRED. The approval
	// paths enforce the expiry themselves, so it only makes the ledger say so.
	AgentProposalReaper *core.PeriodicTask

	// AlarmPositionClassifier classifies alarms whose position dependency is not known yet
	// (model/position_classify.go): what a replica older than the column writes during a rolling
	// upgrade. Such an alarm is withheld from a caller without location:read until classified.
	AlarmPositionClassifier *core.PeriodicTask

	// CreateEnrollMarkerHeal gives a group version registered by an earlier release the
	// create-enrollment marker it lacks, and the members it missed for want of it
	// (model/api_group_enroll_marker.go), so an entity created after the upgrade joins a group
	// registered before it.
	CreateEnrollMarkerHeal         *core.PeriodicTask
	AlarmCycleMaintenance          *core.PeriodicTask
	ConfigurationReportMaintenance *core.PeriodicTask

	// DecodeAccountant is the payload decoders' accounting: the per-(tenant, device type) record
	// budget a failing decoder is held to, the health tallies and the failure samples. It is the
	// resolver pool's DecodeObserver; DecodeAccounting flushes it once a minute.
	DecodeAccountant        *processor.DecodeAccountant
	DecodeAccounting        *core.PeriodicTask
	DecodeAccountingMetrics *processor.AccountingMetrics
	SessionKicksPending     prometheus.Gauge
	SessionKickOldestAge    prometheus.Gauge

	// The Prometheus instruments this service exports. All are built ONCE, in the
	// initialize phase, and shared by every component the NATS manager's oncreate
	// callback builds. See buildMetrics.
	ResolveMetrics       processor.ResolveMetrics
	RaiseAlarmMetrics    processor.RaiseAlarmMetrics
	DeviceReportsMetrics processor.DeviceReportsMetrics
	AlarmEventMetrics    processor.AlarmEventMetrics
	AgentMetrics         *model.AgentMetrics
	GeoFencePublishFails prometheus.Counter
	// FactPublishFails counts detection-rule, device-roster and device-attribute facts that
	// could not be published, by fact. Each one is a change the detection engine learns of at
	// its next reconcile against this service rather than at once.
	FactPublishFails *prometheus.CounterVec
	// CredentialChecks counts the auth callout's MQTT password checks by outcome. The
	// callout's credential.Checker exports its store_full series at zero when it is built.
	CredentialChecks *prometheus.CounterVec
	// CredentialMisconfigured counts device credential checks refused because the stored
	// secret is one no presented secret can match (none stored, or a digest this key did
	// not make), by path. It is separate from wrong passwords on purpose: those are the
	// device's mistake, these are the operator's.
	CredentialMisconfigured *prometheus.CounterVec

	// DeadLetters is this service's identity as a dead-letter producer: the source its
	// letters are stamped with and the ONE dead_letter_lost_total both of its arms count
	// losses on. Built by core/service (Svc.DeadLetters), which the max-delivery recorder shares.
	DeadLetters *deadletter.Producer
)

func main() {
	callbacks := core.LifecycleCallbacks{
		Initializer: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceInitialized,
		},
		Starter: core.LifecycleCallback{
			Preprocess:  func(context.Context) error { return nil },
			Postprocess: afterMicroserviceStarted,
		},
		Stopper: core.LifecycleCallback{
			Preprocess:  beforeMicroserviceStopped,
			Postprocess: func(ctx context.Context) error { return Svc.StopRefreshes(ctx) },
		},
		Terminator: core.LifecycleCallback{
			Preprocess:  beforeMicroserviceTerminated,
			Postprocess: func(context.Context) error { return nil },
		},
	}
	Microservice = core.NewMicroservice(callbacks)
	if len(os.Args) == 2 && os.Args[1] == "replacement-preflight" {
		if err := migrateBeforeReplacement(context.Background(), Microservice); err != nil {
			log.Fatal().Err(err).Msg("cannot install the replacement journal veto before rollout")
		}
		return
	}
	Microservice.Run()
}

// DM still owns its schema. Use its normal advisory-locked owner chain
// before Helm rolls any serving pod. There is no runtime role to grant,
// broker connection, GraphQL server or root key in this job.
//
// It reads the instance document REDUCED to the relational store (the
// migrate document dcctl writes as dci-<id>-config-device-management-migrate)
// and refuses the instance document, which carries every other shared
// credential. Its pool is the two connections the owner chain needs (one for
// the advisory lock, one for the chain), so it takes as little as possible
// of the instance login's rollout headroom.
func migrateBeforeReplacement(ctx context.Context, ms *core.Microservice) error {
	if ms.FunctionalArea != "device-management" || core.ValidateToken(ms.InstanceId) != nil {
		return errors.New("invalid replacement migration identity")
	}
	raw, err := os.ReadFile(core.InstanceConfigPath)
	if err != nil {
		return fmt.Errorf("reading the replacement preflight's database document from Secret dci-%s-config-device-management-migrate, "+
			"which `dcctl upgrade` writes before the upgrade: %w", ms.InstanceId, err)
	}
	if err := checkPreflightDocument(raw, os.Getenv(preflightDocumentDigestEnv), ms.InstanceId); err != nil {
		return err
	}
	return applyReplacementPreflight(ctx, ms, raw)
}

// preflightDocumentDigestEnv carries the sha256 the release states for the mounted document.
const preflightDocumentDigestEnv = "DC_REPLACEMENT_PREFLIGHT_DOCUMENT_SHA256"

// checkPreflightDocument refuses, before any connection, a mounted document whose digest is not
// the one the release states: a stale document that still parses could name another database.
func checkPreflightDocument(raw []byte, want, instance string) error {
	if want == "" {
		return fmt.Errorf("%s is not set: the release states no digest for the replacement preflight's database document", preflightDocumentDigestEnv)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(raw)); got != want {
		return fmt.Errorf("the database document in Secret dci-%s-config-device-management-migrate has sha256 %s, and the release "+
			"states %s: it was not written for this upgrade. Run `dcctl upgrade` again, which rewrites the Secret from the "+
			"configuration being installed", instance, got, want)
	}
	return nil
}

// applyReplacementPreflight is migrateBeforeReplacement past reading the mount.
func applyReplacementPreflight(ctx context.Context, ms *core.Microservice, raw []byte) error {
	cfg, err := mscfg.AreaBoundInstanceConfiguration(raw, "device-management", mscfg.PurposeMigrate)
	if err != nil {
		return err
	}
	// The Job migrates as the serving pods do: through the login that acts as the schema's owner.
	if err := cfg.Persistence.Rdb.ApplyAreaDatabaseLogin(ms.InstanceId, "device-management", os.Getenv); err != nil {
		return err
	}
	mgr := replacementPreflightManager(ms, cfg.Persistence.Rdb)
	if err := mgr.ExecuteInitialize(ctx); err != nil {
		return preflightFailure(err)
	}
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return errors.Join(schema.CheckUnitVeto(mgr.Database.WithContext(check)), mgr.ExecuteTerminate(ctx))
}

func replacementPreflightManager(ms *core.Microservice, database mscfg.DatastoreConfiguration) *rdb.RdbManager {
	mgr := rdb.NewRdbManager(ms, core.NewNoOpLifecycleCallbacks(), schema.Migrations, database,
		mscfg.MicroserviceDatastoreConfiguration{MaxOpenConnections: preflightConnections, MaxIdleConnections: preflightConnections})
	// Each attempt can spend four minutes waiting for DDL locks.
	// The Job's 540 s also covers backfill, backoff and a retry.
	mgr.MigrationBudget = 4 * time.Minute
	return mgr
}

// preflightConnections is the owner chain's minimum: the advisory lock's and the chain's.
const preflightConnections = 2

// preflightFailure names what an operator does about the two failures a
// retried upgrade can meet while a previous rollout is unfinished. Anything
// else is returned as it is. Neither message names more than the error
// proves: a lock timeout can come from any migration in device-management's
// chain, and too_many_connections from the server's limit or the login's.
func preflightFailure(err error) error {
	switch {
	case rdb.IsLockNotAvailable(err):
		where := "a table"
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.TableName != "" {
			where = "relation " + pg.TableName
			if pg.SchemaName != "" {
				where = fmt.Sprintf("relation %q.%s", pg.SchemaName, pg.TableName)
			}
		}
		return fmt.Errorf("a device-management migration could not lock %s within its lock timeout: another transaction "+
			"holds it, for example a device-management pod of the previous release or an earlier unfinished upgrade. The Job "+
			"retries up to its backoff limit; if every attempt fails, find the blocking session (pg_blocking_pids in "+
			"pg_stat_activity), let it finish or end it, and run `dcctl upgrade` again: %w", where, err)
	case rdb.IsTooManyConnections(err):
		return fmt.Errorf("the database refused the replacement preflight a connection (too_many_connections): the "+
			"server, or the login the preflight signs in as, has no free connection slot. Pods from an unfinished rollout "+
			"are one common cause. Free connections (let that rollout settle, or scale surplus pods down) and run "+
			"`dcctl upgrade` again: %w", err)
	}
	return err
}

// Parses the configuration from raw bytes.
func parseConfiguration() error {
	config := &config.DeviceManagementConfiguration{}
	err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, config)
	if err != nil {
		return err
	}
	Configuration = config
	log.Info().
		Int("poolSize", rdb.EffectiveMaxOpenConnections(config.RdbConfiguration)).
		Int("resolutionWorkers", config.Resolution.Workers).
		Int("raiseAlarmWorkers", config.RaiseAlarm.Workers).
		Msg("Database worker counts in effect")
	return nil
}

// Create messaging components used by this microservice.
// buildMetrics creates this service's Prometheus instruments exactly once.
//
// 🔴 IT IS CALLED FROM THE INITIALIZE PHASE, NOT FROM createNatsComponents, WHERE THE
// COMPONENTS THAT READ THEM ARE BUILT. That callback is invoked by the NATS manager on
// EVERY start, and a collector belongs to the PROCESS whereas everything that callback
// builds belongs to the CONNECTION — registering one twice on this microservice's
// registry panics. Initialize is where the process's own singletons are made, which is
// what makes this the safe half; messaging.NewNatsManager carries the reasoning.
func buildMetrics() {
	replayFenceUnavailable = Microservice.NewGaugeVec("failed_event_replay_lifecycle_fence_unavailable",
		"Whether the device lifecycle fence prevents failed-event replay from starting.", []string{"reason"})
	graphql.InitLiveSubscriptionMetrics(Microservice)
	AgentMetrics = model.NewAgentMetrics(
		Microservice.NewCounterVec("agent_proposals_total", "Non-dry-run proposal calls by kind and outcome; errors count as refused.", []string{"kind", "outcome"}),
		Microservice.NewCounterVec("agent_approvals_total", "Approval calls by final outcome, counted once across internal retries; errors without a more specific outcome count as refused.", []string{"outcome"}),
		Microservice.NewCounterVec("agent_executions_total", "Final-approval executions by kind and result, counted once per execution including a fence re-enable retry; failed means the transaction could not complete (database or statement timeout, policy service or kill feed unavailable); a lock conflict is refused as a concurrent approval.", []string{"kind", "result"}),
		Microservice.NewHistogramVec("agent_execution_seconds", "Time spent executing final approvals, including refusals, failures and a fence re-enable retry.", nil, prometheus.DefBuckets).WithLabelValues(),
		Microservice.NewCounter("agent_proposals_expired_total", "Proposals moved to EXPIRED by the reaper."),
	)
	ResolveMetrics = processor.NewResolveMetrics(Microservice)
	DecodeAccountingMetrics = processor.NewAccountingMetrics(Microservice)
	RaiseAlarmMetrics = processor.NewRaiseAlarmMetrics(Microservice)
	DeviceReportsMetrics = processor.NewDeviceReportsMetrics(Microservice)
	AlarmEventMetrics = processor.NewAlarmEventMetrics(Microservice)
	// core/service built it: the platform's max-delivery recorder letters under it too,
	// and a second NewProducer here would panic on the duplicate counter.
	DeadLetters = Svc.DeadLetters
	buildProvisioningMetrics()
	CredentialChecks = Microservice.NewCounterVec("credential_checks_total",
		"MQTT password connect checks by outcome. outcome=\"throttled\" is a connect refused "+
			"because its username is inside a backoff delay; outcome=\"unavailable\" means the "+
			"attempt store could not be reached and the connect was refused; outcome=\"store_full\" "+
			"means the attempt store was full and the connect was checked WITHOUT its backoff.",
		[]string{"kind", "outcome"})
	CredentialMisconfigured = Microservice.NewCounterVec("credential_misconfigured_total",
		"Device credential checks refused because the stored secret can never match: none is "+
			"stored, or its digest was made under a different key than this instance's root key "+
			"derives (most likely a database restored next to the wrong root key). path=\"connect\" "+
			"is the MQTT auth callout, path=\"event\" the per-event check. Wrong passwords are not "+
			"counted here.",
		[]string{"path"})
	for _, path := range []string{model.CredentialPathConnect, model.CredentialPathEvent} {
		CredentialMisconfigured.WithLabelValues(path)
	}
	OwnershipDrainMetrics = Microservice.NewPeriodicTaskMetrics("ownership_drain")
	AlarmEventDrainMetrics = Microservice.NewPeriodicTaskMetrics("alarm_event_drain")
	AlarmEventsPending = Microservice.NewGauge("alarm_events_pending",
		"Committed alarm transitions whose event the broker has not yet accepted. Normally zero; a "+
			"growing value means device-management cannot publish to the broker, and notifications are delayed until it can.")
	AlarmEventOldestAge = Microservice.NewGauge("alarm_event_oldest_age_seconds",
		"Age of the oldest committed alarm transition still waiting for the broker: how late its notification already is.")
	AlarmEventsQuarantined = Microservice.NewGauge("alarm_events_quarantined",
		"Alarm transitions whose stored event can never be published (a payload that does not decode or encode). "+
			"They are kept in the pending_alarm_events table with the error for an operator to inspect, and are not retried.")
	EntityDeletionDrainMetrics = Microservice.NewPeriodicTaskMetrics("entity_deletion_drain")
	AgentEffectsDrainMetrics = Microservice.NewPeriodicTaskMetrics("agent_effects_drain")
	AgentEffectsExhausted = Microservice.NewCounter("agent_effects_exhausted_total",
		"Agent effect outbox rows retained after exhausting their publication attempts.")
	tokenQuarantineEarlyReleases = Microservice.NewCounter("device_token_quarantine_early_releases_total",
		"Device token quarantines released before retention expired after downstream streams drained.")
	SessionKickDrainMetrics = Microservice.NewPeriodicTaskMetrics("session_kick_drain")
	SessionKicksPending = Microservice.NewGauge("session_kicks_pending",
		"Devices whose broker sessions a provisioning revoke or reset still owes an ended-session "+
			"confirmation for (one per device and operation). Zero when every kick was confirmed.")
	SessionKickOldestAge = Microservice.NewGauge("session_kick_oldest_pending_age_seconds",
		"How long the oldest unconfirmed session kick has been owed, in seconds; 0 when none is. "+
			"While it is above zero a device whose credentials were withdrawn may still be connected "+
			"and publishing.")
	MqttStoreBackoffMetrics, CalloutRefusedStoreFull = buildMqttStoreBackoffMetrics()
	CalloutMetrics = processor.NewCalloutMetrics(Microservice)
	IssuerPinMetrics = processor.NewIssuerPinMetrics(Microservice)
	OcspMetrics = processor.NewOcspMetrics(Microservice)
	MQTT5DoorDropped = Microservice.NewCounterVec("callout_mqtt5_door_dropped_total",
		"MQTT 5 Preview authorization requests answered without a credential decision, by reason.", []string{"reason"})
	buildTrustAnchorExpiryGauge()
	GeoFencePublishFails = Microservice.NewCounter(
		"geofence_set_publish_failures_total",
		"Geofence-set manifests that could not be published — a marshal error, a broker refusal, or a transport fault. Each one means event-processing was not told about a fence edit, so containment for that tenant holds its previous fence set until a reconcile sweep repairs it. A sustained non-zero rate means fence edits are not reaching the detection engine.")
	FactPublishFails = Microservice.NewCounterVec("fact_publish_failures_total",
		"Detection-rule, device-roster, device-attribute, device-desired and device-ownership notifications that could not be published, by fact — a marshal error, a broker refusal or a transport fault. The change itself committed; the detection engine learns of it at its next reconcile against this service, a few minutes later, instead of at once (a device-desired miss is repaired by the device's next sync; a device-ownership miss stays queued and is retried by the ownership drain every second). A sustained rate means changes are taking minutes to take effect.",
		[]string{"fact"})
	// Every label value exists from startup, so an alert on the rate sees a zero series rather
	// than no series on a healthy instance.
	for _, fact := range factPublishLabels {
		FactPublishFails.WithLabelValues(fact).Add(0)
	}
}

// buildMqttStoreBackoffMetrics registers the back-off's series and the callout's count of the
// connects it refused, with infrastructure.nats.mqttFailClosed on, and nothing with it off.
//
// 🔴 ON THE INITIALIZE PATH, NOT WHERE THE BACK-OFF STARTS. afterMicroserviceStarted runs on
// every start, and a collector registered there a second time panics on the duplicate.
func buildMqttStoreBackoffMetrics() (*messaging.MqttStoreBackoffMetrics, prometheus.Counter) {
	if !Microservice.InstanceConfiguration.Infrastructure.Nats.MqttFailClosed {
		return nil, nil
	}
	return messaging.NewMqttStoreBackoffMetrics(Microservice),
		Microservice.NewCounter("callout_refused_store_full_total",
			"Device auth-callout requests refused with the generic denial because the broker's MQTT message store "+
				"was above its high-water mark.")
}

// storeBackoffGate is the half of the auth-callout responder the back-off is wired into.
type storeBackoffGate interface {
	WithStoreBackoff(storeFull func() bool, refused prometheus.Counter) *processor.CalloutResponder
}

// wireMqttStoreBackoff starts the back-off ahead of overflow and gates the callout on it, with
// the fail-closed MQTT acknowledgement on (on). Off, it starts nothing, gates nothing and returns
// nil, so the callout path is the one the setting has never touched. Stop the back-off it
// returns on the stop path; a nil one is a no-op.
func wireMqttStoreBackoff(on bool, nmgr *messaging.NatsManager, metrics *messaging.MqttStoreBackoffMetrics,
	refused prometheus.Counter, gate storeBackoffGate) *messaging.MqttStoreBackoff {
	if !on {
		return nil
	}
	b := nmgr.StartMqttStoreBackoff(context.Background(), metrics, messaging.MqttStoreBackoffInterval)
	gate.WithStoreBackoff(b.Engaged, refused)
	return b
}

// factPublishLabels are the fact label values of FactPublishFails, one per fact writer.
var factPublishLabels = []string{factDetectionRules, factDeviceRoster, factDeviceAttribute, factDeviceDesired, factDeviceOwnership}

const (
	factDetectionRules  = "detection_rules"
	factDeviceRoster    = "device_roster"
	factDeviceAttribute = "device_attribute"
	// factDeviceDesired is a configuration revision that could not be put on the device's
	// device-desired channel. Unlike the facts above, the repair is the DEVICE's next sync.
	factDeviceDesired = "device_desired"
	// factDeviceOwnership is a device ownership-changed fact (ADR-081) that could not be
	// published. It stays queued (model/ownership_outbox.go) and the next drain pass
	// publishes it again, so a sustained rate is a fact being delayed, not lost.
	factDeviceOwnership = "device_ownership"
)

// newDeadLetterSink builds this service's sink over the platform dead-letter stream, stamped
// by DeadLetters (the producer core/service built, which the max-delivery recorder shares).
//
// It is a function of its own so dead_letter_wiring_test.go builds the sink exactly as this
// service does and reads what lands on the stream: a sink over the wrong stream, or from a
// producer other than this service's, writes every letter where no reader looks, and nothing
// else here would notice.
func newDeadLetterSink(nmgr *messaging.NatsManager) (*deadletter.Sink, error) {
	w, err := nmgr.NewWriter(streams.DeadLetters)
	if err != nil {
		return nil, err
	}
	return DeadLetters.NewSink(w), nil
}

// newAlarmEventDeadLetter indexes a committed quarantine in the operator dead-letter list.
// Nil when no dead-letter stream is configured: the quarantine itself is durable without it.
func newAlarmEventDeadLetter(deadLetters *deadletter.Sink) func(context.Context, string, []byte, error) error {
	if deadLetters == nil {
		return nil
	}
	return func(ctx context.Context, reference string, payload []byte, cause error) error {
		return deadLetters.Write(ctx, deadletter.Envelope{
			Kind: deadletter.KindNotification, Reason: deadletter.ReasonUnprocessable,
			Reference: reference, Payload: payload, Detail: cause.Error(),
			Summary: "Stored alarm event cannot be relayed", OccurredAt: time.Now().UTC(),
		})
	}
}

// newInboundEventsProcessor assembles the inbound processor from this service's globals (the
// inbound readers createInboundReaders built among them), its resolver pool sized by the
// loaded configuration. It is a function of its own so
// resolution_wiring_test.go can check the configuration reaches the processor: a processor
// test builds the processor itself, so a service that stopped passing resolution.workers
// would run the default while every other test stayed green. Its loss counter is the service's
// dead-letter producer, for the same reason.
func newInboundEventsProcessor() *processor.InboundEventsProcessor {
	opts := []processor.InboundOption{
		processor.WithResolvers(Configuration.Resolution.Workers),
		processor.WithConnectionPool(Configuration.RdbConfiguration),
		processor.WithDeadLetters(DeadLetters),
		processor.WithSplitWriter(InboundSplitWriter),
		processor.WithIntegrationUplinkReaders(IntegrationUplinkReaders),
		processor.WithResolvedEnvelopes(resolvedEnvelopesOn(), ResolvedRoundPublisher),
		processor.WithTenantGone(erasureFenced),
		processor.WithStoreHold(newStoreHold("inbound-event-resolution")),
		processor.WithPlacementCheck(resolvedPlacementCheck),
		processor.WithSecretTransit(SecretTransit),
		processor.WithDeviceGenerationCheck(Api,
			Configuration.InMemoryCache.PerDeviceCacheEntries,
			time.Duration(Configuration.InMemoryCache.TtlSeconds)*time.Second),
		processor.WithGatewayNotices(messaging.NewGatewayNoticePublisher(
			func() *nats.Conn { return NatsManager.Conn() }, Microservice.InstanceId)),
	}
	// 🔴 WITHOUT THE ACCOUNTANT A FAILING DECODER IS UNBUDGETED: every failed uplink would be a
	// failed-events record, which is the flood the budgets exist to stop. It is built with the Api,
	// before the processor in every real start, so a nil here is a wiring defect and the service
	// refuses to run rather than quietly run without it.
	if DecodeAccountant == nil {
		panic("device-management: the decode accountant was not built before the inbound processor; refusing to run decoders unbudgeted")
	}
	opts = append(opts, processor.WithDecodeObserver(DecodeAccountant))
	return processor.NewInboundEventsProcessor(Microservice, InboundEventsReaders, ResolvedEventsWriter, FailedEventsWriter,
		core.NewNoOpLifecycleCallbacks(), CachedApi, Configuration.DeviceAuthMode,
		time.Duration(Configuration.MaxEventFutureSkewSeconds)*time.Second, ResolveMetrics, opts...)
}

// resolvedPlacementCheck answers whether tenant's resolved-events shard placement is available:
// placement only, not backpressure, resolved against the live manager at poll time. It is
// what a final delivery held for placement waits on.
func resolvedPlacementCheck(tenant string) error {
	_, err := NatsManager.TenantShardGroup(tenant, streams.ResolvedEvents)
	return err
}

// erasureFenced reports whether a tenant's data is being erased here, from this service's own
// schema. It fails CLOSED: a fence that cannot be read counts as erased, so an envelope walk
// never stores a member again on the strength of a database it could not ask.
func erasureFenced(tenant string) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return RdbManager == nil || rdb.CheckTenantFence(ctx, RdbManager.Database, tenant) != nil
}

// newStoreHold builds the Holder that keeps a consumer's messages unacked, outside their
// delivery budget, while this service's relational store cannot take writes (core/storehold).
// Every consumer that letters or drops a message on its last delivery has one; a function of
// its own so the wiring tests can build exactly what the service builds.
func newStoreHold(consumer string) *storehold.Holder {
	return storehold.New(Microservice, consumer, storehold.RDBProbe(RdbManager))
}

func configureIntentPreviews(api *model.Api) error {
	var err error
	if api.IntentActing, err = config.IntentExecutionPreviewEnabled(os.Getenv); err != nil {
		return err
	}
	if api.OutcomePreview, err = outcome.PreviewEnabled(); err != nil {
		return err
	}
	api.LiveAverages, err = config.LiveAveragesPreviewEnabled(os.Getenv)
	return err
}

// buildApis builds the service's two Apis over the relational store and the broker: the
// plain Api every GraphQL resolver writes through, and the caching decorator the inbound
// resolution path reads through.
//
// It is a function of its own so that the wiring tests build the Apis exactly as the
// service does. 🔴 THE EVICTOR LINE IS THE ONE THAT MATTERS: every write that invalidates a
// cache — a delete's hot-path entries, and a changed credential's or device's cached
// credentials — evicts through Api.CacheEvictor, and the GraphQL mutations run on the plain
// Api. Without it every eviction is silently skipped, a revoked credential keeps
// authenticating events from memory until its copy expires, and only a test that builds
// the Apis through here can see it.
func buildApis(nmgr *messaging.NatsManager, rdbm *rdb.RdbManager, key *credential.DeviceSecretKey, enrollment *credential.EnrollmentSecretKeys,
	cfg *config.DeviceManagementConfiguration) (*model.Api, *model.CachedApi, error) {
	// Create NATS KV caches TTL'd from configuration (ADR-022 review B2), and the
	// in-process credential cache.
	caches, err := model.InitializeCaches(nmgr, cfg)
	if err != nil {
		return nil, nil, err
	}

	// An alarm a geofence rule raised is not read by a caller without location:read, on every
	// alarm read path (model/position_withholding.go). Registered here, on the one handle every
	// Api of the process reads through, so no read path can be built without it.
	if err := model.RegisterPositionWithholding(rdbm.Database); err != nil {
		return nil, nil, err
	}

	// Wrap api around rdb manager, then wrap a caching decorator over it for the hot
	// inbound-event resolution path.
	api := model.NewApi(rdbm)
	if err := configureSnapshotScalePreview(api, os.Getenv); err != nil {
		return nil, nil, err
	}
	if err := configureIntentPreviews(api); err != nil {
		return nil, nil, err
	}
	if api.Areas3D, err = model.Areas3DPreviewEnabled(os.Getenv); err != nil {
		return nil, nil, err
	}
	ownersEnabled, err := mscfg.AlarmOwnersPreviewEnabled(os.Getenv)
	if err != nil {
		return nil, nil, err
	}
	if _, err = model.BuildingV2WritesEnabled(os.Getenv); err != nil {
		return nil, nil, err
	}
	if _, err = model.BuildingV3WritesEnabled(os.Getenv); err != nil {
		return nil, nil, err
	}
	if _, err = model.BuildingRoomFencesEnabled(os.Getenv); err != nil {
		return nil, nil, err
	}
	if err := api.ConfigureZones3D(os.Getenv); err != nil {
		return nil, nil, err
	}
	if api.AutomationPackages, err = model.AutomationPackagesEnabled(os.Getenv); err != nil {
		return nil, nil, err
	}
	// Held until equipment qualification. No profile can start a permit.
	api.OutcomeObserver = func(ctx context.Context, b outcome.Batch) outcome.Answer {
		return outcomeobserve.Observe(ctx, api, nmgr, b)
	}
	api.ProfileCapabilitiesEnabled = cfg.ProfileCapabilitiesEnabled
	api.FleetNatsConfig = &nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats
	api.TokenQuarantine = tokenQuarantineBroker{nats: nmgr, strict: api.FleetNatsConfig.MqttFailClosed}
	api.TokenQuarantineEarlyReleases = tokenQuarantineEarlyReleases
	api.AgentMetrics = AgentMetrics
	api.AgentEffectsExhausted = AgentEffectsExhausted
	api.EnableCeilingMetrics(nmgr.Microservice)
	api.DeviceSecretKey = key
	api.DeviceAuthMode = cfg.DeviceAuthMode
	api.EnrollmentKeys = enrollment
	api.MisconfiguredSecrets = CredentialMisconfigured
	// HTTP device uplinks need the same shared attempt store even with the callout disabled.
	// Counts are per credential across replicas. The Checker refuses an unreachable store;
	// its existing full-store policy also applies to both transports.
	if key != nil {
		api.DeviceCredentialChecker, err = processor.NewDeviceCredentialChecker(nmgr, key, credential.WithCounter(CredentialChecks))
		if err != nil {
			return nil, nil, err
		}
	}
	// The Checker device self-registration compares through. It is built from the SAME two keys
	// the Api digests with, so that a digest it writes is one this verifies. Without both keys
	// there is nothing to compare under, and the Api answers ErrProvisioningUnavailable rather
	// than fall back to comparing anything itself.
	if key != nil && enrollment != nil {
		if api.ProvisioningChecker, err = processor.NewProvisioningChecker(key, enrollment); err != nil {
			return nil, nil, err
		}
	}
	// The Checker inbound integration tokens are compared through, built from the SAME key the
	// Api digests them with. Without the key there is nothing to compare under, and the Api
	// answers ErrIntegrationsUnavailable.
	if enrollment != nil && enrollment.Integration != nil {
		if api.IntegrationChecker, err = processor.NewIntegrationChecker(enrollment); err != nil {
			return nil, nil, err
		}
	}
	if ownersEnabled {
		um := nmgr.Microservice.InstanceConfiguration.Infrastructure.UserManagement
		if um.Hostname == "" || um.Port == 0 {
			return nil, nil, alarmowners.ErrUnknown
		}
		alarmOwners = alarmowners.New(um.Endpoint().GraphQLURL())
	}
	// The tenant's decisions on agent proposals are asked of user-management UNDER THE CALLER'S
	// OWN TOKEN (never a service token). Without its address every proposal and approval is
	// refused with POLICY_UNAVAILABLE: nothing is decided without the policy.
	if um := nmgr.Microservice.InstanceConfiguration.Infrastructure.UserManagement; um.Hostname != "" && um.Port != 0 {
		endpoint := um.Endpoint().GraphQLURL()
		api.AgentDecider = actiongate.NewCallerDecider(endpoint)
		// User-management alone gates delegated ACK authority. Ask it on every request.
		delegated := model.NewCallerDelegatedAlarmAuthority(endpoint)
		api.DelegatedAlarmAuthority = delegated
		api.DelegatedAlarmReviewAuthority = delegated
	}
	cached := model.NewCachedApi(api, caches)
	// The write paths evict the hot-path caches through this seam (ADR-044 F2). The GraphQL
	// mutations run on the plain *Api, so the evictor is wired onto it.
	api.CacheEvictor = cached
	// An instance that runs the MQTT auth callout mints device sessions that outlive the
	// credential that opened them, so a withdrawn credential or a disabled device must also
	// END its sessions (model.SessionKicker). Without the callout there are no sessions of
	// ours to end, and the kicker stays nil.
	if nmgr.Microservice.InstanceConfiguration.Infrastructure.Nats.Auth.CalloutEnabled() {
		requests := nmgr.Microservice.NewCounterVec("session_kick_requests_total",
			"Device session kick requests by reason.", []string{"reason"})
		requests.WithLabelValues(messaging.SessionKickCertificateRetired)
		requests.WithLabelValues(messaging.SessionKickCertificateRevoked)
		api.SessionKicker = natsSessionKicker{nmgr: nmgr, instanceId: nmgr.Microservice.InstanceId, requests: requests}
		// With the MQTT 5 Preview on, a device's sessions are also on the listener, and every kick
		// (the quarantine's included) must reach them too. serveMQTT5Preview refuses to start the
		// responder without this.
		preview, err := mqtt5PreviewEnabled(os.Getenv)
		if err != nil {
			return nil, nil, err
		}
		if preview {
			api.SessionKicker = processor.PreviewSessionKicker{Broker: api.SessionKicker, Conn: nmgr.Conn,
				Instance: nmgr.Microservice.InstanceId}
		}
		// A certificate revocation sweeps a device's sessions twice; the second must outlast an
		// admission that was in flight at the first (the callout lookup timeout plus the broker's
		// own authorization timeout). Refused at startup rather than run with no real re-sweep.
		api.RevocationResweepAfter = cfg.Callout.Revocation.ResweepAfterDuration()
		if err := model.ValidateRevocationResweepAfter(api.RevocationResweepAfter, processor.DefaultCalloutLookupTimeout); err != nil {
			return nil, nil, err
		}
	}
	return api, cached, nil
}

// natsSessionKicker ends a device's broker sessions by asking the service that holds the
// system-account login (event-sources) over the data-plane connection. The connection is read
// at call time: it is replaced on a reconnect, and this is built before it exists.
type natsSessionKicker struct {
	nmgr       *messaging.NatsManager
	instanceId string
	requests   *prometheus.CounterVec
}

func (k natsSessionKicker) KickDeviceSessions(ctx context.Context, tenant, reason string, deviceTokens []string) error {
	k.requests.WithLabelValues(reason).Inc()
	return messaging.NewSessionKickRequester(k.nmgr.Conn(), k.instanceId).KickDeviceSessions(ctx, tenant, reason, deviceTokens)
}

func (k natsSessionKicker) KickQuarantinedDevice(ctx context.Context, tenant, token string, generation int64, expiresAt time.Time) error {
	return messaging.NewSessionKickRequester(k.nmgr.Conn(), k.instanceId).
		KickQuarantinedDevice(ctx, tenant, token, generation, expiresAt)
}

// createPublishWriters builds the resolved and failed events writers, each with the
// configured publish window (resolution.publishWindow). It is a function of its own so
// resolution_wiring_test.go can check the configured window reaches the writers: a processor
// test builds its own writers, so a service that stopped passing the setting would run the
// default while every other test stayed green.
func createPublishWriters(nmgr *messaging.NatsManager) error {
	// Add and initialize resolved events writer. Both inbound publish loops pipeline their
	// publishes (see config.DefaultPublishWindow for why the window is a throughput limit);
	// the processor closes these writers when it stops, before the connection drains.
	revents, err := nmgr.NewOrderedWriter(streams.ResolvedEvents, messaging.WriterResolution, Configuration.Resolution.PublishWindowSize())
	if err != nil {
		return err
	}
	ResolvedEventsWriter = revents

	// Add and initialize failed events writer.
	fevents, err := nmgr.NewOrderedWriter(streams.FailedEvents, messaging.WriterResolution, Configuration.Resolution.PublishWindowSize())
	if err != nil {
		return err
	}
	FailedEventsWriter = fevents

	// The writer a member of an event envelope that cannot be resolved yet is republished on,
	// alone, in the legacy shape (processor.WithSplitWriter). Unused until a producer writes
	// inbound envelopes.
	split, err := nmgr.NewWriter(streams.InboundEvents)
	if err != nil {
		return err
	}
	InboundSplitWriter = split

	ResolvedRoundPublisher = nil
	if resolvedEnvelopesOn() {
		rounds, err := nmgr.NewRoundPublisher(streams.ResolvedEvents, messaging.WriterResolution)
		if err != nil {
			return err
		}
		ResolvedRoundPublisher = rounds
	}
	return nil
}

// createInboundReaders builds the configured number of pull readers on the inbound-events
// durable (resolution.inboundReaders), each subscribed to the cross-tenant wildcard. They are
// readers of one consumer per configured shard group (one legacy consumer when off):
// the broker hands each message to exactly one of them, and each
// keeps its own pull in flight, so the pod reads as deep as that many replicas would while
// keeping one set of caches. It is a function of its own so resolution_wiring_test.go can
// check the setting reaches the broker: a processor test builds its own readers.
func createInboundReaders(nmgr *messaging.NatsManager) error {
	stop, err := shardgroups.Enable(nmgr)
	if err != nil {
		return err
	}
	stopStreamSharding = stop
	n := Configuration.Resolution.InboundReaderCount()
	readers := make([]messaging.MessageReader, 0, n)
	for i := 0; i < n; i++ {
		groupReaders, err := shardgroups.NewReaders(nmgr, streams.InboundEvents)
		if err != nil {
			return err
		}
		readers = append(readers, groupReaders...)
	}
	InboundEventsReaders = readers

	// The integration-uplinks durable, the carrier of an integration's raw input to the payload
	// decoder. It is created by this build and no earlier one, so a replica that predates decoders
	// never subscribes to it and cannot be handed an uplink it would refuse; messages wait in the
	// stream until a replica built with it pulls them. It is read with the same pool of resolvers,
	// and with as many pulls in flight as the inbound durable gets (the uplinks of a decoder tenant
	// are the same traffic the inbound readers would otherwise carry), and its gate is the one
	// the catalogue declares (streams.IntegrationUplinks: device-management's own backlog, and
	// resolved-events downstream).
	uplinks := make([]messaging.MessageReader, 0, n)
	for i := 0; i < n; i++ {
		r, err := nmgr.NewReader(streams.IntegrationUplinks)
		if err != nil {
			return err
		}
		uplinks = append(uplinks, r)
	}
	IntegrationUplinkReaders = uplinks
	return nil
}

func installReplayLifecycleFence(api *model.Api, open func() (*messaging.DistributedLock, time.Duration, error)) (time.Duration, error) {
	lifecycleLock, ttl, startupErr := open()
	startupTTL := ttl
	var mu sync.Mutex
	fence := func() (*messaging.DistributedLock, time.Duration, error) {
		mu.Lock()
		defer mu.Unlock()
		if lifecycleLock == nil {
			lock, lease, err := open()
			if err != nil {
				return nil, 0, err
			}
			lifecycleLock, ttl = lock, lease
		}
		return lifecycleLock, ttl, nil
	}
	// Keep lifecycle changes fenced even on a Preview-off replacement or
	// when we cannot establish whether a previously started worker is active.
	api.SetReplayDeviceLock(func(ctx context.Context, key string, run func(context.Context) error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		lock, ttl, err := fence()
		if err != nil {
			return fmt.Errorf("failed-event replay lifecycle fence unavailable: %w", err)
		}
		budget := 20 * time.Second
		if ttl > 0 && ttl < messaging.ReplayDeviceFenceMinTTL {
			// Keep writes inside the legacy lease while broker-admin repairs it.
			budget = ttl / 2
		}
		work, cancel := context.WithTimeout(ctx, budget)
		defer cancel()
		return lock.WithLock(work, key, run)
	})
	return startupTTL, startupErr
}

func createNatsComponents(nmgr *messaging.NatsManager) error {
	var floorErr error
	controlFloorWriter, floorErr = nmgr.NewWriter(streams.ControlClaimHeads)
	if floorErr != nil {
		log.Warn().Err(floorErr).Msg("Claim floor facts are unavailable; committed heads remain pending")
	}
	replayEnabled := Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay
	var ttl time.Duration
	var fenceErr error
	if replayEnabled {
		replayFenceUnavailable.WithLabelValues("lock_ttl_too_short").Set(0)
		replayFenceUnavailable.WithLabelValues("lock_unavailable").Set(0)
		ttl, fenceErr = installReplayLifecycleFence(Api, func() (*messaging.DistributedLock, time.Duration, error) {
			lock, ttl, err := nmgr.OpenReplayDeviceLifecycleLock()
			if err == nil {
				replayFenceUnavailable.WithLabelValues("lock_unavailable").Set(0)
				if ttl < messaging.ReplayDeviceFenceMinTTL {
					replayFenceUnavailable.WithLabelValues("lock_ttl_too_short").Set(1)
				}
			}
			return lock, ttl, err
		})
		switch {
		case fenceErr != nil:
			replayFenceUnavailable.WithLabelValues("lock_unavailable").Set(1)
			log.Warn().Err(fenceErr).Msg("Failed-event replay lifecycle fence unavailable")
		case ttl < messaging.ReplayDeviceFenceMinTTL:
			replayFenceUnavailable.WithLabelValues("lock_ttl_too_short").Set(1)
			log.Warn().Dur("ttl", ttl).Dur("minimum", messaging.ReplayDeviceFenceMinTTL).
				Msg("Failed-event replay unavailable due to short broker lock TTL")
		}
	}
	// Create the readers for inbound events (wildcard across tenants).
	if err := createInboundReaders(nmgr); err != nil {
		return err
	}

	if err := createPublishWriters(nmgr); err != nil {
		return err
	}

	// The ADR-024 dead-letter writer, built once and shared by every arm in this service.
	// It is created BEFORE the arms that use it so a deployment that cannot create the
	// dead-letter stream fails at startup, beside every other stream this service needs,
	// rather than at the first failure — the one moment an arm has to work.
	deadLetters, err := newDeadLetterSink(nmgr)
	if err != nil {
		return err
	}

	// Add the alarm-events writer for all three durable relays. Ordinary DETECT and
	// operator transitions enqueue immutable snapshots in their own transactions;
	// the alarm-event relay retries until the broker acknowledges them. Agent effects
	// and deletion cascades retain their independent outboxes. Poison is retained in
	// quarantine for operator repair, without depending on a dead-letter broker write.
	brokerConnected := func() bool {
		conn := nmgr.Conn()
		return conn != nil && conn.IsConnected()
	}
	aevents, err := nmgr.NewWriter(streams.AlarmEvents)
	if err != nil {
		return err
	}
	AlarmEventsWriter = aevents
	// Ordinary transitions always enqueue first; this writer serves the durable relays.
	// Through the setter: on a broker restart this runs again while relay passes may be running.
	Api.SetAlarmPublisher(processor.NewAlarmEventWriter(AlarmEventsWriter, deadLetters,
		AlarmEventMetrics).WithConnected(brokerConnected))
	Api.SetAlarmEventDeadLetter(newAlarmEventDeadLetter(deadLetters))

	// Add the entity-deleted writer and inject a publisher over it into the shared
	// Api (ADR-044): the outbox drain publishes committed deletions so cross-service
	// reference holders can remove dangling state.
	devents, err := nmgr.NewWriter(streams.EntityDeleted)
	if err != nil {
		return err
	}
	Api.EntityDeletedPublisher = processor.NewEntityDeletedWriter(devents, brokerConnected)

	// Add the detection-rules-published writer and inject a publisher into the shared
	// Api (ADR-051 slice 4b-3): PublishDeviceProfile emits the enabled detection rules
	// frozen into a new version so event-processing's DETECT engine runs them.
	drpub, err := nmgr.NewWriter(streams.DetectionRulesPublished)
	if err != nil {
		return err
	}
	Api.DetectionRulesPublishedPublisher = processor.NewDetectionRulesPublishedWriter(drpub,
		FactPublishFails.WithLabelValues(factDetectionRules))

	// Add the device-roster writer and inject a publisher into the shared Api (ADR-051
	// slice 4c-2): device create/re-type emit a roster fact so event-processing's DETECT
	// engine can arm absence for a device that has never reported (the dead-man roster).
	rosterpub, err := nmgr.NewWriter(streams.DeviceRoster)
	if err != nil {
		return err
	}
	// The connection check lets a per-device roster fan-out stop at the first fact refused while
	// the broker is unreachable, instead of waiting out a publish per device.
	Api.DeviceRosterPublisher = processor.NewDeviceRosterWriter(rosterpub,
		FactPublishFails.WithLabelValues(factDeviceRoster)).WithConnected(func() bool {
		nc := nmgr.Conn()
		return nc != nil && nc.IsConnected()
	})

	// Add the device-ownership writer (ADR-081): every write that may change a device's
	// tracked relationships publishes the device's complete current anchor set, so a
	// projection keyed by device can keep a customer-scoped stamp current between events.
	ownershippub, err := nmgr.NewWriter(streams.DeviceOwnership)
	if err != nil {
		return err
	}
	Api.DeviceOwnershipPublisher = processor.NewDeviceOwnershipWriter(ownershippub,
		FactPublishFails.WithLabelValues(factDeviceOwnership), brokerConnected)

	// Add the device-attribute writer and inject a publisher into the shared Api (ADR-051
	// slice 4c-3): a numeric, platform-set device attribute upsert/delete emits a fact so
	// event-processing can resolve a dynamic detection threshold from the device's own
	// attribute instead of a compile-time literal.
	attrpub, err := nmgr.NewWriter(streams.DeviceAttribute)
	if err != nil {
		return err
	}
	Api.DeviceAttributePublisher = processor.NewDeviceAttributeWriter(attrpub,
		FactPublishFails.WithLabelValues(factDeviceAttribute))

	// Add the device-desired writer and inject a publisher over it into the shared Api: a
	// SHARED write that mints a per-device configuration revision delivers it to the device
	// after the transaction commits. Best-effort; the device's next sync repairs a miss.
	desiredpub, err := nmgr.NewWriter(streams.DeviceDesired)
	if err != nil {
		return err
	}
	DeviceDesiredWriter = desiredpub
	desired := processor.NewDesiredConfigurationWriter(desiredpub,
		FactPublishFails.WithLabelValues(factDeviceDesired))
	preview, err := model.GatewayDesiredPreviewEnabled(os.Getenv)
	if err != nil {
		return err
	}
	if preview {
		if desired.Gateway, err = nmgr.NewWriter(streams.GatewayDesired); err != nil {
			return err
		}
		Api.GatewayDesiredInstance = nmgr.Microservice.InstanceId
	}
	Api.DeviceDesiredPublisher = desired

	// Add the geofence-set writer and inject a publisher into the shared Api (ADR-078): a
	// change to the fence SET — created, geometry edited, deleted — mints a new fence-set
	// version, and this fact carries that
	// version's FROZEN fence set to event-processing's live containment projection — so a
	// location event's inFence resolves from memory and never blocks the DETECT loop on a
	// read back into this service.
	//
	// It carries the MANIFEST of each version — which fences, and the content address of
	// each one's geometry — not the geometry itself, so no fence set can outgrow one
	// message. maxMsgSize is passed only so the writer can warn at startup about a ceiling
	// configured below a full manifest; the counter reports every announcement that did not
	// reach the wire, which is the question an operator actually has when containment stops
	// tracking fence edits.
	fencepub, err := nmgr.NewWriter(streams.GeoFenceSetManifest)
	if err != nil {
		return err
	}
	//
	// The failure counter is NOT built here: it comes from buildMetrics, which runs in
	// the initialize phase, because a counter belongs to the process while everything
	// this callback builds belongs to the connection.
	Api.GeoFenceSetPublisher = processor.NewGeoFenceSetWriter(fencepub,
		Microservice.InstanceConfiguration.Infrastructure.Nats.StreamMaxMsgSize,
		GeoFencePublishFails)

	// Add and initialize inbound events processor.
	InboundEventsProcessor = newInboundEventsProcessor()
	if replayEnabled && fenceErr == nil && ttl >= messaging.ReplayDeviceFenceMinTTL {
		eventTime := processor.EventTimePolicy{MaxFutureSkew: InboundEventsProcessor.MaxFutureSkew}
		resolver := processor.NewReplayResolver(Api, eventTime)
		key := os.Getenv(mscfg.EnvReplayCapabilityKey)
		if key == "" {
			return fmt.Errorf("failed-event replay is missing its capability key")
		}
		broker, err := nmgr.OpenReplayConnection(mscfg.NatsReplayResolver)
		if err != nil {
			return err
		}
		if err := processor.ServeFailedReplay(broker.Conn(), Microservice.InstanceId, resolver, broker.ReadFailedArchive, key); err != nil {
			broker.Close()
			return err
		}
		replayBroker = broker
	}
	err = InboundEventsProcessor.Initialize(context.Background())
	if err != nil {
		return err
	}

	// Reader + consumer for REACT raise-alarm requests (ADR-051 slice 5c / ADR-057): the raise-alarm
	// subject is the sole alarm-raise path since the 6d cutover retired the measurement evaluator.
	rareader, err := nmgr.NewReader(streams.RaiseAlarm)
	if err != nil {
		return err
	}
	RaiseAlarmReader = rareader
	// The ADR-024 arm for the hop AFTER REACT. REACT dead-letters a detection whose
	// actions it could not dispatch; an edge it dispatched successfully could still die
	// here, with the same consequence — a raise that does not re-emit until the condition
	// re-breaches, a resolve that strands its alarm.
	RaiseAlarmConsumer = newRaiseAlarmConsumer(RaiseAlarmReader, deadLetters)
	if err = RaiseAlarmConsumer.Initialize(context.Background()); err != nil {
		return err
	}

	// Reader + consumer for what devices report on device-reports: configuration sync and
	// status. A message it cannot understand is dead-lettered (the stream's declared kind).
	drreader, err := nmgr.NewReader(streams.DeviceReports)
	if err != nil {
		return err
	}
	killReader, err := nmgr.NewReader(streams.AgentActuationKills)
	if err != nil {
		return err
	}
	Api.KillFeed = model.NewKillFeed(0, nil)
	AgentKillConsumer = processor.NewAgentKillConsumer(Microservice, killReader, Api, Api.KillFeed, deadLetters)
	if err := AgentKillConsumer.Initialize(context.Background()); err != nil {
		return err
	}
	DeviceReportsReader = drreader
	DeviceReportsConsumer = newDeviceReportsConsumer(DeviceReportsReader, deadLetters)
	if err = DeviceReportsConsumer.Initialize(context.Background()); err != nil {
		return err
	}

	if preview {
		// One serial callback per subscription. The shared helper bounds each
		// turn and confirms the queue subscription before startup returns.
		nc := nmgr.Conn()
		Api.GatewayReply = func(subject string, body []byte) error {
			if !nc.IsConnected() {
				return messaging.ErrDevicePublishUnavailable
			}
			return nc.Publish(subject, body)
		}
		return messaging.SubscribeGatewayReports(nc, Microservice.InstanceId, Microservice.FunctionalArea,
			func(ctx context.Context, subject string, body []byte) {
				_, _ = Api.HandleGatewayReport(ctx, Microservice.InstanceId, subject, body)
			})
	}
	return nil
}

// ownershipDrainInterval is how often the ownership drain looks for queued facts. It bounds
// how long a committed ownership change waits to reach device-state while the broker is
// healthy; one pass on an empty queue is a lock round trip and one indexed read.
const ownershipDrainInterval = time.Second

// sessionKickDrainInterval is how often unconfirmed session kicks are retried. A kick that failed
// is usually the responder restarting, which is over within a minute or two; thirty seconds
// bounds how long a session outlives that outage without hammering a responder that is down.
const sessionKickDrainInterval = 30 * time.Second

// initSessionKickDrain builds and initializes the session-kick drain and hands the Api the
// observer that feeds its gauges. Once, in the initialize path, after the Api exists.
func initSessionKickDrain() error {
	Api.SessionKickObserver = func(pending int, oldest time.Duration) {
		SessionKicksPending.Set(float64(pending))
		SessionKickOldestAge.Set(oldest.Seconds())
	}
	SessionKickDrain = core.NewPeriodicTask(Microservice.FunctionalArea, "session-kick-drain", sessionKickDrainInterval,
		func(ctx context.Context) error {
			kickErr := Api.DrainSessionKicksLocked(ctx)
			return errors.Join(kickErr, Api.PruneDeviceTokenTombstones(ctx))
		},
		core.NewNoOpLifecycleCallbacks(), SessionKickDrainMetrics, core.WithImmediateFirstPass())
	return SessionKickDrain.Initialize(context.Background())
}

// agentProposalReaperInterval is how often overdue agent proposals are marked EXPIRED.
const agentProposalReaperInterval = time.Minute

// initAgentProposalReaper builds the agent-proposal reaper. Every replica runs it: the transition
// is conditional, so overlapping passes each move what the other has not.
func initAgentProposalReaper() error {
	AgentProposalReaper = core.NewPeriodicTask(Microservice.FunctionalArea, "agent-proposal-reaper", agentProposalReaperInterval,
		func(ctx context.Context) error {
			_, err := Api.ExpireAgentProposals(ctx)
			return err
		},
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("agent_proposal_reaper"))
	return AgentProposalReaper.Initialize(context.Background())
}

// alarmPositionClassifierInterval is how often unclassified alarms are classified: the longest an
// alarm written by an older replica during a rolling upgrade normally stays withheld from a caller without
// location:read when it need not be.
const alarmPositionClassifierInterval = time.Minute

// initAlarmPositionClassifier builds the alarm position classifier. Every replica runs it: a pass
// conditionally updates pages of unclassified rows, so two passes at once each classify what the
// other has not, and a pass with nothing to do is a probe of a partial index. It runs a first pass
// at start, so the alarms an older replica wrote before this one started wait no longer.
func initAlarmPositionClassifier() error {
	AlarmPositionClassifier = core.NewPeriodicTask(Microservice.FunctionalArea, "alarm-position-classifier", alarmPositionClassifierInterval,
		func(ctx context.Context) error {
			_, err := Api.ClassifyUnclassifiedAlarms(ctx)
			return err
		},
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("alarm_position_classifier"),
		core.WithImmediateFirstPass())
	return AlarmPositionClassifier.Initialize(context.Background())
}

// createEnrollMarkerHealInterval is how often registered group versions are checked for the
// create-enrollment marker: the longest a group version registered by a replica of the previous
// release during a rolling upgrade goes on missing new entities.
const createEnrollMarkerHealInterval = time.Minute

// initCreateEnrollMarkerHeal builds the create-enrollment marker heal. Every replica runs it: a
// rebuild runs under the family lock and re-reads the registration first, so two passes at once
// rebuild a version once. A pass with nothing to heal reads the facet refs and judges each version
// once per process. It runs a first pass at start, so what an earlier release registered is
// healed as soon as this release runs.
func initCreateEnrollMarkerHeal() error {
	healer := model.NewCreateEnrollMarkerHealer(Api)
	CreateEnrollMarkerHeal = core.NewPeriodicTask(Microservice.FunctionalArea, "create-enroll-marker-heal", createEnrollMarkerHealInterval,
		func(ctx context.Context) error {
			_, err := healer.Pass(ctx)
			return err
		},
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("create_enroll_marker_heal"),
		core.WithImmediateFirstPass())
	return CreateEnrollMarkerHeal.Initialize(context.Background())
}

func initAlarmCycleMaintenance() error {
	AlarmCycleMaintenance = core.NewPeriodicTask(Microservice.FunctionalArea, "alarm-cycle-maintenance", time.Minute,
		func(ctx context.Context) error {
			return Api.MaintainAlarmCycles(ctx, Configuration.AlarmCycleRetentionDays)
		}, core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("alarm_cycle_maintenance"),
		core.WithImmediateFirstPass())
	return AlarmCycleMaintenance.Initialize(context.Background())
}

const configurationReportMaintenanceInterval = 10 * time.Minute

// Every replica prunes independently, as the classifier above does. The bounded
// conditional DELETEs count only their own removals, so no leader is required.
func initConfigurationReportMaintenance() error {
	ConfigurationReportMaintenance = core.NewPeriodicTask(Microservice.FunctionalArea, "configuration-report-maintenance", configurationReportMaintenanceInterval,
		func(ctx context.Context) error { return Api.MaintainDeviceConfigurationReports(ctx) },
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("configuration_report_maintenance"),
		core.WithImmediateFirstPass())
	return ConfigurationReportMaintenance.Initialize(context.Background())
}

// decodeAccountingInterval is how often the decoders' health tallies and failure samples are
// written. A tally is held in memory between passes, so this is also the most a crash can lose of
// the counts (never of the failed-events records, which are written before the source is acked).
const decodeAccountingInterval = time.Minute

// initDecodeAccounting builds the payload decoders' accountant and the task that flushes it. Once,
// in the initialize path, after the Api exists; the accountant outlives a broker restart so its
// record budgets are not refilled by one.
func initDecodeAccounting() error {
	replica, err := os.Hostname()
	if err != nil || replica == "" {
		// A replica name that collided with another's would have two replicas SET the same row.
		replica = fmt.Sprintf("%s-%d", Microservice.InstanceId, os.Getpid())
	}
	// The process start is part of the identity: a restarted container keeps its hostname but not its
	// tallies, and an absolute upsert from the new process under the old name would overwrite the
	// counts the old one had already written for the same minute.
	replica = fmt.Sprintf("%s@%d", replica, time.Now().Unix())
	DecodeAccountant = processor.NewDecodeAccountant(Api, replica, DecodeAccountingMetrics)
	DecodeAccounting = core.NewPeriodicTask(Microservice.FunctionalArea, "decode-accounting", decodeAccountingInterval,
		func(ctx context.Context) error { return DecodeAccountant.Flush(ctx) },
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("decode_accounting"))
	return DecodeAccounting.Initialize(context.Background())
}

// initAgentEffectsDrain runs once; createNatsComponents rewires its publisher on
// every broker start, just as it does for the ownership drain.
func initAgentEffectsDrain() error {
	AgentEffectsDrain = core.NewPeriodicTask(Microservice.FunctionalArea, "agent-effects-drain", ownershipDrainInterval,
		func(ctx context.Context) error { return Api.DrainAgentEffectsLocked(ctx) },
		core.NewNoOpLifecycleCallbacks(), AgentEffectsDrainMetrics, core.WithImmediateFirstPass())
	return AgentEffectsDrain.Initialize(context.Background())
}

// initAlarmEventDrain initializes the immutable alarm snapshot relay once.
func initAlarmEventDrain() error {
	Api.AlarmEventObserver = func(pending int, oldest time.Duration, quarantined int) {
		AlarmEventsPending.Set(float64(pending))
		AlarmEventOldestAge.Set(oldest.Seconds())
		AlarmEventsQuarantined.Set(float64(quarantined))
	}
	AlarmEventDrain = core.NewPeriodicTask(Microservice.FunctionalArea, "alarm-event-drain", ownershipDrainInterval,
		func(ctx context.Context) error { return Api.DrainAlarmEventsLocked(ctx) },
		core.NewNoOpLifecycleCallbacks(), AlarmEventDrainMetrics, core.WithImmediateFirstPass())
	return AlarmEventDrain.Initialize(context.Background())
}

// initEntityDeletionDrain initializes the process-owned deletion outbox task.
func initEntityDeletionDrain() error {
	EntityDeletionDrain = core.NewPeriodicTask(Microservice.FunctionalArea, "entity-deletion-drain", ownershipDrainInterval,
		func(ctx context.Context) error { return Api.DrainEntityDeletionsLocked(ctx) },
		core.NewNoOpLifecycleCallbacks(), EntityDeletionDrainMetrics, core.WithImmediateFirstPass())
	return EntityDeletionDrain.Initialize(context.Background())
}

// initOwnershipDrain builds and initializes the ownership drain. Once, in the initialize
// phase: the task belongs to the process, and the publisher it drains through is re-wired by
// createNatsComponents on every broker start.
func initOwnershipDrain() error {
	OwnershipDrain = core.NewPeriodicTask(Microservice.FunctionalArea, "ownership-drain", ownershipDrainInterval,
		func(ctx context.Context) error {
			repairErr := Api.DrainAttributeRepairs(ctx)
			// A failed repair stays queued, but must not hold up unrelated ownership facts.
			ownershipErr := Api.DrainOwnershipFactsLocked(ctx)
			if repairErr != nil {
				return repairErr
			}
			return ownershipErr
		},
		core.NewNoOpLifecycleCallbacks(), OwnershipDrainMetrics, core.WithImmediateFirstPass())
	return OwnershipDrain.Initialize(context.Background())
}

// newDeviceReportsConsumer assembles the device-reports consumer from this service's globals.
// It hands the consumer the plain Api, not the cached one: a sync or a report resolves its
// device by token, and a device deleted on another replica must stop resolving at once rather
// than when a cached copy expires.
func newDeviceReportsConsumer(reader messaging.MessageReader, dead *deadletter.Sink) *processor.DeviceReportsConsumer {
	rc := processor.NewDeviceReportsConsumer(Microservice, reader,
		core.NewNoOpLifecycleCallbacks(), Api, dead, DeviceReportsMetrics)
	rc.Hold = newStoreHold("device-reports")
	return rc
}

// newRaiseAlarmConsumer assembles the raise-alarm consumer from this service's globals. It
// is a function of its own so raise_alarm_wiring_test.go can check which Api it is given.
//
// 🔴 IT GETS THE PLAIN Api, NOT THE CACHED ONE. The consumer drops an edge for a device
// that no longer exists (deleted between detection and dispatch), and it learns that by
// resolving the device token. Through the cached Api that read can be answered from another
// replica's process memory if the eviction message for the delete was lost (up to
// inMemoryCache.ttlSeconds), and the edge would then be applied to a device row that is gone. It is one indexed read
// per rule edge, far off the per-event path, so the database answers it every time.
//
// The worker count is read from Configuration here rather than passed in, so the same test
// sees the setting reach the consumer: a call site handing over a literal would build and run
// with one lane whatever raiseAlarm.workers says.
func newRaiseAlarmConsumer(reader messaging.MessageReader, dead *deadletter.Sink) *processor.RaiseAlarmConsumer {
	rc := processor.NewRaiseAlarmConsumer(Microservice, reader,
		core.NewNoOpLifecycleCallbacks(), Api, dead, RaiseAlarmMetrics, Configuration.RaiseAlarm.Workers)
	rc.Hold = newStoreHold("raise-alarm")
	return rc
}

// wireDetectionRuleValidator injects the ADR-044 sync-validation gate onto the shared
// Api when the shared service secret AND event-processing's coordinate are both
// configured, so profile publish compiles its draft detection rules against
// event-processing (ADR-051 slice 4b). It logs the enabled/disabled mode at startup so a
// misconfigured deploy (empty secret, or a config predating this feature) is visible
// rather than silently skipping validation — mirroring command-delivery's device check.
func wireDetectionRuleValidator(api *model.Api, peers *svcclient.Peers, target mscfg.ServiceEndpoint, gates *governance.SafetyGates) {
	// Assigned only when non-nil: a nil *Validator stored in the interface field is NOT a nil
	// interface, so profile publish would call a method on a nil receiver instead of skipping
	// validation.
	if v := detectionRuleValidator(peers, target, gates); v != nil {
		api.DetectionRuleValidator = v
		api.PackageClient = v.Packages()
	}
}

// detectionRuleValidator is the decision wireDetectionRuleValidator applies: the validator, or nil
// (the gate is OFF) when the service secret or event-processing's coordinate is absent. It records
// the decision on the rule_validation safety gate either way. A separate function, taking the
// configuration and the gates, so the decision is testable without a started service.
func detectionRuleValidator(peers *svcclient.Peers, target mscfg.ServiceEndpoint, gates *governance.SafetyGates) *ruleverify.Validator {
	url, err := peers.URL(target)
	if err == (svcclient.MissingError{Key: "infrastructure.serviceAuth.secret"}) {
		log.Warn().Msg("Service secret not configured — device profile publish will NOT validate detection rules against event-processing (ADR-051 slice 4b disabled).")
		gates.Set(governance.GateRuleValidation, false)
		return nil
	}
	if err != nil {
		log.Warn().Msg("event-processing endpoint not configured (infrastructure.eventProcessing) — device profile publish will NOT validate detection rules (ADR-051 slice 4b disabled).")
		gates.Set(governance.GateRuleValidation, false)
		return nil
	}
	client := peers.Client(auth.DeviceRead)
	gates.Set(governance.GateRuleValidation, true)
	log.Info().Str("eventProcessing", url).Msg("Device profile publish will validate detection rules against event-processing (ADR-051 slice 4b).")
	return ruleverify.NewValidator(client, url)
}

// calloutTenantGate is the deleted-tenant gate the device auth callout refuses connects through:
// nil when user-management is unconfigured, with the tenant_lifecycle safety gate recorded.
func calloutTenantGate(peers *svcclient.Peers, gates *governance.SafetyGates) func(string) bool {
	return governance.NewTenantLifecycleGateFor(peers, gates)
}

// wireGeoFenceCapsResolver injects the PER-TENANT geofence caps onto the shared Api: an
// operator's override, resolving to the tenant's tier, resolving to the platform default
// (ADR-023 governance, packaged per ADR-065). Three caps travel together because a fence
// set has three independent costs — one fence's compile, the manifest's size on the wire,
// and the whole set's footprint in a geometry cache every tenant shares.
//
// 🔑 A NIL RESOLVER IS SAFE, NOT DISABLED, AND THAT IS WHY THE WARNING BELOW SAYS WHICH
// NUMBERS ARE IN FORCE RATHER THAN THAT SOMETHING IS OFF. Api.geoFenceCaps answers the
// platform defaults when nothing is wired, which are exactly the numbers this service
// enforced as hard constants before the caps became tier-driven — so an instance with no
// user-management coordinate meters every tenant the way the previous release did, rather
// than not at all. The direction a governance limit must fail.
//
// Guarded on the same two coordinates as wireDetectionRuleValidator, and for the same
// reason: a config document predating this feature carries no usable user-management block,
// and building http://:0/graphql would make every fence mutation pay a doomed round trip.
//
// 🔴 THE SCOPE IS tenant:read, NOT device:read. wireDetectionRuleValidator builds a client
// with device:read because it talks to EVENT-PROCESSING; this one reads user-management's
// tenantGovernance, which is the same door command-delivery reads its held-command ceiling
// through and gates on the same scope.
func wireGeoFenceCapsResolver(peers *svcclient.Peers) {
	caps := governance.DefaultGeoFenceCaps()
	seam, err := peers.UserManagement(auth.TenantRead)
	if err == (svcclient.MissingError{Key: "infrastructure.serviceAuth.secret"}) {
		log.Warn().Int("geoFencePositionCeiling", caps.PositionCeiling).
			Int("geoFenceCeiling", caps.FenceCeiling).Int("geoFencePositionBudget", caps.PositionBudget).
			Msg("Service secret not configured — per-tenant geofence caps are disabled; metering every tenant at the platform defaults.")
		return
	}
	if err != nil {
		log.Warn().Int("geoFencePositionCeiling", caps.PositionCeiling).
			Int("geoFenceCeiling", caps.FenceCeiling).Int("geoFencePositionBudget", caps.PositionBudget).
			Msg("user-management endpoint not configured (infrastructure.userManagement) — per-tenant geofence caps are disabled; metering every tenant at the platform defaults.")
		return
	}
	Api.GeoFenceCapsResolver = governance.NewGeoFenceCapsResolver(seam.Client, seam.URL)
	log.Info().Str("userManagement", seam.URL).
		Msg("Per-tenant geofence caps enabled (override, else tier, else the platform default).")
}

// wireCalculatedMetricsCeilingResolver injects the per-tenant calculated-metrics ceiling
// (ADR-082, packaged per ADR-065): the tenant's tier setting, else the platform default.
// Left nil — every tenant at the platform default — when the service secret or the
// user-management coordinate is unset, for the reasons wireGeoFenceCapsResolver gives. It reads tenantGovernance, so tenant:read.
func wireCalculatedMetricsCeilingResolver(peers *svcclient.Peers) {
	seam, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		log.Warn().Int("calculatedMetricsPerProfile", governance.DefaultCalculatedMetricsPerProfile).
			Msg("Service secret or user-management endpoint not configured — the calculated-metrics ceiling is the platform default for every tenant.")
		return
	}
	Api.CalculatedMetricsCeiling = governance.NewCalculatedMetricsCeilingResolver(seam.Client, seam.URL)
}

// wireIntegrationsCeilingResolver injects the per-tenant integrations ceiling: the tenant's
// tier setting, else the platform default. Left nil — every tenant at the platform default —
// when the service secret or the user-management coordinate is unset, for the reasons
// wireGeoFenceCapsResolver gives. It reads tenantGovernance, so tenant:read.
func wireIntegrationsCeilingResolver(peers *svcclient.Peers) {
	seam, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		log.Warn().Int("integrationsPerTenant", governance.DefaultIntegrationsPerTenant).
			Msg("Service secret or user-management endpoint not configured — the integrations ceiling is the platform default for every tenant.")
		return
	}
	Api.IntegrationsCeiling = governance.NewIntegrationsCeilingResolver(seam.Client, seam.URL)
}

// Wiring alone never reads a tier or enables snapshot execution. An unavailable
// peer leaves a nil resolver whose Resolve method refuses the lookup.
func wireFleetCeilingResolver(api *model.Api, peers *svcclient.Peers) {
	seam, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		api.FleetCeiling = nil
		return
	}
	api.FleetCeiling = governance.NewFleetCeilingResolver(seam.Client, seam.URL)
}

func wireRulesCeilingResolver(peers *svcclient.Peers) {
	seam, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		log.Warn().
			Msg("Service secret or user-management endpoint not configured — no tier rule ceiling is enforced (only an explicit tier rulesPerTenant enforces one).")
		return
	}
	Api.RulesCeiling = governance.NewRulesCeilingResolver(seam.Client, seam.URL)
}

// wireControlHolds connects control holds to command-delivery's dispatch gate. A build that enforces
// claims does not start without it: every hold would be refused.
func wireControlHolds() error {
	if !control.Enforced {
		return nil
	}
	gate, evidence := model.NewControlHoldCoordination(Microservice, ownerProcess, servicePeers.Client(auth.TenantRead))
	if gate == nil {
		return controljournal.ErrOwnerProof
	}
	Api.ConfigureControlHoldCoordination(gate, evidence)
	return nil
}

// Called after microservice has been initialized.
// safetyGates reports whether this service's optional safety gates are wired
// (<area>_safety_gate_enabled). Built once in afterMicroserviceInitialized.
var safetyGates *governance.SafetyGates

func afterMicroserviceInitialized(ctx context.Context) error {
	alarmRuleReport, err := mscfg.AlarmRuleReportPreviewEnabled(os.Getenv)
	if err != nil {
		return err
	}
	ownerProcess = controljournal.NewOwner(Microservice, controljournal.DeviceManagement)
	if err := model.ConfigureFleetMembershipPreview(os.Getenv); err != nil {
		return err
	}
	servicePeers = svcclient.NewPeers(Microservice.InstanceConfiguration.Infrastructure, Microservice.FunctionalArea)
	// Parse configuration.
	err = parseConfiguration()
	if err != nil {
		return err
	}
	subscriptionPeer, subscriptionPeerErr := servicePeers.UserManagement(auth.TenantRead)

	// Auth degrades instead of failing startup (ADR-022 decision 3): fetch the
	// validator in the background and gate the data plane on readiness rather
	// than exiting when user-management is briefly unreachable (amends ADR-008).
	//
	// Left here rather than handed to core/service: services do not agree on how the gate
	// opens — most fetch it in the background like this, user-management has its own
	// validator and marks ready outright, and the ingest services open it with no auth
	// surface at all. Three answers is not a default.
	Microservice.StartInstanceAuthGate(ctx)

	// The three managers, their construction and the order of all four of their lifecycle
	// phases now live in core/service. What stays here is what is genuinely this service's:
	// which store, which migrations, which oncreate callback, which schema, and the wiring
	// in the two gaps between the three constructions.
	//
	// 🔑 THIS SERVICE USES THE SECOND GAP, WHICH IS UNUSUAL AND STRUCTURAL. Its caches are
	// NATS JetStream KV buckets (ADR-007), so the Api that wraps them cannot be built until
	// the broker manager exists — which is why almost everything below is in AfterNats
	// rather than AfterRdb.
	// The tenant-plane evidence service, built in AfterNats and handed to the GraphQL resolver.
	var evidence *evidenceexport.Service
	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		Rdb: &service.RdbSpec{
			AppendOnly: []any{&model.GeoFenceSetVersion{}, &model.GeoFenceGeometryBlob{},
				&model.BuildingVersion{},
				&model.DeviceProfileVersion{}, &model.DeviceProfileActivation{}, &model.EntityGroupVersion{}, &model.AssetTypeVersion{},
				&model.DeviceConfigurationRevision{}, &model.DeviceConfigurationReport{},
				&model.FleetOperation{}, &model.FleetOperationRuntime{}, &model.FleetOperationContract{}, &model.FleetOperationLine{}, &model.FleetOperationEvent{},
				&model.ControlClaim{}, &model.ControlClaimEvent{}},
			Instance:   Microservice.InstanceConfiguration.Persistence.Rdb,
			Migrations: schema.Migrations,
			Config:     Configuration.RdbConfiguration,

			AfterMigrations: schema.ControlWriterFloor.AfterMigrations(Microservice.InstanceId),
		},
		AfterRdb: func(ctx context.Context, m *service.Managers) error {
			RdbManager = m.Rdb
			Microservice.Mux().Handle(usagefeed.InventoryPath, usagefeed.Handler(Microservice.Readiness,
				func(ctx context.Context, tenant string, from, to time.Time) (usagefeed.Report, error) {
					return usageinventory.ReadUsageInventory(ctx, m.Rdb, tenant, from, to)
				}))
			usageInventory = core.NewPeriodicTask(Microservice.FunctionalArea, "usage_inventory", 500*time.Millisecond,
				func(ctx context.Context) error { return usageinventory.SealUsageInventory(ctx, m.Rdb, time.Now()) },
				core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics("usage_inventory"),
				core.WithoutJitter(), core.WithSuccessInterval(24*time.Hour))
			if err := usageInventory.Initialize(ctx); err != nil {
				return err
			}

			// Device credential secrets are stored as digests under a key derived from the
			// instance root key, so this service cannot store or check an MQTT password
			// without it: no key, no start.
			var err error
			if DeviceSecretKey, err = deriveDeviceSecretKey(); err != nil {
				return err
			}
			if EnrollmentKeys, err = deriveEnrollmentSecretKeys(); err != nil {
				return err
			}
			if SecretTransit, err = deriveSecretTransit(); err != nil {
				return err
			}
			if SessionIndexKey, err = deriveSessionIndexKey(); err != nil {
				return err
			}
			if err = digestStoredCredentialSecrets(ctx, RdbManager, DeviceSecretKey, EnrollmentKeys); err != nil {
				return err
			}

			// Build every Prometheus instrument this service exports, before the NATS manager
			// that consumes them.
			buildMetrics()
			return nil
		},
		Nats: &service.NatsSpec{OnCreate: createNatsComponents},
		// Runs once the broker manager is initialized and before the GraphQL manager is
		// built — the one point in the sequence where this service can have both a
		// relational handle and a broker to build KV buckets from.
		AfterNats: func(ctx context.Context, m *service.Managers) error {
			var err error
			Api, CachedApi, err = buildApis(m.Nats, RdbManager, DeviceSecretKey, EnrollmentKeys, Configuration)
			if err != nil {
				return err
			}
			ownerTransport = controljournal.NewOwnerTransport(ownerProcess, Api)
			ownerTransport.RouteOperation = Api.AnswerRouteOperation
			ownerTransport.Routes = Api.AnswerRoutes
			if control.Enforced {
				Microservice.NewScrapedGaugeVec("control_routes_left_closed",
					"Command routes a claims request closed whose tenant does not enforce, by route.",
					[]string{"route"}, Api.SampleRoutesLeftClosed)
			}
			Api.OwnerTransport = ownerTransport
			Api.PlacementMirror = ownerTransport.Mirror
			if err = wireControlHolds(); err != nil {
				return err
			}
			Api.ControlJournal = controljournal.New(Microservice, RdbManager, controljournal.StageAttributeObservation, controljournal.PolicySourceFromSeam(servicePeers.UserManagement(auth.TenantRead)))
			Api.OpenCommandEvidence()
			Api.ControlJournal.OpenStores()
			if err = initAgentEffectsDrain(); err != nil {
				return err
			}
			if err = initEntityDeletionDrain(); err != nil {
				return err
			}
			if err = initAlarmEventDrain(); err != nil {
				return err
			}
			if err = initOwnershipDrain(); err != nil {
				return err
			}
			if err = initSessionKickDrain(); err != nil {
				return err
			}
			if err = initAgentProposalReaper(); err != nil {
				return err
			}
			if err = initAlarmPositionClassifier(); err != nil {
				return err
			}
			if err = initCreateEnrollMarkerHeal(); err != nil {
				return err
			}
			if err = initAlarmCycleMaintenance(); err != nil {
				return err
			}
			if err = initConfigurationReportMaintenance(); err != nil {
				return err
			}
			if err = initAttributeOrphanSweep(); err != nil {
				return err
			}
			initBulkChangeMetrics()
			if err = wireFleetOTA(Api, Microservice.InstanceConfiguration.Infrastructure, os.Getenv); err != nil {
				return err
			}
			if err = wireFleetCommands(Api, Microservice.InstanceConfiguration.Infrastructure, os.Getenv); err != nil {
				return err
			}
			if control.Enforced {
				Api.Replacement = newReplacementBoundary(Api, ownerProcess)
			}
			if err = initFleetExpirySweep(); err != nil {
				return err
			}
			if err = initCrlFetchSweep(); err != nil {
				return err
			}
			if err = initControlClaimSweep(); err != nil {
				return err
			}
			if err = initReplacementRecovery(); err != nil {
				return err
			}
			if err = initFleetTargetSnapshotSweep(); err != nil {
				return err
			}
			if err = initFleetDriver(); err != nil {
				return err
			}
			if err = initSnapshotScaleCensus(); err != nil {
				return err
			}
			if err = initFleetSettlement(); err != nil {
				return err
			}
			if err = initFleetMaintenance(); err != nil {
				return err
			}
			if err = initDecodeAccounting(); err != nil {
				return err
			}

			// Wire the detection-rule validator (ADR-044 sync gate) so profile publish compiles
			// its draft rules against event-processing and fails closed on an uncompilable one.
			wireDetectionRuleValidator(Api, servicePeers, Microservice.InstanceConfiguration.Infrastructure.EventProcessing.Endpoint(), safetyGates)
			wireRuleComparer(Api, servicePeers, Microservice.InstanceConfiguration.Infrastructure.EventProcessing.Endpoint())
			wirePrincipalStanding(Api, servicePeers)
			// Signed bulk-change evidence: the tenant download and metadata, and the operator's
			// trust and issuer on /admin/graphql. Never fatal: what is missing is refused.
			evidence = wireEvidence(ctx, Api, servicePeers, safetyGates)

			// Wire the per-tenant geofence caps and the counter that reports their refusals. The
			// counter is set unconditionally, unlike the resolver: with no resolver the platform
			// defaults are still enforced, so refusals still happen and still need reporting.
			wireGeoFenceCapsResolver(servicePeers)
			wireCalculatedMetricsCeilingResolver(servicePeers)
			wireIntegrationsCeilingResolver(servicePeers)
			wireFleetCeilingResolver(Api, servicePeers)
			wireRulesCeilingResolver(servicePeers)
			if err = wireProvisioningEndpoint(); err != nil {
				return err
			}
			if err = wireRevocation(Api, Configuration, Microservice, Microservice.InstanceConfiguration.Infrastructure); err != nil {
				return err
			}
			wireBuildingPictures(ctx, Api, Microservice)
			wireReportedPositions(Api, Microservice.InstanceConfiguration.Infrastructure.DeviceState.Endpoint())
			Api.GeoFenceCapRefusals = processor.NewGeoFenceCapRefusalCounter(
				Microservice.NewCounterVec(
					"geofence_cap_refusals_total",
					"Geofence authoring calls refused by a tenant's governance cap, labelled by which cap refused (ADR-023). A sustained non-zero rate on `cap=\"geoFencePositionCeiling\"` or `cap=\"geoFenceCeiling\"` means a tenant is authoring against a packaging limit; on `cap=\"geoFencePositionBudget\"` it means a tenant's whole fence set is at its share of the shared detection geometry cache. Raise the tenant's tier, or its per-tenant override, to clear it. Deliberately NOT labelled by tenant — that would be unbounded cardinality on a multi-tenant instance; the API error names the tenant's own numbers.",
					[]string{"cap"}))
			return nil
		},
		GraphQL: &service.GraphQLSpec{
			Schema: graphql.SchemaContent,
			Resolver: func() interface{} {
				return &graphql.SchemaResolver{EvidenceExport: evidence, AlarmOwners: alarmOwners, AlarmRuleReportPreview: alarmRuleReport}
			},
			SubscriptionAllowance: governance.SubscriptionAllowanceFromSeam(subscriptionPeer, subscriptionPeerErr),
			// Evaluated after the broker manager is built, so the live alarm subscription
			// resolver (SubscribeLive, ADR-037) gets one that is already connected, before
			// the subscription server accepts a client.
			//
			// 🔴 IT READS Svc.Nats RATHER THAN THE PACKAGE VARIABLE, which is still nil at
			// this moment: NatsManager is published below, after Initialize returns, and this
			// runs inside it.
			Providers: func() map[gqlcore.ContextKey]interface{} {
				return map[gqlcore.ContextKey]interface{}{
					gqlcore.ContextRdbKey: RdbManager,
					gqlcore.ContextApiKey: Api,
					// The cached decorator is offered alongside the plain api so the profile
					// publish/rollback mutations can invalidate the shared ingest cache they
					// share with the processor (ADR-045 slice c); all other resolvers use Api.
					graphql.ContextCachedApiKey:        CachedApi,
					graphql.ContextDeviceAuthModeKey:   Configuration.DeviceAuthMode,
					graphql.ContextCertificateCheckKey: graphql.CertificateCheck(checkDeviceCertificate),
					gqlcore.ContextNatsKey:             Svc.Nats,
				}
			},
		},
	})
	safetyGates = Svc.SafetyGates()
	if err := Svc.Initialize(ctx); err != nil {
		return err
	}
	// Published for the rest of the service, which names these managers directly.
	NatsManager, GraphQLManager = Svc.Nats, Svc.GraphQL
	return nil
}

// Called after microservice has been started.
func afterMicroserviceStarted(ctx context.Context) error {
	if err := ownerProcess.Start(ctx); err != nil {
		return err
	}
	// Rdb, then NATS, then the GraphQL server. That order now lives in core/service, and
	// for this service it is load-bearing: createNatsComponents (run by NatsManager.Start)
	// injects the alarm-event publisher into the shared Api, and doing it before the HTTP
	// server accepts traffic establishes happens-before for the resolver goroutines that
	// read Api.AlarmPublisher — so an early acknowledgeAlarm/clearAlarm mutation neither
	// races the write nor leaves its queued event awaiting startup.
	if err := Svc.Start(ctx); err != nil {
		return err
	}
	if usageInventory != nil {
		if err := usageInventory.Start(ctx); err != nil {
			return err
		}
	}
	if err := startShareReader(); err != nil {
		return err
	}

	// Post-migration, insert-only backstop. Run in the background so a large
	// tenant or a peer holding the startup lock never delays readiness. Partial
	// failures are logged and retried at the next process start, never fatal.
	membershipEnrollmentOnce.Do(func() {
		api := Api
		go func() {
			if err := api.ReconcileMembershipEnrollment(ctx); err != nil {
				log.Error().Err(err).Msg("Membership enrollment startup reconcile could not run; continuing startup")
			}
		}()
	})

	// Start inbound events processor.
	err := InboundEventsProcessor.Start(ctx)
	if err != nil {
		return err
	}

	// Start the REACT raise-alarm consumer (ADR-051 slice 5c).
	err = RaiseAlarmConsumer.Start(ctx)
	if err != nil {
		return err
	}

	// Start the device-reports consumer: configuration sync and status from devices.
	if err := AgentKillConsumer.Start(ctx); err != nil {
		return err
	}
	err = DeviceReportsConsumer.Start(ctx)
	if err != nil {
		return err
	}

	// Start draining queued device ownership facts. After Svc.Start, which wired the
	// publisher the drain publishes through.
	if err := AgentEffectsDrain.Start(ctx); err != nil {
		return err
	}
	if err := EntityDeletionDrain.Start(ctx); err != nil {
		return err
	}
	if err := AlarmEventDrain.Start(ctx); err != nil {
		return err
	}
	if err = OwnershipDrain.Start(ctx); err != nil {
		return err
	}
	if stopControlFloorRelay, err = startControlFloorRelay(context.WithoutCancel(ctx), Api, controlFloorWriter); err != nil {
		return err
	}

	if err = AgentProposalReaper.Start(ctx); err != nil {
		return err
	}
	if err = AlarmPositionClassifier.Start(ctx); err != nil {
		return err
	}
	if err = CreateEnrollMarkerHeal.Start(ctx); err != nil {
		return err
	}
	if err = AlarmCycleMaintenance.Start(ctx); err != nil {
		return err
	}
	if err = ConfigurationReportMaintenance.Start(ctx); err != nil {
		return err
	}
	if err = AttributeOrphanSweep.Start(ctx); err != nil {
		return err
	}
	if err = FleetExpirySweep.Start(ctx); err != nil {
		return err
	}
	if err = CrlFetchSweep.Start(ctx); err != nil {
		return err
	}
	if err = ControlClaimSweep.Start(ctx); err != nil {
		return err
	}
	if err = ReplacementRecovery.Start(ctx); err != nil {
		return err
	}
	if FleetTargetSnapshotSweep != nil {
		if err = FleetTargetSnapshotSweep.Start(ctx); err != nil {
			return err
		}
	}
	// Counts what control admission would have said about committed effects. It needs no
	// configuration, refuses nothing, and a pod of the previous release simply does not run it.
	if Api != nil {
		Api.StartControlObservation()
	}
	if SnapshotScaleCensus != nil {
		if err = SnapshotScaleCensus.Start(ctx); err != nil {
			return err
		}
	}
	if FleetDriver != nil {
		if err = FleetDriver.Start(ctx); err != nil {
			return err
		}
	}
	if FleetSettlement != nil {
		if err = FleetSettlement.Start(ctx); err != nil {
			return err
		}
	}
	if FleetSettlementDeadline != nil {
		if err = FleetSettlementDeadline.Start(ctx); err != nil {
			return err
		}
	}
	if FleetReconcilerLag != nil {
		if err = FleetReconcilerLag.Start(ctx); err != nil {
			return err
		}
	}
	if FleetMaintenance != nil {
		if err = FleetMaintenance.Start(ctx); err != nil {
			return err
		}
	}

	// Start flushing the payload decoders' health and failure samples.
	if DecodeAccounting != nil {
		if err = DecodeAccounting.Start(ctx); err != nil {
			return err
		}
	}

	// Start the device auth-callout responder once the broker is configured for it
	// (ADR-025): it authenticates every device connect at the broker against the
	// device credential store. Absent an issuer seed the broker isn't running callout,
	// so there is nothing to serve.
	seeds, err := resolveCalloutSeeds(Microservice.InstanceConfiguration.Infrastructure.Nats.Auth, os.Getenv)
	if err != nil {
		return err
	}
	if seeds.Enabled {
		// The ADR-077 gate: a deleted tenant's devices hold credentials that still
		// resolve (nothing cascades a delete to the credential store), so without this
		// the fleet reconnects on its own backoff and keeps writing into data being
		// reclaimed. Nil when user-management is unconfigured — the gate is off, matching
		// the resolver's own fail-open, since the erasure guarantee is the per-area fence.
		infra := Microservice.InstanceConfiguration.Infrastructure
		gate := calloutTenantGate(servicePeers, safetyGates)
		// The erasure-fence read: refuses a mint for a tenant whose data this area is
		// erasing, from this service's own schema, with no remote dependency.
		fenced := func(ctx context.Context, tenant string) error {
			return rdb.CheckTenantFence(ctx, RdbManager.Database, tenant)
		}
		CalloutResponder, err = processor.NewCalloutResponder(NatsManager.Conn(), CachedApi, Api.DeviceCredentialChecker, seeds.IssuerSeed, Microservice.InstanceId, gate, fenced)
		if err != nil {
			return err
		}
		// The bounds are stated rather than left to the constructor's defaults, and the load
		// metrics are attached here: a responder without them enforces its bounds but reports
		// nothing, which left the Ingest board's callout panels empty.
		CalloutResponder.UseDeviceUplinks(infra.Nats.MqttDeviceUplinks)
		CalloutResponder.Configure(processor.DefaultCalloutMaxInFlight, processor.DefaultCalloutLookupTimeout,
			processor.DefaultCalloutStopWait, CalloutMetrics)
		// The broker encrypts each authorization request to the responder's curve key when it is
		// configured with one; the seed to open them was checked against that key above.
		if seeds.XKeySeed != "" {
			if _, err = CalloutResponder.WithRequestEncryption(seeds.XKeySeed, seeds.XKeyPublic); err != nil {
				return err
			}
		}
		// The issuer pin: a certificate connect is granted only for a request signed by a live
		// broker server, learned over the system account. Fails closed (no login, no start).
		IssuerPin, err = wireCalloutIssuerPin(ctx, CalloutResponder, Configuration, infra.Nats, IssuerPinMetrics)
		if err != nil {
			return err
		}
		if IssuerPin != nil {
			replacementBrokers.Store(IssuerPin)
			CalloutResponder.WithRenewalBroker(IssuerPin.conn)
			Api.CertificateSessionKicker = processor.NewCertificateSessionKicker(IssuerPin.conn, Microservice.InstanceId,
				processor.NewCompleteSystemGather(IssuerPin.conn, Configuration.Callout.IssuerPinGatherWindowDuration()))
		}
		// A certificate that pins no credential yet registers its device, under the tenant's
		// certificate profile, on its first connect.
		if err = wireCalloutCertificateRegistration(CalloutResponder, Api, Configuration, infra); err != nil {
			return err
		}
		// The per-device session bounds: a cap on the distinct MQTT client ids one device may
		// connect with, and a per-device connect rate.
		brokerEvictor, err := messaging.NewMqttSessionEvictor(NatsManager.Conn())
		if err != nil {
			return err
		}
		evictor, err := previewSessionEvictor(os.Getenv, processor.BrokerSessionEvictor{Store: brokerEvictor},
			NatsManager.Conn, Microservice.InstanceId)
		if err != nil {
			return err
		}
		SessionIndexFill, err = wireCalloutSessionBounds(CalloutResponder, NatsManager, evictor, SessionIndexKey, Configuration,
			CalloutMetrics, processor.SessionIndexFillInterval)
		if err != nil {
			return err
		}
		// The OCSP check of a certificate connect, for the anchors that ask for it. Off instance-wide
		// unless the fixed configuration turns it on.
		if err = wireCalloutOcsp(CalloutResponder, OcspMetrics, Configuration, infra); err != nil {
			return err
		}
		// The back-off ahead of overflow: with the fail-closed MQTT acknowledgement on, a full
		// message store closes the connections it refuses, and their reconnects would land here.
		// Above the store's high-water mark every device connect is refused at once instead, so
		// the devices still connected drain it. Off, nothing is sampled or registered.
		MqttStoreBackoff = wireMqttStoreBackoff(infra.Nats.MqttFailClosed, NatsManager, MqttStoreBackoffMetrics,
			CalloutRefusedStoreFull, CalloutResponder)
		certificateChecker.Store(CalloutResponder)
		if err = CalloutResponder.Start(); err != nil {
			return err
		}
	}
	if err = serveMQTT5Preview(os.Getenv, seeds.XKeySeed, Api.SessionKicker, func(seed, frontendPublic string) error {
		if CalloutResponder == nil {
			return errors.New("MQTT 5 Preview requires the device auth callout")
		}
		CalloutResponder.WithFrontendDropCounter(MQTT5DoorDropped)
		generation := os.Getenv("DC_MQTT5_PREVIEW_GENERATION")
		if generation == "" {
			return CalloutResponder.ServeFrontend(seed, frontendPublic)
		}
		if err := messaging.CheckMQTT5Generation(generation); err != nil {
			return err
		}
		peer, err := servicePeers.UserManagement(auth.TenantRead)
		if err != nil {
			return err
		}
		return CalloutResponder.ServeStampedFrontend(seed, frontendPublic, func(ctx context.Context, tenant string) (time.Time, error) {
			return governance.ReadTenantIncarnation(ctx, peer, tenant)
		})
	}); err != nil {
		if CalloutResponder != nil {
			err = errors.Join(err, CalloutResponder.Stop())
		}
		return err
	}

	// Both kick transports must be installed before the first pass can run.
	if err := SessionKickDrain.Start(ctx); err != nil {
		return err
	}
	if control.Enforced && CalloutResponder != nil {
		ownerTransport.PublisherBrokers = CalloutResponder.ObservePublisherBrokers
	}
	ownerTransport.Start(ctx, NatsManager)
	return nil
}

// Called before microservice has been stopped.
func beforeMicroserviceStopped(ctx context.Context) error {
	// An owner request still running would use the boot row and the database closed below.
	if err := errors.Join(ownerTransport.Stop(ctx), ownerProcess.Stop(ctx)); err != nil {
		return err
	}
	if usageInventory != nil {
		if err := usageInventory.Stop(ctx); err != nil {
			return err
		}
	}
	if shareReaderServer != nil {
		if err := shareReaderServer.Shutdown(ctx); err != nil {
			return err
		}
	}
	// Stop the auth-callout responder first (before the NATS connection closes) so
	// no in-flight device connect is left unanswered.
	if CalloutResponder != nil {
		if err := CalloutResponder.Stop(); err != nil {
			return err
		}
	}
	IssuerPin.stop()
	MqttStoreBackoff.Stop()
	SessionIndexFill.Stop()

	// Stop the ownership drain before the NATS connection drains. What it has not published
	// stays queued for whichever replica drains next.
	if err := AgentEffectsDrain.Stop(ctx); err != nil {
		return err
	}
	if err := EntityDeletionDrain.Stop(ctx); err != nil {
		return err
	}
	if err := AlarmEventDrain.Stop(ctx); err != nil {
		return err
	}
	// End post-commit relaying too, before the broker connection and the database close: later
	// kicks do nothing, and what is queued is relayed by the next replica's periodic drain.
	if Api != nil {
		if err := Api.StopAlarmEventRelay(ctx); err != nil {
			log.Warn().Err(err).Msg("An alarm event relay pass did not finish before shutdown; its events stay queued")
		}
	}
	if err := OwnershipDrain.Stop(ctx); err != nil {
		return err
	}
	if err := SessionKickDrain.Stop(ctx); err != nil {
		return err
	}
	if err := AgentProposalReaper.Stop(ctx); err != nil {
		return err
	}
	if err := AlarmPositionClassifier.Stop(ctx); err != nil {
		return err
	}
	if err := CreateEnrollMarkerHeal.Stop(ctx); err != nil {
		return err
	}
	if err := AlarmCycleMaintenance.Stop(ctx); err != nil {
		return err
	}
	if err := ConfigurationReportMaintenance.Stop(ctx); err != nil {
		return err
	}
	if err := AttributeOrphanSweep.Stop(ctx); err != nil {
		return err
	}
	if err := FleetExpirySweep.Stop(ctx); err != nil {
		return err
	}
	if err := CrlFetchSweep.Stop(ctx); err != nil {
		return err
	}
	if err := ControlClaimSweep.Stop(ctx); err != nil {
		return err
	}
	if err := ReplacementRecovery.Stop(ctx); err != nil {
		return err
	}
	if FleetTargetSnapshotSweep != nil {
		if err := FleetTargetSnapshotSweep.Stop(ctx); err != nil {
			return err
		}
	}
	if FleetMaintenance != nil {
		if err := FleetMaintenance.Stop(ctx); err != nil {
			return err
		}
	}
	if FleetDriver != nil {
		if err := FleetDriver.Stop(ctx); err != nil {
			return err
		}
	}
	if SnapshotScaleCensus != nil {
		// Close activation once the census has stopped renewing it, not at lease expiry.
		defer Api.WithdrawSnapshotScale()
		if err := SnapshotScaleCensus.Stop(ctx); err != nil {
			return err
		}
	}
	if FleetSettlement != nil {
		if err := FleetSettlement.Stop(ctx); err != nil {
			return err
		}
	}
	if FleetSettlementDeadline != nil {
		if err := FleetSettlementDeadline.Stop(ctx); err != nil {
			return err
		}
	}
	if FleetReconcilerLag != nil {
		if err := FleetReconcilerLag.Stop(ctx); err != nil {
			return err
		}
	}

	// Stop inbound events processor.
	err := InboundEventsProcessor.Stop(ctx)
	if err != nil {
		return err
	}

	// Stop the decoder accounting AFTER the resolvers, so what they tallied while draining is
	// written, and before the database goes. A failed last flush costs counts only (see
	// processor.DecodeAccountant), so it is logged and does not hold the shutdown.
	if DecodeAccounting != nil {
		if err := DecodeAccounting.Stop(ctx); err != nil {
			return err
		}
		if err := DecodeAccountant.Flush(ctx); err != nil {
			log.Warn().Err(err).Msg("The last decoder health flush failed; up to a minute of counts is lost.")
		}
	}

	// Stop the REACT raise-alarm consumer before the NATS connection drains.
	err = RaiseAlarmConsumer.Stop(ctx)
	if err != nil {
		return err
	}

	// Stop the device-reports consumer before the NATS connection drains.
	if err := AgentKillConsumer.Stop(ctx); err != nil {
		return err
	}
	err = DeviceReportsConsumer.Stop(ctx)
	if err != nil {
		return err
	}

	// GraphQL, then NATS, then Rdb: draining the HTTP server first ensures no in-flight
	// ack/clear mutation tries to publish an alarm event to a NATS connection that is
	// already shutting down (mirrors the start order). core/service walks them in exactly
	// that order, for every service.
	if stopControlFloorRelay != nil {
		stopControlFloorRelay()
	}
	if replayBroker != nil {
		replayBroker.Close()
	}
	if ownerTransport.Serving() {
		// The observer's last flush reads the placement mirror, which ends with the broker
		// connection, so it runs before that closes. The call below then does nothing.
		Svc.OnGraphQLStopped(func(ctx context.Context) {
			Api.StopControlObservation(ctx)
			ownerTransport.StopPlacement(ctx)
		})
	}
	err = Svc.Stop(ctx)
	// 🔴 THE CONTROL OBSERVER STOPS LAST OF ALL THAT COMMITS, AND BEFORE THE DATABASE CLOSES.
	// Everything that commits a device effect has stopped by this line: the bulk-change driver,
	// the inbound consumers, and, inside Svc.Stop, the GraphQL server with its in-flight
	// mutations. The observer's stop judges what they queued and writes the counts once. Stopped
	// any earlier, an effect committed afterwards would be queued for nobody and its count
	// lost on an orderly shutdown. The database is still open: the relational manager's stop
	// closes nothing, its terminate does. It runs whether or not Svc.Stop failed.
	if Api != nil {
		Api.StopControlObservation(ctx)
		ownerTransport.StopPlacement(ctx) // when the GraphQL server failed to stop
		if closeErr := Api.CloseCommandEvidence(); closeErr != nil {
			log.Warn().Err(closeErr).Msg("Closing the command evidence pools")
		}
		journalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		if journalErr := Api.ControlJournal.Close(journalCtx); journalErr != nil {
			log.Warn().Err(journalErr).Msg("Control admission journal drain ended")
		}
	}
	// Keep placement available to publishes until the service's managers finish stopping.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return err
}

// Called before microservice has been terminated.
func beforeMicroserviceTerminated(ctx context.Context) error {
	if usageInventory != nil {
		if err := usageInventory.Terminate(ctx); err != nil {
			return err
		}
	}
	if err := AgentEffectsDrain.Terminate(ctx); err != nil {
		return err
	}
	if err := EntityDeletionDrain.Terminate(ctx); err != nil {
		return err
	}
	if err := AlarmEventDrain.Terminate(ctx); err != nil {
		return err
	}
	if err := OwnershipDrain.Terminate(ctx); err != nil {
		return err
	}
	if err := SessionKickDrain.Terminate(ctx); err != nil {
		return err
	}
	if err := AgentProposalReaper.Terminate(ctx); err != nil {
		return err
	}
	if err := AlarmPositionClassifier.Terminate(ctx); err != nil {
		return err
	}
	if err := CreateEnrollMarkerHeal.Terminate(ctx); err != nil {
		return err
	}
	if err := AlarmCycleMaintenance.Terminate(ctx); err != nil {
		return err
	}
	if err := ConfigurationReportMaintenance.Terminate(ctx); err != nil {
		return err
	}
	if err := AttributeOrphanSweep.Terminate(ctx); err != nil {
		return err
	}
	if err := FleetExpirySweep.Terminate(ctx); err != nil {
		return err
	}
	if err := CrlFetchSweep.Terminate(ctx); err != nil {
		return err
	}
	if err := ControlClaimSweep.Terminate(ctx); err != nil {
		return err
	}
	if err := ReplacementRecovery.Terminate(ctx); err != nil {
		return err
	}
	if FleetTargetSnapshotSweep != nil {
		if err := FleetTargetSnapshotSweep.Terminate(ctx); err != nil {
			return err
		}
	}
	if SnapshotScaleCensus != nil {
		if err := SnapshotScaleCensus.Terminate(ctx); err != nil {
			return err
		}
	}
	if FleetMaintenance != nil {
		if err := FleetMaintenance.Terminate(ctx); err != nil {
			return err
		}
	}
	if FleetDriver != nil {
		if err := FleetDriver.Terminate(ctx); err != nil {
			return err
		}
	}
	if FleetSettlement != nil {
		if err := FleetSettlement.Terminate(ctx); err != nil {
			return err
		}
	}
	if FleetSettlementDeadline != nil {
		if err := FleetSettlementDeadline.Terminate(ctx); err != nil {
			return err
		}
	}
	if FleetReconcilerLag != nil {
		if err := FleetReconcilerLag.Terminate(ctx); err != nil {
			return err
		}
	}
	if DecodeAccounting != nil {
		if err := DecodeAccounting.Terminate(ctx); err != nil {
			return err
		}
	}

	// Terminate inbound events processor.
	err := InboundEventsProcessor.Terminate(ctx)
	if err != nil {
		return err
	}

	// Terminate the REACT raise-alarm consumer.
	err = RaiseAlarmConsumer.Terminate(ctx)
	if err != nil {
		return err
	}

	// Terminate the device-reports consumer.
	if err := AgentKillConsumer.Terminate(ctx); err != nil {
		return err
	}
	err = DeviceReportsConsumer.Terminate(ctx)
	if err != nil {
		return err
	}

	// GraphQL, then NATS, then Rdb — the same order as the stop above.
	//
	// This service used to terminate NATS first. The change is not observable:
	// GraphQLManager.ExecuteTerminate returns nil and carries no callback, so the only
	// thing that moved is a no-op, and NATS still terminates before Rdb — which is the pair
	// that actually closes handles, and which both consumers above still precede.
	err = Svc.Terminate(ctx)
	// Release the placement watch only after the service's managers terminate.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return err
}

// resolvedEnvelopesOn reports infrastructure.messaging.envelopes.resolved: whether this service
// publishes resolved-events as envelopes. A function of its own so the wiring is one read of
// one setting, not two that can disagree.
func resolvedEnvelopesOn() bool {
	return Microservice.InstanceConfiguration.Infrastructure.Messaging.Envelopes.Resolved
}

// wireRuleComparer owns a separate long-query client: comparisons may consume two
// 45-second windows, without changing the validation client's ordinary timeout.
func wireRuleComparer(api *model.Api, peers *svcclient.Peers, target mscfg.ServiceEndpoint) {
	api.RuleComparer = nil
	url, err := peers.URL(target)
	if err != nil {
		log.Warn().Msg("Automation comparison disabled: service secret or event-processing endpoint is not configured.")
		return
	}
	client := peers.With(svcclient.WithQueryTimeout(110 * time.Second)).Client(auth.DeviceRead)
	api.RuleComparer = automationreview.NewClient(client, url)
	log.Info().Str("eventProcessing", url).Msg("Automation comparison enabled.")
}

func wirePrincipalStanding(api *model.Api, peers *svcclient.Peers) {
	api.PrincipalStanding = nil
	seam, err := peers.With(svcclient.WithQueryTimeout(2 * time.Second)).UserManagement(auth.TenantRead)
	if err != nil {
		log.Warn().Msg("Automation approver standing unavailable: service secret or user-management endpoint is not configured; protected publishes will be refused.")
		return
	}
	api.PrincipalStanding = automationreview.NewStandingClient(seam.Client, seam.URL)
	log.Info().Msg("Automation approver standing enabled.")
}
