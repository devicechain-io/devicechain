// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

const deviceCredentialsQuery = `query DeviceCredentialHistory($device: String!, $page: Int!, $size: Int!, $before: ID) {
  deviceCredentials(criteria: {device: $device, pageNumber: $page, pageSize: $size}) {
    results { token credentialType enabled expiresAt }
  }
  deviceCertificateRenewals(deviceToken: $device, pageSize: $size, beforeId: $before) {
    id predecessorToken replacementToken predecessorFingerprint replacementFingerprint
    predecessorExpiresAt createdAt firstUsedAt retiredAt supersededAt
  }
}`

func newDeviceCredentialsCmd() *cobra.Command {
	var page, size int32
	var before string
	cmd := &cobra.Command{
		Use:          "credentials DEVICE_TOKEN",
		Short:        "Show a device's credentials and certificate renewal history as JSON",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(args[0]) == "" {
				return fmt.Errorf("a device token is required")
			}
			if page < 1 || size < 1 || size > 1000 {
				return fmt.Errorf("--page must be positive and --page-size must be between 1 and 1000")
			}
			for _, name := range []string{"tenant", "email", "password"} {
				value, _ := cmd.Flags().GetString(name)
				if strings.TrimSpace(value) == "" {
					return fmt.Errorf("--%s is required", name)
				}
			}
			sessions, endpoint, err := tenantSessions(cmd)
			if err != nil {
				return err
			}
			vars := map[string]any{"device": args[0], "page": page, "size": size}
			if before != "" {
				vars["before"] = before
			}
			var data struct {
				DeviceCredentials struct {
					Results json.RawMessage
				}
				DeviceCertificateRenewals json.RawMessage
			}
			if err := sessions(otpFunc(otpFlag(cmd))).Query(cmd.Context(), endpoint, deviceCredentialsQuery, vars, &data); err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(map[string]json.RawMessage{
				"credentials":         data.DeviceCredentials.Results,
				"certificateRenewals": data.DeviceCertificateRenewals,
			})
		},
	}
	flags := cmd.Flags()
	flags.StringP("server", "s", "localhost", "instance host for platform API calls")
	flags.Bool("tls", true, "use HTTPS for platform endpoints")
	flags.StringP("tenant", "t", "", "tenant that owns the device")
	flags.String("email", "", "tenant identity with device:write")
	flags.String("password", "", "password for the tenant identity")
	flags.String("otp", "", otpFlagHelp)
	flags.Int32Var(&page, "page", 1, "credentials page number")
	flags.Int32Var(&size, "page-size", 100, "maximum entries per list")
	flags.StringVar(&before, "before-renewal", "", "show renewals older than this renewal ID")
	addInstanceTargetFlags(cmd)
	return cmd
}
