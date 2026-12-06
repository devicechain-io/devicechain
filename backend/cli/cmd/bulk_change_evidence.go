// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dcctl/bulkchange"
	"github.com/spf13/cobra"
)

func newBulkChangeEvidenceCommand() *cobra.Command {
	command := &cobra.Command{Use: "evidence", Short: "Preview. Export or verify signed bulk-change evidence"}
	export := &cobra.Command{
		Use: "export TOKEN", Short: "Preview. Download one bulk change's signed evidence",
		Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runBulkChangeEvidenceOnline,
	}
	trust := &cobra.Command{
		Use: "trust", Short: "Preview. Export the instance's public evidence trust bundle",
		Args: cobra.NoArgs, SilenceUsage: true, RunE: runBulkChangeEvidenceOnline,
	}
	for _, c := range []*cobra.Command{export, trust} {
		c.Flags().String("out", "", "Preview. Destination file")
		_ = c.MarkFlagRequired("out")
	}
	verify := &cobra.Command{
		Use: "verify FILE", Short: "Preview. Verify evidence offline with independently obtained public trust",
		Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runBulkChangeEvidenceVerify,
	}
	verify.Flags().String("trust", "", "Preview. Trusted public bundle file")
	verify.Flags().String("issuer", "", "Preview. Expected evidence issuer ID")
	verify.Flags().String("change", "", "Preview. Expected bulk change token, if known")
	_ = verify.MarkFlagRequired("trust")
	_ = verify.MarkFlagRequired("issuer")
	command.AddCommand(export, trust, verify)
	return command
}

func runBulkChangeEvidenceOnline(cmd *cobra.Command, args []string) error {
	client, endpoint, err := bulkChangeSession(cmd)
	if err != nil {
		return err
	}
	out, _ := cmd.Flags().GetString("out")
	api := bulkchange.API{Client: client, Endpoint: endpoint}
	if len(args) == 0 {
		return api.ExportEvidenceTrust(cmd.Context(), out)
	}
	tenant, _ := cmd.Flags().GetString("tenant")
	return api.ExportEvidence(cmd.Context(), tenant, args[0], out)
}

func runBulkChangeEvidenceVerify(cmd *cobra.Command, args []string) error {
	trust, _ := cmd.Flags().GetString("trust")
	issuer, _ := cmd.Flags().GetString("issuer")
	tenant, _ := cmd.Flags().GetString("tenant")
	change, _ := cmd.Flags().GetString("change")
	result, err := bulkchange.VerifyEvidence(args[0], trust, bulkevidence.Expected{
		IssuerID: issuer, TenantID: tenant, ChangeToken: change,
	})
	if err != nil {
		return err
	}
	m := result.Manifest
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Issuer %s\nTenant %s\nChange %s\nCaptured at %s\nEvidence state %s\nTrust bundle %s\n",
		m.IssuerID, m.TenantID, m.ChangeToken, m.CapturedAt, result.EvidenceState, result.TrustBundleID)
	return err
}
