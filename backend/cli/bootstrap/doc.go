// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package bootstrap installs, upgrades and repairs an instance from dcctl.
//
// Pattern: write to the Instance object from dcctl with a compare-and-set that survives the operator's own status writes
// Use: retryInstanceCAS, instanceCAS, updateInstanceMetadata
// Replaces: read, mutate and Update of the Instance with one hand-rolled retry, which either loses to the operator's status write or retries blindly over an edit someone else made
// Example: backend/cli/bootstrap/declarationcas.go updateInstanceMetadata(...) wrapping retryInstanceCAS(ctx, instanceCAS{...})
// Not for: writes to anything other than the Instance
// Tags: dcctl, instance, compare and set, resourceVersion, retry on conflict
package bootstrap
