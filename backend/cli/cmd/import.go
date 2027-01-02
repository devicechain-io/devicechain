// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/devicechain-io/dcctl/importer"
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
input error returns a nonzero exit status. This command only reads local data.`
)

func init() {
	group := &cobra.Command{Use: "import", Short: importShort}
	group.AddCommand(newImportEntities())
	rootCmd.AddCommand(group)
}

func newImportEntities() *cobra.Command {
	var preview, asJSON bool
	c := &cobra.Command{
		Use:          "entities <folder>",
		Short:        entitiesShort,
		Long:         entitiesHelp,
		SilenceUsage: true,
		Args: func(_ *cobra.Command, args []string) error {
			if !preview || len(args) != 1 {
				return errors.New("provide --preview and one export folder")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := fmt.Fprintln(cmd.ErrOrStderr(), "Warning: the folder and Git history may contain credentials. Protect both and delete them after review."); err != nil {
				return errors.New("cannot display credential warning")
			}
			report, err := importer.Assess(args[0], cmd.InOrStdin())
			if err != nil {
				return err
			}
			if report.Write(cmd.OutOrStdout(), asJSON) != nil {
				return errors.New("cannot write loss report")
			}
			if report.Blocked {
				return errors.New("resolve the blocked findings")
			}
			return nil
		},
	}
	c.SetFlagErrorFunc(func(*cobra.Command, error) error { return errors.New("invalid report options") })
	c.Flags().BoolVar(&preview, "preview", false, "Enable the offline assessment (Preview)")
	c.Flags().BoolVar(&asJSON, "json", false, "Write the loss report as JSON")
	return c
}
