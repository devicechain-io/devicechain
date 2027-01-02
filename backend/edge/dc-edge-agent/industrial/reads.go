// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package industrial

import "slices"

const (
	// maxReadRegisters bounds one request.
	maxReadRegisters = 100
	// maxRequestsPerSecond is for all endpoints of this agent together.
	maxRequestsPerSecond = 20
)

// registerRead is one request: a run of registers with no gap in it, and the points it answers.
// Registers that no point names are never asked for, because on some equipment a read has effects.
type registerRead struct {
	unit         uint8
	table        string
	first, count int
	points       []int
}

func registerReads(points []Point) []registerRead {
	order := make([]int, len(points))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		p, q := points[a], points[b]
		if *p.Unit != *q.Unit {
			return int(*p.Unit) - int(*q.Unit)
		}
		if p.Table != q.Table {
			if p.Table < q.Table {
				return -1
			}
			return 1
		}
		return int(*p.Address) - int(*q.Address)
	})
	var reads []registerRead
	for _, i := range order {
		p := points[i]
		first, end := int(*p.Address), int(*p.Address)+p.Registers()
		if n := len(reads); n > 0 {
			r := &reads[n-1]
			joined := max(r.first+r.count, end) - r.first
			if r.unit == *p.Unit && r.table == p.Table && first <= r.first+r.count && joined <= maxReadRegisters {
				r.count, r.points = joined, append(r.points, i)
				continue
			}
		}
		reads = append(reads, registerRead{*p.Unit, p.Table, first, end - first, []int{i}})
	}
	return reads
}
