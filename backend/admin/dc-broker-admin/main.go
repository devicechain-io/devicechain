// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Command dc-broker-admin is the broker administrator: the one process that creates, updates and
// deletes the platform's JetStream streams and KV buckets.
//
// The chart runs it as a pre-install/pre-upgrade hook Job, once, before any service starts or
// rolls, over the broker-administration login that only that Job mounts. Services never create or
// change a stream or a bucket; they verify what they open against core/streams and core/kv and
// stop, naming what differs, when it does not match. `dcctl broker reconcile` runs the same Job
// again for recovery (a stream lost at runtime, a bucket deleted by hand).
//
// It does what every service's start used to do for the streams it touched: create what is
// missing, put back the subjects, duplicate window, discard policy and ceilings of what is there,
// lift the replica factor, and (for the one declared case) wait for a reader to drain a stream
// created under an older retention before recreating it. It is idempotent. It holds no right to
// publish into any stream and is not a service: it serves nothing, and it exits.
//
// With the MQTT 5 Preview enabled it also creates and verifies the Preview's work queues, their
// readers and the worker heartbeat bucket, over a second login of its own in the MQTT5_OPS account
// (messaging.ReconcileMQTT5Topology). Unlike a platform stream, a Preview queue that went missing
// is never recreated: it is reported as an incident and the Job fails.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// Build metadata, stamped with -ldflags -X when released; the defaults are what an un-stamped
// build reports.
var (
	version   = "dev"
	gitCommit = "unknown"
)

func main() {
	log.Logger = zerolog.New(os.Stderr).With().Timestamp().Str("area", "broker-admin").Logger()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.LookupEnv, os.Stdout); err != nil {
		fmt.Fprintf(os.Stderr, "dc-broker-admin: %v\n", err)
		os.Exit(1)
	}
}

// reconcileRun is what reconcile needs from the world, so a test can drive it without a process.
type reconcileRun struct {
	instanceID string
	configPath string
	areas      []string
	timeout    time.Duration
	// allowShrink lets the reconcile lower a per-event stream's ceiling below what it holds,
	// discarding its oldest messages at once. Off unless asked for: see messaging.shrinkRefusal.
	allowShrink bool
	// optional names the optional streams whose feature the instance has on (streams.Stream.Switch).
	optional []string
	// mqtt5 is the MQTT 5 Preview's activation, when the chart enabled it: its generation and the
	// hook's MQTT5_OPS login, all three from the Secret only this Job mounts. Nil when off, and then
	// nothing about the run differs from a build without the Preview.
	mqtt5 *mqtt5Activation
}

// mqtt5Activation is what the hook needs to reconcile the Preview's topology.
type mqtt5Activation struct {
	generation, user, password string
}

// The MQTT 5 Preview hook environment, set only when the chart enables the Preview
// (templates/broker-admin-job.yaml, brokerAdmin.mqtt5Preview). envMQTT5Preview is a literal in the
// chart, not a Secret value, so it says the Preview is on even when the Secret behind the other
// three is empty.
const (
	envMQTT5Preview     = "DC_MQTT5_PREVIEW"
	envMQTT5Generation  = "DC_MQTT5_PREVIEW_GENERATION"
	envMQTT5OpsUser     = "DC_MQTT5_OPS_USER"
	envMQTT5OpsPassword = "DC_MQTT5_OPS_PASSWORD"

	mqtt5PreviewEnabled = "enabled"
)

// parseMQTT5Activation reads the Preview's activation from the environment.
//
// 🔴 "OFF" IS THE ABSENCE OF THE SWITCH, NEVER THE ABSENCE OF VALUES. A secretKeyRef to a key that
// holds an empty string sets the variable to "", which getenv cannot tell from unset: deciding on
// the three Secret values alone read an enabled Preview whose Secret was emptied as off, and the
// hook then skipped the Preview's reconcile and succeeded. With the switch set, all three must hold
// a value. Without it, none may: a login with no switch is a broken render too. The switch is read
// by PRESENCE: one present but empty is a malformed Job, refused like any value but "enabled".
func parseMQTT5Activation(lookupenv func(string) (string, bool)) (*mqtt5Activation, error) {
	getenv := valueOf(lookupenv)
	switchValue, switchPresent := lookupenv(envMQTT5Preview)
	a := &mqtt5Activation{getenv(envMQTT5Generation), getenv(envMQTT5OpsUser), getenv(envMQTT5OpsPassword)}
	var set, empty []string
	for _, v := range []struct{ name, value string }{
		{envMQTT5Generation, a.generation}, {envMQTT5OpsUser, a.user}, {envMQTT5OpsPassword, a.password},
	} {
		if v.value == "" {
			empty = append(empty, v.name)
		} else {
			set = append(set, v.name)
		}
	}
	switch {
	case !switchPresent && len(set) == 0:
		return nil, nil
	case !switchPresent:
		return nil, fmt.Errorf("%s set but %s is not: the MQTT 5 Preview's activation is all or nothing, so this "+
			"is a broken render, not a Preview that is off", strings.Join(set, ", "), envMQTT5Preview)
	case switchValue != mqtt5PreviewEnabled:
		return nil, fmt.Errorf("%s=%q: the only value is %q", envMQTT5Preview, switchValue, mqtt5PreviewEnabled)
	case len(empty) > 0:
		return nil, fmt.Errorf("the MQTT 5 Preview is enabled but its activation Secret left these empty: %s. "+
			"Nothing was reconciled", strings.Join(empty, ", "))
	}
	if err := messaging.CheckMQTT5Generation(a.generation); err != nil {
		return nil, err
	}
	return a, nil
}

// valueOf reads the environment the way os.Getenv does: an unset variable is "".
func valueOf(lookupenv func(string) (string, bool)) func(string) string {
	return func(k string) string {
		v, _ := lookupenv(k)
		return v
	}
}

func run(ctx context.Context, args []string, lookupenv func(string) (string, bool), out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: dc-broker-admin reconcile --areas a,b,c | version")
	}
	switch args[0] {
	case "version":
		fmt.Fprintf(out, "dc-broker-admin %s (commit %s)\n", version, gitCommit)
		return nil
	case "reconcile":
		r, err := parseReconcile(args[1:], lookupenv)
		if err != nil {
			return err
		}
		return r.run(ctx, valueOf(lookupenv), out)
	default:
		return fmt.Errorf("unknown command %q (known: reconcile, version)", args[0])
	}
}

func parseReconcile(args []string, lookupenv func(string) (string, bool)) (*reconcileRun, error) {
	getenv := valueOf(lookupenv)
	fs := flag.NewFlagSet("reconcile", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	r := &reconcileRun{}
	var areas, optional string
	fs.StringVar(&areas, "areas", "", "comma-separated functional areas the installation deploys")
	fs.StringVar(&optional, "optional-streams", "", "comma-separated optional streams to create, because the feature each one serves is on")
	fs.StringVar(&r.configPath, "config", core.InstanceConfigPath, "the instance configuration document")
	fs.DurationVar(&r.timeout, "timeout", 8*time.Minute, "how long the whole reconcile may take, including waiting for a retention migration to drain")
	fs.BoolVar(&r.allowShrink, "allow-ceiling-shrink", false, "allow lowering the byte or message ceiling of inbound-events, resolved-events or the device capture stream below what it holds, which discards its oldest messages (including unread ones) at once")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	r.instanceID = getenv(core.ENV_INSTANCE_ID)
	if r.instanceID == "" {
		return nil, fmt.Errorf("%s is empty: the administrator reconciles one instance's streams and has to be told which", core.ENV_INSTANCE_ID)
	}
	r.areas, r.optional = splitNames(areas), splitNames(optional)
	if len(r.areas) == 0 {
		return nil, errors.New("--areas is empty: there is nothing to reconcile for an installation with no areas")
	}
	mqtt5, err := parseMQTT5Activation(lookupenv)
	if err != nil {
		return nil, err
	}
	r.mqtt5 = mqtt5
	return r, nil
}

// splitNames reads a comma-separated list, leaving out empty entries.
func splitNames(list string) []string {
	var out []string
	for _, name := range strings.Split(list, ",") {
		if name = strings.TrimSpace(name); name != "" {
			out = append(out, name)
		}
	}
	return out
}

func (r *reconcileRun) run(ctx context.Context, getenv func(string) string, out io.Writer) error {
	ms := &core.Microservice{InstanceId: r.instanceID}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	if err := ms.LoadInstanceConfigurationFrom(r.configPath); err != nil {
		return fmt.Errorf("loading the instance configuration: %w", err)
	}
	if err := ms.InstanceConfiguration.Infrastructure.Nats.Auth.ApplyAdminLogin(getenv); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	admin := messaging.NewBrokerAdmin(ms)
	if r.allowShrink {
		admin.AllowCeilingShrink()
	}
	if err := admin.EnableOptionalStreams(r.optional...); err != nil {
		return err
	}
	if err := admin.ExecuteInitialize(ctx); err != nil {
		return fmt.Errorf("connecting to the broker as the broker administrator: %w", err)
	}
	defer admin.Close()

	report, err := admin.ReconcileBroker(ctx, r.areas)
	// What was done is printed even when the pass failed part of the way: the hook's log is what
	// the operator reads, and "stopped after these" is half the diagnosis.
	for _, a := range report.Actions {
		fmt.Fprintf(out, "%-9s %-6s %s\n", a.Action, a.Kind, a.Name)
	}
	if err != nil {
		return fmt.Errorf("reconciling the broker for areas %v: %w", r.areas, err)
	}
	fmt.Fprintf(out, "reconciled %d streams and buckets for %d areas (%d created, %d updated, %d migrated)\n",
		len(report.Actions), len(r.areas), report.Count("created"), report.Count("updated"), report.Count("migrated"))
	if r.mqtt5 == nil {
		return nil
	}

	// The Preview's topology, after the platform's and over its own login. A missing queue or reader
	// of a completed generation is printed as an incident and fails the Job: nothing recreates it.
	preview, err := admin.ReconcileMQTT5Preview(ctx, r.mqtt5.generation, r.mqtt5.user, r.mqtt5.password, messaging.MQTT5QueueLimits{})
	for _, a := range preview.Actions {
		fmt.Fprintf(out, "%-9s %-8s %s\n", a.Action, a.Kind, a.Name)
	}
	if err != nil {
		return fmt.Errorf("reconciling the MQTT 5 Preview topology (generation %s): %w", r.mqtt5.generation, err)
	}
	fmt.Fprintf(out, "reconciled MQTT 5 Preview generation %s (%d created, %d updated, %d sealed)\n",
		r.mqtt5.generation, preview.Count("created"), preview.Count("updated"), preview.Count("sealed"))
	return nil
}
