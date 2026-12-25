// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

func TestWriterCredentialsStayOutsidePods(t *testing.T) {
	ctx := t.Context()
	st := automationChartState(t, "default")
	c := fake.NewClientset()
	want := stagedWriterKeys
	before, err := json.Marshal(helmValues(st))
	require.NoError(t, err)
	need, err := upgradeLoginNeed(st)
	require.NoError(t, err)
	active, err := instanceConnectionNeed(st)
	require.NoError(t, err)
	require.Equal(t, active.total()+3+tenantPurgeConnections, need.total()) // v1.18 includes the two fence logins
	for _, key := range want {
		require.Contains(t, need.Areas, areaLimit{Area: key})
		for _, inst := range []string{"pg", strings.Repeat("a", maxInstanceNameLen)} {
			require.NoError(t, validateAreaRoleName(inst, key))
			role := areaRoleName(inst, key)
			require.Contains(t, areaLoginNames(inst), role)
			require.Equal(t, inst, instanceOfLogin(role))
		}
	}

	// Stop mid-mint with an admission error that echoes the submitted value.
	var echoed string
	c.PrependReactor("create", "secrets", func(a k8stesting.Action) (bool, runtime.Object, error) {
		s := a.(k8stesting.CreateAction).GetObject().(*corev1.Secret)
		if echoed == "" && s.Name == areaDatabaseSecretName(st.Instance, "cd-serve") {
			echoed = s.StringData[secretKeyPassword]
			return true, nil, errors.New(echoed)
		}
		return false, nil, nil
	})
	run := func() error {
		_, err := ensureAreaDatabaseSecrets(ctx, c, st, need.Areas)
		settleStringDataLikeAnAPIServer(t, c)
		return err
	}
	err = run()
	if echoed == "" || err == nil || strings.Contains(err.Error(), echoed) {
		t.Fatal("expected a sanitized Secret creation error")
	}
	first := secretPassword(t, c, st, "dm-serve")
	require.NoError(t, run())
	require.True(t, first == secretPassword(t, c, st, "dm-serve"))
	after, err := json.Marshal(helmValues(st))
	require.NoError(t, err)
	require.True(t, string(before) == string(after), "staged credentials changed Helm values")
	rel := renderReleaseOf(t, shippedChart(t), helmValues(st))
	rendered := string(after) + rel.Manifest
	for _, hook := range rel.Hooks {
		rendered += hook.Manifest
	}
	old := map[string]string{}
	seen := map[string]bool{st.Credentials.RDBInstancePassword: true}
	for _, key := range want {
		pw := secretPassword(t, c, st, key)
		if seen[pw] || st.mintedAreaLogins[key] || strings.Contains(rendered, areaDatabaseSecretName(st.Instance, key)) ||
			strings.Contains(rendered, pw) || strings.Contains(rendered, base64.StdEncoding.EncodeToString([]byte(pw))) {
			t.Fatalf("%s shared a password or reached rollout", key)
		}
		old[key], seen[pw] = pw, true
	}
	secrets := c.CoreV1().Secrets(InstanceNamespace(st.Instance))
	name := areaDatabaseSecretName(st.Instance, "cd-purge")
	require.NoError(t, secrets.Delete(ctx, name, metav1.DeleteOptions{}))
	require.NoError(t, run())
	rotated := secretPassword(t, c, st, "cd-purge")
	require.NoError(t, run())
	require.True(t, rotated == secretPassword(t, c, st, "cd-purge"))
	for _, key := range want {
		require.Equal(t, key == "cd-purge", old[key] != secretPassword(t, c, st, key), key)
	}
	s, err := secrets.Get(ctx, name, metav1.GetOptions{})
	require.NoError(t, err)
	s.Data[secretKeyPassword] = []byte(first)
	_, err = secrets.Update(ctx, s, metav1.UpdateOptions{})
	require.NoError(t, err)
	require.Error(t, run(), "reused serving password accepted for purge")
}

func TestWriterFailurePreservesActivePassword(t *testing.T) {
	q := newDropScript(t).main
	reads := q.reads
	q.reads = func(sql string) (scriptedRow, bool) {
		if strings.Contains(sql, "'CONNECT'") {
			return scriptedRow{vals: []any{true}}, true
		}
		return reads(sql)
	}
	q.execErr = func(sql string) error {
		if strings.HasPrefix(sql, `ALTER ROLE "guide_cd-purge"`) {
			return errors.New("writer staging interrupted")
		}
		return nil
	}
	areas := []areaLogin{{"automation", "replacement", 5}, {"dm-serve", "first", 0}, {"cd-purge", "last", 0}}
	_, err := growInstanceAndAreaLogins(t.Context(), q, "guide", connectionAdmission{Limit: 5, Budget: 600},
		areas, func(context.Context) error { return nil })
	require.ErrorContains(t, err, "cd-purge")
	for _, sql := range q.writes() {
		if strings.Contains(sql, "guide_automation") && strings.Contains(sql, "PASSWORD") {
			t.Fatal("changed automation password before writer staging failed")
		}
	}
}

func TestWriterPermissionErrorIsActionableAndSanitized(t *testing.T) {
	for _, key := range []string{"dm-migrate", "dm-serve", "cd-serve"} {
		for _, enabled := range []bool{false, true} {
			q := newDropScript(t).main
			reads := q.reads
			q.reads = func(sql string) (scriptedRow, bool) {
				if sql == instanceLoginSQL {
					return scriptedRow{vals: []any{false, false, false, false, false, int32(5), enabled, true}}, true
				}
				return reads(sql)
			}
			q.execErr = func(sql string) error {
				if !strings.Contains(sql, "PASSWORD") {
					return nil
				}
				return fmt.Errorf("private context: %w", &pgconn.PgError{Code: "42501", Message: sql})
			}
			err := ensureAreaLogin(t.Context(), q, "guide", areaLogin{Area: key, Password: "private-password", Limit: 5})
			require.Error(t, err)
			for _, private := range []string{"private", "ALTER ROLE", "PASSWORD", "SCRAM-SHA-256"} {
				if strings.Contains(err.Error(), private) {
					t.Fatalf("%s (enabled %t): the error disclosed driver context or credentials", key, enabled)
				}
			}
			for _, hint := range []string{"42501", key, rdbProvisionerUsername, "CREATEROLE", "retry"} {
				require.ErrorContains(t, err, hint)
			}
		}
	}
}

func TestWriterRolesStayDormant(t *testing.T) {
	for _, key := range stagedWriterKeys {
		db := &affinityGrantStore{}
		pw, err := mintPassword()
		require.NoError(t, err)
		login := areaLogin{Area: key, Password: pw}
		for _, op := range []string{"CREATE", "ALTER"} {
			db.exec = nil
			require.NoError(t, ensureAreaLogin(t.Context(), db, "acme", login))
			if len(db.exec) != 1 || !strings.HasPrefix(db.exec[0], op+` ROLE "acme_`+key+`" NOLOGIN NOINHERIT CONNECTION LIMIT 0 PASSWORD 'SCRAM-SHA-256$`) ||
				strings.Contains(db.exec[0], pw) {
				t.Fatalf("unexpected %s for %s", op, key)
			}
		}
		db.members = []string{"acme"}
		db.exec = nil
		require.ErrorIs(t, ensureAreaLogin(t.Context(), db, "acme", login), errInstanceDatabaseNotOurs)
		require.Zero(t, len(db.exec))
	}
}

// Lose a successful CREATE reply. PostgreSQL has already committed the role.
type interruptedWriterSession struct {
	instanceDBQuerier
	lost bool
}

func (s *interruptedWriterSession) Exec(ctx context.Context, sql string, args ...any) (pgconnCommandTag, error) {
	tag, err := s.instanceDBQuerier.Exec(ctx, sql, args...)
	if err == nil && !s.lost && strings.HasPrefix(sql, `CREATE ROLE "writer-test_dm-serve"`) {
		s.lost = true
		return nil, errors.New(sql)
	}
	return tag, err
}

func TestWriterCredentialLostReply(t *testing.T) {
	db := &affinityGrantStore{}
	session := &interruptedWriterSession{instanceDBQuerier: db}
	pw, err := mintPassword()
	require.NoError(t, err)
	login := areaLogin{Area: "dm-serve", Password: pw}
	err = ensureAreaLogin(t.Context(), session, "writer-test", login)
	if !session.lost || err == nil || strings.Contains(err.Error(), "SCRAM-SHA-256") || strings.Contains(err.Error(), pw) {
		t.Fatal("missing or unsanitized error after the role was created")
	}
	require.NoError(t, ensureAreaLogin(t.Context(), session, "writer-test", login))
	if strings.Count(strings.Join(db.exec, "\n"), "CREATE ROLE ") != 1 || !strings.Contains(strings.Join(db.exec[1:], "\n"), "ALTER ROLE ") {
		t.Fatal("retry did not repair the role in place")
	}
}

func TestInstanceDatabaseWriterCredentialUpgrade(t *testing.T) {
	ctx := t.Context()
	const inst = "writer-test"
	p, base := withProvisionerAndAreaLogins(t, map[string][]string{inst: append([]string{"fence-ops", "fence-reg", tenantPurgeLogin}, stagedWriterKeys...)})
	q := pgxSession{p}
	su, _ := superuserConn(t)
	st := mintState(t)
	st.Instance, st.Profile = inst, "default"
	c := fake.NewClientset()
	need, err := instanceConnectionNeed(st)
	require.NoError(t, err)
	need.Instance += takeServing(&need) // On v1.18 every service signs in as the instance.
	require.Empty(t, need.Areas)
	// Start with v1.18's owner and two fence logins, with room for the one login this release adds.
	budget := need.Instance + 3 + tenantPurgeConnections + rdbReservedConnections
	st.Install = &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: budget}}}
	fence, err := ensureAreaDatabaseSecrets(ctx, c, st, []areaLimit{{"fence-ops", 2}, {"fence-reg", 1}})
	require.NoError(t, err)
	settleStringDataLikeAnAPIServer(t, c)
	pw := st.Credentials.RDBInstancePassword
	require.NoError(t, ensureInstanceDatabaseAndAreaLogins(ctx, q, inst, pw, connectionAdmission{Limit: need.Instance, Budget: budget}, fence))
	owner := storedVerifier(t, su, inst)
	// A role without CREATEROLE is denied by the server, and the statement stays out of the error.
	plain, err := connectAs(t, base, inst, pw, inst)
	require.NoError(t, err)
	denied := ensureAreaLogin(ctx, pgxSession{plain}, inst, areaLogin{Area: "dm-serve", Password: pw})
	require.NoError(t, plain.Close(ctx))
	require.ErrorContains(t, denied, "42501")
	require.False(t, strings.Contains(denied.Error(), "SCRAM-SHA-256"))
	require.False(t, roleExists(t, q, areaRoleName(inst, "dm-serve")))
	session := &interruptedWriterSession{instanceDBQuerier: q}
	open, read := upgradeLoginSession, areaDatabaseLogins
	t.Cleanup(func() { upgradeLoginSession, areaDatabaseLogins = open, read })
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(session) }
	areaDatabaseLogins = func(ctx context.Context, st *State, want []areaLimit) ([]areaLogin, error) {
		return ensureAreaDatabaseSecrets(ctx, c, st, want)
	}
	run := func() error {
		if err := precheckUpgradeLogin(ctx, st); err != nil {
			return err
		}
		return rolloutWithLoginResize(ctx, st, func() error {
			for _, key := range stagedWriterKeys {
				role := areaRoleName(inst, key)
				if canLogin(t, q, role) || loginLimit(t, q, role) != 0 || !passwordIs(t, su, role, secretPassword(t, c, st, key)) {
					t.Fatalf("wrong state before rollout for %s", key)
				}
			}
			return nil
		})
	}
	out := captureStdout(t, func() { err = run() })
	if !session.lost || err == nil || strings.Contains(out+err.Error(), "SCRAM-SHA-256") {
		t.Fatal("expected a sanitized interruption after CREATE")
	}
	first := secretPassword(t, c, st, "dm-serve")
	require.NoError(t, run())
	require.NoError(t, run())
	require.True(t, first == secretPassword(t, c, st, "dm-serve"))
	require.NoError(t, c.CoreV1().Secrets(InstanceNamespace(inst)).Delete(ctx, areaDatabaseSecretName(inst, "dm-serve"), metav1.DeleteOptions{}))
	require.NoError(t, run())
	require.False(t, passwordIs(t, su, areaRoleName(inst, "dm-serve"), first))
	require.True(t, owner == storedVerifier(t, su, inst))
	mustConnect(t, base, inst, pw, inst, "legacy owner after rotation")
	require.NoError(t, dropInstanceDatabase(ctx, q, inst))
	for _, key := range stagedWriterKeys {
		require.False(t, roleExists(t, q, areaRoleName(inst, key)))
	}
}
