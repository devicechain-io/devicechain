// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/devicechain-io/dcctl/internal/installflow"
	"github.com/devicechain-io/dcctl/internal/installtui"
	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

// bootstrapMqttFailClosed is --mqtt-fail-closed. Whether it was GIVEN is read off the flag set
// (Changed), because "not given" and "given false" are different things to record.
var bootstrapMqttFailClosed bool

var bootstrapMqttDeviceUplinks bool

// bootstrapMQTTExposure and bootstrapMQTTHost are --mqtt-exposure and --mqtt-host. See mqttExposureUsage.
var (
	bootstrapMQTTExposure  string
	bootstrapMQTTWebSocket bool
	bootstrapMQTTHost      string
	// bootstrapDevAllowEgress is --dev-allow-egress, bootstrapDevAllowEgressList its parsed form.
	bootstrapDevAllowEgress     []string
	bootstrapDevAllowEgressList []string
	// bootstrapSize is --size. See bootstrap.SizeNames.
	bootstrapSize string
	// bootstrapSharding is --sharding. See bootstrap.ShardingNames.
	bootstrapSharding string
)

// bootstrapBrokerMaxConnections is --broker-max-connections, and ...Given whether it was on the
// command line (read off the flag set in RunE).
var (
	bootstrapBrokerMaxConnections      int
	bootstrapBrokerMaxConnectionsGiven bool
)

// bootstrapTrustedProxies is --trusted-proxies. See trustedProxiesUsage.
var bootstrapTrustedProxies []string

// bootstrapValues is --values: operator tuning overlay files, merged in order.
var bootstrapValues []string

// Bootstrap command flags.
var (
	bootstrapKubeContext     string
	bootstrapCluster         string
	bootstrapProfile         string
	bootstrapDryRun          bool
	bootstrapAssumeYes       bool
	bootstrapSkipPreflight   bool
	bootstrapRegistry        string
	bootstrapVersion         string
	bootstrapBuild           bool
	bootstrapHost            string
	bootstrapNoTLS           bool
	bootstrapAllowLegacyDb   bool
	bootstrapDev             bool
	bootstrapEnableAreas     []string
	bootstrapLwm2mIdentities string
	bootstrapWithdrawLwm2m   bool
	// bootstrapLwm2mIdentityList is the file above, parsed and validated by RunE.
	bootstrapLwm2mIdentityList []bootstrap.Lwm2mIdentity
	bootstrapSparkplugSource   string
	bootstrapWithdrawSparkplug bool
	// bootstrapSparkplugSources is the file above, parsed and validated by RunE.
	bootstrapSparkplugSources []bootstrap.SparkplugSource
	bootstrapEscrowFile       string
	bootstrapEscrowPassFile   string
	bootstrapNoEscrow         bool
	bootstrapRestoreRootKey   string
	bootstrapRestoreTsdbFrom  string
	bootstrapRestoreTsdbAt    string
	bootstrapRecoveryHold     bool
	bootstrapResumeRecovery   bool

	bootstrapObjectStore bootstrap.ObjectStoreFlags
)

// devModeResolution is the set of flag values the --dev preset settles on.
type devModeResolution struct {
	Build bool
	Host  string
	NoTLS bool
	Yes   bool
	// NoEscrow skips the root-key escrow. A --dev instance is disposable by
	// construction — built from source, on localhost, over plain http — so there is
	// nothing in it worth a passphrase, and demanding one would put an interactive
	// prompt in the middle of the platform's zero-config onboarding path.
	//
	// This is the ONE preset that turns escrow off, and it is honoured rather than
	// forced: an explicit --no-escrow=false keeps it, the same way --no-tls=false
	// keeps TLS under --compact. Wanting a real escrow on a dev instance is not a
	// contradiction, it is a dependency, and refusing it would cost function for
	// nothing.
	NoEscrow bool
}

// resolveDevMode expands the --dev local-developer preset — build images from
// source, host=localhost, plain http, assume-yes (a zero-config http://localhost/
// bring-up) — on top of the user's explicit flags. It REJECTS an explicit flag that
// contradicts the preset rather than silently overriding it, so --dev can never mask
// a mistake (e.g. a real --host that would otherwise be quietly discarded). `changed`
// reports whether the user set a given flag explicitly (cmd.Flags().Changed).
func resolveDevMode(changed func(string) bool, host string, noTLS, build, noEscrow, restoring bool) (devModeResolution, error) {
	if changed("host") && host != "localhost" {
		return devModeResolution{}, fmt.Errorf("--dev pins --host to localhost; remove the conflicting --host %q (or drop --dev)", host)
	}
	if changed("no-tls") && !noTLS {
		return devModeResolution{}, fmt.Errorf("--dev serves plain http on localhost; remove --no-tls=false (or drop --dev)")
	}
	if changed("build") && !build {
		return devModeResolution{}, fmt.Errorf("--dev builds images from source; remove --build=false (or drop --dev)")
	}
	res := devModeResolution{Build: true, Host: "localhost", NoTLS: true, Yes: true, NoEscrow: true}
	if changed("no-escrow") {
		res.NoEscrow = noEscrow
	}
	// A restore writes no artifact, so there is nothing for --no-escrow to suppress
	// and setting it would only manufacture a contradiction the operator never typed
	// — they asked for --dev and --restore-root-key, and would be told those two
	// flags they did not use are incompatible.
	if restoring {
		res.NoEscrow = false
	}
	return res, nil
}

// The profile catalog, split by size relative to `default`, mirroring
// devicechain.enabledAreas in the chart's _helpers.tpl (itself a mirror of
// backend/k8s/functionalarea). `full` is `default` plus the five areas that reach
// outside the instance; the other two are strict subsets.
//
// Split this way rather than compared by name so that adding a profile forces a
// decision about which side it falls on — a new one that silently defaulted to
// "acceptable" would quietly widen what the published compact number claims to
// cover. TestEveryShippedProfileIsClassifiedForCompact reads the chart's own
// catalog and fails on a profile in neither list.
//
// A larger profile is refused on a compact cluster for the FOOTPRINT CLAIM, not the
// storage budget: the JetStream reservation sums streams.Suffixes() and kv.All
// unconditionally, so the budget holds for every profile. What `full` breaks is the
// published compact number, measured on `default`, which would not describe an
// instance running five more services. The smaller two are accepted: asking for the
// smallest thing the platform ships is the one request a small-footprint preset must
// not refuse.
var (
	profilesLargerThanDefault  = []string{"full"}
	profilesSmallerThanDefault = []string{"telemetry", "ingest-only"}
)

// restoreFlagsFromArgv assembles the event-store restore inputs from the parsed
// flags.
//
// Extracted from RunE so the wiring itself is testable. It is two string copies
// and a derivation, which is exactly the kind of code that looks too trivial to
// test and then copies the source into the target — a mistake with no symptom at
// all until an operator's recovery stops at the wrong moment during an incident.
// The tests drive real argv through the real flag set, so a rename on either side
// is a failure rather than a silent no-op.
func restoreFlagsFromArgv(backupsEnabled bool) bootstrap.RestoreFlags {
	return bootstrap.RestoreFlags{
		TsdbFrom:       bootstrapRestoreTsdbFrom,
		TsdbTargetTime: bootstrapRestoreTsdbAt,
		BackupsEnabled: backupsEnabled,
	}
}

// bootstrapOptions is the Options the bootstrap flags describe. Split out of RunE so the
// copy of each flag into its field can be tested: a deleted line is otherwise invisible,
// and --mqtt-fail-closed would quietly stop reaching the declaration.
func bootstrapOptions(instance string, enableAreas []string, mqttFailClosed, mqttDeviceUplinks *bool) bootstrap.Options {
	return bootstrap.Options{
		Instance:             instance,
		KubeContext:          bootstrapKubeContext,
		Cluster:              bootstrapCluster,
		Profile:              bootstrapProfile,
		DryRun:               bootstrapDryRun,
		AssumeYes:            bootstrapAssumeYes,
		ImageRegistry:        bootstrapRegistry,
		ImageVersion:         bootstrapVersion,
		BuildImages:          bootstrapBuild,
		IngressHost:          bootstrapHost,
		NoTLS:                bootstrapNoTLS,
		AllowLegacyDbRemoval: bootstrapAllowLegacyDb,
		EnableAreas:          enableAreas,
		MqttFailClosed:       mqttFailClosed,
		MqttDeviceUplinks:    mqttDeviceUplinks,
		Size:                 bootstrapSize,
		Sharding:             bootstrapSharding,
		TrustedProxies:       bootstrapTrustedProxies,

		MQTTExposure:         bootstrapMQTTExposure,
		BrokerMaxConnections: bootstrap.BrokerMaxConnectionsFromFlag(bootstrapBrokerMaxConnectionsGiven, bootstrapBrokerMaxConnections),
		MQTTHost:             bootstrapMQTTHost,
		DevAllowEgress:       bootstrapDevAllowEgressList,
		SparkplugSources:     bootstrapSparkplugSources,
		Lwm2mIdentities:      bootstrapLwm2mIdentityList,

		WithdrawSparkplugSources: bootstrapWithdrawSparkplug,
		WithdrawLwm2mIdentities:  bootstrapWithdrawLwm2m,
	}
}

// bootstrapStateFor is the State a bootstrap run starts its pipeline from, for the same
// reason bootstrapOptions is a function.
func bootstrapStateFor(opts bootstrap.Options, binding bootstrap.ClusterBinding, clusterUID, provider string,
	enabledAreas []string, lwm2mIdentities []bootstrap.Lwm2mIdentity,
	valuesOverlay map[string]interface{}, objectStore *dcv1beta1.ObjectStoreSpec, objectStoreExplicit bool,
	escrowPlan bootstrap.EscrowPlan) *bootstrap.State {
	return &bootstrap.State{
		Instance:                  opts.Instance,
		KubeContext:               binding.KubeContext,
		ClusterUID:                clusterUID,
		Binding:                   binding,
		Provider:                  provider,
		DcctlVersion:              Version,
		Profile:                   opts.Profile,
		DryRun:                    opts.DryRun,
		AssumeYes:                 opts.AssumeYes,
		ImageRegistry:             opts.ImageRegistry,
		ImageVersion:              opts.ImageVersion,
		BuildImages:               opts.BuildImages,
		IngressHost:               opts.IngressHost,
		NoTLS:                     opts.NoTLS,
		AllowLegacyDbRemoval:      opts.AllowLegacyDbRemoval,
		EnableAreas:               opts.EnableAreas,
		EnabledAreas:              enabledAreas,
		Lwm2mIdentities:           lwm2mIdentities,
		Lwm2mIdentitiesGiven:      len(lwm2mIdentities) > 0 || opts.WithdrawLwm2mIdentities,
		SparkplugSources:          opts.SparkplugSources,
		SparkplugSourcesGiven:     len(opts.SparkplugSources) > 0 || opts.WithdrawSparkplugSources,
		MqttFailClosed:            opts.MqttFailClosed,
		MqttDeviceUplinks:         opts.MqttDeviceUplinks,
		Size:                      bootstrap.StateSizeFrom(opts.Size),
		Sharding:                  opts.Sharding,
		MQTTWebSocket:             opts.MQTTWebSocket,
		MQTTExposureGiven:         opts.MQTTExposure,
		BrokerMaxConnectionsGiven: opts.BrokerMaxConnections,
		MQTTHostGiven:             opts.MQTTHost,
		DevAllowEgressGiven:       opts.DevAllowEgress,
		TrustedProxiesOverride:    opts.TrustedProxies,
		ValuesOverlay:             valuesOverlay,
		ObjectStore:               objectStore,
		ObjectStoreExplicit:       objectStoreExplicit,
		Escrow:                    escrowPlan,
		Values:                    map[string]string{},
	}
}

// mqttDeviceUplinksFlag preserves the distinction between omitted and explicit false.
func mqttDeviceUplinksFlag(changed func(string) bool, value bool) *bool {
	return bootstrap.MqttDeviceUplinksFromFlag(changed("mqtt-device-uplinks"), value)
}

// mqttFailClosedFlag reads --mqtt-fail-closed off a command's flag set: nil when the flag
// was not given, otherwise the value it was given.
func mqttFailClosedFlag(changed func(string) bool, value bool) *bool {
	return bootstrap.MqttFailClosedFromFlag(changed("mqtt-fail-closed"), value)
}

// trustedProxiesUsage is the help text of --trusted-proxies on both verbs.
const trustedProxiesUsage = "CIDR ranges of the proxies whose X-Forwarded-For the services believe " +
	"(infrastructure.http.trustedProxies); repeat or comma-separate. Default: the cluster's pod range, read from its nodes, " +
	"which is where the ingress controller runs; add a fronting load balancer's ranges when there is one. " +
	"It is recorded on the instance and kept by every upgrade; \"auto\" returns to deriving it from the cluster"

// bootstrapCmd provisions a usable DeviceChain instance on a target provider.
// It is a thin wrapper over the bootstrap engine package (ADR-032).
var bootstrapCmd = &cobra.Command{
	Use:   "bootstrap <provider> <instance>",
	Short: "Bootstrap a DeviceChain instance",
	Long:  `Provisions a usable DeviceChain instance on the given provider (e.g. "local")`,
	Example: `  # a local kind cluster prepared with "dcctl install local"
  dcctl bootstrap local my-instance
  # an existing cluster (any cloud) prepared with "dcctl install local --kube-context prod"
  dcctl bootstrap local prod --kube-context prod --host iot.example.com
  # see what would happen first
  dcctl bootstrap local my-instance --dry-run
  # deploy a functional area on top of the profile
  dcctl bootstrap local my-instance --enable-area outbound-connectors
  # the local-developer preset
  dcctl bootstrap local scratch --dev`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		if bootstrapResumeRecovery {
			return resumeStreamRecovery(cmd, args)
		}
		// --ui is settled first: a value that is not one of the three is refused before
		// anything is printed or touched.
		ui, err := parseInstallUI(bootstrapUI)
		if err != nil {
			return err
		}
		facts := &instanceFactsRecorder{}
		e, preflight, err := bootstrapRunFor(cmd, args, facts.observe)
		if err != nil {
			return err
		}
		suggestTerminalUI(cmd.Flags().Changed("ui"), installUIRequest{Yes: e.AssumeYes, Dev: bootstrapDev,
			DryRun: e.DryRun, NoSplash: true}, probeInstallTerminal)
		return runBootstrapEngine(cmd.Context(), ui, e, preflight, func(progressOnly bool) *installtui.BootstrapScreens {
			return bootstrapScreensFor(cmd, args, facts, progressOnly)
		})
	},
	SilenceUsage: true,
}

// bootstrapRun is the run a bootstrap command line describes: its flags, read off cmd's
// flag set and the package's flag variables, settled and checked exactly as the command
// always has, and the engine and preflight that carry them out. Nothing runs here.
//
// It is the one place a bootstrap is built. dcctl setup local builds its instance run
// here too, from the flags the instance screens chose (see setupBootstrapRun), so the run
// a person approves on screen is the run the same command line would build. observe, when
// set, is handed the run's state and error once the run has finished, for the screens that
// report it. 🔴 THE STATE HOLDS THE RUN'S SECRETS (the escrow passphrase, the root key):
// an observer copies out only the fields it states, never the state itself.
func bootstrapRun(cmd *cobra.Command, args []string, observe func(*bootstrap.State, error)) (*bootstrap.BootstrapEngine, installflow.PreflightRunner, error) {
	if bootstrapRecoveryHold {
		if !experimentalStreamRestore() {
			return nil, nil, fmt.Errorf("stream recovery is disabled")
		}
		if bootstrapRestoreRootKey == "" || bootstrapRestoreTsdbFrom == "" {
			return nil, nil, fmt.Errorf("--recovery-hold requires --restore-root-key and --restore-tsdb-from")
		}
	}
	provider, err := bootstrap.Get(args[0])
	if err != nil {
		return nil, nil, err
	}

	// --dev expands to the local-developer preset (and rejects contradictory
	// flags) before anything else runs, so preflight and the pipeline see the
	// resolved values.
	if bootstrapDev {
		res, err := resolveDevMode(cmd.Flags().Changed, bootstrapHost, bootstrapNoTLS,
			bootstrapBuild, bootstrapNoEscrow, bootstrapRestoreRootKey != "")
		if err != nil {
			return nil, nil, err
		}
		bootstrapBuild, bootstrapHost, bootstrapNoTLS, bootstrapAssumeYes = res.Build, res.Host, res.NoTLS, res.Yes
		bootstrapNoEscrow = res.NoEscrow
		// Echo what was actually settled, not what the preset usually settles.
		// --dev --no-escrow=false keeps the escrow and --dev --restore-root-key
		// never suppressed one, and in both cases the banner used to announce
		// --no-escrow anyway — the one line an operator would trust over the truth.
		escrowNote := "--no-escrow"
		switch {
		case bootstrapRestoreRootKey != "":
			escrowNote = "(restoring the root key)"
		case !res.NoEscrow:
			escrowNote = "(escrow kept)"
		}
		fmt.Println("dev mode: --build --host localhost --no-tls --yes " + escrowNote)
	}

	// Parse + validate --lwm2m-identities up front (a short PSK or a missing tenancy
	// field must fail here, not as a ten-minute helm-timeout when lwm2m-ingest
	// crash-loops on a bad credential). An empty flag yields no identities.
	// Fail-closed MQTT: judged against the area set up front, so a refusal lands before any
	// cluster exists. nil (flag not given) is a real answer and is recorded as one.
	mqttFailClosed := mqttFailClosedFlag(cmd.Flags().Changed, bootstrapMqttFailClosed)
	if err := bootstrap.ValidateMqttFailClosed(mqttFailClosed, bootstrapProfile, bootstrapEnableAreas); err != nil {
		return nil, nil, err
	}
	// The MQTT exposure is judged up front too: a refusal (no host, a bad host) lands
	// before any cluster exists. The pipeline judges it again against what the instance records.
	bootstrapBrokerMaxConnectionsGiven = cmd.Flags().Changed("broker-max-connections")
	if v := bootstrap.BrokerMaxConnectionsFromFlag(bootstrapBrokerMaxConnectionsGiven, bootstrapBrokerMaxConnections); v != nil && (*v < 0) {
		return nil, nil, fmt.Errorf("--broker-max-connections %d: want 0 or a positive number", *v)
	}
	if err := bootstrap.CheckMQTTExposureFlags(bootstrapMQTTExposure, bootstrapMQTTHost); err != nil {
		return nil, nil, err
	}
	// --dev-allow-egress is judged up front too: a metadata range, an unmasked prefix or a
	// non-local --kube-context fails before any cluster exists.
	bootstrapDevAllowEgressList = nil
	if cmd.Flags().Changed("dev-allow-egress") {
		if bootstrapDevAllowEgressList, err = bootstrap.ParseDevAllowEgress(bootstrapDevAllowEgress); err != nil {
			return nil, nil, err
		}
		if bootstrapDevAllowEgressList == nil {
			return nil, nil, fmt.Errorf("--dev-allow-egress needs an IP address, a CIDR or 'none'")
		}
		if err := bootstrap.CheckDevAllowEgressContext(bootstrapKubeContext, bootstrapDevAllowEgressList); err != nil {
			return nil, nil, err
		}
	}
	if err := bootstrap.ValidateSize(bootstrapSize); err != nil {
		return nil, nil, fmt.Errorf("--size: %w", err)
	}
	if err := bootstrap.ValidateSharding(bootstrapSharding); err != nil {
		return nil, nil, fmt.Errorf("--sharding: %w", err)
	}
	// The tuning overlay is judged here too -- its keys against the allowlist and its values
	// against the chart's schema -- so a refused key fails before any cluster exists.
	var valuesOverlay map[string]interface{}
	if len(bootstrapValues) > 0 {
		if valuesOverlay, err = bootstrap.LoadValuesOverlay(bootstrapValues); err != nil {
			return nil, nil, err
		}
	}
	lwm2mIdentities, err := bootstrap.ParseLwm2mIdentities(bootstrapLwm2mIdentities)
	if err != nil {
		return nil, nil, fmt.Errorf("--lwm2m-identities: %w", err)
	}
	// The Sparkplug sources are judged here too, for the same reason: a missing tenant, a
	// broker URL with no host or an autoRegister without a device type fails before any cluster.
	bootstrapLwm2mIdentityList = lwm2mIdentities
	if err := bootstrap.CheckLwm2mFlags(lwm2mIdentities, bootstrapWithdrawLwm2m); err != nil {
		return nil, nil, err
	}
	sparkplugSources, err := bootstrap.ParseSparkplugSources(bootstrapSparkplugSource)
	if err != nil {
		return nil, nil, fmt.Errorf("--sparkplug-source: %w", err)
	}
	bootstrapSparkplugSources = sparkplugSources
	if err := bootstrap.CheckSparkplugFlags(sparkplugSources, bootstrapWithdrawSparkplug); err != nil {
		return nil, nil, err
	}

	// Normalize --enable-area (trim, drop blanks) ONCE, so the deployment selection
	// and the report label see the same clean set. A stray `--enable-area " "` then
	// correctly takes the untouched-profile path instead of silently switching to an
	// explicit set with a garbage "default (+  )" label.
	enableAreas := make([]string, 0, len(bootstrapEnableAreas))
	for _, a := range bootstrapEnableAreas {
		if a = strings.TrimSpace(a); a != "" {
			enableAreas = append(enableAreas, a)
		}
	}
	// Provisioning LwM2M identities is meaningless unless lwm2m-ingest is deployed,
	// so the flag implies --enable-area lwm2m-ingest. Guard the append so
	// `--enable-area lwm2m-ingest --lwm2m-identities f` doesn't list the area twice
	// in the report label (ResolveEnabledAreas dedups the deployment either way).
	if len(lwm2mIdentities) > 0 && !slices.Contains(enableAreas, "lwm2m-ingest") {
		enableAreas = append(enableAreas, "lwm2m-ingest")
	}
	// And a Sparkplug source is meaningless without the area that connects it.
	if len(sparkplugSources) > 0 && !slices.Contains(enableAreas, "sparkplug-ingest") {
		enableAreas = append(enableAreas, "sparkplug-ingest")
	}

	// Resolve --enable-area (profile ∪ extras) and validate it against the area
	// catalog up front — BEFORE the preflight doctor and any cluster — so a typo'd
	// or dependency-broken area fails immediately rather than after a doctor probe
	// or a ten-minute chart-render timeout.
	enabledAreas, err := bootstrap.ResolveEnabledAreas(bootstrapProfile, enableAreas)
	if err != nil {
		return nil, nil, fmt.Errorf("resolving deployment areas (--profile/--enable-area): %w", err)
	}

	// From here the run is the bootstrap engine's: the preflight, the escrow plan and
	// the cluster are its first stages and the pipeline's eleven steps the rest, each
	// reported through the run's events, in the order a bootstrap always ran them.
	//
	// Diagnose the local system up front so a run fails fast on a missing tool / low
	// limit / unreachable docker rather than midway through: the engine's
	// bootstrap.preflight stage, through doctorRunner.
	//
	// Settle the root-key escrow LAST among the up-front checks but still before
	// any cluster exists (ADR-059 / ADR-028): the engine's bootstrap.escrow stage.
	// Last, because this is the only step that may stop and ask a human something,
	// and a passphrase typed twice only to hit a typo'd --enable-area is a bad trade.
	// Before the cluster, because both of its failure modes — no passphrase in a
	// non-interactive run, an unopenable restore artifact — must land in the first
	// second rather than as a prompt nobody sees behind ten minutes of spin-up. A
	// passphrase a person types reaches the plan through the run's prompt broker, as
	// a secret answer that no event carries.
	var (
		opts  bootstrap.Options
		prior bootstrap.PriorLocalState
	)
	return &bootstrap.BootstrapEngine{
		Instance:      args[1],
		DryRun:        bootstrapDryRun,
		AssumeYes:     bootstrapAssumeYes,
		KubeContext:   bootstrapKubeContext,
		Cluster:       bootstrapCluster,
		SkipPreflight: bootstrapSkipPreflight,
		Escrow: bootstrap.EscrowFlags{
			File:           bootstrapEscrowFile,
			PassphraseFile: bootstrapEscrowPassFile,
			NoEscrow:       bootstrapNoEscrow,
			RestoreFile:    bootstrapRestoreRootKey,
			DryRun:         bootstrapDryRun,
		},
		Target: func(ctx context.Context, con bootstrap.Console, escrowPlan bootstrap.EscrowPlan) (*bootstrap.State, error) {
			// The object store's shape is argv's too, but its DEFAULT is the cluster's (a cluster
			// dcctl created gets a small filesystem store), so only the flag combinations are
			// judged here -- against the more demanding default, so a misuse is refused before a
			// cluster is created for it. The default itself is applied once the cluster is
			// resolved, below.
			if err := checkObjectStoreArgv(bootstrapObjectStore); err != nil {
				return nil, err
			}

			// The restore's own shape is checkable from argv alone; whether the cluster
			// archives at all is the install's answer, checked once the record is read.
			if _, err := bootstrap.ResolveRestorePlan(restoreFlagsFromArgv(true)); err != nil {
				return nil, err
			}

			opts = bootstrapOptions(args[1], enableAreas, mqttFailClosed, mqttDeviceUplinksFlag(cmd.Flags().Changed, bootstrapMqttDeviceUplinks))
			opts.MQTTWebSocket = mqttGatewayFlag(cmd.Flags().Changed("mqtt-websocket"), bootstrapMQTTWebSocket)

			// WHAT CAN BE SETTLED FROM THE ARGUMENTS ALONE IS SETTLED HERE, BEFORE THE RUN
			// TOUCHES ANYTHING.
			//
			// 🔴 WHAT THESE TWO HAVE IN COMMON IS THAT NEITHER NEEDS A CLUSTER. Below this
			// point the command resolves an image source, creates or adopts a cluster, reads
			// its install record and writes a local record, and the pipeline then builds
			// images, takes the cluster lock and reads what is deployed. A refusal that can be
			// made from a string and a stat has no business waiting for any of that.
			//
			// Both refuse on a --dry-run as well, and that is deliberate: a rehearsal exists to
			// find out whether these arguments are usable, so it is the run that most needs the
			// answer soonest. The PIPELINE's refusals rehearse instead, because by then the
			// question needs a cluster and a rehearsal is often aimed at one that is not there
			// yet.

			// 🔴 CHECKED WHERE A NEW NAME ENTERS, and only here. `destroy` deliberately does
			// NOT validate: whatever is already on disk must stay destroyable, including
			// anything created before this check existed.
			if err := bootstrap.ValidateInstanceName(opts.Instance); err != nil {
				return nil, err
			}

			// 🔴 AN INSTANCE WHOSE TEARDOWN DID NOT FINISH IS NOT A NAME THIS COMMAND MAY
			// BUILD ON. `dcctl destroy` writes a marker on this machine before it deletes
			// anything (beginDestroy), and it survives a destroy that died part-way — which
			// is exactly the state where the cluster holds some of the old instance and no
			// longer holds the rest. Bootstrapping over that produces a half-old, half-new
			// instance whose failures are attributed to the new run.
			//
			// 🔴 HERE, NOT IN THE PIPELINE, AND THE REASON IS THE LOCAL RECORD. The record is
			// written before the pipeline starts, and for a marked instance it is not a
			// phantom: it is the only thing that names the cluster the destroy has to finish
			// in. Refused here it is never touched; refused later this run would first
			// REPLACE it with its own binding — possibly naming a different cluster — and the
			// only way back would be a rollback. So this refusal deliberately does NOT join
			// unwindLocalRecordWhenNothingWasWritten's list, which exists for records that
			// describe nothing. TestTheBootstrapCommandRefusesAHalfDestroyedInstanceBeforeItTouchesAnything
			// is what holds it in front of both EnsureCluster and WriteInstanceRecord.
			if err := bootstrap.RefuseUnfinishedDestroy(opts.Instance); err != nil {
				return nil, err
			}

			// Settle which images this run deploys, here and now — before EnsureCluster,
			// for the same reason the escrow and restore plans are settled above. A dcctl
			// with no pinned image version can never complete a published-image bootstrap,
			// and it used to learn that after spinning up a kind cluster to hold the run.
			// It also has to be settled before the pipeline, whose first two steps both
			// consume it now. See bootstrap.ResolveImageSource.
			img, err := bootstrap.ResolveImageSource(opts.ImageRegistry, opts.ImageVersion, opts.BuildImages)
			if err != nil {
				return nil, err
			}
			opts.ImageRegistry, opts.ImageVersion = img.Registry, img.Version

			// EnsureCluster resolves WHICH CLUSTER we should target, not merely how to reach
			// it — see bootstrap.ClusterBinding.
			binding, err := provider.EnsureCluster(ctx, opts)
			if err != nil {
				return nil, err
			}

			// The cluster's identity, and then its install record — both BEFORE anything of
			// this instance is written, locally or in the cluster.
			//
			// 🔴 THE IDENTITY IS FATAL. It is what the install record is checked against: a
			// record carried in from another cluster describes prerequisites this one may not
			// have. A dry run reads both when it can and says so when it cannot, because it is
			// often aimed at a cluster not installed yet and the rehearsal is still worth having.
			installCommand := bootstrap.InstallCommand(provider.Name(), binding)
			// 🔴 A CLUSTER THAT HAS NOT BEEN INSTALLED IS REFUSED HERE, naming the command
			// that prepares it — never prepared on the way past.
			clusterUID, installRec, err := bootstrap.ReadInstall(ctx, binding.KubeContext, installCommand)
			switch {
			case err == nil:
			case !opts.DryRun && clusterUID == "":
				return nil, fmt.Errorf("reading the identity of cluster %s: %w\n"+
					"  The identity is the kube-system namespace's UID; a context that cannot read it "+
					"is one dcctl cannot build an instance on", binding.Describe(), err)
			case !opts.DryRun:
				return nil, err
			case clusterUID == "":
				con.Println(color.YellowString("[dry-run] could not identify cluster %s (%v); the plan below "+
					"assumes an installed cluster with default settings.", binding.Describe(), err))
			default:
				con.Println(color.YellowString("[dry-run] %v\n  The plan below assumes an installed "+
					"cluster with default settings.", err))
			}
			// 🔴 AND THE OPERATOR ITSELF IS CHECKED SEPARATELY, AGAINST THE CLUSTER RATHER
			// THAN AGAINST THE RECORD ABOVE. A record written by a dcctl from before the
			// operator moved into `dcctl install` says "installed" perfectly truthfully
			// while no operator is present at all — so the record cannot answer this, and a
			// guard that asked it would wave through exactly the clusters it exists to
			// catch. Ask for the artifact that travels WITH the thing.
			//
			// A dry run is softened the same way the record check above is, and for the same
			// reason: a rehearsal is often aimed at a cluster that is not prepared yet, and
			// it is still worth having.
			if err := bootstrap.RequireOperator(ctx, binding.KubeContext, "a bootstrap", installCommand); err != nil {
				if !opts.DryRun {
					return nil, err
				}
				con.Println(color.YellowString("[dry-run] %v\n"+
					"  The plan below assumes the operator this release expects.", err))
			}
			if !opts.DryRun {
				if err := bootstrap.CheckPendingOperation(ctx, binding.KubeContext, opts.Instance, "a bootstrap"); err != nil {
					return nil, err
				}
			} else {
				con.Println(color.YellowString("[dry-run] skipping the pending-operation lookup; this is detection, not a lock."))
			}
			// Set on a dry run too: the rehearsal reads the cluster's Secrets back, and asks
			// whether each is THIS cluster's, which needs its identity. Nothing a dry run does
			// writes it anywhere.
			binding.ClusterUID = clusterUID
			// 🔴 LOCAL STATE FROM ANOTHER CLUSTER IS REFUSED BEFORE ANYTHING READS IT. See
			// RefuseInstanceOnAnotherCluster; it runs ahead of the record write below, which
			// would otherwise overwrite the evidence with this cluster's identity.
			if err := bootstrap.RefuseInstanceOnAnotherCluster(opts.Instance, binding, clusterUID); err != nil {
				return nil, err
			}

			// The object store, now that the cluster is known: an unset --object-store means a
			// small filesystem store on a cluster dcctl created and no store on one it was
			// pointed at. Resolved HERE and recorded on the declaration as resolved.
			objectStore, err := bootstrap.ResolveObjectStore(bootstrapObjectStore,
				bootstrap.DefaultsToFilesystemObjectStore(provider.Name(), binding))
			if err != nil {
				return nil, err
			}
			con.Printf("object store: %s\n", bootstrap.ObjectStoreSummary(objectStore))

			st := bootstrapStateFor(opts, binding, clusterUID, provider.Name(), enabledAreas, lwm2mIdentities,
				valuesOverlay, objectStore, objectStoreFlagGiven(cmd.Flags().Changed), escrowPlan)
			if err := st.ResolveInstanceImagePins(); err != nil {
				return nil, err
			}
			st.RecoveryHold = bootstrapRecoveryHold
			if installRec != nil {
				bootstrap.FollowInstall(st, installRec)
			}
			if err := followClusterShape(cmd.Flags().Changed, st); err != nil {
				return nil, err
			}
			if st.Restore, err = bootstrap.ResolveRestorePlan(restoreFlagsFromArgv(bootstrap.BackupsEnabledFor(st))); err != nil {
				return nil, err
			}
			// 🔴 RECORDED HERE, AND HERE IS THE ONLY PLACE IT CAN BE. This is the one moment
			// the instance name and the cluster it was resolved to are both in hand; every
			// later command used to re-derive the second from the first, and that derivation
			// is wrong for any instance bootstrapped with --kube-context. Writing it BEFORE
			// the pipeline is deliberate: a bootstrap that dies partway through has still
			// written into the cluster, and an instance that cannot be destroyed because its
			// record was never written would be the same orphan this record exists to prevent.
			//
			// A failure to record is a WARNING, not a stop: making a bookkeeping error abort a
			// bring-up would trade a recoverable annoyance (destroy falls back to the guess,
			// loudly) for a broken install.
			//
			// 🔴 What was here first is captured before it is replaced: on the refusals that
			// fire before this run has written anything to the cluster, the record this run
			// writes describes an instance that was never built. See PriorLocalState and
			// unwindLocalRecordWhenNothingWasWritten.
			prior = bootstrap.CapturePriorLocalState(opts.Instance)
			if !opts.DryRun {
				rec := bootstrap.InstanceRecord{
					Instance:     opts.Instance,
					Provider:     provider.Name(),
					Cluster:      binding.Cluster,
					KubeContext:  binding.KubeContext,
					Managed:      binding.Managed,
					ClusterUID:   clusterUID,
					EscrowPath:   bootstrap.EscrowPlanPathToRecord(opts.Instance, escrowPlan),
					CreatedAt:    time.Now().UTC(),
					DcctlVersion: Version,
				}
				// A re-run rewrites the record; the MQTT node port the earlier run recorded is still
				// the instance's until this run's apply records it again.
				if old, err := bootstrap.ReadInstanceRecord(opts.Instance); err == nil {
					rec.MQTTNodePort = old.MQTTNodePort
				}
				if err := bootstrap.WriteInstanceRecord(rec); err != nil {
					con.Println(color.YellowString(
						"warning: could not record which cluster this instance lives in (%v).\n"+
							"  `dcctl instances list` will show it as unrecorded and `dcctl destroy` will guess.", err))
				}
			}

			return st, nil
		},
		// The pipeline runs after the cluster stage, and Finish after the pipeline
		// whatever it returned: the engine runs them in the order they are listed here.
		Pipeline: bootstrapPipeline(),
		Finish: func(ctx context.Context, con bootstrap.Console, st *bootstrap.State, runErr error) error {
			runErr = finishClaim(ctx, st, runErr)
			unwindLocalRecordWhenNothingWasWritten(con, opts, prior, runErr)
			if observe != nil {
				observe(st, runErr)
			}
			return runErr
		},
	}, doctorRunner(args[0], doctorOptsFor(bootstrapKubeContext, bootstrapCluster, bootstrapBuild)), nil
}

// bootstrapPipeline is the steps a bootstrap runs: bootstrap.NewDefaultPipeline, held in a
// variable so a test can run the command's stages with stand-ins for the cluster work.
// Production never reassigns it.
var bootstrapPipeline = bootstrap.NewDefaultPipeline

func resumeStreamRecovery(cmd *cobra.Command, args []string) error {
	if !experimentalStreamRestore() {
		return fmt.Errorf("stream recovery is disabled")
	}
	allowed := 1
	if cmd.Flags().Changed("kube-context") {
		allowed++
	}
	if cmd.Flags().NFlag() != allowed {
		return fmt.Errorf("--resume-recovery accepts only --kube-context")
	}
	if _, err := bootstrap.Get(args[0]); err != nil {
		return err
	}
	if err := bootstrap.ValidateInstanceName(args[1]); err != nil {
		return err
	}
	kubeContext := bootstrapKubeContext
	if kubeContext == "" {
		record, err := bootstrap.ReadInstanceRecord(args[1])
		if err == nil {
			kubeContext = record.KubeContext
		} else if !errors.Is(err, bootstrap.ErrNoInstanceRecord) {
			return err
		}
	}
	return bootstrap.ResumeStreamRecovery(cmd.Context(), kubeContext, args[1])
}

// objectStoreFlags are every flag that chooses the object store. A run that gave none of them
// and finds the instance already declared keeps the declared store.
var objectStoreFlags = []string{
	"object-store", "object-store-size", "object-store-storage-class", "object-store-access-mode",
	"object-store-s3-bucket", "object-store-s3-region", "object-store-s3-endpoint",
	"object-store-s3-path-style", "object-store-s3-credentials-secret",
}

// objectStoreFlagGiven says whether any object-store flag was set on this run.
func objectStoreFlagGiven(changed func(string) bool) bool {
	for _, f := range objectStoreFlags {
		if changed(f) {
			return true
		}
	}
	return false
}

// checkObjectStoreArgv judges the flag combination from argv alone, before a cluster is
// created for it. Only an explicit --object-store is judged here: without one the default
// depends on the cluster, which is not known yet, and is judged once it is.
func checkObjectStoreArgv(f bootstrap.ObjectStoreFlags) error {
	if f.Mode == "" {
		return nil
	}
	_, err := bootstrap.ResolveObjectStore(f, false)
	return err
}

// followClusterShape settles what this instance takes from the cluster it is built on,
// and refuses what the cluster cannot give it.
//
// 🔴 THE CLUSTER'S SHAPE IS NOT RESTATED HERE, IT IS CHECKED AGAINST. HA, compact sizing,
// monitoring and backups came from the install record (FollowInstall); what is left for a
// bootstrap to decide is whether its own requests fit them.
func followClusterShape(changed func(string) bool, st *bootstrap.State) error {
	if err := bootstrap.CheckSizeAgainstCluster(st); err != nil {
		return err
	}
	if err := bootstrap.CheckShardingAgainstCluster(st); err != nil {
		return err
	}
	if st.Compact {
		// A compact cluster publishes a footprint measured on the default profile, and a
		// larger profile deploys more than that number describes.
		if slices.Contains(profilesLargerThanDefault, st.Profile) {
			return fmt.Errorf("this cluster was installed --compact, which publishes a footprint "+
				"measured on the `default` profile, and profile %q deploys more than that. Use --profile "+
				"default (or a smaller profile: %s), or build it on a cluster installed without --compact",
				st.Profile, strings.Join(profilesSmallerThanDefault, ", "))
		}
		fmt.Printf("compact cluster: %s\n", bootstrap.CompactSummary())
		// Only what the default profile does not already run: the compact number covers that.
		var beyond []string
		if base, err := functionalarea.ResolveEnabled(string(functionalarea.ProfileDefault), nil); err == nil {
			for _, a := range st.EnableAreas {
				if !slices.Contains(base, functionalarea.FunctionalArea(a)) {
					beyond = append(beyond, a)
				}
			}
		}
		if len(beyond) > 0 {
			fmt.Printf("note: --enable-area adds %s beyond the compact-measured default; the printed footprint is a floor, not the total\n", strings.Join(beyond, ", "))
		}
	}
	if line := bootstrap.SizeSummary(st); line != "" {
		fmt.Println(line)
		for _, n := range bootstrap.SizeNotices(st) {
			fmt.Printf("note: %s\n", n)
		}
	}
	if line := bootstrap.ShardingSummary(st); line != "" {
		fmt.Println(line)
	}
	if st.HA {
		fmt.Printf("ha cluster: %s\n", bootstrap.HaSummary(true))
	}
	// 🔴 TLS NEEDS cert-manager, AND AN INSTALL WITHOUT IT HAS NONE TO GIVE. Serving
	// TLS there either fails the chart outright against a missing CRD or — with a
	// cluster issuer configured — succeeds and never issues the certificate.
	if st.Install != nil && !st.Install.Settings.CertManager {
		if changed("no-tls") && !st.NoTLS {
			return fmt.Errorf("--no-tls=false asks for TLS, but this cluster was installed without " +
				"cert-manager (--compact --no-tls), so nothing would issue the certificate. Re-install " +
				"the cluster with --compact --no-tls=false, or serve this instance over plain HTTP")
		}
		st.NoTLS = true
	}
	return nil
}

// unwindLocalRecordWhenNothingWasWritten puts the local record back after a refusal that
// makes it describe nothing.
//
// 🔴 THE QUESTION IS "DID THIS RUN WRITE ANYTHING TO THE CLUSTER", NOT "IS THIS
// ErrHostTaken". Every other way a bootstrap can fail may leave a cluster half-built,
// which MUST keep its record — the record is the only thing that can name the cluster to
// destroy, and it is written before the pipeline for exactly that reason. Widening this to
// "any error" would restore the orphan the record exists to prevent. Naming the
// discriminator after one of its members is how the list stopped tracking it once already:
// the comment here read "the one refusal that fires before anything is written" while two
// refusals already qualified, and a third was about to.
//
// 🔑 WHAT ENFORCES IT IS WHERE THE ERRORS COME FROM, NOT THIS LIST. Every type below is
// raised only by stepRefuseRebuild or stepCheckClusterSingletons, which run before
// any instance writes. TestTheSingletonStepRunsBeforeAnythingIsWritten
// holds both steps ahead of the declaration. The namespace refusal is raised
// in two places and only ONE of them is typed for that reason — see ErrNamespaceUnavailable;
// the store refusal is raised in one, and the late half of the same decision stays untyped
// for exactly that reason — see refuseAPreIsolationDatabase.
//
// It reports and moves on. The refusal is what the operator is about to read, and
// failing differently because the cleanup failed would replace a message they can act on
// with one they cannot.
func unwindLocalRecordWhenNothingWasWritten(con bootstrap.Console, opts bootstrap.Options, prior bootstrap.PriorLocalState, runErr error) {
	var hostTaken *bootstrap.ErrHostTaken
	var noBudget *bootstrap.ErrConnectionBudget
	var noNamespace *bootstrap.ErrNamespaceUnavailable
	var storeDisagrees *bootstrap.ErrStoreAndKeyDisagree
	var rebuildRefused *bootstrap.ErrRebuildRefused
	if opts.DryRun || !(errors.As(runErr, &hostTaken) || errors.As(runErr, &noBudget) ||
		errors.As(runErr, &noNamespace) || errors.As(runErr, &storeDisagrees) || errors.As(runErr, &rebuildRefused)) {
		return
	}
	removed, err := prior.Restore()
	if err != nil {
		con.Println(color.YellowString(
			"warning: could not undo the local record this run wrote for %q (%v).\n"+
				"  `dcctl instances list` will show it even though nothing was installed; "+
				"remove ~/.devicechain/instances/%s by hand.", opts.Instance, err, opts.Instance))
		return
	}
	if removed {
		con.Println(color.WhiteString(
			"Nothing was installed, so the local record for %q has been removed again.", opts.Instance))
	}
}

func init() {
	bootstrapCmd.Flags().BoolVar(&bootstrapRecoveryHold, "recovery-hold", false, "Prepare a held stream recovery target")
	bootstrapCmd.Flags().BoolVar(&bootstrapResumeRecovery, "resume-recovery", false, "Check the held recovery receipt")
	_ = bootstrapCmd.Flags().MarkHidden("recovery-hold")
	_ = bootstrapCmd.Flags().MarkHidden("resume-recovery")
	bootstrapCmd.Flags().StringVar(&bootstrapKubeContext, "kube-context", "", "build the instance on the cluster this context reaches, prepared with 'dcctl install --kube-context'")
	bootstrapCmd.Flags().StringVar(&bootstrapCluster, "cluster", bootstrap.DefaultClusterName, "local provider: the kind cluster 'dcctl install local' prepared")
	bootstrapCmd.Flags().StringVar(&bootstrapProfile, "profile", "", "configuration profile to apply")
	bootstrapCmd.Flags().BoolVar(&bootstrapDryRun, "dry-run", false, "print what would happen without applying changes")
	bootstrapCmd.Flags().BoolVarP(&bootstrapAssumeYes, "yes", "y", false, "assume yes for prompts")
	bootstrapCmd.Flags().BoolVar(&bootstrapSkipPreflight, "skip-preflight", false, "skip the local-system preflight checks")
	bootstrapCmd.Flags().StringVar(&bootstrapRegistry, "registry", "", "image registry to deploy from (default: published ghcr.io/devicechain-io, or localhost:5000 with --build)")
	bootstrapCmd.Flags().StringVar(&bootstrapVersion, "version", "", "image version/tag to deploy (default: the published release version, or 'dev' with --build)")
	bootstrapCmd.Flags().BoolVar(&bootstrapBuild, "build", false, "build images from source into a local registry (developer path; requires source + ko)")
	bootstrapCmd.Flags().StringVar(&bootstrapHost, "host", "", "ingress host to expose the instance on (default devicechain.local; use 'localhost' for a local cluster to skip the /etc/hosts edit)")
	bootstrapCmd.Flags().BoolVar(&bootstrapNoTLS, "no-tls", false, "serve plain HTTP instead of a self-signed cert (with --host localhost, a zero-config http://localhost/). On by default on a cluster installed without cert-manager, where --no-tls=false is refused")
	bootstrapCmd.Flags().BoolVar(&bootstrapAllowLegacyDb, "allow-legacy-db-removal", false,
		"proceed even though this cluster still runs the pre-CloudNativePG event-store "+
			"StatefulSet (dc-timescaledb-single). 🔴 This ASSERTS THAT YOU HAVE HANDLED THE DATA — "+
			"it is not a migration, nothing verifies it, and applying with it set destroys that "+
			"StatefulSet and brings up an empty database on the same hostname. Dump first, or use "+
			"it deliberately to discard a local instance")
	bootstrapCmd.Flags().BoolVar(&bootstrapDev, "dev", false, "local-developer preset: --build --host localhost --no-tls --yes, and implies --no-escrow (a zero-config http://localhost/ bring-up); rejects contradictory flags")

	bootstrapCmd.Flags().StringSliceVar(&bootstrapEnableAreas, "enable-area", nil, "additionally deploy a functional area on TOP of the profile (repeatable, e.g. --enable-area lwm2m-ingest --enable-area sparkplug-ingest). Composes with the cluster's --compact setting; validated against the area catalog (unknown area or unmet hard dependency fails before any cluster spin-up)")
	bootstrapCmd.Flags().StringArrayVar(&bootstrapValues, "values", nil, valuesUsage)
	bootstrapCmd.Flags().StringVar(&bootstrapSize, "size", "", sizeUsage)
	bootstrapCmd.Flags().StringVar(&bootstrapSharding, "sharding", "", shardingUsage)
	bootstrapCmd.Flags().BoolVar(&bootstrapMqttDeviceUplinks, "mqtt-device-uplinks", false, mqttDeviceUplinksUsage)
	bootstrapCmd.Flags().BoolVar(&bootstrapMqttFailClosed, "mqtt-fail-closed", false, mqttFailClosedUsage)
	bootstrapCmd.Flags().StringSliceVar(&bootstrapTrustedProxies, "trusted-proxies", nil, trustedProxiesUsage)
	bootstrapCmd.Flags().IntVar(&bootstrapBrokerMaxConnections, "broker-max-connections", 0, brokerMaxConnectionsUsage)
	bootstrapCmd.Flags().StringVar(&bootstrapMQTTExposure, "mqtt-exposure", "", mqttExposureUsage)
	bootstrapCmd.Flags().BoolVar(&bootstrapMQTTWebSocket, "mqtt-websocket", false, mqttWebSocketUsage)
	bootstrapCmd.Flags().StringVar(&bootstrapMQTTHost, "mqtt-host", "", mqttHostUsage)
	bootstrapCmd.Flags().StringSliceVar(&bootstrapDevAllowEgress, "dev-allow-egress", nil, devAllowEgressUsage)
	bootstrapCmd.Flags().StringVar(&bootstrapSparkplugSource, "sparkplug-source", "", sparkplugSourceUsage)
	bootstrapCmd.Flags().BoolVar(&bootstrapWithdrawSparkplug, "withdraw-sparkplug-sources", false, withdrawSparkplugUsage)
	bootstrapCmd.Flags().StringVar(&bootstrapLwm2mIdentities, "lwm2m-identities", "", lwm2mIdentitiesUsage)
	bootstrapCmd.Flags().BoolVar(&bootstrapWithdrawLwm2m, "withdraw-lwm2m-identities", false, withdrawLwm2mUsage)

	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.Mode, "object-store", "", "where the instance keeps tenant logos and update artifacts: none, filesystem (a volume the chart creates) or s3. Default: a small filesystem store on a cluster dcctl created, none on one it was pointed at with --kube-context. Fixed configuration, recorded on the instance and kept by 'dcctl upgrade'")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.Size, "object-store-size", "", "filesystem store: size of the volume, a Kubernetes quantity (default 5Gi, the chart default)")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.StorageClass, "object-store-storage-class", "", "filesystem store: StorageClass of the volume (default: the cluster's default class)")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.AccessMode, "object-store-access-mode", "", "filesystem store: ReadWriteOnce (default) or ReadWriteMany, which needs a storage class that supports it and is required when more than one pod shares the store")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.S3Bucket, "object-store-s3-bucket", "", "s3 store: the bucket (required with --object-store s3)")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.S3Region, "object-store-s3-region", "", "s3 store: the AWS region (required unless --object-store-s3-endpoint is set)")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.S3Endpoint, "object-store-s3-endpoint", "", "s3 store: the endpoint of an S3-compatible service such as MinIO (an http:// or https:// URL without credentials)")
	bootstrapCmd.Flags().BoolVar(&bootstrapObjectStore.S3PathStyle, "object-store-s3-path-style", false, "s3 store: address the bucket in the URL path, which MinIO and most S3-compatible services need")
	bootstrapCmd.Flags().StringVar(&bootstrapObjectStore.S3Credentials, "object-store-s3-credentials-secret", "", "s3 store: <namespace>/<name> of an EXISTING Secret with keys AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY, which dcctl copies into the instance's namespace. Never the key itself: no credential is accepted on the command line or written into the instance configuration. Omit to use the pods' own AWS identity, which exists only on a cloud cluster (refused on a cluster dcctl created)")
	bootstrapCmd.Flags().StringVar(&bootstrapEscrowFile, "escrow-file", "", "where to write the encrypted root-key escrow artifact (default ~/.devicechain/escrow/<instance>-rootkey.escrow). Refuses a path inside ~/.devicechain/instances/<instance>, which 'dcctl destroy' deletes")
	bootstrapCmd.Flags().StringVar(&bootstrapEscrowPassFile, "escrow-passphrase-file", "", "read the escrow passphrase from this file instead of $"+bootstrap.EscrowPassphraseEnv+" or an interactive prompt (trailing newline stripped)")
	bootstrapCmd.Flags().BoolVar(&bootstrapNoEscrow, "no-escrow", false, "do NOT escrow the secret-store root key. The key then exists only inside the cluster: losing the cluster makes every stored secret permanently unreadable, even from a database backup, because no DeviceChain backup contains etcd. For throwaway instances only; implied by --dev")
	bootstrapCmd.Flags().StringVar(&bootstrapRestoreRootKey, "restore-root-key", "", "disaster recovery: seed the instance's secret-store root key FROM this escrow artifact instead of minting a fresh one, so a rebuilt cluster can read secrets restored from a database backup. Needs the artifact's passphrase")

	// Database restore (ADR-028 / ADR-020 A2.5). These are REBUILD-time levers, not
	// repair levers — see RestorePlan. dcctl picks the path the recovered cluster
	// archives INTO by itself, and it is deliberately not a flag: it must stay put
	// across every later re-run, so it is read back off the live cluster rather than
	// re-derived from argv.
	bootstrapCmd.Flags().StringVar(&bootstrapRestoreTsdbFrom, "restore-tsdb-from", "",
		"disaster recovery: recover the EVENT store from this archive path (the serverName inside "+
			"the backup bucket, e.g. dc-tsdb) instead of initialising an empty database. "+
			"🔴 Only takes effect when the cluster is CREATED — recover by destroying the instance "+
			"and rebuilding it with this set, not by re-running against a live one. When the backups are in the "+
			"cluster's in-cluster object store, destroy with --keep-backups: a destroy without it deletes the "+
			"archive this reads")
	bootstrapCmd.Flags().StringVar(&bootstrapRestoreTsdbAt, "restore-tsdb-at", "",
		"stop the event store's recovery at this RFC3339 timestamp instead of replaying the whole "+
			"archive. For the disaster where the data was destroyed correctly — a mistaken delete — so "+
			"pick a moment strictly before the damage. Needs --restore-tsdb-from")

	rootCmd.AddCommand(bootstrapCmd)
}

// finishBootstrapPhase is the seam finishClaim records the outcome through.
var finishBootstrapPhase = bootstrap.FinishBootstrapPhase

// finishClaim records how the run ended, gives the cluster lock back, and returns
// what the command reports: the run's own error when it failed, and otherwise the
// one error recording the outcome can produce — a run that ended well over an
// instance whose first bootstrap had not finished, and could not record that it now
// has (bootstrap.FinishBootstrapPhase). That instance is live, and until the record
// is gone a later bootstrap would be let through over it, so the command must not
// report success; the error names the remedy.
//
// 🔴 IT RUNS ON A CONTEXT THAT CANNOT BE CANCELLED, deliberately. The run's own
// context is what Ctrl+C cancels, and Ctrl+C is precisely the case where giving
// the lock back matters most — a stranded lock makes the next operator wait out a
// full lease duration and type a holder identity back to recover from a keystroke.
// Cleanup that only runs on the happy path is cleanup for the case that did not
// need it.
//
// 🔴 A FENCED RUN WRITES NOTHING. Once the claim is lost, the declaration belongs
// to whoever reclaimed it, and stamping Failed on it would overwrite the phase of
// a bootstrap that is running right now and doing fine. The check is asked of the
// API server, not remembered — "Wait for readiness" runs without a fence — and it
// lives in the shared stamp (recordRunEnded), with upgrade's. Release is still
// called, and it is a no-op by its own precondition check.
func finishClaim(ctx context.Context, st *bootstrap.State, runErr error) error {
	if st.Claim == nil {
		return runErr
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()

	finishErr := finishBootstrapPhase(cleanup, st, runErr)
	st.Claim.Release(cleanup)
	if runErr != nil {
		return runErr
	}
	return finishErr
}

// devAllowEgressUsage is the help for --dev-allow-egress on bootstrap and upgrade.
const devAllowEgressUsage = "DEVELOPMENT ONLY, local clusters only (kind, minikube, k3d, docker-desktop, rancher-desktop): let tenant webhooks and connectors reach these private destinations (IP addresses or CIDRs, repeatable or comma-separated), for example a service on your own machine or LAN. Recorded on the instance so every upgrade keeps it, shown by 'dcctl instances', and logged as a warning by every service that uses it. The cloud metadata addresses, loopback, link-local and multicast stay blocked whatever you list. 'none' removes it. Refused on any other cluster"

const mqttWebSocketUsage = "serve MQTT over WebSocket at wss://HOST/mqtt (Preview). Requires an HTTPS Gateway and a full DNS name. Off by default. Omit to keep the recorded choice or use =false to turn it off. Changes require infrastructure"

// mqttExposureUsage and mqttHostUsage are the help for --mqtt-exposure and --mqtt-host on bootstrap and upgrade.
const (
	mqttExposureUsage = "how devices OUTSIDE the cluster reach the MQTT broker: gateway (a TLSRoute in Passthrough mode on the instance's Gateway, TCP 8883, routed by SNI; needs 'dcctl install local --mqtt-gateway' once for the cluster), loadbalancer (a LoadBalancer Service for 8883 straight to the broker, for a cluster without Gateway API) or none (turns it off). Off by default. An upgrade keeps the recorded mode if you omit this flag. " +
		"The broker terminates TLS itself and plaintext MQTT is never exposed. For gateway or loadbalancer, set --mqtt-host unless 'dcctl upgrade' can reuse the recorded host. Omit --mqtt-host with none"
	mqttHostUsage = "the DNS name devices dial for --mqtt-exposure (for example mqtt.example.com): the Gateway routes by it and it is added to the broker's certificate. One per instance. Point its DNS at the ingress controller's address (gateway) or the <broker>-mqtt-lb Service's (loadbalancer)"
)

// brokerMaxConnectionsUsage is the help for --broker-max-connections on bootstrap and upgrade.
const brokerMaxConnectionsUsage = "cap the platform broker's simultaneous client connections (nats-server max_connections), devices and platform clients alike. " +
	"It bounds a connection flood against the MQTT port when that is exposed (--mqtt-exposure): every connection costs a TLS handshake and, for a device, an authentication round trip. " +
	"Size it above your fleet with headroom for a reconnect storm; devices past it are refused. 0 returns to the server's own limit, which is also what an instance that never set it has. " +
	"Recorded on the instance and kept by 'dcctl upgrade' when the flag is omitted"

// mqttGatewayFlag reads --mqtt-gateway off a command's flag set: nil when it was not given.
func mqttGatewayFlag(given, value bool) *bool {
	if !given {
		return nil
	}
	v := value
	return &v
}

// mqttFailClosedUsage is the help for --mqtt-fail-closed on bootstrap and upgrade.
const mqttFailClosedUsage = "make a QoS 1 PUBACK from the MQTT gateway mean the platform holds the message (infrastructure.nats.mqttFailClosed). " +
	"The trade: a QoS 1 publish is REFUSED (no PUBACK, connection closed, the device resends) while the broker's MQTT message store has no leader, " +
	"instead of being acknowledged and possibly lost, and the ingest ceiling is lower, so size the instance below it. " +
	"It covers QoS 1 only, and its guarantee is stated for a replicated broker (a cluster installed with --ha). " +
	"--mqtt-fail-closed=false turns it off again. Fixed configuration, recorded on the instance and kept by 'dcctl upgrade' when the flag is omitted; " +
	"not giving the flag leaves the platform default"

// valuesUsage is the help for --values on bootstrap and upgrade.
const valuesUsage = "a YAML file of operator tuning (replica counts, resources, an area's own configuration), merged over the values dcctl computes (repeatable; later files win). " +
	"The overlay is recorded on the instance, so 'dcctl upgrade' keeps applying it; on upgrade, --values REPLACES the recorded overlay. " +
	"Only tunable values are accepted: a key dcctl owns (images, credentials, endpoints, ingress host and TLS, the area set) is refused, naming it, before anything changes"

// lwm2mIdentitiesUsage is the help text of --lwm2m-identities on both verbs.
const lwm2mIdentitiesUsage = "path to a JSON file of LwM2M DTLS credentials to provision: [{identity, psk(base64) or certificateSha256(hex), tenant, externalId, deviceTypeToken, autoRegister}]. " +
	"The identities bind each credential to lwm2m-ingest; the pre-shared keys are written by dcctl into a Secret of its own, " +
	"dci-<instance>-lwm2m-identities, OUTSIDE the Helm release: the release records only the Secret's name and a version stamp, never a key. " +
	"The identities are kept by every later upgrade, and a run given the file again replaces them and rewrites the Secret (a rotation). " +
	"Implies --enable-area lwm2m-ingest on a bootstrap (on an upgrade the area must already run). Validated up front (short PSK / missing tenancy fails before any cluster). " +
	"A bootstrap over an instance that has identities, given none, is refused unless --withdraw-lwm2m-identities is given"

// withdrawLwm2mUsage is the help text of --withdraw-lwm2m-identities on both verbs.
const withdrawLwm2mUsage = "remove the instance's LwM2M identities and the Secret holding their pre-shared keys. " +
	"Not combinable with --lwm2m-identities"

// sparkplugSourceUsage is the help text of --sparkplug-source on both verbs.
const sparkplugSourceUsage = "path to a YAML or JSON file of Sparkplug sources to connect: a list of " +
	"{tenant, hostId, broker{url, username, password | passwordFile | passwordSecretRef{name, key}}, groups, deviceTypeToken, autoRegister, commands{enabled, hostRole, writableMetrics, ...}}. " +
	"Each source is one Host Application connection out to a customer broker, bound to one tenant. The broker password is written by dcctl into a Secret of its own, " +
	"dci-<instance>-sparkplug-broker, OUTSIDE the Helm release: the release records only the Secret's name and a salted digest, never the password " +
	"(or name a Secret you manage yourself with passwordSecretRef, which dcctl neither reads nor writes). The sources are kept by every later upgrade. " +
	"Implies --enable-area sparkplug-ingest on a bootstrap (on an upgrade the area must already run). Validated up front. " +
	"A bootstrap over an instance that has sources, given none, is refused unless --withdraw-sparkplug-sources is given"

// withdrawSparkplugUsage is the help text of --withdraw-sparkplug-sources on both verbs.
const withdrawSparkplugUsage = "remove the instance's Sparkplug sources and the Secret holding their broker passwords. " +
	"Not combinable with --sparkplug-source"

// mqttDeviceUplinksUsage is shared by bootstrap and upgrade.
const mqttDeviceUplinksUsage = "let a device publish its own payload to its raw-payload MQTT topic for the decoder on its device type's profile (infrastructure.nats.mqttDeviceUplinks). " +
	"Off by default; turn it on only after every event-sources and device-management replica runs a release that knows the topic, in an upgrade of its own. " +
	"=false turns it off; a connected device keeps its grant until it reconnects or its session token expires. " +
	"Recorded on the instance and kept by upgrade when omitted"
