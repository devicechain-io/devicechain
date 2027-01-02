// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// Upgrade command flags.
var (
	upgradeKubeContext string
	upgradeRegistry    string
	upgradeVersion     string
	upgradeDryRun      bool
	upgradeAssumeYes   bool
	upgradeEscrowFile  string
	upgradeEscrowPass  string
	upgradeSkipInfra   bool

	upgradeAcceptMajorPause       bool
	upgradeAllowEnvelopeDowngrade bool
	upgradeAllowSkippedMinor      bool

	upgradeMqttFailClosed    bool
	upgradeMqttDeviceUplinks bool
	// upgradeFailedReplay is --failed-event-replay; upgradeFailedReplayChoice is nil when omitted.
	upgradeFailedReplay       bool
	upgradeFailedReplayChoice *bool
	upgradeTrustedProxies     []string
	upgradeMQTTExposure       string
	upgradeMQTTWebSocket      bool
	upgradeMQTTHost           string
	// upgradeDevAllowEgress is --dev-allow-egress; upgradeDevAllowEgressList its parsed form.
	upgradeDevAllowEgress     []string
	upgradeDevAllowEgressList []string

	upgradeBrokerMaxConnections      int
	upgradeBrokerMaxConnectionsGiven bool
	upgradeEventStoreMaxWAL          int
	upgradeEventStoreMaxWALGiven     bool
	upgradeEventStoreCheckpoint      string
	upgradeEventStoreCheckpointGiven bool

	upgradeLwm2mIdentities   string
	upgradeWithdrawLwm2m     bool
	upgradeLwm2mIdentityList []bootstrap.Lwm2mIdentity
	upgradeSparkplugSource   string
	upgradeWithdrawSparkplug bool
	// upgradeSparkplugSources is the file above, parsed and validated by RunE.
	upgradeSparkplugSources []bootstrap.SparkplugSource

	upgradeValues      []string
	upgradeResetValues bool

	upgradeIngressController string
	upgradeDropLegacyIngress bool

	// upgradeAlerts holds the alert-routing flags; upgradeAlertRequest is what RunE settled
	// them to (files read, request validated), which upgradeOptions copies.
	upgradeAlerts       alertFlags
	upgradeAlertRequest bootstrap.AlertRoutingRequest
)

const failedReplayUsage = "let members with device:write on the whole tenant replay failed events (Preview). Off by default. Switching it on or off stops device-management and " +
	"event-management together: devices keep sending and their messages wait, but Console calls to these services and new device sign-ins fail for about 1 to 2 minutes. " +
	"Only events that fail after the switch can be replayed. =false turns it off. Recorded on the instance and kept by upgrade when omitted"

const (
	ingressControllerUsage = "which front end serves the instance's host: gateway (a Gateway API Gateway and HTTPRoutes, served by Traefik) or auto, which also selects gateway. nginx was removed in v2.0: this release's chart renders no Ingress objects for ingress-nginx, and the flag refuses it, naming gateway as its replacement"
	dropLegacyIngressUsage = "drop the instance's Ingress objects after you move DNS to Traefik. A DNS warning does not block removal. The Gateway must serve the host and any required certificate must be Ready. Run this before 'dcctl install --remove-legacy-ingress'"
)

const (
	eventStoreMaxWALUsage     = "set the event store's max_wal_size, in MiB (at least 64). An upgrade derives it as a fifth of the event store volume, never below 1024, so a store close to full can keep the previous allowance with 1024. 0 returns to the derived value. Applied now and kept by later upgrades when the flag is omitted (recorded beside the instance's infrastructure state on this machine). Reload-only: the event store does not restart"
	eventStoreCheckpointUsage = "set the event store's checkpoint_timeout, a Postgres time such as 15min (between 30s and 1d; default 15min). An empty value returns to the default. Applied now and kept by later upgrades when the flag is omitted (recorded beside the instance's infrastructure state on this machine). Reload-only: the event store does not restart"
)

// eventStoreIntFlag and eventStoreStringFlag turn a flag's (given, value) pair into the pointer
// the options carry: nil is "keep what the instance has".
func eventStoreIntFlag(given bool, v int) *int {
	if !given {
		return nil
	}
	return &v
}

func eventStoreStringFlag(given bool, v string) *string {
	if !given {
		return nil
	}
	return &v
}

// upgradeOptions is the UpgradeOptions the upgrade flags describe, split out of RunE so
// the copy of each flag into its field can be tested.
func upgradeOptions(instance string, mqttFailClosed, mqttDeviceUplinks *bool, valuesOverlay map[string]interface{}) bootstrap.UpgradeOptions {
	return bootstrap.UpgradeOptions{
		Options: bootstrap.Options{
			Instance:      instance,
			KubeContext:   upgradeKubeContext,
			DryRun:        upgradeDryRun,
			AssumeYes:     upgradeAssumeYes,
			ImageRegistry: upgradeRegistry,
			ImageVersion:  upgradeVersion,

			MqttFailClosed:    mqttFailClosed,
			MqttDeviceUplinks: mqttDeviceUplinks,
			TrustedProxies:    upgradeTrustedProxies,

			MQTTExposure:      upgradeMQTTExposure,
			MQTTHost:          upgradeMQTTHost,
			DevAllowEgress:    upgradeDevAllowEgressList,
			FailedEventReplay: upgradeFailedReplayChoice,

			BrokerMaxConnections: bootstrap.BrokerMaxConnectionsFromFlag(upgradeBrokerMaxConnectionsGiven, upgradeBrokerMaxConnections),
			ValuesOverlay:        valuesOverlay,

			EventStoreMaxWALMiB:         eventStoreIntFlag(upgradeEventStoreMaxWALGiven, upgradeEventStoreMaxWAL),
			EventStoreCheckpointTimeout: eventStoreStringFlag(upgradeEventStoreCheckpointGiven, upgradeEventStoreCheckpoint),

			IngressController: upgradeIngressController,
			DropLegacyIngress: upgradeDropLegacyIngress,
			ResetValues:       upgradeResetValues,

			Lwm2mIdentities:          upgradeLwm2mIdentityList,
			WithdrawLwm2mIdentities:  upgradeWithdrawLwm2m,
			SparkplugSources:         upgradeSparkplugSources,
			WithdrawSparkplugSources: upgradeWithdrawSparkplug,
		},
		AcceptMajorPause:     upgradeAcceptMajorPause,
		EscrowFile:           upgradeEscrowFile,
		EscrowPassphraseFile: upgradeEscrowPass,
		DcctlVersion:         Version,
		SkipInfrastructure:   upgradeSkipInfra,

		AllowEnvelopeDowngrade: upgradeAllowEnvelopeDowngrade,
		AllowSkippedMinor:      upgradeAllowSkippedMinor,
		AlertRouting:           upgradeAlertRequest,
	}
}

// upgradeCmd moves a live instance onto a release's version. It began as the half of
// an upgrade `helm upgrade` could not reach — the operator is not in the chart — and
// it is now the whole of it, because once dcctl owns the configuration document the
// chart no longer renders one for `helm upgrade` to move.
var upgradeCmd = &cobra.Command{
	Use:   "upgrade <provider> <instance>",
	Short: "Move a live instance onto a released version",
	Long: `Upgrades an existing instance: its message broker and event store, applied
from this release's OpenTofu configuration; the configuration document its
services read; and the Helm release that runs them.

For a new instance, use 'dcctl install' and 'dcctl bootstrap' or their terminal UI.
Install guide: https://docs.devicechain.io/deployment/bootstrap

If you already installed the instance directly with Helm, follow the upgrade
procedure for existing Helm installations:
https://docs.devicechain.io/deployment/releases-and-upgrades#chart-only-upgrade

A DeviceChain release is one version across the service images, the Helm chart,
the operator and dcctl — but this command moves ONE INSTANCE, not the cluster.
The operator and its CRDs are cluster-scoped: there is one copy, shared by every
instance on the cluster. Moving them is 'dcctl install', so that a cluster-wide
change happens when somebody asks for one, rather than as a side effect of
upgrading whichever instance came first.

So an upgrade is two commands, in this order:

  dcctl install <provider> --version <tag>     # once, moves the cluster
  dcctl upgrade <provider> <instance> --version <tag>   # per instance

This command checks the cluster's operator and never moves it. It REFUSES when the
cluster has no operator, or has one identifiably from another release, naming the
install command that fixes it. An operator installed by hand carries no identity,
and dcctl cannot tell that apart from one an older dcctl overwrote, so that one check
lets it through with a note rather than refusing; the install check below still applies.

It also REFUSES, before anything is written, when the cluster-level install is older than
this dcctl, or cannot be shown to be current for it: the operator's definitions can stay
the same across a release while its controller changes, so the check reads the install
record in the cluster, which names the dcctl that last finished 'dcctl install'. A
cluster with no usable record (an install that never finished, or never ran) is refused
until 'dcctl install' has run. A re-run at the same version satisfies this install check,
as does a cluster installed by a newer dcctl; the instance version checks below still apply.
A dcctl built from source is not compared against the install record. From
this release, a flag-less upgrade with a newer patch dcctl needs 'dcctl install' first.

An explicit release tag for '--version' must match this dcctl's own release.
The same holds for 'dcctl install --version'. An OLDER release is refused. This dcctl would
plan its own release's chart and infrastructure configuration around images that have never
seen them. There is no downgrade (see
https://docs.devicechain.io/deployment/versioning-policy#upgrade-paths). An upgrade to
a release older than the one the instance is declared at is refused, whichever dcctl
runs it. A NEWER release is refused too, and installing it with
this dcctl would not help, because the install record names the dcctl that ran the
install, not the --version it was given: get the dcctl of the newer release, run
'dcctl install' with it, then upgrade. A release tag (v1.4.0, v1.4.0-rc.1) is that
release on any registry, a mirror included, so these checks apply to it there too; any
other tag on a registry of your own (--registry), such as a local build's, skips
the release comparison. A v2 dcctl still requires its own published version and registry.
If the instance declares an older version, pass --version with this dcctl's release.

A flag-less upgrade is refused when the instance is declared at a release newer than this
dcctl, and when it would replace images pinned by digest with tags. This happens when
the instance's release pins images of a release other than the declared one (an upgrade
that did not finish), or its broker is pinned and the instance's release is missing.
Images pinned to the declared release itself are kept. To repair an older pinned release
without changing versions, use that release's dcctl.

The upgrade reads back and keeps the database passwords, the broker's authority and
per-service logins, the cross-service secret and the secret-store root key.
A version change here cannot become a credential change for any of them.

The upgrade can replace the broker's certificate and private key. It can create missing
credentials that areas use to obtain service tokens. When MQTT 5 Preview is active, it can
create missing Preview logins. On older instances the first upgrade mints the device
authentication callout's encryption key, the login of the broker's identity account
and the per-service broker logins, once each.

Even with MQTT 5 Preview off, dcctl upgrade checks broker configuration, Secrets,
Helm history and workloads for Preview state. If a required read fails, the upgrade
stops before making changes. Restore access to the resource named in the error and retry.

The upgrade removes credentials you explicitly withdraw. It also retires the shared
message broker login of an instance upgraded from a release that had one. The upgrade
that gives every area a login of its own keeps the shared one, so pods that have not
restarted yet stay connected. Run the upgrade once more. When every area already runs
its own login, it drops the shared login from the broker and from the instance
configuration. The closing summary says which phase ran. A new instance never has the
shared login. Once it is gone, rolling back across this release is not supported.
Run the newer upgrade again.

It does not change an instance's shape. The profile, topology and functional
areas come from the instance's own declaration, which is what 'dcctl bootstrap'
recorded. Use it to move versions, not to reconfigure.

The fail-closed MQTT acknowledgement is the other: '--mqtt-fail-closed' (or
'--mqtt-fail-closed=false') sets it on a live instance, and the declaration records the
choice. A plain upgrade with no flag keeps whatever was recorded, so an instance built
with it stays on, and one told off stays off.

The instance is served by a Gateway and HTTPRoutes (Traefik). This release's chart renders no
Ingress objects for ingress-nginx. If the instance still has them and lacks a Gateway, the
upgrade refuses before applying anything. Follow the steps it prints with a v1.18 dcctl.
'--ingress-controller nginx' was removed for the same reason. 'gateway' and 'auto' remain.
Move DNS to Traefik before using '--drop-legacy-ingress' (DEPRECATED) to drop the instance's
Ingress objects. A DNS warning does not stop removal. The Gateway must serve the host and
any required certificate must be Ready. Once every instance has moved, run
'dcctl install --remove-legacy-ingress' (also DEPRECATED) to remove DeviceChain's ingress-nginx.
Other Ingress objects it serves block removal except ACME solvers and cluster-managed Grafana.
Any required Gateway certificates must be usable.

LwM2M identities ('--lwm2m-identities <file>') are kept the same way. The pre-shared keys are not in the Helm
release: dcctl writes them into a Secret of its own, dci-<instance>-lwm2m-identities, which the upgrade leaves
alone, and '--withdraw-lwm2m-identities' removes both. An instance built before the keys moved out of the release is
migrated by its first upgrade: the keys are copied into the new Secret before the release changes, and Helm then
removes the chart-rendered one. Helm's earlier revisions still hold the old values, so rotate the keys afterwards
(give '--lwm2m-identities' with new keys) if those revisions matter to you.

A Sparkplug source ('--sparkplug-source <file>') is carried the same way as the tuning below: the
sources stay on the instance through every later upgrade, and a run given the file again replaces
them. The broker password is not in the Helm release: dcctl writes it into a Secret of its own,
which the upgrade leaves alone, and '--withdraw-sparkplug-sources' removes both. The area must already be enabled
('dcctl enable-area ... sparkplug-ingest'); a bootstrap with the flag enables it.

Operator tuning is the exception, and it is carried: a values overlay given to
'dcctl bootstrap --values' or to this command is recorded on the instance and applied
again by every later upgrade. '--values <file>' replaces the recorded overlay,
'--reset-values' removes it, and --dry-run prints what would change in it.

The broker and event store are applied from this machine's OpenTofu state for the
instance, in ~/.devicechain/instances/<instance>/, so the upgrade needs 'tofu' on
PATH and runs where the instance was bootstrapped. It plans first, prints what
changes, and REFUSES to apply if this machine has no state for the instance or the plan
would delete or replace a managed resource other than a terraform_data check.
It also REFUSES to shorten the event store's recovery window or drop an analytics
reader unless you declare the change in a setting the upgrade uses. Volume sizes are kept.
NATS servers restart one at a time under --ha. Without it the single server restarts
and the broker is unavailable meanwhile. The upgrade waits for both to be healthy before it moves
the services. Set OpenTofu values in terraform.tfvars or *.auto.tfvars beside the state
(~/.devicechain/instances/<instance>/infra/instance/). You can also use their .json
forms or TF_VAR_<name> environment variables. Values dcctl passes with -var take priority.
The event store has flags for WAL and checkpoint timing. An upgrade derives
max_wal_size as a fifth of the event store volume (up from Postgres's 1 GiB on an existing
store), says so when it rises, and warns when the volume has less free space than that.
'--event-store-max-wal-mib 1024' keeps the previous allowance, and
'--event-store-checkpoint-timeout' sets the checkpoint cadence; later upgrades keep both.
--skip-infrastructure skips the OpenTofu apply for the broker and event store and says so.
Renewing the broker certificate can still restart the broker. If MQTT is exposed, omit
this flag or close the exposure first with --mqtt-exposure none.

  # From v2.0.0, use v2.1.0 dcctl and its published registry
  # Run 'dcctl install local' with the cluster's settings, then preview the plan
  dcctl upgrade local devicechain --version v2.1.0 --dry-run

  # Move the instance onto the published release
  dcctl upgrade local devicechain --version v2.1.0

  # With MQTT closed, skip the broker and event store apply (the broker may still restart)
  dcctl upgrade local devicechain --version v2.1.0 --skip-infrastructure

  # Tune the instance; later upgrades keep applying it without --values
  dcctl upgrade local devicechain --values tuning.yaml

  # Keep the event store's previous 1 GiB WAL allowance (a nearly full volume)
  dcctl upgrade local devicechain --event-store-max-wal-mib 1024

  # Connect a Sparkplug broker (the file is kept: later upgrades carry it)
  dcctl upgrade local devicechain --sparkplug-source sources.yaml

  # Turn the fail-closed MQTT acknowledgement on (kept by later upgrades), or back off
  dcctl upgrade local devicechain --mqtt-fail-closed
  dcctl upgrade local devicechain --mqtt-fail-closed=false`,
	Example: `  dcctl upgrade local my-instance --dry-run
  dcctl upgrade local my-instance
  # name the cluster explicitly; it must be the one recorded at bootstrap
  dcctl upgrade local prod --kube-context prod`,
	Args: cobra.ExactArgs(2),
	RunE: func(cmd *cobra.Command, args []string) error {
		// The provider is resolved rather than ignored: it is validated here, so a
		// typo fails against the argument instead of against a real cluster derived
		// from it, and the run reports which environment it believes it is acting on.
		provider, err := bootstrap.Get(args[0])
		if err != nil {
			return err
		}
		if err := bootstrap.ValidateFrontEnd(upgradeIngressController); err != nil {
			return err
		}
		alertRequest, err := upgradeAlerts.request()
		if err != nil {
			return err
		}
		upgradeAlertRequest = alertRequest
		mqttFailClosed := mqttFailClosedFlag(cmd.Flags().Changed, upgradeMqttFailClosed)
		upgradeBrokerMaxConnectionsGiven = cmd.Flags().Changed("broker-max-connections")
		upgradeEventStoreMaxWALGiven = cmd.Flags().Changed("event-store-max-wal-mib")
		upgradeEventStoreCheckpointGiven = cmd.Flags().Changed("event-store-checkpoint-timeout")
		if err := bootstrap.CheckMQTTExposureFlagsForUpgrade(upgradeMQTTExposure, upgradeMQTTHost); err != nil {
			return err
		}
		upgradeDevAllowEgressList = nil
		if cmd.Flags().Changed("dev-allow-egress") {
			if upgradeDevAllowEgressList, err = bootstrap.ParseDevAllowEgress(upgradeDevAllowEgress); err != nil {
				return err
			}
			if upgradeDevAllowEgressList == nil {
				return fmt.Errorf("--dev-allow-egress needs an IP address, a CIDR or 'none'")
			}
			if err := bootstrap.CheckDevAllowEgressContext(upgradeKubeContext, upgradeDevAllowEgressList); err != nil {
				return err
			}
		}
		if upgradeResetValues && len(upgradeValues) > 0 {
			return fmt.Errorf("--values replaces the recorded overlay and --reset-values removes it; give one")
		}
		var valuesOverlay map[string]interface{}
		if len(upgradeValues) > 0 {
			if valuesOverlay, err = bootstrap.LoadValuesOverlay(upgradeValues); err != nil {
				return err
			}
		}
		if upgradeLwm2mIdentityList, err = bootstrap.ParseLwm2mIdentities(upgradeLwm2mIdentities); err != nil {
			return fmt.Errorf("--lwm2m-identities: %w", err)
		}
		if err := bootstrap.CheckLwm2mFlags(upgradeLwm2mIdentityList, upgradeWithdrawLwm2m); err != nil {
			return err
		}
		if upgradeSparkplugSources, err = bootstrap.ParseSparkplugSources(upgradeSparkplugSource); err != nil {
			return fmt.Errorf("--sparkplug-source: %w", err)
		}
		if err := bootstrap.CheckSparkplugFlags(upgradeSparkplugSources, upgradeWithdrawSparkplug); err != nil {
			return err
		}
		upgradeFailedReplayChoice = bootstrap.MqttDeviceUplinksFromFlag(cmd.Flags().Changed("failed-event-replay"), upgradeFailedReplay)
		opts := upgradeOptions(args[1], mqttFailClosed, mqttDeviceUplinksFlag(cmd.Flags().Changed, upgradeMqttDeviceUplinks), valuesOverlay)
		opts.MQTTWebSocket = mqttGatewayFlag(cmd.Flags().Changed("mqtt-websocket"), upgradeMQTTWebSocket)
		return bootstrap.Upgrade(cmd.Context(), provider, opts)
	},
	SilenceUsage: true,
}

func init() {
	upgradeCmd.Flags().StringVar(&upgradeKubeContext, "kube-context", "", "kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)")
	upgradeCmd.Flags().StringVar(&upgradeRegistry, "registry", "", "image registry to pull from (default: the instance's declared registry)")
	upgradeCmd.Flags().StringVar(&upgradeVersion, "version", "", "target version (default: the instance's declared version). A v2 build requires its own release tag")
	upgradeCmd.Flags().BoolVar(&upgradeDryRun, "dry-run", false, "print what would happen without changing anything")
	upgradeCmd.Flags().BoolVar(&upgradeAcceptMajorPause, "accept-major-pause", false, "accept the planned service pause when upgrading from v1.18 to v2.0")
	upgradeCmd.Flags().BoolVarP(&upgradeAssumeYes, "yes", "y", false, "accepted for scripts shared with install and bootstrap. The planned pause still prompts unless you use --accept-major-pause or --dry-run")
	upgradeCmd.Flags().StringVar(&upgradeEscrowFile, "escrow-file", "", "where this instance's root-key escrow artifact lives (default ~/.devicechain/escrow/<instance>-rootkey.escrow). The upgrade checks it still protects the key the instance is running on")
	upgradeCmd.Flags().BoolVar(&upgradeSkipInfra, "skip-infrastructure", false, "skip the broker and event store OpenTofu apply (refused while MQTT is exposed)")
	upgradeCmd.Flags().BoolVar(&upgradeAllowEnvelopeDowngrade, "allow-envelope-downgrade", false, "move to a release below the first one that reads event envelopes even though the streams may still hold one: a service on such a release dead-letters an envelope and the events in it are lost to that service")
	upgradeCmd.Flags().BoolVar(&upgradeAllowSkippedMinor, "allow-skipped-minor", false, "UNSUPPORTED: move more than one minor release ahead of the version the instance's workloads run. Skipping a minor is untested, and this never disables a protection the database enforces")
	upgradeCmd.Flags().StringArrayVar(&upgradeValues, "values", nil, valuesUsage)
	upgradeCmd.Flags().StringVar(&upgradeLwm2mIdentities, "lwm2m-identities", "", lwm2mIdentitiesUsage)
	upgradeCmd.Flags().BoolVar(&upgradeWithdrawLwm2m, "withdraw-lwm2m-identities", false, withdrawLwm2mUsage)
	upgradeCmd.Flags().StringVar(&upgradeSparkplugSource, "sparkplug-source", "", sparkplugSourceUsage)
	upgradeCmd.Flags().BoolVar(&upgradeWithdrawSparkplug, "withdraw-sparkplug-sources", false, withdrawSparkplugUsage)
	upgradeCmd.Flags().BoolVar(&upgradeMqttDeviceUplinks, "mqtt-device-uplinks", false, mqttDeviceUplinksUsage)
	upgradeCmd.Flags().BoolVar(&upgradeFailedReplay, "failed-event-replay", false, failedReplayUsage)
	upgradeCmd.Flags().BoolVar(&upgradeMqttFailClosed, "mqtt-fail-closed", false, mqttFailClosedUsage)
	upgradeCmd.Flags().StringSliceVar(&upgradeTrustedProxies, "trusted-proxies", nil, trustedProxiesUsage)
	upgradeCmd.Flags().IntVar(&upgradeBrokerMaxConnections, "broker-max-connections", 0, brokerMaxConnectionsUsage)
	upgradeCmd.Flags().IntVar(&upgradeEventStoreMaxWAL, "event-store-max-wal-mib", 0, eventStoreMaxWALUsage)
	upgradeCmd.Flags().StringVar(&upgradeEventStoreCheckpoint, "event-store-checkpoint-timeout", "", eventStoreCheckpointUsage)
	upgradeCmd.Flags().StringVar(&upgradeMQTTExposure, "mqtt-exposure", "", mqttExposureUsage)
	upgradeCmd.Flags().BoolVar(&upgradeMQTTWebSocket, "mqtt-websocket", false, mqttWebSocketUsage)
	upgradeCmd.Flags().StringVar(&upgradeMQTTHost, "mqtt-host", "", mqttHostUsage)
	upgradeCmd.Flags().StringSliceVar(&upgradeDevAllowEgress, "dev-allow-egress", nil, devAllowEgressUsage)
	upgradeCmd.Flags().StringVar(&upgradeIngressController, "ingress-controller", "", ingressControllerUsage)
	upgradeCmd.Flags().BoolVar(&upgradeDropLegacyIngress, "drop-legacy-ingress", false, dropLegacyIngressUsage)
	markDeprecatedVisible(upgradeCmd, "drop-legacy-ingress", deprecatedCutoverFlag)
	upgradeAlerts.register(upgradeCmd)
	upgradeCmd.Flags().BoolVar(&upgradeResetValues, "reset-values", false, "remove the tuning overlay recorded on the instance: it returns to the values dcctl computes. Cannot be combined with --values")
	upgradeCmd.Flags().StringVar(&upgradeEscrowPass, "escrow-passphrase-file", "", "read the escrow passphrase from this file (or $"+bootstrap.EscrowPassphraseEnv+"). Needed to write a missing escrow or open an existing one; without it, only the cleartext header is checked")

	rootCmd.AddCommand(upgradeCmd)
}

// deprecatedCutoverFlag is the deprecation notice of the two flags that finish a cutover off
// ingress-nginx. They keep working exactly as before; a later major may remove them.
const deprecatedCutoverFlag = "kept so a cutover off ingress-nginx can be finished; it may be removed in a later major"

// markDeprecatedVisible records the flag as deprecated (pflag prints the notice when it is used
// and the command tree carries it) and keeps it in the help: pflag hides a deprecated flag, and
// an operator who must run it needs to find it.
func markDeprecatedVisible(cmd *cobra.Command, name, message string) {
	if err := cmd.Flags().MarkDeprecated(name, message); err != nil {
		panic(err)
	}
	cmd.Flags().Lookup(name).Hidden = false
}
