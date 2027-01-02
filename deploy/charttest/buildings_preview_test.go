// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

const buildingChartBase = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
const buildingChartFiles = buildingChartBase + "      blob:\n        backend: filesystem\n        directory: /var/lib/devicechain/blobs\n" +
	"blobStorage:\n  persistence:\n    enabled: true\n    accessModes: [ReadWriteMany]\n"

// Buildings reach device-management alone: its switch, and the object store the floor pictures
// are kept in. Either preview supplies the writer census credential.
func TestBuildingsPreview(t *testing.T) {
	const files = buildingChartFiles
	const s3 = buildingChartBase + "      blob:\n        backend: s3\n        bucket: pictures\nblobStorage:\n  s3:\n    credentialsSecret: store-keys\n"
	const census, on = "fleetSnapshotScalePreview:\n  enabled: true\n", "buildingsPreview:\n  enabled: true\n"
	const writes, equipment = "  v2Writes: true\n", "  v3Writes: true\n"
	const rooms, zones = "  roomFences: true\n", "zones3dPreview:\n  enabled: true\n"
	const once = "    accessModes: [ReadWriteOnce]\n"

	env := func(p corev1.PodSpec, name string) string {
		for _, e := range p.Containers[0].Env {
			if e.Name == name {
				if e.ValueFrom != nil {
					return "secret"
				}
				return e.Value
			}
		}
		return ""
	}
	mounted := func(p corev1.PodSpec) bool {
		return slices.ContainsFunc(p.Containers[0].VolumeMounts, func(m corev1.VolumeMount) bool {
			return m.MountPath == "/var/lib/devicechain/blobs" && !m.ReadOnly
		})
	}
	for _, tc := range []struct {
		name, input       string
		on, v2, v3, fence bool
	}{
		{"neither", "", false, false, false, false},
		{"bulk only", census, false, false, false, false},
		{"buildings only", on, true, false, false, false},
		{"both", census + on, true, false, false, false},
		{"v2", census + on + writes, true, true, false, false}, {"v3", census + zones + on + writes + equipment, true, true, true, false},
		{"rooms", census + zones + on + writes + equipment + rooms, true, true, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			manifests, err := renderWithRootKeyLookup(t, files+tc.input, nil)
			if err != nil {
				t.Fatal(err)
			}
			bulkOn := strings.Contains(tc.input, census)
			rbac := manifests["devicechain/templates/snapshot-scale-census.yaml"]
			for _, kind := range []string{"ServiceAccount", "Role", "RoleBinding"} {
				if strings.Contains(rbac, "kind: "+kind+"\n") != (tc.on || bulkOn) {
					t.Errorf("unexpected census %s with input %q", kind, tc.input)
				}
			}
			_, disk := censusManifests(t, manifests)
			_, bucket := censusRender(t, s3+tc.input)
			for area, pod := range disk {
				want := tc.on && area == "device-management"
				bulk := bulkOn && area == "device-management"
				if got := env(pod, "DC_FLEET_SNAPSHOT_SCALE_PREVIEW"); (got == "true") != bulk || !bulk && got != "" {
					t.Errorf("%s has DC_FLEET_SNAPSHOT_SCALE_PREVIEW=%q", area, got)
				}
				const volume = "snapshot-scale-census"
				account := pod.ServiceAccountName == "dc-devicechain-snapshot-scale"
				projected := slices.ContainsFunc(pod.Volumes, func(v corev1.Volume) bool {
					return v.Name == volume && v.Projected != nil
				})
				credential := slices.ContainsFunc(pod.Containers[0].VolumeMounts, func(m corev1.VolumeMount) bool {
					return m.Name == volume && m.MountPath == "/var/run/devicechain/snapshot-scale" && m.ReadOnly
				})
				if account != (want || bulk) || projected != account || credential != account {
					t.Errorf("%s census account=%v volume=%v mount=%v", area, account, projected, credential)
				}
				if got := env(disk[area], "DC_BUILDINGS_PREVIEW"); (got == "true") != want || !want && got != "" {
					t.Errorf("%s has DC_BUILDINGS_PREVIEW=%q", area, got)
				}
				if got := env(disk[area], "DC_BUILDINGS_V2_WRITES"); (got == "true") != (want && tc.v2) || !(want && tc.v2) && got != "" {
					t.Errorf("%s has DC_BUILDINGS_V2_WRITES=%q", area, got)
				}
				if got := env(disk[area], "DC_BUILDINGS_V3_WRITES"); (got == "true") != (want && tc.v3) || !(want && tc.v3) && got != "" {
					t.Errorf("%s has DC_BUILDINGS_V3_WRITES=%q", area, got)
				}
				if got := env(disk[area], "DC_BUILDINGS_ROOM_FENCES"); (got == "true") != (want && tc.fence) || !(want && tc.fence) && got != "" {
					t.Errorf("%s has DC_BUILDINGS_ROOM_FENCES=%q", area, got)
				}
				uses := want || area == "user-management" || area == "update-management"
				if mounted(disk[area]) != uses {
					t.Errorf("%s mounts the object store: %v, want %v", area, !uses, uses)
				}
				if (env(bucket[area], "AWS_ACCESS_KEY_ID") == "secret") != uses {
					t.Errorf("%s holds the bucket keys: %v, want %v", area, !uses, uses)
				}
			}
			if _, ok := disk["device-management"]; !ok {
				t.Fatal("device-management not rendered")
			}
		})
	}
	for name, tc := range map[string]struct{ input, want string }{
		"no buildings":           {files + census + "buildingsPreview:\n" + writes, "buildingsPreview.enabled"},
		"equipment on one floor": {files + census + on + equipment, "buildingsPreview.v3Writes needs buildingsPreview.v2Writes"},
		"rooms on v2":            {files + census + zones + on + writes + rooms, "buildingsPreview.roomFences needs buildingsPreview.v3Writes"},
		"rooms without zones":    {files + census + on + writes + equipment + rooms, "buildingsPreview.roomFences needs zones3dPreview.enabled"},
		"unshared volume":        {strings.Replace(files, "    accessModes: [ReadWriteMany]\n", once, 1) + on, "device-management x"},
		"unknown property":       {files + census + on + "  other: true\n", "buildingsPreview"},
	} {
		if _, err := renderWithRootKeyLookup(t, tc.input, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
