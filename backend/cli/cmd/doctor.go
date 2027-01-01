// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/fatih/color"
	"github.com/spf13/cobra"
)

var (
	doctorInstanceId  string
	doctorKubeContext string
	doctorJSON        bool
	doctorExpectFail  string
	doctorTimeout     time.Duration
)

// concludeDoctor prints the report and returns the process exit status: 0 when every check passes,
// 1 when any fails, 2 when none fails and some could not be decided.
//
// With asJSON the report is the ONLY thing written to out, so a script can pipe stdout into a
// parser; the negative-control sentence moves to errOut. With expectFail set the status is the
// control's instead: 0 only when the run exits 1, that check is the one that failed, and every
// other check holds its healthy baseline (see DoctorReport.ExpectFailHeld). An exit of 2 never
// satisfies it.
func concludeDoctor(out, errOut io.Writer, rep bootstrap.DoctorReport, asJSON bool, expectFail string) int {
	msgOut := out
	if asJSON {
		raw, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			fmt.Fprintln(errOut, "could not encode the report:", err)
			return 1
		}
		fmt.Fprintln(out, string(raw))
		msgOut = errOut
	} else {
		fmt.Fprint(out, rep.Format())
	}
	if expectFail != "" {
		if held, why := rep.ExpectFailHeld(expectFail); !held {
			fmt.Fprintln(msgOut, color.RedString("NEGATIVE CONTROL FAILED: "+why+
				". The doctor is not detecting the state it exists to detect, so every green run of it means nothing."))
			return 1
		}
		fmt.Fprintln(msgOut, color.GreenString("negative control held: "+expectFail+
			" failed and every other check kept its baseline."))
		return 0
	}
	return rep.Exit
}

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check the automation area's boundary on an instance",
	Long: `Read the automation area's boundary from the cluster and say, check by check, whether
it holds. The area signs in to the database as a login of its own, mounts a reduced configuration
document, and holds no broker credential; each of those is a fact about objects the install wrote.

This reads the cluster. It opens no database connection and presents no credential, and its one
network probe is an anonymous client against the broker, which must be refused.

Checks report pass, fail or unknown. The migration check can also report not-retained.

  db-secret         the area's database Secret exists and names a login of its own, not the instance owner's
  migration         the migration Job completed (pass) or failed (fail). A successful Job is removed once it
                    completes, so a missing Job is reported as not-retained and judges nothing
  privileges        always unknown, reported as "privileges not re-verified since pod start": a Ready
                    pod, a completed migration Job and the grant report taken at startup all describe
                    the moment the pod started, and seeing the grants now takes a database login
  serving-pods      the serving pods are Ready and take their database login from the area's Secret
  config-wiring     the pods mount the area's reduced document, never the instance document or the
                    migrate document
  config-document   the mounted document passes the area's allow-list and matches the pod template's digest
  runtime-load      every pod running now reads its configuration through the area's reduced loader:
                    the image its container runs is, by digest, the automation image of this dcctl's
                    own release; the container is started as the area by the image's own entrypoint,
                    with no volume mounted over the directory its binary is run from;
                    its mount at /etc/dci-config is the area's document, whole, with nothing mounted
                    over it; and the document passes the allow-list, carries the digest the pod was
                    stamped with and has not been written since the pod started. It passes or is
                    unknown, never fail: a pod of another release, a pod mid-rollout, an image
                    override, another registry or a locally built image is unknown
  broker-anonymous  the broker refuses a client presenting no credential. Only the broker's own refusal
                    passes; a probe that could not decide is unknown. Only the client listener is probed

If the instance does not declare the area, dcctl prints a heading and a note (a JSON report
with --json) and exits 0, or 1 with --expect-fail.
A missing instance or an instance whose existence cannot be established is an error.
serving-pods ignores terminating and completed pods and requires at least one Ready serving pod.
config-wiring and runtime-load check every live pod, including terminating pods. During a rolling
upgrade, config-wiring can pass while old pods still mount the right documents. runtime-load
reports unknown if any live pod runs another release's image.
It recognises the image only with the dcctl of the release the instance runs ('dcctl version' prints
the digest it recognises); a pass shows the loader and the document wired to it, not a record of the
bytes a process read.

By default, the command exits 1 if any check fails, 2 if none fails and some are unknown,
and 0 otherwise. A not-retained migration does not affect the exit status. With the area
declared, privileges is always unknown, so a healthy instance exits 2 by design. The report
lists the unknowns. Only a successful --expect-fail can give you 0 with the area declared.
Failure to establish that the instance exists is an error. Later read failures can leave
individual checks unknown. With --json, only the JSON report goes to stdout.

--expect-fail CHECK is the negative control: it exits 0 only when the run exits 1, CHECK is the check
that failed, and every other check holds its healthy baseline. Another fault elsewhere, or an exit of
2, does not satisfy it.`,
	Example: `  # exits 1 if any check fails, 2 if none fails and some are unknown, 0 otherwise
  dcctl doctor --instance default
  dcctl doctor --instance default --kube-context prod --json
  # the negative control: exits 0 only when broker-anonymous alone fails
  dcctl doctor --instance default --expect-fail broker-anonymous`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		if doctorExpectFail != "" && !bootstrap.ValidDoctorCheckID(doctorExpectFail) {
			return fmt.Errorf("--expect-fail %q is not a check; the checks are %s",
				doctorExpectFail, strings.Join(bootstrap.DoctorCheckIDs, ", "))
		}
		rep, err := bootstrap.RunAutomationDoctor(cmd.Context(), bootstrap.DoctorOptions{
			KubeContext: doctorKubeContext,
			InstanceId:  doctorInstanceId,
			Timeout:     doctorTimeout,
		})
		if err != nil {
			// Not being able to read the cluster is not a verdict.
			return err
		}
		if code := concludeDoctor(os.Stdout, os.Stderr, rep, doctorJSON, doctorExpectFail); code != 0 {
			os.Exit(code)
		}
		return nil
	},
}

func init() {
	rootCmd.AddCommand(doctorCmd)
	doctorCmd.Flags().StringVar(&doctorInstanceId, "instance", "default",
		"instance id; its objects are read from namespace dci-<instance>")
	doctorCmd.Flags().StringVar(&doctorKubeContext, "kube-context", "",
		"kubeconfig context (default: current context)")
	doctorCmd.Flags().BoolVar(&doctorJSON, "json", false,
		"print the report as JSON (the only thing written to stdout)")
	doctorCmd.Flags().StringVar(&doctorExpectFail, "expect-fail", "",
		"the negative control: succeed only when this check alone fails and every other check holds its healthy baseline")
	doctorCmd.Flags().DurationVar(&doctorTimeout, "timeout", 2*time.Minute,
		"bound the whole check")
}
