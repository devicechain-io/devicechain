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

const (
	fenceFailed          = 1
	fenceInvalidArgument = 2
	fenceBlocked         = 3
	fenceWritersBusy     = 4
	fenceLowerFloor      = 5
	fenceGuardsMissing   = 6
)

type fenceCommandError struct {
	error
	code int
}

func (e fenceCommandError) ExitCode() int { return e.code }
func (e fenceCommandError) Unwrap() error { return e.error }

type fenceFailure struct {
	Reason  string `json:"reason"`
	Message string `json:"message"`
}

func newRolloutFenceCommand(
	status func(context.Context, string, string) (bootstrap.RolloutFenceReport, error),
	raise func(context.Context, string, string, string, int64) (bootstrap.RolloutFenceRaiseResult, error),
) *cobra.Command {
	var instance, kubeContext, area, output string
	var level int64
	var legacyJSON bool
	const statusExitHelp = "Exit code 0 means success, 1 an operational failure, and 2 invalid arguments."
	const raiseExitHelp = statusExitHelp + " A raise exits with 3 when process evidence blocks it, 4 when writers are busy, 5 when the database refuses a floor decrease, and 6 when guards have not acknowledged the pending epoch."
	root := &cobra.Command{
		Use:   "rollout-fence",
		Short: "Preview. Inspect an instance's protocol floors",
		Long:  "Inspect an instance's protocol floors.\n\n" + statusExitHelp,
	}
	root.PersistentFlags().StringVar(&instance, "instance", "", "Instance ID")
	root.PersistentFlags().StringVar(&kubeContext, "kube-context", "", "Kubernetes context (default: recorded context or kind-<instance>)")
	root.PersistentFlags().StringVarP(&output, "output", "o", "text", "output format: text or json")
	root.PersistentFlags().BoolVar(&legacyJSON, "json", false, "Print machine-readable JSON")
	_ = root.PersistentFlags().MarkHidden("json")

	// Parse flags here so the output preference can also format errors from
	// Cobra's flag parsing and argument validation.
	configure := func(command *cobra.Command, run func(*cobra.Command, bool, []string) error) {
		command.DisableFlagParsing = true
		command.SilenceUsage = true
		command.RunE = func(cmd *cobra.Command, args []string) error {
			cmd.SilenceErrors = false
			cmd.DisableFlagParsing = false
			defer func() { cmd.DisableFlagParsing = true }()
			if err := cmd.ParseFlags(args); err != nil {
				return reportFenceArgumentError(cmd, fenceJSONRequested(args), err)
			}
			machine := output == "json" || legacyJSON
			help, err := cmd.Flags().GetBool("help")
			if err != nil {
				return reportFenceArgumentError(cmd, machine, err)
			}
			if help {
				return cmd.Help()
			}
			if output != "text" && output != "json" {
				return reportFenceArgumentError(cmd, machine, fmt.Errorf("unsupported output format %q", output))
			}
			if err := cmd.ValidateRequiredFlags(); err != nil {
				return reportFenceArgumentError(cmd, machine, err)
			}
			return run(cmd, machine, cmd.Flags().Args())
		}
	}
	configure(root, func(cmd *cobra.Command, machine bool, args []string) error {
		if err := cobra.NoArgs(cmd, args); err != nil {
			return reportFenceArgumentError(cmd, machine, err)
		}
		return cmd.Help()
	})

	statusCmd := &cobra.Command{
		Use:   "status",
		Short: "Preview. Show floors, process evidence and blockers for the next protocol level",
		Long:  "Preview. Show floors, process evidence and blockers for the next protocol level.\n\n" + statusExitHelp,
	}
	configure(statusCmd, func(cmd *cobra.Command, machine bool, args []string) error {
		if err := validateFenceCommandArgs(cmd, args, instance); err != nil {
			return reportFenceArgumentError(cmd, machine, err)
		}
		result, err := status(cmd.Context(), instance, kubeContext)
		if err != nil {
			failure, code, _ := classifyFenceFailure(err)
			return reportFenceFailure(cmd, machine, err, code, struct {
				Instance string `json:"instance"`
				fenceFailure
			}{instance, failure})
		}
		if machine {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
		}
		return printFenceStatus(cmd.OutOrStdout(), result)
	})
	root.AddCommand(statusCmd)

	advance := &cobra.Command{
		Use:    "raise",
		Short:  "Preview. Commit an area's protocol floor",
		Long:   "Preview. Prepare or resume an epoch and commit its protocol floor after process and database guard checks pass.\n\n" + raiseExitHelp,
		Hidden: true,
	}
	advance.Flags().StringVar(&area, "area", "", "Functional area to advance")
	advance.Flags().Int64Var(&level, "level", 0, "Positive protocol level to commit")
	_ = advance.MarkFlagRequired("area")
	_ = advance.MarkFlagRequired("level")
	configure(advance, func(cmd *cobra.Command, machine bool, args []string) error {
		if err := validateFenceCommandArgs(cmd, args, instance); err != nil {
			return reportFenceArgumentError(cmd, machine, err)
		}
		result, err := raise(cmd.Context(), instance, kubeContext, area, level)
		if err == nil {
			if machine {
				return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Instance %s area %s has committed protocol floor %d.\n", instance, area, level)
			return err
		}
		var stranded *bootstrap.LeaseNotReturnedError
		errors.As(err, &stranded)
		if errors.Is(err, rolloutfence.ErrWritersBusy) {
			err = fmt.Errorf("instance %q area %q: %w after active write transactions finish", instance, area, rolloutfence.ErrWritersBusy)
		} else if errors.Is(err, rolloutfence.ErrBlocked) {
			err = rolloutfence.ErrBlocked
			if !machine {
				var log strings.Builder
				fmt.Fprintf(&log, "Instance %s area %s cannot advance to level %d.\n", instance, area, level)
				for _, blocker := range result.Blockers {
					printFenceBlocker(&log, blocker)
				}
				_, writeErr := io.WriteString(cmd.ErrOrStderr(), log.String())
				err = errors.Join(err, writeErr)
			}
		}
		// The outcome is reshaped above; a lease the session could not give back is not.
		if stranded != nil && !errors.As(err, new(*bootstrap.LeaseNotReturnedError)) {
			err = errors.Join(err, stranded)
		}
		failure, code, outcome := classifyFenceFailure(err)
		result.Instance, result.Area, result.Level = instance, area, level
		result.Outcome = outcome
		if result.Blockers == nil {
			result.Blockers = []bootstrap.RolloutFenceBlocker{}
		}
		return reportFenceFailure(cmd, machine, err, code, struct {
			bootstrap.RolloutFenceRaiseResult
			fenceFailure
		}{result, failure})
	})
	root.AddCommand(advance)

	var epoch int64
	abort := &cobra.Command{
		Use:    "abort",
		Short:  "Preview. Abort a pending rollout fence epoch",
		Hidden: true,
	}
	abort.Flags().Int64Var(&epoch, "epoch", 0, "Pending epoch to abort")
	_ = abort.MarkFlagRequired("epoch")
	configure(abort, func(cmd *cobra.Command, machine bool, args []string) error {
		if err := validateFenceCommandArgs(cmd, args, instance); err != nil {
			return reportFenceArgumentError(cmd, machine, err)
		}
		if err := bootstrap.AbortRolloutFence(cmd.Context(), instance, kubeContext, epoch); err != nil {
			failure, code, _ := classifyFenceFailure(err)
			return reportFenceFailure(cmd, machine, err, code, failure)
		}
		if machine {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(map[string]any{"instance": instance, "epoch": epoch, "outcome": "aborted"})
		}
		_, err := fmt.Fprintf(cmd.OutOrStdout(), "Instance %s rollout fence epoch %d aborted.\n", instance, epoch)
		return err
	})
	root.AddCommand(abort)
	return root
}

func validateFenceCommandArgs(cmd *cobra.Command, args []string, instance string) error {
	if err := cobra.NoArgs(cmd, args); err != nil {
		return err
	}
	if instance == "" {
		return errors.New("--instance is required")
	}
	return nil
}

func fenceJSONRequested(args []string) bool {
	var output, legacy string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch name, value, assigned := strings.Cut(arg, "="); {
		case arg == "--":
			return output == "json" || legacy == "true"
		case name == "--json":
			legacy = value
			if !assigned {
				legacy = "true"
			}
		case name == "--output" || name == "-o":
			if !assigned && i+1 < len(args) {
				i++
				value = args[i]
			}
			output = value
		case strings.HasPrefix(arg, "-o") && !strings.HasPrefix(arg, "--"):
			output = strings.TrimPrefix(arg, "-o")
		}
	}
	return output == "json" || legacy == "true"
}

func classifyFenceFailure(err error) (fenceFailure, int, string) {
	switch {
	case errors.Is(err, bootstrap.ErrInvalidRolloutFenceArgument):
		return fenceFailure{"INVALID_ARGUMENT", err.Error()}, fenceInvalidArgument, "invalid_argument"
	case errors.Is(err, rolloutfence.ErrBlocked):
		return fenceFailure{"BLOCKED", err.Error()}, fenceBlocked, "blocked"
	case errors.Is(err, rolloutfence.ErrWritersBusy):
		return fenceFailure{"WRITERS_BUSY", err.Error()}, fenceWritersBusy, "writers_busy"
	case errors.Is(err, rolloutfence.ErrGuardsNotAcknowledged):
		return fenceFailure{"GUARDS_NOT_ACKNOWLEDGED", err.Error()}, fenceGuardsMissing, "guards_not_acknowledged"
	case errors.Is(err, rolloutfence.ErrLowerFloor):
		return fenceFailure{"LOWER_FLOOR", err.Error()}, fenceLowerFloor, "lower_floor"
	case errors.As(err, new(*bootstrap.ErrRolloutFenceEarlierPods)):
		return fenceFailure{"EARLIER_RELEASE_PODS", err.Error()}, fenceBlocked, "blocked"
	default:
		return fenceFailure{"FAILED", err.Error()}, fenceFailed, "failed"
	}
}

func reportFenceArgumentError(cmd *cobra.Command, machine bool, err error) error {
	return reportFenceFailure(cmd, machine, err, fenceInvalidArgument, fenceFailure{"INVALID_ARGUMENT", err.Error()})
}

func reportFenceFailure(cmd *cobra.Command, machine bool, err error, code int, result any) error {
	if machine {
		cmd.SilenceErrors = true
		err = errors.Join(err, json.NewEncoder(cmd.OutOrStdout()).Encode(result))
	}
	return fenceCommandError{err, code}
}

func printFenceStatus(w io.Writer, report bootstrap.RolloutFenceReport) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Rollout fence for %s\n", report.Instance)
	if !report.Activated {
		text.WriteString("Not activated: no protocol floor has been raised, and the first raise creates the fence in the instance database.\n")
	}
	for _, area := range report.Areas {
		if area.NextLevel == nil {
			fmt.Fprintf(&text, "%s  floor %d (maximum)\n", area.Area, area.Floor)
		} else {
			fmt.Fprintf(&text, "%s  floor %d  next level %d  blockers %d\n", area.Area, area.Floor, *area.NextLevel, len(area.Blockers))
		}
		if area.Pending != nil {
			fmt.Fprintf(&text, "  pending epoch %d  target %d\n", area.Pending.Epoch, area.Pending.Target)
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
		fmt.Fprintf(text, "  blocked  %s\n", b.Reason.Message())
		return
	}
	fmt.Fprintf(text, "  blocked  pod=%q uid=%s replicaSet=%q incarnation=%q  %s\n", b.Pod, b.PodUID, b.ReplicaSet, b.Incarnation, b.Reason.Message())
}
