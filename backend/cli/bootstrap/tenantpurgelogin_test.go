// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// mintPurgeSecret writes the Secrets that every provisioning writes, for a test that mints others alone.
func mintPurgeSecret(t *testing.T, c kubernetes.Interface, st *State) {
	t.Helper()
	want := []areaLimit{{Area: tenantPurgeLogin, Limit: tenantPurgeConnections}}
	for _, area := range config.SchemaOwnerLoginAreas() {
		want = append(want, areaLimit{Area: config.SchemaOwnerLoginKey(area), Limit: 1})
	}
	_, err := ensureAreaDatabaseSecrets(t.Context(), c, st, want)
	require.NoError(t, err)
}

// The login inherits the instance login's rights, cannot act as it, and a second run, a disabled
// login and a hand-given SET all converge. A membership in any other role is refused, and destroy
// removes the login.
func TestInstanceDatabaseTenantPurgeLoginInheritsAndCannotSetRole(t *testing.T) {
	ctx := t.Context()
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{"tp-a": {tenantPurgeLogin, "x"}})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	login := areaLogin{Area: tenantPurgeLogin, Password: "purge-pw", Limit: tenantPurgeConnections}
	role := areaRoleName("tp-a", tenantPurgeLogin)
	ident := pgx.Identifier{role}.Sanitize()
	provision := func() error {
		return ensureInstanceDatabaseAndAreaLogins(ctx, q, "tp-a", "inst-pw", testAdmission, []areaLogin{login})
	}
	check := func(when string) {
		t.Helper()
		require.NoError(t, provision(), when)
		require.Equal(t, tenantPurgeConnections, loginLimit(t, q, role), when)
		c, err := connectAs(t, base, role, "purge-pw", "tp-a")
		require.NoError(t, err, when)
		defer c.Close(ctx)
		_, err = c.Exec(ctx, `DELETE FROM swept.rows`)
		require.NoError(t, err, "%s: the login cannot erase the instance's rows", when)
		_, err = c.Exec(ctx, `SET ROLE "tp-a"`)
		require.Equal(t, "42501", pgErrorCode(err), when)
	}
	require.NoError(t, provision())
	owner, err := connectAs(t, base, "tp-a", "inst-pw", "tp-a")
	require.NoError(t, err)
	_, err = owner.Exec(ctx, `CREATE SCHEMA swept; CREATE TABLE swept.rows (id int)`)
	require.NoError(t, err)
	owner.Close(ctx)

	check("a second run")
	_, err = su.Exec(ctx, "ALTER ROLE "+ident+" NOLOGIN")
	require.NoError(t, err)
	check("after it was disabled")
	_, err = p.Exec(ctx, `GRANT "tp-a" TO `+ident+` WITH SET TRUE, INHERIT FALSE`)
	require.NoError(t, err)
	check("after it was given SET")

	_, err = su.Exec(ctx, "GRANT pg_monitor TO "+ident)
	require.NoError(t, err)
	require.ErrorIs(t, provision(), errInstanceDatabaseNotOurs)
	_, err = su.Exec(ctx, "REVOKE pg_monitor FROM "+ident)
	require.NoError(t, err)
	// SET given by somebody else is a second grant, which dcctl cannot take back.
	_, err = su.Exec(ctx, `GRANT "tp-a" TO `+ident+` WITH SET TRUE`)
	require.NoError(t, err)
	require.ErrorIs(t, provision(), errInstanceDatabaseNotOurs)

	require.NoError(t, dropInstanceDatabase(ctx, q, "tp-a"))
	require.False(t, roleExists(t, q, role))
}

// Only user-management is handed the login, as a required reference, and a re-mint rolls its pods.
func TestTheChartHandsTheTenantPurgeLoginToUserManagementAlone(t *testing.T) {
	st := automationChartState(t, string(functionalarea.ProfileFull))
	vals := helmValues(st)
	withAreaDatabaseLoginGenerations(vals, map[string]string{tenantPurgeLogin: "gen-1"})
	rel := renderReleaseOf(t, shippedChart(t), vals)
	name, annotation := loginDeployment(tenantPurgeLogin)
	dep := renderedDeploymentOf(t, rel, name)
	got := map[string]string{}
	for _, e := range dep.Spec.Template.Spec.Containers[0].Env {
		if e.ValueFrom != nil && e.ValueFrom.SecretKeyRef != nil &&
			e.ValueFrom.SecretKeyRef.Name == areaDatabaseSecretName(st.Instance, tenantPurgeLogin) {
			require.Nil(t, e.ValueFrom.SecretKeyRef.Optional)
			got[e.Name] = e.ValueFrom.SecretKeyRef.Key
		}
	}
	require.Equal(t, map[string]string{"DC_RDB_PURGE_USER": secretKeyUsername, "DC_RDB_PURGE_PASSWORD": secretKeyPassword}, got)
	require.Equal(t, "gen-1", dep.Spec.Template.Annotations[annotation])
	require.Equal(t, 2, strings.Count(rel.Manifest, areaDatabaseSecretName(st.Instance, tenantPurgeLogin)),
		"another object names the tenant deletion login's Secret")
}

// After a failed release a new password rolls user-management, and not a Deployment of a release
// from before the login.
func TestAFailedReleaseRollsUserManagementOntoANewPurgePassword(t *testing.T) {
	name, annotation := loginDeployment(tenantPurgeLogin)
	st := mintState(t)
	ns := InstanceNamespace(st.Instance)
	failed := errors.New("release failed")
	for have, want := range map[string]string{"old": "new", "": ""} {
		dep := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns}}
		if have != "" {
			dep.Spec.Template.Annotations = map[string]string{annotation: have}
		}
		c := fake.NewClientset(dep)
		require.ErrorIs(t, restartAreasOnNewLogins(t.Context(), c, st, map[string]string{tenantPurgeLogin: "new"}, failed), failed)
		got, err := c.AppsV1().Deployments(ns).Get(t.Context(), name, metav1.GetOptions{})
		require.NoError(t, err)
		require.Equal(t, want, got.Spec.Template.Annotations[annotation])
	}
}

// A store without room for the login says how many connections are missing and what to set.
func TestInstanceDatabaseBudgetRefusalSaysWhatIsMissing(t *testing.T) {
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"tp-b": {tenantPurgeLogin}})
	login := areaLogin{Area: tenantPurgeLogin, Password: "purge-pw", Limit: tenantPurgeConnections}
	provision := func(budget int) error {
		return ensureInstanceDatabaseAndAreaLogins(t.Context(), pgxSession{p}, "tp-b", "inst-pw",
			connectionAdmission{Limit: 40, Budget: budget}, []areaLogin{login})
	}
	fits := 40 + tenantPurgeConnections + rdbReservedConnections
	err := provision(fits - 1)
	require.ErrorIs(t, err, errNoConnectionBudget)
	require.ErrorContains(t, err, "1 short")
	require.ErrorContains(t, err, fmt.Sprintf("--max-connections must be at least %d", fits))
	require.NoError(t, provision(fits))
}
