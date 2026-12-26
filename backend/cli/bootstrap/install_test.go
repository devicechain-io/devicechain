// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// withClusterInstances stubs the seam refuseAReinstallThatWouldHurt asks which instances
// run on the cluster through, and counts the asks.
func withClusterInstances(t *testing.T, ids []string, err error) *int {
	t.Helper()
	prev := readClusterInstances
	t.Cleanup(func() { readClusterInstances = prev })
	calls := 0
	readClusterInstances = func(context.Context, string) (clusterInstances, error) {
		calls++
		return clusterInstances{IDs: ids, Source: "test"}, err
	}
	return &calls
}

func stateHere() func(string) (bool, error) {
	return func(string) (bool, error) { return true, nil }
}

// reinstallState is a re-install asking for exactly what aCompleteInstall recorded.
func reinstallState() (*State, InstallSettings) {
	rec := aCompleteInstall()
	st := &State{ClusterUID: testClusterUID, KubeContext: "kind-devicechain",
		MaxConnections: rec.Outputs.Rdb.MaxConnections, Values: map[string]string{}}
	return st, rec.Settings
}

func installed() *InstallRecord {
	rec := aCompleteInstall()
	rec.Phase = installPhaseInstalled
	return &rec
}

// A first install, and a re-install of one that never finished ONCE, have nothing to hurt.
func TestAnInstallWithNoFinishedPredecessorIsNotRefused(t *testing.T) {
	calls := withClusterInstances(t, []string{"prod"}, nil)
	st, settings := reinstallState()
	settings.HA = true // a change, which would matter over a finished install
	noState := func(string) (bool, error) { return false, nil }

	if err := refuseAReinstallThatWouldHurt(context.Background(), st, nil, settings, noState); err != nil {
		t.Errorf("a first install was refused: %v", err)
	}
	applying := installed()
	applying.Phase = installPhaseApplying
	if err := refuseAReinstallThatWouldHurt(context.Background(), st, applying, settings, noState); err != nil {
		t.Errorf("re-running an install that never finished was refused: %v", err)
	}
	if *calls != 0 {
		t.Errorf("the cluster's instances were read %d time(s) for an install with nothing to hurt", *calls)
	}
}

// failedReinstall is the record a re-install that failed leaves: applying, with empty
// settings of its own, and the install that finished before it kept.
func failedReinstall() *InstallRecord {
	last := aCompleteInstall()
	return &InstallRecord{
		Schema: installRecordSchema, Phase: installPhaseApplying, ClusterUID: testClusterUID,
		DcctlVersion: "v0.17.1",
		LastInstalled: &CompletedInstall{DcctlVersion: last.DcctlVersion, Settings: last.Settings,
			Outputs: last.Outputs},
	}
}

// 🔴🔴 A RE-INSTALL THAT FAILED STILL HAS INSTANCES BUILT TO THE ONE BEFORE IT. The
// re-run is refused exactly as a re-run over the finished install would be.
func TestAFailedReinstallStillProtectsTheInstancesOfTheLastCompletedOne(t *testing.T) {
	t.Run("changed settings, instances running", func(t *testing.T) {
		withClusterInstances(t, []string{"prod"}, nil)
		st, settings := reinstallState()
		settings.HA = true
		err := refuseAReinstallThatWouldHurt(context.Background(), st, failedReinstall(), settings, stateHere())
		if err == nil || !strings.Contains(err.Error(), "prod") {
			t.Errorf("a settings change after a failed re-install was not refused under its instances: %v", err)
		}
	})
	t.Run("lowered budget, instances running", func(t *testing.T) {
		withClusterInstances(t, []string{"prod"}, nil)
		st, settings := reinstallState()
		st.MaxConnections = 300
		err := refuseAReinstallThatWouldHurt(context.Background(), st, failedReinstall(), settings, stateHere())
		if err == nil || !strings.Contains(err.Error(), "600 → 300") {
			t.Errorf("a lowered budget after a failed re-install was not refused: %v", err)
		}
	})
	t.Run("no local state", func(t *testing.T) {
		withClusterInstances(t, nil, nil)
		st, settings := reinstallState()
		err := refuseAReinstallThatWouldHurt(context.Background(), st, failedReinstall(), settings,
			func(string) (bool, error) { return false, nil })
		if err == nil || !strings.Contains(err.Error(), "another machine") {
			t.Errorf("a failed re-install re-run from a machine without the state was not refused: %v", err)
		}
	})
	t.Run("the same settings, instances running", func(t *testing.T) {
		withClusterInstances(t, []string{"prod"}, nil)
		st, settings := reinstallState()
		if err := refuseAReinstallThatWouldHurt(context.Background(), st, failedReinstall(), settings, stateHere()); err != nil {
			t.Errorf("re-running a failed re-install with what the cluster runs was refused: %v", err)
		}
	})
}

// externallyArchived is a finished install archiving off-site, and a re-install asking
// for the same destination.
func externallyArchived() (*InstallRecord, *State, InstallSettings) {
	rec := installed()
	rec.Settings.BackupsExternal = true
	rec.Outputs.Archive = ClusterArchive{
		EndpointURL: "https://s3.example.invalid", CredentialsSecret: "dc-backup-credentials",
		AccessKeyIDKey: "ACCESS_KEY_ID", SecretAccessKey: "ACCESS_SECRET_KEY", BucketTsdb: "tsdb-archive",
	}
	st, _ := reinstallState()
	st.BackupDestination = &BackupDestination{EndpointURL: rec.Outputs.Archive.EndpointURL,
		BucketRdb: "rdb-archive", BucketTsdb: rec.Outputs.Archive.BucketTsdb, AccessKeyID: "k", SecretAccessKey: "s"}
	return rec, st, rec.Settings
}

// 🔴 AN OFF-SITE ARCHIVE IS MORE THAN A BOOLEAN. Every instance's event store archives to
// the endpoint and bucket it was built with; pointing the cluster elsewhere under them
// is a change the settings comparison alone cannot see.
func TestAChangedOffSiteArchiveIsRefusedUnderInstances(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*BackupDestination)
		instances []string
		refused   bool
	}{
		{name: "same endpoint and bucket, instances running",
			change: func(*BackupDestination) {}, instances: []string{"prod"}},
		{name: "new credentials only, instances running",
			change: func(d *BackupDestination) { d.AccessKeyID, d.SecretAccessKey = "k2", "s2" }, instances: []string{"prod"}},
		{name: "endpoint changed, instances running",
			change: func(d *BackupDestination) { d.EndpointURL = "https://other.example.invalid" }, instances: []string{"prod"}, refused: true},
		{name: "event bucket changed, instances running",
			change: func(d *BackupDestination) { d.BucketTsdb = "elsewhere" }, instances: []string{"prod"}, refused: true},
		{name: "endpoint changed, no instances",
			change: func(d *BackupDestination) { d.EndpointURL = "https://other.example.invalid" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withClusterInstances(t, tc.instances, nil)
			rec, st, settings := externallyArchived()
			tc.change(st.BackupDestination)
			err := refuseAReinstallThatWouldHurt(context.Background(), st, rec, settings, stateHere())
			if (err != nil) != tc.refused {
				t.Fatalf("refused=%t, want %t: %v", err != nil, tc.refused, err)
			}
			if tc.refused && (!strings.Contains(err.Error(), "off-site archive") || !strings.Contains(err.Error(), "prod")) {
				t.Errorf("the refusal does not name the archive change and the instances: %v", err)
			}
		})
	}

	// ...and after a failed re-install it is decided from the install that finished.
	withClusterInstances(t, []string{"prod"}, nil)
	rec, st, settings := externallyArchived()
	failed := &InstallRecord{Schema: installRecordSchema, Phase: installPhaseApplying, ClusterUID: testClusterUID,
		LastInstalled: rec.lastCompleted()}
	st.BackupDestination.BucketTsdb = "elsewhere"
	if err := refuseAReinstallThatWouldHurt(context.Background(), st, failed, settings, stateHere()); err == nil {
		t.Error("an archive change after a failed re-install was not refused under its instances")
	}
}

// 🔴 A RE-INSTALL FROM A MACHINE WITHOUT THE STATE is refused, whatever it asks for:
// empty state plans every prerequisite as new.
func TestAReinstallFromAnotherMachineIsRefused(t *testing.T) {
	withClusterInstances(t, nil, nil)
	st, settings := reinstallState()
	err := refuseAReinstallThatWouldHurt(context.Background(), st, installed(), settings,
		func(uid string) (bool, error) {
			if uid != testClusterUID {
				t.Errorf("the state was looked for under %q, not the cluster's identity", uid)
			}
			return false, nil
		})
	if err == nil || !strings.Contains(err.Error(), "another machine") {
		t.Errorf("a re-install with no local state was not refused as another machine's: %v", err)
	}

	// ...and "could not tell" is not "it is here".
	err = refuseAReinstallThatWouldHurt(context.Background(), st, installed(), settings,
		func(string) (bool, error) { return false, errors.New("permission denied") })
	if err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("an unreadable state directory was not refused with its cause: %v", err)
	}
}

// 🔴 NEW SETTINGS UNDER RUNNING INSTANCES are refused, naming them; the same change on a
// cluster with none is allowed, and so is asking for what is already there.
func TestAReinstallThatChangesTheClusterUnderItsInstancesIsRefused(t *testing.T) {
	for _, tc := range []struct {
		name      string
		change    func(*State, *InstallSettings)
		instances []string
		listErr   error
		refused   bool
		mentions  []string
	}{
		{name: "same settings, instances running",
			change: func(*State, *InstallSettings) {}, instances: []string{"prod"}},
		{name: "backups turned off, instances running",
			change:    func(_ *State, s *InstallSettings) { s.DatabaseBackups = false },
			instances: []string{"prod", "staging"}, refused: true, mentions: []string{"prod", "staging"}},
		{name: "backups turned off, no instances",
			change: func(_ *State, s *InstallSettings) { s.DatabaseBackups = false }},
		{name: "budget raised, instances running",
			change:    func(st *State, _ *InstallSettings) { st.MaxConnections = 1200 },
			instances: []string{"prod"}},
		{name: "budget lowered, instances running",
			change:    func(st *State, _ *InstallSettings) { st.MaxConnections = 300 },
			instances: []string{"prod"}, refused: true, mentions: []string{"prod", "600 → 300"}},
		{name: "settings changed, instances unreadable",
			change:  func(_ *State, s *InstallSettings) { s.HA = true },
			listErr: errors.New("the server is unavailable"), refused: true,
			mentions: []string{"the server is unavailable"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withClusterInstances(t, tc.instances, tc.listErr)
			st, settings := reinstallState()
			tc.change(st, &settings)
			err := refuseAReinstallThatWouldHurt(context.Background(), st, installed(), settings, stateHere())
			if (err != nil) != tc.refused {
				t.Fatalf("refused=%t, want %t: %v", err != nil, tc.refused, err)
			}
			for _, want := range tc.mentions {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not mention %q: %v", want, err)
				}
			}
		})
	}
}

// 🔴 EVERY FIELD IS OVERWRITTEN, NONE MERGED — in both directions, because a state that
// already says "HA" must follow a record that says "no HA".
func TestABootstrapFollowsEveryFieldOfTheInstall(t *testing.T) {
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("record says %t", on), func(t *testing.T) {
			rec := aCompleteInstall()
			rec.Settings = InstallSettings{HA: on, Compact: on, Monitoring: on, CNPG: on}
			rec.Outputs.BackupSurvivesClusterLoss = on
			st := &State{
				HA: !on, Compact: !on, NoMonitoring: on, NoCNPG: on,
				Values: map[string]string{
					databaseNamespaceKey: "stale", cnpgNamespaceKey: "stale", "grafanaService": "stale",
					"grafanaNamespace": "stale", databaseBackupOffsiteKey: strconv.FormatBool(!on),
				},
			}
			FollowInstall(st, &rec)

			if st.Install != &rec {
				t.Error("the state does not carry the record it follows")
			}
			if st.HA != on || st.Compact != on || st.NoMonitoring == on || st.NoCNPG == on {
				t.Errorf("followed %+v into HA=%t Compact=%t NoMonitoring=%t NoCNPG=%t",
					rec.Settings, st.HA, st.Compact, st.NoMonitoring, st.NoCNPG)
			}
			for key, want := range map[string]string{
				databaseNamespaceKey:     rec.Outputs.Rdb.Namespace,
				cnpgNamespaceKey:         rec.Outputs.CNPGNamespace,
				"grafanaService":         rec.Outputs.GrafanaService,
				"grafanaNamespace":       rec.Outputs.GrafanaNamespace,
				databaseBackupOffsiteKey: strconv.FormatBool(on),
			} {
				if got := st.Values[key]; got != want {
					t.Errorf("Values[%q] = %q, want the record's %q", key, got, want)
				}
			}
		})
	}
}

// The command a refusal prints is the one that prepares the cluster the refused command
// was aimed at.
func TestTheInstallCommandNamesTheClusterItPrepares(t *testing.T) {
	for _, tc := range []struct {
		binding ClusterBinding
		want    string
	}{
		{ClusterBinding{KubeContext: "kind-devicechain", Managed: true}, "dcctl install local"},
		{ClusterBinding{Cluster: DefaultClusterName, KubeContext: "kind-devicechain", Managed: true}, "dcctl install local"},
		{ClusterBinding{Cluster: "edge", KubeContext: "kind-edge", Managed: true}, "dcctl install local --cluster edge"},
		// A context named by hand names the cluster exactly; a cluster name alongside it is
		// not what selected it.
		{ClusterBinding{Cluster: "edge", KubeContext: "kind-other"}, "dcctl install local --kube-context kind-other"},
	} {
		if got := InstallCommand("local", tc.binding); got != tc.want {
			t.Errorf("InstallCommand(local, %+v) = %q, want %q", tc.binding, got, tc.want)
		}
	}
}

// Only "not installed" is answered with the install command; any other reason a record
// is unusable is passed through as itself, since installing is not its remedy.
func TestOnlyAnUninstalledClusterIsSentToInstall(t *testing.T) {
	const cmd = "dcctl install local --cluster edge"
	notInstalled := fmt.Errorf("%w: there is no install record", ErrNotInstalled)
	got := refuseUninstalled(notInstalled, cmd)
	if !errors.Is(got, ErrNotInstalled) {
		t.Errorf("the refusal lost its cause: %v", got)
	}
	if !strings.Contains(got.Error(), cmd) || !strings.Contains(got.Error(), "there is no install record") {
		t.Errorf("the refusal does not carry both the reason and the command: %v", got)
	}

	other := errors.New("the install record belongs to cluster x, not this one")
	if got := refuseUninstalled(other, cmd); got != other {
		t.Errorf("a record from elsewhere was rewritten as %v", got)
	}
}

// An instance's connection limit is every relational area it runs, at a full pool,
// mid-rollout — from its profile, or from the areas it names.
func TestAnInstancesConnectionLimitCountsItsRelationalAreas(t *testing.T) {
	per := servicePoolSize * rolloutSurge
	for _, tc := range []struct {
		name string
		st   *State
		want int
	}{
		// user, state, dashboards, notifications, processing, updates. The pools of
		// device-management and command-delivery are on their own logins.
		{"no profile is the default", &State{}, 6 * per},
		{"default", &State{Profile: "default"}, 6 * per},
		// ...plus ai-inference and outbound-connectors, and automation's migration Job: automation's
		// own pool is on its own login (areaLoginWired); mcp and the ingests hold none.
		{"full", &State{Profile: "full"}, 8*per + 2*receiptPoolSize*rolloutSurge + migrateJobConnections},
		{"explicit areas win over the profile", &State{Profile: "full",
			EnabledAreas: []string{"user-management", "event-sources", "event-management", "mcp"}}, 1 * per},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := instanceConnectionLimit(tc.st)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Errorf("limit %d, want %d", got, tc.want)
			}
		})
	}
	if _, err := instanceConnectionLimit(&State{Profile: "no-such-profile"}); err == nil {
		t.Error("an unknown profile was sized rather than refused")
	}
}

// opensTheRelationalStore recognizes a service that opens a pool on the instance's
// RELATIONAL store, by the instance-level datastore configuration it names to do it.
//
// 🔴 THE QUESTION IS WHICH STORE, NOT WHETHER THERE IS A DATABASE, and those come apart
// for a real service. event-management builds an rdb manager like everyone else, but
// against Persistence.TSDB — the instance's event store, a different cluster — so it opens
// no pool on the relational login and must not be counted here. A witness that recognized
// "declares a relational manager" rather than "names the relational store" would count it,
// and inflate every instance's connection limit by a service that never connects.
//
// That is not hypothetical: a previous version of this function also matched the literal
// service.RdbSpec, to keep recognizing services after their manager construction moved into
// core/service. It would have started counting event-management the moment that service
// converted. The shape it was reaching for is real — a conversion removes services from a
// scan a few at a time, and the emptiness check below only fires when EVERY service stops
// matching — but the fix was to keep the service naming its own store, not to widen this
// into a question with a different answer. core/service.RdbSpec.Instance is that naming.
//
// 🔴 IT READS THE CODE, NOT THE TEXT, and that distinction is not decorative: this
// function used to be a substring match, and the first comment anywhere in a service that
// mentioned the field by name made that service read as relational. event-management's
// does — it explains why it opens the event store INSTEAD — so the prose that documents a
// service as non-relational was enough to count it as relational. A guard that a comment
// can flip is a guard that argues with documentation.
//
// 🔑 IT RECOGNIZES A CONVENTION, NOT A CAPABILITY, and the honest limit is worth stating.
// It matches the selector `…Persistence.Rdb`, so a service that reached the same
// configuration another way — through a local variable, a helper returning it, or a field
// copied first — opens the store and is not seen here. The direction that matters is which
// way the miss falls: this test asserts set EQUALITY against relationalAreas, so a miss on
// an area ALREADY in that list fails loudly, and so does a spurious match. The silent case
// is a NEW service that opens the store through a shape this does not match and is not yet
// listed, which leaves the budget short. Anyone adding one: name the field.
func opensTheRelationalStore(path string) (bool, error) {
	// Mode 0 leaves comments out of the tree entirely, which is the point.
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		return false, err
	}
	found := false
	ast.Inspect(f, func(n ast.Node) bool {
		// ...Persistence.Rdb, whatever it is a selector on.
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "Rdb" {
			return true
		}
		inner, ok := sel.X.(*ast.SelectorExpr)
		if !ok || inner.Sel.Name != "Persistence" {
			return true
		}
		found = true
		return false
	})
	return found, nil
}

// 🔴 THE BUDGET IS COUNTED FROM A LIST, AND THE LIST IS HELD AGAINST THE SERVICES. An area
// that starts opening the relational store without joining relationalAreas is an
// instance whose login refuses its connections at the limit; one that stops leaves every
// instance reserving connections nothing uses. The services' source is the witness — see
// opensTheRelationalStore for what counts as one.
func TestTheRelationalAreasAreTheServicesThatOpenTheRelationalStore(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "services")
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatalf("reading the services: %v", err)
	}
	var opening []string
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		found := false
		err := filepath.WalkDir(filepath.Join(root, d.Name()), func(path string, e fs.DirEntry, err error) error {
			if err != nil || found || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			found, err = opensTheRelationalStore(path)
			return err
		})
		if err != nil {
			t.Fatalf("scanning %s: %v", d.Name(), err)
		}
		if found {
			opening = append(opening, d.Name())
		}
	}
	if len(opening) == 0 {
		t.Fatal("no service opens the relational store, so the scan is looking in the wrong place")
	}

	var listed []string
	for a := range relationalAreas {
		listed = append(listed, string(a))
	}
	sort.Strings(opening)
	sort.Strings(listed)
	if strings.Join(opening, ",") != strings.Join(listed, ",") {
		t.Errorf("the services that open the relational store are\n  %v\nbut relationalAreas counts\n  %v",
			opening, listed)
	}

	// ...and each is counted at the pool the shared library opens.
	src, err := os.ReadFile(filepath.Join("..", "..", "core", "rdb", "postgres.go"))
	if err != nil {
		t.Fatalf("reading the relational store library: %v", err)
	}
	m := regexp.MustCompile(`defaultMaxOpenConnections\s*=\s*(\d+)`).FindSubmatch(src)
	if m == nil {
		t.Fatal("backend/core/rdb/postgres.go no longer declares defaultMaxOpenConnections; " +
			"servicePoolSize mirrors a value that is not there")
	}
	if got, _ := strconv.Atoi(string(m[1])); got != servicePoolSize {
		t.Errorf("services open pools of %d connections and each is budgeted at %d", got, servicePoolSize)
	}
}

func TestTheReceiptPoolSizeMatchesTheServicePools(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "core", "usagereceipt", "pools.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^const PoolConnections\s*=\s*(\d+)$`).FindSubmatch(src)
	if m == nil {
		t.Fatal("backend/core/usagereceipt/pools.go no longer declares PoolConnections")
	}
	if got, _ := strconv.Atoi(string(m[1])); got != receiptPoolSize {
		t.Errorf("receipt pools open %d connections and each is budgeted at %d", got, receiptPoolSize)
	}
}

// 🔴 EVERY POOL BESIDE THE LIVE ONE IS COUNTED. The callers of rdb.OpenAuxiliaryPostgres are the
// witness: a new one, a pool of another size, or a service that starts opening the control
// journal's stores fails here until instanceConnectionNeed counts it.
func TestThePoolsBesideTheLiveOneAreBudgeted(t *testing.T) {
	t.Parallel()
	opens := regexp.MustCompile(`\bOpenAuxiliaryPostgres\(\w+, (\w+)\)`)
	journal := regexp.MustCompile(`\.OpenStores\(\)`)
	pools := map[string]string{}
	var journals []string
	root := filepath.Join("..", "..")
	for _, dir := range []string{"core", "services"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			rel = filepath.ToSlash(rel)
			calls := strings.Count(string(src), "OpenAuxiliaryPostgres(") - strings.Count(string(src), "func OpenAuxiliaryPostgres(")
			for _, m := range opens.FindAllStringSubmatch(string(src), -1) {
				pools[rel] += m[1]
				calls--
			}
			if calls != 0 {
				t.Errorf("%s opens an auxiliary pool this test cannot size", rel)
			}
			if dir == "services" && journal.Match(src) {
				journals = append(journals, strings.Split(rel, "/")[1])
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]string{
		"core/controljournal/journal.go":                            "1", // twice: journalPoolSize
		"core/usagereceipt/pools.go":                                "PoolConnections",
		"services/device-management/model/command_evidence_pool.go": "commandEvidenceSlots",
	}
	if !maps.Equal(pools, want) {
		t.Errorf("the pools beside the live one are %v, and instanceConnectionNeed counts %v", pools, want)
	}
	if want := []string{"command-delivery", "device-management"}; !slices.Equal(journals, want) {
		t.Errorf("the control journal's stores are opened by %v, and are counted for %v", journals, want)
	}

	src, err := os.ReadFile(filepath.Join(root, "core", "controljournal", "journal.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(src), "range []bool{false, true}") || journalPoolSize != 2 {
		t.Errorf("the control journal no longer opens two pools for each store, or they are not budgeted at %d", journalPoolSize)
	}
	src, err = os.ReadFile(filepath.Join(root, "services", "device-management", "model", "command_evidence_pool.go"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?m)^\s*(?:const )?commandEvidenceSlots\s*=\s*(\d+)$`).FindSubmatch(src)
	if m == nil || string(m[1]) != strconv.Itoa(evidencePoolSize) {
		t.Errorf("commandEvidenceSlots is %q and is budgeted at %d", m, evidencePoolSize)
	}
	// What the two logins may hold, spelled out: a pod's pools, and a second pod's in a rollout.
	need, err := instanceConnectionNeed(&State{Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []areaLimit{{Area: "dm-serve", Limit: 48}, {Area: "cd-serve", Limit: 44}}; !slices.Equal(need.Areas, want) {
		t.Errorf("the serving logins hold %v, want %v", need.Areas, want)
	}
}

// The default budget also admits a full-profile instance, and both of two v1.18 default-profile
// instances as they upgrade one after the other.
func TestTheDefaultBudgetAdmitsAFullInstanceAndUpgradedOnes(t *testing.T) {
	total := func(profile string) int {
		t.Helper()
		need, err := relationalProvisioningNeed(&State{Profile: profile})
		if err != nil {
			t.Fatal(err)
		}
		return need.total()
	}
	const released = 8 * servicePoolSize * rolloutSurge // a v1.18 default-profile login
	usable := defaultMaxConnections - rdbReservedConnections
	for what, need := range map[string]int{
		"a full-profile instance":    total("full"),
		"the first of two upgrades":  total("default") + released,
		"the second of two upgrades": 2 * total("default"),
	} {
		if need > usable {
			t.Errorf("%s needs %d connections and the default budget has %d", what, need, usable)
		}
		t.Logf("%s: %d of %d", what, need, usable)
	}
}

// 🔴 A RESTORE IS A ONE-SHOT FLAG, NOT A CLUSTER SETTING, and which of the two it is
// decides whether the NEXT ordinary install is refused.
//
// refuseAReinstallThatWouldHurt refuses a SETTINGS change under running instances,
// because every instance was built to the settings it found. Recording the restore in
// InstallSettings would make a recovery install differ from every install before and
// after it — so the flagless converge that follows a recovery, the very next thing an
// operator runs, would be refused under its own instances with the remedy "re-run with
// the settings it was installed with": restore again, over a store that already holds
// the recovered data.
//
// Asserted rather than assumed because the omission is invisible: InstallSettings
// compares by value, and a field added to it is refused-on-change for free.
func TestARestoreIsNotRecordedAsAClusterSetting(t *testing.T) {
	ordinary, _ := reinstallState()
	recovering, _ := reinstallState()
	recovering.Restore = RestorePlan{RdbFrom: "dc-rdb", RdbTargetTime: "2026-07-28T12:00:00Z"}

	if installSettingsFor(ordinary) != installSettingsFor(recovering) {
		t.Fatalf("a restore changed the cluster's recorded settings:\n  ordinary   %+v\n  recovering %+v\n"+
			"The next ordinary `dcctl install` would then be a settings CHANGE, and refused "+
			"under the instances the recovery just brought back.", installSettingsFor(ordinary),
			installSettingsFor(recovering))
	}

	// And the run after the recovery — no flags, instances up — is not refused.
	withClusterInstances(t, []string{"prod"}, nil)
	st, settings := reinstallState()
	if err := refuseAReinstallThatWouldHurt(context.Background(), st, installed(), settings, stateHere()); err != nil {
		t.Fatalf("the ordinary install following a recovery was refused: %v", err)
	}
}

// 🔴 AND THE RETRY, which is the case a presence-keyed guard would break. An install
// can die at many steps — the apply, the base identity, the record — and the operator's
// next move is the SAME command with the SAME flags. That must be allowed: the
// relational store either exists (the restore already happened, and is reported as a
// no-op) or does not (the restore runs). Neither is a reason to refuse.
func TestARetriedRecoveryInstallIsNotRefused(t *testing.T) {
	withClusterInstances(t, []string{"prod"}, nil)
	st, settings := reinstallState()
	st.Restore = RestorePlan{RdbFrom: "dc-rdb"}
	if err := refuseAReinstallThatWouldHurt(context.Background(), st, installed(), settings, stateHere()); err != nil {
		t.Fatalf("re-running a recovery install with the same flags was refused: %v\n"+
			"  A recovery is exactly the run most likely to be interrupted and need "+
			"repeating; a guard that blocks the retry blocks it during the incident.", err)
	}
}

// 🔴 THE HAND-OFF THE WHOLE SUITE WAS BLIND TO, measured: deleting `Restore:
// opts.Restore` from the State an install runs from failed nothing at all. Install
// needs a provider and a live cluster, so no test reaches that literal through the
// command — which is why the literal is now a function.
//
// Dropped, infraVars emits no restore variables and the apply initialises an EMPTY
// relational store. Green, ordinary, unremarkable — during the recovery the operator
// ran it for. It is asserted through the emitter rather than only through the field,
// because a field that is set and never emitted fails in exactly the same way.
func TestTheRestorePlanReachesTheStateAnInstallAppliesFrom(t *testing.T) {
	plan := RestorePlan{RdbFrom: "dc-rdb", RdbTargetTime: "2026-07-28T12:00:00Z"}
	st := installState(ClusterBinding{KubeContext: "kind-devicechain"}, "local",
		InstallOptions{Restore: plan})

	if st.Restore != plan {
		t.Fatalf("the install runs from %+v, not the plan it was given %+v", st.Restore, plan)
	}
	vars := infraVars(st)
	for _, want := range []string{
		"restore_rdb_from=dc-rdb",
		"restore_rdb_target_time=2026-07-28T12:00:00Z",
	} {
		if !slices.Contains(vars, want) {
			t.Errorf("%q never reached OpenTofu: the apply would initialise an empty "+
				"relational store and report success. Got %v", want, vars)
		}
	}
}

// 🔴 THE GUARD IN THE OPENTOFU ROOT MUST BE UNREACHABLE FROM dcctl, not merely
// survivable.
//
// terraform_data.restore_guard refuses backup_server_name_rdb equal to — or unset
// alongside — restore_rdb_from, because a recovered store pointed back at the archive
// it read comes up and then HANGS in `Setting up primary` on `Expected empty archive`.
// It does not fail the apply; it wedges the database.
//
// A dcctl that minted no path would hit that precondition on every recovery: still a
// refusal, but from a layer the operator is not driving, naming a variable dcctl does
// not expose, in the middle of an incident. So this asserts the emission the guard
// checks, exactly as the guard checks it.
//
// Measured, not assumed: reverting this to "keep the live path only" — which is what
// the code did before the relational restore shipped — failed nothing in this package.
func TestARelationalRecoveryNeverAsksForTheArchiveItIsReading(t *testing.T) {
	for _, tc := range []struct {
		what string
		live clusterArchiveState
	}{
		{"the store is gone (the disaster)", clusterArchiveState{}},
		{"CNPG is not installed yet (a rebuilt cluster)", clusterArchiveState{}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			st := compactState(false)
			st.Restore = RestorePlan{RdbFrom: RdbClusterName}

			settleRdbArchivePath(st, tc.live, testNow)

			vars := infraVars(st)
			if !slices.Contains(vars, "restore_rdb_from="+RdbClusterName) {
				t.Fatalf("the recovery itself never reached OpenTofu: %v", vars)
			}
			path := st.Values["backupServerNameRdb"]
			if path == "" {
				t.Fatalf("no archive path was settled for the recovered store. " +
					"backup_server_name_rdb is then unset, which the root reads as \"the " +
					"Cluster's own name\" — the archive being recovered FROM. restore_guard " +
					"refuses the apply, naming a variable dcctl does not expose.")
			}
			if path == RdbClusterName {
				t.Fatalf("the recovered store was told to archive into %q, the very archive "+
					"it is reading: `Setting up primary`, forever, during a recovery", path)
			}
			if !slices.Contains(vars, "backup_server_name_rdb="+path) {
				t.Errorf("the settled path %q never reached OpenTofu: %v", path, vars)
			}
		})
	}
}

// The counterweight, in both directions. An ordinary install must still emit NO
// relational archive path (the root's default is the Cluster's own name, which is
// right and which every cluster in the field is already using), and a LIVE store keeps
// the path it already owns.
func TestSettlingTheRelationalArchivePathLeavesAnOrdinaryInstallAlone(t *testing.T) {
	fresh := compactState(false)
	settleRdbArchivePath(fresh, clusterArchiveState{}, testNow)
	if got := fresh.Values["backupServerNameRdb"]; got != "" {
		t.Errorf("a fresh ordinary install settled on archive path %q; it must take the "+
			"root's default", got)
	}

	live := compactState(false)
	settleRdbArchivePath(live, clusterArchiveState{Exists: true, Path: "dc-rdb-2026"}, testNow)
	if got := live.Values["backupServerNameRdb"]; got != "dc-rdb-2026" {
		t.Errorf("a live store's archive path became %q; moving it retargets a WAL archiver "+
			"every instance on the cluster depends on", got)
	}
}

// 🔴 THE DEFAULT BUDGET ADMITS TWO DEFAULT-PROFILE INSTANCES, and that sentence is in the
// --max-connections help and the OpenTofu default. It is derived here from the same sizing the
// bootstrap admits an instance against, so it cannot stay true in prose while a profile grows.
func TestTheDefaultBudgetAdmitsTwoDefaultProfileInstances(t *testing.T) {
	// Every login counts, not only the instance's own: that is what admission adds up.
	each, err := relationalProvisioningNeed(&State{Profile: "default"})
	if err != nil {
		t.Fatal(err)
	}
	limit := each.total()
	if need := 2*limit + rdbReservedConnections; need > defaultMaxConnections {
		t.Errorf("two default-profile instances need %d connections (2 x %d + %d reserved) and the default budget is %d: "+
			"raise defaultMaxConnections and postgres_max_connections together, and the texts that say \"two\"",
			need, limit, rdbReservedConnections, defaultMaxConnections)
	}
	// ...and the cluster root's default is the same number, or a first install and a re-run disagree.
	raw, err := os.ReadFile("../../../deploy/opentofu/cluster/variables.tf")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)variable "postgres_max_connections" \{.*?default\s*=\s*(\d+)`).FindSubmatch(raw)
	if m == nil || string(m[1]) != strconv.Itoa(defaultMaxConnections) {
		t.Errorf("postgres_max_connections defaults to %q in variables.tf; defaultMaxConnections is %d", m, defaultMaxConnections)
	}
}
