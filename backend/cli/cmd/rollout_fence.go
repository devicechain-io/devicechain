// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(newRolloutFenceCommand(bootstrap.RolloutFenceStatus, bootstrap.RaiseRolloutFence))
}

func newRolloutFenceCommand(
	status func(context.Context, string, string) (bootstrap.RolloutFenceReport, error),
	raise func(context.Context, string, string, string, int64) (bootstrap.RolloutFenceRaiseResult, error),
) *cobra.Command {
	var instance, kubeContext, area string
	var level int64
	var jsonOutput bool
	root := &cobra.Command{Use: "rollout-fence", Short: "Inspect and raise an instance's protocol floors"}
	root.PersistentFlags().StringVar(&instance, "instance", "", "Instance ID")
	root.PersistentFlags().StringVar(&kubeContext, "kube-context", "", "Kubernetes context (default: recorded context or kind-<instance>)")
	root.PersistentFlags().BoolVar(&jsonOutput, "json", false, "Print machine-readable JSON")
	_ = root.MarkPersistentFlagRequired("instance")
	root.AddCommand(&cobra.Command{
		Use:          "status",
		Short:        "Show floors, process evidence and blockers for the next protocol level",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := status(cmd.Context(), instance, kubeContext)
			if err != nil {
				return err
			}
			if jsonOutput {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			}
			return printFenceStatus(cmd.OutOrStdout(), result)
		},
	})
	advance := &cobra.Command{
		Use:          "raise",
		Short:        "Commit an area's protocol floor once its process evidence qualifies",
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			result, err := raise(cmd.Context(), instance, kubeContext, area, level)
			var outputErr error
			if result.Outcome != "" && jsonOutput {
				outputErr = json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			} else if errors.Is(err, rolloutfence.ErrBlocked) {
				var text strings.Builder
				fmt.Fprintf(&text, "Instance %s area %s cannot advance to level %d.\n", instance, area, level)
				for _, blocker := range result.Blockers {
					printFenceBlocker(&text, blocker)
				}
				_, outputErr = io.WriteString(cmd.ErrOrStderr(), text.String())
			} else if err == nil {
				_, outputErr = fmt.Fprintf(cmd.OutOrStdout(), "Instance %s area %s has committed protocol floor %d.\n", instance, area, level)
			}
			switch {
			case errors.Is(err, rolloutfence.ErrWritersBusy):
				err = fmt.Errorf("instance %q area %q: %w after active write transactions finish", instance, area, rolloutfence.ErrWritersBusy)
			case errors.Is(err, rolloutfence.ErrBlocked):
				err = rolloutfence.ErrBlocked
			}
			return errors.Join(err, outputErr)
		},
	}
	advance.Flags().StringVar(&area, "area", "", "Functional area to advance")
	advance.Flags().Int64Var(&level, "level", 0, "Positive protocol level to commit")
	_ = advance.MarkFlagRequired("area")
	_ = advance.MarkFlagRequired("level")
	root.AddCommand(advance)
	return root
}

func printFenceStatus(w io.Writer, report bootstrap.RolloutFenceReport) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Rollout fence for %s\n", report.Instance)
	for _, area := range report.Areas {
		if area.NextLevel == nil {
			fmt.Fprintf(&text, "%s  floor %d (maximum)\n", area.Area, area.Floor)
		} else {
			fmt.Fprintf(&text, "%s  floor %d  next level %d  blockers %d\n", area.Area, area.Floor, *area.NextLevel, len(area.Blockers))
		}
		for _, p := range area.Processes {
			protocol, heartbeat := "missing", "missing"
			if p.ProtocolLevel != nil {
				protocol = strconv.FormatInt(*p.ProtocolLevel, 10)
			}
			if p.LastHeartbeat != nil {
				heartbeat = p.LastHeartbeat.Format(time.RFC3339Nano)
			}
			fmt.Fprintf(&text, "  pod=%q uid=%s replicaSet=%q container=%q incarnation=%q state=%s digest=%q advertisedDigest=%q protocol=%s heartbeat=%s drainRecorded=%t\n",
				p.Pod, p.PodUID, p.ReplicaSet, p.Container, p.Incarnation, p.State, p.ImageDigest, p.AdvertisedDigest, protocol, heartbeat, p.DrainRecorded)
		}
		for _, b := range area.Blockers {
			printFenceBlocker(&text, b)
		}
	}
	_, err := io.WriteString(w, text.String())
	return err
}

func printFenceBlocker(text *strings.Builder, b bootstrap.RolloutFenceBlocker) {
	if b.PodUID == "" {
		fmt.Fprintf(text, "  blocked  %s\n", b.Reason)
		return
	}
	fmt.Fprintf(text, "  blocked  pod=%q uid=%s replicaSet=%q incarnation=%q  %s\n", b.Pod, b.PodUID, b.ReplicaSet, b.Incarnation, b.Reason)
}
