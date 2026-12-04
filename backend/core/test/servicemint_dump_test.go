// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
)

type mintPair struct {
	Caller string `json:"caller"`
	Grant  string `json:"grant"`
}

type mintSiteRecord struct {
	mintPair
	File string `json:"file"`
	Func string `json:"func"`
	Kind string `json:"kind"`
}

type mintExemption struct {
	mintPair
	Class  string `json:"class"`
	Reason string `json:"reason"`
}

// Keep the provenance of each site since a pair can have both dead-letter and ordinary sites.
func mintSiteRecords(sites []serviceMintSite) []mintSiteRecord {
	records := make([]mintSiteRecord, 0, len(sites))
	for _, site := range sites {
		if site.Ledgered || site.Unresolved != "" || site.Kind == "directory" || auth.IsAreaBoundCaller(site.Caller) {
			continue
		}
		grant := strings.Join(slices.Sorted(slices.Values(site.Authorities)), ",")
		records = append(records, mintSiteRecord{
			mintPair: mintPair{Caller: site.Caller, Grant: grant},
			File:     site.File,
			Func:     site.Func,
			Kind:     site.Kind,
		})
	}
	return records
}

func writeMintSitesDump(path string, records []mintSiteRecord) error {
	raw, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o644)
}

func checkMintExemptions(records []mintSiteRecord, exemptions []mintExemption) error {
	drivable := make(map[mintPair]bool, len(records))
	for _, record := range records {
		drivable[record.mintPair] = drivable[record.mintPair] || record.Kind != deadletterMintKind
	}
	for _, exemption := range exemptions {
		canDrive, exists := drivable[exemption.mintPair]
		if !exists {
			return fmt.Errorf("mint exemption for %q {%s}: no mint site", exemption.Caller, exemption.Grant)
		}
		if canDrive {
			return fmt.Errorf("mint exemption for %q {%s}: drivable via a non-dead-letter site", exemption.Caller, exemption.Grant)
		}
	}
	return nil
}

func checkedServiceMintSites(t *testing.T) []serviceMintSite {
	t.Helper()
	root := workspaceRoot(t)
	sites, err := serviceMintSitesUnder(root, serviceMintForwarders)
	if err != nil {
		t.Fatal(err)
	}
	if problems := checkMintSites(sites, serviceMintCeiling()); len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
	path := filepath.Join(root, "hack", "tokceil", "exempt.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var exemptions []mintExemption
	if err := json.Unmarshal(raw, &exemptions); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
	if err := checkMintExemptions(mintSiteRecords(sites), exemptions); err != nil {
		t.Fatal(err)
	}
	return sites
}

func TestServiceMintSitesDump(t *testing.T) {
	path := os.Getenv("DC_MINT_SITES_OUT")
	if path == "" {
		t.Skip("set DC_MINT_SITES_OUT to write the shared-secret mint sites JSON")
	}
	if err := writeMintSitesDump(path, mintSiteRecords(checkedServiceMintSites(t))); err != nil {
		t.Fatal(err)
	}
}

func TestServiceMintSitesDumpOptIn(t *testing.T) {
	path := filepath.Join(t.TempDir(), "mint-sites.json")
	t.Setenv("DC_MINT_SITES_OUT", path)
	t.Run("dump", TestServiceMintSitesDump)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var records []mintSiteRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		t.Fatal(err)
	}
	if len(records) == 0 {
		t.Fatal("repository mint sites dump is empty")
	}
	for _, record := range records {
		if record.Caller == "" || record.File == "" || record.Func == "" || record.Kind == "" {
			t.Errorf("incomplete mint-site provenance: %+v", record)
		}
	}
}

func TestServiceMintDumpWritesSharedSecretSites(t *testing.T) {
	sites := []serviceMintSite{
		{Caller: "event-sources", Authorities: []string{"tenant:read", "device:read"}, File: "backend/services/event-sources/source.go", Func: "mixed", Kind: "direct"},
		{Caller: "event-sources", Authorities: []string{"tenant:read"}, File: "backend/services/event-sources/source.go", Func: "gate", Kind: "forwarder"},
		{Caller: "event-sources", Authorities: []string{"tenant:read"}, File: "backend/services/event-sources/main.go", Func: "run", Kind: "area"},
		{Caller: "event-sources", File: "backend/services/event-sources", Kind: "directory"},
		{Caller: "automation", Authorities: []string{"tenant:read"}, Kind: "direct"},
		{Caller: "event-sources", Kind: "direct", Unresolved: "unreadable authorities"},
		{Ledgered: true, Kind: "direct"},
	}
	path := filepath.Join(t.TempDir(), "mint-sites.json")
	if err := writeMintSitesDump(path, mintSiteRecords(sites)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var got []map[string]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	want := []map[string]string{
		{"caller": "event-sources", "grant": "device:read,tenant:read", "file": "backend/services/event-sources/source.go", "func": "mixed", "kind": "direct"},
		{"caller": "event-sources", "grant": "tenant:read", "file": "backend/services/event-sources/source.go", "func": "gate", "kind": "forwarder"},
		{"caller": "event-sources", "grant": "tenant:read", "file": "backend/services/event-sources/main.go", "func": "run", "kind": "area"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mint sites dump = %v, want %v", got, want)
	}
}

func TestServiceMintExemptionsRefuseDrivableAndMissingPairs(t *testing.T) {
	pair := mintPair{"event-sources", "tenant:read"}
	dl := mintSiteRecord{mintPair: pair, Kind: "area"}
	direct := mintSiteRecord{mintPair: pair, Kind: "direct"}
	forwarder := mintSiteRecord{mintPair: pair, Kind: "forwarder"}
	otherGrant := mintSiteRecord{mintPair: mintPair{"event-sources", "device:read"}, Kind: "direct"}
	otherCaller := mintSiteRecord{mintPair: mintPair{"user-management", "tenant:read"}, Kind: "area"}
	exemptions := []mintExemption{{mintPair: pair, Class: "failure-only", Reason: "Only reached through dead-letter recording."}}
	for _, tc := range []struct {
		name    string
		records []mintSiteRecord
		wantErr string
	}{
		{"dead-letter only", []mintSiteRecord{dl, otherGrant}, ""},
		{"also direct", []mintSiteRecord{direct, dl}, "drivable"},
		{"also forwarded", []mintSiteRecord{dl, forwarder}, "drivable"},
		{"pair removed", []mintSiteRecord{otherGrant, otherCaller}, "no mint site"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := checkMintExemptions(tc.records, exemptions)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "event-sources") || !strings.Contains(err.Error(), "tenant:read") {
				t.Fatalf("checkMintExemptions = %v, want %q for %v", err, tc.wantErr, pair)
			}
		})
	}
}
