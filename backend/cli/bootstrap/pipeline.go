// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/fatih/color"

	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/releasemanifest"
)

// DefaultImageRegistry is where published images live.
const DefaultImageRegistry = "ghcr.io/devicechain-io"

// LocalRegistry is the default registry for the developer build-from-source path
// (a registry:3 container reachable from host and the kind network as
// localhost:5000). Mirrors deploy/local.
const LocalRegistry = "localhost:5000"

// DefaultIngressHost is the host the instance ingress is exposed on. It matches
// the chart's ingress.host default; the pipeline sets it explicitly so the
// access report can print a real URL instead of a placeholder. (--host overrides
// it through State.IngressHost; a non-local provider may set a default of its own.)
const DefaultIngressHost = "devicechain.local"

// DefaultImageVersion is the published image tag deployed by default, injected
// via ldflags by GORELEASER — and only by goreleaser, from the git tag it is
// building. "dev" is the fallback for every other build.
//
// 🔑 The fallback is the normal case for anything built locally, and that is
// deliberate. This must name a tag that RESOLVES IN A REGISTRY, and a working
// tree corresponds to no such tag: publishing is what a release does. So a
// locally built dcctl has no default, refuses the published path outright, and
// says to pass --version <tag> or --build. The makefile used to stamp the
// repo-root VERSION file here, which reads 0.0.1 and named an image that has
// never been pushed — an ImagePullBackOff on every workload, minutes into a
// bootstrap that looked healthy, from a value shaped exactly like a real release
// so IsUnpublishedImageVersion could not catch it.
//
// This is also why it is not simply cmd.Version. A local build's cmd.Version
// carries a build stamp ("0.0.1-dev.20260716T155833Z") so two binaries months
// apart can be told apart; that value names no image either. The two differ by
// design and `dcctl version` prints both, so the pairing stays visible rather
// than implied by their being equal.
var DefaultImageVersion = "dev"

// IsUnpublishedImageVersion reports whether tag names an image that the
// published registry cannot have: the unstamped "dev" fallback, or a dev build
// stamp that only ever named a locally-built image.
//
// This guards the seam between two values that must not be conflated — see
// DefaultImageVersion. It is enforced at the point of consumption because the
// mistake it catches is made in the build tooling (the Makefile ldflags), which
// no Go test executes.
func IsUnpublishedImageVersion(tag string) bool {
	return tag == "dev" || strings.Contains(tag, "-dev.")
}

// bareSemver matches a release number written without the "v" the published image
// tags carry (0.23.0, 0.24.0-rc.1).
var bareSemver = regexp.MustCompile(`^[0-9]+[.][0-9]+[.][0-9]+(-[0-9A-Za-z.-]+)?$`)

// State threads data between pipeline steps. Values is populated as the
// pipeline runs (generated broker credentials, endpoints, etc.). The superuser's
// password is deliberately not among them — see printSuperuserReport.
type State struct {
	Instance    string
	KubeContext string

	// OperationUID is the request this run executes for a runner, or "". See
	// AnnotationLastOperation.
	OperationUID string

	// What install's first Instance storage preflight judged: whether a missing CRD was a
	// first install, and the UID of the CRD it read ("" when there was none). The recheck
	// before the apply is held to both.
	instanceStorageNewInstall bool
	instanceStorageCRDUID     string
	// The CRD the recheck just before the apply judged: the operator apply is pinned to it.
	instanceStorageCRDPin *instanceCRDPin

	RecoveryHold     bool
	recoveryPassword string
	recoveryHash     string
	observerPassword string
	observerHash     string

	// ClusterUID identifies the CLUSTER this instance is being built on — the
	// kube-system namespace's UID, which survives a rebuild under the same context
	// name and is therefore what the shared prerequisite state is filed under.
	//
	// 🔴 EMPTY MEANS "NOT ESTABLISHED", AND THE PREREQUISITE APPLY REFUSES IT rather
	// than falling back to the context name. A cluster deleted and recreated wears
	// the same context name, so state keyed on that name would be inherited by a
	// cluster holding none of those resources — and the apply would plan updates to
	// things that do not exist. The command layer fails before it gets here; this
	// field being empty in a pipeline built by hand (a test, a future caller) must
	// fail too rather than quietly pick a key.
	ClusterUID string
	Profile    string
	DryRun     bool
	AssumeYes  bool
	// Image source. By default the pipeline pulls published images
	// (ImageRegistry/<area>:ImageVersion); BuildImages flips to the developer
	// path of building from source into a local registry.
	ImageRegistry    string
	ImageVersion     string
	BuildImages      bool
	releaseImagePins map[string]releasemanifest.Artifact
	// The writer census's release catalogue (claimReadinessCatalogue), set with
	// releaseImagePins and empty exactly when they are.
	releaseCatalogue    string
	livePublisherCensus bool
	livePublisherOwners bool
	// The Helm release's last deployed revision, read beside the latest one so a failed
	// revision cannot hide the digest pins still running (see carriedPinSource).
	deployedReleaseValues map[string]interface{}
	// Digest pins of exactly this run's release, carried from the Helm release when this
	// dcctl has none of its own for it: a same-release repair keeps them.
	carriedImagePins map[string]interface{}
	// The running broker's digest, carried on that same repair (see precheckBrokerPin).
	carriedBrokerDigest string
	// IngressHost is the host the instance ingress is exposed on; NoTLS serves
	// plain HTTP instead of a self-signed cert. See Options for the UX rationale.
	IngressHost string
	NoTLS       bool
	// IngressControllerOverride is --ingress-controller as given ("" decides from the cluster)
	// and DropLegacyIngress is `dcctl upgrade --drop-legacy-ingress`. IngressController is what
	// the run settled (settleFrontEnd) and helmValues renders: the Gateway, the only front end.
	// An empty IngressController renders the Gateway too.
	IngressControllerOverride string
	DropLegacyIngress         bool
	// LegacyRoutesChecked is set once the checked drop has passed its preconditions: the one
	// reason a render may carry ingress.removeLegacyRoutes.
	LegacyRoutesChecked bool
	// GatewayNodePortOnly: see frontEndChoice.NodePortOnly.
	GatewayNodePortOnly bool
	IngressController   string
	// GatewayTLSSecret is the certificate Secret the Gateway names (ingress.gateway.tlsSecretName):
	// empty for the chart's own. It is the existing Gateway's, kept for good, or the new name while
	// an instance moves off its Ingress objects. See gatewaySecretFor.
	GatewayTLSSecret string
	// IngressControllerRecorded is the front-end choice the instance's declaration records
	// (AnnotationIngressController), and IngressControllerChange says this run's flag changes it.
	IngressControllerRecorded string
	IngressControllerChange   bool
	// RemoveLegacyIngress is `dcctl install --remove-legacy-ingress`, and ClusterFrontEndVars
	// the cluster root's controller settings the install planned from what the cluster runs
	// (planClusterFrontEnd). Only install sets them; infraVars emits them when present.
	RemoveLegacyIngress bool
	ClusterFrontEndVars []string
	// AWSNLB is `dcctl install --aws-nlb`; see awsNLBPlan.
	AWSNLB string
	// MQTTGateway is `dcctl install --mqtt-gateway`; see mqttGatewayPlan.
	MQTTGateway *bool
	// NoMonitoring records that the cluster was installed WITHOUT the observability
	// stack. It is `dcctl install`'s flag, applied to the cluster root there; a
	// bootstrap has no flag for it and reads it back from the install record
	// (FollowInstall), an upgrade from the declaration (applyDeclaration), and both
	// use it only to shape what the instance renders — no ServiceMonitors or rules
	// against CRDs that are not there.
	NoMonitoring bool
	// UnscrapedControlPlane is the control-plane components (kube-prometheus-stack values keys)
	// the monitoring stack does not scrape, because install found no pod for them in kube-system.
	// Set only by install (settleControlPlaneScrapes), read by infraVars for the cluster root.
	// An observation of the cluster, re-read on every install and not a setting a re-install must
	// agree with: a component that appears later is scraped only after the next install.
	//
	// 🔴 nil MEANS SCRAPE EVERYTHING, and that is why the field lists what is OFF rather than what
	// is on: every path that never runs the detection (bootstrap, upgrade, a State built by hand, a
	// detection error) lands on the noisy side, never the silent one.
	UnscrapedControlPlane []string
	// BackupStandardDisk is install's reading that the cluster provisions GKE persistent disks,
	// so the backup store's new volume gets a dedicated pd-standard class
	// (settleBackupStandardDisk). Set only by install; false everywhere else, which is the
	// cluster root's own default.
	BackupStandardDisk bool
	// AlertRouting is the alert-routing flags of `dcctl install` or `dcctl upgrade`. The zero
	// value asks for nothing, which keeps whatever routing the cluster already has.
	AlertRouting AlertRoutingRequest
	// NoCNPG records that the cluster was installed WITHOUT the CloudNativePG
	// operator and its backup plugin (ADR-020 A2). Set and read back the same way
	// as NoMonitoring; on the instance side it goes into the declaration and decides
	// whether the event store archives at all (databaseBackupsEnabled).
	NoCNPG bool
	// AllowLegacyDbRemoval passes the cutover-guard escape hatch through to
	// OpenTofu (ADR-020 A2.3/A2.4).
	//
	// 🔴 It exists because without it the hatch is UNREACHABLE through the
	// supported path. dcctl re-extracts the OpenTofu root into the instance's
	// working directory on every run and passes a fixed set of -var flags, so an
	// operator told by the guard to "set allow_legacy_tsdb_removal = true" had
	// nowhere to set it. On a local cluster the other branch works (destroy and
	// rebuild); on a real one there was no route past the guard at all.
	AllowLegacyDbRemoval bool
	// Compact applies the small-footprint preset (compactSizing). The cluster's
	// setting, read back from the install record like NoMonitoring.
	Compact bool
	// Size is the non-compact size preset ("perf-12k"), or "" for base. A compact cluster's size is
	// Compact, so this stays empty there. The instance's own setting: recorded on the declaration
	// (spec.size) and re-applied by every upgrade. See size.go.
	Size string
	// SizeGiven says this run named a size (--size, base included), as opposed to following the
	// declaration's. Set by CheckSizeAgainstCluster.
	SizeGiven bool
	// Sharding is the instance's sharding level ("scale"), or "" for off. The instance's own setting,
	// like Size. See shardlevel.go.
	Sharding string
	// ShardingGiven says this run named a level (--sharding, off included), as opposed to following
	// the declaration's. Set by CheckShardingAgainstCluster.
	ShardingGiven bool
	// HA applies the ADR-020 messaging topology (haTopology). The cluster's setting,
	// read back from the install record like NoMonitoring.
	HA bool
	// EnableAreas is the raw extra areas requested via --enable-area (the delta over
	// the profile), kept for an honest access-report label. EnabledAreas is the
	// resolved+validated explicit set (profile ∪ extras), or nil when no extra area
	// was requested; when set, helmValues emits it as enabledFunctionalAreas IN PLACE
	// OF profile (the chart treats the two as mutually exclusive). See
	// ResolveEnabledAreas.
	EnableAreas  []string
	EnabledAreas []string
	// AreaChange is set only by `dcctl enable-area`: the areas it was asked to add,
	// which of them are new to the instance, and whether there is anything to do. Nil
	// on every other run. See applyAreaChange.
	AreaChange *AreaChange
	// Lwm2mIdentities are the provisioned LwM2M DTLS-PSK credentials (--lwm2m-identities):
	// helmValues renders them into lwm2m-ingest's config; the keys go into a Secret dcctl writes
	// (syncLwm2mIdentitiesSecret). Setting this implies lwm2m-ingest ∈ EnabledAreas. Empty when
	// the flag is unused, which on an upgrade means "keep what the release holds".
	Lwm2mIdentities []Lwm2mIdentity
	// Lwm2mIdentitiesGiven says this run decides the identities: it was given a file, or told to
	// withdraw them. Separate from len(Lwm2mIdentities) because "no identities" is an answer too,
	// and a run that gives it must neither carry the release's identities back nor keep the Secret.
	Lwm2mIdentitiesGiven bool
	// SparkplugSources are the Sparkplug broker connections (--sparkplug-source): helmValues
	// renders them into the sparkplug-ingest area's configuration and a chart-owned Secret for
	// the broker passwords. Setting this implies sparkplug-ingest is an enabled area. Empty when
	// the flag is unused, which on an upgrade means "keep what the release holds".
	SparkplugSources []SparkplugSource
	// SparkplugSourcesGiven says this run decides the sources: it was given a file, or told to
	// withdraw them. It is separate from len(SparkplugSources) because "no sources" is an answer
	// too, and a run that gives it must neither carry the release's sources back nor keep the old
	// password Secret.
	SparkplugSourcesGiven bool
	// MqttFailClosed is the settled fail-closed MQTT choice: nil when the operator never
	// made one (the chart's default applies and nothing is written), otherwise their explicit
	// on or off. A bootstrap takes it from the flag; a run over a declared instance reads it
	// back from the declaration, which is what keeps it through an upgrade. See mqttfailclosed.go.
	MqttFailClosed *bool
	// MqttFailClosedChange says this upgrade was given --mqtt-fail-closed with a value the
	// declaration does not hold, so recordUpgradedVersion must write it.
	MqttFailClosedChange bool
	// MqttDeviceUplinks is the settled choice, carried forward from the declaration.
	MqttDeviceUplinks *bool
	// MqttDeviceUplinksGiven says this run was given --mqtt-device-uplinks.
	MqttDeviceUplinksGiven bool
	// MqttDeviceUplinksChange records a flag choice different from the declaration.
	MqttDeviceUplinksChange bool
	MQTTWebSocket           *bool
	MQTTWebSocketChange     bool
	// MQTTExposure and MQTTHost are the settled exposure of the MQTT broker to devices outside the
	// cluster (none, gateway or loadbalancer, and the DNS name they dial): the flags, else the
	// declaration's, see mqttexposure.go. MQTTExposureChange says an upgrade must record them, and
	// the Given pair is what this run's flags said (empty: keep what is recorded).
	MQTTExposure       string
	MQTTHost           string
	MQTTExposureChange bool
	MQTTExposureGiven  string
	MQTTHostGiven      string
	// DevAllowEgress is the settled local-development egress allowance (canonical CIDRs), rendered
	// as infrastructure.egress.devAllowedDestinations; DevAllowEgressGiven is this run's flag
	// (nil: keep what is recorded, empty: clear), DevAllowEgressRecorded what the declaration
	// holds now, and DevAllowEgressChange says the run must record the difference. See devegress.go.
	DevAllowEgress         []string
	DevAllowEgressGiven    []string
	DevAllowEgressRecorded []string
	DevAllowEgressChange   bool
	// FailedReplayActivation is the settled failed-event replay number (0: off), rendered as an
	// environment variable of the two areas that must agree; FailedReplayChange says the
	// declaration must record it. See failedreplay.go.
	FailedReplayActivation int64
	FailedReplayChange     bool
	// BrokerMaxConnections is the settled cap on broker connections (0: the server's own limit),
	// BrokerMaxConnectionsGiven this run's flag, and BrokerMaxConnectionsChange says an upgrade
	// must record it.
	BrokerMaxConnections       int
	BrokerMaxConnectionsGiven  *int
	BrokerMaxConnectionsChange bool
	// EventStoreMaxWALMiB and EventStoreCheckpointTimeout are this run's flags for the event store's
	// WAL allowance and checkpoint cadence (nil: not given). See eventstorewal.go.
	EventStoreMaxWALMiB         *int
	EventStoreCheckpointTimeout *string
	// TrustedProxiesOverride is --trusted-proxies as given: nil when not given, ["auto"] to drop
	// an explicit list, otherwise the operator's CIDRs. TrustedProxies and TrustedProxiesExplicit
	// are what the run settled and renders (infrastructure.http.trustedProxies), and
	// TrustedProxiesChange says an upgrade must record them. See trustedproxies.go.
	TrustedProxiesOverride []string
	TrustedProxies         []string
	TrustedProxiesExplicit bool
	TrustedProxiesChange   bool
	// FromImageVersion is the image version the instance runs BEFORE an upgrade moves it, and
	// EnvelopesResolvedOn is whether its deployed configuration has resolved event envelopes
	// switched on. Both are read for the downgrade precheck (envelopedowngrade.go).
	FromImageVersion    string
	EnvelopesResolvedOn bool

	// v1.18 bridge admission for the planned pause.
	checkPauseWriterIsolation bool // Device-management is enabled on the admitted bridge.
	pause                     *upgradePause
	pauseTarget               pauseTarget
	majorPause                bool
	// openFleetOTA is set by an upgrade that crosses the v2 pause after it submitted the release with
	// OTA admission prepared; it opens admission once the pause has recorded done.
	openFleetOTA func(context.Context) error
	// EnvelopeSwitches names the envelope switches that are on (resolved, inbound).
	EnvelopeSwitches []string
	// EnvelopesEnabledAt and EnvelopesOffMarks are the Instance's envelope annotations.
	EnvelopesEnabledAt string
	EnvelopesOffMarks  string
	// ValuesOverlay is the operator's tuning overlay in effect for this run (--values, or the
	// one the declaration already records), merged over what dcctl computes. See
	// valuesoverlay.go. Nil means none.
	ValuesOverlay map[string]interface{}
	// ShardGroups is the optional routing block read from the Instance declaration.
	ShardGroups *dcv1beta1.ShardGroupsSpec
	// ValuesOverlayIntent says this run explicitly replaces or resets the overlay,
	// so historical token-audience enforcement values are not carried.
	ValuesOverlayIntent bool
	// ValuesOverlayRecorded is the overlay the declaration holds NOW, so a run can say what
	// it changes and write only when it changes something.
	ValuesOverlayRecorded map[string]interface{}
	// ValuesOverlayUnreadable says the declaration's record could not be read and this run
	// replaces it (--values or --reset-values), so it is rewritten whatever the diff says.
	ValuesOverlayUnreadable bool
	// ObjectStore is the settled object store (--object-store): nil for none. A bootstrap
	// resolves it from the flags and the provider's default; an upgrade reads it back from
	// the declaration, which is how it survives a re-run. See objectstore.go.
	ObjectStore *dcv1beta1.ObjectStoreSpec
	// ObjectStoreExplicit says an --object-store* flag was given on this run. A run that gave
	// none and finds an instance already declared KEEPS that instance's store rather than
	// resolving the flags' defaults over it: see stepDeclareInstance.
	ObjectStoreExplicit bool
	// Escrow is the settled root-key plan (ADR-059 / ADR-028): where the key comes
	// from and where its second copy goes. Resolved in the command layer, BEFORE any
	// cluster exists, so a missing passphrase or an unopenable restore artifact
	// fails in the first second rather than behind ten minutes of spin-up. The zero
	// value writes nothing, which is what every test and every internal pipeline
	// construction wants.
	Escrow EscrowPlan
	// EscrowOutcome is what this run settled about the artifact at Escrow.Path: "written"
	// (written and opened back), "verified" (already there, and opened with this run's
	// passphrase to the key being deployed), "present, not opened ..." (already there and
	// naming the key, with no passphrase to open it), or "" when it settled none.
	EscrowOutcome string
	// Restore is the settled database-restore intent (ADR-028 / ADR-020 A2.5):
	// which archive each store recovers FROM, and how far it replays. Resolved in
	// the command layer for the same reason as Escrow — every way it can be wrong is
	// knowable from argv, and an incident is the wrong time to learn it. The zero
	// value is an ordinary install.
	Restore RestorePlan
	// DcctlVersion is the build that is running, recorded on the declaration as
	// provenance. Set in the command layer from cmd.Version; empty in tests and in
	// internal pipeline constructions, which record nothing rather than guessing.
	DcctlVersion string
	// Binding is the cluster this run resolved to, and Provider is what resolved
	// it. Both are settled by EnsureCluster in the command layer, and both are
	// recorded on the declaration — so the pipeline carries them rather than
	// re-deriving them, which is the derivation that was wrong for every instance
	// bootstrapped with --kube-context.
	Binding  ClusterBinding
	Provider string
	// InstanceUID is the declaration's own UID, read back from the cluster by the
	// declare step.
	//
	// 🔴 IT IS WHAT TELLS THIS INSTANCE FROM THE ONE THAT HAD ITS NAME BEFORE.
	// Every Secret dcctl mints is stamped with it, and names are reused: an instance
	// destroyed and rebuilt under the same name gets a new declaration and a new
	// UID, so a Secret left behind by a destroy that died halfway is recognisable as
	// a dead generation rather than adopted as this run's own. Empty in tests and in
	// pipelines assembled by anything but the bootstrap command, where writing a
	// minted Secret is refused rather than done without an owner.
	InstanceUID string
	// upgradeInputs are the declared image and area inputs used to build the upgrade plan.
	upgradeInputs *upgradeDeclarationInputs
	// Credentials are the values this run settled — minted where the instance is
	// new, read back where it is already running on one. Settled by the render step
	// and written by the infrastructure step, which is the only ordering in which
	// CloudNativePG builds the database role from the same value the services get.
	Credentials *credentialSet
	// SuperuserSeed says what this run knows about the superuser's seed password in
	// Credentials — whether this run generated it, found it, or found none — which is
	// what decides what the report may claim about it. See superuserSeedState.
	SuperuserSeed superuserSeedState
	// OverLiveInstance says stepRefuseRebuild found this instance already running —
	// its configuration document exists and its declaration does not record a first
	// bootstrap that never finished — and let the run through on one of its
	// carve-outs (a restore, or --allow-legacy-db-removal). Such a run is not building
	// the instance's identities, so it must not generate the superuser's seed password
	// either: see resolveCredentials.
	OverLiveInstance bool
	// UnfinishedBootstrap says the declaration this run read back records that the
	// instance's first bootstrap has not ended successfully (bootstrapUnfinished).
	// Settled by the declare step for a bootstrap and by hydrateUpgradeState for an
	// upgrade, from the declaration itself.
	//
	// 🔴 IT IS WHAT MAKES THE TERMINAL STAMP CORRECTNESS-BEARING. A run that ends well
	// over such an instance has made it live, and only its Ready write removes the
	// record; if that write cannot happen, the record stands over a running instance
	// and a later bootstrap is let through over it — so recordRunEnded reports that as
	// a failure rather than the courtesy warning every other phase write gets.
	UnfinishedBootstrap bool
	// DeclarationWritten is set by stepDeclareInstance immediately before it writes
	// the declaration, so even a write that fails part-way has an outcome to record.
	DeclarationWritten bool
	// Evolving says this State describes an instance that already exists and is
	// being moved, rather than one being built.
	//
	// 🔴 IT IS NOT A DRY-RUN-SHAPED CONVENIENCE FLAG. It selects between the two
	// answers to one question — what happens to a value this run has no opinion
	// about — and the two verbs need OPPOSITE answers. A bootstrap composes the
	// whole instance from its arguments, so a value it did not produce is a value
	// the operator removed: `--lwm2m-identities` left off a re-run is DOCUMENTED to
	// withdraw the provisioned credentials. An upgrade composes a version change, so
	// the same silence means "I was not asked about that", and withdrawing on it
	// would delete every device's PSK on an ordinary version bump.
	//
	// So this is read only where that question is actually asked — see
	// carryForwardFromRelease and carryReleaseValues — and never as a general
	// "am I an upgrade?" switch. Somewhere that wants to branch on the verb for any
	// other reason wants a different field, or more likely a different function.
	Evolving bool
	// BackupDestination is an off-site archive the operator already owns, read from
	// --backup-credentials-file. Nil means the in-cluster object store.
	BackupDestination *BackupDestination
	// BackupSnapshotClass is the VolumeSnapshotClass `dcctl install
	// --backup-snapshot-class` asked for. Empty keeps object-store base backups. Read it
	// through backupSnapshotClass, never directly: a bootstrap follows the install
	// record, and backups that are off take no snapshots whatever this says.
	BackupSnapshotClass string
	// DatabasePlacement is where `dcctl install --database-node-selector` /
	// `--database-toleration` put the databases. Read it through databasePlacement,
	// never directly: a bootstrap follows the install record.
	DatabasePlacement DatabasePlacement
	// Install is the cluster's install record, which a bootstrap FOLLOWS: the cluster's
	// shape (HA, sizing, monitoring, backups) and what the cluster apply built. Nil for
	// the install itself, which writes it. An upgrade reads it too: the archive
	// contract its apply of the instance root passes comes from here, as a bootstrap's
	// does.
	Install *InstallRecord
	// SkipInfrastructure is `dcctl upgrade --skip-infrastructure`: the instance's
	// OpenTofu root is not opened, planned or applied, and the run ends saying so.
	SkipInfrastructure bool
	// InfraApplied is set once an upgrade has applied the instance root and read its
	// outputs, so the Helm step takes what that apply REPORTED rather than what the
	// previous release recorded. See carryForwardFromRelease.
	InfraApplied bool
	// LiveVolumes are the sizes an existing instance's volumes already have. An upgrade
	// reads them before its apply, so a release that changes a default size never asks
	// to resize a volume that exists. Empty on a bootstrap. See volumeSize.
	LiveVolumes liveVolumes
	// LiveMaxFileStore is the file-store ceiling the instance's broker was last applied with, read
	// from the instance root's state; empty when unread. It is what a hand-set
	// nats_jetstream_max_file_store arrives as. See jetstreamreservation.go.
	LiveMaxFileStore string
	// OrphanedClaims are the broker's JetStream claims when its StatefulSet is gone (deleted with
	// --cascade=orphan to grow the volume), and OrphanExtraClaims the ones left out of that count
	// because the instance no longer runs their server. Empty on an ordinary broker.
	OrphanedClaims    []OrphanedClaim
	OrphanExtraClaims []string
	// InfraNotes are what an upgrade's settle found worth saying with the plan — a broker
	// roll an earlier run left unfinished, which this apply replaces. Empty on a bootstrap.
	InfraNotes []string
	// XKeyServicesReady is set by an upgrade once the services have rolled onto a build that
	// can open the broker's encrypted callout requests, which is the point at which the broker
	// may be told to send them. See withholdXKeyFromBroker.
	XKeyServicesReady bool
	// CarriedRestoreVars re-pass the recovery source of an event store that was
	// restored, read from the instance root's own state by an upgrade, so its Cluster's
	// spec.bootstrap is not re-rendered as an empty initdb. Nil on a bootstrap.
	CarriedRestoreVars []string
	// InstanceArchive is the cluster's archive credential as a bootstrap read it back,
	// for the instance's own copy. Nil when the cluster archives nothing.
	InstanceArchive *ownedSecret
	// MaxConnections is the relational store's connection budget an install asks for.
	// Zero keeps what the cluster was installed with.
	MaxConnections int
	// RelationalStoreMaxWALMiB is the optional install choice, restored before apply.
	RelationalStoreMaxWALMiB *int
	// NATSTLS is the broker's authority and the leaf it signs, minted here rather
	// than during the apply so the private half never reaches the infrastructure
	// state. Only the public CA is passed to OpenTofu.
	NATSTLS *natsTLSMaterial
	// OperatorNamespace is where the operator overlay puts itself, read from the
	// rendered manifests rather than assumed. The cluster lock lives here too, so
	// this is set before the claim step runs.
	OperatorNamespace string
	// Claim is the lock this run holds on the cluster, taken by the claim step and
	// released by the command layer. Nil on a dry run and in tests, which take no
	// lock because they write nothing.
	Claim  *Claim
	Values map[string]string

	// Fresh mints may still be waiting for writer staging. Exclude those
	// from pre-release recovery until active logins are reached. Pending restarts
	// are determined by Secret and Deployment generations across runs.
	mintedAreaLogins map[string]bool
}

// Step is a single named unit of bootstrap work.
type Step struct {
	ID   installflow.StepID
	Name string
	Run  func(ctx context.Context, st *State) error
}

// Pipeline is an ordered list of steps executed sequentially.
type Pipeline struct {
	Steps []Step
}

// Run executes each step in order, printing a numbered banner per step, and
// returns on the first error wrapping it with the failing step's name.
//
// Inside a bootstrap engine run each step is also a stage of the run's event stream
// (bootstrapStageOf), entered before the fence below so a fence that stops the run is
// reported against the step it stopped; the banner and everything the step prints go
// to the run's console.
func (p Pipeline) Run(ctx context.Context, st *State) error {
	total := len(p.Steps)
	run, c := runFrom(ctx), out(ctx)
	for i, step := range p.Steps {
		if step.ID == installflow.StepBootstrapHelm {
			if err := checkRestoreFences(ctx, st); err != nil {
				return err
			}
		}
		if err := run.enterPipelineStep(step.Name); err != nil {
			return err
		}
		// 🔴 THE FENCE LIVES IN THE LOOP, NOT IN THE STEPS, and that placement is
		// the point. Once the claim is held, every step boundary is checked by
		// construction — including the boundary before a step somebody adds later,
		// who would otherwise have to know to write the check. A guard that each
		// new call site must remember is a guard with a hole in it the first time
		// somebody forgets.
		//
		// 🔴 WHAT THIS DOES NOT DO, STATED IN FULL BECAUSE THE HONEST NUMBER IS
		// UNCOMFORTABLE: it cannot stop a step already running. A reclaim that
		// lands one second into "Apply infrastructure" is not acted on until that
		// step returns, and that step is a single tofu apply whose helm_release
		// resources carry timeouts of 600–900 seconds EACH, run sequentially,
		// followed by a second apply. The exposure is therefore the remainder of
		// the current step — tens of minutes in the worst case — and NOT the
		// renewal interval. An earlier draft of this design claimed a ten-second
		// bound; it was reading the detection latency and calling it the window.
		//
		// Closing it means cancelling the run's context mid-step. That is safe for
		// tofu (tfexec sets cmd.Cancel to SIGINT, so tofu stops gracefully and
		// writes its state) but not yet for the in-process Helm install, which on
		// cancellation can leave the release in pending-upgrade with no resume path
		// in this tree. Until that path exists, the window is bounded by the
		// reclaim ceremony instead: a reclaim cannot happen until the lock has gone
		// a full lease duration untouched, and a human has typed the holder back.
		if st.Claim != nil {
			if err := st.Claim.CheckHeld(ctx); err != nil {
				return fmt.Errorf("stopping before %q: %w", step.Name, err)
			}
		}
		c.println(GreenUnderline(fmt.Sprintf("\n[%d/%d] %s", i+1, total, step.Name)))
		if err := step.Run(ctx, st); err != nil {
			return fmt.Errorf("step %q: %w", step.Name, err)
		}
		run.pipelineStepDone(step.Name, st)
		if st.RecoveryHold && step.ID == installflow.StepBootstrapHelm {
			return nil
		}
	}
	return nil
}

// GreenUnderline mirrors the cmd package house style for section headers.
var GreenUnderline = color.New(color.Underline, color.FgHiGreen).SprintFunc()

// NewDefaultPipeline returns the bootstrap steps in execution order.
//
// 🔴 THE ORDER IS THE DESIGN, AND TWO OF ITS EDGES ARE LOAD-BEARING (ADR-080).
// EnsureCluster runs before all of this, in the command layer, so every step
// below may assume a reachable cluster.
//
//  1. THE OPERATOR IS NO LONGER INSTALLED HERE, AND THIS PIPELINE NO LONGER HAS A
//     STEP FOR IT. It used to go in first, ahead of the infrastructure apply, so
//     that the Instance CRD existed before the declaration was written. The CRDs
//     and the controller are CLUSTER-scoped — one copy shared by every instance —
//     so installing them from a per-instance verb moved them for instances nobody
//     had asked about, in either direction, with nothing comparing versions. That
//     belongs to `dcctl install`, and the command layer now REFUSES a cluster
//     without a matching operator before this pipeline starts. See RequireOperator.
//
//     What this costs: the guard has to run before the steps below, not inside
//     them, because steps 3 and 4 LIST the Instance declarations and a missing CRD
//     would read to them as "no instances" — an absence answering a question about
//     contents. declaredInstances refuses that now rather than tolerating it.
//
//  2. The local registry still goes first. It no longer has an operator image to
//     have ready, but it still builds and pushes every SERVICE image, and the
//     chart step below deploys them.
//
//  3. Render still precedes the infrastructure apply, because the broker
//     credentials it mints must be recorded before OpenTofu configures the
//     broker with them (see broker_record.go, and the test that pins it).
//
// The image source is settled before any of this, in the command layer — see
// ResolveImageSource. Step 1 consumes it on --build, and cannot wait for the
// render step to fill it in.
func NewDefaultPipeline() Pipeline {
	return Pipeline{Steps: []Step{
		{Name: "Ensure local registry", Run: stepLocalRegistry},
		{Name: "Claim the cluster", Run: stepClaimCluster},
		// AFTER the lock and BEFORE anything is applied. After, because the answer
		// is read from the cluster and a concurrent bootstrap is exactly what would
		// make it stale between the read and the act. Before, because every step
		// below this one writes something to a cluster that may already be running
		// the instance they would be writing over.
		{Name: "Refuse a rebuild", Run: stepRefuseRebuild},
		// What only one instance per cluster can hold — the ingress host, the local MQTT
		// port. Before the first write, so a refusal leaves nothing behind.
		{Name: "Check what other instances hold", Run: stepCheckClusterSingletons},
		{Name: "Declare the instance", Run: stepDeclareInstance},
		{Name: "Render configuration", Run: stepRenderConfig},
		{Name: "Apply infrastructure", Run: stepInfraApply},
		{ID: installflow.StepBootstrapHelm, Name: "Install instance (Helm)", Run: stepHelmInstall},
		{Name: "Wait for readiness", Run: stepWaitReady},
		// After readiness, so every stream exists and is led. Best effort: see brokerbalance.go.
		{Name: "Even out broker leadership", Run: stepBrokerRebalance},
		{Name: "Report access info", Run: stepReport},
	}}
}

// ImageSource is the settled answer to "which images does this run deploy" —
// where they are pulled from, at what tag, and how to say so in a report.
type ImageSource struct {
	Registry string
	Version  string
	// Label is the human-readable form the access report prints.
	Label string
}

// ResolveImageSource settles the image source from argv alone: published images
// at a pinned tag, or a local registry fed by --build.
//
// 🔴 IT RUNS IN THE COMMAND LAYER, BEFORE ANY CLUSTER EXISTS, for the same
// reason ResolveEscrowPlan and ResolveRestorePlan do — every way it can be wrong
// is knowable from argv, and the way that matters (a dcctl build carrying no
// pinned image version) used to surface only after EnsureCluster had spun a kind
// cluster up to hold the run that was never going to work.
//
// It also has to be settled before the first step that CONSUMES it, and after
// the ADR-080 reorder that is no longer the render step: the operator Deployment
// service images the chart deploys are pushed by stepLocalRegistry on the --build
// path (it returns early otherwise), and that step runs ahead of stepRenderConfig,
// which is where this used to live. `dcctl install` resolves its own source the
// same way, for the operator image it deploys.
//
// Idempotent, and deliberately so: re-resolving an already-settled pair returns
// it unchanged, which is what lets stepRenderConfig keep calling it for the
// label without needing to know whether the command layer got there first.
func ResolveImageSource(registry, version string, build bool) (ImageSource, error) {
	if registry == "" {
		if build {
			registry = LocalRegistry
		} else {
			registry = DefaultImageRegistry
		}
	}
	if version == "" {
		if build {
			version = "dev"
		} else {
			version = DefaultImageVersion
		}
	}
	// Published release tags carry a leading "v" (v0.23.0) while a release number is
	// written 0.23.0 everywhere else, so a bare semver asked of the published
	// registry would pull a tag that does not exist and sit in ImagePullBackOff.
	// Only the published registry is normalized: a registry the operator named holds
	// whatever tags they pushed (the upgrade drill pushes 0.24.0-drill.1 to
	// localhost:5000), and rewriting those would break exactly that.
	if !build && isPublishedRegistry(registry) && bareSemver.MatchString(version) {
		version = "v" + version
	}
	// Deploying an image tag that was never published fails as an
	// ImagePullBackOff on every workload, several minutes into a run that looked
	// healthy — so reject it here, where we can say why.
	//
	// 🔴 THE EMPTY CHECK IS NOT DEFENSIVE PADDING, and leaving it out was a real
	// hole rather than a tidiness point. `version` reaches here empty only when
	// DefaultImageVersion is itself empty, which is what a broken ldflags stamp
	// produces — and IsUnpublishedImageVersion does NOT catch it, since "" is
	// neither "dev" nor a dev stamp. Without it a published-path bootstrap sails
	// through this function, creates a cluster, and then dies inside
	// a step saying ResolveImageSource must run before the pipeline — which is both
	// false (it did run) and late (the cluster now exists), the exact failure this
	// function was moved forward to remove. Only the published
	// path can reach it — --build defaults to the literal "dev" — but the check is
	// written unconditionally because a reference with no tag at all is read by
	// Kubernetes as :latest, whatever produced it.
	//
	// resolveOperatorImageSource carried this check and this reasoning first;
	// `dcctl upgrade` now calls through here so there is one resolver rather than
	// two that must be kept in agreement.
	if version == "" || (!build && IsUnpublishedImageVersion(version)) {
		return ImageSource{}, fmt.Errorf(
			"this dcctl build has no pinned image version (%q is not a published tag); deploy a tagged release with --version <tag>, or build from source with --build",
			version)
	}

	label := fmt.Sprintf("%s/<area>:%s (published)", installflow.RedactURL(registry), version)
	if build {
		label = fmt.Sprintf("built from source → %s/<area>:%s", installflow.RedactURL(registry), version)
	}
	return ImageSource{Registry: registry, Version: version, Label: label}, nil
}

// requireResolvedImages is the fail-loud half of the rule above. A step that
// deploys an image reference must never build one out of an empty registry or
// tag: "/operator:" is a syntactically valid reference that pulls nothing, so
// the run would proceed and die minutes later as an ImagePullBackOff naming an
// image nobody asked for. The steps that need this all run before the render
// step now, so "the render step will have filled it in" is no longer true.
func requireResolvedImages(st *State, what string) error {
	if st.ImageRegistry == "" || st.ImageVersion == "" {
		return fmt.Errorf(
			"%s needs a settled image source and has none (registry %q, version %q); "+
				"ResolveImageSource must run before the pipeline", what, installflow.RedactURL(st.ImageRegistry), st.ImageVersion)
	}
	return nil
}

// OrphanedClaim is one of an orphaned broker's volume claims and the size it asks for.
type OrphanedClaim struct{ Name, Size string }
