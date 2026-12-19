// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"context"
	"errors"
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

func TestFleetManagerCommandIsPreviewThroughout(t *testing.T) {
	group := fleetManagerUnderTest(&recordedFleetRun{}, nil)
	for _, c := range append([]*cobra.Command{group}, group.Commands()...) {
		if !strings.Contains(c.Long, "observer workload") || !strings.Contains(c.Long, "provider databases and Secrets") {
			t.Errorf("%s help must distinguish the observer from operator writes", c.CommandPath())
		}
		if !strings.HasPrefix(c.Short, "Preview.") || !strings.Contains(c.Long, "observation-only") {
			t.Errorf("%s help does not say Preview and observation-only", c.CommandPath())
		}
		for _, fs := range []*pflag.FlagSet{c.Flags(), c.PersistentFlags()} {
			fs.VisitAll(func(f *pflag.Flag) {
				if f.Name != "help" && !strings.HasPrefix(f.Usage, "Preview.") {
					t.Errorf("%s --%s is not marked Preview: %q", c.CommandPath(), f.Name, f.Usage)
				}
			})
		}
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
	if rec.install.Namespace != bootstrap.DefaultFleetManagerNamespace || rec.install.DryRun {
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
