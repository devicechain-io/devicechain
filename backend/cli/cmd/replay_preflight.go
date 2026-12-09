// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

func init() {
	rootCmd.AddCommand(newReplayCommand(bootstrap.ReplayPreflight))
}

const (
	replayPreflightFailed          = 1
	replayPreflightInvalidArgument = 2
	replayPreflightBlocked         = 3
	replayPreflightManifestRefused = 4
)

// newReplayCommand is instance-level failed-event replay administration. It is hidden while
// replay is locked off: the preflight is the only operation, and it cannot report ready until
// its authenticated probes ship.
func newReplayCommand(preflight func(context.Context, string, string, string) (bootstrap.ReplayPreflightResult, error)) *cobra.Command {
	root := &cobra.Command{
		Use:    "replay",
		Short:  "Preview. Failed-event replay activation for an instance",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE:   func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	var instance, kubeContext, manifestDir, output string
	const exitHelp = "Exit code 0 means nothing blocks, 1 an operational failure, 2 invalid arguments, 3 that something blocks, and 4 that the release's replay manifest was refused."
	cmd := &cobra.Command{
		Use:   "preflight",
		Short: "Preview. Report whether an instance could activate failed-event replay",
		Long: "Preview. Report whether an instance could activate failed-event replay. It verifies the replay manifest of the instance's release " +
			"(its publication and its approval, against the Sigstore trust root built into dcctl, offline), then judges every running " +
			"event writer, device registry writer and live publisher against it under the instance operation lease. It changes nothing " +
			"and activates nothing; failed-event replay stays locked in this release.\n\n" +
			"--manifest-dir holds the release's replay-manifest.json, replay-manifest.json.sigstore.json and " +
			"replay-manifest-approval.sigstore.json, as the release publishes them.\n\n" + exitHelp,
		Args:         cobra.NoArgs,
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			machine := output == "json"
			if output != "text" && output != "json" {
				return replayPreflightError(cmd, false, fmt.Errorf("unsupported output format %q", output), replayPreflightInvalidArgument, "INVALID_ARGUMENT")
			}
			if strings.TrimSpace(instance) == "" || strings.TrimSpace(manifestDir) == "" {
				return replayPreflightError(cmd, machine, errors.New("--instance and --manifest-dir are required"), replayPreflightInvalidArgument, "INVALID_ARGUMENT")
			}
			result, err := preflight(cmd.Context(), instance, kubeContext, manifestDir)
			if err != nil {
				switch {
				case errors.Is(err, bootstrap.ErrInvalidRolloutFenceArgument):
					return replayPreflightError(cmd, machine, err, replayPreflightInvalidArgument, "INVALID_ARGUMENT")
				case errors.Is(err, bootstrap.ErrReplayManifestRefused):
					return replayPreflightError(cmd, machine, err, replayPreflightManifestRefused, "MANIFEST_REFUSED")
				default:
					return replayPreflightError(cmd, machine, err, replayPreflightFailed, "FAILED")
				}
			}
			if machine {
				if err := json.NewEncoder(cmd.OutOrStdout()).Encode(result); err != nil {
					return err
				}
			} else if err := printReplayPreflight(cmd.OutOrStdout(), result); err != nil {
				return err
			}
			if !result.Ready {
				cmd.SilenceErrors = true
				return fenceCommandError{fmt.Errorf("instance %q: %d replay preflight blockers", result.Instance, len(result.Blockers)), replayPreflightBlocked}
			}
			return nil
		},
	}
	// Cobra rejects a bad flag or a stray argument before RunE runs, and its errors would exit 1
	// (an operational failure). They are invalid arguments, which this command promises exit 2.
	for _, c := range []*cobra.Command{root, cmd} {
		c.Args = replayInvalidArgs(cobra.NoArgs)
		c.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
			return fenceCommandError{err, replayPreflightInvalidArgument}
		})
	}
	f := cmd.Flags()
	f.StringVar(&instance, "instance", "", "Instance ID")
	f.StringVar(&kubeContext, "kube-context", "", "Kubernetes context (default: recorded context or kind-<instance>)")
	f.StringVar(&manifestDir, "manifest-dir", "", "directory holding the release's replay manifest and its two Sigstore bundles")
	f.StringVarP(&output, "output", "o", "text", "output format: text or json")
	root.AddCommand(cmd)
	return root
}

// replayInvalidArgs makes a positional-argument refusal exit 2.
func replayInvalidArgs(check cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := check(cmd, args); err != nil {
			return fenceCommandError{err, replayPreflightInvalidArgument}
		}
		return nil
	}
}

func replayPreflightError(cmd *cobra.Command, machine bool, err error, code int, reason string) error {
	if machine {
		cmd.SilenceErrors = true
		err = errors.Join(err, json.NewEncoder(cmd.OutOrStdout()).Encode(fenceFailure{Reason: reason, Message: err.Error()}))
	}
	return fenceCommandError{err, code}
}

func printReplayPreflight(w io.Writer, r bootstrap.ReplayPreflightResult) error {
	var text strings.Builder
	fmt.Fprintf(&text, "Replay preflight for %s at release %s\n", r.Instance, r.Release)
	fmt.Fprintf(&text, "Manifest %s verified (publication and approval)\n", r.ManifestSHA256)
	fmt.Fprintf(&text, "Required areas: %s\n", strings.Join(r.Required, ", "))
	if r.EvidenceAsOf != nil {
		fmt.Fprintf(&text, "Process evidence judged at %s (database clock)\n", r.EvidenceAsOf.Format(time.RFC3339Nano))
	}
	if len(r.Rollout.Recreate) > 0 {
		fmt.Fprintf(&text, "Activation would recreate: %s (%s)\n", strings.Join(r.Rollout.Recreate, ", "), r.Rollout.Reason)
	}
	if r.ConfigMount != nil {
		fmt.Fprintf(&text, "Activation would first stage instance config mount %s (%s)\n", r.ConfigMount.Secret, r.ConfigMount.Detail)
	}
	for _, b := range r.Blockers {
		subject := b.Area
		switch {
		case b.Probe != "":
			subject = "probe " + b.Probe
		case subject == "":
			subject = "instance"
		}
		if b.Pod != "" {
			fmt.Fprintf(&text, "  blocked  %s pod=%q uid=%s incarnation=%q  %s: %s\n", subject, b.Pod, b.PodUID, b.Incarnation, b.Reason, b.Detail)
		} else {
			fmt.Fprintf(&text, "  blocked  %s  %s: %s\n", subject, b.Reason, b.Detail)
		}
	}
	if r.Ready {
		text.WriteString("Nothing blocks.\n")
	} else {
		fmt.Fprintf(&text, "Not ready: %d blockers.\n", len(r.Blockers))
	}
	fmt.Fprintf(&text, "Activation: %s", r.Activation)
	if r.ActivationDetail != "" {
		fmt.Fprintf(&text, " (%s)", r.ActivationDetail)
	}
	text.WriteString("\n")
	_, err := io.WriteString(w, text.String())
	return err
}
