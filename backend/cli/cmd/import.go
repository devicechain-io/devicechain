// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/importer"
	"github.com/devicechain-io/dcctl/internal/secretenv"
)

const (
	importShort   = "Preview. Assess an export from the source platform"
	entitiesShort = "Preview. Report migration losses offline"
	entitiesHelp  = `Review a protected, stationary version-control export from one tenant offline.
Requires --preview. No session is needed. The folder and Git history may contain
credentials. Keep both private and delete them after review.

Supply a JSON manifest on stdin. Use stable source and tenant IDs, the enabled
options (attributes, relations, credentials, calculatedFields), expected counts
by uppercase kind and a mapping from device profile IDs to device types.
Use [] for no options and {} for an empty mapping. For example, for one asset:
  {"source":"demo","tenant":"one","options":[],"expected":{"ASSET":1},"mapping":{}}

The report counts relation copies at both endpoints. A blocked finding or an
input error returns a nonzero exit status. The default assessment is offline.

With --check, specify --server host[:port], --tenant ID and --email. Supply the
password through DCCTL_IMPORT_PASSWORD. The tenant must grant tenant-wide
device:read and device:write. Use a trusted HTTPS endpoint. The check sends
device names and proposed IDs for dry runs. Review the manifest and losses,
then repeat with --approve DIGEST and --journal FILE in a private directory
outside the export. Use --journal alone with --check to verify an approval.
For model creation add "metrics" to the reviewed manifest, keyed by source profile
ID. Supply an empty list or entries with key, dataType and optional unit.
Use DOUBLE, INT, BOOLEAN or STRING. Review names, descriptions, keys and units
for disclosure. Reserve exclusive access to the staging tenant throughout
creation and recovery. Repeat --check with --journal and --create-model to
create and publish once, then preview every pending row. Keep the journal for
retries. After verifying the model and all previews, replace --create-model
with --create-devices. Keep exclusive access while restoring a lost reply
with the same journal. Each device needs new credentials. Restore labels
and gateway links separately.
After verifying every device, replace --create-devices with --set-attributes
and keep --check and the approved --journal. Review all SERVER and SHARED
device attributes privately before approval. SHARED values are visible to
devices. Keep exclusive access through recovery. Each write fills a missing
key and stops on conflict. System, sensitive and malformed entries are skipped.

To include customers and assets, map each customer ID to a customer type token
and each asset profile ID to a distinct asset type token in mapping. Review
names and titles privately. With --check and the approved --journal, use
--create-entities under exclusive access after verifying any devices. Reserve
new type tokens. Keep the journal for recovery. Ownership, contacts and
access require separate review.
After creating the records, use --create-relations with --check and the same
--journal under exclusive access. In the manifest, plainRelations can map a
reviewed source type to an existing untracked type token. Review grants by ID.
To change access, replace --create-relations with --assign-ownership DIGEST
using the separate ownership digest. Restore users and gateway links separately.`
)

func init() {
	group := &cobra.Command{Use: "import", Short: importShort}
	group.AddCommand(newImportEntities())
	rootCmd.AddCommand(group)
}

func newImportEntities() *cobra.Command {
	return importEntitiesWithCheck(importer.Destination.Check)
}

func importEntitiesWithCheck(checkDestination func(importer.Destination, context.Context, string, io.Reader, string, userclient.OTPFunc) (importer.Report, error)) *cobra.Command {
	var preview, asJSON, check, createModel, writing bool
	var dest importer.Destination
	var journal, approve, otp string
	c := &cobra.Command{
		Use:          "entities <folder>",
		Short:        entitiesShort,
		Long:         entitiesHelp,
		SilenceUsage: true,
		Args: func(cmd *cobra.Command, args []string) error {
			online := cmd.Flags().Changed("instance") || cmd.Flags().Changed("server") || cmd.Flags().Changed("tls") ||
				dest.Email != "" || dest.Tenant != "" || otp != "" || journal != "" || approve != ""
			writing = createModel || dest.CreateDevices || dest.SetAttributes || dest.CreateEntities || dest.CreateRelations || cmd.Flags().Changed("assign-ownership")
			if writing && (!check || journal == "" || cmd.Flags().Changed("approve")) {
				return errors.New("writing requires --check and a previously approved journal")
			}
			if cmd.Flags().Changed("assign-ownership") && dest.AssignOwnership == "" {
				return errors.New("provide the separate ownership digest")
			}
			if !check && online || cmd.Flags().Changed("approve") && (approve == "" || journal == "") {
				return errors.New("destination options require --check and approval requires a journal and digest")
			}
			if !preview || len(args) != 1 {
				return errors.New("provide --preview and one export folder")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := fmt.Fprintln(cmd.ErrOrStderr(), "Warning: the folder and Git history may contain credentials. Protect both and delete them after review."); err != nil {
				return errors.New("cannot display credential warning")
			}
			var report importer.Report
			var err error
			if check {
				if journal != "" {
					journal, err = importJournalPath(args[0], journal)
					if err != nil {
						return err
					}
				}
				password, _ := secretenv.LookupImportPassword()
				var tls bool
				dest.Server, tls, err = targetFlags(cmd)
				if err != nil || !tls || dest.Server == "" {
					return errors.New("provide a trusted HTTPS destination")
				}
				run := func(j *importer.Journal) error {
					if writing {
						dest.Save = func(state importer.Journal) error { return saveJournal(journal, state) }
					}
					if writing || j != nil && j.Run != "" {
						dest.Journal = j
					}
					report, err = checkDestination(dest, cmd.Context(), args[0], cmd.InOrStdin(), password, otpFunc(otp))
					if err == nil && !report.Blocked && j != nil && j.Approval != report.Approval {
						return errApproval
					}
					return err
				}
				if journal != "" && approve == "" {
					err = withImportJournal(journal, "", run)
				} else {
					err = run(nil)
				}
			} else {
				report, err = importer.Assess(args[0], cmd.InOrStdin())
			}
			if err != nil {
				return err
			}
			if report.Write(cmd.OutOrStdout(), asJSON) != nil {
				return errors.New("cannot write loss report")
			}
			if report.Blocked {
				return errors.New("resolve the blocked findings")
			}
			if approve != "" {
				return confirmImport(journal, approve, report.Approval)
			}
			return nil
		},
	}
	c.SetFlagErrorFunc(func(*cobra.Command, error) error { return errors.New("invalid report options") })
	c.Flags().BoolVar(&preview, "preview", false, "Enable the assessment (Preview)")
	c.Flags().BoolVar(&asJSON, "json", false, "Write the loss report as JSON")
	f := c.Flags()
	f.BoolVar(&check, "check", false, "Check the destination over HTTPS with dry runs")
	f.BoolVar(&dest.CreateDevices, "create-devices", false, "Create devices with exclusive tenant access")
	f.BoolVar(&createModel, "create-model", false, "Create the approved model with exclusive tenant access")
	f.BoolVar(&dest.SetAttributes, "set-attributes", false, "Set missing attributes on verified devices")
	f.BoolVar(&dest.CreateEntities, "create-entities", false, "Create approved types, customers and assets with exclusive tenant access")
	f.BoolVar(&dest.CreateRelations, "create-relations", false, "Restore asset parents and approved untracked links")
	f.StringVar(&dest.AssignOwnership, "assign-ownership", "", "Apply access grants with the separate ownership digest")
	c.MarkFlagsMutuallyExclusive("create-relations", "assign-ownership", "create-entities", "create-model", "create-devices", "set-attributes")
	f.StringP("server", "s", "", "Destination host and optional port")
	addInstanceTargetFlags(c)
	f.Bool("tls", true, "Require HTTPS for the destination")
	f.StringVarP(&dest.Tenant, "tenant", "t", "", "Exact destination tenant ID")
	f.StringVar(&dest.Email, "email", "", "Destination sign-in email")
	f.StringVar(&otp, "otp", "", otpFlagHelp)
	f.StringVar(&journal, "journal", "", "Private local approval file")
	f.StringVar(&approve, "approve", "", "Approve the reviewed check digest")
	return c
}
