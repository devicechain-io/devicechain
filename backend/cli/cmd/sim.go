// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
)

// simCmd is the parent command for creating and driving DeviceChain simulations
// (ADR-035). dcctl mints each sim a scoped identity via the instance admin surface
// and then drives its lifecycle through the sim process's own control API — dcctl
// is the only admin caller; the sim runner never touches /admin/graphql.
var simCmd = &cobra.Command{
	Use:   "sim",
	Short: "Create and drive DeviceChain simulations",
	Long: `Create and drive standalone DeviceChain simulations.

'sim create' mints a scoped per-sim identity + tenant on the instance and writes a
handshake file the dc-simulator process reads to come up. 'sim start/stop/status'
drive an already-running sim through its control API; 'sim destroy' tears the
scoped identity and the tenant back down.

The superuser password comes from --admin-password, else $` + adminPasswordEnv + `, else the
instance's own Secret on the cluster (read through --kube-context, or the context the
instance was bootstrapped on).`,
}

// adminPasswordEnv supplies the superuser password without putting it on a command
// line, where every process listing would show it.
const adminPasswordEnv = "DC_ADMIN_PASSWORD"

func init() {
	simCmd.PersistentFlags().StringP("server", "s", "localhost", "instance host for platform API calls")
	simCmd.PersistentFlags().StringP("instance", "i", "devicechain", "instance id (the literal event-ingress path segment; must match the deployed instance.id)")
	simCmd.PersistentFlags().String("admin-email", auth.DefaultSuperuserEmail, "superuser identity that mints the scoped sim identity")
	// 🔴 NO DEFAULT. It used to be the literal every instance was seeded with; dcctl now
	// generates the password per instance, so the only true default is that instance's
	// own Secret — see resolveAdminPassword.
	simCmd.PersistentFlags().String("otp", "", otpFlagHelp)
	simCmd.PersistentFlags().String("admin-password", "", "superuser password (default: $"+adminPasswordEnv+", else read from the instance's Secret on the cluster)")
	simCmd.PersistentFlags().String("kube-context", "", "kube-context to read the superuser password from when none is given (default: the one the instance was bootstrapped on)")
	simCmd.PersistentFlags().Bool("tls", false, "use https/wss for platform endpoints")
	simCmd.PersistentFlags().String("control-addr", "http://localhost:8090", "override the control API address for 'sim create' only. By default it reuses the saved address if possible or chooses a localhost port from 8090 to 8189. Other commands use the saved address")

	rootCmd.AddCommand(simCmd)
}

// readSuperuserPassword is the cluster read, indirected so the resolution order can be
// tested without one.
var readSuperuserPassword = func(ctx context.Context, kubeContext, instance string) (string, error) {
	binding, source := bootstrap.ResolveBinding(bootstrap.Options{Instance: instance, KubeContext: kubeContext})
	if source == bootstrap.BindingUnreadable {
		return "", fmt.Errorf("the record of which cluster instance %q lives on could not be read; pass --kube-context", instance)
	}
	// The same refusal, word for word, that upgrade and destroy make: it names the way
	// out when the record is what is wrong, which a sim-only message had left off.
	if err := bootstrap.RefuseConflictingContext(source, binding, kubeContext, instance); err != nil {
		return "", err
	}
	return bootstrap.ReadSuperuserPassword(ctx, binding.KubeContext, instance)
}

// resolveAdminPassword settles the superuser password a sim command signs in with:
// the flag, else the environment, else the instance's generated Secret.
//
// It never returns an empty password. A failure to read the Secret names both ways of
// supplying the password instead, and never echoes a value.
func resolveAdminPassword(cmd *cobra.Command, instance string) (string, error) {
	if pw, _ := cmd.Flags().GetString("admin-password"); pw != "" {
		return pw, nil
	}
	if pw := os.Getenv(adminPasswordEnv); pw != "" {
		return pw, nil
	}
	kubeContext, _ := cmd.Flags().GetString("kube-context")
	pw, err := readSuperuserPassword(cmd.Context(), kubeContext, instance)
	if err != nil {
		return "", fmt.Errorf("no superuser password was given (--admin-password or $%s) and it could not be "+
			"read from the cluster: %w%s", adminPasswordEnv, err, otherInstancesHint(instance))
	}
	return pw, nil
}

// otherInstancesHint names the instances recorded on this machine when the one asked for has
// no record. --instance defaults to "devicechain", so an operator whose instance has another
// name meets "context kind-devicechain does not exist" with nothing pointing at the cause.
// This only SAYS what exists; it never retargets the command, so a script that passes
// --instance (or relies on the default) behaves exactly as before. Empty when the instance
// is recorded, or when nothing is.
func otherInstancesHint(instance string) string {
	if _, err := bootstrap.ReadInstanceRecord(instance); err == nil {
		return ""
	}
	known, err := bootstrap.ListInstances()
	if err != nil {
		return ""
	}
	var names []string
	for _, k := range known {
		if k.Instance != instance {
			names = append(names, k.Instance)
		}
	}
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("\nno instance named %q is recorded on this machine (--instance defaults to \"devicechain\"); "+
		"instances that are: %s. Pass --instance <name> to choose one.", instance, strings.Join(names, ", "))
}
