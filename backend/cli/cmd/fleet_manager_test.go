// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/bootstrap"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

type recordedFleetRun struct {
	install   *bootstrap.FleetManagerInstallOptions
	uninstall *bootstrap.FleetManagerUninstallOptions
}

func fleetManagerUnderTest(rec *recordedFleetRun, err error) *cobra.Command {
	return newFleetManagerCommand(fleetManagerRunner{
		install: func(_ context.Context, o bootstrap.FleetManagerInstallOptions, _ io.Writer) error {
			rec.install = &o
			return err
		},
		uninstall: func(_ context.Context, o bootstrap.FleetManagerUninstallOptions, _ io.Writer) error {
			rec.uninstall = &o
			return err
		},
	})
}

func runFleetManager(c *cobra.Command, args ...string) error {
	c.SetArgs(args)
	c.SetOut(io.Discard)
	c.SetErr(io.Discard)
	return c.Execute()
}

func TestFleetManagerCommandIsRegistered(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"fleet-manager", "install"})
	if err != nil || c.Name() != "install" || c.Parent().Name() != "fleet-manager" {
		t.Fatalf("dcctl fleet-manager install not registered: %v", err)
	}
}

func TestFleetProviderInstallCommand(t *testing.T) {
	c, _, err := rootCmd.Find([]string{"fleet-manager", "provider", "install"})
	if err != nil || c.CommandPath() != "dcctl fleet-manager provider install" {
		t.Fatalf("provider install not registered: %v", err)
	}
	if err := runFleetManager(fleetManagerUnderTest(&recordedFleetRun{}, nil), "provider", "install"); err == nil ||
		!strings.Contains(err.Error(), "provider install preflight refused") {
		t.Fatalf("provider install without --dry-run: %v", err)
	}
	contextName, namespace := "management", "fleet"
	var got bootstrap.ProviderInstallOptions
	sub := providerInstallCommand(&contextName, &namespace, func(_ context.Context, o bootstrap.ProviderInstallOptions, _ io.Writer) error {
		got = o
		return nil
	})
	err = runFleetManager(sub, "--plan", "plan.json", "--request", "initial-1", "--escrow", "escrow",
		"--passphrase-file", "pass", "--temporary-file", "temp", "--builtin-ca", "builtin.crt", "--console-ca", "console.crt",
		"--external-pins", "external.json", "--external-ca", "external.crt", "--dry-run", "--replace-pending-trust")
	want := bootstrap.ProviderInstallOptions{
		ProviderOptions: bootstrap.ProviderOptions{
			Context: "management", Namespace: "fleet", Plan: "plan.json", Request: "initial-1",
			Escrow: "escrow", PassphraseFile: "pass", TemporaryFile: "temp",
		},
		BuiltinCA: "builtin.crt", ConsoleCA: "console.crt", ExternalPins: "external.json", ExternalCA: "external.crt", DryRun: true, ReplacePendingTrust: true,
	}
	if err != nil || got != want {
		t.Fatalf("provider install got %+v, want %+v (err %v)", got, want, err)
	}
}

type refusingWriter struct{}

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("pipe closed") }

func TestProviderClusterGeneration(t *testing.T) {
	kube, ns := "management", "fleet"
	for _, tc := range []struct{ args, operation, generation string }{
		{"add", "add", ""},
		{"add --claim", "claim", ""},
		{"add --renew --generation=old", "renew", "old"},
		{"remove --generation=old", "remove", "old"},
		{"remove", "remove", ""},
		{"add --generation=old", "", ""},
		{"add --renew", "", ""},
		{"add --renew --claim --generation=old", "", ""},
	} {
		var got bootstrap.ProviderClusterOptions
		group := providerClusterCommand(&kube, &ns, func(_ context.Context, o bootstrap.ProviderClusterOptions, _ io.Writer) error {
			got = o
			return nil
		})
		args := append(strings.Fields(tc.args), "--cluster-id=east", "--remote-context=west", "--request=request-one")
		err := runFleetManager(group, args...)
		if (err != nil) != (tc.operation == "") || got.Operation != tc.operation || got.ExpectedGeneration != tc.generation ||
			err == nil && (got.ClusterID != "east" || got.RemoteContext != "west" || got.Context != kube || got.Namespace != ns || got.Request != "request-one") {
			t.Errorf("%s routing failed, got %s generation %s, error %v", tc.args, got.Operation, got.ExpectedGeneration, err)
		}
	}
}

// Scripts wait for this status to enroll the first operator, so nothing else may return it.
func TestProviderInstallOutcome(t *testing.T) {
	waiting, lost := bootstrap.ErrAwaitingEnrollment, errors.New("provider cluster lease lost or release unverified")
	const line = "provider-install-outcome: awaiting-enrollment\n"
	for name, tc := range map[string]struct {
		err    error
		refuse bool
		status int
		out    string
	}{
		"published":          {nil, false, 0, ""},
		"awaiting":           {waiting, false, 20, line},
		"lease lost as well": {errors.Join(waiting, lost), false, 1, ""},
		"joined alone":       {errors.Join(waiting), false, 1, ""},
		"wrapped":            {fmt.Errorf("install: %w", waiting), false, 1, ""},
		"other":              {lost, false, 1, ""},
		"line not written":   {waiting, true, 1, ""},
	} {
		t.Run(name, func(t *testing.T) {
			contextName, namespace := "management", "fleet"
			c := providerInstallCommand(&contextName, &namespace, func(context.Context, bootstrap.ProviderInstallOptions, io.Writer) error { return tc.err })
			var out bytes.Buffer
			c.SetArgs(nil)
			c.SetErr(io.Discard)
			c.SetOut(&out)
			if tc.refuse {
				c.SetOut(refusingWriter{})
			}
			err := c.Execute()
			status := 0
			if err != nil {
				status = exitCode(err)
			}
			if status != tc.status || out.String() != tc.out {
				t.Fatalf("status %d, output %q, want %d and %q (err %v)", status, out.String(), tc.status, tc.out, err)
			}
			if tc.err != nil && !strings.Contains(err.Error(), tc.err.Error()) {
				t.Fatalf("the message was lost: %v", err)
			}
		})
	}
}

func TestFleetManagerHelpDistinguishesObserverAndProvider(t *testing.T) {
	group := fleetManagerUnderTest(&recordedFleetRun{}, nil)
	for _, path := range [][]string{nil, {"install"}, {"uninstall"}, {"provider"}} {
		c, _, err := group.Find(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(c.Long, "observer workload") || !strings.Contains(c.Long, "provider databases and Secrets") {
			t.Errorf("%s help must distinguish the observer from operator writes", c.CommandPath())
		}
		if !strings.Contains(c.Long, "observation-only") {
			t.Errorf("%s help must say observation-only", c.CommandPath())
		}
	}
	provider, _, err := group.Find([]string{"provider"})
	if err != nil || provider.Name() != "provider" || !strings.HasPrefix(provider.Long, "Preview.") {
		t.Fatalf("provider group must be marked Preview: %v", err)
	}
	for _, c := range append([]*cobra.Command{provider}, provider.Commands()...) {
		if !strings.HasPrefix(c.Short, "Preview.") {
			t.Errorf("%s is missing its Preview label", c.CommandPath())
		}
		c.LocalFlags().VisitAll(func(f *pflag.Flag) {
			if f.Name != "help" && !strings.HasPrefix(f.Usage, "Preview.") {
				t.Errorf("%s --%s is missing its Preview label", c.CommandPath(), f.Name)
			}
		})
	}
}

func TestFleetManagerInstallFlags(t *testing.T) {
	rec := &recordedFleetRun{}
	err := runFleetManager(fleetManagerUnderTest(rec, nil), "install", "--kube-context", "mgmt", "--namespace", "ops",
		"--registry", "mirror.example.com/dc", "--image-tag", "v1.17.0", "--image-digest", "sha256:"+strings.Repeat("a", 64), "--dry-run")
	if err != nil {
		t.Fatal(err)
	}
	want := bootstrap.FleetManagerInstallOptions{KubeContext: "mgmt", Namespace: "ops", Registry: "mirror.example.com/dc",
		ImageTag: "v1.17.0", ImageDigest: "sha256:" + strings.Repeat("a", 64), DryRun: true}
	if rec.install == nil || *rec.install != want {
		t.Fatalf("install options = %+v, want %+v", rec.install, want)
	}

	rec = &recordedFleetRun{}
	if err := runFleetManager(fleetManagerUnderTest(rec, nil), "install", "--kube-context", "mgmt"); err != nil {
		t.Fatal(err)
	}
	if rec.install == nil || *rec.install != (bootstrap.FleetManagerInstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet"}) {
		t.Fatalf("defaults: %+v", rec.install)
	}
}

func TestFleetManagerRefusesBeforeRunning(t *testing.T) {
	for _, args := range [][]string{
		{"install"},
		{"install", "--kube-context", "mgmt", "--namespace", "Bad_NS"},
		{"uninstall", "--yes"},
		{"install", "--kube-context", "mgmt", "extra"},
	} {
		rec := &recordedFleetRun{}
		if err := runFleetManager(fleetManagerUnderTest(rec, nil), args...); err == nil {
			t.Errorf("%v accepted", args)
		}
		if rec.install != nil || rec.uninstall != nil {
			t.Errorf("%v reached the cluster", args)
		}
	}
}

func TestFleetManagerUninstallPassesConfirmationAndErrors(t *testing.T) {
	boom := errors.New("boom")
	rec := &recordedFleetRun{}
	err := runFleetManager(fleetManagerUnderTest(rec, boom), "uninstall", "--kube-context", "mgmt", "--yes")
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the runner's error", err)
	}
	if rec.uninstall == nil || *rec.uninstall != (bootstrap.FleetManagerUninstallOptions{KubeContext: "mgmt", Namespace: "dc-fleet", Yes: true}) {
		t.Fatalf("uninstall options = %+v", rec.uninstall)
	}
	rec = &recordedFleetRun{}
	_ = runFleetManager(fleetManagerUnderTest(rec, nil), "uninstall", "--kube-context", "mgmt")
	if rec.uninstall == nil || rec.uninstall.Yes {
		t.Fatalf("without --yes the runner must see Yes=false and refuse: %+v", rec.uninstall)
	}
}

func TestObserverHelpForHelmOperators(t *testing.T) {
	group := fleetManagerUnderTest(&recordedFleetRun{}, nil)
	for _, verb := range []string{"install", "uninstall"} {
		c, _, err := group.Find([]string{verb})
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Helm-managed provider", "helm upgrade", "values file", "https://docs.devicechain.io/deployment/fleet-manager", "directly with Helm", "one command at a time"} {
			if !strings.Contains(c.Long, want) {
				t.Errorf("%s help missing %q", verb, want)
			}
		}
		if strings.Contains(c.Long, "provider-identity.md") {
			t.Errorf("%s directs Helm users to console retirement", verb)
		}
	}
}
