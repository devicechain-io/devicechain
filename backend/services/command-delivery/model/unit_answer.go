// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/unitswap"
)

var _ controljournal.UnitAPI = (*Api)(nil)

// AnswerUnit serves device-management's replacement exchange. The owner listener has verified who
// signed payload and for which step; this checks that it is for this pod, still in time and for the
// step it names. The owner gate checks the tenant incarnation, generation and operation inside its
// own transaction, and the receipt is returned only after it commits.
func (api *Api) AnswerUnit(ctx context.Context, step, self string, payload []byte) ([]byte, error) {
	var in unitswap.Request
	d := json.NewDecoder(bytes.NewReader(payload))
	d.DisallowUnknownFields()
	if d.Decode(&in) != nil {
		return nil, controljournal.ErrUnitRequest
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) || (step == "release") != (in.Generation != 0) ||
		(step == "settle") != (in.DeviceToken != "") || step != "settle" && (in.Epoch != 0 || in.Revision != 0) ||
		in.Epoch < 0 || in.Revision < 0 || (in.Epoch == 0) != (in.Revision == 0) {
		return nil, controljournal.ErrUnitRequest
	}
	now := time.Now()
	if self == "" || in.Target != self || !now.Before(in.Deadline) || in.Deadline.After(now.Add(unitswap.MaxRequestAge)) {
		return nil, unitswap.ErrBlocked
	}
	ctx = core.WithTenant(ctx, in.Tenant)
	if step == "settle" {
		settled, err := api.settleReplacement(ctx, in)
		if err != nil {
			return nil, err
		}
		return json.Marshal(settled)
	}
	owner := api.ReplacementCommandOwner()
	var receipt unitswap.Receipt
	var err error
	if step == "close" {
		receipt, err = owner.Close(ctx, in.Binding)
	} else {
		receipt, err = owner.Release(ctx, in.Binding, in.Generation)
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(receipt)
}
