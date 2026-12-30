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
	"reflect"
	"strings"
	"testing"
	"time"

	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	"github.com/stretchr/testify/require"
	auth "k8s.io/api/authentication/v1"
	v1 "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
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

var cell = readerBinding{Project: "project", ID: "east", UID: "original", Generation: 1, Intent: "request-one"}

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
			return c.Create(ctx, obj, opts...)
		},
		SubResourceCreate: func(_ context.Context, _ client.Client, sub string, obj, body client.Object, _ ...client.SubResourceCreateOption) error {
			req := body.(*auth.TokenRequest)
			if sub != "token" || obj.GetUID() == "" || req.UID != obj.GetUID() || req.Spec.ExpirationSeconds == nil || *req.Spec.ExpirationSeconds != 86400 {
				return errors.New("wrong token request")
			}
			req.Status = auth.TokenRequestStatus{Token: token, ExpirationTimestamp: meta.NewTime(expiry)}
			return nil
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
	expiry := time.Now().Add(time.Hour)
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

func TestReaderRejectExec(t *testing.T) {
	token := providerHash(providerEntropy())
	raw := readerConfig(readerServer(t, token, cell.UID), token)
	raw.AuthInfos["reader"].Exec = &api.ExecConfig{Command: "plugin", APIVersion: "client.authentication.k8s.io/v1beta1"}
	data, err := clientcmd.Write(raw)
	require.NoError(t, err)
	_, err = readerREST(data)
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
	for _, expiry := range []time.Time{time.Now(), time.Now().Add(48 * time.Hour)} {
		_, err := cell.issue(t.Context(), readerAdmin(t, token, expiry), cfg)
		require.Error(t, err)
	}
	c := interceptor.NewClient(readerAdmin(t, token, time.Now().Add(time.Hour)), interceptor.Funcs{
		SubResourceCreate: func(context.Context, client.Client, string, client.Object, client.Object, ...client.SubResourceCreateOption) error {
			return errors.New(token)
		},
	})
	_, err := cell.issue(t.Context(), c, cfg)
	require.True(t, err == errCustody && !strings.Contains(err.Error(), token))
}

func TestReaderStaleSecret(t *testing.T) {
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
	require.ErrorIs(t, s.writeReader(ctx, cell, "replacement", "7", entry), errCustody)
	require.NoError(t, s.writeReader(ctx, cell, obj.UID, "7", entry))
	current, err := s.api.Get(ctx, readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.Equal(t, "other", string(current.Data["west"]))
	var saved readerEntry
	require.NoError(t, json.Unmarshal(current.Data[cell.ID], &saved))
	require.True(t, saved.readerBinding == cell && bytes.Equal(saved.Kubeconfig, entry.Kubeconfig))
	k.PrependReactor("update", "secrets", func(a kt.Action) (bool, runtime.Object, error) {
		if a.(kt.UpdateAction).GetObject().(*v1.Secret).ResourceVersion != current.ResourceVersion {
			return true, nil, errors.New(token)
		}
		return false, nil, nil
	})
	require.ErrorIs(t, s.writeReader(ctx, cell, obj.UID, "6", entry), errCustody)
	require.NoError(t, s.writeReader(ctx, cell, obj.UID, current.ResourceVersion, nil))
	current, err = s.api.Get(ctx, readerSecret, meta.GetOptions{})
	require.NoError(t, err)
	require.Len(t, current.Data, 1)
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
