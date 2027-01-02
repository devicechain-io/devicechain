// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/boardreport"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/deadletter"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/auditstream"
	"github.com/devicechain-io/dc-user-management/config"
	"github.com/devicechain-io/dc-user-management/deadletters"
	"github.com/devicechain-io/dc-user-management/graphql"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"github.com/devicechain-io/dc-user-management/placement"
	"github.com/devicechain-io/dc-user-management/purge"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/devicechain-io/dc-user-management/settings"
	"github.com/devicechain-io/dc-user-management/settingsdefs"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog/log"
)

var (
	Microservice  *core.Microservice
	Configuration *config.UserManagementConfiguration

	RdbManager      *rdb.RdbManager
	NatsManager     *messaging.NatsManager
	GraphQLManager  *gqlcore.GraphQLManager
	IdentityManager *identity.Manager
	AuditReceiver   auditstream.Manager
	auditDelivery   *core.PeriodicTask
	auditPool       *sql.DB
	// ControlActivationSigner signs and checks the claims activation journal, and endorses
	// the owners that enrol. While enforcement is off it has no key, so it signs nothing.
	ControlActivationSigner *identity.ActivationSigner
	// These three are set together, only in a build that enforces.
	ClaimsResume, ClaimsRenewal, ClaimsReview *core.PeriodicTask
	// These two also need the writer census, and are set together only where it is configured.
	OwnerSignerBootstrap, ClaimsPublisherRecovery *core.PeriodicTask
	// OwnerServer is the owner enrolment listener, nil unless the chart turned it on.
	OwnerServer     *claimreadiness.OwnerServer
	SettingsService *settings.Service
	BlobStore       blob.Store

	// PurgeCoordinator reclaims a deleted tenant's data and then releases its token
	// (ADR-077). nil when disabled by a negative interval.
	PurgeCoordinator *purge.Coordinator

	// MfaSweeper prunes idle second-factor source-failure rows.
	MfaSweeper *identity.MfaSourceFailureSweeper

	// PlacementMirror keeps the KV copy of the placement table (core/partition) equal to the
	// database's. The table drives DB routing and configured NATS shard-group stream routing.
	PlacementMirror *core.PeriodicTask

	SigningKeyFollow *core.PeriodicTask

	// DeadLetterStore is the ADR-024 record of work a consumer accepted and gave up on,
	// with the consumer that fills it and the sweep that bounds it.
	DeadLetterStore *deadletters.Store

	// AdminService is the user-management control plane, shared by the admin plane and the
	// tenant plane's delegated administration (see the providers in afterMicroserviceInitialized).
	AdminService *admin.Service
	// DeadLetterMetrics is built ONCE, in the initialize phase, and shared by every
	// consumer the NATS manager's oncreate callback builds.
	DeadLetterMetrics  deadletters.Metrics
	DeadLetterConsumer *deadletters.Consumer
	DeadLetterSweeper  *deadletters.Sweeper

	// TsdbGuest is the purge's connection to the telemetry cluster, which
	// event-management owns and this service only visits. Built alongside the
	// coordinator, so it is nil whenever the coordinator is.
	//
	// It is deliberately NOT a lifecycle component: it has no start or stop phase, and
	// the one it used to have made shutdown fail. See rdb.Guest.Initialize.
	TsdbGuest *rdb.Guest

	// closePurgeLogin closes the purge's own relational login. The login itself is given to the
	// coordinator and kept nowhere else, so no request handler can reach it.
	closePurgeLogin func(context.Context) error
)

func main() {
	provider, err := selectProviderProfile(os.Args, os.LookupEnv)
	if err != nil {
		log.Fatal().Err(err).Msg("Invalid user-management profile")
	}
	if provider != nil {
		if err := runProvider(provider); err != nil {
			log.Fatal().Err(err).Msg("Cannot start provider identity")
		}
		return
	}
	// `user-management break-glass ...` is an operator tool run by hand inside the pod (see
	// break_glass.go). It is decided BEFORE the microservice is built, so it starts no server.
	if handled, code := runSubcommand(os.Args, productionBreakGlassEnv()); handled {
		os.Exit(code)
	}
	Microservice = core.NewMicroservice(lifecycleCallbacks())
	Microservice.Run()
}

// runSubcommand runs the operator subcommand named by args (the process arguments, program name
// first), if there is one. handled is false for a plain start, which is every real deployment.
// It is a function of its own so a test can prove main dispatches `break-glass` and nothing else.
func runSubcommand(args []string, env breakGlassEnv) (handled bool, code int) {
	if len(args) > 1 && args[1] == "break-glass" {
		return true, runBreakGlass(context.Background(), args[2:], env)
	}
	return false, 0
}

// Read the switch once so live decisions and role writes agree before serving.
func configureDelegatedAlarmAck(manager *identity.Manager, service *admin.Service) {
	enabled := os.Getenv(identity.DelegatedAlarmAckEnableEnv) == "true"
	manager.SetDelegatedAlarmAck(enabled)
	service.SetDelegatedAlarmAck(enabled)
}

// lifecycleCallbacks is the service's whole lifecycle wiring, as a function so a test can build
// the Microservice production builds rather than restate which callback runs when.
func lifecycleCallbacks() core.LifecycleCallbacks {
	return core.LifecycleCallbacks{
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
}

// Parses the configuration from raw bytes.
func parseConfiguration() error {
	cfg := &config.UserManagementConfiguration{}
	if err := core.LoadConfiguration(Microservice.MicroserviceConfigurationRaw, cfg); err != nil {
		return err
	}
	Configuration = cfg
	return nil
}

// envIdentityPassword is the environment variable the chart projects the identity Secret into,
// in this service alone (deploy/helm/devicechain/templates/deployment.yaml).
const envIdentityPassword = "DC_NATS_IDENTITY_PASSWORD"

// Called after microservice has been initialized.
func afterMicroserviceInitialized(ctx context.Context) error {
	ownersEnabled, err := mscfg.AlarmOwnersPreviewEnabled(os.Getenv)
	if err != nil {
		return err
	}
	ceilingMode, err := readServiceTokenCeilingMode()
	if err != nil {
		return err
	}
	// Validate the bridge setting before migrations. It cannot change the v2.0 scope rule.
	if err := validateUnscopedClientCredentials(); err != nil {
		return err
	}

	// Parse configuration.
	if err := parseConfiguration(); err != nil {
		return err
	}

	// Create and initialize rdb manager (runs migrations, registers tenant scope).
	RdbManager = rdb.NewRdbManager(Microservice, core.NewNoOpLifecycleCallbacks(), schema.Migrations,
		Microservice.InstanceConfiguration.Persistence.Rdb, Configuration.RdbConfiguration)
	if err := RdbManager.Initialize(ctx); err != nil {
		return err
	}
	if err := auditstream.Prepare(ctx, RdbManager); err != nil {
		return fmt.Errorf("prepare audit stream: %w", err)
	}
	rdb.RegisterStorageGrowth(Microservice, RdbManager.Database)

	// The instance secret store (ADR-059), which holds the private half of the active
	// JWT signing key. It is built HERE, after RdbManager.Initialize, because building
	// it runs the root-key self-test, and that reads the secrets table the migrations
	// above create. It fails startup closed on a missing or wrong root key: a key that
	// cannot open the sealed signing key would leave this service unable to sign a
	// token, and every other service unable to verify one.
	secretStore, err := secrets.NewFromConfig(ctx, Microservice.InstanceConfiguration.Infrastructure.Secrets, RdbManager.Database)
	if err != nil {
		return err
	}
	AuditReceiver = auditstream.Manager{DB: RdbManager.Database, Store: secretStore}
	worker, pool, err := AuditReceiver.OpenWorker()
	if err != nil {
		return err
	}
	if worker != nil {
		auditPool = pool
		auditDelivery = auditTask(Microservice, worker.Pass)
		if err := auditDelivery.Initialize(ctx); err != nil {
			return errors.Join(err, pool.Close())
		}
	}
	// The first activation creates its key, never this start. A key that cannot be used blocks
	// claims activation only, so it is reported and the service starts.
	ControlActivationSigner = identity.NewActivationSigner(RdbManager, secretStore)
	if err := ControlActivationSigner.Check(ctx); err != nil {
		log.Error().Err(err).Msg("The claims activation signing key cannot be used. Claims activation is blocked until it is restored. Nothing else is affected.")
	}

	// The ADR-024 store. It is built HERE, before the admin handler is registered below,
	// because that handler captures it — an earlier arrangement created it afterwards and
	// handed the admin service a nil, which its own tolerate-nil path then rendered as
	// "nothing has failed" on every query while the table filled.
	DeadLetterStore = deadletters.NewStore(RdbManager)

	// The consumer's Prometheus instruments, built ONCE. 🔴 THEY ARE BUILT HERE AND NOT
	// IN THE CALLBACK BELOW, and that is the other half of the note on the callback:
	// what has to go inside it is everything bound to the CONNECTION, and what must stay
	// out is everything registered with a registry — a collector belongs to the PROCESS,
	// and the callback is entered again by any start retried after a failed one, where
	// MustRegister panics on the second registration. Initialize runs once.
	DeadLetterMetrics = deadletters.NewMetrics(Microservice)

	// Create and initialize nats manager (the refresh-token KV store, and the ADR-024
	// dead-letter consumer).
	//
	// 🔴 THE CONSUMER IS BUILT INSIDE THE CALLBACK, NOT MERELY ITS READER, and the
	// distinction is a service-killer. This callback runs in NatsManager's ExecuteSTART,
	// not Initialize — so anything constructed out here during afterMicroserviceInitialized
	// captures a nil reader by value and panics on its first read, taking the identity
	// service down. notification-management builds its processor inside the callback for
	// exactly this reason; this now does the same.
	NatsManager = messaging.NewNatsManager(Microservice, core.NewNoOpLifecycleCallbacks(),
		func(nmgr *messaging.NatsManager) error {
			writer, err := nmgr.NewWriter(streams.AgentActuationKills)
			if err != nil {
				return err
			}
			IdentityManager.SetKillPublisher(identity.NewKillWriter(writer, Microservice.InstanceId))
			reader, err := nmgr.NewReader(streams.DeadLetters)
			if err != nil {
				return err
			}
			DeadLetterConsumer = deadletters.NewConsumer(Microservice, reader, DeadLetterStore,
				core.NewNoOpLifecycleCallbacks(), DeadLetterMetrics)
			DeadLetterConsumer.Hold = storehold.New(Microservice, "dead-letters", storehold.RDBProbe(RdbManager))
			return DeadLetterConsumer.Initialize(context.Background())
		})
	// Built by hand rather than through core/service, so the max-delivery recorder is
	// installed here. This service's one reader is on the dead-letter stream, whose give-ups
	// are never lettered: a letter the store runs out of deliveries on is counted as LOST on
	// this service's dead_letter_lost_total instead. The manager refuses to start without it.
	NatsManager.RecordMaxDeliveries(deadletter.MaxDeliveryRecorder(deadletter.NewProducer(Microservice)))
	// The sign-in buckets live in the broker's identity account, reached with a login only this
	// service holds (a Secret only this Deployment mounts). The manager refuses to start when the
	// instance says the account exists and this is empty.
	NatsManager.UseIdentityLogin(os.Getenv(envIdentityPassword))
	if err := NatsManager.Initialize(ctx); err != nil {
		return err
	}

	// Build the identity manager: load/create the signing key (its private half sealed
	// in the secret store built above), wire the refresh store, and seed the bootstrap
	// admin (ADR-008).
	accessTTL := time.Duration(Configuration.Auth.AccessTokenTtlSeconds) * time.Second
	refreshTTL := time.Duration(Configuration.Auth.RefreshTokenTtlSeconds) * time.Second
	// These two buckets pass their name twice because KeyValueStore takes the
	// LOGICAL name (its entry in the kv inventory, which selects the disk ceiling)
	// and the CONCRETE bucket name separately. They differ for the caches and the
	// lock, which are prefixed per instance and functional area; these two are
	// already instance-global, so the two names coincide.
	refreshBucket, err := NatsManager.KeyValueStore(identity.RefreshBucket, identity.RefreshBucket, refreshTTL)
	if err != nil {
		return err
	}
	// Sign-in records are read from the bucket's stream leader, so a sign-out holds on the
	// next check even on replicated messaging, where a follower may not have applied it yet.
	// Writes, and every other read, are the bucket's own.
	refreshKV, err := NatsManager.KeyValueLeaderReads(identity.RefreshBucket, refreshBucket)
	if err != nil {
		return err
	}
	// The OAuth authorization-code store is created only when OAuth is enabled
	// (ADR-047); nil otherwise, leaving the token endpoint's code path off.
	var codesKV nats.KeyValue
	if Configuration.OAuthEnabled() {
		codesBucket, err := NatsManager.KeyValueStore(identity.AuthCodeBucket, identity.AuthCodeBucket, identity.AuthCodeTTL)
		if err != nil {
			return err
		}
		// Redemption reads from the leader too: it follows the write within milliseconds.
		codesKV, err = NatsManager.KeyValueLeaderReads(identity.AuthCodeBucket, codesBucket)
		if err != nil {
			return err
		}
	}
	// The single sign-on buckets (when the instance has a public issuer URL, the same switch
	// as OAuth: no issuer, no sign-in could ever return). Two buckets of their own, apart from
	// the OAuth codes and from each other, so a flood of unauthenticated beginSso calls fills
	// only the first and neither redeemer can be handed the other's record.
	var ssoStateKV, ssoCodesKV nats.KeyValue
	if Configuration.OAuthEnabled() {
		ssoStateKV, err = NatsManager.KeyValueStore(kv.BucketSsoState, kv.BucketSsoState, identity.SsoStateTTL)
		if err != nil {
			return err
		}
		ssoCodesKV, err = NatsManager.KeyValueStore(kv.BucketSsoCodes, kv.BucketSsoCodes, identity.SsoCodeTTL)
		if err != nil {
			return err
		}
	}
	// The second-factor challenge bucket. NOT gated on the issuer URL: a password sign-in needs
	// no OAuth, and an enrolled person's password sign-in is completed through this bucket, so
	// without it that sign-in fails closed (no token is minted without the factor).
	mfaKV, err := NatsManager.KeyValueStore(kv.BucketMfaChallenges, kv.BucketMfaChallenges, identity.MfaChallengeTTL)
	if err != nil {
		return err
	}
	// Distributed lock (ADR-007, NATS KV) serializing signing-key work and
	// bootstrap seeding across replicas.
	lock, err := NatsManager.NewDistributedLock(5 * time.Second)
	if err != nil {
		return err
	}
	// The credential checker: every password and client-secret compare goes through
	// it. Passwords are under a per-email backoff whose state is shared by every
	// replica through this bucket, and fail closed when it cannot be reached — but
	// fail OPEN, without the backoff, when it is full, since anyone can fill it by
	// spraying addresses (credential's package doc says why). Client secrets are
	// unthrottled (identity.CredentialPolicies says why).
	attemptsKV, err := NatsManager.CredentialAttemptStore()
	if err != nil {
		return err
	}
	// Only now that every bucket is open in the identity account: delete the copies an earlier
	// release left in the shared account. Their tokens were readable by every service login, so
	// they are not carried over; everyone signs in once more. See RetireSharedIdentityBuckets.
	retired, err := NatsManager.RetireSharedIdentityBuckets()
	if err != nil {
		return err
	}
	if len(retired) > 0 {
		log.Warn().Strs("buckets", retired).
			Msg("Deleted the sign-in buckets an earlier release kept in the shared NATS account. Their tokens " +
				"were readable by every service login, so they were not carried over: every refresh token, " +
				"OAuth code and single sign-on record issued before this upgrade is gone, and users sign in once more")
	}
	// A service account's secret is a keyed digest under a key derived from the instance
	// root key (credential.DeriveServiceAccountSecretKey), which this service already holds
	// for its secret store. The checker compares under it, and the admin service digests
	// every secret it mints under the same key.
	rootKey, err := Microservice.InstanceConfiguration.Infrastructure.Secrets.DecodedRootKey()
	if err != nil {
		return err
	}
	serviceAccountKey, err := credential.DeriveServiceAccountSecretKey(rootKey)
	if err != nil {
		return err
	}
	credentials, err := credential.NewChecker(attemptsKV, identity.CredentialPolicies,
		credential.WithServiceAccountSecretKey(serviceAccountKey),
		credential.WithCounter(Microservice.NewCounterVec("credential_checks_total",
			"Password and OAuth client-secret checks by outcome. A throttled attempt writes no "+
				"audit row, so outcome=\"throttled\" is the view of an account held at the backoff "+
				"cap; outcome=\"unavailable\" means the attempt store could not be reached and "+
				"sign-in failed closed; outcome=\"store_full\" means the attempt store was full and "+
				"the attempt was checked WITHOUT its backoff; outcome=\"request_budget\" means one request "+
				"carried more sign-ins than its per-request budget, and the extra ones were not evaluated.",
			[]string{"kind", "outcome"})))
	if err != nil {
		return err
	}
	IdentityManager, err = newIdentityManager(Microservice, RdbManager, lock, secretStore, accessTTL, refreshTTL,
		Configuration.Auth.IssuerUrl, bootstrapConfig(Configuration), credentials,
		Microservice.InstanceConfiguration.Infrastructure)
	if err != nil {
		return err
	}
	// The instance switch for agent actions, off unless the configuration turns it on.
	IdentityManager.SetAgentActuation(Configuration.AgentActuation.Enabled)
	if err := IdentityManager.Initialize(ctx, refreshKV, codesKV); err != nil {
		return explainSeedRefusal(err)
	}
	if ssoStateKV != nil {
		IdentityManager.SetSsoStores(ssoStateKV, ssoCodesKV)
		IdentityManager.SetSsoMetrics(newSsoMetrics(Microservice))
	}
	configureMfa(IdentityManager, mfaKV, newMfaMetrics(Microservice),
		mfaIssuerSource(func() *settings.Service { return SettingsService }, Configuration.Auth.IssuerUrl))

	// Follow peers' signing keys while running. Age-based rotation starts after a
	// 15-minute grace so older replicas can finish a rolling upgrade first.
	keyMaxAge := time.Duration(Configuration.Auth.SigningKeyMaxAgeDays) * 24 * time.Hour
	keyRetention := time.Duration(Configuration.Auth.SigningKeyRetentionDays) * 24 * time.Hour
	SigningKeyFollow = IdentityManager.NewSigningKeyFollowTask(keyMaxAge, keyRetention)
	if err := SigningKeyFollow.Initialize(ctx); err != nil {
		return err
	}

	// Serve the platform signing keys so other services can validate tokens.
	registerKeyHandlers()

	// Serve the service-token mint endpoint (ADR-044 amendment) so a caller can
	// exchange the shared service secret for a short-lived machine token.
	registerServiceTokenHandler(ceilingMode)

	// Serve the share-link issuer check to dashboard-management (Preview).
	registerShareIssuerHandler()

	// Serve the board-report operations (Preview), only when the operator names tenants for them.
	if err := registerBoardReportHandlers(os.Getenv(boardreport.TenantsEnv), IdentityManager); err != nil {
		return err
	}

	// Serve the OAuth 2.1 Authorization-Server Metadata (RFC 8414) when an issuer
	// URL is configured (ADR-047). Absent an issuer the OAuth surface stays off,
	// fail-closed — mirroring the service-token secret gate above.
	registerOAuthHandlersIfEnabled()

	// The single sign-on callback, one path per connection, on the same switch.
	registerSsoHandlersIfEnabled()

	// The instance-scoped settings Service (ADR-042 P2). Shared between the
	// data-plane resolver (which reads the branding.default setting as the cascade's
	// default tier, ADR-038) and its own /settings/graphql handler.
	SettingsService = settings.NewService(settings.NewStore(RdbManager), settingsdefs.Registry())

	// The object/asset store (ADR-058) — the branding-logo consumer. Constructed
	// once; nil when not configured (branding-logo upload/read then 503, Tier-0
	// logos still work). A configured-but-unbuilt backend fails startup closed.
	BlobStore, err = buildBlobStore(ctx)
	if err != nil {
		return err
	}

	// The admin Service, built once and served on BOTH planes: the admin plane's resolvers
	// call its catalogue and directory methods, the tenant plane's call its delegated
	// tenant-administration methods (ADR-081), which take the tenant from the caller's own
	// token. One instance, so the two planes cannot be wired to different stores.
	AdminService = newAdminService(newIAMStore(), Configuration.TenantPurgeSettle(),
		Configuration.TenantPurgeTokenHold(), DeadLetterStore, serviceAccountKey, secretStore, IdentityManager)
	AdminService.SetAgentActuation(Configuration.AgentActuation.Enabled)
	configureDelegatedAlarmAck(IdentityManager, AdminService)

	// Map of providers injected into the graphql http context.
	providers := dataPlaneProviders(AdminService, IdentityManager, SettingsService, BlobStore)

	// user-management validates its own API requests with the local public key
	// and depends on no other service, so the readiness gate opens immediately
	// (ADR-022 decision 3); login/refresh remain reachable without a token (an
	// absent token is allowed through, see the auth handler).
	Microservice.MarkReady(IdentityManager.Validator())

	parsed := gqlcore.MustParseSchema(graphql.SchemaContent, &graphql.SchemaResolver{
		AlarmOwnersPreview: ownersEnabled,
	})
	GraphQLManager = gqlcore.NewGraphQLManager(Microservice, core.NewNoOpLifecycleCallbacks(), parsed,
		providers, Microservice.Readiness)
	if err := GraphQLManager.Initialize(ctx); err != nil {
		return err
	}

	// Instance-scoped admin API (ADR-033), served on the shared http server at
	// /admin/graphql. It validates identity-tier tokens (not tenant access tokens)
	// and runs in the system context; its resolvers gate each operation on a
	// system authority. Registered here, before the GraphQL server starts in
	// afterMicroserviceStarted.
	registerAdminHandler()
	if OwnerSignerBootstrap != nil {
		if err := errors.Join(OwnerSignerBootstrap.Initialize(ctx), ClaimsPublisherRecovery.Initialize(ctx)); err != nil {
			return err
		}
	}
	if ClaimsResume != nil {
		if err := errors.Join(ClaimsResume.Initialize(ctx), ClaimsRenewal.Initialize(ctx), ClaimsReview.Initialize(ctx)); err != nil {
			return err
		}
	}

	// Instance-scoped settings API (ADR-042 P2), served at /settings/graphql on the
	// same identity-token / system-context lane as the admin API. Its store is a
	// sealed package so the seam is pre-cut for a future extraction.
	registerSettingsHandler()

	// Tenant branding-logo object-store endpoints (ADR-058): an authorizing read
	// proxy + a branding:write upload, on the shared http server. Data-plane tier
	// (tenant access tokens), self-scoped to the caller's tenant.
	graphql.RegisterBrandingLogoHandler(Microservice.Mux(), BlobStore, IdentityManager, IdentityManager.Validator(),
		func() *auth.PlanePolicy { return Microservice.Readiness.AudiencePolicy() })

	// The ADR-077 purge coordinator. Deleting a tenant marks its row `purging` and cuts
	// access; this is what then erases its data across every store and removes the row,
	// which is what releases its token for reuse. It follows the sweeper shape
	// notification-management's retention sweep and event-management's anchor sweep
	// already use — a lifecycle component owning a ticker goroutine, joined on stop. See
	// the package doc for why the erasure is organised by STORE rather than by area.
	if interval := Configuration.TenantPurgeInterval(); interval > 0 {
		// The telemetry cluster is a database this service does not own — event-management
		// does — so it is reached through a guest connection rather than a second
		// RdbManager, which would create a user-management schema inside it. It resolves
		// its configuration here and connects on first use, so a telemetry cluster that is
		// down delays a purge instead of blocking every login in the instance (rdb.Guest).
		TsdbGuest = rdb.NewGuest(Microservice, "tsdb",
			Microservice.InstanceConfiguration.Persistence.Tsdb, Configuration.TsdbConfiguration)
		if err := TsdbGuest.Initialize(ctx); err != nil {
			return err
		}

		purgeDatabase, err := purge.OpenLogin(RdbManager, os.Getenv)
		if err != nil {
			return err
		}
		closePurgeLogin = purgeDatabase.ExecuteTerminate

		PurgeCoordinator = purge.NewCoordinator(Microservice, newIAMStore(), purgeDatabase,
			purge.DefaultStores(purgeDatabase, TsdbGuest, NatsManager, Microservice.InstanceId,
				BlobStore, newIAMStore(), Microservice.InstanceConfiguration.Infrastructure.Nats.ShardGroups), interval, Configuration.TenantPurgeSettle(),
			Configuration.TenantPurgeTokenHold(), core.NewNoOpLifecycleCallbacks())
		if err := PurgeCoordinator.Initialize(ctx); err != nil {
			return err
		}
	} else {
		log.Info().Msg("Tenant purge coordinator disabled by configuration; deleted tenants stay purging")
	}

	// The second factor's idle per-source failure rows are pruned on a schedule: they are
	// otherwise removed only when a sign-in succeeds, so an attacked factor that is then left
	// alone would keep them forever.
	MfaSweeper = identity.NewMfaSourceFailureSweeper(Microservice, newIAMStore(), mfaSweepInterval,
		core.NewNoOpLifecycleCallbacks())
	if err := MfaSweeper.Initialize(ctx); err != nil {
		return err
	}

	// The retention sweep. It needs only the store, so unlike the consumer it can be built
	// here. The store itself lives in one of the four services' streams rather than in
	// them, because the read surface is the operator plane: a per-entry failure reason at
	// full fidelity on a tenant-readable surface would hand back the status-class oracle
	// the egress boundary closed.
	if sweep := Configuration.DeadLetterSweepInterval(); sweep > 0 {
		DeadLetterSweeper = deadletters.NewSweeper(Microservice, DeadLetterStore,
			Configuration.DeadLetterRetention(), sweep, core.NewNoOpLifecycleCallbacks())
		if err := DeadLetterSweeper.Initialize(ctx); err != nil {
			return err
		}
	} else {
		log.Info().Msg("Dead-letter retention sweep disabled by configuration; the store grows unbounded")
	}

	if err := initPlacement(ctx); err != nil {
		return err
	}

	return nil
}

// placementMirrorInterval is how often the placement mirror is rewritten. It is a constant, not
// configuration: it only has to be well inside the mirror bucket's lifetime (a day), so an
// unchanged mirror never lapses for sharded stream routing.
const placementMirrorInterval = 5 * time.Minute

// newIAMStore applies the mounted stream-routing limit to placement writers.
func newIAMStore() *iam.Store {
	store := iam.NewStore(RdbManager)
	store.NatsShardGroups = Microservice.InstanceConfiguration.Infrastructure.Nats.ShardGroups
	return store
}

// initPlacement records the instance's placement (the vpartition count P, one shard group, no
// pins) on first start, verifies it on every later one, and mirrors it into the broker.
//
// 🔴 A CHANGED P STOPS THE SERVICE AT START (the periodic pass reports it, loudly, without exiting; see
// placement.IsFatal). P is fixed for the instance's life (core/partition), and a
// database or a mirror that records a different one is a restore gone wrong or a hand edit; carrying on would
// route tenants to a lane that does not match where their data is. Other mirror failures
// are retried by periodic passes while the identity provider stays up. Sharded stream routing
// holds or refuses work while the mirror is unusable.
func initPlacement(ctx context.Context) error {
	store := newIAMStore()
	groups := Microservice.InstanceConfiguration.Infrastructure.Nats.ShardGroups
	if _, err := store.EnsurePlacement(ctx, partition.DefaultP); err != nil {
		switch {
		case errors.Is(err, partition.ErrPChanged):
			return fmt.Errorf("recording the instance placement: %w", err)
		case errors.Is(err, iam.ErrPlacementInvalid):
			// Only a changed P is fatal. A table that does not validate is an operator's repair,
			// and the mirror's passes fail (and alert) until it is fixed. Sharded stream routing
			// needs a usable mirror to resume work.
			log.Error().Err(err).Msg("The stored placement table is not usable; the placement mirror will fail " +
				"until it is repaired. The identity provider starts; sharded stream routing needs a usable mirror.")
		default:
			return fmt.Errorf("recording the instance placement: %w", err)
		}
	}
	// The bucket is opened on first use and retried, never eagerly: a broker that cannot open it
	// must not stop the identity provider. Sharded stream routing needs a usable mirror.
	bucket := placement.NewLazyBucket(func() (partition.Bucket, error) {
		placementKV, err := NatsManager.PartitionPlacementStore()
		if err != nil {
			return nil, err
		}
		return partition.FromKeyValue(placementKV), nil
	})
	if err := placement.Sync(ctx, store, bucket, groups); err != nil {
		if placement.IsFatal(err) {
			return fmt.Errorf("mirroring the instance placement: %w", err)
		}
		log.Warn().Err(err).Msg("Could not mirror the placement table at start; the periodic pass will retry. " +
			"Sharded stream routing holds or refuses work while the mirror is unusable.")
	}
	PlacementMirror = placement.NewMirrorTask(Microservice, store, bucket, groups, placementMirrorInterval,
		core.NewNoOpLifecycleCallbacks())
	return PlacementMirror.Initialize(ctx)
}

// bootstrapConfig is what the identity manager seeds from: the superuser's email and
// OAuth clients from the configuration document, and the superuser's seed password
// from the environment the chart projects it into — never from the document, which
// has no key for it (see config.SuperuserPasswordEnv).
//
// An unset variable yields a blank password, not a default. That is correct for an
// instance whose superuser already exists, and identity.Manager refuses to seed an
// empty identity table with it.
func bootstrapConfig(cfg *config.UserManagementConfiguration) identity.BootstrapConfig {
	return identity.BootstrapConfig{
		SuperuserEmail:    cfg.Auth.SuperuserEmail,
		SuperuserPassword: os.Getenv(config.SuperuserPasswordEnv),
		SeedClients:       seedClientsFromConfig(cfg.Auth.SeedClients),
	}
}

// explainSeedRefusal says what an operator has to do when the superuser could not be
// seeded, naming the variable and where it normally comes from. Any other error passes
// through unchanged.
func explainSeedRefusal(err error) error {
	if !errors.Is(err, identity.ErrNoSuperuserSeedPassword) {
		return err
	}
	return fmt.Errorf("%w: set %s. The chart projects it from key `password` of the Secret "+
		"named by instance.superuserSecret (by default dci-<instance id>-superuser), which "+
		"`dcctl bootstrap` generates; an install made without dcctl must create that Secret "+
		"itself", err, config.SuperuserPasswordEnv)
}

// seedClientsFromConfig maps the typed config seed-client entries onto the
// identity-layer struct the manager provisions at startup (ADR-047), keeping the
// config package free of an identity import.
func seedClientsFromConfig(in []config.SeedOAuthClientConfig) []identity.SeedOAuthClient {
	if len(in) == 0 {
		return nil
	}
	out := make([]identity.SeedOAuthClient, 0, len(in))
	for _, c := range in {
		out = append(out, identity.SeedOAuthClient{
			ClientId:     c.ClientId,
			RedirectURIs: c.RedirectURIs,
			Scopes:       c.Scopes,
			SecretHash:   c.SecretHash,
		})
	}
	return out
}

// buildBlobStore constructs the object/asset store (ADR-058) from the instance
// infrastructure config. The filesystem backend with no directory is treated as
// "not configured": the store is nil (the branding-logo endpoints then return 503
// and Tier-0 inline/URL logos still work), rather than failing an otherwise-healthy
// service that has not mounted a blob volume. A configured backend that is unknown
// or not built in this binary fails closed here (blob.New).
func buildBlobStore(ctx context.Context) (blob.Store, error) {
	cfg := Microservice.InstanceConfiguration.Infrastructure.Blob
	if cfg.Backend == blob.BackendFilesystem && strings.TrimSpace(cfg.Directory) == "" {
		return nil, nil
	}
	return blob.New(ctx, blob.Config{
		Backend:      cfg.Backend,
		Directory:    cfg.Directory,
		Bucket:       cfg.Bucket,
		Region:       cfg.Region,
		Endpoint:     cfg.Endpoint,
		UsePathStyle: cfg.UsePathStyle,
	}, Microservice.InstanceId)
}

// registerAdminHandler parses the admin schema and registers its identity-token
// handler on the default mux (ADR-033). The admin Service shares the instance
// RdbManager via its own iam store wrapper.
func registerAdminHandler() {
	adminProviders := map[gqlcore.ContextKey]interface{}{
		graphql.ContextAdminKey:    AdminService,
		graphql.ContextAdminSsoKey: IdentityManager,
	}
	if auditDelivery != nil {
		adminProviders[graphql.ContextAuditStreamKey] = AuditReceiver
	}
	if Microservice.FunctionalArea != "" {
		infra := Microservice.InstanceConfiguration.Infrastructure
		client := svcclient.NewExplicitToken(auth.ReadinessCaller)
		dm, cd := infra.DeviceManagement.Endpoint(), infra.CommandDelivery.Endpoint()
		inventory := claimreadiness.InClusterInventory(Microservice.InstanceId)
		scan := claimreadiness.NewScanner(client, IdentityManager.IssueReadinessEvidenceToken, inventory, dm, cd)
		if control.Enforced {
			scan = claimreadiness.WithMQTT5Absence(scan, Microservice.InstanceId, newIAMStore().TenantIncarnation, claimreadiness.InClusterMQTT5Absence())
		}
		adminProviders[graphql.ContextClaimsReadinessKey] = claimreadiness.Check(func(ctx context.Context, tenant, revision string) []controljournal.ReadinessBlocker {
			return scan(ctx, tenant, revision).ReadinessBlockers(tenant)
		})
		// The owner transport exists only in a build that enforces. Without it the coordinator is
		// not armed: a tenant that would need an owner is reported as RECOVERY_REQUIRED.
		owner := claimreadiness.NewOwnerClient(Microservice.InstanceId, ControlActivationSigner.Sign, ControlActivationSigner.OwnerKeys)
		owners := claimreadiness.NewOwners(owner, claimreadiness.NewCapabilities(client, IdentityManager.IssueReadinessEvidenceToken, inventory, dm, cd))
		if owners != nil {
			owners.Routes = claimreadiness.WithFirmwareRoute(owners.Routes, client, IdentityManager.IssueReadinessEvidenceToken, dm)
		}
		coordinator := newIAMStore().Coordinator(scan, owners, ControlActivationSigner, uuid.NewString())
		adminProviders[graphql.ContextControlCoordinatorKey] = coordinator
		// A build with no admin Service (the routes tests) has no tenant creation to hand off;
		// ProvisionTenant refuses an unwired initializer before its first commit.
		if control.Enforced && AdminService != nil {
			AdminService.SetTenantCreationInitializer(coordinator.InitializeTenantCreation)
		}
		if control.Enforced {
			adminProviders[graphql.ContextPublisherDecisionsKey] = claimreadiness.NewPublisherDecisions(Microservice.InstanceId, owner)
			ClaimsResume = claimsTask("claims_resume", 5*time.Second, coordinator.Resume)
			ClaimsRenewal = claimsTask("claims_renewal", iam.RenewalPause, func(ctx context.Context) error {
				return coordinator.RenewReleased(ctx, func(ctx context.Context, writers map[string][]claimreadiness.Writer, tenants int) iam.ReleasePass {
					return owner.OpenPass(ctx, writers, tenants)
				})
			})
			ClaimsReview = claimsTask("claims_review", 2*time.Second, coordinator.ReviewReleased)
			if claimreadiness.CensusConfigured() {
				issuers, bootstrapped := claimreadiness.InClusterIssuerInventory(Microservice.InstanceId), false
				OwnerSignerBootstrap = claimsTask("claims_signer_bootstrap", 5*time.Second, func(ctx context.Context) error {
					if bootstrapped {
						return nil
					}
					err := claimreadiness.BootstrapSigner(ctx, issuers, ControlActivationSigner.Mint)
					bootstrapped = err == nil
					return err
				})
				ClaimsPublisherRecovery = claimsTask("claims_publisher_recovery", 5*time.Second, claimreadiness.NewPublisherRecovery(owner).Run)
			}
		}
	}
	Microservice.Mux().Handle("/admin/graphql", graphql.NewAdminHandler(adminProviders, Microservice.Readiness))
}

func auditTask(ms *core.Microservice, pass func(context.Context) error) *core.PeriodicTask {
	const name = "audit_stream_delivery"
	return core.NewPeriodicTask(ms.FunctionalArea, name, time.Second, func(ctx context.Context) error {
		// The single instance feed includes tenantless sign-ins and every tenant's journal entries.
		return pass(core.WithSystemContext(ctx))
	}, core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics(name), core.WithImmediateFirstPass())
}

func claimsTask(name string, every time.Duration, run func(context.Context) error) *core.PeriodicTask {
	return core.NewPeriodicTask(Microservice.FunctionalArea, name, every, run,
		core.NewNoOpLifecycleCallbacks(), Microservice.NewPeriodicTaskMetrics(name), core.WithImmediateFirstPass())
}

// registerSettingsHandler parses the settings schema and registers its
// identity-token handler on the default mux (ADR-042 P2). The settings Service
// wraps the instance RdbManager via its own sealed store (no iam dependency).
func registerSettingsHandler() {
	settingsProviders := map[gqlcore.ContextKey]interface{}{
		graphql.ContextSettingsKey: SettingsService,
	}
	settingsSchema := gqlcore.MustParseSchema(graphql.SettingsSchemaContent, &graphql.SettingsResolver{})
	Microservice.Mux().Handle("/settings/graphql", gqlcore.NewAdminHttpHandler(settingsSchema, settingsProviders, Microservice.Readiness, gqlcore.WithPlane(auth.PlaneSettings)))
}

// registerKeyHandlers serves the instance signing keys on the INTERNAL listener
// so the other services can validate tokens (ADR-008). /auth/jwks is the JWK Set
// of every retained public key — consumers select the right key by the token's
// kid, which lets a signing-key rotation propagate without restarts.
//
// It is deliberately not on the public mux: an external verifier uses /oauth/jwks,
// the public mirror the OAuth metadata advertises.
func registerKeyHandlers() {
	internalAuthMux().Handle(auth.JWKSPath, identity.BoundRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jwks, err := IdentityManager.JWKS(r.Context())
		if err != nil {
			http.Error(w, "failed to build JWKS", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks)
	}), identity.MaxSmallBodyBytes))
}

// registerOAuthHandlers serves the OAuth 2.1 Authorization-Server surface (ADR-047)
// on the shared http server. Called only when an issuer URL is configured, so the
// issuer is a validated absolute origin. Slice A1 registers discovery only (RFC
// 8414 metadata + a public JWKS mirror); the /oauth/authorize and /oauth/token
// endpoints it advertises land in the following slices.
//
// The advertised jwks_uri is /oauth/jwks because /auth/jwks is served only on the
// internal listener (see InternalAuthMux), which an external verifier cannot reach.
//
// 🔴 THE METADATA DOCUMENT IS SERVED AT TWO PATHS, AND THE SECOND IS THE ONE CLIENTS
// USE. A note here used to describe the path-INSERTED location as an unsupported
// nicety for "strict" clients and closed with "inert until an operator sets
// IssuerUrl". Both halves were wrong by the time they were read. It is not strictness:
// RFC 8414 §3.1 specifies insertion, the MCP specification requires clients to try it
// FIRST for a path-carrying issuer, and the reference client aborts the whole walk on
// the first error rather than falling through to the appended form — so the appended
// form routing was no consolation, because nothing reached it. And it was not inert:
// the Helm chart derives mcp's issuerUrl from the ingress automatically, so every
// ingress install that enables mcp is pointed at a path-carrying issuer here.
//
// The insertion is computed from the configured issuer rather than hardcoded, so an
// operator who sets a path-less issuer (a dedicated AS host) gets one registration
// and no duplicate.
// registerOAuthHandlersIfEnabled is the gate itself, as a named function.
//
// 🔴 IT IS SEPARATE FROM registerOAuthHandlers SO A TEST CAN DRIVE THE GATE RATHER THAN
// RESTATE IT. Spelled inline in the initializer, the only way to test "OAuth off
// registers nothing" was for the test to skip the call itself — which asserts against
// the test's own copy of the condition and stays green even if this became
// unconditional. The absence has to be produced by production's own decision.
func registerOAuthHandlersIfEnabled() {
	if !Configuration.OAuthEnabled() {
		return
	}
	registerOAuthHandlers()
}

// registerSsoHandlersIfEnabled serves the single sign-on callback when the instance has a
// public issuer URL, and registers nothing otherwise (fail closed). It is a named function
// for the reason registerOAuthHandlersIfEnabled is: so a test can drive the gate itself.
func registerSsoHandlersIfEnabled() {
	if !Configuration.OAuthEnabled() {
		return
	}
	Microservice.Mux().Handle(identity.SsoCallbackPattern, identity.SsoCallbackHandler(IdentityManager))
}

func registerOAuthHandlers() {
	identity.RegisterMetadataHandlersFor(Microservice.Mux(), Configuration.Auth.IssuerUrl, IdentityManager.SupportedScopes())

	// The token endpoint (ADR-047 slice B): authorization_code (+ PKCE) and
	// refresh_token grants. AuthenticateClient runs first — public clients (PKCE) and
	// confidential clients (client_secret_basic/post) both flow through it. The
	// authorize endpoint that issues codes lands in slice C.
	Microservice.Mux().Handle(identity.TokenPath, identity.TokenHandler(
		IdentityManager.AuthenticateClient,
		IdentityManager.RedeemAuthorizationCode,
		IdentityManager.RefreshOAuth,
		IdentityManager.ClientCredentials,
	))

	// The authorization endpoint (ADR-047 slice C): the server-rendered
	// login → tenant-select → consent flow that issues the codes the token endpoint
	// redeems.
	Microservice.Mux().Handle(identity.AuthorizePath, identity.AuthorizeHandler(IdentityManager))

	// The userinfo endpoint (ADR-047 SSO): a login client (Grafana) that treats the
	// access token as opaque calls it with the token as a Bearer credential to read
	// the subject's identity + the operator-tier `sudo` claim. Validation goes
	// through the access-token validator (signature + type + tenant).
	Microservice.Mux().Handle(identity.UserinfoPath, identity.UserinfoHandler(func(t string) (*auth.Claims, error) {
		return IdentityManager.Validator().Validate(t)
	}, func() *auth.PlanePolicy { return Microservice.Readiness.AudiencePolicy() }))

	// Public JWKS mirror for external OAuth token validators (see OAuthJwksPath).
	// Serves the same retained key set as /auth/jwks.
	registerPublicKeys(Microservice.Mux(), IdentityManager)
}

func registerPublicKeys(mux *http.ServeMux, manager *identity.Manager) {
	mux.Handle(identity.OAuthJwksPath, identity.BoundRequests(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		jwks, err := manager.JWKS(r.Context())
		if errors.Is(err, identity.ErrSigningKeysUnconfirmed) {
			http.Error(w, "signing keys unavailable", http.StatusServiceUnavailable)
			return
		}
		if err != nil {
			http.Error(w, "failed to build JWKS", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(jwks)
	}), identity.MaxSmallBodyBytes))
}

// This setting lives in the user-management deployment environment so older pods
// can continue to decode the shared instance configuration during upgrades.
const envServiceTokenCeilingMode = "DC_SERVICE_TOKEN_CEILING_MODE"

func readServiceTokenCeilingMode() (identity.ServiceTokenCeilingMode, error) {
	value, present := os.LookupEnv(envServiceTokenCeilingMode)
	if !present {
		return identity.ServiceTokenCeilingObserve, nil
	}
	mode := identity.ServiceTokenCeilingMode(value)
	switch mode {
	case identity.ServiceTokenCeilingObserve, identity.ServiceTokenCeilingEnforce:
		return mode, nil
	default:
		return "", fmt.Errorf("%s=%q must be observe or enforce", envServiceTokenCeilingMode, value)
	}
}

// envUnscopedClientCredentials is still rendered for v1.18 user-management pods.
const envUnscopedClientCredentials = "DC_UNSCOPED_CLIENT_CREDENTIALS"

// validateUnscopedClientCredentials preserves startup validation of the bridge setting.
func validateUnscopedClientCredentials() error {
	value, present := os.LookupEnv(envUnscopedClientCredentials)
	if !present {
		return nil
	}
	switch mode := mscfg.TokenAudienceMode(value); mode {
	case mscfg.TokenAudienceObserve:
		log.Warn().Msg("DC_UNSCOPED_CLIENT_CREDENTIALS=observe has no effect in v2.0: client_credentials requests that name a resource without a scope are refused with invalid_scope")
		return nil
	case mscfg.TokenAudienceEnforce:
		return nil
	default:
		return fmt.Errorf("%s=%q must be observe or enforce", envUnscopedClientCredentials, value)
	}
}

// registerServiceTokenHandler serves the service-token mint endpoint (ADR-044
// amendment). A caller presents the shared service secret (compared constant-time
// against this instance's configured copy) and receives a short-lived service
// token carrying its requested authorities, signed by the instance key so every
// service's JWKS validator accepts it. The secret is the bootstrap trust root, so
// an empty configured secret fails closed (minting disabled). The handler body
// lives in identity so its branches are unit-tested.
//
// It registers on the INTERNAL mux only (see InternalAuthMux): the public port does not
// serve the mint, whatever sits in front of it.
func registerServiceTokenHandler(mode identity.ServiceTokenCeilingMode) {
	log.Info().Str("mode", string(mode)).Msg("shared-secret service-token ceiling mode")
	Microservice.NewGaugeVec("service_token_ceiling_mode",
		"Effective startup mode for the shared-secret service-token authority ceiling.", []string{"mode"}).
		WithLabelValues(string(mode)).Set(1)

	internalAuthMux().Handle(auth.ServiceTokenPath, identity.ServiceTokenHandler(
		func() string { return Microservice.InstanceConfiguration.Infrastructure.ServiceAuth.Secret },
		IdentityManager.IssueServiceToken,
		identity.NewServiceCeilingObserver(Microservice.MetricsRegisterer(), Microservice.MetricsSubsystem()),
		mode,
	))
	// The AREA-BOUND mint, beside it on the same internal listener: a bound caller (an area in
	// auth.AreaBoundCallers, or a bound service caller such as the fleet manager) presents its own
	// credential (mounted here per caller, never in the instance document), the subject is the caller
	// that matched, and the ceiling is ENFORCED for tokens minted here. A data-plane instance mounts
	// no credential for a bound service caller, so here it matches nobody. (An area's pod still
	// holds the shared secret until it is given a restricted instance document; see
	// auth.AreaServiceTokenPath.)
	internalAuthMux().Handle(auth.AreaServiceTokenPath, identity.AreaServiceTokenHandler(
		auth.BoundCallerNames(),
		readAreaMintCredential,
		IdentityManager.IssueServiceToken,
		auth.CheckServiceCeiling,
		identity.NewAreaMintMetrics(Microservice.MetricsRegisterer(), Microservice.MetricsSubsystem()),
	))
}

// areaMintCredentialDir is where the area-bound credentials are mounted. A variable only so a
// test can point it at a temporary directory; nothing else assigns it.
var areaMintCredentialDir = auth.AreaMintCredentialDir

// readAreaMintCredential checks mount presence separately from credential availability.
// An optional Secret that has not arrived still has a mount directory; a missing
// credential inside it is unavailable, never evidence of deliberate disable.
func readAreaMintCredential(area string) (string, error) {
	if _, err := os.Stat(filepath.Join(areaMintCredentialDir, area)); os.IsNotExist(err) {
		return "", identity.ErrAreaMintNotMounted
	} else if err != nil {
		return "", err
	}
	b, err := os.ReadFile(auth.AreaMintCredentialFile(areaMintCredentialDir, area))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// Called after microservice has been started.
func afterMicroserviceStarted(ctx context.Context) error {
	if err := RdbManager.Start(ctx); err != nil {
		return err
	}
	// Enrolment returns 503 until the first signing key commits.
	OwnerServer = claimreadiness.StartOwnerEnrolment(ctx, Microservice.InstanceId, ControlActivationSigner, IdentityManager)
	if err := NatsManager.Start(ctx); err != nil {
		return err
	}
	// The GraphQL server starts here, with the other two managers, rather than after the
	// components below — which is where it used to sit, with nothing saying why.
	//
	// Everything the resolvers reach is wired in afterMicroserviceInitialized:
	// IdentityManager, SettingsService, BlobStore and TsdbGuest are all assigned there,
	// and the branding handler is registered on the Mux there too. None of the three
	// components below writes anything a resolver reads, so serving before they run
	// exposes nothing that was not already exposed — and the readiness gate, which this
	// service opens synchronously via MarkReady once its own validator exists, is what
	// actually admits traffic either way.
	//
	// What the move buys is that the three managers now start Rdb → NATS → GraphQL in
	// every service, which makes the stop order every service already shares — GraphQL →
	// NATS → Rdb — exactly its reverse.
	if err := GraphQLManager.Start(ctx); err != nil {
		return err
	}
	// The internal listener (service-token mint + JWKS). Peers' readiness gates fetch the
	// JWKS from it, so it comes up with the public server.
	if err := startInternalAuthListener(); err != nil {
		return err
	}
	if PurgeCoordinator != nil {
		if err := PurgeCoordinator.Start(ctx); err != nil {
			return err
		}
	}
	if DeadLetterConsumer != nil {
		if err := DeadLetterConsumer.Start(ctx); err != nil {
			return err
		}
	}
	if DeadLetterSweeper != nil {
		if err := DeadLetterSweeper.Start(ctx); err != nil {
			return err
		}
	}
	if MfaSweeper != nil {
		if err := MfaSweeper.Start(ctx); err != nil {
			return err
		}
	}
	if SigningKeyFollow != nil {
		if err := SigningKeyFollow.Start(ctx); err != nil {
			return err
		}
	}
	if PlacementMirror != nil {
		if err := PlacementMirror.Start(ctx); err != nil {
			return err
		}
	}
	if OwnerSignerBootstrap != nil {
		if err := errors.Join(OwnerSignerBootstrap.Start(ctx), ClaimsPublisherRecovery.Start(ctx)); err != nil {
			return err
		}
	}
	if auditDelivery != nil {
		if err := auditDelivery.Start(ctx); err != nil {
			return err
		}
	}
	if ClaimsResume != nil {
		if err := errors.Join(ClaimsResume.Start(ctx), ClaimsRenewal.Start(ctx), ClaimsReview.Start(ctx)); err != nil {
			return err
		}
	}
	return nil
}

// Called before microservice has been stopped.
func beforeMicroserviceStopped(ctx context.Context) error {
	if OwnerSignerBootstrap != nil {
		if err := errors.Join(OwnerSignerBootstrap.Stop(ctx), ClaimsPublisherRecovery.Stop(ctx)); err != nil {
			return err
		}
	}
	if auditDelivery != nil {
		if err := auditDelivery.Stop(ctx); err != nil {
			return err
		}
	}
	if ClaimsResume != nil {
		if err := errors.Join(ClaimsResume.Stop(ctx), ClaimsRenewal.Stop(ctx), ClaimsReview.Stop(ctx)); err != nil {
			return err
		}
	}
	if err := GraphQLManager.Stop(ctx); err != nil {
		return err
	}
	if InternalAuthServer != nil {
		if err := InternalAuthServer.Shutdown(ctx); err != nil {
			return err
		}
	}
	if err := OwnerServer.Shutdown(ctx); err != nil {
		return err
	}
	// Before the database it sweeps through and the broker: its pass holds an advisory lock
	// on a pooled connection.
	//
	// 🔑 NOT the reverse of the start order, and the difference is worth naming because the
	// two neighbours below ARE reversed. The coordinator starts before the dead-letter pair
	// and stops before them too. Nothing about it is ordered against them — what it is
	// ordered against is Rdb and Nats, which is what the sentence above says. Reading it as
	// "reverse order" invites someone to restore a symmetry that was never the reason.
	if PurgeCoordinator != nil {
		if err := PurgeCoordinator.Stop(ctx); err != nil {
			return err
		}
	}
	if MfaSweeper != nil {
		if err := MfaSweeper.Stop(ctx); err != nil {
			return err
		}
	}
	if SigningKeyFollow != nil {
		if err := SigningKeyFollow.Stop(ctx); err != nil {
			return err
		}
	}
	if PlacementMirror != nil {
		if err := PlacementMirror.Stop(ctx); err != nil {
			return err
		}
	}
	// Before the broker it reads from and the database it writes to, in the reverse of
	// the start order.
	if DeadLetterSweeper != nil {
		if err := DeadLetterSweeper.Stop(ctx); err != nil {
			return err
		}
	}
	if DeadLetterConsumer != nil {
		if err := DeadLetterConsumer.Stop(ctx); err != nil {
			return err
		}
	}
	if err := NatsManager.Stop(ctx); err != nil {
		return err
	}
	return RdbManager.Stop(ctx)
}

// Called before microservice has been terminated.
func beforeMicroserviceTerminated(ctx context.Context) error {
	if OwnerSignerBootstrap != nil {
		if err := errors.Join(OwnerSignerBootstrap.Terminate(ctx), ClaimsPublisherRecovery.Terminate(ctx)); err != nil {
			return err
		}
	}
	if auditDelivery != nil {
		if err := errors.Join(auditDelivery.Terminate(ctx), auditPool.Close()); err != nil {
			return err
		}
	}
	if ClaimsResume != nil {
		if err := errors.Join(ClaimsResume.Terminate(ctx), ClaimsRenewal.Terminate(ctx), ClaimsReview.Terminate(ctx)); err != nil {
			return err
		}
	}
	if err := GraphQLManager.Terminate(ctx); err != nil {
		return err
	}
	if PurgeCoordinator != nil {
		if err := PurgeCoordinator.Terminate(ctx); err != nil {
			return err
		}
	}
	if MfaSweeper != nil {
		if err := MfaSweeper.Terminate(ctx); err != nil {
			return err
		}
	}
	if SigningKeyFollow != nil {
		if err := SigningKeyFollow.Terminate(ctx); err != nil {
			return err
		}
	}
	if PlacementMirror != nil {
		if err := PlacementMirror.Terminate(ctx); err != nil {
			return err
		}
	}
	if DeadLetterSweeper != nil {
		if err := DeadLetterSweeper.Terminate(ctx); err != nil {
			return err
		}
	}
	if DeadLetterConsumer != nil {
		if err := DeadLetterConsumer.Terminate(ctx); err != nil {
			return err
		}
	}
	// After the coordinator, which is the only user of both.
	if closePurgeLogin != nil {
		if err := closePurgeLogin(ctx); err != nil {
			return err
		}
	}
	if TsdbGuest != nil {
		if err := TsdbGuest.Close(); err != nil {
			return err
		}
	}
	if err := NatsManager.Terminate(ctx); err != nil {
		return err
	}
	return RdbManager.Terminate(ctx)
}
