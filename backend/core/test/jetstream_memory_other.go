// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !linux

package test

// memoryStoreRoot has no memory-backed filesystem to offer off Linux: a store goes where
// t.TempDir() puts it.
func memoryStoreRoot() string { return "" }
