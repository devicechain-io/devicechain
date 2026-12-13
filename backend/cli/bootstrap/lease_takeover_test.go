// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	dcv1beta1 "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"helm.sh/helm/v3/pkg/release"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	clienttesting "k8s.io/client-go/testing"
)

func TestDestroyRefusesContentionAndMissingClaim(t *testing.T) {
	r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "acme")}, nil, "acme")
	r.withInstallRecord(t, false)
	holder, err := AcquireClaim(t.Context(), r.typed, testClaimNS, "other", testKubeContext)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release(t.Context())
	stubRemoveInstanceDatabase(t, func(context.Context, *State, string, ClusterRdb) error {
		t.Fatal("started a database drop without the lock")
		return nil
	})
	_, err = r.destroy(t, false)
	var held *ClaimHeldError
	if !errors.As(err, &held) || len(r.releases(t)) != 1 || r.stateRemoved() {
		t.Fatalf("contended destroy returned %v, calls %v", err, r.calls)
	}
	if _, err := removeInstanceRelationalLogin(t.Context(), r.typed, &State{}, "acme"); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("nil claim returned %v", err)
	}
}

func TestDestroyFencesSessionTerminationFallbackAndRoleDrop(t *testing.T) {
	for _, at := range []string{"before termination", "after termination", "after drop"} {
		t.Run(at, func(t *testing.T) {
			st, steal := heldState(t, &State{})
			q := &scriptedDB{}
			terminated := false
			q.reads = func(sql string) (scriptedRow, bool) {
				switch {
				case sql == instanceDatabaseOwnerSQL:
					return scriptedRow{vals: []any{"prod"}}, true
				case strings.Contains(sql, "where admin and exists"):
					return scriptedRow{vals: []any{[]string{}}}, true
				case strings.Contains(sql, "pg_terminate_backend"):
					terminated = true
					if at == "after termination" {
						steal()
					}
					return scriptedRow{vals: []any{1}}, true
				case strings.Contains(sql, "bool_or"):
					return scriptedRow{vals: []any{true}}, true
				}
				return scriptedRow{}, false
			}
			q.execErr = func(sql string) error {
				if strings.Contains(sql, "WITH (FORCE)") {
					if at == "before termination" {
						steal()
					}
					return &pgconn.PgError{Code: "42501"}
				}
				if sql == `DROP DATABASE "prod"` && at == "after drop" {
					steal()
				}
				return nil
			}
			prev := provisionLoginSession
			t.Cleanup(func() { provisionLoginSession = prev })
			provisionLoginSession = func(_ context.Context, _ *State, _ ClusterRdb, fn func(instanceDBQuerier) error) error {
				return fn(q)
			}
			err := removeInstanceDatabase(t.Context(), st, "prod", ClusterRdb{})
			got := q.writes()
			if !errors.Is(err, ErrClaimLost) || terminated != (at != "before termination") ||
				slices.Contains(got, `DROP DATABASE "prod"`) != (at == "after drop") ||
				slices.Contains(got, `DROP ROLE "prod"`) || !slices.Contains(got, "RESET ROLE") {
				t.Fatalf("termination %t, statements %v, err %v", terminated, got, err)
			}
		})
	}
}

func TestDestroyPinsCredentialsBeforeDropAndConfirmsAfter(t *testing.T) {
	for _, lose := range []bool{false, true} {
		st, steal := heldState(t, &State{})
		secret := anInstanceLoginSecret()
		secret.UID, secret.ResourceVersion = "initial", "10"
		c := fake.NewSimpleClientset(kubeSystem(testClusterUID), secret)
		if err := writeInstalled(t.Context(), c, aCompleteInstall(), installClock); err != nil {
			t.Fatal(err)
		}
		stubRemoveInstanceDatabase(t, func(ctx context.Context, _ *State, _ string, _ ClusterRdb) error {
			if lose {
				steal()
			}
			next := secret.DeepCopy()
			next.UID, next.ResourceVersion = "new", "11"
			_, err := c.CoreV1().Secrets(next.Namespace).Update(ctx, next, metav1.UpdateOptions{})
			return err
		})
		deleted := false
		c.PrependReactor("delete", "secrets", func(a clienttesting.Action) (bool, runtime.Object, error) {
			deleted = true
			p := a.(clienttesting.DeleteAction).GetDeleteOptions().Preconditions
			if p == nil || p.UID == nil || *p.UID != "initial" || p.ResourceVersion == nil || *p.ResourceVersion != "10" {
				t.Fatalf("delete did not pin original Secret: %v", p)
			}
			return true, nil, apierrors.NewConflict(a.GetResource().GroupResource(), secret.Name, errors.New("changed"))
		})
		_, err := removeInstanceRelationalLogin(t.Context(), c, st, "acme")
		if deleted == lose || errors.Is(err, ErrClaimLost) != lose || apierrors.IsConflict(err) == lose {
			t.Fatalf("takeover %t, delete %t, err %v", lose, deleted, err)
		}
	}
}

func TestDestroyFencesNamespaceAndFinalizerWrites(t *testing.T) {
	st, steal := heldState(t, &State{})
	ns := namespaceNamed("prod")
	ns.UID, ns.ResourceVersion = "ns", "7"
	c := fake.NewSimpleClientset(ns)
	c.PrependReactor("get", "namespaces", func(clienttesting.Action) (bool, runtime.Object, error) {
		steal()
		return false, nil, nil
	})
	if _, err := removeInstanceNamespaces(t.Context(), c, "prod", st.Claim.confirmDestroy); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("namespace removal returned %v", err)
	}
	for _, a := range c.Actions() {
		if a.GetVerb() == "delete" {
			t.Fatal("namespace delete after takeover")
		}
	}
	for _, at := range []string{"get", "patch", "success"} {
		t.Run(at, func(t *testing.T) {
			st, steal := heldState(t, &State{})
			obj := declaredInstance(t, "prod", nil)
			obj.SetUID("original")
			dyn := declarationClient(obj)
			target := destroyTarget{dyn, readBack(t, dyn, "prod")}
			dyn.PrependReactor(at, "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				steal()
				return false, nil, nil
			})
			var result error
			endDestroy(t.Context(), st.Claim, target, "prod", true, &result)
			if errors.Is(result, ErrClaimLost) != (at != "success") ||
				(countVerb(dyn, "patch") != 0) != (at != "get") || (countVerb(dyn, "delete") != 0) != (at == "success") {
				t.Fatalf("result %v, actions %v", result, dyn.Actions())
			}
		})
	}
}

// A takeover between the finalizer patch and the delete leaves a live declaration with no
// finalizer, still reading Destroying. The retried destroy deletes it rather than reporting
// it released with nothing done.
func TestARetriedDestroyDeletesTheDeclarationItUnfinalized(t *testing.T) {
	st, steal := heldState(t, &State{})
	obj := declaredInstance(t, "prod", nil)
	obj.SetUID("original")
	dyn := declarationClient(obj)
	target := destroyTarget{dyn, readBack(t, dyn, "prod")}
	dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		steal()
		return false, nil, nil
	})
	var first error
	endDestroy(t.Context(), st.Claim, target, "prod", true, &first)
	if !errors.Is(first, ErrClaimLost) || countVerb(dyn, "delete") != 0 {
		t.Fatalf("interrupted run: result %v, actions %v", first, dyn.Actions())
	}
	left := readBack(t, dyn, "prod")
	if left == nil || len(left.Finalizers) != 0 {
		t.Fatalf("the interrupted run should leave the declaration unfinalized, got %+v", left)
	}

	retry, _ := heldState(t, &State{})
	var second error
	endDestroy(t.Context(), retry.Claim, destroyTarget{dyn, left}, "prod", true, &second)
	if second != nil || countVerb(dyn, "delete") != 1 {
		t.Fatalf("retry: result %v, actions %v", second, dyn.Actions())
	}
	if gone := readBack(t, dyn, "prod"); gone != nil {
		t.Fatalf("the declaration is still there after the retried destroy: %+v", gone)
	}
}

func TestTerminalStampRejectsDifferentOrDeletingInstance(t *testing.T) {
	for _, change := range []string{"already replaced", "replaced", "deleting"} {
		t.Run(change, func(t *testing.T) {
			obj := declaredInstance(t, "prod", nil)
			obj.SetUID("original")
			if change == "already replaced" {
				obj.SetUID("new")
			}
			dyn := declarationClient(obj)
			patches := 0
			dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				patches++
				next := obj.DeepCopy()
				next.SetResourceVersion("2")
				if change == "deleting" {
					ts := metav1.NewTime(time.Unix(100, 0))
					next.SetDeletionTimestamp(&ts)
				} else {
					next.SetUID("replacement")
				}
				if err := dyn.Tracker().Update(instanceGVR, next, ""); err != nil {
					t.Fatal(err)
				}
				return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("changed"))
			})
			err := finishUpgradePhase(t.Context(), dyn, "prod", &State{InstanceUID: "original"}, nil, nil)
			if err == nil || patches > 1 || (patches == 0) != (change == "already replaced") {
				t.Fatalf("sent %d patches, err %v", patches, err)
			}
		})
	}
}

func TestRefusedStampKeepsConcurrentClaimLoss(t *testing.T) {
	st, _ := heldState(t, &State{UnfinishedBootstrap: true})
	dyn := declarationClient(declaredInstance(t, "prod", nil))
	refused := errors.New("patch rejected")
	dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
		st.Claim.setLost(ErrClaimLost)
		return true, nil, refused
	})
	err := finishUpgradePhase(t.Context(), dyn, "prod", st, st.Claim, nil)
	if !errors.Is(err, refused) || !errors.Is(err, ErrClaimLost) {
		t.Fatalf("lost one of the concurrent failures: %v", err)
	}
}

func TestAlertRetryRevalidatesSourceAndTarget(t *testing.T) {
	for _, change := range []string{"Secret", "annotation", "UID"} {
		t.Run(change, func(t *testing.T) {
			st, _ := heldState(t, &State{Instance: "prod"})
			obj := declaredInstance(t, "prod", nil)
			obj.SetUID("initial")
			dyn := stackClient(alertConfigSecretName, obj)
			s := alertConfigSecret("config", dcv1beta1.AlertRouting{Receivers: []string{"webhook"}})
			c := fake.NewSimpleClientset(s)
			attempted := false
			dyn.PrependReactor("patch", "instances", func(clienttesting.Action) (bool, runtime.Object, error) {
				if attempted {
					t.Fatal("retried a stale publication")
				}
				attempted = true
				next := obj.DeepCopy()
				next.SetResourceVersion("2")
				switch change {
				case "Secret":
					if err := c.CoreV1().Secrets(s.Namespace).Delete(t.Context(), s.Name, metav1.DeleteOptions{}); err != nil {
						t.Fatal(err)
					}
				case "annotation":
					next.SetAnnotations(map[string]string{dcv1beta1.AnnotationAlertRouting: "none"})
				case "UID":
					next.SetUID("other")
				}
				if err := dyn.Tracker().Update(instanceGVR, next, ""); err != nil {
					t.Fatal(err)
				}
				return true, nil, apierrors.NewConflict(instanceGVR.GroupResource(), "prod", errors.New("changed"))
			})
			if err := publishAlertRouting(t.Context(), c, dyn, st); err == nil || countVerb(dyn, "patch") != 1 {
				t.Fatalf("publication returned %v, actions %v", err, dyn.Actions())
			}
		})
	}
}

func TestLoginWritesReconfirmAfterReadsAndBetweenStatements(t *testing.T) {
	for _, path := range []string{"bootstrap", "upgrade", "shrink"} {
		t.Run(path, func(t *testing.T) {
			st, steal := heldState(t, &State{
				Instance: "prod", EnabledAreas: []string{"user-management"},
				Install: &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}},
			})
			q := newDropScript(t).main
			reads := q.reads
			q.reads = func(sql string) (scriptedRow, bool) {
				switch sql {
				case grantedLimitsSQL:
					return scriptedRow{vals: []any{[]string{}, []int32{}}}, true
				case instanceLoginSQL:
					if path == "bootstrap" || path == "shrink" {
						steal()
						row := loginRow(true)
						row.vals[5] = int32(300)
						return row, true
					}
				}
				return reads(sql)
			}
			q.execErr = func(sql string) error {
				if strings.HasPrefix(sql, "REVOKE ") {
					steal()
				}
				return nil
			}
			admit := connectionAdmission{Limit: 5, Budget: 600}
			areas := []areaLogin{{Area: "automation", Limit: 5, Password: "pw"}}
			confirm := lockFence(st, "writing credentials")
			var err error
			switch path {
			case "bootstrap":
				err = ensureInstanceDatabaseAndAreaLoginsFenced(t.Context(), q, "prod", "pw", admit, areas, confirm)
			case "upgrade":
				_, err = growInstanceAndAreaLogins(t.Context(), q, "prod", admit, areas, confirm)
			case "shrink":
				prev := upgradeLoginSession
				t.Cleanup(func() { upgradeLoginSession = prev })
				upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error { return fn(q) }
				err = resizeUpgradeLogin(t.Context(), st, loginResizeShrink)
			}
			want := []string{"select pg_advisory_lock($1)"}
			if path == "upgrade" {
				want = append(want, `REVOKE "prod_automation" FROM "prod"`)
			}
			want = append(want, "select pg_advisory_unlock($1)")
			if !errors.Is(err, ErrClaimLost) || !slices.Equal(q.writes(), want) {
				t.Fatalf("statements %v, err %v", q.writes(), err)
			}
		})
	}
}

// A run that loses the lock right after CREATE DATABASE still takes PUBLIC's access away
// from the database it made, and then stops at its next fenced write.
func TestALockLostAfterCreateDatabaseStillRevokesPublic(t *testing.T) {
	st, steal := heldState(t, &State{
		Instance: "prod", EnabledAreas: []string{"user-management"},
		Install: &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}},
	})
	q := newDropScript(t).main
	reads := q.reads
	q.reads = func(sql string) (scriptedRow, bool) {
		switch {
		case sql == grantedLimitsSQL:
			return scriptedRow{vals: []any{[]string{}, []int32{}}}, true
		case sql == instanceDatabaseOwnerSQL:
			return scriptedRow{err: pgx.ErrNoRows}, true
		case strings.HasPrefix(sql, "select has_database_privilege('public'"):
			return scriptedRow{vals: []any{false}}, true
		}
		return reads(sql)
	}
	q.execErr = func(sql string) error {
		if strings.HasPrefix(sql, "CREATE DATABASE ") {
			steal()
		}
		return nil
	}
	err := ensureInstanceDatabaseAndAreaLoginsFenced(t.Context(), q, "prod", "pw",
		connectionAdmission{Limit: 5, Budget: 600}, nil, lockFence(st, "writing credentials"))
	writes := q.writes()
	if !errors.Is(err, ErrClaimLost) {
		t.Fatalf("err %v, statements %v", err, writes)
	}
	at := slices.IndexFunc(writes, func(s string) bool { return strings.HasPrefix(s, "CREATE DATABASE ") })
	if at < 0 || !slices.Equal(writes[at+1:], []string{
		`SET ROLE "prod"`, `REVOKE CONNECT, TEMPORARY ON DATABASE "prod" FROM PUBLIC`, "RESET ROLE",
		"select pg_advisory_unlock($1)",
	}) {
		t.Fatalf("statements after the create: %v", writes)
	}
}

// An interrupt that lands right after CREATE DATABASE cancels the run's context. The revoke
// that closes the new database to every other login is still sent, on a context of its own:
// on the cancelled one a real driver would never send it. Negative control: on ctx, the three
// statements land in overCtx.
func TestAnInterruptAfterCreateDatabaseStillRevokesPublic(t *testing.T) {
	st, _ := heldState(t, &State{
		Instance: "prod", EnabledAreas: []string{"user-management"},
		Install: &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}},
	})
	q := newDropScript(t).main
	reads := q.reads
	q.reads = func(sql string) (scriptedRow, bool) {
		switch {
		case sql == grantedLimitsSQL:
			return scriptedRow{vals: []any{[]string{}, []int32{}}}, true
		case sql == instanceDatabaseOwnerSQL:
			return scriptedRow{err: pgx.ErrNoRows}, true
		case strings.HasPrefix(sql, "select has_database_privilege('public'"):
			return scriptedRow{vals: []any{false}}, true
		}
		return reads(sql)
	}
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	q.execErr = func(sql string) error {
		if strings.HasPrefix(sql, "CREATE DATABASE ") {
			interrupt()
		}
		return nil
	}
	_ = ensureInstanceDatabaseAndAreaLoginsFenced(ctx, q, "prod", "pw",
		connectionAdmission{Limit: 5, Budget: 600}, nil, lockFence(st, "writing credentials"))
	writes := q.writes()
	if !slices.Contains(writes, `REVOKE CONNECT, TEMPORARY ON DATABASE "prod" FROM PUBLIC`) {
		t.Fatalf("PUBLIC's access was never revoked: %v", writes)
	}
	for _, stmt := range q.overCtx {
		if strings.Contains(stmt, "ROLE") || strings.HasPrefix(stmt, "REVOKE CONNECT, TEMPORARY") {
			t.Fatalf("%q was sent on the cancelled context (all over it: %v)", stmt, q.overCtx)
		}
	}
}

func TestResetFailureRetainsRefusedOperation(t *testing.T) {
	for _, op := range []string{"terminate", "grant"} {
		t.Run(op, func(t *testing.T) {
			d := newDropScript(t)
			reset := errors.New("reset failed")
			d.main.execErr = func(sql string) error {
				if sql == "RESET ROLE" {
					return reset
				}
				if sql == "GRANT CONNECT" {
					return ErrClaimLost
				}
				return nil
			}
			d.main.reads = func(string) (scriptedRow, bool) { return scriptedRow{err: ErrClaimLost}, true }
			var err error
			if op == "terminate" {
				_, err = endOneAreaLoginSessions(t.Context(), d.main, "area", "area")
			} else {
				err = asInstanceLogin(t.Context(), d.main, "prod", "prod", "GRANT CONNECT")
			}
			if !errors.Is(err, ErrClaimLost) || !errors.Is(err, reset) {
				t.Fatalf("lost a cause: %v", err)
			}
		})
	}
}

type activationSession struct {
	instanceDBQuerier
	tx *activationTx
}

func (s activationSession) Begin(context.Context) (pgx.Tx, error) { return s.tx, nil }

type activationTx struct {
	pgx.Tx
	committed, rolledBack bool
}

func (tx *activationTx) Commit(context.Context) error {
	tx.committed = true
	return nil
}

func (tx *activationTx) Rollback(context.Context) error {
	tx.rolledBack = true
	return nil
}

func TestFenceActivationRollsBackAndRecoversConnectOnTakeover(t *testing.T) {
	previous, install := fenceProvisionerSession, installFenceSchema
	t.Cleanup(func() { fenceProvisionerSession, installFenceSchema = previous, install })
	for _, takeover := range []bool{true, false} {
		st, steal := heldState(t, &State{Instance: "guide"})
		d := newDropScript(t)
		tx := &activationTx{}
		locked, granted := false, false
		d.main.execErr = func(sql string) error {
			switch sql {
			case "select pg_advisory_lock($1)":
				locked = true
			case "select pg_advisory_unlock($1)":
				locked = false
			case `GRANT CONNECT ON DATABASE "guide" TO "dc_provisioner"`:
				granted, d.stillConnect = true, true
			case `REVOKE CONNECT ON DATABASE "guide" FROM "dc_provisioner"`:
				if !locked {
					t.Error("revoked outside the admission lock")
				}
				d.stillConnect = false
			}
			return nil
		}
		fenceProvisionerSession = func(ctx context.Context, st *State, _ ClusterRdb, db string, fn func(instanceDBQuerier) error) error {
			if err := st.Claim.ConfirmHeld(ctx); err != nil {
				return err
			}
			if db == "postgres" {
				return fn(d.main)
			}
			return fn(activationSession{d.inst, tx})
		}
		installFenceSchema = func(context.Context, pgx.Tx, string) error {
			if takeover {
				steal()
			}
			return nil
		}
		err := installRolloutFence(t.Context(), st, ClusterRdb{})
		if !granted || locked || d.stillConnect || tx.committed == takeover || (takeover && !tx.rolledBack) ||
			errors.Is(err, ErrClaimLost) != takeover || (!takeover && err != nil) {
			t.Fatalf("takeover %t, committed %t, rollback %t, CONNECT %t, err %v, log %v", takeover, tx.committed, tx.rolledBack, d.stillConnect, err, d.log)
		}
	}
}

func TestDestroyChecksBetweenInfrastructureWrites(t *testing.T) {
	r := newTeardownRig(t, []*release.Release{deviceChainRelease(helmReleaseNameFor("acme"), "acme")}, nil, "acme")
	refuse := func(context.Context) error { return ErrClaimLost }
	if err := helmUninstall(t.Context(), "kind-c", "acme", refuse); !errors.Is(err, ErrClaimLost) || len(r.releases(t)) != 1 {
		t.Fatalf("uninstall without lock: %v", err)
	}
	var calls []string
	tf := recordingTofu{stateLister: statePlus{tsdbNs: InstanceNamespace("acme")}, calls: &calls}
	err := destroyOpenedInstanceRoot(t.Context(), tf, "kind-c", "acme", recordingUninstall(&calls, nil), refuse)
	if !errors.Is(err, ErrClaimLost) || len(calls) != 1 {
		t.Fatalf("continued after event store uninstall: %v, %v", calls, err)
	}
	d, store := newS3Double(t)
	key := testArchivePath + "/wals/1.gz"
	if err := store.Delete(t.Context(), testArchiveBucket, []string{key}, refuse); !errors.Is(err, ErrClaimLost) || len(d.paths) > 0 {
		t.Fatalf("archive delete after takeover: %v, %v", d.paths, err)
	}
}

func TestDestroyPinsNamespaceRevision(t *testing.T) {
	ns := namespaceNamed("prod")
	ns.UID, ns.ResourceVersion = "ns", "7"
	c := fake.NewSimpleClientset(ns)
	c.PrependReactor("delete", "namespaces", func(a clienttesting.Action) (bool, runtime.Object, error) {
		p := a.(clienttesting.DeleteAction).GetDeleteOptions().Preconditions
		if p == nil || p.UID == nil || *p.UID != "ns" || p.ResourceVersion == nil || *p.ResourceVersion != "7" {
			t.Fatalf("namespace delete preconditions: %v", p)
		}
		return false, nil, nil
	})
	if torn, err := removeInstanceNamespaces(t.Context(), c, "prod", noFence); err != nil || !torn.Deleted {
		t.Fatalf("namespace removal: %+v, %v", torn, err)
	}
}

func TestDisableSerializesWithLoginConvergence(t *testing.T) {
	previous := upgradeLoginSession
	t.Cleanup(func() { upgradeLoginSession = previous })
	st, steal := heldState(t, cleanupState())
	d := newDropScript(t)
	upgradeLoginSession = func(_ context.Context, _ *State, fn func(instanceDBQuerier) error) error {
		return fn(d.main)
	}
	var locked bool
	d.main.execErr = func(sql string) error {
		switch sql {
		case "select pg_advisory_lock($1)":
			locked = true
		case "select pg_advisory_unlock($1)":
			locked = false
		default:
			if strings.Contains(sql, "NOLOGIN") {
				// The check has passed. A re-enable must still wait for
				// this session to release the same admission lock.
				steal()
				if !locked {
					t.Fatal("NOLOGIN can overtake a successor's LOGIN")
				}
			}
		}
		return nil
	}
	_, err := cleanupDisabledArea(t.Context(), fake.NewSimpleClientset(), st)
	if !errors.Is(err, ErrClaimLost) || locked {
		t.Fatalf("locked %v after takeover, err %v", locked, err)
	}
}

func TestInstanceDatabaseFenceTakeoverLeavesNoSchemaOrConnect(t *testing.T) {
	const instance = "fence-loss"
	p, _ := withProvisionerAndAreaLogins(t, map[string][]string{instance: {"fence-own", "fence-ops", "fence-reg"}})
	su, _ := superuserConn(t)
	areas := []areaLogin{{Area: "fence-ops", Limit: 2, Password: "pw"}, {Area: "fence-reg", Limit: 1, Password: "pw"}}
	if err := ensureInstanceDatabaseAndAreaLogins(t.Context(), pgxSession{p}, instance, "pw", testAdmission, areas); err != nil {
		t.Fatal(err)
	}
	useTestFenceProvisioner(t, p)
	st, steal := heldState(t, &State{Instance: instance})
	install := installFenceSchema
	t.Cleanup(func() { installFenceSchema = install })
	installFenceSchema = func(ctx context.Context, tx pgx.Tx, name string) error {
		if err := install(ctx, tx, name); err != nil {
			return err
		}
		steal()
		return nil
	}
	if err := installRolloutFence(t.Context(), st, ClusterRdb{}); !errors.Is(err, ErrClaimLost) {
		t.Fatalf("activation: %v", err)
	}
	requireNoRolloutFenceInTheDatabase(t, su, instance)
	var connected bool
	if err := p.QueryRow(t.Context(), provisionerConnectSQL, rdbProvisionerUsername, instance).Scan(&connected); err != nil || connected {
		t.Fatalf("CONNECT %v after rollback, err %v", connected, err)
	}
}

// blockingLockSession waits on pg_advisory_lock until its context ends, as a session queued
// behind a stalled holder does.
type blockingLockSession struct{ scriptedDB }

func (b *blockingLockSession) Exec(ctx context.Context, sql string, args ...any) (pgconnCommandTag, error) {
	if sql == "select pg_advisory_lock($1)" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return b.scriptedDB.Exec(ctx, sql, args...)
}

// A successor queued behind a stalled holder of the admission lock gives up after a bound and
// says why, instead of waiting for as long as the holder stays stalled.
func TestTheAdmissionLockWaitIsBounded(t *testing.T) {
	previous := admissionLockWait
	t.Cleanup(func() { admissionLockWait = previous })
	admissionLockWait = 50 * time.Millisecond
	done := make(chan error, 1)
	go func() {
		_, err := lockLoginChanges(t.Context(), &blockingLockSession{}, func(context.Context) error { return nil })
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "held its admission lock") {
			t.Fatalf("err = %v, want the stalled holder named", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the wait for the admission lock is not bounded")
	}
}

// Every infrastructure write of a destroy is behind its own lease check, the final `tofu
// destroy` included: a lease lost after the N-th check stops the destroy before write N+1.
// The uninstaller here asks the check itself, as the shipped one does inside its wait.
func TestDestroyChecksBeforeEveryInfrastructureWrite(t *testing.T) {
	writes := []string{"uninstall", "state rm", "destroy"}
	for allowed := 0; allowed <= len(writes); allowed++ {
		var calls []string
		checks := 0
		confirm := func(context.Context) error {
			if checks++; checks > allowed {
				return ErrClaimLost
			}
			return nil
		}
		uninstall := func(ctx context.Context, kubeContext, namespace, name string, confirm func(context.Context) error) (bool, error) {
			if err := confirm(ctx); err != nil {
				return false, err
			}
			calls = append(calls, "uninstall")
			return true, nil
		}
		tf := recordingTofu{stateLister: statePlus{tsdbNs: InstanceNamespace("acme")}, calls: &calls}
		err := destroyOpenedInstanceRoot(t.Context(), tf, "kind-c", "acme", uninstall, confirm)
		if allowed < len(writes) && !errors.Is(err, ErrClaimLost) {
			t.Fatalf("lease lost after %d checks: err = %v, calls %v", allowed, err, calls)
		}
		if allowed == len(writes) && err != nil {
			t.Fatalf("control: lease held throughout: %v", err)
		}
		if len(calls) != allowed {
			t.Fatalf("lease lost after %d checks, yet %d writes ran: %v", allowed, len(calls), calls)
		}
	}
}

// PostgreSQL can commit CREATE DATABASE and the reply be lost (a cancellation, a dropped
// connection), so the create returns an error over a database that exists. The run still
// closes it to PUBLIC before it returns that error, on a context of its own. Control: a create
// that failed with nothing made revokes nothing.
func TestACreateDatabaseWhoseReplyIsLostStillRevokesPublic(t *testing.T) {
	for _, committed := range []bool{true, false} {
		st, _ := heldState(t, &State{
			Instance: "prod", EnabledAreas: []string{"user-management"},
			Install: &InstallRecord{Outputs: InstallOutputs{Rdb: ClusterRdb{MaxConnections: 600}}},
		})
		q := newDropScript(t).main
		reads := q.reads
		created := false
		q.reads = func(sql string) (scriptedRow, bool) {
			switch {
			case sql == grantedLimitsSQL:
				return scriptedRow{vals: []any{[]string{}, []int32{}}}, true
			case sql == instanceDatabaseOwnerSQL:
				if created && committed {
					return scriptedRow{vals: []any{"prod"}}, true
				}
				return scriptedRow{err: pgx.ErrNoRows}, true
			}
			return reads(sql)
		}
		ctx, interrupt := context.WithCancel(t.Context())
		q.execErr = func(sql string) error {
			if strings.HasPrefix(sql, "CREATE DATABASE ") {
				created = true
				interrupt()
				return context.Canceled
			}
			return nil
		}
		err := ensureInstanceDatabaseAndAreaLoginsFenced(ctx, q, "prod", "pw",
			connectionAdmission{Limit: 5, Budget: 600}, nil, lockFence(st, "writing credentials"))
		interrupt()
		if err == nil {
			t.Fatalf("committed=%v: a failed create returned no error", committed)
		}
		revoked := slices.Contains(q.writes(), `REVOKE CONNECT, TEMPORARY ON DATABASE "prod" FROM PUBLIC`)
		if revoked != committed {
			t.Fatalf("committed=%v: revoked=%v, statements %v", committed, revoked, q.writes())
		}
		if slices.Contains(q.overCtx, `REVOKE CONNECT, TEMPORARY ON DATABASE "prod" FROM PUBLIC`) {
			t.Fatalf("the revoke was sent on the cancelled context")
		}
	}
}
