// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dcctl/bulkchange"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// The evidence commands and their flags are a served interface once released: this pins the
// set, including the flags each inherits from bulk-change, so a rename or removal fails here.
func TestBulkChangeEvidenceFlagsAreFrozen(t *testing.T) {
	root, _ := newBulkChangeCommand("bulk-change")
	evidence, _, err := root.Find([]string{"evidence"})
	if err != nil || evidence.Name() != "evidence" {
		t.Fatalf("no evidence command: %v", err)
	}
	want := map[string]struct {
		use      string
		local    []string
		required []string
	}{
		"export":     {"export TOKEN", []string{"out"}, []string{"out"}},
		"verify":     {"verify FILE", []string{"change", "issuer", "trust"}, []string{"issuer", "trust"}},
		"trust":      {"trust", []string{"out"}, []string{"out"}},
		"initialize": {"initialize", nil, nil},
	}
	var got []string
	for _, c := range evidence.Commands() {
		got = append(got, c.Name())
		w, ok := want[c.Name()]
		if !ok {
			t.Errorf("unexpected evidence command %q", c.Name())
			continue
		}
		if c.Use != w.use {
			t.Errorf("%s: Use %q, want %q", c.Name(), c.Use, w.use)
		}
		var local, required []string
		c.LocalNonPersistentFlags().VisitAll(func(f *pflag.Flag) {
			local = append(local, f.Name)
			if _, ok := f.Annotations[cobra.BashCompOneRequiredFlag]; ok {
				required = append(required, f.Name)
			}
		})
		slices.Sort(local)
		if strings.Join(local, ",") != strings.Join(w.local, ",") || strings.Join(required, ",") != strings.Join(w.required, ",") {
			t.Errorf("%s: flags %v (required %v), want %v (required %v)", c.Name(), local, required, w.local, w.required)
		}
		for _, inherited := range []string{"tenant", "server", "tls", "email", "password", "otp", "instance"} {
			if c.InheritedFlags().Lookup(inherited) == nil {
				t.Errorf("%s does not inherit --%s", c.Name(), inherited)
			}
		}
		// Signed evidence is covered by the versioning policy from v1.16.
		if strings.HasPrefix(c.Short, "Preview.") {
			t.Errorf("%s: help still says Preview", c.Name())
		}
	}
	slices.Sort(got)
	if strings.Join(got, ",") != "export,initialize,trust,verify" {
		t.Fatalf("evidence commands %v", got)
	}
	verify, _, _ := root.Find([]string{"evidence", "verify"})
	if !strings.Contains(verify.Long, "Requires --trust (the instance's public trust document), --issuer (its evidence issuer ID) and --tenant") {
		t.Error("verify's help must list its required offline flags")
	}
}

func runEvidence(t *testing.T, args ...string) (string, error) {
	t.Helper()
	root, _ := newBulkChangeCommand("bulk-change")
	out := &bytes.Buffer{}
	root.SetOut(out)
	root.SetErr(out)
	root.SilenceErrors = true
	root.SetArgs(append([]string{"evidence"}, args...))
	err := root.Execute()
	return out.String(), err
}

func noSignIn(t *testing.T) {
	t.Helper()
	session, admin := bulkChangeSession, bulkChangeAdminSession
	t.Cleanup(func() { bulkChangeSession, bulkChangeAdminSession = session, admin })
	bulkChangeSession = func(*cobra.Command) (bulkchange.Client, string, error) {
		t.Fatal("the command tried to sign in to a tenant")
		return nil, "", nil
	}
	bulkChangeAdminSession = func(*cobra.Command) (bulkchange.AdminQuerier, error) {
		t.Fatal("the command tried to sign in as the operator")
		return nil, nil
	}
}

// verify reads local files only, needs --tenant, and prints only after every check passed.
func TestBulkChangeEvidenceVerifyIsOfflineAndNeedsATenant(t *testing.T) {
	noSignIn(t)
	dir := t.TempDir()
	put := func(name string) string {
		raw, err := os.ReadFile(filepath.Join("..", "bulkchange", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file, trust := put("evidence-v1.dcevidence"), put("trust-v1.json")
	args := func(tenant string) []string {
		a := []string{"verify", file, "--trust", trust, "--issuer", "instance-1", "--change", "change-1"}
		if tenant != "" {
			a = append(a, "--tenant", tenant)
		}
		return a
	}
	out, err := runEvidence(t, args("tenant-a")...)
	if err != nil || !strings.Contains(out, "Issuer instance-1\nTenant tenant-a\nChange change-1") ||
		!strings.Contains(out, "Evidence state OPEN") || !strings.Contains(out, "Trust bundle sha256:") {
		t.Fatalf("verify = %q, %v", out, err)
	}
	for name, a := range map[string][]string{
		"wrong tenant": args("tenant-b"),
		"no tenant":    args(""),
		"wrong issuer": {"verify", file, "--trust", trust, "--issuer", "instance-2", "--tenant", "tenant-a"},
		"wrong change": {"verify", file, "--trust", trust, "--issuer", "instance-1", "--tenant", "tenant-a", "--change", "change-2"},
		"no trust":     {"verify", file, "--issuer", "instance-1", "--tenant", "tenant-a"},
	} {
		if out, err := runEvidence(t, a...); err == nil || strings.Contains(out, "Issuer") {
			t.Errorf("%s: verify = %q, %v", name, out, err)
		}
	}
}

// Plain HTTP is refused before any sign-in, for the tenant export and both operator commands.
func TestBulkChangeEvidenceNeedsHTTPSBeforeSigningIn(t *testing.T) {
	noSignIn(t)
	for _, a := range [][]string{
		{"export", "change-1", "--out", filepath.Join(t.TempDir(), "e"), "--tenant", "tenant-a", "--server", "dc.example"},
		{"trust", "--out", filepath.Join(t.TempDir(), "t"), "--server", "dc.example"},
		{"initialize", "--server", "dc.example"},
	} {
		if _, err := runEvidence(t, a...); err == nil || !strings.Contains(err.Error(), "HTTPS") {
			t.Errorf("%v = %v, want an HTTPS refusal", a, err)
		}
	}
}
