// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package claimreadiness

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

type queryFunc func(context.Context, string, string, string, map[string]any, any) error

func (q queryFunc) Query(ctx context.Context, url, tenant, query string, vars map[string]any, out any) error {
	return q(ctx, url, tenant, query, vars, out)
}

func TestReadinessObservesOldWriterAlongsideCompatiblePod(t *testing.T) {
	// The fake answers as the resolvers do: a probe carries only the writer's identity, and only
	// a full read carries store evidence (without one). A census that sent every read as a probe
	// would find no store evidence and report blockers on this healthy rollout.
	peer := queryFunc(func(_ context.Context, url, tenant, _ string, vars map[string]any, out any) error {
		if strings.Contains(url, "127.0.0.2") {
			return &svcclient.GraphQLError{Messages: []string{`Cannot query field "controlAdmissionReadinessEvidence" on type "Query".`}}
		}
		evidence := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: url, Paths: []string{}}
		if vars["probe"] != true {
			if strings.Contains(url, "127.0.0.5") {
				return context.DeadlineExceeded
			}
			evidence = controljournal.ReadinessEvidence{
				Tenant: tenant, Guard: controljournal.GuardDormant, PolicyRevision: "1", Floor: "shared",
				FloorCurrent: true, VerdictsCurrent: true, Paths: []string{controljournal.SharedAttribute, controljournal.BulkAttribute,
					string(controljournal.StageCommandEnqueue), string(controljournal.StageCommandDispatch), string(controljournal.StageCampaignFiring)},
			}
		}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": evidence})
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	})
	endpoint := config.ServiceEndpoint{Hostname: "area", Port: 8080}
	for _, plant := range []string{"", "old", "wrong UID", "full read fails"} {
		check := New(peer, func(context.Context) (map[string][]Writer, error) {
			dm := []Writer{{Name: "dm-new", IP: "127.0.0.1", UID: "http://127.0.0.1:8080/graphql"}}
			if plant == "full read fails" {
				dm = append([]Writer{{Name: "dm-slow", IP: "127.0.0.5", UID: "http://127.0.0.5:8080/graphql"}}, dm...)
			}
			if plant == "old" {
				dm = append(dm, Writer{Name: "dm-old", IP: "127.0.0.2", UID: "old-pod"})
			}
			if plant == "wrong UID" {
				dm = append(dm, Writer{Name: "dm-replaced", IP: "127.0.0.4", UID: "prior-pod"})
			}
			return map[string][]Writer{
				controljournal.DeviceManagement: dm,
				controljournal.CommandDelivery:  {{Name: "cd-new", IP: "127.0.0.3", UID: "http://127.0.0.3:8080/graphql"}},
			}, nil
		}, endpoint, endpoint)
		core := controljournal.ReadinessBlocker{Area: "core", Code: "LEDGER_CONTROL_CLAIMS_UNAVAILABLE"}
		want := []controljournal.ReadinessBlocker{core}
		if plant == "old" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "LIVE_OLD_WRITER", Subject: "dm-old"}}, want...)
		}
		if plant == "wrong UID" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: "dm-replaced"}}, want...)
		}
		if plant == "full read fails" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: "dm-slow"}}, want...)
		}
		require.Equal(t, want, check(t.Context(), "acme", "1"))
	}
}

func TestReadinessInventoryIncludesOldReplicaSetsAndOtherCredentialHolders(t *testing.T) {
	first := `{"metadata":{"continue":"second page"},"items":[
		{"metadata":{"name":"candidate","labels":{"devicechain.io/instance":"acme","devicechain.io/functional-area":"device-management"}},
		 "spec":{"containers":[{"env":[{"name":"DC_RDB_USER","valueFrom":{"secretKeyRef":{"name":"dm-db"}}}]}]},
		 "status":{"phase":"Running","podIP":"10.1.1.1"}}
	]}`
	second := `{"items":[
		{"metadata":{"name":"legacy","labels":{"devicechain.io/instance":"acme","devicechain.io/functional-area":"device-management"}},
		 "status":{"phase":"Running","podIP":"10.1.1.2"}},
		{"metadata":{"name":"also-legacy","deletionTimestamp":"2026-11-01T12:00:00Z"},
		 "spec":{"containers":[{"envFrom":[{"secretRef":{"name":"dm-db"}}]}]},
		 "status":{"phase":"Running","podIP":"10.1.1.3"}},
		{"metadata":{"name":"already-completed","labels":{"devicechain.io/instance":"acme","devicechain.io/functional-area":"device-management"}},
		 "status":{"phase":"Succeeded"}},
		{"metadata":{"name":"unknown-departure"},
		 "spec":{"volumes":[{"projected":{"sources":[{"secret":{"name":"dm-db"}}]}}]},
		 "status":{"phase":"Failed","conditions":[{"reason":"DeletionByPodGC"}]}}
	]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "Bearer token" {
			http.Error(w, "invalid test authorization", http.StatusUnauthorized)
			return
		}
		page := first
		if req.URL.Query().Get("continue") == "second page" {
			page = second
		}
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(server.Close)
	pods, err := listPods(t.Context(), server.Client(), server.URL, "token")
	require.NoError(t, err)
	require.Equal(t, []Writer{{Name: "candidate", IP: "10.1.1.1"}, {Name: "legacy", IP: "10.1.1.2"},
		{Name: "also-legacy"}, {Name: "unknown-departure"}}, classifyPods("acme", pods)[controljournal.DeviceManagement])
}

func TestReadinessServiceFallbackNamesAnOldWriter(t *testing.T) {
	old := queryFunc(func(context.Context, string, string, string, map[string]any, any) error {
		return &svcclient.GraphQLError{Messages: []string{`Cannot query field "controlAdmissionReadinessEvidence" on type "Query".`}}
	})
	endpoint := config.ServiceEndpoint{Hostname: "area", Port: 8080}
	check := New(old, func(context.Context) (map[string][]Writer, error) {
		return nil, errors.New("census not mounted")
	}, endpoint, endpoint)
	blockers := check(t.Context(), "acme", "1")
	for _, area := range []string{controljournal.DeviceManagement, controljournal.CommandDelivery} {
		require.Contains(t, blockers, controljournal.ReadinessBlocker{Area: area, Code: "WRITER_INVENTORY_UNAVAILABLE"})
		require.Contains(t, blockers, controljournal.ReadinessBlocker{Area: area, Code: "LIVE_OLD_WRITER", Subject: "service"})
	}
}
