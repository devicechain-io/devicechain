// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

type adoptionFixture struct {
	*PostgresStore
	h      http.Handler
	actor  Actor
	record InventoryRecord
	list   *api.InstanceList
}

func newAdoptionFixture(t *testing.T) adoptionFixture {
	t.Helper()
	return seedAdoptionFixture(t, pgtest.OpenArea(t, "fleet").Gorm)
}

func seedAdoptionFixture(t *testing.T, db *gorm.DB) adoptionFixture {
	t.Helper()
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	require.NoError(t, db.Exec(`INSERT INTO provider_projects (id) VALUES ('project-a'), ('project-b')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid)
		VALUES ('cluster-1', 'project-a', 'enrollment-1')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a','issuer','actor','inc1.test','inventory:read'),
		       ('project-a','issuer','actor','inc1.test','adoption:plan'),
		       ('project-a','issuer','actor','inc1.test','adoption:accept'),
		       ('project-b','issuer','actor','inc1.test','adoption:accept')`).Error)
	s := NewPostgresStore(db)
	list := &api.InstanceList{Items: []api.Instance{{
		ObjectMeta: metav1.ObjectMeta{Name: "test", UID: "uid-1", Generation: 4},
		Spec:       api.InstanceSpec{Provider: "local", Profile: "default", ImageVersion: "v1.14.0"},
	}}}
	require.NoError(t, s.Observe(t.Context(), "project-a", "cluster-1", time.Now().Add(-time.Second), verifiedEnrollment("enrollment-1"), list))
	r, err := s.AdoptionTarget(t.Context(), "project-a", "cluster-1", "test")
	require.NoError(t, err)
	h, err := NewHandler(s, previewActor, BuildCatalog("v1.14.0"), time.Minute)
	require.NoError(t, err)
	actor, _ := previewActor(t.Context(), "test")
	return adoptionFixture{s, h, actor, r, list}
}

func (f adoptionFixture) plan(t *testing.T) string {
	t.Helper()
	body := previewRequest(t, f.h, http.MethodPost, "/instance-plans", planRequest{Action: "adopt", Binding: f.record.Binding}, http.StatusOK)
	var p adoptionPlan
	require.NoError(t, json.Unmarshal(body, &p))
	require.NotEmpty(t, p.Digest)
	return p.Digest
}

// chartLogin connects as a login that holds exactly the grants the chart's README gives the
// provider. It also returns that README.
func chartLogin(t *testing.T, env *pgtest.Env) (role string, db *gorm.DB, chart string) {
	t.Helper()
	role = env.Name + "_provider"
	const password = "fleetpg-chart-test"
	require.NoError(t, env.Gorm.Exec("CREATE ROLE "+role+" LOGIN PASSWORD '"+password+"'").Error)
	t.Cleanup(func() {
		require.NoError(t, env.Gorm.Exec("DROP OWNED BY "+role).Error)
		require.NoError(t, env.Gorm.Exec("DROP ROLE "+role).Error)
	})

	readme, err := os.ReadFile("../../../deploy/helm/devicechain-fleet/README.md")
	require.NoError(t, err)
	chart = strings.ReplaceAll(string(readme), "\r\n", "\n")
	_, block, found := strings.Cut(chart, "```sql\n")
	require.True(t, found, "chart README must supply the provider grants")
	grants, _, found := strings.Cut(block, "```")
	require.True(t, found, "chart README must close its provider grant block")
	grants = strings.TrimSuffix(strings.TrimSpace(grants), ";")
	for grant := range strings.SplitSeq(grants, ";") {
		require.NoError(t, env.Gorm.Exec(strings.ReplaceAll(grant, "TO fleet_provider", "TO "+role)).Error)
	}

	dsn, err := url.Parse(env.DSN)
	require.NoError(t, err)
	dsn.User = url.UserPassword(role, password)
	params := dsn.Query()
	params.Set("search_path", "fleet")
	dsn.RawQuery = params.Encode()
	db, err = gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	var loggedIn bool
	require.NoError(t, db.Raw("SELECT current_user = ? AND session_user = ? AND NOT rolsuper AND NOT rolbypassrls FROM pg_roles WHERE rolname = current_user",
		role, role).Scan(&loggedIn).Error)
	require.True(t, loggedIn, "adoption must run through the non-superuser chart login")
	return role, db, chart
}

func TestFleetPGChartRoleIssuesAndAcceptsAdoption(t *testing.T) {
	env := pgtest.OpenArea(t, "fleet")
	f := seedAdoptionFixture(t, env.Gorm)
	role, db, chart := chartLogin(t, env)

	const keyA = "9ce95c84fda34937d8b6fd56439b3fb9c10345d5143e9a460c726cb0f3c79185"
	const keyB = "f2b6cb1f539774a8c6cdfa417f19829ccd5575deead2527b5d9657d7f4983550"
	hashA, hashB := sha256.Sum256([]byte(keyA)), sha256.Sum256([]byte(keyB))
	// Even if the owner stores the empty string's hash, an empty or reset
	// setting must never resolve to a project.
	emptyHash := sha256.Sum256(nil)
	require.NoError(t, env.Gorm.Exec("INSERT INTO provider_adoption_keys (project_id, key_hash) VALUES ('project-a', ?), ('project-b', ?), ('project-b', ?)",
		hashA[:], hashB[:], emptyHash[:]).Error)
	require.NoError(t, env.Gorm.Exec(`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid)
		VALUES ('cluster-b', 'project-b', 'enrollment-b')`).Error)
	require.NoError(t, env.Gorm.Exec(`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name, instance_uid)
		VALUES ('instance-b', 'project-b', 'cluster-b', 'enrollment-b', 'test', 'uid-b')`).Error)
	const foreignAdoption = `INSERT INTO provider_adoptions
		(plan_digest, project_id, cluster_id, enrollment_uid, instance_id, instance_name, instance_uid,
		 generation, actor_issuer, actor_subject, actor_incarnation, actor_sid, accepted_at)
		VALUES ('foreign-plan', 'project-b', 'cluster-b', 'enrollment-b', 'instance-b', 'test', 'uid-b',
		 4, 'issuer', 'actor', 'inc1.test', 'sid', now())`
	// No request setting exists on this connection. The migration must still let
	// an old pod use the current grants until the separate activation step.
	legacyRollback := errors.New("rollback legacy adoption probe")
	require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Exec(foreignAdoption).Error)
		require.NoError(t, tx.Exec(`INSERT INTO provider_adoption_plans
			(digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
			VALUES ('old-pod', 'project-b', 'cluster-b', 'instance-b', 'inc1.test', now())`).Error)
		consumed := tx.Exec("UPDATE provider_adoption_plans SET consumed_at = now() WHERE digest = 'old-pod'")
		require.NoError(t, consumed.Error)
		require.EqualValues(t, 1, consumed.RowsAffected)
		deleted := tx.Exec("DELETE FROM provider_adoption_plans WHERE digest = 'old-pod'")
		require.NoError(t, deleted.Error)
		require.EqualValues(t, 1, deleted.RowsAffected)
		return legacyRollback
	}), legacyRollback)
	require.NoError(t, env.Gorm.Exec(`INSERT INTO provider_adoption_plans
		(digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
		VALUES ('foreign-plan', 'project-b', 'cluster-b', 'instance-b', 'inc1.test', now()),
		       ('expired-local', 'project-a', 'cluster-1', ?, 'inc1.test', now())`, f.record.ID).Error)
	_, activation, found := strings.Cut(chart, "```sql\n   BEGIN;\n")
	require.True(t, found, "chart README must supply a separate policy activation block")
	activation, _, found = strings.Cut(activation, "   COMMIT;\n   ```")
	require.True(t, found, "chart README must commit both policy activations together")
	require.NoError(t, env.Gorm.Transaction(func(tx *gorm.DB) error {
		return tx.Exec(strings.TrimSpace(activation)).Error
	}))
	// Replaying the migration on an activated database must retain the keys and
	// both policies. The checks below exercise the resulting schema.
	replayed := false
	for _, migration := range schema.Migrations {
		if migration.ID == "20270405000000" {
			require.NoError(t, migration.Migrate(env.Gorm))
			replayed = true
		}
	}
	require.True(t, replayed, "the scope migration is registered")

	for _, tc := range []struct {
		name, value string
		reset       bool
	}{
		{name: "absent"},
		{name: "empty"},
		{name: "reset", value: keyB, reset: true},
		{name: "project-id", value: "project-b"},
		{name: "hash", value: hex.EncodeToString(hashB[:])},
		{name: "project-a", value: keyA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := db.Transaction(func(tx *gorm.DB) error {
				if tc.name != "absent" {
					require.NoError(t, tx.Exec("SELECT pg_catalog.set_config('devicechain.adoption_key', ?, true)", tc.value).Error)
				}
				if tc.reset {
					require.NoError(t, tx.Exec("RESET devicechain.adoption_key").Error)
				}
				var digests []string
				require.NoError(t, tx.Raw("SELECT digest FROM provider_adoption_plans WHERE digest = 'foreign-plan'").Scan(&digests).Error)
				require.Empty(t, digests, "the foreign plan must be invisible")
				for _, stmt := range []string{
					"DELETE FROM provider_adoption_plans WHERE digest = 'foreign-plan'",
					"UPDATE provider_adoption_plans SET consumed_at = now() WHERE digest = 'foreign-plan'",
				} {
					result := tx.Exec(stmt)
					require.NoError(t, result.Error, stmt)
					require.Zero(t, result.RowsAffected, stmt)
				}
				require.NoError(t, tx.SavePoint("denied_plan").Error)
				insert := tx.Exec(`INSERT INTO provider_adoption_plans
					(digest, project_id, cluster_id, instance_id, actor_incarnation, expires_at)
					VALUES ('denied-plan', 'project-b', 'cluster-b', 'instance-b', 'inc1.test', now())`)
				require.Equal(t, "42501", rdb.SQLState(insert.Error), "foreign plan insert must be refused by RLS")
				require.NoError(t, tx.RollbackTo("denied_plan").Error)
				return tx.Exec(foreignAdoption).Error
			})
			require.Equal(t, "42501", rdb.SQLState(err), "foreign adoption must be refused by RLS")
		})
	}

	t.Run("search-path-shadowing", func(t *testing.T) {
		// pg_temp can shadow the key table. PostgreSQL only searches ordinary
		// schemas for functions, so put a decoy set_config in a separate schema.
		require.NoError(t, env.Gorm.Exec("CREATE SCHEMA adoption_shadow AUTHORIZATION "+role).Error)
		probeRollback := errors.New("rollback search path probe")
		require.ErrorIs(t, db.Transaction(func(tx *gorm.DB) error {
			require.NoError(t, tx.Exec(`CREATE TEMP TABLE provider_adoption_keys (project_id text, key_hash bytea)`).Error)
			require.NoError(t, tx.Exec(`INSERT INTO pg_temp.provider_adoption_keys VALUES ('project-b', ?)`, hashA[:]).Error)
			require.NoError(t, tx.Exec(`CREATE FUNCTION adoption_shadow.set_config(text, text, boolean)
				RETURNS text LANGUAGE sql AS 'SELECT $2'`).Error)
			require.NoError(t, tx.Exec(`SET LOCAL search_path = pg_temp, adoption_shadow, pg_catalog, fleet`).Error)

			keys := map[string]string{"project-a": keyA}
			require.NoError(t, NewPostgresStore(db).WithAdoptionKeys(keys).bindAdoptionProject(tx, "project-a"))
			var digests []string
			require.NoError(t, tx.Raw("SELECT digest FROM fleet.provider_adoption_plans").Scan(&digests).Error)
			require.Equal(t, []string{"expired-local"}, digests, "the real key must expose only its own plan")
			return probeRollback
		}), probeRollback)
	})

	// Pin the same session across two transactions to detect a leaked key.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Transaction(func(tx *gorm.DB) error {
			store := NewPostgresStore(tx).WithAdoptionKeys(map[string]string{"project-b": keyB})
			require.NoError(t, store.bindAdoptionProject(tx, "project-b"))
			return tx.Exec(foreignAdoption).Error
		}))
		deleted := conn.Exec("DELETE FROM provider_adoption_plans WHERE digest = 'foreign-plan'")
		require.NoError(t, deleted.Error)
		require.Zero(t, deleted.RowsAffected)
		return nil
	}))

	// Record the order of the login's statements: a key is bound only once the
	// actor's grant for that project has been read and found.
	var (
		mu         sync.Mutex
		statements []string
	)
	record := func(tx *gorm.DB) {
		mu.Lock()
		defer mu.Unlock()
		statements = append(statements, tx.Statement.SQL.String())
	}
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("record-scope-order", record))
	require.NoError(t, db.Callback().Row().After("gorm:row").Register("record-scope-order", record))
	taken := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := statements
		statements = nil
		return out
	}
	bindsAfterGrant := func(t *testing.T, stmts []string) {
		t.Helper()
		grant, bound := -1, -1
		for i, s := range stmts {
			if grant < 0 && strings.Contains(s, "FROM provider_project_grants") {
				grant = i
			}
			if bound < 0 && strings.Contains(s, "devicechain.adoption_key") {
				bound = i
			}
		}
		require.GreaterOrEqual(t, grant, 0, "the grant is checked: %q", stmts)
		require.Greater(t, bound, grant, "the key is bound after the grant check: %q", stmts)
	}
	scoped := NewPostgresStore(db).WithAdoptionKeys(map[string]string{"project-a": keyA, "project-b": keyB})
	// The actor holds no planning grant on project-b, so its key is never bound.
	foreignTarget := f.record
	foreignTarget.Project = "project-b"
	checkRefusal := func(t *testing.T, run func() error) {
		t.Helper()
		taken()
		require.ErrorIs(t, run(), ErrNotFound)
		stmts := taken()
		require.Contains(t, strings.Join(stmts, "\n"), "FROM provider_project_grants", "the grant must be checked")
		for _, s := range stmts {
			require.NotContains(t, s, "devicechain.adoption_key", "a refused actor must not bind a project key")
		}
	}
	areas := BuildCatalog(f.record.Spec.ImageVersion)
	checkRefusal(t, func() error {
		_, err := scoped.RecordPlan(t.Context(), foreignTarget, f.actor, areas)
		return err
	})

	h, err := NewHandler(scoped, previewActor, areas, time.Minute)
	require.NoError(t, err)
	f.h = h
	digest := f.plan(t)
	bindsAfterGrant(t, taken())
	t.Run("refused-acceptance", func(t *testing.T) {
		refused := f.actor
		refused.Subject = "actor-without-grant"
		checkRefusal(t, func() error {
			return scoped.AcceptPlan(t.Context(), "project-a", refused, digest, areas, time.Minute)
		})
	})
	previewRequest(t, f.h, http.MethodPost, "/instance-adoptions", map[string]string{"digest": digest}, http.StatusNoContent)
	bindsAfterGrant(t, taken())
	t.Run("refused-management", func(t *testing.T) {
		checkRefusal(t, func() error {
			return scoped.AuthorizeManagement(t.Context(), "project-a", f.record.ID, digest, f.actor)
		})
	})
	var accepted bool
	require.NoError(t, env.Gorm.Raw(`SELECT p.consumed_at IS NOT NULL AND i.adopted AND a.actor_sid = ?
		FROM provider_adoption_plans p JOIN provider_adoptions a ON a.plan_digest = p.digest
		JOIN provider_instances i ON i.id = p.instance_id WHERE p.digest = ?`, f.actor.Sid, digest).Scan(&accepted).Error)
	require.True(t, accepted, "acceptance must persist the review, its sign-in and the observe-only marker")
	var ownerSeesBoth bool
	require.NoError(t, env.Gorm.Raw(`SELECT
		EXISTS (SELECT FROM provider_adoption_plans WHERE digest = 'foreign-plan' AND consumed_at IS NULL)
		AND NOT EXISTS (SELECT FROM provider_adoption_plans WHERE digest = 'expired-local')
		AND (SELECT count(*) = 2 FROM provider_adoptions)`).Scan(&ownerSeesBoth).Error)
	require.True(t, ownerSeesBoth, "the foreign receipt survived and planning swept only its own expired receipt")
	var forced int64
	require.NoError(t, env.Gorm.Raw(`SELECT count(*) FROM pg_class
		WHERE oid IN ('provider_adoptions'::regclass, 'provider_adoption_plans'::regclass)
		AND relforcerowsecurity`).Scan(&forced).Error)
	require.Zero(t, forced, "the table owner must bypass both policies")

	for _, statement := range []string{
		"UPDATE provider_project_grants SET permission = permission WHERE false",
		"UPDATE provider_clusters SET registered_enrollment_uid = registered_enrollment_uid WHERE false",
		"UPDATE provider_instances SET spec = spec WHERE false",
		"UPDATE provider_adoption_keys SET project_id = project_id WHERE false",
		// The provider records its own decision, and never the instance owner's.
		"INSERT INTO provider_management_approvals DEFAULT VALUES",
		"UPDATE provider_management_approvals SET revoked_at = revoked_at WHERE false",
		"DELETE FROM provider_management_authorizations WHERE false",
		"INSERT INTO provider_instance_operation_deliveries DEFAULT VALUES",
	} {
		require.Equal(t, "42501", rdb.SQLState(db.Exec(statement).Error), statement)
	}
}

func TestFleetPGAcceptOnceAcrossDiscovery(t *testing.T) {
	f := newAdoptionFixture(t)
	ctx := t.Context()
	first, second := f.plan(t), f.plan(t)
	require.NotEqual(t, first, second)
	start := make(chan struct{})
	results := make(chan error, 4)
	for _, digest := range []string{first, first, second, second} {
		go func() {
			<-start
			results <- f.AcceptPlan(ctx, "project-a", f.actor, digest, BuildCatalog("v1.14.0"), time.Minute)
		}()
	}
	close(start)
	require.NoError(t, f.Observe(ctx, "project-a", "cluster-1", time.Now(), verifiedEnrollment("enrollment-1"), f.list))
	success := 0
	for range cap(results) {
		if err := <-results; err == nil {
			success++
		} else {
			require.ErrorIs(t, err, ErrStaleBinding)
		}
	}
	require.Equal(t, 1, success)
	var digests []string
	require.NoError(t, f.db.Raw("SELECT plan_digest FROM provider_adoptions").Scan(&digests).Error)
	require.Len(t, digests, 1)
	require.Contains(t, []string{first, second}, digests[0])
	previewRequest(t, f.h, http.MethodPost, "/instance-adoptions", map[string]string{"digest": digests[0]}, http.StatusConflict)
	var matched bool
	require.NoError(t, f.db.Raw(`SELECT EXISTS (SELECT 1 FROM provider_adoptions WHERE project_id='project-a'
		AND cluster_id='cluster-1' AND enrollment_uid='enrollment-1' AND instance_id=? AND instance_name='test'
		AND instance_uid='uid-1' AND generation=4 AND actor_issuer='issuer' AND actor_subject='actor'
		AND actor_incarnation='inc1.test' AND actor_sid='sid-1' AND accepted_at <= clock_timestamp())`, f.record.ID).Scan(&matched).Error)
	require.True(t, matched)
	var instance Instance
	require.NoError(t, json.Unmarshal(previewRequest(t, f.h, http.MethodGet, "/instances/"+f.record.ID, nil, http.StatusOK), &instance))
	require.Equal(t, "observeOnly", instance.Mode)
	_, err := (deliveryStore{NewPostgresStore(f.db)}).Get(ctx, "project-a", f.record.ID)
	require.ErrorIs(t, err, ErrStaleBinding)
}

func TestFleetPGRejectChangedAdoption(t *testing.T) {
	for _, name := range []string{"expired", "instance UID", "enrollment", "generation", "inventory incarnation", "project", "revoked", "actor incarnation"} {
		t.Run(name, func(t *testing.T) {
			f := newAdoptionFixture(t)
			ctx := t.Context()
			digest := f.plan(t)
			project := "project-a"
			want := ErrStaleBinding
			switch name {
			case "expired":
				// Even the hash is correct for this past expiry.
				p, err := buildPlan(f.record, f.actor, time.Now().Add(-time.Second).Truncate(time.Microsecond), BuildCatalog("v1.14.0"))
				require.NoError(t, err)
				digest = p.Digest
				require.NoError(t, storeReceipt(f.db, f.record, f.actor, p))
			case "instance UID", "enrollment", "generation":
				e := verifiedEnrollment("enrollment-1")
				switch name {
				case "instance UID":
					f.list.Items[0].UID = "replacement"
				case "enrollment":
					e.UID = "replacement"
				case "generation":
					f.list.Items[0].Generation++
				}
				require.NoError(t, f.Observe(ctx, project, "cluster-1", time.Now(), e, f.list))
			case "inventory incarnation":
				require.NoError(t, f.db.Exec("UPDATE provider_instances SET id='new' WHERE id=?", f.record.ID).Error)
				want = ErrNotFound
			case "project":
				project = "project-b"
				want = ErrNotFound
			case "revoked":
				allowed, err := f.Authorized(ctx, project, f.actor, PermissionAccept)
				require.NoError(t, err)
				require.True(t, allowed)
				require.NoError(t, f.db.Exec("DELETE FROM provider_project_grants WHERE project_id=? AND permission='adoption:accept'", project).Error)
				want = ErrNotFound
			case "actor incarnation":
				f.actor.Incarnation = "new"
				require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','new','adoption:accept')").Error)
				want = ErrNotFound
			}
			err := f.AcceptPlan(ctx, project, f.actor, digest, BuildCatalog("v1.14.0"), time.Minute)
			require.ErrorIs(t, err, want)
			var changed bool
			require.NoError(t, f.db.Raw(`SELECT EXISTS (SELECT 1 FROM provider_adoptions)
				OR EXISTS (SELECT 1 FROM provider_instances WHERE adopted)
				OR EXISTS (SELECT 1 FROM provider_management_authorizations)`).Scan(&changed).Error)
			require.False(t, changed)
		})
	}
}

// Only tests stand in for the instance-side issuer. Both fixtures adopt uid-1
// under enrollment-1.
func seedManagementApproval(t *testing.T, db *gorm.DB, id, digest string) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO provider_management_approvals
		(id, project_id, plan_digest, instance_uid, enrollment_uid) VALUES (?, 'project-a', ?, 'uid-1', 'enrollment-1')`, id, digest).Error)
}

func TestFleetPGManagementIsSeparate(t *testing.T) {
	f := newAdoptionFixture(t)
	ctx := t.Context()
	digest := f.plan(t)
	path := "/instance-adoptions"
	body := map[string]string{"digest": digest}
	previewRequest(t, f.h, http.MethodPost, path, body, http.StatusNoContent)
	authorize := func(d string) error { return f.AuthorizeManagement(ctx, "project-a", f.record.ID, d, f.actor) }
	require.ErrorIs(t, authorize(digest), ErrNotFound)
	require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','inc1.test','management:authorize')").Error)
	require.ErrorIs(t, authorize("other"), ErrStaleBinding)
	require.ErrorIs(t, authorize(digest), ErrStaleBinding, "the provider cannot approve for the instance")
	for _, values := range [][]any{
		{"wrong-plan", "other", "uid-1", "enrollment-1", nil},
		{"wrong-instance", digest, "other", "enrollment-1", nil},
		{"wrong-enrollment", digest, "uid-1", "other", nil},
		{"revoked", digest, "uid-1", "enrollment-1", time.Now()},
	} {
		tx := f.db.Begin()
		require.NoError(t, tx.Exec(`INSERT INTO provider_management_approvals
			(id, project_id, plan_digest, instance_uid, enrollment_uid, revoked_at) VALUES (?, 'project-a', ?, ?, ?, ?)`, values...).Error)
		require.ErrorIs(t, NewPostgresStore(tx).AuthorizeManagement(ctx, "project-a", f.record.ID, digest, f.actor), ErrStaleBinding, values[0])
		require.NoError(t, tx.Rollback().Error)
	}
	seedManagementApproval(t, f.db, "first", digest)
	require.NoError(t, authorize(digest))
	store := deliveryStore{f.PostgresStore}
	target, err := store.Get(ctx, "project-a", f.record.ID)
	require.NoError(t, err)
	require.True(t, target.managed())
	for _, m := range schema.Migrations {
		if m.ID == "20270403000000" || m.ID == "20270601000101" {
			require.NoError(t, m.Migrate(f.db))
		}
	}
	require.NoError(t, f.db.Exec("DELETE FROM provider_management_authorizations").Error)
	require.ErrorIs(t, authorize(digest), ErrStaleBinding, "deleting the authorization cannot unspend its approval")
	require.Error(t, f.db.Exec("UPDATE provider_management_approvals SET consumed_at = NULL").Error)
	require.Error(t, f.db.Exec("DELETE FROM provider_management_approvals").Error)
	require.Error(t, f.db.Exec("TRUNCATE provider_management_approvals CASCADE").Error)
	require.NoError(t, f.db.Exec("UPDATE provider_management_approvals SET revoked_at = clock_timestamp()").Error)
	require.Error(t, f.db.Exec("UPDATE provider_management_approvals SET revoked_at = NULL").Error)
	seedManagementApproval(t, f.db, "second", digest)
	require.NoError(t, authorize(digest))
	require.NoError(t, f.db.Exec("DELETE FROM provider_adoptions").Error)
	require.NoError(t, f.db.Exec("UPDATE provider_instances SET adopted = false").Error)
	_, err = store.Get(ctx, "project-a", f.record.ID)
	require.ErrorIs(t, err, ErrStaleBinding)
	var n int64
	require.NoError(t, f.db.Raw("SELECT count(*) FROM provider_management_authorizations").Scan(&n).Error)
	require.Zero(t, n)

	// Removing the adoption does not revive the plan it came from, though the plan has not
	// expired. Adopting again takes a new one.
	previewRequest(t, f.h, http.MethodPost, path, body, http.StatusConflict)
	previewRequest(t, f.h, http.MethodPost, path, map[string]string{"digest": f.plan(t)}, http.StatusNoContent)
}

// Management needs the exact adopted instance, on a connected cluster under its own enrollment,
// and is authorized once.
func TestFleetPGAuthorizationNeedsTheAdoptedInstance(t *testing.T) {
	f := newAdoptionFixture(t)
	digest := f.plan(t)
	require.NoError(t, f.AcceptPlan(t.Context(), "project-a", f.actor, digest, BuildCatalog("v1.14.0"), time.Minute))
	require.NoError(t, f.db.Exec(`INSERT INTO provider_project_grants VALUES
		('project-a','issuer','actor','inc1.test','management:authorize'),
		('project-b','issuer','actor','inc1.test','management:authorize')`).Error)
	seedManagementApproval(t, f.db, "approval", digest)
	for _, change := range []string{
		"UPDATE provider_instances SET deleting = true",
		"UPDATE provider_instances SET adopted = false",
		"UPDATE provider_instances SET instance_uid = 'other'",
		"UPDATE provider_instances SET instance_name = 'other'",
		"UPDATE provider_instances SET enrollment_uid = 'other'",
		"UPDATE provider_clusters SET connected = false",
		"UPDATE provider_clusters SET enrollment_verified = false",
		"UPDATE provider_clusters SET registered_enrollment_uid = 'other'",
		"UPDATE provider_clusters SET current_enrollment_uid = 'other'",
	} {
		tx := f.db.Begin()
		require.NoError(t, tx.Error)
		require.NoError(t, tx.Exec(change).Error, change)
		require.ErrorIs(t, NewPostgresStore(tx).AuthorizeManagement(t.Context(), "project-a", f.record.ID, digest, f.actor), ErrStaleBinding, change)
		require.NoError(t, tx.Rollback().Error)
	}
	authorize := func(project, instance string) error {
		return f.AuthorizeManagement(t.Context(), project, instance, digest, f.actor)
	}
	require.ErrorIs(t, authorize("project-b", f.record.ID), ErrStaleBinding)
	require.ErrorIs(t, authorize("project-a", "other"), ErrStaleBinding)
	require.NoError(t, authorize("project-a", f.record.ID))
	require.ErrorIs(t, authorize("project-a", f.record.ID), ErrStaleBinding, "authorized already")
}

// refusedByLock runs stmt on a connection of its own, which gives up waiting at once.
func (f adoptionFixture) refusedByLock(t *testing.T, stmt string) bool {
	t.Helper()
	tx := f.db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Exec("SET LOCAL lock_timeout = '200ms'").Error)
	err := tx.Exec(stmt).Error
	if !rdb.IsLockNotAvailable(err) {
		require.NoError(t, err)
	}
	return err != nil
}

// Each write holds what it decided on until it commits: the grant that allows it, and for an
// adoption or an authorization the cluster whose enrollment it compared. A revocation or an
// observation either comes first and is seen, or waits.
func TestFleetPGDecisionsHoldTheirGrantAndCluster(t *testing.T) {
	f := newAdoptionFixture(t)
	areas, digest := BuildCatalog("v1.14.0"), f.plan(t)
	seedManagementApproval(t, f.db, "approval", digest)
	require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','inc1.test','management:authorize')").Error)
	const cluster = "UPDATE provider_clusters SET current_enrollment_uid = current_enrollment_uid"
	for _, tc := range []struct {
		permission string
		run        func(*PostgresStore) error
		cluster    bool
	}{
		{PermissionPlan, func(s *PostgresStore) error {
			_, err := s.RecordPlan(t.Context(), f.record, f.actor, areas)
			return err
		}, false},
		{PermissionAccept, func(s *PostgresStore) error {
			return s.AcceptPlan(t.Context(), "project-a", f.actor, digest, areas, time.Minute)
		}, true},
		{"management:authorize", func(s *PostgresStore) error {
			return s.AuthorizeManagement(t.Context(), "project-a", f.record.ID, digest, f.actor)
		}, true},
	} {
		t.Run(tc.permission, func(t *testing.T) {
			revoke := "DELETE FROM provider_project_grants WHERE project_id = 'project-a' AND permission = '" + tc.permission + "'"
			require.False(t, f.refusedByLock(t, revoke), "nothing holds the grant yet")
			tx := f.db.Begin()
			require.NoError(t, tx.Error)
			require.NoError(t, tc.run(NewPostgresStore(tx)))
			require.True(t, f.refusedByLock(t, revoke))
			require.Equal(t, tc.cluster, f.refusedByLock(t, cluster))
			if tc.permission == "management:authorize" {
				require.True(t, f.refusedByLock(t, "UPDATE provider_management_approvals SET revoked_at = clock_timestamp()"))
			}
			require.NoError(t, tx.Commit().Error)

			// Revoked first, the same write is refused and leaves nothing.
			tx = f.db.Begin()
			require.NoError(t, tx.Error)
			require.NoError(t, tx.Exec(revoke).Error)
			require.ErrorIs(t, tc.run(NewPostgresStore(tx)), ErrNotFound)
			require.NoError(t, tx.Rollback().Error)
		})
	}
}

// An observation locks the cluster and then its instances. While one holds the cluster, an
// authorization must be waiting for it with no instance locked, or the two would deadlock.
func TestFleetPGAuthorizationLocksTheClusterFirst(t *testing.T) {
	f := newAdoptionFixture(t)
	digest := f.plan(t)
	seedManagementApproval(t, f.db, "approval", digest)
	require.NoError(t, f.AcceptPlan(t.Context(), "project-a", f.actor, digest, BuildCatalog("v1.14.0"), time.Minute))
	require.NoError(t, f.db.Exec("INSERT INTO provider_project_grants VALUES ('project-a','issuer','actor','inc1.test','management:authorize')").Error)
	observation := f.db.Begin()
	require.NoError(t, observation.Error)
	defer observation.Rollback()
	require.NoError(t, observation.Exec("UPDATE provider_clusters SET connected = connected").Error)
	done := make(chan error, 1)
	go func() { done <- f.AuthorizeManagement(t.Context(), "project-a", f.record.ID, digest, f.actor) }()
	require.Eventually(t, func() bool {
		var waiting int64
		require.NoError(t, f.db.Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0`).Scan(&waiting).Error)
		return waiting == 1
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, observation.Exec("SELECT 1 FROM provider_instances FOR UPDATE NOWAIT").Error)
	require.NoError(t, observation.Commit().Error)
	require.NoError(t, <-done)
}

// The expiry comes from the database's clock, and the same plan issued twice in one microsecond
// is one receipt rather than an error.
func TestFleetPGIssuedPlansUseTheDatabaseClock(t *testing.T) {
	f := newAdoptionFixture(t)
	plan, err := f.RecordPlan(t.Context(), f.record, f.actor, BuildCatalog("v1.14.0"))
	require.NoError(t, err)
	require.NoError(t, storeReceipt(f.db, f.record, f.actor, plan))
	var receipts []time.Time
	require.NoError(t, f.db.Raw("SELECT expires_at FROM provider_adoption_plans WHERE digest = ?", plan.Digest).Scan(&receipts).Error)
	require.Len(t, receipts, 1)
	require.True(t, receipts[0].Equal(plan.ExpiresAt))

	// The pod's clock and the database's agree here, so give this transaction a database clock
	// of its own.
	tx := f.db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var area string
	require.NoError(t, tx.Raw("SELECT quote_ident(current_schema())").Scan(&area).Error)
	require.NoError(t, tx.Exec("CREATE FUNCTION "+area+".clock_timestamp() RETURNS timestamptz LANGUAGE sql AS $$ SELECT timestamptz '2040-01-01 00:00:00Z' $$").Error)
	require.NoError(t, tx.Exec("SET LOCAL search_path = "+area+", pg_catalog").Error)
	plan, err = NewPostgresStore(tx).RecordPlan(t.Context(), f.record, f.actor, BuildCatalog("v1.14.0"))
	require.NoError(t, err)
	require.Equal(t, time.Date(2040, 1, 1, 0, 15, 0, 0, time.UTC), plan.ExpiresAt)
}

// An answer about a plan must not tell a caller in one project anything about another:
// a plan issued elsewhere, a digest never issued and a project the caller has no grant in
// (or that does not exist) are the same bytes. A repeat is told apart only while the plan's
// receipt is kept, and only in its own project.
func TestFleetPGAcceptanceAnswersRevealNoOtherProject(t *testing.T) {
	f := newAdoptionFixture(t)
	digest, unissued := f.plan(t), strings.Repeat("0", 64)
	const missing = `{"code":"NotFound"}` + "\n"
	accept := func(project, digest string, status int, body string) {
		t.Helper()
		require.Equal(t, body, string(projectRequest(t, f.h, http.MethodPost, project, "/instance-adoptions",
			map[string]string{"digest": digest}, status)))
	}
	refusedElsewhere := func() {
		t.Helper()
		accept("project-b", digest, http.StatusNotFound, missing)
		accept("project-b", unissued, http.StatusNotFound, missing)
		accept("no-such-project", digest, http.StatusNotFound, missing)
	}
	refusedElsewhere()
	accept("project-a", unissued, http.StatusNotFound, missing)
	accept("project-a", digest, http.StatusNoContent, "")
	accept("project-a", digest, http.StatusConflict, `{"code":"StaleBinding"}`+"\n")
	refusedElsewhere()

	// Expiry alone keeps the receipt. The project's next plan removes it, and the repeat is then
	// the same as a digest never issued.
	require.NoError(t, f.db.Exec("UPDATE provider_adoption_plans SET expires_at = statement_timestamp() - interval '1 second'").Error)
	accept("project-a", digest, http.StatusConflict, `{"code":"StaleBinding"}`+"\n")
	_, err := f.RecordPlan(t.Context(), f.record, f.actor, BuildCatalog("v1.14.0"))
	require.NoError(t, err)
	accept("project-a", digest, http.StatusNotFound, missing)
}

// The migration runs without a transaction and replays from the top after a failure. Stop it
// after each statement in turn; the replay must reach the schema a clean run builds.
func TestFleetPGAdoptionMigrationReplaysAfterEveryStatement(t *testing.T) {
	checkMigrationReplay(t, "20270403000000", 7, "provider_adoption_plans", "provider_adoptions_instance_key",
		"fk_provider_adoptions_instance", "fk_provider_management_authorizations_adoption", "ix_provider_adoption_plans_expiry")
	checkMigrationReplay(t, "20270601000101", 6, "provider_management_approvals", "approval_id",
		"uix_provider_management_approvals_live", "tr_provider_management_approvals_guard",
		"tr_provider_management_approvals_no_truncate")
}

func checkMigrationReplay(t *testing.T, id string, statements int, table string, objects ...string) {
	t.Helper()
	migrateTo := func(t *testing.T, stopAfter int) (*gorm.DB, error) {
		t.Helper()
		db := pgtest.OpenArea(t, "fleet").Gorm
		for i, m := range schema.Migrations {
			if m.ID != id {
				continue
			}
			if i > 0 {
				require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).MigrateTo(schema.Migrations[i-1].ID))
			}
			require.False(t, db.Migrator().HasTable(table), "the fixture starts before the migration")
			ran := 0
			stopped := errors.New("stopped")
			// Every DDL statement goes through Exec; the migration's reads do not.
			require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("stop", func(tx *gorm.DB) {
				if ran++; ran == stopAfter {
					_ = tx.AddError(stopped)
				}
			}))
			err := m.Migrate(db)
			require.NoError(t, db.Callback().Raw().Remove("stop"))
			if stopAfter == 0 {
				require.NoError(t, err)
				require.Equal(t, statements, ran, "a new statement needs a stop of its own")
				return db, nil
			}
			require.ErrorIs(t, err, stopped)
			require.Equal(t, stopAfter, ran)
			return db, m.Migrate(db)
		}
		t.Fatalf("migration %s is not in the chain", id)
		return nil, nil
	}
	shape := func(t *testing.T, db *gorm.DB) []string {
		t.Helper()
		var lines []string
		require.NoError(t, db.Raw(`SELECT line FROM (
			SELECT format('column %s.%s %s %s %s', table_name, column_name, data_type, is_nullable, column_default) AS line
				FROM information_schema.columns WHERE table_schema = current_schema()
			UNION ALL SELECT format('constraint %s %s %s %s', conrelid::regclass, conname, convalidated, pg_get_constraintdef(oid))
				FROM pg_constraint WHERE connamespace = current_schema()::regnamespace
			UNION ALL SELECT 'index ' || replace(indexdef, quote_ident(schemaname) || '.', '') FROM pg_indexes WHERE schemaname = current_schema()
			UNION ALL SELECT 'trigger ' || pg_get_triggerdef(t.oid) FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
				WHERE c.relnamespace = current_schema()::regnamespace AND NOT t.tgisinternal
		) s ORDER BY line`).Scan(&lines).Error)
		return lines
	}
	clean, err := migrateTo(t, 0)
	require.NoError(t, err)
	want := shape(t, clean)
	for _, object := range append(objects, table) {
		require.Contains(t, strings.Join(want, "\n"), object, "the comparison sees every object")
	}
	for stop := 1; stop <= statements; stop++ {
		db, err := migrateTo(t, stop)
		require.NoError(t, err, "replay after statement %d", stop)
		require.Equal(t, want, shape(t, db), "replay after statement %d", stop)
	}
}
