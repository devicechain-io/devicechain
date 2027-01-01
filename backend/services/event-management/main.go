// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/devicechain-io/dc-event-management/config"
	"github.com/devicechain-io/dc-event-management/graphql"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-event-management/processor"
	"github.com/devicechain-io/dc-event-management/processor/backfill"
	"github.com/devicechain-io/dc-event-management/processor/parquet"
	"github.com/devicechain-io/dc-event-management/usagepublish"
	"github.com/devicechain-io/dc-microservice/auth"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/devicechain-io/dc-microservice/shardgroups"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
)

var (
	stopAverages   context.CancelFunc
	averagesDone   chan struct{}
	missingParents prometheus.Counter
	averagesHold   *storehold.Holder

	failedReplay     *processor.FailedReplay
	stopFailedReplay context.CancelFunc
	replayBroker     *messaging.NatsManager
	failedReplayDone chan struct{}

	stopStreamSharding context.CancelFunc
	Microservice       *core.Microservice
	Configuration      *config.EventManagementConfiguration

	// Svc owns the three managers below and the order of all four of their lifecycle
	// phases. They stay named here because the rest of this service refers to them
	// directly; Svc is what decides when each one runs.
	Svc *service.Service

	RdbManager     *rdb.RdbManager
	GraphQLManager *gqlcore.GraphQLManager
	NatsManager    *messaging.NatsManager

	Api *model.Api

	ResolvedEventsReader messaging.MessageReader
	// Lifecycle components let the start/stop guard track the per-group collection
	// through the same interface used by other service component collections.
	AdditionalPersistenceProcessors []core.LifecycleComponent
	EventPersistenceProcessor       *processor.EventPersistenceProcessor
	FailedEventsWriter              messaging.MessageWriter

	// PersistMetrics is built ONCE, in the initialize phase, and shared by every
	// EventPersistenceProcessor the NATS manager's oncreate callback builds. See
	// buildMetrics.
	PersistMetrics        *processor.PersistMetrics
	AnalyticsMetrics      *model.AnalyticsMetrics
	persistenceTenantPeer svcclient.Seam

	// FailedEventsReader and FailedEventsIndexer are the failed-events index: the durable reader
	// of the stream this service also writes to, and the consumer that stores one row per
	// record, with its flood bound. FailedEventMetrics is built once in the initialize phase.
	FailedEventsReader  messaging.MessageReader
	FailedEventsIndexer *processor.FailedEventsIndexer
	FailedEventMetrics  *processor.FailedEventMetrics

	EntityDeletedReader    messaging.MessageReader
	EntityAnchorReconciler *processor.EntityAnchorReconciler

	// DeviceRosterReader feeds DeviceTokenHolders, which records when a live device holds each
	// token, so a read by a deleted token is bounded only once the token is created again.
	DeviceRosterReader messaging.MessageReader
	DeviceTokenHolders *processor.DeviceTokenHolderConsumer

	AnchorSweep           *processor.AnchorReconciliationSweep
	EntityDeletionResweep *processor.EntityDeletionResweep

	// BackfillMetrics is built once in the initialize phase, like PersistMetrics, and
	// BackfillWorker is the calculated-metric backfill worker, nil when it is switched off.
	BackfillMetrics *backfill.Metrics
	BackfillWorker  *backfill.Worker
	ParquetWorker   *parquet.Worker
	ParquetMetrics  *parquet.Metrics
	// RollupTail keeps the measurement rollup's history older than its refresh policy's reach
	// correct, for readings the platform accepted dated that far back. It runs whether or not the
	// calculated-metric backfill does.
	RollupTail *backfill.TailSweeper
	// RollupHour fills the hour aggregate before its migration-time marker.
	RollupHour *backfill.HourlyBackfiller
	// UsageRollup keeps the per-tenant daily usage record current (see model.TenantEventUsageDay).
	UsageRollup *processor.UsageRollupSweep
	// UsagePublish is nil unless the instance publishes its sealed days (usagepublish.EnvEnabled).
	UsagePublish *usagepublish.Publisher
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
			Postprocess: func(context.Context) error { return nil },
		},
		Terminator: core.LifecycleCallback{
			Preprocess:  beforeMicroserviceTerminated,
			Postprocess: func(context.Context) error { return nil },
		},
	}
	Microservice = core.NewMicroservice(callbacks)
	Microservice.Run()
}

// Parses the configuration from raw bytes.
func parseConfiguration() error {
	config := &config.EventManagementConfiguration{}
	err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, config)
	if err != nil {
		return err
	}
	Configuration = config
	return nil
}

// buildMetrics creates this service's Prometheus instruments exactly once, before
// startup reconciliation uses them.
//
// 🔴 IT IS CALLED FROM THE INITIALIZE PHASE, NOT FROM WHERE THE PROCESSOR IS BUILT.
// The processor is built in createNatsComponents, which the NATS manager invokes on
// EVERY start, and a collector belongs to the PROCESS whereas everything that callback
// builds belongs to the CONNECTION — registering one twice on this microservice's
// registry panics. Initialize is where the process's own singletons are made, which is
// what makes this the safe half; messaging.NewNatsManager carries the reasoning.
func buildMetrics() {
	missingParents = Microservice.NewCounter("average_parent_missing_total",
		"Averages dropped because their reading was never stored although event persistence had passed it.")
	graphql.InitLiveSubscriptionMetrics(Microservice)
	AnalyticsMetrics = model.NewAnalyticsMetrics(Microservice)
	PersistMetrics = processor.NewPersistMetrics(Microservice)
	BackfillMetrics = backfill.NewMetrics(Microservice)
	FailedEventMetrics = processor.NewFailedEventMetrics(Microservice)
	if Configuration.ParquetExport.Enabled {
		ParquetMetrics = parquet.NewMetrics(Microservice, RdbManager, Configuration.Lifecycle.RetentionDays)
	}
}

// newEventPersistenceProcessor assembles the persistence processor from this service's
// globals: its writers sized by the loaded configuration, and the instruments built once in
// afterMicroserviceInitialized — handed in because a collector belongs to the process while
// everything the NATS callback builds belongs to the connection, and a second registration
// panics. It is a function of its own so a test can check the configuration reaches the
// processor, which nothing else exercises.
func newEventPersistenceProcessor(reader messaging.MessageReader, writer messaging.MessageWriter,
	opts ...processor.ProcessorOption) *processor.EventPersistenceProcessor {
	options := append([]processor.ProcessorOption{processor.WithPersistence(Configuration.Persistence),
		processor.WithInvalidEventFence(invalidEventFence), processor.WithPersistenceTenantPeer(persistenceTenantPeer)}, opts...)
	return processor.NewEventPersistenceProcessor(Microservice, reader, writer,
		core.NewNoOpLifecycleCallbacks(), Api, PersistMetrics, options...)
}

// invalidEventFence reads the erasure fence for an unreadable message's tenant, on the
// tenant's own database (the context carries the tenant, so a sharded instance reads the
// group that holds it).
func invalidEventFence(ctx context.Context, tenant string) error {
	return rdb.CheckTenantFence(ctx, RdbManager.DB(ctx), tenant)
}

// newFailedEventsIndexer assembles the failed-events index consumer from this service's
// globals, with the store hold that keeps a record unacked through a database outage. A
// function of its own so the wiring test can build exactly what the service builds.
func newFailedEventsIndexer(reader messaging.MessageReader) *processor.FailedEventsIndexer {
	ix := processor.NewFailedEventsIndexer(Microservice, reader, Api, FailedEventMetrics,
		core.NewNoOpLifecycleCallbacks())
	ix.Hold = storehold.New(Microservice, "failed-events", storehold.RDBProbe(RdbManager))
	return ix
}

// openReplay connects failed-event replay and records its activation, before this pod stores
// anything. With replay off it leaves the mark that ends any earlier activation instead: from
// here on this pod stores events without receipts.
func openReplay(ctx context.Context, nmgr *messaging.NatsManager) ([]processor.ProcessorOption, error) {
	if failedReplay == nil {
		return nil, Api.CloseReplayActivations(ctx)
	}
	lifecycleLock, err := nmgr.NewReplayDeviceFence()
	if err != nil && !errors.Is(err, messaging.ErrReplayDeviceFenceTTL) {
		return nil, err
	}
	failedReplay.Unavailable = err
	if err != nil {
		log.Warn().Err(err).Msg("Failed-event replay unavailable")
	}
	key := os.Getenv(mscfg.EnvReplayCapabilityKey)
	if key == "" {
		return nil, errors.New("failed-event replay is missing its capability key")
	}
	broker, err := nmgr.OpenReplayConnection(mscfg.NatsReplayRequester)
	if err != nil {
		return nil, err
	}
	failedReplay.Read = broker.ReadFailedArchive
	failedReplay.Resolve = processor.ReplayResolver(broker, Microservice.InstanceId, key)
	failedReplay.SourceHeads = broker.ReplaySourceHeads
	if lifecycleLock != nil {
		failedReplay.DeviceLock = lifecycleLock.WithLock
	}
	if err := failedReplay.RecordSourceCoverage(ctx); err != nil {
		if !errors.Is(err, model.ErrReplayActivationClosed) {
			broker.Close()
			return nil, err
		}
		// Live events still claim receipts; only replay itself is refused, with the remedy.
		failedReplay.Unavailable = err
		log.Warn().Err(err).Msg("Failed-event replay unavailable")
	}
	replayBroker = broker
	return []processor.ProcessorOption{processor.WithReplayTracking()}, nil
}

// Create messaging components used by this microservice.
func createNatsComponents(nmgr *messaging.NatsManager) error {
	stop, err := shardgroups.Enable(nmgr)
	if err != nil {
		return err
	}
	stopStreamSharding = stop
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	replayTracking, err := openReplay(ctx, nmgr)
	if err != nil {
		return err
	}

	// Create reader for resolved events (wildcard across tenants).
	readers, err := shardgroups.NewReaders(nmgr, streams.ResolvedEvents)
	if err != nil {
		return err
	}
	ResolvedEventsReader = readers[0]

	// Add and initialize failed events writer.
	fevents, err := nmgr.NewWriter(streams.FailedEvents)
	if err != nil {
		return err
	}
	FailedEventsWriter = fevents

	// Add and initialize inbound events processor.
	EventPersistenceProcessor = newEventPersistenceProcessor(ResolvedEventsReader, FailedEventsWriter, replayTracking...)
	err = EventPersistenceProcessor.Initialize(context.Background())
	if err != nil {
		return err
	}

	AdditionalPersistenceProcessors = nil
	for _, reader := range readers[1:] {
		p := newEventPersistenceProcessor(reader, FailedEventsWriter, replayTracking...)
		if err := p.Initialize(context.Background()); err != nil {
			return err
		}
		AdditionalPersistenceProcessors = append(AdditionalPersistenceProcessors, p)
	}

	// Reader + reconciler for entity-deletion events (ADR-044): drops event_anchors
	// rows referencing an entity deleted in device-management. Durable, idempotent.
	dentity, err := nmgr.NewReader(streams.EntityDeleted)
	if err != nil {
		return err
	}
	EntityDeletedReader = dentity
	EntityAnchorReconciler = processor.NewEntityAnchorReconciler(Microservice, EntityDeletedReader,
		Api, core.NewNoOpLifecycleCallbacks())
	if err := EntityAnchorReconciler.Initialize(context.Background()); err != nil {
		return err
	}

	// Reader + consumer of device-roster facts: a live device holds a token since the fact's
	// instant. Durable and from the start of the retained stream (every write is forward-only,
	// so the first-enablement replay only catches up); only this release's pods create it.
	droster, err := nmgr.NewReader(streams.DeviceRoster)
	if err != nil {
		return err
	}
	DeviceRosterReader = droster
	DeviceTokenHolders = processor.NewDeviceTokenHolderConsumer(Microservice, DeviceRosterReader,
		Api, core.NewNoOpLifecycleCallbacks())
	if err := DeviceTokenHolders.Initialize(context.Background()); err != nil {
		return err
	}

	// The failed-events index: a durable reader of the stream this service also writes to,
	// storing one row per record (flood-bounded) for the tenant's failedEvents query.
	fevread, err := nmgr.NewReader(streams.FailedEvents)
	if err != nil {
		return err
	}
	FailedEventsReader = fevread
	averagesHold = storehold.New(Microservice, "calculated-averages", storehold.RDBProbe(RdbManager))
	FailedEventsIndexer = newFailedEventsIndexer(FailedEventsReader)
	return FailedEventsIndexer.Initialize(context.Background())
}

// wireAnchorSweep builds the reconciliation sweep (ADR-044 decision 3) when it is
// configured — a positive interval plus the shared service secret and the
// device-management endpoint it queries. It is disabled (with a log line) otherwise:
// the entity.deleted consumer remains the primary path, so a missing sweep degrades
// gracefully rather than failing startup.
func wireAnchorSweep(ctx context.Context, peers *svcclient.Peers) error {
	interval := Configuration.AnchorSweepIntervalSeconds
	if interval <= 0 {
		log.Warn().Msg("Anchor reconciliation sweep disabled (interval <= 0). Its device-token holder repair is " +
			"disabled with it: a re-created device token whose roster fact was lost stays unbounded by token reads.")
		return nil
	}
	infra := Microservice.InstanceConfiguration.Infrastructure
	seam, err := peers.Seam(infra.DeviceManagement.Endpoint(), auth.DeviceRead)
	if err != nil {
		log.Warn().Msg("Service secret, device-management, or user-management endpoint not configured — anchor reconciliation " +
			"sweep disabled, and its device-token holder repair with it: a re-created device token whose roster fact was lost " +
			"stays unbounded by token reads.")
		return nil
	}
	AnchorSweep = processor.NewAnchorReconciliationSweep(Microservice, Api, seam.Client, seam.URL,
		time.Duration(interval)*time.Second, core.NewNoOpLifecycleCallbacks())
	if err := AnchorSweep.Initialize(ctx); err != nil {
		return err
	}
	log.Info().Str("deviceManagement", seam.URL).Int("intervalSeconds", interval).
		Msg("Anchor reconciliation sweep enabled (ADR-044 decision 3).")
	return nil
}

// newBackfillRuntime is what the backfill API checks a request against: whether the worker runs on
// this instance (CalculatedBackfillConfiguration.Runs, the one decision, so the API and the worker
// cannot disagree) and the retention a range must respect. Plans is set when the worker is wired.
// The runtime carries only the tenant-facing reason; why, with the settings and the instance's
// numbers, is returned for the startup log and never served.
func newBackfillRuntime(c *config.EventManagementConfiguration) (rt *model.BackfillRuntime, why string) {
	run, why, public := c.CalculatedBackfill.Runs(c.TsdbConfiguration, c.Persistence)
	return &model.BackfillRuntime{
		Runs: run, WhyNot: public,
		RetentionDays: c.Lifecycle.RetentionDays,
		ChunkInterval: time.Duration(c.Lifecycle.ChunkIntervalHours) * time.Hour,
	}, why
}

// wireRollupTail builds the historical refresh tasks: the tail sweep repairs late
// readings outside the policy's reach, and the hour backfill fills the migration-era gap.
// They share the calculated backfill's lock and connection-pool headroom requirement.
func wireRollupTail(ctx context.Context) error {
	// A sweep pins one pooled connection for as long as it runs, the same as the backfill worker, so
	// it needs the same room beside the persistence writers. On a pool without it the worker is
	// already off; a sweep taking the last connection would starve the reads and the other
	// maintenance that share it, which is worse than the rollup gap it closes.
	if need, have := Configuration.Persistence.Writers+config.BackfillPoolConnections+config.PoolHeadroom,
		rdb.EffectiveMaxOpenConnections(Configuration.TsdbConfiguration); need > have {
		log.Warn().Int("needed", need).Int("poolSize", have).
			Msg("Rollup tail sweep and hour backfill are not running: the event store's connection pool has no connection to spare " +
				"beside the persistence writers. Readings dated more than 30 days back will not appear in " +
				"rollup-backed bucketed reads. Raise tsdbConfiguration.maxOpenConnections or lower persistence.writers.")
		return nil
	}
	RollupTail = backfill.NewTailSweeper(Microservice, RdbManager, backfill.Config{
		ChunkInterval: time.Duration(Configuration.Lifecycle.ChunkIntervalHours) * time.Hour,
		RetentionDays: Configuration.Lifecycle.RetentionDays,
	}, BackfillMetrics, core.NewNoOpLifecycleCallbacks())
	if err := RollupTail.Initialize(ctx); err != nil {
		return err
	}
	RollupHour = backfill.NewHourlyBackfiller(Microservice, RdbManager, Api.RollupRetentionDays,
		core.NewNoOpLifecycleCallbacks())
	return RollupHour.Initialize(ctx)
}

// eventStoreReady is the AfterRdb hook. The admin route depends on the
// initialized store and API, and must be registered before serving begins.
func eventStoreReady(peers *svcclient.Peers, initialize func(context.Context, *service.Managers) error) func(context.Context, *service.Managers) error {
	return func(ctx context.Context, m *service.Managers) error {
		if err := initialize(ctx, m); err != nil {
			return err
		}
		return wireUsage(ctx, peers)
	}
}

// wireUsage builds the usage rollup sweep and registers the admin plane that serves its record.
//
// The admin handler is the instance-scoped /admin/graphql endpoint: it validates IDENTITY-tier
// tokens only, so a tenant access token cannot reach it. It sets no tenant and no system context;
// the usage read puts the requested tenant in its own context (model.Api.TenantEventUsage).
func wireUsage(ctx context.Context, peers *svcclient.Peers) error {
	UsageRollup = processor.NewUsageRollupSweep(Microservice, RdbManager, Api, processor.UsageRollupInterval,
		core.NewNoOpLifecycleCallbacks())
	if err := UsageRollup.Initialize(ctx); err != nil {
		return err
	}
	adminSchema := usageSchema(Api, peers, Microservice.InstanceConfiguration.Infrastructure)
	admin := gqlcore.NewAdminHttpHandler(adminSchema, map[gqlcore.ContextKey]interface{}{
		gqlcore.ContextRdbKey: RdbManager,
		gqlcore.ContextApiKey: Api,
	}, Microservice.Readiness)
	Microservice.Mux().Handle("/admin/graphql", admin)
	return wireUsagePublish(ctx, peers)
}

// wireUsagePublish builds the usage report publisher when the instance opted in.
func wireUsagePublish(ctx context.Context, peers *svcclient.Peers) error {
	enabled, err := usagepublish.Enabled(os.Getenv)
	if err != nil || !enabled {
		return err
	}
	um, err := peers.UserManagement(auth.TenantRead)
	if err != nil {
		return fmt.Errorf("usage reports need user-management: %w", err)
	}
	UsagePublish = usagepublish.New(Microservice, RdbManager, Api, um)
	return UsagePublish.Initialize(ctx)
}

func usageSchema(api *model.Api, peers *svcclient.Peers, infra mscfg.InfrastructureConfiguration) *gqlcore.Schema {
	if peer, err := peers.Seam(infra.DeviceManagement.Endpoint(), auth.UsageRead); err == nil {
		api.UsageInventory = usagefeed.Pull(peer, usagefeed.InventoryPath)
	}
	if peer, err := peers.Seam(infra.CommandDelivery.Endpoint(), auth.UsageRead); err == nil {
		api.UsageCommands = usagefeed.Pull(peer, usagefeed.CommandsPath)
	}
	return gqlcore.MustParseSchema(graphql.AdminSchemaContent, &graphql.AdminResolver{
		RefreshUsage: api.RefreshUsageDimensions,
	})
}

// wireBackfill builds the calculated-metric backfill worker (ADR-082), unless it is off: the
// operator switched it off, or left it unset on a pool with no room for it
// (CalculatedBackfillConfiguration.Runs). It is inert until a job exists: a pass is one lock attempt and one query.
//
// Its device-management client is its own, built here and not inside wireAnchorSweep's branch,
// because that one exists only when the sweep is on. It holds device:read and nothing else: the
// roster door is all the worker reads, and it acts for no user.
//
// With no device-management endpoint or service secret the worker still runs, with no roster:
// it leaves a job it finds alone and says so, rather than failing a job for a deployment gap.
func wireBackfill(ctx context.Context, peers *svcclient.Peers) error {
	bc := Configuration.CalculatedBackfill
	rt, why := newBackfillRuntime(Configuration)
	// The API is told whether the worker runs, and why not, so a start is refused with that
	// reason instead of queueing a job nothing would run.
	Api.Backfill = rt
	if !rt.Runs {
		// Validate already refused the one case that is an error (enabled: true on a pool too
		// small for it). What reaches here is an operator's false, or an unset switch on a pool
		// tuned before the worker existed, which is left off rather than refused; the second
		// is a warning because nothing else says the worker is not running.
		ev := log.Warn()
		if bc.Enabled != nil {
			ev = log.Info()
		}
		ev.Str("reason", why).Msg("Calculated-metric backfill worker is not running.")
		return nil
	}
	var roster backfill.Roster
	infra := Microservice.InstanceConfiguration.Infrastructure
	if seam, err := peers.Seam(infra.DeviceManagement.Endpoint(), auth.DeviceRead); err == nil {
		roster = backfill.NewGraphQLRoster(seam.Client, seam.URL)
		rt.Plans = backfill.NewGraphQLPlanSource(seam.Client, seam.URL)
	} else {
		log.Warn().Msg("Service secret, device-management or user-management endpoint not configured — " +
			"calculated-metric backfill has no roster, and will leave any job it finds waiting; " +
			"starting a backfill is refused as unavailable.")
	}
	BackfillWorker = backfill.NewWorker(Microservice, RdbManager, roster, backfill.Config{
		RowsPerSecond: bc.RowsPerSecond,
		ChunkInterval: time.Duration(Configuration.Lifecycle.ChunkIntervalHours) * time.Hour,
		RetentionDays: Configuration.Lifecycle.RetentionDays,
	}, BackfillMetrics, core.NewNoOpLifecycleCallbacks())
	return BackfillWorker.Initialize(ctx)
}

// appendOnlyModels are the tables whose rows nothing prunes, reported through the shared
// storage-growth collector (append_only_table_bytes and _rows_estimate). The deletion
// watermark table gains one row per distinct deleted (tenant, entity type, token) and
// keeps it for the life of the tenant: it is what stops a re-created token from reading
// the earlier incarnation's history, so it is measured and alerted on, not pruned.
//
// The device token holder table gains one row per distinct device token a live device was
// ever known to hold, and keeps it for the life of the tenant too: it is what tells a
// re-created token from one that was only deleted. It is measured but NOT alerted on by size.
// Its rows are, in the main, the tenant's devices plus its deleted device tokens. Growth with
// the fleet is the fleet itself, which no absolute size can tell from a loop; and a loop that
// creates and deletes devices under new tokens grows the watermark table by a row per token
// too, which EntityDeletionWatermarksLarge watches. A holder can also outlive both a live
// device and a watermark row, when the deletion fact was never recorded (dropped after its
// redeliveries ran out, or aged out of the stream) or a roster fact landed after the
// deletion; such rows are bounded by lost deletions, not by anything a size alert would add.
// The table's size is still on the series, and the event store's volume alerts cover the
// space. The chart's event-management rule group says the same next to the alert, and its
// rule test pins that a large holder table does not raise it.
var appendOnlyModels = []any{&model.EntityDeletionWatermark{}, &model.DeviceTokenHolder{}}

// Called after microservice has been initialized.
func afterMicroserviceInitialized(ctx context.Context) error {
	// Parse configuration.
	err := parseConfiguration()
	if err != nil {
		return err
	}

	infra := Microservice.InstanceConfiguration.Infrastructure
	peers := svcclient.NewPeers(infra, Microservice.FunctionalArea)
	subscriptionPeer, subscriptionPeerErr := peers.UserManagement(auth.TenantRead)
	persistenceTenantPeer = subscriptionPeer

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
	// in AfterRdb that has to happen between two of the constructions.
	Svc = service.New(Microservice, service.Spec{
		GovernanceRefreshes: true,
		Rdb: &service.RdbSpec{
			AppendOnly: appendOnlyModels,
			// 🔴 THE EVENT STORE, NOT THE RELATIONAL ONE. This service's tables are
			// hypertables and live in the instance's TimescaleDB cluster, which is a
			// different database from the one every other area opens. It is named here
			// rather than defaulted because core/service must not guess: pointing this at
			// Persistence.Rdb would create this schema in the wrong cluster, and would
			// also make dcctl count this area against the relational connection budget it
			// never draws on.
			Instance:   Microservice.InstanceConfiguration.Persistence.Tsdb,
			Migrations: model.Migrations,
			Config:     Configuration.TsdbConfiguration,
		},
		// Runs once the rdb manager is initialized and before the other two are built.
		AfterRdb: eventStoreReady(peers, func(ctx context.Context, m *service.Managers) error {
			RdbManager = m.Rdb

			// Create RDB caches.
			model.InitializeCaches(RdbManager)

			// Wrap api around rdb manager. The rollup read-path kill-switch (ADR-026) is set
			// from config: bucketed reads use the measurement_rollups continuous aggregate
			// unless an operator disables it.
			Api = model.NewApi(RdbManager)
			Api.ParquetExportEnabled = Configuration.ParquetExport.Enabled
			Api.RollupReadsDisabled = Configuration.Lifecycle.DisableRollupReads

			// Reconcile the TimescaleDB data-lifecycle policies (ADR-026) now that the
			// hypertables exist — the migrations ran in the manager's initialize, which has
			// just returned. Best-effort with loud logging inside; a returned error means
			// the reconcile could not be attempted.
			//
			// 🔑 THIS RUNS IN THE INITIALIZE PHASE, WHERE IT USED TO RUN IN THE START PHASE
			// BETWEEN TWO MANAGER STARTS. Nothing was lost by moving it: RdbManager's start
			// is literally `return nil`, so there is no "started" state a database
			// operation could be waiting for — the connection and the hypertables both
			// exist the moment initialize returns. What it still must not do is happen
			// after the GraphQL server begins accepting, and running a phase earlier keeps
			// that with room to spare.
			lc := Configuration.Lifecycle
			compressAfterDays := config.DefaultCompressAfterDays
			if lc.CompressAfterDays != nil { // normally set by ApplyDefaults; guard against a nil deref
				compressAfterDays = *lc.CompressAfterDays
			}
			failedEventRetentionDays := config.DefaultFailedEventRetentionDays
			if lc.FailedEventRetentionDays != nil { // normally set by ApplyDefaults; guard against a nil deref
				failedEventRetentionDays = *lc.FailedEventRetentionDays
			}
			policy := model.DataLifecyclePolicy{
				ParquetExportEnabled:     Configuration.ParquetExport.Enabled,
				ChunkIntervalHours:       lc.ChunkIntervalHours,
				CompressAfterDays:        compressAfterDays,
				RetentionDays:            lc.RetentionDays,
				FailedEventRetentionDays: failedEventRetentionDays,
				// Passed through as a pointer: nil means "no override", so location inherits
				// the uniform window. Collapsing it to an int here would lose the distinction
				// between "unset" and an explicit 0 (retention off for location only).
				LocationRetentionDays: lc.LocationRetentionDays,
			}
			Api.RollupRetentionDays = policy.RollupRetentionDays()
			if err := model.ApplyDataLifecyclePolicies(ctx, RdbManager, policy); err != nil {
				return err
			}

			// Build process instruments before reconciliation and the NATS manager use them.
			buildMetrics()

			// Converge the read-only SQL/BI surface — its tenant-filtered views and the
			// privileges over them. It runs here rather than only in a migration for two
			// reasons: the reader group role is created by the database cluster
			// asynchronously, so a pod can reach the database before the role exists (a
			// migration would record that one failure as done and leave a surface nobody can
			// read); and the views themselves carry the tenant boundary, which should not be
			// something a database can lose permanently between schema changes. See
			// model/analytics.go. A returned error means the boundary could not be put back,
			// which is not a state to serve from — and returning it here means the GraphQL
			// server is never built, let alone started.
			if err := model.ReconcileAnalyticsSurface(ctx, RdbManager, AnalyticsMetrics); err != nil {
				return err
			}

			// Build the reconciliation sweep (ADR-044 decision 3), the backstop for
			// entity-deletion events missed by the primary consumer. It needs the Api and
			// nothing else, which is what makes this the right side of the sequence for it.
			EntityDeletionResweep = processor.NewEntityDeletionResweep(Microservice, Api, core.NewNoOpLifecycleCallbacks())
			if err := EntityDeletionResweep.Initialize(ctx); err != nil {
				return err
			}
			if err := wireAnchorSweep(ctx, peers); err != nil {
				return err
			}
			if Api.ParquetExportEnabled {
				vault, err := secrets.NewFromConfig(ctx, infra.Secrets, RdbManager.Database)
				if err != nil {
					return errors.New("Parquet secret store unavailable")
				}
				pool, err := RdbManager.Database.DB()
				if err != nil {
					return errors.New("Parquet pool unavailable")
				}
				pressure := func() bool {
					stats := pool.Stats()
					return stats.MaxOpenConnections > 0 && stats.InUse+config.PoolHeadroom >= stats.MaxOpenConnections
				}
				ParquetWorker = parquet.NewWorker(Microservice, Api, pressure, Configuration.ParquetExport.Hosts, vault)
				ParquetWorker.SetMetrics(ParquetMetrics)
				if err := ParquetMetrics.Initialize(ctx); err != nil {
					return err
				}
				if err := ParquetWorker.Initialize(ctx); err != nil {
					return err
				}
			}
			if err := wireBackfill(ctx, peers); err != nil {
				return err
			}
			if err := wireRollupTail(ctx); err != nil {
				return err
			}
			if infra.Messaging.FailedEventReplay {
				activation, err := mscfg.FailedReplayActivation(os.Getenv)
				if err != nil {
					return err
				}
				seam, err := peers.UserManagement(auth.TenantRead)
				if err != nil {
					return err
				}
				directory := governance.NewTenantLifecycleResolver(seam.Client, seam.URL)
				failedReplay = &processor.FailedReplay{
					API: Api, Instance: Microservice.InstanceId, Activation: activation, Inactive: directory.GoneOrUnverified,
				}
				// Built here, once per process: the probe runs per start, and a collector
				// registered twice panics.
				replayResolverProbeState = newReplayResolverProbeState()
			}
			return nil
		}),
		Nats: &service.NatsSpec{OnCreate: createNatsComponents},
		GraphQL: &service.GraphQLSpec{
			Schema:                graphql.SchemaContent,
			SubscriptionAllowance: governance.SubscriptionAllowanceFromSeam(subscriptionPeer, subscriptionPeerErr),
			Resolver: func() interface{} {
				r := graphql.NewSchemaResolver(failedReplay, infra.Messaging.FailedEventReplay)
				if ParquetWorker != nil {
					r.Pressure = ParquetWorker.Pressure
					r.Destinations, r.Probe = ParquetWorker.Destinations, ParquetWorker.Probe
				}
				return r
			},
			// Evaluated when the GraphQL manager is built, which is after the broker
			// manager — so the live subscription resolvers (SubscribeLive) get a NATS
			// manager that is already connected, before the subscription server accepts a
			// client.
			//
			// 🔴 IT READS Svc.Nats RATHER THAN THE PACKAGE VARIABLE, which is still nil at
			// this moment: NatsManager is published below, after Initialize returns, and
			// this runs inside it. Capturing the variable would hand every subscription
			// resolver a nil manager.
			Providers: func() map[gqlcore.ContextKey]interface{} {
				return map[gqlcore.ContextKey]interface{}{
					gqlcore.ContextRdbKey:  RdbManager,
					gqlcore.ContextApiKey:  Api,
					gqlcore.ContextNatsKey: Svc.Nats,
				}
			},
		},
	})
	if err := Svc.Initialize(ctx); err != nil {
		return err
	}
	// Published for the rest of the service, which names these managers directly.
	NatsManager, GraphQLManager = Svc.Nats, Svc.GraphQL
	return nil
}

// Called after microservice has been started.
func afterMicroserviceStarted(ctx context.Context) error {
	// Rdb, then NATS, then the GraphQL server. That order, and the reason the broker has to
	// be up before the HTTP server accepts traffic, now live in core/service.
	if err := Svc.Start(ctx); err != nil {
		return err
	}
	if err := startShareReader(); err != nil {
		return err
	}

	// Start event persistence processor.
	err := EventPersistenceProcessor.Start(ctx)
	if err != nil {
		return err
	}

	for _, p := range AdditionalPersistenceProcessors {
		if err := p.Start(ctx); err != nil {
			return err
		}
	}

	// Start entity-anchor reconciler.
	err = EntityAnchorReconciler.Start(ctx)
	if err != nil {
		return err
	}

	// Start the device-token holder consumer.
	if err := DeviceTokenHolders.Start(ctx); err != nil {
		return err
	}

	// Start the failed-events index consumer.
	if err := FailedEventsIndexer.Start(ctx); err != nil {
		return err
	}

	if EntityDeletionResweep != nil {
		if err := EntityDeletionResweep.Start(ctx); err != nil {
			return err
		}
	}

	// Start the reconciliation sweep, if configured.
	if AnchorSweep != nil {
		if err := AnchorSweep.Start(ctx); err != nil {
			return err
		}
	}

	if replay := failedReplay; replay != nil {
		work, cancel := context.WithCancel(context.Background())
		stopFailedReplay = cancel
		done := make(chan struct{})
		failedReplayDone = done
		go func() {
			defer close(done)
			var probe sync.WaitGroup
			probe.Go(func() { runReplayResolverProbe(work) })
			replay.Run(work)
			probe.Wait()
		}()
	}

	if ParquetWorker != nil {
		if err := ParquetMetrics.Start(ctx); err != nil {
			return err
		}
		if err := ParquetWorker.Start(ctx); err != nil {
			return err
		}
	}
	// Start the backfill worker, if it is on.
	if BackfillWorker != nil {
		if err := BackfillWorker.Start(ctx); err != nil {
			return err
		}
	}

	// Start the rollup tail sweep.
	if RollupTail != nil {
		if err := RollupTail.Start(ctx); err != nil {
			return err
		}
	}

	if RollupHour != nil {
		if err := RollupHour.Start(ctx); err != nil {
			return err
		}
	}

	// Start the usage rollup.
	if UsageRollup != nil {
		if err := UsageRollup.Start(ctx); err != nil {
			return err
		}
	}
	if UsagePublish != nil {
		if err := UsagePublish.Start(ctx); err != nil {
			return err
		}
	}

	work, cancel := context.WithCancel(context.Background())
	stopAverages = cancel
	done := make(chan struct{})
	averagesDone = done
	go func() {
		defer close(done)
		processor.RunAverages(work, NatsManager, Api, averagesHold, missingParents)
	}()
	return nil
}

// Called before microservice has been stopped.
func beforeMicroserviceStopped(ctx context.Context) error {
	if stopAverages != nil {
		stopAverages()
		select {
		case <-averagesDone:
		case <-ctx.Done():
			log.Warn().Msg("Calculated averages reader still stopping")
		}
	}
	if shareReaderServer != nil {
		if err := shareReaderServer.Shutdown(ctx); err != nil {
			return err
		}
	}
	if replayBroker != nil {
		defer replayBroker.Close()
	}
	if stopFailedReplay != nil {
		stopFailedReplay()
		select {
		case <-failedReplayDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if ParquetWorker != nil {
		if err := ParquetMetrics.Stop(ctx); err != nil {
			return err
		}
		if err := ParquetWorker.StopAndJoin(ctx); err != nil {
			return err
		}
	}
	// Stop the backfill worker first: it holds a pooled connection and an advisory lock, and
	// a pass in flight rolls its batch back and stops at the next statement.
	if BackfillWorker != nil {
		if err := BackfillWorker.Stop(ctx); err != nil {
			return err
		}
	}

	if RollupHour != nil {
		if err := RollupHour.Stop(ctx); err != nil {
			return err
		}
	}

	if UsagePublish != nil {
		if err := UsagePublish.Stop(ctx); err != nil {
			return err
		}
	}
	if UsageRollup != nil {
		if err := UsageRollup.Stop(ctx); err != nil {
			return err
		}
	}

	if RollupTail != nil {
		if err := RollupTail.Stop(ctx); err != nil {
			return err
		}
	}

	if EntityDeletionResweep != nil {
		if err := EntityDeletionResweep.Stop(ctx); err != nil {
			return err
		}
	}

	// Stop the reconciliation sweep, if running.
	if AnchorSweep != nil {
		if err := AnchorSweep.Stop(ctx); err != nil {
			return err
		}
	}

	// Stop the failed-events index consumer, which writes the suppressed counts it still holds.
	if err := FailedEventsIndexer.Stop(ctx); err != nil {
		return err
	}

	// Stop entity-anchor reconciler.
	if err := EntityAnchorReconciler.Stop(ctx); err != nil {
		return err
	}

	// Stop the device-token holder consumer.
	if DeviceTokenHolders != nil {
		if err := DeviceTokenHolders.Stop(ctx); err != nil {
			return err
		}
	}

	for _, p := range AdditionalPersistenceProcessors {
		if err := p.Stop(ctx); err != nil {
			return err
		}
	}

	// Stop event persistence processor.
	if err := EventPersistenceProcessor.Stop(ctx); err != nil {
		return err
	}

	// GraphQL, then NATS, then Rdb. The GraphQL plane here holds live broker state, not
	// just database reads: the events subscription reads the tenant's resolved-event stream
	// over this connection for as long as a socket is open, and GraphQLManager's stop is
	// what closes those sockets. Doing that first cancels each subscription's context while
	// its broker subscription is still live, so the feed unwinds from the top and every
	// subscriber is closed by the server it asked.
	//
	// 🔴 THE REVERSE ORDER REPORTS NOTHING AT ALL — IT DOES NOT SURFACE AS A BROKER FAULT,
	// AND THAT IS WHY IT IS WORTH ORDERING RATHER THAN LEAVING TO CHANCE. Draining the
	// connection first removes the subscription, and nats.go's removeSub closes a
	// subscription's delivery channel only for a SyncSubscription; SubscribeLive is built on
	// ChanSubscribe, so the channel is set to nil and never closed. Its forwarding goroutine
	// stays parked on its select, the channel it feeds is never closed, and the resolver's
	// `for msg := range live` simply blocks. Nor does anything else complain: the manager
	// sets its shutting-down flag before Drain, so the connection's ClosedHandler logs an
	// expected shutdown rather than the permanent-failure error. The subscriber is left with
	// neither data nor a close until the GraphQL stop finally drops its socket — a silent
	// stall for the length of the teardown, indistinguishable at the client from an idle feed.
	//
	// core/service stops them in exactly that order, for every service. Pinned next door in
	// graphql_shutdown_order_test.go, which drives this function.
	err := Svc.Stop(ctx)
	// Keep placement available to publishes until the service's managers finish stopping.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return err
}

// Called before microservice has been terminated.
func beforeMicroserviceTerminated(ctx context.Context) error {
	if DeviceTokenHolders != nil {
		if err := DeviceTokenHolders.Terminate(ctx); err != nil {
			return err
		}
	}
	if EntityDeletionResweep != nil {
		if err := EntityDeletionResweep.Terminate(ctx); err != nil {
			return err
		}
	}
	// GraphQL, then NATS, then Rdb — the same order as the stop above.
	//
	// This service used to terminate NATS first. The change is not observable:
	// GraphQLManager.ExecuteTerminate returns nil and carries no callback, so the only
	// thing that moved is a no-op, and NATS still terminates before Rdb — which is the pair
	// that actually closes handles.
	err := Svc.Terminate(ctx)
	// Release the placement watch only after the service's managers terminate.
	if stopStreamSharding != nil {
		stopStreamSharding()
	}
	return err
}
