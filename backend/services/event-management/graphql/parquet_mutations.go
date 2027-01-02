// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"errors"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/integrity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/rs/zerolog/log"
)

type parquetUnavailable struct{ busy bool }

func (parquetUnavailable) Error() string { return "Parquet export unavailable" }
func (e parquetUnavailable) Extensions() map[string]any {
	ext := map[string]any{"code": model.CodeUnavailable}
	if e.busy {
		ext["reason"] = "BUSY"
	}
	return ext
}

func parquetError(err error) error {
	switch {
	case rdb.IsLockNotAvailable(err):
		return parquetUnavailable{busy: true}
	case errors.Is(err, model.ErrParquetRevision):
		return rdb.NewStaleWriteError("Parquet export")
	case errors.Is(err, model.ErrParquetState):
		return integrity.NewRefusal(integrity.ClassInvalid, "invalid Parquet transition. RESUME requires PAUSED or a held run. ABANDON requires a held run or RESTORE_HOLD")
	case errors.Is(err, model.ErrDestination):
		return integrity.NewRefusal(integrity.ClassInvalid, "invalid Parquet destination or credential")
	default:
		log.Error().Err(err).Msg("Parquet export request failed.")
		return parquetUnavailable{}
	}
}
