// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/spf13/cobra"
)

const deviceTokenQuarantineQuery = `query DeviceTokenQuarantine($token: String!) {
  deviceTokenQuarantine(token: $token) { deletionGeneration quarantined availableAt }
}`

func newDeviceTokenQuarantineCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token-quarantine <token>",
		Short: "Show a deleted device token's quarantine status as JSON",
		Long: `Read a deleted device token's quarantine status as an operator with device:write.

The JSON result includes the deletionGeneration to pass to recover-token,
whether the token is quarantined, and availableAt in UTC when the server
can report when ordinary reuse is allowed. An availableAt of null means
there is no pending reuse time to report. The result is null when there
is no deletion record for the token.`,
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(args[0]) == "" {
				return errors.New("a device token is required")
			}
			session, _, endpoint, err := tenantSessions(cmd, false)
			if err != nil {
				return err
			}
			var data struct {
				DeviceTokenQuarantine json.RawMessage
			}
			vars := map[string]any{"token": args[0]}
			if err := session.Query(cmd.Context(), endpoint, deviceTokenQuarantineQuery, vars, &data); err != nil {
				return err
			}
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			return enc.Encode(data.DeviceTokenQuarantine)
		},
	}
	flags := cmd.Flags()
	flags.StringP("server", "s", "localhost", "instance host for platform API calls")
	flags.Bool("tls", true, "use HTTPS for platform endpoints")
	flags.StringP("tenant", "t", "", "tenant ID or visible name of the token owner")
	flags.String("email", "", "tenant identity with device:write")
	flags.String("password", "", "password for the tenant identity")
	flags.String("otp", "", otpFlagHelp)
	addInstanceTargetFlags(cmd)
	for _, name := range []string{"tenant", "email", "password"} {
		_ = cmd.MarkFlagRequired(name)
	}
	return cmd
}
