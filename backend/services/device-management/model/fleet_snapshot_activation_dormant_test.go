// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A call of the constructor, or an assignment of the API's gate (not a comparison).
var snapshotActivationUses = regexp.MustCompile(`[^ ] *newFleetSnapshotActivation\(|fleetSnapshots\s*(?:=[^=]|:[^=])`)

// The snapshot writer gate is allowed to import the rollout fence only while
// nothing in production constructs it (core/rolloutfence's floor-consumer
// guard names this test). A production caller makes snapshot activation
// reachable, so it must arrive together with the fence's feature guard
// coverage, and this test is the place that forces the question.
func TestSnapshotActivationHasNoProductionCaller(t *testing.T) {
	root := ".."
	var callers []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		text := strings.ReplaceAll(string(source), "func newFleetSnapshotActivation(", "")
		for _, use := range snapshotActivationUses.FindAllString(text, -1) {
			callers = append(callers, filepath.ToSlash(path)+": "+use)
		}
		return nil
	})
	require.NoError(t, err)
	require.Empty(t, callers, "snapshot activation gained a production caller; add the rollout fence's feature guard coverage first")
	require.False(t, new(Api).snapshotActivated())
}
