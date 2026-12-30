// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
)

// Buildings reach device-management alone: its switch, and the object store the floor pictures
// are kept in. Without the pod census no building write would be taken, so that render refuses.
func TestBuildingsPreview(t *testing.T) {
	const base = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	const files = base + "      blob:\n        backend: filesystem\n        directory: /var/lib/devicechain/blobs\n" +
		"blobStorage:\n  persistence:\n    enabled: true\n    accessModes: [ReadWriteMany]\n"
	const s3 = base + "      blob:\n        backend: s3\n        bucket: pictures\nblobStorage:\n  s3:\n    credentialsSecret: store-keys\n"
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
	}{{"off", census + zones, false, false, false, false}, {"on", census + on, true, false, false, false},
		{"v2", census + on + writes, true, true, false, false}, {"v3", census + zones + on + writes + equipment, true, true, true, false},
		{"rooms", census + zones + on + writes + equipment + rooms, true, true, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			_, disk := censusRender(t, files+tc.input)
			_, bucket := censusRender(t, s3+tc.input)
			for area := range disk {
				want := tc.on && area == "device-management"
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
		"no census":              {files + on, "buildingsPreview.enabled needs fleetSnapshotScalePreview.enabled"},
		"unshared volume":        {strings.Replace(files, "    accessModes: [ReadWriteMany]\n", once, 1) + census + on, "device-management x"},
		"unknown property":       {files + census + on + "  other: true\n", "buildingsPreview"},
	} {
		if _, err := renderWithRootKeyLookup(t, tc.input, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
