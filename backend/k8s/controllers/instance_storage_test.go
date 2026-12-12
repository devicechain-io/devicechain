// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package controllers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

type etcdRecord struct {
	Key         []byte `json:"key"`
	Value       []byte `json:"value"`
	ModRevision string `json:"mod_revision"`
}

func (r etcdRecord) apiVersion(t *testing.T) string {
	t.Helper()
	var physical unstructured.Unstructured
	if err := json.Unmarshal(r.Value, &physical); err != nil {
		t.Fatalf("decoding the physical etcd value: %v", err)
	}
	return physical.GetAPIVersion()
}

// readInstanceRecord uses the local envtest etcd's read-only Range endpoint.
// The response carries the value bytes as stored before API version conversion.
func readInstanceRecord(t *testing.T, endpoint, name string) etcdRecord {
	t.Helper()
	key := "/registry/core.devicechain.io/instances/" + name
	body, err := json.Marshal(map[string][]byte{"key": []byte(key)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/v3/kv/range", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("reading raw etcd record: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("etcd Range returned HTTP %d", res.StatusCode)
	}
	var out struct {
		Records []etcdRecord `json:"kvs"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if len(out.Records) != 1 || string(out.Records[0].Key) != key ||
		len(out.Records[0].Value) == 0 || out.Records[0].ModRevision == "" {
		t.Fatalf("expected one physical Instance record at %s, got %d records", key, len(out.Records))
	}
	return out.Records[0]
}

func TestV1GETLeavesPhysicalInstanceInBeta(t *testing.T) {
	env, _, c, _ := startV115InstanceAPIServer(t)
	seed := seedBetaInstance(t, c, "untouched", instanceFixtures()["filesystem-ha"])
	endpoint := env.ControlPlane.Etcd.URL.String()
	before := readInstanceRecord(t, endpoint, seed.Name)
	apiView, err := getThrough(t.Context(), c, versionV1, seed.Name)
	if err != nil {
		t.Fatal(err)
	}
	if apiView.GetUID() != seed.UID {
		t.Fatalf("v1 GET returned UID %s, want %s", apiView.GetUID(), seed.UID)
	}
	after := readInstanceRecord(t, endpoint, seed.Name)
	if before.ModRevision != after.ModRevision || !bytes.Equal(before.Value, after.Value) {
		t.Fatalf("v1 GET changed the etcd record at revisions %s and %s", before.ModRevision, after.ModRevision)
	}
	var physical unstructured.Unstructured
	if err := json.Unmarshal(after.Value, &physical); err != nil {
		t.Fatalf("decoding the physical etcd value: %v", err)
	}
	if err := checkInstanceEncoding(apiView, &physical); err != nil {
		t.Fatal(err)
	}
	if physical.GetUID() != seed.UID || physical.GetName() != seed.Name {
		t.Fatalf("physical etcd record holds %s with UID %s, want %s with UID %s",
			physical.GetName(), physical.GetUID(), seed.Name, seed.UID)
	}
	t.Logf("v1 GET returned %s and left revision %s encoded as %s",
		apiView.GetAPIVersion(), after.ModRevision, physical.GetAPIVersion())
}

func checkInstanceEncoding(apiView, physical *unstructured.Unstructured) error {
	if version := apiView.GetAPIVersion(); version != gvkOf(versionV1).GroupVersion().String() {
		return fmt.Errorf("v1 GET apiVersion = %q, want core.devicechain.io/v1", version)
	}
	storedVersion := physical.GetAPIVersion()
	if storedVersion != gvkOf(versionV1beta1).GroupVersion().String() {
		return fmt.Errorf("physical etcd apiVersion = %q, want core.devicechain.io/v1beta1", storedVersion)
	}
	return nil
}

func TestInstanceStorageJudgeRejectsTheV1APIView(t *testing.T) {
	apiView := &unstructured.Unstructured{}
	apiView.SetGroupVersionKind(gvkOf(versionV1))
	physical := &unstructured.Unstructured{}
	physical.SetGroupVersionKind(gvkOf(versionV1beta1))
	if err := checkInstanceEncoding(apiView, physical); err != nil {
		t.Fatalf("judge rejected a beta record: %v", err)
	}
	if err := checkInstanceEncoding(apiView, apiView); err == nil {
		t.Fatal("judge accepted the v1 API view as the physical record")
	}
}
