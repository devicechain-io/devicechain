// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

func newDeviceRecoverTokenCmd() *cobra.Command {
	var tenant, email, password, deviceType, fingerprint, generation string
	command := &cobra.Command{
		Use:   "recover-token <token>",
		Short: "Authorize early reuse of a deleted device token",
		Long: `Authorize early reuse of a quarantined token as an operator with device:write.

Run dcctl device token-quarantine <token> to read the current deletion generation.

With --certificate-fingerprint and --deletion-generation, authorize one verified
registration for this deletion and SHA-256 leaf fingerprint. Connect the device
to claim it.
With --device-type and --deletion-generation, create the device using the
quarantine override.
Both operations are audited. Strict MQTT still requires the broker drain.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			certificate := cmd.Flags().Changed("certificate-fingerprint")
			switch {
			case certificate && strings.TrimSpace(fingerprint) == "":
				return errors.New("--certificate-fingerprint must not be empty")
			case !certificate && strings.TrimSpace(deviceType) == "":
				return errors.New("--device-type must not be empty")
			case strings.TrimSpace(generation) == "":
				return errors.New("--deletion-generation is required")
			}
			server, tls, err := targetFlags(cmd)
			if err != nil {
				return err
			}
			endpoints := sim.ResolveEndpoints(server, "", "", tls)
			session := apiclient.NewTenantSession(nil, endpoints.UserGraphQL, email, password, tenant,
				recordedEndpointVersions(cmd, endpoints.DeviceMgmtGraphQL)...).WithOTP(otpFunc(otpFlag(cmd)))
			token := args[0]
			if certificate {
				const recoverCertificate = `mutation RecoverCertificateToken($token: String!, $fingerprint: String!, $generation: ID!) {
					recoverDeletedCertificateToken(deviceToken: $token, certificateFingerprint: $fingerprint, deletionGeneration: $generation)
				}`
				var result struct{ RecoverDeletedCertificateToken bool }
				err := session.Query(cmd.Context(), endpoints.DeviceMgmtGraphQL, recoverCertificate,
					map[string]any{"token": token, "fingerprint": fingerprint, "generation": generation}, &result)
				if err != nil {
					return err
				}
				if !result.RecoverDeletedCertificateToken {
					return fmt.Errorf("recovery was not authorized for device token %q", token)
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Authorized certificate registration for %s.\n", token)
				return err
			}
			const create = `mutation RecoverDeviceToken($request: DeviceCreateRequest, $generation: ID!) {
				createDevice(request: $request, overrideQuarantine: true, deletionGeneration: $generation) { token }
			}`
			var result struct{ CreateDevice struct{ Token string } }
			if err := session.Query(cmd.Context(), endpoints.DeviceMgmtGraphQL, create, map[string]any{
				"request": map[string]any{"token": token, "deviceTypeToken": deviceType}, "generation": generation,
			}, &result); err != nil {
				var refused *userclient.GraphQLError
				if errors.As(err, &refused) && slices.Contains(refused.Codes, "TOKEN_QUARANTINED") {
					return fmt.Errorf("TOKEN_QUARANTINED: %w", err)
				}
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "Created device %s.\n", result.CreateDevice.Token)
			return err
		},
	}
	flags := command.Flags()
	flags.StringP("server", "s", "localhost", "instance host for platform API calls")
	flags.Bool("tls", false, "use https for platform endpoints")
	addInstanceTargetFlags(command)
	flags.StringVarP(&tenant, "tenant", "t", "", "tenant that owns the token")
	flags.StringVar(&email, "email", "", "identity with device:write")
	flags.StringVar(&password, "password", "", "operator password")
	flags.String("otp", "", otpFlagHelp)
	flags.StringVar(&deviceType, "device-type", "", "device type token for an immediate create")
	flags.StringVar(&fingerprint, "certificate-fingerprint", "", "SHA-256 hex fingerprint of the exact certificate to register")
	flags.StringVar(&generation, "deletion-generation", "", "deletion generation returned by deviceTokenQuarantine")
	for _, name := range []string{"tenant", "email", "password"} {
		_ = command.MarkFlagRequired(name)
	}
	command.MarkFlagsOneRequired("device-type", "certificate-fingerprint")
	command.MarkFlagsMutuallyExclusive("device-type", "certificate-fingerprint")
	return command
}
