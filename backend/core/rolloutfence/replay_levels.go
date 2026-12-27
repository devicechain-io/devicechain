// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import "maps"

// ReplayLevel is one area's replay protocol level as this source tree builds it, and the
// lowest level replay activation accepts from that area.
type ReplayLevel struct {
	Level    int64
	Required int64
}

// replayLevels is THE source of the protocol levels a release's replay manifest states. The
// release workflow builds every image and generates the manifest from the same commit
// (backend/cli/replaymanifest.Generate), so the level written beside an area's digests is the
// level that commit's code for the area implements. Nothing else may supply a level: a level
// typed into the workflow, or defaulted when an area is missing here, would let a manifest
// state a protocol the images do not carry.
//
// 🔴 BUMP AN AREA'S LEVEL in the same change that alters what its images do in the replay
// protocol (what they advertise, fence, key or settle), and raise Required when an older
// level can no longer take part safely. A change that alters the protocol and leaves the level
// unchanged publishes a manifest that approves new behaviour under an old level's name.
//
// Level 1 is the protocol as failed-event replay first defined it. Replay stays locked off
// (readingquota.RequireReplayActivation) whatever these say: a level is a statement about
// the build, never an activation.
//
// Level 2 of device-management and event-management refuses presence events, each on its own,
// so an area at level 1 beside it can still take part.
var replayLevels = map[string]ReplayLevel{
	"device-management": {Level: 2, Required: 1},
	"event-management":  {Level: 2, Required: 1},
	"event-sources":     {Level: 1, Required: 1},
	"lwm2m-ingest":      {Level: 1, Required: 1},
	"sparkplug-ingest":  {Level: 1, Required: 1},
}

// ReplayLevels returns a copy of the protocol levels this source tree builds, by area. It
// names exactly ReplayManifestAreas (TestReplayLevelsNameEveryManifestArea).
func ReplayLevels() map[string]ReplayLevel { return maps.Clone(replayLevels) }
