// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"

	"github.com/devicechain-io/dc-device-management/diagnostics"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/secrets"
)

// Call after wireBuildingPictures opens the instance store. DeleteOne is
// available even when uploads are disabled or key initialization fails.
func wireDiagnosticStorage(ctx context.Context, api *model.Api, ms *core.Microservice) (diagnostics.Storage, error) {
	s := diagnostics.Storage{API: api}
	if !api.DiagnosticsPreview.CrashFiles && !api.DiagnosticsPreview.RequestedLogs {
		return s, nil
	}
	var err error
	s.Keys, err = secrets.NewFromConfig(ctx, ms.InstanceConfiguration.Infrastructure.Secrets, api.RDB.Database)
	return s, err
}

func wireCrashOffers(ctx context.Context, api *model.Api, ms *core.Microservice) error {
	if !api.DiagnosticsPreview.CrashFiles {
		return nil
	}
	s, err := wireDiagnosticStorage(ctx, api, ms)
	if err != nil {
		return err
	}
	s.RegisterOffers(ms.Mux(), ms.InstanceId)
	return nil
}
