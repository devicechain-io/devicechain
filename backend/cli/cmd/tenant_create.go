// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/emailaddr"
	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/google/uuid"
	"github.com/spf13/cobra"
)

const createTenantDocument = `mutation($id:String!,$name:String!,$tier:String!){createTenant(request:{token:$id,name:$name,tierToken:$tier}){token}}`

const tenantRegistryDocument = `query{tenants{token name enabled purgeState tier{token}}}`

type tenantAttempt struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Tier string `json:"tier"`
}

var tenantAdminQuery = func(cmd *cobra.Command, server string, tls bool, email, password string) func(context.Context, string, string, map[string]any, any) error {
	return apiclient.NewAdminSession(nil, sim.ResolveEndpoints(server, "", "", tls).UserGraphQL,
		email, password, recordedEndpointVersions(cmd, sim.AdminURL(server, tls))...).WithOTP(otpFunc(otpFlag(cmd))).Query
}

func init() { rootCmd.AddCommand(newTenantCommand()) }

func newTenantCommand() *cobra.Command {
	tenant := &cobra.Command{Use: "tenant", Short: "Manage tenants on an instance"}
	create := &cobra.Command{
		Use: "create", Short: "Create a tenant or resume a saved creation",
		Long: "Create an enabled tenant with the given name and tier using an operator identity. " +
			"dcctl saves the request locally before sending it. After a lost answer, use --resume with the same instance and email.",
		Example: `  dcctl tenant create --name "Acme Manufacturing" --tier silver --email ops@example.com --password '<password>'
  dcctl tenant create --resume --email ops@example.com --password '<password>'`,
		Args: cobra.NoArgs, SilenceUsage: true, RunE: runTenantCreate,
	}
	tenant.PersistentFlags().StringP("server", "s", "localhost", "instance host for platform API calls")
	addInstanceTargetFlags(tenant)
	tenant.PersistentFlags().Bool("tls", false, "use https for platform endpoints")
	tenant.PersistentFlags().String("email", "", "operator identity to authenticate as (required)")
	tenant.PersistentFlags().String("password", "", "password for the operator identity (required)")
	tenant.PersistentFlags().String("otp", "", otpFlagHelp)
	create.Flags().String("name", "", "tenant display name (required for a new attempt)")
	create.Flags().String("tier", "", "tenant tier token (required for a new attempt)")
	create.Flags().String("id", "", "explicit tenant ID (default: generate a UUIDv4)")
	create.Flags().Bool("resume", false, "resend the saved attempt for this instance and operator")
	create.Flags().StringP("output", "o", "table", "output format: table or json")
	create.MarkFlagsMutuallyExclusive("resume", "name")
	create.MarkFlagsMutuallyExclusive("resume", "tier")
	create.MarkFlagsMutuallyExclusive("resume", "id")
	tenant.AddCommand(create)
	return tenant
}

func runTenantCreate(cmd *cobra.Command, _ []string) error {
	flags := cmd.Flags()
	email, _ := flags.GetString("email")
	password, _ := flags.GetString("password")
	email, err := emailaddr.Canonical(email)
	if err != nil || password == "" {
		return fmt.Errorf("a valid --email and --password are required")
	}
	output, _ := flags.GetString("output")
	if output != "table" && output != "json" {
		return fmt.Errorf("--output must be table or json")
	}
	resume, _ := flags.GetBool("resume")
	id, _ := flags.GetString("id")
	name, _ := flags.GetString("name")
	tier, _ := flags.GetString("tier")
	attempt := tenantAttempt{id, strings.TrimSpace(name), strings.TrimSpace(tier)}
	if !resume && (attempt.Name == "" || attempt.Tier == "") {
		return fmt.Errorf("--name and --tier are required")
	}
	if err := core.ValidateToken(id); flags.Changed("id") && err != nil {
		return fmt.Errorf("invalid --id: %w", err)
	}
	server, tls, err := targetFlags(cmd)
	if err != nil {
		return err
	}
	adminURL := sim.AdminURL(server, tls)
	path, lock, err := lockTenantAttempt(adminURL, email)
	if err != nil {
		return err
	}
	defer lock.Close()
	saved, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(saved, &attempt); err != nil || core.ValidateToken(attempt.ID) != nil || attempt.Name == "" || attempt.Tier == "" {
			return fmt.Errorf("invalid saved tenant attempt at %s", path)
		}
		if !resume {
			return fmt.Errorf("tenant ID %q has a saved attempt at %s; use --resume", attempt.ID, path)
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	case resume:
		return fmt.Errorf("no saved tenant attempt for this instance and operator")
	default:
		if attempt.ID == "" {
			attempt.ID = uuid.NewString()
		}
		if err := saveTenantAttempt(path, attempt); err != nil {
			return err
		}
	}

	query := tenantAdminQuery(cmd, server, tls, email, password)
	var roster struct {
		Tenants []struct {
			Token, Name, PurgeState string
			Enabled                 bool
			Tier                    struct{ Token string }
		}
	}
	readRegistry := func() error {
		roster.Tenants = nil
		return query(cmd.Context(), adminURL, tenantRegistryDocument, nil, &roster)
	}
	if readRegistry() == nil {
		for _, row := range roster.Tenants {
			if strings.TrimSpace(row.Name) == attempt.Name && (!resume || row.Token != attempt.ID) {
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: tenant name %q is already in use by ID %q\n", attempt.Name, row.Token)
				break
			}
		}
	}
	var result struct{ CreateTenant struct{ Token string } }
	err = query(cmd.Context(), adminURL, createTenantDocument,
		map[string]any{"id": attempt.ID, "name": attempt.Name, "tier": attempt.Tier}, &result)
	switch {
	case userclient.AllHaveCode(err, "TENANT_DELETED"):
		return errors.Join(fmt.Errorf("tenant ID %q is permanently reserved because it was used by a deleted tenant: %w", attempt.ID, err), os.Remove(path))
	case userclient.AllHaveCode(err, conflict.Code):
		if lookupErr := readRegistry(); lookupErr != nil {
			err = fmt.Errorf("CONFLICT: tenant lookup failed: %w", lookupErr)
			break
		}
		err = fmt.Errorf("CONFLICT: no active tenant matched the submitted ID, name and tier")
		for _, row := range roster.Tenants {
			if row.Token == attempt.ID && !iam.PurgeState(row.PurgeState).Deleted() && row.Enabled &&
				row.Name == attempt.Name && row.Tier.Token == attempt.Tier {
				err = nil
				break
			}
		}
	case err == nil && result.CreateTenant.Token != attempt.ID:
		err = fmt.Errorf("create response did not confirm the submitted ID")
	}
	if err != nil {
		return tenantCreateFailure(attempt, path, resume, err, func() (bool, error) {
			if err := readRegistry(); err != nil {
				return false, err
			}
			for _, row := range roster.Tenants {
				if row.Token == attempt.ID {
					return true, nil
				}
			}
			return false, nil
		}, func() error { return os.Remove(path) })
	}
	if output == "json" {
		err = json.NewEncoder(cmd.OutOrStdout()).Encode(attempt)
	} else {
		_, err = fmt.Fprintf(cmd.OutOrStdout(), "Created tenant %q (ID %s)\n", attempt.Name, attempt.ID)
	}
	if err != nil {
		return err
	}
	return os.Remove(path)
}

// Sign-in problems are not an answer to the create request itself: the identity was not
// accepted, or needs a second factor, before the request was judged.
var signInCodes = map[string]bool{
	"UNAUTHENTICATED": true, "MFA_CHALLENGE": true, "MFA_CHALLENGE_EXPIRED": true, "MFA_ENROLLMENT_REQUIRED": true,
	"MFA_REQUIRED": true, "SECOND_FACTOR_REQUIRED": true, "STEP_UP_REQUIRED": true, "THROTTLED": true,
}

// tenantCreateFailure says what became of the saved attempt, and removes it when nothing
// was created and resending the same request could never succeed. A lost answer, a
// failure that cannot be told from one, and a refusal on a resume where the ID may exist
// all keep it, because the next run must resend the same ID.
func tenantCreateFailure(attempt tenantAttempt, path string, resume bool, err error,
	idExists func() (bool, error), remove func() error) error {
	var gqlErr *userclient.GraphQLError
	refused := errors.As(err, &gqlErr) && len(gqlErr.Codes) > 0
	signIn := userclient.IsUnauthorized(err)
	if refused {
		for _, code := range gqlErr.Codes {
			if code == "" {
				refused = false
			}
			if signInCodes[code] {
				refused, signIn = false, true
			}
		}
	}
	switch {
	case signIn && resume:
		return fmt.Errorf("could not sign in, so nothing was sent (saved attempt kept at %s; fix the sign-in and use --resume): %w", path, err)
	case signIn:
		return errors.Join(fmt.Errorf("could not sign in, so nothing was created (saved attempt removed): %w", err), remove())
	case !refused:
		return fmt.Errorf("tenant creation unresolved for ID %q (saved attempt kept at %s; use --resume): %w", attempt.ID, path, err)
	case !resume:
		return errors.Join(fmt.Errorf("the server refused the request, so no tenant was created (saved attempt removed; run again with corrected flags): %w", err), remove())
	}
	exists, lookupErr := idExists()
	switch {
	case lookupErr != nil:
		return fmt.Errorf("the server refused the request, but the registry could not be read to confirm that ID %q does not exist (saved attempt kept at %s; use --resume): %w", attempt.ID, path, err)
	case exists:
		return fmt.Errorf("the server refused the request, but a tenant with ID %q exists (saved attempt kept at %s): %w", attempt.ID, path, err)
	}
	return errors.Join(fmt.Errorf("the server refused the request and ID %q does not exist, so nothing was created (saved attempt removed): %w", attempt.ID, err), remove())
}
