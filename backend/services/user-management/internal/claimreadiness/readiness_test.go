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
	"testing/synctest"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

type queryFunc func(context.Context, string, string, string, map[string]any, any) error

func (q queryFunc) QueryWithServiceToken(ctx context.Context, url, tenant, query string, vars map[string]any, out any, _ string) error {
	return q(ctx, url, tenant, query, vars, out)
}

func issueTestToken(_, _, uid string) (auth.IssuedToken, error) {
	return auth.IssuedToken{Token: uid}, nil
}

func TestDeviceManagementWriterBlockersStayWithTheirPods(t *testing.T) {
	const area = controljournal.DeviceManagement
	var pods []pod
	require.NoError(t, json.Unmarshal([]byte(`[
		{"metadata":{"name":"command-delivery-74f9b7878f-5dhwr","uid":"cd","labels":{"devicechain.io/instance":"acme","devicechain.io/functional-area":"command-delivery"}},
		 "spec":{"containers":[{"name":"command-delivery"}],"volumes":[{"secret":{"secretName":"dci-acme-config"}}]},
		 "status":{"phase":"Running","podIP":"127.0.0.2"}},
		{"metadata":{"name":"device-management-5c968f99dc-q8flq","uid":"dm","labels":{"devicechain.io/instance":"acme","devicechain.io/functional-area":"device-management"}},
		 "spec":{"containers":[{"name":"device-management"}],"volumes":[{"secret":{"secretName":"dci-acme-config"}}]},
		 "status":{"phase":"Running","podIP":"127.0.0.1"}}
	]`), &pods))
	cd, dm := pods[0].Metadata.Name, pods[1].Metadata.Name
	writers := classifyPods("acme", "", "", nil, pods)[area]
	for _, tc := range []struct {
		name       string
		timeouts   int
		probeError error
		wantCode   string
		wantReads  []bool
	}{
		{"transient timeout", 1, nil, "WRITER_ENFORCEMENT_UNAVAILABLE", []bool{true, true, false}},
		{"persistent timeout", 2, nil, "WRITER_UNVERIFIED", []bool{true, true}},
		{"rejected probe", 0, auth.ErrForbidden, "WRITER_UNVERIFIED", []bool{true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var dmReads []bool
				peer := queryFunc(func(ctx context.Context, url, tenant, _ string, vars map[string]any, out any) error {
					probe := vars["probe"] == true
					uid := "cd"
					if strings.Contains(url, "127.0.0.1") {
						uid = "dm"
						dmReads = append(dmReads, probe)
						if probe && len(dmReads) <= tc.timeouts {
							<-ctx.Done()
							return ctx.Err()
						}
						if tc.probeError != nil {
							return tc.probeError
						}
					}
					if uid == "cd" {
						t.Error("probed the other store's writer")
					}
					// Simulate an unexpected successful reply from the other area's pod.
					// Its tenant and UID match, so those checks alone accept it.
					reply := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: uid, WriterProtocol: controljournal.WriterProtocol}
					data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": reply})
					require.NoError(t, err)
					return json.Unmarshal(data, out)
				})
				full, blockers := inspectArea(t.Context(), peer, issueTestToken, "acme", area, config.ServiceEndpoint{Port: 8080}, writers, false)
				require.Equal(t, []controljournal.ReadinessBlocker{
					{Area: area, Code: tc.wantCode, Subject: dm},
					{Area: area, Code: "WRITER_UNVERIFIED", Subject: cd},
				}, blockers)
				require.Equal(t, tc.wantReads, dmReads)
				if tc.wantCode == "WRITER_ENFORCEMENT_UNAVAILABLE" {
					require.NotNil(t, full)
					require.Equal(t, "dm", full.WriterUID)
				} else {
					require.Nil(t, full)
				}
			})
		})
	}
}

func TestReadinessObservesOldWriterAlongsideCompatiblePod(t *testing.T) {
	// A probe and a full read must attest to the same writer capabilities.
	peer := queryFunc(func(_ context.Context, url, tenant, _ string, vars map[string]any, out any) error {
		if strings.Contains(url, "127.0.0.2") {
			return &svcclient.GraphQLError{Messages: []string{`Cannot query field "controlAdmissionReadinessEvidence" on type "Query".`}}
		}
		evidence := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: url, Paths: []string{},
			WriterProtocol: controljournal.WriterProtocol, CanEnforce: true,
			Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}}
		if vars["probe"] != true {
			if strings.Contains(url, "127.0.0.5") {
				return context.DeadlineExceeded
			}
			evidence.Guard, evidence.PolicyRevision, evidence.Floor = controljournal.GuardDormant, "1", "shared"
			evidence.FloorCurrent, evidence.VerdictsCurrent, evidence.WriterFloorRaised = true, true, true
			evidence.Paths = []string{controljournal.SharedAttribute, controljournal.BulkAttribute,
				string(controljournal.StageCommandEnqueue), string(controljournal.StageCommandDispatch), string(controljournal.StageCampaignFiring)}
			if strings.Contains(url, "127.0.0.6") {
				evidence.WriterUID = "different writer after probe"
			}
		}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": evidence})
		if err != nil {
			return err
		}
		return json.Unmarshal(data, out)
	})
	endpoint := config.ServiceEndpoint{Hostname: "area", Port: 8080}
	for _, plant := range []string{"", "old", "ambiguous credentials", "wrong UID", "full read fails", "full read wrong UID"} {
		check := New(peer, issueTestToken, func(context.Context) (map[string][]Writer, error) {
			dm := []Writer{{Name: "dm-new", IP: "127.0.0.1", UID: "http://127.0.0.1:8080/graphql", ExpectedArea: true, Trusted: true}}
			if plant == "full read fails" {
				dm = append([]Writer{{Name: "dm-slow", IP: "127.0.0.5", UID: "http://127.0.0.5:8080/graphql", ExpectedArea: true, Trusted: true}}, dm...)
			}
			if plant == "old" || plant == "ambiguous credentials" {
				dm = append(dm, Writer{Name: "dm-old", IP: "127.0.0.2", UID: "old-pod", ExpectedArea: plant == "old", Trusted: plant == "old"})
			}
			if plant == "wrong UID" {
				dm = append(dm, Writer{Name: "dm-replaced", IP: "127.0.0.4", UID: "prior-pod", ExpectedArea: true, Trusted: true})
			}
			if plant == "full read wrong UID" {
				dm = append([]Writer{{Name: "dm-reused-ip", IP: "127.0.0.6", UID: "http://127.0.0.6:8080/graphql", ExpectedArea: true, Trusted: true}}, dm...)
			}
			return map[string][]Writer{
				controljournal.DeviceManagement: dm,
				controljournal.CommandDelivery:  {{Name: "cd-new", IP: "127.0.0.3", UID: "http://127.0.0.3:8080/graphql", ExpectedArea: true, Trusted: true}},
			}, nil
		}, endpoint, endpoint)
		// An owner answered, so update-management's silence shows only as its missing manifest part.
		want := (Census{Evidence: map[string]controljournal.ReadinessEvidence{controljournal.DeviceManagement: {}}}).ReadinessBlockers("acme")
		if plant == "old" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "LIVE_OLD_WRITER", Subject: "dm-old"}}, want...)
		}
		if plant == "ambiguous credentials" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: "dm-old"}}, want...)
		}
		if plant == "wrong UID" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: "dm-replaced"}}, want...)
		}
		if plant == "full read fails" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: "dm-slow"}}, want...)
		}
		if plant == "full read wrong UID" {
			want = append([]controljournal.ReadinessBlocker{{Area: controljournal.DeviceManagement, Code: "WRITER_UNVERIFIED", Subject: "dm-reused-ip"}}, want...)
		}
		require.Equal(t, want, check(t.Context(), "acme", "1"))
	}
}

func TestEveryWriterMustProveCapabilities(t *testing.T) {
	candidate := Writer{Name: "candidate", IP: "127.0.0.1", UID: "a", ExpectedArea: true, Trusted: true}
	other := Writer{Name: "other", IP: "127.0.0.2", UID: "b", ExpectedArea: true, Trusted: true}
	for _, tc := range []struct {
		plant, code string
		fullOnly    bool
	}{
		{"v1.16", "LIVE_OLD_WRITER", false},
		{"bridge", "LIVE_OLD_WRITER", false},
		{"early v2", "LIVE_OLD_WRITER", false},
		{"unknown protocol", "WRITER_PROTOCOL_UNSUPPORTED", false},
		{"shadow only", "WRITER_ENFORCEMENT_UNAVAILABLE", false},
		{"missing mqtt", "WRITER_TRANSPORT_UNSUPPORTED", false},
		{"wrong tenant", "WRITER_UNVERIFIED", false},
		{"unknown protocol", "WRITER_UNVERIFIED", true},
		{"shadow only", "WRITER_UNVERIFIED", true},
		{"missing mqtt", "WRITER_UNVERIFIED", true},
	} {
		name := tc.plant
		if tc.fullOnly {
			name += " on full read"
		}
		t.Run(name, func(t *testing.T) {
			peer := queryFunc(func(_ context.Context, url, tenant, query string, vars map[string]any, out any) error {
				for _, field := range []string{"writerProtocol", "canEnforce", "transports"} {
					require.Contains(t, query, field)
				}
				e := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: candidate.UID, WriterProtocol: controljournal.WriterProtocol,
					CanEnforce: true, Transports: []string{"mqtt", "lwm2m", "sparkplug", "lpwan", "http_pull"}}
				if strings.Contains(url, other.IP) {
					e.WriterUID = other.UID
				} else if !tc.fullOnly || vars["probe"] == false {
					switch tc.plant {
					case "v1.16":
						return &svcclient.GraphQLError{Messages: []string{`Cannot query field "writerProtocol" on type "ControlAdmissionReadinessEvidence".`}}
					case "bridge":
						e.WriterProtocol, e.CanEnforce, e.Transports = 1, false, nil
					case "early v2":
						e.WriterProtocol = 2
					case "unknown protocol":
						e.WriterProtocol++
					case "shadow only":
						e.CanEnforce = false
					case "missing mqtt":
						e.Transports = e.Transports[1:]
					case "wrong tenant":
						e.Tenant = "other"
					}
				}
				data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
				require.NoError(t, err)
				return json.Unmarshal(data, out)
			})
			check := func(position string, writers []Writer, wantUID string) {
				t.Run(position, func(t *testing.T) {
					full, blockers := inspectArea(t.Context(), peer, issueTestToken, "acme", controljournal.CommandDelivery,
						config.ServiceEndpoint{Port: 8080}, writers, false)
					require.Equal(t, []controljournal.ReadinessBlocker{{
						Area: controljournal.CommandDelivery, Code: tc.code, Subject: candidate.Name,
					}}, blockers)
					if wantUID == "" {
						require.Nil(t, full)
					} else {
						require.NotNil(t, full)
						require.Equal(t, wantUID, full.WriterUID)
					}
				})
			}
			// Only the first successful full read supplies store evidence.
			if !tc.fullOnly {
				check("second", []Writer{other, candidate}, other.UID)
			}
			if tc.fullOnly || tc.code == "LIVE_OLD_WRITER" || tc.plant == "wrong tenant" {
				check("first", []Writer{candidate, other}, other.UID)
				check("sole", []Writer{candidate}, "")
			} else {
				check("first", []Writer{candidate, other}, candidate.UID)
				check("sole", []Writer{candidate}, candidate.UID)
			}
		})
	}
}

func TestTerminalPodRequiresUnambiguousWriterDeparture(t *testing.T) {
	const area = controljournal.DeviceManagement
	var current pod
	current.Metadata.Labels = map[string]string{"devicechain.io/instance": "acme", "devicechain.io/functional-area": area}
	current.Metadata.Name, current.Metadata.UID = "new", "new-uid"
	current.Status.Phase, current.Status.PodIP = "Running", "127.0.0.1"
	peer := queryFunc(func(_ context.Context, _, tenant, _ string, _ map[string]any, out any) error {
		evidence := controljournal.ReadinessEvidence{Tenant: tenant, WriterUID: current.Metadata.UID,
			WriterProtocol: controljournal.WriterProtocol, CanEnforce: true,
			Transports: []string{"mqtt", "lwm2m", "http_pull", "sparkplug", "lpwan"}}
		data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": evidence})
		require.NoError(t, err)
		return json.Unmarshal(data, out)
	})
	for _, tc := range []struct {
		name, status string
		gone         bool
	}{
		{"lost node", `{"phase":"Failed","reason":"NodeLost"}`, false},
		{"running", `{"phase":"Failed","containerStatuses":[{"state":{"running":{}}}]}`, false},
		{"init", `{"phase":"Failed","initContainerStatuses":[{"state":{"running":{}}}]}`, false},
		{"ephemeral", `{"phase":"Succeeded","ephemeralContainerStatuses":[{"state":{"running":{}}}]}`, false},
		{"failed", `{"phase":"Failed","containerStatuses":[{"state":{"terminated":{}}}]}`, true},
		{"succeeded", `{"phase":"Succeeded","containerStatuses":[{"state":{"terminated":{}}}]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			old := current
			old.Metadata.Name, old.Metadata.UID = "old", "old-uid"
			require.NoError(t, json.Unmarshal([]byte(tc.status), &old.Status))
			writers := classifyPods("acme", "", "", nil, []pod{current, old})[area]
			full, blockers := inspectArea(t.Context(), peer, issueTestToken, "acme", area, config.ServiceEndpoint{Port: 8080}, writers, false)
			require.NotNil(t, full)
			require.Equal(t, current.Metadata.UID, full.WriterUID)
			if tc.gone {
				require.Len(t, writers, 1)
				require.Empty(t, blockers)
			} else {
				require.Len(t, writers, 2)
				require.Equal(t, Writer{Name: "old", UID: "old-uid", ExpectedArea: true, Trusted: true}, writers[1])
				require.Equal(t, []controljournal.ReadinessBlocker{{Area: area, Code: "WRITER_UNVERIFIED", Subject: "old"}}, blockers)
			}
		})
	}
}

func TestInventoryRejectsIncompleteLastPage(t *testing.T) {
	for _, last := range []string{`{}`, `{"metadata":{"remainingItemCount":1},"items":[]}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Query().Get("continue") == "" {
				_, _ = w.Write([]byte(`{"metadata":{"continue":"next"},"items":[{}]}`))
				return
			}
			_, _ = w.Write([]byte(last))
		}))
		t.Cleanup(server.Close)
		pods, err := listPods(t.Context(), server.Client(), server.URL, "token")
		require.Error(t, err)
		require.Nil(t, pods)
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
		 "status":{"phase":"Failed","conditions":[{"reason":"DeletionByPodGC"}]}},
		{"metadata":{"name":"relabeled-instance-document","labels":{"devicechain.io/instance":"other"}},
		 "spec":{"containers":[{"name":"device-management"}],"volumes":[{"secret":{"secretName":"custom-config"}}]},
		 "status":{"phase":"Running","podIP":"10.1.1.4"}},
		{"metadata":{"name":"historical-instance-document"},
		 "spec":{"volumes":[{"secret":{"secretName":"dci-acme-config-mount-0123456789abcdef"}}]},
		 "status":{"phase":"Running","podIP":"10.1.1.5"}}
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
	writers := classifyPods("acme", "custom-config", "", nil, pods)
	require.Equal(t, []Writer{
		{Name: "candidate", IP: "10.1.1.1", ExpectedArea: true, Trusted: true}, {Name: "legacy", IP: "10.1.1.2", ExpectedArea: true, Trusted: true},
		{Name: "relabeled-instance-document", IP: "10.1.1.4", ExpectedArea: true, Trusted: true}, {Name: "also-legacy"},
		{Name: "unknown-departure"}, {Name: "historical-instance-document", IP: "10.1.1.5"},
	}, writers[controljournal.DeviceManagement])
	require.Equal(t, []Writer{
		{Name: "relabeled-instance-document", IP: "10.1.1.4"}, {Name: "historical-instance-document", IP: "10.1.1.5"},
	}, writers[controljournal.CommandDelivery])
}

func TestReadinessRequiresInventoryBeforeReadingStoreEvidence(t *testing.T) {
	endpoint := config.ServiceEndpoint{Hostname: "area", Port: 8080}
	for _, inventory := range []Inventory{nil, func(context.Context) (map[string][]Writer, error) {
		return map[string][]Writer{controljournal.DeviceManagement: {{Name: "partial", UID: "pod", IP: "127.0.0.1"}}}, errors.New("census interrupted")
	}} {
		check := New(nil, nil, inventory, endpoint, endpoint)
		require.Equal(t, append([]controljournal.ReadinessBlocker{
			{Area: controljournal.DeviceManagement, Code: "WRITER_INVENTORY_UNAVAILABLE"},
			{Area: controljournal.CommandDelivery, Code: "WRITER_INVENTORY_UNAVAILABLE"},
			{Area: controljournal.DeviceManagement, Code: "STORE_EVIDENCE_UNAVAILABLE"},
			{Area: controljournal.CommandDelivery, Code: "STORE_EVIDENCE_UNAVAILABLE"},
		}, (Census{}).RouteBlockers("acme")...), check(t.Context(), "acme", "1"))
	}
}

func TestBindBoots(t *testing.T) {
	live := func() Census {
		return Census{Writers: map[string][]Writer{controljournal.CommandDelivery: {{Name: "cd-1", UID: "u1"}, {Name: "cd-2", UID: "u2"}}}}
	}
	one := controljournal.ShadowBoot{BootID: "k1", PodName: "cd-1", PodUID: "u1"}
	two := controljournal.ShadowBoot{BootID: "k2", PodName: "cd-2", PodUID: "u2"}
	restarted := controljournal.ShadowBoot{BootID: "k3", PodName: "cd-2", PodUID: "u2"}
	for name, tc := range map[string]struct {
		boots []controljournal.ShadowBoot
		want  string
	}{
		"every writer registered":   {[]controljournal.ShadowBoot{one, two}, ""},
		"a restart keeps both keys": {[]controljournal.ShadowBoot{one, two, restarted}, ""},
		"orphan pod":                {[]controljournal.ShadowBoot{one, two, {BootID: "k9", PodName: "cd-9", PodUID: "u9"}}, "boot k9 (pod cd-9)"},
		"reused uid":                {[]controljournal.ShadowBoot{one, {BootID: "k2", PodName: "cd-9", PodUID: "u2"}}, "boot k2 (pod cd-9)"},
		"duplicate":                 {[]controljournal.ShadowBoot{one, two, one}, "boot k1"},
		"unregistered writer":       {[]controljournal.ShadowBoot{one}, "command writer u2 has no registered boot"},
	} {
		t.Run(name, func(t *testing.T) {
			c := live()
			err := c.BindBoots(tc.boots)
			if tc.want == "" {
				require.NoError(t, err)
				require.Equal(t, tc.boots, c.Boots)
				return
			}
			require.ErrorContains(t, err, tc.want)
			require.Empty(t, c.Boots)
		})
	}
}

func TestCapabilitiesAskOnlyTheNamedArea(t *testing.T) {
	const dm, cd, um = controljournal.DeviceManagement, controljournal.CommandDelivery, controljournal.UserManagement
	writer := func(name, ip string) []Writer {
		return []Writer{{Name: name, UID: name, IP: ip, ExpectedArea: true, Trusted: true}}
	}
	for _, tc := range []struct {
		name string
		edit func(map[string][]Writer, *controljournal.ReadinessEvidence)
		want bool
	}{
		{"healthy", func(map[string][]Writer, *controljournal.ReadinessEvidence) {}, true},
		{"peer missing", func(w map[string][]Writer, _ *controljournal.ReadinessEvidence) { delete(w, cd) }, true},
		{"missing", func(w map[string][]Writer, _ *controljournal.ReadinessEvidence) { delete(w, dm) }, false},
		{"unattested replica", func(w map[string][]Writer, _ *controljournal.ReadinessEvidence) {
			w[dm] = append(w[dm], Writer{Name: "x", UID: "x", IP: "127.0.0.9", ExpectedArea: true})
		}, false},
		{"unattested issuer", func(w map[string][]Writer, _ *controljournal.ReadinessEvidence) { w[um][0].Trusted = false }, false},
		{"old writer", func(_ map[string][]Writer, e *controljournal.ReadinessEvidence) { e.WriterProtocol = 2 }, false},
		{"cannot enforce", func(_ map[string][]Writer, e *controljournal.ReadinessEvidence) { e.CanEnforce = false }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			writers := map[string][]Writer{dm: writer("dm", "127.0.0.1"), cd: writer("cd", "127.0.0.2"), um: writer("um", "127.0.0.3")}
			evidence := controljournal.ReadinessEvidence{Tenant: "acme", WriterProtocol: controljournal.WriterProtocol, CanEnforce: true}
			tc.edit(writers, &evidence)
			peer := queryFunc(func(_ context.Context, url, _, _ string, vars map[string]any, out any) error {
				require.NotContains(t, url, "127.0.0.2")
				require.Equal(t, true, vars["probe"], "a store read")
				e := evidence
				e.WriterUID = "dm"
				if strings.Contains(url, "127.0.0.9") {
					e.WriterUID = "x"
				}
				data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
				require.NoError(t, err)
				return json.Unmarshal(data, out)
			})
			at := config.ServiceEndpoint{Port: 8080}
			ask := NewCapabilities(peer, issueTestToken, func(context.Context) (map[string][]Writer, error) { return writers, nil }, at, at)
			require.Equal(t, tc.want, ask(t.Context(), "acme", dm).Capable("acme", dm))
		})
	}
	at := config.ServiceEndpoint{Port: 8080}
	down := NewCapabilities(nil, nil, func(context.Context) (map[string][]Writer, error) { return nil, context.DeadlineExceeded }, at, at)
	require.False(t, down(t.Context(), "acme", dm).Capable("acme", dm))
	require.False(t, Census{}.Capable("acme"))
}

// A birth needs writers on this release, not the enforcement or transports activation needs.
func TestCreationNeedsCurrentWritersNotEnforcement(t *testing.T) {
	const cd, um = controljournal.CommandDelivery, controljournal.UserManagement
	for _, tc := range []struct {
		name     string
		protocol int32
		trusted  bool
		want     bool
	}{
		{"mqtt only, cannot enforce", controljournal.WriterProtocol, true, true},
		{"old writer", controljournal.WriterProtocol - 1, true, false},
		{"unattested writer", controljournal.WriterProtocol, false, false},
		{"rolling update", controljournal.WriterProtocol, true, false}, // one more replica, still old
	} {
		t.Run(tc.name, func(t *testing.T) {
			writers := map[string][]Writer{
				cd: {{Name: "cd", UID: "cd", IP: "127.0.0.2", ExpectedArea: true, Trusted: tc.trusted}},
				um: {{Name: "um", UID: "um", IP: "127.0.0.3", ExpectedArea: true, Trusted: true}},
			}
			if tc.name == "rolling update" {
				writers[cd] = append(writers[cd], Writer{Name: "old", UID: "old", IP: "127.0.0.4", ExpectedArea: true, Trusted: true})
			}
			peer := queryFunc(func(_ context.Context, url, _, _ string, _ map[string]any, out any) error {
				e := controljournal.ReadinessEvidence{Tenant: "acme", WriterUID: "cd", WriterProtocol: tc.protocol, Transports: []string{"mqtt"}}
				if strings.Contains(url, "127.0.0.4") {
					e.WriterUID, e.WriterProtocol = "old", controljournal.WriterProtocol-1
				}
				data, err := json.Marshal(map[string]any{"controlAdmissionReadinessEvidence": e})
				require.NoError(t, err)
				return json.Unmarshal(data, out)
			})
			at := config.ServiceEndpoint{Port: 8080}
			census := NewCapabilities(peer, issueTestToken, func(context.Context) (map[string][]Writer, error) { return writers, nil }, at, at)(t.Context(), "acme", cd)
			require.Equal(t, tc.want, census.CreationCapable("acme"))
			require.False(t, census.Capable("acme", cd), "activation and recovery still need enforcement")
		})
	}
}
