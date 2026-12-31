// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	"github.com/devicechain-io/dc-fleet/schema"
	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	v1 "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	kt "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

type clusterFixture struct {
	*rolloutFixture
	providerClusterRun
	db     *gorm.DB
	out    bytes.Buffer
	stop   string
	leak   string
	writes int
}

func newClusterFixture(t *testing.T) *clusterFixture {
	t.Helper()
	h := newInstallHarness(t)
	require.NoError(t, h.run(t))
	f := installedUpgrade(t, h)
	token := providerHash(providerEntropy())
	x := &clusterFixture{rolloutFixture: f, db: sqlitetest.OpenMemory(t, nil), leak: token}
	x.o = ProviderClusterOptions{ProviderOptions: h.o.ProviderOptions, ClusterID: cell.ID, RemoteContext: "remote"}
	x.o.Operation, x.o.Request = "add", "register-one"
	x.admin = readerAdmin(t, token, time.Now().Add(time.Hour))
	x.cfg = readerServer(t, token, cell.UID)
	x.owner = func(_ context.Context, run *providerRun) error {
		run.fleet.db = x.db
		return nil
	}
	x.provision = func(ctx context.Context, run *providerRun) (string, error) {
		require.NoError(t, x.owner(ctx, run))
		return "private-dsn", nil
	}
	for _, sql := range []string{
		"CREATE TABLE provider_projects(id text PRIMARY KEY)",
		"CREATE TABLE provider_adoption_keys(project_id text,key_hash blob PRIMARY KEY)",
		"CREATE TABLE provider_project_grants(project_id text,issuer text,subject text,incarnation text,permission text,PRIMARY KEY(project_id,issuer,subject,incarnation,permission))",
		"CREATE TABLE provider_clusters(id text PRIMARY KEY,project_id text,registered_enrollment_uid text,connected bool,enrollment_verified bool,current_enrollment_uid text,checked_at datetime,executor text)",
	} {
		require.NoError(t, x.db.Exec(sql).Error)
	}
	for _, m := range schema.Migrations {
		if m.ID == "20270406000001" || m.ID == "20270701000002" {
			require.NoError(t, m.Migrate(x.db))
		}
	}
	g := provider.GrantOperator{DB: x.db, Project: h.p.Project, Operator: "operator", Binding: h.p.binding(), Issuer: h.p.Issuer}
	require.NoError(t, g.Prepare(t.Context(), make([]byte, 32), false))
	require.NoError(t, g.Finalize(t.Context(), "admin", "inc1.original"))
	for _, verb := range []string{"create", "update"} {
		f.k.PrependReactor(verb, "secrets", func(a kt.Action) (bool, runtime.Object, error) {
			obj := a.(interface{ GetObject() runtime.Object }).GetObject().(*v1.Secret)
			x.writes++
			require.Equal(t, h.o.Request, obj.Annotations["devicechain.io/request"])
			obj.Namespace = h.p.Namespace
			if verb == "create" {
				obj.UID = types.UID(obj.Name)
			}
			obj.ResourceVersion = fmt.Sprint(x.writes)
			var err error
			if verb == "create" {
				err = f.k.Tracker().Create(a.GetResource(), obj, obj.Namespace)
			} else {
				err = f.k.Tracker().Update(a.GetResource(), obj, obj.Namespace)
			}
			require.NoError(t, err)
			if x.stop == obj.Name {
				x.stop = ""
				return true, nil, errors.New(token + " private-dsn")
			}
			return true, obj, nil
		})
	}
	return x
}

func (x *clusterFixture) attempt() error {
	x.out.Reset()
	err := x.held(x.t.Context(), x.r, &x.out)
	if err != nil {
		require.False(x.t, strings.Contains(err.Error(), x.leak) || strings.Contains(err.Error(), "private-dsn"))
	}
	require.False(x.t, strings.Contains(x.out.String(), x.leak) || strings.Contains(x.out.String(), "private-dsn"))
	return err
}

func (x *clusterFixture) entry() provider.ReaderCredential {
	obj, err := x.k.CoreV1().Secrets("fleet").Get(x.t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(x.t, err)
	e, err := provider.DecodeReader(cell.ID, obj.Data[cell.ID])
	require.NoError(x.t, err)
	require.Equal(x.t, e.Generation, e.Intent)
	return e
}

func TestClusterLostActivationReply(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt()) // discard the reply after commit
	x.out.Reset()
	e := x.entry()
	tokens := &v1.SecretList{}
	require.NoError(t, x.admin.List(t.Context(), tokens, client.InNamespace(executorNamespace)))
	require.Len(t, tokens.Items, 1)
	require.True(t, e.Expires.Equal(tokens.Items[0].CreationTimestamp.Add(readerLifetime)))
	before := x.writes
	require.NoError(t, x.attempt())
	require.Equal(t, before, x.writes)
	require.Equal(t, e.Generation, x.entry().Generation)
	for _, text := range []string{cell.ID, "active", e.Generation, e.Expires.UTC().Format(time.RFC3339), "observation"} {
		require.Contains(t, x.out.String(), text)
	}
}

func TestClusterInterruptedWrites(t *testing.T) {
	x := newClusterFixture(t)
	admin := x.admin.(client.WithWatch)
	count := 0
	x.admin = interceptor.NewClient(admin, interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if count < 4 { // account, role, binding, token Secret
				require.NoError(t, c.Create(ctx, obj, opts...))
				count++
				return errors.New(x.leak)
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	for i := 1; i <= 4; i++ {
		require.Error(t, x.attempt())
		require.Equal(t, i, count)
	}
	for _, name := range []string{observerSecret, readerSecret} {
		x.stop = name
		require.Error(t, x.attempt())
		require.Empty(t, x.stop)
	}
	e := x.entry()
	require.NoError(t, x.attempt())
	require.Equal(t, e.Generation, x.entry().Generation)
	var state string
	require.NoError(t, x.db.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
	require.Equal(t, "active", state)
}

func TestClusterRenewCleanupAndReplay(t *testing.T) {
	x := newClusterFixture(t)
	add := x.o
	require.NoError(t, x.attempt())
	old := x.entry()
	bundles := x.k.CoreV1().Secrets("fleet")
	bundle, err := bundles.Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	bundle.Data["other-cluster"] = []byte("another cluster's entry")
	_, err = bundles.Update(t.Context(), bundle, meta.UpdateOptions{})
	require.NoError(t, err)
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "renew", "renew-one", old.Generation
	admin := x.admin.(client.WithWatch)
	x.admin = interceptor.NewClient(admin, interceptor.Funcs{
		Delete: func(context.Context, client.WithWatch, client.Object, ...client.DeleteOption) error {
			return errors.New(x.leak)
		},
	})
	err = x.attempt()
	require.ErrorContains(t, err, "same request")
	require.ErrorContains(t, err, "outstanding")
	require.Contains(t, x.out.String(), "active")
	current := x.entry()
	require.NotEqual(t, old.Generation, current.Generation)
	bundle, err = bundles.Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "another cluster's entry", string(bundle.Data["other-cluster"]))
	x.o.Request, x.o.ExpectedGeneration = "renew-two", current.Generation
	x.admin = admin
	require.NoError(t, x.attempt())
	current = x.entry()
	list := &rbac.ClusterRoleBindingList{}
	require.NoError(t, admin.List(t.Context(), list))
	require.Len(t, list.Items, 1)
	require.Equal(t, providerHash(readerBinding{old.Project, old.ID, old.UID, current.Generation, current.Generation}), list.Items[0].Annotations[readerIntent])
	x.o = add
	before := x.writes
	require.Error(t, x.attempt())
	require.Equal(t, before, x.writes)
	require.Equal(t, current.Generation, x.entry().Generation)
}

func TestClusterEnrollmentChanged(t *testing.T) {
	x := newClusterFixture(t)
	x.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if a.(kt.CreateAction).GetObject().(*v1.Secret).Name == readerSecret {
			require.NoError(t, x.admin.Delete(t.Context(), &dc.ExecutorEnrollment{ObjectMeta: meta.ObjectMeta{Name: "cluster"}}))
		}
		return false, nil, nil
	})
	require.Error(t, x.attempt())
	var state string
	require.NoError(t, x.db.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
	require.Equal(t, "preparing", state)
	require.ErrorContains(t, x.attempt(), "dcctl executor enroll")
}

// Another registration wins after the credential is published.
func TestClusterRefusedActivation(t *testing.T) {
	x := newClusterFixture(t)
	x.k.PrependReactor("create", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if a.(kt.CreateAction).GetObject().(*v1.Secret).Name == readerSecret {
			require.NoError(t, x.db.Exec("UPDATE provider_clusters SET registration_generation = 'newer'").Error)
		}
		return false, nil, nil
	})
	require.ErrorContains(t, x.attempt(), "activation unconfirmed")
	require.Empty(t, x.out.String())
	var state string
	require.NoError(t, x.db.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
	require.Equal(t, "preparing", state)
	before := x.writes
	require.Error(t, x.attempt())
	require.Equal(t, before, x.writes)
}

func TestClusterRedaction(t *testing.T) {
	x := newClusterFixture(t)
	x.provision = func(context.Context, *providerRun) (string, error) {
		return "", errors.New(x.leak + " private-dsn")
	}
	require.Error(t, x.attempt())
}

func TestClusterSecretCustody(t *testing.T) {
	k, s, bundle, _, _ := readerSecretFixture(t)
	for _, name := range []string{readerSecret, observerSecret} {
		obj := bundle.DeepCopy()
		obj.Name = name
		api := k.CoreV1().Secrets("fleet")
		if name == observerSecret {
			_, err := api.Create(t.Context(), obj, meta.CreateOptions{})
			require.NoError(t, err)
		}
		_, err := s.pinClusterSecret(t.Context(), name)
		require.NoError(t, err)
		obj.Annotations["foreign"] = "true"
		_, err = api.Update(t.Context(), obj, meta.UpdateOptions{})
		require.NoError(t, err)
		_, err = s.pinClusterSecret(t.Context(), name)
		require.Error(t, err)
	}
}

func TestClusterClaim(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.db.Exec("INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid) VALUES (?,?,?)", cell.ID, cell.Project, cell.UID).Error)
	require.Error(t, x.attempt())
	x.o.Operation = "claim"
	require.NoError(t, x.attempt())
	require.Equal(t, cell.UID, x.entry().UID)
}

func TestClusterFenceBeforeCommit(t *testing.T) {
	x := newClusterFixture(t)
	ctx := t.Context()
	x.provision = func(_ context.Context, run *providerRun) (string, error) {
		run.fleet.db = x.db
		require.NoError(t, x.k.CoreV1().ConfigMaps("fleet").Delete(ctx, lifecycleName, meta.DeleteOptions{}))
		return "private-dsn", nil
	}
	require.Error(t, x.attempt())
	var count int
	require.NoError(t, x.db.Raw("SELECT count(*) FROM provider_clusters").Scan(&count).Error)
	require.Zero(t, count)
}

func (x *clusterFixture) remove() {
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "remove", "remove-one", x.entry().Generation
}

func TestClusterRemoveInterruptedRenew(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "renew", "renew-one", x.entry().Generation
	x.stop = observerSecret
	require.Error(t, x.attempt())
	require.Empty(t, x.stop)
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "remove", "remove-one", ""
	var generation string
	require.NoError(t, x.db.Raw("SELECT registration_generation FROM provider_clusters").Scan(&generation).Error)
	require.NotEqual(t, x.entry().Generation, generation)
	err := x.attempt()
	require.ErrorContains(t, err, "preparing")
	require.ErrorContains(t, err, generation)
	x.o.ExpectedGeneration = generation
	require.NoError(t, x.attempt())
	bundle, err := x.k.CoreV1().Secrets("fleet").Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.NotContains(t, bundle.Data, cell.ID)
	accounts := &v1.ServiceAccountList{}
	require.NoError(t, x.admin.List(t.Context(), accounts))
	require.Empty(t, accounts.Items)
}

func TestClusterRemoveReplayAfterAdd(t *testing.T) {
	x := newClusterFixture(t)
	add := x.o
	require.NoError(t, x.attempt())
	x.remove()
	remove := x.o
	require.NoError(t, x.attempt())
	x.o = add
	x.o.Request = "register-again"
	require.NoError(t, x.attempt())
	current, before := x.entry(), x.writes
	x.o = remove
	require.Error(t, x.attempt())
	require.Equal(t, before, x.writes)
	require.Equal(t, current.Generation, x.entry().Generation)
	list := &v1.ServiceAccountList{}
	require.NoError(t, x.admin.List(t.Context(), list))
	require.Len(t, list.Items, 1)
}

func TestClusterRemoveOffline(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	x.provision = func(context.Context, *providerRun) (string, error) {
		return "", errors.New(x.leak)
	}
	x.admin = interceptor.NewClient(x.admin.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, _ client.WithWatch, _ client.ObjectKey, _ client.Object, _ ...client.GetOption) error {
			_, bounded := ctx.Deadline()
			require.True(t, bounded)
			return errors.New(x.leak)
		},
	})
	require.ErrorContains(t, x.attempt(), "same request")
	var state string
	require.NoError(t, x.db.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
	require.Equal(t, "removed", state)
	bundle, err := x.k.CoreV1().Secrets("fleet").Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.NotContains(t, bundle.Data, cell.ID)
	for _, part := range []string{"read-only token", "did not answer", "kubectl --context remote -n dc-executor-system delete clusterrolebinding,clusterrole,serviceaccount --ignore-not-found dc-reader-"} {
		require.Contains(t, x.out.String(), part)
	}
	// One command clears all three kinds, because they share their name.
	b := readerBinding{cell.Project, cell.ID, cell.UID, x.o.ExpectedGeneration, x.o.ExpectedGeneration}
	require.Contains(t, x.out.String(), b.name())
	for _, list := range []client.ObjectList{&rbac.ClusterRoleBindingList{}, &rbac.ClusterRoleList{}, &v1.ServiceAccountList{}} {
		require.NoError(t, x.admin.List(t.Context(), list))
		raw, err := json.Marshal(list)
		require.NoError(t, err)
		require.Contains(t, string(raw), `"name":"`+b.name()+`"`)
	}
}

func TestClusterRemoveInterruptedWrites(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	api := x.k.CoreV1().Secrets("fleet")
	bundle, err := api.Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	bundle.Data["west"] = []byte("unchanged")
	_, err = api.Update(t.Context(), bundle, meta.UpdateOptions{})
	require.NoError(t, err)
	block := true
	x.k.PrependReactor("get", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if block && a.(kt.GetAction).GetName() == readerSecret {
			return true, nil, errors.New(x.leak)
		}
		return false, nil, nil
	})
	deletes := 0
	x.admin = interceptor.NewClient(x.admin.(client.WithWatch), interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			require.NoError(t, c.Delete(ctx, obj, opts...))
			deletes++
			return errors.New(x.leak)
		},
	})
	// Neither side waits for the other: each attempt also deletes one object.
	for i := 1; i <= 3; i++ {
		require.Error(t, x.attempt())
		require.Equal(t, i, deletes)
		if i == 1 {
			var state string
			require.NoError(t, x.db.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
			require.Equal(t, "removed", state)
			block, x.stop = false, readerSecret
		}
		require.Equal(t, i == 1, x.stop != "")
	}
	require.NoError(t, x.attempt())
	bundle, err = api.Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, map[string][]byte{"west": []byte("unchanged")}, bundle.Data)
	for _, part := range []string{cell.ID, "removed", "inventory", "adoptions", "placement history"} {
		require.Contains(t, x.out.String(), part)
	}
}

func TestClusterRemoveForeignEntry(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	api := x.k.CoreV1().Secrets("fleet")
	bundle, err := api.Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	bundle.Data[cell.ID], err = json.Marshal(readerBinding{cell.Project, cell.ID, cell.UID, "foreign", "foreign"})
	require.NoError(t, err)
	_, err = api.Update(t.Context(), bundle, meta.UpdateOptions{})
	require.NoError(t, err)
	before := x.writes
	require.ErrorContains(t, x.attempt(), "entry in Secret "+readerSecret)
	require.Equal(t, before, x.writes)
}

func TestClusterDeletingEnrollment(t *testing.T) {
	x := newClusterFixture(t)
	e := &dc.ExecutorEnrollment{}
	require.NoError(t, x.admin.Get(t.Context(), client.ObjectKey{Name: "cluster"}, e))
	e.Finalizers = []string{"test/hold"}
	require.NoError(t, x.admin.Update(t.Context(), e))
	require.NoError(t, x.admin.Delete(t.Context(), e))
	require.ErrorContains(t, x.attempt(), "dcctl executor enroll")
	var count int
	require.NoError(t, x.db.Raw("SELECT count(*) FROM provider_clusters").Scan(&count).Error)
	require.Zero(t, count)
}

func TestClusterObserverSecret(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	obj, err := x.k.CoreV1().Secrets("fleet").Get(t.Context(), observerSecret, meta.GetOptions{})
	require.NoError(t, err)
	ca, err := os.ReadFile(os.Getenv("PGSSLROOTCERT"))
	require.NoError(t, err)
	require.NotEmpty(t, ca)
	require.Equal(t, map[string][]byte{"dsn": []byte("private-dsn"), "ca.crt": ca}, obj.Data)
}

func TestClusterReplayForeignEntry(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	api := x.k.CoreV1().Secrets("fleet")
	bundle, err := api.Get(t.Context(), readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	e := x.entry()
	raw := strings.ReplaceAll(string(bundle.Data[cell.ID]), e.Generation, "foreign")
	require.NotEqual(t, raw, string(bundle.Data[cell.ID]))
	bundle.Data[cell.ID] = []byte(raw)
	_, err = api.Update(t.Context(), bundle, meta.UpdateOptions{})
	require.NoError(t, err)
	require.ErrorIs(t, x.attempt(), provider.ErrRegistration)
	require.Empty(t, x.out.String())
}

func TestClusterIncompleteReceipt(t *testing.T) {
	x := newClusterFixture(t)
	api := x.k.CoreV1().ConfigMaps("fleet")
	cm, err := api.Get(t.Context(), lifecycleName, meta.GetOptions{})
	require.NoError(t, err)
	var state providerReceipt
	require.NoError(t, json.Unmarshal([]byte(cm.Data[lifecycleKey]), &state))
	require.Equal(t, completedPhase, state.Operation.Phase)
	state.Operation.Phase = "publishing"
	raw, err := json.Marshal(state)
	require.NoError(t, err)
	cm.Data[lifecycleKey] = string(raw)
	_, err = api.Update(t.Context(), cm, meta.UpdateOptions{})
	require.NoError(t, err)
	require.ErrorIs(t, x.attempt(), errReceipt)
	require.Zero(t, x.writes)
}

func TestClusterRemoveLegacy(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.db.Exec("INSERT INTO provider_clusters(id,project_id,registered_enrollment_uid) VALUES (?,?,?)", cell.ID, cell.Project, cell.UID).Error)
	x.o.Operation = "remove"
	require.ErrorContains(t, x.attempt(), "claim it first")
}

func TestClusterRemoveFenceBeforeCommit(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	x.owner = func(ctx context.Context, run *providerRun) error {
		run.fleet.db = x.db
		return x.k.CoreV1().ConfigMaps("fleet").Delete(ctx, lifecycleName, meta.DeleteOptions{})
	}
	require.Error(t, x.attempt())
	var state string
	require.NoError(t, x.db.Raw("SELECT registration_state FROM provider_clusters").Scan(&state).Error)
	require.Equal(t, "active", state)
}

func TestClusterRemoveQuotesContext(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	x.o.RemoteContext = "it's remote; true"
	x.admin = interceptor.NewClient(x.admin.(client.WithWatch), interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New(x.leak)
		},
	})
	require.Error(t, x.attempt())
	require.Contains(t, x.out.String(), `kubectl --context 'it'"'"'s remote; true' -n `)
}

// Accounts of another cluster or enrollment are never named for revocation.
func TestClusterRegistrationScope(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	want := x.entry().Generation
	for i, change := range []string{"cluster_id = 'other'", "enrollment_uid = 'other'"} {
		for _, sql := range []string{
			"CREATE TABLE copied AS SELECT * FROM provider_registrations WHERE request = 'register-one'",
			fmt.Sprintf("UPDATE copied SET request = 'copy-%d', generation = 'foreign-%d', %s", i, i, change),
			"INSERT INTO provider_registrations SELECT * FROM copied",
			"DROP TABLE copied",
		} {
			require.NoError(t, x.db.Exec(sql).Error)
		}
	}
	g := provider.GrantOperator{DB: x.db, Project: cell.Project}
	_, _, generations, err := g.ClusterRegistration(t.Context(), cell.ID)
	require.NoError(t, err)
	require.Equal(t, []string{want}, generations)
	g.Project = "other"
	_, _, _, err = g.ClusterRegistration(t.Context(), cell.ID)
	require.ErrorIs(t, err, provider.ErrRegistration)
}

func (x *clusterFixture) blockBundle() *bool {
	block := true
	x.k.PrependReactor("get", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if block && a.(kt.GetAction).GetName() == readerSecret {
			return true, nil, errors.New(x.leak)
		}
		return false, nil, nil
	})
	return &block
}

func (x *clusterFixture) accounts() (names []string) {
	list := &v1.ServiceAccountList{}
	require.NoError(x.t, x.admin.List(x.t.Context(), list))
	for _, o := range list.Items {
		names = append(names, o.Name)
	}
	return names
}

func bindingOf(e provider.ReaderCredential) readerBinding {
	return readerBinding{e.Project, e.ID, e.UID, e.Generation, e.Generation}
}

// The removal reached the database and nothing else. Its request can no longer
// be repeated once the add owns the generation, so the add has to finish it.
func TestClusterAddFinishesRemoval(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	old := bindingOf(x.entry())
	x.remove()
	admin := x.admin.(client.WithWatch)
	block := x.blockBundle()
	x.admin = interceptor.NewClient(admin, interceptor.Funcs{
		Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
			return errors.New(x.leak)
		},
	})
	require.Error(t, x.attempt())
	*block, x.admin = false, admin
	require.Equal(t, old.Generation, x.entry().Generation)
	require.Equal(t, []string{old.name()}, x.accounts())
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "add", "register-again", ""
	require.NoError(t, x.attempt())
	require.Equal(t, []string{bindingOf(x.entry()).name()}, x.accounts())
	require.NotEqual(t, old.Generation, x.entry().Generation)
}

// The add goes on without the old account, and says so until it is gone.
func TestClusterAddReportsOldAccount(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	old := bindingOf(x.entry())
	x.remove()
	role := &rbac.ClusterRole{}
	require.NoError(t, x.admin.Get(t.Context(), client.ObjectKey{Name: old.name()}, role))
	pin := role.Annotations
	role.Annotations = nil
	require.NoError(t, x.admin.Update(t.Context(), role))
	require.ErrorContains(t, x.attempt(), "reader accounts")
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "add", "register-again", ""
	for range 2 {
		require.ErrorContains(t, x.attempt(), "old account revocation outstanding")
		require.Contains(t, x.out.String(), " active generation "+x.entry().Generation)
		require.Contains(t, x.out.String(), old.name())
		require.NotContains(t, x.out.String(), bindingOf(x.entry()).name())
	}
	role.Annotations = pin
	require.NoError(t, x.admin.Update(t.Context(), role))
	require.NoError(t, x.attempt())
	require.Equal(t, []string{bindingOf(x.entry()).name()}, x.accounts())
}

func TestClusterAddKeepsRemovalOnLocalFailure(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	block := x.blockBundle()
	require.Error(t, x.attempt())
	remove := x.o
	*block = false
	x.stop = readerSecret // the add deletes the entry and loses the reply
	x.o.Operation, x.o.Request, x.o.ExpectedGeneration = "add", "register-again", ""
	require.ErrorContains(t, x.attempt(), "nothing was added")
	x.o = remove
	require.NoError(t, x.attempt())
}

func TestClusterRemoveConflict(t *testing.T) {
	for name, plant := range map[string]func(*clusterFixture, string){
		"does not confirm enrollment": func(x *clusterFixture, _ string) {
			e := &dc.ExecutorEnrollment{ObjectMeta: meta.ObjectMeta{Name: "cluster"}}
			require.NoError(x.t, x.admin.Delete(x.t.Context(), e))
			e = &dc.ExecutorEnrollment{ObjectMeta: meta.ObjectMeta{Name: "cluster"}}
			require.NoError(x.t, x.admin.Create(x.t.Context(), e)) // under another UID
		},
		"left it in place": func(x *clusterFixture, name string) {
			role := &rbac.ClusterRole{}
			require.NoError(x.t, x.admin.Get(x.t.Context(), client.ObjectKey{Name: name}, role))
			role.Annotations = nil
			require.NoError(x.t, x.admin.Update(x.t.Context(), role))
		},
	} {
		t.Run(name, func(t *testing.T) {
			x := newClusterFixture(t)
			require.NoError(t, x.attempt())
			account := bindingOf(x.entry()).name()
			x.remove()
			plant(x, account)
			require.ErrorContains(t, x.attempt(), "reader accounts on the remote cluster")
			require.Contains(t, x.out.String(), name)
			require.Contains(t, x.out.String(), account)
			require.NotContains(t, x.out.String(), "kubectl")
			require.Equal(t, []string{account}, x.accounts())
		})
	}
}

func TestClusterRemoveLocalFailure(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	x.remove()
	remove := x.o
	retry := "--request remove-one --generation " + remove.ExpectedGeneration
	block := x.blockBundle()
	err := x.attempt()
	require.ErrorContains(t, err, "is removed")
	require.ErrorContains(t, err, "entry in Secret "+readerSecret)
	require.NotContains(t, err.Error(), "reader accounts")
	require.ErrorContains(t, err, retry)
	require.Empty(t, x.accounts(), "the reachable cluster kept its account")
	x.o.Request, x.o.ExpectedGeneration = "look", ""
	require.ErrorContains(t, x.attempt(), retry)
	*block, x.o = false, remove
	require.NoError(t, x.attempt())
}

// Confirmed revocations cost a retry nothing, however many there are.
func TestClusterRetireSkipsRevoked(t *testing.T) {
	x := newClusterFixture(t)
	require.NoError(t, x.attempt())
	require.NoError(t, x.db.Exec("CREATE TABLE copied AS SELECT * FROM provider_registrations").Error)
	for i := range 20 {
		require.NoError(t, x.db.Exec("UPDATE copied SET request = ?, generation = ?", fmt.Sprintf("old-%d", i), fmt.Sprintf("0-old-%d", i)).Error)
		require.NoError(t, x.db.Exec("INSERT INTO provider_registrations SELECT * FROM copied").Error)
	}
	x.remove()
	calls := 0
	x.admin = interceptor.NewClient(x.admin.(client.WithWatch), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			calls++
			return c.Get(ctx, key, obj, opts...)
		},
	})
	require.NoError(t, x.attempt())
	require.Equal(t, 5, calls) // the enrollment twice, and three objects of the live account
	require.Empty(t, x.accounts())
}
