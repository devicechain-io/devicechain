// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"bytes"
	"context"
	"errors"

	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
)

const maxKeyBytes = 4096

// Credential packs the two opaque components for the vault. The caller clears the result.
func Credential(id, secret string) ([]byte, error) {
	if len(id)+len(secret) > 2*maxKeyBytes {
		return nil, model.ErrDestination
	}
	data := make([]byte, len(id)+1+len(secret))
	copy(data, id)
	copy(data[len(id)+1:], secret)
	if key, _, ok := splitCredential(data); !ok || len(key) != len(id) {
		clear(data)
		return nil, model.ErrDestination
	}
	return data, nil
}

func splitCredential(data []byte) ([]byte, []byte, bool) {
	id, secret, ok := bytes.Cut(data, []byte{0})
	return id, secret, ok && len(id) > 0 && len(secret) > 0 && len(id) <= maxKeyBytes && len(secret) <= maxKeyBytes && !bytes.ContainsRune(secret, 0)
}

func (w *Worker) Probe(ctx context.Context, s model.ParquetDestinations, d model.ParquetDestination) (parquetstore.ProbeResult, error) {
	t := w.pod.turn(ctx, d.TenantId)
	t.probe = true
	if err := t.ready(); err != nil {
		return "", err
	}
	client, err := w.open(s, d)
	if err != nil {
		return "", err
	}
	var admission error
	result := parquetstore.Probe(client, d.Prefix, func(out, in int64, send func(context.Context) error) error {
		err := t.Attempt(out, in, func(ctx context.Context) error {
			var n int64
			err := s.DB.Model(&model.ParquetDestination{}).
				Where("tenant_id = ? AND incarnation = ? AND destination_id = ? AND generation = ?",
					d.TenantId, d.Incarnation, d.DestinationID, d.Generation).Count(&n).Error
			if err != nil {
				admission = err
			} else if n != 1 {
				admission = model.ErrParquetRevision
			} else if admission = t.ready(); admission == nil {
				return send(ctx)
			}
			return admission
		})
		if errors.Is(err, ErrYield) || errors.Is(err, ErrPaced) {
			admission = err
		}
		return err
	})
	if admission == nil && (ctx.Err() != nil || w.pod.pressure()) {
		admission = ErrYield
	}
	return result, admission
}
