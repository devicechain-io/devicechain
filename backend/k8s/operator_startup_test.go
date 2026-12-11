// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dcv1alpha1 "github.com/devicechain-io/dc-k8s/api/v1alpha1"
	"github.com/devicechain-io/dc-k8s/internal/manageropts"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

// Run each mode in a separate process so main owns its flag set, scheme and signals.
func TestOperatorProcess(t *testing.T) {
	separator := slices.Index(os.Args, "--")
	if separator < 0 || os.Getenv("DC_TEST_OPERATOR_PROCESS") != "1" {
		return
	}
	os.Args = append(os.Args[:1], os.Args[separator+1:]...)
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ExitOnError)
	main()
}

func TestOperatorWatchesFleetManagerOnlyWhenEnabled(t *testing.T) {
	const namespace = "fleet-startup"
	dir := t.TempDir()
	auditPath := filepath.Join(dir, "audit.jsonl")
	policyPath := filepath.Join(dir, "audit-policy.yaml")
	require.NoError(t, os.WriteFile(policyPath, []byte(`apiVersion: audit.k8s.io/v1
kind: Policy
omitStages: [ResponseStarted, ResponseComplete, Panic]
rules:
- level: Metadata
  verbs: [list, watch]
  resources:
  - group: core.devicechain.io
    resources: [instances, fleetmanagers]
`), 0o600))
	bases := filepath.Join("config", "crd", "bases")
	env := &envtest.Environment{
		CRDDirectoryPaths: []string{
			filepath.Join(bases, "core.devicechain.io_instances.yaml"),
			filepath.Join(bases, "core.devicechain.io_fleetmanagers.yaml"),
		},
		ErrorIfCRDPathMissing: true,
	}
	env.ControlPlane.GetAPIServer().Configure().
		Append("audit-policy-file", policyPath).
		Append("audit-log-path", auditPath)
	cfg, err := env.Start()
	require.NoError(t, err, "starting the operator test API server (requires KUBEBUILDER_ASSETS)")
	t.Cleanup(func() { require.NoError(t, env.Stop()) })
	operatorUser, err := env.AddUser(envtest.User{Name: "operator-startup", Groups: []string{"system:masters"}}, nil)
	require.NoError(t, err)
	kubeconfig, err := operatorUser.KubeConfig()
	require.NoError(t, err)
	configPath := filepath.Join(dir, "kubeconfig")
	require.NoError(t, os.WriteFile(configPath, kubeconfig, 0o600))
	kube, err := kubernetes.NewForConfig(cfg)
	require.NoError(t, err)
	_, err = kube.CoreV1().Namespaces().Create(t.Context(), &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: namespace},
	}, metav1.CreateOptions{})
	require.NoError(t, err)

	testScheme := runtime.NewScheme()
	require.NoError(t, dcv1alpha1.AddToScheme(testScheme))
	c, err := client.New(cfg, client.Options{Scheme: testScheme})
	require.NoError(t, err)
	require.NoError(t, c.Create(t.Context(), &dcv1alpha1.FleetManager{
		ObjectMeta: metav1.ObjectMeta{Name: "cluster"},
		Spec:       dcv1alpha1.FleetManagerSpec{Namespace: namespace},
	}))

	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{name: "omitted", want: "instances"},
		{name: "false", args: []string{"--fleet-manager=false"}, want: "instances"},
		{name: "enabled", args: []string{"--fleet-manager=true", "--leader-elect"}, want: "fleetmanagers"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var offset int64
			before, err := os.Stat(auditPath)
			if !errors.Is(err, os.ErrNotExist) {
				require.NoError(t, err)
				offset = before.Size()
			}
			requests := func(resource, verb string) bool {
				data, err := os.ReadFile(auditPath)
				if errors.Is(err, os.ErrNotExist) {
					return false
				}
				if err != nil {
					t.Error(err)
					return false
				}
				for line := range strings.SplitSeq(string(data[offset:]), "\n") {
					var event struct {
						User      struct{ Username string }
						Verb      string
						ObjectRef struct{ Resource string }
					}
					if json.Unmarshal([]byte(line), &event) == nil && event.User.Username == "operator-startup" &&
						event.ObjectRef.Resource == resource && event.Verb == verb {
						return true
					}
				}
				return false
			}
			logs := startOperatorProcess(t, configPath, namespace, tc.args...)
			awaitOperator(t, logs, func(string) bool { return requests(tc.want, "watch") }, tc.want+" watch")
			if tc.want == "instances" {
				awaitOperator(t, logs, func(log string) bool {
					return strings.Contains(log, "Starting workers") && strings.Contains(log, `"controller": "instance"`)
				}, "Instance workers")
				require.Never(t, func() bool {
					return requests("fleetmanagers", "list") || requests("fleetmanagers", "watch")
				}, time.Second, 20*time.Millisecond, "default operator requested FleetManager resources")
				return
			}
			awaitOperator(t, logs, func(log string) bool { return strings.Contains(log, "observed Preview FleetManager") }, "FleetManager observation")
			leases := kube.CoordinationV1().Leases(namespace)
			lease, err := leases.Get(t.Context(), "dc-fleet-manager", metav1.GetOptions{})
			require.NoError(t, err, "FleetManager must use its dedicated Lease in POD_NAMESPACE")
			require.NotEmpty(t, lease.Spec.HolderIdentity)
			defaults := manageropts.BindManagerFlags(flag.NewFlagSet("default", flag.ContinueOnError))
			require.NotEqual(t, defaults.LeaderElectionID, lease.Name)
		})
	}
}

func startOperatorProcess(t *testing.T, kubeconfig, namespace string, mode ...string) string {
	t.Helper()
	process, err := os.Executable()
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	args := []string{"-test.run=^TestOperatorProcess$", "--", "--metrics-bind-address=0", "--health-probe-bind-address=0"}
	cmd := exec.CommandContext(ctx, process, append(args, mode...)...)
	cmd.Env = append(os.Environ(), "DC_TEST_OPERATOR_PROCESS=1", "KUBECONFIG="+kubeconfig, "POD_NAMESPACE="+namespace)
	logPath := filepath.Join(t.TempDir(), "operator.log")
	logFile, err := os.Create(logPath)
	require.NoError(t, err)
	defer logFile.Close()
	cmd.Stdout, cmd.Stderr = logFile, logFile
	require.NoError(t, cmd.Start())
	t.Cleanup(func() {
		cancel()
		_ = cmd.Wait()
	})
	return logPath
}

func awaitOperator(t *testing.T, logs string, observed func(string) bool, want string) {
	t.Helper()
	if !assert.Eventually(t, func() bool {
		output, _ := os.ReadFile(logs)
		return observed(string(output))
	}, 15*time.Second, 20*time.Millisecond, "operator did not reach %s", want) {
		output, _ := os.ReadFile(logs)
		t.Fatalf("operator log:\n%s", output)
	}
}
