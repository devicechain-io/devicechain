// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	pgx "github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"helm.sh/helm/v3/pkg/chart"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

// The catalog's one area with a database login of its own is automation, which only the full profile
// runs. The tests that need one on another profile stand an area in for it through the seams that
// decide membership (isAreaBound, hasAreaLogin): dashboard-management, a relational area of the
// default profile, or mcp, an area-bound area that opens no pool. Nothing outside a test assigns the seams.
const standInArea = "dashboard-management"

func standInAreaBound(t *testing.T, area string) {
	t.Helper()
	prev, prevLogin := isAreaBound, hasAreaLogin
	t.Cleanup(func() { isAreaBound, hasAreaLogin = prev, prevLogin })
	isAreaBound = func(a string) bool { return a == area }
	hasAreaLogin = func(_ *State, a string) bool { return a == area }
}

// takeServing removes the need of the areas that sign in as their schema's owner, which every
// profile has, and returns what it was in all.
func takeServing(need *connectionNeed) (n int) {
	need.Areas = slices.DeleteFunc(slices.Clone(need.Areas), func(a areaLimit) bool {
		if servingLoginArea(a.Area) == "" {
			return false
		}
		n += a.Limit
		return true
	})
	return n
}

var everyProfile = []functionalarea.Profile{
	functionalarea.ProfileDefault, functionalarea.ProfileFull,
	functionalarea.ProfileTelemetry, functionalarea.ProfileIngestOnly,
}

// legacyInstanceLimit is the instance login's limit as it was before area logins existed: every
// relational area's pods, at a full pool, mid-rollout.
func legacyInstanceLimit(t *testing.T, profile functionalarea.Profile) int {
	t.Helper()
	areas, err := functionalarea.ResolveEnabled(string(profile), nil)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, a := range areas {
		if relationalAreas[a] {
			n += servicePoolSize * rolloutSurge
		}
		switch a {
		case functionalarea.DeviceManagement:
			n += (journalPoolSize + evidencePoolSize) * rolloutSurge
		case functionalarea.CommandDelivery:
			n += journalPoolSize * rolloutSurge
		}
	}
	return n
}

// servingAuxiliary is what the pools beside the live one add to an instance that runs
// both device-management and command-delivery.
const servingAuxiliary = (2*journalPoolSize + evidencePoolSize) * rolloutSurge

// 🔴🔴 AN INSTANCE THAT RUNS NO AREA-BOUND RELATIONAL AREA KEEPS ITS NUMBERS AND GETS NO NEW
// OBJECTS: the same limit for its login, nothing more admitted, no area login, no Secret, no
// Job to report. An upgrade that adds nothing must ask a store at its budget for nothing more.
//
// The negative control is the stand-in below it: the same profile with one area made area-bound
// moves every one of those numbers, so this test can see a change when there is one.
func TestAnInstanceWithNoAreaBoundRelationalAreaKeepsItsNumbers(t *testing.T) {
	ctx := context.Background()
	checked := 0
	for _, p := range everyProfile {
		areas, err := functionalarea.ResolveEnabled(string(p), nil)
		if err != nil {
			t.Fatal(err)
		}
		if slices.ContainsFunc(areas, func(a functionalarea.FunctionalArea) bool { return hasAreaLogin(&State{}, string(a)) }) {
			continue // runs an area with a login of its own: TestAutomationIsSizedOnItsOwnLogin
		}
		checked++
		t.Run(string(p), func(t *testing.T) {
			st := mintState(t)
			st.Profile = string(p)
			need, err := instanceConnectionNeed(st)
			if err != nil {
				t.Fatal(err)
			}
			total := need.total()
			serving := takeServing(&need)
			want := legacyInstanceLimit(t, p) - serving
			if serving == 0 || total != want+serving {
				t.Fatalf("profile %s needs %d in all, %d of it for the schema owners' logins; before area logins it needed %d", p, total, serving, want+serving)
			}
			if need.Instance != want || need.total() != want || len(need.Areas) != 0 {
				t.Fatalf("profile %s needs %+v (total %d); before area logins it needed %d for the instance's login and nothing else",
					p, need, need.total(), want)
			}
			if got, _ := instanceConnectionLimit(st); got != want {
				t.Fatalf("instanceConnectionLimit = %d, want %d", got, want)
			}
			c := fake.NewClientset()
			logins, err := ensureAreaDatabaseSecrets(ctx, c, st, need.Areas)
			if err != nil || logins != nil || len(c.Actions()) != 0 {
				t.Fatalf("an instance with no area login touched the cluster: logins %v, err %v, actions %v", logins, err, c.Actions())
			}
			if jobs := releaseHookJobs(st); len(jobs) != 2 || jobs[0].name != brokerAdminJobName(st.Instance) ||
				jobs[1].name != replacementPreflightHookJob(st.Instance).name {
				t.Fatalf("an instance with no area login reports hook Jobs %v; only the broker administrator's and the replacement preflight exist", jobs)
			}
		})
	}
	if checked < 3 {
		t.Fatalf("only %d profiles run no area with a login of its own; default, telemetry and ingest-only do", checked)
	}

	// The control.
	standInAreaBound(t, standInArea)
	st := mintState(t)
	st.Profile = string(functionalarea.ProfileDefault)
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	if serving := takeServing(&need); need.Instance+serving == legacyInstanceLimit(t, functionalarea.ProfileDefault) || len(need.Areas) != 1 {
		t.Fatalf("the control did not move: an area-bound relational area left the need at %+v", need)
	}
}

// 🔴 AUTOMATION SIGNS IN AS ITS OWN LOGIN: on the full profile its pool leaves the instance's login
// for automation's own, and its migration Job's two connections join the instance's, which owns the
// schema the Job migrates. The Job is one of the release's hook Jobs, so a failure of it is reported
// with its log.
func TestAutomationIsSizedOnItsOwnLogin(t *testing.T) {
	if !isAreaBound("automation") || !hasAreaLogin(&State{}, "automation") {
		t.Fatal("automation is not sized as an area login")
	}
	st := mintState(t)
	st.Profile = string(functionalarea.ProfileFull)
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	pool := servicePoolSize * rolloutSurge
	total, serving := need.total(), takeServing(&need)
	if !slices.Equal(need.Areas, []areaLimit{{Area: "automation", Limit: pool}}) {
		t.Errorf("the full profile requires area logins %v, want automation at %d", need.Areas, pool)
	}
	allPools := legacyInstanceLimit(t, functionalarea.ProfileFull) + 2*receiptPoolSize*rolloutSurge
	if need.Instance != allPools-serving-pool+migrateJobConnections || total != allPools+migrateJobConnections {
		t.Errorf("the full profile needs %+v (total %d), want %d on the instance's login and %d in all",
			need, total, allPools-serving-pool+migrateJobConnections, allPools+migrateJobConnections)
	}
	jobs := releaseHookJobs(st)
	if len(jobs) != 3 || jobs[2].name != areaMigrateJobName(st.Instance, "automation") {
		t.Errorf("the full profile reports hook Jobs %v; want the broker administrator's, the replacement preflight and automation's migration Job", jobs)
	}
}

// The areas whose pods load a login of their own (core's config.AreaDatabaseLoginAreas), the areas
// dcctl sizes and provisions a login for (areaLoginWired), and the chart's list
// (devicechain.areaDatabaseLoginAreas) are one set. A pod given a login dcctl never provisioned
// cannot start; a login provisioned for pods that never load it is an allowance nothing uses.
func TestTheAreasWithALoginAreTheServicesThatLoadOne(t *testing.T) {
	var wired []string
	for a, on := range areaLoginWired {
		if on {
			wired = append(wired, a)
		}
	}
	slices.Sort(wired)
	if want := config.AreaDatabaseLoginAreas(); !slices.Equal(wired, want) {
		t.Errorf("areaLoginWired = %v, config.AreaDatabaseLoginAreas = %v", wired, want)
	}
	if got := chartHelperList(t, "devicechain.areaDatabaseLoginAreas"); !slices.Equal(got, wired) {
		t.Errorf("devicechain.areaDatabaseLoginAreas = %v, areaLoginWired = %v", got, wired)
	}
}

// 🔴 AN AREA IS SIZED AS AN AREA LOGIN EXACTLY WHEN THE CHART WIRES ONE: its pods are given the
// area's own login from the area's database Secret, and its migration Job is rendered as a
// pre-install/pre-upgrade hook that runs `<area> migrate` WITHOUT that login. Sized as a login while
// its pods still read the instance's credential, an exactly-fitting instance is refused for a Job
// that never runs and the pods draw on an allowance that no longer counts them; wired but not sized,
// the login is never provisioned. Checked against the full profile's release, hooks included, for
// every area-bound relational area, by what the objects SAY (the env references, the Job's command
// and hook events), not by a name appearing somewhere. The controls are the same chart with the env
// projection or the Job taken out, each of which the check must call unwired.
func TestAnAreaLoginIsSizedOnlyWhenTheChartWiresIt(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	vals := helmValues(st)
	ch := shippedChart(t)
	checked := 0
	for a := range relationalAreas {
		if !isAreaBound(string(a)) {
			continue
		}
		checked++
		wired, why := chartWiresAreaLogin(t, ch, vals, st.Instance, string(a))
		if got := hasAreaLogin(st, string(a)); got != wired {
			t.Errorf("area %s is sized as an area login: %v, but the chart wires its login and migration Job: %v (%s)",
				a, got, wired, why)
		}
	}
	if checked == 0 {
		t.Fatal("no area-bound relational area was checked; the catalog has automation")
	}

	for name, mutate := range map[string]func(string) string{
		"no env projection": func(s string) string { return strings.ReplaceAll(s, `"DC_RDB_USER"`, `"DC_RDB_UNUSED"`) },
		"no migration Job":  func(s string) string { return strings.ReplaceAll(s, "kind: Job", "kind: ConfigMap") },
		"Job given the login": func(s string) string {
			return strings.Replace(s, "            - name: DC_MS_FUNCTIONAL_AREA\n              value: {{ $area | quote }}\n          {{- with $migration.resources }}",
				"            - name: DC_MS_FUNCTIONAL_AREA\n              value: {{ $area | quote }}\n            - name: DC_RDB_USER\n              value: x\n          {{- with $migration.resources }}", 1)
		},
	} {
		if wired, _ := chartWiresAreaLogin(t, mutatedChart(t, ch, mutate), vals, st.Instance, "automation"); wired {
			t.Errorf("control %q: the check still calls automation wired", name)
		}
	}
}

// chartWiresAreaLogin reports whether the chart rendered with vals gives area's pods its own login
// and renders its migration Job, and if not, why not.
func chartWiresAreaLogin(t *testing.T, ch *chart.Chart, vals map[string]interface{}, instance, area string) (bool, string) {
	t.Helper()
	rel := renderReleaseOf(t, ch, vals)
	secret := areaDatabaseSecretName(instance, area)
	dep := renderedDeploymentOf(t, rel, area)
	if dep == nil {
		return false, "no Deployment"
	}
	refs := map[string]*corev1.SecretKeySelector{}
	for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil {
			refs[e.Name] = e.ValueFrom.SecretKeyRef
		}
	}
	for env, key := range map[string]string{config.EnvRdbUser: secretKeyUsername, config.EnvRdbPassword: secretKeyPassword} {
		r := refs[env]
		if r == nil || r.Name != secret || r.Key != key {
			return false, fmt.Sprintf("%s reads %+v, want %s/%s", env, r, secret, key)
		}
		if r.Optional != nil && *r.Optional {
			return false, env + " is optional"
		}
	}
	job, events := migrateHookJob(t, rel, areaMigrateJobName(instance, area))
	if job == nil {
		return false, "no migration Job hook"
	}
	if !slices.Equal(events, []string{"pre-install", "pre-upgrade"}) {
		return false, fmt.Sprintf("the Job runs on %v", events)
	}
	c := job.Spec.Template.Spec.Containers[0]
	if !slices.Equal(c.Args, []string{"migrate"}) {
		return false, fmt.Sprintf("the Job runs %v", c.Args)
	}
	sawArea := false
	for _, e := range c.Env {
		if e.Name == config.EnvRdbUser || e.Name == config.EnvRdbPassword {
			return false, "the Job is given the runtime login"
		}
		if e.Name == "DC_MS_FUNCTIONAL_AREA" {
			sawArea = e.Value == area
		}
	}
	if !sawArea {
		return false, "the Job does not run as the area"
	}
	if c.Image != dep.Spec.Template.Spec.Containers[0].Image {
		return false, fmt.Sprintf("the Job runs image %s, the area runs %s", c.Image, dep.Spec.Template.Spec.Containers[0].Image)
	}
	return true, ""
}

// 🔴 THE AREA'S PODS LEAVE THE INSTANCE'S LOGIN FOR THEIR OWN, AND ITS MIGRATION JOB STAYS ON IT.
func TestAreaLoginComesOutOfTheInstanceBudget(t *testing.T) {
	standInAreaBound(t, standInArea)
	st := mintState(t)
	st.Profile = string(functionalarea.ProfileDefault)
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	legacy := legacyInstanceLimit(t, functionalarea.ProfileDefault)
	area := servicePoolSize * rolloutSurge
	total, serving := need.total(), takeServing(&need)
	legacy -= serving
	if need.Instance != legacy-area+migrateJobConnections {
		t.Errorf("the instance's login needs %d, want %d (the area's %d moved out, the Job's %d in)",
			need.Instance, legacy-area+migrateJobConnections, area, migrateJobConnections)
	}
	if !slices.Equal(need.Areas, []areaLimit{{Area: standInArea, Limit: area}}) {
		t.Errorf("the area logins need %v, want %s at %d", need.Areas, standInArea, area)
	}
	if total != legacy+serving+migrateJobConnections {
		t.Errorf("the instance holds %d in all, want %d", total, legacy+serving+migrateJobConnections)
	}

	// 🔴 A NON-RELATIONAL AREA-BOUND AREA HAS NO DATABASE LOGIN. mcp is area-bound-eligible and opens
	// no pool, so it adds neither a login nor a Job.
	standInAreaBound(t, "mcp")
	st.Profile = string(functionalarea.ProfileFull)
	need, err = instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	want := legacyInstanceLimit(t, functionalarea.ProfileFull) + 2*receiptPoolSize*rolloutSurge
	if serving := takeServing(&need); len(need.Areas) != 0 || need.Instance+serving != want {
		t.Errorf("a non-relational area-bound area changed the need: %+v", need)
	}
}

// 🔴 A NAME THE SERVER WOULD SHORTEN IS REFUSED, AND NO AREA LOGIN IS EVER AN INSTANCE'S.
func TestAreaRoleNameIsRefusedRatherThanTruncatedAndIsNoInstanceName(t *testing.T) {
	longest := strings.Repeat("a", maxInstanceNameLen)
	if err := validateAreaRoleName(longest, "automation"); err != nil {
		t.Errorf("the automation login of a %d-character instance does not fit: %v", maxInstanceNameLen, err)
	}
	if got := len(areaRoleName(longest, "automation")); got != 61 {
		t.Errorf("the automation login of a %d-character instance is %d bytes, want 61", maxInstanceNameLen, got)
	}
	if err := validateAreaRoleName(longest, "dashboard-management"); err == nil {
		t.Error("a login name longer than 63 bytes was accepted; PostgreSQL would truncate it")
	}
	for _, bad := range []string{"", "x_y", "x\x00"} {
		if err := validateAreaRoleName("acme", bad); err == nil {
			t.Errorf("area %q was accepted as a login name part", bad)
		}
	}
	if err := ValidateInstanceName(areaRoleName("acme", "automation")); err == nil {
		t.Error("an area login's name is a valid instance name, so another instance's login could collide with it")
	}
	if instanceOfLogin(areaRoleName("a-b", "x-y")) != "a-b" || instanceOfLogin("a-b") != "a-b" {
		t.Error("an area login is not counted as its instance's")
	}
	// One instance's area-login names are no other instance's.
	if slices.Contains(areaLoginNames("a"), areaRoleName("a-b", "device-management")) {
		t.Error("instance a's area-login names include an area login of instance a-b")
	}
	// Admission and destroy include every relational area, the affinity bootstrap owner, the tenant
	// deletion login, the fence owner and both fence logins.
	if got, want := len(areaLoginNames("acme")), len(relationalAreas)+5+len(stagedWriterKeys)+len(config.SchemaOwnerLoginAreas()); got != want {
		t.Errorf("instance acme has %d area-login names, want %d including the affinity owner, tenant deletion, fence, writer and serving roles", got, want)
	}
	if slices.Contains(areaLoginNames("pg"), "pg_monitor") || slices.Contains(areaLoginNames("dc"), rdbProvisionerUsername) {
		t.Error("a role that only shares an instance's prefix is named as one of its area logins")
	}
	// The Secret cannot collide with the instance login's.
	for a := range relationalAreas {
		if areaDatabaseSecretName("acme", string(a)) == instanceRdbSecretName("acme") {
			t.Errorf("area %s's database Secret is the instance login's", a)
		}
	}
}

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// 🔴 THE MIGRATION JOB'S NAME FITS A LABEL VALUE AT THE LONGEST INSTANCE NAME. The Job controller
// labels its pods with it, so a name over 63 characters is refused by the API server.
func TestAreaMigrateJobNameFitsAtTheLongestInstanceName(t *testing.T) {
	longest := strings.Repeat("a", maxInstanceNameLen)
	if got := areaMigrateJobName("acme", "automation"); got != "acme-automation-migrate" {
		t.Errorf("a name that fits was changed: %q", got)
	}
	seen := map[string]string{}
	for _, a := range func() []string {
		var out []string
		for a := range relationalAreas {
			out = append(out, string(a))
		}
		return out
	}() {
		name := areaMigrateJobName(longest, a)
		if len(name) > maxJobNameLen || !dnsLabel.MatchString(name) {
			t.Errorf("area %s's migration Job at a %d-character instance is %q (%d), not a valid label value",
				a, maxInstanceNameLen, name, len(name))
		}
		if prev, dup := seen[name]; dup {
			t.Errorf("areas %s and %s share the migration Job name %q", prev, a, name)
		}
		seen[name] = a
	}
	// Two names that agree for the kept prefix stay two Jobs.
	if areaMigrateJobName(longest, "automation-one") == areaMigrateJobName(longest, "automation-two") {
		t.Error("two areas whose names agree for the kept prefix share a migration Job")
	}
}

// 🔴 MINTED ONCE, NEVER REPLACED; A RE-MINT CHANGES THE GENERATION, A RE-RUN DOES NOT.
func TestAreaDatabaseSecretIsMintedOnceAndAReMintChangesItsGeneration(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	c := fake.NewClientset()
	want := []areaLimit{{Area: "automation", Limit: 40}}
	ns := InstanceNamespace(st.Instance)
	name := areaDatabaseSecretName(st.Instance, "automation")
	read := func() *corev1.Secret {
		t.Helper()
		s, err := c.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}

	first, err := ensureAreaDatabaseSecrets(ctx, c, st, want)
	if err != nil {
		t.Fatal(err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	s := read()
	if string(s.Data[secretKeyUsername]) != areaRoleName(st.Instance, "automation") ||
		len(first) != 1 || first[0].Password != string(s.Data[secretKeyPassword]) || first[0].Limit != 40 {
		t.Fatalf("the minted Secret %v does not match the login returned %v", s.Data, first)
	}
	gen := s.Annotations[areaDatabaseGenerationAnnotation]
	if gen == "" {
		t.Fatal("a mint did not stamp a generation, so the area's pods would not roll onto the new password")
	}

	again, err := ensureAreaDatabaseSecrets(ctx, c, st, want)
	if err != nil || again[0].Password != first[0].Password || read().Annotations[areaDatabaseGenerationAnnotation] != gen {
		t.Fatalf("a re-run replaced the Secret (err %v)", err)
	}

	if err := c.CoreV1().Secrets(ns).Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	reminted, err := ensureAreaDatabaseSecrets(ctx, c, st, want)
	if err != nil {
		t.Fatal(err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	if reminted[0].Password == first[0].Password || read().Annotations[areaDatabaseGenerationAnnotation] == gen {
		t.Fatal("a re-mint kept the old password or the old generation, so the area's pods would not roll")
	}
}

// 🔴 A SECRET THAT NAMES ANOTHER LOGIN, OR HOLDS NO USABLE PASSWORD, IS REFUSED, NOT MINTED OVER.
func TestAreaDatabaseSecretThatIsNotUsableIsRefused(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	want := []areaLimit{{Area: "automation", Limit: 40}}
	for _, tc := range []struct {
		name string
		data map[string][]byte
		says string
	}{
		{"another login", map[string][]byte{secretKeyUsername: []byte(st.Instance), secretKeyPassword: []byte("pw-pw-pw")}, "names the login"},
		{"no password", map[string][]byte{secretKeyUsername: []byte(areaRoleName(st.Instance, "automation"))}, "no usable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// An owned Secret (minted by dcctl for this instance) whose contents were then changed.
			c := fake.NewClientset()
			if _, err := ensureAreaDatabaseSecrets(ctx, c, st, want); err != nil {
				t.Fatal(err)
			}
			settleStringDataLikeAnAPIServer(t, c)
			s, err := c.CoreV1().Secrets(ns).Get(ctx, areaDatabaseSecretName(st.Instance, "automation"), metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			s.Data = tc.data
			if _, err := c.CoreV1().Secrets(ns).Update(ctx, s, metav1.UpdateOptions{}); err != nil {
				t.Fatal(err)
			}
			if _, err := ensureAreaDatabaseSecrets(ctx, c, st, want); err == nil || !strings.Contains(err.Error(), tc.says) {
				t.Fatalf("got %v, want a refusal saying %q", err, tc.says)
			}
		})
	}
	failing := newAreaDatabasePassword
	t.Cleanup(func() { newAreaDatabasePassword = failing })
	newAreaDatabasePassword = func() (string, error) { return "", errors.New("no randomness") }
	c := fake.NewClientset()
	if _, err := ensureAreaDatabaseSecrets(ctx, c, st, want); err == nil {
		t.Fatal("a failed mint was not reported")
	}
	if list, _ := c.CoreV1().Secrets(ns).List(ctx, metav1.ListOptions{}); len(list.Items) != 0 {
		t.Fatal("a failed mint wrote a Secret")
	}
}

// 🔴 AN AREA DATABASE SECRET THAT IS NOT THIS INSTANCE'S IS REFUSED BEFORE ITS PASSWORD IS USED: a
// Secret dcctl did not write, or one a previous generation of the instance wrote, would otherwise
// have its password set on the login.
func TestAreaDatabaseSecretThatIsNotThisInstancesIsRefused(t *testing.T) {
	ctx := context.Background()
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	name := areaDatabaseSecretName(st.Instance, "automation")
	want := []areaLimit{{Area: "automation", Limit: 40}}
	good := map[string][]byte{
		secretKeyUsername: []byte(areaRoleName(st.Instance, "automation")),
		secretKeyPassword: []byte("pw-pw-pw-pw-pw"),
	}

	t.Run("not written by dcctl", func(t *testing.T) {
		c := fake.NewClientset(&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}, Data: good})
		_, err := ensureAreaDatabaseSecrets(ctx, c, st, want)
		var foreign *ErrForeignSecret
		if !errors.As(err, &foreign) {
			t.Fatalf("a Secret dcctl did not write was accepted: %v", err)
		}
	})
	t.Run("a previous generation's", func(t *testing.T) {
		c := fake.NewClientset()
		if _, err := ensureAreaDatabaseSecrets(ctx, c, st, want); err != nil {
			t.Fatal(err)
		}
		settleStringDataLikeAnAPIServer(t, c)
		s, err := c.CoreV1().Secrets(ns).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		s.Data = good
		if _, err := c.CoreV1().Secrets(ns).Update(ctx, s, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
		stale := *st
		stale.InstanceUID = st.InstanceUID + "-recreated"
		_, err = ensureAreaDatabaseSecrets(ctx, c, &stale, want)
		var foreign *ErrForeignSecret
		if !errors.As(err, &foreign) {
			t.Fatalf("a Secret stamped with another generation's UID was accepted: %v", err)
		}
	})
}

// 🔴 A FAILED MIGRATION JOB IS REPORTED WITH ITS LOG, LIKE THE BROKER ADMINISTRATOR'S, and an
// error that names no hook Job is left exactly as it came.
func TestAFailedAreaMigrationJobIsReportedWithItsLog(t *testing.T) {
	standInAreaBound(t, standInArea)
	st := mintState(t)
	st.Profile = string(functionalarea.ProfileDefault)
	jobs := releaseHookJobs(st)
	migrate := areaMigrateJobName(st.Instance, standInArea)
	if len(jobs) != 3 || jobs[2].name != migrate {
		t.Fatalf("the release's hook Jobs are %v; the stand-in area's migration Job %q is missing", jobs, migrate)
	}

	ns := InstanceNamespace(st.Instance)
	cs := fake.NewClientset(&corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name: migrate + "-x", Namespace: ns, Labels: map[string]string{"job-name": migrate},
	}})
	helmSaid := errors.New("pre-upgrade hooks failed: job " + migrate + " failed: BackoffLimitExceeded")
	got := hookJobFailure(context.Background(), cs, st.Instance, helmSaid, jobs[2])
	if !errors.Is(got, helmSaid) || !strings.Contains(got.Error(), "migration Job") || !strings.Contains(got.Error(), "fake logs") {
		t.Fatalf("the failure does not carry Helm's sentence, the Job and its log: %v", got)
	}

	other := errors.New("timed out waiting for the condition")
	if got := hookJobsFailure(context.Background(), "", st.Instance, other, jobs); got != other {
		t.Fatalf("an unrelated failure was rewritten: %v", got)
	}
	if got := hookJobsFailure(context.Background(), "", st.Instance, nil, jobs); got != nil {
		t.Fatalf("no error became %v", got)
	}
}

// ---------------------------------------------------------------------------------------------
// Against a REAL PostgreSQL (DCCTL_TEST_POSTGRES_URL; see instancedb_test.go). Named
// TestInstanceDatabase* so hack/migration-diff.sh's -run filter selects them.
// ---------------------------------------------------------------------------------------------

// withProvisionerAndAreaLogins is withProvisioner that also removes the area logins named, which
// must go after their instance's database (they hold CONNECT on it) and before the provisioner
// (which administers them).
func withProvisionerAndAreaLogins(t *testing.T, logins map[string][]string) (*pgx.Conn, *url.URL) {
	t.Helper()
	ctx := context.Background()
	su, _ := superuserConn(t)
	drop := func() {
		for inst, areas := range logins {
			_, _ = su.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{inst}.Sanitize()+" WITH (FORCE)")
			for _, a := range areas {
				_, _ = su.Exec(ctx, "DROP ROLE IF EXISTS "+pgx.Identifier{areaRoleName(inst, a)}.Sanitize())
			}
			_, _ = su.Exec(ctx, "DROP ROLE IF EXISTS "+pgx.Identifier{inst}.Sanitize())
		}
		_, _ = su.Exec(ctx, "DROP ROLE IF EXISTS "+testProvisioner)
	}
	drop()
	t.Cleanup(drop) // registered first, so it runs after withProvisioner's own cleanup
	instances := make([]string, 0, len(logins))
	// The tests' areas are not in the catalog, so admission and destroy are told about them.
	prev := areaLoginAreas
	areas := prev()
	for inst, as := range logins {
		instances = append(instances, inst)
		areas = append(areas, as...)
	}
	t.Cleanup(func() { areaLoginAreas = prev })
	areaLoginAreas = func() []string { return areas }
	return withProvisioner(t, instances...)
}

func roleExists(t *testing.T, q instanceDBQuerier, role string) bool {
	t.Helper()
	var ok bool
	if err := q.QueryRow(context.Background(), `select exists(select 1 from pg_roles where rolname = $1)`, role).Scan(&ok); err != nil {
		t.Fatal(err)
	}
	return ok
}

// 🔴🔴 THE AREA LOGIN CONNECTS TO ITS INSTANCE'S DATABASE AND CAN BUILD NOTHING IN IT. The positive
// half (it connects, with the password given) is what makes the negative half mean anything.
func TestInstanceDatabaseAreaLoginConnectsAndCanBuildNothing(t *testing.T) {
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"ar-a": {"x-y"}, "ar-b": nil})
	q := pgxSession{p}
	area := areaLogin{Area: "x-y", Password: "area-pw", Limit: 10}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ar-a", "inst-pw", testAdmission, []areaLogin{area}); err != nil {
		t.Fatal(err)
	}
	if err := ensureInstanceDatabase(ctx, q, "ar-b", "b-pw", testAdmission); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName("ar-a", "x-y")
	if got := loginLimit(t, q, role); got != 10 {
		t.Errorf("the area login's limit is %d, want 10", got)
	}

	c, err := connectAs(t, base, role, "area-pw", "ar-a")
	if err != nil {
		t.Fatalf("the area login cannot connect to its instance's database with the password it was given: %v", err)
	}
	for _, stmt := range []string{
		`CREATE SCHEMA s`,
		`CREATE TEMP TABLE t (id int)`,
		`CREATE TABLE public.t (id int)`,
	} {
		if _, err := c.Exec(ctx, stmt); pgErrorCode(err) != "42501" {
			t.Errorf("as the area login, %q answered %v, want permission denied", stmt, err)
		}
	}
	c.Close(ctx)

	if c, err := connectAs(t, base, role, "area-pw", "ar-b"); err == nil {
		c.Close(ctx)
		t.Fatal("the area login of instance ar-a connected to instance ar-b's database")
	}

	// A second run is a no-op and keeps it connectable; a new password is re-asserted.
	area.Password = "area-pw-2"
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ar-a", "inst-pw", testAdmission, []areaLogin{area}); err != nil {
		t.Fatalf("a re-run: %v", err)
	}
	if serverChecksPasswords(t, base) {
		if c, err := connectAs(t, base, role, "area-pw", "ar-a"); err == nil {
			c.Close(ctx)
			t.Error("the area login still takes the password it was re-passworded from")
		}
	}
	if c, err := connectAs(t, base, role, "area-pw-2", "ar-a"); err != nil {
		t.Errorf("the area login does not take the password it was re-passworded to: %v", err)
	} else {
		c.Close(ctx)
	}
}

// 🔴 A LOGIN BY THE AREA'S NAME THAT IS NOT dcctl'S, OR THAT HOLDS MORE THAN AN AREA'S, IS REFUSED.
func TestInstanceDatabaseAreaLoginRefusesWhatIsNotDcctls(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"ar-c": {"x"}})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	area := areaLogin{Area: "x", Password: "area-pw", Limit: 10}
	role := pgx.Identifier{areaRoleName("ar-c", "x")}.Sanitize()

	// A stranger's role of the same name.
	if _, err := su.Exec(ctx, "CREATE ROLE "+role+" LOGIN CONNECTION LIMIT 5"); err != nil {
		t.Fatal(err)
	}
	err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ar-c", "pw", testAdmission, []areaLogin{area})
	if !errors.Is(err, errInstanceDatabaseNotOurs) {
		t.Fatalf("a role dcctl did not make was taken over: %v", err)
	}
	if _, err := su.Exec(ctx, "DROP ROLE "+role); err != nil {
		t.Fatal(err)
	}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ar-c", "pw", testAdmission, []areaLogin{area}); err != nil {
		t.Fatal(err)
	}

	for _, plant := range []struct{ name, grant, revoke string }{
		{"REPLICATION", "ALTER ROLE " + role + " REPLICATION", "ALTER ROLE " + role + " NOREPLICATION"},
		{"BYPASSRLS", "ALTER ROLE " + role + " BYPASSRLS", "ALTER ROLE " + role + " NOBYPASSRLS"},
		{"a membership", `GRANT "ar-c" TO ` + role, `REVOKE "ar-c" FROM ` + role},
		{"TEMPORARY", `GRANT TEMPORARY ON DATABASE "ar-c" TO ` + role, `REVOKE TEMPORARY ON DATABASE "ar-c" FROM ` + role},
	} {
		if _, err := su.Exec(ctx, plant.grant); err != nil {
			t.Fatalf("planting %s: %v", plant.name, err)
		}
		if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ar-c", "pw", testAdmission, []areaLogin{area}); !errors.Is(err, errInstanceDatabaseNotOurs) {
			t.Errorf("an area login holding %s was handed to services: %v", plant.name, err)
		}
		if _, err := su.Exec(ctx, plant.revoke); err != nil {
			t.Fatalf("removing %s: %v", plant.name, err)
		}
	}
}

// 🔴 A RE-ADMIT OF THE SAME INSTANCE COUNTS ITS AREA LOGINS ONCE, AND ANOTHER INSTANCE COUNTS THEM
// AS ONE INSTANCE'S.
func TestInstanceDatabaseAdmissionCountsInstanceAndAreaLoginsOnce(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"ad-a": {"x", "y"}, "ad-b": nil})
	q := pgxSession{p}
	// usable = 100 - 20 = 80 = 40 + 20 + 20: exactly full.
	admit := connectionAdmission{Limit: 40, Budget: 100}
	areas := []areaLogin{{Area: "x", Password: "pw-x", Limit: 20}, {Area: "y", Password: "pw-y", Limit: 20}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ad-a", "pw", admit, areas); err != nil {
		t.Fatal(err)
	}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ad-a", "pw", admit, areas); err != nil {
		t.Fatalf("re-admitting the same instance counted its own logins against it: %v", err)
	}
	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "ad-a", admit, limitsOf(areas)); err != nil {
		t.Fatalf("an upgrade asking for nothing new was refused: %v", err)
	}

	err := ensureInstanceDatabase(ctx, q, "ad-b", "pw", connectionAdmission{Limit: 1, Budget: 100})
	if !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("a store with no room left admitted another instance: %v", err)
	}
	if !strings.Contains(err.Error(), "80 already granted to 1 other instance(s)") {
		t.Errorf("the refusal counts logins, not instances: %v", err)
	}
	// An area login over the budget refuses the instance before anything is created.
	err = ensureInstanceDatabaseAndAreaLogins(ctx, q, "ad-b", "pw", connectionAdmission{Limit: 1, Budget: 200},
		[]areaLogin{{Area: "z", Password: "pw-z", Limit: 200}})
	if !errors.Is(err, errNoConnectionBudget) || roleExists(t, q, "ad-b") {
		t.Fatalf("an area login over the budget was not refused before the instance was created: %v", err)
	}
}

// 🔴 AN AREA LOGIN LEFT BEHIND BY A DISABLED AREA STILL HOLDS ITS LIMIT. Admission excludes only the
// logins it is admitting, so a retained one is counted as granted rather than forgotten.
func TestInstanceDatabaseAdmissionCountsRetainedAreaLogins(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"rt-a": {"x"}})
	q := pgxSession{p}
	// usable = 100 - 20 = 80: the instance login 40 and the area login 40 fill it.
	both := []areaLogin{{Area: "x", Password: "pw-x", Limit: 40}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "rt-a", "pw", connectionAdmission{Limit: 40, Budget: 100}, both); err != nil {
		t.Fatal(err)
	}
	// The area is no longer enabled: the instance login alone grows 40 -> 60, but the retained
	// area login still holds 40, so the instance would hold 100 of the 80 usable.
	grow := connectionAdmission{Limit: 60, Budget: 100}
	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "rt-a", grow, nil); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("growing past the budget was admitted because a retained area login was forgotten: %v", err)
	}
	// Re-listing the area counts it once, at its limit.
	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "rt-a", grow, []areaLimit{{Area: "x", Limit: 40}}); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("100 of 80 was admitted with the area listed: %v", err)
	}
	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "rt-a", connectionAdmission{Limit: 40, Budget: 100}, nil); err != nil {
		t.Fatalf("a request that fits beside the retained login was refused: %v", err)
	}
}

// 🔴 AN UPGRADE CREATES THE AREA LOGIN, ONCE; A RE-RUN CHANGES NOTHING; THE SHRINK LOWERS IT.
func TestInstanceDatabaseUpgradeCreatesAreaLoginIdempotently(t *testing.T) {
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"up-a": {"x"}})
	q := pgxSession{p}
	admit := connectionAdmission{Limit: 40, Budget: 200}
	if err := ensureInstanceDatabase(ctx, q, "up-a", "pw", admit); err != nil {
		t.Fatal(err)
	}
	role := areaRoleName("up-a", "x")
	want := []areaLogin{{Area: "x", Password: "pw-x", Limit: 30}}

	if _, err := checkInstanceAndAreaLoginsResize(ctx, q, "up-a", admit, limitsOf(want)); err != nil {
		t.Fatalf("the precheck refused an area login the store has room for: %v", err)
	}
	if roleExists(t, q, role) {
		t.Fatal("the precheck created the area login; it must change nothing")
	}
	for run := 1; run <= 2; run++ {
		have, err := growInstanceAndAreaLogins(ctx, q, "up-a", admit, want, noFence)
		if err != nil || have != 40 {
			t.Fatalf("grow run %d: have %d, err %v", run, have, err)
		}
		if got := loginLimit(t, q, role); got != 30 {
			t.Fatalf("grow run %d left the area login at %d, want 30", run, got)
		}
		if got := loginLimit(t, q, "up-a"); got != 40 {
			t.Fatalf("grow run %d moved the instance login to %d", run, got)
		}
	}
	if c, err := connectAs(t, base, role, "pw-x", "up-a"); err != nil {
		t.Fatalf("the area login an upgrade created cannot connect: %v", err)
	} else {
		c.Close(ctx)
	}

	// A release needing less: the grow keeps the larger limit through the rollout; the shrink lowers it.
	smaller := []areaLogin{{Area: "x", Password: "pw-x", Limit: 10}}
	if _, err := growInstanceAndAreaLogins(ctx, q, "up-a", admit, smaller, noFence); err != nil {
		t.Fatal(err)
	}
	if got := loginLimit(t, q, role); got != 30 {
		t.Fatalf("the grow lowered the area login to %d before the rollout", got)
	}
	if err := shrinkAreaLogins(ctx, q, "up-a", limitsOf(smaller)); err != nil {
		t.Fatal(err)
	}
	if got := loginLimit(t, q, role); got != 10 {
		t.Fatalf("the shrink left the area login at %d, want 10", got)
	}

	// A grow the store has no room for is refused, and creates nothing.
	tight := connectionAdmission{Limit: 40, Budget: 70}
	if _, err := growInstanceAndAreaLogins(ctx, q, "up-a", tight, []areaLogin{{Area: "x", Password: "pw-x", Limit: 30}}, noFence); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("a grow over the budget was not refused: %v", err)
	}
	if got := loginLimit(t, q, role); got != 10 {
		t.Fatalf("a refused grow moved the area login to %d", got)
	}
}

// 🔴 DESTROY DROPS EVERY AREA LOGIN, WITH THE DATABASE OR WITHOUT IT.
func TestInstanceDatabaseDestroyDropsAreaLogins(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"dr-a": {"x", "y"}, "dr-b": {"x"}, "dr-c": {"x"}})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	two := []areaLogin{{Area: "x", Password: "pw-x", Limit: 5}, {Area: "y", Password: "pw-y", Limit: 5}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "dr-a", "pw", testAdmission, two); err != nil {
		t.Fatal(err)
	}
	if err := dropInstanceDatabase(ctx, q, "dr-a"); err != nil {
		t.Fatalf("destroying an instance with area logins: %v", err)
	}
	for _, r := range []string{"dr-a", areaRoleName("dr-a", "x"), areaRoleName("dr-a", "y")} {
		if roleExists(t, q, r) {
			t.Errorf("the destroy left role %q", r)
		}
	}

	// Interrupted after the database went: the area login is still dropped.
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "dr-b", "pw", testAdmission, two[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, `DROP DATABASE "dr-b" WITH (FORCE)`); err != nil {
		t.Fatal(err)
	}
	if err := dropInstanceDatabase(ctx, q, "dr-b"); err != nil {
		t.Fatalf("finishing an interrupted destroy: %v", err)
	}
	if roleExists(t, q, areaRoleName("dr-b", "x")) {
		t.Error("finishing an interrupted destroy left the area login")
	}

	// A role by the prefix that dcctl did not make is refused, not dropped.
	if err := ensureInstanceDatabase(ctx, q, "dr-c", "pw", testAdmission); err != nil {
		t.Fatal(err)
	}
	if _, err := su.Exec(ctx, `CREATE ROLE "dr-c_x"`); err != nil {
		t.Fatal(err)
	}
	if err := dropInstanceDatabase(ctx, q, "dr-c"); !errors.Is(err, errInstanceDatabaseNotOurs) {
		t.Fatalf("a role dcctl did not make was dropped or ignored: %v", err)
	}
	if !roleExists(t, pgxSession{su}, "dr-c_x") {
		t.Fatal("a role dcctl did not make was dropped")
	}
}

// 🔴🔴 AN OPEN AREA-LOGIN SESSION DOES NOT BLOCK DESTROY. The drop runs as the instance's login,
// which may not end another role's session, so without the provisioner ending the area logins'
// sessions first a single diagnostic connection made every attempt fail with 42501 until the
// destroy gave up. The connections stay open across the call; the test asserts the database and
// every login are gone and the sessions were ended, not merely outlived.
func TestInstanceDatabaseDestroyEndsOpenAreaLoginSessions(t *testing.T) {
	ctx := context.Background()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"ds-a": {"x", "y"}})
	q := pgxSession{p}
	two := []areaLogin{{Area: "x", Password: "pw-x", Limit: 5}, {Area: "y", Password: "pw-y", Limit: 5}}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "ds-a", "pw", testAdmission, two); err != nil {
		t.Fatal(err)
	}
	var held []*pgx.Conn
	for _, a := range two {
		c, err := connectAs(t, base, areaRoleName("ds-a", a.Area), a.Password, "ds-a")
		if err != nil {
			t.Fatalf("connecting as the area login of %s: %v", a.Area, err)
		}
		held = append(held, c)
		defer c.Close(ctx)
	}
	// The instance's own login too: FORCE has always ended those, and still must.
	own, err := connectAs(t, base, "ds-a", "pw", "ds-a")
	if err != nil {
		t.Fatalf("connecting as the instance's login: %v", err)
	}
	defer own.Close(ctx)

	if err := dropInstanceDatabase(ctx, q, "ds-a"); err != nil {
		t.Fatalf("destroying an instance with open area-login sessions: %v", err)
	}
	var dbLeft bool
	if err := q.QueryRow(ctx, `select exists(select 1 from pg_database where datname = 'ds-a')`).Scan(&dbLeft); err != nil {
		t.Fatal(err)
	}
	if dbLeft {
		t.Error("the destroy left the database")
	}
	for _, r := range []string{"ds-a", areaRoleName("ds-a", "x"), areaRoleName("ds-a", "y")} {
		if roleExists(t, q, r) {
			t.Errorf("the destroy left role %q", r)
		}
	}
	for i, c := range held {
		if err := c.Ping(ctx); err == nil {
			t.Errorf("the session of area %s's login is still open after the destroy", two[i].Area)
		}
	}
}

// 🔴 A ROLE THAT ONLY SHARES AN INSTANCE'S "<instance>_" PREFIX IS NOT AN AREA LOGIN. "pg", "dc"
// and "streaming" are valid instance names, and PostgreSQL's pg_* roles, dcctl's dc_provisioner
// and the operator's streaming_replica start with them. Destroy must neither refuse over them nor
// drop them, and admission must still count a login the provisioner made that is not an area
// login. Negative control: the instance's real area login IS dropped beside them.
func TestInstanceDatabaseRoleSharingThePrefixIsNotAnAreaLogin(t *testing.T) {
	ctx := context.Background()
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"pg": nil, "dc": {"x"}, "streaming": nil, "pfx": nil})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	_, _ = su.Exec(ctx, `DROP ROLE IF EXISTS "streaming_replica-test", "pfx_other"`)
	t.Cleanup(func() { _, _ = su.Exec(ctx, `DROP ROLE IF EXISTS "streaming_replica-test", "pfx_other"`) })
	if _, err := su.Exec(ctx, `CREATE ROLE "streaming_replica-test" LOGIN`); err != nil {
		t.Fatal(err)
	}

	// PostgreSQL reserves pg_*, so instance pg can have no area login: refused by dcctl, in words.
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "pg", "pw", testAdmission,
		[]areaLogin{{Area: "x", Password: "pw-x", Limit: 5}}); err == nil || !strings.Contains(err.Error(), "reserves") {
		t.Fatalf("an area login named pg_* was not refused by dcctl: %v", err)
	}
	if err := ensureInstanceDatabaseAndAreaLogins(ctx, q, "dc", "pw", testAdmission,
		[]areaLogin{{Area: "x", Password: "pw-x", Limit: 5}}); err != nil {
		t.Fatal(err)
	}
	for _, inst := range []string{"pg", "streaming"} {
		if err := ensureInstanceDatabase(ctx, q, inst, "pw", testAdmission); err != nil {
			t.Fatal(err)
		}
	}
	for _, inst := range []string{"pg", "dc", "streaming"} {
		if err := dropInstanceDatabase(ctx, q, inst); err != nil {
			t.Errorf("destroying instance %q refused over a role that only shares its prefix: %v", inst, err)
		}
	}
	if roleExists(t, q, areaRoleName("dc", "x")) {
		t.Error("destroying instance dc left its area login")
	}
	for _, r := range []string{"pg_monitor", rdbProvisionerUsername, "streaming_replica-test"} {
		if !roleExists(t, pgxSession{su}, r) {
			t.Errorf("destroying an instance dropped %q, which is not its area login", r)
		}
	}

	// A login the provisioner made that only shares the prefix is still somebody's share of the
	// budget: usable = 100 - 20 = 80, and 50 of it is taken.
	if _, err := p.Exec(ctx, `CREATE ROLE "pfx_other" LOGIN CONNECTION LIMIT 50`); err != nil {
		t.Fatal(err)
	}
	if err := ensureInstanceDatabase(ctx, q, "pfx", "pw", connectionAdmission{Limit: 40, Budget: 100}); !errors.Is(err, errNoConnectionBudget) {
		t.Fatalf("a login that only shares the instance's prefix was not counted against its budget: %v", err)
	}
}

// 🔴 A RE-MINT FOLLOWED BY A FAILED RELEASE STILL RESTARTS THE AREA'S PODS. The login was given its
// new password before the release; a release that then fails never rolls the pods through their
// generation stamp, so they would keep a password the login no longer takes. dcctl patches the stamp
// onto the Deployment itself and says so. Controls: a matching generation, and a release that
// succeeded, touch nothing; a first install (no Deployment yet) is not an error.
func TestAFailedReleaseAfterAReMintRestartsTheAreasPods(t *testing.T) {
	ctx := context.Background()
	standInAreaBound(t, standInArea)
	st := mintState(t)
	st.Profile = string(functionalarea.ProfileDefault)
	need, err := instanceConnectionNeed(st)
	if err != nil {
		t.Fatal(err)
	}
	ns := InstanceNamespace(st.Instance)
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: standInArea, Namespace: ns}}
	dep.Spec.Template.Annotations = map[string]string{areaDatabaseGenerationAnnotation: "old-generation"}
	c := fake.NewClientset(dep)
	failed := errors.New("helm: pre-upgrade hooks failed")

	// Control: the Deployment already carries the current generation.
	if _, err := ensureAreaDatabaseSecrets(ctx, c, st, need.Areas); err != nil {
		t.Fatal(err)
	}
	settleStringDataLikeAnAPIServer(t, c)
	fresh := mintState(t)
	fresh.Profile = st.Profile
	if _, err := ensureAreaDatabaseSecrets(ctx, c, fresh, need.Areas); err != nil {
		t.Fatal(err)
	}
	if got := restartAreasOnNewLogins(ctx, c, fresh, map[string]string{standInArea: "old-generation"}, failed); got != failed {
		t.Fatalf("a matching generation changed the failure: %v", got)
	}

	// The re-mint: the Secret is gone, this run mints a new password.
	if err := c.CoreV1().Secrets(ns).Delete(ctx, areaDatabaseSecretName(st.Instance, standInArea), metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	remint := mintState(t)
	remint.Profile = st.Profile
	if _, err := ensureAreaDatabaseSecrets(ctx, c, remint, need.Areas); err != nil {
		t.Fatal(err)
	}
	mintPurgeSecret(t, c, remint)
	gens, err := areaDatabaseLoginGenerations(ctx, c, remint)
	if err != nil {
		t.Fatal(err)
	}
	if got := restartAreasOnNewLogins(ctx, c, remint, gens, nil); got != nil {
		t.Fatalf("a successful release was reported as %v", got)
	}
	if d, _ := c.AppsV1().Deployments(ns).Get(ctx, standInArea, metav1.GetOptions{}); d.Spec.Template.Annotations[areaDatabaseGenerationAnnotation] != "old-generation" {
		t.Fatal("control: a successful release had its Deployment patched by dcctl; the release rolls it")
	}

	got := restartAreasOnNewLogins(ctx, c, remint, gens, failed)
	if !errors.Is(got, failed) || !strings.Contains(got.Error(), "patched its Deployment's pod template") {
		t.Fatalf("the failure after a re-mint is reported as %v", got)
	}
	// It says what was done and nothing it did not check: the patch starts a rollout, which nothing
	// here waited for, and the login itself is re-passworded by provisioning, not by this path.
	for _, claim := range []string{"restarted its Deployment", "was given a new password"} {
		if strings.Contains(got.Error(), claim) {
			t.Errorf("the failure claims %q, which this path never verified: %v", claim, got)
		}
	}
	if !strings.Contains(got.Error(), "did not wait") || !strings.Contains(got.Error(), "rollout status deployment/"+standInArea) {
		t.Errorf("the failure does not say the rollout was left unwatched, or how to follow it: %v", got)
	}
	d, err := c.AppsV1().Deployments(ns).Get(ctx, standInArea, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if g := d.Spec.Template.Annotations[areaDatabaseGenerationAnnotation]; g != gens[standInArea] || g == "old-generation" {
		t.Fatalf("the Deployment's pod template carries generation %q, want the new %q", g, gens[standInArea])
	}

	// A first install: no Deployment to restart, and that is no error of its own.
	if err := c.AppsV1().Deployments(ns).Delete(ctx, standInArea, metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if got := restartAreasOnNewLogins(ctx, c, remint, gens, failed); got != failed {
		t.Fatalf("with no Deployment the failure became %v", got)
	}
}

func TestALockLostBetweenFailedReleaseRestartPatchesStopsTheNextPatch(t *testing.T) {
	ctx := t.Context()
	leases := fake.NewClientset()
	claim, err := AcquireClaim(ctx, leases, testClaimNS, "prod", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	releaseOnCleanup(t, claim)
	first, second := "automation", "device-management"
	st := &State{Claim: claim, mintedAreaLogins: map[string]bool{first: true, second: true}}
	st.Instance = "prod"
	ns := InstanceNamespace(st.Instance)
	c := fake.NewClientset(
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: first, Namespace: ns}},
		&appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: second, Namespace: ns}},
	)
	var patched []string
	c.PrependReactor("patch", "deployments", func(action clienttesting.Action) (bool, runtime.Object, error) {
		patched = append(patched, action.(clienttesting.PatchAction).GetName())
		if len(patched) == 1 {
			stealLease(t, leases, testClaimNS, "another-operator")
		}
		return false, nil, nil
	})

	failed := errors.New("helm: pre-upgrade hooks failed")
	err = restartAreasOnNewLogins(ctx, c, st, map[string]string{first: "new", second: "new"}, failed)
	if !errors.Is(err, failed) || !errors.Is(err, ErrClaimLost) || !slices.Equal(patched, []string{first}) {
		t.Fatalf("restart patches %v, err %v; want only %s patched and both Helm failure and Lease loss reported", patched, err, first)
	}
}

func TestWriterRetryAfterStagingFailure(t *testing.T) {
	testWriterRetry(t, false)
}

func TestWriterRetryAfterActivePasswordCrash(t *testing.T) {
	testWriterRetry(t, true)
}

func testWriterRetry(t *testing.T, crash bool) {
	ctx := t.Context()
	c := uidAssigningClientset()
	fresh := func() *State {
		st := automationChartState(t, "full")
		st.Instance = "guide"
		st.Install = &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}}
		return st
	}
	st := fresh()
	ns := InstanceNamespace(st.Instance)
	deployments := c.AppsV1().Deployments(ns)
	dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "automation", Namespace: ns}}
	dep.Spec.Template.Annotations = map[string]string{areaDatabaseGenerationAnnotation: "old"}
	_, err := deployments.Create(ctx, dep, metav1.CreateOptions{})
	require.NoError(t, err)
	generation := func() string {
		d, err := deployments.Get(ctx, dep.Name, metav1.GetOptions{})
		require.NoError(t, err)
		return d.Spec.Template.Annotations[areaDatabaseGenerationAnnotation]
	}

	q := newDropScript(t).main
	reads := q.reads
	q.reads = func(sql string) (scriptedRow, bool) {
		switch {
		case sql == grantedLimitsSQL:
			return scriptedRow{vals: []any{[]string{}, []int32{}}}, true
		case strings.Contains(sql, "'CONNECT'"):
			return scriptedRow{vals: []any{true}}, true
		case strings.Contains(sql, "$2::name, 'SET')"):
			return scriptedRow{vals: []any{true, false}}, true
		}
		return reads(sql)
	}
	open, read := upgradeLoginSession, areaDatabaseLogins
	t.Cleanup(func() { upgradeLoginSession, areaDatabaseLogins = open, read })
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(q) }
	areaDatabaseLogins = func(ctx context.Context, st *State, want []areaLimit) ([]areaLogin, error) {
		return ensureAreaDatabaseSecrets(ctx, c, st, want)
	}

	first, changed := true, false
	q.execErr = func(sql string) error {
		// A fails staging on the first run, B on the retry.
		failStaging := (first && !crash) || (!first && crash)
		if failStaging && strings.HasPrefix(sql, `ALTER ROLE "guide_cd-purge"`) {
			return errors.New("staging failed")
		}
		if strings.HasPrefix(sql, `ALTER ROLE "guide_automation"`) && strings.Contains(sql, "PASSWORD") {
			changed = true
		} else if first && crash && changed && strings.HasPrefix(sql, "SET ROLE") {
			panic("crash after ALTER ROLE")
		}
		return nil
	}
	// Stop the first process before Helm. Only the Secret and database survive.
	grow := func() { err = resizeUpgradeLogin(ctx, st, loginResizeGrow) }
	if crash {
		require.PanicsWithValue(t, "crash after ALTER ROLE", grow)
	} else {
		grow()
		require.ErrorContains(t, err, "cd-purge")
		require.ErrorIs(t, restartAreasOnNewLogins(ctx, c, st, nil, err), err)
	}
	require.Equal(t, crash, changed)
	require.Equal(t, "old", generation())
	mintPurgeSecret(t, c, st)
	gens, err := areaDatabaseLoginGenerations(ctx, c, st)
	require.NoError(t, err)
	pw := secretPassword(t, c, st, dep.Name)

	first, st = false, fresh()
	st.Claim, err = AcquireClaim(ctx, c, testClaimNS, st.Instance, testKubeContext)
	require.NoError(t, err)
	releaseOnCleanup(t, st.Claim)
	hook := errors.New("pre-upgrade hook failed")
	err = rolloutWithLoginResize(ctx, st, func() error {
		require.False(t, crash, "retry should have failed staging before Helm")
		require.True(t, changed)
		require.Equal(t, "old", generation(), "Helm should roll the pods on success")
		return applyRelease(ctx, c, st, nil, nil, instanceConfigSecretSet{}, map[string]interface{}{},
			func(context.Context, map[string]interface{}) error { return hook })
	})
	if crash {
		require.ErrorContains(t, err, "cd-purge")
		inst := upgrading(t)
		inst.Name = st.Instance
		err = finishUpgradePhase(ctx, declaring(t, inst), st.Instance, st, st.Claim, err)
		require.ErrorContains(t, err, "cd-purge")
	} else {
		require.ErrorIs(t, err, hook)
	}
	require.True(t, pw == secretPassword(t, c, st, dep.Name))
	require.Equal(t, gens[dep.Name], generation(), "old pods cannot reconnect after retry")
	require.ErrorContains(t, err, "rollout status deployment/automation")
}
