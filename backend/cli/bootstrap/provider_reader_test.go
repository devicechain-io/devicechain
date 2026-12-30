// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/stretchr/testify/require"
	v1 "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	meta "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	kt "k8s.io/client-go/testing"
	"k8s.io/client-go/tools/clientcmd"
	api "k8s.io/client-go/tools/clientcmd/api"
	"sigs.k8s.io/controller-runtime/pkg/client"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

var cell = readerBinding{Project: "project", ID: "east", UID: "original", Generation: "first", Intent: "request-one"}

func readerAdmin(t *testing.T, token string, expiry time.Time) client.WithWatch {
	scheme := runtime.NewScheme()
	require.NoError(t, dc.AddToScheme(scheme))
	require.NoError(t, v1.AddToScheme(scheme))
	require.NoError(t, rbac.AddToScheme(scheme))
	return crfake.NewClientBuilder().WithScheme(scheme).WithObjects(&dc.ExecutorEnrollment{
		ObjectMeta: meta.ObjectMeta{Name: "cluster", UID: "original"},
	}).WithInterceptorFuncs(interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			obj.SetUID(types.UID("created-" + obj.GetName()))
			secret, ok := obj.(*v1.Secret)
			if !ok {
				return c.Create(ctx, obj, opts...)
			}
			sa := &v1.ServiceAccount{}
			if c.Get(ctx, client.ObjectKeyFromObject(obj), sa) != nil || secret.Type != v1.SecretTypeServiceAccountToken ||
				secret.Annotations[v1.ServiceAccountNameKey] != sa.Name || secret.Annotations[v1.ServiceAccountUIDKey] != string(sa.UID) || len(secret.Data) != 0 {
				return errors.New("wrong token Secret")
			}
			secret.CreationTimestamp = meta.NewTime(expiry.Add(-90 * 24 * time.Hour))
			if err := c.Create(ctx, secret, opts...); err != nil {
				return err
			}
			// The token controller answers later, in a write of its own.
			filled := secret.DeepCopy()
			filled.Data = map[string][]byte{v1.ServiceAccountTokenKey: []byte(token)}
			return c.Update(ctx, filled)
		},
	}).Build()
}

func TestReaderExactRights(t *testing.T) {
	ctx := t.Context()
	c := readerAdmin(t, "", time.Time{})
	require.NoError(t, cell.reconcile(ctx, c, false))
	roles := &rbac.ClusterRoleList{}
	require.NoError(t, c.List(ctx, roles))
	require.Len(t, roles.Items, 1)
	role := &roles.Items[0]
	key := client.ObjectKey{Name: role.Name, Namespace: executorNamespace}
	sa := &v1.ServiceAccount{}
	require.NoError(t, c.Get(ctx, key, sa))
	require.Equal(t, new(false), sa.AutomountServiceAccountToken)
	binding := &rbac.ClusterRoleBinding{}
	require.NoError(t, c.Get(ctx, client.ObjectKey{Name: role.Name}, binding))
	require.Equal(t, rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: role.Name}, binding.RoleRef)
	require.Equal(t, []rbac.Subject{{Kind: "ServiceAccount", Name: role.Name, Namespace: key.Namespace}}, binding.Subjects)
	require.Equal(t, []rbac.PolicyRule{
		{APIGroups: []string{"core.devicechain.io"}, Resources: []string{"executorenrollments"}, Verbs: []string{"get"}, ResourceNames: []string{"cluster"}},
		{APIGroups: []string{"core.devicechain.io"}, Resources: []string{"instances"}, Verbs: []string{"list"}},
	}, role.Rules)
	role.Rules[0].Verbs = []string{"*"}
	require.NoError(t, c.Update(ctx, role))
	require.NoError(t, cell.reconcile(ctx, c, false))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(role), role))
	require.Equal(t, []string{"get"}, role.Rules[0].Verbs)
	role.Annotations = nil
	require.NoError(t, c.Update(ctx, role))
	require.Error(t, cell.reconcile(ctx, c, false))
	require.Error(t, cell.reconcile(ctx, c, true))
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(role), role))
}

func readerServer(t *testing.T, token, uid string) *rest.Config {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer "+token || r.Method != "GET" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch r.URL.Path {
		case "/apis/core.devicechain.io/v1beta1/executorenrollments/cluster":
			e := &dc.ExecutorEnrollment{ObjectMeta: meta.ObjectMeta{Name: "cluster", UID: types.UID(uid), ResourceVersion: "1", Generation: 1}}
			e.Spec.ProtocolVersion = dc.ExecutorProtocolVersion
			e.Status.ObservedGeneration, e.Status.ObservedImageID = 1, "image"
			e.Status.Capability = &dc.ExecutorCapability{ProtocolVersion: dc.ExecutorProtocolVersion}
			e.Status.Conditions = []meta.Condition{{Type: "Ready", Status: "True", Reason: "Enrolled", ObservedGeneration: 1}}
			json.NewEncoder(w).Encode(e)
		case "/apis/core.devicechain.io/v1beta1/instances":
			json.NewEncoder(w).Encode(&dc.InstanceList{})
		default:
			t.Error("unexpected reader request")
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	return &rest.Config{Host: srv.URL, BearerToken: providerHash(providerEntropy()), TLSClientConfig: rest.TLSClientConfig{CAData: ca, KeyData: providerEntropy()}}
}

func TestReaderOnlyMintedCredential(t *testing.T) {
	token := providerHash(providerEntropy())
	cfg := readerServer(t, token, cell.UID)
	expiry := time.Now().Add(90 * 24 * time.Hour).Truncate(time.Second)
	entry, err := cell.issue(t.Context(), readerAdmin(t, token, expiry), cfg)
	require.NoError(t, err)
	require.True(t, expiry.Equal(entry.Expires))
	raw, err := clientcmd.Load(entry.Kubeconfig)
	require.NoError(t, err)
	require.Len(t, raw.AuthInfos, 1)
	want := api.NewAuthInfo()
	want.Token, want.ImpersonateUserExtra = token, nil
	for _, user := range raw.AuthInfos {
		require.True(t, reflect.DeepEqual(user, want), "unexpected credential")
	}
	endpoint := api.NewCluster()
	endpoint.Server, endpoint.CertificateAuthorityData = cfg.Host, cfg.CAData
	for _, cluster := range raw.Clusters {
		require.True(t, reflect.DeepEqual(cluster, endpoint))
	}
}

func TestReaderClockSkew(t *testing.T) {
	token := providerHash(providerEntropy())
	cfg := readerServer(t, token, cell.UID)
	expiry := time.Now().Add(90*24*time.Hour + 45*time.Second).Truncate(time.Second)
	admin := readerAdmin(t, token, expiry)
	entry, err := cell.issue(t.Context(), admin, cfg)
	require.NoError(t, err)
	require.True(t, expiry.Equal(entry.Expires))
	// A retry finds the same Secret and keeps its end date.
	again, err := cell.issue(t.Context(), admin, cfg)
	require.NoError(t, err)
	require.Equal(t, entry.Kubeconfig, again.Kubeconfig)
	require.True(t, expiry.Equal(again.Expires))
}

func TestReaderAdminCA(t *testing.T) {
	for _, source := range []string{"file", "inline"} {
		t.Run(source, func(t *testing.T) {
			token := providerHash(providerEntropy())
			cfg := readerServer(t, token, cell.UID)
			ca := cfg.CAData
			bundle := []byte("# remote issuer\r\n\r\n" + strings.ReplaceAll(string(ca), "\n", "\r\n") + "\r\n")
			bundle = append(bundle, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: cfg.KeyData})...)
			cfg.CAData = bundle
			if source == "file" {
				cfg.CAFile = filepath.Join(t.TempDir(), "ca.pem")
				require.NoError(t, os.WriteFile(cfg.CAFile, bundle, 0600))
				cfg.CAData = nil
			}
			entry, err := cell.issue(t.Context(), readerAdmin(t, token, time.Now().Add(24*time.Hour)), cfg)
			require.NoError(t, err)
			_, err = provider.InventoryReader(entry.Kubeconfig)
			require.NoError(t, err)
			restricted, err := clientcmd.RESTConfigFromKubeConfig(entry.Kubeconfig)
			require.NoError(t, err)
			require.True(t, bytes.Equal(restricted.CAData, ca))
			require.True(t, restricted.BearerToken == token && restricted.CAFile == "" && len(restricted.KeyData) == 0)
		})
	}
}

func TestReaderPreflight(t *testing.T) {
	token := providerHash(providerEntropy())
	for _, invalid := range []string{"host", "ca", "missing file"} {
		t.Run(invalid, func(t *testing.T) {
			cfg := readerServer(t, token, cell.UID)
			switch invalid {
			case "host":
				cfg.Host += "/path"
			case "ca":
				cfg.CAData = []byte("invalid")
			case "missing file":
				cfg.CAData = nil
				cfg.CAFile = filepath.Join(t.TempDir(), "missing.pem")
			}
			admin := interceptor.NewClient(readerAdmin(t, token, time.Now().Add(24*time.Hour)), interceptor.Funcs{
				Create: func(context.Context, client.WithWatch, client.Object, ...client.CreateOption) error {
					t.Fatal("created a reader object before validating the endpoint and CA")
					return nil
				},
			})
			_, err := cell.issue(t.Context(), admin, cfg)
			require.True(t, err == errCustody)
		})
	}
}

func TestReaderRejectExec(t *testing.T) {
	token := providerHash(providerEntropy())
	cfg := readerServer(t, token, cell.UID)
	raw := provider.ReaderConfig(cfg.Host, cfg.CAData, token)
	data, err := clientcmd.Write(raw)
	require.NoError(t, err)
	_, err = provider.InventoryReader(data)
	require.NoError(t, err)
	raw.AuthInfos["reader"].Exec = &api.ExecConfig{Command: "plugin", APIVersion: "client.authentication.k8s.io/v1beta1"}
	data, err = clientcmd.Write(raw)
	require.NoError(t, err)
	_, err = provider.InventoryReader(data)
	require.Error(t, err)
}

func TestReaderEnrollmentChanged(t *testing.T) {
	token := providerHash(providerEntropy())
	_, err := cell.issue(t.Context(), readerAdmin(t, token, time.Now().Add(time.Hour)), readerServer(t, token, "replacement"))
	require.Error(t, err)
}

func TestReaderExpiryAndRedaction(t *testing.T) {
	token := providerHash(providerEntropy())
	cfg := readerServer(t, token, cell.UID)
	for _, expiry := range []time.Time{time.Now(), time.Now().Add(90*24*time.Hour + 2*time.Minute)} {
		_, err := cell.issue(t.Context(), readerAdmin(t, token, expiry), cfg)
		require.Error(t, err)
	}
	c := interceptor.NewClient(readerAdmin(t, token, time.Now().Add(time.Hour)), interceptor.Funcs{
		Create: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
			if _, ok := obj.(*v1.Secret); ok {
				return errors.New(token)
			}
			return c.Create(ctx, obj, opts...)
		},
	})
	_, err := cell.issue(t.Context(), c, cfg)
	require.True(t, err == errCustody && !strings.Contains(err.Error(), token))
}

func readerSecretFixture(t *testing.T) (*fake.Clientset, providerSecrets, *v1.Secret, *readerEntry, string) {
	t.Helper()
	ctx := t.Context()
	k := fake.NewClientset(heldLease(testClaimNS, "ours", "prod", time.Now(), "1"),
		&v1.Namespace{ObjectMeta: meta.ObjectMeta{Name: identityNamespace, UID: "management"}})
	s := providerSecrets{api: k.CoreV1().Secrets("fleet"), cluster: "management", request: "install", binding: "realm", target: "plan", seed: providerEntropy(),
		install: &providerInstallFence{k: k, uid: "management", claim: testClaim(k, testClaimNS, "ours")}}
	obj := &v1.Secret{ObjectMeta: meta.ObjectMeta{Name: readerSecret, Namespace: "fleet", UID: "bundle", ResourceVersion: "7", Labels: s.labels(), Annotations: s.annotations()}, Type: v1.SecretTypeOpaque, Data: map[string][]byte{"west": []byte("other")}}
	require.NoError(t, k.Tracker().Add(obj))
	token := providerHash(providerEntropy())
	entry, err := cell.issue(ctx, readerAdmin(t, token, time.Now().Add(time.Hour)), readerServer(t, token, cell.UID))
	require.NoError(t, err)
	return k, s, obj, entry, token
}

func TestReaderIncompleteBinding(t *testing.T) {
	k, s, obj, entry, _ := readerSecretFixture(t)
	for _, change := range []func(*readerBinding){
		func(b *readerBinding) { b.Project = "" },
		func(b *readerBinding) { b.UID = "" },
		func(b *readerBinding) { b.Intent = "" },
		func(b *readerBinding) { b.Generation = "" },
	} {
		b := cell
		change(&b)
		entry.readerBinding = b
		require.ErrorIs(t, s.writeReader(t.Context(), b, "", obj.UID, obj.ResourceVersion, entry), errCustody)
	}
	s.request = ""
	obj.Annotations = s.annotations()
	require.NoError(t, k.Tracker().Update(v1.SchemeGroupVersion.WithResource("secrets"), obj, obj.Namespace))
	entry.readerBinding = cell
	require.ErrorIs(t, s.writeReader(t.Context(), cell, "", obj.UID, obj.ResourceVersion, entry), errCustody)
}

func TestReaderStaleSecret(t *testing.T) {
	ctx := t.Context()
	k, s, obj, entry, token := readerSecretFixture(t)
	require.ErrorIs(t, s.writeReader(ctx, cell, "", "replacement", "7", entry), errCustody)
	require.NoError(t, s.writeReader(ctx, cell, "", obj.UID, "7", entry))
	current, err := s.api.Get(ctx, readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "other", string(current.Data["west"]))
	// The reader process decodes the published bytes with this same function.
	saved, err := provider.DecodeReader(cell.ID, current.Data[cell.ID])
	require.NoError(t, err)
	require.Equal(t, cell, readerBinding{saved.Project, saved.ID, saved.UID, saved.Intent, saved.Generation})
	require.True(t, saved.Expires.Equal(entry.Expires) && bytes.Equal(saved.Kubeconfig, entry.Kubeconfig))
	require.Equal(t, cell.UID, provider.VerifiedRead(ctx, saved.Reader, func() error { return nil }))
	numeric := bytes.Replace(current.Data[cell.ID], []byte(`"Generation":"first"`), []byte(`"Generation":1`), 1)
	require.NotEqual(t, current.Data[cell.ID], numeric)
	_, err = provider.DecodeReader(cell.ID, numeric)
	require.Error(t, err)
	require.ErrorIs(t, s.writeReader(ctx, cell, "", obj.UID, "6", entry), errCustody)
	conflicted := false
	k.PrependReactor("update", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if conflicted {
			return false, nil, nil
		}
		require.Equal(t, current.ResourceVersion, a.(kt.UpdateAction).GetObject().(*v1.Secret).ResourceVersion)
		conflicted = true
		return true, nil, apierrors.NewConflict(v1.Resource("secrets"), readerSecret, errors.New(token))
	})
	err = s.writeReader(ctx, cell, "", obj.UID, current.ResourceVersion, entry)
	require.True(t, conflicted, "expected an update-time conflict")
	require.True(t, err == errCustody && !strings.Contains(err.Error(), token), "update error must be redacted")
	// The remote token Secret was deleted and a retry made a younger one.
	younger := *entry
	younger.Expires = entry.Expires.Add(time.Second)
	require.ErrorIs(t, s.writeReader(ctx, cell, "", obj.UID, current.ResourceVersion, &younger), errCustody)
	renewed := younger
	renewed.Generation, renewed.Intent = "second", "request-two"
	for _, previous := range []string{"", "older"} {
		require.ErrorIs(t, s.writeReader(ctx, renewed.readerBinding, previous, obj.UID, current.ResourceVersion, &renewed), errCustody)
	}
	require.NoError(t, s.writeReader(ctx, renewed.readerBinding, "first", obj.UID, current.ResourceVersion, &renewed))
	// A late retry of the replaced registration cannot bring its credential back.
	current, err = s.api.Get(ctx, readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.ErrorIs(t, s.writeReader(ctx, cell, "", obj.UID, current.ResourceVersion, entry), errCustody)
	require.NoError(t, s.writeReader(ctx, renewed.readerBinding, "", obj.UID, current.ResourceVersion, nil))
	current, err = s.api.Get(ctx, readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.Len(t, current.Data, 1)
}

// A Secret of the same name that this binding did not create is never used.
func TestReaderForeignTokenSecret(t *testing.T) {
	token := providerHash(providerEntropy())
	cfg := readerServer(t, token, cell.UID)
	admin := readerAdmin(t, token, time.Now().Add(time.Hour))
	_, err := cell.issue(t.Context(), admin, cfg)
	require.NoError(t, err)
	secrets := &v1.SecretList{}
	require.NoError(t, admin.List(t.Context(), secrets))
	require.Len(t, secrets.Items, 1)
	secrets.Items[0].Annotations[v1.ServiceAccountUIDKey] = "another"
	require.NoError(t, admin.Update(t.Context(), &secrets.Items[0]))
	_, err = cell.issue(t.Context(), admin, cfg)
	require.ErrorIs(t, err, errCustody)
}

func TestReaderFinalizer(t *testing.T) {
	ctx := t.Context()
	c := readerAdmin(t, "", time.Time{})
	require.NoError(t, cell.reconcile(ctx, c, false))
	bindings := &rbac.ClusterRoleBindingList{}
	require.NoError(t, c.List(ctx, bindings))
	require.Len(t, bindings.Items, 1)
	binding := &bindings.Items[0]
	binding.Finalizers = []string{"example.org/hold"}
	require.NoError(t, c.Update(ctx, binding))
	require.ErrorIs(t, cell.revoke(ctx, c), errReaderCleanup)
	require.NoError(t, c.Get(ctx, client.ObjectKeyFromObject(binding), binding))
	require.Nil(t, binding.DeletionTimestamp)
}

func TestReaderRemoteCleanup(t *testing.T) {
	ctx := t.Context()
	c := readerAdmin(t, "", time.Time{})
	require.NoError(t, cell.reconcile(ctx, c, false))
	var deleted int
	remote := interceptor.NewClient(c, interceptor.Funcs{
		Delete: func(ctx context.Context, c client.WithWatch, obj client.Object, opts ...client.DeleteOption) error {
			pre := (&client.DeleteOptions{}).ApplyOptions(opts).Preconditions
			require.NotNil(t, pre)
			require.Equal(t, obj.GetUID(), *pre.UID)
			if deleted == 0 {
				require.IsType(t, &rbac.ClusterRoleBinding{}, obj)
			}
			deleted++
			return c.Delete(ctx, obj, opts...)
		},
	})
	require.ErrorIs(t, cell.revoke(ctx, nil), errReaderCleanup)
	require.NoError(t, cell.revoke(ctx, remote))
	require.NoError(t, cell.revoke(ctx, remote))
	require.Equal(t, 3, deleted)
}
