// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/bulkchange"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

// Seams so the commands can be driven against a test server and checked for what they do
// before any sign-in.
var (
	bulkChangeEvidenceEndpoint = deviceManagementEndpoint
	bulkChangeAdminSession     = newBulkChangeAdminSession
)

// deviceManagementEndpoint resolves device-management's GraphQL endpoint from the target
// flags, without signing in.
func deviceManagementEndpoint(cmd *cobra.Command) (string, error) {
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return "", err
	}
	return sim.ResolveEndpoints(server, "", "", tls).DeviceMgmtGraphQL, nil
}

// newBulkChangeAdminSession is the operator's identity-token session: no tenant is selected.
func newBulkChangeAdminSession(cmd *cobra.Command) (bulkchange.AdminQuerier, error) {
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return nil, err
	}
	email, _ := cmd.Flags().GetString("email")
	password, _ := cmd.Flags().GetString("password")
	if strings.TrimSpace(email) == "" || strings.TrimSpace(password) == "" {
		return nil, fmt.Errorf("--email and --password are required: the evidence issuer is the instance operator's")
	}
	endpoints := sim.ResolveEndpoints(server, "", "", tls)
	return userclient.NewAdminSession(nil, endpoints.UserGraphQL, email, password).WithOTP(otpFunc(otpFlag(cmd))), nil
}

func newBulkChangeEvidenceCommand() *cobra.Command {
	command := &cobra.Command{
		Use:   "evidence",
		Short: "Preview. Export, verify and publish trust for signed bulk-change evidence",
		Long: "Preview. A bulk change's evidence is one signed file: what the instance recorded about the change, captured from one consistent view and signed with the instance's evidence key.\n\n" +
			"An auditor verifies it offline with verify, against the instance's public trust document and issuer ID, which the instance operator hands over through a channel of their own (trust).",
	}
	export := &cobra.Command{
		Use:   "export TOKEN",
		Short: "Preview. Download one bulk change's signed evidence file",
		Long: "Preview. Download one bulk change's signed evidence file to --out.\n\n" +
			"Needs device:read and fleet:export-evidence, as a person with a whole-tenant membership, and an instance reached over HTTPS (--tls). " +
			"The file is written to --out only once it has arrived complete and names this tenant and change; a failed download leaves --out as it was. " +
			"Verify it with dcctl bulk-change evidence verify.",
		Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runBulkChangeEvidenceExport,
	}
	export.Flags().String("out", "", "Preview. File to write the evidence to (required)")
	_ = export.MarkFlagRequired("out")

	verify := &cobra.Command{
		Use:   "verify FILE",
		Short: "Preview. Verify an evidence file offline against trusted public keys",
		Long: "Preview. Verify an evidence file offline. Reads only local files and never contacts an instance.\n\n" +
			"--trust is the instance's public trust document, --issuer its evidence issuer ID, and --tenant the tenant the file must belong to: " +
			"take all three from the instance operator, not from the file. --tenant is required here as everywhere in bulk-change. " +
			"--change, when given, must be the file's bulk change token.\n\n" +
			"Exits non-zero on any failure, and prints the verified issuer, tenant, change, capture time, evidence state and trust document ID only after every check passed.",
		Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runBulkChangeEvidenceVerify,
	}
	verify.Flags().String("trust", "", "Preview. Trusted public key document from the instance operator (required)")
	verify.Flags().String("issuer", "", "Preview. Expected evidence issuer ID, from the instance operator (required)")
	verify.Flags().String("change", "", "Preview. Expected bulk change token, if known")
	_ = verify.MarkFlagRequired("trust")
	_ = verify.MarkFlagRequired("issuer")

	trust := &cobra.Command{
		Use:   "trust",
		Short: "Preview. Instance operator: write the instance's public evidence trust document",
		Long: "Preview. Write the instance's public evidence trust document to --out and print its issuer ID. For the instance operator: " +
			"it signs in with an identity holding settings:read, selects no tenant, and needs HTTPS (--tls).\n\n" +
			"Hand the document and the issuer ID to auditors through a channel of your own. Write it again, and hand it over again, after any evidence key is activated, retired or revoked, and after a restore.",
		Args: cobra.NoArgs, SilenceUsage: true, RunE: runBulkChangeEvidenceTrust,
	}
	trust.Flags().String("out", "", "Preview. File to write the trust document to (required)")
	_ = trust.MarkFlagRequired("out")

	initialize := &cobra.Command{
		Use:   "initialize",
		Short: "Preview. Instance operator: create the instance's evidence issuer",
		Long: "Preview. Create the instance's evidence issuer and its first signing key, and print the issuer ID. " +
			"Until this has run, every evidence download is refused. Running it again changes nothing and prints the same ID. " +
			"For the instance operator: it signs in with an identity holding settings:write, selects no tenant, and needs HTTPS (--tls).",
		Args: cobra.NoArgs, SilenceUsage: true, RunE: runBulkChangeEvidenceInitialize,
	}
	command.AddCommand(export, verify, trust, initialize)
	return command
}

func runBulkChangeEvidenceExport(cmd *cobra.Command, args []string) error {
	// HTTPS is checked before anything signs in or asks the instance a question.
	endpoint, err := bulkChangeEvidenceEndpoint(cmd)
	if err != nil {
		return err
	}
	if err := bulkchange.RequireHTTPS(endpoint); err != nil {
		return err
	}
	client, endpoint, err := bulkChangeSession(cmd)
	if err != nil {
		return err
	}
	tenant, _ := cmd.Flags().GetString("tenant")
	out, _ := cmd.Flags().GetString("out")
	api := bulkchange.API{Client: client, Endpoint: endpoint}
	if err := api.ExportEvidence(cmd.Context(), tenant, args[0], out); err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Wrote %s. Verify it with dcctl bulk-change evidence verify.\n", out)
	return err
}

func runBulkChangeEvidenceVerify(cmd *cobra.Command, args []string) error {
	trust, _ := cmd.Flags().GetString("trust")
	issuer, _ := cmd.Flags().GetString("issuer")
	tenant, _ := cmd.Flags().GetString("tenant")
	change, _ := cmd.Flags().GetString("change")
	if strings.TrimSpace(tenant) == "" {
		return fmt.Errorf("--tenant is required: a file is verified as one expected tenant's")
	}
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

func operatorTarget(cmd *cobra.Command) (bulkchange.AdminQuerier, string, error) {
	endpoint, err := bulkChangeEvidenceEndpoint(cmd)
	if err != nil {
		return nil, "", err
	}
	adminURL, err := bulkchange.AdminEndpoint(endpoint)
	if err != nil {
		return nil, "", err
	}
	admin, err := bulkChangeAdminSession(cmd)
	if err != nil {
		return nil, "", err
	}
	return admin, adminURL, nil
}

func runBulkChangeEvidenceTrust(cmd *cobra.Command, _ []string) error {
	admin, adminURL, err := operatorTarget(cmd)
	if err != nil {
		return err
	}
	out, _ := cmd.Flags().GetString("out")
	issuer, err := bulkchange.ExportEvidenceTrust(cmd.Context(), admin, adminURL, out)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Issuer %s\nWrote %s\n", issuer, out)
	return err
}

func runBulkChangeEvidenceInitialize(cmd *cobra.Command, _ []string) error {
	admin, adminURL, err := operatorTarget(cmd)
	if err != nil {
		return err
	}
	issuer, err := bulkchange.InitializeEvidenceIssuer(cmd.Context(), admin, adminURL)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(cmd.OutOrStdout(), "Issuer %s\n", issuer)
	return err
}
