// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

type PublishedReading struct {
	MeasurementKey
	BatchID int64
}

// One outstanding page per run. Freeze replaces the partial history walk
// with the exact exclusions for regeneration, cleared with the intent.
type ParquetReplay struct {
	Window  ChunkRange
	Source  [32]byte
	After   PartCursor
	Matches []byte
	Skipped []PublishedReading
}
