// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net/http"
	"os"

	"github.com/devicechain-io/dc-device-management/buildingpictures"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/blob"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/rs/zerolog/log"
)

func wireBuildingPictures(ctx context.Context, api *model.Api, ms *core.Microservice) {
	preview := model.BuildingsPreview()
	infra := ms.InstanceConfiguration.Infrastructure
	cfg := blob.Config(infra.Blob)
	if cfg.Backend == "" {
		cfg.Backend = blob.BackendFilesystem
	}
	// The instance directory can be configured even on a pod without the
	// shared mount. Never let the filesystem constructor create a local copy.
	var err error
	if cfg.Backend == blob.BackendFilesystem {
		_, err = os.Stat(cfg.Directory)
	}
	var store blob.Store
	if err == nil {
		store, err = blob.New(ctx, cfg, ms.InstanceId)
	}
	if err == nil {
		api.BuildingPictureStorage = model.PictureStorage{Store: store, Backend: cfg.Backend, Instance: ms.InstanceId, Deleted: provisioningTenantGate(infra)}
	}
	if !preview {
		return
	}
	mux := ms.Mux()
	if err != nil {
		log.Warn().Err(err).Msg("Building picture storage unavailable")
		unavailable := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "picture storage unavailable", http.StatusServiceUnavailable)
		})
		mux.Handle(buildingpictures.Path, unavailable)
		mux.Handle(buildingpictures.ReadPath, unavailable)
		return
	}

	h := buildingpictures.New(api, ms.Readiness.Validator, ms.Readiness.AudiencePolicy, preview, api.BuildingPictureStorage, api.ConfirmBuildingWrite)
	mux.Handle(buildingpictures.Path, h)
	mux.HandleFunc(buildingpictures.ReadPath, h.Read)
}
