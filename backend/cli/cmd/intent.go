// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dcctl/intent"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

var intentSession = newIntentSession

func newIntentSession(cmd *cobra.Command) (intent.Client, string, error) {
	tenant, _ := cmd.Flags().GetString("tenant")
	email, _ := cmd.Flags().GetString("email")
	password, _ := cmd.Flags().GetString("password")
	if strings.TrimSpace(tenant) == "" {
		return nil, "", fmt.Errorf("--tenant is required: intents are per-tenant, and there is no default")
	}
	if strings.TrimSpace(email) == "" || strings.TrimSpace(password) == "" {
		return nil, "", fmt.Errorf("--email and --password are required: intents are authorized as the signed-in tenant member")
	}
	sessions, endpoint, err := tenantSessions(cmd)
	if err != nil {
		return nil, "", err
	}
	endpoint = strings.TrimSuffix(endpoint, "/api/device-management/graphql") + "/api/automation/graphql"
	return intent.NewClient(sessions(otpFunc(otpFlag(cmd)))), endpoint, nil
}

func newIntentCommand() *cobra.Command {
	parent := &cobra.Command{Use: "intent", Short: "Preview. Read tenant intents", Long: "Preview. Read tenant intents using your own tenant identity. Requires intent:read; scoped members and service tokens are refused. Intents observe the desired record and never act on devices in this release."}
	flags := parent.PersistentFlags()
	flags.StringP("tenant", "t", "", "tenant to inspect (required)")
	flags.StringP("server", "s", "localhost", "instance host for platform API calls")
	addInstanceTargetFlags(parent)
	flags.Bool("tls", false, "use https for platform endpoints")
	flags.String("email", "", "tenant member sign-in identity (required)")
	flags.String("password", "", "password for the identity (required)")
	flags.String("otp", "", otpFlagHelp)
	flags.BoolP("help", "h", false, "help for intents")
	flags.VisitAll(func(f *pflag.Flag) { f.Usage = "Preview. " + f.Usage })
	for _, name := range []string{"list", "get", "versions"} {
		c := &cobra.Command{Use: name + " TOKEN", Args: cobra.ExactArgs(1), SilenceUsage: true, RunE: runIntentRead}
		switch name {
		case "list":
			c.Use, c.Args = "list", cobra.NoArgs
			c.Short = "Preview. List every page of tenant intents"
			c.Flags().String("lifecycle", "", "Preview. Filter by DRAFT, SHADOW, ACTIVE, SUSPENDED or RETIRED")
		case "get":
			c.Short = "Preview. Read an intent and its draft spec and digest"
		case "versions":
			c.Short = "Preview. Read every page of an intent's published versions"
		}
		c.Long = c.Short + ". Requires intent:read; scoped members and service tokens are refused.\n\nUse -o table or -o json. Unsupported instances and clusters still upgrading return an error; retry after the upgrade. Server refusal codes are preserved. Version numbers and epoch are identifiers, not device counts."
		c.Flags().StringP("output", "o", "table", "Preview. Output format: table or json")
		parent.AddCommand(c)
	}
	return parent
}

func runIntentRead(cmd *cobra.Command, args []string) error {
	format, _ := cmd.Flags().GetString("output")
	if format != "table" && format != "json" {
		return fmt.Errorf("unknown output format %q: expected table or json", format)
	}
	client, endpoint, err := intentSession(cmd)
	if err != nil {
		return err
	}
	api := &intent.API{Client: client, Endpoint: endpoint}
	var value any
	switch cmd.Name() {
	case "list":
		lifecycle, _ := cmd.Flags().GetString("lifecycle")
		value, err = api.List(cmd.Context(), lifecycle)
	case "get":
		value, err = api.Get(cmd.Context(), args[0])
	case "versions":
		value, err = api.Versions(cmd.Context(), args[0])
	default:
		return fmt.Errorf("unknown intent command %q", cmd.Name())
	}
	if err != nil {
		return err
	}
	return intent.Print(cmd.OutOrStdout(), value, format)
}

func init() { rootCmd.AddCommand(newIntentCommand()) }
