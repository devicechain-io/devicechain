// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"errors"
	"fmt"
	"slices"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/apiclient"
	"github.com/devicechain-io/dcctl/sim"
	"github.com/spf13/cobra"
)

func newDeviceRecoverTokenCmd() *cobra.Command {
	var tenant, email, password, deviceType, fingerprint string
	command := &cobra.Command{
		Use:   "recover-token <token>",
		Short: "Authorize early reuse of a deleted device token",
		Long: `Authorize early reuse of a quarantined token as an operator with device:write.

With --certificate-fingerprint, authorize one verified registration for the exact
token and SHA-256 leaf fingerprint. Connect the certificate device to claim it.
With --device-type, create the device using the quarantine override.
Both operations are audited. Strict MQTT still requires the broker drain.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			server, tls, err := targetFlags(cmd)
			if err != nil {
				return err
			}
			endpoints := sim.ResolveEndpoints(server, "", "", tls)
			session := apiclient.NewTenantSession(nil, endpoints.UserGraphQL, email, password, tenant,
				recordedEndpointVersions(cmd, endpoints.DeviceMgmtGraphQL)...).WithOTP(otpFunc(otpFlag(cmd)))
			token := args[0]
			if fingerprint != "" {
				const recoverCertificate = `mutation RecoverCertificateToken($token: String!, $fingerprint: String!) {
					recoverDeletedCertificateToken(deviceToken: $token, certificateFingerprint: $fingerprint)
				}`
				var result struct{ RecoverDeletedCertificateToken bool }
				err := session.Query(cmd.Context(), endpoints.DeviceMgmtGraphQL, recoverCertificate,
					map[string]any{"token": token, "fingerprint": fingerprint}, &result)
				if err != nil {
					return err
				}
				if !result.RecoverDeletedCertificateToken {
					return fmt.Errorf("recovery was not authorized for device token %q", token)
				}
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "Authorized certificate registration for %s.\n", token)
				return err
			}
			const create = `mutation RecoverDeviceToken($request: DeviceCreateRequest) {
				createDevice(request: $request, overrideQuarantine: true) { token }
			}`
			var result struct{ CreateDevice struct{ Token string } }
			if err := session.Query(cmd.Context(), endpoints.DeviceMgmtGraphQL, create, map[string]any{
				"request": map[string]any{"token": token, "deviceTypeToken": deviceType},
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
	flags.StringVar(&deviceType, "device-type", "", "device type for an immediate create")
	flags.StringVar(&fingerprint, "certificate-fingerprint", "", "SHA-256 hex fingerprint of the exact certificate to register")
	for _, name := range []string{"tenant", "email", "password"} {
		_ = command.MarkFlagRequired(name)
	}
	command.MarkFlagsOneRequired("device-type", "certificate-fingerprint")
	command.MarkFlagsMutuallyExclusive("device-type", "certificate-fingerprint")
	return command
}
