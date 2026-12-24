// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build claimsfixture && integration

package claimreadiness

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/releasecatalogue"
)

// OwnerClientForTest supplies the cluster observations for one loopback owner.
// resolve still reviews the pod and service account on both sides of each RPC.
func OwnerClientForTest(t testing.TB, b cj.OwnerBoot, addr string, sign func(context.Context, cj.ActivationPurpose, []byte) ([]byte, error), keys cj.CollectorKeys) (*OwnerClient, Writer) {
	t.Helper()
	if !testing.Testing() {
		panic("owner fixture outside tests")
	}
	ref := "local/" + b.Area + "@" + b.ImageDigest
	var p pod
	p.Metadata.Namespace, p.Metadata.Name, p.Metadata.UID = b.Namespace, b.PodName, b.PodUID
	p.Metadata.Labels = map[string]string{"devicechain.io/instance": b.Instance, "devicechain.io/functional-area": b.Area}
	p.Spec.ServiceAccountName = b.ServiceAccount
	p.Spec.Containers = []container{{Name: b.Area, Image: ref}}
	p.Status.PodIP, p.Status.Phase = "127.0.0.1", "Running"
	p.Status.Conditions = []podCondition{{Type: "Ready", Status: "True"}}
	p.Status.ContainerStatuses = []containerState{{Name: b.Area, ImageID: ref, ContainerID: b.ContainerID}}
	p.Status.ContainerStatuses[0].State.Running = &runningState{StartedAt: b.StartedAt}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/namespaces/"+b.Namespace+"/pods/"+b.PodName {
			_ = json.NewEncoder(w).Encode(p)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]string{"namespace": b.Namespace, "name": b.ServiceAccount, "uid": b.AccountUID}})
	}))
	t.Cleanup(server.Close)
	cat := &releasecatalogue.Catalogue{Release: b.Release, Registry: "local", Images: []releasecatalogue.Image{{Name: b.Area, Repository: b.Area, Digest: b.ImageDigest}}}
	reviewer := ownerReviewer{client: server.Client(), base: server.URL, namespace: b.Namespace, instance: b.Instance, accounts: map[string]string{b.Area: b.ServiceAccount}, catalogue: cat}
	writer := Writer{Name: b.PodName, UID: b.PodUID, IP: p.Status.PodIP, ContainerID: b.ContainerID, ExpectedArea: true, Trusted: true}
	return &OwnerClient{
		// Reading the registry counts only if the writers stayed the same across it.
		inventory: func(context.Context) (map[string][]Writer, error) {
			return OwnerRosterForTest(b.Area, writer), nil
		},
		sign: sign,
		keys: func(context.Context) cj.CollectorKeys { return keys },
		open: func() (ownerReviewer, error) { return reviewer, nil },
		call: func(ctx context.Context, ip string, boot cj.OwnerBoot, k cj.CollectorKeys, action string, request []byte) ([]byte, cj.OwnerBoot, error) {
			if ip != p.Status.PodIP {
				return nil, cj.OwnerBoot{}, cj.ErrOwnerProof
			}
			return cj.CallOwnerForTest(ctx, addr, boot, k, action, request)
		},
	}, writer
}

// OwnerRosterForTest is writer beside a pod of each other area: an inventory is only
// comparable when all three areas have writers.
func OwnerRosterForTest(area string, writer Writer) map[string][]Writer {
	roster := map[string][]Writer{}
	for _, other := range []string{cj.UserManagement, cj.DeviceManagement, cj.CommandDelivery} {
		peer := writer
		peer.UID += "-" + other
		roster[other] = []Writer{peer}
	}
	roster[area] = []Writer{writer}
	return roster
}
