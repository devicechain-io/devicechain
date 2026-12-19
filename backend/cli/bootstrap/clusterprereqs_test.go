// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hashicorp/terraform-exec/tfexec"
	kuberuntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestALockLostWhilePlanningClusterPrerequisitesStopsApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX fake tofu")
	}
	fakeHome(t)
	dir := t.TempDir()
	bin := filepath.Join(dir, "tofu")
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	kubeconfig := kubeFixture(t, dir, "kubeconfig", testKubeContext, map[string]string{testKubeContext: "unused.invalid"})
	t.Setenv("KUBECONFIG", kubeconfig)
	script := `#!/bin/sh
case "$1" in
  version) echo '{"terraform_version":"1.8.0","platform":"linux_amd64","provider_selections":{}}' ;;
  init|import) ;;
  workspace) echo default ;;
  show) echo '{"format_version":"1.0","values":{"root_module":{"resources":[{"address":"module.traefik[0].helm_release.traefik"}]}}}' ;;
  plan)
    for arg in "$@"; do
      case "$arg" in -out=*) : > "${arg#-out=}" ;; esac
    done
    : > "$0.plan"
    ;;
  apply) : > "$0.apply"; exit 1 ;;
  *) echo "unexpected subcommand: $1" >&2; exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	synctest.Test(t, func(t *testing.T) {
		now := time.Now()
		cs := fake.NewClientset(heldLease(testClaimNS, "installer", "prod", now, "1"))
		cs.PrependReactor("get", "leases", func(clienttesting.Action) (bool, kuberuntime.Object, error) {
			if _, err := os.Stat(bin + ".plan"); os.IsNotExist(err) {
				return false, nil, nil
			} else if err != nil {
				return true, nil, err
			}
			// The plan script signals the takeover before exiting.
			return true, heldLease(testClaimNS, "successor", "prod", now, "2"), nil
		})
		st := &State{KubeContext: testKubeContext, Claim: &Claim{client: cs, ns: testClaimNS, holder: "installer", lastHeld: now}}
		tf, err := openClusterPrereqs(t.Context(), st, testClusterUID)
		if err != nil {
			t.Fatal(err)
		}
		_, err = applyClusterPrereqs(t.Context(), st, tf, []string{"enable_ingress_nginx=false"}, infraNamespace)
		if _, statErr := os.Stat(bin + ".plan"); statErr != nil {
			t.Fatalf("prerequisites did not run the plan: %v (applyClusterPrereqs returned %v)", statErr, err)
		}
		if _, statErr := os.Stat(bin + ".apply"); !os.IsNotExist(statErr) {
			t.Errorf("OpenTofu apply ran after takeover (apply marker check: %v)", statErr)
		}
		if !errors.Is(err, ErrClaimLost) {
			t.Fatalf("applyClusterPrereqs returned %v, want ErrClaimLost", err)
		}
	})
}

// 🔴 NO ARCHIVE MEANS NO VARIABLES, NOT EMPTY ONES. Every archive variable has a
// default in the instance root, and an empty endpoint does NOT mean "no archive" to
// barman-cloud — it means the default AWS S3 endpoint. Passing empties would override
// working defaults with a configuration that archives at real AWS, to a bucket that
// does not exist, failing per WAL segment without stalling a single write.
func TestNoArchiveMeansNoArchiveVariables(t *testing.T) {
	if got := (ClusterArchive{}).archiveVars(); got != nil {
		t.Errorf("a cluster with no archive emitted %v; empty values would override the "+
			"instance root's defaults with the real AWS endpoint", got)
	}
	// ...and an archive that names a store but whose endpoint never arrived is the
	// same hazard wearing a fuller struct.
	partial := ClusterArchive{CredentialsSecret: "s", AccessKeyIDKey: "a", BucketTsdb: "b"}
	if got := partial.archiveVars(); got != nil {
		t.Errorf("an archive with no endpoint emitted %v; the endpoint is the one field "+
			"whose absence must suppress the rest", got)
	}
}

// 🔴🔴 AND EVERY NAME IT EMITS MUST BE ONE THE INSTANCE ROOT DECLARES.
//
// This is the assertion that ties the contract to the tree rather than to itself. The
// five names are written out in archiveVars as literals; renaming one in the instance
// root's variables.tf would leave dcctl passing a name nothing receives, and the
// symptom is an event store built with the root's DEFAULT archive settings — pointed
// at an endpoint and credentials from a different install, or at none.
func TestTheArchiveContractNamesOnlyInstanceRootVariables(t *testing.T) {
	archive := ClusterArchive{
		EndpointURL:       "http://dc-object-store.dc-system:9000",
		CredentialsSecret: "dc-object-store-credentials",
		AccessKeyIDKey:    "MINIO_ROOT_USER",
		SecretAccessKey:   "MINIO_ROOT_PASSWORD",
		BucketTsdb:        "devicechain-tsdb",
	}
	vars := archive.archiveVars()
	if len(vars) != 5 {
		t.Fatalf("the archive contract emitted %d variables, want 5: %v", len(vars), vars)
	}

	// Routed through splitVars, which is what the apply does — so a name neither root
	// declares fails here exactly as it would there.
	cluster, instance, err := splitVars(vars)
	if err != nil {
		t.Fatalf("the archive contract names a variable no root declares: %v", err)
	}
	if len(instance) != 5 {
		t.Errorf("only %d of the 5 archive variables reach the INSTANCE root (%v); the event "+
			"store would be built with the root's own defaults for the rest", len(instance), instance)
	}
	// 🔑 The counterweight. backup_endpoint_url and backup_credentials_secret are
	// declared by BOTH roots — the cluster root uses them for an external destination
	// — so this must not assert the cluster root receives nothing. What it asserts is
	// that the two names unique to the contract are the instance root's alone.
	for _, own := range []string{"backup_access_key_id_key", "backup_secret_access_key_key"} {
		for _, got := range cluster {
			if strings.HasPrefix(got, own+"=") {
				t.Errorf("%q reached the cluster root; the credential key NAMES are what the "+
					"cluster root exports, not what it consumes", own)
			}
		}
	}
}

// callPositions parses file and records where fn first calls each of names. A
// function declared nowhere is fatal: an order read off a function that no longer
// exists is an order nothing enforces.
func callPositions(t *testing.T, file, fn string, names ...string) (*token.FileSet, map[string]token.Pos) {
	t.Helper()
	fset := token.NewFileSet()
	src, err := os.ReadFile(filepath.Join(file))
	if err != nil {
		t.Fatalf("reading %s: %v", file, err)
	}
	parsed, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", file, err)
	}

	var decl *ast.FuncDecl
	ast.Inspect(parsed, func(n ast.Node) bool {
		if d, ok := n.(*ast.FuncDecl); ok && d.Recv == nil && d.Name.Name == fn {
			decl = d
		}
		return true
	})
	if decl == nil {
		t.Fatalf("%s no longer declares %s; nothing orders the calls this test pins", file, fn)
	}

	wanted := map[string]bool{}
	for _, n := range names {
		wanted[n] = true
	}
	positions := map[string]token.Pos{}
	// Descends into function literals too: Install runs the cluster apply inside the
	// closure it streams.
	ast.Inspect(decl, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		id, ok := call.Fun.(*ast.Ident)
		if !ok || !wanted[id.Name] {
			return true
		}
		// First occurrence wins, so a later reference cannot reorder the record.
		if _, seen := positions[id.Name]; !seen {
			positions[id.Name] = call.Pos()
		}
		return true
	})
	return fset, positions
}

type callOrder struct{ first, then, why string }

func assertCallOrder(t *testing.T, fn string, fset *token.FileSet, positions map[string]token.Pos, pairs []callOrder) {
	t.Helper()
	for _, pair := range pairs {
		if positions[pair.first] > positions[pair.then] {
			t.Errorf("%s calls %s at %s, AFTER %s at %s — %s", fn,
				pair.first, fset.Position(positions[pair.first]),
				pair.then, fset.Position(positions[pair.then]), pair.why)
		}
	}
}

// 🔴🔴 THE ORDERING GUARD FOR AN INSTANCE, AND IT IS THE ONLY THING ENFORCING A
// DEPENDENCY OPENTOFU USED TO ENFORCE FOR US.
//
// One root and one graph ordered "create the namespace" before "write a Secret into
// it", and "write the credential" before "create the database Cluster that reads it".
// A bootstrap now applies only the instance root, on a cluster `dcctl install` already
// prepared, so the edges between its steps are applyInfra's SEQUENCE and nothing else.
// applyInfra reaches a real tofu binary and a real cluster, so no unit test can run it —
// which is exactly the case leg 3 met and answered the same way: read the source.
//
// 🔑 IT PINS ORDER, NOT PRESENCE. Every call present in the wrong order is the defect:
// credentials written after the instance apply means CloudNativePG mints its own event
// store password while every service holds the one dcctl minted. It comes up green and
// silently wrong.
func TestApplyInfraAppliesOnlyTheInstanceInOrder(t *testing.T) {
	fset, positions := callPositions(t, "tofu.go", "applyInfra",
		"instanceRootVarsIn", "openInstanceRoot", "kubeClients", "ensureNamespaceForRelease", "writeMintedSecrets",
		"provisionInstanceDatabase", "applyInstanceInfra",
		// The cluster half, which must NOT be here.
		"applyClusterPrereqs", "markInstallApplying", "writeInstalled", "writeClusterSecrets")

	for _, want := range []struct{ name, why string }{
		{"instanceRootVarsIn", "nothing would compose the instance root's -vars, so the apply would run on the roots' defaults"},
		{"openInstanceRoot", "nothing would run the fences that refuse an instance this build would damage"},
		{"kubeClients", "there would be no client to create the instance namespace or write its credentials with"},
		{"ensureNamespaceForRelease", "the instance's credentials could not be written into its own namespace"},
		{"writeMintedSecrets", "CloudNativePG would mint its own password and no service would hold it"},
		{"provisionInstanceDatabase", "services would connect as a login that does not exist, to a database nothing created"},
		{"applyInstanceInfra", "the instance's own broker and event store would never be applied"},
	} {
		if _, ok := positions[want.name]; !ok {
			t.Fatalf("applyInfra no longer calls %s — %s", want.name, want.why)
		}
	}

	// 🔴 THE CLUSTER HALF IS THE INSTALL'S. A bootstrap that re-applied it, re-wrote its
	// credentials, or re-marked its record would be a second writer of what every other
	// instance on the cluster runs on — and one whose flags no longer exist.
	for _, name := range []string{"applyClusterPrereqs", "markInstallApplying", "writeInstalled", "writeClusterSecrets"} {
		if _, ok := positions[name]; ok {
			t.Errorf("applyInfra calls %s at %s; the cluster prerequisites are `dcctl install`'s, "+
				"and a bootstrap follows its record rather than re-applying or re-recording them",
				name, fset.Position(positions[name]))
		}
	}

	assertCallOrder(t, "applyInfra", fset, positions, []callOrder{
		{"openInstanceRoot", "kubeClients",
			"the fences must refuse before anything connects to write to the cluster"},
		{"openInstanceRoot", "ensureNamespaceForRelease",
			"the fences must refuse before the instance namespace is created"},
		{"kubeClients", "ensureNamespaceForRelease",
			"the namespace is created through the client, which has to exist first"},
		{"ensureNamespaceForRelease", "writeMintedSecrets",
			"the instance's credentials are written into its own namespace, which has to exist first"},
		{"writeMintedSecrets", "provisionInstanceDatabase",
			"the login is created with the password in its Secret, which has to be written first"},
		{"writeMintedSecrets", "applyInstanceInfra",
			"CloudNativePG reads the event store's credentials Secret when it CREATES the Cluster " +
				"and never again, so a Secret written afterwards leaves the role on one password " +
				"and every service on another"},
		{"provisionInstanceDatabase", "applyInstanceInfra",
			"a database by this name owned by someone else must be refused before anything of " +
				"this instance's is built on top of it"},
	})
}

// 🔴 WHAT THE splitVars ENTRY ABOVE USED TO HOLD, NOW THAT THE ASSEMBLY HAS TWO CALLERS.
// applyInfra and an upgrade's plan both take their -vars from instanceRootVars, so the
// routing by root lives there: without splitVars every -var would go to the instance
// root, and it would refuse the cluster root's. And an upgrade must compose its inputs
// through the SAME assembly, or the two verbs apply one root with different inputs.
func TestInstanceRootVarsAreRoutedAndSharedByBothVerbs(t *testing.T) {
	_, positions := callPositions(t, "tofu.go", "instanceRootVarsIn", "splitVars", "infraVarsIn")
	for _, name := range []string{"splitVars", "infraVarsIn"} {
		if _, ok := positions[name]; !ok {
			t.Errorf("instanceRootVarsIn no longer calls %s", name)
		}
	}
	_, up := callPositions(t, "upgradeinfra.go", "prepareUpgradePlan", "instanceRootVarsIn", "infraVarsIn")
	if _, ok := up["instanceRootVarsIn"]; !ok {
		t.Error("an upgrade's plan does not take its -vars from instanceRootVars")
	}
	if _, ok := up["infraVarsIn"]; ok {
		t.Error("an upgrade's plan calls infraVars directly, around the routing and the archive contract")
	}
	for _, c := range []struct{ file, fn string }{{"tofu.go", "applyInstanceInfra"}, {"upgradeinfra.go", "applyUpgradeInfra"}} {
		if _, p := callPositions(t, c.file, c.fn, "readInstanceInfraOutputs"); p["readInstanceInfraOutputs"] == 0 {
			t.Errorf("%s does not record what its apply reported through readInstanceInfraOutputs", c.fn)
		}
	}
}

// 🔴🔴 THE SAME GUARD FOR THE CLUSTER HALF, which moved into Install with the edges
// between its steps. Install needs a provider, a tofu binary and a live cluster, so it
// is held by its source the same way.
func TestInstallAppliesThePrerequisitesInOrder(t *testing.T) {
	fset, positions := callPositions(t, "install.go", "Install",
		"connectAndRefuse", "resolveCredentials", "installClusterVars", "checkRelationalStoreOwner", "prepareClusterPrereqs",
		"ensureInfraNamespace", "writeClusterSecrets", "markInstallApplying", "applyClusterPrereqs",
		"withProvisionerSession", "finishInstall")

	for _, want := range []struct{ name, why string }{
		{"connectAndRefuse", "a re-install from another machine, one that changes the cluster under running instances, or one naming a VolumeSnapshotClass that cannot work, would go ahead"},
		{"resolveCredentials", "a re-install would mint fresh passwords over the ones the live store runs on"},
		{"installClusterVars", "every -var would go to the cluster root, and it would refuse the instance root's; and the control-plane scrapes of a managed cluster would stay on and alert forever"},
		{"checkRelationalStoreOwner", "a store built before per-instance logins would have its owner Secret rewritten under it"},
		{"ensureInfraNamespace", "the credentials below cannot be written into a namespace that is not there"},
		{"writeClusterSecrets", "CloudNativePG would mint its own password for the shared store and nothing would hold it"},
		{"markInstallApplying", "a failed re-install would leave the previous record reading as installed"},
		{"applyClusterPrereqs", "the cluster would have no operator, no ingress and no shared database"},
		{"withProvisionerSession", "the base identity every instance's login is created as would not exist"},
		{"finishInstall", "nothing would record that the cluster prerequisites are installed (every bootstrap would refuse), and nothing would wait for the relational store to have all its instances"},
	} {
		if _, ok := positions[want.name]; !ok {
			t.Fatalf("Install no longer calls %s — %s", want.name, want.why)
		}
	}

	assertCallOrder(t, "Install", fset, positions, []callOrder{
		{"connectAndRefuse", "checkRelationalStoreOwner",
			"a re-install that would hurt the cluster must be refused before anything is checked or written"},
		{"connectAndRefuse", "markInstallApplying",
			"a refused re-install must not leave the record reading as applying, which every bootstrap refuses"},
		{"resolveCredentials", "writeClusterSecrets",
			"the credentials written are the ones this run settled, reusing what the live store holds"},
		{"checkRelationalStoreOwner", "ensureInfraNamespace",
			"a store that cannot isolate instances must be refused before the first write"},
		{"prepareClusterPrereqs", "ensureInfraNamespace",
			"the effective-state ingress-nginx refusal must precede writes"},
		{"ensureInfraNamespace", "writeClusterSecrets",
			"a Secret cannot be written into a namespace that does not exist yet"},
		{"writeClusterSecrets", "applyClusterPrereqs",
			"CloudNativePG reads the credentials Secret when it CREATES the shared relational " +
				"Cluster and never again, so a Secret written afterwards leaves the role on one " +
				"password and every instance's provisioning on another"},
		{"markInstallApplying", "applyClusterPrereqs",
			"the record must say an apply is under way BEFORE one is, or a failure mid-apply " +
				"leaves the previous record reading as a finished install"},
		{"applyClusterPrereqs", "withProvisionerSession",
			"the base identity is created on the store the cluster apply builds"},
		{"withProvisionerSession", "finishInstall",
			"a cluster recorded as installed without its base identity refuses the first bootstrap"},
		{"applyClusterPrereqs", "finishInstall",
			"the record may say installed only after the apply that installs has succeeded"},
	})
}

// The cluster root's variables are produced in ONE place, and the control-plane detection is
// inside it: a detection called beside it would be one line nothing notices missing.
func TestInstallClusterVarsDecidesTheScrapesBeforeRouting(t *testing.T) {
	fset, positions := callPositions(t, "controlplane.go", "installClusterVars",
		"settleControlPlaneScrapes", "splitVars", "infraVars")
	for _, name := range []string{"settleControlPlaneScrapes", "splitVars", "infraVars"} {
		if _, ok := positions[name]; !ok {
			t.Fatalf("installClusterVars no longer calls %s", name)
		}
	}
	assertCallOrder(t, "installClusterVars", fset, positions, []callOrder{
		{"settleControlPlaneScrapes", "infraVars",
			"the variables would be assembled from a State the detection has not yet filled in"},
	})
}

// The refusals Install runs before its first write live in connectAndRefuse, which
// hands Install the clients every write goes through; this holds what is inside it.
// TestAnInstallRefusesABadSnapshotClassBeforeAnyWrite exercises the snapshot half.
func TestInstallRefusesInsideTheConnectionItWritesThrough(t *testing.T) {
	fset, positions := callPositions(t, "install.go", "connectAndRefuse",
		"installClients", "previousInstall", "refuseAReinstallThatWouldHurt", "checkVolumeSnapshotClass")
	for _, want := range []struct{ name, why string }{
		{"refuseAReinstallThatWouldHurt", "a re-install from another machine, or one that changes the cluster under running instances, would go ahead"},
		{"checkVolumeSnapshotClass", "a VolumeSnapshotClass that cannot take or prune snapshots would be installed"},
	} {
		if _, ok := positions[want.name]; !ok {
			t.Fatalf("connectAndRefuse no longer calls %s — %s", want.name, want.why)
		}
	}
	assertCallOrder(t, "connectAndRefuse", fset, positions, []callOrder{
		{"previousInstall", "refuseAReinstallThatWouldHurt",
			"the re-install refusal judges the record this run read"},
	})
}

// callCounts counts every call to each of names inside fn. callPositions records only the
// FIRST, which is exactly what hides a second call.
func callCounts(t *testing.T, file, fn string, names ...string) map[string]int {
	t.Helper()
	src, err := os.ReadFile(file)
	if err != nil {
		t.Fatalf("reading %s: %v", file, err)
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), file, src, 0)
	if err != nil {
		t.Fatalf("parsing %s: %v", file, err)
	}
	counts := map[string]int{}
	found := false
	for _, d := range parsed.Decls {
		decl, ok := d.(*ast.FuncDecl)
		if !ok || decl.Recv != nil || decl.Name.Name != fn {
			continue
		}
		found = true
		ast.Inspect(decl, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok {
					for _, name := range names {
						if id.Name == name {
							counts[name]++
						}
					}
				}
			}
			return true
		})
	}
	if !found {
		t.Fatalf("%s no longer declares %s", file, fn)
	}
	return counts
}

// 🔴 A DRY RUN'S REFUSALS ARE A FUNCTION OF THEIR OWN, and Install calls the refusal
// once. callPositions keeps the first occurrence of each name, so a second
// connectAndRefuse above the real one would become the position the order test pins
// and blind it to the real call moving; and a second identity reader would be two
// readers of one input.
func TestInstallCallsItsRefusalsOnceAndTheDryRunMakesTheSameOnes(t *testing.T) {
	c := callCounts(t, "install.go", "Install",
		"connectAndRefuse", "IdentifyCluster", "identifyCluster", "rehearseInstallRefusals")
	if c["connectAndRefuse"] != 1 {
		t.Errorf("Install calls connectAndRefuse %d time(s), want 1 (the dry run goes through rehearseInstallRefusals)", c["connectAndRefuse"])
	}
	if c["IdentifyCluster"] != 0 || c["identifyCluster"] != 1 {
		t.Errorf("Install reads the cluster's identity through IdentifyCluster %d and identifyCluster %d time(s), want 0 and 1", c["IdentifyCluster"], c["identifyCluster"])
	}
	if c["rehearseInstallRefusals"] != 1 {
		t.Errorf("Install calls rehearseInstallRefusals %d time(s), want 1", c["rehearseInstallRefusals"])
	}

	fset, positions := callPositions(t, "install.go", "rehearseInstallRefusals", "identifyCluster", "connectAndRefuse")
	for _, name := range []string{"identifyCluster", "connectAndRefuse"} {
		if _, ok := positions[name]; !ok {
			t.Fatalf("rehearseInstallRefusals no longer calls %s", name)
		}
	}
	assertCallOrder(t, "rehearseInstallRefusals", fset, positions, []callOrder{
		{"identifyCluster", "connectAndRefuse", "the refusals judge the cluster this rehearsal identified"},
	})
}

// 🔴 A MISSING OUTPUT MUST STOP THE RUN, and the mutation round is why this test
// exists: reading an absent output as an empty string SURVIVED, because every branch
// inside applyClusterPrereqs needs a tofu binary and a live cluster to reach. The
// decode was extracted so the input class that reaches it can be supplied.
//
// 🔑 THE FAILURE THIS PREVENTS IS SILENT. Empty is a legitimate value — it is what the
// cluster root exports when backups are off — so an absent output read as empty says
// "this cluster has no archive" when what actually happened is that the cluster root
// stopped exporting it. The instance is then built with archiving disabled, comes up
// green, and the difference surfaces when someone tries to restore.
func TestAMissingArchiveOutputIsAnErrorNotAnEmptyArchive(t *testing.T) {
	full := map[string]tfexec.OutputMeta{
		"backup_endpoint_url":          {Value: []byte(`"http://dc-object-store.dc-system:9000"`)},
		"backup_credentials_secret":    {Value: []byte(`"dc-object-store-credentials"`)},
		"backup_access_key_id_key":     {Value: []byte(`"MINIO_ROOT_USER"`)},
		"backup_secret_access_key_key": {Value: []byte(`"MINIO_ROOT_PASSWORD"`)},
		"backup_bucket_tsdb":           {Value: []byte(`"devicechain-tsdb"`)},
	}

	// The counterweight first: a complete set must decode, or the refusals below are
	// satisfied by a function that rejects everything.
	got, err := archiveFromOutputs(full)
	if err != nil {
		t.Fatalf("a complete output set was refused: %v", err)
	}
	if got.EndpointURL == "" || got.BucketTsdb != "devicechain-tsdb" {
		t.Fatalf("the contract decoded wrongly: %+v", got)
	}

	// ...and every field on its own, so a check that happens to notice one absence
	// cannot stand in for the rest.
	for name := range full {
		t.Run("missing "+name, func(t *testing.T) {
			partial := map[string]tfexec.OutputMeta{}
			for k, v := range full {
				if k != name {
					partial[k] = v
				}
			}
			_, err := archiveFromOutputs(partial)
			if err == nil {
				t.Fatalf("a missing %q output was read as an empty value; the instance would "+
					"be built with archiving silently disabled", name)
			}
			if !strings.Contains(err.Error(), name) {
				t.Errorf("the refusal does not name %q: %v", name, err)
			}
		})
	}
}

// 🔴 EMPTY IS A REAL ANSWER, and must not be confused with the absence above. The
// cluster root exports empty strings when backups are off, and that has to decode
// cleanly into an archive that emits no variables.
func TestAnArchiveThatIsOffDecodesRatherThanFailing(t *testing.T) {
	off := map[string]tfexec.OutputMeta{
		"backup_endpoint_url":          {Value: []byte(`""`)},
		"backup_credentials_secret":    {Value: []byte(`""`)},
		"backup_access_key_id_key":     {Value: []byte(`""`)},
		"backup_secret_access_key_key": {Value: []byte(`""`)},
		"backup_bucket_tsdb":           {Value: []byte(`""`)},
	}
	got, err := archiveFromOutputs(off)
	if err != nil {
		t.Fatalf("a cluster with backups off was refused: %v", err)
	}
	if vars := got.archiveVars(); vars != nil {
		t.Errorf("a cluster with no archive emitted %v", vars)
	}
}

// 🔴 NO CLUSTER IDENTITY, NO APPLY. The guard is the first statement in applyInfra
// and returns before any tofu binary or cluster is reached, which is what makes it
// testable at all — and the mutation round found it untested.
//
// Falling back to the kube-context name is the tempting alternative and is exactly
// what must not happen: a cluster deleted and recreated wears the same context name,
// so state filed under it would be inherited by a cluster holding none of those
// resources, and the apply would plan updates to things that do not exist.
func TestApplyInfraRefusesAClusterItCannotIdentify(t *testing.T) {
	err := applyInfra(context.Background(), &State{
		Instance: "a", KubeContext: "kind-a", Values: map[string]string{},
	})
	if err == nil {
		t.Fatal("a bootstrap with no cluster identity was allowed to apply; it would file " +
			"the shared prerequisite state under a key the next cluster inherits")
	}
	if !strings.Contains(err.Error(), "identity") {
		t.Errorf("the refusal does not say what is missing: %v", err)
	}
}

func TestClusterApplyRefusesNginxTrackedOnlyInTheActiveWorkspace(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX fake tofu")
	}
	for _, phase := range []string{"before adoption", "after the Traefik plan"} {
		t.Run(phase, func(t *testing.T) {
			inHome(t)
			writeClusterState(t, testClusterUID, nginxStateJSON(false, "", ""))
			dir := t.TempDir()
			bin := filepath.Join(dir, "tofu")
			t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv("KUBECONFIG", kubeFixture(t, dir, "kubeconfig", testKubeContext, map[string]string{testKubeContext: "unused.invalid"}))
			t.Setenv("DC_TEST_INGRESS_CHANGE", phase)
			script := `#!/bin/sh
case "$1" in
  version) echo '{"terraform_version":"1.8.0","platform":"linux_amd64","provider_selections":{}}' ;;
  init)
    [ "$(basename "$(pwd)")" = cluster ] || { pwd >&2; exit 1; }
    mkdir -p .terraform
    echo alternate > .terraform/environment
    ;;
  workspace) cat .terraform/environment ;;
  show)
    case "$*" in *traefik-check.tfplan*) echo '{"format_version":"1.2","terraform_version":"1.8.0"}'; exit ;; esac
    [ "$(cat .terraform/environment)" = alternate ] || exit 1
    namespace='{"address":"module.namespace","resources":[{"address":"module.namespace.kubernetes_namespace_v1.this[0]"}]}'
    traefik='{"address":"module.traefik[0]","resources":[{"address":"module.traefik[0].helm_release.traefik"}]}'
    nginx='{"address":"module.ingress_nginx[0]","resources":[{"address":"module.ingress_nginx[0].helm_release.ingress_nginx"}]}'
    modules="$namespace,$traefik"
    if [ "$DC_TEST_INGRESS_CHANGE" = "before adoption" ] || [ -f "$0.plan" ]; then
      modules="$modules,$nginx"
    fi
    printf '{"format_version":"1.0","values":{"root_module":{"child_modules":[%s]}}}\n' "$modules"
    ;;
  plan)
    for arg in "$@"; do
      case "$arg" in -out=*) : > "${arg#-out=}" ;; esac
    done
    : > "$0.plan"
    ;;
  import|apply) echo "$1" >> "$0.writes"; exit 1 ;;
  *) exit 1 ;;
esac
`
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			st := &State{KubeContext: testKubeContext}
			tf, err := openClusterPrereqs(t.Context(), st, testClusterUID)
			if err != nil {
				t.Fatal(err)
			}
			_, err = applyClusterPrereqs(t.Context(), st, tf,
				[]string{"enable_ingress_nginx=false", "ingress_nginx_is_foreign=true"}, infraNamespace)
			if err == nil || !strings.Contains(err.Error(), "active OpenTofu workspace tracks ingress-nginx") {
				t.Errorf("apply returned %v, want active-workspace ownership refusal", err)
			}
			if writes, err := os.ReadFile(bin + ".writes"); !os.IsNotExist(err) {
				t.Errorf("unexpected state writes %q (read error %v)", writes, err)
			}
		})
	}
}
