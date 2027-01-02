// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/userclient"
	"github.com/devicechain-io/dcctl/importer"
	"github.com/devicechain-io/dcctl/internal/secretenv"
)

const importManifest = `{"source":"paper-canary","tenant":"one","options":["credentials"],"expected":{"ASSET":1},"mapping":{}}`

func TestImportWritesNeedPriorApproval(t *testing.T) {
	for _, flag := range []string{"--create-devices", "--set-attributes", "--create-entities", "--create-relations", "--assign-ownership=demo"} {
		for _, args := range [][]string{{}, {"--check"}, {"--journal", "demo"}, {"--check", "--journal", "demo", "--approve", "demo"}} {
			c := newImportEntities()
			c.SetArgs(append([]string{"--preview", "demo", flag}, args...))
			if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "previously approved journal") {
				t.Fatal("accepted write without prior approval", err)
			}
		}
	}
}

func TestImportOffline(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	network := newCloudFakes(t)
	old := http.DefaultTransport
	http.DefaultTransport = network
	defer func() { http.DefaultTransport = old }()
	dir := filepath.Join(t.TempDir(), "paper-canary")
	const id = "00000000-0000-4000-8000-000000000001"
	if err := os.MkdirAll(filepath.Join(dir, "asset"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "asset", id+".json")
	body := `{"entityType":"ASSET","entity":{"id":{"entityType":"ASSET","id":"` + id + `"},"name":"demo asset"},
		"paper-canary":"paper-canary","credentials":{"credentialsType":"MQTT_BASIC",
		"credentialsId":"paper-canary","credentialsValue":"paper-canary"}}`
	run := func(input string, args ...string) (string, error) {
		c := newImportEntities()
		var out, warnings bytes.Buffer
		c.SetOut(&out)
		c.SetErr(&warnings)
		c.SetIn(strings.NewReader(input))
		c.SetArgs(args)
		err := c.Execute()
		if strings.Contains(out.String()+warnings.String(), "paper-canary") || (err != nil && strings.Contains(err.Error(), "paper-canary")) {
			t.Fatal("input leaked")
		}
		if len(args) > 0 && args[0] == "--preview" && !strings.HasPrefix(warnings.String(), "Warning:") {
			t.Fatal("credential warning missing")
		}
		return out.String(), err
	}
	if _, err := run(importManifest, dir); err == nil {
		t.Fatal("preview enabled by default")
	}
	for _, raw := range []string{body, body + "paper-canary"} {
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"--json", "--json=false"} {
			out, err := run(importManifest, "--preview", dir, format)
			if raw == body {
				if err != nil || !strings.Contains(out, "basic credentials") || !strings.Contains(out, "demo asset") ||
					!strings.Contains(out, id) || json.Valid([]byte(out)) != (format == "--json") {
					t.Fatal("offline report failed")
				}
			} else if err == nil || out != "" {
				t.Fatal("malformed input produced a partial report")
			}
		}
	}
	if _, err := run("paper-canary", "--preview", dir); err == nil {
		t.Fatal("bad manifest accepted")
	}
	if len(network.methods) != 0 {
		t.Fatal("offline assessment attempted HTTP")
	}
}

func TestImportPasswordCapturedBeforeCheck(t *testing.T) {
	t.Cleanup(secretenv.Forget)
	t.Setenv("DCCTL_IMPORT_PASSWORD", "demo")
	secretenv.Capture()
	if _, ok := os.LookupEnv("DCCTL_IMPORT_PASSWORD"); ok {
		t.Fatal("a child could inherit the import password")
	}
	c := newImportEntities()
	c.SetArgs([]string{"--preview", "--check", "--server", "demo.invalid", "--tenant", "one", "--email", "demo", t.TempDir()})
	c.SetIn(strings.NewReader("{}"))
	// A missing password fails before the command can read the manifest.
	if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "manifest") {
		t.Fatalf("check lost the captured password: %v", err)
	}
}

func TestImportJournalOutsideExport(t *testing.T) {
	dir := t.TempDir()
	export := filepath.Join(dir, "export")
	if err := os.MkdirAll(filepath.Join(export, "asset"), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(path string) error {
		c := newImportEntities()
		c.SetArgs([]string{"--preview", "--check", "--journal", path, "--approve", "demo", "--server", "demo.invalid", export})
		c.SetIn(strings.NewReader("{}"))
		return c.Execute()
	}
	if err := run(filepath.Join(dir, "review")); err == errApproval {
		t.Fatal("refused sibling journal")
	}
	for _, parent := range []string{export, filepath.Join(export, "asset")} {
		if err := run(filepath.Join(parent, "review")); err != errApproval {
			t.Fatalf("journal inside export reached destination check: %v", err)
		}
	}
	link := filepath.Join(dir, "alias")
	if err := os.Symlink(export, link); err != nil {
		t.Fatal(err)
	}
	if err := run(filepath.Join(link, "review")); err != errApproval {
		t.Fatalf("journal through export alias reached destination check: %v", err)
	}
}

func TestImportJournalLinkedLock(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review")
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, []byte("\"demo\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path+".lock"); err != nil {
		t.Fatal(err)
	}
	if confirmImport(path, "demo", "demo") == nil {
		t.Fatal("followed a linked lock to publish approval")
	}
	if err := os.Remove(path + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if confirmImport(path, "", "demo") == nil {
		t.Fatal("accepted a linked approval")
	}
}

func TestImportJournalReplacedBeforeOpen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "review")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := lstatPinned(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, flags := range []int{os.O_RDONLY, os.O_RDWR} {
		if f, err := openJournalFile(path, info, flags); err == nil {
			f.Close()
			t.Fatal("opened a different regular file from the one inspected")
		}
	}
}

func TestImportJournalNeedsRunAndSteps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review")
	const run = "00000000-0000-4000-8000-000000000001"
	for _, j := range []importer.Journal{
		{Approval: "demo", Run: run},
		{Approval: "demo", Run: run, Steps: []importer.Receipt{}},
		{Approval: "demo"},
		{Approval: "demo", Steps: []importer.Receipt{{}}},
	} {
		if err := saveJournal(path, j); err != nil {
			t.Fatal(err)
		}
		if confirmImport(path, "", "demo") != errApproval {
			t.Errorf("accepted damaged journal %+v", j)
		}
	}
}

func TestImportBlockedAfterModelCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review")
	if err := confirmImport(path, "demo", "demo"); err != nil {
		t.Fatal(err)
	}
	c := importEntitiesWithCheck(func(d importer.Destination, _ context.Context, _ string, _ io.Reader, _ string, _ userclient.OTPFunc) (importer.Report, error) {
		if d.Save == nil || d.Journal == nil || d.Journal.Approval != "demo" {
			t.Fatal("missing approved model writer")
		}
		return importer.Report{Blocked: true, Totals: map[string]int{"collision": 1}}, nil
	})
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(io.Discard)
	c.SetArgs([]string{"--preview", "--check", "--server", "demo.invalid", "--journal", path, "--create-model", "--json", t.TempDir()})
	err := c.Execute()
	var r importer.Report
	if err == nil || err == errApproval || json.Unmarshal(out.Bytes(), &r) != nil || !r.Blocked || r.Totals["collision"] != 1 {
		t.Fatalf("expected collision report and failed exit, got %v, %s", err, out.String())
	}
}

func TestImportJournalInterrupted(t *testing.T) {
	path := filepath.Join(t.TempDir(), "review")
	digest := strings.Repeat("a", 64)
	if confirmImport(path, "", digest) == nil || confirmImport(path, "other", digest) == nil {
		t.Fatal("missing approval accepted")
	}
	if confirmImport(path, digest, digest) != nil {
		t.Fatal("approval failed")
	}
	info, err := os.Stat(path)
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("approval is not private")
	}
	if saveJournal(path, make(chan int)) == nil || confirmImport(path, "", digest) != nil {
		t.Fatal("interrupted replacement lost the last complete approval")
	}
	if confirmImport(path, "changed", "changed") == nil || confirmImport(path, "", "changed") == nil {
		t.Fatal("approval silently replaced")
	}
	lock, err := lockJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if confirmImport(path, "", digest) == nil {
		t.Error("concurrent access")
	}
	lock.Close()
	if os.Truncate(path, 10) != nil || confirmImport(path, digest, digest) == nil {
		t.Fatal("damaged journal reused")
	}
}
