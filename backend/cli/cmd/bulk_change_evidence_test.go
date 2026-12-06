// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/bulkchange"
	"github.com/spf13/cobra"
)

func TestBulkChangeEvidenceVerifyOffline(t *testing.T) {
	fixtures, err := os.ReadFile("../../core/bulkevidence/golden_test.go")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	putFixture := func(name string) string {
		t.Helper()
		_, after, ok := strings.Cut(string(fixtures), "const "+name+" = `")
		raw, _, end := strings.Cut(after, "`")
		if !ok || !end {
			t.Fatalf("missing %s fixture", name)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file, trust := putFixture("goldenBundle"), putFixture("goldenTrust")
	original := bulkChangeSession
	t.Cleanup(func() { bulkChangeSession = original })
	bulkChangeSession = func(*cobra.Command) (bulkchange.Client, string, error) {
		t.Fatal("offline verification tried to open a tenant session")
		return nil, "", nil
	}
	run := func(tenant string) (string, error) {
		t.Helper()
		root, _ := newBulkChangeCommand("bulk-change")
		out := &bytes.Buffer{}
		root.SetOut(out)
		root.SetErr(out)
		root.SilenceErrors = true
		root.SetArgs([]string{"evidence", "verify", file, "--trust", trust, "--issuer", "instance-1",
			"--tenant", tenant, "--change", "change-1"})
		err := root.Execute()
		return out.String(), err
	}
	out, err := run("tenant-a")
	if err != nil || !strings.Contains(out, "Issuer instance-1\nTenant tenant-a\nChange change-1") ||
		!strings.Contains(out, "Evidence state OPEN") || !strings.Contains(out, "Trust bundle sha256:") {
		t.Fatalf("offline verification returned %q, %v", out, err)
	}
	if out, err := run("tenant-b"); err == nil || out != "" {
		t.Fatalf("wrong tenant returned %q, %v", out, err)
	}
}
