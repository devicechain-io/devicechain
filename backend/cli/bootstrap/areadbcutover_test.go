// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-k8s/functionalarea"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
)

// TestMain replaces it for the tests that have no store.
var realSettleSchemaOwners = settleSchemaOwners

// A store whose schemas belong to the instance's login (an upgrade from v1.18, or a restored
// backup) and an empty one (a new install) end in the same state. Refused or interrupted, the
// cutover changes nothing. Afterwards every provisioning run keeps it.
func TestInstanceDatabaseSchemaOwnerCutover(t *testing.T) {
	ctx := t.Context()
	const inst = "so-a"
	for _, restored := range []bool{true, false} {
		name := map[bool]string{true: "schemas of the instance login", false: "no schemas"}[restored]
		t.Run(name, func(t *testing.T) {
			st, stealLock := heldState(t, automationChartState(t, string(functionalarea.ProfileFull)))
			_ = stealLock
			st.Instance = inst
			need, err := relationalProvisioningNeed(st)
			require.NoError(t, err)
			var keys []string
			for _, a := range need.Areas {
				keys = append(keys, a.Area)
			}
			p, base := withProvisionerAndAreaLogins(t, map[string][]string{inst: keys})
			useTestFenceProvisioner(t, p)
			q := pgxSession{p}
			admit := connectionAdmission{Limit: need.Instance, Budget: 2000}
			provision := func(password string) {
				t.Helper()
				logins := make([]areaLogin, 0, len(need.Areas))
				for _, a := range need.Areas {
					logins = append(logins, areaLogin{Area: a.Area, Password: password + a.Area, Limit: a.Limit})
				}
				require.NoError(t, ensureInstanceDatabaseAndAreaLogins(ctx, q, inst, "inst-pw", admit, logins))
			}
			provision("first-")
			open := func(role, password string) *pgx.Conn {
				t.Helper()
				c, err := connectAs(t, base, role, password, inst)
				require.NoError(t, err)
				t.Cleanup(func() { c.Close(context.Background()) })
				return c
			}
			old := open(inst, "inst-pw")
			exec := func(c *pgx.Conn, sql, code string) {
				t.Helper()
				_, err := c.Exec(ctx, sql)
				require.Equal(t, code, pgErrorCode(err), "%s: %v", sql, err)
			}
			if restored {
				for _, area := range config.SchemaOwnerLoginAreas() {
					s := rdb.QuoteIdentifier(area)
					exec(old, "CREATE SCHEMA "+s+"; CREATE TABLE "+s+".work (id bigserial PRIMARY KEY, n int); INSERT INTO "+s+".work(n) VALUES (1); "+
						"CREATE FUNCTION "+s+".answer() RETURNS int LANGUAGE sql AS 'SELECT 42'; "+
						"CREATE FUNCTION "+s+".keep() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RETURN NEW; END'; "+
						"CREATE TRIGGER keep BEFORE INSERT ON "+s+".work FOR EACH ROW EXECUTE FUNCTION "+s+".keep()", "")
				}
			}
			total := func() (n int) {
				t.Helper()
				require.NoError(t, p.QueryRow(ctx, `SELECT sum(rolconnlimit) FROM pg_roles WHERE rolname = $1 OR rolname = ANY($2)`,
					inst, areaLoginNames(inst)).Scan(&n))
				return n
			}
			serve := areaRoleName(inst, "dm-serve")
			asked := 0
			idle := func(context.Context) error { asked++; return nil }
			busy := errors.New("still running")
			require.ErrorIs(t, realSettleSchemaOwners(ctx, st, ClusterRdb{}, func(context.Context) error { return busy }), busy)
			_, err = connectAs(t, base, serve, "first-dm-serve", inst)
			require.Error(t, err, "a refused cutover enabled the login")

			// The run dies at the end of the transaction.
			running, cancel := context.WithCancel(ctx)
			live := st.Claim
			require.Error(t, realSettleSchemaOwners(running, st, ClusterRdb{}, func(context.Context) error { cancel(); return nil }))
			st.Claim = live
			_, err = connectAs(t, base, serve, "first-dm-serve", inst)
			require.Error(t, err, "an interrupted cutover enabled the login")
			if restored {
				exec(old, `INSERT INTO "device-management".work(n) VALUES (2)`, "")
			}

			require.NoError(t, realSettleSchemaOwners(ctx, st, ClusterRdb{}, idle))
			require.NoError(t, realSettleSchemaOwners(ctx, st, ClusterRdb{}, idle))
			require.Equal(t, 1, asked, "a finished cutover asked for a stop again")
			require.Equal(t, admitted(admit, need.Areas).Limit, total(), "the store's admitted total moved")

			for round, password := range []string{"first-", "second-"} {
				for _, area := range config.SchemaOwnerLoginAreas() {
					key, s := config.SchemaOwnerLoginKey(area), rdb.QuoteIdentifier(area)
					c := open(areaRoleName(inst, key), password+key)
					var current, owner string
					require.NoError(t, c.QueryRow(ctx, `SELECT current_user::text, pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, area).Scan(&current, &owner))
					require.Equal(t, areaRoleName(inst, ownerRoleKey(key)), current)
					require.Equal(t, current, owner)
					exec(c, "CREATE TABLE IF NOT EXISTS "+s+".added (id int); BEGIN; CREATE TEMP TABLE stage (id int) ON COMMIT DROP; COMMIT", "")
					exec(c, "CREATE SCHEMA other", "42501")
					exec(old, "SELECT * FROM "+s+".added", "42501")
					exec(old, "CREATE TABLE "+s+".mine (id int)", "42501")

					// PUBLIC may execute the routines, so only USAGE on the schema keeps the others out.
					call := "SELECT " + s + ".answer()"
					exec(c, "CREATE OR REPLACE FUNCTION "+s+".answer() RETURNS int LANGUAGE sql AS 'SELECT 42'", "")
					exec(c, call, "")
					exec(old, call, "42501")
					for _, other := range config.SchemaOwnerLoginAreas() {
						if k := config.SchemaOwnerLoginKey(other); other != area {
							exec(open(areaRoleName(inst, k), password+k), call, "42501")
						}
					}
					var reach []string
					require.NoError(t, old.QueryRow(ctx, `SELECT coalesce(array_agg(rolname::text), '{}') FROM pg_roles WHERE rolcanlogin
						AND (rolname = $1 OR rolname = ANY($2)) AND has_schema_privilege(oid, $3, 'USAGE')`,
						inst, areaLoginNames(inst), area).Scan(&reach))
					require.Empty(t, reach, "logins that reach schema %s", area)
					exec(c, "GRANT USAGE ON SCHEMA "+s+" TO "+rdb.QuoteIdentifier(inst), "")
					exec(old, call, "") // USAGE alone opens them, so the refusals above are its absence.
					exec(c, "REVOKE USAGE ON SCHEMA "+s+" FROM "+rdb.QuoteIdentifier(inst), "")
					if restored {
						exec(c, "INSERT INTO "+s+".work(n) VALUES (3); ALTER TABLE "+s+".work ADD COLUMN IF NOT EXISTS more int", "")
						exec(old, "SELECT * FROM "+s+".work", "42501")
					}
				}
				if round == 0 {
					provision("second-") // `dcctl upgrade` again, with replaced Secrets.
				}
			}
			_, err = connectAs(t, base, areaRoleName(inst, "dm-migrate"), "second-dm-migrate", inst)
			require.Error(t, err, "the owner role can sign in")

			// The next `dcctl upgrade` between two v2 releases, with the services running: its real
			// database steps ask for no stop, move no limit and leave the open sessions working.
			serving := open(serve, "second-dm-serve")
			limits := func() (l []int32) {
				t.Helper()
				require.NoError(t, p.QueryRow(ctx, `SELECT array_agg(rolconnlimit ORDER BY rolname) FROM pg_roles
					WHERE rolname = $1 OR rolname = ANY($2)`, inst, areaLoginNames(inst)).Scan(&l))
				return l
			}
			readLogins, session, settle := areaDatabaseLogins, upgradeLoginSession, settleRestoredSchemas
			defer func() { areaDatabaseLogins, upgradeLoginSession, settleRestoredSchemas = readLogins, session, settle }()
			areaDatabaseLogins = func(_ context.Context, _ *State, want []areaLimit) (logins []areaLogin, _ error) {
				for _, a := range want {
					logins = append(logins, areaLogin{Area: a.Area, Password: "second-" + a.Area, Limit: a.Limit})
				}
				return logins, nil
			}
			upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(q) }
			settled := false
			settleRestoredSchemas = func(ctx context.Context, st *State) error {
				settled = true
				return realSettleSchemaOwners(ctx, st, ClusterRdb{}, func(context.Context) error { return errors.New("asked for a stop") })
			}
			st.Install = &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 2000}}}
			before := limits()
			captureStdout(t, func() {
				err = rolloutWithLoginResize(ctx, st, func() error {
					if during := limits(); !slices.Equal(before, during) {
						return fmt.Errorf("limits moved from %v to %v", before, during)
					}
					_, err := serving.Exec(ctx, `INSERT INTO "device-management".added(id) VALUES (1)`)
					return err
				})
			})
			require.NoError(t, err)
			require.True(t, settled)
			require.Equal(t, before, limits())
			exec(serving, `INSERT INTO "device-management".added(id) VALUES (2)`, "")
			require.NoError(t, dropInstanceDatabase(ctx, q, inst))
			require.False(t, roleExists(t, q, serve))
		})
	}
}

// Between a bootstrap's two database steps the serving logins are still disabled. Their need counts
// against the store all the same, or a second bootstrap at that moment is granted it too.
func TestInstanceDatabaseBootstrapHoldsTheServingLoginsShare(t *testing.T) {
	ctx := t.Context()
	first, _ := heldState(t, automationChartState(t, string(functionalarea.ProfileFull)))
	second, _ := heldState(t, automationChartState(t, string(functionalarea.ProfileFull)))
	first.Instance, second.Instance = "sb-a", "sb-b"
	need, err := relationalProvisioningNeed(first)
	require.NoError(t, err)
	var keys []string
	for _, a := range need.Areas {
		keys = append(keys, a.Area)
	}
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{"sb-a": keys, "sb-b": keys})
	useTestFenceProvisioner(t, p)
	readLogins, session := areaDatabaseLogins, provisionLoginSession
	defer func() { areaDatabaseLogins, provisionLoginSession = readLogins, session }()
	areaDatabaseLogins = func(_ context.Context, _ *State, want []areaLimit) (logins []areaLogin, _ error) {
		for _, a := range want {
			logins = append(logins, areaLogin{Area: a.Area, Password: "pw-" + a.Area, Limit: a.Limit})
		}
		return logins, nil
	}
	provisionLoginSession = func(_ context.Context, _ *State, _ ClusterRdb, fn func(instanceDBQuerier) error) error {
		return fn(pgxSession{p})
	}
	full := ClusterRdb{MaxConnections: 2*need.total() + rdbReservedConnections}
	short := ClusterRdb{MaxConnections: full.MaxConnections - 1}
	require.NoError(t, provisionInstanceDatabase(ctx, first, short))
	require.ErrorIs(t, provisionInstanceDatabase(ctx, second, short), errNoConnectionBudget)
	require.False(t, roleExists(t, pgxSession{p}, "sb-b"))
	require.NoError(t, realSettleSchemaOwners(ctx, first, short, func(context.Context) error { return nil }))
	require.Equal(t, need.Instance, loginLimit(t, pgxSession{p}, "sb-a"))
	require.ErrorIs(t, provisionInstanceDatabase(ctx, second, short), errNoConnectionBudget)
	require.NoError(t, provisionInstanceDatabase(ctx, second, full))
}

// An ordinary upgrade moves nothing while a pod that uses the instance's login may run.
func TestOwnLoginPodsOnlyRefusesAnEarlierReleasesPods(t *testing.T) {
	const inst = "acme"
	spec := func(area string, own bool) corev1.PodSpec {
		c := corev1.Container{Name: area}
		if own {
			c.Env = []corev1.EnvVar{{Name: config.EnvRdbUser}}
		}
		return corev1.PodSpec{Containers: []corev1.Container{c}}
	}
	meta := func(area string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: area, Namespace: InstanceNamespace(inst), Labels: map[string]string{areaLabel: area}}
	}
	pod := func(area string, own bool) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: meta(area), Spec: spec(area, own)}
	}
	dep := func(area string, own bool) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: meta(area), Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: spec(area, own)}}}
	}
	prove := func(objects ...runtime.Object) error {
		return ownLoginPodsOnly(t.Context(), fake.NewClientset(objects...), "kind-a", inst)
	}
	require.NoError(t, prove())
	require.NoError(t, prove(pod("device-management", true), dep("command-delivery", true), pod("user-management", false)))
	require.ErrorContains(t, prove(pod("command-delivery", false)), "scale --replicas=0 deployment/command-delivery`")
	require.ErrorContains(t, prove(dep("device-management", false), pod("command-delivery", false)),
		"`kubectl --context kind-a -n dci-acme scale --replicas=0 deployment/command-delivery deployment/device-management`")
}
