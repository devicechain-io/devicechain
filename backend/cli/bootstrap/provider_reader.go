// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/devicechain-io/dc-fleet/provider"
	dc "github.com/devicechain-io/dc-k8s/api/v1beta1"
	auth "k8s.io/api/authentication/v1"
	v1 "k8s.io/api/core/v1"
	rbac "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const readerIntent = "devicechain.io/reader-intent"
const readerSecret = "fleet-readers"

// One operator day caps exposure if remote revocation fails. Renew
// before the actual server expiry (the reader cannot request another token).
const readerLifetime = 24 * time.Hour

var errReaderCleanup = errors.New("remote reader revocation unconfirmed, retry cleanup on the enrolled cluster")

// Intent is a unique creation nonce retained for retries of this generation.
// Removal uses the original binding, even after the database disables it.
type readerBinding struct {
	Project, ID, UID, Intent, Generation string
}

type readerEntry struct {
	readerBinding
	Expires    time.Time
	Kubeconfig []byte
}

func (b readerBinding) complete() bool {
	return b.Project != "" && b.ID != "" && b.UID != "" && b.Intent != "" && b.Generation != ""
}

// Revoke the binding first. A retry after a partial delete skips absence.
// The caller holds the management fence and has checked the remote enrollment.
func (b readerBinding) reconcile(ctx context.Context, admin client.Client, remove bool) error {
	if !b.complete() {
		return errCustody
	}
	pin := providerHash(b)
	name := "dc-reader-" + pin[:40]
	sa := &v1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Namespace: executorNamespace}, AutomountServiceAccountToken: new(false)}
	role := &rbac.ClusterRole{Rules: []rbac.PolicyRule{
		{APIGroups: []string{dc.GroupVersion.Group}, Resources: []string{enrollmentGVR.Resource}, ResourceNames: []string{"cluster"}, Verbs: []string{"get"}},
		{APIGroups: []string{dc.GroupVersion.Group}, Resources: []string{instanceGVR.Resource}, Verbs: []string{"list"}},
	}}
	binding := &rbac.ClusterRoleBinding{
		RoleRef:  rbac.RoleRef{APIGroup: rbac.GroupName, Kind: "ClusterRole", Name: name},
		Subjects: []rbac.Subject{{Kind: "ServiceAccount", Name: name, Namespace: sa.Namespace}},
	}
	objects := []client.Object{sa, role, binding}
	if remove {
		slices.Reverse(objects)
	}
	for _, want := range objects {
		want.SetName(name)
		want.SetAnnotations(map[string]string{readerIntent: pin})
		live := want.DeepCopyObject().(client.Object)
		live.SetAnnotations(nil)
		err := admin.Get(ctx, client.ObjectKeyFromObject(want), live)
		if apierrors.IsNotFound(err) {
			if !remove && admin.Create(ctx, want) != nil {
				return errCustody
			}
			continue
		}
		uid, rv := live.GetUID(), live.GetResourceVersion()
		if err != nil || uid == "" || rv == "" || live.GetDeletionTimestamp() != nil ||
			!maps.Equal(live.GetAnnotations(), want.GetAnnotations()) || len(live.GetOwnerReferences()) != 0 || len(live.GetFinalizers()) != 0 {
			return errCustody
		}
		if remove {
			if err := admin.Delete(ctx, live, client.Preconditions{UID: &uid, ResourceVersion: &rv}); err != nil {
				return errCustody
			}
		} else {
			want.SetUID(uid)
			want.SetResourceVersion(rv)
			if admin.Update(ctx, want) != nil {
				return errCustody
			}
		}
	}
	return nil
}

func (b readerBinding) enrolled(ctx context.Context, admin client.Client) bool {
	e := &dc.ExecutorEnrollment{}
	return admin.Get(ctx, client.ObjectKey{Name: "cluster"}, e) == nil && b.UID != "" && string(e.UID) == b.UID && e.DeletionTimestamp == nil
}

// After local removal, remote failure leaves revocation outstanding.
func (b readerBinding) revoke(ctx context.Context, admin client.Client) error {
	if admin == nil || !b.enrolled(ctx, admin) || b.reconcile(ctx, admin, true) != nil {
		return errReaderCleanup
	}
	return nil
}

func (b readerBinding) issue(ctx context.Context, admin client.Client, cfg *rest.Config) (*readerEntry, error) {
	if cfg == nil || cfg.Insecure || cfg.ServerName != "" {
		return nil, errCustody
	}
	ca := cfg.CAData
	if len(ca) == 0 && cfg.CAFile != "" {
		var err error
		ca, err = os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, errCustody
		}
	}
	ca, err := provider.ReaderAuthority(cfg.Host, ca)
	if err != nil || !b.enrolled(ctx, admin) || b.reconcile(ctx, admin, false) != nil {
		return nil, errCustody
	}
	sa := &v1.ServiceAccount{}
	key := client.ObjectKey{Namespace: executorNamespace, Name: "dc-reader-" + providerHash(b)[:40]}
	if admin.Get(ctx, key, sa) != nil || sa.UID == "" || sa.Annotations[readerIntent] != providerHash(b) {
		return nil, errCustody
	}
	seconds := int64(readerLifetime / time.Second)
	req := &auth.TokenRequest{ObjectMeta: metav1.ObjectMeta{UID: sa.UID}, Spec: auth.TokenRequestSpec{ExpirationSeconds: &seconds}}
	if admin.SubResource("token").Create(ctx, sa, req) != nil {
		return nil, errCustody
	}
	expiry := req.Status.ExpirationTimestamp.Time
	// The API server stamps expiry on its own clock.
	now := time.Now()
	if expiry.After(now.Add(readerLifetime+time.Minute)) || !expiry.After(now) {
		return nil, errCustody
	}
	data, err := clientcmd.Write(provider.ReaderConfig(cfg.Host, ca, req.Status.Token))
	if err != nil {
		return nil, errCustody
	}
	reader, err := provider.InventoryReader(data)
	if err != nil {
		return nil, errCustody
	}
	uid := provider.VerifiedRead(ctx, reader, func() error {
		return reader.List(ctx, &dc.InstanceList{})
	})
	if uid != b.UID || !b.enrolled(ctx, admin) || !expiry.After(time.Now()) {
		return nil, errCustody
	}
	return &readerEntry{b, expiry, data}, nil
}

// Pin UID and resourceVersion before remote work. Empty pins authorize
// create only. A lost reply requires a fresh inspection under the same intent.
// Generations have no order. An entry gives way only to its own retry or to the
// registration that named it as the predecessor.
func (s providerSecrets) writeReader(ctx context.Context, b readerBinding, previous string, uid types.UID, rv string, entry *readerEntry) error {
	if !b.complete() || !fleetNamespaceRE.MatchString(b.ID) || s.install == nil || len(s.seed) == 0 || s.beforeWrite(ctx) != nil {
		return errCustody
	}
	annotations := s.annotations()
	for _, value := range annotations {
		if value == "" {
			return errCustody
		}
	}
	api := revisionSecrets{SecretInterface: s.api, work: ctx, claim: s.install.claim}
	obj, err := api.Get(ctx, readerSecret, metav1.GetOptions{})
	create := apierrors.IsNotFound(err) && uid == "" && rv == ""
	if create {
		obj = &v1.Secret{ObjectMeta: metav1.ObjectMeta{Name: readerSecret, Labels: s.labels(), Annotations: annotations}, Type: v1.SecretTypeOpaque}
	} else if err != nil || uid == "" || obj.UID != uid || rv == "" || obj.ResourceVersion != rv ||
		obj.DeletionTimestamp != nil || len(obj.OwnerReferences) != 0 || obj.Type != v1.SecretTypeOpaque ||
		!maps.Equal(obj.Labels, s.labels()) || !maps.Equal(obj.Annotations, annotations) {
		return errCustody
	}
	var old readerEntry
	data, found := obj.Data[b.ID]
	if found && (json.Unmarshal(data, &old) != nil || old.Project != b.Project || old.ID != b.ID || old.UID != b.UID || old.Generation != b.Generation && old.Generation != previous) {
		return errCustody
	}
	if entry == nil {
		if !found {
			return nil
		}
		if old.readerBinding != b {
			return errCustody
		}
		delete(obj.Data, b.ID)
	} else {
		if entry.readerBinding != b || !entry.Expires.After(time.Now()) ||
			found && old.Generation == b.Generation && old.Intent != b.Intent {
			return errCustody
		}
		if obj.Data == nil {
			obj.Data = map[string][]byte{}
		}
		data, err := json.Marshal(entry)
		if err != nil {
			return errCustody
		}
		if _, err := provider.DecodeReader(b.ID, data); err != nil {
			return errCustody
		}
		obj.Data[b.ID] = data
	}
	if create {
		_, err = api.Create(ctx, obj, metav1.CreateOptions{})
	} else {
		api.expected = obj
		_, err = api.Update(ctx, obj, metav1.UpdateOptions{})
	}
	if err != nil {
		return errCustody
	}
	return nil
}
