// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package executor

import (
	"sort"

	api "github.com/devicechain-io/dc-k8s/api/v1beta1"
)

// CompiledProtocolVersion is the executor protocol this build speaks. 2 added the release
// allowlist (ExecutorEnrollment.spec.approvedReleases, InstanceOperation.spec.release) and the
// Bootstrap block (InstanceOperation.spec.bootstrap and spec.bootstrapDigest): an executor of
// protocol 1 knows none of them, so it reports a protocol-2 enrollment ProtocolUnsupported and
// skips a protocol-2 operation, rather than deciding it without the allowlist or the block.
const CompiledProtocolVersion = api.ExecutorProtocolVersion

type Action = api.OperationAction

// Runner is the worker that executes what this executor accepts: a dcctl executor run on the
// instance operator's machine, seen through the lease it renews. It deploys only its own release.
type Runner struct{ Release string }

// Registry is the actions that can be executed now, each with the runner that would do it.
type Registry map[Action]*Runner

// runnable is the actions a live runner executes. Activation requires a released refusal
// foundation: every dcctl of the previous release must already refuse an instance that has a
// request in progress.
var runnable = Registry{api.ActionUpgrade: nil, api.ActionAreaChange: nil}

// registryOf is what can be executed while runner is live: nothing when it is nil.
func registryOf(runner *Runner) Registry {
	registry := Registry{}
	if runner != nil {
		for action := range runnable {
			registry[action] = runner
		}
	}
	return registry
}

// Actions returns the registry's actions in order, never nil.
func (r Registry) Actions() []api.OperationAction {
	actions := make([]api.OperationAction, 0, len(r))
	for action := range r {
		actions = append(actions, action)
	}
	sort.Slice(actions, func(i, j int) bool { return actions[i] < actions[j] })
	return actions
}

func Terminal(phase api.OperationPhase) bool {
	return phase == api.OperationRefused || phase == api.OperationSucceeded || phase == api.OperationFailed
}
