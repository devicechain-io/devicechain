// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/stretchr/testify/require"
)

func TestSnapshotScalePreviewWiring(t *testing.T) {
	env := func(v string) func(string) string {
		return func(k string) string {
			if k == model.EnvSnapshotScalePreview {
				return v
			}
			return ""
		}
	}
	var plain model.Api
	require.NoError(t, configureSnapshotScalePreview(&plain, env("")))
	require.False(t, plain.SnapshotScalePreview())
	require.False(t, plain.FleetScalePacing())

	var opted model.Api
	require.NoError(t, configureSnapshotScalePreview(&opted, env("true")))
	require.True(t, opted.SnapshotScalePreview())
	require.True(t, opted.WriterCensusEnabled())
	require.False(t, opted.FleetScalePacing(), "scale pacing waits for a converged census")
	// Opted in without a cluster credential: every census fails, activation stays closed.
	require.Error(t, opted.RunSnapshotScaleCensus(context.Background()))
	require.False(t, opted.SnapshotCapabilities().StartActivated)

	var typo model.Api
	require.Error(t, configureSnapshotScalePreview(&typo, env("yes")))
	require.False(t, typo.SnapshotScalePreview())
}

// withEnv gives a rawPod's container an environment.
func withEnv(pod map[string]any, env ...string) map[string]any {
	var vars []any
	for i := 0; i+1 < len(env); i += 2 {
		vars = append(vars, map[string]any{"name": env[i], "value": env[i+1]})
	}
	pod["spec"].(map[string]any)["containers"].([]any)[0].(map[string]any)["env"] = vars
	return pod
}

func rawPod(uid, area, container, image, imageID, phase string) map[string]any {
	labels := map[string]any{}
	if area != "" {
		labels["devicechain.io/functional-area"] = area
	}
	return map[string]any{
		"metadata": map[string]any{"uid": uid, "labels": labels},
		"spec":     map[string]any{"containers": []any{map[string]any{"name": container, "image": image}}},
		"status": map[string]any{"phase": phase, "containerStatuses": []any{
			map[string]any{"name": container, "imageID": imageID}}},
	}
}

// The inventory counts a predecessor however it is recognised (label, container name or
// image), leaves other areas out, and reads every page of the list.
func TestSnapshotScaleInventoryCountsEveryDeviceManagementPod(t *testing.T) {
	const cand, candID = "reg/device-management:new", "reg/device-management@sha256:aa"
	pages := [][]any{
		{
			withEnv(rawPod("self", "device-management", "device-management", cand, candID, "Running"),
				"DC_OTHER", "true", model.EnvSnapshotScalePreview, "true"),
			withEnv(rawPod("off", "device-management", "device-management", cand, candID, "Running"),
				model.EnvSnapshotScalePreview, "false", model.EnvBuildingsPreview, "true"),
			rawPod("es", "event-sources", "event-sources", "reg/event-sources:new", "x", "Running"),
		},
		{
			rawPod("by-label", "device-management", "app", "reg/other:old", "y", "Running"),
			rawPod("by-name", "", "device-management", "reg/whatever:old", "z", "Pending"),
			rawPod("by-image", "", "dm", "ghcr.io/devicechain-io/device-management:v1.16.0", "w", "Running"),
			rawPod("done", "device-management", "device-management", "old", "", "Succeeded"),
		},
	}
	var calls int
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer tok", r.Header.Get("Authorization"))
		require.Equal(t, "/api/v1/namespaces/dci-x/pods", r.URL.Path)
		page, next := pages[0], "more"
		if r.URL.Query().Get("continue") == "more" {
			page, next = pages[1], ""
		}
		calls++
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"continue": next}, "items": page})
	}))
	defer srv.Close()
	mount := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(mount, name), []byte(body), 0o600))
	}
	write("namespace", "dci-x")
	write("token", "tok")
	write("ca.crt", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	host, port, err := net.SplitHostPort(u.Host)
	require.NoError(t, err)
	getenv := func(k string) string {
		return map[string]string{"KUBERNETES_SERVICE_HOST": host, "KUBERNETES_SERVICE_PORT": port}[k]
	}
	pods, err := inClusterSnapshotScaleInventory(getenv, mount)(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, calls)
	byUID := map[string]model.SnapshotScalePod{}
	for _, p := range pods {
		byUID[p.UID] = p
	}
	require.Len(t, byUID, 6, "every device-management pod and nothing else: %+v", pods)
	require.NotContains(t, byUID, "es")
	require.Equal(t, model.SnapshotScalePod{UID: "self", Image: cand, ImageID: candID, OptedIn: true}, byUID["self"])
	require.True(t, byUID["off"].Buildings)
	require.False(t, byUID["self"].Buildings, "bulk opt-in alone cannot qualify building writes")
	require.False(t, byUID["off"].OptedIn, "the same build without the opt-in")
	require.False(t, byUID["by-label"].OptedIn, "no environment at all")
	require.True(t, byUID["done"].Finished)
	require.Equal(t, "ghcr.io/devicechain-io/device-management:v1.16.0", byUID["by-image"].Image)

	// A refused or truncated list is an error, never a smaller census.
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"remainingItemCount": 3}, "items": []any{}})
	})
	_, err = inClusterSnapshotScaleInventory(getenv, mount)(context.Background())
	require.Error(t, err)
	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) })
	_, err = inClusterSnapshotScaleInventory(getenv, mount)(context.Background())
	require.Error(t, err)
	_, err = inClusterSnapshotScaleInventory(func(string) string { return "" }, mount)(context.Background())
	require.Error(t, err, "outside a cluster the census cannot pass")
}

// A pod with a second device-management container yields an entry per container, so the
// census judges the second writer too, in either container order.
func TestSnapshotScaleInventoryCountsEveryDeviceManagementContainer(t *testing.T) {
	const cand, candID = "reg/device-management:new", "reg/device-management@sha256:aa"
	for _, order := range []string{"candidate first", "candidate second"} {
		t.Run(order, func(t *testing.T) {
			good := map[string]any{"name": "device-management", "image": cand,
				"env": []any{map[string]any{"name": model.EnvSnapshotScalePreview, "value": "true"}}}
			old := map[string]any{"name": "dm-old", "image": "ghcr.io/devicechain-io/device-management:v1.16.0"}
			containers := []any{good, old}
			if order == "candidate second" {
				containers = []any{old, good}
			}
			raw, err := json.Marshal(map[string]any{
				"metadata": map[string]any{"uid": "self", "labels": map[string]any{"devicechain.io/functional-area": "device-management"}},
				"spec":     map[string]any{"containers": containers},
				"status": map[string]any{"phase": "Running", "containerStatuses": []any{
					map[string]any{"name": "device-management", "imageID": candID},
					map[string]any{"name": "dm-old", "imageID": "ghcr.io/devicechain-io/device-management@sha256:bb"}}},
			})
			require.NoError(t, err)
			var pod scalePod
			require.NoError(t, json.Unmarshal(raw, &pod))
			got := scalePods([]scalePod{pod})
			require.Len(t, got, 2)
			images := map[string]bool{}
			for _, p := range got {
				require.Equal(t, "self", p.UID)
				images[p.Image] = true
			}
			require.True(t, images[cand] && images["ghcr.io/devicechain-io/device-management:v1.16.0"], "%+v", got)
		})
	}
}

// A sidecar init container (restartPolicy Always) runs beside the pod's containers, so the
// census counts it; an ordinary init container, finished before they start, it does not.
func TestSnapshotScaleInventoryCountsSidecarInitContainers(t *testing.T) {
	const cand, candID = "reg/device-management:new", "reg/device-management@sha256:aa"
	for _, policy := range []string{"Always", ""} {
		t.Run("restartPolicy="+policy, func(t *testing.T) {
			old := map[string]any{"name": "dm-old", "image": "ghcr.io/devicechain-io/device-management:v1.16.0"}
			if policy != "" {
				old["restartPolicy"] = policy
			}
			raw, err := json.Marshal(map[string]any{
				"metadata": map[string]any{"uid": "self", "labels": map[string]any{"devicechain.io/functional-area": "device-management"}},
				"spec": map[string]any{
					"containers": []any{map[string]any{"name": "device-management", "image": cand,
						"env": []any{map[string]any{"name": model.EnvSnapshotScalePreview, "value": "true"}}}},
					"initContainers": []any{old},
				},
				"status": map[string]any{"phase": "Running",
					"containerStatuses":     []any{map[string]any{"name": "device-management", "imageID": candID}},
					"initContainerStatuses": []any{map[string]any{"name": "dm-old", "imageID": "ghcr.io/devicechain-io/device-management@sha256:bb"}}},
			})
			require.NoError(t, err)
			var pod scalePod
			require.NoError(t, json.Unmarshal(raw, &pod))
			got := scalePods([]scalePod{pod})
			if policy == "Always" {
				require.Len(t, got, 2, "%+v", got)
				require.Equal(t, "ghcr.io/devicechain-io/device-management@sha256:bb", got[1].ImageID)
			} else {
				require.Len(t, got, 1, "%+v", got)
			}
		})
	}
}
