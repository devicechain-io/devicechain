// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package coalesce

// Key is the projection's tenant-scoped device identity.
type Key struct {
	Tenant string
	Device string
}

// Join combines whole input batches that share a device, including transitive
// overlaps. Keeping each batch intact keeps an envelope's members in the same
// transaction. Inputs are in receipt order with independent backing storage.
// Each group occupies its first batch's slot and keeps the original order of
// its members. Batches of distinct devices retain their transaction shapes.
func Join[T any](batches [][]T, keyOf func(T) Key) {
	parent := make([]int, len(batches))
	first := make(map[Key]int)
	for i, batch := range batches {
		parent[i] = i
		for _, member := range batch {
			key := keyOf(member)
			if prior, seen := first[key]; seen {
				a, b := root(parent, prior), root(parent, i)
				parent[max(a, b)] = min(a, b)
			} else {
				first[key] = i
			}
		}
	}
	for i, batch := range batches {
		if dst := root(parent, i); dst != i {
			batches[dst] = append(batches[dst], batch...)
			batches[i] = nil
		}
	}
}

func root(parent []int, i int) int {
	for i != parent[i] {
		parent[i] = parent[parent[i]]
		i = parent[i]
	}
	return i
}
