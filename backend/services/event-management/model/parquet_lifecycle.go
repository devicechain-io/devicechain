// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
)

const (
	ParquetActive   = "ACTIVE"
	ParquetPaused   = "PAUSED"
	ParquetDraining = "DRAINING"
	ParquetClosed   = "CLOSED"

	ParquetRestoreHold = "RESTORE_HOLD"
)

var ErrParquetState = errors.New("Parquet delivery change refused")
