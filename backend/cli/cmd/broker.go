// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

var (
	brokerPermissionsAffinity       bool
	brokerPermissionsResolvedGroups int
)

var (
	brokerReconcileKubeContext string
	brokerReconcileAllowShrink bool
	brokerRebalanceKubeContext string
	brokerPermissionsInstance  string
	brokerPermissionsProfile   string
	brokerPermissionsAreas     []string
	brokerPermissionsShared    bool
	brokerPermissionsReplay    bool
	brokerFactsKubeContext     string
	brokerFactsTenant          string
	brokerFactsToken           string
	brokerFactsSince           time.Duration
)

// brokerCmd is the parent for the message broker's operator commands.
var brokerCmd = &cobra.Command{
	Use:   "broker",
	Short: "Message broker operations",
	Long:  `Operate on the message broker an instance runs on.`,
}

// brokerPermissionsCmd prints the broker permissions dcctl generates.
var brokerPermissionsCmd = &cobra.Command{
	Use:   "permissions",
	Short: "Print broker permissions for service, administrator and system logins",
	Long: `Print broker permissions for service, administrator and system logins as JSON.

dcctl gives the broker its permissions at install and upgrade time. Those permissions can
include extra logins such as dc_observer, which this command omits. Use this command if you run
the chart WITHOUT dcctl and bring your own broker. Give each service the same grants.

The document is generated from the same declarations the services are held to (which streams and
buckets each area writes, reads and administers, and under which consumer names), so it cannot
drift from what a service does. Its shape is:

  {"APP": {"<username>": <permissions>, ...}, "SYS": {"dc_sys": <permissions>}}

where each <permissions> is a nats-server permissions block (publish and subscribe allow and deny
lists, and allow_responses). Merge each block into the user of the same name in the broker's APP
account (and dc_sys's into the system account). Usernames are dc-<area>-g<generation> for an area's
own login and dc-broker-admin-g<generation> for the broker administrator. Only areas that
need a broker login get a permissions block. If you upgraded from a release with a shared login,
pass --with-shared-login to keep the transitional dc_service block until the upgrade that retires it.

--profile (or --enable-area) limits the output to the areas that installation deploys. A login with
no block must not be created: nats-server reads a user with no permissions as unrestricted.

Pass --device-state-affinity for a chart with projection.deviceAffinity=on. The required broker
max_payload is printed to stderr. If the resolved-event source is sharded, pass its group count
with --resolved-event-shard-groups.`,
	Example: `  dcctl broker permissions --instance-id acme > permissions.json
  dcctl broker permissions --instance-id acme --profile telemetry`,
	Args:         cobra.NoArgs,
	RunE:         runBrokerPermissions,
	SilenceUsage: true,
}

// brokerReconcileCmd runs the broker administrator again.
var brokerReconcileCmd = &cobra.Command{
	Use:   "reconcile <instance>",
	Short: "Create and reconcile the instance's message broker streams and buckets",
	Long: `Run the broker administrator again for an installed instance and wait for it.

The platform's services do not create or change the broker's streams and buckets. They verify what
they open and stop, naming what differs, when it is missing or does not match what the release
declares. One login, the broker administrator, creates and reconciles them, as a Job the chart runs
before every install and upgrade. This runs that same Job on demand, for recovery:

  - a pod that stops with "does not match what this build declares" or "does not exist";
  - a stream or bucket lost at runtime or deleted by hand;
  - a ceiling or replica count changed in the instance configuration and applied without a release.

The Job is the one the instance's last install or upgrade ran, read back from its Helm release, so
it uses the same image, the same areas and the same broker login. It is idempotent: on a broker that
already matches it changes nothing. If dcctl can read the newest pod's log, it prints the last
400 lines or the whole log if shorter. On failure the Job stays in the instance's namespace
for you to inspect and the command exits non-zero.

A new ceiling is applied here too, on inbound-events, resolved-events and the device capture stream
included, so a runway set with --values takes effect on a running instance through this. Lowering one of
those three below what the stream holds is refused, naming the stream and the shortfall, because the broker
would discard its oldest messages at once, unread ones included; --allow-ceiling-shrink accepts that loss.

A stream that an older release created with a different retention is drained by its reader before
it is recreated as declared, which can take a few minutes.`,
	Example: `  dcctl broker reconcile devicechain
  dcctl broker reconcile devicechain --kube-context kind-devicechain`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return bootstrap.ReconcileBroker(cmd.Context(), bootstrap.ReconcileBrokerOptions{
			Options: bootstrap.Options{Instance: args[0], KubeContext: brokerReconcileKubeContext},
			Out:     cmd.OutOrStdout(),

			AllowCeilingShrink: brokerReconcileAllowShrink,
		})
	},
	SilenceUsage: true,
}

// brokerRebalanceCmd evens out which broker server leads what.
var brokerRebalanceCmd = &cobra.Command{
	Use:   "rebalance <instance>",
	Short: "Even out which message broker server leads which streams and consumers",
	Long: `Spread the message broker's stream and consumer leaders evenly across its servers.

A rolling restart of the broker leaves the server restarted last leading nothing, and the other
servers lead everything: at the load this was measured under, publish acknowledgement latency
roughly doubled. ` + "`dcctl upgrade`" + ` does this after it rolls the broker; this runs the same step on
demand, for a broker restarted some other way (a node drain, a pod loss).

It asks the leader of each over-loaded group to hand over to a replica that is current, one
group at a time, each waiting for the new leader to be current, and moves nothing else: no data,
no configuration. A broker that is already even is left alone, apart from the separation described
below. Each move is a brief leader election for one stream or consumer.

First it keeps the streams every device event passes through on different servers: when the stream
that carries resolved events is led by the same server as the device capture stream, the inbound
stream or the broker's MQTT message store, it is handed to a replica on a server that leads none of
them, and the balancing that follows leaves it there. Then each consumer of the resolved stream is
moved off a server that leads more of those streams than one of its replicas does, and is never
balanced back onto a busier one. The summary ends with where those streams are led, and
` + "`dcctl ha leaders`" + ` reports the same placement without moving anything. The resolved stream reads "separated", or
"SHARED" when no current replica sits on a free server: fewer servers than such streams, a free
server that holds no replica of it (five servers at three replicas), or replicas that are behind.
It reads "NOT CONFIRMED" when the move failed or was skipped. The capture and inbound streams and the
MQTT message store are never moved, so when one server leads two of them the line says so as
information; it clears at the next broker roll.

Streams that hold device data already acknowledged to the device are never moved, and there is no
option to include them: the broker's MQTT streams, the device capture stream and every stream an
ingest service writes. A leader change on them has lost messages devices had been told were safe,
so their imbalance clears at the next broker roll, or on its own.`,
	Example: `  dcctl broker rebalance devicechain
  dcctl broker rebalance devicechain --kube-context kind-devicechain`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return bootstrap.RebalanceBroker(cmd.Context(), bootstrap.RebalanceBrokerOptions{
			Options: bootstrap.Options{Instance: args[0], KubeContext: brokerRebalanceKubeContext},
		})
	},
	SilenceUsage: true,
}

// brokerFactsCmd lists the deletion facts the platform announced.
var brokerFactsCmd = &cobra.Command{
	Use:   "facts <instance>",
	Short: "List the deletion facts the platform announced",
	Long: `List the deletion facts on an instance's message broker: what was announced, and when.

When an entity (a device, an asset, a group, ...) is deleted, device-management announces it on the
broker so that every service holding a reference to it can remove that reference. This answers "was
the deletion of X announced, and when?" from the broker itself. For each fact it prints the stream
sequence, the time the broker stored it, the tenant, the entity's type, id and token, the time it
was deleted, and the message id the announcement was published under (entdel/<tenant>/<type>/<id>
deduplicates a re-announcement).

It connects through a port-forward to a broker pod as the broker administrator, and only reads: the
grant it needs is read-only (it adds no right to delete, purge or publish a message, or to open a
consumer), and nothing is created on the broker. A fact
is listed while the stream still holds it, so an old deletion may no longer be there. An instance
installed or last upgraded by a release without this command has to be upgraded before its broker
lets the administrator read the facts.`,
	Example: `  dcctl broker facts devicechain
  dcctl broker facts devicechain --tenant acme --token sensor-17
  dcctl broker facts devicechain --since 24h`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return bootstrap.BrokerFacts(cmd.Context(), bootstrap.BrokerFactsOptions{
			Options: bootstrap.Options{Instance: args[0], KubeContext: brokerFactsKubeContext},
			Tenant:  brokerFactsTenant,
			Token:   brokerFactsToken,
			Since:   brokerFactsSince,
			Out:     cmd.OutOrStdout(),
		})
	},
	SilenceUsage: true,
}

func init() {
	brokerFactsCmd.Flags().StringVar(&brokerFactsKubeContext, "kube-context", "", "kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)")
	brokerFactsCmd.Flags().StringVar(&brokerFactsTenant, "tenant", "", "list only this tenant's facts (default: every tenant)")
	brokerFactsCmd.Flags().StringVar(&brokerFactsToken, "token", "", "list only the facts about the entity with this token")
	brokerFactsCmd.Flags().DurationVar(&brokerFactsSince, "since", 0, "list only the facts stored within this long before now, for example 24h (default: every fact the stream holds)")
	brokerCmd.AddCommand(brokerFactsCmd)
	brokerRebalanceCmd.Flags().StringVar(&brokerRebalanceKubeContext, "kube-context", "", "kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)")
	brokerCmd.AddCommand(brokerRebalanceCmd)
	brokerReconcileCmd.Flags().StringVar(&brokerReconcileKubeContext, "kube-context", "", "kube-context to target (default: the cluster recorded at bootstrap; a different context is refused)")
	brokerReconcileCmd.Flags().BoolVar(&brokerReconcileAllowShrink, "allow-ceiling-shrink", false, "allow lowering the ceiling of inbound-events, resolved-events or the device capture stream below what it holds, which discards its oldest messages (unread ones included) at once")
	brokerCmd.AddCommand(brokerReconcileCmd)
	brokerPermissionsCmd.Flags().StringVar(&brokerPermissionsInstance, "instance-id", "", "the instance id the services run under (their DC_INSTANCE_ID); it is part of instance-specific subject and stream names (required)")
	brokerPermissionsCmd.Flags().StringVar(&brokerPermissionsProfile, "profile", "", "limit the output to the areas of this deployment profile (default: every area)")
	brokerPermissionsCmd.Flags().StringArrayVar(&brokerPermissionsAreas, "enable-area", nil, "add this area to --profile. Only areas with broker logins get permissions blocks. Repeat for more")
	brokerPermissionsCmd.Flags().BoolVar(&brokerPermissionsShared, "with-shared-login", false, "also include the transitional dc_service block, for an installation upgraded from a release that had a shared login and not yet retired it")
	brokerPermissionsCmd.Flags().BoolVar(&brokerPermissionsReplay, "failed-event-replay", false, "include the dedicated broker grants for failed-event replay (they do not switch replay on: that is dcctl upgrade --failed-event-replay)")
	brokerPermissionsCmd.Flags().BoolVar(&brokerPermissionsAffinity, "device-state-affinity", false, "include the broker grants for device-state affinity")
	brokerPermissionsCmd.Flags().IntVar(&brokerPermissionsResolvedGroups, "resolved-event-shard-groups", 0, "include grants for this many resolved-event shard groups (default: unsharded)")
	brokerCmd.AddCommand(brokerPermissionsCmd)
	rootCmd.AddCommand(brokerCmd)
}

func runBrokerPermissions(cmd *cobra.Command, _ []string) error {
	if strings.TrimSpace(brokerPermissionsInstance) == "" {
		return fmt.Errorf("--instance-id is required: it is part of every subject and stream name, so there is no default")
	}
	options := brokerPermissionOptions{
		replay: brokerPermissionsReplay, affinity: brokerPermissionsAffinity, resolvedGroups: brokerPermissionsResolvedGroups,
	}
	doc, err := brokerPermissionsDocument(brokerPermissionsInstance, brokerPermissionsProfile, brokerPermissionsAreas, brokerPermissionsShared, options)
	if err != nil {
		return err
	}
	if _, err := cmd.OutOrStdout().Write(doc); err != nil {
		return err
	}
	if options.affinity {
		_, err := fmt.Fprintf(cmd.ErrOrStderr(), "Set the broker max_payload to at least %d bytes for the default resolved-event size, or %d bytes above the largest configured resolved-event stream's maximum message size.\n",
			config.DefaultStreamMaxMsgSize+messaging.ProjectionHeaderRoom, messaging.ProjectionHeaderRoom)
		return err
	}
	return nil
}

type brokerPermissionOptions struct {
	replay, affinity bool
	resolvedGroups   int
}

// brokerPermissionsDocument renders the document for an instance and the areas a deployment runs
// (every area when neither profile nor extra areas are given), indented for a reader.
func brokerPermissionsDocument(instance, profile string, extra []string, withSharedLogin bool, options ...brokerPermissionOptions) ([]byte, error) {
	var areas []string
	if strings.TrimSpace(profile) != "" || len(extra) > 0 {
		resolved, err := functionalarea.ResolveEnabled(profile, nil)
		if err != nil {
			return nil, fmt.Errorf("resolving deployment areas (--profile/--enable-area): %w", err)
		}
		for _, a := range extra {
			if a = strings.TrimSpace(a); a != "" {
				resolved = append(resolved, functionalarea.FunctionalArea(a))
			}
		}
		if err := functionalarea.Validate(resolved); err != nil {
			return nil, fmt.Errorf("resolving deployment areas (--profile/--enable-area): %w", err)
		}
		for _, a := range resolved {
			areas = append(areas, string(a))
		}
	}
	var (
		users map[string]map[string]natsauth.Permissions
		err   error
	)
	switch {
	case areas == nil && withSharedLogin:
		users, err = natsauth.ServiceUsersWithSharedLogin(instance, config.NatsLoginAreas())
	case areas == nil:
		users, err = natsauth.ServiceUsers(instance)
	case withSharedLogin:
		users, err = natsauth.ServiceUsersWithSharedLogin(instance, areas)
	default:
		users, err = natsauth.ServiceUsersFor(instance, areas)
	}
	if err != nil {
		return nil, err
	}
	var opts brokerPermissionOptions
	if len(options) > 0 {
		opts = options[0]
	}
	if opts.replay && withSharedLogin {
		return nil, fmt.Errorf("failed-event replay requires the transitional shared broker login to be retired")
	}
	var shards *config.NatsShardGroupsConfiguration
	if opts.resolvedGroups != 0 {
		shards = &config.NatsShardGroupsConfiguration{
			Count: opts.resolvedGroups, Suffixes: []string{streams.ResolvedEvents},
		}
		if err := natsauth.AddShardGroupPermissions(instance, users, shards); err != nil {
			return nil, fmt.Errorf("--resolved-event-shard-groups: %w", err)
		}
	}
	natsauth.AddReplayPermissions(instance, users, opts.replay)
	natsauth.AddProjectionFeedPermissions(instance, users, shards, opts.affinity)
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(users); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
